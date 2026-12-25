package lb

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/lb/patches"
)

// The firewall (docs/roadmap/waf.md): the docktrine_waf handler on HTTP
// routes, from the settings here. A route's settings override the global
// default's, field by field; a route that sets none follows it.

// Firewall modes.
const (
	FirewallOff    = "off"
	FirewallDetect = "detect"
	FirewallBlock  = "block"
)

// What happens to a body over the firewall's body limit.
const (
	// Inspected up to the limit, the rest passed on unread
	OverLimitPass = "pass"
	// 413 in block mode; logged in detect
	OverLimitRefuse = "refuse"
)

// WAFHandler is the docktrine module's firewall handler.
const WAFHandler = "docktrine_waf"

// Firewall body limits, as the handler takes them.
const (
	DefaultFirewallBodyLimit = 128 << 10
	MaxFirewallBodyLimit     = 1 << 30
)

// Firewall is a route's firewall settings, or the global default's (which
// has no exclusions). Zero values mean "the default's" on a route, and the
// handler's own default (paranoia 1, 128 KiB, uploads pass and others
// refuse) globally.
type Firewall struct {
	// off, detect or block; a route without one follows the default
	Mode string `json:"mode,omitempty" enums:"off,detect,block"`
	// The Core Rule Set's paranoia level, 1 to 4
	Paranoia int `json:"paranoia,omitempty"`
	// Bytes of a request body inspected, at most 1 GiB
	BodyLimit int64 `json:"body_limit,omitempty"`
	// What happens to a body over the limit
	OverLimit *OverLimit `json:"over_limit,omitempty"`
	// Rules turned off for the route, everywhere or under a path prefix;
	// routes only
	Exclusions []FirewallExclusion `json:"exclusions,omitempty"`
	// Virtual patches (lb/patches, "VP-0001") the route doesn't run; every
	// other one runs, following the mode. Routes only
	PatchesOff []string `json:"patches_off,omitempty"`
}

// OverLimit says what happens to a body over the limit: uploads
// (UploadTypes, by default multipart/form-data and
// application/octet-stream) and other bodies (JSON, forms, XML), which an
// attacker could pad past the limit to hide an exploit.
type OverLimit struct {
	// pass (default) or refuse
	Uploads string `json:"uploads,omitempty" enums:"pass,refuse"`
	// refuse (default) or pass
	Others string `json:"others,omitempty" enums:"pass,refuse"`
	// Media types counted as uploads, instead of the default ones
	UploadTypes []string `json:"upload_types,omitempty"`
}

// FirewallExclusion turns a rule off for a route, or only under a path
// prefix.
type FirewallExclusion struct {
	Rule int    `json:"rule"`
	Path string `json:"path,omitempty"`
}

// IsZero reports whether f sets nothing, so a route with it follows the
// default.
func (f *Firewall) IsZero() bool {
	return f == nil || f.Mode == "" && f.Paranoia == 0 && f.BodyLimit == 0 && f.OverLimit == nil && len(f.Exclusions) == 0 && len(f.PatchesOff) == 0
}

