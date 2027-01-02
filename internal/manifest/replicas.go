package manifest

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// MaxReplicas is the most replicas an environment may ask for.
const MaxReplicas = 32

// Placement filters the nodes the scheduler may give replicas to. Pinned
// nodes (node:, nodes:) aren't filtered.
type Placement struct {
	// Scheduled nodes must have every one of these labels
	Labels map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
	// never (default): intermittent nodes get no replica; extra: each
	// gets one on top of the count
	Intermittent string `yaml:"intermittent,omitempty" json:"intermittent,omitempty"`
}

// HealthOptions are the gateway's active checks of each replica.
type HealthOptions struct {
	Interval string `yaml:"interval,omitempty" json:"interval,omitempty"`
	Timeout  string `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	// Failures in a row before a replica leaves the pool
	Fall int `yaml:"fall,omitempty" json:"fall,omitempty"`
	// Successes in a row before it's back
	Rise int `yaml:"rise,omitempty" json:"rise,omitempty"`
	// The status a healthy replica answers: 200, or a class like 2xx
	Status string `yaml:"status,omitempty" json:"status,omitempty"`
}

// Retries says which requests the gateway tries again on another replica
// after they were sent. Requests that never got through always are.
type Retries struct {
	Methods  []string `yaml:"methods,omitempty" json:"methods,omitempty"`
	Duration string   `yaml:"duration,omitempty" json:"duration,omitempty"`
}

var labelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,61}[a-z0-9])?$`)

// ValidateLabels checks node labels, or the labels placement asks for:
// keys and values of lowercase letters, digits, dots, dashes and
// underscores, up to 63 characters.
func ValidateLabels(labels map[string]string) error {
	if len(labels) > 32 {
		return fmt.Errorf("at most 32 labels")
	}
	for k, v := range labels {
		if !labelPattern.MatchString(k) {
			return fmt.Errorf("label %q: keys are lowercase letters, digits, '.', '-' and '_', up to 63 characters", k)
		}
		if !labelPattern.MatchString(v) {
			return fmt.Errorf("label %s=%q: values are lowercase letters, digits, '.', '-' and '_', up to 63 characters", k, v)
		}
	}
	return nil
}

func validDuration(field, value string, min, max time.Duration) error {
	if value == "" {
		return nil
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		return fmt.Errorf("%s: %q isn't a duration like 2s", field, value)
	}
	if d < min || d > max {
		return fmt.Errorf("%s: must be between %s and %s", field, min, max)
	}
	return nil
}

var statusPattern = regexp.MustCompile(`^[1-5]([0-9][0-9]|xx)$`)

func (h *HealthOptions) Validate() error {
	if err := validDuration("health.interval", h.Interval, 500*time.Millisecond, 5*time.Minute); err != nil {
		return err
	}
	if err := validDuration("health.timeout", h.Timeout, 100*time.Millisecond, time.Minute); err != nil {
		return err
	}
	if h.Fall < 0 || h.Fall > 10 || h.Rise < 0 || h.Rise > 10 {
		return fmt.Errorf("health.fall and health.rise must be between 1 and 10")
	}
	if h.Status != "" && !statusPattern.MatchString(h.Status) {
		return fmt.Errorf("health.status: %q, expected a status like 200 or a class like 2xx", h.Status)
	}
	return nil
}

func (p *Placement) Validate() error {
	switch p.Intermittent {
	case "", "never", "extra":
	default:
		return fmt.Errorf("placement.intermittent: %q, expected never or extra", p.Intermittent)
	}
	if err := ValidateLabels(p.Labels); err != nil {
		return fmt.Errorf("placement.labels: %w", err)
	}
	return nil
}

var (
	balancePolicies = []string{"round_robin", "least_conn", "random_two", "first"}
	stickyModes     = []string{"off", "cookie", "client_ip"}
	retryMethods    = []string{"GET", "HEAD", "OPTIONS", "PUT", "DELETE", "POST", "PATCH"}
)

func oneOf(value string, allowed []string) bool {
	for _, a := range allowed {
		if value == a {
			return true
		}
	}
	return false
}

