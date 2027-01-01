package nodechecks

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

// A table of the test's own, so that a release's update doesn't break it.
var table = versionTable{Date: "2026-12-25",
	Docker: []advisory{{IDs: []string{"CVE-A"}, Fixed: []string{"25.0.17", "29.5.1"}}, {IDs: []string{"CVE-B"}, Fixed: []string{"25.0.18", "29.7.0"}}},
	Runc:   []advisory{{IDs: []string{"CVE-C"}, Fixed: []string{"1.1.12", "1.2.0"}}, {IDs: []string{"CVE-D"}, Fixed: []string{"1.2.8", "1.3.3", "1.4.0-rc.3"}}},
}

func TestTheTableIsSound(t *testing.T) {
	if _, err := time.Parse(time.DateOnly, known.Date); err != nil {
		t.Error(err)
	}
	for name, c := range map[string]struct {
		all     []advisory
		byMinor bool
	}{"docker": {known.Docker, false}, "runc": {known.Runc, true}} {
		if len(c.all) == 0 || len(fixesAll(c.all, c.byMinor)) == 0 {
			t.Errorf("%s: no version has every fix", name)
		}
		for _, a := range c.all {
			if len(a.IDs) == 0 || len(a.Fixed) == 0 {
				t.Errorf("%s: %+v is incomplete", name, a)
			}
			for _, f := range a.Fixed {
				if v, ok := parseRelease(f); !ok || v.suffix != "" {
					t.Errorf("%s: %q isn't a version", name, f)
				}
			}
		}
	}
}

func TestVersions(t *testing.T) {
	for _, c := range []struct {
		name, version string
		distribution  bool
		status, says  string
	}{
		{"docker", "29.10.1", false, OK, "2026-12-25"},
		{"docker", "29.7.0", false, OK, ""},
		{"docker", "29.7.0-rc.1", false, Failed, "CVE-B"},
		{"docker", "29.6.2", false, Failed, "29.7.0"},
		{"docker", "29.5.0", false, Failed, "CVE-A, CVE-B"},
		// A branch that never got them
		{"docker", "28.5.2", false, Failed, "CVE-A, CVE-B"},
		{"docker", "25.0.18", false, OK, ""},
		{"docker", "25.0.17", false, Failed, "CVE-B"},
		{"docker", "30.0.0", false, OK, ""},
		{"docker", "26.1.5+dfsg1", false, Unknown, "distribution"},
		{"docker", "28.2.2", true, Unknown, "distribution"},
		{"docker", "29.10.1", true, OK, ""},
		{"docker", "", false, Unknown, "isn't known"},
		{"docker", "dev", false, Unknown, `"dev"`},
		{"runc", "1.3.3", false, OK, ""},
		{"runc", "v1.3.2", false, Failed, "CVE-D"},
		{"runc", "1.1.15", false, Failed, "CVE-D"},
		{"runc", "1.1.5", false, Failed, "CVE-C, CVE-D"},
		{"runc", "1.4.0-rc.2", false, Failed, ""},
		{"runc", "1.4.0", false, OK, ""},
		{"runc", "1.6.1", false, OK, ""},
		{"runc", "1.1.12-0ubuntu3.1", false, Unknown, "CVE-D"},
	} {
		all, byMinor := table.Docker, false
		if c.name == "runc" {
			all, byMinor = table.Runc, true
		}
		got := table.versionCheck(c.name, c.name, c.version, all, byMinor, c.distribution, now)
		if got.Status != c.status || !strings.Contains(got.Title+got.Detail+got.Fix, c.says) {
			t.Errorf("%s %s: %+v, want %s with %q", c.name, c.version, got, c.status, c.says)
		}
	}
	// An old table can't say that something is fine, but still that it isn't
	later := now.AddDate(1, 0, 0)
	if c := table.versionCheck("docker", "Docker", "29.10.1", table.Docker, false, false, later); c.Status != Unknown || !strings.Contains(c.Fix, "Update Docktrine") {
		t.Errorf("a year later: %+v", c)
	}
	if c := table.versionCheck("docker", "Docker", "28.0.0", table.Docker, false, false, later); c.Status != Failed {
		t.Errorf("a year later: %+v", c)
	}
}

