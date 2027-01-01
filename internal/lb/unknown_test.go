package lb

import (
	"crypto/x509"
	"testing"
	"time"
)

func TestDescribeKnowsThePlaceholder(t *testing.T) {
	for name, missing := range map[string]bool{UnknownHostName: true, oldUnknownHostName: true, "app.example.com": false} {
		if sc := Describe("app.example.com", &x509.Certificate{DNSNames: []string{name}}, nil, time.Now()); sc.Missing != missing {
			t.Errorf("%s: missing %v, want %v", name, sc.Missing, missing)
		}
	}
}
