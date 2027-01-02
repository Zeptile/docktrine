package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/storage"
	"github.com/Zeptile/docktrine/internal/storage/destinations"
	"github.com/gofiber/fiber/v2"
)

// Destination is a place where backups are kept. Its keys are never returned.
type Destination struct {
	Name string `json:"name"`
	// s3 or node
	Kind string `json:"kind"`
	// checking, ok, or failing: then message says why, and nothing there can
	// be restored
	State     string     `json:"state"`
	Message   string     `json:"message,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	// Of outside S3
	Address   string `json:"address,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Folder    string `json:"folder,omitempty"`
	Region    string `json:"region,omitempty"`
	PrivateCA bool   `json:"private_ca,omitempty"`
	// Of a node's disk
	Node string `json:"node,omitempty"`
	Path string `json:"path,omitempty"`
	// What trying it has shown
	Provides json.RawMessage `json:"provides" swaggertype:"object"`
	database.DestinationUse
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// DestinationBody is a destination to add, or what to change in one: fields
// left out stay as they are.
type DestinationBody struct {
	// Add only
	Name string `json:"name,omitempty"`
	// Add only: s3 (the default) or node
	Kind string `json:"kind,omitempty"`
	// https://s3.example.com, without the bucket
	Address *string `json:"address,omitempty"`
	Bucket  *string `json:"bucket,omitempty"`
	// docktrine when left out
	Folder *string `json:"folder,omitempty"`
	// us-east-1 when left out
	Region *string `json:"region,omitempty"`
	// PEM, for storage with a private certificate; empty for the public ones
	CACert *string `json:"ca_cert,omitempty"`
	// Changed together, and never returned
	AccessKey *string `json:"access_key,omitempty"`
	SecretKey *string `json:"secret_key,omitempty"`
	// The node whose disk it is, and a directory there. Without one it's
	// /var/lib/docktrine/storage, which is made; another has to exist
	Node string `json:"node,omitempty"`
	Path string `json:"path,omitempty"`
}

// BackupPlacesBody is where backups go. destination is a destination's name,
// or own-node for each app's own node.
type BackupPlacesBody struct {
	Places *[]database.BackupPlace `json:"places"`
	// An environment's only: every day at this time, 15:04 in UTC; empty for
	// only before deploys
	DailyAt *string `json:"daily_at,omitempty"`
}

// What everyone should know as long as there is no recovery kit
const destinationKeyNote = "What is sent to destinations is encrypted with a key that only this Docktrine has, in its data directory. Keep a copy of that directory elsewhere too: without it the backups there can't be read"

func (h *Handler) destinationView(d *database.StorageDestination) (*Destination, error) {
	use, err := h.db.DestinationUse(d)
	if err != nil {
		return nil, err
	}
	v := &Destination{Name: d.Name, Kind: d.Kind, State: d.State, Message: d.Message, CheckedAt: d.CheckedAt, Provides: d.Provides,
		DestinationUse: *use, CreatedBy: d.CreatedBy, CreatedAt: d.CreatedAt}
	if d.Kind == database.DestinationS3 {
		var at storage.S3Place
		if err := json.Unmarshal(d.Settings, &at); err != nil {
			return nil, fmt.Errorf("the settings of %s can't be read: %w", d.Name, err)
		}
		v.Address, v.Bucket, v.Folder, v.Region, v.PrivateCA = at.Endpoint, at.Bucket, at.Prefix, at.Region, at.CACert != ""
	}
	v.Node, v.Path = h.deployer.DestinationNode(d)
	return v, nil
}

// destinationError answers with what went wrong with a destination.
func destinationError(c *fiber.Ctx, err error) error {
	var typed *destinations.InvalidError
	status := 409
	if errors.As(err, &typed) {
		status = 400
	} else if errors.Is(err, database.ErrNoDestination) {
		status = 404
	}
	return c.Status(status).JSON(fiber.Map{"error": err.Error()})
}

func (h *Handler) destinationParam(c *fiber.Ctx) (*database.StorageDestination, error) {
	name, err := url.PathUnescape(c.Params("name"))
	if err != nil {
		return nil, database.ErrNoDestination
	}
	return h.db.GetStorageDestination(name)
}

// ListDestinations godoc
// @Summary List the destinations of backups
// @Description The places besides each app's own node where backups are kept: whether each works and when it was tried, what it can do, what goes there, and how many backups it has (only_here: that are in no other place). places is where backups go unless an app says otherwise; own-node is each app's own node. Keys are never returned.
// @Tags storage
// @Produce json
// @Success 200 {object} interface{}
// @Router /storage/destinations [get]
func (h *Handler) ListDestinations(c *fiber.Ctx) error {
	all, err := h.db.ListStorageDestinations()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	views := []*Destination{}
	for _, d := range all {
		v, err := h.destinationView(d)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		views = append(views, v)
	}
	places, err := h.defaultPlaces()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	answer := fiber.Map{"destinations": views, "places": places}
	if len(views) > 0 {
		answer["note"] = destinationKeyNote
	}
	return c.JSON(answer)
}

func (h *Handler) defaultPlaces() ([]database.BackupPlace, error) {
	places, err := h.db.DefaultBackupPlaces()
	if err != nil {
		return nil, err
	}
	return h.deployer.PlacesNamed(places)
}

// AddDestination godoc
// @Summary Add a destination for backups
// @Description Add outside S3 (kind s3), or a node's disk (kind node), which also takes servers.manage on that node. It's tried first, by writing, reading and deleting a small object; when that fails nothing is saved. Nothing goes there yet: set that with /storage/backups/places, or for one app.
// @Tags storage
// @Accept json
// @Produce json
// @Param body body DestinationBody true "The destination"
// @Success 201 {object} Destination
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /storage/destinations [post]
func (h *Handler) AddDestination(c *fiber.Ctx) error {
	var b DestinationBody
	if err := c.BodyParser(&b); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.AuditTarget(c, "destination:"+b.Name)
	var d *database.StorageDestination
	var err error
	switch b.Kind {
	case "", database.DestinationS3:
		str := func(s *string) string {
			if s == nil {
				return ""
			}
			return *s
		}
		place := storage.S3Place{Endpoint: str(b.Address), Bucket: str(b.Bucket), Prefix: str(b.Folder), Region: str(b.Region), CACert: str(b.CACert)}
		middleware.AuditDetail(c, "where", place.Endpoint+"/"+place.Bucket)
		d, err = h.deployer.AddS3(c.UserContext(), b.Name, place, storage.S3Keys{AccessKey: str(b.AccessKey), SecretKey: str(b.SecretKey)}, createdBy(c))
	case database.DestinationNode:
		if b.Node == "" {
			return c.Status(400).JSON(fiber.Map{"error": "say on which node"})
		}
		server, resolveErr := h.db.ResolveServer(b.Node)
		if resolveErr != nil {
			return c.Status(400).JSON(fiber.Map{"error": resolveErr.Error()})
		}
		// It writes to a directory of that node
		if on := (access.Resource{Server: server.Name}); !middleware.GetPrincipal(c).Can(access.ServersManage, on) {
			return forbidden(c, access.ServersManage, on)
		}
		middleware.AuditDetail(c, "where", server.Name+" "+b.Path)
		d, err = h.deployer.AddNodeDisk(c.UserContext(), b.Name, server, b.Path, createdBy(c))
	default:
		return c.Status(400).JSON(fiber.Map{"error": "kind is s3 or node"})
	}
	if err != nil {
		return destinationError(c, err)
	}
	logger.Info("Added the destination " + d.Name)
	v, err := h.destinationView(d)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(201).JSON(v)
}

// UpdateDestination godoc
// @Summary Change a destination
// @Description Change the keys of outside S3, or where its bucket is now. What's left out stays. Another address needs both keys again. It's tried first, and when it has backups, they have to be in the new place already: otherwise nothing is saved. A node's disk can't be changed.
// @Tags storage
// @Accept json
// @Produce json
// @Param name path string true "Destination"
// @Param body body DestinationBody true "What to change"
// @Success 200 {object} Destination
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /storage/destinations/{name} [patch]
func (h *Handler) UpdateDestination(c *fiber.Ctx) error {
	d, err := h.destinationParam(c)
	if err != nil {
		return destinationError(c, err)
	}
	var b DestinationBody
	if err := c.BodyParser(&b); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if b.Name != "" && b.Name != d.Name || b.Kind != "" && b.Kind != d.Kind || b.Node != "" || b.Path != "" {
		return c.Status(400).JSON(fiber.Map{"error": "the name, the kind and a node's directory can't be changed: add another destination"})
	}
	if b.AccessKey != nil || b.SecretKey != nil {
		middleware.AuditDetail(c, "secrets_changed", []string{"keys"})
	}
	d, err = h.deployer.ChangeS3(c.UserContext(), d, destinations.S3Change{Endpoint: b.Address, Bucket: b.Bucket, Prefix: b.Folder, Region: b.Region,
		CACert: b.CACert, AccessKey: b.AccessKey, SecretKey: b.SecretKey})
	if err != nil {
		return destinationError(c, err)
	}
	v, err := h.destinationView(d)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "where", v.Address+"/"+v.Bucket)
	return c.JSON(v)
}

