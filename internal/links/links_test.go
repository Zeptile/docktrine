package links

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

func ref(s string) Ref {
	app, env, _ := strings.Cut(s, "/")
	return Ref{app, env}
}

func provider(name string, services ...manifest.PrivateService) Environment {
	return Environment{Ref: ref(name), Private: services}
}

func consumer(name string, uses ...string) Environment {
	return Environment{Ref: ref(name), Uses: uses}
}

func preview(name string, uses ...string) Environment {
	e := consumer(name, uses...)
	e.Preview = true
	return e
}

func port(p int, allow ...string) manifest.PrivateService {
	return manifest.PrivateService{Port: p, Allow: allow}
}

func grant(consumer, provider string) Decision {
	return Decision{Consumer: ref(consumer), Provider: ref(provider)}
}

func revoke(consumer, provider string) Decision {
	return Decision{Consumer: ref(consumer), Provider: ref(provider), Revoked: true}
}

// line is a link in one line: consumer > provider: state (reason) ports,
// refused ones in brackets.
func line(l Link) string {
	s := fmt.Sprintf("%s > %s: %s", l.Consumer, l.Provider, l.State)
	if l.Reason != "" {
		s += " (" + l.Reason + ")"
	}
	for _, p := range l.Ports {
		if p.Allowed {
			s += fmt.Sprintf(" %d/%s", p.Port, p.Protocol)
		} else {
			s += fmt.Sprintf(" [%d/%s]", p.Port, p.Protocol)
		}
	}
	return s
}

