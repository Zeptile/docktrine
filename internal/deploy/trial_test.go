package deploy

import (
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
)

func TestReasonsIn(t *testing.T) {
	strict := manifest.Security{Profile: "strict", User: "101"}
	for _, tc := range []struct{ line, text, add string }{
		{`nginx: [emerg] mkdir() "/var/cache/nginx/client_temp" failed (30: Read-only file system)`, "writes to /var/cache/nginx", "writable: [/var/cache/nginx]"},
		{`Error: EROFS: read-only file system, open '/app/.cache/x.json'`, "What the image has there is hidden", "writable: [/app/.cache]"},
		{`OSError: [Errno 30] Read-only file system: '/state'`, "writes to /state,", "writable: [/state]"},
		{`touch: /var/run/app/app.pid: Read-only file system`, "writes to /var/run/app", "writable: [/var/run/app]"},
		{`open /var/lib/x/db: read-only file system`, "writes to /var/lib/x", "writable: [/var/lib/x]"},
		{`mkdir: can't create directory 'cache': Read-only file system`, "doesn't say where", ""},
		// Only a remark: it goes on
		{`info: can not modify /etc/nginx/conf.d/default.conf (read-only file system?)`, "", ""},
		// A volume that's mounted read-only
		{`mkdir: can't create directory '/var/run/': Read-only file system`, "writes to /var/run,", "writable: [/var/run]"},
		{`touch: /config/x: Read-only file system`, "", ""},
		{`sudo: The "no new privileges" flag is set, which prevents sudo from running as root.`, "setuid", "profile: docker"},
		{`RuntimeError: can't start new thread`, "1024 processes", "pids: 2048"},
		{`sh: can't fork: Resource temporarily unavailable`, "1024 processes", "pids: 2048"},
		{`chown: /data: Operation not permitted`, "starts as root", "user: root, cap_add: [CHOWN, SETGID, SETUID]"},
		{`error: failed switching to "postgres": operation not permitted`, "starts as root", "user: root, cap_add: [CHOWN, SETGID, SETUID]"},
		{`exec /usr/bin/caddy: operation not permitted`, "/usr/bin/caddy", "profile: default"},
		{`open /data/db.sqlite: permission denied`, "volume at /data, as user 101", ""},
		{`cat: can't open '/etc/secret': Permission denied`, "can't open /etc/secret as user 101", ""},
		{`Error response from daemon: unable to find user web: no matching entries in passwd file`, "no user called web", ""},
		{`connection refused to 10.0.0.1/24`, "", ""},
	} {
		got := reasonsIn([]string{"starting", tc.line}, strict, "", map[string]string{"/data": "d", "/config": "c"})
		if tc.text == "" {
			if len(got) != 0 {
				t.Errorf("%s: %+v", tc.line, got)
			}
			continue
		}
		if len(got) != 1 || !strings.Contains(got[0].Text, tc.text) || got[0].Add != tc.add {
			t.Errorf("%s: %+v", tc.line, got)
		}
	}
	// Directories come together, with those it has
	strict.Writable = []string{"/run"}
	got := reasonsIn([]string{"open /a/b/c: read-only file system", "open /run/x: read-only file system", "open /var/log/x: read-only file system"}, strict, "web", nil)
	if len(got) != 1 || got[0].Add != "writable: [/run, /a/b, /var/log]" || got[0].Service != "web" {
		t.Errorf("%+v", got)
	}
}

func TestAppLines(t *testing.T) {
	got := appLines("Pulling x\nLast log lines from web:\n  | one\n  | two\nStarting services\n  | compose\nFAILED: no\n")
	if strings.Join(got["web"], ",") != "one,two" || strings.Join(got[""], ",") != "compose,no" {
		t.Errorf("%q", got)
	}
}

