package deploy

import (
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

// Private hostnames behind NPM would be public: refused until they're
// moved to the load balancer.
func TestPrivateOnNPM(t *testing.T) {
	spec := &manifest.Spec{Hostnames: []string{"admin.example.com", "Ops.example.com"}, HTTP: &manifest.HTTPOptions{Private: true}}
	err := privateOnNPM(spec, []string{"admin.example.com"})
	if err == nil || !strings.Contains(err.Error(), "Ops.example.com") || strings.Contains(err.Error(), "admin.example.com,") {
		t.Errorf("one behind NPM: %v", err)
	}
	if err := privateOnNPM(spec, []string{"admin.example.com", "ops.example.com"}); err != nil {
		t.Errorf("all moved: %v", err)
	}
	spec.HTTP.Private = false
	if err := privateOnNPM(spec, nil); err != nil {
		t.Errorf("not private: %v", err)
	}
	opts, err := httpOptions(&manifest.HTTPOptions{Private: true})
	if err != nil || !opts.Private {
		t.Errorf("httpOptions: %+v %v", opts, err)
	}
}
