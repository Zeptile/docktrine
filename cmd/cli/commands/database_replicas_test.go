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
