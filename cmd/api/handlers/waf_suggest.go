package handlers

import (
	"fmt"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/suggest"
	"github.com/gofiber/fiber/v2"
)

// What the firewall refused, or would have, that looks like an app's own
// requests: docktrine waf suggest. Who may see a route's events sees this.

// suggestAlone is how many of those left alone are listed at most.
const suggestAlone = 500

// WAFSuggestions is what one route's events say of exclusions it may need.
type WAFSuggestions struct {
	RouteID   int64  `json:"route_id"`
	RouteName string `json:"route_name"`
	// An app's route: its exclusions go in docktrine.yaml, not on the route
	App string `json:"app,omitempty"`
	Env string `json:"env,omitempty"`
	// ui for an app launched from the web UI: it has no docktrine.yaml yet,
	// and needs one for its exclusions
	Origin string `json:"origin,omitempty" enums:"ui"`
	// The mode the route runs in now
	Mode  string    `json:"mode" enums:"off,detect,block"`
	Since time.Time `json:"since"`
	// How many events were looked at, and whether there were more, older ones
	Events int  `json:"events"`
	Cut    bool `json:"cut"`
	// Requests without the evidence, from an older load balancer image
	Unknown int `json:"unknown"`
	// Requests with a body over the limit: body_limit is what changes that
	OverLimit int `json:"over_limit"`
	// The exclusions the route has now
	Exclusions []lb.FirewallExclusion `json:"exclusions"`
	// How many there are of each answer
	Likely    int `json:"likely"`
	Unclear   int `json:"unclear"`
	LeftAlone int `json:"left_alone"`
	// The likely first, then the unclear; with all, those left alone too (at
	// most 500)
	Suggestions []suggest.Suggestion `json:"suggestions"`
	// Put away as not the app's, newest first: neither listed nor counted
	// above, unless they cover a new path since
	PutAway []database.WAFPutAway `json:"put_away"`
}

// SuggestExclusions godoc
// @Summary The firewall exclusions a route may need
// @Description Judges what the firewall refused on one route, or would have in block mode, by rule and path. likely: the app's own requests, with the exclusion to add; unclear: customers ran into it, but something is missing, so no exclusion is offered; left_alone: nothing says it's the app's (counted, and listed with all). Each has its reasons, for and against. Those somebody put away (put_away) are left out until they cover a new path. It only suggests: nothing is changed, and a person should decide, since enough visitors behaving like customers are taken for customers. An app's exclusions go in its docktrine.yaml (http.firewall.exclusions), which one launched from the web UI (origin ui) doesn't have yet, a custom route's are added with POST /routes/{id}/firewall/exclusions. Give route, or app and env. For whoever may see the route's events.
// @Tags firewall
// @Produce json
// @Param route query int false "Route ID"
// @Param app query string false "App (with env)"
// @Param env query string false "Environment (with app)"
// @Param since query string false "Events from this time on (RFC 3339); the last 7 days if left out"
// @Param all query bool false "List those left alone too"
// @Success 200 {object} WAFSuggestions
// @Router /firewall/suggestions [get]
func (h *Handler) SuggestExclusions(c *fiber.Ctx) error {
	s, err := h.wafScope(c)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	f, err := h.wafFilter(c, s)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if (f.RouteID == nil) == (f.EnvironmentID == nil) {
		return c.Status(400).JSON(fiber.Map{"error": "give route, or app and env"})
	}
	var route *RouteView
	for _, r := range s.routes {
		if f.RouteID != nil && r.ID == *f.RouteID ||
			f.EnvironmentID != nil && r.EnvironmentID != nil && *r.EnvironmentID == *f.EnvironmentID && r.Kind == lb.KindHTTP {
			route = &r
			break
		}
	}
	if route == nil {
		return c.Status(404).JSON(fiber.Map{"error": "route not found"})
	}
	if route.Kind != lb.KindHTTP {
		return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("%s is a %s route: only HTTP routes have a firewall", route.Name, route.Kind)})
	}
	settings, err := h.db.GetLBSettings()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	fw := lb.EffectiveFirewall(route.Route, settings.Firewall)
	if f.Since.IsZero() {
		f.Since = time.Now().Add(-suggest.Window).UTC().Truncate(time.Second)
	}
	found, err := suggest.Route(h.db, route.ID, fw.Exclusions, f.Since)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	origin, err := h.appOrigin(route)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	list := found.Shown
	out := WAFSuggestions{RouteID: route.ID, RouteName: route.Name, App: route.App, Env: route.Env, Origin: origin, Mode: fw.Mode,
		Since: f.Since, Events: len(found.Events), Cut: found.Cut, Unknown: suggest.Unknown(found.Events),
		Exclusions: append([]lb.FirewallExclusion{}, fw.Exclusions...), Suggestions: []suggest.Suggestion{}, PutAway: found.PutAway}
	for _, x := range list {
		switch x.Answer {
		case suggest.Likely:
			out.Likely++
		case suggest.Unclear:
			out.Unclear++
		default:
			out.LeftAlone++
		}
		if x.Rule == 0 {
			out.OverLimit += x.Requests
		}
	}
	shown := out.Likely + out.Unclear
	if c.QueryBool("all") {
		shown += min(out.LeftAlone, suggestAlone)
	}
	out.Suggestions = append(out.Suggestions, list[:shown]...)
	return c.JSON(out)
}

// appOrigin is where the app of a route was deployed from, as its running
// deployment has it: manifest.OriginUI, or empty with a docktrine.yaml.
func (h *Handler) appOrigin(route *RouteView) (string, error) {
	if route.App == "" {
		return "", nil
	}
	env, err := h.db.GetEnvironment(route.App, route.Env)
	if err != nil || env == nil || env.CurrentDeploymentID == nil {
		return "", err
	}
	d, err := h.db.GetDeployment(*env.CurrentDeploymentID)
	if err != nil || d == nil || d.Spec == nil {
		return "", err
	}
	return d.Spec.Origin, nil
}