func TestKernels(t *testing.T) {
	for _, c := range []struct {
		running   string
		installed []string
		newer     string
		known     bool
	}{
		{"6.8.0-45-generic", []string{"6.8.0-45-generic", "6.8.0-9-generic"}, "", true},
		{"6.8.0-45-generic", []string{"6.8.0-45-generic", "6.8.0-101-generic"}, "6.8.0-101-generic", true},
		{"6.8.0-45-generic", []string{"6.8.0-45-generic", "6.8.0-50-lowlatency"}, "", true},
		{"5.14.0-503.11.1.el9_5.x86_64", []string{"5.14.0-503.11.1.el9_5.x86_64", "5.14.0-570.12.1.el9_6.x86_64"}, "5.14.0-570.12.1.el9_6.x86_64", true},
		{"6.12.9-1-lts", []string{"6.12.9-1-lts", "6.18.1-arch1-1"}, "", true},
		// Its files are gone: what's there runs next
		{"6.18.1-arch1-1", []string{"6.18.2-arch1-1", "6.12.9-1-lts"}, "6.18.2-arch1-1", true},
		{"6.18.1-arch1-1", []string{"6.12.9-1-lts"}, "", false},
		{"6.18.1-arch1-1", nil, "", false},
	} {
		if newer, known := newerKernel(c.running, c.installed); newer != c.newer || known != c.known {
			t.Errorf("%s with %v: %q %v", c.running, c.installed, newer, known)
		}
	}
	for version, want := range map[string]string{
		"#45-Ubuntu SMP PREEMPT_DYNAMIC Fri Aug 30 12:02:04 UTC 2024": "2024-08-30",
		"#1 SMP PREEMPT_DYNAMIC Debian 6.12.94-1 (2026-06-20)":        "2026-06-20",
		"#1 SMP PREEMPT_DYNAMIC Thu, 03 Dec 2026 11:32:04 +0000":      "2026-12-03",
		"#1 SMP PREEMPT_DYNAMIC Tue Nov  4 08:11:20 EST 2025":         "2025-11-04",
		"#1-NixOS SMP PREEMPT_DYNAMIC Tue Jan  1 00:00:00 UTC 1980":   "",
		"#1-NixOS SMP PREEMPT_DYNAMIC @1798600000":                    "2026-12-30",
		"#1-NixOS SMP PREEMPT_DYNAMIC @315532800":                     "",
		"#1 SMP": "",
	} {
		got := ""
		if at, ok := kernelBuilt(version); ok {
			got = at.Format(time.DateOnly)
		}
		if got != want {
			t.Errorf("%s: %q, want %q", version, got, want)
		}
	}
}

