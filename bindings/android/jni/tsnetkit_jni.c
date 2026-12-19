// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
// JNI bridge exposing tsnetkit_api.h to Java/Kotlin Android applications.
#include "tsnetkit_api.h"
#include <jni.h>
#include <pthread.h>
#include <stdint.h>
#include <stdlib.h>

static JavaVM *g_vm = NULL;
static jclass g_manager_class = NULL;
static jmethodID g_on_change_method = NULL;

static void jni_state_callback(void *ctx) {
    (void)ctx;
    if (!g_vm || !g_manager_class || !g_on_change_method) return;
    JNIEnv *env = NULL;
    int attached = 0;
    jint res = (*g_vm)->GetEnv(g_vm, (void **)&env, JNI_VERSION_1_6);
    if (res == JNI_EDETACHED) {
        if ((*g_vm)->AttachCurrentThread(g_vm, &env, NULL) != JNI_OK || !env) return;
        attached = 1;
    } else if (res != JNI_OK || !env) {
        return;
    }
    (*env)->CallStaticVoidMethod(env, g_manager_class, g_on_change_method);
    if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
    if (attached) (*g_vm)->DetachCurrentThread(g_vm);
}

static jstring take_c_string(JNIEnv *env, char *raw) {
    if (!raw) return NULL;
    jstring out = (*env)->NewStringUTF(env, raw);
    tsnetkit_free(raw);
    return out;
}

JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM *vm, void *reserved) {
    (void)reserved;
    g_vm = vm;
    return JNI_VERSION_1_6;
}

JNIEXPORT void JNICALL Java_com_keithxc_tsnetkit_TSNetNative_initCallback(JNIEnv *env, jclass cls) {
    if (g_manager_class) (*env)->DeleteGlobalRef(env, g_manager_class);
    g_manager_class = (jclass)(*env)->NewGlobalRef(env, cls);
    g_on_change_method = (*env)->GetStaticMethodID(env, g_manager_class, "onNativeStateChanged", "()V");
    if (g_on_change_method) {
        tsnetkit_set_callback(jni_state_callback, NULL);
    }
}

JNIEXPORT jstring JNICALL Java_com_keithxc_tsnetkit_TSNetNative_version(JNIEnv *env, jclass cls) {
    (void)cls;
    return take_c_string(env, (char *)tsnetkit_version());
}

JNIEXPORT jstring JNICALL Java_com_keithxc_tsnetkit_TSNetNative_lastError(JNIEnv *env, jclass cls) {
    (void)cls;
    return take_c_string(env, tsnetkit_last_error());
}

JNIEXPORT jstring JNICALL Java_com_keithxc_tsnetkit_TSNetNative_systemTailscaleJson(JNIEnv *env, jclass cls) {
    (void)cls;
    return take_c_string(env, tsnetkit_system_tailscale_json());
}

JNIEXPORT jint JNICALL Java_com_keithxc_tsnetkit_TSNetNative_start(JNIEnv *env, jclass cls, jstring configJson) {
    (void)cls;
    if (!configJson) return -1;
    const char *utf = (*env)->GetStringUTFChars(env, configJson, NULL);
    if (!utf) return -1;
    int rc = tsnetkit_start(utf);
    (*env)->ReleaseStringUTFChars(env, configJson, utf);
    return rc;
}

JNIEXPORT jint JNICALL Java_com_keithxc_tsnetkit_TSNetNative_startLoginInteractive(JNIEnv *env, jclass cls) {
    (void)env; (void)cls;
    return tsnetkit_start_login_interactive();
}

JNIEXPORT void JNICALL Java_com_keithxc_tsnetkit_TSNetNative_stop(JNIEnv *env, jclass cls) {
    (void)env; (void)cls;
    tsnetkit_stop();
}

JNIEXPORT jint JNICALL Java_com_keithxc_tsnetkit_TSNetNative_logout(JNIEnv *env, jclass cls) {
    (void)env; (void)cls;
    return tsnetkit_logout();
}

JNIEXPORT void JNICALL Java_com_keithxc_tsnetkit_TSNetNative_notifyNetworkChange(JNIEnv *env, jclass cls) {
    (void)env; (void)cls;
    tsnetkit_notify_network_change();
}

JNIEXPORT jstring JNICALL Java_com_keithxc_tsnetkit_TSNetNative_statusJson(JNIEnv *env, jclass cls) {
    (void)cls;
    return take_c_string(env, tsnetkit_status_json());
}

JNIEXPORT jstring JNICALL Java_com_keithxc_tsnetkit_TSNetNative_resolvePeer(JNIEnv *env, jclass cls, jstring host) {
    (void)cls;
    if (!host) return NULL;
    const char *utf = (*env)->GetStringUTFChars(env, host, NULL);
    if (!utf) return NULL;
    char *resolved = tsnetkit_resolve_peer(utf);
    (*env)->ReleaseStringUTFChars(env, host, utf);
    return take_c_string(env, resolved);
}

