package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Zeptile/docktrine/internal/managed"
)

const measureQuery = `SELECT json_build_object(
	'size', (SELECT COALESCE(sum(pg_database_size(oid)), 0) FROM pg_database),
	'connections', (SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'client backend' AND pid != pg_backend_pid()),
	'max', current_setting('max_connections')::int)`

func (Driver) Measure(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) (*managed.Measured, error) {
	out, err := n.Exec(ctx, in.Container, user, append([]string{"sh", "-c", `df -B1 --output=avail,used,size ` + dataMount(db.Version) + ` | tail -n 1; exec "$@"`, "sh"},
		append(psql("postgres"), "-c", measureQuery)...)...)
	if err != nil {
		return nil, err
	}
	return parseMeasured(out)
}

func parseMeasured(out string) (*managed.Measured, error) {
	disk, answer, _ := strings.Cut(out, "\n")
	m := &managed.Measured{}
	var used, size int64
	if _, err := fmt.Sscan(disk, &m.Disk.Free, &used, &size); err != nil {
		return nil, fmt.Errorf("reading how much room there is: %w", err)
	}
	// Without what the filesystem keeps for root, which isn't used nor free
	m.Disk.Total = used + m.Disk.Free
	var got struct {
		Size             int64
		Connections, Max int
	}
	if err := json.Unmarshal([]byte(answer), &got); err != nil {
		return nil, fmt.Errorf("reading its answer: %w", err)
	}
	m.SizeBytes, m.Connections, m.MaxConnections = got.Size, got.Connections, got.Max
	return m, nil
}

const (
	// A query that took less than this in all isn't slow
	leastMS = 100
	// Of a query's text
	mostText = 2000
)

// statements has pg_stat_statements answer, in the database postgres, which
// no app uses. Its library is loaded from the start.
var statements = []string{
	"SET client_min_messages = error",
	"CREATE EXTENSION IF NOT EXISTS pg_stat_statements",
	// Someone may have made it elsewhere
	`SELECT set_config('search_path', quote_ident(n.nspname), false) FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace
		WHERE e.extname = 'pg_stat_statements'
\g /dev/null
`}

// The superuser's (10) are Docktrine's and the console's. An app's two roles
// run the same queries, so users don't matter.
var countsQuery = fmt.Sprintf(`SELECT json_build_object(
	'all', (SELECT COALESCE(sum(total_exec_time), 0) FROM pg_stat_statements(false) WHERE userid != 10),
	'queries', (SELECT COALESCE(json_agg(q), '[]') FROM (
		SELECT s.queryid::text AS id, d.datname AS database, sum(s.calls)::bigint AS calls, sum(s.total_exec_time) AS ms
		FROM pg_stat_statements(false) s JOIN pg_database d ON d.oid = s.dbid
		WHERE s.userid != 10 AND s.queryid IS NOT NULL GROUP BY 1, 2 HAVING sum(s.total_exec_time) >= %d) q))`, leastMS)

func (Driver) QueryCounts(ctx context.Context, n managed.Node, in managed.Instance) (*managed.QueryCounts, error) {
	out, err := sql(ctx, n, in, append(statements[:2:2], statements[2]+countsQuery)...)
	if err != nil {
		return nil, err
	}
	c := &managed.QueryCounts{}
	if err := json.Unmarshal([]byte(out), c); err != nil {
		return nil, fmt.Errorf("reading its answer: %w", err)
	}
	return c, nil
}

func (Driver) QueryTexts(ctx context.Context, n managed.Node, in managed.Instance, ids []string) (map[string]string, error) {
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	list := make([]string, len(ids))
	for i, id := range ids {
		list[i] = literal(id)
	}
	out, err := sql(ctx, n, in, append(statements[:2:2], statements[2]+`SELECT COALESCE(json_object_agg(id, text), '{}') FROM (
		SELECT queryid::text AS id, min(query) AS text FROM pg_stat_statements(true)
		WHERE userid != 10 AND queryid::text IN (`+strings.Join(list, ", ")+`) GROUP BY 1) q`)...)
	if err != nil {
		return nil, err
	}
	texts := map[string]string{}
	if err := json.Unmarshal([]byte(out), &texts); err != nil {
		return nil, fmt.Errorf("reading its answer: %w", err)
	}
	for id, text := range texts {
		texts[id] = withoutValues(text)
	}
	return texts, nil
}

var dollarQuote = regexp.MustCompile(`^\$(?:[A-Za-z_\x80-\xff][A-Za-z0-9_\x80-\xff]*)?\$`)

// withoutValues is a query on one line, without comments, and with … for its
// values. PostgreSQL leaves most out itself, but not those in commands such
// as CREATE ROLE, nor always when it's short of room.
func withoutValues(q string) string {
	var b strings.Builder
	space := func() {
		if s := b.String(); s != "" && !strings.HasSuffix(s, " ") {
			b.WriteByte(' ')
		}
	}
	word := func(c byte) bool {
		return c == '_' || c == '$' || c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'z' || c >= 0x80
	}
	// Whether what is before i belongs to a name or a parameter
	inWord := func(i int) bool { return i > 0 && word(q[i-1]) }
	for i := 0; i < len(q); {
		c := q[i]
		rest := q[i:]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			space()
			i++
		case strings.HasPrefix(rest, "--"):
			end := strings.IndexAny(rest, "\r\n")
			if end < 0 {
				end = len(rest)
			}
			space()
			i += end
		case strings.HasPrefix(rest, "/*"):
			depth, j := 1, 2
			for ; j < len(rest) && depth > 0; j++ {
				if strings.HasPrefix(rest[j:], "/*") {
					depth++
					j++
				} else if strings.HasPrefix(rest[j:], "*/") {
					depth--
					j++
				}
			}
			space()
			i += min(j, len(rest))
		case c == '"':
			end := strings.IndexByte(rest[1:], '"')
			if end < 0 {
				b.WriteString("…")
				return finish(b.String())
			}
			b.WriteString(rest[:end+2])
			i += end + 2
		case c == '\'':
			// In E'' a backslash escapes, and in all of them if someone turned
			// standard_conforming_strings off: then where one ends isn't sure
			escapes := i > 0 && q[i-1]|0x20 == 'e' && !inWord(i-1)
			j, unsure := 1, false
			for closed := false; !closed; {
				switch {
				case j >= len(rest):
					b.WriteString("…")
					return finish(b.String())
				case rest[j] == '\\' && escapes:
					j += 2
				case rest[j] == '\\':
					unsure = true
					j++
				case strings.HasPrefix(rest[j:], "''"):
					j += 2
				default:
					closed = rest[j] == '\''
					j++
				}
			}
			b.WriteString("…")
			if unsure {
				return finish(b.String())
			}
			i += j
		case c == '$' && !inWord(i) && dollarQuote.MatchString(rest):
			tag := dollarQuote.FindString(rest)
			b.WriteString("…")
			end := strings.Index(rest[len(tag):], tag)
			if end < 0 {
				return finish(b.String())
			}
			i += len(tag)*2 + end
		case c >= '0' && c <= '9' && !inWord(i):
			j := 0
			for j < len(rest) && (word(rest[j]) || rest[j] == '.') {
				j++
			}
			// A short one says something: LIMIT 10, GROUP BY 1
			if j > 3 {
				b.WriteString("…")
			} else {
				b.WriteString(rest[:j])
			}
			i += j
		default:
			b.WriteByte(c)
			i++
		}
	}
	return finish(b.String())
}

func finish(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > mostText {
		s = s[:mostText]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		s += "…"
	}
	return s
}
