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

const (
	// How far back suggestions look, unless told
	suggestWindow = 7 * 24 * time.Hour
	// The newest events read at most, and those left alone listed at most
	suggestEvents = 50_000
	suggestAlone  = 500
)

// WAFSuggestions is what one route's events say of exclusions it may need.
type WAFSuggestions struct {
	RouteID   int64  `json:"route_id"`
	RouteName string `json:"route_name"`
	// An app's route: its exclusions go in docktrine.yaml, not on the route
	App string `json:"app,omitempty"`
	Env string `json:"env,omitempty"`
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
}

// SuggestExclusions godoc
// @Summary The firewall exclusions a route may need
// @Description Judges what the firewall refused on one route, or would have in block mode, by rule and path. likely: the app's own requests, with the exclusion to add; unclear: customers ran into it, but something is missing, so no exclusion is offered; left_alone: nothing says it's the app's (counted, and listed with all). Each has its reasons, for and against. It only suggests: nothing is changed, and a person should decide, since enough visitors behaving like customers are taken for customers. An app's exclusions go in its docktrine.yaml (http.firewall.exclusions), a custom route's are added with POST /routes/{id}/firewall/exclusions. Give route, or app and env. For whoever may see the route's events.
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
		f.Since = time.Now().Add(-suggestWindow).UTC().Truncate(time.Second)
	}
	// Only the route and the time narrow it: a visitor is judged on all it did
	events, err := h.db.ListWAFEvents(database.WAFEventFilter{RouteID: &route.ID, Since: f.Since}, 0, suggestEvents+1)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := WAFSuggestions{RouteID: route.ID, RouteName: route.Name, App: route.App, Env: route.Env, Mode: fw.Mode,
		Since: f.Since, Exclusions: append([]lb.FirewallExclusion{}, fw.Exclusions...), Suggestions: []suggest.Suggestion{}}
	if out.Cut = len(events) > suggestEvents; out.Cut {
		events = events[:suggestEvents]
	}
	out.Events = len(events)
	list := suggest.Judge(events, fw.Exclusions)
	out.Unknown = suggest.Unknown(events)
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