JNIEXPORT jstring JNICALL Java_com_keithxc_tsnetkit_TSNetNative_peerRouteJson(JNIEnv *env, jclass cls, jstring host) {
    (void)cls;
    if (!host) return NULL;
    const char *utf = (*env)->GetStringUTFChars(env, host, NULL);
    if (!utf) return NULL;
    char *raw = tsnetkit_peer_route_json(utf);
    (*env)->ReleaseStringUTFChars(env, host, utf);
    return take_c_string(env, raw);
}

JNIEXPORT jint JNICALL Java_com_keithxc_tsnetkit_TSNetNative_forwardTcp(JNIEnv *env, jclass cls, jstring target, jint remotePort) {
    (void)cls;
    if (!target || remotePort <= 0 || remotePort > 65535) return 0;
    const char *utf = (*env)->GetStringUTFChars(env, target, NULL);
    if (!utf) return 0;
    uint16_t port = tsnetkit_forward_tcp(utf, (uint16_t)remotePort);
    (*env)->ReleaseStringUTFChars(env, target, utf);
    return (jint)port;
}

JNIEXPORT jint JNICALL Java_com_keithxc_tsnetkit_TSNetNative_openUdpForward(JNIEnv *env, jclass cls, jstring target, jint remotePort) {
    (void)cls;
    if (!target || remotePort <= 0 || remotePort > 65535) return 0;
    const char *utf = (*env)->GetStringUTFChars(env, target, NULL);
    if (!utf) return 0;
    uint16_t port = tsnetkit_open_udp_forward(utf, (uint16_t)remotePort);
    (*env)->ReleaseStringUTFChars(env, target, utf);
    return (jint)port;
}

JNIEXPORT void JNICALL Java_com_keithxc_tsnetkit_TSNetNative_closeUdpForward(JNIEnv *env, jclass cls, jint localPort) {
    (void)env; (void)cls;
    if (localPort > 0 && localPort <= 65535) tsnetkit_close_udp_forward((uint16_t)localPort);
}

JNIEXPORT void JNICALL Java_com_keithxc_tsnetkit_TSNetNative_closeAllForwards(JNIEnv *env, jclass cls) {
    (void)env; (void)cls;
    tsnetkit_close_all_forwards();
}

JNIEXPORT jint JNICALL Java_com_keithxc_tsnetkit_TSNetNative_listenTcp(JNIEnv *env, jclass cls, jint tsPort, jint localPort) {
    (void)env; (void)cls;
    if (tsPort <= 0 || tsPort > 65535 || localPort <= 0 || localPort > 65535) return -1;
    return tsnetkit_listen_tcp((uint16_t)tsPort, "127.0.0.1", (uint16_t)localPort);
}

JNIEXPORT void JNICALL Java_com_keithxc_tsnetkit_TSNetNative_closeTcpListener(JNIEnv *env, jclass cls, jint tsPort) {
    (void)env; (void)cls;
    if (tsPort > 0 && tsPort <= 65535) tsnetkit_close_tcp_listener((uint16_t)tsPort);
}

JNIEXPORT jint JNICALL Java_com_keithxc_tsnetkit_TSNetNative_listenUdp(JNIEnv *env, jclass cls, jint tsPort, jint localPort) {
    (void)env; (void)cls;
    if (tsPort <= 0 || tsPort > 65535 || localPort <= 0 || localPort > 65535) return -1;
    return tsnetkit_listen_udp((uint16_t)tsPort, "127.0.0.1", (uint16_t)localPort);
}

JNIEXPORT void JNICALL Java_com_keithxc_tsnetkit_TSNetNative_closeUdpListener(JNIEnv *env, jclass cls, jint tsPort) {
    (void)env; (void)cls;
    if (tsPort > 0 && tsPort <= 65535) tsnetkit_close_udp_listener((uint16_t)tsPort);
}

JNIEXPORT void JNICALL Java_com_keithxc_tsnetkit_TSNetNative_closeAllListeners(JNIEnv *env, jclass cls) {
    (void)env; (void)cls;
    tsnetkit_close_all_listeners();
}

JNIEXPORT jstring JNICALL Java_com_keithxc_tsnetkit_TSNetNative_pingPeerJson(JNIEnv *env, jclass cls, jstring target, jint timeoutMs) {
    (void)cls;
    if (!target) return NULL;
    const char *utf = (*env)->GetStringUTFChars(env, target, NULL);
    if (!utf) return NULL;
    char *raw = tsnetkit_ping_peer_json(utf, (int)timeoutMs);
    (*env)->ReleaseStringUTFChars(env, target, utf);
    return take_c_string(env, raw);
}
