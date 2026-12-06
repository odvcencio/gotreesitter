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
        gotreesitter = pkgs.buildGoModule {
          pname = "gotreesitter";
          version = "1.0.0-rc.3";
          src = self;
          vendorHash = null;
          env.CGO_ENABLED = "0";
          tags = [ "gotreesitter_no_copyleft" ];
          subPackages = [
            "cmd/gotreesitter"
            "cmd/grammargen"
            "cmd/tsquery"
          ];
          ldflags = [ "-s" "-w" ];
          doCheck = false;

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
