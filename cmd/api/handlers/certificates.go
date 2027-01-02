package handlers

import (
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
	"github.com/gofiber/fiber/v2"
)

// CertificatesView is the uploaded certificates (without keys) and what
// each hostname the load balancer serves gets.
type CertificatesView struct {
	Uploaded             []lb.Certificate       `json:"uploaded"`
	DefaultCertificateID *int64                 `json:"default_certificate_id,omitempty"`
	DNSWildcards         []string               `json:"dns_wildcards"`
	Served               []lb.ServedCertificate `json:"served"`
}

// ListLBCertificates godoc
// @Summary Uploaded certificates and what each hostname is served
// @Description Served is the last check (every 10 minutes); check=true
// @Description checks every hostname now.
// @Tags routes
// @Produce json
// @Param check query bool false "Check now"
// @Success 200 {object} CertificatesView
// @Router /lb/certificates [get]
func (h *Handler) ListLBCertificates(c *fiber.Ctx) error {
	uploaded, err := h.db.ListLBCertificates(nil)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	s, err := h.db.GetLBSettings()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	served := h.lb.Served()
	if c.QueryBool("check") {
		if served, err = h.lb.CheckCertificates(c.UserContext()); err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
	}
	if uploaded == nil {
		uploaded = []lb.Certificate{}
	}
	if served == nil {
		served = []lb.ServedCertificate{}
	}
	return c.JSON(CertificatesView{Uploaded: uploaded, DefaultCertificateID: s.DefaultCertificateID,
		DNSWildcards: append([]string{}, s.DNSWildcards...), Served: served})
}

