package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/managed"
)

// Whoever may change settings isn't the superuser: some settings run
// programs, load libraries or say where files are, and others hold up
// snapshots and replicas. So only what is in these categories of
// pg_settings can be changed, or named here, but for some in them.
var (
	openCategories = []string{
		"Client Connection Defaults / Locale and Formatting",
		"Client Connection Defaults / Statement Behavior",
		"Connections and Authentication / TCP Settings",
		"Customized Options",
		"Lock Management",
		"Query Tuning / ",
		"Reporting and Logging / What to Log",
		"Reporting and Logging / When to Log",
		"Resource Usage / ",
		"Statistics / ",
		"Autovacuum", "Vacuuming / ",
		"Version and Platform Compatibility / Previous PostgreSQL Versions",
		"Write-Ahead Log / Checkpoints",
	}
	openSettings = []string{"max_connections", "gin_fuzzy_search_limit", "synchronous_commit", "commit_delay", "commit_siblings",
		"wal_buffers", "wal_compression", "wal_skip_threshold", "wal_writer_delay", "wal_writer_flush_after"}
	closedSettings = []string{"session_replication_role", "transaction_deferrable", "transaction_isolation", "transaction_read_only",
		"shared_memory_type", "dynamic_shared_memory_type", "lo_compat_privileges", "client_encoding", "application_name", "log_timezone"}
)

func open(name, category string) bool {
	name = strings.ToLower(name)
	return !slices.Contains(closedSettings, name) && (slices.Contains(openSettings, name) ||
		slices.ContainsFunc(openCategories, func(c string) bool { return strings.HasPrefix(category, c) }))
}

var settingPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*(\.[a-z_][a-z0-9_]*)?$`)

// quoted is a value as a config file has it, where backslashes count too.
func quoted(value string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `''`).Replace(value) + "'"
}

func settingsFile(settings map[string]string) string {
	var b strings.Builder
	b.WriteString("# Written by Docktrine: change them with docktrine db settings\n")
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		fmt.Fprintf(&b, "%s = %s\n", name, quoted(settings[name]))
	}
	return b.String()
}

var configLine = regexp.MustCompile(`(?m)^(\w+) = '(.*)'$`)

// presets are the values in Docktrine's own config, by name.
func (d Driver) presets(db managed.Spec, in managed.Instance) map[string]string {
	values := map[string]string{}
	for _, m := range configLine.FindAllStringSubmatch(d.Files(db, in)[0].Data, -1) {
		values[strings.ToLower(m[1])] = m[2]
	}
	return values
}

// row is what pg_settings says of a setting.
type row struct {
	Name, Category, Context, Type, About string
	Boot, Unit                           *string
	Options                              []string
}

func settingsRows(ctx context.Context, n managed.Node, in managed.Instance) ([]row, error) {
	out, err := sql(ctx, n, in, `SELECT json_agg(json_build_object('name', name, 'category', category, 'context', context, 'type', vartype,
		'about', short_desc, 'boot', boot_val, 'unit', unit, 'options', enumvals) ORDER BY lower(name)) FROM pg_settings`)
	if err != nil {
		return nil, err
	}
	var rows []row
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, fmt.Errorf("reading its answer: %w", err)
	}
	return rows, nil
}

var units = map[string]struct {
	base  int64
	steps []string
	sizes []int64
}{
	"B":    {1, []string{"GB", "MB", "kB", "B"}, []int64{1 << 30, 1 << 20, 1 << 10, 1}},
	"kB":   {1 << 10, []string{"GB", "MB", "kB"}, []int64{1 << 30, 1 << 20, 1 << 10}},
	"8kB":  {8 << 10, []string{"GB", "MB", "kB"}, []int64{1 << 30, 1 << 20, 1 << 10}},
	"MB":   {1 << 20, []string{"GB", "MB"}, []int64{1 << 30, 1 << 20}},
	"16MB": {16 << 20, []string{"GB", "MB"}, []int64{1 << 30, 1 << 20}},
	"ms":   {1, []string{"d", "h", "min", "s", "ms"}, []int64{86400000, 3600000, 60000, 1000, 1}},
	"s":    {1000, []string{"d", "h", "min", "s"}, []int64{86400000, 3600000, 60000, 1000}},
	"min":  {60000, []string{"d", "h", "min"}, []int64{86400000, 3600000, 60000}},
}

// readable is a raw value of pg_settings with its unit, as SHOW has it.
func readable(raw, unit string) string {
	u, ok := units[unit]
	n, err := strconv.ParseInt(raw, 10, 64)
	// 0 and -1 mean something else: off, or by another setting
	if !ok || err != nil || n <= 0 {
		return raw
	}
	n *= u.base
	for i, size := range u.sizes {
		if n%size == 0 {
			return strconv.FormatInt(n/size, 10) + u.steps[i]
		}
	}
	return raw + unit
}

func str(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (r row) setting(presets map[string]string) managed.Setting {
	name := strings.ToLower(r.Name)
	s := managed.Setting{Name: name, Type: r.Type, About: r.About, Options: r.Options, Restart: r.Context == "postmaster"}
	var ok bool
	if s.Preset, ok = presets[name]; !ok {
		s.Preset = readable(str(r.Boot), str(r.Unit))
	}
	return s
}

func (d Driver) Settings(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) ([]managed.Setting, error) {
	rows, err := settingsRows(ctx, n, in)
	if err != nil {
		return nil, err
	}
	presets, list := d.presets(db, in), []managed.Setting{}
	for _, r := range rows {
		if open(r.Name, r.Category) {
			list = append(list, r.setting(presets))
		}
	}
	return list, nil
}

// PostgreSQL reads a value itself, with its units, range and spelling, and
// says how it understood it. It ends before it looks at the data.
const readValues = `for pair; do
	if out=$(postgres -D "$PGDATA" -c "$pair" -C "${pair%%=*}" 2>/dev/null); then echo "ok $out"
	else postgres -D "$PGDATA" -c "$pair" -C "${pair%%=*}" 2>&1 | tr '\n' ' ' | sed 's/^/no /'; echo; fi
