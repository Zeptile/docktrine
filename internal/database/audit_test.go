package database

import (
	"fmt"
	"sync"
	"testing"
)

// Audit entries must not be dropped when other writes run at the same time,
// such as a deploy recording its progress while the request that started it
// is being logged.
func TestRecordAuditUnderConcurrentWrites(t *testing.T) {
	db, _ := openTestDB(t)

	const n = 50
	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			errs <- db.RecordAudit(&AuditEvent{Actor: "t", Action: "test", Outcome: AuditOK})
		}(i)
		go func(i int) {
			defer wg.Done()
			// A read followed by a write in one transaction, like RecordAudit
			tx, err := db.Begin()
			if err != nil {
				errs <- err
				return
			}
			defer tx.Rollback()
			var count int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM apps`).Scan(&count); err != nil {
				errs <- err
				return
			}
			if _, err := tx.Exec(`INSERT INTO apps (name) VALUES (?)`, fmt.Sprintf("app-%d", i)); err != nil {
				errs <- err
				return
			}
			errs <- tx.Commit()
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	v, err := db.VerifyAudit()
	if err != nil {
		t.Fatal(err)
	}
	if !v.OK || v.Checked < n {
		t.Fatalf("chain ok=%v checked=%d, want ok with at least %d entries", v.OK, v.Checked, n)
	}
}
