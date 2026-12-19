// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
// App-agnostic Apple wrapper for TSNetKit (Objective-C & Swift compatible).
#import "TSNetManager.h"
#import "tsnetkit_api.h"

#import <Network/Network.h>
#import <Security/Security.h>
#import <arpa/inet.h>
#import <ifaddrs.h>
#import <net/if.h>
#import <netinet/in.h>

NSString *const TSNetManagerDidChangeNotification = @"TSNetManagerDidChangeNotification";

static NSString *const kPrefEnabled = @"tsnetkit.enabled";
static NSString *const kPrefControlURL = @"tsnetkit.controlURL";
static NSString *const kPrefHostname = @"tsnetkit.hostname";
static NSString *const kKeychainAccount = @"tsnetkit.pendingAuthKey";

@interface TSNetSystemTailscaleInfo ()
@property(nonatomic, readwrite) BOOL active;
@property(nonatomic, readwrite, copy, nullable) NSString *interfaceName;
@property(nonatomic, readwrite, copy, nullable) NSString *ipv4;
@property(nonatomic, readwrite, copy, nullable) NSString *ipv6;
@property(nonatomic, readwrite, copy, nullable) NSString *reason;
@end
@implementation TSNetSystemTailscaleInfo @end

@interface TSNetPeer ()
@property(nonatomic, readwrite, copy) NSString *peerID;
@property(nonatomic, readwrite, copy) NSString *name;
@property(nonatomic, readwrite, copy) NSString *dnsName;
@property(nonatomic, readwrite, copy) NSString *ip;
@property(nonatomic, readwrite, copy) NSArray<NSString *> *ips;
@property(nonatomic, readwrite, copy, nullable) NSString *os;
@property(nonatomic, readwrite) BOOL online;
@property(nonatomic, readwrite) BOOL active;
@property(nonatomic, readwrite) BOOL direct;
@property(nonatomic, readwrite, copy, nullable) NSString *curAddr;
@property(nonatomic, readwrite, copy, nullable) NSString *relay;
@end
@implementation TSNetPeer @end

@interface TSNetPeerRoute ()
@property(nonatomic, readwrite) BOOL found;
@property(nonatomic, readwrite, copy) NSString *source;
@property(nonatomic, readwrite, copy, nullable) NSString *peerIP;
@property(nonatomic, readwrite, copy, nullable) NSString *peerName;
@property(nonatomic, readwrite) BOOL online;
@property(nonatomic, readwrite) BOOL active;
@property(nonatomic, readwrite) BOOL direct;
@property(nonatomic, readwrite, copy, nullable) NSString *endpoint;
@property(nonatomic, readwrite, copy, nullable) NSString *relay;
@property(nonatomic, readwrite, copy) NSString *label;
@end
@implementation TSNetPeerRoute @end

@interface TSNetPingResult ()
@property(nonatomic, readwrite) BOOL ok;
@property(nonatomic, readwrite) BOOL direct;
@property(nonatomic, readwrite, copy, nullable) NSString *endpoint;
@property(nonatomic, readwrite, copy, nullable) NSString *derpRegion;
@property(nonatomic, readwrite) double latencyMs;
@property(nonatomic, readwrite, copy, nullable) NSString *errorMessage;
@end
@implementation TSNetPingResult @end

@interface TSNetStatus ()
@property(nonatomic, readwrite) TSNetEffectiveState effectiveState;
@property(nonatomic, readwrite, copy) NSString *backendState;
@property(nonatomic, readwrite, copy, nullable) NSString *selfIP;
@property(nonatomic, readwrite, copy, nullable) NSString *selfIPv6;
@property(nonatomic, readwrite, copy, nullable) NSString *selfName;
@property(nonatomic, readwrite, copy, nullable) NSString *tailnet;
@property(nonatomic, readwrite, copy, nullable) NSString *controlURL;
@property(nonatomic, readwrite, copy, nullable) NSString *authURL;
@property(nonatomic, readwrite, copy, nullable) NSString *lastError;
@property(nonatomic, readwrite, strong) TSNetSystemTailscaleInfo *systemTailscale;
@property(nonatomic, readwrite, copy) NSArray<TSNetPeer *> *peers;
@end
@implementation TSNetStatus @end

