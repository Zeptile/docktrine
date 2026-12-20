package handlers

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/Zeptile/docktrine/lb/patches"
	"github.com/gofiber/fiber/v2"
)

// The firewall's events, as Docktrine stored them from the gateway. Who
// may see a route sees its events: routes.view everywhere, or apps.view on
// the route's environment for an app's route.

// logsAround is how much of the environment's logs an event links to, on
// each side of it.
const logsAround = time.Minute

// WAFEventView is a stored event, with where it happened and links to it.
type WAFEventView struct {
	database.WAFEvent
	// The route's name, when it still exists
	RouteName string `json:"route_name,omitempty"`
	// The route's app and environment when the event was stored
	App   string        `json:"app,omitempty"`
	Env   string        `json:"env,omitempty"`
	Links WAFEventLinks `json:"links"`
}

// WAFEventLinks are API paths: the route, and its environment's logs
// around the event.
type WAFEventLinks struct {
	Route string `json:"route,omitempty"`
	Logs  string `json:"logs,omitempty"`
}

// WAFEventList is a page of events, newest first.
type WAFEventList struct {
	Events []WAFEventView `json:"events"`
	// Pass as before for the next page; null at the end
	Before *int64 `json:"before"`
}

// WAFEventCountView is the events of one rule, route or client.
type WAFEventCountView struct {
	database.WAFEventCount
	// By route: its name, app and environment, when it still exists
	RouteName string `json:"route_name,omitempty"`
	App       string `json:"app,omitempty"`
	Env       string `json:"env,omitempty"`
}

// WAFEventCounts are the events counted by rule, route or client.
type WAFEventCounts struct {
	By     string              `json:"by"`
	Groups []WAFEventCountView `json:"groups"`
}

// wafScope is what the caller may see, and the names to show.
type wafScope struct {
	routes map[int64]RouteView
	envs   map[int64]*database.Environment
}

func (h *Handler) wafScope(c *fiber.Ctx) (*wafScope, error) {
	routes, err := h.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	views, err := h.visibleRoutes(c, routes)
	if err != nil {
		return nil, err
	}
	envs, err := h.db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	s := &wafScope{routes: map[int64]RouteView{}, envs: map[int64]*database.Environment{}}
	for _, v := range views {
		s.routes[v.ID] = v
	}
	for i := range envs {
		s.envs[envs[i].ID] = &envs[i]
	}
	return s, nil
}

// wafFilter reads the filters common to both endpoints.
func (h *Handler) wafFilter(c *fiber.Ctx, s *wafScope) (database.WAFEventFilter, error) {
	var f database.WAFEventFilter
	if !middleware.GetPrincipal(c).CanGlobally(access.RoutesView) {
		f.Restrict = true
		for id := range s.routes {
			f.Routes = append(f.Routes, id)
		}
	}
	if v := c.Query("route"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return f, fmt.Errorf("route must be a route ID")
		}
		f.RouteID = &id
	}
	if app, env := c.Query("app"), c.Query("env"); app != "" || env != "" {
		if app == "" || env == "" {
			return f, fmt.Errorf("app and env go together")
		}
		e, err := h.db.GetEnvironment(app, env)
		if err != nil {
			return f, err
		}
		id := int64(-1)
		if e != nil {
			id = e.ID
		}
		f.EnvironmentID = &id
	}
	if v := c.Query("rule"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return f, fmt.Errorf("rule must be a rule ID")
		}
		f.RuleID = &n
	}
	f.Client = c.Query("client")
	switch f.Action = c.Query("action"); f.Action {
	case "", lb.ActionBlocked, lb.ActionWouldBlock, lb.ActionLogged:
	default:
		return f, fmt.Errorf("action must be blocked, would_block or logged")
	}
	for _, q := range []struct {
		name string
		to   *time.Time
	}{{"since", &f.Since}, {"until", &f.Until}} {
		if v := c.Query(q.name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return f, fmt.Errorf("%s must be a time like 2026-12-18T10:00:00Z", q.name)
			}
			*q.to = t
		}
	}
	return f, nil
}

