package handlers

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

// userView is a user as the access pages show them.
type userView struct {
	*database.User
	// Grants made to the user directly (team grants are in Access)
	Grants []database.GrantRecord `json:"grants"`
	Teams  []int64                `json:"teams"`
	// Effective access: direct and team grants
	Access *access.Set `json:"access"`
	// The broadest built-in role held everywhere, "custom" or "none"
	Summary string `json:"summary"`
	Keys    int    `json:"keys"`
}

type invitedUser struct {
	*userView
	// InviteToken goes in the link the new user opens: /#/invite/<token>
	InviteToken string `json:"invite_token"`
}

func idParam(c *fiber.Ctx, name, what string) (int64, error) {
	id, err := strconv.ParseInt(c.Params(name), 10, 64)
	if err != nil || id < 1 {
		return 0, c.Status(400).JSON(fiber.Map{"error": "invalid " + what + " id"})
	}
	return id, nil
}

// accessError answers a failed access change with the right status.
func accessError(c *fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, database.ErrLastAdmin), errors.Is(err, database.ErrUsernameTaken),
		errors.Is(err, database.ErrRoleNameTaken), errors.Is(err, database.ErrTeamNameTaken),
		errors.Is(err, database.ErrGrantExists), errors.Is(err, database.ErrRoleInUse),
		errors.Is(err, database.ErrBuiltinRole):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, database.ErrUnknownTeam), errors.Is(err, database.ErrUnknownUser):
		return c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(400).JSON(fiber.Map{"error": err.Error()})
}

func (h *Handler) userViews() ([]userView, error) {
	users, err := h.db.ListUsers()
	if err != nil {
		return nil, err
	}
	sets, err := h.db.AllUserAccess()
	if err != nil {
		return nil, err
	}
	teams, err := h.db.UserTeams()
	if err != nil {
		return nil, err
	}
	grants, err := h.db.ListGrants()
	if err != nil {
		return nil, err
	}
	keys, err := h.db.ListAPIKeys(nil)
	if err != nil {
		return nil, err
	}
	direct := map[int64][]database.GrantRecord{}
	for _, g := range grants {
		if g.UserID != nil {
			direct[*g.UserID] = append(direct[*g.UserID], g)
		}
	}
	keyCount := map[int64]int{}
	for _, k := range keys {
		if k.UserID != nil {
			keyCount[*k.UserID]++
		}
	}
	out := make([]userView, len(users))
	for i := range users {
		u := &users[i]
		set := sets[u.ID]
		if set == nil {
			set = &access.Set{Grants: []access.Grant{}}
		}
		out[i] = userView{
			User: u, Grants: direct[u.ID], Teams: teams[u.ID], Access: set,
			Summary: set.Summary(), Keys: keyCount[u.ID],
		}
		if out[i].Grants == nil {
			out[i].Grants = []database.GrantRecord{}
		}
		if out[i].Teams == nil {
			out[i].Teams = []int64{}
		}
	}
	return out, nil
}

func (h *Handler) userView(id int64) (*userView, error) {
	views, err := h.userViews()
	if err != nil {
		return nil, err
	}
	for i := range views {
		if views[i].ID == id {
			return &views[i], nil
		}
	}
	return nil, nil
}

// ListUsers godoc
// @Summary List users
// @Description With their grants, teams and effective access
// @Tags users
// @Produce json
// @Success 200 {array} userView
// @Router /users [get]
func (h *Handler) ListUsers(c *fiber.Ctx) error {
	views, err := h.userViews()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(views)
}

// GetUser godoc
// @Summary Get a user
// @Tags users
// @Produce json
// @Param id path int true "User id"
// @Success 200 {object} userView
// @Router /users/{id} [get]
func (h *Handler) GetUser(c *fiber.Ctx) error {
	id, err := idParam(c, "id", "user")
	if id == 0 {
		return err
	}
	v, err := h.userView(id)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if v == nil {
		return c.Status(404).JSON(fiber.Map{"error": "user not found"})
	}
	return c.JSON(v)
}

type userRequest struct {
	Username    string              `json:"username"`
	DisplayName string              `json:"display_name"`
	Grants      []database.NewGrant `json:"grants"`
	Teams       []int64             `json:"teams"`
	// Shorthand for one grant of this role everywhere
	Role string `json:"role,omitempty"`
}

