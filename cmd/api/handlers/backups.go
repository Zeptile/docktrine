package handlers

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

// backupParam finds the backup in the path, of the environment in the path.
func (h *Handler) backupParam(c *fiber.Ctx) (*database.Backup, error) {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil {
		return nil, c.Status(400).JSON(fiber.Map{"error": "invalid backup id"})
	}
	b, err := h.db.GetBackup(id)
	if err != nil {
		return nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if b == nil || b.App != c.Params("app") || b.Environment != c.Params("env") {
		return nil, c.Status(404).JSON(fiber.Map{"error": "backup not found"})
	}
	return b, nil
}

// ListBackups godoc
// @Summary List an environment's backups
// @Description Backups of its volumes and stack directory, newest first, with where they are kept and how many are kept. The status is that of the one on the app's own node, or elsewhere when it's only in destinations; copies has those. state says how they are doing as a whole, as in /storage/backups (null when there is neither an environment nor a backup), and destinations names the places that they can go to. Backups outlive a destroyed environment, so this works for one that no longer exists.
// @Tags backups
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Success 200 {object} interface{}
// @Router /apps/{app}/{env}/backups [get]
func (h *Handler) ListBackups(c *fiber.Ctx) error {
	app, env := c.Params("app"), c.Params("env")
	backups, err := h.db.ListBackups(app, env)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	copies, err := h.db.CopiesOf(app, env)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	of := map[int64][]database.BackupCopy{}
	for _, copy := range copies {
		of[copy.BackupID] = append(of[copy.BackupID], copy)
	}
	for i := range backups {
		backups[i].Copies = of[backups[i].ID]
	}
	r := access.Resource{App: app, Env: env}
	if e, err := h.db.GetEnvironment(app, env); err == nil && e != nil {
		r = envResource(e)
	}
	if p := middleware.GetPrincipal(c); !canSeeValues(p, r) {
		for i := range backups {
			backups[i].Spec = redactSpec(backups[i].Spec)
		}
	}
	state, err := h.deployer.BackupState(app, env, time.Now())
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	names, err := h.destinationNames()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{
		"state":        state,
		"destinations": names,
		"backups":      backups,
		"dir":          deploy.BackupsDir() + "/" + app + "-" + env,
		"keep":         deploy.DefaultBackupsKept(),
		"busy":         h.deployer.Busy(app, env),
	})
}

// CreateBackup godoc
// @Summary Back up an environment now
// @Description Start a backup of the environment's volumes, and its stack directory for stacks from Git. Its containers stop while it runs. Poll the list for its status.
// @Tags backups
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Success 202 {object} database.Backup
// @Failure 409 {object} interface{}
// @Router /apps/{app}/{env}/backups [post]
func (h *Handler) CreateBackup(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	b, err := h.deployer.BackupNow(env, createdBy(c))
	if err != nil {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	logger.Info(fmt.Sprintf("Backing up %s/%s as backup #%d", env.App, env.Name, b.ID))
	return c.Status(202).JSON(b)
}

// RestoreBackup godoc
// @Summary Restore a backup
// @Description Stop the environment and replace its volumes, and its stack directory, with the backup's. With redeploy, deploy again what ran when the backup was taken, so code and data match; otherwise its containers start again on the restored data. node restores it on another node, as when its own is gone: from a copy in a destination, or from the old node while that answers. from names one place to take it from: a destination, or own-node for the node it was taken on. With redeploy the environment moves there; without, only the data does.
// @Tags backups
// @Accept json
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param id path int true "Backup ID"
// @Success 200 {object} deploy.RestoreResult
// @Failure 409 {object} interface{}
// @Router /apps/{app}/{env}/backups/{id}/restore [post]
func (h *Handler) RestoreBackup(c *fiber.Ctx) error {
	b, err := h.backupParam(c)
	if b == nil {
		return err
	}
	var body struct {
		Redeploy bool `json:"redeploy"`
		// Empty for where the environment is
		Node string `json:"node"`
		// Empty for the first place that has it
		From string `json:"from"`
	}
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&body); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
		}
	}
	p := middleware.GetPrincipal(c)
	server, err := h.deployer.RestoreNode(b, body.Node)
	if err != nil {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	target := access.Resource{Server: server.Name, App: b.App, Env: b.Environment}
	// The route looked at the node that the environment is on
	if !p.Can(access.BackupsManage, target) {
		return forbidden(c, access.BackupsManage, target)
	}
	if body.From != "" {
		middleware.AuditDetail(c, "from", body.From)
	}
	if body.Node != "" {
		middleware.AuditDetail(c, "node", server.Name)
	}
	// Moving it is a deploy to a node that it isn't on, and takes it from
	// the one that it is on
	if moved, err := h.movesTo(b, server.Name); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	} else if moved != "" && body.Redeploy {
		for _, name := range []string{server.Name, moved} {
			if on := (access.Resource{Server: name, App: b.App, Env: b.Environment}); !p.Can(access.AppsDeploy, on) {
				return forbidden(c, access.AppsDeploy, on)
			}
		}
	}
	hostAccess := p.Can(access.AppsDeployHost, target)
	// Before the data is replaced: a redeploy refused after that would leave
	// the environment stopped
	if body.Redeploy && hostAccess && p.Unconfirmed {
		return middleware.AskConfirm(c, "this deploys what ran when the backup was taken, which may reach the node")
	}
	res, err := h.deployer.Restore(b, deploy.RestoreOptions{
		// By name, so that it's the one that was just looked at
		Node: server.Name, From: body.From, Redeploy: body.Redeploy, CreatedBy: createdBy(c), HostAccess: hostAccess, Pull: h.pullAccess(p, b.App, b.Environment),
	})
	if errors.Is(err, deploy.ErrHostAccess) || errors.Is(err, deploy.ErrImageAccess) {
		return deployRefused(c, err)
	}
	if err != nil {
		logger.Error(err, fmt.Sprintf("Failed to restore backup #%d of %s/%s", b.ID, b.App, b.Environment))
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	logger.Info(res.Message)
	return c.JSON(res)
}

// movesTo is the node that an environment leaves when its backup is restored
// on server and deployed there; empty when it's there already. One that no
// longer exists leaves the node of its backup.
func (h *Handler) movesTo(b *database.Backup, server string) (string, error) {
	from := b.Server
	env, err := h.db.GetEnvironment(b.App, b.Environment)
	if err != nil {
		return "", err
	}
	if env != nil {
		if from = env.Server; from == "" {
			s, err := h.db.ResolveServer("")
			if err != nil {
				return "", err
			}
			from = s.Name
		}
	}
	if from == server {
		return "", nil
	}
	return from, nil
}

// DeleteBackup godoc
// @Summary Delete a backup
// @Description Delete a backup's files from its node, its copies in destinations, and its record. A destination that doesn't answer is tried again until it does. Of a node that was removed from Docktrine, the files stay.
// @Tags backups
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param id path int true "Backup ID"
// @Success 200 {object} interface{}
// @Router /apps/{app}/{env}/backups/{id} [delete]
func (h *Handler) DeleteBackup(c *fiber.Ctx) error {
	b, err := h.backupParam(c)
	if b == nil {
		return err
	}
	if err := h.deployer.DeleteBackup(b); err != nil {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{"message": fmt.Sprintf("backup #%d deleted", b.ID)})
}
