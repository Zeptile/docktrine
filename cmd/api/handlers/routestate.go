package handlers

import (
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/gofiber/fiber/v2"
)

// RoutesState is every enabled route the caller may see, as it is now.
type RoutesState struct {
	// When the gateway was last asked, and why it didn't answer
	At     time.Time           `json:"at"`
	Error  string              `json:"error,omitempty"`
	Routes []deploy.RouteState `json:"routes"`
}

// RoutesState godoc
// @Summary Health and traffic of every enabled route
// @Description Each route's backends (state, requests in flight, node,
// @Description replica, whether it's a backup and takes traffic now) and its traffic over
// @Description the last 5 minutes. Light enough to poll every few seconds.
// @Description What isn't measured is null, never 0.
// @Tags routes
// @Produce json
// @Success 200 {object} RoutesState
// @Router /routes/state [get]
func (h *Handler) RoutesState(c *fiber.Ctx) error {
	live := lb.LiveState{Err: gateway.ErrOff, At: time.Now()}
	if h.lb != nil {
		live = h.lb.Live(c.UserContext())
	}
	states, err := h.deployer.RouteStates(live)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	routes, err := h.db.ListLBRoutes()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	views, err := h.visibleRoutes(c, routes)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	visible := map[int64]bool{}
	for _, v := range views {
		visible[v.ID] = true
	}
	out := RoutesState{At: live.At.UTC(), Routes: []deploy.RouteState{}}
	if live.Err != nil {
		out.Error = live.Err.Error()
	}
	for _, s := range states {
		if visible[s.ID] {
			out.Routes = append(out.Routes, s)
		}
	}
	return c.JSON(out)
}

// TrafficPoint is a route's traffic for one step of its history.
type TrafficPoint struct {
	// The step's start
	At          time.Time `json:"at"`
	Requests    *uint64   `json:"requests"`
	Err4xx      *uint64   `json:"errors_4xx"`
	Err5xx      *uint64   `json:"errors_5xx"`
	P50         *float64  `json:"p50_ms"`
	P95         *float64  `json:"p95_ms"`
	Connections *uint64   `json:"connections"`
}

// TrafficHistory is a route's traffic over time. Steps the gateway wasn't
// measured in are left out; a quiet one is there with zeros.
type TrafficHistory struct {
	RouteID     int64          `json:"route_id"`
	Since       time.Time      `json:"since"`
	StepSeconds int            `json:"step_seconds"`
	Points      []TrafficPoint `json:"points"`
	// The points together; its at is since
	Total TrafficPoint `json:"total"`
}

func trafficPoint(kind string, at time.Time, t lb.Traffic) TrafficPoint {
	if kind != lb.KindHTTP {
		return TrafficPoint{At: at, Connections: &t.Connections}
	}
	return TrafficPoint{At: at, Requests: &t.Requests, Err4xx: &t.Err4xx, Err5xx: &t.Err5xx,
		P50: t.Latency.Quantile(0.5), P95: t.Latency.Quantile(0.95)}
}

// trafficStep keeps a history under 300 points.
func trafficStep(hours int) time.Duration {
	switch {
	case hours <= 24:
		return database.TrafficStep
	case hours <= 7*24:
		return time.Hour
	}
	return 4 * time.Hour
}

// RouteTrafficHistory godoc
// @Summary A route's traffic over time
// @Description Requests, errors and latency per step (5 minutes up to a
// @Description day, an hour up to a week, else 4 hours), kept for 30 days;
// @Description connections for tcp and udp routes.
// @Tags routes
// @Produce json
// @Param id path int true "Route ID"
// @Param hours query int false "How far back, 1 to 720 (default 24)"
// @Success 200 {object} TrafficHistory
// @Router /routes/{id}/traffic [get]
func (h *Handler) RouteTrafficHistory(c *fiber.Ctx) error {
	hours := c.QueryInt("hours", 24)
	if hours < 1 || hours > int(sampleKeep/time.Hour) {
		return c.Status(400).JSON(fiber.Map{"error": "hours must be between 1 and 720"})
	}
	id, _ := strconv.ParseInt(c.Params("id"), 10, 64)
	r, err := h.db.GetLBRoute(id)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	var views []RouteView
	if r != nil {
		if views, err = h.visibleRoutes(c, []lb.Route{*r}); err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
	}
	if len(views) == 0 {
		return c.Status(404).JSON(fiber.Map{"error": "route not found"})
	}
	step := trafficStep(hours)
	since := time.Now().UTC().Add(-time.Duration(hours) * time.Hour)
	if r.CreatedAt.After(since) {
		// It wasn't quiet before it existed
		since = r.CreatedAt.UTC()
	}
	since = since.Truncate(step)
	points, err := h.db.RouteTraffic(id, since, step)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := TrafficHistory{RouteID: id, Since: since, StepSeconds: int(step.Seconds()), Points: []TrafficPoint{}}
	var total lb.Traffic
	for _, p := range points {
		out.Points = append(out.Points, trafficPoint(r.Kind, p.At, p.Traffic))
		total.Add(p.Traffic)
	}
	out.Total = trafficPoint(r.Kind, since, total)
	return c.JSON(out)
}

// RouteSparkline is one route's traffic per step, oldest first: requests
// (connections for tcp and udp) and 5xx errors. null is a step the gateway
// wasn't measured in.
type RouteSparkline struct {
	ID     int64     `json:"id"`
	Counts []*uint64 `json:"counts"`
	// http only
	Errors5xx []*uint64 `json:"errors_5xx,omitempty"`
}

// RouteSparklines is every visible route's recent traffic, for lists.
type RouteSparklines struct {
	Since       time.Time        `json:"since"`
	StepSeconds int              `json:"step_seconds"`
	Routes      []RouteSparkline `json:"routes"`
}

// RoutesTraffic godoc
// @Summary Every route's traffic over the last day, for sparklines
// @Description Requests (connections for tcp and udp) and 5xx errors per
// @Description hour over the last 24 hours, for every route the caller may
// @Description see that had traffic. A route left out had none.
// @Tags routes
// @Produce json
// @Success 200 {object} RouteSparklines
// @Router /routes/traffic [get]
func (h *Handler) RoutesTraffic(c *fiber.Ctx) error {
	routes, err := h.db.ListLBRoutes()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	views, err := h.visibleRoutes(c, routes)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	step := time.Hour
	since := time.Now().UTC().Add(-23 * step).Truncate(step)
	counts, errs, err := h.db.TrafficCounts(since, step)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := RouteSparklines{Since: since, StepSeconds: int(step.Seconds()), Routes: []RouteSparkline{}}
	for _, v := range views {
		if counts[v.ID] == nil {
			continue
		}
		s := RouteSparkline{ID: v.ID, Counts: counts[v.ID]}
		if v.Kind == lb.KindHTTP {
			s.Errors5xx = errs[v.ID]
		}
		out.Routes = append(out.Routes, s)
	}
	return c.JSON(out)
}
