# TSNetKit

Portable, app-agnostic embedded Tailscale (`tsnet`) C99 library and native bindings for iOS, macOS, Linux, Windows, and Android.

## Key Capabilities

- **Userspace Tailscale node (`tsnet`)**: connects to official Tailscale or self-hosted Headscale without consuming the OS VPN slot.
- **Automatic OS VPN auto-yield**: detects an active system-level Tailscale tunnel across Darwin, Linux, Windows, and Android, automatically pausing the embedded node while system VPN is active and resuming when disconnected.
- **Outbound TCP & UDP loopbacks**: reusable local TCP forwarders (`TCP_NODELAY`, half-close EOF) and dedicated per-stream UDP forwarders (`sync.Pool` buffers, tuned socket buffers).
- **Inbound TCP & UDP listeners**: forwards incoming tailnet TCP connections and per-peer NAT-mapped UDP datagrams to local loopback services (mTLS servers, P2P sync, streaming hosts).
- **Live Direct vs DERP route inspection**: reports whether an active connection to a peer is Direct P2P or DERP relayed (including relay region code), supporting both embedded `tsnet` and desktop OS `tailscaled` LocalAPI.
- **Native bindings**:
  - `bindings/apple/`: Objective-C/Swift `TSNetManager` with `getifaddrs()`, `NWPathMonitor`, Keychain storage, and configurable `AlwaysOn` / `ForegroundOnly` lifecycle policy.
  - `bindings/android/`: Kotlin `TSNetManager` + JNI C bridge with `ConnectivityManager` VPN detection and 16 KB page-aligned NDK builds.
  - `bindings/qt/`: Qt 6 `TSNetController` (`QObject`) supporting static linking (Linux/macOS) and dynamic `QLibrary` loading (`tsnetkit.dll` on Windows MSVC/MinGW).

## Licensing

TSNetKit is dual-licensed:

1. **Open Source**: GNU General Public License v3.0 or later (`GPL-3.0-or-later`), see `LICENSE`.
2. **Commercial**: Available directly from the copyright holder (`keithxc`), see `COMMERCIAL_LICENSE.md`.

Upstream third-party dependencies (including `tailscale.com`) retain their respective permissive notices; see `THIRD_PARTY_NOTICES.md`.
