# The node module and scripts/install-node.sh in VMs: `gateway` serves the
# script and answers its join as Docktrine does, then signs in to `node` as
# Docktrine would. It has no module itself, so the script must refuse it.
#
#   nix build .#checks.x86_64-linux.node -L     # needs KVM
{ pkgs, lib, ... }:
let
  server = pkgs.writeText "server.py" ''
    import http.server, pathlib, urllib.parse

    key = pathlib.Path("/root/.ssh/id_ed25519.pub").read_text().strip()


    class Handler(http.server.BaseHTTPRequestHandler):
        def answer(self, text):
            self.send_response(200)
            self.end_headers()
            self.wfile.write(text.encode())

        def do_GET(self):
            self.answer(f"name=n1\nssh_user=docktrine\ningress_port=8880\npublic_key={key}\n")

        def do_POST(self):
            body = self.rfile.read(int(self.headers["Content-Length"])).decode()
            report = urllib.parse.parse_qs(body)
            pathlib.Path("/tmp/known_hosts").write_text(
                "".join(f"node {k}\n" for k in report.get("host_key", []))
            )
            self.answer("ok Signed in\njoined n1\n")


    http.server.ThreadingHTTPServer(("", 3000), Handler).serve_forever()
  '';

  # What the script runs to see that gVisor works, as the VMs have no internet
  busybox = pkgs.dockerTools.buildImage {
    name = "busybox";
    tag = "1.37";
    copyToRoot = pkgs.busybox;
  };
in
{
  name = "docktrine-node";

  nodes.gateway = {
    networking.firewall.allowedTCPPorts = [ 3000 ];
    environment.systemPackages = [ pkgs.python3 ];
  };

  nodes.node = {
    imports = [ ./node.nix ];
    services.docktrine.node.enable = true;
    services.docktrine.node.gvisor.enable = true;
    # Test VMs can't switch by default
    system.switch.enable = true;
    specialisation.closed.configuration.services.openssh.openFirewall = false;
    virtualisation.memorySize = 2048;
    virtualisation.diskSize = 4096;
  };

  testScript = ''
    join = "bash ${../scripts/install-node.sh} --url http://gateway:3000 --token dkj_test -y"

    start_all()
    gateway.wait_for_unit("multi-user.target")
    gateway.succeed("mkdir -p /root/.ssh && ssh-keygen -q -t ed25519 -N ''' -f /root/.ssh/id_ed25519")
    gateway.succeed("systemd-run --unit=join-server python3 ${server}")
    gateway.wait_for_open_port(3000)
    node.wait_for_unit("docker.service")
    node.wait_for_unit("sshd.service")
    node.succeed("docker load -i ${busybox}")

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
        node.succeed("/run/current-system/specialisation/closed/bin/switch-to-configuration test")
        gateway.fail(ssh.replace("ssh ", "ssh -o ConnectTimeout=3 ", 1) + "true")
        node.succeed("iptables -S nixos-fw | grep -- '-i wg0 -p tcp -m tcp --dport 22 '")
        node.succeed("/run/booted-system/bin/switch-to-configuration test")
        gateway.succeed(ssh + "docker version")

    with subtest("gVisor alone, and joining again"):
        node.succeed("bash ${../scripts/install-node.sh} --with-gvisor")
        node.succeed(join)
        node.succeed("test $(wc -l </home/docktrine/.ssh/authorized_keys) = 1")
  '';
}
