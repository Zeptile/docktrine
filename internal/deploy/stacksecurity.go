package deploy

import (
	"context"
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/client"
)

// Security profiles for stacks, per service. Design:
// docs/plans/container-security.md, "Profiles".
//
// They're applied to the stack as compose resolved it, override included,
// rather than written into the override: compose adds lists up, so an
// override can't take a capability back out, and it only knows services the
// file itself names, not those of `include:`. The host access check reads
// the stack as written, before any of this.

// secureStack limits the services of a resolved stack as the deploy's
// profile says. written are the services the compose file names, some of
// which may be off (compose's own profiles:).
func (t target) secureStack(doc, written map[string]any, log printer) error {
	if t.spec.Security == nil {
		return nil
	}
	s := *t.spec.Security
	log.Printf("Security profile: %s", s.Describe())
	services, _ := doc["services"].(map[string]any)
	for name := range s.Services {
		if services[name] == nil && written[name] == nil {
			return fmt.Errorf("security.services: %q is not a service in the compose file", name)
		}
	}
	names := []string{}
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		svc, _ := services[name].(map[string]any)
		if svc == nil {
			continue
		}
		own := s.ForService(name)
		if own.Profile == manifest.ProfileStrict {
			if err := checkInlineFiles(doc, svc, name); err != nil {
				return err
			}
		}
		_, named := s.Services[name]
		looser, unused := secureService(svc, own, named)
		if sandboxed(svc, own) {
			sandboxService(doc, svc, t.workload().network(), t.resolver)
		}
		if len(looser) > 0 {
			log.Printf("Note: the compose file gives %s more than the %s profile does: it %s", name, own.Profile, strings.Join(looser, ", "))
		}
		if len(unused) > 0 {
			log.Printf("Note: security.cap_add doesn't give %s %s, since the compose file drops it", name, strings.Join(unused, " "))
		}
	}
	return nil
}

// secureService limits one service. What the file sets that is stricter
// stays. What is looser stays too, and is returned: it asks for a looser
// profile. unused are capabilities of s that the file drops. named says that
// s is for this service, not for the whole stack.
func secureService(svc map[string]any, s manifest.Security, named bool) (looser, unused []string) {
	// One user for the whole stack doesn't replace what a service says
	if s.User != "" && (named || !present(svc["user"])) {
		svc["user"] = s.User
	}

	profilePids := map[string]int64{manifest.ProfileDefault: defaultPids, manifest.ProfileStrict: strictPids}[s.Profile]
	switch pids, set := stackPids(svc); {
	case !set && s.Pids > 0:
		setStackPids(svc, s.Pids)
	case !set && profilePids > 0:
		setStackPids(svc, profilePids)
	case set && s.Pids > 0 && (pids <= 0 || pids > s.Pids):
		setStackPids(svc, s.Pids)
	case set && s.Pids == 0 && profilePids > 0 && pids <= 0:
		looser = append(looser, "has no limit on processes")
	case set && s.Pids == 0 && profilePids > 0 && pids > profilePids:
		looser = append(looser, fmt.Sprintf("may have %d processes", pids))
	}
	if s.Profile == manifest.ProfileDocker {
		return looser, nil
	}

	refused, said := false, false
	for _, o := range list(svc["security_opt"]) {
		opt, _ := o.(string)
		if on, ok := noNewPrivileges(opt); ok {
			refused, said = on, true
		}
	}
	if !said {
		svc["security_opt"] = append(slices.Clone(list(svc["security_opt"])), "no-new-privileges:true")
	} else if !refused {
		looser = append(looser, "allows new privileges")
	}

	if isTrue(svc["privileged"]) {
		// Docker gives it every capability, whatever is dropped
		looser = append(looser, "is privileged")
	} else {
		more, none := secureCapabilities(svc, s)
		looser, unused = append(looser, more...), none
	}

	if s.Profile == manifest.ProfileStrict {
		svc["read_only"] = true
		tmpfs := slices.Clone(list(svc["tmpfs"]))
		for _, dir := range append([]string{"/tmp"}, s.Writable...) {
			if !mountsAt(svc, dir) {
				tmpfs = append(tmpfs, dir+":"+tmpfsOptions)
			}
		}
		svc["tmpfs"] = tmpfs
	}
	return looser, unused
}

