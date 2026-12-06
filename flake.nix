{
  description = "OpenAI-compatible ASR gateway for DeepSeek ASR";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      packages = forAllSystems (
        pkgs:
        let
          gateway = pkgs.buildGoModule {
            pname = "openai-asr-gateway";
            version = "0.1.0";
            src = ./.;
            vendorHash = null;
            subPackages = [ "cmd/gateway" ];
            nativeBuildInputs = [ pkgs.makeWrapper ];
            ldflags = [
              "-s"
              "-w"
            ];
            postInstall = ''
              wrapProgram $out/bin/gateway --prefix PATH : ${pkgs.lib.makeBinPath [ pkgs.ffmpeg ]}
            '';
            meta = with pkgs.lib; {
              description = "OpenAI-compatible ASR gateway for DeepSeek ASR";
              license = licenses.mit;
              mainProgram = "gateway";
            };
          };
        in
        {
          inherit gateway;
          default = gateway;
        }
      );

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go
            gopls
            gotools
            ffmpeg
            curl
            jq
          ];
          shellHook = ''
            echo "openai-asr-gateway devshell"
            echo "  go test ./..."
            echo "  go build ./cmd/gateway"
            echo "  ffmpeg: $(command -v ffmpeg)"
          '';
        };
      });

      formatter = forAllSystems (pkgs: pkgs.nixfmt-rfc-style);
    };
}
