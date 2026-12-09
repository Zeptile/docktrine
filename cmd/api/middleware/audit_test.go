package middleware

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/gofiber/fiber/v2"
	_ "github.com/mattn/go-sqlite3"
)

func TestAuditorRecordsChangesAndRefusals(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	u, _, _ := db.CreateUser("vera", "", []database.NewGrant{{Role: "viewer", Scope: "*"}}, nil, "test")
	key, _ := db.CreateAPIKey("vera-ci", &u.ID)

	app := fiber.New()
	app.Use("/api", Auditor(db))
	api := app.Group("/api", Auth(db))
	ok := func(c *fiber.Ctx) error { return c.JSON(fiber.Map{"ok": true}) }
	onPath := func(c *fiber.Ctx) (access.Resource, bool, error) {
		return access.Resource{App: c.Params("app"), Env: c.Params("env")}, true, nil
	}
	api.Get("/apps/:app/:env", NeedOn(access.AppsView, onPath), ok)
	api.Put("/apps/:app/:env/secrets", Act("secret.set", "env"), NeedOn(access.SecretsWrite, onPath), ok)
	api.Patch("/me", Act("account.update", ""), ok)

	send := func(method, path, body string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-API-Key", key.Key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode
	}

	send("GET", "/api/apps/shop/prod", "")
	if code := send("PUT", "/api/apps/shop/prod/secrets", `{"values":{"DB_PASSWORD":"hunter2"}}`); code != 403 {
		t.Fatalf("viewer setting secrets: %d", code)
	}
	send("PATCH", "/api/me", `{"display_name":"Vera"}`)
	bad := httptest.NewRequest("POST", "/api/apps", nil)
	bad.Header.Set("X-API-Key", "dkt_wrong")
	app.Test(bad)

	events, _ := db.ListAudit(database.AuditFilter{})
	if len(events) != 3 {
		for _, e := range events {
			t.Logf("%+v", e)
		}
		t.Fatalf("got %d events, want 3 (reads aren't logged)", len(events))
	}
	invalid, update, denied := events[0], events[1], events[2]
	if denied.Action != "secret.set" || denied.Outcome != database.AuditDenied || denied.Target != "env:shop/prod" ||
		denied.Actor != "vera" || denied.Via != "key" || denied.KeyName != "vera-ci" ||
		denied.Detail["missing_permission"] != string(access.SecretsWrite) {
		t.Errorf("denied event: %+v", denied)
	}
	if update.Action != "account.update" || update.Outcome != database.AuditOK {
		t.Errorf("update event: %+v", update)
	}
	if invalid.Action != "auth.key_invalid" || invalid.Outcome != database.AuditDenied {
		t.Errorf("invalid key event: %+v", invalid)
	}
	all, _ := db.ListAudit(database.AuditFilter{Query: "hunter2"})
	if len(all) != 0 {
		t.Error("a request body reached the audit log")
	}
}