// CheckDestination godoc
// @Summary Try a destination now
// @Description Write, read and delete a small object there, and answer with the destination as it is then: state ok, or failing with why in message. Docktrine does this once a day, and every 10 minutes while one fails.
// @Tags storage
// @Produce json
// @Param name path string true "Destination"
// @Success 200 {object} Destination
// @Router /storage/destinations/{name}/check [post]
func (h *Handler) CheckDestination(c *fiber.Ctx) error {
	d, err := h.destinationParam(c)
	if err != nil {
		return destinationError(c, err)
	}
	if err := h.deployer.CheckDestination(c.UserContext(), d); err != nil && d.State != database.DestinationFailing {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "result", d.State)
	v, err := h.destinationView(d)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(v)
}

// RemoveDestination godoc
// @Summary Remove a destination
// @Description Forget a destination and its keys. What is stored there stays, and can't be restored with Docktrine any more: backups that are in no other place (only_here) leave the lists. Refused while backups go there.
// @Tags storage
// @Produce json
// @Param name path string true "Destination"
// @Success 200 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /storage/destinations/{name} [delete]
func (h *Handler) RemoveDestination(c *fiber.Ctx) error {
	d, err := h.destinationParam(c)
	if err != nil {
		return destinationError(c, err)
	}
	if err := h.deployer.RemoveDestination(d); err != nil {
		return destinationError(c, err)
	}
	logger.Info("Removed the destination " + d.Name)
	return c.JSON(fiber.Map{"message": d.Name + " is removed. What is stored there is still there"})
}