// validatePolicy checks http.balance, http.sticky, http.retries and
// http.max_requests.
func (h *HTTPOptions) validatePolicy() error {
	if h.Balance != "" && !oneOf(h.Balance, balancePolicies) {
		return fmt.Errorf("http.balance: %q, expected one of %s", h.Balance, strings.Join(balancePolicies, ", "))
	}
	if h.Sticky != "" && !oneOf(h.Sticky, stickyModes) {
		return fmt.Errorf("http.sticky: %q, expected one of %s", h.Sticky, strings.Join(stickyModes, ", "))
	}
	if h.MaxRequests < 0 || h.MaxRequests > MaxMaxRequests {
		return fmt.Errorf("http.max_requests: must be between 0 (no limit) and %d", MaxMaxRequests)
	}
	if r := h.Retries; r != nil {
		for _, m := range r.Methods {
			if !oneOf(m, retryMethods) {
				return fmt.Errorf("http.retries.methods: %q, expected methods like GET or HEAD in capitals", m)
			}
		}
		if err := validDuration("http.retries.duration", r.Duration, 0, time.Minute); err != nil {
			return err
		}
	}
	return nil
}

// ReplicaKeys are an environment's keys about replicas, as in
// docktrine.yaml and in a Spec.
type ReplicaKeys struct {
	Node      string
	Nodes     []string
	Replicas  int
	Placement *Placement
	Health    *HealthOptions
	Drain     string
}

// Wanted is how many replicas the keys ask for: replicas, else one per
// pinned node, else one.
func (k ReplicaKeys) Wanted() int {
	switch {
	case k.Replicas > 0:
		return k.Replicas
	case len(k.Nodes) > 0:
		return len(k.Nodes)
	}
	return 1
}

// Extra says whether intermittent nodes get replicas on top of the count.
func (k ReplicaKeys) Extra() bool {
	return k.Placement != nil && k.Placement.Intermittent == "extra"
}

// Replicated says whether the environment may run on several nodes: it
// asks for more than one replica, or for extra ones on intermittent nodes.
func (k ReplicaKeys) Replicated() bool { return k.Wanted() > 1 || k.Extra() }

// validate checks the keys on their own. In a Spec, node is the first of
// nodes; in docktrine.yaml giving both is refused (spec says which).
func (k ReplicaKeys) validate(spec bool) error {
	if k.Replicas < 0 || k.Replicas > MaxReplicas {
		return fmt.Errorf("replicas: must be between 1 and %d", MaxReplicas)
	}
	if len(k.Nodes) > 0 {
		if !spec && k.Node != "" {
			return fmt.Errorf("node and nodes: give one; node: n1 is the same as nodes: [n1]")
		}
		if spec && k.Node != k.Nodes[0] {
			return fmt.Errorf("node must be the first of nodes")
		}
		seen := map[string]bool{}
		for _, n := range k.Nodes {
			if n == "" {
				return fmt.Errorf("nodes: a node name is empty")
			}
			if seen[n] {
				return fmt.Errorf("nodes: %s is listed twice (one replica per node)", n)
			}
			seen[n] = true
		}
		if k.Replicas > 0 && len(k.Nodes) > k.Replicas {
			return fmt.Errorf("nodes: %d pinned nodes but replicas: %d", len(k.Nodes), k.Replicas)
		}
	}
	if k.Placement != nil {
		if err := k.Placement.Validate(); err != nil {
			return err
		}
	}
	if k.Health != nil {
		if err := k.Health.Validate(); err != nil {
			return err
		}
	}
	return validDuration("drain", k.Drain, 0, 10*time.Minute)
}

// replicated is what a refusal of replicas looks at.
type replicated struct {
	keys        ReplicaKeys
	volumes     []string
	compose     string
	backup      bool
	publish     bool
	hostnames   bool
	healthcheck string
}