var firewallMediaType = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]*/[a-z0-9][a-z0-9!#$&^_.+-]*$`)

// ValidateFirewall checks a route's firewall settings (global false) or the
// global default's, and normalises them: upload types lowercased,
// duplicate exclusions dropped, an empty over_limit removed. The checks are
// the handler's, so a config never fails on them.
func ValidateFirewall(f *Firewall, global bool) error {
	if f == nil {
		return nil
	}
	switch f.Mode {
	case FirewallOff, FirewallDetect, FirewallBlock:
	case "":
		if global {
			return fmt.Errorf("firewall: mode must be off, detect or block")
		}
	default:
		return fmt.Errorf("firewall: mode must be off, detect or block, not %q", f.Mode)
	}
	if f.Paranoia < 0 || f.Paranoia > 4 {
		return fmt.Errorf("firewall: paranoia must be 1 to 4, not %d", f.Paranoia)
	}
	if f.BodyLimit < 0 || f.BodyLimit > MaxFirewallBodyLimit {
		return fmt.Errorf("firewall: body_limit must be 1 byte to 1 GiB, not %d", f.BodyLimit)
	}
	if o := f.OverLimit; o != nil {
		for _, v := range []string{o.Uploads, o.Others} {
			if v != "" && v != OverLimitPass && v != OverLimitRefuse {
				return fmt.Errorf("firewall: over_limit takes pass or refuse, not %q", v)
			}
		}
		if o.UploadTypes != nil {
			types := []string{}
			for _, t := range o.UploadTypes {
				t = strings.ToLower(strings.TrimSpace(t))
				if len(t) > 128 || !firewallMediaType.MatchString(t) {
					return fmt.Errorf("firewall: upload type %q isn't a media type (type/subtype, no parameters)", t)
				}
				if !slices.Contains(types, t) {
					types = append(types, t)
				}
			}
			o.UploadTypes = types
			if len(types) == 0 {
				o.UploadTypes = nil
			}
		}
		if o.Uploads == "" && o.Others == "" && o.UploadTypes == nil {
			f.OverLimit = nil
		}
	}
	if global && len(f.Exclusions) > 0 {
		return fmt.Errorf("firewall: exclusions are set on a route, not on the default")
	}
	var excl []FirewallExclusion
	for _, e := range f.Exclusions {
		if e.Rule < 1 {
			return fmt.Errorf("firewall: an exclusion needs a rule ID, not %d", e.Rule)
		}
		if e.Path != "" && !validExclusionPath(e.Path) {
			return fmt.Errorf("firewall: exclusion of rule %d: path %q must start with / and have no spaces, quotes or control characters", e.Rule, e.Path)
		}
		if !slices.Contains(excl, e) {
			excl = append(excl, e)
		}
	}
	f.Exclusions = excl
	if global && len(f.PatchesOff) > 0 {
		return fmt.Errorf("firewall: patches are turned off on a route, not on the default")
	}
	var off []string
	for _, id := range f.PatchesOff {
		id = strings.ToUpper(strings.TrimSpace(id))
		if !patches.Known(id) {
			return fmt.Errorf("firewall: there's no virtual patch %q", id)
		}
		if !slices.Contains(off, id) {
			off = append(off, id)
		}
	}
	slices.Sort(off)
	f.PatchesOff = off
	return nil
}

func validExclusionPath(p string) bool {
	if !strings.HasPrefix(p, "/") || len(p) > 1024 {
		return false
	}
	for _, c := range p {
		if c <= ' ' || c == 0x7f || c == '"' || c == '\'' || c == '\\' {
			return false
		}
	}
	return true
}

// EffectiveFirewall is what a route runs: its own settings over the
// default's, field by field, with the handler's defaults filled in.
// Docktrine's own routes are off unless they set a mode: registry pushes
// and API bodies would trip the Core Rule Set. tcp and udp routes, and
// redirects, are always off: there's no HTTP request to a backend to
// inspect.
func EffectiveFirewall(r Route, def Firewall) Firewall {
	f := Firewall{Mode: def.Mode, Paranoia: def.Paranoia, BodyLimit: def.BodyLimit}
	var over OverLimit
	if def.OverLimit != nil {
		over = *def.OverLimit
	}
	if r.Source == SourceSystem {
		f.Mode = FirewallOff
	}
	if rf := r.Firewall; rf != nil {
		if rf.Mode != "" {
			f.Mode = rf.Mode
		}
		if rf.Paranoia != 0 {
			f.Paranoia = rf.Paranoia
		}
		if rf.BodyLimit != 0 {
			f.BodyLimit = rf.BodyLimit
		}
		if o := rf.OverLimit; o != nil {
			if o.Uploads != "" {
				over.Uploads = o.Uploads
			}
			if o.Others != "" {
				over.Others = o.Others
			}
			if o.UploadTypes != nil {
				over.UploadTypes = o.UploadTypes
			}
		}
		f.Exclusions = rf.Exclusions
		f.PatchesOff = rf.PatchesOff
	}
	if f.Mode == "" || r.Kind != KindHTTP || r.Options.Redirect != nil {
		f.Mode = FirewallOff
	}
	if f.Paranoia == 0 {
		f.Paranoia = 1
	}
	if f.BodyLimit == 0 {
		f.BodyLimit = DefaultFirewallBodyLimit
	}
	if over.Uploads == "" {
		over.Uploads = OverLimitPass
	}
	if over.Others == "" {
		over.Others = OverLimitRefuse
	}
	f.OverLimit = &over
	return f
}

// renderWAF is the route's docktrine_waf handler, or nil when its firewall
// is off. ranges: the gateway takes exclusions of a range of rules.
func renderWAF(r *Route, def Firewall, ranges bool) obj {
	f := EffectiveFirewall(*r, def)
	if f.Mode == FirewallOff {
		return nil
	}
	over := obj{"uploads": f.OverLimit.Uploads, "others": f.OverLimit.Others}
	if len(f.OverLimit.UploadTypes) > 0 {
		over["upload_types"] = f.OverLimit.UploadTypes
	}
	h := obj{
		"handler":    WAFHandler,
		"route":      strconv.FormatInt(r.ID, 10),
		"mode":       f.Mode,
		"paranoia":   f.Paranoia,
		"body_limit": f.BodyLimit,
		"over_limit": over,
	}
	var excl []any
	if r.Source == SourceSystem {
		excl = ownExclusions(ranges)
	}
	for _, e := range f.Exclusions {
		x := obj{"rule": e.Rule}
		if e.Path != "" {
			x["path"] = e.Path
		}
		excl = append(excl, x)
	}
	if len(excl) > 0 {
		h["exclusions"] = excl
	}
	if len(f.PatchesOff) > 0 {
		h["patches_off"] = f.PatchesOff
	}
	return h
}

// PatchSetApp is the gateway's app that takes a virtual patch set newer
// than the image's (lb/docktrine/patchset.go).
const PatchSetApp = "docktrine_patches"

// renderPatchSet is the docktrine_patches app: each patch's identity and
// rules, which is all the handler reads. With no set, the local patches
// are added to the image's. staged are the set's (or image's) patches in
// their staged rollout: logged only.
func renderPatchSet(set *patches.Set, local []LocalPatch, staged []string) obj {
	app := obj{}
	if set != nil {
		list := make([]any, len(set.Patches))
		for i, p := range set.Patches {
			list[i] = obj{"id": p.ID, "cves": p.CVEs, "title": p.Title, "rules": p.Rules}
		}
		app["version"], app["patches"] = set.Version, list
	}
	if len(local) > 0 {
		list := make([]any, len(local))
		for i, p := range local {
			o := obj{"id": p.ID, "cves": p.CVEs, "title": p.Title, "rules": p.Rules}
			if p.Detect {
				o["detect"] = true
			}
			list[i] = o
		}
		app["local"] = list
	}
	if len(staged) > 0 {
		app["detect"] = staged
	}
	return app
}

// hasHandler reports whether a handler of that name is anywhere in v.
func hasHandler(v any, name string) bool {
	switch v := v.(type) {
	case obj:
		if v["handler"] == name {
			return true
		}
		for _, x := range v {
			if hasHandler(x, name) {
				return true
			}
		}
	case []any:
		for _, x := range v {
			if hasHandler(x, name) {
				return true
			}
		}
	}
	return false
}

// BodyLimitSuggestion is the body limit Docktrine suggests for the
// gateway, with why. It's shown next to the setting, never applied.
type BodyLimitSuggestion struct {
	Bytes  int64  `json:"bytes"`
	CPUs   int    `json:"cpus"`
	Memory int64  `json:"memory_bytes"`
	Reason string `json:"reason"`
}

// What the suggestion is built from: lb/bench/README.md, "The firewall".
const (
	// CPU a byte of text in a body costs to inspect, worst case
	suggestCPUPerByte = 3e-6 // seconds
	// CPU one request at the limit may cost, a CPU
	suggestCPUBudget = 0.05 // seconds
	// Memory a request in flight takes, as a multiple of what's inspected
	suggestMemPerByte = 5
	// A burst of requests in flight at the limit...
	suggestBurst = 64
	// ...stays within this share of the gateway's memory
	suggestMemShare = 0.10
	suggestMin      = 8 << 10
	suggestMax      = 1 << 20
)

// SuggestBodyLimit sizes the body limit for a gateway with cpus and memory
// bytes. The CPUs bound it first: a text body costs about 3 us of CPU a
// byte, so at the limit it should cost no more than 50 ms of each CPU (16
// KiB on one). Memory second: 64 requests in flight at the limit, at five
// times their size each, stay within a tenth of it. The result is a power
// of two from 8 KiB to 1 MiB.
func SuggestBodyLimit(cpus int, memory int64) BodyLimitSuggestion {
	if cpus < 1 {
		cpus = 1
	}
	byCPU := int64(float64(cpus) * suggestCPUBudget / suggestCPUPerByte)
	byMem := int64(float64(memory) * suggestMemShare / (suggestBurst * suggestMemPerByte))
	limit, bound := byCPU, "CPU"
	if memory > 0 && byMem < byCPU {
		limit, bound = byMem, "memory"
	}
	b := int64(suggestMin)
	for b*2 <= limit && b*2 <= suggestMax {
		b *= 2
	}
	s := BodyLimitSuggestion{Bytes: b, CPUs: cpus, Memory: memory}
	cpuWord := "CPUs"
	if cpus == 1 {
		cpuWord = "CPU"
	}
	cost := float64(b) * suggestCPUPerByte
	s.Reason = fmt.Sprintf("%s, %d %s: %s. A body of text at the limit costs about %.0f ms of CPU to inspect, so about %.0f a second fill the gateway's CPUs",
		humanSize(memory), cpus, cpuWord, humanSize(b), cost*1000, float64(cpus)/cost)
	if bound == "memory" {
		s.Reason += fmt.Sprintf(", and %d requests in flight at it stay within a tenth of the memory", suggestBurst)
	}
	return s
}

// humanSize is 16 KiB, 512 MiB, 2 GiB.
func humanSize(n int64) string {
	units := []string{"bytes", "KiB", "MiB", "GiB", "TiB"}
	f, i := float64(n), 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if f == float64(int64(f)) {
		return fmt.Sprintf("%d %s", int64(f), units[i])
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}
