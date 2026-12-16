package docker

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// Docktrine keeps its own SSH state in <data>/ssh so that nodes can join
// without anyone editing files on the gateway:
//
//   - id_ed25519: the key Docktrine signs in to nodes with, generated on
//     first start unless ~/.ssh already has a key (the deploy/ssh mount)
//   - known_hosts: host keys of nodes that joined, used alongside
//     ~/.ssh/known_hosts
//   - bin/ssh: a wrapper that adds both to every ssh command. It goes
//     first on PATH, so `docker compose` and git, which start ssh
//     themselves, use it too.

var (
	sshMu         sync.Mutex
	sshDir        string
	gatewayPubKey string
	// The real ssh, found before the wrapper went on PATH
	realSSH string
	// The options the wrapper adds to every ssh command
	wrapperOpts []string
)

// defaultKeys are the keys ssh tries when no IdentityFile is configured.
var defaultKeys = []string{"id_ed25519", "id_ecdsa", "id_rsa"}

// SetupSSH prepares <dataPath>/ssh and puts the ssh wrapper on PATH.
func SetupSSH(dataPath string) error {
	sshMu.Lock()
	defer sshMu.Unlock()

	abs, err := filepath.Abs(filepath.Join(dataPath, "ssh"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(abs, "bin"), 0700); err != nil {
		return err
	}
	knownHosts := filepath.Join(abs, "known_hosts")
	if f, err := os.OpenFile(knownHosts, os.O_CREATE|os.O_RDONLY, 0600); err != nil {
		return err
	} else {
		f.Close()
	}

	// A key the operator gave Docktrine (deploy/ssh) wins: existing nodes
	// already trust it
	identity := ""
	if pub, ok := userPublicKey(); ok {
		gatewayPubKey = pub
	} else {
		identity = filepath.Join(abs, "id_ed25519")
		pub, err := ensureKey(identity)
		if err != nil {
			return fmt.Errorf("creating Docktrine's SSH key: %w", err)
		}
		gatewayPubKey = pub
	}

	sshDir = abs
	if realSSH == "" {
		if realSSH, err = exec.LookPath("ssh"); err != nil {
			// No ssh client (local development without one): unix and
			// tcp servers still work
			realSSH = ""
			return nil
		}
		if realSSH, err = filepath.Abs(realSSH); err != nil {
			return err
		}
	}

	opts := []string{"-o", `UserKnownHostsFile=~/.ssh/known_hosts "` + knownHosts + `"`}
	if identity != "" {
		opts = append(opts, "-o", "IdentityFile="+identity)
	}
	wrapperOpts = opts
	if err := writeWrapper(nil); err != nil {
		return err
	}
	os.Setenv("PATH", filepath.Join(abs, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	return nil
}

// writeWrapper writes bin/ssh with the wrapper's options and extra, in
// place for ssh commands already starting.
func writeWrapper(extra []string) error {
	var script strings.Builder
	script.WriteString("#!/bin/sh\n# Written by Docktrine; see internal/docker/sshsetup.go\nexec ")
	script.WriteString(shellQuote(realSSH))
	for _, o := range append(append([]string{}, extra...), wrapperOpts...) {
		script.WriteString(" " + shellQuote(o))
	}
	script.WriteString(" \"$@\"\n")
	wrapper := filepath.Join(sshDir, "bin", "ssh")
	tmp := wrapper + ".tmp"
	if err := os.WriteFile(tmp, []byte(script.String()), 0700); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0700); err != nil {
		return err
	}
	return os.Rename(tmp, wrapper)
}

// NetworkConfigName is the ssh config, in Docktrine's ssh directory, that
// sends nodes on the WireGuard network through Docktrine's userspace stack.
const NetworkConfigName = "network_config"

// SetNetworkHosts makes ssh reach hosts (addresses on the WireGuard
// network) with proxyCommand, which joins ssh to a connection through
// Docktrine's stack. The wrapper then reads its own config (-F), which
// lists them and includes ~/.ssh/config and /etc/ssh/ssh_config for
// everything else, so other hosts see the settings they always did. No
// hosts: the wrapper is as SetupSSH wrote it.
func SetNetworkHosts(hosts []string, proxyCommand string) error {
	sshMu.Lock()
	defer sshMu.Unlock()
	if sshDir == "" {
		return fmt.Errorf("Docktrine's SSH settings aren't set up")
	}
	if realSSH == "" {
		return nil
	}
	path := filepath.Join(sshDir, NetworkConfigName)
	if len(hosts) == 0 {
		if err := writeWrapper(nil); err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip == nil {
			return fmt.Errorf("%q isn't an address", h)
		}
	}
	config := "# Written by Docktrine; see internal/docker/sshsetup.go\n" +
		"# Nodes on the WireGuard network, through Docktrine's userspace stack\n" +
		"Host " + strings.Join(hosts, " ") + "\n" +
		"\tProxyCommand " + proxyCommand + "\n\n" +
		"# Everything else as ssh reads it without -F\n" +
		"Match all\n" +
		"\tInclude ~/.ssh/config\n" +
		"\tInclude /etc/ssh/ssh_config\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(config), 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return writeWrapper([]string{"-F", path})
}

// GatewayPublicKey is the public key nodes must accept, in authorized_keys
// format.
func GatewayPublicKey() (string, error) {
	sshMu.Lock()
	defer sshMu.Unlock()
	if gatewayPubKey == "" {
		return "", fmt.Errorf("Docktrine's SSH key isn't set up")
	}
	return gatewayPubKey, nil
}

func userPublicKey() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	for _, name := range defaultKeys {
		priv := filepath.Join(home, ".ssh", name)
		if _, err := os.Stat(priv); err != nil {
			continue
		}
		pub, err := os.ReadFile(priv + ".pub")
		if err != nil {
			continue
		}
		if line := strings.TrimSpace(string(pub)); line != "" {
			return line, true
		}
	}
	return "", false
}

// ensureKey returns the public half of the ed25519 key at path, creating
// the key if it doesn't exist.
func ensureKey(path string) (string, error) {
	if data, err := os.ReadFile(path); err == nil {
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil {
			return "", fmt.Errorf("reading %s: %w", path, err)
		}
		return authorizedLine(signer.PublicKey()), nil
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, "docktrine")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0600); err != nil {
		return "", err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", err
	}
	line := authorizedLine(sshPub)
	if err := os.WriteFile(path+".pub", []byte(line+"\n"), 0644); err != nil {
		return "", err
	}
	return line, nil
}

