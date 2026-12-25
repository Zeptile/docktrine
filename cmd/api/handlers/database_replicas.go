package handlers

import (
	"strconv"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/fiber/v2"
)

// replicaRequest reads where a replica goes, and checks that the caller may
// have databases there: the route only checked the primary's node. ok is
// false when it answered already.
func (h *Handler) replicaRequest(c *fiber.Ctx) (req managed.ReplicaRequest, ok bool, err error) {
	if err := c.BodyParser(&req); err != nil {
		return req, false, c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if req.Node == "" {
		return req, false, c.Status(400).JSON(fiber.Map{"error": "say which node the replica goes on"})
	}
	middleware.AuditDetail(c, "node", req.Node)
	r := access.Resource{Database: pathDatabase(c).Name, Server: req.Node}
	if !middleware.GetPrincipal(c).Can(access.DatabasesManage, r) {
		return req, false, forbidden(c, access.DatabasesManage, r)
	}
	return req, true, nil
}

// PreflightDatabaseReplica godoc
// @Summary Check whether a node can take a read replica
// @Description Whether both nodes are on the private network and have the same kind of processor, and the node's disk and memory. Adding one checks the same, and refuses when a check failed. Needs databases.manage on that node too.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.ReplicaRequest true "Where it goes"
// @Success 200 {object} managed.ReplicaPlan
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/replicas/preflight [post]
func (h *Handler) PreflightDatabaseReplica(c *fiber.Ctx) error {
	req, ok, err := h.replicaRequest(c)
	if !ok {
		return err
	}
	ctx, cancel := insideContext()
	defer cancel()
	plan, err := h.databases.PlanReplica(ctx, pathDatabase(c), req)
	if err != nil {
		return insideFailed(c, err)
	}
	return c.JSON(plan)
}

// AddDatabaseReplica godoc
// @Summary Add a read replica
// @Description Copies the database to another node in the background, while it runs, and has the copy follow it over the private network. The second name (-ro) then leads to it while it's less than a minute behind, and to the primary when no replica is. A copy that fails leaves nothing behind. 4 replicas at most, one on a node. Needs databases.manage on that node too.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.ReplicaRequest true "Where it goes"
// @Success 202 {object} DatabaseChange
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/replicas [post]
func (h *Handler) AddDatabaseReplica(c *fiber.Ctx) error {
	req, ok, err := h.replicaRequest(c)
	if !ok {
		return err
	}
	ctx, cancel := insideContext()
	defer cancel()
	d, op, err := h.databases.AddReplica(ctx, pathDatabase(c), req, createdBy(c))
	if err != nil {
		return insideFailed(c, err)
	}
	return databaseChanged(c, d, op, nil)
}

// RebuildDatabaseReplica godoc
// @Summary Build a read replica again
// @Description In the background: deletes the replica's copy and copies the primary again, for one that is lost. Nobody reads from it until it's done.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Param number path int true "The replica's number, from its instances"
// @Success 202 {object} DatabaseChange
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/replicas/{number}/rebuild [post]
func (h *Handler) RebuildDatabaseReplica(c *fiber.Ctx) error {
	return changeReplica(c, h.databases.RebuildReplica)
}

// RemoveDatabaseReplica godoc
// @Summary Remove a read replica
// @Description In the background, with its copy of the data; the primary isn't touched. If its node doesn't answer it's out of the database at once, and what it has there is deleted when the node is back. Also deletes what is kept of an old primary after a promotion by force (role fenced), which may have changes that nobody else has: that needs databases.destroy, and asks to confirm as destroying does. It's refused while that one hasn't been seen stopped.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Param number path int true "The replica's number, from its instances"
// @Success 202 {object} DatabaseChange
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/replicas/{number} [delete]
func (h *Handler) RemoveDatabaseReplica(c *fiber.Ctx) error {
	number, _ := strconv.Atoi(c.Params("number"))
	d := pathDatabase(c)
	if in := d.Instance(number); in != nil && in.Role == database.RoleFenced {
		if r := databaseResource(d); !middleware.GetPrincipal(c).Can(access.DatabasesDestroy, r) {
			return forbidden(c, access.DatabasesDestroy, r)
		}
		if middleware.GetPrincipal(c).Unconfirmed {
			return middleware.AskConfirm(c, "this deletes what the old primary of "+d.Name+" on "+in.Server+" has, for good")
		}
	}
	return changeReplica(c, h.databases.RemoveReplica)
}

func changeReplica(c *fiber.Ctx, change func(*database.ManagedDatabase, int, string) (*database.ManagedDatabase, *database.ManagedOperation, error)) error {
	d := pathDatabase(c)
	number, err := strconv.Atoi(c.Params("number"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "the replica's number isn't one"})
	}
	if in := d.Instance(number); in != nil {
		middleware.AuditDetail(c, "node", in.Server)
	}
	d, op, err := change(d, number, createdBy(c))
	return databaseChanged(c, d, op, err)
}
