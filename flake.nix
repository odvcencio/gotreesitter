{
  description = "Pure-Go tree-sitter runtime and CLI across 200+ languages";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" "x86_64-darwin" "aarch64-darwin" ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      packages = forAllSystems (pkgs: rec {
        gotreesitter = pkgs.stdenv.mkDerivation {
          pname = "gotreesitter";
          version = "1.0.0-rc.3";
          src = self;

          nativeBuildInputs = [ pkgs.go ];

          buildPhase = ''
            runHook preBuild
            export HOME="$TMPDIR"
            export GOCACHE="$TMPDIR/gocache"
            export GOMODCACHE="$TMPDIR/gomodcache"
            export GOWORK=off
            export CGO_ENABLED=0
            export GOPROXY=off
            mkdir -p "$TMPDIR/out"
            go build -mod=readonly -trimpath -ldflags="-s -w" -tags=gotreesitter_no_copyleft \
              -o "$TMPDIR/out/gotreesitter" ./cmd/gotreesitter
            go build -mod=readonly -trimpath -ldflags="-s -w" -tags=gotreesitter_no_copyleft \
              -o "$TMPDIR/out/grammargen" ./cmd/grammargen
            go build -mod=readonly -trimpath -ldflags="-s -w" -tags=gotreesitter_no_copyleft \
              -o "$TMPDIR/out/tsquery" ./cmd/tsquery
            runHook postBuild
          '';

          installPhase = ''
            runHook preInstall
            mkdir -p "$out/bin"
            install -m 0755 "$TMPDIR/out/gotreesitter" "$out/bin/gotreesitter"
            install -m 0755 "$TMPDIR/out/grammargen" "$out/bin/grammargen"
            install -m 0755 "$TMPDIR/out/tsquery" "$out/bin/tsquery"
            runHook postInstall
          '';

          meta = with pkgs.lib; {
            description = "Pure-Go tree-sitter CLI, grammar generator, and typed query codegen";
            homepage = "https://gotreesitter.m31labs.dev";
            license = licenses.mit;
            mainProgram = "gotreesitter";
          };
        };

        default = gotreesitter;
      });

      apps = forAllSystems (pkgs: {
        default = {
          type = "app";
          program = "${self.packages.${pkgs.system}.gotreesitter}/bin/gotreesitter";
        };
        grammargen = {
          type = "app";
          program = "${self.packages.${pkgs.system}.gotreesitter}/bin/grammargen";
        };
        tsquery = {
          type = "app";
          program = "${self.packages.${pkgs.system}.gotreesitter}/bin/tsquery";
        };
      });
    };
}