done`

var (
	fatal    = regexp.MustCompile(`FATAL:\s+(.*?)(?:\s+\S+ \S+ \S+ \[\d+\] (HINT):\s+(.*))?\s*$`)
	bytesOut = regexp.MustCompile(`^\d+$`)
)

func (d Driver) CheckSettings(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, values map[string]*string) ([]managed.SettingCheck, error) {
	if len(values) == 0 {
		return nil, nil
	}
	rows, err := settingsRows(ctx, n, in)
	if err != nil {
		return nil, err
	}
	known := map[string]row{}
	for _, r := range rows {
		known[strings.ToLower(r.Name)] = r
	}
	presets := d.presets(db, in)
	list, pairs, asked := []managed.SettingCheck{}, []string{}, []int{}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		value := values[name]
		r, ok := known[name]
		c := managed.SettingCheck{Setting: managed.Setting{Name: name}, Value: value}
		if ok {
			c.Setting = r.setting(presets)
		}
		switch {
		case !ok || !settingPattern.MatchString(name):
			c.Problem = fmt.Sprintf("PostgreSQL %s has no setting %q", db.Version, name)
		case !open(r.Name, r.Category):
			c.Problem, c.Closed = name+" is Docktrine's own", true
		case value == nil:
		case len(*value) > 1000 || strings.ContainsFunc(*value, func(r rune) bool { return r < ' ' || r == 127 }):
			c.Problem = "the value of " + name + " is too long, or has characters that can't be in one"
		default:
			pairs, asked = append(pairs, name+"="+*value), append(asked, len(list))
		}
		list = append(list, c)
	}
	if len(pairs) == 0 {
		return list, nil
	}
	out, err := n.Exec(ctx, in.Container, user, append([]string{"sh", "-c", readValues, "sh"}, pairs...)...)
	if err != nil {
		return nil, fmt.Errorf("checking the values: %w", err)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != len(asked) {
		return nil, fmt.Errorf("checking the values: %d answers of %d", len(lines), len(asked))
	}
	for k, i := range asked {
		c := &list[i]
		raw, fine := strings.CutPrefix(lines[k], "ok")
		raw = strings.TrimPrefix(raw, " ")
		if fine {
			c.Raw = raw
			if u, ok := units[str(known[c.Name].Unit)]; ok && strings.HasSuffix(str(known[c.Name].Unit), "B") && bytesOut.MatchString(raw) {
				if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
					c.Bytes = v * u.base
				}
			}
			continue
		}
		c.Problem = strings.TrimSpace(strings.TrimPrefix(lines[k], "no"))
		if m := fatal.FindStringSubmatch(c.Problem); m != nil {
			c.Problem = m[1]
			if m[2] != "" {
				c.Problem += ". " + strings.TrimSpace(m[3])
			}
		}
	}
	return list, nil
}

// TrySettings has nothing of the database in it but its config: no volume,
// no network, and as much memory as the database will have.
func (d Driver) TrySettings(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) error {
	files := d.Files(db, in)
	h := managed.Helper{Stanza: in.Stanza, Image: db.Image, Memory: int64(db.MemoryMB) << 20, ShmSize: d.Container(db, in).ShmSize,
		Env: []string{"CONFIG=" + files[0].Data, "SETTINGS=" + settingsFile(db.Settings)},
		Cmd: []string{"sh", "-euc", `export PGDATA=/tmp/try/data
