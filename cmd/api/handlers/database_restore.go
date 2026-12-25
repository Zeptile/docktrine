package handlers

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/fiber/v2"
)

// restoreRequest reads what to restore and where. ok is false when it
// answered already.
func (h *Handler) restoreRequest(c *fiber.Ctx) (req managed.RestoreRequest, ok bool, err error) {
	if err := c.BodyParser(&req); err != nil {
		return req, false, c.Status(400).JSON(fiber.Map{"error": "invalid request body: time is like 2026-12-24T09:30:00Z"})
	}
	d, p := pathDatabase(c), middleware.GetPrincipal(c)
	middleware.AuditDetail(c, "in_place", req.InPlace)
	if req.Time != nil {
		middleware.AuditDetail(c, "time", req.Time.UTC().Format(time.RFC3339))
	}
	if req.Snapshot != 0 {
		middleware.AuditDetail(c, "snapshot", req.Snapshot)
	}
	if req.InPlace {
		if req.Name != "" || req.Node != "" || req.MemoryMB != 0 || req.CPUs != 0 {
			return req, false, c.Status(400).JSON(fiber.Map{"error": "in place it keeps its name, node and size"})
		}
		if r := databaseResource(d); !p.Can(access.DatabasesDestroy, r) {
			return req, false, forbidden(c, access.DatabasesDestroy, r)
		}
		return req, true, nil
	}
	// A new one takes what creating one does
	r := access.Resource{Database: req.Name, Server: cmp.Or(req.Node, databaseResource(d).Server)}
	server, err := h.db.ResolveServer(r.Server)
	if err == nil {
		r.Server = server.Name
	}
	if !p.Can(access.DatabasesManage, r) {
		return req, false, forbidden(c, access.DatabasesManage, r)
	}
	if err != nil {
		return req, false, c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}
	req.Node = server.Name
	middleware.AuditDetail(c, "into", req.Name)
	middleware.AuditDetail(c, "node", req.Node)
	return req, true, nil
}

// PreflightDatabaseRestore godoc
// @Summary Check a restore of a managed database
// @Description Whether the snapshots have that moment, and the node has room for it. Restoring checks the same, and refuses when a check failed. apps are the linked ones, which go to the restored data when it's in place.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.RestoreRequest true "As for the restore"
// @Success 200 {object} managed.RestorePlan
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/restore/preflight [post]
func (h *Handler) PreflightDatabaseRestore(c *fiber.Ctx) error {
	req, ok, err := h.restoreRequest(c)
	if !ok {
		return err
	}
	plan, err := h.databases.PlanRestore(context.Background(), pathDatabase(c), req)
	if err != nil {
		return databaseChanged(c, nil, nil, err)
	}
	return c.JSON(plan)
}

// RestoreDatabase godoc
// @Summary Restore a managed database
// @Description To a time, or to how it was when a snapshot ended, in the background. Into a new database (name), which has the users and passwords of that moment and no linked apps; the answer has that one. Or in place (in_place), which needs databases.destroy: it's restored beside the running one and checked, a snapshot of the present is taken, and then it takes its place, for a few seconds without connections. Passwords stay those of now. The data from before stays on the node until it's confirmed (restore/confirm) or gone back to (restore/undo). When it fails before that, nothing was changed. In a browser session a restore in place asks to confirm first (/me/confirm), and an API key's owner approves it.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.RestoreRequest true "Either time or snapshot (an ID), and either name or in_place. from is node or s3; the node, memory and CPUs are the first one's if left out. Another node needs snapshots in S3"
// @Success 202 {object} DatabaseChange
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/restore [post]
func (h *Handler) RestoreDatabase(c *fiber.Ctx) error {
	req, ok, err := h.restoreRequest(c)
	if !ok {
		return err
	}
	d := pathDatabase(c)
	if req.InPlace && middleware.GetPrincipal(c).Unconfirmed {
		return middleware.AskConfirm(c, "this puts the database "+d.Name+" back to how it was at an earlier moment; what it has now is kept until the restore is confirmed")
	}
	db, op, err := h.databases.Restore(context.Background(), d, req, createdBy(c))
	if refused := (*managed.PreflightError)(nil); errors.As(err, &refused) {
		return c.Status(409).JSON(fiber.Map{"error": refused.Error(), "checks": refused.Checks})
	}
	return databaseChanged(c, db, op, err)
}

// ConfirmDatabaseRestore godoc
// @Summary Keep what a restore in place brought back
// @Description Deletes the data from before it, for good, in the background. After going back from a restore that no snapshot could be taken of, it deletes the data that was restored. In a browser session it asks to confirm first (/me/confirm), and an API key's owner approves it.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 202 {object} DatabaseChange
// @Failure 409 {object} interface{}
// @Router /databases/{name}/restore/confirm [post]
func (h *Handler) ConfirmDatabaseRestore(c *fiber.Ctx) error {
	d := pathDatabase(c)
	return h.endRestore(c, h.databases.ConfirmRestore, "this deletes the data that the restore of "+d.Name+" replaced, for good")
}

// UndoDatabaseRestore godoc
// @Summary Go back to the data from before a restore in place
// @Description In the background, for a few seconds without connections. What was written since the restore isn't in it: a snapshot of that is taken first, and without one the data stays on the node. In a browser session it asks to confirm first (/me/confirm), and an API key's owner approves it.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 202 {object} DatabaseChange
// @Failure 409 {object} interface{}
// @Router /databases/{name}/restore/undo [post]
func (h *Handler) UndoDatabaseRestore(c *fiber.Ctx) error {
	d := pathDatabase(c)
	return h.endRestore(c, h.databases.UndoRestore, "this puts the database "+d.Name+" back to the data from before its restore")
}

func (h *Handler) endRestore(c *fiber.Ctx, end func(*database.ManagedDatabase, string) (*database.ManagedDatabase, *database.ManagedOperation, error), reason string) error {
	d := pathDatabase(c)
	// Before asking for a confirmation of nothing
	if d.Retired() == nil {
		return databaseChanged(c, nil, nil, database.ErrNoRestore)
	}
	if middleware.GetPrincipal(c).Unconfirmed {
		return middleware.AskConfirm(c, reason)
	}
	db, op, err := end(d, createdBy(c))
	return databaseChanged(c, db, op, err)
}
