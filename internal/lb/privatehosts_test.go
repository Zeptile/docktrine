package lb

import (
	"strings"
	"testing"
)

func TestPrivateLists(t *testing.T) {
	private := *GeneratedRoute("admin", "prod", 40, []string{"admin.example.com"}, "n1:80")
	private.ID, private.Options.Private = 7, true
	other := *GeneratedRoute("ops", "prod", 41, []string{"ops.example.com"}, "n1:80")
	other.ID, other.Options.Private = 8, true
	public := *GeneratedRoute("shop", "prod", 42, []string{"shop.example.com"}, "n1:80")
	public.ID = 9
	off := private
	off.ID, off.Enabled = 10, false

	got := PrivateLists([]Route{private, other, public, off}, map[int64][]string{
		40: {"10.88.255.10", "10.88.255.9", "10.88.255.10"},
		42: {"10.88.255.9"},
	})
	if len(got) != 2 {
		t.Fatalf("lists: %v", got)
	}
	if a := strings.Join(got["7"].Addresses, ","); a != "10.88.255.9,10.88.255.10" {
		t.Errorf("route 7: %s", a)
	}
	// No device may connect: an empty list, which matches no one
	if l := got["8"]; l.Addresses == nil || len(l.Addresses) != 0 || l.Hash == "" {
		t.Errorf("route 8: %+v", l)
	}
	if got["7"].Hash == got["8"].Hash {
		t.Error("different lists, same hash")
	}
	again := PrivateLists([]Route{private}, map[int64][]string{40: {"10.88.255.9", "10.88.255.10"}})
	if again["7"].Hash != got["7"].Hash {
		t.Error("the same devices in another order hash differently")
	}
}

func TestValidatePrivateHTTP(t *testing.T) {
	r := *GeneratedRoute("admin", "prod", 40, []string{"admin.example.com"}, "n1:80")
	r.Options.Private = true
	if err := Validate(&r); err != nil {
		t.Errorf("an environment's private route: %v", err)
	}
	custom := httpRoute(1, "nas", "nas.example.com")
	custom.Options.Private = true
	if err := Validate(&custom); err == nil || !strings.Contains(err.Error(), "http: { private: true }") {
		t.Errorf("a custom private http route: %v", err)
	}
	if err := CheckPrivate(r, ""); err == nil || !strings.Contains(err.Error(), "network enable") {
		t.Errorf("network off: %v", err)
	}
	r.Options.AllowIPs = []string{"192.0.2.0/24"}
	if err := CheckPrivate(r, "10.88.0.0/16"); err != nil {
		t.Errorf("network on: %v", err)
	}
}
