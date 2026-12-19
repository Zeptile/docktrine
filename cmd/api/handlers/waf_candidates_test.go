package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wafcandidates"
	"github.com/gofiber/fiber/v2"
)

func TestWAFCandidatesAPI(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &Handler{db: db}
	f := fiber.New()
	f.Use(func(c *fiber.Ctx) error { c.Locals("principal", principal(access.RoleAdmin)); return c.Next() })
	f.Get("/firewall/candidates", h.ListWAFCandidates)
	f.Post("/firewall/candidates/skips", h.SkipWAFCandidate)
	f.Delete("/firewall/candidates/skips/:cve", h.UnskipWAFCandidate)
	call := func(method, path, body string, want int) WAFCandidatesView {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := f.Test(req)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s %s: %v %v", method, path, res.StatusCode, err)
		}
		var out WAFCandidatesView
		json.NewDecoder(res.Body).Decode(&out)
		return out
	}

	// Offline: the build fails, and there are none, with the reason
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	offline := &wafcandidates.Feeds{KEVURL: dead.URL, EPSSURL: dead.URL, NucleiURL: dead.URL, ETURL: dead.URL, OSVURL: dead.URL, Client: http.DefaultClient}
	h.buildCandidatesIfDue(context.Background(), offline)
	v := call("GET", "/firewall/candidates", "", 200)
	if !v.Enabled || v.BuiltAt != nil || v.Error == "" || len(v.Candidates) != 0 || v.Candidates == nil {
		t.Fatalf("offline: %+v", v)
	}
	// and isn't tried again within the hour
	stored, _ := db.GetWAFCandidates()
	h.buildCandidatesIfDue(context.Background(), offline)
	if again, _ := db.GetWAFCandidates(); !again.AttemptedAt.Equal(stored.AttemptedAt) {
		t.Error("retried at once")
	}

	list := wafcandidates.List{BuiltAt: time.Now().UTC(), Candidates: []wafcandidates.Candidate{
		{CVE: "CVE-2025-3248", Title: "Langflow"}, {CVE: "CVE-2025-29927", Title: "Next.js (VP-0001 covers it)"},
		{CVE: "CVE-2025-49113", Title: "Roundcube"}, {CVE: "CVE-2023-5631", Title: "Roundcube XSS"},
	}}
	data, _ := json.Marshal(list)
	if err := db.SaveWAFCandidates(string(data), list.BuiltAt); err != nil {
		t.Fatal(err)
	}
	v = call("GET", "/firewall/candidates", "", 200)
	if len(v.Candidates) != 3 || v.Covered != 1 || v.Error != "" || v.BuiltAt == nil {
		t.Fatalf("built: %+v", v)
	}
	if v = call("GET", "/firewall/candidates?limit=1", "", 200); len(v.Candidates) != 1 || v.More != 2 {
		t.Fatalf("limit: %+v", v)
	}

	call("POST", "/firewall/candidates/skips", `{"cve": "CVE-2025-3248"}`, 400)
	call("POST", "/firewall/candidates/skips", `{"cve": "langflow", "reason": "x"}`, 400)
	call("POST", "/firewall/candidates/skips", `{"cve": "cve-2025-3248", "reason": "no Langflow here"}`, 200)
	v = call("GET", "/firewall/candidates", "", 200)
	if len(v.Candidates) != 2 || len(v.Skipped) != 1 || v.Skipped[0].SkippedBy == "" || v.Skipped[0].CVE != "CVE-2025-3248" {
		t.Fatalf("skipped: %+v", v)
	}
	// One CVE is shown even when skipped or covered
	if v = call("GET", "/firewall/candidates?cve=cve-2025-29927", "", 200); len(v.Candidates) != 1 {
		t.Fatalf("one: %+v", v)
	}
	call("DELETE", "/firewall/candidates/skips/CVE-2025-3248", "", 204)
	call("DELETE", "/firewall/candidates/skips/CVE-2025-3248", "", 404)
	if v = call("GET", "/firewall/candidates", "", 200); len(v.Candidates) != 3 {
		t.Fatalf("unskipped: %+v", v)
	}

	t.Setenv("DOCKTRINE_WAF_CANDIDATES", "off")
	if v = call("GET", "/firewall/candidates", "", 200); v.Enabled {
		t.Error("still enabled")
	}
}
