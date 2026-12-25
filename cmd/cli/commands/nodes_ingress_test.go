package commands

import (
	"strings"
	"testing"
)

func TestIngressSocketNote(t *testing.T) {
	for _, tt := range []struct {
		name   string
		health map[string]any
		want   string
	}{
		{"filtered", map[string]any{"ingress_socket": "filtered", "ingress_port": 8880.0}, ""},
		{"no ingress", map[string]any{"ingress_socket": "", "ingress_port": 0.0}, ""},
		{"an older server", map[string]any{"ingress": "running"}, ""},
		{"direct", map[string]any{"ingress_socket": "direct", "ingress_port": 8881.0, "ingress_bind": "127.0.0.1"},
			"docktrine nodes ingress n1 --port 8881 --bind 127.0.0.1"},
		{"direct everywhere", map[string]any{"ingress_socket": "direct", "ingress_port": 8880.0, "ingress_bind": ""},
			"docktrine nodes ingress n1 --port 8880"},
		{"stopped", map[string]any{"ingress_socket": "stopped", "ingress_port": 8880.0}, "docktrine nodes ingress n1 --port 8880"},
		{"unknown", map[string]any{"ingress_socket": "unknown"}, "Couldn't tell"},
	} {
		got := ingressSocketNote("n1", tt.health)
		if tt.want == "" && got != "" || !strings.Contains(got, tt.want) || strings.Contains(tt.want, "nodes ingress") && !strings.HasSuffix(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
