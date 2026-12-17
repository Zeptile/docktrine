package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/gofiber/fiber/v2"
)

// The load balancer's routes, settings and config history. Generated
// routes come from deploys; everything else needs routes.manage
// everywhere (see "Who can route where" in docs/roadmap/load-balancer.md).

// SetLoadBalancer gives the handlers the gateway's load balancer.
func (h *Handler) SetLoadBalancer(m *gateway.Manager) { h.lb = m }

// RouteView is a route as the API shows it: basic auth hashes left out,
// with the environment a generated route belongs to.
type RouteView struct {
	lb.Route
	App string `json:"app,omitempty"`
	Env string `json:"env,omitempty"`
}

func redactRoute(r *lb.Route) *lb.Route {
	if r == nil {
		return nil
	}
	c := *r
	c.Options.BasicAuth = append([]lb.BasicAuthUser(nil), r.Options.BasicAuth...)
	for i := range c.Options.BasicAuth {
		c.Options.BasicAuth[i].PasswordHash = ""
		c.Options.BasicAuth[i].Password = ""
	}
	return &c
}

// visibleRoutes are the routes the caller may see: all of them with
// routes.manage, else the generated routes of environments they can view.
func (h *Handler) visibleRoutes(c *fiber.Ctx, routes []lb.Route) ([]RouteView, error) {
	envs, err := h.db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	byID := map[int64]*database.Environment{}
	for i := range envs {
		byID[envs[i].ID] = &envs[i]
	}
	p := middleware.GetPrincipal(c)
	all := p.CanGlobally(access.RoutesManage)
	out := []RouteView{}
	for i := range routes {
		v := RouteView{Route: *redactRoute(&routes[i])}
		var env *database.Environment
		if routes[i].EnvironmentID != nil {
			env = byID[*routes[i].EnvironmentID]
		}
		if env != nil {
			v.App, v.Env = env.App, env.Name
		}
		if all || env != nil && p.Can(access.AppsView, envResource(env)) {
			out = append(out, v)
		}
	}
	return out, nil
}

func routeError(c *fiber.Ctx, err error) error {
	var conflict *lb.ConflictError
	switch {
	case errors.As(err, &conflict):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, gateway.ErrOff):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(400).JSON(fiber.Map{"error": err.Error()})
}

// ListRoutes godoc
// @Summary List load balancer routes
// @Tags routes
// @Produce json
// @Success 200 {array} RouteView
// @Router /routes [get]
func (h *Handler) ListRoutes(c *fiber.Ctx) error {
	routes, err := h.db.ListLBRoutes()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	views, err := h.visibleRoutes(c, routes)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(views)
}

// GetRoute godoc
// @Summary Get a load balancer route
// @Tags routes
// @Produce json
// @Param id path int true "Route ID"
// @Success 200 {object} RouteView
// @Router /routes/{id} [get]
func (h *Handler) GetRoute(c *fiber.Ctx) error {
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
	return c.JSON(views[0])
}

// SaveRoute godoc
// @Summary Create or change a custom route
// @Description POST creates, PUT /routes/{id} replaces. Basic auth users
// @Description take a password (hashed on save); one sent without keeps its
// @Description old one. With dry_run, nothing changes: the reply is the plan.
// @Description Without enabled, a new route is on and a replaced one keeps
// @Description its state. A backend with backup true is only used when
// @Description every one without it is down (custom http and tcp routes).
// @Tags routes
// @Accept json
// @Produce json
// @Param dry_run query bool false "Only say what would change"
// @Success 200 {object} deploy.RoutePlan
// @Router /routes [post]
func (h *Handler) SaveRoute(c *fiber.Ctx) error {
	var r lb.Route
	if err := c.BodyParser(&r); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid route: " + err.Error()})
	}
	// Without "enabled", a new route is on (as in the CLI and the UI) and a
	// replaced one keeps its state, rather than going off unnoticed
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(c.Body(), &fields)
	_, hasEnabled := fields["enabled"]
	r.ID = 0
	if c.Method() == fiber.MethodPut {
		r.ID, _ = strconv.ParseInt(c.Params("id"), 10, 64)
		if !hasEnabled {
			if before, err := h.db.GetLBRoute(r.ID); err == nil && before != nil {
				r.Enabled = before.Enabled
			}
		}
	} else {
		switch {
		case r.Name != "":
		case (r.Kind == lb.KindTCP || r.Kind == lb.KindUDP) && r.ListenPort > 0:
			r.Name = lb.ServerName(r.Kind, r.ListenPort)
		case len(r.Hostnames) > 0:
			r.Name = r.Hostnames[0]
		}
		if !hasEnabled {
			r.Enabled = true
		}
	}
	// Machines on the WireGuard network aren't public: routing to them
	// takes network.route on top of routes.manage
	if backend, err := h.deployer.RouteOnNetwork(c.UserContext(), r); err != nil {
		return routeError(c, err)
	} else if backend != "" && !middleware.GetPrincipal(c).CanGlobally(access.NetworkRoute) {
		return c.Status(403).JSON(fiber.Map{"error": fmt.Sprintf("backend %s is on the WireGuard network: routing to it needs the network.route permission", backend)})
	}
	plan, err := h.deployer.SaveRoute(c.UserContext(), &r, c.QueryBool("dry_run"))
	if err != nil {
		return routeError(c, err)
	}
	h.auditRoute(c, plan)
	return c.JSON(redactPlan(plan))
}

