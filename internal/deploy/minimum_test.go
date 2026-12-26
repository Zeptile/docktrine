package deploy

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
)

func TestBeyondSpec(t *testing.T) {
	for _, tc := range []struct {
		security, stack string
		def, strict     string
	}{
		{`"docker"`, "", "runs with the docker profile", "runs with the docker profile"},
		{`"default"`, "", "", "runs with the default profile"},
		{`"strict"`, "", "", ""},
		{`{"profile":"strict","user":"root","writable":["/run"]}`, "", "", ""},
		{`{"profile":"strict","user":"root","cap_add":["cap_chown"]}`, "", "", "runs with CHOWN"},
		{`{"cap_add":["NET_RAW"]}`, "", "runs with NET_RAW", "runs with the default profile"},
		{`{"pids":4096}`, "", "runs with up to 4096 processes", "runs with the default profile"},
		{`{"profile":"strict","pids":2048}`, "", "", "runs with up to 2048 processes"},
		{`"docker"`, "stack", "runs with the docker profile", "runs with the docker profile"},
		// The other services may not exist, which only the file tells
		{`{"profile":"docker","services":{"web":"strict"}}`, "stack", "", ""},
		{`{"profile":"strict","services":{"db":"docker"}}`, "stack", "runs db with the docker profile", "runs db with the docker profile"},
	} {
		spec := &manifest.Spec{Compose: tc.stack}
		if err := json.Unmarshal([]byte(tc.security), &spec.Security); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(beyondSpec(spec, "default"), "; "); got != tc.def {
			t.Errorf("%s below default: %q, want %q", tc.security, got, tc.def)
		}
		if got := strings.Join(beyondSpec(spec, "strict"), "; "); got != tc.strict {
			t.Errorf("%s below strict: %q, want %q", tc.security, got, tc.strict)
		}
		if got := beyondSpec(spec, "docker"); len(got) != 0 {
			t.Errorf("%s below docker: %q", tc.security, got)
		}
	}
}

func TestBeyondStack(t *testing.T) {
	for _, tc := range []struct{ service, security, minimum, want string }{
		{`{}`, `"default"`, "default", ""},
		{`{}`, `"default"`, "strict", "runs web with the default profile"},
		{`{"cap_add":["NET_RAW"]}`, `"default"`, "default", "runs web with NET_RAW"},
		{`{"cap_add":["CHOWN"]}`, `"strict"`, "default", ""},
		{`{"cap_add":["CHOWN"]}`, `"strict"`, "strict", "runs web with CHOWN"},
		{`{"security_opt":["no-new-privileges:false"]}`, `"strict"`, "default", "runs web with new privileges allowed"},
		{`{"privileged":true}`, `"default"`, "default", "runs web with privileged: true"},
		{`{"pids_limit":-1}`, `"default"`, "default", "runs web with no limit on processes"},
		{`{"pids_limit":1500}`, `"strict"`, "default", ""},
		{`{"pids_limit":1500}`, `"strict"`, "strict", "runs web with up to 1500 processes"},
		// security.pids lowers it, and the file drops what cap_add gives
		{`{"pids_limit":9000}`, `{"profile":"strict","pids":1000}`, "strict", ""},
		{`{"cap_drop":["NET_RAW"]}`, `{"cap_add":["NET_RAW"]}`, "default", ""},
		{`{"cap_add":["NET_RAW"]}`, `{"cap_add":["NET_RAW"],"pids":4096}`, "default", "runs web with NET_RAW, with up to 4096 processes"},
		{`{}`, `{"profile":"docker","services":{"web":"strict"}}`, "strict", ""},
	} {
		doc := map[string]any{}
		if err := json.Unmarshal([]byte(`{"services":{"web":`+tc.service+`}}`), &doc); err != nil {
			t.Fatal(err)
		}
		before, _ := json.Marshal(doc)
		var s manifest.Security
		if err := json.Unmarshal([]byte(tc.security), &s); err != nil {
			t.Fatal(err)
		}
		got, err := beyondStack(doc, s, tc.minimum)
		if err != nil || strings.Join(got, "; ") != tc.want {
			t.Errorf("%s with %s below %s: %q, %v, want %q", tc.service, tc.security, tc.minimum, got, err, tc.want)
		}
		if after, _ := json.Marshal(doc); string(after) != string(before) {
			t.Errorf("%s changed to %s", before, after)
		}
	}
}

