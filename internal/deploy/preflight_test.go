package deploy

import (
	"testing"

	"github.com/Zeptile/docktrine/internal/dnscheck"
)

func TestDNSPreflightNeverFails(t *testing.T) {
	report := dnscheck.Report{
		Gateway: dnscheck.Gateway{Note: "Can't tell where the gateway is."},
		Results: []dnscheck.Result{
			{Hostname: "ok.example.com", Status: dnscheck.StatusOK, Title: "Points to this gateway"},
			{Hostname: "old.example.com", Status: dnscheck.StatusMismatch, Title: "Points to another server"},
			{Hostname: "new.example.com", Status: dnscheck.StatusMissing, Title: "No DNS record yet"},
			{Hostname: "cf.example.com", Status: dnscheck.StatusProxied, Title: "Proxied by Cloudflare"},
			{Hostname: "lan.example.com", Status: dnscheck.StatusUnknown, Title: "Resolves", Detail: "It resolves to 10.0.0.1."},
			{Hostname: "bad", Status: dnscheck.StatusInvalid},
		},
	}
	checks := dnsPreflight(report)
	want := map[string]string{
		"dns:ok.example.com":  CheckOK,
		"dns:old.example.com": CheckWarning,
		"dns:new.example.com": CheckWarning,
		"dns:cf.example.com":  CheckInfo,
		"dns:lan.example.com": CheckInfo,
	}
	if len(checks) != len(want) {
		t.Fatalf("got %d checks: %+v", len(checks), checks)
	}
	for _, c := range checks {
		if c.Status != want[c.ID] {
			t.Errorf("%s: %s, want %s", c.ID, c.Status, want[c.ID])
		}
		if c.ID == "dns:lan.example.com" && c.Detail != "It resolves to 10.0.0.1. Can't tell where the gateway is." {
			t.Errorf("unknown detail %q", c.Detail)
		}
	}
}
