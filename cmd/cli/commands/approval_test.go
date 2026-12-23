package commands

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The CLI waits for the key's owner, then sends the same request again.
func TestWaitForApproval(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	poll := approvalPoll
	approvalPoll = time.Millisecond
	t.Cleanup(func() { approvalPoll = poll })
	var answers, sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/approvals/abc" {
			next := answers[0]
			if len(answers) > 1 {
				answers = answers[1:]
			}
			if next == "down" {
				w.WriteHeader(502)
				return
			}
			w.Write([]byte(`{"id":"abc","status":"` + next + `"}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		sent = append(sent, r.Method+" "+r.URL.Path+" "+string(body))
		if len(sent) == 1 {
			w.WriteHeader(403)
			w.Write([]byte(`{"error":"This needs approval","approval":{"id":"abc","url":"https://x/#/approve/abc","expires_at":"2099-01-01T00:00:00Z","why":"this needs jo's approval"}}`))
			return
		}
		w.Write([]byte(`{"id": 7, "name": "ci", "key": "dkt_x"}`))
	}))
	defer srv.Close()
	t.Setenv("DOCKTRINE_API_URL", srv.URL)
	t.Setenv("DOCKTRINE_API_KEY", "k")

	answers = []string{"waiting", "down", "waiting", "approved"}
	if out := mustRun(t, "", "keys", "create", "ci"); !strings.Contains(out, "dkt_x") {
		t.Errorf("printed %q", out)
	}
	if len(sent) != 2 || sent[0] != sent[1] {
		t.Errorf("sent %q", sent)
	}
	for status, want := range map[string]string{"denied": "denied", "expired": "in time", "used": "already used"} {
		answers, sent = []string{"waiting", status}, nil
		err := apiJSON("POST", "/keys", map[string]string{"name": "ci"}, nil)
		if err == nil || !strings.Contains(err.Error(), want) || len(sent) != 1 {
			t.Errorf("%s: %v, sent %q", status, err, sent)
		}
	}
}
