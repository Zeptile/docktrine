package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/alerts"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
	"github.com/gofiber/fiber/v2"
)

// SetAlerts gives the handlers what delivers alerts.
func (h *Handler) SetAlerts(d *alerts.Deliverer) { h.alerts = d }

// AlertKind is a kind of alert a channel can ask for.
type AlertKind struct {
	Kind        string `json:"kind"`
	Description string `json:"description"`
}

// alertKinds is every kind there is, for choosing between them. A new kind
// goes here: TestEveryAlertKindCanBeChosen.
var alertKinds = []AlertKind{
	{deploy.AlertReplicaDown, "A replica fails its checks, or its node is lost"},
	{deploy.AlertReplicasShort, "An environment has fewer healthy replicas than it wants"},
	{deploy.AlertReplaceFailed, "A lost replica couldn't be replaced"},
	{deploy.AlertImageCVE, "An image has a critical or exploited vulnerability with a fix"},
	{gateway.AlertCertExpiry, "A certificate is about to expire"},
	{gateway.AlertCertMissing, "A hostname has no certificate"},
	{gateway.AlertInstance, "The load balancer is unreachable or refused its config"},
	{gateway.AlertRoutesPending, "Routes have waited too long to load"},
	{gateway.AlertPortTaken, "Something else holds a route's port on the gateway"},
	{gateway.AlertFirewall, "A route's port isn't open in the gateway's firewall"},
	{gateway.AlertWAFBlocks, "The web application firewall blocks more than usual on a route"},
	{gateway.AlertWAFClient, "One client sets the web application firewall off on many routes"},
	{gateway.AlertWAFSuggestion, "The web application firewall refuses what looks like an app's own requests"},
	{hub.AlertMember, "A node on the private network is down"},
	{hub.AlertHub, "The gateway's WireGuard agent isn't working"},
	{hub.AlertDNS, "The private network's DNS doesn't answer devices"},
	{hub.AlertDevice, "A device's key expires soon, or has"},
	{database.AlertNodeUnreachable, "A node's Docker doesn't answer"},
	{database.AlertNodeSecurity, "A node, or the machine Docktrine runs on, has a serious security problem"},
	{database.AlertContainerLooser, "A container runs with more than it was deployed with"},
	{database.AlertBackupFailed, "An environment's latest backup failed, or isn't in every place it should be in"},
	{database.AlertBackupLate, "An environment's daily backup wasn't taken"},
	{database.AlertDatabaseSnapshot, "A managed database's snapshot failed, or is overdue"},
	{database.AlertDatabaseArchive, "A managed database's log isn't archived, or was filling the disk"},
	{database.AlertDatabaseReplica, "A managed database's replica stopped, is behind, or has to be built again"},
	{database.AlertDatabaseDown, "A managed database doesn't answer"},
	{database.AlertDatabaseDisk, "The disk of a managed database is full within days"},
	{database.AlertDatabaseConnections, "Most of a managed database's connections are taken"},
	{database.AlertDatabaseFence, "The old primary of a managed database that was replaced by force isn't known to be stopped"},
	{database.AlertNewAdmin, "Someone became an admin, or can manage everyone's access"},
	{database.AlertNewGrant, "A user, a team or a role was given more access"},
	{database.AlertNewKey, "An API key was made, renewed or opened to more addresses"},
	{database.AlertFactorRemoved, "Someone's second factor was removed or reset, or isn't required any more"},
	{database.AlertKeyExpiry, "An API key expires soon, or has"},
	{database.AlertKeyNoOwner, "An API key has no owner, and can do everything"},
	{database.AlertSignIn, "Repeated failed sign-ins from one address, or for one user"},
	{database.AlertAuditChain, "The audit log was changed outside Docktrine"},
	{database.AlertDocktrineUpdate, "Docktrine is about to be updated, was updated, or the update failed"},
	{database.AlertHeartbeat, "The heartbeat doesn't reach its monitor"},
	{database.AlertChannelFailing, "Another channel can't be reached"},
}

// AlertChannelView is a channel as its managers see it: which secrets it
// has, never their values.
type AlertChannelView struct {
	database.AlertChannel
	// The names of its secrets
	SecretsSet []string `json:"secrets_set"`
	// Messages don't get through
	Failing      bool               `json:"failing"`
	LastDelivery *AlertDeliveryView `json:"last_delivery,omitempty"`
}

