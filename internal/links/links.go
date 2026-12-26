// Package links works out which environments may connect to which private
// services: from what both docktrine.yaml files say, and what people
// granted or revoked live. Everything here is pure; storing it is
// internal/database's job.
//
// Design: docs/roadmap/private-network.md#both-sides-agree.
package links

import (
	"sort"
	"time"

	"github.com/Zeptile/docktrine/internal/manifest"
)

// Link states.
const (
	// The consumer may connect, to the ports marked allowed
	StateAllowed = "allowed"
	// Declared, but it can't connect yet: see Link.Reason
	StatePending = "pending"
	// Someone revoked it, whatever the provider's file says
	StateRevoked = "revoked"
)

// Why a link is pending.
const (
	// The provider doesn't exist, or was destroyed
	ReasonNoProvider = "no_provider"
	// The provider's last deploy has no private services
	ReasonNoService = "no_service"
	// The provider doesn't allow this consumer
	ReasonNotAllowed = "not_allowed"
)

// Ref names an environment, or as the consumer of a Decision or an allow
// entry, several: shop/preview is every preview of shop, shop/* all of
// its environments.
type Ref struct {
	App         string `json:"app"`
	Environment string `json:"environment"`
}

func (r Ref) String() string { return r.App + "/" + r.Environment }

// Environment is a deployed environment, as its last successful deploy
// left it.
type Environment struct {
	Ref
	// Previews are named preview-<branch>, but so could another
	// environment be: only this tells
	Preview bool
	Private []manifest.PrivateService
	Uses    []string
	// The node's own ports it connects to (host_ports:)
	HostPorts []string
}

// Covers says whether r, as an allow entry, covers the environment.
func (r Ref) Covers(e Environment) bool {
	if r.App != e.App {
		return false
	}
	switch r.Environment {
	case manifest.AnyEnvironment:
		return true
	case manifest.PreviewEnvironment:
		return e.Preview
	}
	return r.Environment == e.Environment
}

// Decision is a live grant or revocation, made without a deploy.
type Decision struct {
	// May cover several environments, like an allow entry
	Consumer Ref `json:"consumer"`
	Provider Ref `json:"provider"`
	// Revoked, or granted
	Revoked bool      `json:"revoked"`
	By      string    `json:"by,omitempty"`
	At      time.Time `json:"at"`
}

// Port is a port of the provider's private service.
type Port struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	// The consumer may connect to it
	Allowed bool `json:"allowed"`
}

// Link is a consumer's use of a provider.
type Link struct {
	Consumer Ref    `json:"consumer"`
	Provider Ref    `json:"provider"`
	State    string `json:"state"`
	// Why it's pending
	Reason string `json:"reason,omitempty"`
	// The provider's docktrine.yaml allows it, on one port at least
	InFile bool `json:"in_file"`
	// Every port of the provider. Files allow by port, so a link may be
	// allowed on some only; a live grant opens them all.
	Ports []Port `json:"ports"`
	// The live grant or revocation that applies, if any
	Decision *Decision `json:"decision,omitempty"`
}

// Resolve returns a link for each environment each one uses, by consumer
// then provider. Without a matching uses there's no link, whatever is
// allowed or granted. Any revocation that covers the consumer wins, over
// the file and over grants, however precise.
func Resolve(envs []Environment, decisions []Decision) []Link {
	byRef := make(map[Ref]Environment, len(envs))
	for _, e := range envs {
		byRef[e.Ref] = e
	}
	byProvider := map[Ref][]Decision{}
	for _, d := range decisions {
		byProvider[d.Provider] = append(byProvider[d.Provider], d)
	}

	out := []Link{}
	for _, consumer := range envs {
		for _, use := range consumer.Uses {
			app, env, err := manifest.ParseAppRef(use)
			if err != nil {
				continue // the manifest was checked when it deployed
			}
			ref := Ref{app, env}
			provider, exists := byRef[ref]
			out = append(out, resolve(consumer, ref, provider, exists, byProvider[ref]))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Consumer != out[j].Consumer {
			return less(out[i].Consumer, out[j].Consumer)
		}
		return less(out[i].Provider, out[j].Provider)
	})
	return out
}

func resolve(consumer Environment, ref Ref, provider Environment, exists bool, decisions []Decision) Link {
	l := Link{Consumer: consumer.Ref, Provider: ref, Ports: []Port{}}
	for i, d := range decisions {
		if d.Consumer.Covers(consumer) && (l.Decision == nil || d.Revoked && !l.Decision.Revoked) {
			l.Decision = &decisions[i]
		}
	}
	revoked := l.Decision != nil && l.Decision.Revoked
	granted := l.Decision != nil && !l.Decision.Revoked

	open := false
	for _, p := range provider.Private {
		inFile := allows(p.Allow, consumer)
		l.InFile = l.InFile || inFile
		allowed := !revoked && (granted || inFile)
		open = open || allowed
		l.Ports = append(l.Ports, Port{Port: p.Port, Protocol: p.Proto(), Allowed: allowed})
	}

	switch {
	case revoked:
		l.State = StateRevoked
	case open:
		l.State = StateAllowed
	default:
		l.State = StatePending
		switch {
		case !exists:
			l.Reason = ReasonNoProvider
		case len(provider.Private) == 0:
			l.Reason = ReasonNoService
		default:
			l.Reason = ReasonNotAllowed
		}
	}
	return l
}

func allows(allow []string, consumer Environment) bool {
	for _, a := range allow {
		if app, env, err := manifest.ParseAppRef(a); err == nil && (Ref{app, env}).Covers(consumer) {
			return true
		}
	}
	return false
}

func less(a, b Ref) bool {
	if a.App != b.App {
		return a.App < b.App
	}
	return a.Environment < b.Environment
}

// Name is an environment's name on the network, as a provider of private
// services: <environment>.<app>.internal.
func Name(r Ref) string { return r.Environment + "." + r.App + ".internal" }