// UploadLBCertificate godoc
// @Summary Upload a certificate and its key
// @Description For routes with tls certificate:<id>, or as the default
// @Description certificate (default_certificate_id in the settings). The
// @Description key is stored encrypted and never returned.
// @Tags routes
// @Accept json
// @Produce json
// @Success 201 {object} lb.Certificate
// @Router /lb/certificates [post]
func (h *Handler) UploadLBCertificate(c *fiber.Ctx) error {
	var body struct {
		Name    string `json:"name"`
		CertPEM string `json:"cert_pem"`
		KeyPEM  string `json:"key_pem"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid certificate: " + err.Error()})
	}
	cert, err := lb.ParseCertificate(body.Name, body.CertPEM, body.KeyPEM)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	key, err := h.box.Encrypt(cert.KeyPEM)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if err := h.db.SaveLBCertificate(cert, key); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	cert.KeyPEM = ""
	middleware.AuditTarget(c, cert.Name)
	middleware.AuditDetail(c, "domains", cert.Domains)
	middleware.AuditDetail(c, "expires_at", cert.ExpiresAt)
	return c.Status(201).JSON(cert)
}

// DeleteLBCertificate godoc
// @Summary Delete an uploaded certificate
// @Description Refused while a route uses it. Deleting the default
// @Description certificate leaves no default.
// @Tags routes
// @Param id path int true "Certificate ID"
// @Success 204
// @Router /lb/certificates/{id} [delete]
func (h *Handler) DeleteLBCertificate(c *fiber.Ctx) error {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid certificate id"})
	}
	if err := h.db.DeleteLBCertificate(id); err != nil {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditTarget(c, "certificate "+strconv.FormatInt(id, 10))
	h.lb.Push(gateway.CauseSettings)
	return c.SendStatus(204)
}

// ListAlerts godoc
// @Summary Open alerts, and with resolved=true recently resolved ones and events
// @Description The load balancer's alerts (certificates, the instance,
// @Description pending routes, the firewall's waf-blocks and waf-client) need routes.view, waf-suggestion (the
// @Description firewall refuses what looks like an app's own requests) to see its route, and the WireGuard
// @Description network's (network-member, network-hub, network-dns) network.view; network-device
// @Description (a device that expires within 7 days or has) its owner and network.manage. Replicas'
// @Description (replica-down, replicas-short, replica-replace-failed)
// @Description and image-cve (an image with a critical or exploited CVE that has a fix) are shown
// @Description to whoever sees the environment, and so are backup-failed, backup-late and container-looser (a container that runs with more than it was deployed with); node-unreachable needs
// @Description servers.view on the node, node-security (a serious finding of its checks) servers.manage on it, and key-expiry (an API key that expires within 7 days or has)
// @Description its owner or keys.manage; every kind that begins with database- (a managed database's) needs databases.view on it; key-no-owner (an API key that has none) needs keys.manage. Any other kind, such as alert-channel (a channel
// @Description alerts don't reach), sign-in-failures, audit-chain, new-admin, new-grant, new-key
// @Description docktrine-update or second-factor-removed,
// @Description is only shown to admins. An event happened once and is never open.
// @Tags alerts
// @Produce json
// @Param resolved query bool false "Include resolved alerts and events"
// @Success 200 {array} database.Alert
// @Router /alerts [get]
func (h *Handler) ListAlerts(c *fiber.Ctx) error {
	alerts, err := h.db.ListAlerts(c.QueryBool("resolved"), 50)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	p := middleware.GetPrincipal(c)
	lbAlerts, networkAlerts := p.CanGlobally(access.RoutesView), p.CanGlobally(access.NetworkView)
	admin := p != nil && p.Access.Admin()
	out := []database.Alert{}
	// Whose keys are about to expire is theirs to know, and whoever
	// manages everyone's
	ownKeys := map[string]bool{}
	if keys, err := h.db.ListAPIKeys(ownKeysOnly(c)); err == nil {
		for _, k := range keys {
			ownKeys[k.Name] = true
		}
	}
	// Whoever sees a route's events sees what they suggest
	ownRoutes := map[string]bool{}
	if s, err := h.wafScope(c); err == nil {
		for _, r := range s.routes {
			ownRoutes[r.Name] = true
		}
	}
	servers := map[string]string{}
	if envs, err := h.db.ListEnvironments(); err == nil {
		for _, e := range envs {
			servers[e.App+"/"+e.Name] = e.Server
		}
	}
	for _, a := range alerts {
		app, env, ok := deploy.AlertEnvironment(a.Kind, a.Subject)
		if a.Kind == deploy.AlertImageCVE || a.Kind == database.AlertBackupFailed || a.Kind == database.AlertBackupLate {
			app, env, ok = strings.Cut(a.Subject, "/")
		}
		node := servers[app+"/"+env]
		if a.Kind == database.AlertContainerLooser {
			// A replica's node may not be the environment's
			var name string
			node, name = looserSubject(a.Subject)
			app, env, ok = strings.Cut(name, "/")
		}
		if ok {
			if p.Can(access.AppsView, access.Resource{App: app, Env: env, Server: node}) {
				out = append(out, a)
			}
			continue
		}
		// A kind nobody decided about here is for admins only
		allowed := admin
		switch {
		case a.Kind == hub.AlertDevice:
			// The device's owner, and whoever manages everyone's
			allowed = p.CanGlobally(access.NetworkManage) || p != nil && p.User != nil && p.User.Username == hub.DeviceAlertOwner(a.Subject)
		case a.Kind == database.AlertKeyExpiry:
			allowed = ownKeys[a.Subject] || p.CanGlobally(access.KeysManage)
		case a.Kind == database.AlertKeyNoOwner:
			allowed = p.CanGlobally(access.KeysManage)
		case a.Kind == database.AlertNodeUnreachable:
			allowed = p.Can(access.ServersView, access.Resource{Server: a.Subject})
		case a.Kind == database.AlertNodeSecurity:
			// As for the checks themselves
			allowed = p.Can(access.ServersManage, access.Resource{Server: checkedNode(a.Subject)})
		case a.Kind == database.AlertDatabaseSnapshot, a.Kind == database.AlertDatabaseArchive, a.Kind == database.AlertDatabaseReplica, a.Kind == database.AlertDatabaseFence,
			a.Kind == database.AlertDatabaseDown, a.Kind == database.AlertDatabaseDisk, a.Kind == database.AlertDatabaseConnections:
			r := access.Resource{Database: a.Subject}
			if d, err := h.db.GetManagedDatabase(a.Subject); err == nil && d != nil {
				r = databaseResource(d)
			}
			allowed = p.Can(access.DatabasesView, r)
		case a.Kind == gateway.AlertWAFSuggestion:
			allowed = lbAlerts || ownRoutes[a.Subject]
		case isLBAlert(a.Kind):
			allowed = lbAlerts
		case isNetworkAlert(a.Kind):
			allowed = networkAlerts
		}
		if allowed {
			out = append(out, a)
		}
	}
	return c.JSON(out)
}

func isNetworkAlert(kind string) bool {
	for _, k := range hub.AlertKinds {
		if k == kind {
			return true
		}
	}
	return false
}

func isLBAlert(kind string) bool {
	for _, k := range gateway.AlertKinds {
		if k == kind {
			return true
		}
	}
	return false
}
