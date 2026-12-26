package manifest

import (
	"reflect"
	"strings"
	"testing"
)

func TestHostPorts(t *testing.T) {
	parse := func(list string) (*Spec, error) {
		m, err := Parse([]byte("app: shop\nimage: nginx\nenvironments:\n  prod:\n    node: n1\n    host_ports: " + list + "\n"))
		if err != nil {
			return nil, err
		}
		return m.Resolve("prod", "", "nginx")
	}
	s, err := parse("[9100/tcp, 8125/udp, 5432]")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"9100/tcp", "8125/udp", "5432"}; !reflect.DeepEqual(s.HostPorts, want) {
		t.Errorf("got %q, want %q", s.HostPorts, want)
	}
	if err := s.Validate(); err != nil {
		t.Error(err)
	}
	if p, _ := ParseHostPort("5432"); p.String() != "5432/tcp" {
		t.Errorf("5432 is %s", p)
	}
	for _, bad := range []string{"[0/tcp]", "[65536/tcp]", "[9100/icmp]", "[tcp/9100]", "[9100/tcp, 9100]", "['9100/']",
		"[9000-9100/tcp]", "['+9100']", "['09100']", "['*']", "['10.0.0.1:9100']"} {
		if _, err := parse(bad); err == nil || !strings.Contains(err.Error(), "host_ports") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
