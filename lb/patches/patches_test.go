package patches

import "testing"

func TestList(t *testing.T) {
	l := List()
	if len(l) < 5 {
		t.Fatalf("%d patches", len(l))
	}
	for _, p := range l {
		if p.ID == "" || len(p.CVEs) == 0 || p.Advisory == "" {
			t.Errorf("%+v", p)
		}
	}
	if !Known("VP-0001") || Known("VP-9999") {
		t.Error("Known")
	}
}
