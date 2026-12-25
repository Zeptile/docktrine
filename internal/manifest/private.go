package manifest

import (
	"fmt"
	"regexp"
	"strings"
)

// PrivateService is a port of the environment that other apps reach over
// the private network, at <environment>.<app>.internal.
type PrivateService struct {
	// What clients connect to
	Port int `yaml:"port" json:"port"`
	// tcp (default) or udp
	Protocol string `yaml:"protocol,omitempty" json:"protocol,omitempty"`
	// Compose apps: the service; expose.service when empty
	Service string `yaml:"service,omitempty" json:"service,omitempty"`
	// The container's port; port when empty
	Target int `yaml:"target,omitempty" json:"target,omitempty"`
	// Who may connect, as app/environment: shop/preview is every preview
	// of shop, shop/* all its environments
	Allow []string `yaml:"allow,omitempty" json:"allow,omitempty"`
}

// Proto is the service's protocol, tcp when unset.
func (p PrivateService) Proto() string {
	if p.Protocol == "" {
		return "tcp"
	}
	return p.Protocol
}

// ContainerPort is the container's port, the service's own when unset.
func (p PrivateService) ContainerPort() int {
	if p.Target == 0 {
		return p.Port
	}
	return p.Target
}

// AnyEnvironment in an allow entry covers all of an app's environments.
const AnyEnvironment = "*"

// The longest part of a DNS name: app and environment are one each
const maxLabel = 63

// ParseAppRef reads app/environment, as allow and uses name environments.
// The environment may be AnyEnvironment.
func ParseAppRef(value string) (app, env string, err error) {
	app, env, ok := strings.Cut(value, "/")
	if !ok || app == "" || env == "" {
		return "", "", fmt.Errorf("%q must be app/environment, e.g. shop/prod", value)
	}
	if !namePattern.MatchString(app) || len(app) > maxLabel {
		return "", "", fmt.Errorf("%q: %q isn't an app name (up to %d lowercase letters, digits and dashes)", value, app, maxLabel)
	}
	if env != AnyEnvironment && (!namePattern.MatchString(env) || len(env) > maxLabel) {
		return "", "", fmt.Errorf("%q: %q isn't an environment name (up to %d lowercase letters, digits and dashes)", value, env, maxLabel)
	}
	return app, env, nil
}

// validatePrivate checks the private services of app/env. compose says
// whether it's a compose app, and defaultService is expose.service.
func validatePrivate(app, env string, services []PrivateService, compose bool, defaultService string) error {
	if len(services) == 0 {
		return nil
	}
	for _, name := range []string{app, env} {
		if len(name) > maxLabel {
			return fmt.Errorf("private: %q is too long for the name %s.%s.internal, at most %d characters", name, env, app, maxLabel)
		}
	}
	seen := map[string]bool{}
	for i, p := range services {
		field := fmt.Sprintf("private[%d]", i)
		if p.Port == 0 {
			return fmt.Errorf("%s.port is required: what clients connect to", field)
		}
		if p.Port < 1 || p.Port > 65535 {
			return fmt.Errorf("%s.port: %d isn't a port", field, p.Port)
		}
		proto := p.Proto()
		if proto != "tcp" && proto != "udp" {
			return fmt.Errorf("%s.protocol: %q, expected tcp or udp", field, p.Protocol)
		}
		if p.Target < 0 || p.Target > 65535 {
			return fmt.Errorf("%s.target: %d isn't a port", field, p.Target)
		}
		if compose {
			if p.Service == "" && defaultService == "" {
				return fmt.Errorf("%s.service: needed in compose apps without expose.service", field)
			}
		} else if p.Service != "" {
			return fmt.Errorf("%s.service: only compose apps have services", field)
		}
		key := fmt.Sprintf("%d/%s", p.Port, proto)
		if seen[key] {
			return fmt.Errorf("%s: port %s is listed twice", field, key)
		}
		seen[key] = true

		allowed := map[string]bool{}
		for _, a := range p.Allow {
			refApp, refEnv, err := ParseAppRef(a)
			if err != nil {
				return fmt.Errorf("%s.allow: %w", field, err)
			}
			if refApp == app && refEnv == env {
				return fmt.Errorf("%s.allow: %s is this environment itself", field, a)
			}
			if allowed[a] {
				return fmt.Errorf("%s.allow: %s is listed twice", field, a)
			}
			allowed[a] = true
		}
	}
	return nil
}