// DeleteRoute godoc
// @Summary Delete a custom or imported route
// @Tags routes
// @Produce json
// @Param id path int true "Route ID"
// @Param dry_run query bool false "Only say what would change"
// @Param confirm query string false "When given, must be the route's name"
// @Success 200 {object} deploy.RoutePlan
// @Router /routes/{id} [delete]
func (h *Handler) DeleteRoute(c *fiber.Ctx) error {
	id, _ := strconv.ParseInt(c.Params("id"), 10, 64)
	// MCP's delete_route makes the caller name the route
	if confirm := c.Query("confirm"); confirm != "" {
		r, err := h.db.GetLBRoute(id)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		if r == nil || r.Name != confirm {
			return c.Status(400).JSON(fiber.Map{"error": "confirm doesn't match the route's name"})
		}
	}
	plan, err := h.deployer.DeleteRoute(c.UserContext(), id, c.QueryBool("dry_run"))
	if err != nil {
		return routeError(c, err)
	}
	h.auditRoute(c, plan)
	return c.JSON(redactPlan(plan))
}

func redactPlan(p *deploy.RoutePlan) *deploy.RoutePlan {
	c := *p
	c.Route, c.Before = redactRoute(p.Route), redactRoute(p.Before)
	return &c
}

// auditRoute puts the route before and after in the audit log.
func (h *Handler) auditRoute(c *fiber.Ctx, p *deploy.RoutePlan) {
	r := p.Route
	if r == nil {
		r = p.Before
	}
	if r != nil {
		middleware.AuditTarget(c, "route:"+r.Name)
	}
	if p.DryRun {
		middleware.AuditDetail(c, "dry_run", true)
	}
	middleware.AuditDetail(c, "change", p.Action)
	if p.Before != nil {
		middleware.AuditDetail(c, "before", redactRoute(p.Before))
	}
	if p.Route != nil {
		middleware.AuditDetail(c, "after", redactRoute(p.Route))
	}
}

// TestRoute godoc
// @Summary Which route a URL would hit, and why
// @Description An http(s) URL, or tcp://host:port and udp://:port for tcp
// @Description and udp routes (sni: the TLS server name, when the host is
// @Description an address); those reply with a deploy.PortTestResult.
// @Description With connect (tcp), Docktrine also dials the backends and
// @Description does the TLS handshake through the gateway's port.
// @Tags routes
// @Accept json
// @Produce json
// @Success 200 {object} deploy.TestResult
// @Router /routes/test [post]
func (h *Handler) TestRoute(c *fiber.Ctx) error {
	var body struct {
		URL     string              `json:"url"`
		Method  string              `json:"method"`
		Headers map[string][]string `json:"headers"`
		SNI     string              `json:"sni"`
		// tcp: also dial the backends, and do the TLS handshake
		Connect bool `json:"connect"`
	}
	if err := c.BodyParser(&body); err != nil || body.URL == "" {
		return c.Status(400).JSON(fiber.Map{"error": "url is required"})
	}
	if deploy.IsPortURL(body.URL) {
		var taken map[string]bool
		if h.lb != nil {
			taken = h.lb.TakenPorts()
		}
		t, err := h.deployer.TestPort(body.URL, body.SNI, taken)
		if err != nil {
			return c.Status(400).JSON(fiber.Map{"error": err.Error()})
		}
		if t.Route != nil {
			views, err := h.visibleRoutes(c, []lb.Route{*t.Route})
			if err != nil {
				return c.Status(500).JSON(fiber.Map{"error": err.Error()})
			}
			if len(views) == 0 {
				t.Route, t.Why = nil, "a route you can't see matches"
			} else {
				t.Route = &views[0].Route
				if body.Connect && h.lb != nil && t.Matched {
					t.Connect = h.lb.Connect(c.UserContext(), t.Route, t.SNI)
				}
			}
		}
		return c.JSON(t)
	}
	t, err := h.deployer.TestRoute(body.URL, body.Method, body.Headers)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if t.Route != nil {
		views, err := h.visibleRoutes(c, []lb.Route{*t.Route})
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		if len(views) == 0 {
			// A route the caller can't see: say only that one matched
			t.Route, t.Why = nil, "a route you can't see matches"
		} else {
			t.Route = &views[0].Route
		}
	}
	return c.JSON(t)
}