// AlertDeliveryView is one message to a channel.
type AlertDeliveryView struct {
	database.AlertDelivery
	// What it was about
	Title string `json:"title"`
}

// AlertChannelList is GET /alerts/channels's answer.
type AlertChannelList struct {
	Channels []AlertChannelView `json:"channels"`
	// The kinds a channel can choose from
	Kinds []AlertKind `json:"kinds"`
}

// AlertChannelBody is a channel to add, or what to change in one: fields
// left out stay as they are.
type AlertChannelBody struct {
	Name *string `json:"name,omitempty"`
	// Add only: webhook or email
	Type string `json:"type,omitempty"`
	// A webhook has format: json (the default, signed), discord, slack or
	// ntfy; it can't change. An email channel has host, port, security
	// (starttls, the default; tls; none), from, to (addresses separated by
	// commas) and username. An empty value removes one
	Settings map[string]string `json:"settings,omitempty"`
	// Never returned. A webhook has url, token (ntfy's access token) and
	// signing_key (json; made here when left out); an email channel has
	// password. An empty value removes one, and an empty signing_key makes
	// a new one
	Secrets map[string]string `json:"secrets,omitempty"`
	// Empty: all of them
	Kinds *[]string `json:"kinds,omitempty"`
	// info, warning or critical
	MinSeverity *string `json:"min_severity,omitempty"`
	Enabled     *bool   `json:"enabled,omitempty"`
}

// AlertChannelSaved is a channel that was added or changed.
type AlertChannelSaved struct {
	AlertChannelView
	// Secrets Docktrine made, shown this once
	NewSecrets map[string]string `json:"new_secrets,omitempty"`
}

func (h *Handler) deliveryView(d database.AlertDelivery) (AlertDeliveryView, error) {
	changes, err := h.db.AlertDeliveryChanges(d.ID)
	return AlertDeliveryView{AlertDelivery: d, Title: alerts.Title(d.Kind, changes)}, err
}

func (h *Handler) channelView(c database.AlertChannel, failing map[int64]database.AlertDelivery) (AlertChannelView, error) {
	v := AlertChannelView{AlertChannel: c, SecretsSet: []string{}}
	// Unreadable ones count as none: they have to be saved again
	if secrets, err := h.alerts.Secrets(c); err == nil {
		v.SecretsSet = slices.AppendSeq(v.SecretsSet, maps.Keys(secrets))
		slices.Sort(v.SecretsSet)
	}
	_, v.Failing = failing[c.ID]
	last, err := h.db.ListAlertDeliveries(c.ID, 1)
	if err == nil && len(last) > 0 {
		var d AlertDeliveryView
		d, err = h.deliveryView(last[0])
		v.LastDelivery = &d
	}
	return v, err
}

