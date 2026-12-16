package npmmove

import (
	"strings"
	"testing"
)

func TestEditNPMPorts(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"short": {
			"services:\n  app:\n    image: x\n    ports:\n      # public\n      - '80:80' # http\n      - 443:443\n      - \"81:81\"\n    volumes: [a:/data]\n",
			"services:\n  app:\n    image: x\n    ports:\n      # public\n      - \"127.0.0.1:8080:80\" # http\n      - \"127.0.0.1:8443:443\"\n      - \"81:81\"\n    volumes: [a:/data]\n",
		},
		"ipv6 twins and udp": {
			"services:\n  app:\n    ports:\n      - 0.0.0.0:80:80/tcp\n      - \"[::]:80:80\"\n      - 443:443\n      - 443:443/udp\n",
			"services:\n  app:\n    ports:\n      - \"127.0.0.1:8080:80\"\n      - \"127.0.0.1:8443:443\"\n      - 443:443/udp\n",
		},
		"inline": {
			"services:\n  app:\n    ports: [\"80:80\", \"81:81\", \"443:443\"]\n",
			"",
		},
		"long": {
			"services:\n  app:\n    ports:\n      - target: 80\n        published: 80\n      - target: 443\n        published: \"443\"\n        host_ip: 0.0.0.0\n",
			"services:\n  app:\n    ports:\n      - target: 80\n        published: \"8080\"\n        host_ip: \"127.0.0.1\"\n      - target: 443\n        published: \"8443\"\n        host_ip: \"127.0.0.1\"\n",
		},
	}
	for name, c := range cases {
		got, err := EditNPMPorts([]byte(c.in), "app", "127.0.0.1:8080", "127.0.0.1:8443")
		if name == "inline" {
			// Two on one line: either right or refused, never wrong
			if err == nil && !strings.Contains(string(got), `["127.0.0.1:8080:80", "81:81", "127.0.0.1:8443:443"]`) {
				t.Errorf("%s: %s", name, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if string(got) != c.want {
			t.Errorf("%s:\n%s\nwant:\n%s", name, got, c.want)
		}
	}
	// And back
	back, err := EditNPMPorts([]byte(cases["short"].want), "app", "80", "443")
	if err != nil || !strings.Contains(string(back), `"80:80" # http`) {
		t.Errorf("back: %v\n%s", err, back)
	}
}

func TestEditNPMPortsRefuses(t *testing.T) {
	for name, in := range map[string]string{
		"host network": "services:\n  app:\n    network_mode: host\n",
		"range":        "services:\n  app:\n    ports: [\"80-81:80-81\", \"443:443\"]\n",
		"variable":     "services:\n  app:\n    ports: [\"80:${P}\", \"443:443\"]\n",
		"anchor":       "x: &p\n  - 80:80\n  - 443:443\nservices:\n  app:\n    ports: *p\n",
		"shared":       "services:\n  app:\n    ports: &p\n      - 80:80\n      - 443:443\n  other:\n    ports: *p\n",
		"no 443":       "services:\n  app:\n    ports: [\"80:80\"]\n",
		"other name":   "services:\n  npm:\n    ports: [\"80:80\", \"443:443\"]\n",
		"extends":      "services:\n  app:\n    extends: {file: base.yml, service: npm}\n",
	} {
		if out, err := EditNPMPorts([]byte(in), "app", "127.0.0.1:8080", "127.0.0.1:8443"); err == nil {
			t.Errorf("%s was edited:\n%s", name, out)
		}
	}
}

const v029Compose = `name: docktrine

services:
  docktrine:
    image: ${DOCKTRINE_IMAGE:?set DOCKTRINE_IMAGE in .env}
    container_name: docktrine
    volumes:
      # Database
      - ./data:/app/data
      - ./ssh:/ssh:ro
    extra_hosts:
      - "host.docker.internal:host-gateway"
    networks:
      - default
      - proxy

networks:
  proxy:
    external: true
    name: npm_default
`

func TestAddMounts(t *testing.T) {
	got, err := AddMounts([]byte(v029Compose), true)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(v029Compose, "      - ./ssh:/ssh:ro\n", "      - ./ssh:/ssh:ro\n      - /var/run/docker.sock:/var/run/docker.sock\n      - docktrine-lb-admin:/run/docktrine-lb\n", 1) +
		"\nvolumes:\n  docktrine-lb-admin:\n    name: docktrine-lb-admin\n"
	if string(got) != want {
		t.Errorf("got:\n%s", got)
	}
	again, err := AddMounts(got, true)
	if err != nil || string(again) != string(got) {
		t.Errorf("a second time: %v\n%s", err, again)
	}

	// By hand: no extra_hosts, other volumes, the socket there already
	in := "services:\n  web:\n    container_name: docktrine\n    volumes:\n      - d:/app/data\n      - type: bind\n        source: /var/run/docker.sock\n        target: /var/run/docker.sock\nvolumes:\n  d:\n    name: data\n"
	got, err = AddMounts([]byte(in), true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(got), "docker.sock") != 2 || !strings.Contains(string(got), "host-gateway") ||
		!strings.HasSuffix(string(got), "    name: data\n  docktrine-lb-admin:\n    name: docktrine-lb-admin\n") {
		t.Errorf("got:\n%s", got)
	}

	if _, err := AddMounts([]byte("services:\n  docktrine:\n    volumes: [./data:/app/data]\n"), true); err == nil {
		t.Error("an inline list was edited")
	}
}
