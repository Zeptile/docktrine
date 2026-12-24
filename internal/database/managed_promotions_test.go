package database

import (
	"errors"
	"testing"
	"time"
)

// A primary on n1 and a replica on n2 that streams.
func withReplica(t *testing.T) (*DB, func() *ManagedDatabase) {
	t.Helper()
	db, _ := openTestDB(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	op, err := db.CreateManagedDatabase(newManaged("shop-db", "a"), "n1", "v1", OperationParams{}, "me")
	must(err)
	must(db.FinishManagedOperation(op, OperationSucceeded, "", ManagedRunning))
	get := func() *ManagedDatabase {
		t.Helper()
		d, err := db.GetManagedDatabase("shop-db")
		must(err)
		return d
	}
	op, err = db.BeginManagedReplica(get(), "n2", func(int) string { return "v2" }, "me")
	must(err)
	if _, err := db.BeginManagedPromotion(get(), 2, false, "me"); err == nil {
		t.Error("promoted while it's being copied")
	}
	must(db.FinishManagedOperation(op, OperationSucceeded, "", ManagedRunning))
	if _, err := db.BeginManagedPromotion(get(), 2, false, "me"); !errors.Is(err, ErrDatabaseState) {
		t.Errorf("promoted without a whole copy: %v", err)
	}
	must(db.SetReplicaCopied(get().Instance(2).ID, ReplicaStatus{State: ManagedReplicaStreaming, Reads: true}))
	_, err = db.Exec("UPDATE managed_database_instances SET node_port = 40000 + number")
	must(err)
	return db, get
}

func TestPromotionByForce(t *testing.T) {
	db, get := withReplica(t)
	if _, err := db.BeginManagedPromotion(get(), 1, true, "me"); !errors.Is(err, ErrNoReplica) {
		t.Errorf("promoting the primary: %v", err)
	}
	op, err := db.BeginManagedPromotion(get(), 2, true, "me")
	if err != nil {
		t.Fatal(err)
	}
	if p := op.Params.Promotion; p == nil || p.From != "n1" || p.Old != 1 || !p.Force {
		t.Errorf("%+v", p)
	}
	for range 2 { // The second one is after a crash: it changes nothing
		if err := db.PromoteManagedInstance(op.DatabaseID, 2, 4, FencePending, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	d := get()
	old := d.Instance(1)
	if d.Primary().Server != "n2" || d.Epoch != 4 || old.Role != RoleFenced || old.Fence != FencePending || old.RetiredAt == nil || len(d.Fenced()) != 1 || len(d.Replicas()) != 0 {
		t.Fatalf("%+v", d)
	}
	// Nobody may be led to it until it's seen stopped
	ports := func() []FencedPort {
		t.Helper()
		list, err := db.ManagedFencedPorts()
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if p := ports(); len(p) != 1 || p[0] != (FencedPort{Server: "n1", Port: 40001}) {
		t.Errorf("%+v", p)
	}
	if err := db.FinishManagedOperation(op, OperationSucceeded, "", ManagedRunning); err != nil {
		t.Fatal(err)
	}
	// Neither the primary nor a replica can be marked as an old primary
	if err := db.SetManagedFence(d.Primary().ID, FenceStopped, ""); err != nil || get().Primary().Fence != "" {
		t.Errorf("the primary is fenced: %+v, %v", get().Primary(), err)
	}
	if err := db.SetManagedFence(old.ID, FenceStopped, ""); err != nil {
		t.Fatal(err)
	}
	if p := ports(); len(p) != 0 || get().Instance(1).Fence != FenceStopped {
		t.Errorf("%+v, %+v", p, get().Instance(1))
	}
}
