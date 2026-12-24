package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/managed"
)

func TestKeepS3Key(t *testing.T) {
	const key = "0a0b"
	confirmed := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Key string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || r.URL.Path != "/databases/shop-db/snapshots/s3/confirm" {
			t.Errorf("%s %v", r.URL.Path, err)
		}
		if in.Key != key {
			w.WriteHeader(400)
			w.Write([]byte(`{"error": "that isn't the encryption key"}`))
			return
		}
		confirmed = in.Key
		w.Write([]byte(`{}`))
	}))
	defer server.Close()
	old := apiURL
	apiURL = server.URL
	defer func() { apiURL = old }()

	made := &managed.NewS3Key{Key: key, Recovery: "Encryption key: 0a0b\n"}
	path := "/databases/shop-db/snapshots"
	var out bytes.Buffer
	if err := keepS3Key(&out, path, "shop-db", "", made, func() (string, error) { return "else", nil }); err == nil || confirmed != "" || !strings.Contains(err.Error(), "Nothing is sent yet") {
		t.Errorf("with another key: %v", err)
	}
	if !strings.Contains(out.String(), "Encryption key: 0a0b") || !strings.Contains(out.String(), "SAVE THIS NOW") {
		t.Errorf("shown: %s", out.String())
	}
	if err := keepS3Key(&out, path, "shop-db", "", made, func() (string, error) { return key, nil }); err != nil || confirmed != key {
		t.Errorf("with the key: %v", err)
	}
	// In a file, that nobody else can read and that wasn't there
	confirmed = ""
	file := filepath.Join(t.TempDir(), "key.txt")
	if err := keepS3Key(&out, path, "shop-db", file, made, nil); err != nil || confirmed != key {
		t.Errorf("in a file: %v", err)
	}
	if info, err := os.Stat(file); err != nil {
		t.Error(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 { // no such modes there
		t.Errorf("others can read it: %v", info.Mode())
	}
	confirmed = ""
	if err := keepS3Key(&out, path, "shop-db", file, made, nil); err == nil || confirmed != "" {
		t.Error("a file that was there is written over")
	}
}
