package handlers

import (
	"strconv"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/gofiber/fiber/v2"
)

// The load balancing of an app's HTTP route, changed without a deploy (see
// internal/deploy/balancing.go). Custom routes change with PUT /routes/{id}.

// balancingRoute is the route in the path and its environment, or an
// answer already sent.
func (h *Handler) balancingRoute(c *fiber.Ctx, perm access.Permission) (*lb.Route, *database.Environment, error) {
	id, _ := strconv.ParseInt(c.Params("id"), 10, 64)
	r, err := h.db.GetLBRoute(id)
	if err != nil {
		return nil, nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	var env *database.Environment
	if r != nil && r.EnvironmentID != nil {
		env, _ = h.deployer.EnvironmentByID(*r.EnvironmentID)
	}
	p := middleware.GetPrincipal(c)
	if r == nil || env == nil && !p.CanGlobally(access.RoutesManage) || env != nil && !p.Can(access.AppsView, envResource(env)) {
		return nil, nil, c.Status(404).JSON(fiber.Map{"error": "route not found"})
	}
	middleware.AuditTarget(c, "route:"+r.Name)
	if r.Source != lb.SourceGenerated || r.Kind != lb.KindHTTP || env == nil {
		return nil, nil, c.Status(400).JSON(fiber.Map{"error": "only an app's HTTP route has these settings; a custom route's balancing is in its options (PUT /routes/{id})"})
	}
	if !p.Can(perm, envResource(env)) {
		return nil, nil, forbidden(c, perm, envResource(env))
	}
	return r, env, nil
}

// GetRouteBalancing godoc
// @Summary An app route's load balancing
// @Description What applies now, what the deployed docktrine.yaml says, what
// @Description differs and the yaml that keeps it.
// @Tags routes
// @Produce json
// @Param id path int true "Route ID"
// @Success 200 {object} deploy.BalancingPlan
// @Router /routes/{id}/balancing [get]
func (h *Handler) GetRouteBalancing(c *fiber.Ctx) error {
	_, env, err := h.balancingRoute(c, access.AppsView)
	if env == nil {
		return err
	}
	p, err := h.deployer.Balancing(env)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(p)
}

// SetRouteBalancing godoc
// @Summary Change an app route's load balancing without a deploy
// @Description balance, sticky, max_requests, retries {methods, duration},
// @Description health {interval, timeout, fall, rise, status} and drain.
// @Description Keys left out stay; null puts back what docktrine.yaml says.
// @Description Checked as a deploy would. Kept through rollbacks, scaling and
// @Description replaced replicas; the next deploy goes back to the file.
// @Tags routes
// @Accept json
// @Produce json
// @Param id path int true "Route ID"
// @Param dry_run query bool false "Only say what would change"
// @Success 200 {object} deploy.BalancingPlan
// @Router /routes/{id}/balancing [patch]
func (h *Handler) SetRouteBalancing(c *fiber.Ctx) error {
	_, env, err := h.balancingRoute(c, access.AppsDeploy)
	if env == nil {
		return err
	}
	dry := c.QueryBool("dry_run")
	p, err := h.deployer.SetBalancing(c.UserContext(), env, c.Body(), createdBy(c), dry)
	if err != nil {
		return routeError(c, err)
	}
	if dry {
		middleware.AuditDetail(c, "dry_run", true)
	}
	middleware.AuditDetail(c, "change", p.Action)
	middleware.AuditDetail(c, "keys", deploy.BalancingKeys(p))
	if p.Before != nil {
		middleware.AuditDetail(c, "before", redactRoute(p.Before))
		middleware.AuditDetail(c, "after", redactRoute(p.Route))
	}
	return c.JSON(redactBalancing(p))
}

func redactBalancing(p *deploy.BalancingPlan) *deploy.BalancingPlan {
	c := *p
	c.Before, c.Route = redactRoute(p.Before), redactRoute(p.Route)
	return &c
}
