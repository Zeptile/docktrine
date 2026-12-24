package handlers

import (
	"errors"
	"strconv"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/fiber/v2"
)

// PromotionRequest is how a replica is promoted.
type PromotionRequest struct {
	// Without knowing that the old primary stopped: what the replica hasn't
	// got is lost
	Force bool `json:"force"`
}

// promotionRequest reads which replica is promoted, and checks that the
// caller may have the database on its node as well: the route only checked
// the primary's. ok is false when it answered already.
func (h *Handler) promotionRequest(c *fiber.Ctx) (number int, req PromotionRequest, ok bool, err error) {
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&req); err != nil {
			return 0, req, false, c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
		}
	}
	if number, err = strconv.Atoi(c.Params("number")); err != nil {
		return 0, req, false, c.Status(400).JSON(fiber.Map{"error": "the replica's number isn't one"})
	}
	d, p := pathDatabase(c), middleware.GetPrincipal(c)
	middleware.AuditDetail(c, "force", req.Force)
	there := databaseResource(d)
	if primary := d.Primary(); primary != nil {
		middleware.AuditDetail(c, "from", primary.Server)
	}
	if in := d.Instance(number); in != nil {
		middleware.AuditDetail(c, "node", in.Server)
		there.Server = in.Server
	}
	if !p.Can(access.DatabasesManage, there) {
		return 0, req, false, forbidden(c, access.DatabasesManage, there)
	}
	if r := databaseResource(d); req.Force && !p.Can(access.DatabasesDestroy, r) {
		return 0, req, false, forbidden(c, access.DatabasesDestroy, r)
	}
	return number, req, true, nil
}

// PreflightDatabasePromotion godoc
// @Summary Check whether a replica can become the primary
// @Description force says that the primary can't be asked to stop (why), so that promoting takes force and may lose data: lag_bytes and lag_seconds are how far behind the replica was at lag_at. apps are the linked ones, and stranded those on the old primary's node, which may go on writing to it while that is cut off. Changes nothing. Needs databases.manage on the replica's node too.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Param number path int true "The replica's number, from its instances"
// @Success 200 {object} managed.PromotionPlan
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/replicas/{number}/promote/preflight [post]
func (h *Handler) PreflightDatabasePromotion(c *fiber.Ctx) error {
	number, _, ok, err := h.promotionRequest(c)
	if !ok {
		return err
	}
	ctx, cancel := insideContext()
	defer cancel()
	plan, err := h.databases.PlanPromotion(ctx, pathDatabase(c), number)
	if err != nil {
		return insideFailed(c, err)
	}
	return c.JSON(plan)
}

// PromoteDatabaseReplica godoc
// @Summary Make a replica the primary
// @Description In the background. The primary is stopped first, and the replica only takes its place once it has all that the primary wrote; if it hasn't, the primary goes on. Apps can't connect for a few seconds, the name stays the same, and the old primary becomes a replica. If the primary doesn't answer it's refused, unless force is set: that needs databases.destroy, and loses what the replica hasn't got. The old primary is then stopped as soon as its node answers, and a new replica is built there; its data is kept for 7 days. force is refused while the primary answers. In a browser session force asks to confirm first (/me/confirm), and an API key's owner approves it. Needs databases.manage on the replica's node too.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param number path int true "The replica's number, from its instances"
// @Param request body PromotionRequest false "Whether to force it"
// @Success 202 {object} DatabaseChange
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/replicas/{number}/promote [post]
func (h *Handler) PromoteDatabaseReplica(c *fiber.Ctx) error {
	number, req, ok, err := h.promotionRequest(c)
	if !ok {
		return err
	}
	d := pathDatabase(c)
	if req.Force && middleware.GetPrincipal(c).Unconfirmed {
		return middleware.AskConfirm(c, "this gives up the primary of "+d.Name+", and loses what the replica hasn't got of it")
	}
	ctx, cancel := insideContext()
	defer cancel()
	db, op, err := h.databases.Promote(ctx, d, number, req.Force, createdBy(c))
	if needs := (*managed.ErrNeedsForce)(nil); errors.As(err, &needs) {
		return c.Status(409).JSON(fiber.Map{"error": err.Error(), "force": true})
	}
	if errors.Is(err, managed.ErrNoForce) {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	if err != nil {
		return insideFailed(c, err)
	}
	return databaseChanged(c, db, op, nil)
}
