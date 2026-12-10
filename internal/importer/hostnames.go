package importer

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types"
)

var (
	// Host(`a`) and Host(`a`, `b`) in a Traefik rule
	traefikHost   = regexp.MustCompile("Host\\(([^)]*)\\)")
	quoted        = regexp.MustCompile("[`\"']([^`\"']+)[`\"']")
	traefikRule   = regexp.MustCompile(`^traefik\.http\.routers\.([^.]+)\.rule$`)
	traefikPort   = regexp.MustCompile(`^traefik\.http\.services\.([^.]+)\.loadbalancer\.server\.port$`)
	hostnameRegex = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,63}$`)
)

// foundHost is a hostname a container is reached at, by what said so.
type foundHost struct {
	host string
	port int
	from string
}

// containerHostnames reads the hostnames a container is published at from
// Traefik labels and nginx-proxy style variables (VIRTUAL_HOST,
// VIRTUAL_PORT), with the port they reach when one says.
func containerHostnames(c types.ContainerJSON) []foundHost {
	if c.Config == nil {
		return nil
	}
	found := []foundHost{}
	add := func(host string, port int, from string) {
		host = strings.ToLower(strings.TrimSpace(host))
		if !hostnameRegex.MatchString(host) {
			return
		}
		for _, f := range found {
			if f.host == host {
				return
			}
		}
		found = append(found, foundHost{host: host, port: port, from: from})
	}

	labels := c.Config.Labels
	servicePort := 0
	for k, v := range labels {
		if m := traefikPort.FindStringSubmatch(k); m != nil {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && servicePort == 0 {
				servicePort = n
			}
		}
	}
	if servicePort == 0 {
		servicePort = singleExposedPort(c)
	}
	for _, k := range sortedKeys(labels) {
		m := traefikRule.FindStringSubmatch(k)
		if m == nil {
			continue
		}
		for _, call := range traefikHost.FindAllStringSubmatch(labels[k], -1) {
			for _, q := range quoted.FindAllStringSubmatch(call[1], -1) {
				add(q[1], servicePort, "Traefik label "+k)
			}
		}
	}

	env := envMap(c.Config.Env)
	if hosts := env["VIRTUAL_HOST"]; hosts != "" {
		port, _ := strconv.Atoi(env["VIRTUAL_PORT"])
		if port == 0 {
			port = singleExposedPort(c)
		}
		for _, h := range strings.Split(hosts, ",") {
			add(h, port, "VIRTUAL_HOST")
		}
	}
	return found
}

// singleExposedPort is the container's one TCP port, or 0 with none or
// several.
func singleExposedPort(c types.ContainerJSON) int {
	ports := []int{}
	for p := range c.Config.ExposedPorts {
		if p.Proto() == "tcp" {
			ports = append(ports, p.Int())
		}
	}
	if len(ports) == 1 {
		return ports[0]
	}
	return 0
}

// pickHostnames decides which hostnames the environment routes, and to
// which service and port. Docktrine routes an environment's hostnames to
// one service on one port, so hostnames of other services, or without a
// known port, are only reported. wanted, when not nil, is the hostnames a
// person kept.
func pickHostnames(byService map[string][]foundHost, wanted []string) (refs []HostnameRef, service string, port int, hosts []string) {
	services := sortedKeys(byService)
	// The service with the most hostnames takes them
	sort.SliceStable(services, func(i, j int) bool { return len(byService[services[i]]) > len(byService[services[j]]) })
	for _, s := range services {
		for _, f := range byService[s] {
			ref := HostnameRef{Host: f.host, Service: s, Port: f.port, From: f.from}
			usable := f.port > 0 && (service == "" || (service == s && port == f.port))
			if usable && (wanted == nil || contains(wanted, f.host)) {
				service, port = s, f.port
				ref.Used = true
				hosts = append(hosts, f.host)
			}
			refs = append(refs, ref)
		}
	}
	return refs, service, port, hosts
}
