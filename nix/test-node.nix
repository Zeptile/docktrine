# The node module and scripts/install-node.sh in VMs: `gateway` serves the
# script and answers its join as Docktrine does, then signs in to `node` as
# Docktrine would. It has no module itself, so the script must refuse it.
#
#   nix build .#checks.x86_64-linux.node -L     # needs KVM
{ pkgs, lib, ... }:
let
  # A key pair that's known before the VMs run, for the module's publicKey
  inherit (import "${pkgs.path}/nixos/tests/ssh-keys.nix" pkgs)
    snakeOilEd25519PrivateKey
    snakeOilEd25519PublicKey
    ;

  # The token says which join it is: dkj_test, dkj_wg over the WireGuard
  # network, or dkj_used, whose node joined already
  server = pkgs.writeText "server.py" ''
    import base64, http.server, json, pathlib, subprocess, urllib.parse

    key = "${snakeOilEd25519PublicKey}"


    def run(*args):
        return subprocess.run(args, capture_output=True, text=True, timeout=60)


    class Handler(http.server.BaseHTTPRequestHandler):
        def answer(self, text):
            self.send_response(200)
            self.end_headers()
            self.wfile.write(text.encode())

        def do_GET(self):
            if self.path.endswith("/dkj_used"):
                self.send_response(410)
                self.end_headers()
                self.wfile.write(f"error=Used\njoined=n1\npublic_key={key}\n".encode())
                return
            text = f"name=n1\nssh_user=docktrine\ningress_port=8880\npublic_key={key}\n"
            if self.path.endswith("/dkj_wg"):
                here = self.request.getsockname()[0]
                text += f"network=1\nnetwork_cidr=10.88.0.0/16\nwg_image=docktrine-wg:test\nwg_endpoint={here}:51820\n"
            self.answer(text)

        # As Docktrine does: the peer, its config, then SSH through the tunnel
        def join_network(self, report):
            run("wg", "set", "wg0", "peer", report["public_key"][0], "allowed-ips", "10.88.0.16/32")
            config = {
                "interface": {"name": "wg0", "address": "10.88.0.16/16", "mtu": 1420},
                "peers": [
                    {
                        "public_key": run("wg", "show", "wg0", "public-key").stdout.strip(),
                        "allowed_ips": ["10.88.0.1/32"],
                        "endpoint": f"{self.request.getsockname()[0]}:51820",
                        "persistent_keepalive": 1,
                    }
                ],
                "firewall": [],
            }
            self.answer("config " + base64.b64encode(json.dumps(config).encode()).decode() + "\n")
            self.wfile.flush()
            ssh = "ssh -o BatchMode=yes -o ConnectTimeout=2 -o UserKnownHostsFile=/tmp/known_hosts docktrine@10.88.0.16 docker version"
            tried = run("sh", "-c", f"for i in $(seq 15); do {ssh} && exit; sleep 1; done; exit 1")
            last = (tried.stderr.strip().splitlines() or ["no answer"])[-1]
            self.wfile.write(b"joined n1\n" if tried.returncode == 0 else f"error {last}\n".encode())

        def do_POST(self):
            body = self.rfile.read(int(self.headers["Content-Length"])).decode()
            report = urllib.parse.parse_qs(body)
            pathlib.Path("/tmp/known_hosts").write_text(
                "".join(f"node,10.88.0.16 {k}\n" for k in report.get("host_key", []))
            )
            if self.path.endswith("/dkj_wg/network"):
                self.join_network(report)
                return
            self.answer("ok Signed in\njoined n1\n")


    http.server.ThreadingHTTPServer(("", 3000), Handler).serve_forever()
  '';

  # What the script runs to see that gVisor works, as the VMs have no internet
  busybox = pkgs.dockerTools.buildImage {
    name = "busybox";
    tag = "1.37";
    copyToRoot = pkgs.busybox;
  };

  # The WireGuard agent, as wg/Dockerfile builds it
  agent = pkgs.buildGoModule {
    name = "docktrine-wg";
    src = lib.fileset.toSource {
      root = ../.;
      fileset = lib.fileset.difference (lib.fileset.unions [
        ../go.mod
        ../go.sum
        ../internal/wgnet
        (lib.fileset.fileFilter (f: f.hasExt "go") ../wg)
      ]) (lib.fileset.unions [
        # Docktrine's side of it
        ../internal/wgnet/connect
        ../internal/wgnet/hub
        ../internal/wgnet/userspace
        (lib.fileset.fileFilter (f: lib.hasSuffix "_test.go" f.name) ../.)
      ]);
    };
    # After changing go.mod or go.sum: the failed build says the right one
    vendorHash = "sha256-1iQGLtuLcXVluCV9EHZEhH3Lu1Gey6X+vJFZWwmYsC0=";
    subPackages = [ "wg" ];
    env.CGO_ENABLED = 0;
    doCheck = false;
    postInstall = "mv $out/bin/wg $out/bin/docktrine-wg";
  };
  agentImage = pkgs.dockerTools.buildLayeredImage {
    name = "docktrine-wg";
    tag = "test";
    contents = [
      agent
      pkgs.busybox
      pkgs.wireguard-tools
      pkgs.iproute2
      pkgs.iptables
      pkgs.nftables
    ];
    config = {
      Env = [ "PATH=/bin:/sbin" ];
      Entrypoint = [ "/bin/docktrine-wg" ];
      Cmd = [ "run" ];
      Volumes."/var/lib/docktrine-wg" = { };
    };
  };