// alertChannel finds the channel in the path, and names it in the audit
// log. Nil means the answer is already written.
func (h *Handler) alertChannel(c *fiber.Ctx) (*database.AlertChannel, error) {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil {
		return nil, c.Status(400).JSON(fiber.Map{"error": "invalid channel ID"})
	}
	ch, err := h.db.GetAlertChannel(id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, c.Status(404).JSON(fiber.Map{"error": "no such channel"})
	}
	if err != nil {
		return nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditTarget(c, "channel:"+ch.Name)
	return ch, nil
}

// ListAlertChannels godoc
// @Summary Where alerts are sent
// @Description Each channel with its settings, its filter, the names of its secrets (never their values; a webhook's host is where its url points), whether messages get through, and the last one. kinds are the kinds of alert a channel can choose from. Needs alerts.manage.
// @Tags alerts
// @Produce json
// @Success 200 {object} AlertChannelList
// @Router /alerts/channels [get]
func (h *Handler) ListAlertChannels(c *fiber.Ctx) error {
	list, err := h.db.ListAlertChannels()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	failing, err := h.alerts.Failing()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := AlertChannelList{Channels: []AlertChannelView{}, Kinds: alertKinds}
	for _, ch := range list {
		v, err := h.channelView(ch, failing)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		out.Channels = append(out.Channels, v)
	}
	return c.JSON(out)
}

// AddAlertChannel godoc
// @Summary Add a channel
// @Description An email channel: name, type email, settings host, port (587, or 465 with tls), security (starttls or tls; none only without a password), from, to and username, and secrets.password. A webhook: name, type webhook, settings.format (json, discord, slack or ntfy) and secrets.url. The json format is signed with secrets.signing_key; when it's left out one is made and returned in new_secrets, this once. It's told of what happens from now on, not of alerts already open: test it with POST /alerts/channels/{id}/test. Needs alerts.manage.
// @Tags alerts
// @Accept json
// @Produce json
// @Param body body AlertChannelBody true "The channel"
// @Success 201 {object} AlertChannelSaved
// @Router /alerts/channels [post]
func (h *Handler) AddAlertChannel(c *fiber.Ctx) error {
	b, err := readChannelBody(c)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	return h.saveChannel(c, &database.AlertChannel{Type: b.Type, Settings: b.Settings, Enabled: true}, b)
}

// UpdateAlertChannel godoc
// @Summary Change a channel
// @Description Only the fields given change; its type and format can't. Turning it off drops what it hasn't been sent; any other change retries that at once. A url on another server needs the token again, and another mail server or port the password. An empty signing_key makes a new one, returned in new_secrets this once. Unless only its name changes, where it went until now gets a last message. A sensitive action. Needs alerts.manage.
// @Tags alerts
// @Accept json
// @Produce json
// @Param id path int true "Channel ID"
// @Param body body AlertChannelBody true "What to change"
// @Success 200 {object} AlertChannelSaved
// @Router /alerts/channels/{id} [patch]
func (h *Handler) UpdateAlertChannel(c *fiber.Ctx) error {
	ch, err := h.alertChannel(c)
	if ch == nil {
		return err
	}
	b, err := readChannelBody(c)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if b.Type != "" && b.Type != ch.Type || b.Settings["format"] != "" && b.Settings["format"] != ch.Settings["format"] {
		return c.Status(400).JSON(fiber.Map{"error": "a channel's type and format can't change: add another channel"})
	}
	return h.saveChannel(c, ch, b)
}

func readChannelBody(c *fiber.Ctx) (*AlertChannelBody, error) {
	var b AlertChannelBody
	dec := json.NewDecoder(strings.NewReader(string(c.Body())))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return nil, errors.New("invalid body: " + err.Error())
	}
	return &b, nil
}

// saveChannel applies b to a channel, a new one when it has no ID.
func (h *Handler) saveChannel(c *fiber.Ctx, ch *database.AlertChannel, b *AlertChannelBody) error {
	was := *ch
	bad := func(err error) error { return c.Status(400).JSON(fiber.Map{"error": err.Error()}) }
	if ch.Settings == nil {
		ch.Settings = map[string]string{}
	}
	if b.Name != nil {
		ch.Name = strings.TrimSpace(*b.Name)
	}
	if err := alerts.CheckName(ch.Name); err != nil {
		return bad(err)
	}
	if b.Kinds != nil {
		for _, k := range *b.Kinds {
			if !slices.ContainsFunc(alertKinds, func(a AlertKind) bool { return a.Kind == k }) {
				return bad(errors.New("unknown kind of alert " + strconv.Quote(k) + ": GET /api/alerts/channels lists them"))
			}
		}
		ch.Kinds = slices.Compact(slices.Sorted(slices.Values(*b.Kinds)))
	}
	if b.MinSeverity != nil {
		if ch.MinSeverity = *b.MinSeverity; !slices.Contains([]string{database.AlertInfo, database.AlertWarning, database.AlertCritical}, ch.MinSeverity) {
			return bad(errors.New("min_severity is info, warning or critical"))
		}
	}
	if b.Enabled != nil {
		ch.Enabled = *b.Enabled
	}

	// Unreadable secrets are replaced: Prepare asks for what's needed
	saved, _ := h.alerts.Secrets(*ch)
	before := ch.Settings
	ch.Settings = maps.Clone(before)
	maps.Copy(ch.Settings, b.Settings)
	secrets, err := alerts.MergeSecrets(ch.Type, before, ch.Settings, saved, b.Secrets)
	if err != nil {
		return bad(err)
	}
	made, err := alerts.Prepare(ch.Type, ch.Settings, secrets)
	if err != nil {
		return bad(err)
	}
	if ch.Secrets, err = alerts.EncryptSecrets(h.box.Encrypt, secrets); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	status := 200
	if ch.ID == 0 {
		status = 201
		middleware.AuditTarget(c, "channel:"+ch.Name)
		err = h.db.CreateAlertChannel(ch)
	} else {
		err = h.db.UpdateAlertChannel(ch)
	}
	switch {
	case errors.Is(err, database.ErrAlertChannelExists):
		return c.Status(409).JSON(fiber.Map{"error": "there's already a channel named " + ch.Name})
	case errors.Is(err, sql.ErrNoRows):
		return c.Status(404).JSON(fiber.Map{"error": "no such channel"})
	case err != nil:
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "name", ch.Name)
	middleware.AuditDetail(c, "settings", ch.Settings)
	middleware.AuditDetail(c, "kinds", ch.Kinds)
	middleware.AuditDetail(c, "min_severity", ch.MinSeverity)
	middleware.AuditDetail(c, "enabled", ch.Enabled)
	if len(b.Secrets) > 0 {
		middleware.AuditDetail(c, "secrets_changed", slices.Sorted(maps.Keys(b.Secrets)))
	}

	h.tellChanged(c, was, *ch, len(b.Secrets) > 0)

	failing, err := h.alerts.Failing()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	v, err := h.channelView(*ch, failing)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(status).JSON(AlertChannelSaved{AlertChannelView: v, NewSecrets: made})
}

