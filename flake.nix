{
  description = "TSNetKit — Portable embedded Tailscale (tsnet) C99 library and native bindings";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/ddb397fda8b255035d717e1d2b9170f57a8edfc7";

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f (import nixpkgs { inherit system; }));
      tsTags = [
        "ts_omit_logtail" "ts_omit_ssh" "ts_omit_drive" "ts_omit_taildrop" "ts_omit_serve"
        "ts_omit_acme" "ts_omit_aws" "ts_omit_bird" "ts_omit_cloud" "ts_omit_dbus"
        "ts_omit_desktop_sessions" "ts_omit_doctor" "ts_omit_flashappliance" "ts_omit_kube"
        "ts_omit_printer" "ts_omit_qrcodes" "ts_omit_relayserver" "ts_omit_synology"
        "ts_omit_systray" "ts_omit_tap" "ts_omit_tpm" "ts_omit_webclient"
        "ts_omit_advertiseexitnode" "ts_omit_advertiseroutes" "ts_omit_appconnectors"
        "ts_omit_c2n" "ts_omit_capture" "ts_omit_cliconndiag" "ts_omit_clientupdate"
        "ts_omit_completion" "ts_omit_netlog" "ts_omit_outboundproxy" "ts_omit_peerapiserver"
        "ts_omit_portlist" "ts_omit_posture" "ts_omit_resolved" "ts_omit_sdnotify"
        "ts_omit_syslog" "ts_omit_tailnetlock" "ts_omit_useexitnode" "ts_omit_wakeonlan"
      ];
      tagString = builtins.concatStringsSep "," tsTags;
    in {
      packages = forAllSystems (pkgs:
        let
          isDarwin = pkgs.stdenv.hostPlatform.isDarwin;
        in {
          default = pkgs.buildGoModule {
            pname = "tsnetkit";
            version = "0.2.0";
            src = ./.;
            modRoot = "go";
            vendorHash = "sha256-N9cJuwPQXyfYxiy0XBDQ+NldfP6u9NbtOAFfHJZUruY=";
            buildInputs = pkgs.lib.optionals isDarwin [ pkgs.apple-sdk_26 ];
            buildPhase = ''
              runHook preBuild
              go build \
                -buildmode=c-archive \
                -trimpath \
                -tags "${tagString}" \
                -ldflags="-s -w" \
                -o "$TMPDIR/libtsnetkit.a" \
                .
              runHook postBuild
            '';
            doCheck = true;
            checkPhase = ''
              runHook preCheck
              go test -v -tags "${tagString}" ./...
              runHook postCheck
            '';
            installPhase = ''
              runHook preInstall
              mkdir -p "$out/lib" "$out/include" "$out/share/tsnetkit/bindings" "$out/share/tsnetkit/licenses"
              cp "$TMPDIR/libtsnetkit.a" "$out/lib/libtsnetkit.a"
              cp ../include/tsnetkit_api.h "$out/include/tsnetkit_api.h"
              cp -R ../bindings/qt "$out/share/tsnetkit/bindings/qt"
              cp ../LICENSE ../COMMERCIAL_LICENSE.md ../THIRD_PARTY_NOTICES.md "$out/share/tsnetkit/licenses/"
              runHook postInstall
            '';
            meta = with pkgs.lib; {
              description = "Portable embedded Tailscale (tsnet) C99 library and native bindings";
              homepage = "https://github.com/keithxc/tsnetkit";
              license = licenses.gpl3Plus;
              platforms = systems;
            };
          };
        });
    };
}
