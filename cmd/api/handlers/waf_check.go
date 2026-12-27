package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/exclusions"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/requests"
	"github.com/gofiber/fiber/v2"
)

// What a route's firewall would answer to requests, before a release:
// docktrine waf check. The gateway judges; this picks the settings and works
// out the exclusions.

// WAFCheckBody is a check to run.
type WAFCheckBody struct {
	// The route, or an app's environment
	Route int64  `json:"route,omitempty"`
	App   string `json:"app,omitempty"`
	Env   string `json:"env,omitempty"`
	// http.firewall as docktrine.yaml has it, on top of the load balancer's
	// default: {} is the default alone. Left out, the settings that run now
	Firewall *manifest.FirewallOptions `json:"firewall,omitempty"`
	// 1 to 1000
	Requests []requests.Request `json:"requests"`
}

// WAFCheckResult is what the requests got. Passed is the only answer that
// means all of them would get through.
type WAFCheckResult struct {
	// 0 for an environment that isn't deployed yet
	RouteID   int64  `json:"route_id"`
	RouteName string `json:"route_name"`
	App       string `json:"app,omitempty"`
	Env       string `json:"env,omitempty"`
	// Checked against what runs now, not settings given
	Deployed bool `json:"deployed"`
	// The mode the settings have. The check judges as block in any case
	Mode     string      `json:"mode" enums:"off,detect,block"`
	Firewall lb.Firewall `json:"firewall"`
	// Every request was checked, and none refused
	Passed bool `json:"passed"`
	Total  int  `json:"total"`
	// Requests refused; that matched rules without being refused; and that
	// weren't checked, which says nothing about them
	Refused   int `json:"refused"`
	Logged    int `json:"logged"`
	Unchecked int `json:"unchecked"`
	// Why it stopped before the last request
	Stopped string `json:"stopped,omitempty"`
	// The refused requests and those not checked, in order
	Requests []CheckedRequest `json:"requests"`
	// Rules that matched requests that weren't refused
	LoggedRules []LoggedRule `json:"logged_rules"`
	// What would let the refused ones through
	Exclusions []CheckExclusion `json:"exclusions"`
	// The virtual patches it ran, as GET /firewall/patches has their version
	PatchSet string `json:"patch_set"`
	Millis   int64  `json:"duration_ms"`
}

// CheckedRequest is a request that was refused, or couldn't be checked.
type CheckedRequest struct {
	// Its place in the requests given, from 0
	Index  int    `json:"index"`
	Name   string `json:"name"`
	Method string `json:"method"`
	Path   string `json:"path"`
	// Why it wasn't checked; empty for a refused one
	Error string `json:"error,omitempty"`
	// What a visitor would get: 403, or 413 for a body over the limit
	Status int           `json:"status,omitempty"`
	Rules  []MatchedRule `json:"rules"`
}

// MatchedRule is a rule a request matched.
type MatchedRule struct {
	// 0 for a body over the limit
	Rule     int    `json:"rule"`
	Message  string `json:"message"`
	Variable string `json:"variable,omitempty"`
	Value    string `json:"value,omitempty"`
}

// LoggedRule is a rule that matched without refusing.
type LoggedRule struct {
	Rule     int    `json:"rule"`
	Message  string `json:"message"`
	Requests int    `json:"requests"`
}

// CheckExclusion is an exclusion that lets refused requests through, or why
// there's none.
type CheckExclusion struct {
	Rule    int    `json:"rule"`
	Message string `json:"message"`
	// The path prefix; empty when why says what's in the way
	Path string `json:"path,omitempty"`
	Why  string `json:"why,omitempty"`
	// The refused paths, and the others among the requests it would cover
	Paths []string `json:"paths"`
	Also  []string `json:"also"`
	// It covers all that's under path, asked for or not
	Joined   bool `json:"joined"`
	Requests int  `json:"requests"`
}