// CreateUser godoc
// @Summary Invite a user
// @Description Creates the user with their grants and teams, and returns an invite token, valid for 7 days, for choosing a password
// @Tags users
// @Accept json
// @Produce json
// @Param body body userRequest true "New user"
// @Success 201 {object} invitedUser
// @Router /users [post]
func (h *Handler) CreateUser(c *fiber.Ctx) error {
	var body userRequest
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if body.Role != "" {
		body.Grants = append(body.Grants, database.NewGrant{Role: body.Role, Scope: "*"})
	}
	middleware.AuditTarget(c, "user:"+body.Username)
	middleware.AuditDetail(c, "grants", body.Grants)
	middleware.AuditDetail(c, "teams", body.Teams)
	u, token, err := h.db.CreateUser(body.Username, body.DisplayName, body.Grants, body.Teams, createdBy(c))
	if err != nil {
		return accessError(c, err)
	}
	logger.Info(fmt.Sprintf("User %s invited by %s", u.Username, createdBy(c)))
	v, err := h.userView(u.ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(201).JSON(invitedUser{userView: v, InviteToken: token})
}

// loadUser fetches the user in the path and names it as the audit target.
func (h *Handler) loadUser(c *fiber.Ctx) (*database.User, error) {
	id, err := idParam(c, "id", "user")
	if id == 0 {
		return nil, err
	}
	u, err := h.db.GetUser(id)
	if err != nil {
		return nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if u == nil {
		return nil, c.Status(404).JSON(fiber.Map{"error": "user not found"})
	}
	middleware.AuditTarget(c, "user:"+u.Username)
	return u, nil
}

func (h *Handler) respondUser(c *fiber.Ctx, id int64) error {
	v, err := h.userView(id)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if v == nil {
		return c.Status(404).JSON(fiber.Map{"error": "user not found"})
	}
	return c.JSON(v)
}

// UpdateUser godoc
// @Summary Change a user's display name
// @Tags users
// @Accept json
// @Produce json
// @Param id path int true "User id"
// @Success 200 {object} userView
// @Router /users/{id} [patch]
func (h *Handler) UpdateUser(c *fiber.Ctx) error {
	u, err := h.loadUser(c)
	if u == nil {
		return err
	}
	var body struct {
		DisplayName string `json:"display_name"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.AuditDetail(c, "display_name", map[string]string{"from": u.DisplayName, "to": body.DisplayName})
	if _, err := h.db.UpdateUser(u.ID, body.DisplayName); err != nil {
		return accessError(c, err)
	}
	return h.respondUser(c, u.ID)
}

// ResetUser godoc
// @Summary Reset a user's password
// @Description Signs them out and returns a new invite token for choosing a password. Their second factor stays: docktrine-api reset-2fa on the server removes it.
// @Tags users
// @Produce json
// @Param id path int true "User id"
// @Success 200 {object} invitedUser
// @Router /users/{id}/reset [post]
func (h *Handler) ResetUser(c *fiber.Ctx) error {
	u, err := h.loadUser(c)
	if u == nil {
		return err
	}
	token, err := h.db.ResetUserPassword(u.ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	logger.Info(fmt.Sprintf("Password of %s reset by %s", u.Username, createdBy(c)))
	v, err := h.userView(u.ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(invitedUser{userView: v, InviteToken: token})
}

// SuspendUser godoc
// @Summary Suspend a user
// @Description Signs them out and refuses their sign-ins and API keys until reinstated. Grants, teams and history are kept.
// @Tags users
// @Accept json
// @Produce json
// @Param id path int true "User id"
// @Success 200 {object} userView
// @Router /users/{id}/suspend [post]
func (h *Handler) SuspendUser(c *fiber.Ctx) error {
	u, err := h.loadUser(c)
	if u == nil {
		return err
	}
	var body struct {
		Reason string `json:"reason"`
	}
	c.BodyParser(&body)
	if me := middleware.GetPrincipal(c).UserID(); me != nil && *me == u.ID {
		return c.Status(409).JSON(fiber.Map{"error": database.ErrSuspendSelf.Error()})
	}
	if body.Reason != "" {
		middleware.AuditDetail(c, "reason", body.Reason)
	}
	if _, err := h.db.SuspendUser(u.ID, createdBy(c), body.Reason); err != nil {
		return accessError(c, err)
	}
	logger.Info(fmt.Sprintf("%s suspended by %s", u.Username, createdBy(c)))
	return h.respondUser(c, u.ID)
}

// ReinstateUser godoc
// @Summary Reinstate a suspended user
// @Tags users
// @Produce json
// @Param id path int true "User id"
// @Success 200 {object} userView
// @Router /users/{id}/reinstate [post]
func (h *Handler) ReinstateUser(c *fiber.Ctx) error {
	u, err := h.loadUser(c)
	if u == nil {
		return err
	}
	if _, err := h.db.ReinstateUser(u.ID); err != nil {
		return accessError(c, err)
	}
	logger.Info(fmt.Sprintf("%s reinstated by %s", u.Username, createdBy(c)))
	return h.respondUser(c, u.ID)
}

// DeleteUser godoc
// @Summary Remove a user
// @Description Their sessions, grants, API keys and devices go with them. Deploy history and the audit log keep their name.
// @Tags users
// @Param id path int true "User id"
// @Success 204
// @Router /users/{id} [delete]
func (h *Handler) DeleteUser(c *fiber.Ctx) error {
	u, err := h.loadUser(c)
	if u == nil {
		return err
	}
	if _, err := h.db.DeleteUser(u.ID); err != nil {
		return accessError(c, err)
	}
	// Their devices went with them: the gateway drops their peers
	h.pushNetwork()
	logger.Info(fmt.Sprintf("User %s removed by %s", u.Username, createdBy(c)))
	return c.SendStatus(204)
}

// AddUserGrant godoc
// @Summary Grant a role to a user
// @Description Scope is "*", "server:<name>", "app:<name>" or "env:<app>/<env>"
// @Tags users
// @Accept json
// @Produce json
// @Param id path int true "User id"
// @Param body body database.NewGrant true "Role and scope"
// @Success 201 {object} database.GrantRecord
// @Router /users/{id}/grants [post]
func (h *Handler) AddUserGrant(c *fiber.Ctx) error {
	u, err := h.loadUser(c)
	if u == nil {
		return err
	}
	return h.addGrant(c, &u.ID, nil)
}

func (h *Handler) addGrant(c *fiber.Ctx, userID, teamID *int64) error {
	var body database.NewGrant
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.AuditDetail(c, "role", body.Role)
	middleware.AuditDetail(c, "scope", body.Scope)
	g, err := h.db.AddGrant(userID, teamID, body, createdBy(c))
	if err != nil {
		return accessError(c, err)
	}
	return c.Status(201).JSON(g)
}

// DeleteGrant godoc
// @Summary Remove a grant
// @Description From a user or a team
// @Tags users
// @Param id path int true "Grant id"
// @Success 204
// @Router /grants/{id} [delete]
func (h *Handler) DeleteGrant(c *fiber.Ctx) error {
	id, err := idParam(c, "id", "grant")
	if id == 0 {
		return err
	}
	if g, _ := h.db.GetGrant(id); g != nil {
		middleware.AuditDetail(c, "role", g.Role)
		middleware.AuditDetail(c, "scope", g.Scope.String())
		if g.UserID != nil {
			if u, _ := h.db.GetUser(*g.UserID); u != nil {
				middleware.AuditTarget(c, "user:"+u.Username)
			}
		} else if g.TeamID != nil {
			if t, _ := h.db.GetTeam(*g.TeamID); t != nil {
				middleware.AuditTarget(c, "team:"+t.Name)
			}
		}
	}
	g, err := h.db.DeleteGrant(id)
	if err != nil {
		return accessError(c, err)
	}
	if g == nil {
		return c.Status(404).JSON(fiber.Map{"error": "grant not found"})
	}
	return c.SendStatus(204)
}

// Teams

type teamView struct {
	*database.Team
	Grants []database.GrantRecord `json:"grants"`
}

func (h *Handler) teamViews() ([]teamView, error) {
	teams, err := h.db.ListTeams()
	if err != nil {
		return nil, err
	}
	grants, err := h.db.ListGrants()
	if err != nil {
		return nil, err
	}
	byTeam := map[int64][]database.GrantRecord{}
	for _, g := range grants {
		if g.TeamID != nil {
			byTeam[*g.TeamID] = append(byTeam[*g.TeamID], g)
		}
	}
	out := make([]teamView, len(teams))
	for i := range teams {
		out[i] = teamView{Team: &teams[i], Grants: byTeam[teams[i].ID]}
		if out[i].Grants == nil {
			out[i].Grants = []database.GrantRecord{}
		}
	}
	return out, nil
}

func (h *Handler) respondTeam(c *fiber.Ctx, id int64, status int) error {
	views, err := h.teamViews()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	for i := range views {
		if views[i].ID == id {
			return c.Status(status).JSON(views[i])
		}
	}
	return c.Status(404).JSON(fiber.Map{"error": "team not found"})
}

func (h *Handler) loadTeam(c *fiber.Ctx) (*database.Team, error) {
	id, err := idParam(c, "id", "team")
	if id == 0 {
		return nil, err
	}
	t, err := h.db.GetTeam(id)
	if err != nil {
		return nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if t == nil {
		return nil, c.Status(404).JSON(fiber.Map{"error": "team not found"})
	}
	middleware.AuditTarget(c, "team:"+t.Name)
	return t, nil
}

// ListTeams godoc
// @Summary List teams
// @Tags teams
// @Produce json
// @Success 200 {array} teamView
// @Router /teams [get]
func (h *Handler) ListTeams(c *fiber.Ctx) error {
	views, err := h.teamViews()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(views)
}

type teamRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// CreateTeam godoc
// @Summary Create a team
// @Tags teams
// @Accept json
// @Produce json
// @Param body body teamRequest true "Team"
// @Success 201 {object} teamView
// @Router /teams [post]
func (h *Handler) CreateTeam(c *fiber.Ctx) error {
	var body teamRequest
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.AuditTarget(c, "team:"+body.Name)
	t, err := h.db.CreateTeam(body.Name, body.Description)
	if err != nil {
		return accessError(c, err)
	}
	return h.respondTeam(c, t.ID, 201)
}

// UpdateTeam godoc
// @Summary Rename a team or change its description
// @Tags teams
// @Accept json
// @Produce json
// @Param id path int true "Team id"
// @Success 200 {object} teamView
// @Router /teams/{id} [patch]
func (h *Handler) UpdateTeam(c *fiber.Ctx) error {
	t, err := h.loadTeam(c)
	if t == nil {
		return err
	}
	var body teamRequest
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if body.Name != t.Name {
		middleware.AuditDetail(c, "renamed_to", body.Name)
	}
	if _, err := h.db.UpdateTeam(t.ID, body.Name, body.Description); err != nil {
		return accessError(c, err)
	}
	return h.respondTeam(c, t.ID, 200)
}

// DeleteTeam godoc
// @Summary Delete a team
// @Description Members lose what the team's grants gave them
// @Tags teams
// @Param id path int true "Team id"
// @Success 204
// @Router /teams/{id} [delete]
func (h *Handler) DeleteTeam(c *fiber.Ctx) error {
	t, err := h.loadTeam(c)
	if t == nil {
		return err
	}
	if _, err := h.db.DeleteTeam(t.ID); err != nil {
		return accessError(c, err)
	}
	return c.SendStatus(204)
}

// AddTeamMember godoc
// @Summary Add a user to a team
// @Tags teams
// @Accept json
// @Produce json
// @Param id path int true "Team id"
// @Success 200 {object} teamView
// @Router /teams/{id}/members [post]
func (h *Handler) AddTeamMember(c *fiber.Ctx) error {
	t, err := h.loadTeam(c)
	if t == nil {
		return err
	}
	var body struct {
		UserID int64 `json:"user_id"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if u, _ := h.db.GetUser(body.UserID); u != nil {
		middleware.AuditDetail(c, "user", u.Username)
	}
	if err := h.db.AddTeamMember(t.ID, body.UserID, createdBy(c)); err != nil {
		return accessError(c, err)
	}
	return h.respondTeam(c, t.ID, 200)
}

// RemoveTeamMember godoc
// @Summary Remove a user from a team
// @Tags teams
// @Param id path int true "Team id"
// @Param user path int true "User id"
// @Success 200 {object} teamView
// @Router /teams/{id}/members/{user} [delete]
func (h *Handler) RemoveTeamMember(c *fiber.Ctx) error {
	t, err := h.loadTeam(c)
	if t == nil {
		return err
	}
	userID, err := idParam(c, "user", "user")
	if userID == 0 {
		return err
	}
	if u, _ := h.db.GetUser(userID); u != nil {
		middleware.AuditDetail(c, "user", u.Username)
	}
	found, err := h.db.RemoveTeamMember(t.ID, userID)
	if err != nil {
		return accessError(c, err)
	}
	if !found {
		return c.Status(404).JSON(fiber.Map{"error": "not a member of this team"})
	}
	return h.respondTeam(c, t.ID, 200)
}

// AddTeamGrant godoc
// @Summary Grant a role to a team
// @Description Every member gets it. Scope is "*", "server:<name>", "app:<name>" or "env:<app>/<env>"
// @Tags teams
// @Accept json
// @Produce json
// @Param id path int true "Team id"
// @Param body body database.NewGrant true "Role and scope"
// @Success 201 {object} database.GrantRecord
// @Router /teams/{id}/grants [post]
func (h *Handler) AddTeamGrant(c *fiber.Ctx) error {
	t, err := h.loadTeam(c)
	if t == nil {
		return err
	}
	return h.addGrant(c, nil, &t.ID)
}

// Roles

// ListPermissions godoc
// @Summary List permissions
// @Description Every permission a role can bundle
// @Tags roles
// @Produce json
// @Success 200 {array} access.Info
// @Router /permissions [get]
func (h *Handler) ListPermissions(c *fiber.Ctx) error {
	return c.JSON(access.Catalog)
}

// ListRoles godoc
// @Summary List roles
// @Description Built-in and custom roles with their permissions
// @Tags roles
// @Produce json
// @Success 200 {array} database.Role
// @Router /roles [get]
func (h *Handler) ListRoles(c *fiber.Ctx) error {
	roles, err := h.db.ListRoles()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(roles)
}

type roleRequest struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Permissions []access.Permission `json:"permissions"`
}

// CreateRole godoc
// @Summary Create a custom role
// @Tags roles
// @Accept json
// @Produce json
// @Param body body roleRequest true "Role"
// @Success 201 {object} database.Role
// @Router /roles [post]
func (h *Handler) CreateRole(c *fiber.Ctx) error {
	var body roleRequest
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.AuditTarget(c, "role:"+body.Name)
	middleware.AuditDetail(c, "permissions", body.Permissions)
	r, err := h.db.CreateRole(body.Name, body.Description, body.Permissions)
	if err != nil {
		return accessError(c, err)
	}
	return c.Status(201).JSON(r)
}

func (h *Handler) loadRole(c *fiber.Ctx) (*database.Role, error) {
	id, err := idParam(c, "id", "role")
	if id == 0 {
		return nil, err
	}
	r, err := h.db.GetRole(id)
	if err != nil {
		return nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if r == nil {
		return nil, c.Status(404).JSON(fiber.Map{"error": "role not found"})
	}
	middleware.AuditTarget(c, "role:"+r.Name)
	return r, nil
}

// UpdateRole godoc
// @Summary Change a custom role
// @Description Everyone holding it gains or loses permissions at once
// @Tags roles
// @Accept json
// @Produce json
// @Param id path int true "Role id"
// @Param body body roleRequest true "Role"
// @Success 200 {object} database.Role
// @Router /roles/{id} [put]
func (h *Handler) UpdateRole(c *fiber.Ctx) error {
	r, err := h.loadRole(c)
	if r == nil {
		return err
	}
	var body roleRequest
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	added, removed := diffPermissions(r.Permissions, access.Expand(body.Permissions))
	middleware.AuditDetail(c, "added", added)
	middleware.AuditDetail(c, "removed", removed)
	if body.Name != r.Name {
		middleware.AuditDetail(c, "renamed_to", body.Name)
	}
	updated, err := h.db.UpdateRole(r.ID, body.Name, body.Description, body.Permissions, createdBy(c))
	if err != nil {
		return accessError(c, err)
	}
	return c.JSON(updated)
}

func diffPermissions(before, after []access.Permission) (added, removed []access.Permission) {
	had := map[access.Permission]bool{}
	for _, p := range before {
		had[p] = true
	}
	has := map[access.Permission]bool{}
	for _, p := range after {
		has[p] = true
		if !had[p] {
			added = append(added, p)
		}
	}
	for _, p := range before {
		if !has[p] {
			removed = append(removed, p)
		}
	}
	return added, removed
}

// DeleteRole godoc
// @Summary Delete a custom role
// @Description Refused while the role is granted
// @Tags roles
// @Param id path int true "Role id"
// @Success 204
// @Router /roles/{id} [delete]
func (h *Handler) DeleteRole(c *fiber.Ctx) error {
	r, err := h.loadRole(c)
	if r == nil {
		return err
	}
	if err := h.db.DeleteRole(r.ID); err != nil {
		return accessError(c, err)
	}
	return c.SendStatus(204)
}