// validateUses checks what app/env uses. Whether it exists, and allows it,
// is only known when it deploys.
func validateUses(app, env string, uses []string) error {
	seen := map[string]bool{}
	for _, u := range uses {
		refApp, refEnv, err := ParseAppRef(u)
		if err != nil {
			return fmt.Errorf("uses: %w", err)
		}
		switch {
		case refEnv == AnyEnvironment:
			return fmt.Errorf("uses: %s: name one environment; only allow takes %s", u, AnyEnvironment)
		case refApp == app && refEnv == env:
			return fmt.Errorf("uses: %s is this environment itself", u)
		case refEnv == PreviewEnvironment:
			return fmt.Errorf("uses: %s: previews can't have private services", u)
		case seen[u]:
			return fmt.Errorf("uses: %s is listed twice", u)
		}
		seen[u] = true
	}
	return nil
}

// DefaultDatabaseSecret is the secret a linked database's connection string
// goes in when docktrine.yaml names none.
const DefaultDatabaseSecret = "DATABASE_URL"

// DatabaseLink is a managed database the environment uses, with a database
// and user of its own in it.
type DatabaseLink struct {
	// The managed database
	Name string `yaml:"name" json:"name"`
	// The secret its connection string goes in; DATABASE_URL when empty
	Secret string `yaml:"secret,omitempty" json:"secret,omitempty"`
	// One more secret, only to read, that leads to its replicas
	ReplicasSecret string `yaml:"replicas_secret,omitempty" json:"replicas_secret,omitempty"`
	// The database in the server; the app's name when empty
	Database string `yaml:"database,omitempty" json:"database,omitempty"`
}

// SecretName is the secret its connection string goes in.
func (l DatabaseLink) SecretName() string {
	if l.Secret == "" {
		return DefaultDatabaseSecret
	}
	return l.Secret
}

var variablePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validateDatabases checks the databases an environment links. Whether they
// exist, and allow it, is only known when it deploys.
func validateDatabases(links []DatabaseLink, env map[string]string, preview bool) error {
	names, secrets := map[string]bool{}, map[string]bool{}
	for i, l := range links {
		field := fmt.Sprintf("databases[%d]", i)
		secret := l.SecretName()
		_, inEnv := env[secret]
		switch {
		case l.Name == "":
			return fmt.Errorf("%s.name is required: the managed database, e.g. shop-db", field)
		case !namePattern.MatchString(l.Name) || len(l.Name) > maxLabel:
			return fmt.Errorf("%s.name: %q isn't a database's name (lowercase letters, digits and dashes)", field, l.Name)
		case names[l.Name]:
			return fmt.Errorf("%s: %s is listed twice", field, l.Name)
		case !variablePattern.MatchString(secret):
			return fmt.Errorf("%s.secret: %q can't be the name of a secret", field, secret)
		case secrets[secret]:
			return fmt.Errorf("%s.secret: %s is another database's already: give each its own", field, secret)
		case inEnv:
			return fmt.Errorf("%s.secret: env sets %s too: remove it there, or choose another name", field, secret)
		case preview && l.Database != "":
			return fmt.Errorf("%s.database isn't available for previews: each has a database of its own", field)
		}
		names[l.Name], secrets[secret] = true, true
		if secret = l.ReplicasSecret; secret == "" {
			continue
		}
		_, inEnv = env[secret]
		switch {
		case !variablePattern.MatchString(secret):
			return fmt.Errorf("%s.replicas_secret: %q can't be the name of a secret", field, secret)
		case secrets[secret]:
			return fmt.Errorf("%s.replicas_secret: %s is a secret of a database already: give each its own", field, secret)
		case inEnv:
			return fmt.Errorf("%s.replicas_secret: env sets %s too: remove it there, or choose another name", field, secret)
		}
		secrets[secret] = true
	}
	return nil
}
