package commands

import (
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
)

func TestPrintReplicas(t *testing.T) {
	now := time.Now()
	d := &databaseDetails{}
	d.Name = "shop-db"
	d.Instances = []database.ManagedInstance{
		{Number: 1, Server: "n1", Role: database.RolePrimary},
		{Number: 2, Server: "n2", Role: database.RoleReplica, ReplicaStatus: database.ReplicaStatus{State: database.ManagedReplicaStreaming, LagAt: &now, LagSeconds: 0.2, Reads: true}},
		{Number: 3, Server: "n3", Role: database.RoleReplica, ReplicaStatus: database.ReplicaStatus{State: database.ManagedReplicaCatchingUp, LagAt: &now, LagSeconds: 130, LagBytes: 5 << 20}},
		{Number: 4, Server: "n4", Role: database.RoleReplica, ReplicaStatus: database.ReplicaStatus{State: database.ManagedReplicaLost, LagAt: &now, LagSeconds: 9999, Message: "too far"}},
	}
	var b strings.Builder
	if err := printReplicas(&b, d); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(b.String(), "\n")
	for i, want := range [][]string{{"REPLICA ON", "BEHIND"}, {"n2", "streaming", "under a second", "yes"}, {"n3", "catching up", "2m10s (5.0 MiB)", "no"}, {"n4", "lost", "-", "too far"}} {
		for _, w := range want {
			if !strings.Contains(lines[i], w) {
				t.Errorf("%q lacks %q", lines[i], w)
			}
		}
	}
}

func TestPrintFenced(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	d := &database.ManagedDatabase{Instances: []database.ManagedInstance{
		{Number: 1, Server: "n1", Role: database.RoleFenced, Fence: database.FencePending},
		{Number: 3, Server: "n3", Role: database.RoleFenced, Fence: database.FenceKept, RetiredAt: &at, ReplicaStatus: database.ReplicaStatus{Message: "Not enough room"}},
	}}
	var b strings.Builder
	printFenced(&b, d)
	want := `WARNING: the old primary on n1 isn't known to be stopped. It's stopped once that node answers.
The old primary on n3 is stopped. Its data is kept there until 2026-12-27. No replica was built there: Not enough room.
`
	if b.String() != want {
		t.Errorf("%s", b.String())
	}
}
