package docker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/docker/docker/api/types/container"
	_ "github.com/mattn/go-sqlite3"
)

// A container gets its image's labels, so one that routes a hostname or
// passes for an app's never starts; and a failed pull runs nothing, even
// when the node has the image.
func TestCreateContainerChecksItsImage(t *testing.T) {
	for _, tc := range []struct {
		name, pull string
		labels     map[string]string
		started    bool
	}{
		{"harmless", `{"status":"done"}`, map[string]string{"maintainer": "me"}, true},
		{"routes", `{"status":"done"}`, map[string]string{"traefik.enable": "true"}, false},
		{"poses", `{"status":"done"}`, map[string]string{"docktrine.app": "shop"}, false},
		{"denied", `{"errorDetail":{"message":"denied"},"error":"denied"}`, nil, false},
	} {
		started, removed, image := false, false, ""
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch p := r.URL.Path; {
			case strings.HasSuffix(p, "/images/create"):
				w.Write([]byte(tc.pull))
			case strings.HasSuffix(p, "/containers/create"):
				var body struct{ Image string }
				json.NewDecoder(r.Body).Decode(&body)
				image = body.Image
				w.WriteHeader(201)
				w.Write([]byte(`{"Id":"c1"}`))
			case strings.HasSuffix(p, "/containers/c1/json"):
				json.NewEncoder(w).Encode(map[string]any{"Id": "c1", "Config": map[string]any{"Labels": tc.labels}})
			case strings.HasSuffix(p, "/start"):
				started = true
				w.WriteHeader(204)
			case r.Method == "DELETE":
				removed = true
				w.WriteHeader(204)
			default:
				w.Write([]byte("{}"))
			}
		}))
		t.Setenv("CONFIG_PATH", t.TempDir())
		db, err := database.NewDatabaseConnection()
		if err != nil {
			t.Fatal(err)
		}
		if err := db.CreateServer(&database.Server{Name: "n", Host: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}); err != nil {
			t.Fatal(err)
		}
		d := NewDockerClient(db)
		err = d.CreateContainer("n", &container.Config{Image: "example.com/app:2"}, &container.HostConfig{}, "x")
		if started != tc.started || (err == nil) != tc.started {
			t.Errorf("%s: started %v, error %v", tc.name, started, err)
		}
		if tc.name == "routes" && !removed {
			t.Error("the refused container was left behind")
		}
		// It ran the tag's latest once
		if tc.started && image != "example.com/app:2" {
			t.Errorf("created from %q", image)
		}
		db.Close()
		srv.Close()
	}
}
