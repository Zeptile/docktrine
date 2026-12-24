package handlers

import (
	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/fiber/v2"
)

// upgradeRequest reads which version to go to. ok is false when it answered
// already.
func upgradeRequest(c *fiber.Ctx) (req managed.UpgradeRequest, ok bool, err error) {
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&req); err != nil {
			return req, false, c.Status(400).JSON(fiber.Map{"error": `invalid request body: version is like "18.7"`})
		}
	}
	if req.Version != "" {
		middleware.AuditDetail(c, "version", req.Version)
	}
	return req, true, nil
}

// PreflightDatabaseUpgrade godoc
// @Summary Check a minor upgrade of a managed database
// @Description Which version it would go to, whether the node has room for the snapshot and the new version, and which linked apps can't connect for a moment. Asks the registry which versions are out, unless that was done within the hour. to is empty when it has the newest already. Another major version is refused, with why.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.UpgradeRequest false "As for the upgrade"
// @Success 200 {object} managed.UpgradePlan
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/upgrade/preflight [post]
func (h *Handler) PreflightDatabaseUpgrade(c *fiber.Ctx) error {
	req, ok, err := upgradeRequest(c)
	if !ok {
		return err
	}
	ctx, cancel := insideContext()
	defer cancel()
	plan, err := h.databases.PlanUpgrade(ctx, pathDatabase(c), req)
	if err != nil {
		return insideFailed(c, err)
	}
	return c.JSON(plan)
}

// UpgradeDatabase godoc
// @Summary Upgrade a managed database to the newest minor version
// @Description On the same data, in the background. Checked as the preflight does. The new version is tried on an empty server and a snapshot is taken while the old one runs; then it takes its place, for about 10 seconds without connections. When it doesn't answer within 2 minutes, or doesn't open every database, the version from before comes back. Another major version is refused, with why. Without an operation in the answer it has the newest already.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.UpgradeRequest false "version can be left out. It has to be the newest one: naming it makes sure that it's the one that was looked at"
// @Success 202 {object} DatabaseChange
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/upgrade [post]
func (h *Handler) UpgradeDatabase(c *fiber.Ctx) error {
	req, ok, err := upgradeRequest(c)
	if !ok {
		return err
	}
	ctx, cancel := insideContext()
	defer cancel()
	d, op, err := h.databases.Upgrade(ctx, pathDatabase(c), req, createdBy(c))
	if err != nil {
		return insideFailed(c, err)
	}
	if op != nil && op.Params.Upgrade != nil {
		middleware.AuditDetail(c, "from", op.Params.Upgrade.From)
		middleware.AuditDetail(c, "to", op.Params.Upgrade.To)
	}
	return databaseChanged(c, d, op, nil)
}
