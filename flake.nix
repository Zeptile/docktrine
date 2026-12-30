{
  description = "Docktrine nodes on NixOS: https://github.com/Zeptile/docktrine/blob/main/deploy/README.md#nixos";

  # Only for the test below: the module uses the nixpkgs of the machine it's on
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.11";

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
      ];
    in
    {
      nixosModules.node = ./nix/node.nix;
      nixosModules.default = self.nixosModules.node;

      # nix build .#checks.x86_64-linux.node
      checks = nixpkgs.lib.genAttrs systems (system: {
        node = nixpkgs.legacyPackages.${system}.testers.runNixOSTest ./nix/test-node.nix;
      });
    };
}
