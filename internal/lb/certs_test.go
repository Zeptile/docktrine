package lb

import (
	"testing"
	"time"
)

func TestExpiring(t *testing.T) {
	now := time.Now()
	day := 24 * time.Hour
	id := int64(1)
	for _, c := range []struct {
		name     string
		c        ServedCertificate
		expiring bool
	}{
		{"90-day ACME, 13 days left", ServedCertificate{NotBefore: now.Add(-77 * day), NotAfter: now.Add(13 * day)}, true},
		{"90-day ACME, 20 days left", ServedCertificate{NotBefore: now.Add(-70 * day), NotAfter: now.Add(20 * day)}, false},
		{"6-day ACME, 3 days left", ServedCertificate{NotBefore: now.Add(-3 * day), NotAfter: now.Add(3 * day)}, false},
		{"6-day ACME, 12 hours left", ServedCertificate{NotBefore: now.Add(-5*day - 12*time.Hour), NotAfter: now.Add(12 * time.Hour)}, true},
		{"uploaded 9-day, 8 days left", ServedCertificate{NotBefore: now.Add(-day), NotAfter: now.Add(8 * day), CertificateID: &id}, true},
		{"missing", ServedCertificate{Missing: true}, false},
	} {
		if got := c.c.Expiring(now); got != c.expiring {
			t.Errorf("%s: expiring %v", c.name, got)
		}
	}
}
