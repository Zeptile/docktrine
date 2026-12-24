package postgres

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/managed"
)

func TestGaps(t *testing.T) {
	name := func(timeline, log, seg string) string {
		return "000000" + timeline + "000000" + log + "000000" + seg
	}
	when := func(s int64) time.Time { return time.Unix(s, 0).UTC() }
	files := strings.Join([]string{
		// Older than the oldest snapshot: what is missing there doesn't matter
		name("01", "00", "02") + "-aa.zst 50",
		name("01", "00", "FE") + "-aa.zst 100",
		name("01", "00", "FF") + "-aa.zst 110",
		name("01", "01", "00") + "-aa.zst 120",
		name("01", "01", "04") + "-aa.zst 200",
		name("01", "01", "05") + "-aa.zst 210",
		// The next timeline goes on in the same piece, without a snapshot
		name("02", "01", "05") + "-aa.zst 215",
		name("02", "01", "06") + "-aa.zst 220",
		name("02", "01", "09") + "-aa.zst 300",
		"000000010000000100000005.00000028.backup-aa 1",
	}, "\n")
	snapshots := []managed.StoredSnapshot{
		{WALStart: name("01", "01", "05"), Stop: when(212)},
		{WALStart: name("01", "00", "FE"), Stop: when(105)},
	}
	got, err := gaps(snapshots, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].From.Equal(when(120)) || got[0].To == nil || !got[0].To.Equal(when(212)) ||
		!got[1].From.Equal(when(212)) || got[1].To != nil {
		t.Errorf("%+v", got)
	}
	// Restored in place, then gone back: the first timeline goes on
	back := strings.Join([]string{
		name("01", "00", "01") + "-aa.zst 100", name("01", "00", "02") + "-aa.zst 110", name("01", "00", "03") + "-aa.zst 120",
		name("02", "00", "02") + "-aa.zst 130", name("02", "00", "03") + "-aa.zst 140",
		name("01", "00", "04") + "-aa.zst 150", name("01", "00", "05") + "-aa.zst 160",
	}, "\n")
	first, second, third := managed.StoredSnapshot{WALStart: name("01", "00", "01"), Stop: when(101)},
		managed.StoredSnapshot{WALStart: name("02", "00", "03"), Stop: when(135)}, managed.StoredSnapshot{WALStart: name("01", "00", "05"), Stop: when(155)}
	if got, err := gaps([]managed.StoredSnapshot{third, second, first}, back); err != nil || len(got) != 2 ||
		!got[0].From.Equal(when(120)) || !got[0].To.Equal(when(135)) || !got[1].From.Equal(when(140)) || !got[1].To.Equal(when(155)) {
		t.Errorf("gone back: %+v %v", got, err)
	}
	if got, err := gaps([]managed.StoredSnapshot{first}, strings.Join(strings.Split(back, "\n")[:5], "\n")); err != nil || len(got) != 1 ||
		!got[0].From.Equal(when(120)) || got[0].To != nil {
		t.Errorf("restored in place, without a snapshot yet: %+v %v", got, err)
	}
	if got, err := gaps(nil, files); err != nil || len(got) != 0 {
		t.Errorf("without a snapshot: %+v %v", got, err)
	}
}

func TestPlain(t *testing.T) {
	for in, want := range map[string]string{
		"ERROR: [041]: unable to open file '/a' for read: [13] Permission denied;        HINT: is it there?": "unable to open file '/a' for read: [13] Permission denied",
		"FileOpenError: unable to open file; HINT: x; HINT: y":                                               "unable to open file",
		"exited with 137": "exited with 137",
	} {
		if got := plain(errors.New(in)).Error(); got != want {
			t.Errorf("%q", got)
		}
	}
}

func TestParseArchiving(t *testing.T) {
	const conf = "abc"
	out := conf + "  -\n" + separator + "\ntools\ndocker-init\n" + separator + "\n  100 1000\n  50 500\n" + separator + "\n103\nunable to write\nmore\n\n" + separator + "\n1 40\n" + separator + "\n" +
		`{"command" : "` + archiveCommand + `", "waiting" : 3, "behind" : 90.5}`
	a, err := parseArchiving(out, conf, nil)
	if err != nil {
		t.Fatal(err)
	}
	behind := managed.Backlog{Waiting: 3, WaitingBytes: 3 * segmentBytes, Behind: 90500 * time.Millisecond, Error: "unable to write"}
	want := managed.Archiving{On: true, Backlog: behind, Node: behind,
		Data: managed.Disk{Free: 100, Total: 1000}, Store: managed.Disk{Free: 50, Total: 500}}
	if *a != want {
		t.Errorf("%+v", *a)
	}
	if a, err := parseArchiving(out, "another", nil); err != nil || a.On {
		t.Errorf("with another config: %+v %v", a, err)
	}
	// PostgreSQL as the first process, and a command from before
	for old, instead := range map[string]string{"docker-init": "postgres", archiveCommand: "true"} {
		if a, err := parseArchiving(strings.Replace(out, old, instead, 1), conf, nil); err != nil || a.On || !a.Outdated {
			t.Errorf("with %s: %+v %v", instead, a, err)
		}
	}
	// With S3, the node has some of what waits already, or all of it
	some := managed.Backlog{Waiting: 2, WaitingBytes: 2 * segmentBytes, Behind: 40 * time.Second, Error: "unable to write"}
	if a, err := parseArchiving(out, conf, &managed.S3{}); err != nil || a.Backlog != behind || a.Node != some {
		t.Errorf("with S3: %+v %v", a, err)
	}
	if a, err := parseArchiving(strings.Replace(out, "1 40", "3 -1", 1), conf, &managed.S3{}); err != nil || a.Waiting != 3 || a.Node != (managed.Backlog{}) {
		t.Errorf("all on the node: %+v %v", a, err)
	}
	if _, err := parseArchiving("nonsense", conf, nil); err == nil {
		t.Error("nonsense is read")
	}
}
