package deploy

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// What a security profile got in the way of, read from an app's own log
// lines: programs say it in the words of the system's errors, whatever
// they're written in.

var (
	absolutePath = regexp.MustCompile("(?:^|[\\s'\"`(=\\[])(/[^\\s'\"`:,;()\\[\\]]*[^\\s'\"`:,;()\\[\\].])")
	readOnlyText = regexp.MustCompile(`(?i)(read-only file ?system|\bEROFS\b)(\??)`)
	deniedText   = regexp.MustCompile(`(?i)(permission denied|\bEACCES\b)`)
	refusedText  = regexp.MustCompile(`(?i)(operation not permitted|\bEPERM\b)`)
	execText     = regexp.MustCompile(`(?i)\bexec\b.*(operation not permitted)`)
	switchText   = regexp.MustCompile(`(?i)(chown|changing ownership|set(re|res)?[ug]id|setgroups|initgroups|switching to|gosu|su-exec|setpriv|setting groups)`)
	setuidText   = regexp.MustCompile(`(?i)(no new privileges|must be setuid|effective uid is not 0|must be owned by uid 0 and have the setuid bit)`)
	threadText   = regexp.MustCompile(`(?i)(can't start new thread|pthread_create|unable to create (new )?native thread|newosproc|can't fork|fork.*resource temporarily unavailable)`)
	noUserText   = regexp.MustCompile(`(?i)unable to find (user|group) ([^\s:]+)`)
)

// reasonsIn reads what s got in the way of from one container's lines.
// mounts are where its volumes are, by path.
func reasonsIn(lines []string, s manifest.Security, service string, mounts map[string]string) []database.TrialReason {
	s = *s.Resolved()
	out := []database.TrialReason{}
	add := func(text, setting string) {
		r := database.TrialReason{Service: service, Text: text, Add: setting}
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	mountOf := func(p string) string {
		best := ""
		for at := range mounts {
			if (p == at || strings.HasPrefix(p, strings.TrimSuffix(at, "/")+"/")) && len(at) > len(best) {
				best = at
			}
		}
		return best
	}
	as := "the image's user"
	if s.User != "" {
		as = "user " + s.User
	}
	dirs := []string{}
	unnamed := false
	for _, line := range lines {
		if m := readOnlyText.FindStringSubmatchIndex(line); m != nil && s.Profile == manifest.ProfileStrict {
			// nginx only wonders, and goes on
			if m[4] != m[5] {
				continue
			}
			p := pathNear(line, m[0], m[1])
			switch {
			case p == "":
				unnamed = true
			case mountOf(p) != "":
				// Mounted read-only, whatever the profile
			case strings.HasPrefix(p, "/proc/") || strings.HasPrefix(p, "/sys/"):
				add("it changes the kernel's settings ("+p+"), which no app may", "")
			default:
				dir := path.Dir(p)
				// Not all of /var for a directory it makes in it
				if dir == "/" || newDirText.MatchString(line) && strings.Count(dir, "/") == 1 {
					dir = p
				}
				if !slices.Contains(dirs, dir) && !slices.Contains(s.Writable, dir) {
					dirs = append(dirs, dir)
				}
			}
			continue
		}
		if setuidText.MatchString(line) {
			add("it uses sudo or another setuid program, which only the docker profile allows", "profile: docker")
			continue
		}
		if threadText.MatchString(line) && s.Profile != manifest.ProfileDocker {
			limit := s.Pids
			if limit == 0 {
				limit = map[string]int64{manifest.ProfileDefault: defaultPids, manifest.ProfileStrict: strictPids}[s.Profile]
			}
			add(fmt.Sprintf("it wants more than the %d processes and threads it may have", limit), fmt.Sprintf("pids: %d", 2*limit))
			continue
		}
		if m := noUserText.FindStringSubmatch(line); m != nil {
			add(fmt.Sprintf("its image has no %s called %s: give a number instead", strings.ToLower(m[1]), m[2]), "")
			continue
		}
		if m := execText.FindStringSubmatchIndex(line); m != nil {
			p := pathNear(line, m[2], m[3])
			if p == "" {
				p = "it"
			}
			looser := manifest.ProfileDefault
			if s.Profile == manifest.ProfileDefault {
				looser = manifest.ProfileDocker
			}
			add(fmt.Sprintf("its program (%s) can't start without a capability the %s profile takes away", p, s.Profile), "profile: "+looser)
			continue
		}
		if m := refusedText.FindStringIndex(line); m != nil {
			if switchText.MatchString(line) && s.Profile == manifest.ProfileStrict {
				add("it starts as root, and changes files' owner or its own user by itself", "user: root, cap_add: [CHOWN, SETGID, SETUID]")
			} else if p := pathNear(line, m[0], m[1]); p != "" {
				add(fmt.Sprintf("something it does with %s isn't allowed under the %s profile", p, s.Profile), "")
			}
			continue
		}
		if m := deniedText.FindStringIndex(line); m != nil {
			p := pathNear(line, m[0], m[1])
			if at := mountOf(p); p != "" && at != "" {
				add(fmt.Sprintf("it can't use %s, in its volume at %s, as %s: give the volume's files to that user first", p, at, as), "")
			} else if p != "" {
				add(fmt.Sprintf("it can't open %s as %s", p, as), "")
			}
		}
	}
	if len(dirs) > 0 {
		text := "it writes to " + andList(dirs) + ", which the strict profile makes read-only: add " + plural(len(dirs), "it", "them") + " to `writable`"
		if slices.ContainsFunc(dirs, func(d string) bool { return !scratch(d) }) {
			text += ". What the image has there is hidden then, so use a volume for what it needs or should keep"
		}
		add(text, "writable: ["+strings.Join(append(slices.Clone(s.Writable), dirs...), ", ")+"]")
	} else if unnamed {
		add("it writes to its own filesystem, which the strict profile makes read-only; its log doesn't say where", "")
	}
	return out
}

// newDirText is a line about a directory the app makes, not a file in one.
var newDirText = regexp.MustCompile(`(?i)\bmkdir\b|\b(create|make|creating|making) (the )?director`)

// scratch says whether images normally keep nothing they need in dir.
func scratch(dir string) bool {
	for _, d := range []string{"/run", "/tmp", "/var/run", "/var/cache", "/var/tmp", "/var/log", "/var/lock"} {
		if dir == d || strings.HasPrefix(dir, d+"/") {
			return true
		}
	}
	return false
}

// pathNear is the path a line talks about: the last one before the error
// (from), or the first after it (to).
func pathNear(line string, from, to int) string {
	if all := absolutePath.FindAllStringSubmatch(line[:from], -1); len(all) > 0 {
		return path.Clean(all[len(all)-1][1])
	}
	if m := absolutePath.FindStringSubmatch(line[to:]); m != nil {
		return path.Clean(m[1])
	}
	return ""
}

func andList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// appLines are the app's own lines in a deployment's log, by service ("" for
// an image), and the lines Docker's tools printed under "".
func appLines(log string) map[string][]string {
	out := map[string][]string{}
	service := ""
	for _, line := range strings.Split(log, "\n") {
		if rest, ok := strings.CutPrefix(line, "Last log lines from "); ok {
			service = strings.TrimSuffix(rest, ":")
		} else if rest, ok := strings.CutPrefix(line, "  | "); ok {
			out[service] = append(out[service], rest)
		} else {
			service = ""
			if rest, ok := strings.CutPrefix(line, "FAILED: "); ok {
				out[""] = append(out[""], rest)
			}
		}
	}
	return out
}
