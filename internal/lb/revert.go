package lb

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// BroughtBack are the addresses that loading the config old would send
// visitors to through a route that now doesn't have: one that's gone, or
// was changed since. Routes are compared whole (where they listen, who they
// let in, their options and backends), apart from their IDs, which change
// with every deploy of an app. Replicated routes have no addresses in a
// config: the docktrine module keeps those.
func BroughtBack(old, now []byte) ([]string, error) {
	was, err := configRoutes(old)
	if err != nil {
		return nil, fmt.Errorf("the older config: %w", err)
	}
	is, err := configRoutes(now)
	if err != nil {
		return nil, fmt.Errorf("the current config: %w", err)
	}
	out := []string{}
	for key, dials := range was {
		if _, same := is[key]; same {
			continue
		}
		for _, a := range dials {
			if !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// configRoutes are a Caddy config's routes, keyed by where they are and
// what they do, with the addresses each dials.
func configRoutes(config []byte) (map[string][]string, error) {
	var root any
	if err := json.Unmarshal(config, &root); err != nil {
		return nil, err
	}
	routes := map[string][]string{}
	var walk func(v any, where string) error
	walk = func(v any, where string) error {
		switch v := v.(type) {
		case map[string]any:
			if listen, ok := v["listen"]; ok {
				where += fmt.Sprint(listen)
			}
			for k, child := range v {
				list, isList := child.([]any)
				if k != "routes" || !isList {
					if err := walk(child, where+"/"+k); err != nil {
						return err
					}
					continue
				}
				for _, route := range list {
					dials := dialed(route, nil)
					stripIDs(route)
					// Map keys come out sorted, so equal routes give equal keys
					key, err := json.Marshal(route)
					if err != nil {
						return err
					}
					routes[where+" "+string(key)] = dials
				}
			}
		case []any:
			for _, child := range v {
				if err := walk(child, where); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return routes, walk(root, "")
}

// dialed adds every upstream address in v to out: "dial" is a string for
// HTTP, and a list for tcp and udp.
func dialed(v any, out []string) []string {
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			if k != "dial" {
				out = dialed(child, out)
				continue
			}
			list, ok := child.([]any)
			if !ok {
				list = []any{child}
			}
			for _, a := range list {
				if s, ok := a.(string); ok {
					out = append(out, strings.TrimPrefix(strings.TrimPrefix(s, "udp/"), "tcp/"))
				}
			}
		}
	case []any:
		for _, child := range v {
			out = dialed(child, out)
		}
	}
	return out
}

// stripIDs takes the route's ID out: the header backends get, and the
// traffic counter, which an older config may not have.
func stripIDs(v any) {
	switch v := v.(type) {
	case map[string]any:
		delete(v, RouteHeader)
		if handle, ok := v["handle"].([]any); ok {
			v["handle"] = slices.DeleteFunc(handle, func(h any) bool {
				m, ok := h.(map[string]any)
				return ok && m["handler"] == TrafficHandler
			})
		}
		for _, child := range v {
			stripIDs(child)
		}
	case []any:
		for _, child := range v {
			stripIDs(child)
		}
	}
}
