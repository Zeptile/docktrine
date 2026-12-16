package database

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

// A database as releases before replicas left it: environments with a
// server and no replica rows, servers without labels.
const preReplicasSchema = `
CREATE TABLE servers (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT UNIQUE NOT NULL,
	host TEXT NOT NULL, description TEXT, is_default BOOLEAN DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	ingress_host TEXT, ingress_port INTEGER);
CREATE TABLE apps (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT UNIQUE NOT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE environments (id INTEGER PRIMARY KEY AUTOINCREMENT,
	app_id INTEGER NOT NULL REFERENCES apps(id) ON DELETE CASCADE, name TEXT NOT NULL,
	server TEXT NOT NULL, is_preview BOOLEAN DEFAULT 0, branch TEXT, expires_at DATETIME,
	current_deployment_id INTEGER, created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP, adoption TEXT, UNIQUE(app_id, name));
INSERT INTO servers (name, host, is_default) VALUES ('local', 'unix:///var/run/docker.sock', 1), ('n2', 'ssh://n2', 0);
INSERT INTO apps (name) VALUES ('shop'), ('notes');
INSERT INTO environments (app_id, name, server, current_deployment_id, created_at)
	VALUES (1, 'prod', 'n2', 7, '2026-01-02 03:04:05'), (1, 'staging', 'local', NULL, '2026-02-03 04:05:06'),
	(2, 'preview-main', 'local', 9, '2026-03-04 05:06:07');
`

func TestReplicasMigration(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	raw, err := sql.Open("sqlite3", filepath.Join(dir, "docktrine.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(preReplicasSchema); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	check := func() {
		db, err := NewDatabaseConnection()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		envs, err := db.ListEnvironments()
		if err != nil {
			t.Fatal(err)
		}
		if err := db.WithReplicas(envs); err != nil {
			t.Fatal(err)
		}
		want := map[string]struct {
			server, state string
			deployment    int64
		}{
			"shop/prod":          {"n2", ReplicaRunning, 7},
			"shop/staging":       {"local", ReplicaStopped, 0},
			"notes/preview-main": {"local", ReplicaRunning, 9},
		}
		if len(envs) != len(want) {
			t.Fatalf("%d environments", len(envs))
		}
		for _, e := range envs {
			w := want[e.App+"/"+e.Name]
			if e.Replicas != 1 || e.Server != w.server || len(e.ReplicaList) != 1 {
				t.Fatalf("%s/%s: replicas %d, server %s, list %+v", e.App, e.Name, e.Replicas, e.Server, e.ReplicaList)
			}
			r := e.ReplicaList[0]
			var dep int64
			if r.DeploymentID != nil {
				dep = *r.DeploymentID
			}
			if r.Ordinal != 1 || r.Server != w.server || r.State != w.state || dep != w.deployment ||
				r.Health != HealthUnknown || !r.Pinned || !r.CreatedAt.Equal(e.CreatedAt) {
				t.Errorf("%s/%s: replica %+v", e.App, e.Name, r)
			}
		}
		servers, err := db.GetServers()
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range servers {
			if s.Labels == nil || len(s.Labels) != 0 {
				t.Errorf("%s: labels %v", s.Name, s.Labels)
			}
		}
	}
	check()
	// Starting again changes nothing
	check()
}

func TestNewEnvironmentGetsItsReplica(t *testing.T) {
	db, _ := openTestDB(t)
	if err := db.CreateServer(&Server{Name: "n2", Host: "ssh://n2"}); err != nil {
		t.Fatal(err)
	}
	spec := &manifest.Spec{App: "shop", Environment: "prod", Node: "local", Image: "nginx"}
	env, err := db.UpsertEnvironment(spec)
	if err != nil {
		t.Fatal(err)
	}
	list, err := db.ListReplicas(env.ID)
	if err != nil || len(list) != 1 || list[0].Server != "local" || list[0].State != ReplicaPending || !list[0].Pinned {
		t.Fatalf("new: %+v %v", list, err)
	}

	dep, err := db.CreateDeployment(env, spec, "ana")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetCurrentDeployment(env.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = db.ListReplicas(env.ID)
	if list[0].State != ReplicaRunning || list[0].DeploymentID == nil || *list[0].DeploymentID != dep.ID {
		t.Fatalf("deployed: %+v", list[0])
	}

	// Moving the environment moves its one replica
	spec.Node = "n2"
	if _, err := db.UpsertEnvironment(spec); err != nil {
		t.Fatal(err)
	}
	list, _ = db.ListReplicas(env.ID)
	if len(list) != 1 || list[0].Server != "n2" {
		t.Fatalf("moved: %+v", list)
	}

	// Destroying the environment removes it
	if err := db.DeleteEnvironment(env.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM replicas`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d replicas left", n)
	}
}

func TestServerLabels(t *testing.T) {
	db, _ := openTestDB(t)
	if err := db.SetServerLabels(LocalServerName, map[string]string{"zone": "east"}); err != nil {
		t.Fatal(err)
	}
	s, _ := db.GetServerByName(LocalServerName)
	if s.Labels["zone"] != "east" {
		t.Fatalf("labels = %v", s.Labels)
	}
	// Updating the node keeps them
	s.Description = "changed"
	if err := db.UpdateServer(s); err != nil {
		t.Fatal(err)
	}
	s, _ = db.GetServerByName(LocalServerName)
	if s.Labels["zone"] != "east" {
		t.Fatalf("after an update: %v", s.Labels)
	}
	if err := db.SetServerLabels("nope", nil); err == nil {
		t.Fatal("labelled a node that doesn't exist")
	}
}
