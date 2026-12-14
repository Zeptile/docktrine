package docker

import (
	"encoding/base64"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testHostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl root@node"

func TestSSHURL(t *testing.T) {
	cases := []struct {
		host string
		port int
		want string
	}{
		{"10.0.0.5", 22, "ssh://docktrine@10.0.0.5"},
		{"node.example.com", 2222, "ssh://docktrine@node.example.com:2222"},
		{"2001:db8::1", 22, "ssh://docktrine@[2001:db8::1]"},
		{"2001:db8::1", 2222, "ssh://docktrine@[2001:db8::1]:2222"},
	}
	for _, c := range cases {
		if got := SSHURL("docktrine", c.host, c.port); got != c.want {
			t.Errorf("SSHURL(%q, %d) = %q, want %q", c.host, c.port, got, c.want)
		}
	}
}

func TestTrustHostKeys(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir()) // no user key: Docktrine makes its own
	if err := SetupSSH(dir); err != nil {
		t.Fatal(err)
	}
	pub, err := GatewayPublicKey()
	if err != nil || !strings.HasPrefix(pub, "ssh-ed25519 ") {
		t.Fatalf("GatewayPublicKey() = %q, %v", pub, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ssh", "id_ed25519")); err != nil {
		t.Fatalf("no private key: %v", err)
	}

	known := filepath.Join(dir, "ssh", "known_hosts")
	if err := os.WriteFile(known, []byte("other.example ssh-ed25519 AAAA\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := TrustHostKeys("10.0.0.5", 2222, []string{testHostKey}); err != nil {
		t.Fatal(err)
	}
	// Replacing, not adding
	if err := TrustHostKeys("10.0.0.5", 2222, []string{testHostKey}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(known)
	if got := strings.Count(string(data), "[10.0.0.5]:2222 ssh-ed25519 "); got != 1 {
		t.Fatalf("want one entry for the node, got %d:\n%s", got, data)
	}
	if strings.Contains(string(data), "root@node") {
		t.Errorf("the key's comment should be dropped:\n%s", data)
	}
	if !strings.Contains(string(data), "other.example") {
		t.Errorf("other hosts must be kept:\n%s", data)
	}

	if err := TrustHostKeys("10.0.0.5", 2222, nil); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(known)
	if strings.Contains(string(data), "10.0.0.5") {
		t.Errorf("forgetting should remove the node:\n%s", data)
	}

	if err := TrustHostKeys("10.0.0.5", 22, []string{"not a key"}); err == nil {
		t.Error("an invalid key should be refused")
	}

	// The key survives a restart
	again, _ := GatewayPublicKey()
	if err := SetupSSH(dir); err != nil {
		t.Fatal(err)
	}
	if after, _ := GatewayPublicKey(); after != again {
		t.Errorf("key changed across setups: %q != %q", after, again)
	}
}

func TestSetupSSHPrefersUserKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, ".ssh"), 0700)
	os.WriteFile(filepath.Join(home, ".ssh", "id_ed25519"), []byte("private"), 0600)
	os.WriteFile(filepath.Join(home, ".ssh", "id_ed25519.pub"), []byte(testHostKey+"\n"), 0644)

	dir := t.TempDir()
	if err := SetupSSH(dir); err != nil {
		t.Fatal(err)
	}
	if pub, _ := GatewayPublicKey(); pub != testHostKey {
		t.Errorf("GatewayPublicKey() = %q, want the key in ~/.ssh", pub)
	}
	if _, err := os.Stat(filepath.Join(dir, "ssh", "id_ed25519")); err == nil {
		t.Error("no key should be generated when ~/.ssh has one")
	}
}

// OpenSSH 10 offers key types Go's ssh package can't parse; they're kept
// for the system ssh, and only a broken key is dropped.
func TestTrustHostKeysUnknownTypes(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	if err := SetupSSH(dir); err != nil {
		t.Fatal(err)
	}
	typ := "ssh-mldsa44-ed25519"
	blob := make([]byte, 4, 64)
	binary.BigEndian.PutUint32(blob, uint32(len(typ)))
	blob = append(append(blob, typ...), make([]byte, 40)...)
	pq := typ + " " + base64.StdEncoding.EncodeToString(blob) + " root@node"
	mismatched := "ssh-rsa " + base64.StdEncoding.EncodeToString(blob)

	if err := TrustHostKeys("node", 22, []string{pq, mismatched, "garbage", testHostKey}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "ssh", "known_hosts"))
	for _, want := range []string{"node " + typ + " ", "node ssh-ed25519 "} {
		if !strings.Contains(string(data), want) {
			t.Errorf("missing %q in:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "ssh-rsa") || strings.Count(string(data), "\n") != 2 {
		t.Errorf("broken keys should be dropped:\n%s", data)
	}

	if err := TrustHostKeys("node", 22, []string{"garbage", mismatched}); err == nil {
		t.Error("want an error when no key is usable")
	}
}

// ssh -G prints the settings ssh would use for a host, so the real ssh
// checks the wrapper's config.
func TestSetNetworkHosts(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0700); err != nil {
		t.Fatal(err)
	}
	// The user's own settings must still apply to other hosts
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Host old.example\n\tPort 2200\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SetupSSH(dir); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(dir, "ssh", "bin", "ssh")
	settings := func(host string) string {
		out, err := exec.Command(wrapper, "-G", host).CombinedOutput()
		if err != nil {
			t.Fatalf("ssh -G %s: %v\n%s", host, err, out)
		}
		return string(out)
	}
	proxy := "'/app/docktrine-api' net-dial --socket '/app/data/ssh/net.sock' %h %p"

	if err := SetNetworkHosts([]string{"10.88.0.16", "10.88.0.17"}, proxy); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"10.88.0.16", "10.88.0.17"} {
		if s := settings(h); !strings.Contains(s, "proxycommand '/app/docktrine-api' net-dial --socket '/app/data/ssh/net.sock' %h %p") {
			t.Errorf("%s doesn't go through net-dial:\n%s", h, s)
		}
	}
	other := settings("old.example")
	if strings.Contains(other, "proxycommand") || !strings.Contains(other, "port 2200") {
		t.Errorf("another host changed:\n%s", other)
	}
	if s := settings("10.88.0.18"); strings.Contains(s, "proxycommand") {
		t.Errorf("an address that isn't a member goes through net-dial:\n%s", s)
	}

	// No hosts: the wrapper is back as it was and the config is gone
	if err := SetNetworkHosts(nil, proxy); err != nil {
		t.Fatal(err)
	}
	if s := settings("10.88.0.16"); strings.Contains(s, "proxycommand") {
		t.Errorf("still proxied with no hosts:\n%s", s)
	}
	if _, err := os.Stat(filepath.Join(dir, "ssh", NetworkConfigName)); !os.IsNotExist(err) {
		t.Errorf("config left behind: %v", err)
	}
	if err := SetNetworkHosts([]string{"not-an-address"}, proxy); err == nil {
		t.Error("a name was accepted as a member address")
	}
}
