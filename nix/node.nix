# What a Docktrine node needs of NixOS: Docker, SSH, the user Docktrine signs
# in as and, if asked, gVisor. scripts/install-node.sh sets these up itself on
# other distributions. Here it finds /etc/docktrine/nixos-node, leaves them
# alone, and only joins the machine to a Docktrine server.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.docktrine.node;

  # gVisor's release and checksums are pinned in the installer, for every node
  installer = builtins.readFile ../scripts/install-node.sh;
  pinned =
    name:
    let
      line = lib.findFirst (lib.hasPrefix "${name}=\"") null (lib.splitString "\n" installer);
    in
    if line == null then
      throw "scripts/install-node.sh has no ${name}"
    else
      lib.removeSuffix "\"" (lib.removePrefix "${name}=\"" line);

  arch = pkgs.stdenv.hostPlatform.uname.processor;
  gvisorVersion = pinned "GVISOR_VERSION";
  gvisor = pkgs.stdenvNoCC.mkDerivation {
    pname = "gvisor-release";
    version = gvisorVersion;
    src = pkgs.fetchurl {
      url = "https://storage.googleapis.com/gvisor/releases/release/${gvisorVersion}/${arch}/gvisor.tar.zstd";
      sha512 = pinned "GVISOR_SHA512_${arch}";
    };
    nativeBuildInputs = [ pkgs.zstd ];
    # As released: the files find each other by where they are
    dontUnpack = true;
    dontFixup = true;
    installPhase = ''
      mkdir -p $out
      zstd -dcq $src | tar -xf - --no-same-owner -C $out
    '';
  };
in
{
  options.services.docktrine.node = {
    enable = lib.mkEnableOption "what this machine needs to be a Docktrine node. Then join it with the command from Nodes > Add node";

    publicKey = lib.mkOption {
      type = lib.types.nullOr lib.types.singleLineStr;
      default = null;
      example = "ssh-ed25519 AAAA... docktrine";
      description = ''
        Docktrine's SSH public key (data/ssh/id_ed25519.pub on the gateway, or
        the .pub of the key you gave it in deploy/ssh).
        Only needed where sshd ignores ~/.ssh/authorized_keys, which is where
        joining puts it (services.openssh.authorizedKeysInHomedir = false).
      '';
    };

    gvisor.enable = lib.mkEnableOption "gVisor, for apps with `sandbox: gvisor`";
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion =
          !cfg.gvisor.enable
          || lib.elem arch [
            "x86_64"
            "aarch64"
          ];
        message = "services.docktrine.node.gvisor: gVisor doesn't run on ${arch}.";
      }
      {
        assertion = config.services.openssh.authorizedKeysInHomedir || cfg.publicKey != null;
        message = "services.docktrine.node: joining puts Docktrine's key in the user's ~/.ssh/authorized_keys, which services.openssh.authorizedKeysInHomedir = false ignores. Set services.docktrine.node.publicKey to that key too.";
      }
    ];

    warnings =
      lib.optional (config.networking.nftables.enable && config.networking.nftables.flushRuleset)
        "services.docktrine.node: networking.nftables.flushRuleset removes Docker's rules too each time nftables reloads, and containers lose their network until Docker restarts. Set it to false, and put your own rules in networking.nftables.tables.";

    virtualisation.docker = {
      enable = true;
      # The WireGuard agent is a container: with Docker only started on demand,
      # Docktrine couldn't reach the node after a reboot to demand it
      enableOnBoot = true;
      # As on other distributions. NixOS's journald refuses options that
      # compose files set for this one, such as max-size
      logDriver = lib.mkDefault "json-file";
      daemon.settings = lib.mkIf cfg.gvisor.enable {
        runtimes.runsc.path = "${gvisor}/runsc";
      };
    };

    services.openssh.enable = true;

    # The name is Docktrine's (JoinSSHUser). In the docker group, which can do
    # anything root can.
    users.users.docktrine = {
      isSystemUser = true;
      group = "docktrine";
      extraGroups = [ "docker" ];
      home = "/home/docktrine";
      createHome = true;
      useDefaultShell = true;
      description = "Docktrine";
      # Docktrine signs in often. Without this, each time starts and stops the
      # user's service manager, and a switch that meets one stopping fails.
      linger = true;
      openssh.authorizedKeys.keys = lib.optional (cfg.publicKey != null) cfg.publicKey;
    };
    users.groups.docktrine = { };

    # On Docktrine's WireGuard network, SSH comes through the tunnel: this
    # keeps it open there with services.openssh.openFirewall off
    networking.firewall.interfaces.wg0.allowedTCPPorts = config.services.openssh.ports;

    # The agent runs in a container, which can't load it
    boot.kernelModules = [ "wireguard" ];

    # Read by scripts/install-node.sh
    environment.etc."docktrine/nixos-node".text = ''
      gvisor=${lib.optionalString cfg.gvisor.enable gvisorVersion}
      ssh=${
        lib.optionalString (
          config.networking.firewall.enable && !config.services.openssh.openFirewall
        ) "closed"
      }
    '';
  };
}