// CheckFirewall godoc
// @Summary What a route's firewall would do with requests
// @Description Runs requests through a firewall built for the check on the gateway and thrown away: the rules, virtual patches and version that really run, always judged as block. Nothing is applied, nothing reaches the app, and neither events nor requests are kept. Give route, or app and env (which needn't be deployed yet, with firewall). firewall is http.firewall as docktrine.yaml has it; without it, what runs now. A request is {name, method, target (raw, encodings and all), headers, body or body_base64, protocol (HTTP/1.1, HTTP/2.0 or HTTP/3.0)}; one without a Host gets the route's. Take secrets out first. At most 1000 requests and 8 MB. passed is true only when every request was checked and none refused; those that couldn't be checked are listed with why. Rate limits, bans, allow and deny aren't checked. 503: the check couldn't run (the load balancer is off, away, too old or busy), which isn't a pass. Needs apps.deploy on the environment, or routes.manage for a route that isn't an app's.
// @Tags firewall
// @Accept json
// @Produce json
// @Param body body WAFCheckBody true "The settings and requests"
// @Success 200 {object} WAFCheckResult
// @Router /firewall/check [post]
func (h *Handler) CheckFirewall(c *fiber.Ctx) error {
	p := middleware.GetPrincipal(c)
	if !p.CanAnywhere(access.AppsDeploy) && !p.CanGlobally(access.RoutesManage) {
		return forbidden(c, access.AppsDeploy, access.Resource{})
	}
	bad := func(format string, a ...any) error {
		return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf(format, a...)})
	}
	var b WAFCheckBody
	dec := json.NewDecoder(bytes.NewReader(c.Body()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return bad("invalid body: %v", err)
	}
	if (b.App == "") != (b.Env == "") || (b.Route == 0) == (b.App == "") {
		return bad("give route, or app and env")
	}
	route, answered, err := h.checkedRoute(c, b)
	if answered || err != nil {
		return err
	}
	if n := len(b.Requests); n < 1 || n > requests.MaxRequests {
		return bad("give 1 to %d requests, not %d", requests.MaxRequests, n)
	}
	if route.Kind != lb.KindHTTP || route.Options.Redirect != nil {
		return bad("%s: %v", route.Name, gateway.ErrNoFirewall)
	}
	if b.Firewall != nil {
		if route.Firewall, err = b.Firewall.LB(); err != nil {
			return bad("%v", err)
		}
	}
	settings, err := h.db.GetLBSettings()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "requests", len(b.Requests))
	if h.lb == nil {
		return c.Status(503).JSON(fiber.Map{"error": gateway.ErrOff.Error()})
	}
	addHost(b.Requests, route.Hostnames)
	a, err := h.lb.CheckFirewall(c.UserContext(), route.Route, b.Requests)
	if err != nil {
		var refused *lb.AdminError
		if errors.As(err, &refused) && (refused.Status == http.StatusBadRequest || refused.Status == http.StatusRequestEntityTooLarge) {
			return bad("the load balancer refused the check: %s", refused.Message)
		}
		return c.Status(503).JSON(fiber.Map{"error": err.Error()})
	}
	out := judgeCheck(b.Requests, a)
	out.RouteID, out.RouteName, out.App, out.Env, out.Deployed = route.ID, route.Name, route.App, route.Env, b.Firewall == nil
	out.Firewall = lb.EffectiveFirewall(route.Route, settings.Firewall)
	out.Mode = out.Firewall.Mode
	middleware.AuditDetail(c, "refused", out.Refused)
	middleware.AuditDetail(c, "unchecked", out.Unchecked)
	return c.JSON(out)
}

// checkedRoute is the route a check is for, once the caller may check it.
// answered: the response is written.
func (h *Handler) checkedRoute(c *fiber.Ctx, b WAFCheckBody) (route RouteView, answered bool, err error) {
	p := middleware.GetPrincipal(c)
	fail := func(code int, msg string) (RouteView, bool, error) {
		return RouteView{}, true, c.Status(code).JSON(fiber.Map{"error": msg})
	}
	if b.Route != 0 {
		r, err := h.db.GetLBRoute(b.Route)
		if err != nil {
			return fail(500, err.Error())
		}
		var seen []RouteView
		if r != nil {
			if seen, err = h.visibleRoutes(c, []lb.Route{*r}); err != nil {
				return fail(500, err.Error())
			}
		}
		if len(seen) == 0 {
			return fail(404, "route not found")
		}
		route = seen[0]
		middleware.AuditTarget(c, "route:"+route.Name)
		if route.App == "" {
			if !p.CanGlobally(access.RoutesManage) {
				return RouteView{}, true, forbidden(c, access.RoutesManage, access.Resource{})
			}
			return route, false, nil
		}
		b.App, b.Env = route.App, route.Env
	} else {
		middleware.AuditTarget(c, "env:"+b.App+"/"+b.Env)
	}

	env, err := h.db.GetEnvironment(b.App, b.Env)
	if err != nil {
		return fail(500, err.Error())
	}
	// Whether it exists isn't said to who may not know
	where := access.Resource{App: b.App, Env: b.Env}
	on := where
	if env != nil {
		on = envResource(env)
	}
	if !p.Can(access.AppsDeploy, on) {
		return RouteView{}, true, forbidden(c, access.AppsDeploy, where)
	}
	if b.Route != 0 {
		return route, false, nil
	}
	// Before its first deploy, it's the route it would get
	route = RouteView{App: b.App, Env: b.Env, Route: lb.Route{Name: b.App + "/" + b.Env, Kind: lb.KindHTTP, Source: lb.SourceGenerated}}
	if env != nil {
		list, err := h.db.ListLBEnvironmentRoutes(env.ID)
		if err != nil {
			return fail(500, err.Error())
		}
		if i := slices.IndexFunc(list, func(r lb.Route) bool { return r.Kind == lb.KindHTTP }); i >= 0 {
			route.Route = list[i]
			return route, false, nil
		}
	}
	if b.Firewall == nil {
		return fail(404, fmt.Sprintf("%s/%s has no HTTP route on the load balancer, so no firewall runs now: give the settings to check", b.App, b.Env))
	}
	return route, false, nil
}

