package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// MaxMaxRequests is the highest http.max_requests.
const MaxMaxRequests = 1_000_000

// Balancing is how the load balancer shares an environment's requests
// between its replicas: the keys of docktrine.yaml that can also be changed
// without a deploy. Empty fields aren't set. Nodes and the replica count
// aren't here: they change by scaling.
type Balancing struct {
	// round_robin, least_conn, random_two or first
	Balance string `yaml:"balance,omitempty" json:"balance,omitempty"`
	// off, cookie or client_ip
	Sticky string `yaml:"sticky,omitempty" json:"sticky,omitempty"`
	// Requests in flight to each replica; 0 is no limit
	MaxRequests *int     `yaml:"max_requests,omitempty" json:"max_requests,omitempty"`
	Retries     *Retries `yaml:"retries,omitempty" json:"retries,omitempty"`
	// The gateway's checks; the path is healthcheck:, which needs a deploy
	Health *HealthOptions `yaml:"health,omitempty" json:"health,omitempty"`
	Drain  string         `yaml:"drain,omitempty" json:"drain,omitempty"`
}

// DefaultBalancing is what an environment that sets nothing gets. The load
// balancer and deploys have the same defaults (internal/lb/policy.go,
// defaultDrain).
func DefaultBalancing() Balancing {
	none := 0
	return Balancing{
		Balance:     "round_robin",
		Sticky:      "off",
		MaxRequests: &none,
		Retries:     &Retries{Methods: []string{"GET", "HEAD", "OPTIONS"}, Duration: "5s"},
		Health:      &HealthOptions{Interval: "2s", Timeout: "2s", Fall: 2, Rise: 2, Status: "2xx"},
		Drain:       "10s",
	}
}

// Balancing are the spec's own settings, only the ones it sets.
func (s *Spec) Balancing() Balancing {
	b := Balancing{Health: s.Health, Drain: s.Drain}
	if h := s.HTTP; h != nil {
		b.Balance, b.Sticky, b.Retries = h.Balance, h.Sticky, h.Retries
		if h.MaxRequests != 0 {
			n := h.MaxRequests
			b.MaxRequests = &n
		}
	}
	return b
}

// WithBalancing is a copy of the spec with b's settings on top of its own.
func (s *Spec) WithBalancing(b Balancing) *Spec {
	out := *s
	b = b.Over(s.Balancing())
	out.Health, out.Drain = b.Health, b.Drain
	http := HTTPOptions{}
	if s.HTTP != nil {
		http = *s.HTTP
	}
	http.Balance, http.Sticky, http.Retries, http.MaxRequests = b.Balance, b.Sticky, b.Retries, 0
	if b.MaxRequests != nil {
		http.MaxRequests = *b.MaxRequests
	}
	if s.HTTP != nil || b.Balance != "" || b.Sticky != "" || b.Retries != nil || b.MaxRequests != nil {
		out.HTTP = &http
	}
	return &out
}

// Over is base with the settings b has on top. Neither is changed.
func (b Balancing) Over(base Balancing) Balancing {
	out := base
	set(&out.Balance, b.Balance)
	set(&out.Sticky, b.Sticky)
	set(&out.Drain, b.Drain)
	if b.MaxRequests != nil {
		out.MaxRequests = b.MaxRequests
	}
	if b.Retries != nil {
		r := Retries{}
		if base.Retries != nil {
			r = *base.Retries
		}
		if len(b.Retries.Methods) > 0 {
			r.Methods = b.Retries.Methods
		}
		set(&r.Duration, b.Retries.Duration)
		out.Retries = &r
	}
	if b.Health != nil {
		h := HealthOptions{}
		if base.Health != nil {
			h = *base.Health
		}
		set(&h.Interval, b.Health.Interval)
		set(&h.Timeout, b.Health.Timeout)
		set(&h.Status, b.Health.Status)
		if b.Health.Fall != 0 {
			h.Fall = b.Health.Fall
		}
		if b.Health.Rise != 0 {
			h.Rise = b.Health.Rise
		}
		out.Health = &h
	}
	return out
}

func set(to *string, v string) {
	if v != "" {
		*to = v
	}
}

