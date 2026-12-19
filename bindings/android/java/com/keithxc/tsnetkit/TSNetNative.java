// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
package com.keithxc.tsnetkit;

final class TSNetNative {
    private static volatile boolean loaded;
    private static volatile Runnable listener;

    static synchronized boolean ensureLoaded() {
        if (loaded) return true;
        try {
            System.loadLibrary("tsnetkit");
            System.loadLibrary("tsnetkit_jni");
            initCallback();
            loaded = true;
            return true;
        } catch (Throwable ignored) {
            return false;
        }
    }

    static void setChangeListener(Runnable r) {
        listener = r;
    }

    // Invoked by JNI from Go callback thread.
    static void onNativeStateChanged() {
        Runnable r = listener;
        if (r != null) r.run();
    }

    private static native void initCallback();
    static native String version();
    static native String lastError();
    static native String systemTailscaleJson();
    static native int start(String configJson);
    static native int startLoginInteractive();
    static native void stop();
    static native int logout();
    static native void notifyNetworkChange();
    static native String statusJson();
    static native String resolvePeer(String host);
    static native String peerRouteJson(String host);
    static native int forwardTcp(String target, int remotePort);
    static native int openUdpForward(String target, int remotePort);
    static native void closeUdpForward(int localPort);
    static native void closeAllForwards();
    static native int listenTcp(int tsPort, int localPort);
    static native void closeTcpListener(int tsPort);
    static native int listenUdp(int tsPort, int localPort);
    static native void closeUdpListener(int tsPort);
    static native void closeAllListeners();
    static native String pingPeerJson(String target, int timeoutMs);
}
