package patches

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
)

func testSet(t *testing.T, version string) (*Set, []byte) {
	t.Helper()
	s := *Bundled()
	s.Version = version
	b, err := s.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return &s, b
}

func TestBundled(t *testing.T) {
	s := Bundled()
	if len(s.Patches) != len(List()) || s.Version != BundledVersion {
		t.Fatalf("%d patches, version %q", len(s.Patches), s.Version)
	}
	for _, p := range s.Patches {
		if !strings.Contains(p.Rules, "SecRule") || p.Advisory == "" {
			t.Errorf("%s: %+v", p.ID, p)
		}
	}
}

func TestVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	other, _, _ := ed25519.GenerateKey(nil)
	_, data := testSet(t, "2026-12-19")
	sig := Sign(data, priv)

	s, err := Verify(data, sig, []ed25519.PublicKey{other, pub})
	if err != nil || s.Version != "2026-12-19" || len(s.Patches) != len(Bundled().Patches) {
		t.Fatalf("%v %+v", err, s)
	}
	if _, err := Verify(data, sig, []ed25519.PublicKey{other}); !errors.Is(err, ErrSignature) {
		t.Errorf("another key: %v", err)
	}
	tampered := bytes.Replace(data, []byte("deny"), []byte("pass"), 1)
	if _, err := Verify(tampered, sig, []ed25519.PublicKey{pub}); !errors.Is(err, ErrSignature) {
		t.Errorf("tampered: %v", err)
	}
	if _, err := Verify(data, []byte("not base64!"), []ed25519.PublicKey{pub}); !errors.Is(err, ErrSignature) {
		t.Errorf("garbage signature: %v", err)
	}

	// Signed, but wrong: refused all the same
	for name, edit := range map[string]func(*Set){
		"newer format":    func(s *Set) { s.Format = Format + 1 },
		"bundled version": func(s *Set) { s.Version = BundledVersion },
		"not a date":      func(s *Set) { s.Version = "latest" },
		"include":         func(s *Set) { s.Patches[0].Rules += "\nInclude /etc/passwd\n" },
		"engine off":      func(s *Set) { s.Patches[0].Rules = "SecRuleEngine Off\n" + s.Patches[0].Rules },
		"rule out of range": func(s *Set) {
			s.Patches[0].Rules = strings.Replace(s.Patches[0].Rules, "id:3000100", "id:942100", 1)
		},
		"no rules":   func(s *Set) { s.Patches[0].Rules = "# nothing\n" },
		"twice":      func(s *Set) { s.Patches[1] = s.Patches[0] },
		"bad CVE":    func(s *Set) { s.Patches[0].CVEs = []string{"CVE-1"} },
		"no patches": func(s *Set) { s.Patches = nil },
	} {
		s, _ := testSet(t, "2026-12-19")
		s.Patches = append([]SetPatch(nil), s.Patches...)
		edit(s)
		b, _ := s.Marshal()
		if _, err := Verify(b, Sign(b, priv), []ed25519.PublicKey{pub}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A field this format doesn't know
	b := bytes.Replace(data, []byte(`"format": 1,`), []byte(`"format": 1, "extra": true,`), 1)
	if _, err := Verify(b, Sign(b, priv), []ed25519.PublicKey{pub}); err == nil {
		t.Error("unknown field accepted")
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"2026-12-19", "2026-12-20", -1},
		{"2026-12-19.2", "2026-12-19", 1},
		{"2026-12-19.10", "2026-12-19.9", 1},
		{"2026-12-19", "2026-12-19", 0},
		{BundledVersion, "2020-01-01", -1},
	} {
		if got, ok := CompareVersions(c.a, c.b); !ok || got != c.want {
			t.Errorf("%s vs %s: %d %v", c.a, c.b, got, ok)
		}
	}
	if _, ok := CompareVersions("2026-12-19", "v1"); ok {
		t.Error("v1 is a version")
	}
}

func TestDiff(t *testing.T) {
	from := Bundled()
	to, _ := testSet(t, "2026-12-19")
	to.Patches = append([]SetPatch(nil), to.Patches[1:]...)
	to.Patches[0].Rules += "\n# changed\n"
	extra := to.Patches[len(to.Patches)-1]
	extra.ID = "VP-0099"
	to.Patches = append(to.Patches, extra)
	c := Diff(from, to)
	if strings.Join(c.Added, ",") != "VP-0099" || strings.Join(c.Removed, ",") != "VP-0001" ||
		strings.Join(c.Changed, ",") != "VP-0002" {
		t.Fatalf("%+v", c)
	}
	if !Diff(from, from).Empty() {
		t.Error("a set changes from itself")
	}
}

func TestKnownCurrent(t *testing.T) {
	defer SetCurrent(nil)
	if Known("VP-0099") {
		t.Fatal("VP-0099 known")
	}
	s, _ := testSet(t, "2026-12-19")
	extra := s.Patches[0]
	extra.ID = "VP-0099"
	s.Patches = append(append([]SetPatch(nil), s.Patches...), extra)
	SetCurrent(s)
	if !Known("VP-0099") || !Known("VP-0001") {
		t.Error("the current set's patches aren't known")
	}
}

func TestTrustedKeys(t *testing.T) {
	if len(TrustedKeys()) == 0 {
		t.Fatal("no trusted key")
	}
	if _, err := KeyFromSeed("short"); err == nil {
		t.Error("a bad seed")
	}
}