static BOOL isTunnelIfaceName(const char *name) {
    if (!name) return NO;
    return strncasecmp(name, "utun", 4) == 0 ||
           strncasecmp(name, "tailscale", 9) == 0 ||
           strncasecmp(name, "tun", 3) == 0 ||
           strncasecmp(name, "wg", 2) == 0;
}

static BOOL isTailscaleIPv6(const struct in6_addr *addr) {
    const uint8_t *b = addr->s6_addr;
    return b[0] == 0xfd && b[1] == 0x7a && b[2] == 0x11 && b[3] == 0x5c && b[4] == 0xa1 && b[5] == 0xe0;
}

static BOOL isTailscaleCGNATv4(const struct in_addr *addr) {
    uint32_t ip = ntohl(addr->s_addr);
    if (ip == 0x64646464u) return NO;
    return (ip & 0xFFC00000u) == 0x64400000u;
}

static NSString *sanitizeSlug(NSString *raw, NSString *fallback) {
    NSString *lower = (raw ?: @"").lowercaseString;
    NSMutableString *clean = [NSMutableString string];
    for (NSUInteger i = 0; i < lower.length; i++) {
        unichar c = [lower characterAtIndex:i];
        if ((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
            [clean appendFormat:@"%c", (char)c];
        } else if (c == ' ' || c == '_' || c == '.') {
            [clean appendString:@"-"];
        }
    }
    NSString *trimmed = [clean stringByTrimmingCharactersInSet:[NSCharacterSet characterSetWithCharactersInString:@"-"]];
    return trimmed.length ? trimmed : fallback;
}

static NSString *defaultDeviceHostname(void) {
    NSString *appSlug = sanitizeSlug(NSBundle.mainBundle.infoDictionary[@"CFBundleName"], @"app");
#if TARGET_OS_IPHONE
    NSString *devSlug = sanitizeSlug(UIDevice.currentDevice.name, @"ios");
#else
    NSString *devSlug = sanitizeSlug(NSHost.currentHost.localizedName, @"mac");
#endif
    NSString *prefix = [appSlug stringByAppendingString:@"-"];
    NSString *joined = [devSlug hasPrefix:prefix] ? devSlug : [prefix stringByAppendingString:devSlug];
    return joined.length > 48 ? [joined substringToIndex:48] : joined;
}

static NSString *keychainService(void) {
    NSString *bid = NSBundle.mainBundle.bundleIdentifier;
    return bid.length ? [bid stringByAppendingString:@".tsnetkit"] : @"com.keithxc.tsnetkit";
}

static void saveKeychainAuthKey(NSString * _Nullable authKey) {
    NSDictionary *query = @{
        (__bridge id)kSecClass: (__bridge id)kSecClassGenericPassword,
        (__bridge id)kSecAttrService: keychainService(),
        (__bridge id)kSecAttrAccount: kKeychainAccount,
    };
    SecItemDelete((__bridge CFDictionaryRef)query);
    if (!authKey.length) return;
    NSMutableDictionary *item = [query mutableCopy];
    item[(__bridge id)kSecValueData] = [authKey dataUsingEncoding:NSUTF8StringEncoding];
    item[(__bridge id)kSecAttrAccessible] = (__bridge id)kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly;
    SecItemAdd((__bridge CFDictionaryRef)item, NULL);
}

static NSString * _Nullable loadKeychainAuthKey(void) {
    NSDictionary *query = @{
        (__bridge id)kSecClass: (__bridge id)kSecClassGenericPassword,
        (__bridge id)kSecAttrService: keychainService(),
        (__bridge id)kSecAttrAccount: kKeychainAccount,
        (__bridge id)kSecReturnData: @YES,
        (__bridge id)kSecMatchLimit: (__bridge id)kSecMatchLimitOne,
    };
    CFTypeRef result = NULL;
    if (SecItemCopyMatching((__bridge CFDictionaryRef)query, &result) != errSecSuccess || !result) return nil;
    NSData *data = CFBridgingRelease(result);
    return data.length ? [[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding] : nil;
}

static NSString *tsStateDirectory(void) {
    NSURL *appSupport = [NSFileManager.defaultManager URLsForDirectory:NSApplicationSupportDirectory
                                                             inDomains:NSUserDomainMask].firstObject;
    NSString *bid = NSBundle.mainBundle.bundleIdentifier ?: @"tsnetkit";
    NSURL *dir = [[appSupport URLByAppendingPathComponent:bid isDirectory:YES]
                  URLByAppendingPathComponent:@"tsnetkit-state" isDirectory:YES];
    NSMutableDictionary *attrs = [@{NSFilePosixPermissions: @(0700)} mutableCopy];
#if TARGET_OS_IPHONE
    attrs[NSFileProtectionKey] = NSFileProtectionCompleteUntilFirstUserAuthentication;
#endif
    [NSFileManager.defaultManager createDirectoryAtURL:dir withIntermediateDirectories:YES attributes:attrs error:nil];
    [dir setResourceValue:@YES forKey:NSURLIsExcludedFromBackupKey error:nil];
    return dir.path;
}

static NSString * _Nullable nonEmptyString(id value) {
    if (![value isKindOfClass:NSString.class]) return nil;
    return ((NSString *)value).length ? (NSString *)value : nil;
}

static NSDictionary * _Nullable decodeJSONCString(char *raw) {
    if (!raw) return nil;
    NSData *data = [NSData dataWithBytes:raw length:strlen(raw)];
    tsnetkit_free(raw);
    id obj = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
    return [obj isKindOfClass:NSDictionary.class] ? obj : nil;
}

static void tsnetGoCallback(void *ctx) {
    TSNetManager *manager = (__bridge TSNetManager *)ctx;
    [manager performSelector:@selector(handleGoStateChange)];
}

@implementation TSNetManager {
    dispatch_queue_t _queue;
    nw_path_monitor_t _pathMonitor;
    NSLock *_statusLock;
    TSNetStatus *_cachedStatus;
    BOOL _bootstrapped;
    BOOL _engineStarted;
    BOOL _suspendedForBackground;
    BOOL _pendingReset;
    NSString *_pendingAuthKey;
    NSString *_lastStartError;
}

+ (instancetype)shared {
    static TSNetManager *instance;
    static dispatch_once_t once;
    dispatch_once(&once, ^{ instance = [[self alloc] init]; });
    return instance;
}

- (instancetype)init {
    if ((self = [super init])) {
        _queue = dispatch_queue_create("com.keithxc.tsnetkit.manager", DISPATCH_QUEUE_SERIAL);
        _statusLock = [NSLock new];
        TSNetStatus *initial = [TSNetStatus new];
        initial.effectiveState = TSNetEffectiveStateDisabled;
        initial.backendState = @"Stopped";
        initial.systemTailscale = [TSNetManager detectSystemTailscale];
        initial.peers = @[];
        _cachedStatus = initial;
    }
    return self;
}

+ (TSNetSystemTailscaleInfo *)detectSystemTailscale {
    struct ifaddrs *ifap = NULL;
    TSNetSystemTailscaleInfo *result = [TSNetSystemTailscaleInfo new];
    if (getifaddrs(&ifap) != 0 || !ifap) return result;

    NSMutableDictionary<NSString *, NSMutableDictionary *> *tunnels = [NSMutableDictionary dictionary];
    for (struct ifaddrs *ifa = ifap; ifa != NULL; ifa = ifa->ifa_next) {
        if (!ifa->ifa_name || !ifa->ifa_addr) continue;
        unsigned int flags = ifa->ifa_flags;
        if (!(flags & IFF_UP) || !(flags & IFF_RUNNING) || (flags & IFF_LOOPBACK)) continue;
        if (!isTunnelIfaceName(ifa->ifa_name)) continue;

        NSString *name = [NSString stringWithUTF8String:ifa->ifa_name];
        NSMutableDictionary *entry = tunnels[name] ?: (tunnels[name] = [NSMutableDictionary dictionary]);
        entry[@"p2p"] = @((flags & IFF_POINTOPOINT) != 0);
        int family = ifa->ifa_addr->sa_family;
        if (family == AF_INET6) {
            const struct sockaddr_in6 *sin6 = (const struct sockaddr_in6 *)ifa->ifa_addr;
            if (isTailscaleIPv6(&sin6->sin6_addr)) {
                char buf[INET6_ADDRSTRLEN] = {0};
                if (inet_ntop(AF_INET6, &sin6->sin6_addr, buf, sizeof buf)) entry[@"v6"] = [NSString stringWithUTF8String:buf];
            }
        } else if (family == AF_INET) {
            const struct sockaddr_in *sin4 = (const struct sockaddr_in *)ifa->ifa_addr;
            if (isTailscaleCGNATv4(&sin4->sin_addr)) {
                char buf[INET_ADDRSTRLEN] = {0};
                if (inet_ntop(AF_INET, &sin4->sin_addr, buf, sizeof buf)) entry[@"v4"] = [NSString stringWithUTF8String:buf];
            }
        }
    }
    freeifaddrs(ifap);

    NSArray<NSString *> *sorted = [tunnels.allKeys sortedArrayUsingSelector:@selector(compare:)];
    for (NSString *name in sorted) {
        NSDictionary *entry = tunnels[name];
        if (entry[@"v6"]) {
            result.active = YES; result.interfaceName = name;
            result.ipv4 = entry[@"v4"]; result.ipv6 = entry[@"v6"];
            result.reason = @"tailscale-ula-ipv6";
            return result;
        }
    }
    for (NSString *name in sorted) {
        NSDictionary *entry = tunnels[name];
        if (entry[@"v4"] && ([entry[@"p2p"] boolValue] || [name.lowercaseString hasPrefix:@"tailscale"])) {
            result.active = YES; result.interfaceName = name;
            result.ipv4 = entry[@"v4"]; result.reason = @"tailscale-cgnat-utun";
            return result;
        }
    }
    return result;
}

- (BOOL)enabled { return [NSUserDefaults.standardUserDefaults boolForKey:kPrefEnabled]; }
- (NSString *)controlURL { return [NSUserDefaults.standardUserDefaults stringForKey:kPrefControlURL] ?: @""; }
- (NSString *)hostname {
    NSString *saved = [NSUserDefaults.standardUserDefaults stringForKey:kPrefHostname];
    return saved.length ? saved : defaultDeviceHostname();
}
- (TSNetStatus *)status {
    [_statusLock lock]; TSNetStatus *snap = _cachedStatus; [_statusLock unlock];
    return snap;
}

- (void)bootstrap {
    dispatch_async(_queue, ^{
        if (self->_bootstrapped) return;
        self->_bootstrapped = YES;
        self->_pendingAuthKey = loadKeychainAuthKey();
        tsnetkit_set_callback(tsnetGoCallback, (__bridge void *)self);

        self->_pathMonitor = nw_path_monitor_create();
        nw_path_monitor_set_queue(self->_pathMonitor, self->_queue);
        __weak TSNetManager *weakSelf = self;
        nw_path_monitor_set_update_handler(self->_pathMonitor, ^(nw_path_t path) {
            (void)path;
            [weakSelf reconcileLockedWithNetworkEvent:YES];
        });
        nw_path_monitor_start(self->_pathMonitor);

#if TARGET_OS_IPHONE
        [NSNotificationCenter.defaultCenter addObserver:self selector:@selector(appDidBecomeActive:)
                                                   name:UIApplicationDidBecomeActiveNotification object:nil];
        [NSNotificationCenter.defaultCenter addObserver:self selector:@selector(appDidEnterBackground:)
                                                   name:UIApplicationDidEnterBackgroundNotification object:nil];
#endif
        [self reconcileLockedWithNetworkEvent:NO];
    });
}

- (void)appDidBecomeActive:(NSNotification *)note { (void)note; [self resumeFromBackground]; }
- (void)appDidEnterBackground:(NSNotification *)note {
    (void)note;
    if (self.lifecyclePolicy == TSNetLifecyclePolicyForegroundOnly) [self suspendForBackground];
}

- (void)suspendForBackground {
    dispatch_async(_queue, ^{
        self->_suspendedForBackground = YES;
        if (self->_engineStarted) {
            tsnetkit_stop();
            self->_engineStarted = NO;
            [self refreshStatusLocked];
        }
    });
}

- (void)resumeFromBackground {
    dispatch_async(_queue, ^{
        self->_suspendedForBackground = NO;
        [self reconcileLockedWithNetworkEvent:YES];
    });
}

- (void)handleGoStateChange {
    dispatch_async(_queue, ^{ [self refreshStatusLocked]; });
}

- (void)enableWithControlURL:(NSString *)controlURL
                    hostname:(NSString *)hostname
                     authKey:(NSString *)authKey
                  resetState:(BOOL)resetState {
    NSString *trimmedURL = [(controlURL ?: @"") stringByTrimmingCharactersInSet:NSCharacterSet.whitespaceAndNewlineCharacterSet];
    NSString *trimmedHost = [(hostname ?: @"") stringByTrimmingCharactersInSet:NSCharacterSet.whitespaceAndNewlineCharacterSet];
    NSString *trimmedKey = [(authKey ?: @"") stringByTrimmingCharactersInSet:NSCharacterSet.whitespaceAndNewlineCharacterSet];

    NSUserDefaults *defaults = NSUserDefaults.standardUserDefaults;
    [defaults setBool:YES forKey:kPrefEnabled];
    [defaults setObject:trimmedURL forKey:kPrefControlURL];
    if (trimmedHost.length) [defaults setObject:trimmedHost forKey:kPrefHostname];
    else [defaults removeObjectForKey:kPrefHostname];
    if (trimmedKey.length) saveKeychainAuthKey(trimmedKey);
    else if (resetState) saveKeychainAuthKey(nil);

    dispatch_async(_queue, ^{
        if (!self->_bootstrapped) {
            self->_bootstrapped = YES;
            tsnetkit_set_callback(tsnetGoCallback, (__bridge void *)self);
        }
        self->_suspendedForBackground = NO;
        self->_pendingAuthKey = trimmedKey.length ? trimmedKey : loadKeychainAuthKey();
        self->_pendingReset = resetState || trimmedKey.length > 0;
        self->_lastStartError = nil;
        if (self->_engineStarted) { tsnetkit_stop(); self->_engineStarted = NO; }
        [self reconcileLockedWithNetworkEvent:NO];
    });
}

- (void)disable {
    [NSUserDefaults.standardUserDefaults setBool:NO forKey:kPrefEnabled];
    dispatch_async(_queue, ^{
        self->_lastStartError = nil;
        if (self->_engineStarted) { tsnetkit_stop(); self->_engineStarted = NO; }
        [self refreshStatusLocked];
    });
}

- (void)logoutWithCompletion:(void (^)(void))completion {
    [NSUserDefaults.standardUserDefaults setBool:NO forKey:kPrefEnabled];
    saveKeychainAuthKey(nil);
    dispatch_async(_queue, ^{
        self->_pendingAuthKey = nil; self->_pendingReset = NO; self->_lastStartError = nil;
        if (self->_engineStarted) { tsnetkit_logout(); self->_engineStarted = NO; }
        else { [NSFileManager.defaultManager removeItemAtPath:tsStateDirectory() error:nil]; }
        [self refreshStatusLocked];
        if (completion) dispatch_async(dispatch_get_main_queue(), completion);
    });
}

- (void)requestInteractiveLogin {
    dispatch_async(_queue, ^{
        if (self->_engineStarted) { tsnetkit_start_login_interactive(); [self refreshStatusLocked]; }
    });
}

- (void)reconcileNow {
    dispatch_async(_queue, ^{ [self reconcileLockedWithNetworkEvent:YES]; });
}

- (void)reconcileLockedWithNetworkEvent:(BOOL)networkChanged {
    TSNetSystemTailscaleInfo *sys = [TSNetManager detectSystemTailscale];
    if (!self.enabled || _suspendedForBackground || sys.active) {
        if (_engineStarted) { tsnetkit_stop(); _engineStarted = NO; }
        [self refreshStatusLockedWithSystemInfo:sys];
        return;
    }
    if (!_engineStarted) {
        NSDictionary *cfg = @{
            @"stateDir": tsStateDirectory(),
            @"hostname": self.hostname,
            @"controlURL": self.controlURL,
            @"authKey": _pendingAuthKey ?: @"",
            @"ephemeral": @NO,
            @"resetState": @(_pendingReset),
        };
        NSData *json = [NSJSONSerialization dataWithJSONObject:cfg options:0 error:nil];
        NSString *jsonString = json ? [[NSString alloc] initWithData:json encoding:NSUTF8StringEncoding] : @"{}";
        _pendingReset = NO;
        if (tsnetkit_start(jsonString.UTF8String) == 0) {
            _engineStarted = YES; _lastStartError = nil;
        } else {
            char *err = tsnetkit_last_error();
            _lastStartError = err ? [NSString stringWithUTF8String:err] : @"Failed to start embedded Tailscale";
            tsnetkit_free(err);
        }
    } else if (networkChanged) {
        tsnetkit_notify_network_change();
    }
    [self refreshStatusLockedWithSystemInfo:sys];
}

- (void)refreshStatusLocked { [self refreshStatusLockedWithSystemInfo:[TSNetManager detectSystemTailscale]]; }

- (void)refreshStatusLockedWithSystemInfo:(TSNetSystemTailscaleInfo *)sys {
    TSNetStatus *snap = [TSNetStatus new];
    snap.systemTailscale = sys;
    snap.controlURL = self.controlURL;
    snap.peers = @[];

    if (!self.enabled) {
        snap.effectiveState = TSNetEffectiveStateDisabled; snap.backendState = @"Stopped";
    } else if (sys.active) {
        snap.effectiveState = TSNetEffectiveStateSystemTailscaleActive;
        snap.backendState = @"SystemActive"; snap.selfIP = sys.ipv4; snap.selfIPv6 = sys.ipv6;
    } else if (!_engineStarted) {
        snap.effectiveState = _lastStartError.length ? TSNetEffectiveStateError : TSNetEffectiveStateStarting;
        snap.backendState = @"Stopped"; snap.lastError = _lastStartError;
    } else {
        NSDictionary *dict = decodeJSONCString(tsnetkit_status_json());
        NSString *backend = nonEmptyString(dict[@"state"]) ?: @"Starting";
        snap.backendState = backend;
        snap.selfIP = nonEmptyString(dict[@"selfIP"]);
        snap.selfIPv6 = nonEmptyString(dict[@"selfIPv6"]);
        snap.selfName = nonEmptyString(dict[@"selfName"]);
        snap.tailnet = nonEmptyString(dict[@"tailnet"]);
        snap.authURL = nonEmptyString(dict[@"authURL"]);
        snap.lastError = nonEmptyString(dict[@"lastError"]) ?: _lastStartError;

        NSMutableArray<TSNetPeer *> *peers = [NSMutableArray array];
        NSArray *rawPeers = [dict[@"peers"] isKindOfClass:NSArray.class] ? dict[@"peers"] : nil;
        for (id item in rawPeers) {
            if (![item isKindOfClass:NSDictionary.class]) continue;
            NSDictionary *p = item;
            NSString *ip = nonEmptyString(p[@"ip"]);
            if (!ip.length) continue;
            TSNetPeer *peer = [TSNetPeer new];
            peer.peerID = nonEmptyString(p[@"id"]) ?: ip;
            peer.name = nonEmptyString(p[@"name"]) ?: ip;
            peer.dnsName = nonEmptyString(p[@"dnsName"]) ?: peer.name;
            peer.ip = ip;
            peer.ips = [p[@"ips"] isKindOfClass:NSArray.class] ? p[@"ips"] : @[ip];
            peer.os = nonEmptyString(p[@"os"]);
            peer.online = [p[@"online"] boolValue];
            peer.active = [p[@"active"] boolValue];
            peer.direct = [p[@"direct"] boolValue];
            peer.curAddr = nonEmptyString(p[@"curAddr"]);
            peer.relay = nonEmptyString(p[@"relay"]);
            [peers addObject:peer];
        }
        snap.peers = peers;

        if ([backend isEqualToString:@"Running"]) {
            snap.effectiveState = TSNetEffectiveStateRunning;
            if (_pendingAuthKey.length) { _pendingAuthKey = nil; saveKeychainAuthKey(nil); }
        } else if ([backend isEqualToString:@"NeedsLogin"]) {
            snap.effectiveState = TSNetEffectiveStateNeedsLogin;
        } else if ([backend isEqualToString:@"NeedsMachineAuth"]) {
            snap.effectiveState = TSNetEffectiveStateNeedsMachineAuth;
        } else if (snap.lastError.length) {
            snap.effectiveState = TSNetEffectiveStateError;
        } else {
            snap.effectiveState = TSNetEffectiveStateStarting;
        }
    }

    [_statusLock lock]; _cachedStatus = snap; [_statusLock unlock];
    dispatch_async(dispatch_get_main_queue(), ^{
        [NSNotificationCenter.defaultCenter postNotificationName:TSNetManagerDidChangeNotification object:self];
    });
}

- (nullable NSString *)resolvePeerIPForHost:(NSString *)host {
    if (!host.length || self.status.effectiveState != TSNetEffectiveStateRunning) return nil;
    char *resolved = tsnetkit_resolve_peer(host.UTF8String);
    if (!resolved) return nil;
    NSString *ip = [NSString stringWithUTF8String:resolved];
    tsnetkit_free(resolved);
    return ip.length ? ip : nil;
}

- (TSNetPeerRoute *)peerRouteForHost:(NSString *)host {
    TSNetPeerRoute *route = [TSNetPeerRoute new];
    route.source = @"none";
    route.label = @"";
    if (!host.length) return route;
    NSDictionary *dict = decodeJSONCString(tsnetkit_peer_route_json(host.UTF8String));
    if (!dict) return route;
    route.found = [dict[@"found"] boolValue];
    route.source = nonEmptyString(dict[@"source"]) ?: @"none";
    route.peerIP = nonEmptyString(dict[@"peerIp"]);
    route.peerName = nonEmptyString(dict[@"peerName"]);
    route.online = [dict[@"online"] boolValue];
    route.active = [dict[@"active"] boolValue];
    route.direct = [dict[@"direct"] boolValue];
    route.endpoint = nonEmptyString(dict[@"endpoint"]);
    route.relay = nonEmptyString(dict[@"relay"]);
    route.label = nonEmptyString(dict[@"label"]) ?: @"";
    return route;
}

- (BOOL)resolveTCPHost:(NSString *)host port:(uint16_t)port outHost:(NSString **)outHost outPort:(uint16_t *)outPort {
    if (!host.length || !port) return NO;
    NSString *peerIP = [self resolvePeerIPForHost:host];
    if (!peerIP.length) return NO;
    uint16_t localPort = tsnetkit_forward_tcp(peerIP.UTF8String, port);
    if (localPort == 0) return NO;
    if (outHost) *outHost = @"127.0.0.1";
    if (outPort) *outPort = localPort;
    return YES;
}

- (uint16_t)openUDPForwardForHost:(NSString *)host port:(uint16_t)port {
    if (!host.length || !port) return 0;
    NSString *peerIP = [self resolvePeerIPForHost:host];
    return peerIP.length ? tsnetkit_open_udp_forward(peerIP.UTF8String, port) : 0;
}

- (void)closeUDPForwardPort:(uint16_t)localPort { if (localPort) tsnetkit_close_udp_forward(localPort); }
- (void)closeAllForwards { tsnetkit_close_all_forwards(); }

- (BOOL)listenTCPPort:(uint16_t)tsPort localPort:(uint16_t)localPort {
    if (!tsPort || !localPort || self.status.effectiveState != TSNetEffectiveStateRunning) return NO;
    return tsnetkit_listen_tcp(tsPort, "127.0.0.1", localPort) == 0;
}
- (void)closeTCPListenerPort:(uint16_t)tsPort { if (tsPort) tsnetkit_close_tcp_listener(tsPort); }

- (BOOL)listenUDPPort:(uint16_t)tsPort localPort:(uint16_t)localPort {
    if (!tsPort || !localPort || self.status.effectiveState != TSNetEffectiveStateRunning) return NO;
    return tsnetkit_listen_udp(tsPort, "127.0.0.1", localPort) == 0;
}
- (void)closeUDPListenerPort:(uint16_t)tsPort { if (tsPort) tsnetkit_close_udp_listener(tsPort); }
- (void)closeAllListeners { tsnetkit_close_all_listeners(); }

- (void)pingPeer:(NSString *)hostOrIP timeoutMs:(int)timeoutMs completion:(void (^)(TSNetPingResult *))completion {
    if (!completion) return;
    NSString *target = [hostOrIP copy];
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
        NSDictionary *dict = decodeJSONCString(tsnetkit_ping_peer_json(target.UTF8String, timeoutMs > 0 ? timeoutMs : 5000));
        TSNetPingResult *res = [TSNetPingResult new];
        if (dict) {
            res.ok = [dict[@"ok"] boolValue];
            res.direct = [dict[@"direct"] boolValue];
            res.endpoint = nonEmptyString(dict[@"endpoint"]);
            res.derpRegion = nonEmptyString(dict[@"derpRegion"]);
            res.latencyMs = [dict[@"latencyMs"] doubleValue];
            res.errorMessage = nonEmptyString(dict[@"error"]);
        } else {
            res.errorMessage = @"No ping response";
        }
        dispatch_async(dispatch_get_main_queue(), ^{ completion(res); });
    });
}

@end
