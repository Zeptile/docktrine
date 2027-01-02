package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/nodechecks"
	"github.com/docker/docker/api/types/container"
)

func TestParseHost(t *testing.T) {
	var f nodechecks.Facts
	out := "reboot yes\nenforce 1\nmodule 6.8.0-45-generic\nfile sshd_config\n| PasswordAuthentication no\n| end\n\nunread sshd_config.d/a.conf\nend"
	if err := parseHost(out, &f); err != nil {
		t.Fatal(err)
	}
	if !f.RebootRequired || f.Enforce != "1" || !slices.Equal(f.Kernels, []string{"6.8.0-45-generic"}) ||
		f.SSH.Files["/etc/ssh/sshd_config"] != "PasswordAuthentication no\nend\n" || !slices.Equal(f.SSH.Unread, []string{"/etc/ssh/sshd_config.d/a.conf"}) {
		t.Errorf("%+v", f)
	}
	// What a file says isn't taken for the script's own
	if err := parseHost("file sshd_config\n| end", &f); err == nil {
		t.Error("an answer without its end passes")
	}
}

func TestMissingSource(t *testing.T) {
	err := errors.New(`creating the helper container: Error response from daemon: invalid mount config for type "bind": bind source path does not exist: /etc/ssh/sshd_config.d`)
	if !missingSource(err, "/etc/ssh/sshd_config.d") || missingSource(err, "/etc/ssh/sshd_config") || missingSource(nil, "/x") {
		t.Error("the wrong path is left out")
	}
}

func TestDropsAll(t *testing.T) {
	for want, h := range map[bool]*container.HostConfig{
		true:  {CapDrop: []string{"ALL"}, CapAdd: []string{"CHOWN"}, SecurityOpt: []string{"no-new-privileges:true"}},
		false: {CapDrop: []string{"ALL"}},
	} {
		if dropsAll(h) != want {
			t.Errorf("%+v isn't %v", h, want)
		}
	}
}

// The fixes for NixOS depend on what Docker says the node runs.
func TestReadNodeSaysItsSystem(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("Api-Version", "1.52")
		case strings.HasSuffix(r.URL.Path, "/info"):
			json.NewEncoder(w).Encode(map[string]any{"OperatingSystem": "NixOS 26.11 (Zokor)", "ServerVersion": "29.5.1"})
		default:
			http.Error(w, `{"message":"not here"}`, http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	f := ReadNode(context.Background(), &database.Server{Name: "n1", Host: "tcp://" + srv.Listener.Addr().String()})
	if f.Err != nil || f.OS != "NixOS 26.11 (Zokor)" || f.Docker != "29.5.1" {
		t.Errorf("%+v", f)
	}
}
