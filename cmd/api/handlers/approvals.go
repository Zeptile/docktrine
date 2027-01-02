package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/importer"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/gofiber/fiber/v2"
)

// approvalStatus is all the key itself learns.
type approvalStatus struct {
	ID string `json:"id"`
	// waiting, approved, denied, used or expired
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expires_at"`
}

type approvalView struct {
	approvalStatus
	// The name of the key that asks, and from which address it did
	Key  string `json:"key"`
	From string `json:"from"`
	// What it does, in words, and why that's sensitive
	Title  string `json:"title"`
	Reason string `json:"reason"`
	// The request itself. The body is gone once it was used or denied
	Method    string          `json:"method"`
	Path      string          `json:"path"`
	Body      json.RawMessage `json:"body" swaggertype:"object"`
	CreatedAt time.Time       `json:"created_at"`
}

const noApproval = "No such request. It may have lapsed, or it's for someone else to approve: sign in as the API key's owner"

// GetApproval godoc
// @Summary Get a request that waits for approval
// @Description A sensitive request made with an API key answers 403 with approval: {id, url, expires_at}, and does nothing. The key's owner sees here what it would do, and the key only whether it's approved. Then the same request goes through, once.
// @Tags keys
// @Produce json
// @Param id path string true "Approval ID"
// @Success 200 {object} approvalView
// @Failure 404 {object} interface{}
// @Router /approvals/{id} [get]
func (h *Handler) GetApproval(c *fiber.Ctx) error {
	a, err := h.db.GetApproval(c.Params("id"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	p := middleware.GetPrincipal(c)
	status := func() approvalStatus { return approvalStatus{ID: a.ID, Status: a.Status, ExpiresAt: a.ExpiresAt} }
	if a != nil && p.Key != nil && p.Key.ID == a.KeyID {
		return c.JSON(status())
	}
	// Nor to an admin viewing as the owner: a request can hold secret values
	if a == nil || p.Key != nil || p.User == nil || p.User.ID != a.OwnerID || p.ViewAs != nil {
		return c.Status(404).JSON(fiber.Map{"error": noApproval})
	}
	v := approvalView{approvalStatus: status(), Key: a.KeyName, From: a.IP, Title: h.approvalTitle(a), Reason: a.Reason,
		Method: a.Method, Path: a.URL, CreatedAt: a.CreatedAt}
	if a.Body != "" {
		v.Body = json.RawMessage(a.Body)
	}
	return c.JSON(v)
}

// ApproveRequest godoc
// @Summary Approve a request made with one of your API keys
// @Description Only from the key's owner's browser session, which confirms first (/me/confirm). It then goes through once, unchanged, until it lapses 10 minutes after it was made.
// @Tags keys
// @Produce json
// @Param id path string true "Approval ID"
// @Success 200 {object} approvalStatus
// @Failure 403 {object} interface{}
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /approvals/{id}/approve [post]
func (h *Handler) ApproveRequest(c *fiber.Ctx) error { return h.decide(c, true) }

// DenyRequest godoc
// @Summary Deny a request made with one of your API keys
// @Description The same request can't be asked for again until it would have lapsed.
// @Tags keys
// @Produce json
// @Param id path string true "Approval ID"
// @Success 200 {object} approvalStatus
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /approvals/{id}/deny [post]
func (h *Handler) DenyRequest(c *fiber.Ctx) error { return h.decide(c, false) }

func (h *Handler) decide(c *fiber.Ctx, approve bool) error {
	p, ok, err := browserSession(c)
	if !ok {
		return err
	}
	a, err := h.db.GetApproval(c.Params("id"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if a == nil || a.OwnerID != p.User.ID {
		return c.Status(404).JSON(fiber.Map{"error": noApproval})
	}
	if approve && p.Unconfirmed {
		return middleware.AskConfirm(c, "")
	}
	middleware.AuditTarget(c, "key:"+a.KeyName)
	if a.Action != "" {
		middleware.AuditDetail(c, "for", a.Action)
	}
	err = h.db.DecideApproval(a.ID, p.User.ID, approve)
	if errors.Is(err, database.ErrApprovalGone) {
		return c.Status(409).JSON(fiber.Map{"error": "This request doesn't wait for approval any more"})
	}
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if a, err = h.db.GetApproval(a.ID); err != nil || a == nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to read the approval"})
	}
	return c.JSON(approvalStatus{ID: a.ID, Status: a.Status, ExpiresAt: a.ExpiresAt})
}

// approvalTitle says what a request does. The page shows the request itself
// under it, so this can leave things out, but it must not get them wrong:
// the body is read the way its handler does.
func (h *Handler) approvalTitle(a *database.Approval) string {
	path, rawQuery, _ := strings.Cut(a.URL, "?")
	query, _ := url.ParseQuery(rawQuery)
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i := range parts {
		if s, err := url.PathUnescape(parts[i]); err == nil {
			parts[i] = s
		}
	}
	// parts[0] is "api"
	part := func(i int) string {
		if i < len(parts) {
			return parts[i]
		}
		return "?"
	}
	id, _ := strconv.ParseInt(part(2), 10, 64)
	read := func(into any) { json.Unmarshal([]byte(a.Body), into) }
	gone := a.Body == ""
	on := ""
	if s := query.Get("server"); s != "" {
		on = " on " + s
	}
	env := part(2) + "/" + part(3)

	switch a.Action {
	case "user.invite":
		var b userRequest
		read(&b)
		if b.Role != "" {
			b.Grants = append(b.Grants, database.NewGrant{Role: b.Role, Scope: "*"})
		}
		if gone {
			return "Invite someone"
		}
		return "Invite " + b.Username + grantsText(b.Grants)
	case "user.reset_password":
		return "Reset the password of " + h.userName(id)
	case "user.reinstate":
		return "Reinstate " + h.userName(id)
	case "grant.add":
		who := h.userName(id)
		if part(1) == "teams" {
			who = "the team " + h.teamName(id)
		}
		var b database.NewGrant
		read(&b)
		if gone {
			return "Give " + who + " access"
		}
		return "Give " + who + " the role " + grantText(b)
	case "team.member_add":
		var b struct {
			UserID int64 `json:"user_id"`
		}
		read(&b)
		if gone {
			return "Add someone to the team " + h.teamName(id)
		}
		return "Add " + h.userName(b.UserID) + " to the team " + h.teamName(id)
	case "role.update":
		title := fmt.Sprintf("Change the role #%d", id)
		if r, err := h.db.GetRole(id); err == nil && r != nil {
			title = "Change the role " + r.Name
			var b roleRequest
			read(&b)
			if added, _ := diffPermissions(r.Permissions, access.Expand(b.Permissions)); len(added) > 0 && !gone {
				names := make([]string, len(added))
				for i, p := range added {
					names[i] = string(p)
				}
				title += " to also allow " + strings.Join(names, ", ")
			}
		}
		return title
	case "key.create":
		var b apiKeyRequest
		read(&b)
		title := strings.TrimSpace("Make an API key " + b.Name)
		if b.Unattended != nil && *b.Unattended {
			title += " that never asks for approval"
		}
		return title
	case "key.update":
		name := fmt.Sprintf("#%d", id)
		if k, err := h.db.GetAPIKey(id); err == nil && k != nil {
			name = k.Name
		}
		var b apiKeyChange
		read(&b)
		changes := []string{}
		if b.Owner != nil {
			changes = append(changes, "give it to "+*b.Owner)
		}
		if b.ExpiresInDays != nil && *b.ExpiresInDays == 0 {
			changes = append(changes, "it never expires")
		} else if b.ExpiresInDays != nil {
			changes = append(changes, fmt.Sprintf("it lasts %d days from now", *b.ExpiresInDays))
		}
		if b.AllowedAddresses != nil {
			changes = append(changes, "it works from "+addressesText(*b.AllowedAddresses))
		}
		if b.Unattended != nil && *b.Unattended {
			changes = append(changes, "it never asks for approval")
		}
		title := "Change the API key " + name
		if len(changes) > 0 {
			title += ": " + strings.Join(changes, ", ")
		}
		return title
	case "alert.channel_update", "alert.channel_remove":
		name := "#" + part(3)
		id, _ := strconv.ParseInt(part(3), 10, 64)
		if ch, err := h.db.GetAlertChannel(id); err == nil {
			name = ch.Name
		}
		if a.Action == "alert.channel_remove" {
			return "Remove the alert channel " + name
		}
		var b AlertChannelBody
		read(&b)
		if b.Enabled != nil && !*b.Enabled {
			return "Turn off the alert channel " + name
		}
		return "Change the alert channel " + name
	case "storage.destination_add":
		var b DestinationBody
		read(&b)
		if gone {
			return "Add a destination for backups"
		}
		if b.Kind == database.DestinationNode {
			return "Add the destination " + b.Name + ", on the disk of " + b.Node
		}
		where := ""
		if b.Address != nil {
			where = ", at " + *b.Address
		}
		return "Add the destination " + b.Name + where
	case "storage.destination_update":
		return "Change the destination " + part(3)
	case "storage.destination_remove":
		return "Remove the destination " + part(3) + ". Backups that are only there can't be restored any more"
	case "storage.backup_places":
		var b BackupPlacesBody
		read(&b)
		if gone || b.Places == nil {
			return "Change where backups go"
		}
		return "Send every app's backups to " + strings.Join(placeNames(*b.Places), ", ")
	case "alert.heartbeat_set":
		return "Change the heartbeat"
	case "alert.heartbeat_off":
		return "Turn the heartbeat off"
	case "shell.container_open":
		return "Open a shell in the container " + part(2) + on
	case "database.console_open":
		return "Open a console, as the superuser, in the database " + part(2)
	case "database.destroy":
		if query.Get("delete_data") == "true" {
			return "Destroy the database " + part(2) + " and delete its data, for good"
		}
		return "Destroy the database " + part(2) + ", keeping its data"
	case "container.create":
		var b struct {
			Image string `json:"image"`
		}
		read(&b)
		if gone {
			return "Create a container" + on
		}
		return "Create a container from " + b.Image + on
	case "import.apply":
		var b importer.ApplyRequest
		read(&b)
		n := 0
		for _, item := range b.Items {
			if item.Mode == importer.ModeRedeploy {
				n++
			}
		}
		if gone {
			return "Import from Portainer and deploy again"
		}
		return fmt.Sprintf("Import %d from Portainer, and deploy %d of them again", len(b.Items), n)
	case "env.deploy":
		var spec manifest.Spec
		read(&spec)
		if gone {
			return "Deploy an app"
		}
		title := "Deploy " + spec.App + "/" + spec.Environment
		if nodes := slices.Compact(append([]string{spec.Node}, spec.Nodes...)); nodes[0] != "" {
			title += " on " + strings.Join(nodes, ", ")
		}
		return title
	case "env.rollback":
		return "Roll back " + env
	case "env.update":
		return "Update " + env
	case "env.quarantine_lift":
		var b LiftRequest
		read(&b)
		switch b.How {
		case liftDeploy:
			return "Lift the quarantine of " + env + " and deploy it again"
		case liftResume:
			return "Lift the quarantine of " + env + " and let the same containers go on"
		}
		return "Lift the quarantine of " + env
	case "env.scale":
		var b struct {
			Replicas int `json:"replicas"`
		}
		read(&b)
		if gone {
			return "Scale " + env
		}
		return fmt.Sprintf("Scale %s to %d", env, b.Replicas)
	case "backup.restore":
		var b struct {
			Node string `json:"node"`
		}
		read(&b)
		on := ""
		if b.Node != "" {
			on = " on " + b.Node
		}
		return "Restore backup #" + part(5) + " of " + env + on + ", and deploy it again"
	}
	return a.Method + " " + path
}

func grantText(g database.NewGrant) string {
	if g.Scope == "*" {
		return g.Role + " everywhere"
	}
	return g.Role + " on " + g.Scope
}

func grantsText(grants []database.NewGrant) string {
	if len(grants) == 0 {
		return ""
	}
	texts := make([]string, len(grants))
	for i, g := range grants {
		texts[i] = grantText(g)
	}
	return " as " + strings.Join(texts, ", ")
}

func (h *Handler) userName(id int64) string {
	if u, err := h.db.GetUser(id); err == nil && u != nil {
		return u.Username
	}
	return fmt.Sprintf("user #%d", id)
}

func (h *Handler) teamName(id int64) string {
	if t, err := h.db.GetTeam(id); err == nil && t != nil {
		return t.Name
	}
	return fmt.Sprintf("#%d", id)
}
