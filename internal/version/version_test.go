package version

import "testing"

func TestIsRelease(t *testing.T) {
	for v, want := range map[string]bool{
		"v0.4.0":                  true,
		"v1.12.3":                 true,
		"dev":                     false,
		"v0.4.0-3-gabc1234":       false,
		"v0.4.0-dirty":            false,
		"v0.4.0-3-gabc1234-dirty": false,
		"abc1234":                 false,
	} {
		Version = v
		if got := IsRelease(); got != want {
			t.Errorf("IsRelease(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestString(t *testing.T) {
	Version, Commit = "v0.4.0", "abc1234"
	if got := String(); got != "v0.4.0 (abc1234)" {
		t.Errorf("got %q", got)
	}
	Version = "v0.4.0-3-gabc1234"
	if got := String(); got != "v0.4.0-3-gabc1234" {
		t.Errorf("got %q", got)
	}
}