// refuse says why the environment can't run more than one replica, or
// nil. Each replica would run on its own node with its own copy of
// anything it writes.
func (r replicated) refuse() error {
	if !r.keys.Replicated() {
		return nil
	}
	n := fmt.Sprintf("replicas: %d", r.keys.Wanted())
	if r.keys.Wanted() <= 1 {
		n = "placement.intermittent: extra"
	}
	if len(r.volumes) > 0 {
		return fmt.Errorf("%s with volumes: each replica would write its own copy on its own node, and the copies would drift apart silently; keep data in another environment with one replica (a database) and reach it by a route", n)
	}
	if r.compose != "" {
		if err := composeVolumes(r.compose); err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
	}
	if r.backup {
		return fmt.Errorf("%s with backup: replicated environments keep no data to back up", n)
	}
	if r.publish {
		return fmt.Errorf("%s with publish: a port on each node isn't load balanced or health checked; use routes: for tcp and udp ports", n)
	}
	if r.hostnames && r.healthcheck == "" {
		return fmt.Errorf("%s needs a healthcheck path: the gateway checks each replica through its node's Traefik, which answers 404 for a hostname it has no container for, so without a path it can't tell a missing replica from the app's own 404", n)
	}
	if r.healthcheck != "" && !strings.HasPrefix(r.healthcheck, "/") {
		return fmt.Errorf("healthcheck: %q must be a path starting with /", r.healthcheck)
	}
	return nil
}

// ReplicatedCompose refuses a compose file that can't run as several
// replicas, for stacks only read once they're fetched from Git.
func ReplicatedCompose(compose string) error { return composeVolumes(compose) }

// composeVolumes refuses a compose file whose services keep data: a named
// or anonymous volume, or a writable bind mount. Read-only binds (files
// that ship with the stack to every node) and tmpfs are fine.
func composeVolumes(compose string) error {
	_, services, err := composeServices([]byte(compose))
	if err != nil {
		return err
	}
	if services == nil {
		return nil
	}
	for i := 0; i+1 < len(services.Content); i += 2 {
		name, def := services.Content[i].Value, services.Content[i+1]
		list := mapValue(def, "volumes")
		if list == nil {
			continue
		}
		for _, item := range list.Content {
			if reason := volumeKeepsData(item); reason != "" {
				return fmt.Errorf("service %s has %s: each replica would write its own copy on its own node, and the copies would drift apart silently; keep data in another environment with one replica and reach it by a route", name, reason)
			}
		}
	}
	return nil
}

// volumeKeepsData says what a service's volumes: entry is when replicas
// can't share it ("a named volume data"), or "" when they can.
func volumeKeepsData(item *yaml.Node) string {
	if item.Kind == yaml.MappingNode { // long syntax
		kind, source, readOnly := "volume", "", false
		if v := mapValue(item, "type"); v != nil {
			kind = v.Value
		}
		if v := mapValue(item, "source"); v != nil {
			source = v.Value
		}
		if v := mapValue(item, "read_only"); v != nil {
			readOnly = v.Value == "true"
		}
		switch kind {
		case "tmpfs", "npipe", "image":
			return ""
		case "bind":
			if readOnly {
				return ""
			}
			return fmt.Sprintf("a writable bind mount of %s", source)
		}
		if source == "" {
			return "an anonymous volume"
		}
		return fmt.Sprintf("a named volume %s", source)
	}
	// Short syntax: [source:]target[:mode]
	parts := strings.Split(item.Value, ":")
	if len(parts) == 1 {
		return fmt.Sprintf("an anonymous volume at %s", parts[0])
	}
	source := parts[0]
	readOnly := false
	if len(parts) > 2 {
		for _, opt := range strings.Split(parts[2], ",") {
			if opt == "ro" {
				readOnly = true
			}
		}
	}
	if strings.HasPrefix(source, ".") || strings.HasPrefix(source, "/") || strings.HasPrefix(source, "~") || strings.HasPrefix(source, "$") {
		if readOnly {
			return ""
		}
		return fmt.Sprintf("a writable bind mount of %s (add :ro if the replicas only read it)", source)
	}
	return fmt.Sprintf("a named volume %s", source)
}

// NamedVolumes says whether an app has data that backups would hold: a named
// volume. A stack from Git isn't read, so for that it's false.
func (s *Spec) NamedVolumes() bool {
	for _, v := range s.Volumes {
		if source, _, ok := strings.Cut(v, ":"); ok && source != "" && !strings.ContainsAny(source[:1], "/.~") {
			return true
		}
	}
	var file struct {
		Volumes map[string]any `yaml:"volumes"`
	}
	return s.Compose != "" && yaml.Unmarshal([]byte(s.Compose), &file) == nil && len(file.Volumes) > 0
}
