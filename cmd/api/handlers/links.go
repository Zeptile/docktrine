package handlers

import (
	"context"
	"fmt"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/gofiber/fiber/v2"
)

// Live grants (design: docs/roadmap/private-network.md#both-sides-agree):
// someone who may deploy a provider approves or revokes a consumer's link
// to it without a deploy. Consumers already have the provider's name in
// their host entries, so only the agents' firewalls change: pushed at
// once, no container restarted, and a revocation cuts open connections.

// LinksView is what GET /api/links shows.
type LinksView struct {
	// Every declared link one side of which the caller can see
	Links []links.Link `json:"links"`
	// The live grants and revocations of the providers the caller can see,
	// also those no declared link uses yet
	Decisions []links.Decision `json:"decisions"`
	// Apps' links to the managed databases the caller can see
	Databases []database.ManagedLink `json:"databases"`
}

// LinkChange is the answer to a grant, a revocation or lifting one.
type LinkChange struct {
	// The grant or revocation now in place; nil once lifted
	Decision *links.Decision `json:"decision"`
	// The provider's declared links from consumers it covers, as they are now
	Links []links.Link `json:"links"`
	// The nodes whose rules were pushed; the gateway's are always
	Pushed []string `json:"pushed"`
	// What didn't go as asked, such as a broader revocation that still wins
	// or a node that gets its rules later
	Warnings []string `json:"warnings"`
}

// linkSync is how long a change waits for the agents before answering; a
// node that takes longer gets its rules from the network's loop.
const linkSync = 20 * time.Second

// ListLinks godoc
// @Summary Links between apps and private services, and live grants
// @Description A link is a consumer's uses: entry: allowed, pending (with a
// @Description reason) or revoked, port by port. Only links one side of which
// @Description the caller can view; app and env keep those of one environment,
// @Description as consumer or provider. databases are apps' links to the
// @Description managed databases the caller can view, in any state.
// @Tags links
// @Produce json
// @Param app query string false "Only this app's"
// @Param env query string false "Only this environment's (with app)"
// @Success 200 {object} LinksView
// @Router /links [get]
func (h *Handler) ListLinks(c *fiber.Ctx) error {
	all, err := h.db.ListLinks()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	decisions, err := h.db.ListLinkDecisions()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	envs, err := h.db.ListEnvironments()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	managed, err := h.db.ListManagedDatabases()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	databaseLinks, err := h.db.ListAllManagedLinks()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	p := middleware.GetPrincipal(c)
	visible := map[links.Ref]bool{}
	for i := range envs {
		if p.Can(access.AppsView, envResource(&envs[i])) {
			visible[links.Ref{App: envs[i].App, Environment: envs[i].Name}] = true
		}
	}
	app, env := c.Query("app"), c.Query("env")
	mine := func(r links.Ref) bool { return (app == "" || r.App == app) && (env == "" || r.Environment == env) }

	out := LinksView{Links: []links.Link{}, Decisions: []links.Decision{}, Databases: []database.ManagedLink{}}
	for _, l := range all {
		if (visible[l.Consumer] || visible[l.Provider]) && (mine(l.Consumer) || mine(l.Provider)) {
			out.Links = append(out.Links, l)
		}
	}
	for _, d := range decisions {
		// A consumer's: its app's, which may cover several environments
		if visible[d.Provider] && (mine(d.Provider) || app == "" || d.Consumer.App == app) {
			out.Decisions = append(out.Decisions, d)
		}
	}
	seen := map[int64]bool{}
	for i := range managed {
		seen[managed[i].ID] = p.Can(access.DatabasesView, databaseResource(&managed[i]))
	}
	for _, l := range databaseLinks {
		if seen[l.DatabaseID] && mine(links.Ref{App: l.App, Environment: l.Environment}) {
			out.Databases = append(out.Databases, l)
		}
	}
	return c.JSON(out)
}

// ApproveLink godoc
// @Summary Allow a consumer to connect to this environment's private services
// @Description A live grant, without a deploy: every port of the provider, to
// @Description consumer (app/environment, app/preview for every preview,
// @Description app/* for all its environments), which needn't use it yet.
// @Description Replaces a grant or revocation of the same consumer; a broader
// @Description revocation still wins. Applies within seconds.
// @Tags links
// @Accept json
// @Produce json
// @Param app path string true "Provider's app"
// @Param env path string true "Provider's environment"
// @Param body body object true "{\"consumer\": \"shop/prod\"}"
// @Success 200 {object} LinkChange
// @Router /apps/{app}/{env}/links/approve [post]
func (h *Handler) ApproveLink(c *fiber.Ctx) error { return h.decideLink(c, false) }