mkdir /tmp/try
printf '%s' "$CONFIG" >/tmp/try/postgresql.conf
printf '%s' "$SETTINGS" >/tmp/try/settings.conf
chown -R postgres:postgres /tmp/try
gosu postgres initdb -D /tmp/try/data --username=postgres --auth=trust --no-sync --encoding=UTF8 --locale=en_US.utf8 >/dev/null
gosu postgres postgres -c config_file=/tmp/try/postgresql.conf -c data_directory=/tmp/try/data -c hba_file=/tmp/try/data/pg_hba.conf \
	-c ident_file=/tmp/try/data/pg_ident.conf -c listen_addresses= -c unix_socket_directories=/tmp/try >/tmp/try/log 2>&1 &
pid=$!
for i in $(seq 60); do
	if gosu postgres pg_isready -q -h /tmp/try; then kill -INT $pid; wait $pid || true; exit 0; fi
	if ! kill -0 $pid 2>/dev/null; then { grep -E 'FATAL|HINT' /tmp/try/log || cat /tmp/try/log; } | tail -n 3; exit 1; fi
	sleep 1
done
echo "it didn't answer in a minute"
exit 1`}}
	_, err := n.Helper(ctx, h)
	return err
}

func (Driver) Reload(ctx context.Context, n managed.Node, in managed.Instance, checked []managed.SettingCheck) error {
	// What only waits for a restart is no mistake
	wrong, err := sql(ctx, n, in, "SELECT pg_reload_conf()\n\\g /dev/null\nSELECT string_agg(COALESCE(name, sourcefile) || ': ' || error, '; ') FROM pg_file_settings WHERE error IS NOT NULL AND error != 'setting could not be applied'")
	if err != nil {
		return err
	}
	if wrong != "" {
		return errors.New("its config has mistakes: " + wrong)
	}
	want := []string{}
	for _, c := range checked {
		if c.Value != nil {
			want = append(want, "("+literal(c.Name)+", "+literal(c.Raw)+")")
		}
	}
	if len(want) == 0 {
		return nil
	}
	// Every new connection starts with what the server has by then. One set
	// closer, such as for a role, doesn't say
	query := `SELECT string_agg(s.name, ', ') FROM (VALUES ` + strings.Join(want, ", ") + `) w (name, raw) JOIN pg_settings s ON lower(s.name) = w.name
		WHERE s.setting != w.raw AND s.source IN ('configuration file', 'default')`
	for tries := 0; ; tries++ {
		still, err := sql(ctx, n, in, query)
		if err != nil || still == "" {
			return err
		}
		if tries == 10 {
			return fmt.Errorf("PostgreSQL didn't take the new value of %s", still)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
