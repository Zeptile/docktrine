package docker

import "testing"

func TestCheckHost(t *testing.T) {
	for host, ok := range map[string]bool{
		"unix:///var/run/docker.sock":     true,
		"ssh://docktrine@10.0.0.5":        true,
		"tcp://127.0.0.1:2375":            true,
		"tcp://[::1]:2375":                true,
		"tcp://host.docker.internal:2375": true,
		"tcp://socket-proxy:2375":         true,
		"tcp://192.168.1.100:2375":        false,
		"tcp://docker.example.com:2376":   false,
		"tcp://[2001:db8::1]:2375":        false,
		"tcp://":                          false,
		"http://10.0.0.5:2375":            false,
		"10.0.0.5:2375":                   false,
		"":                                false,
	} {
		if err := CheckHost(host); (err == nil) != ok {
			t.Errorf("%q: %v, want ok %v", host, err, ok)
		}
	}
}
