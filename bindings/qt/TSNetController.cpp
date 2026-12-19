// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
#include "TSNetController.h"

#ifdef TSNETKIT_STATIC
#include "tsnetkit_api.h"
#endif

#include <QCoreApplication>
#include <QDir>
#include <QHostAddress>
#include <QHostInfo>
#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>
#include <QLibrary>
#include <QMetaObject>
#include <QNetworkInterface>
#include <QSettings>
#include <QStandardPaths>
#include <QThread>

#include <cstring>

namespace tsnetkit {

namespace {

constexpr const char *kPrefGroup = "tsnetkit";
constexpr const char *kPrefEnabled = "enabled";
constexpr const char *kPrefControlUrl = "controlURL";
constexpr const char *kPrefHostname = "hostname";

QString sanitizeSlug(const QString &raw, const QString &fallback) {
    const QString lower = raw.trimmed().toLower();
    QString out;
    out.reserve(lower.size());
    for (QChar ch : lower) {
        if ((ch >= u'a' && ch <= u'z') || (ch >= u'0' && ch <= u'9') || ch == u'-') {
            out.append(ch);
        } else if (ch == u' ' || ch == u'_' || ch == u'.') {
            out.append(u'-');
        }
    }
    while (out.startsWith(u'-')) out.remove(0, 1);
    while (out.endsWith(u'-')) out.chop(1);
    return out.isEmpty() ? fallback : out;
}

bool isTunnelInterfaceName(const QString &name) {
    const QString l = name.toLower();
    return l.startsWith(QStringLiteral("utun")) ||
           l.contains(QStringLiteral("tailscale")) ||
           l.startsWith(QStringLiteral("tun")) ||
           l.startsWith(QStringLiteral("wg")) ||
           l.contains(QStringLiteral("wintun"));
}

bool isTailscaleIpv6(const QHostAddress &addr) {
    if (addr.protocol() != QAbstractSocket::IPv6Protocol) return false;
    const Q_IPV6ADDR b = addr.toIPv6Address();
    return b[0] == 0xfd && b[1] == 0x7a && b[2] == 0x11 && b[3] == 0x5c && b[4] == 0xa1 && b[5] == 0xe0;
}

bool isTailscaleCgnatIpv4(const QHostAddress &addr) {
    if (addr.protocol() != QAbstractSocket::IPv4Protocol) return false;
    bool ok = false;
    const quint32 ip = addr.toIPv4Address(&ok);
    if (!ok || ip == 0x64646464u) return false;
    return (ip & 0xFFC00000u) == 0x64400000u;
}

} // namespace

struct TSNetController::Api {
    using CbFn = void (*)(void *);
    void (*freeStr)(char *) = nullptr;
    char *(*lastError)() = nullptr;
    void (*setCallback)(CbFn, void *) = nullptr;
    int (*start)(const char *) = nullptr;
    int (*startLoginInteractive)() = nullptr;
    void (*stop)() = nullptr;
    int (*logout)() = nullptr;
    void (*notifyNetworkChange)() = nullptr;
    char *(*statusJson)() = nullptr;
    char *(*resolvePeer)(const char *) = nullptr;
    char *(*peerRouteJson)(const char *) = nullptr;
    uint16_t (*forwardTcp)(const char *, uint16_t) = nullptr;
    uint16_t (*openUdpForward)(const char *, uint16_t) = nullptr;
    void (*closeUdpForward)(uint16_t) = nullptr;
    void (*closeAllForwards)() = nullptr;
    int (*listenTcp)(uint16_t, const char *, uint16_t) = nullptr;
    void (*closeTcpListener)(uint16_t) = nullptr;
    int (*listenUdp)(uint16_t, const char *, uint16_t) = nullptr;
    void (*closeUdpListener)(uint16_t) = nullptr;
    void (*closeAllListeners)() = nullptr;
    char *(*pingPeerJson)(const char *, int) = nullptr;
    QLibrary lib;
    bool loaded = false;
    bool attempted = false;

