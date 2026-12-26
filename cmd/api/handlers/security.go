package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/gofiber/fiber/v2"
)

// Security profiles: a node's minimum (internal/deploy/minimum.go), and
// trying a stricter profile on an app (internal/deploy/trial.go).

// NodeMinimum is a node's minimum security profile.
type NodeMinimum struct {
	Node string `json:"node"`
	// docker is none
	Minimum string `json:"minimum"`
	// The profile below is about
	Profile string `json:"profile"`
	// The environments that run there below it
	Below []deploy.BelowProfile `json:"below"`
}

// MinimumRequest sets a node's minimum.
type MinimumRequest struct {
	Minimum string `json:"minimum"`
}

func (h *Handler) minimumNode(c *fiber.Ctx) (*database.Server, error) {
	server, err := h.db.GetServerByName(c.Params("name"))
	if err != nil {
		return nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return nil, c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	return server, nil
}

func (h *Handler) answerMinimum(c *fiber.Ctx, server *database.Server, profile string) error {
	below, err := h.deployer.BelowMinimum(server.Name, profile)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(NodeMinimum{Node: server.Name, Minimum: server.MinimumProfile, Profile: profile, Below: below})
}

// GetNodeMinimum godoc
// @Summary A node's minimum security profile
// @Description The profile a deploy on the node needs host access (apps.deploy_host) to go below, and the environments that run there below profile: ask with the one you'd raise it to. An environment with unknown has a compose file that may ask for more, which is only known from its next deploy on.
// @Tags nodes
// @Produce json
// @Param name path string true "Node name"
// @Param profile query string false "docker, default or strict; the node's minimum when left out"
// @Success 200 {object} NodeMinimum
// @Router /nodes/{name}/minimum [get]
func (h *Handler) GetNodeMinimum(c *fiber.Ctx) error {
	server, err := h.minimumNode(c)
	if server == nil {
		return err
	}
	profile := c.Query("profile", server.MinimumProfile)
	if manifest.ProfileRank(profile) == 0 {
		return c.Status(400).JSON(fiber.Map{"error": "profile must be docker, default or strict"})
	}
	return h.answerMinimum(c, server, profile)
}

// SetNodeMinimum godoc
// @Summary Set a node's minimum security profile
// @Description A deploy below it needs apps.deploy_host, is confirmed, and is written to the audit log. Raising it restarts nothing: the environments in below keep running, and are held to it at their next deploy. Lowering it needs apps.deploy_host on the node, and asks to confirm. docker is no minimum.
// @Tags nodes
// @Accept json
// @Produce json
// @Param name path string true "Node name"
// @Param body body MinimumRequest true "{\"minimum\": \"strict\"}"
// @Success 200 {object} NodeMinimum
// @Router /nodes/{name}/minimum [put]
func (h *Handler) SetNodeMinimum(c *fiber.Ctx) error {
	server, err := h.minimumNode(c)
	if server == nil {
		return err
	}
	var req MinimumRequest
	if err := json.Unmarshal(c.Body(), &req); err != nil || manifest.ProfileRank(req.Minimum) == 0 {
		return c.Status(400).JSON(fiber.Map{"error": `body must be {"minimum": "docker"}, "default" or "strict"`})
	}
	middleware.AuditDetail(c, "before", server.MinimumProfile)
	middleware.AuditDetail(c, "after", req.Minimum)
	// Lowering it lets everyone who deploys there do what took host access
	if manifest.ProfileRank(req.Minimum) < manifest.ProfileRank(server.MinimumProfile) {
		p := middleware.GetPrincipal(c)
		on := access.Resource{Server: server.Name}
		if p == nil || !p.Can(access.AppsDeployHost, on) {
			return forbidden(c, access.AppsDeployHost, on)
		}
		if p.Unconfirmed {
			return middleware.AskConfirm(c, fmt.Sprintf("this lets everyone who deploys to %s go below the %s profile", server.Name, server.MinimumProfile))
		}
	}
	if err := h.db.SetServerMinimum(server.Name, req.Minimum); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	server.MinimumProfile = req.Minimum
	return h.answerMinimum(c, server, req.Minimum)
}

// GetSecurity godoc
// @Summary An environment's security profile
// @Description What it runs with, what its next deploy gets when it names none, each of its nodes' minimum with what it runs below that, and its latest trial (security/try).
// @Tags apps
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Success 200 {object} deploy.SecurityView
// @Router /apps/{app}/{env}/security [get]
func (h *Handler) GetSecurity(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	v, err := h.deployer.ViewSecurity(env)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(v)
}

// TryResult is what trying a profile found and started.
type TryResult struct {
	Plan *deploy.TrialPlan `json:"plan"`
	// nil after a dry run
	Trial *database.SecurityTrial `json:"trial,omitempty"`
}

// TrySecurity godoc
// @Summary Try a stricter security profile
// @Description Deploys the version that runs with the profile, watches health and restarts for some minutes (3 unless minutes says otherwise), then keeps it, which makes it the environment's, or puts the old one back. Follow it with GET security: trial says how far it is, and in reasons what the profile got in the way of. The check before it is in plan, and with dry_run that's all: gap (it's down for a moment), volumes (files it writes to now and couldn't then) and blocked. 409 with the plan when something is blocked, or volumes isn't empty and anyway isn't set.
// @Tags apps
// @Accept json
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param body body deploy.TrialRequest true "{\"security\": \"strict\"}, or as in docktrine.yaml's security:"
// @Success 200 {object} TryResult
// @Success 202 {object} TryResult
// @Failure 409 {object} interface{}
// @Router /apps/{app}/{env}/security/try [post]
func (h *Handler) TrySecurity(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	var req deploy.TrialRequest
	if err := json.Unmarshal(c.Body(), &req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if req.Security.Profile == "" {
		return c.Status(400).JSON(fiber.Map{"error": `security must name a profile: "default" or "strict"`})
	}
	if ok, err := h.everywhere(c, env, access.AppsDeploy); !ok {
		return err
	}
	middleware.AuditDetail(c, "after", req.Security.Describe())
	if env.Security != nil {
		middleware.AuditDetail(c, "before", env.Security.Describe())
	}
	if req.DryRun {
		middleware.AuditDetail(c, "dry_run", true)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	plan, trial, err := h.deployer.TrySecurity(ctx, env, req, createdBy(c), h.deployAccess(middleware.GetPrincipal(c), env.App, env.Name))
	var refused *deploy.TrialRefused
	if errors.As(err, &refused) {
		return c.Status(409).JSON(fiber.Map{"error": strings.ToUpper(refused.Error()[:1]) + refused.Error()[1:], "plan": plan})
	}
	if err != nil {
		return deployRefused(c, err)
	}
	status := 202
	if trial == nil {
		status = 200
	}
	return c.Status(status).JSON(TryResult{Plan: plan, Trial: trial})
}
