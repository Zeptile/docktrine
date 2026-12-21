package registry

import (
	"net"
	"net/url"
	"strings"
	"time"
)

// How long the credentials Docktrine gives nodes for a pull last. A node
// asks for a fresh token with it whenever its token expires, so it covers
// pulls of large images on slow links.
const nodeCredentialTTL = 2 * time.Hour

// Hosts says where the registry is reachable: at Docktrine's public
// address, and on this machine.
type Hosts struct {
	// From DOCKTRINE_URL, like docktrine.example.com; empty if unset
	Public string
	// The port Docktrine listens on
	Port string
}

// HostsFromURL takes the registry's public host from Docktrine's URL.
func HostsFromURL(publicURL, port string) Hosts {
	h := Hosts{Port: port}
	if u, err := url.Parse(publicURL); err == nil && u.Host != "" {
		h.Public = strings.ToLower(u.Host)
	}
	return h
}

// Default is the host image names should use: the public one, else this
// machine, where Docker allows plain HTTP.
func (h Hosts) Default() string {
	if h.Public != "" {
		return h.Public
	}
	return "localhost:" + h.Port
}

// Serves reports whether image names with this host are in the built-in
// registry.
func (h Hosts) Serves(host string) bool {
	host = strings.ToLower(host)
	if host == "" {
		return false
	}
	if host == h.Public {
		return true
	}
	name, port, err := net.SplitHostPort(host)
	if err != nil || port != h.Port {
		return false
	}
	return name == "localhost" || name == "127.0.0.1" || name == "::1"
}

// LoopbackURL is where Docktrine itself reaches the registry.
func (h Hosts) LoopbackURL() string {
	return "http://127.0.0.1:" + h.Port
}

// Builtin is the registry as the deployer sees it: which images are in it,
// and credentials for nodes to pull them.
type Builtin struct {
	Hosts
	store *Store
}

// NewBuiltin pairs a store with where it is reachable.
func NewBuiltin(store *Store, hosts Hosts) *Builtin {
	return &Builtin{Hosts: hosts, store: store}
}

// Store is the registry's content.
func (b *Builtin) Store() *Store { return b.store }

// PullCredential is a password that lets whoever holds it pull from the
// repositories ("*" for all, "<app>/*" for all of an app's)
// for a while; nodes use it with any username.
func (b *Builtin) PullCredential(repos ...string) string {
	grants := []Grant{}
	for _, repo := range repos {
		grants = append(grants, Grant{Repo: repo, Actions: []string{Pull}})
	}
	return b.store.signer.Issue(Claims{
		Subject: "docktrine",
		Access:  grants,
	}, nodeCredentialTTL)
}