// Every way into a deploy is held to the node's minimum.
func TestMinimumNeedsHostAccess(t *testing.T) {
	d, db := schedulerFixture(t)
	loose := &manifest.Spec{App: "web", Environment: "prod", Image: "nginx", Node: "n1", Security: &manifest.Security{Profile: "docker"}}
	no := Access{Host: func(string) bool { return false }}
	unconfirmed := Access{Host: func(string) bool { return true }, Unconfirmed: true}

	if _, err := d.StartAs(loose, "ana", no); !errors.Is(err, ErrHostAccess) || !strings.Contains(err.Error(), "below n1's minimum, the default profile") {
		t.Errorf("without the permission: %v", err)
	}
	if _, err := d.StartAs(loose, "ana", unconfirmed); !errors.Is(err, ErrUnconfirmed) {
		t.Errorf("unconfirmed: %v", err)
	}
	if e, err := db.GetEnvironment("web", "prod"); err != nil || e != nil {
		t.Errorf("recorded all the same: %v %v", e, err)
	}
	fine := *loose
	fine.Security = nil
	if reasons, err := d.minimumReasons(&fine, []string{"n1"}); err != nil || len(reasons) != 0 {
		t.Errorf("the default: %v %v", reasons, err)
	}
	if err := db.SetServerMinimum("n1", "strict"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.StartAs(&fine, "ana", no); !errors.Is(err, ErrHostAccess) {
		t.Errorf("default below strict: %v", err)
	}
	// No minimum: as before there were any
	if err := db.SetServerMinimum("n1", "docker"); err != nil {
		t.Fatal(err)
	}
	if reasons, err := d.minimumReasons(loose, []string{"n1"}); err != nil || len(reasons) != 0 {
		t.Errorf("without a minimum: %v %v", reasons, err)
	}
	if err := db.SetServerMinimum("nope", "strict"); err == nil {
		t.Error("a node that isn't there")
	}
}

func TestSecurityPreflight(t *testing.T) {
	d, db := schedulerFixture(t)
	n1, err := db.GetServerByName("n1")
	if err != nil {
		t.Fatal(err)
	}
	docker := &manifest.Security{Profile: "docker"}
	netRaw := map[string][]string{"default": {"runs web with NET_RAW"}}
	for _, tc := range []struct {
		req        PreflightRequest
		host       bool
		status, in string
	}{
		{PreflightRequest{}, false, CheckOK, "default"},
		{PreflightRequest{Security: docker}, false, CheckFailed, "Deploy with host access"},
		{PreflightRequest{Security: docker}, true, CheckWarning, "confirm"},
		{PreflightRequest{Stack: true, Beyond: netRaw}, true, CheckWarning, "runs web with NET_RAW"},
	} {
		tc.req.App, tc.req.Environment = "web", "prod"
		tc.req.By.Host = func(string) bool { return tc.host }
		c, err := d.securityCheck(tc.req, n1)
		if err != nil || c == nil || c.Status != tc.status || !strings.Contains(c.Detail, tc.in) {
			t.Errorf("%+v: %+v %v", tc.req, c, err)
		}
	}
	n1.MinimumProfile = "docker"
	if c, err := d.securityCheck(PreflightRequest{Security: docker}, n1); c != nil || err != nil {
		t.Errorf("no minimum: %+v %v", c, err)
	}
	info, err := InspectStack(t.Context(), nil, "services:\n  web: {image: nginx, cap_add: [NET_RAW]}\n  db: {image: x, pids_limit: 9000}\n")
	if err != nil || strings.Join(info.Beyond["default"], "; ") != "runs db with up to 9000 processes; runs web with NET_RAW" {
		t.Errorf("inspected: %v %v", info, err)
	}
}

// What runs below a profile is listed, a stack's as its last deploy found it.
func TestBelowMinimum(t *testing.T) {
	d, db := schedulerFixture(t)
	run := func(app, node, profile, compose string) *database.Deployment {
		spec := &manifest.Spec{App: app, Environment: "prod", Node: node, Compose: compose, Security: &manifest.Security{Profile: profile}}
		if compose == "" {
			spec.Image = "nginx"
		}
		env, err := db.UpsertEnvironment(spec)
		if err != nil {
			t.Fatal(err)
		}
		dep, err := db.CreateDeployment(env, spec, "test")
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SetCurrentDeployment(env.ID, dep.ID); err != nil {
			t.Fatal(err)
		}
		return dep
	}
	run("loose", "n1", "docker", "")
	run("fine", "n1", "default", "")
	run("elsewhere", "n2", "docker", "")
	run("unread", "n1", "default", "services: {web: {image: x}}")
	raw := run("raw", "n1", "default", "services: {web: {image: x}}")
	if err := db.SetDeploymentBeyond(raw.ID, map[string][]string{"default": {"runs web with NET_RAW"}}); err != nil {
		t.Fatal(err)
	}
	list := func(profile string) []string {
		t.Helper()
		below, err := d.BelowMinimum("n1", profile)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, b := range below {
			s := b.App + ":" + strings.Join(b.What, ";")
			if b.Unknown {
				s += "?"
			}
			out = append(out, s)
		}
		return out
	}
	if got, want := list("default"), []string{"loose:runs with the docker profile", "raw:runs web with NET_RAW", "unread:?"}; !slices.Equal(got, want) {
		t.Errorf("below default: %q", got)
	}
	if got := list("strict"); len(got) != 4 {
		t.Errorf("below strict: %q", got)
	}
	if got := list("docker"); len(got) != 0 {
		t.Errorf("below docker: %q", got)
	}
}

// Docktrine by itself never puts a new replica on a node it's below.
func TestKeeperKeepsToMinimum(t *testing.T) {
	f := newKeeperFixture(t, &manifest.Spec{App: "web", Environment: "prod", Image: "nginx", Replicas: 2}, "n1", "n2", "n3")
	if why := f.k.keptOff(f.env, f.dep, "n3"); why != "" {
		t.Errorf("within it: %s", why)
	}
	if err := f.db.SetServerMinimum("n3", "strict"); err != nil {
		t.Fatal(err)
	}
	if why := f.k.keptOff(f.env, f.dep, "n3"); !strings.Contains(why, "strict") {
		t.Errorf("below it: %q", why)
	}
	// Where it has one already, it's started again
	if err := f.db.SetServerMinimum("n1", "strict"); err != nil {
		t.Fatal(err)
	}
	env, err := f.db.GetEnvironment("web", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if env.ReplicaList, err = f.db.ListReplicas(env.ID); err != nil {
		t.Fatal(err)
	}
	if why := f.k.keptOff(env, f.dep, "n1"); why != "" {
		t.Errorf("its own node: %s", why)
	}
}
