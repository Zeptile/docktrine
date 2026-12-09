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

func TestCompare(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
		ok   bool
	}{
		{"v0.4.0", "v0.4.0", 0, true},
		{"v0.3.2", "v0.4.0", -1, true},
		{"v0.10.0", "v0.9.9", 1, true},
		{"v1.0.0", "v0.99.99", 1, true},
		{"0.4.1", "v0.4.0", 1, true},
		{"v0.4.0", "v0.4.0-3-gabc1234", 0, false},
		{"dev", "v0.4.0", 0, false},
		{"v0.4", "v0.4.0", 0, false},
		{"v0.04.0", "v0.4.0", 0, false},
		{"v0.-1.0", "v0.4.0", 0, false},
		{"v0.+1.0", "v0.4.0", 0, false},
	} {
		got, ok := Compare(tc.a, tc.b)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Compare(%q, %q) = %d, %v; want %d, %v", tc.a, tc.b, got, ok, tc.want, tc.ok)
		}
	}
	if _, ok := Compare(MinCLI, MinCLI); !ok {
		t.Errorf("MinCLI %q isn't a release version", MinCLI)
	}
}