// RevokeLink godoc
// @Summary Refuse a consumer this environment's private services
// @Description A live revocation: wins over the provider's allow: and over any
// @Description grant until it's lifted, and cuts the consumer's open
// @Description connections. consumer may be app/preview or app/*.
// @Tags links
// @Accept json
// @Produce json
// @Param app path string true "Provider's app"
// @Param env path string true "Provider's environment"
// @Param body body object true "{\"consumer\": \"shop/prod\"}"
// @Success 200 {object} LinkChange
// @Router /apps/{app}/{env}/links/revoke [post]
func (h *Handler) RevokeLink(c *fiber.Ctx) error { return h.decideLink(c, true) }

func (h *Handler) decideLink(c *fiber.Ctx, revoked bool) error {
	provider := c.Locals("environment").(*database.Environment)
	var body struct {
		Consumer string `json:"consumer"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid body: " + err.Error()})
	}
	consumer, err := linkConsumer(body.Consumer)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	d := links.Decision{Consumer: consumer, Provider: links.Ref{App: provider.App, Environment: provider.Name},
		Revoked: revoked, By: createdBy(c)}
	before := h.linkDecision(consumer, d.Provider)
	if err := h.db.SetLink(&d); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	auditLink(c, consumer, before, &d)
	return h.linkChanged(c, &d, consumer, d.Provider)
}

// LiftLink godoc
// @Summary Lift a revocation, or take back a grant
// @Description Forgets the live grant or revocation of exactly this consumer
// @Description (as it was given: app/env, app/preview or app/*), leaving the
// @Description link to what both docktrine.yaml files say. 404 if there's none.
// @Tags links
// @Produce json
// @Param app path string true "Provider's app"
// @Param env path string true "Provider's environment"
// @Param consumer query string true "The consumer, e.g. shop/prod"
// @Success 200 {object} LinkChange
// @Router /apps/{app}/{env}/links [delete]
func (h *Handler) LiftLink(c *fiber.Ctx) error {
	provider := c.Locals("environment").(*database.Environment)
	consumer, err := linkConsumer(c.Query("consumer"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	ref := links.Ref{App: provider.App, Environment: provider.Name}
	before := h.linkDecision(consumer, ref)
	found, err := h.db.ClearLink(consumer, ref)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if !found {
		return c.Status(404).JSON(fiber.Map{"error": fmt.Sprintf("%s has no grant or revocation on %s", consumer, ref)})
	}
	auditLink(c, consumer, before, nil)
	return h.linkChanged(c, nil, consumer, ref)
}

func linkConsumer(s string) (links.Ref, error) {
	if s == "" {
		return links.Ref{}, fmt.Errorf("consumer is required, as app/environment")
	}
	app, env, err := manifest.ParseAppRef(s)
	return links.Ref{App: app, Environment: env}, err
}

// linkDecision is the grant or revocation consumer has on provider, if any.
func (h *Handler) linkDecision(consumer, provider links.Ref) *links.Decision {
	list, err := h.db.ListLinkDecisions()
	if err != nil {
		return nil
	}
	for i, d := range list {
		if d.Consumer == consumer && d.Provider == provider {
			return &list[i]
		}
	}
	return nil
}

func auditLink(c *fiber.Ctx, consumer links.Ref, before, after *links.Decision) {
	state := func(d *links.Decision) string {
		switch {
		case d == nil:
			return "none"
		case d.Revoked:
			return "revoked"
		}
		return "granted"
	}
	middleware.AuditDetail(c, "consumer", consumer.String())
	middleware.AuditDetail(c, "before", state(before))
	middleware.AuditDetail(c, "after", state(after))
}

// linkChanged pushes the rules and says where the provider's links from
// consumer now stand.
func (h *Handler) linkChanged(c *fiber.Ctx, d *links.Decision, consumer, provider links.Ref) error {
	out := LinkChange{Decision: d, Links: []links.Link{}, Pushed: []string{}, Warnings: []string{}}
	if h.network != nil {
		ctx, cancel := context.WithTimeout(c.UserContext(), linkSync)
		pushed, err := h.network.SyncServices(ctx)
		cancel()
		out.Pushed = append(out.Pushed, pushed...)
		if err != nil {
			out.Warnings = append(out.Warnings, "the rules weren't pushed everywhere ("+err.Error()+"); they're pushed again shortly")
		}
	}
	all, err := h.db.ListLinks()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	envs, err := h.db.ListLinkEnvironments()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	byRef := map[links.Ref]links.Environment{}
	for _, e := range envs {
		byRef[e.Ref] = e
	}
	for _, l := range all {
		if l.Provider != provider || !consumer.Covers(byRef[l.Consumer]) {
			continue
		}
		out.Links = append(out.Links, l)
		switch {
		case d != nil && !d.Revoked && l.State == links.StateRevoked:
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s stays revoked: %s is revoked on %s; lift that first",
				l.Consumer, l.Decision.Consumer, provider))
		case d != nil && !d.Revoked && l.State == links.StatePending:
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s is still pending: %s has no private services", l.Consumer, provider))
		}
	}
	if len(out.Links) == 0 && d != nil {
		out.Warnings = append(out.Warnings, fmt.Sprintf("no environment of %s uses %s yet: this applies once one does", consumer, provider))
	}
	return c.JSON(out)
}
