package postgres

import "testing"

func TestParseEnded(t *testing.T) {
	for _, tc := range []struct {
		out   string
		at    int64
		clean bool
		bad   bool
	}{
		{out: "Database cluster state:               shut down\nLatest checkpoint location:           2/A0000028\n", at: 2<<32 | 0xA0000028, clean: true},
		// A replica's, and one that was killed: more may have been written
		{out: "Database cluster state:               shut down in recovery\nLatest checkpoint location:           0/28\n", at: 0x28},
		{out: "Database cluster state:               in production\nLatest checkpoint location:           0/28\n", at: 0x28},
		{out: "Database cluster state:               shut down\n", bad: true},
		{out: "Latest checkpoint location:           nonsense\n", bad: true},
		{out: "", bad: true},
	} {
		at, clean, err := parseEnded(tc.out)
		if at != tc.at || clean != tc.clean || (err != nil) != tc.bad {
			t.Errorf("%q: %x, %v, %v", tc.out, at, clean, err)
		}
	}
	for _, s := range []string{"", "1", "/", "0/G", "0/123456789", "-1/0"} {
		if _, err := parseLSN(s); err == nil {
			t.Errorf("%q passed", s)
		}
	}
}
