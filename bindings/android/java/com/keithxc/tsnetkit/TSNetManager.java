// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
package com.keithxc.tsnetkit;

import android.content.Context;
import android.content.SharedPreferences;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.NetworkRequest;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.File;
import java.net.Inet4Address;
import java.net.Inet6Address;
import java.net.InetAddress;
import java.net.NetworkInterface;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Enumeration;
import java.util.List;
import java.util.Locale;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public final class TSNetManager {
    public enum EffectiveState {
        DISABLED,
        SYSTEM_TAILSCALE_ACTIVE,
        STARTING,
        NEEDS_LOGIN,
        NEEDS_MACHINE_AUTH,
        RUNNING,
        ERROR
    }

    public enum LifecyclePolicy {
        ALWAYS_ON,
        FOREGROUND_ONLY
    }

    public static final class SystemInfo {
        public final boolean active;
        public final String interfaceName;
        public final String ipv4;
        public final String ipv6;
        public final String reason;

        public SystemInfo(boolean active, String interfaceName, String ipv4, String ipv6, String reason) {
            this.active = active;
            this.interfaceName = interfaceName == null ? "" : interfaceName;
            this.ipv4 = ipv4 == null ? "" : ipv4;
            this.ipv6 = ipv6 == null ? "" : ipv6;
            this.reason = reason == null ? "" : reason;
        }
    }

    public static final class Peer {
        public final String id, name, dnsName, ip, os, curAddr, relay;
        public final List<String> ips;
        public final boolean online, active, direct;

        public Peer(String id, String name, String dnsName, String ip, List<String> ips, String os,
                    boolean online, boolean active, boolean direct, String curAddr, String relay) {
            this.id = id; this.name = name; this.dnsName = dnsName; this.ip = ip; this.ips = ips;
            this.os = os; this.online = online; this.active = active; this.direct = direct;
            this.curAddr = curAddr; this.relay = relay;
        }
    }

    public static final class PeerRoute {
        public final boolean found, online, active, direct;
        public final String source, peerIp, peerName, endpoint, relay, label;

        public PeerRoute(boolean found, String source, String peerIp, String peerName,
                         boolean online, boolean active, boolean direct,
                         String endpoint, String relay, String label) {
            this.found = found; this.source = source; this.peerIp = peerIp; this.peerName = peerName;
            this.online = online; this.active = active; this.direct = direct;
            this.endpoint = endpoint; this.relay = relay; this.label = label;
        }
    }

    public static final class PingResult {
        public final boolean ok, direct;
        public final String endpoint, derpRegion, errorMessage;
        public final double latencyMs;

        public PingResult(boolean ok, boolean direct, String endpoint, String derpRegion,
                          double latencyMs, String errorMessage) {
            this.ok = ok; this.direct = direct; this.endpoint = endpoint;
            this.derpRegion = derpRegion; this.latencyMs = latencyMs; this.errorMessage = errorMessage;
        }
    }

    public static final class Endpoint {
        public final String host;
        public final int port;
        public Endpoint(String host, int port) { this.host = host; this.port = port; }
    }

    public static final class Status {
        public final EffectiveState effectiveState;
        public final String backendState, selfIP, selfIPv6, selfName, tailnet, controlURL, authURL, lastError;
        public final SystemInfo systemTailscale;
        public final List<Peer> peers;

        public Status(EffectiveState effectiveState, String backendState, String selfIP, String selfIPv6,
                      String selfName, String tailnet, String controlURL, String authURL, String lastError,
                      SystemInfo systemTailscale, List<Peer> peers) {
            this.effectiveState = effectiveState; this.backendState = backendState;
            this.selfIP = selfIP; this.selfIPv6 = selfIPv6; this.selfName = selfName;
            this.tailnet = tailnet; this.controlURL = controlURL; this.authURL = authURL;
            this.lastError = lastError; this.systemTailscale = systemTailscale; this.peers = peers;
        }
    }

    public interface Listener { void onStatusChanged(Status status); }
    public interface PingCallback { void onResult(PingResult result); }

    private static final String PREF_NAME = "tsnetkit_prefs";
    private static final String KEY_ENABLED = "enabled";
    private static final String KEY_CONTROL_URL = "controlURL";
    private static final String KEY_HOSTNAME = "hostname";
    private static final String KEY_PENDING_AUTH = "pendingAuthKey";

    private static volatile TSNetManager instance;

    private final Context appContext;
    private final SharedPreferences prefs;
    private final ExecutorService worker = Executors.newSingleThreadExecutor(r -> {
        Thread t = new Thread(r, "TSNetKitWorker");
        t.setDaemon(true);
        return t;
    });
    private final ExecutorService pingPool = Executors.newCachedThreadPool();
    private final Handler mainHandler = new Handler(Looper.getMainLooper());
    private final CopyOnWriteArrayList<Listener> listeners = new CopyOnWriteArrayList<>();

    private volatile LifecyclePolicy lifecyclePolicy = LifecyclePolicy.ALWAYS_ON;
    private volatile Status cachedStatus;
    private boolean bootstrapped;
    private boolean engineStarted;
    private boolean suspendedForBackground;
    private boolean pendingReset;
    private String pendingAuthKey = "";
    private String lastStartError = "";
    private ConnectivityManager.NetworkCallback networkCallback;

    private TSNetManager(Context context) {
        this.appContext = context.getApplicationContext();
        this.prefs = appContext.getSharedPreferences(PREF_NAME, Context.MODE_PRIVATE);
        this.cachedStatus = new Status(
                EffectiveState.DISABLED, "Stopped", "", "", "", "", controlURL(), "", "",
                detectSystemTailscale(appContext), Collections.emptyList());
    }

    public static TSNetManager getInstance(Context context) {
        if (instance == null) {
            synchronized (TSNetManager.class) {
                if (instance == null) instance = new TSNetManager(context);
            }
        }
        return instance;
    }

    public void setLifecyclePolicy(LifecyclePolicy policy) {
        this.lifecyclePolicy = policy == null ? LifecyclePolicy.ALWAYS_ON : policy;
    }

    public LifecyclePolicy getLifecyclePolicy() { return lifecyclePolicy; }
    public boolean isEnabled() { return prefs.getBoolean(KEY_ENABLED, false); }
    public String controlURL() { return prefs.getString(KEY_CONTROL_URL, ""); }
    public String hostname() {
        String saved = prefs.getString(KEY_HOSTNAME, "");
        return saved != null && !saved.isEmpty() ? saved : defaultDeviceHostname();
    }
    public Status getStatus() { return cachedStatus; }

    public void addListener(Listener l) { if (l != null) listeners.addIfAbsent(l); }
    public void removeListener(Listener l) { if (l != null) listeners.remove(l); }

    private String defaultDeviceHostname() {
        String pkg = appContext.getPackageName();
        String app = pkg.contains(".") ? pkg.substring(pkg.lastIndexOf('.') + 1) : pkg;
        String dev = (Build.MODEL == null ? "android" : Build.MODEL);
        String slug = sanitizeSlug(app + "-" + dev);
        return slug.length() > 48 ? slug.substring(0, 48) : slug;
    }

    private static String sanitizeSlug(String raw) {
        String lower = raw == null ? "" : raw.toLowerCase(Locale.US);
        StringBuilder sb = new StringBuilder();
        for (int i = 0; i < lower.length(); i++) {
            char c = lower.charAt(i);
            if ((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') sb.append(c);
            else if (c == ' ' || c == '_' || c == '.') sb.append('-');
        }
        String out = sb.toString().replaceAll("^-+|-+$", "");
        return out.isEmpty() ? "android-node" : out;
    }

    private static boolean isTailscaleV6(byte[] addr) {
        return addr != null && addr.length == 16 &&
                (addr[0] & 0xFF) == 0xfd && (addr[1] & 0xFF) == 0x7a &&
                (addr[2] & 0xFF) == 0x11 && (addr[3] & 0xFF) == 0x5c &&
                (addr[4] & 0xFF) == 0xa1 && (addr[5] & 0xFF) == 0xe0;
    }

    private static boolean isTailscaleV4(byte[] addr) {
        if (addr == null || addr.length != 4) return false;
        int ip = ((addr[0] & 0xFF) << 24) | ((addr[1] & 0xFF) << 16) |
                ((addr[2] & 0xFF) << 8) | (addr[3] & 0xFF);
        if (ip == 0x64646464) return false; // 100.100.100.100
        return (ip & 0xFFC00000) == 0x64400000; // 100.64.0.0/10
    }

    public static SystemInfo detectSystemTailscale(Context ctx) {
        // Pass 1: Android ConnectivityManager VPN LinkProperties (works cleanly on Android 11+).
        try {
            ConnectivityManager cm = (ConnectivityManager) ctx.getSystemService(Context.CONNECTIVITY_SERVICE);
            if (cm != null) {
                Network[] networks = cm.getAllNetworks();
                SystemInfo v4Fallback = null;
                for (Network net : networks) {
                    NetworkCapabilities caps = cm.getNetworkCapabilities(net);
                    if (caps == null || !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) continue;
                    LinkProperties lp = cm.getLinkProperties(net);
                    if (lp == null) continue;
                    String iface = lp.getInterfaceName() == null ? "tun" : lp.getInterfaceName();
                    String v4 = "", v6 = "";
                    for (LinkAddress la : lp.getLinkAddresses()) {
                        InetAddress a = la.getAddress();
                        if (a instanceof Inet6Address && isTailscaleV6(a.getAddress())) v6 = a.getHostAddress();
                        else if (a instanceof Inet4Address && isTailscaleV4(a.getAddress())) v4 = a.getHostAddress();
                    }
                    if (!v6.isEmpty()) return new SystemInfo(true, iface, v4, v6, "tailscale-ula-ipv6");
                    if (!v4.isEmpty() && v4Fallback == null) v4Fallback = new SystemInfo(true, iface, v4, "", "tailscale-cgnat-vpn");
                }
                if (v4Fallback != null) return v4Fallback;
            }
        } catch (Throwable ignored) {}

        // Pass 2: NetworkInterface fallback.
        try {
            Enumeration<NetworkInterface> ifaces = NetworkInterface.getNetworkInterfaces();
            SystemInfo v4Fallback = null;
            while (ifaces != null && ifaces.hasMoreElements()) {
                NetworkInterface nif = ifaces.nextElement();
                if (!nif.isUp() || nif.isLoopback()) continue;
                String name = nif.getName() == null ? "" : nif.getName();
                String lower = name.toLowerCase(Locale.US);
                if (!lower.startsWith("tun") && !lower.startsWith("tailscale") && !lower.startsWith("wg")) continue;
                String v4 = "", v6 = "";
                Enumeration<InetAddress> addrs = nif.getInetAddresses();
                while (addrs.hasMoreElements()) {
                    InetAddress a = addrs.nextElement();
                    if (a instanceof Inet6Address && isTailscaleV6(a.getAddress())) v6 = a.getHostAddress();
                    else if (a instanceof Inet4Address && isTailscaleV4(a.getAddress())) v4 = a.getHostAddress();
                }
                if (!v6.isEmpty()) return new SystemInfo(true, name, v4, v6, "tailscale-ula-ipv6");
                if (!v4.isEmpty() && v4Fallback == null) v4Fallback = new SystemInfo(true, name, v4, "", "tailscale-cgnat-tun");
            }
            if (v4Fallback != null) return v4Fallback;
        } catch (Throwable ignored) {}
        return new SystemInfo(false, "", "", "", "");
    }

    public void bootstrap() {
        worker.execute(() -> {
            if (bootstrapped) return;
            bootstrapped = true;
            pendingAuthKey = prefs.getString(KEY_PENDING_AUTH, "");
            TSNetNative.setChangeListener(() -> worker.execute(this::refreshStatusLocked));
            registerNetworkCallback();
            reconcileLocked(false);
        });
    }

    private void registerNetworkCallback() {
        try {
            ConnectivityManager cm = (ConnectivityManager) appContext.getSystemService(Context.CONNECTIVITY_SERVICE);
            if (cm == null) return;
            NetworkRequest req = new NetworkRequest.Builder()
                    .removeCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
                    .build();
            networkCallback = new ConnectivityManager.NetworkCallback() {
                @Override public void onAvailable(Network network) { reconcileNow(); }
                @Override public void onLost(Network network) { reconcileNow(); }
                @Override public void onLinkPropertiesChanged(Network network, LinkProperties lp) { reconcileNow(); }
            };
            cm.registerNetworkCallback(req, networkCallback);
        } catch (Throwable ignored) {}
    }

    public void suspendForBackground() {
        worker.execute(() -> {
            suspendedForBackground = true;
            if (engineStarted) {
                TSNetNative.stop();
                engineStarted = false;
                refreshStatusLocked();
            }
        });
    }

    public void resumeFromBackground() {
        worker.execute(() -> {
            suspendedForBackground = false;
            reconcileLocked(true);
        });
    }

    public void enable(String controlURL, String hostname, String authKey, boolean resetState) {
        String url = controlURL == null ? "" : controlURL.trim();
        String host = hostname == null ? "" : hostname.trim();
        String key = authKey == null ? "" : authKey.trim();
        SharedPreferences.Editor ed = prefs.edit().putBoolean(KEY_ENABLED, true).putString(KEY_CONTROL_URL, url);
        if (!host.isEmpty()) ed.putString(KEY_HOSTNAME, host); else ed.remove(KEY_HOSTNAME);
        if (!key.isEmpty()) ed.putString(KEY_PENDING_AUTH, key);
        else if (resetState) ed.remove(KEY_PENDING_AUTH);
        ed.apply();

        worker.execute(() -> {
            if (!bootstrapped) {
                bootstrapped = true;
                TSNetNative.setChangeListener(() -> worker.execute(this::refreshStatusLocked));
                registerNetworkCallback();
            }
            suspendedForBackground = false;
            pendingAuthKey = !key.isEmpty() ? key : prefs.getString(KEY_PENDING_AUTH, "");
            pendingReset = resetState || !key.isEmpty();
            lastStartError = "";
            if (engineStarted) {
                TSNetNative.stop();
                engineStarted = false;
            }
            reconcileLocked(false);
        });
    }

    public void disable() {
        prefs.edit().putBoolean(KEY_ENABLED, false).apply();
        worker.execute(() -> {
            lastStartError = "";
            if (engineStarted) {
                TSNetNative.stop();
                engineStarted = false;
            }
            refreshStatusLocked();
        });
    }

    public void logout(Runnable onDone) {
        prefs.edit().putBoolean(KEY_ENABLED, false).remove(KEY_PENDING_AUTH).apply();
        worker.execute(() -> {
            pendingAuthKey = "";
            pendingReset = false;
            lastStartError = "";
            if (engineStarted) {
                TSNetNative.logout();
                engineStarted = false;
            } else {
                deleteRecursive(stateDir());
            }
            refreshStatusLocked();
            if (onDone != null) mainHandler.post(onDone);
        });
    }

    public void requestInteractiveLogin() {
        worker.execute(() -> {
            if (engineStarted) {
                TSNetNative.startLoginInteractive();
                refreshStatusLocked();
            }
        });
    }

    public void reconcileNow() {
        worker.execute(() -> reconcileLocked(true));
    }

    private File stateDir() {
        File dir = new File(appContext.getFilesDir(), "tsnetkit-state");
        if (!dir.exists()) dir.mkdirs();
        return dir;
    }

    private static void deleteRecursive(File f) {
        if (f == null || !f.exists()) return;
        File[] children = f.listFiles();
        if (children != null) for (File c : children) deleteRecursive(c);
        f.delete();
    }

    private void reconcileLocked(boolean networkChanged) {
        SystemInfo sys = detectSystemTailscale(appContext);
        if (!isEnabled() || suspendedForBackground || sys.active) {
            if (engineStarted) {
                TSNetNative.stop();
                engineStarted = false;
            }
            refreshStatusLocked(sys);
            return;
        }
        if (!TSNetNative.ensureLoaded()) {
            lastStartError = "TSNetKit native library unavailable";
            refreshStatusLocked(sys);
            return;
        }
        if (!engineStarted) {
            try {
                JSONObject cfg = new JSONObject();
                cfg.put("stateDir", stateDir().getAbsolutePath());
                cfg.put("hostname", hostname());
                cfg.put("controlURL", controlURL());
                cfg.put("authKey", pendingAuthKey == null ? "" : pendingAuthKey);
                cfg.put("ephemeral", false);
                cfg.put("resetState", pendingReset);
                pendingReset = false;
                if (TSNetNative.start(cfg.toString()) == 0) {
                    engineStarted = true;
                    lastStartError = "";
                } else {
                    String err = TSNetNative.lastError();
                    lastStartError = (err == null || err.isEmpty()) ? "Failed to start embedded Tailscale" : err;
                }
            } catch (Throwable t) {
                lastStartError = String.valueOf(t.getMessage());
            }
        } else if (networkChanged) {
            TSNetNative.notifyNetworkChange();
        }
        refreshStatusLocked(sys);
    }

    private void refreshStatusLocked() {
        refreshStatusLocked(detectSystemTailscale(appContext));
    }

    private void refreshStatusLocked(SystemInfo sys) {
        EffectiveState eff;
        String backend = "Stopped", selfIP = "", selfIPv6 = "", selfName = "", tailnet = "", authURL = "", err = lastStartError;
        List<Peer> peers = new ArrayList<>();

        if (!isEnabled()) {
            eff = EffectiveState.DISABLED;
        } else if (sys.active) {
            eff = EffectiveState.SYSTEM_TAILSCALE_ACTIVE;
            backend = "SystemActive";
            selfIP = sys.ipv4;
            selfIPv6 = sys.ipv6;
            err = "";
        } else if (!engineStarted) {
            eff = err.isEmpty() ? EffectiveState.STARTING : EffectiveState.ERROR;
        } else {
            try {
                String raw = TSNetNative.statusJson();
                JSONObject obj = raw == null ? new JSONObject() : new JSONObject(raw);
                backend = obj.optString("state", "Starting");
                selfIP = obj.optString("selfIP", "");
                selfIPv6 = obj.optString("selfIPv6", "");
                selfName = obj.optString("selfName", "");
                tailnet = obj.optString("tailnet", "");
                authURL = obj.optString("authURL", "");
                String goErr = obj.optString("lastError", "");
                if (!goErr.isEmpty()) err = goErr;

                JSONArray arr = obj.optJSONArray("peers");
                if (arr != null) {
                    for (int i = 0; i < arr.length(); i++) {
                        JSONObject p = arr.optJSONObject(i);
                        if (p == null) continue;
                        String ip = p.optString("ip", "");
                        if (ip.isEmpty()) continue;
                        List<String> ips = new ArrayList<>();
                        JSONArray ipArr = p.optJSONArray("ips");
                        if (ipArr != null) {
                            for (int j = 0; j < ipArr.length(); j++) {
                                String s = ipArr.optString(j, "");
                                if (!s.isEmpty()) ips.add(s);
                            }
                        }
                        if (ips.isEmpty()) ips.add(ip);
                        peers.add(new Peer(
                                p.optString("id", ip), p.optString("name", ip),
                                p.optString("dnsName", ip), ip, ips, p.optString("os", ""),
                                p.optBoolean("online", false), p.optBoolean("active", false),
                                p.optBoolean("direct", false), p.optString("curAddr", ""),
                                p.optString("relay", "")));
                    }
                }
                if ("Running".equals(backend)) {
                    eff = EffectiveState.RUNNING;
                    err = "";
                    if (pendingAuthKey != null && !pendingAuthKey.isEmpty()) {
                        pendingAuthKey = "";
                        prefs.edit().remove(KEY_PENDING_AUTH).apply();
                    }
                } else if ("NeedsLogin".equals(backend)) {
                    eff = EffectiveState.NEEDS_LOGIN;
                } else if ("NeedsMachineAuth".equals(backend)) {
                    eff = EffectiveState.NEEDS_MACHINE_AUTH;
                } else if (!err.isEmpty()) {
                    eff = EffectiveState.ERROR;
                } else {
                    eff = EffectiveState.STARTING;
                }
            } catch (Throwable t) {
                eff = EffectiveState.ERROR;
                err = String.valueOf(t.getMessage());
            }
        }

        Status snap = new Status(eff, backend, selfIP, selfIPv6, selfName, tailnet,
                controlURL(), authURL, err, sys, Collections.unmodifiableList(peers));
        cachedStatus = snap;
        mainHandler.post(() -> {
            for (Listener l : listeners) l.onStatusChanged(snap);
        });
    }

    public String resolvePeerIP(String host) {
        if (host == null || host.isEmpty() || cachedStatus.effectiveState != EffectiveState.RUNNING) return null;
        if (!TSNetNative.ensureLoaded()) return null;
        String ip = TSNetNative.resolvePeer(host);
        return (ip != null && !ip.isEmpty()) ? ip : null;
    }

    public PeerRoute peerRoute(String host) {
        if (host == null || host.isEmpty()) {
            return new PeerRoute(false, "none", "", "", false, false, false, "", "", "");
        }
        if (TSNetNative.ensureLoaded()) {
            try {
                String raw = TSNetNative.peerRouteJson(host);
                if (raw != null && !raw.isEmpty()) {
                    JSONObject o = new JSONObject(raw);
                    return new PeerRoute(
                            o.optBoolean("found", false), o.optString("source", "none"),
                            o.optString("peerIp", ""), o.optString("peerName", ""),
                            o.optBoolean("online", false), o.optBoolean("active", false),
                            o.optBoolean("direct", false), o.optString("endpoint", ""),
                            o.optString("relay", ""), o.optString("label", ""));
                }
            } catch (Throwable ignored) {}
        }
        return new PeerRoute(true, "direct", host, "", true, true, true, "", "", "Direct");
    }

    public Endpoint resolveTcp(String host, int port) {
        if (host == null || host.isEmpty() || port <= 0) return null;
        String peerIP = resolvePeerIP(host);
        if (peerIP == null) return null;
        int localPort = TSNetNative.forwardTcp(peerIP, port);
        return localPort > 0 ? new Endpoint("127.0.0.1", localPort) : null;
    }

    public int openUdpForward(String host, int port) {
        if (host == null || host.isEmpty() || port <= 0) return 0;
        String peerIP = resolvePeerIP(host);
        return peerIP == null ? 0 : TSNetNative.openUdpForward(peerIP, port);
    }

    public void closeUdpForward(int localPort) {
        if (localPort > 0 && TSNetNative.ensureLoaded()) TSNetNative.closeUdpForward(localPort);
    }

    public void closeAllForwards() {
        if (TSNetNative.ensureLoaded()) TSNetNative.closeAllForwards();
    }

    public boolean listenTcp(int tsPort, int localPort) {
        if (tsPort <= 0 || localPort <= 0 || cachedStatus.effectiveState != EffectiveState.RUNNING) return false;
        return TSNetNative.ensureLoaded() && TSNetNative.listenTcp(tsPort, localPort) == 0;
    }

    public void closeTcpListener(int tsPort) {
        if (tsPort > 0 && TSNetNative.ensureLoaded()) TSNetNative.closeTcpListener(tsPort);
    }

    public boolean listenUdp(int tsPort, int localPort) {
        if (tsPort <= 0 || localPort <= 0 || cachedStatus.effectiveState != EffectiveState.RUNNING) return false;
        return TSNetNative.ensureLoaded() && TSNetNative.listenUdp(tsPort, localPort) == 0;
    }

    public void closeUdpListener(int tsPort) {
        if (tsPort > 0 && TSNetNative.ensureLoaded()) TSNetNative.closeUdpListener(tsPort);
    }

    public void closeAllListeners() {
        if (TSNetNative.ensureLoaded()) TSNetNative.closeAllListeners();
    }

    public void pingPeer(String hostOrIp, int timeoutMs, PingCallback cb) {
        if (cb == null) return;
        pingPool.execute(() -> {
            PingResult res;
            if (!TSNetNative.ensureLoaded()) {
                res = new PingResult(false, false, "", "", 0, "TSNetKit unavailable");
            } else {
                try {
                    String raw = TSNetNative.pingPeerJson(hostOrIp, timeoutMs > 0 ? timeoutMs : 5000);
                    JSONObject o = raw == null ? new JSONObject() : new JSONObject(raw);
                    res = new PingResult(
                            o.optBoolean("ok", false), o.optBoolean("direct", false),
                            o.optString("endpoint", ""), o.optString("derpRegion", ""),
                            o.optDouble("latencyMs", 0), o.optString("error", ""));
                } catch (Throwable t) {
                    res = new PingResult(false, false, "", "", 0, String.valueOf(t.getMessage()));
                }
            }
            PingResult finalRes = res;
            mainHandler.post(() -> cb.onResult(finalRes));
        });
    }
}