    QJsonObject takeJson(char *raw) const {
        if (!raw) return {};
        const QByteArray bytes(raw);
        freeStr(raw);
        const QJsonDocument doc = QJsonDocument::fromJson(bytes);
        return doc.isObject() ? doc.object() : QJsonObject{};
    }
};

TSNetController *TSNetController::instance() {
    static TSNetController *gInstance = nullptr;
    if (!gInstance) {
        gInstance = new TSNetController(QString(), QString(), QCoreApplication::instance());
    }
    return gInstance;
}

TSNetController::TSNetController(QString appSlug, QString stateDirOverride, QObject *parent)
    : QObject(parent),
      appSlug_(std::move(appSlug)),
      stateDirOverride_(std::move(stateDirOverride)),
      api_(new Api) {
    cachedStatus_.systemTailscale = detectSystemTailscale();
    cachedStatus_.controlUrl = controlUrl();
    pollTimer_ = new QTimer(this);
    pollTimer_->setInterval(3000);
    connect(pollTimer_, &QTimer::timeout, this, [this]() {
        const auto sys = detectSystemTailscale();
        bool needReconcile = false;
        {
            QMutexLocker lock(&statusMutex_);
            needReconcile = (sys.active != cachedStatus_.systemTailscale.active);
        }
        if (needReconcile) {
            reconcileInternal(true);
        } else if (engineStarted_) {
            refreshStatusInternal(sys);
        }
    });
}

TSNetController::~TSNetController() {
    if (pollTimer_) pollTimer_->stop();
    if (engineStarted_ && api_ && api_->loaded) {
        api_->setCallback(nullptr, nullptr);
        api_->stop();
        engineStarted_ = false;
    }
    delete api_;
    api_ = nullptr;
}

bool TSNetController::ensureApiLoaded() const {
    if (api_->loaded) return true;
    if (api_->attempted) return false;
    api_->attempted = true;

#ifdef TSNETKIT_STATIC
    api_->freeStr = &tsnetkit_free;
    api_->lastError = &tsnetkit_last_error;
    api_->setCallback = &tsnetkit_set_callback;
    api_->start = &tsnetkit_start;
    api_->startLoginInteractive = &tsnetkit_start_login_interactive;
    api_->stop = &tsnetkit_stop;
    api_->logout = &tsnetkit_logout;
    api_->notifyNetworkChange = &tsnetkit_notify_network_change;
    api_->statusJson = &tsnetkit_status_json;
    api_->resolvePeer = &tsnetkit_resolve_peer;
    api_->peerRouteJson = &tsnetkit_peer_route_json;
    api_->forwardTcp = &tsnetkit_forward_tcp;
    api_->openUdpForward = &tsnetkit_open_udp_forward;
    api_->closeUdpForward = &tsnetkit_close_udp_forward;
    api_->closeAllForwards = &tsnetkit_close_all_forwards;
    api_->listenTcp = &tsnetkit_listen_tcp;
    api_->closeTcpListener = &tsnetkit_close_tcp_listener;
    api_->listenUdp = &tsnetkit_listen_udp;
    api_->closeUdpListener = &tsnetkit_close_udp_listener;
    api_->closeAllListeners = &tsnetkit_close_all_listeners;
    api_->pingPeerJson = &tsnetkit_ping_peer_json;
    api_->loaded = true;
    return true;
#else
    QStringList candidates;
    const QString envPath = qEnvironmentVariable("TSNETKIT_LIBRARY_PATH");
    if (!envPath.isEmpty()) candidates << envPath;
    const QString appDir = QCoreApplication::applicationDirPath();
#if defined(Q_OS_WIN)
    candidates << appDir + QStringLiteral("/tsnetkit.dll") << QStringLiteral("tsnetkit.dll");
#elif defined(Q_OS_MACOS)
    candidates << appDir + QStringLiteral("/../Frameworks/libtsnetkit.dylib")
               << appDir + QStringLiteral("/libtsnetkit.dylib")
               << QStringLiteral("libtsnetkit.dylib");
#else
    candidates << appDir + QStringLiteral("/../lib/libtsnetkit.so")
               << appDir + QStringLiteral("/libtsnetkit.so")
               << QStringLiteral("libtsnetkit.so");
#endif
    for (const QString &path : candidates) {
        api_->lib.setFileName(path);
        if (api_->lib.load()) break;
    }
    if (!api_->lib.isLoaded()) return false;

    auto resolve = [&](auto &fn, const char *sym) -> bool {
        fn = reinterpret_cast<std::remove_reference_t<decltype(fn)>>(api_->lib.resolve(sym));
        return fn != nullptr;
    };
    api_->loaded =
        resolve(api_->freeStr, "tsnetkit_free") &&
        resolve(api_->lastError, "tsnetkit_last_error") &&
        resolve(api_->setCallback, "tsnetkit_set_callback") &&
        resolve(api_->start, "tsnetkit_start") &&
        resolve(api_->startLoginInteractive, "tsnetkit_start_login_interactive") &&
        resolve(api_->stop, "tsnetkit_stop") &&
        resolve(api_->logout, "tsnetkit_logout") &&
        resolve(api_->notifyNetworkChange, "tsnetkit_notify_network_change") &&
        resolve(api_->statusJson, "tsnetkit_status_json") &&
        resolve(api_->resolvePeer, "tsnetkit_resolve_peer") &&
        resolve(api_->peerRouteJson, "tsnetkit_peer_route_json") &&
        resolve(api_->forwardTcp, "tsnetkit_forward_tcp") &&
        resolve(api_->openUdpForward, "tsnetkit_open_udp_forward") &&
        resolve(api_->closeUdpForward, "tsnetkit_close_udp_forward") &&
        resolve(api_->closeAllForwards, "tsnetkit_close_all_forwards") &&
        resolve(api_->listenTcp, "tsnetkit_listen_tcp") &&
        resolve(api_->closeTcpListener, "tsnetkit_close_tcp_listener") &&
        resolve(api_->listenUdp, "tsnetkit_listen_udp") &&
        resolve(api_->closeUdpListener, "tsnetkit_close_udp_listener") &&
        resolve(api_->closeAllListeners, "tsnetkit_close_all_listeners") &&
        resolve(api_->pingPeerJson, "tsnetkit_ping_peer_json");
    return api_->loaded;
#endif
}

bool TSNetController::isLibraryAvailable() const { return ensureApiLoaded(); }

SystemTailscaleInfo TSNetController::detectSystemTailscale() {
    SystemTailscaleInfo cgnatFallback;
    for (const QNetworkInterface &iface : QNetworkInterface::allInterfaces()) {
        const auto flags = iface.flags();
        if (!flags.testFlag(QNetworkInterface::IsUp) ||
            !flags.testFlag(QNetworkInterface::IsRunning) ||
            flags.testFlag(QNetworkInterface::IsLoopBack)) {
            continue;
        }
        QString v4, v6;
        for (const QNetworkAddressEntry &entry : iface.addressEntries()) {
            const QHostAddress ip = entry.ip();
            if (isTailscaleIpv6(ip) && v6.isEmpty()) v6 = ip.toString();
            else if (isTailscaleCgnatIpv4(ip) && v4.isEmpty()) v4 = ip.toString();
        }
        const QString name = iface.humanReadableName().isEmpty() ? iface.name() : iface.humanReadableName();
        if (!v6.isEmpty()) {
            return {true, name, v4, v6, QStringLiteral("tailscale-ula-ipv6")};
        }
        if (!v4.isEmpty() && !cgnatFallback.active &&
            (isTunnelInterfaceName(iface.name()) || isTunnelInterfaceName(name)) &&
            (flags.testFlag(QNetworkInterface::IsPointToPoint) ||
             name.contains(QStringLiteral("tailscale"), Qt::CaseInsensitive))) {
            cgnatFallback = {true, name, v4, QString(), QStringLiteral("tailscale-cgnat-tunnel")};
        }
    }
    return cgnatFallback;
}

QString TSNetController::defaultHostname() const {
    const QString app = sanitizeSlug(appSlug_.isEmpty() ? QCoreApplication::applicationName() : appSlug_, QStringLiteral("app"));
    const QString host = sanitizeSlug(QHostInfo::localHostName(), QStringLiteral("desktop"));
    const QString prefix = app + QStringLiteral("-");
    QString joined = host.startsWith(prefix) ? host : prefix + host;
    if (joined.size() > 48) joined.truncate(48);
    return joined;
}

QString TSNetController::resolvedStateDir() const {
    if (!stateDirOverride_.isEmpty()) {
        QDir().mkpath(stateDirOverride_);
        return stateDirOverride_;
    }
    const QString base = QStandardPaths::writableLocation(QStandardPaths::AppDataLocation);
    const QString dir = QDir(base).filePath(QStringLiteral("tsnetkit-state"));
    QDir().mkpath(dir);
    return dir;
}

bool TSNetController::enabled() const {
    QSettings s;
    s.beginGroup(QString::fromLatin1(kPrefGroup));
    return s.value(QString::fromLatin1(kPrefEnabled), false).toBool();
}

QString TSNetController::controlUrl() const {
    QSettings s;
    s.beginGroup(QString::fromLatin1(kPrefGroup));
    return s.value(QString::fromLatin1(kPrefControlUrl), QString()).toString();
}

QString TSNetController::hostname() const {
    QSettings s;
    s.beginGroup(QString::fromLatin1(kPrefGroup));
    const QString saved = s.value(QString::fromLatin1(kPrefHostname), QString()).toString().trimmed();
    return saved.isEmpty() ? defaultHostname() : saved;
}

StatusSnapshot TSNetController::status() const {
    QMutexLocker lock(&statusMutex_);
    return cachedStatus_;
}

void TSNetController::goCallbackThunk(void *ctx) {
    auto *self = static_cast<TSNetController *>(ctx);
    if (!self) return;
    QMetaObject::invokeMethod(self, [self]() {
        self->refreshStatusInternal(detectSystemTailscale());
    }, Qt::QueuedConnection);
}

void TSNetController::bootstrap() {
    if (bootstrapped_) return;
    bootstrapped_ = true;
    if (ensureApiLoaded()) {
        api_->setCallback(&TSNetController::goCallbackThunk, this);
    }
    pollTimer_->start();
    reconcileInternal(false);
}

void TSNetController::enable(const QString &url, const QString &host, const QString &authKey, bool resetState) {
    QSettings s;
    s.beginGroup(QString::fromLatin1(kPrefGroup));
    s.setValue(QString::fromLatin1(kPrefEnabled), true);
    s.setValue(QString::fromLatin1(kPrefControlUrl), url.trimmed());
    if (!host.trimmed().isEmpty()) s.setValue(QString::fromLatin1(kPrefHostname), host.trimmed());
    else s.remove(QString::fromLatin1(kPrefHostname));
    s.sync();

    if (!bootstrapped_) bootstrap();
    pendingAuthKey_ = authKey.trimmed();
    pendingReset_ = resetState || !pendingAuthKey_.isEmpty();
    lastStartError_.clear();
    if (engineStarted_ && ensureApiLoaded()) {
        api_->stop();
        engineStarted_ = false;
    }
    reconcileInternal(false);
}

void TSNetController::disable() {
    QSettings s;
    s.beginGroup(QString::fromLatin1(kPrefGroup));
    s.setValue(QString::fromLatin1(kPrefEnabled), false);
    s.sync();

    lastStartError_.clear();
    if (engineStarted_ && ensureApiLoaded()) {
        api_->stop();
        engineStarted_ = false;
    }
    refreshStatusInternal(detectSystemTailscale());
}

void TSNetController::logout() {
    QSettings s;
    s.beginGroup(QString::fromLatin1(kPrefGroup));
    s.setValue(QString::fromLatin1(kPrefEnabled), false);
    s.sync();

    pendingAuthKey_.clear();
    pendingReset_ = false;
    lastStartError_.clear();
    if (engineStarted_ && ensureApiLoaded()) {
        api_->logout();
        engineStarted_ = false;
    } else {
        QDir(resolvedStateDir()).removeRecursively();
    }
    refreshStatusInternal(detectSystemTailscale());
}

void TSNetController::requestInteractiveLogin() {
    if (engineStarted_ && ensureApiLoaded()) {
        api_->startLoginInteractive();
        refreshStatusInternal(detectSystemTailscale());
    }
}

void TSNetController::reconcileNow() { reconcileInternal(true); }

void TSNetController::reconcileInternal(bool networkEvent) {
    const auto sys = detectSystemTailscale();
    if (!enabled() || sys.active) {
        if (engineStarted_ && ensureApiLoaded()) {
            api_->stop();
            engineStarted_ = false;
        }
        refreshStatusInternal(sys);
        return;
    }
    if (!ensureApiLoaded()) {
        lastStartError_ = QStringLiteral("TSNetKit runtime library is unavailable");
        refreshStatusInternal(sys);
        return;
    }
    if (!engineStarted_) {
        QJsonObject cfg;
        cfg[QStringLiteral("stateDir")] = resolvedStateDir();
        cfg[QStringLiteral("hostname")] = hostname();
        cfg[QStringLiteral("controlURL")] = controlUrl();
        cfg[QStringLiteral("authKey")] = pendingAuthKey_;
        cfg[QStringLiteral("ephemeral")] = false;
        cfg[QStringLiteral("resetState")] = pendingReset_;
        pendingReset_ = false;
        const QByteArray payload = QJsonDocument(cfg).toJson(QJsonDocument::Compact);
        if (api_->start(payload.constData()) == 0) {
            engineStarted_ = true;
            lastStartError_.clear();
        } else {
            char *err = api_->lastError();
            lastStartError_ = err ? QString::fromUtf8(err) : QStringLiteral("Failed to start embedded Tailscale");
            if (err) api_->freeStr(err);
        }
    } else if (networkEvent) {
        api_->notifyNetworkChange();
    }
    refreshStatusInternal(sys);
}

void TSNetController::refreshStatusInternal(const SystemTailscaleInfo &sys) {
    StatusSnapshot snap;
    snap.systemTailscale = sys;
    snap.controlUrl = controlUrl();

    if (!enabled()) {
        snap.effectiveState = EffectiveState::Disabled;
        snap.backendState = QStringLiteral("Stopped");
    } else if (sys.active) {
        snap.effectiveState = EffectiveState::SystemTailscaleActive;
        snap.backendState = QStringLiteral("SystemActive");
        snap.selfIp = sys.ipv4;
        snap.selfIpv6 = sys.ipv6;
    } else if (!engineStarted_ || !ensureApiLoaded()) {
        snap.effectiveState = lastStartError_.isEmpty() ? EffectiveState::Starting : EffectiveState::Error;
        snap.backendState = QStringLiteral("Stopped");
        snap.lastError = lastStartError_;
    } else {
        const QJsonObject obj = api_->takeJson(api_->statusJson());
        snap.backendState = obj.value(QStringLiteral("state")).toString(QStringLiteral("Starting"));
        snap.selfIp = obj.value(QStringLiteral("selfIP")).toString();
        snap.selfIpv6 = obj.value(QStringLiteral("selfIPv6")).toString();
        snap.selfName = obj.value(QStringLiteral("selfName")).toString();
        snap.tailnet = obj.value(QStringLiteral("tailnet")).toString();
        snap.authUrl = obj.value(QStringLiteral("authURL")).toString();
        snap.lastError = obj.value(QStringLiteral("lastError")).toString();
        if (snap.lastError.isEmpty()) snap.lastError = lastStartError_;

        for (const QJsonValue &v : obj.value(QStringLiteral("peers")).toArray()) {
            const QJsonObject p = v.toObject();
            const QString ip = p.value(QStringLiteral("ip")).toString();
            if (ip.isEmpty()) continue;
            PeerInfo peer;
            peer.id = p.value(QStringLiteral("id")).toString(ip);
            peer.name = p.value(QStringLiteral("name")).toString(ip);
            peer.dnsName = p.value(QStringLiteral("dnsName")).toString(peer.name);
            peer.ip = ip;
            for (const QJsonValue &ipV : p.value(QStringLiteral("ips")).toArray()) {
                if (!ipV.toString().isEmpty()) peer.ips.append(ipV.toString());
            }
            if (peer.ips.isEmpty()) peer.ips.append(ip);
            peer.os = p.value(QStringLiteral("os")).toString();
            peer.online = p.value(QStringLiteral("online")).toBool();
            peer.active = p.value(QStringLiteral("active")).toBool();
            peer.direct = p.value(QStringLiteral("direct")).toBool();
            peer.curAddr = p.value(QStringLiteral("curAddr")).toString();
            peer.relay = p.value(QStringLiteral("relay")).toString();
            snap.peers.append(std::move(peer));
        }

        if (snap.backendState == QStringLiteral("Running")) {
            snap.effectiveState = EffectiveState::Running;
            snap.lastError.clear();
            pendingAuthKey_.clear();
        } else if (snap.backendState == QStringLiteral("NeedsLogin")) {
            snap.effectiveState = EffectiveState::NeedsLogin;
        } else if (snap.backendState == QStringLiteral("NeedsMachineAuth")) {
            snap.effectiveState = EffectiveState::NeedsMachineAuth;
        } else if (!snap.lastError.isEmpty()) {
            snap.effectiveState = EffectiveState::Error;
        } else {
            snap.effectiveState = EffectiveState::Starting;
        }
    }

    {
        QMutexLocker lock(&statusMutex_);
        cachedStatus_ = snap;
    }
    emit statusChanged(snap);
}

QString TSNetController::resolvePeerIp(const QString &host) const {
    if (host.trimmed().isEmpty() || status().effectiveState != EffectiveState::Running || !ensureApiLoaded()) {
        return {};
    }
    const QByteArray utf = host.toUtf8();
    char *resolved = api_->resolvePeer(utf.constData());
    if (!resolved) return {};
    const QString out = QString::fromUtf8(resolved);
    api_->freeStr(resolved);
    return out;
}

PeerRoute TSNetController::peerRoute(const QString &host) const {
    PeerRoute r;
    r.source = QStringLiteral("none");
    if (host.trimmed().isEmpty()) return r;
    if (!ensureApiLoaded()) {
        r.found = true;
        r.source = QStringLiteral("direct");
        r.peerIp = host;
        r.online = r.active = r.direct = true;
        r.label = QStringLiteral("Direct");
        return r;
    }
    const QByteArray utf = host.toUtf8();
    const QJsonObject o = api_->takeJson(api_->peerRouteJson(utf.constData()));
    r.found = o.value(QStringLiteral("found")).toBool();
    r.source = o.value(QStringLiteral("source")).toString(QStringLiteral("none"));
    r.peerIp = o.value(QStringLiteral("peerIp")).toString();
    r.peerName = o.value(QStringLiteral("peerName")).toString();
    r.online = o.value(QStringLiteral("online")).toBool();
    r.active = o.value(QStringLiteral("active")).toBool();
    r.direct = o.value(QStringLiteral("direct")).toBool();
    r.endpoint = o.value(QStringLiteral("endpoint")).toString();
    r.relay = o.value(QStringLiteral("relay")).toString();
    r.label = o.value(QStringLiteral("label")).toString();
    return r;
}

bool TSNetController::resolveTcp(const QString &host, uint16_t port, QString *outHost, uint16_t *outPort) const {
    if (host.isEmpty() || port == 0) return false;
    const QString peerIp = resolvePeerIp(host);
    if (peerIp.isEmpty() || !ensureApiLoaded()) return false;
    const QByteArray utf = peerIp.toUtf8();
    const uint16_t localPort = api_->forwardTcp(utf.constData(), port);
    if (localPort == 0) return false;
    if (outHost) *outHost = QStringLiteral("127.0.0.1");
    if (outPort) *outPort = localPort;
    return true;
}

uint16_t TSNetController::openUdpForward(const QString &host, uint16_t port) const {
    if (host.isEmpty() || port == 0) return 0;
    const QString peerIp = resolvePeerIp(host);
    if (peerIp.isEmpty() || !ensureApiLoaded()) return 0;
    const QByteArray utf = peerIp.toUtf8();
    return api_->openUdpForward(utf.constData(), port);
}

void TSNetController::closeUdpForward(uint16_t localPort) const {
    if (localPort != 0 && ensureApiLoaded()) api_->closeUdpForward(localPort);
}

void TSNetController::closeAllForwards() const {
    if (ensureApiLoaded()) api_->closeAllForwards();
}

bool TSNetController::listenTcp(uint16_t tsPort, uint16_t localPort) const {
    if (tsPort == 0 || localPort == 0 || status().effectiveState != EffectiveState::Running || !ensureApiLoaded()) {
        return false;
    }
    return api_->listenTcp(tsPort, "127.0.0.1", localPort) == 0;
}

void TSNetController::closeTcpListener(uint16_t tsPort) const {
    if (tsPort != 0 && ensureApiLoaded()) api_->closeTcpListener(tsPort);
}

bool TSNetController::listenUdp(uint16_t tsPort, uint16_t localPort) const {
    if (tsPort == 0 || localPort == 0 || status().effectiveState != EffectiveState::Running || !ensureApiLoaded()) {
        return false;
    }
    return api_->listenUdp(tsPort, "127.0.0.1", localPort) == 0;
}

void TSNetController::closeUdpListener(uint16_t tsPort) const {
    if (tsPort != 0 && ensureApiLoaded()) api_->closeUdpListener(tsPort);
}

void TSNetController::closeAllListeners() const {
    if (ensureApiLoaded()) api_->closeAllListeners();
}

void TSNetController::pingPeerAsync(const QString &target,
                                    int timeoutMs,
                                    std::function<void(const PingResult &)> callback) {
    if (!callback) return;
    if (!ensureApiLoaded()) {
        PingResult res;
        res.errorMessage = QStringLiteral("TSNetKit unavailable");
        callback(res);
        return;
    }
    const QByteArray utf = target.toUtf8();
    const int ms = timeoutMs > 0 ? timeoutMs : 5000;
    QThread *t = QThread::create([this, utf, ms, cb = std::move(callback)]() mutable {
        const QJsonObject o = api_->takeJson(api_->pingPeerJson(utf.constData(), ms));
        PingResult res;
        res.ok = o.value(QStringLiteral("ok")).toBool();
        res.direct = o.value(QStringLiteral("direct")).toBool();
        res.endpoint = o.value(QStringLiteral("endpoint")).toString();
        res.derpRegion = o.value(QStringLiteral("derpRegion")).toString();
        res.latencyMs = o.value(QStringLiteral("latencyMs")).toDouble();
        res.errorMessage = o.value(QStringLiteral("error")).toString();
        QMetaObject::invokeMethod(this, [cb = std::move(cb), res]() { cb(res); }, Qt::QueuedConnection);
    });
    connect(t, &QThread::finished, t, &QObject::deleteLater);
    t->start();
}

} // namespace tsnetkit
