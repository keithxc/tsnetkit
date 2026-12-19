// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
// App-agnostic Qt 6 wrapper for TSNetKit (QtCore + QtNetwork only; GUI & daemon safe).
#pragma once

#include <QMutex>
#include <QObject>
#include <QString>
#include <QStringList>
#include <QTimer>
#include <QVector>

#include <cstdint>
#include <functional>

namespace tsnetkit {

enum class EffectiveState {
    Disabled = 0,
    SystemTailscaleActive = 1,
    Starting = 2,
    NeedsLogin = 3,
    NeedsMachineAuth = 4,
    Running = 5,
    Error = 6,
};

struct SystemTailscaleInfo {
    bool active = false;
    QString interfaceName;
    QString ipv4;
    QString ipv6;
    QString reason;
};

struct PeerInfo {
    QString id;
    QString name;
    QString dnsName;
    QString ip;
    QStringList ips;
    QString os;
    bool online = false;
    bool active = false;
    bool direct = false;
    QString curAddr;
    QString relay;
};

struct PeerRoute {
    bool found = false;
    QString source; // "embedded" | "system" | "direct" | "none"
    QString peerIp;
    QString peerName;
    bool online = false;
    bool active = false;
    bool direct = false;
    QString endpoint;
    QString relay;
    QString label;
};

struct PingResult {
    bool ok = false;
    bool direct = false;
    QString endpoint;
    QString derpRegion;
    double latencyMs = 0.0;
    QString errorMessage;
};

struct StatusSnapshot {
    EffectiveState effectiveState = EffectiveState::Disabled;
    QString backendState = QStringLiteral("Stopped");
    QString selfIp;
    QString selfIpv6;
    QString selfName;
    QString tailnet;
    QString controlUrl;
    QString authUrl;
    QString lastError;
    SystemTailscaleInfo systemTailscale;
    QVector<PeerInfo> peers;
};

class TSNetController : public QObject {
    Q_OBJECT
public:
    explicit TSNetController(QString appSlug = QString(),
                             QString stateDirOverride = QString(),
                             QObject *parent = nullptr);
    ~TSNetController() override;

    static TSNetController *instance();
    static SystemTailscaleInfo detectSystemTailscale();

    bool isLibraryAvailable() const;
    bool enabled() const;
    QString controlUrl() const;
    QString hostname() const;
    StatusSnapshot status() const;

    void bootstrap();
    void enable(const QString &controlUrl,
                const QString &hostname,
                const QString &authKey = QString(),
                bool resetState = false);
    void disable();
    void logout();
    void requestInteractiveLogin();
    void reconcileNow();

    QString resolvePeerIp(const QString &host) const;
    PeerRoute peerRoute(const QString &host) const;

    bool resolveTcp(const QString &host, uint16_t port, QString *outHost, uint16_t *outPort) const;
    uint16_t openUdpForward(const QString &host, uint16_t port) const;
    void closeUdpForward(uint16_t localPort) const;
    void closeAllForwards() const;

    bool listenTcp(uint16_t tsPort, uint16_t localPort) const;
    void closeTcpListener(uint16_t tsPort) const;
    bool listenUdp(uint16_t tsPort, uint16_t localPort) const;
    void closeUdpListener(uint16_t tsPort) const;
    void closeAllListeners() const;

    void pingPeerAsync(const QString &target,
                       int timeoutMs,
                       std::function<void(const PingResult &)> callback);

signals:
    void statusChanged(const tsnetkit::StatusSnapshot &status);

private:
    struct Api;
    bool ensureApiLoaded() const;
    void reconcileInternal(bool networkEvent);
    void refreshStatusInternal(const SystemTailscaleInfo &sys);
    QString resolvedStateDir() const;
    QString defaultHostname() const;
    static void goCallbackThunk(void *ctx);

    QString appSlug_;
    QString stateDirOverride_;
    QString pendingAuthKey_;
    QString lastStartError_;
    bool bootstrapped_ = false;
    bool engineStarted_ = false;
    bool pendingReset_ = false;
    QTimer *pollTimer_ = nullptr;
    mutable QMutex statusMutex_;
    StatusSnapshot cachedStatus_;
    mutable Api *api_ = nullptr;
};

} // namespace tsnetkit