func TestResolve(t *testing.T) {
	for _, c := range []struct {
		name      string
		envs      []Environment
		decisions []Decision
		want      []string
	}{
		{"both sides agree",
			[]Environment{provider("db/prod", port(5432, "shop/prod")), consumer("shop/prod", "db/prod")}, nil,
			[]string{"shop/prod > db/prod: allowed 5432/tcp"}},
		{"allowed, not declared",
			[]Environment{provider("db/prod", port(5432, "shop/*")), consumer("shop/prod")},
			[]Decision{grant("shop/prod", "db/prod")}, nil},
		{"declared, not allowed",
			[]Environment{provider("db/prod", port(5432, "shop/prod")), consumer("shop/staging", "db/prod"), consumer("shop2/prod", "db/prod")}, nil,
			[]string{"shop/staging > db/prod: pending (not_allowed) [5432/tcp]", "shop2/prod > db/prod: pending (not_allowed) [5432/tcp]"}},
		{"wildcard covers the app's environments and previews, and no other app",
			[]Environment{provider("db/prod", port(5432, "shop/*")), consumer("shop/prod", "db/prod"),
				preview("shop/preview-x", "db/prod"), consumer("blog/prod", "db/prod")}, nil,
			[]string{"blog/prod > db/prod: pending (not_allowed) [5432/tcp]",
				"shop/preview-x > db/prod: allowed 5432/tcp", "shop/prod > db/prod: allowed 5432/tcp"}},
		{"preview covers previews, by what they are and not by name",
			[]Environment{provider("db/prod", port(5432, "shop/preview")), consumer("shop/prod", "db/prod"),
				preview("shop/preview-a", "db/prod"), consumer("shop/preview-b", "db/prod"), preview("blog/preview-a", "db/prod")}, nil,
			[]string{"blog/preview-a > db/prod: pending (not_allowed) [5432/tcp]", "shop/preview-a > db/prod: allowed 5432/tcp",
				"shop/preview-b > db/prod: pending (not_allowed) [5432/tcp]", "shop/prod > db/prod: pending (not_allowed) [5432/tcp]"}},
		{"one preview by name",
			[]Environment{provider("db/prod", port(5432, "shop/preview-a")), preview("shop/preview-a", "db/prod"), preview("shop/preview-b", "db/prod")}, nil,
			[]string{"shop/preview-a > db/prod: allowed 5432/tcp", "shop/preview-b > db/prod: pending (not_allowed) [5432/tcp]"}},
		{"files allow by port",
			[]Environment{provider("db/prod", port(5432, "shop/prod"), manifest.PrivateService{Port: 9000, Protocol: "udp"}), consumer("shop/prod", "db/prod")}, nil,
			[]string{"shop/prod > db/prod: allowed 5432/tcp [9000/udp]"}},
		{"a grant opens every port",
			[]Environment{provider("db/prod", port(5432), port(9000, "blog/prod")), consumer("shop/prod", "db/prod"), consumer("shop/dev", "db/prod")},
			[]Decision{grant("shop/prod", "db/prod")},
			[]string{"shop/dev > db/prod: pending (not_allowed) [5432/tcp] [9000/tcp]", "shop/prod > db/prod: allowed 5432/tcp 9000/tcp"}},
		{"a grant for previews",
			[]Environment{provider("db/prod", port(5432)), preview("shop/preview-a", "db/prod"), consumer("shop/prod", "db/prod")},
			[]Decision{grant("shop/preview", "db/prod")},
			[]string{"shop/preview-a > db/prod: allowed 5432/tcp", "shop/prod > db/prod: pending (not_allowed) [5432/tcp]"}},
		{"a grant for another provider",
			[]Environment{provider("db/prod", port(5432)), provider("db/dev", port(5432)), consumer("shop/prod", "db/prod", "db/dev")},
			[]Decision{grant("shop/prod", "db/dev")},
			[]string{"shop/prod > db/dev: allowed 5432/tcp", "shop/prod > db/prod: pending (not_allowed) [5432/tcp]"}},
		{"a revocation wins over the file",
			[]Environment{provider("db/prod", port(5432, "shop/*")), consumer("shop/prod", "db/prod"), consumer("shop/dev", "db/prod")},
			[]Decision{revoke("shop/prod", "db/prod")},
			[]string{"shop/dev > db/prod: allowed 5432/tcp", "shop/prod > db/prod: revoked [5432/tcp]"}},
		{"a wide revocation wins over a precise grant, in either order",
			[]Environment{provider("db/prod", port(5432)), consumer("shop/prod", "db/prod"), provider("mq/prod", port(5672)), consumer("blog/prod", "mq/prod")},
			[]Decision{grant("shop/prod", "db/prod"), revoke("shop/*", "db/prod"), revoke("blog/*", "mq/prod"), grant("blog/prod", "mq/prod")},
			[]string{"blog/prod > mq/prod: revoked [5672/tcp]", "shop/prod > db/prod: revoked [5432/tcp]"}},
		{"destroyed provider",
			[]Environment{consumer("shop/prod", "db/prod")}, nil,
			[]string{"shop/prod > db/prod: pending (no_provider)"}},
		{"destroyed consumer",
			[]Environment{provider("db/prod", port(5432, "shop/prod"))},
			[]Decision{revoke("shop/prod", "db/prod")}, nil},
		{"a provider that dropped its services, even granted",
			[]Environment{provider("db/prod"), consumer("shop/prod", "db/prod")},
			[]Decision{grant("shop/prod", "db/prod")},
			[]string{"shop/prod > db/prod: pending (no_service)"}},
		{"two environments of one app",
			[]Environment{provider("shop/staging", port(80, "shop/preview")), preview("shop/preview-a", "shop/staging")}, nil,
			[]string{"shop/preview-a > shop/staging: allowed 80/tcp"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, l := range Resolve(c.envs, c.decisions) {
				got = append(got, line(l))
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(c.want, "\n  "))
			}
		})
	}
}

// What people see beside the state: whether the file allows it, and who
// decided otherwise.
func TestResolveSource(t *testing.T) {
	envs := []Environment{provider("db/prod", port(5432, "shop/prod")), consumer("shop/prod", "db/prod"), consumer("blog/prod", "db/prod")}
	r := revoke("shop/prod", "db/prod")
	r.By = "ana"
	got := Resolve(envs, []Decision{r, grant("blog/prod", "db/prod")})
	if blog := got[0]; blog.InFile || blog.Decision == nil || blog.Decision.Revoked {
		t.Errorf("granted: %+v", blog)
	}
	if shop := got[1]; !shop.InFile || shop.Decision == nil || shop.Decision.By != "ana" {
		t.Errorf("revoked: %+v", shop)
	}
}
