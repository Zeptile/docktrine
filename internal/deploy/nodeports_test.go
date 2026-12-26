package deploy

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/nodeports"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
)

func TestPortsContainer(t *testing.T) {
	c := func(name string, labels map[string]string) container.Summary {
		return container.Summary{Names: []string{"/" + name}, Labels: labels}
	}
	app := c("shop-1", map[string]string{LabelApp: "shop", LabelEnv: "prod"})
	app.Ports = []container.Port{{PrivatePort: 80, PublicPort: 8080, Type: "tcp"}, {PrivatePort: 81, Type: "tcp"}}
	app.NetworkSettings = &container.NetworkSettingsSummary{Networks: map[string]*network.EndpointSettings{
		"shop": {IPAddress: "172.20.0.2", GlobalIPv6Address: "fd00::2", MacAddress: "7e:ca:1b:85:c4:b8"}}}
	got := portsContainer(app)
	if got.Own || got.Environment == nil || got.Environment.String() != "shop/prod" ||
		!reflect.DeepEqual(got.Published, []wgnet.Port{{Protocol: "tcp", Port: 8080}}) ||
		!reflect.DeepEqual(got.Addresses, []string{"172.20.0.2", "fd00::2", "fe80::7cca:1bff:fe85:c4b8"}) {
		t.Errorf("app: %+v", got)
	}
	for _, tt := range []struct {
		c   container.Summary
		own bool
	}{
		{c("docktrine", nil), true},
		{c("docktrine-ingress", map[string]string{LabelRole: "ingress"}), true},
		{c("shop-setup", map[string]string{LabelApp: "shop", LabelRole: "setup"}), false},
		{c("by-hand", nil), false},
		// The name alone doesn't make an app Docktrine's
		{c("docktrine-lb", map[string]string{LabelApp: "docktrine-lb"}), false},
	} {
		if got := portsContainer(tt.c); got.Own != tt.own || got.Environment != nil {
			t.Errorf("%s: %+v", tt.c.Names[0], got)
		}
	}
}

