package handlers

import (
	"context"
	"fmt"
	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/catalog"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/dnscheck"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/gofiber/fiber/v2"
)

// InspectStack godoc
// @Summary Inspect a compose stack
// @Description Read a compose stack, from a public Git repository or pasted compose text, to fill in the launch form: its services, ports and the variables it reads
// @Tags launch
// @Accept json
// @Produce json
// @Success 200 {object} deploy.StackInfo
// @Failure 422 {object} interface{}
// @Router /stacks/inspect [post]
func (h *Handler) InspectStack(c *fiber.Ctx) error {
	var body struct {
		Source  *manifest.GitSource `json:"source"`
		Compose string              `json:"compose"`
	}
	if err := c.BodyParser(&body); err != nil || (body.Source == nil) == (body.Compose == "") {
		return c.Status(400).JSON(fiber.Map{"error": "body must have either source or compose"})
	}
	if body.Source != nil {
		// Inspecting always looks at the latest of the ref
		body.Source.Commit = ""
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	info, err := deploy.InspectStack(ctx, body.Source, body.Compose)
	if err != nil {
		return c.Status(422).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(info)
}

// InspectImage godoc
// @Summary Inspect an image
// @Description Read the ports and volumes an image declares, from its registry, without pulling it
// @Tags launch
// @Produce json
// @Param image query string true "Image reference, e.g. postgres:16"
// @Success 200 {object} deploy.ImageInfo
// @Failure 422 {object} interface{}
// @Router /images/inspect [get]
func (h *Handler) InspectImage(c *fiber.Ctx) error {
	ref := c.Query("image")
	if ref == "" {
		return c.Status(400).JSON(fiber.Map{"error": "image is required"})
	}
	if err := h.deployer.CheckPull(h.pullAccess(middleware.GetPrincipal(c), "", ""), ref); err != nil {
		return deployRefused(c, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info, err := h.deployer.InspectImage(ctx, ref)
	if err != nil {
		return c.Status(422).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(info)
}

// Preflight godoc
// @Summary Check a launch before it starts
// @Description Check that a node can run what is about to launch: memory, CPUs and Docker version against the stack's requirements, free ports, an ingress for its hostnames, their DNS, and the node's minimum security profile
// @Tags launch
// @Accept json
// @Produce json
// @Param body body deploy.PreflightRequest true "What is about to launch"
// @Success 200 {object} deploy.PreflightResult
// @Failure 404 {object} interface{}
// @Router /launch/preflight [post]
func (h *Handler) Preflight(c *fiber.Ctx) error {
	var req deploy.PreflightRequest
	if err := c.BodyParser(&req); err != nil || req.Node == "" {
		return c.Status(400).JSON(fiber.Map{"error": "body must name a node"})
	}
	if !middleware.GetPrincipal(c).Access.CanDeployTo(req.Node) {
		return forbidden(c, access.AppsDeploy, access.Resource{Server: req.Node})
	}
	req.RequestHost = c.Hostname()
	req.By = h.deployAccess(middleware.GetPrincipal(c), req.App, req.Environment)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := h.deployer.Preflight(ctx, req)
	if err != nil {
		return c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(res)
}

// CheckDNS godoc
// @Summary Check hostnames' DNS
// @Description Whether each hostname resolves to the gateway (DOCKTRINE_PUBLIC_IP, else where DOCKTRINE_URL resolves, else the host Docktrine was reached at): ok, warning (some records point elsewhere), mismatch, proxied (Cloudflare), missing, error, unknown (the gateway's address is unknown) or invalid. Wildcards (*.example.com) and {branch} templates are checked with a sample label. Lookups are cached for 30 seconds unless fresh is set.
// @Tags launch
// @Produce json
// @Param hostnames query string true "Comma-separated hostnames, at most 20; the parameter may also repeat"
// @Param fresh query bool false "Skip the cache, to check again"
// @Success 200 {object} dnscheck.Report
// @Failure 400 {object} interface{}
// @Router /dns/check [get]
func (h *Handler) CheckDNS(c *fiber.Ctx) error {
	var hosts []string
	for _, v := range c.Context().QueryArgs().PeekMulti("hostnames") {
		for _, h := range strings.Split(string(v), ",") {
			if h = strings.TrimSpace(h); h != "" {
				hosts = append(hosts, h)
			}
		}
	}
	if len(hosts) == 0 {
		return c.Status(400).JSON(fiber.Map{"error": "hostnames is required"})
	}
	if len(hosts) > dnscheck.MaxHostnames {
		return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("at most %d hostnames at a time", dnscheck.MaxHostnames)})
	}
	checker := h.deployer.DNS()
	if checker == nil {
		return c.Status(503).JSON(fiber.Map{"error": "DNS checks aren't set up"})
	}
	ctx, cancel := context.WithTimeout(c.UserContext(), 15*time.Second)
	defer cancel()
	return c.JSON(checker.Check(ctx, hosts, c.Hostname(), c.QueryBool("fresh")))
}

// ListCatalog godoc
// @Summary List known apps
// @Description The catalog of presets for the launch form: popular self-hosted apps, pinned to tested versions, with the variables and settings they need
// @Tags launch
// @Produce json
// @Success 200 {array} catalog.Preset
// @Failure 500 {object} interface{}
// @Router /catalog [get]
func (h *Handler) ListCatalog(c *fiber.Ctx) error {
	presets, err := catalog.All()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(presets)
}
