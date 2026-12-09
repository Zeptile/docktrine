package version

import "testing"

func TestCompareCases(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"v0.4.0", "v0.4.0", 0},
		{"0.4.0", "v0.4.0", 0},
		{"v0.4.0", "v0.10.0", -1},
		{"v1.0.0", "v0.99.99", 1},
		{"v0.4.1", "v0.4.0", 1},
	} {
		got, ok := Compare(c.a, c.b)
		if !ok || got != c.want {
			t.Errorf("Compare(%q, %q) = %d, %v; want %d", c.a, c.b, got, ok, c.want)
		}
	}
	for _, bad := range []string{"dev", "", "v1.2", "v1.2.3-4-gabc", "v1.2.x", "v1.2.3.4", "v01.2.3"} {
		if _, ok := Compare(bad, "v1.0.0"); ok {
			t.Errorf("Compare(%q) should fail", bad)
		}
		if _, ok := Compare("v1.0.0", bad); ok {
			t.Errorf("Compare(_, %q) should fail", bad)
		}
	}
}
