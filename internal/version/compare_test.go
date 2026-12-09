package version

import "testing"

func TestCompare(t *testing.T) {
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
		got, err := Compare(c.a, c.b)
		if err != nil || got != c.want {
			t.Errorf("Compare(%q, %q) = %d, %v; want %d", c.a, c.b, got, err, c.want)
		}
	}
	for _, bad := range []string{"dev", "", "v1.2", "v1.2.3-4-gabc", "v1.2.x", "v1.2.3.4", "v01.2.3"} {
		if _, err := Compare(bad, "v1.0.0"); err == nil {
			t.Errorf("Compare(%q) should fail", bad)
		}
		if _, err := Compare("v1.0.0", bad); err == nil {
			t.Errorf("Compare(_, %q) should fail", bad)
		}
	}
}
