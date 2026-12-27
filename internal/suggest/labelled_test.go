package suggest

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"text/tabwriter"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// labelled is an event of lb/labelled, with who sent it.
type labelled struct {
	lb.WAFEvent
	Kind string `json:"kind"`
	Case string `json:"case"`
}

func readLabelled(t *testing.T, file string) []labelled {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var out []labelled
	lines := bufio.NewScanner(z)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var e labelled
		if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	if lines.Err() != nil || len(out) == 0 {
		t.Fatal("no events:", lines.Err())
	}
	return out
}

// stored is the event as Docktrine's database gives it.
func (e labelled) stored() database.WAFEvent {
	return database.WAFEvent{Gateway: "gateway", Time: e.Time, RequestID: e.RequestID, Client: e.Client, Method: e.Method,
		Path: e.Path, RuleID: e.RuleID, Message: e.Message, Variable: e.Variable, Value: e.Value, Action: e.Action(),
		OverLimit: e.OverLimit, Status: e.Status, ClientOK: e.ClientOK, Credentials: e.Credentials}
}

func hostile(kind string) bool {
	return strings.HasPrefix(kind, "attack-") || strings.HasPrefix(kind, "scan-") || kind == "forged"
}

func name(s Suggestion) string { return fmt.Sprint(s.Rule, " ", s.Path) }

// The bar: no attack is likely, and the app's own requests that only have an
// unusual form are. The events kept in the repository have one attack per
// rule; lb/labelled/run.sh makes them all, and LABELLED says where they are:
//
//	LABELLED=$PWD/dist/labelled go test -run TestBar -v ./internal/suggest
func TestBar(t *testing.T) {
	dir := os.Getenv("LABELLED")
	if dir == "" {
		dir = "../../lb/labelled/events"
	}
	// A crowd that does exactly what customers do can't be told from them.
	// Kept here so nobody takes it for a surprise
	expected := map[string]bool{"attack-foolers 901600-4 911100 /crs-plugin-contract-test/": true}
	own := []string{"911100 /api/bookings/", "911100 /api/profile", "920420 /api/track", "943110 /api/bookings"}
	for _, mode := range []string{"detect", "block"} {
		t.Run(mode, func(t *testing.T) {
			// Each case is judged as if nobody else had come
			cases := map[[3]string][]database.WAFEvent{}
			together := map[string][]database.WAFEvent{}
			for _, e := range readLabelled(t, dir+"/"+mode+".jsonl.gz") {
				k := [3]string{e.Kind, e.Case, e.Route}
				if e.Kind == "browser" {
					k[1] = ""
				}
				cases[k] = append(cases[k], e.stored())
				if e.Kind != "forged" && e.Kind != "attack-foolers" {
					together[e.Route] = append(together[e.Route], e.stored())
				}
			}
			counts := map[string]map[string]int{}
			found := map[string]bool{}
			hostiles := 0
			for k, events := range cases {
				if hostile(k[0]) {
					hostiles++
				}
				if counts[k[0]] == nil {
					counts[k[0]] = map[string]int{}
				}
				counts[k[0]]["cases"]++
				for _, s := range Judge(events, nil) {
					counts[k[0]][s.Answer]++
					if s.Answer != Likely {
						if s.Exclusion != nil || len(s.Against) == 0 {
							t.Errorf("%v: %s is %s: %+v", k, name(s), s.Answer, s)
						}
						continue
					}
					if k[0] == "browser" {
						found[name(s)] = true
					} else if hostile(k[0]) && k[0] != "forged" && !expected[k[0]+" "+k[1]+" "+name(s)] {
						t.Errorf("%v: %s is likely", k, name(s))
					}
				}
			}
			if hostiles < 500 {
				t.Errorf("only %d hostile cases", hostiles)
			}
			if got := slices.Sorted(maps.Keys(found)); !slices.Equal(got, own) {
				t.Errorf("the browser's likely ones: %v, want %v", got, own)
			}
			// Everyone on the route at once: attackers neither add one nor
			// hide or widen the app's
			var all []string
			for _, route := range slices.Sorted(maps.Keys(together)) {
				for _, s := range Judge(together[route], nil) {
					if s.Answer == Likely {
						all = append(all, name(s))
					}
				}
			}
			slices.Sort(all)
			want := slices.Clone(own)
			if mode == "detect" && os.Getenv("LABELLED") == "" {
				// Another such crowd: 4 customers whose attacks only have an
				// odd content type at paranoia 1. With all the attacks there,
				// others on that path give it away
				want = append(want, "920420 /post")
				slices.Sort(want)
			}
			if !slices.Equal(all, want) {
				t.Errorf("together: %v, want %v", all, want)
			}
			var b bytes.Buffer
			w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "kind\tcases\tlikely\tunclear\tleft alone")
			for _, k := range slices.Sorted(maps.Keys(counts)) {
				c := counts[k]
				fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\n", k, c["cases"], c[Likely], c[Unclear], c[LeftAlone])
			}
			w.Flush()
			t.Logf("\n%s", b.String())
		})
	}
}
