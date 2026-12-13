package gateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCanRun(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "docker.sock")
	admin := filepath.Join(dir, "admin", "admin.sock")
	m := New(nil, Options{DockerHost: "unix://" + sock, AdminSocket: admin}, nil, nil)

	err := m.CanRun()
	if err == nil || !strings.Contains(err.Error(), sock+" and "+filepath.Dir(admin)) {
		t.Fatalf("nothing mounted: %v", err)
	}
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.CanRun(); err == nil || strings.Contains(err.Error(), sock) {
		t.Fatalf("socket mounted: %v", err)
	}
	if err := os.Mkdir(filepath.Dir(admin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.CanRun(); err != nil {
		t.Fatalf("both mounted: %v", err)
	}
	// A Docker host over TCP isn't checked
	m = New(nil, Options{DockerHost: "tcp://gateway:2375", AdminSocket: admin}, nil, nil)
	if err := m.CanRun(); err != nil {
		t.Fatal(err)
	}
}
