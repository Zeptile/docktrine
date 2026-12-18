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

// A struct in Detail is stored with its fields in declaration order. Reading
// it back gives a map, whose keys encode sorted: the chain must still verify.
func TestVerifyAuditWithStructDetail(t *testing.T) {
	db, _ := openTestDB(t)

	type settings struct {
		Router string `json:"router"`
		Email  string `json:"acme_email"`
		Ports  string `json:"app_ports"`
	}
	s := settings{Router: "npm", Email: "a@example.com"}
	for i := 0; i < 3; i++ {
		e := &AuditEvent{Actor: "t", Action: "lb.settings", Outcome: AuditOK,
			Detail: map[string]any{"before": s, "after": s, "n": i}}
		if err := db.RecordAudit(e); err != nil {
			t.Fatal(err)
		}
	}

	v, err := db.VerifyAudit()
	if err != nil {
		t.Fatal(err)
	}
	if !v.OK || v.Checked != 3 {
		t.Fatalf("chain ok=%v checked=%d reason=%q, want ok with 3 entries", v.OK, v.Checked, v.Reason)
	}

	// Editing the stored detail must still be caught
	if _, err := db.Exec(`UPDATE audit_events SET detail = REPLACE(detail, 'npm', 'caddy') WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if v, _ := db.VerifyAudit(); v.OK || v.BrokenAt == nil || *v.BrokenAt != 2 {
		t.Fatalf("edited detail not caught: %+v", v)
	}
}