// ListWAFEvents godoc
// @Summary The firewall's events
// @Description Newest first, as stored from the gateway (kept for
// @Description lb.Settings.firewall_events). Only the events of routes the
// @Description caller may see. Each links to its route and to its
// @Description environment's logs around it.
// @Tags firewall
// @Produce json
// @Param route query int false "Route ID"
// @Param app query string false "App (with env)"
// @Param env query string false "Environment (with app)"
// @Param rule query int false "Rule ID (0: a body over the limit)"
// @Param client query string false "Client address"
// @Param action query string false "blocked, would_block or logged"
// @Param since query string false "From this time on (RFC 3339)"
// @Param until query string false "Before this time (RFC 3339)"
// @Param before query int false "Older than this event ID: the last page's before"
// @Param limit query int false "At most this many, 1 to 1000 (default 100)"
// @Success 200 {object} WAFEventList
// @Router /firewall/events [get]
func (h *Handler) ListWAFEvents(c *fiber.Ctx) error {
	s, err := h.wafScope(c)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	f, err := h.wafFilter(c, s)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	limit := c.QueryInt("limit", 100)
	if limit < 1 || limit > 1000 {
		return c.Status(400).JSON(fiber.Map{"error": "limit must be 1 to 1000"})
	}
	events, err := h.db.ListWAFEvents(f, int64(c.QueryInt("before", 0)), limit)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := WAFEventList{Events: []WAFEventView{}}
	for _, e := range events {
		out.Events = append(out.Events, s.view(e))
	}
	if len(events) == limit {
		out.Before = &events[len(events)-1].ID
	}
	return c.JSON(out)
}

func (s *wafScope) view(e database.WAFEvent) WAFEventView {
	v := WAFEventView{WAFEvent: e}
	if e.RouteID != nil {
		if r, ok := s.routes[*e.RouteID]; ok {
			v.RouteName = r.Name
			v.Links.Route = fmt.Sprintf("/api/routes/%d", r.ID)
		}
	}
	if e.EnvironmentID != nil {
		if env := s.envs[*e.EnvironmentID]; env != nil {
			v.App, v.Env = env.App, env.Name
			q := url.Values{"since": {e.Time.Add(-logsAround).Format(time.RFC3339)},
				"until": {e.Time.Add(logsAround).Format(time.RFC3339)}, "tail": {"1000"}}
			v.Links.Logs = "/api/apps/" + url.PathEscape(env.App) + "/" + url.PathEscape(env.Name) + "/logs?" + q.Encode()
		}
	}
	return v
}

// CountWAFEvents godoc
// @Summary The firewall's events counted by rule, route or client
// @Description The most first, with the same filters as the list. A
// @Description request that matched several rules is one of requests.
// @Tags firewall
// @Produce json
// @Param by query string true "rule, route or client"
// @Param route query int false "Route ID"
// @Param app query string false "App (with env)"
// @Param env query string false "Environment (with app)"
// @Param rule query int false "Rule ID"
// @Param client query string false "Client address"
// @Param action query string false "blocked, would_block or logged"
// @Param since query string false "From this time on (RFC 3339)"
// @Param until query string false "Before this time (RFC 3339)"
// @Param limit query int false "At most this many groups, 1 to 1000 (default 100)"
// @Success 200 {object} WAFEventCounts
// @Router /firewall/events/counts [get]
func (h *Handler) CountWAFEvents(c *fiber.Ctx) error {
	by := c.Query("by")
	switch by {
	case database.WAFByRule, database.WAFByRoute, database.WAFByClient:
	default:
		return c.Status(400).JSON(fiber.Map{"error": "by must be rule, route or client"})
	}
	s, err := h.wafScope(c)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	f, err := h.wafFilter(c, s)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	limit := c.QueryInt("limit", 100)
	if limit < 1 || limit > 1000 {
		return c.Status(400).JSON(fiber.Map{"error": "limit must be 1 to 1000"})
	}
	groups, err := h.db.CountWAFEvents(f, by, limit)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := WAFEventCounts{By: by, Groups: []WAFEventCountView{}}
	for _, g := range groups {
		v := WAFEventCountView{WAFEventCount: g}
		if by == database.WAFByRoute {
			if id, err := strconv.ParseInt(g.Key, 10, 64); err == nil {
				if r, ok := s.routes[id]; ok {
					v.RouteName, v.App, v.Env = r.Name, r.App, r.Env
				}
			}
		}
		out.Groups = append(out.Groups, v)
	}
	return c.JSON(out)
}

// ListWAFPatches godoc
// @Summary The virtual patches
// @Description The virtual patches the gateway runs: the newest set Docktrine fetched, or the one bundled in its image. Every route with the firewall on runs them, following its mode, but those it turns off (firewall.patches_off). Not secret: anyone signed in may list them.
// @Tags firewall
// @Produce json
// @Success 200 {array} WAFPatchView
// @Router /firewall/patches [get]
func (h *Handler) ListWAFPatches(c *fiber.Ctx) error {
	list := patches.List()
	if s := patches.Current(); s != nil {
		list = s.List()
	}
	var rollouts map[string]database.PatchRollout
	if h.lb != nil {
		var err error
		if rollouts, err = h.lb.PatchRollouts(); err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
	}
	out := make([]WAFPatchView, len(list))
	for i, p := range list {
		out[i].Patch = p
		if r, ok := rollouts[p.ID]; ok {
			// Who held it isn't a public fact
			r.HeldBy = ""
			out[i].Rollout = &r
		}
	}
	return c.JSON(out)
}