func TestIdentify(t *testing.T) {
	const passwd = "root:x:0:0:root:/root:/bin/sh\nnginx:x:101:102::/x:/bin/false\n"
	const group = "root:x:0:\nnginx:x:102:\nlog:x:7:nginx,other\n"
	for _, tc := range []struct {
		user   string
		uid    int64
		groups []int64
		bad    bool
	}{
		{"", 0, []int64{0}, false},
		{"nginx", 101, []int64{102, 7}, false},
		{"101", 101, []int64{102, 7}, false},
		{"101:log", 101, []int64{7}, false},
		{"5000", 5000, []int64{0}, false},
		{"5000:5001", 5000, []int64{5001}, false},
		{"nobody", 0, nil, true},
		{"101:nobody", 0, nil, true},
	} {
		id, err := identify(tc.user, passwd, group)
		if (err != nil) != tc.bad || !tc.bad && (id.uid != tc.uid || len(id.groups) != len(tc.groups) || id.groups[len(id.groups)-1] != tc.groups[len(tc.groups)-1]) {
			t.Errorf("%q: %+v %v", tc.user, id, err)
		}
	}
}

func TestVolumeProblem(t *testing.T) {
	files := parseFiles("0 0 755 /v\n0 0 644 /v/db\n101 101 600 /v/own\n0 7 664 /v/log\n0 0 666 /v/open\nnot a line\n")
	if len(files) != 5 {
		t.Fatalf("%+v", files)
	}
	root := identity{all: true}
	v := volumeProblem(files, root, identity{uid: 101, groups: []int64{102, 7}})
	if v == nil || v.Files != 2 || v.Looked != 5 || v.Example != "/v" || v.Owner != "0:0" {
		t.Errorf("%+v", v)
	}
	// Root without its capabilities is one user among others
	if v := volumeProblem(files, root, identity{groups: []int64{0}}); v == nil || v.Files != 1 || v.Example != "/v/own" {
		t.Errorf("%+v", v)
	}
	// What it couldn't write to before isn't the profile's doing
	if v := volumeProblem(files, identity{uid: 5}, identity{uid: 6}); v != nil {
		t.Errorf("%+v", v)
	}
}

func TestTroubleOf(t *testing.T) {
	in := func(policy container.RestartPolicyMode, restarts int, s types.ContainerState) types.ContainerJSON {
		return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{State: &s, RestartCount: restarts,
			HostConfig: &container.HostConfig{RestartPolicy: container.RestartPolicy{Name: policy}}}}
	}
	for _, tc := range []struct {
		c       types.ContainerJSON
		what    string
		stopped bool
	}{
		{in("always", 0, types.ContainerState{Running: true, Status: "running"}), "", false},
		{in("always", 0, types.ContainerState{Running: true, Health: &types.Health{Status: "unhealthy"}}), "is unhealthy", false},
		{in("always", 2, types.ContainerState{Running: true}), "restarted 2 times", false},
		{in("always", 1, types.ContainerState{Running: true, ExitCode: 2}), "restarted once, last with exit code 2", false},
		{in("always", 3, types.ContainerState{Restarting: true, OOMKilled: true}), "restarted 3 times, out of memory", false},
		// Docker would have started it again
		{in("unless-stopped", 0, types.ContainerState{Status: "exited", ExitCode: 143}), "", true},
		{in("no", 0, types.ContainerState{Status: "exited"}), "", false},
		{in("no", 0, types.ContainerState{Status: "exited", ExitCode: 1}), "ended with exit code 1", false},
	} {
		if got := troubleOf(tc.c); got.what != tc.what || got.stopped != tc.stopped {
			t.Errorf("%+v: %+v", tc.c.State, got)
		}
	}
}

func TestNewUser(t *testing.T) {
	from := manifest.Security{Profile: "default", User: "7"}
	to := manifest.Security{Profile: "strict", User: "8", Services: map[string]manifest.Security{"db": {User: "9"}, "own": {}}}
	for _, tc := range []struct{ now, image, service, want string }{
		{"7", "", "web", "8"},
		{"", "", "web", "8"},
		// The compose file's stays, unless the service is named
		{"5", "", "web", "5"},
		{"5", "", "db", "9"},
		{"img", "img", "own", "img"},
	} {
		if got := newUser(tc.now, tc.image, from, to, tc.service); got != tc.want {
			t.Errorf("%+v: %q", tc, got)
		}
	}
}