func TestSSHPasswords(t *testing.T) {
	const include = "Include /etc/ssh/sshd_config.d/*.conf\n"
	for name, c := range map[string]struct {
		main   string
		drop   map[string]string
		unread []string
		want   sshAnswer
	}{
		"the defaults":          {"# PasswordAuthentication no\n", nil, nil, sshPasswords},
		"off":                   {"passwordauthentication no\nUsePAM no\n", nil, nil, sshNoPasswords},
		"off with =":            {"PasswordAuthentication=no\nKbdInteractiveAuthentication = \"no\"\nUsePAM yes", nil, nil, sshNoPasswords},
		"PAM still asks":        {"PasswordAuthentication no\nUsePAM yes\n", nil, nil, sshPasswords},
		"the old name":          {"PasswordAuthentication no\nUsePAM yes\nChallengeResponseAuthentication no # x\n", nil, nil, sshNoPasswords},
		"a key first":           {"AuthenticationMethods publickey,password publickey,keyboard-interactive\n", nil, nil, sshNoPasswords},
		"a key or a password":   {"AuthenticationMethods publickey password\n", nil, nil, sshPasswords},
		"the first one counts":  {include + "PasswordAuthentication no\nKbdInteractiveAuthentication no\n", map[string]string{"50-cloud-init.conf": "PasswordAuthentication yes\n"}, nil, sshPasswords},
		"in order of name":      {include, map[string]string{"10-a.conf": "PasswordAuthentication no\nKbdInteractiveAuthentication no", "50-b.conf": "PasswordAuthentication yes"}, nil, sshNoPasswords},
		"not a .conf":           {include + "PasswordAuthentication no\n", map[string]string{"x.conf.bak": "PasswordAuthentication yes\n"}, nil, sshNoPasswords},
		"for some":              {"PasswordAuthentication no\nMatch Address 192.0.2.0/24\n  PasswordAuthentication yes\n", nil, nil, sshSomePasswords},
		"a match ends its file": {include + "PasswordAuthentication no\n", map[string]string{"a.conf": "Match User x\nPasswordAuthentication no\n"}, nil, sshNoPasswords},
		"match all":             {"Match all\nPasswordAuthentication no\n", nil, nil, sshNoPasswords},
		"not read":              {include + "PasswordAuthentication no\n", nil, []string{"/etc/ssh/sshd_config.d/a.conf"}, sshUnknown},
		"not read, but after":   {"PasswordAuthentication yes\nAuthenticationMethods any\n" + include, nil, []string{"/etc/ssh/sshd_config.d/a.conf"}, sshPasswords},
		"from elsewhere":        {"Include /opt/ssh.conf\nPasswordAuthentication no\n", nil, nil, sshUnknown},
		"only the encryption":   {"Include /etc/crypto-policies/back-ends/opensshserver.config\nPasswordAuthentication no\n", nil, nil, sshNoPasswords},
	} {
		f := SSHFiles{Files: map[string]string{sshConfig: c.main}, Unread: c.unread}
		for n, text := range c.drop {
			f.Files["/etc/ssh/sshd_config.d/"+n] = text
		}
		if got := f.passwords(); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	if (SSHFiles{}).passwords() != sshUnknown {
		t.Error("no settings at all aren't unknown")
	}
}

// good is a node with nothing to say about it.
func good() (Facts, Setup, Gateway) {
	return Facts{Docker: "29.10.1", DockerOwn: true, Runc: "1.5.3", Options: []string{"name=apparmor", "name=seccomp,profile=builtin"},
			Seccomp: "2", Label: "docker-default (enforce)", Kernel: "6.8.0-45-generic", KernelVersion: "#1 SMP Debian (2026-12-01)", Kernels: []string{"6.8.0-45-generic"},
			SSH: SSHFiles{Files: map[string]string{sshConfig: "PasswordAuthentication no\n"}}},
		Setup{Node: "n1", Ingress: "filtered", Ports: "closed", PortsClosed: true, Member: true, Minimum: "default"},
		Gateway{Container: true, Published: []string{"127.0.0.1"}, KeyFromEnv: true}
}

func TestJudge(t *testing.T) {
	f, s, g := good()
	for _, c := range table.judge(f, &s, &g, now) {
		if c.Status != OK {
			t.Errorf("a good node: %+v", c)
		}
	}
	broken := errors.New("broken")
	for name, c := range map[string]struct {
		change     func(*Facts, *Setup, *Gateway)
		id, status string
	}{
		"no seccomp":            {func(f *Facts, _ *Setup, _ *Gateway) { f.Options = nil }, "seccomp", Failed},
		"seccomp off":           {func(f *Facts, _ *Setup, _ *Gateway) { f.Options = []string{"name=seccomp,profile=unconfined"} }, "seccomp", Failed},
		"no filter inside":      {func(f *Facts, _ *Setup, _ *Gateway) { f.Seccomp = "0" }, "seccomp", Failed},
		"another filter":        {func(f *Facts, _ *Setup, _ *Gateway) { f.Options = []string{"name=seccomp,profile=/etc/s.json"} }, "seccomp", Unknown},
		"seccomp unread":        {func(f *Facts, _ *Setup, _ *Gateway) { f.InsideErr = broken }, "seccomp", Unknown},
		"AppArmor says it's on": {func(f *Facts, _ *Setup, _ *Gateway) { f.Label = "unconfined" }, "lsm", Warning},
		"AppArmor complains":    {func(f *Facts, _ *Setup, _ *Gateway) { f.Label = "docker-default (complain)" }, "lsm", Warning},
		"no label":              {func(f *Facts, _ *Setup, _ *Gateway) { f.Label = "" }, "lsm", Warning},
		"label unread":          {func(f *Facts, _ *Setup, _ *Gateway) { f.InsideErr = broken }, "lsm", Unknown},
		"SELinux": {func(f *Facts, _ *Setup, _ *Gateway) {
			f.Label, f.Enforce = "system_u:system_r:container_t:s0:c1,c2", "1"
		}, "lsm", OK},
		"SELinux permissive": {func(f *Facts, _ *Setup, _ *Gateway) {
			f.Label, f.Enforce = "system_u:system_r:container_t:s0:c1,c2", "0"
		}, "lsm", Warning},
		"SELinux unread":         {func(f *Facts, _ *Setup, _ *Gateway) { f.Label = "system_u:system_r:container_t:s0:c1,c2" }, "lsm", Unknown},
		"SELinux not for Docker": {func(f *Facts, _ *Setup, _ *Gateway) { f.Label = "system_u:system_r:spc_t:s0" }, "lsm", Warning},
		"API": {func(f *Facts, _ *Setup, _ *Gateway) {
			f.Warnings = []string{"WARNING: API is accessible on http://0.0.0.0:2375 without encryption."}
		}, "docker-api", Failed},
		"old kernel":              {func(f *Facts, _ *Setup, _ *Gateway) { f.KernelVersion = "#1 (2025-01-01)" }, "kernel", Warning},
		"undated kernel":          {func(f *Facts, _ *Setup, _ *Gateway) { f.KernelVersion = "#1" }, "kernel", Unknown},
		"newer kernel":            {func(f *Facts, _ *Setup, _ *Gateway) { f.Kernels = append(f.Kernels, "6.8.0-47-generic") }, "reboot", Warning},
		"reboot-required":         {func(f *Facts, _ *Setup, _ *Gateway) { f.RebootRequired = true }, "reboot", Warning},
		"no kernels":              {func(f *Facts, _ *Setup, _ *Gateway) { f.Kernels = nil }, "reboot", Unknown},
		"files unread":            {func(f *Facts, _ *Setup, _ *Gateway) { f.HostErr = broken }, "reboot", Unknown},
		"SSH unread":              {func(f *Facts, _ *Setup, _ *Gateway) { f.HostErr = broken }, "ssh", Unknown},
		"SSH passwords":           {func(f *Facts, _ *Setup, _ *Gateway) { f.SSH.Files[sshConfig] = "" }, "ssh", Warning},
		"ingress's socket":        {func(_ *Facts, s *Setup, _ *Gateway) { s.Ingress = "direct" }, "ingress", Warning},
		"ingress's filter":        {func(_ *Facts, s *Setup, _ *Gateway) { s.Ingress = "stopped" }, "ingress", Warning},
		"ingress unread":          {func(_ *Facts, s *Setup, _ *Gateway) { s.Ingress = "" }, "ingress", Unknown},
		"no ingress":              {func(_ *Facts, s *Setup, _ *Gateway) { s.Ingress = "not installed" }, "ingress", ""},
		"ports open":              {func(_ *Facts, s *Setup, _ *Gateway) { s.PortsClosed = false }, "host-ports", Warning},
		"ports not closed yet":    {func(_ *Facts, s *Setup, _ *Gateway) { s.Ports = "open" }, "host-ports", Warning},
		"ports unread":            {func(_ *Facts, s *Setup, _ *Gateway) { s.Ports, s.PortsErr = "", broken }, "host-ports", Unknown},
		"no minimum":              {func(_ *Facts, s *Setup, _ *Gateway) { s.Minimum = "docker" }, "minimum", Warning},
		"below it":                {func(_ *Facts, s *Setup, _ *Gateway) { s.Below = []string{"a/b"} }, "minimum", Warning},
		"minimum unread":          {func(_ *Facts, s *Setup, _ *Gateway) { s.BelowErr = broken }, "minimum", Unknown},
		"port on every address":   {func(_ *Facts, _ *Setup, g *Gateway) { g.Published = []string{"127.0.0.1", ""} }, "docktrine-port", Failed},
		"port on every IPv6 one":  {func(_ *Facts, _ *Setup, g *Gateway) { g.Published = []string{"::"} }, "docktrine-port", Failed},
		"port on a public one":    {func(_ *Facts, _ *Setup, g *Gateway) { g.Published = []string{"203.0.113.5"} }, "docktrine-port", Failed},
		"port on a bridge":        {func(_ *Facts, _ *Setup, g *Gateway) { g.Published = []string{"172.17.0.1"} }, "docktrine-port", OK},
		"port not published":      {func(_ *Facts, _ *Setup, g *Gateway) { g.Published = nil }, "docktrine-port", OK},
		"on the host's network":   {func(_ *Facts, _ *Setup, g *Gateway) { g.HostNetwork = true }, "docktrine-port", Failed},
		"not in a container":      {func(_ *Facts, _ *Setup, g *Gateway) { g.Container = false }, "docktrine-port", Failed},
		"own container unread":    {func(_ *Facts, _ *Setup, g *Gateway) { g.OwnErr = broken }, "docktrine-port", Unknown},
		"own limits unread":       {func(_ *Facts, _ *Setup, g *Gateway) { g.OwnErr = broken }, "own-limits", Unknown},
		"own limits missing":      {func(_ *Facts, _ *Setup, g *Gateway) { g.Loose = []string{"docktrine"} }, "own-limits", Warning},
		"apps beside it":          {func(_ *Facts, _ *Setup, g *Gateway) { g.Apps = []string{"a/b"} }, "beside", Warning},
		"others beside it":        {func(_ *Facts, _ *Setup, g *Gateway) { g.Others = []string{"npm"} }, "beside", Warning},
		"beside unread":           {func(_ *Facts, _ *Setup, g *Gateway) { g.AppsErr = broken }, "beside", Unknown},
		"key beside the database": {func(_ *Facts, _ *Setup, g *Gateway) { g.KeyFromEnv, g.KeyFile = false, true }, "secrets-key", Warning},
		"old key left":            {func(_ *Facts, _ *Setup, g *Gateway) { g.KeyFile = true }, "secrets-key", Warning},
	} {
		f, s, g := good()
		c.change(&f, &s, &g)
		got := ""
		for _, check := range table.judge(f, &s, &g, now) {
			if check.ID == c.id {
				got = check.Status
				if check.Title == "" || (got == Warning || got == Failed) && check.Fix == "" {
					t.Errorf("%s: doesn't say enough: %+v", name, check)
				}
			}
		}
		if got != c.status {
			t.Errorf("%s: %s is %q, want %q", name, c.id, got, c.status)
		}
	}
}

func TestAPICheckIsShort(t *testing.T) {
	c := apiCheck(Facts{Warnings: []string{"[DEPRECATION NOTICE]: API is accessible on http://0.0.0.0:2375 without encryption.\n  More\nand more"}})
	if c.Status != Failed || strings.Contains(c.Detail, "ore") || !strings.Contains(c.Detail, "0.0.0.0:2375") {
		t.Errorf("%+v", c)
	}
}

// Nothing that has to be read is fine when the node doesn't answer.
func TestSilentNodeIsUnknown(t *testing.T) {
	_, s, g := good()
	s.Ingress, s.Ports, s.PortsErr = "", "", errors.New("away")
	g.OwnErr, g.AppsErr = errors.New("away"), errors.New("away")
	for _, c := range table.judge(Facts{Err: errors.New("away")}, &s, &g, now) {
		if c.Status != Unknown && c.ID != "minimum" && c.ID != "secrets-key" {
			t.Errorf("%+v", c)
		}
	}
}

func TestNixOSFixes(t *testing.T) {
	f, s, _ := good()
	f.Options, f.Label, f.Warnings = nil, "", []string{"API is accessible on http://0.0.0.0:2375"}
	for _, os := range []string{"Ubuntu 24.04.3 LTS", "NixOS 26.11 (Zokor)"} {
		f.OS = os
		seen := 0
		for _, c := range table.judge(f, &s, nil, now) {
			if nixosFixes[c.ID] == "" {
				continue
			}
			seen++
			if got, want := c.Fix == nixosFixes[c.ID], strings.HasPrefix(os, "NixOS"); got != want {
				t.Errorf("%s, %s: %q", os, c.ID, c.Fix)
			}
		}
		if seen != len(nixosFixes) {
			t.Errorf("%s: %d checks", os, seen)
		}
	}
}