// WAFPatchView is an official patch, with its staged rollout when a set
// brought it: in detect until detect_until (or while held), then it
// follows each route's mode.
type WAFPatchView struct {
	patches.Patch
	Rollout *database.PatchRollout `json:"rollout,omitempty"`
}

// HoldWAFPatch godoc
// @Summary Hold an official patch in detect
// @Description A patch a fetched set brought only logs for 3 days, then follows each route's mode by itself. Held, it stays in detect until released. Only while it's in its rollout: after, turn it off on a route with firewall.patches_off.
// @Tags firewall
// @Produce json
// @Param id path string true "Its ID, VP-0006"
// @Success 200 {object} gateway.PatchHold
// @Router /firewall/patches/{id}/hold [put]
func (h *Handler) HoldWAFPatch(c *fiber.Ctx) error { return h.holdWAFPatch(c, true) }

// ReleaseWAFPatch godoc
// @Summary Release a held patch
// @Description Lets a held patch go on: past its 3 days in detect, it follows each route's mode at once (a load balancer config change); before, when they're over.
// @Tags firewall
// @Produce json
// @Param id path string true "Its ID, VP-0006"
// @Success 200 {object} gateway.PatchHold
// @Router /firewall/patches/{id}/hold [delete]
func (h *Handler) ReleaseWAFPatch(c *fiber.Ctx) error { return h.holdWAFPatch(c, false) }

func (h *Handler) holdWAFPatch(c *fiber.Ctx, hold bool) error {
	if h.lb == nil {
		return c.Status(503).JSON(fiber.Map{"error": "no load balancer"})
	}
	id := c.Params("id")
	middleware.AuditTarget(c, "patch:"+id)
	res, err := h.lb.HoldPatch(c.UserContext(), id, hold, middleware.GetPrincipal(c).Name())
	if errors.Is(err, gateway.ErrNoRollout) {
		return c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if res.Promoted {
		middleware.AuditDetail(c, "promoted", true)
	}
	return c.JSON(res)
}

// PatchSetView is the virtual patch set Docktrine gives the gateway, and
// the sets it fetched before.
type PatchSetView struct {
	// "bundled" for the image's own, or the published set's date
	Version string `json:"version"`
	// What it changed from the one before; null for the image's
	Current *database.PatchSet `json:"current"`
	// The version the gateway says it runs, when it has said
	Running string `json:"running,omitempty"`
	// Whether Docktrine looks for newer sets (DOCKTRINE_PATCH_UPDATES)
	Updates bool `json:"updates"`
	// The last look, since Docktrine started
	LastCheck *gateway.PatchCheck `json:"last_check"`
	// The sets fetched, newest first, refused ones too
	History []database.PatchSet `json:"history"`
}

// GetPatchSet godoc
// @Summary The virtual patch set
// @Description Which set of virtual patches the gateway gets (the image's, or a newer one published between releases and checked against the key in Docktrine's binary), what it changed, and the sets fetched before. Anyone signed in may see it.
// @Tags firewall
// @Produce json
// @Success 200 {object} PatchSetView
// @Router /firewall/patch-set [get]
func (h *Handler) GetPatchSet(c *fiber.Ctx) error {
	v, err := h.patchSetView(c)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(v)
}

// CheckPatchSet godoc
// @Summary Look for a newer virtual patch set
// @Description Looks for the newest published set now, and applies it as a load balancer config change when it's newer and its signature is good. A set the gateway refuses is dropped whole. Docktrine also looks every 6 hours.
// @Tags firewall
// @Produce json
// @Success 200 {object} PatchSetView
// @Router /firewall/patch-set/check [post]
func (h *Handler) CheckPatchSet(c *fiber.Ctx) error {
	if h.lb == nil {
		return c.Status(503).JSON(fiber.Map{"error": "no load balancer"})
	}
	h.lb.UpdatePatches(c.UserContext())
	return h.GetPatchSet(c)
}

func (h *Handler) patchSetView(c *fiber.Ctx) (*PatchSetView, error) {
	cur, err := h.db.CurrentPatchSet()
	if err != nil {
		return nil, err
	}
	history, err := h.db.ListPatchSets(20)
	if err != nil {
		return nil, err
	}
	v := &PatchSetView{Version: patches.BundledVersion, Current: cur, History: history}
	if cur != nil {
		v.Version = cur.Version
		cur.SetJSON, cur.Signature = "", ""
	}
	if h.lb != nil {
		v.Running = h.lb.PatchSetRunning(c.UserContext())
		v.Updates = h.lb.PatchUpdatesOn()
		v.LastCheck = h.lb.LastPatchCheck()
	}
	return v, nil
}
