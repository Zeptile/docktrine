{
  description = "Docktrine's CLI, and nodes on NixOS: https://github.com/Zeptile/docktrine";

  # For the CLI and the test below: the module uses the nixpkgs of the machine
  # it's on. Its Go has to be at least go.mod's
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.11";

  outputs =
    { self, nixpkgs }:
    let
      linux = [
        "x86_64-linux"
        "aarch64-linux"
      ];
      eachOf = nixpkgs.lib.genAttrs;
      day = builtins.match "(.{4})(.{2})(.{2}).*" (self.lastModifiedDate or "");
    in
    {
      # nix run github:Zeptile/docktrine/v0.5.6 -- status
      packages = eachOf (linux ++ [ "aarch64-darwin" ]) (system: rec {
        docktrine = nixpkgs.legacyPackages.${system}.callPackage ./nix/cli.nix {
          commit = builtins.substring 0 7 (self.rev or "");
          date = if self ? rev && day != null then builtins.concatStringsSep "-" day else "";
          dirty = self ? dirtyRev;
        };
        default = docktrine;
      });

      nixosModules.node = ./nix/node.nix;
      nixosModules.default = self.nixosModules.node;

      # nix build .#checks.x86_64-linux.node
      checks = eachOf linux (system: {
        node = nixpkgs.legacyPackages.${system}.testers.runNixOSTest ./nix/test-node.nix;
        cli = self.packages.${system}.docktrine;
      });
    };
}