func authorizedLine(key ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))) + " docktrine"
}

// KnownHostsPattern is how known_hosts names a host: the bare address for
// port 22, [address]:port otherwise.
func KnownHostsPattern(host string, port int) string {
	if port == 0 || port == 22 {
		return host
	}
	return "[" + host + "]:" + strconv.Itoa(port)
}

// TrustHostKeys replaces what Docktrine's known_hosts records for
// host:port with keys (authorized_keys lines, like the node's
// /etc/ssh/ssh_host_*_key.pub). With no keys it forgets the host.
func TrustHostKeys(host string, port int, keys []string) error {
	sshMu.Lock()
	defer sshMu.Unlock()
	if sshDir == "" {
		return fmt.Errorf("Docktrine's SSH settings aren't set up")
	}

	pattern := KnownHostsPattern(host, port)
	var lines []string
	var bad []string
	for _, k := range keys {
		line, err := knownHostKey(k)
		if err != nil {
			bad = append(bad, fmt.Sprintf("%q: %v", truncate(k, 40), err))
			continue
		}
		lines = append(lines, pattern+" "+line)
	}
	// No keys at all forgets the host; keys that are all broken is an error
	if len(lines) == 0 && len(bad) > 0 {
		return fmt.Errorf("no usable SSH host key: %s", strings.Join(bad, "; "))
	}

	path := filepath.Join(sshDir, "known_hosts")
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var kept []string
	scanner := bufio.NewScanner(strings.NewReader(string(existing)))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if fields := strings.Fields(line); len(fields) > 0 && fields[0] == pattern {
			continue
		}
		if strings.TrimSpace(line) != "" {
			kept = append(kept, line)
		}
	}
	out := strings.Join(append(kept, lines...), "\n")
	if out != "" {
		out += "\n"
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(out), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// knownHostKey checks one host key ("type base64 [comment]") and returns it
// as "type base64". Types Go's ssh package doesn't know, such as OpenSSH
// 10's post-quantum ssh-mldsa44-ed25519, are kept after a format check:
// the system ssh reads known_hosts and may well support them.
func knownHostKey(key string) (string, error) {
	if parsed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key)); err == nil {
		return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(parsed))), nil
	}
	fields := strings.Fields(key)
	if len(fields) < 2 {
		return "", fmt.Errorf("not an SSH public key")
	}
	typ, blob := fields[0], fields[1]
	for _, r := range typ {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("-.@", r)) {
			return "", fmt.Errorf("not an SSH public key")
		}
	}
	raw, err := base64.StdEncoding.DecodeString(blob)
	if err != nil {
		return "", fmt.Errorf("not an SSH public key")
	}
	// The key starts with its type, as a length-prefixed string
	if len(raw) < 4 {
		return "", fmt.Errorf("not an SSH public key")
	}
	n := binary.BigEndian.Uint32(raw)
	if uint64(n) > uint64(len(raw)-4) || string(raw[4:4+n]) != typ {
		return "", fmt.Errorf("key data doesn't match its type %s", typ)
	}
	return typ + " " + blob, nil
}

// SSHURL builds the ssh:// Docker host for user@host:port.
func SSHURL(user, host string, port int) string {
	addr := host
	if strings.Contains(host, ":") {
		addr = "[" + host + "]"
	}
	if port != 0 && port != 22 {
		addr = net.JoinHostPort(host, strconv.Itoa(port))
	}
	return "ssh://" + user + "@" + addr
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
