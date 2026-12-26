package handlers

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/gofiber/fiber/v2"
)

// Quarantine (internal/deploy/quarantine.go): putting an environment in
// it, looking at it, and lifting it, which its person confirms.

// QuarantineRequest puts an environment in quarantine.
type QuarantineRequest struct {
	// Why, for whoever looks at it next
	Reason string `json:"reason,omitempty"`
}

// LiftRequest lifts a quarantine.
type LiftRequest struct {
	// deploy: remove what was in quarantine and deploy it again from its
	// image; resume: let the same containers go on
	How string `json:"how"`
}

// LiftResult is what lifting a quarantine did.
type LiftResult struct {
	*deploy.QuarantineView
	// With how: deploy. The quarantine ends when it succeeds
	Deployment *database.Deployment `json:"deployment,omitempty"`
}

const (
	liftDeploy = "deploy"
	liftResume = "resume"
)

// everywhere checks a permission on every node an environment runs on.
func (h *Handler) everywhere(c *fiber.Ctx, env *database.Environment, perm access.Permission) (bool, error) {
	replicas, err := h.db.ListReplicas(env.ID)
	if err != nil {
		return false, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	on := []access.Resource{envResource(env)}
	for _, r := range replicas {
		on = append(on, access.Resource{App: env.App, Env: env.Name, Server: r.Server})
	}
	for _, r := range on {
		if !middleware.GetPrincipal(c).Can(perm, r) {
			return false, forbidden(c, perm, r)
		}
	}
	return true, nil
}

// GetQuarantine godoc
// @Summary An environment's quarantine
// @Description Whether it's in quarantine, what was done on each node (one that couldn't be reached says why, and is finished when it's back), and reads: what the environment could read, by name, which are the things to rotate. Also answers for one that isn't in quarantine.
// @Tags apps
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Success 200 {object} deploy.QuarantineView
// @Router /apps/{app}/{env}/quarantine [get]
func (h *Handler) GetQuarantine(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	return h.answerQuarantine(c, env)
}

func (h *Handler) answerQuarantine(c *fiber.Ctx, env *database.Environment) error {
	v, err := h.deployer.ViewQuarantine(env)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(v)
}

// PutInQuarantine godoc
// @Summary Put an environment in quarantine
// @Description Stops its routes, pauses its containers and takes them off every network, on every node, keeping their memory and files. A deploy that's running is cut short. Until it's lifted, deploys, restarts, scaling, backups and restores are refused, and lost replicas aren't replaced. Answers once every node that can be reached is done; the others are finished when they're back.
// @Tags apps
// @Accept json
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param body body QuarantineRequest false "Why"
// @Success 200 {object} deploy.QuarantineView
// @Router /apps/{app}/{env}/quarantine [post]
func (h *Handler) PutInQuarantine(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	var body QuarantineRequest
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&body); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
		}
	}
	body.Reason = strings.TrimSpace(body.Reason)
	if len(body.Reason) > maxReason {
		return c.Status(400).JSON(fiber.Map{"error": "the reason is too long"})
	}
	if ok, err := h.everywhere(c, env, access.ContainersControl); !ok {
		return err
	}
	if body.Reason != "" {
		middleware.AuditDetail(c, "reason", body.Reason)
	}
	if _, err := h.deployer.Quarantine(env, body.Reason, createdBy(c)); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return h.answerQuarantine(c, env)
}

// LiftQuarantine godoc
// @Summary Lift an environment's quarantine
// @Description Asks to confirm. how is deploy (what it ran is deployed again from its image, and the containers in quarantine are removed without running again; needs apps.deploy, and the quarantine ends when the deploy succeeds) or resume (the same containers go on from where they were paused, on the networks they had).
// @Tags apps
// @Accept json
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param body body LiftRequest true "How"
// @Success 200 {object} LiftResult
// @Success 202 {object} LiftResult
// @Failure 409 {object} interface{}
// @Router /apps/{app}/{env}/quarantine/lift [post]
func (h *Handler) LiftQuarantine(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	var body LiftRequest
	if err := json.Unmarshal(c.Body(), &body); err != nil || body.How != liftDeploy && body.How != liftResume {
		return c.Status(400).JSON(fiber.Map{"error": `how must be "deploy" (again from its image, the safe way) or "resume" (the same containers go on)`})
	}
	if ok, err := h.everywhere(c, env, access.ContainersControl); !ok {
		return err
	}
	if body.How == liftDeploy {
		if ok, err := h.everywhere(c, env, access.AppsDeploy); !ok {
			return err
		}
	}
	if env.Quarantine == "" {
		return c.Status(409).JSON(fiber.Map{"error": env.App + "/" + env.Name + " isn't in quarantine"})
	}
	middleware.AuditDetail(c, "how", body.How)
	if p := middleware.GetPrincipal(c); p == nil || p.Unconfirmed {
		reason := "this lets the containers of " + env.App + "/" + env.Name + " that were put in quarantine run again"
		if body.How == liftDeploy {
			reason = "this removes the containers of " + env.App + "/" + env.Name + " that were put in quarantine, and deploys it again"
		}
		return middleware.AskConfirm(c, reason)
	}
	res := LiftResult{}
	status := 200
	if body.How == liftDeploy {
		status = 202
		res.Deployment, err = h.deployer.LiftWithDeploy(env, createdBy(c), h.deployAccess(middleware.GetPrincipal(c), env.App, env.Name))
		if err != nil {
			return deployRefused(c, err)
		}
	} else if _, err := h.deployer.LiftQuarantine(env, createdBy(c)); err != nil {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	if res.QuarantineView, err = h.deployer.ViewQuarantine(env); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(status).JSON(res)
}

// NotQuarantined refuses to start, stop or restart a container in
// quarantine, or to open a shell in it. It goes after ContainerResource.
func (h *Handler) NotQuarantined(c *fiber.Ctx) error {
	r, _ := c.Locals("container_owner").(access.Resource)
	if r.App == "" {
		return c.Next()
	}
	env, err := h.db.GetEnvironment(r.App, r.Env)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if env != nil && env.Quarantined() {
		return c.Status(409).JSON(fiber.Map{"error": (&deploy.QuarantinedError{App: r.App, Env: r.Env}).Error()})
	}
	return c.Next()
}

func isQuarantined(err error) bool {
	var q *deploy.QuarantinedError
	return errors.As(err, &q)
}
