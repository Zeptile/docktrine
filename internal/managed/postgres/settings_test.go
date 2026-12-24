package postgres

import (
	"strings"
	"testing"
)

func TestReadable(t *testing.T) {
	for _, c := range [][3]string{
		{"16384", "kB", "16MB"}, {"1000", "kB", "1000kB"}, {"16384", "8kB", "128MB"}, {"64", "16MB", "1GB"}, {"300", "s", "5min"}, {"1000", "ms", "1s"},
		{"1500", "ms", "1500ms"}, {"-1", "kB", "-1"}, {"0", "ms", "0"}, {"100", "", "100"}, {"0.9", "", "0.9"}, {"on", "", "on"},
	} {
		if got := readable(c[0], c[1]); got != c[2] {
			t.Errorf("%s %s: %s, want %s", c[0], c[1], got, c[2])
		}
	}
}

// A value can't end its line or its quotes and become another setting.
func TestSettingsFileQuotes(t *testing.T) {
	got := settingsFile(map[string]string{"work_mem": "8MB", "log_line_prefix": `it's \ '`})
	if !strings.HasSuffix(got, "log_line_prefix = 'it''s \\\\ '''\nwork_mem = '8MB'\n") {
		t.Errorf("%s", got)
	}
}

// What snapshots, replicas and the way in depend on stays Docktrine's.
func TestOpenSettings(t *testing.T) {
	for name, category := range map[string]string{
		"archive_command": "Write-Ahead Log / Archiving", "wal_level": "Write-Ahead Log / Settings", "listen_addresses": "Connections and Authentication / Connection Settings",
		"data_directory": "File Locations", "fsync": "Write-Ahead Log / Settings", "shared_preload_libraries": "Client Connection Defaults / Shared Library Preloading",
		"ssl": "Connections and Authentication / SSL", "log_directory": "Reporting and Logging / Where to Log",
	} {
		if open(name, category) {
			t.Errorf("%s can be changed", name)
		}
	}
	for name, category := range map[string]string{
		"work_mem": "Resource Usage / Memory", "max_connections": "Connections and Authentication / Connection Settings",
		"statement_timeout": "Client Connection Defaults / Statement Behavior", "log_min_duration_statement": "Reporting and Logging / When to Log",
	} {
		if !open(name, category) {
			t.Errorf("%s can't be changed", name)
		}
	}
}

func TestCheckUser(t *testing.T) {
	d := Driver{}
	for _, bad := range []string{"", "Maria", "postgres", "shop_a", "x;y", "a b", strings.Repeat("x", 61)} {
		if err := d.CheckUser(bad); err == nil || strings.Contains(err.Error(), "database") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if err := d.CheckUser("maria-2"); err != nil {
		t.Error(err)
	}
	for _, x := range d.Extensions() {
		if x.Name == "" || x.About == "" || x.Missing != (x.Name == "postgis" || x.Name == "vector") {
			t.Errorf("%+v", x)
		}
	}
}
