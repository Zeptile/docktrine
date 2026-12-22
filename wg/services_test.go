package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

func goldenChains(t *testing.T, name string) []wgnet.Chain {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "internal", "wgnet", "testdata", name+".golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseConfig(b)
	if err != nil {
		t.Fatal(err)
	}
	return c.Firewall
}

// A gateway with Docker: the services' chains go in nat and in ip6tables
// too, and go again with the services.
func TestServiceChains(t *testing.T) {
	h := newFakeHost("iptables", "iptables nat", "ip6tables")
	h.order["iptables"], h.order["iptables nat"] = []string{"INPUT", "FORWARD", "DOCKER-USER"}, []string{"PREROUTING"}
	h.tables["iptables"]["FORWARD"], h.tables["iptables"]["DOCKER-USER"] = []string{}, []string{}
	h.tables["iptables nat"]["PREROUTING"] = []string{"-m addrtype --dst-type LOCAL -j DOCKER"}
	a := &Agent{Run: h, IPTables: "iptables"}

	chains := goldenChains(t, "gateway-services")
	if _, warnings, err := a.syncFirewall(chains); err != nil || len(warnings) != 0 {
		t.Fatal(err, warnings)
	}
	if got := h.tables["iptables nat"]["PREROUTING"]; len(got) != 2 || got[0] != "-d 10.88.0.0/16 -j DOCKTRINE-WG-SVC-NAT" {
		t.Errorf("PREROUTING: %q", got)
	}
	if got := h.tables["ip6tables"][wgnet.ChainServiceTCP]; len(got) == 0 || slices.ContainsFunc(got, func(r string) bool { return !strings.HasSuffix(r, "-j DROP") }) {
		t.Errorf("ip6tables lets something in: %q", got)
	}
	if changed, _, err := a.syncFirewall(chains); err != nil || len(changed) != 0 {
		t.Errorf("the same again changed %q (%v)", changed, err)
	}

	if _, _, err := a.syncFirewall(goldenChains(t, "gateway-serving")); err != nil {
		t.Fatal(err)
	}
	for table, chains := range h.tables {
		for name, rules := range chains {
			if strings.Contains(name+strings.Join(rules, " "), "-SVC-") {
				t.Errorf("%s: %s is left: %q", table, name, rules)
			}
		}
	}
}

// No DOCKER-USER: the node's rules hang from FORWARD until there is one.
func TestServiceChainsWithoutDockerUser(t *testing.T) {
	h := newFakeHost("iptables", "iptables nat")
	h.tables["iptables"]["FORWARD"], h.tables["iptables"]["OUTPUT"] = []string{}, []string{}
	a := &Agent{Run: h, IPTables: "iptables"}
	chains := goldenChains(t, "node-consumer")
	jump := "! -i wg0 -d 10.88.0.0/16 -j DOCKTRINE-WG-SVC-FWD"

	_, warnings, err := a.syncFirewall(chains)
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], wgnet.ChainDocker) {
		t.Errorf("want a warning for ChainDocker alone: %q (%v)", warnings, err)
	}
	if !slices.Contains(h.tables["iptables"]["FORWARD"], jump) {
		t.Errorf("FORWARD: %q", h.tables["iptables"]["FORWARD"])
	}

	h.tables["iptables"]["DOCKER-USER"] = []string{}
	if _, warnings, err = a.syncFirewall(chains); err != nil || len(warnings) != 0 {
		t.Fatal(err, warnings)
	}
	if len(h.tables["iptables"]["FORWARD"]) != 0 || !slices.Contains(h.tables["iptables"]["DOCKER-USER"], jump) {
		t.Errorf("FORWARD %q, DOCKER-USER %q", h.tables["iptables"]["FORWARD"], h.tables["iptables"]["DOCKER-USER"])
	}
	if changed, _, _ := a.syncFirewall(chains); len(changed) != 0 {
		t.Errorf("the same again changed %q", changed)
	}
}