// tellChanged sends a last message to where a channel went, when a change
// means it may hear less from now on, or nothing.
func (h *Handler) tellChanged(c *fiber.Ctx, was, is database.AlertChannel, secrets bool) {
	if was.ID == 0 || !was.Enabled {
		return
	}
	what := ""
	switch {
	case !is.Enabled:
		what = "turned this channel off: no more alerts come here."
	case secrets || !maps.Equal(was.Settings, is.Settings):
		what = "changed where or how this channel sends alerts. They may not come here any more."
	case !slices.Equal(was.Kinds, is.Kinds) || was.MinSeverity != is.MinSeverity:
		what = "changed which alerts this channel sends."
	default:
		return
	}
	h.alerts.Farewell(was, middleware.GetPrincipal(c).Name()+" "+what)
}

// RemoveAlertChannel godoc
// @Summary Remove a channel
// @Description With its deliveries and what it hasn't been sent. It gets a last message, unless it's off. A sensitive action. Needs alerts.manage.
// @Tags alerts
// @Param id path int true "Channel ID"
// @Success 204
// @Router /alerts/channels/{id} [delete]
func (h *Handler) RemoveAlertChannel(c *fiber.Ctx) error {
	ch, err := h.alertChannel(c)
	if ch == nil {
		return err
	}
	if err := h.db.DeleteAlertChannel(ch.ID); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if ch.Enabled {
		h.alerts.Farewell(*ch, middleware.GetPrincipal(c).Name()+" removed this channel: no more alerts come here.")
	}
	return c.SendStatus(204)
}

// TestAlertChannel godoc
// @Summary Send a channel a test message
// @Description Sends it now, also to a channel that's off, and waits for the answer (15 seconds at most). Returns the delivery: status sent (last_error then names addresses the mail server refused), or failed with last_error. It isn't tried again. One that gets through also retries what the channel is still owed. Needs alerts.manage.
// @Tags alerts
// @Produce json
// @Param id path int true "Channel ID"
// @Success 200 {object} AlertDeliveryView
// @Router /alerts/channels/{id}/test [post]
func (h *Handler) TestAlertChannel(c *fiber.Ctx) error {
	ch, err := h.alertChannel(c)
	if ch == nil {
		return err
	}
	d, err := h.alerts.Test(c.UserContext(), *ch)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "result", d.Status)
	return c.JSON(AlertDeliveryView{AlertDelivery: *d, Title: alerts.Title(d.Kind, nil)})
}

// ListAlertDeliveries godoc
// @Summary A channel's recent messages
// @Description Newest first: what each was about, its status (pending, sent, failed: given up on, cancelled: the channel was turned off), attempts, the last error and when the next attempt is. Kept for 30 days. Needs alerts.manage.
// @Tags alerts
// @Produce json
// @Param id path int true "Channel ID"
// @Param limit query int false "How many: 20 if left out, 100 at most"
// @Success 200 {array} AlertDeliveryView
// @Router /alerts/channels/{id}/deliveries [get]
func (h *Handler) ListAlertDeliveries(c *fiber.Ctx) error {
	ch, err := h.alertChannel(c)
	if ch == nil {
		return err
	}
	list, err := h.db.ListAlertDeliveries(ch.ID, min(max(c.QueryInt("limit", 20), 1), 100))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := []AlertDeliveryView{}
	for _, d := range list {
		v, err := h.deliveryView(d)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		out = append(out, v)
	}
	return c.JSON(out)
}