// SetDefaultBackupPlaces godoc
// @Summary Set where backups go
// @Description Where each new backup goes, unless its app says otherwise: to all of these. destination is a destination's name, or own-node for each app's own node. keep and keep_days are how many stay there (0: as many as the app says) and for how many days all do. What is in other places already stays.
// @Tags storage
// @Accept json
// @Produce json
// @Param body body BackupPlacesBody true "The places"
// @Success 200 {object} interface{}
// @Failure 400 {object} interface{}
// @Router /storage/backups/places [put]
func (h *Handler) SetDefaultBackupPlaces(c *fiber.Ctx) error {
	var b BackupPlacesBody
	if err := c.BodyParser(&b); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if b.DailyAt != nil {
		return c.Status(400).JSON(fiber.Map{"error": "a time for every day is set for each app"})
	}
	if b.Places == nil || len(*b.Places) == 0 {
		return c.Status(400).JSON(fiber.Map{"error": "backups have to go somewhere: own-node is each app's own node"})
	}
	places, err := h.deployer.PlacesByName(*b.Places)
	if err == nil {
		err = h.db.SetDefaultBackupPlaces(places)
	}
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "places", placeNames(*b.Places))
	named, err := h.defaultPlaces()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{"places": named})
}

func placeNames(places []database.BackupPlace) []string {
	names := []string{}
	for _, p := range places {
		names = append(names, p.Destination)
	}
	return names
}

// ListBackupStates godoc
// @Summary How every app's backups are doing
// @Description For each environment that has backups or a volume: where its backups are, the newest that can be restored, the newest that still can when its node is lost (newest_off_node), and what is wrong, in sentences (warnings). state is the worst of it: failed, late (the daily one wasn't taken), none, only-on-node (no copy off its node), running or ok; destroyed for an environment that is gone. A stack from Git is only here once it has a backup or a daily time, and previews aren't. Only the environments you can see. places is where backups go unless an app says otherwise.
// @Tags storage
// @Produce json
// @Success 200 {object} interface{}
// @Router /storage/backups [get]
func (h *Handler) ListBackupStates(c *fiber.Ctx) error {
	all, err := h.deployer.BackupStates(time.Now())
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	p := middleware.GetPrincipal(c)
	seen := all[:0]
	for _, s := range all {
		if p.Can(access.AppsView, access.Resource{App: s.App, Env: s.Environment, Server: s.Node}) {
			seen = append(seen, s)
		}
	}
	places, err := h.defaultPlaces()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{"apps": seen, "places": places})
}

// SetBackupPlaces godoc
// @Summary Set where and when an app is backed up
// @Description places: each new backup goes to all of these instead of where everyone's go; an empty list follows everyone's again. destination is a destination's name, or own-node for the app's own node. daily_at: also back up every day at this time (15:04 in UTC), which stops the app meanwhile; empty for only before deploys. What's left out stays. Answers with how its backups are doing then.
// @Tags backups
// @Accept json
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param body body BackupPlacesBody true "Where and when"
// @Success 200 {object} deploy.BackupState
// @Failure 400 {object} interface{}
// @Router /apps/{app}/{env}/backups/places [put]
func (h *Handler) SetBackupPlaces(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	var b BackupPlacesBody
	if err := c.BodyParser(&b); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if b.Places == nil && b.DailyAt == nil {
		return c.Status(400).JSON(fiber.Map{"error": "give places, daily_at or both"})
	}
	if b.DailyAt != nil && *b.DailyAt != "" && env.Replicated() {
		return c.Status(400).JSON(fiber.Map{"error": "an app with several replicas keeps no data to back up"})
	}
	change := database.BackupPlanChange{DailyAt: b.DailyAt}
	if b.Places != nil {
		places, err := h.deployer.PlacesByName(*b.Places)
		if err != nil {
			return c.Status(400).JSON(fiber.Map{"error": err.Error()})
		}
		change.Places = &places
		middleware.AuditDetail(c, "places", placeNames(*b.Places))
	}
	if b.DailyAt != nil {
		middleware.AuditDetail(c, "daily_at", *b.DailyAt)
	}
	if err := h.db.ChangeBackupPlan(env.ID, change); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	state, err := h.deployer.BackupState(env.App, env.Name, time.Now())
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(state)
}

// destinationNames are those that an app's backups can go to.
func (h *Handler) destinationNames() ([]string, error) {
	all, err := h.db.ListStorageDestinations()
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, d := range all {
		names = append(names, d.Name)
	}
	slices.Sort(names)
	return names, nil
}
