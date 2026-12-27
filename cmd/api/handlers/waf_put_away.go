package handlers

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/suggest"
	"github.com/gofiber/fiber/v2"
)

// Putting a firewall suggestion away: it isn't the app's request. That hides
// it, and its alert, from everyone, so it takes what adding the exclusion
// would: apps.deploy on an app's environment, routes.manage elsewhere.

// PutAwayBody is the suggestion to put away, by its rule and path.
type PutAwayBody struct {
	Rule   int    `json:"rule"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
	// As the suggestions were asked for; the last 7 days if left out
	Since *time.Time `json:"since,omitempty"`
}

// putAwayRoute is the route in the path, or nil and an answer already sent.
func (h *Handler) putAwayRoute(c *fiber.Ctx) (*RouteView, error) {
	id, _ := strconv.ParseInt(c.Params("id"), 10, 64)
	s, err := h.wafScope(c)
	if err != nil {
		return nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	r, ok := s.routes[id]
	if !ok {
		return nil, c.Status(404).JSON(fiber.Map{"error": "route not found"})
	}
	middleware.AuditTarget(c, "route:"+r.Name)
	p := middleware.GetPrincipal(c)
	need, on := access.RoutesManage, access.Resource{}
	may := p.CanGlobally(access.RoutesManage)
	if r.EnvironmentID != nil && s.envs[*r.EnvironmentID] != nil {
		need, on = access.AppsDeploy, envResource(s.envs[*r.EnvironmentID])
		may = may || p.Can(need, on)
	}
	if !may {
		return nil, forbidden(c, need, on)
	}
	if r.Kind != lb.KindHTTP {
		return nil, c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("%s is a %s route: only HTTP routes have a firewall", r.Name, r.Kind)})
	}
	return &r, nil
}

// PutAwaySuggestion godoc
// @Summary Put a firewall suggestion away: not the app's
// @Description Hides one of the route's suggestions (GET /firewall/suggestions), likely or unclear, and its waf-suggestion alert, for everyone, with the reason. It comes back when it's undone, or by itself once it covers a path it didn't. The firewall doesn't change. Putting it away again replaces the reason. For whoever may deploy the app, or has routes.manage.
// @Tags firewall
// @Accept json
// @Produce json
// @Param id path int true "Route ID"
// @Param suggestion body PutAwayBody true "The suggestion's rule and path, and why it isn't the app's"
// @Success 200 {object} database.WAFPutAway
// @Router /routes/{id}/firewall/put-away [post]
func (h *Handler) PutAwaySuggestion(c *fiber.Ctx) error {
	route, err := h.putAwayRoute(c)
	if route == nil {
		return err
	}
	var body PutAwayBody
	dec := json.NewDecoder(strings.NewReader(string(c.Body())))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid body: " + err.Error()})
	}
	reason := strings.TrimSpace(body.Reason)
	if reason == "" || len(reason) > 500 {
		return c.Status(400).JSON(fiber.Map{"error": "reason: say why it isn't the app's, in at most 500 characters"})
	}
	settings, err := h.db.GetLBSettings()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	since := time.Now().Add(-suggest.Window)
	if body.Since != nil {
		since = *body.Since
	}
	found, err := suggest.Route(h.db, route.ID, lb.EffectiveFirewall(route.Route, settings.Firewall).Exclusions, since)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	i := slices.IndexFunc(found.All, func(s suggest.Suggestion) bool {
		return s.Answer != suggest.LeftAlone && s.Rule == body.Rule && s.Path == body.Path
	})
	if i < 0 {
		return c.Status(404).JSON(fiber.Map{"error": "no suggestion has that rule and path: give them as the suggestions do. Those left alone needn't be put away"})
	}
	// Only now: before, the path could be anything
	middleware.AuditDetail(c, "rule", body.Rule)
	middleware.AuditDetail(c, "path", body.Path)
	middleware.AuditDetail(c, "reason", reason)
	p := database.WAFPutAway{RouteID: route.ID, Rule: body.Rule, Path: body.Path, Places: found.All[i].Places,
		Reason: reason, PutAwayBy: createdBy(c), PutAwayAt: time.Now()}
	if err := h.db.PutAwayWAF(&p); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(p)
}

// UndoPutAwaySuggestion godoc
// @Summary Show a firewall suggestion again
// @Description Undoes putting it away, given the same rule and path (put_away in GET /firewall/suggestions). For whoever may put one away.
// @Tags firewall
// @Param id path int true "Route ID"
// @Param rule query int true "Its rule"
// @Param path query string true "Its path"
// @Success 204
// @Router /routes/{id}/firewall/put-away [delete]
func (h *Handler) UndoPutAwaySuggestion(c *fiber.Ctx) error {
	route, err := h.putAwayRoute(c)
	if route == nil {
		return err
	}
	rule, err := strconv.Atoi(c.Query("rule"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "rule must be a rule ID"})
	}
	// Fiber reuses the memory of a query's values
	path := strings.Clone(c.Query("path"))
	ok, err := h.db.UndoWAFPutAway(route.ID, rule, path)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if !ok {
		return c.Status(404).JSON(fiber.Map{"error": "nothing with that rule and path was put away on " + route.Name})
	}
	middleware.AuditDetail(c, "rule", rule)
	middleware.AuditDetail(c, "path", path)
	return c.SendStatus(204)
}