// secureCapabilities sets cap_drop and cap_add. Docker drops first and adds
// after, so a capability in both is there, and one the file adds must not
// count as dropped.
func secureCapabilities(svc map[string]any, s manifest.Security) (looser, unused []string) {
	add, drop := capabilityNames(svc["cap_add"]), capabilityNames(svc["cap_drop"])
	gives := []string{}
	for _, c := range s.CapAdd {
		c = manifest.CapabilityName(c)
		switch {
		case slices.Contains(add, c) || slices.Contains(add, "ALL"):
		case slices.Contains(drop, c) || slices.Contains(drop, "ALL"):
			unused = append(unused, c)
			continue
		}
		gives = append(gives, c)
	}
	for _, c := range add {
		more := !slices.Contains(gives, c)
		if s.Profile == manifest.ProfileDefault {
			more = more && (c == "NET_RAW" || !manifest.IsDockerCapability(c))
		}
		if more {
			looser = append(looser, "adds "+c)
		}
	}
	// Every capability but those it drops by name: nothing to add to that
	if slices.Contains(add, "ALL") {
		return looser, unused
	}
	if s.Profile == manifest.ProfileStrict {
		for _, c := range gives {
			if !slices.Contains(add, c) {
				add = append(add, c)
			}
		}
		svc["cap_drop"] = []any{"ALL"}
		delete(svc, "cap_add")
		if len(add) > 0 {
			svc["cap_add"] = anyList(add)
		}
		return looser, unused
	}
	if !slices.Contains(append(add, gives...), "NET_RAW") && !slices.Contains(drop, "NET_RAW") && !slices.Contains(drop, "ALL") {
		svc["cap_drop"] = anyList(append(drop, "NET_RAW"))
	}
	return looser, unused
}

func anyList(names []string) []any {
	out := []any{}
	for _, n := range names {
		out = append(out, n)
	}
	return out
}

// capabilityNames are a list's capabilities as Docker names them, each once.
func capabilityNames(v any) []string {
	out := []string{}
	for _, x := range list(v) {
		if c := manifest.CapabilityName(fmt.Sprint(x)); !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// noNewPrivileges reads one security_opt; ok is false for any other option.
func noNewPrivileges(opt string) (on, ok bool) {
	rest, found := strings.CutPrefix(opt, "no-new-privileges")
	if !found {
		return false, false
	}
	if rest == "" {
		return true, true
	}
	if rest[0] != ':' && rest[0] != '=' {
		return false, false
	}
	on, err := strconv.ParseBool(rest[1:])
	return on, err == nil
}

func stackLimits(svc map[string]any) map[string]any {
	deploy, _ := svc["deploy"].(map[string]any)
	resources, _ := deploy["resources"].(map[string]any)
	limits, _ := resources["limits"].(map[string]any)
	return limits
}

// stackPids is a service's limit on processes, from either of the places
// compose takes it; not positive for none at all.
func stackPids(svc map[string]any) (int64, bool) {
	for _, v := range []any{svc["pids_limit"], stackLimits(svc)["pids"]} {
		if v == nil {
			continue
		}
		if n, err := strconv.ParseFloat(fmt.Sprint(v), 64); err == nil && n != 0 {
			return int64(n), true
		}
	}
	return 0, false
}

// setStackPids sets it in both places: compose refuses a pids_limit next to
// deploy.resources.limits that don't say the same.
func setStackPids(svc map[string]any, pids int64) {
	svc["pids_limit"] = pids
	if limits := stackLimits(svc); limits != nil {
		limits["pids"] = pids
	}
}

// mountsAt says whether the file mounts something at dir already.
func mountsAt(svc map[string]any, dir string) bool {
	for _, v := range list(svc["tmpfs"]) {
		target, _, _ := strings.Cut(fmt.Sprint(v), ":")
		if path.Clean(target) == dir {
			return true
		}
	}
	for _, v := range list(svc["volumes"]) {
		vol, _ := v.(map[string]any)
		if target, _ := vol["target"].(string); target != "" && path.Clean(target) == dir {
			return true
		}
	}
	return false
}

// checkStackUsers refuses, under strict, a service that would run as root
// without the compose file or the profile saying so. The images are on the
// node by then.
func (t target) checkStackUsers(ctx context.Context, cli *client.Client, doc map[string]any) error {
	if t.spec.Security == nil {
		return nil
	}
	services, _ := doc["services"].(map[string]any)
	for _, img := range composeServiceImages(doc, t.project()) {
		s := t.spec.Security.ForService(img.service)
		svc, _ := services[img.service].(map[string]any)
		s.User, _ = svc["user"].(string)
		if err := checkImageUser(ctx, cli, img.ref, &s); err != nil {
			return fmt.Errorf("%s: %w (for one service, security.services.%s.user)", img.service, err, img.service)
		}
	}
	return nil
}

// checkInlineFiles refuses, under strict, configs and secrets that aren't
// files: compose writes those into the container, which it can't when that's
// read-only, and only says so once the old one is gone.
func checkInlineFiles(doc, svc map[string]any, name string) error {
	for _, section := range []string{"configs", "secrets"} {
		defined, _ := doc[section].(map[string]any)
		for _, v := range list(svc[section]) {
			use, _ := v.(map[string]any)
			source, _ := use["source"].(string)
			entry, _ := defined[source].(map[string]any)
			if entry != nil && !present(entry["file"]) {
				return fmt.Errorf("%s uses the %s %s, which isn't a file: compose can't put it in a read-only container, which the strict profile makes it. Use `file:`, or another profile for it under security.services",
					name, strings.TrimSuffix(section, "s"), source)
			}
		}
	}
	return nil
}