in
{
  name = "docktrine-node";

  nodes.gateway = {
    networking.firewall.allowedTCPPorts = [ 3000 ];
    networking.firewall.allowedUDPPorts = [ 51820 ];
    environment.systemPackages = [
      pkgs.python3
      pkgs.wireguard-tools
    ];
  };

  nodes.node = {
    imports = [ ./node.nix ];
    services.docktrine.node.enable = true;
    services.docktrine.node.gvisor.enable = true;
    # Test VMs can't switch by default
    system.switch.enable = true;
    specialisation.closed.configuration = {
      services.openssh.openFirewall = false;
      # NixOS's own default, which refuses the agent's log options
      virtualisation.docker.logDriver = "journald";
    };
    specialisation.nogvisor.configuration.services.docktrine.node.gvisor.enable = lib.mkForce false;
    specialisation.keys.configuration = {
      services.openssh.authorizedKeysInHomedir = false;
      services.docktrine.node.publicKey = snakeOilEd25519PublicKey;
      services.openssh.hostKeys = [
        {
          type = "ed25519";
          path = "/var/lib/ssh-keys/ssh_host_ed25519_key";
        }
      ];
    };
    virtualisation.memorySize = 2048;
    virtualisation.diskSize = 4096;
  };

  testScript = ''
    script = "bash ${../scripts/install-node.sh} --url http://gateway:3000 -y --token "
    join = script + "dkj_test"


    def switch(to):
        path = "/run/booted-system" + (f"/specialisation/{to}" if to else "")
        node.succeed(path + "/bin/switch-to-configuration test")
        node.wait_for_unit("sshd.service")
        node.wait_for_unit("docker.service")


    start_all()
    gateway.wait_for_unit("multi-user.target")
    gateway.succeed("install -D -m 600 ${snakeOilEd25519PrivateKey} /root/.ssh/id_ed25519")
    gateway.succeed(
        "ip link add wg0 type wireguard",
        "wg genkey > /root/wg.key",
        "wg set wg0 listen-port 51820 private-key /root/wg.key",
        "ip addr add 10.88.0.1/16 dev wg0",
        "ip link set wg0 up",
    )
    gateway.succeed("systemd-run --unit=join-server -p Environment=PATH=/run/current-system/sw/bin python3 ${server}")
    gateway.wait_for_open_port(3000)
    node.wait_for_unit("docker.service")
    node.wait_for_unit("sshd.service")
    node.succeed("docker load -i ${busybox}")
    node.succeed("docker load -i ${agentImage}")
    print("kernel:", node.succeed("uname -v"))

    with subtest("Without the module, it says what to add and changes nothing"):
        status, out = gateway.execute(join + " --with-gvisor 2>&1")
        assert status != 0, out
        assert "services.docktrine.node.enable = true;" in out, out
        assert "services.docktrine.node.gvisor.enable = true;" in out, out
        gateway.fail("id docktrine")

    with subtest("With it, the node joins"):
        out = node.succeed(join + " --with-gvisor 2>&1")
        print(out)
        assert "This machine is now the Docktrine node n1" in out, out
        assert "apps can have sandbox: gvisor here" in out, out

    ssh = "ssh -o BatchMode=yes -o UserKnownHostsFile=/tmp/known_hosts docktrine@node "

    with subtest("Docktrine signs in and reaches Docker"):
        gateway.succeed(ssh + "docker version")
        gateway.succeed(ssh + "docker info --format '{{.Runtimes}}' | grep runsc")
        # How Docker's client, and so Docktrine, talks over SSH
        gateway.succeed(ssh + "docker system dial-stdio </dev/null")

    with subtest("Its service manager doesn't stop with its sessions"):
        node.succeed("loginctl show-user docktrine -p Linger | grep -x Linger=yes")

    with subtest("After a switch, SSH is only open where its owner left it"):
        node.succeed("docker info --format '{{.LoggingDriver}}' | grep -x json-file")
        switch("closed")
        node.succeed("docker info --format '{{.LoggingDriver}}' | grep -x journald")
        gateway.fail(ssh.replace("ssh ", "ssh -o ConnectTimeout=3 ", 1) + "true")
        node.succeed("iptables -S nixos-fw | grep -- '-i wg0 -p tcp -m tcp --dport 22 '")
        out = node.succeed(join + " --firewall-from 192.0.2.1 2>&1")
        assert "--firewall-from does nothing on NixOS" in out, out
        assert "port 22 must be open to it in networking.firewall" in out, out

    with subtest("Over WireGuard, it joins with SSH closed to everyone else"):
        out = node.succeed(script + "dkj_wg 2>&1")
        print(out)
        assert "WireGuard is up" in out, out
        assert "must be open to it" not in out, out
        gateway.succeed(ssh.replace("@node", "@10.88.0.16") + "docker version")
        gateway.fail(ssh.replace("ssh ", "ssh -o ConnectTimeout=3 ", 1) + "true")
        node.succeed("docker inspect -f '{{.HostConfig.LogConfig.Type}}' docktrine-wg | grep -x json-file")

    with subtest("The tunnel is back after switches"):
        switch("")
        gateway.succeed(ssh + "docker version")
        gateway.wait_until_succeeds(ssh.replace("@node", "@10.88.0.16") + "docker version", timeout=60)

    with subtest("A joined node asked for gVisor is told about the module's option"):
        switch("nogvisor")
        status, out = node.execute(script + "dkj_used --with-gvisor 2>&1")
        assert status != 0 and "services.docktrine.node.gvisor.enable = true;" in out, out
        switch("")
        out = node.succeed(script + "dkj_used --with-gvisor 2>&1")
        assert "already joined" in out and "apps can have sandbox: gvisor here" in out, out

    with subtest("Keys elsewhere: the module's publicKey, and sshd's own host keys"):
        switch("keys")
        node.succeed(join)
        gateway.succeed("grep -c . /tmp/known_hosts | grep -x 1")
        gateway.succeed(ssh + "docker version")
        switch("")
        node.succeed(join)

    with subtest("gVisor alone, and joining again"):
        node.succeed("bash ${../scripts/install-node.sh} --with-gvisor")
        node.succeed(join)
        node.succeed("test $(wc -l </home/docktrine/.ssh/authorized_keys) = 1")
  '';
}