// Diff is what b sets differently from base, and the names of those keys
// ("sticky", "health.interval"). Both are complete (Over DefaultBalancing).
func (b Balancing) Diff(base Balancing) (Balancing, []string) {
	var out Balancing
	names := []string{}
	str := func(name, v, was string, to *string) {
		if v != was {
			*to = v
			names = append(names, name)
		}
	}
	str("balance", b.Balance, base.Balance, &out.Balance)
	str("sticky", b.Sticky, base.Sticky, &out.Sticky)
	if *b.MaxRequests != *base.MaxRequests {
		out.MaxRequests = b.MaxRequests
		names = append(names, "max_requests")
	}
	var r Retries
	if !slices.Equal(b.Retries.Methods, base.Retries.Methods) {
		r.Methods = b.Retries.Methods
		names = append(names, "retries.methods")
	}
	str("retries.duration", b.Retries.Duration, base.Retries.Duration, &r.Duration)
	if len(r.Methods) > 0 || r.Duration != "" {
		out.Retries = &r
	}
	var h HealthOptions
	str("health.interval", b.Health.Interval, base.Health.Interval, &h.Interval)
	str("health.timeout", b.Health.Timeout, base.Health.Timeout, &h.Timeout)
	if b.Health.Fall != base.Health.Fall {
		h.Fall = b.Health.Fall
		names = append(names, "health.fall")
	}
	if b.Health.Rise != base.Health.Rise {
		h.Rise = b.Health.Rise
		names = append(names, "health.rise")
	}
	str("health.status", b.Health.Status, base.Health.Status, &h.Status)
	if h != (HealthOptions{}) {
		out.Health = &h
	}
	str("drain", b.Drain, base.Drain, &out.Drain)
	return out, names
}

// Patch applies a JSON patch to b: keys it has are set, null puts back
// file's value, and keys it leaves out stay. retries and health are patched
// key by key. Both are complete, and so is the result.
func (b Balancing) Patch(patch []byte, file Balancing) (Balancing, error) {
	var p map[string]json.RawMessage
	if err := json.Unmarshal(patch, &p); err != nil || p == nil {
		return b, fmt.Errorf("expected an object of settings, like {\"sticky\": \"cookie\"}")
	}
	current, from := b.fields(), file.fields()
	for k, v := range p {
		if _, ok := current[k]; !ok {
			switch k {
			case "replicas", "nodes", "node":
				return b, fmt.Errorf("%s: replicas and nodes change by scaling (docktrine scale)", k)
			}
			return b, fmt.Errorf("%s: not one of balance, sticky, max_requests, retries, health, drain", k)
		}
		if string(v) == "null" {
			current[k] = from[k]
			continue
		}
		if k != "retries" && k != "health" {
			current[k] = v
			continue
		}
		var sub, cur, orig map[string]json.RawMessage
		if err := json.Unmarshal(v, &sub); err != nil {
			return b, fmt.Errorf("%s: expected an object", k)
		}
		_ = json.Unmarshal(current[k], &cur)
		_ = json.Unmarshal(from[k], &orig)
		for sk, sv := range sub {
			if _, ok := cur[sk]; !ok {
				if k == "health" && sk == "path" {
					return b, fmt.Errorf("health.path: the path is healthcheck: in docktrine.yaml, which a deploy changes")
				}
				return b, fmt.Errorf("%s.%s: no such setting", k, sk)
			}
			if string(sv) == "null" {
				sv = orig[sk]
			}
			cur[sk] = sv
		}
		current[k], _ = json.Marshal(cur)
	}
	data, err := json.Marshal(current)
	if err != nil {
		return b, err
	}
	var out Balancing
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return b, fmt.Errorf("invalid settings: %s", strings.TrimPrefix(err.Error(), "json: "))
	}
	if out.MaxRequests != nil && (*out.MaxRequests < 0 || *out.MaxRequests > MaxMaxRequests) {
		return b, fmt.Errorf("max_requests must be between 0 (no limit) and %d", MaxMaxRequests)
	}
	// "" and 0 stand for the default, as in docktrine.yaml
	return out.Over(DefaultBalancing()), nil
}

// fields are the settings by JSON key.
func (b Balancing) fields() map[string]json.RawMessage {
	data, _ := json.Marshal(b)
	out := map[string]json.RawMessage{}
	_ = json.Unmarshal(data, &out)
	return out
}

// YAML is docktrine.yaml's part that keeps b in environment env.
func (b Balancing) YAML(env string) string {
	type http struct {
		Balance     string   `yaml:"balance,omitempty"`
		Sticky      string   `yaml:"sticky,omitempty"`
		MaxRequests *int     `yaml:"max_requests,omitempty"`
		Retries     *Retries `yaml:"retries,omitempty"`
	}
	type keys struct {
		Health *HealthOptions `yaml:"health,omitempty"`
		Drain  string         `yaml:"drain,omitempty"`
		HTTP   *http          `yaml:"http,omitempty"`
	}
	k := keys{Health: b.Health, Drain: b.Drain}
	if h := (http{b.Balance, b.Sticky, b.MaxRequests, b.Retries}); h != (http{}) {
		k.HTTP = &h
	}
	if k == (keys{}) {
		return ""
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	_ = enc.Encode(map[string]map[string]keys{"environments": {env: k}})
	return out.String()
}