// addHost gives requests without a Host the first of the route's hostnames.
func addHost(qs []requests.Request, hosts []string) {
	i := slices.IndexFunc(hosts, func(h string) bool { return !strings.Contains(h, "*") })
	if i < 0 {
		return
	}
	for j := range qs {
		has := false
		for k := range qs[j].Headers {
			has = has || strings.EqualFold(k, "Host")
		}
		if !has {
			if qs[j].Headers == nil {
				qs[j].Headers = map[string]string{}
			}
			qs[j].Headers["Host"] = hosts[i]
		}
	}
}

// The rules an exclusion is for: the Core Rule Set's and its parsers', but
// not those that only add up the others' scores.
func excludable(rule int) (why string) {
	switch {
	case rule == 0:
		return "a body over the limit: body_limit or over_limit changes that, not an exclusion"
	case rule > 999999:
		return "a virtual patch: patches_off turns one off, when the app isn't the software it's for"
	case rule >= 949000 && rule < 950000, rule >= 959000 && rule < 960000, rule >= 980000 && rule < 981000:
		return "it only adds up the other rules' scores, so excluding it turns them all off"
	}
	return ""
}

// judgeCheck turns the gateway's answer into the result.
func judgeCheck(qs []requests.Request, a *lb.WAFCheckAnswer) WAFCheckResult {
	out := WAFCheckResult{Total: len(qs), Stopped: a.Stopped, PatchSet: a.PatchSet, Millis: a.Millis,
		Requests: []CheckedRequest{}, LoggedRules: []LoggedRule{}, Exclusions: []CheckExclusion{}}
	var refused []exclusions.Refused
	var seen []string
	logged := map[int]*LoggedRule{}
	never := map[int]*CheckExclusion{}
	for i, res := range a.Results {
		q := CheckedRequest{Index: i, Name: qs[i].Name, Method: qs[i].Method, Path: pathOf(qs[i].Target), Rules: []MatchedRule{}}
		seen = append(seen, q.Path)
		if !res.Checked {
			out.Unchecked++
			if q.Error = res.Error; q.Error == "" {
				q.Error = a.Stopped
			}
			if q.Error == "" {
				q.Error = "the load balancer didn't check it"
			}
			out.Requests = append(out.Requests, q)
			continue
		}
		// A rule counts once a request, whatever it matched there
		rules := map[int]bool{}
		for _, e := range res.Events {
			if !res.Passed && !e.WouldBlock || rules[e.RuleID] {
				continue
			}
			rules[e.RuleID] = true
			if res.Passed {
				if logged[e.RuleID] == nil {
					logged[e.RuleID] = &LoggedRule{Rule: e.RuleID, Message: e.Message}
				}
				logged[e.RuleID].Requests++
				continue
			}
			q.Rules = append(q.Rules, MatchedRule{Rule: e.RuleID, Message: e.Message, Variable: e.Variable, Value: e.Value})
			if why := excludable(e.RuleID); why != "" {
				if never[e.RuleID] == nil {
					never[e.RuleID] = &CheckExclusion{Rule: e.RuleID, Message: e.Message, Why: why, Paths: []string{}, Also: []string{}}
				}
				x := never[e.RuleID]
				x.Requests++
				if !slices.Contains(x.Paths, e.Path) {
					x.Paths = append(x.Paths, e.Path)
				}
				continue
			}
			refused = append(refused, exclusions.Refused{Rule: e.RuleID, Message: e.Message, Path: e.Path})
		}
		switch {
		case !res.Passed:
			q.Status = res.Status
			out.Refused++
			out.Requests = append(out.Requests, q)
		case len(rules) > 0:
			out.Logged++
		}
	}
	out.Passed = out.Refused == 0 && out.Unchecked == 0
	for _, x := range exclusions.Find(refused, seen) {
		out.Exclusions = append(out.Exclusions, CheckExclusion{Rule: x.Rule, Message: x.Message, Path: x.Path, Why: x.Why,
			Paths: append([]string{}, x.For...), Also: append([]string{}, x.Also...), Joined: x.Joined, Requests: x.Requests})
	}
	for _, rule := range slices.Sorted(maps.Keys(never)) {
		out.Exclusions = append(out.Exclusions, *never[rule])
	}
	for _, rule := range slices.Sorted(maps.Keys(logged)) {
		out.LoggedRules = append(out.LoggedRules, *logged[rule])
	}
	return out
}

// pathOf is a raw target's path as events have it: decoded, no query.
func pathOf(target string) string {
	if u, err := url.ParseRequestURI(target); err == nil {
		return u.Path
	}
	path, _, _ := strings.Cut(target, "?")
	return path
}
