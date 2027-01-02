package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// objects runs the program and returns what it printed.
func objects(t *testing.T, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errs strings.Builder
	err = run(args, strings.NewReader(stdin), &out, &errs)
	return out.String(), errs.String(), err
}

func TestDirFindsEveryDamage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "files")
	list := filepath.Join(t.TempDir(), "list")
	for _, args := range [][]string{{"-prefix", "a"}, {"-prefix", "b", "-sync"}} {
		args = append([]string{"put", "-dir", dir, "-list", list, "-count", "20", "-max", "5000"}, args...)
		if _, stderr, err := objects(t, "", args...); err != nil {
			t.Fatal(err, stderr)
		}
	}
	if stdout, stderr, err := objects(t, "", "check", "-dir", dir, "-list", list); err != nil || stdout != "" {
		t.Fatal(err, stdout, stderr)
	}

	if err := os.Remove(filepath.Join(dir, "a/000003")); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(dir, "b/000004"), 1000); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "b/000005")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "b/000005"), 0o755); err != nil { // can't be read
		t.Fatal(err)
	}
	stdout, stderr, err := objects(t, "", "check", "-dir", dir, "-list", list)
	if err == nil {
		t.Error("damage must be an error")
	}
	for _, want := range []string{"a/000003  missing\n", "b/000004  changed: 1000 bytes", "b/000005  unreadable"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("%q is not in:\n%s", want, stdout)
		}
	}
	if want := "40 checked: 37 good, 1 missing, 1 changed, 1 unreadable"; !strings.Contains(stderr, want) {
		t.Errorf("%q is not in:\n%s", want, stderr)
	}
}

func TestLists(t *testing.T) {
	dir := t.TempDir()
	list, _, err := objects(t, "", "put", "-dir", dir, "-list", "-", "-count", "3", "-prefix", "p")
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Repeat("0", 64) + "  p/000001\n"
	for _, c := range []struct {
		name, list string
		ok         bool
	}{
		{"as written", list, true},
		{"cut off in the last line", list + "abcdef", true},
		{"written again", old + list, true},
		{"an older one last", list + old, false},
		{"empty", "", false},
		{"only half a line", "abcdef", false},
		{"not a list", "hello\n" + list, false},
	} {
		if _, stderr, err := objects(t, c.list, "check", "-dir", dir, "-list", "-"); (err == nil) != c.ok {
			t.Errorf("%s: %v\n%s", c.name, err, stderr)
		}
	}
}

func TestDisk(t *testing.T) {
	dir := t.TempDir()
	list, stderr, err := objects(t, "", "put", "-disk", dir, "-list", "-", "-count", "5", "-max", "5000", "-prefix", "p")
	if err != nil {
		t.Fatal(err, stderr)
	}
	if err := os.Remove(filepath.Join(dir, "p/000003")); err != nil {
		t.Fatal(err)
	}
	if stdout, _, err := objects(t, list, "check", "-disk", dir, "-list", "-"); err == nil || stdout != "p/000003  missing\n" {
		t.Errorf("got %q, %v", stdout, err)
	}
	if _, _, err := objects(t, "", "put", "-disk", dir, "-dir", dir, "-list", "-"); err == nil {
		t.Error("takes two places at once")
	}
}

func TestEncrypted(t *testing.T) {
	dir := t.TempDir()
	list, stderr, err := objects(t, "", "put", "-disk", dir, "-encrypt", "x", "-list", "-", "-count", "3", "-max", "5000", "-prefix", "p")
	if err != nil {
		t.Fatal(err, stderr)
	}
	if stdout, _, err := objects(t, list, "check", "-disk", dir, "-encrypt", "x", "-list", "-"); err != nil {
		t.Errorf("got %q, %v", stdout, err)
	}
	if stdout, _, err := objects(t, list, "check", "-disk", dir, "-encrypt", "y", "-list", "-"); err == nil || strings.Count(stdout, "unreadable") != 3 {
		t.Errorf("with another key: %q, %v", stdout, err)
	}
	if _, _, err := objects(t, list, "check", "-dir", dir, "-encrypt", "x", "-list", "-"); err == nil {
		t.Error("-encrypt is ignored with -dir")
	}
}

func TestS3(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	var mu sync.Mutex
	kept := map[string][]byte{}
	gone := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		switch {
		case gone:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, "<Code>NoSuchBucket</Code>")
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "2"):
			w.WriteHeader(http.StatusServiceUnavailable)
		case r.Method == http.MethodPut:
			kept[r.URL.Path] = body
		case kept[r.URL.Path] == nil:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, "<Code>NoSuchKey</Code>")
		default:
			w.Write(kept[r.URL.Path])
		}
	}))
	defer server.Close()
	bucket := server.URL + "/bucket"

	list, _, err := objects(t, "", "put", "-s3", bucket, "-list", "-", "-count", "5", "-prefix", "p")
	if err == nil || strings.Contains(list, "p/000002") || strings.Count(list, "\n") != 4 {
		t.Fatalf("a refused object must be an error and not be listed: %v\n%s", err, list)
	}
	if _, stderr, err := objects(t, list, "check", "-s3", bucket, "-list", "-"); err != nil {
		t.Fatal(err, stderr)
	}
	delete(kept, "/bucket/p/000000")
	if stdout, _, _ := objects(t, list, "check", "-s3", bucket, "-list", "-"); stdout != "p/000000  missing\n" {
		t.Errorf("got %q", stdout)
	}
	gone = true
	_, stderr, err := objects(t, list, "check", "-s3", bucket, "-list", "-", "-give-up", "1", "-parallel", "1")
	if err == nil || !strings.Contains(err.Error(), "with 3 objects not checked") || !strings.Contains(stderr, "1 checked: 0 good") {
		t.Errorf("giving up must say what was not checked: %v\n%s", err, stderr)
	}
	if _, stderr, _ := objects(t, list, "check", "-s3", bucket, "-list", "-"); !strings.Contains(stderr, "0 missing, 0 changed, 4 unreadable") {
		t.Errorf("without its bucket nothing is known of an object: %s", stderr)
	}
}
