package database

import (
	"errors"
	"testing"
)

func newManaged(name, stanza string) *ManagedDatabase {
	return &ManagedDatabase{Name: name, Engine: "postgresql", Version: "18", Image: "postgres:18", MemoryMB: 512, Stanza: stanza}
}

func TestManagedDatabaseOperations(t *testing.T) {
	db, _ := openTestDB(t)
	op, err := db.CreateManagedDatabase(newManaged("shop-db", "a"), "local", "docktrine-db.shop-db.1", OperationParams{}, "me")
	if err != nil {
		t.Fatal(err)
	}
	d, err := db.GetManagedDatabase("shop-db")
	if err != nil || d.State != ManagedCreating || d.Primary() == nil || d.Primary().Server != "local" || d.CreatedBy != "me" {
		t.Fatalf("%+v, %v", d, err)
	}
	if _, err := db.CreateManagedDatabase(newManaged("shop-db", "b"), "local", "v", OperationParams{}, "me"); !errors.Is(err, ErrDatabaseExists) {
		t.Errorf("the same name: %v", err)
	}
	if _, err := db.BeginManagedOperation(d.ID, OperationStop, ManagedStopping, []string{ManagedCreating}, OperationParams{}, "me"); !errors.Is(err, ErrDatabaseBusy) {
		t.Errorf("two operations: %v", err)
	}
	// A failed create still cleaning up is busy too
	if err := db.UndoManagedOperation(op.ID, "no room"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.BeginManagedOperation(d.ID, OperationDestroy, ManagedDestroying, []string{ManagedCreating}, OperationParams{}, "me"); !errors.Is(err, ErrDatabaseBusy) {
		t.Errorf("while it's undone: %v", err)
	}
	if err := db.FinishManagedOperation(op, OperationFailed, "no room", ManagedFailed); err != nil {
		t.Fatal(err)
	}

	// One that failed makes way
	op, err = db.CreateManagedDatabase(newManaged("shop-db", "b"), "local", "v", OperationParams{}, "me")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.FinishManagedOperation(op, OperationSucceeded, "", ManagedRunning); err != nil {
		t.Fatal(err)
	}
	d, _ = db.GetManagedDatabase("shop-db")
	if _, err := db.BeginManagedOperation(d.ID, OperationStart, ManagedStarting, []string{ManagedStopped}, OperationParams{}, "me"); !errors.Is(err, ErrDatabaseState) {
		t.Errorf("starting a running one: %v", err)
	}
	if _, err := db.BeginManagedOperation(d.ID, OperationDestroy, ManagedDestroying, []string{ManagedRunning}, OperationParams{DeleteData: true}, "me"); err != nil {
		t.Fatal(err)
	}
	ops, err := db.UnfinishedManagedOperations()
	if err != nil || len(ops) != 1 || !ops[0].Params.DeleteData || ops[0].Params.Before != ManagedRunning {
		t.Fatalf("%+v, %v", ops, err)
	}
	if err := db.DeleteManagedDatabase(d.ID); err != nil {
		t.Fatal(err)
	}
	if ops, _ := db.UnfinishedManagedOperations(); len(ops) != 0 {
		t.Errorf("operations of a deleted database: %+v", ops)
	}
}

func TestLocalNodeWithADatabaseStays(t *testing.T) {
	db, _ := openTestDB(t)
	if _, err := db.CreateManagedDatabase(newManaged("shop-db", "a"), LocalServerName, "v", OperationParams{}, "me"); err != nil {
		t.Fatal(err)
	}
	if removed, err := db.RemoveUnusableLocalServer(LocalDockerSocket, true); err != nil || removed {
		t.Errorf("removed %v, %v", removed, err)
	}
}