// MoveHostname godoc
// @Summary Move a hostname between NPM and the load balancer
// @Tags routes
// @Accept json
// @Produce json
// @Success 200 {object} deploy.Move
// @Router /routes/move [post]
func (h *Handler) MoveHostname(c *fiber.Ctx) error {
	var body struct {
		Hostname string `json:"hostname"`
		To       string `json:"to"`
		DryRun   bool   `json:"dry_run"`
	}
	if err := c.BodyParser(&body); err != nil || body.Hostname == "" {
		return c.Status(400).JSON(fiber.Map{"error": "hostname and to (lb or npm) are required"})
	}
	middleware.AuditTarget(c, "hostname:"+body.Hostname)
	middleware.AuditDetail(c, "to", body.To)
	if body.DryRun {
		middleware.AuditDetail(c, "dry_run", true)
	}
	m, err := h.deployer.MoveHostname(c.UserContext(), body.Hostname, body.To, body.DryRun)
	if err != nil {
		return routeError(c, err)
	}
	return c.JSON(m)
}

// ImportFromNPM godoc
// @Summary Preview or run the import of NPM's proxy hosts
// @Description GET is the preview. POST creates disabled imported routes
// @Description (with dry_run, only says which).
// @Tags routes
// @Produce json
// @Success 200 {object} deploy.ImportPlan
// @Router /lb/import [post]
func (h *Handler) ImportFromNPM(c *fiber.Ctx) error {
	dry := c.Method() == fiber.MethodGet || c.QueryBool("dry_run")
	plan, err := h.deployer.ImportFromNPM(c.UserContext(), dry)
	if err != nil {
		return c.Status(502).JSON(fiber.Map{"error": err.Error()})
	}
	if c.Method() != fiber.MethodGet {
		middleware.AuditDetail(c, "created", plan.Created)
		if dry {
			middleware.AuditDetail(c, "dry_run", true)
		}
	}
	return c.JSON(plan)
}

// LBStatus godoc
// @Summary The load balancer's status
// @Tags routes
// @Produce json
// @Success 200 {object} gateway.Status
// @Router /lb/status [get]
func (h *Handler) LBStatus(c *fiber.Ctx) error {
	st, err := h.lb.Status(c.UserContext())
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(st)
}

// LBHistory godoc
// @Summary The configs loaded into the load balancer, newest first
// @Tags routes
// @Produce json
// @Param limit query int false "How many"
// @Success 200 {array} database.LBConfigVersion
// @Router /lb/history [get]
func (h *Handler) LBHistory(c *fiber.Ctx) error {
	versions, err := h.lb.History(c.QueryInt("limit", 50))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(versions)
}

// LBVersion godoc
// @Summary One config version, with the config
// @Tags routes
// @Produce json
// @Param id path int true "Version"
// @Success 200 {object} database.LBConfigVersion
// @Router /lb/history/{id} [get]
func (h *Handler) LBVersion(c *fiber.Ctx) error {
	id, _ := strconv.ParseInt(c.Params("id"), 10, 64)
	v, err := h.lb.Version(id)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if v == nil {
		return c.Status(404).JSON(fiber.Map{"error": "version not found"})
	}
	return c.JSON(v)
}

// LBRevert godoc
// @Summary Load an older config and pin the load balancer to it
// @Tags routes
// @Produce json
// @Param id path int true "Version"
// @Success 200 {object} database.LBConfigVersion
// @Router /lb/revert/{id} [post]
func (h *Handler) LBRevert(c *fiber.Ctx) error {
	id, _ := strconv.ParseInt(c.Params("id"), 10, 64)
	v, err := h.lb.Revert(c.UserContext(), id)
	if err != nil {
		return routeError(c, err)
	}
	v.ConfigJSON = ""
	return c.JSON(v)
}

// LBResume godoc
// @Summary Unpin the load balancer and load what the routes render
// @Tags routes
// @Produce json
// @Success 200 {object} gateway.Status
// @Router /lb/resume [post]
func (h *Handler) LBResume(c *fiber.Ctx) error {
	if err := h.lb.Resume(c.UserContext()); err != nil {
		return routeError(c, err)
	}
	return h.LBStatus(c)
}

