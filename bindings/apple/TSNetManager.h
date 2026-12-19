// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
// App-agnostic Apple wrapper for TSNetKit (Objective-C & Swift compatible).
#import <Foundation/Foundation.h>
#if TARGET_OS_IPHONE
#import <UIKit/UIKit.h>
#endif

NS_ASSUME_NONNULL_BEGIN

extern NSString *const TSNetManagerDidChangeNotification;

typedef NS_ENUM(NSInteger, TSNetEffectiveState) {
    TSNetEffectiveStateDisabled = 0,
    TSNetEffectiveStateSystemTailscaleActive = 1,
    TSNetEffectiveStateStarting = 2,
    TSNetEffectiveStateNeedsLogin = 3,
    TSNetEffectiveStateNeedsMachineAuth = 4,
    TSNetEffectiveStateRunning = 5,
    TSNetEffectiveStateError = 6,
};

typedef NS_ENUM(NSInteger, TSNetLifecyclePolicy) {
    TSNetLifecyclePolicyAlwaysOn = 0,
    TSNetLifecyclePolicyForegroundOnly = 1,
};

@interface TSNetSystemTailscaleInfo : NSObject
@property(nonatomic, readonly) BOOL active;
@property(nonatomic, readonly, copy, nullable) NSString *interfaceName;
@property(nonatomic, readonly, copy, nullable) NSString *ipv4;
@property(nonatomic, readonly, copy, nullable) NSString *ipv6;
@property(nonatomic, readonly, copy, nullable) NSString *reason;
@end

@interface TSNetPeer : NSObject
@property(nonatomic, readonly, copy) NSString *peerID;
@property(nonatomic, readonly, copy) NSString *name;
@property(nonatomic, readonly, copy) NSString *dnsName;
@property(nonatomic, readonly, copy) NSString *ip;
@property(nonatomic, readonly, copy) NSArray<NSString *> *ips;
@property(nonatomic, readonly, copy, nullable) NSString *os;
@property(nonatomic, readonly) BOOL online;
@property(nonatomic, readonly) BOOL active;
@property(nonatomic, readonly) BOOL direct;
@property(nonatomic, readonly, copy, nullable) NSString *curAddr;
@property(nonatomic, readonly, copy, nullable) NSString *relay;
@end

@interface TSNetPeerRoute : NSObject
@property(nonatomic, readonly) BOOL found;
@property(nonatomic, readonly, copy) NSString *source; // "embedded" | "system" | "direct" | "none"
@property(nonatomic, readonly, copy, nullable) NSString *peerIP;
@property(nonatomic, readonly, copy, nullable) NSString *peerName;
@property(nonatomic, readonly) BOOL online;
@property(nonatomic, readonly) BOOL active;
@property(nonatomic, readonly) BOOL direct;
@property(nonatomic, readonly, copy, nullable) NSString *endpoint;
@property(nonatomic, readonly, copy, nullable) NSString *relay;
@property(nonatomic, readonly, copy) NSString *label;
@end

@interface TSNetPingResult : NSObject
@property(nonatomic, readonly) BOOL ok;
@property(nonatomic, readonly) BOOL direct;
@property(nonatomic, readonly, copy, nullable) NSString *endpoint;
@property(nonatomic, readonly, copy, nullable) NSString *derpRegion;
@property(nonatomic, readonly) double latencyMs;
@property(nonatomic, readonly, copy, nullable) NSString *errorMessage;
@end

@interface TSNetStatus : NSObject
@property(nonatomic, readonly) TSNetEffectiveState effectiveState;
@property(nonatomic, readonly, copy) NSString *backendState;
@property(nonatomic, readonly, copy, nullable) NSString *selfIP;
@property(nonatomic, readonly, copy, nullable) NSString *selfIPv6;
@property(nonatomic, readonly, copy, nullable) NSString *selfName;
@property(nonatomic, readonly, copy, nullable) NSString *tailnet;
@property(nonatomic, readonly, copy, nullable) NSString *controlURL;
@property(nonatomic, readonly, copy, nullable) NSString *authURL;
@property(nonatomic, readonly, copy, nullable) NSString *lastError;
@property(nonatomic, readonly, strong) TSNetSystemTailscaleInfo *systemTailscale;
@property(nonatomic, readonly, copy) NSArray<TSNetPeer *> *peers;
@end

@interface TSNetManager : NSObject

@property(class, nonatomic, readonly) TSNetManager *shared;
@property(nonatomic) TSNetLifecyclePolicy lifecyclePolicy;

@property(nonatomic, readonly) BOOL enabled;
@property(nonatomic, readonly, copy) NSString *controlURL;
@property(nonatomic, readonly, copy) NSString *hostname;
@property(nonatomic, readonly) TSNetStatus *status;

+ (TSNetSystemTailscaleInfo *)detectSystemTailscale;

- (void)bootstrap;
- (void)suspendForBackground;
- (void)resumeFromBackground;

- (void)enableWithControlURL:(nullable NSString *)controlURL
                    hostname:(nullable NSString *)hostname
                     authKey:(nullable NSString *)authKey
                  resetState:(BOOL)resetState;
- (void)disable;
- (void)logoutWithCompletion:(nullable void (^)(void))completion;
- (void)requestInteractiveLogin;
- (void)reconcileNow;

- (nullable NSString *)resolvePeerIPForHost:(NSString *)host;
- (TSNetPeerRoute *)peerRouteForHost:(NSString *)host;

- (BOOL)resolveTCPHost:(NSString *)host
                  port:(uint16_t)port
               outHost:(NSString * _Nullable * _Nonnull)outHost
               outPort:(uint16_t *)outPort;

- (uint16_t)openUDPForwardForHost:(NSString *)host port:(uint16_t)port;
- (void)closeUDPForwardPort:(uint16_t)localPort;
- (void)closeAllForwards;

- (BOOL)listenTCPPort:(uint16_t)tsPort localPort:(uint16_t)localPort;
- (void)closeTCPListenerPort:(uint16_t)tsPort;
- (BOOL)listenUDPPort:(uint16_t)tsPort localPort:(uint16_t)localPort;
- (void)closeUDPListenerPort:(uint16_t)tsPort;
- (void)closeAllListeners;

- (void)pingPeer:(NSString *)hostOrIP
       timeoutMs:(int)timeoutMs
      completion:(void (^)(TSNetPingResult *result))completion;

@end

NS_ASSUME_NONNULL_END