// TestNodePorts has containers on a throwaway node open its ports every way
// there is, and checks that the report has what the node answered and
// nothing else. wg/node-ports-test.sh starts the node.
func TestNodePorts(t *testing.T) {
	host, image := os.Getenv("DOCKTRINE_NODEPORTS_TEST_HOST"), os.Getenv("DOCKTRINE_NODEPORTS_TEST_IMAGE")
	if host == "" {
		t.Skip("run by wg/node-ports-test.sh")
	}
	ctx := context.Background()
	d := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", append([]string{"-H", host}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	const busybox = "busybox:1.37"
	onHost := func(args ...string) string {
		return d(append([]string{"run", "--rm", "--network", "host", "--cap-add", "NET_ADMIN", "--entrypoint", args[0], image}, args[1:]...)...)
	}
	run := func(name, net, app string, more ...string) {
		args := []string{"run", "-d", "--name", name, "--network", net}
		if app != "" {
			args = append(args, "--label", LabelApp+"="+app, "--label", LabelEnv+"=prod")
		}
		d(append(args, more...)...)
	}
	d("network", "create", "--ipv6", "--subnet", "172.30.1.0/24", "--subnet", "fd30:1::/64", "one")
	// A bridge with a name of its own
	d("network", "create", "--subnet", "172.30.2.0/24", "-o", "com.docker.network.bridge.name=named0", "two")

	// The node's own: a web server, one its firewall closes, and a udp port
	run("exporter", "host", "", busybox, "httpd", "-f", "-p", "9100")
	run("closed", "host", "", busybox, "httpd", "-f", "-p", "9300")
	run("statsd", "host", "", busybox, "udpsvd", "0.0.0.0", "8125", "cat")
	run("stream", "host", "", busybox, "nc", "-l", "-l", "-p", "9200", "-e", "cat")
	run("local", "host", "", busybox, "httpd", "-f", "-p", "127.0.0.1:9400")
	onHost("iptables-nft", "-I", "INPUT", "-p", "tcp", "--dport", "9300", "-j", "DROP")
	run("web-one", "one", "web", "-p", "8081:80", busybox, "httpd", "-f", "-p", "80")
	run("web-two", "two", "web2", "-p", "8082:80", busybox, "httpd", "-f", "-p", "80")

	node := strings.Fields(onHost("ip", "-4", "-o", "route", "get", "1.1.1.1"))
	ip := node[slices.Index(node, "src")+1]
	bridge := "br-" + d("network", "inspect", "-f", "{{.Id}}", "one")[:12]
	link := strings.Fields(onHost("ip", "-6", "-o", "addr", "show", "dev", bridge, "scope", "link"))
	ll, _, _ := strings.Cut(link[slices.Index(link, "inet6")+1], "/")

	// Opened before the sample, and in use during it
	run("old-conn", "two", "stream", busybox, "sh", "-c", "while echo x; do sleep 1; done | nc "+ip+" 9200")
	get := func(urls ...string) string {
		s := "while true; do "
		for _, u := range urls {
			s += "wget -T1 -q -O- 'http://" + u + "/' >/dev/null 2>&1; "
		}
		return s + "echo x | nc -u -w1 " + ip + " 8125; echo x | nc -u -w1 " + ip + " 8126; done"
	}
	run("shop", "one", "shop", busybox, "sh", "-c", get(ip+":9100", ip+":8081", ip+":8082", ip+":9300", ip+":9400",
		ip+":9999", "172.30.1.1:9100", "[fd30:1::1]:9100", "["+ll+"%eth0]:9100", "web-one"))
	// Not a container's: the node with itself, over an interface without a kind
	run("loopback", "host", "", busybox, "sh", "-c", get("127.0.0.1:9100"))
	run("by-hand", "bridge", "", busybox, "sh", "-c", get(ip+":9100"))
	time.Sleep(3 * time.Second)

	server := &database.Server{Name: "test", Host: host}
	in := nodeports.Input{Node: "test", Seconds: 10}
	var err error
	if in.Before, err = RunningContainers(ctx, server); err != nil {
		t.Fatal(err)
	}
	out := d("run", "--rm", "--network", "host", "--cap-add", "NET_ADMIN", image, "sample", "10")
	var sample wgnet.Sample
	if err := json.Unmarshal([]byte(out), &sample); err != nil || sample.Node == nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	in.Flows = sample.Node
	if in.After, err = RunningContainers(ctx, server); err != nil {
		t.Fatal(err)
	}
	report := nodeports.Build(in)
	got := []string{}
	for _, c := range report.Connections {
		who := "-"
		if c.Environment != nil {
			who = c.Environment.String()
		}
		s := strings.Join([]string{who, strings.Join(c.Containers, "+") + c.Client, wgnet.Port{Protocol: c.Protocol, Port: c.Port}.String(),
			strings.Join(c.Addresses, "+"), c.PublishedBy}, " ")
		got = append(got, strings.TrimSpace(s))
	}
	addrs := []string{ip, "172.30.1.1", "fd30:1::1", ll}
	slices.Sort(addrs)
	want := []string{
		"shop/prod shop tcp/8081 " + ip + " web-one",
		"shop/prod shop udp/8125 " + ip,
		"shop/prod shop tcp/9100 " + strings.Join(addrs, "+"),
		"stream/prod old-conn tcp/9200 " + ip,
		"- by-hand udp/8125 " + ip,
		"- by-hand tcp/9100 " + ip,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("connections:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	t.Logf("connections:\n%s\nmanifest: %+v", strings.Join(got, "\n"), report.Manifest)
	if want := []string{"closed", "exporter", "local", "loopback", "statsd", "stream"}; !reflect.DeepEqual(report.HostNetwork, want) {
		t.Errorf("host network: %v", report.HostNetwork)
	}
	// The sample leaves nothing behind
	if tables := onHost("nft", "list", "tables"); strings.Contains(tables, "docktrine_wg") {
		t.Errorf("tables left: %s", tables)
	}
}