// GetLBSettings godoc
// @Summary The load balancer's settings
// @Tags routes
// @Produce json
// @Success 200 {object} lb.Settings
// @Router /lb/settings [get]
func (h *Handler) GetLBSettings(c *fiber.Ctx) error {
	s, err := h.db.GetLBSettings()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(s)
}

// UpdateLBSettings godoc
// @Summary Change the load balancer's settings
// @Description Fields left out keep their value. Setting npm_http and
// @Description npm_https starts the migration; router lb sends new deploys
// @Description through the load balancer.
// @Tags routes
// @Accept json
// @Produce json
// @Success 200 {object} lb.Settings
// @Router /lb/settings [patch]
func (h *Handler) UpdateLBSettings(c *fiber.Ctx) error {
	s, err := h.db.GetLBSettings()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	before := s
	var body struct {
		Router       *string `json:"router"`
		NPMHTTP      *string `json:"npm_http"`
		NPMHTTPS     *string `json:"npm_https"`
		UnknownHost  *string `json:"unknown_host"`
		NoSNIDefault *string `json:"nosni_default"`
		ACMEEmail    *string `json:"acme_email"`
		ACMECA       *string `json:"acme_ca"`
		DNSProvider  *string `json:"dns_provider"`
		// Write-only; "" removes it
		DNSToken     *string   `json:"dns_token"`
		DNSWildcards *[]string `json:"dns_wildcards"`
		// 0 for none
		DefaultCertificateID *int64 `json:"default_certificate_id"`
		// Ports and ranges apps may take for tcp and udp routes
		AppPorts *string `json:"app_ports"`
		// Off while NPM is behind the load balancer, whatever this says
		HTTP3 *bool `json:"http3"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid settings: " + err.Error()})
	}
	for _, f := range []struct {
		from *string
		to   *string
	}{{body.Router, &s.Router}, {body.NPMHTTP, &s.NPMHTTP}, {body.NPMHTTPS, &s.NPMHTTPS},
		{body.UnknownHost, &s.UnknownHost}, {body.NoSNIDefault, &s.NoSNIDefault}, {body.ACMEEmail, &s.ACMEEmail},
		{body.ACMECA, &s.ACMECA}, {body.DNSProvider, &s.DNSProvider}, {body.AppPorts, &s.AppPorts}} {
		if f.from != nil {
			*f.to = *f.from
		}
	}
	if body.HTTP3 != nil {
		s.HTTP3 = *body.HTTP3
	}
	if body.DNSWildcards != nil {
		s.DNSWildcards = nil
		for _, w := range *body.DNSWildcards {
			if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
				s.DNSWildcards = append(s.DNSWildcards, w)
			}
		}
	}
	if body.DefaultCertificateID != nil {
		s.DefaultCertificateID = nil
		if id := *body.DefaultCertificateID; id != 0 {
			certs, err := h.db.ListLBCertificates(nil)
			if err != nil {
				return c.Status(500).JSON(fiber.Map{"error": err.Error()})
			}
			if !slices.ContainsFunc(certs, func(c lb.Certificate) bool { return c.ID == id }) {
				return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("certificate %d doesn't exist", id)})
			}
			s.DefaultCertificateID = &id
		}
	}
	// The token goes with its provider: none, none
	var token []byte
	setToken := body.DNSToken != nil || s.DNSProvider == ""
	if body.DNSToken != nil {
		s.DNSToken = strings.TrimSpace(*body.DNSToken)
		s.DNSTokenSet = false
	}
	if s.DNSProvider == "" {
		s.DNSToken, s.DNSTokenSet, s.DNSWildcards = "", false, nil
	}
	if err := lb.ValidateSettings(s); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	// Starting it on an install that can't run it would only fail later
	if s.Active() && !before.Active() && h.lb != nil {
		if err := h.lb.CanRun(); err != nil {
			return c.Status(409).JSON(fiber.Map{"error": err.Error()})
		}
	}
	if setToken && s.DNSToken != "" {
		if token, err = h.box.Encrypt(s.DNSToken); err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		s.DNSToken, s.DNSTokenSet = "", true
	}
	if err := h.db.SaveLBSettings(s); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if setToken {
		if err := h.db.SetLBDNSToken(token); err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
	}
	middleware.AuditDetail(c, "before", before)
	middleware.AuditDetail(c, "after", s)
	// Starts, reconfigures or stops the instance
	h.lb.Push(gateway.CauseSettings)
	return c.JSON(s)
}
