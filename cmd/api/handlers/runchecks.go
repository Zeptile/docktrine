package handlers

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/runchecks"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
	"github.com/gofiber/fiber/v2"
)

// Checks of what runs on the nodes, against what Docktrine deployed: read
// and judged by internal/deploy. A container that's looser than its
// deployment raises an alert. One that Docktrine didn't start is only
// listed, until someone accepts it.

const (
	checkContainersEvery = 15 * time.Minute
	checkContainersAfter = 3 * time.Minute
)

type containerChecks struct {
	// One change to the alerts at a time
	mu sync.Mutex
	// Checks a node; for tests
	check func(context.Context, *database.Server) *runchecks.Report
}

// SetContainerCheck replaces what checks a node's containers, for tests.
func (h *Handler) SetContainerCheck(check func(context.Context, *database.Server) *runchecks.Report) {
	h.running.check = check
}

// StartContainerChecks checks what runs on every node, every quarter hour.
func (h *Handler) StartContainerChecks(ctx context.Context) {
	go func() {
		t := time.NewTimer(checkContainersAfter)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if err := h.CheckContainers(ctx); err != nil {
				logger.Error(err, "Alerts: checking what runs on the nodes")
			}
			t.Reset(checkContainersEvery)
		}
	}()
}

// CheckContainers checks what runs on every node, and updates the alerts.
func (h *Handler) CheckContainers(ctx context.Context) error {
	servers, err := h.db.GetServers()
	if err != nil {
		return err
	}
	reports := make([]*runchecks.Report, len(servers))
	var wg sync.WaitGroup
	for i := range servers {
		wg.Go(func() { reports[i] = h.checkContainersOn(ctx, &servers[i]) })
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return h.alertContainers(reports, true)
}

func (h *Handler) checkContainersOn(ctx context.Context, server *database.Server) *runchecks.Report {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	if h.running.check != nil {
		return h.running.check(ctx, server)
	}
	return h.deployer.CheckContainers(ctx, server, hub.IsGateway(server))
}

// alertContainers opens and resolves the alerts of the nodes that were
// checked, one for each environment on each. Those of a node that couldn't be
// read, or whose containers aren't known any more, stay. all says that there
// are no other nodes, so that the alerts of removed ones go.
func (h *Handler) alertContainers(reports []*runchecks.Report, all bool) error {
	h.running.mu.Lock()
	defer h.running.mu.Unlock()
	open, err := h.openSubjects(database.AlertContainerLooser)
	if err != nil {
		return err
	}
	keep := []string{}
	checked := map[string]*runchecks.Report{}
	for _, r := range reports {
		checked[r.Node] = r
		loose, order := map[string][]runchecks.Container{}, []string{}
		for _, c := range r.Containers {
			if c.Status != runchecks.Looser {
				continue
			}
			subject := r.Node + " " + c.App + "/" + c.Env
			if loose[subject] == nil {
				order = append(order, subject)
			}
			loose[subject] = append(loose[subject], c)
		}
		for _, subject := range order {
			keep = append(keep, subject)
			severity, message := looserAlert(r.Node, loose[subject])
			if err := h.db.OpenAlert(database.AlertContainerLooser, subject, severity, message); err != nil {
				return err
			}
		}
	}
	for subject := range open {
		node, name := looserSubject(subject)
		r := checked[node]
		if r == nil && !all || r != nil && (r.Error != "" || slices.ContainsFunc(r.Containers, func(c runchecks.Container) bool {
			return c.Status == runchecks.Unknown && c.App+"/"+c.Env == name
		})) {
			keep = append(keep, subject)
		}
	}
	return h.db.ResolveAlerts(database.AlertContainerLooser, keep)
}

// looserSubject splits an alert's subject in the node and the environment,
// as app/environment.
func looserSubject(subject string) (node, env string) {
	i := max(strings.LastIndex(subject, " "), 0)
	return subject[:i], strings.TrimSpace(subject[i:])
}

func looserAlert(node string, list []runchecks.Container) (severity, message string) {
	severity = database.AlertWarning
	what := []string{}
	for _, c := range list {
		what = append(what, c.Name+" "+strings.Join(c.More, ", "))
		if slices.ContainsFunc(c.More, func(m string) bool {
			return slices.Contains(c.Reaches, m) || strings.HasPrefix(m, "can write to the node's ")
		}) {
			severity = database.AlertCritical
		}
	}
	return severity, fmt.Sprintf("On %s, %s/%s runs with more than it was deployed with: %s. %s", node, list[0].App, list[0].Env, strings.Join(what, "; "), list[0].Fix)
}

// checkNamed checks the containers of the node in the path; nil when it has
// answered already.
func (h *Handler) checkNamed(c *fiber.Ctx) (*database.Server, *runchecks.Report, error) {
	server, err := h.db.GetServerByName(c.Params("name"))
	if err != nil {
		return nil, nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return nil, nil, c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	r := h.checkContainersOn(c.UserContext(), server)
	if err := h.alertContainers([]*runchecks.Report{r}, false); err != nil {
		return nil, nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return server, r, nil
}

// ContainerChecks godoc
// @Summary Check what runs on a node
// @Description Compares every running container with what Docktrine deployed, and lists those there's something to say about. status is looser (more says what it has that its deployment didn't give it; it raises the alert container-looser), foreign (Docktrine didn't start it, and it reaches the node: privileged, the Docker socket, the node's paths, devices or namespaces, as reaches says) or unknown (an app's, deployed before Docktrine recorded this; its next deploy does), which never means fine. accepted is on a foreign one that someone accepted, with the reason. running counts all running containers. error says why the node couldn't be read, and then nothing is known. Docktrine also does this every 15 minutes, for the alert.
// @Tags nodes
// @Produce json
// @Param name path string true "Node name"
// @Success 200 {object} runchecks.Report
// @Router /nodes/{name}/container-checks [get]
func (h *Handler) ContainerChecks(c *fiber.Ctx) error {
	_, r, err := h.checkNamed(c)
	if r == nil {
		return err
	}
	return c.JSON(r)
}

// AcceptContainerRequest accepts a container that Docktrine didn't start.
type AcceptContainerRequest struct {
	Container string `json:"container"`
	Reason    string `json:"reason"`
}

// AcceptContainer godoc
// @Summary Accept a container that reaches the node
// @Description For one that container-checks lists as foreign, by its name. It's still listed, with the reason and who gave it. It holds for that name, that image (any version) and the ways to the node it has now: with a new one it has to be accepted again. Accepting again replaces the reason. One that's looser than its deployment can't be accepted: it's deployed again.
// @Tags nodes
// @Accept json
// @Produce json
// @Param name path string true "Node name"
// @Param body body AcceptContainerRequest true "{\"container\": \"portainer\", \"reason\": \"We manage the node with it\"}"
// @Success 201 {object} runchecks.Container
// @Router /nodes/{name}/container-checks/accept [post]
func (h *Handler) AcceptContainer(c *fiber.Ctx) error {
	var req AcceptContainerRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	name, reason := strings.TrimPrefix(strings.TrimSpace(req.Container), "/"), strings.TrimSpace(req.Reason)
	switch {
	case name == "":
		return c.Status(400).JSON(fiber.Map{"error": "name the container (container)"})
	case reason == "":
		return c.Status(400).JSON(fiber.Map{"error": "say why it may reach the node (reason)"})
	case len(reason) > maxReason:
		return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("the reason is %d characters at most", maxReason)})
	}
	middleware.AuditDetail(c, "container", name)
	middleware.AuditDetail(c, "reason", reason)
	server, r, err := h.checkNamed(c)
	if r == nil {
		return err
	}
	if r.Error != "" {
		return c.Status(502).JSON(fiber.Map{"error": fmt.Sprintf("%s's containers can't be read: %s", server.Name, r.Error)})
	}
	i := slices.IndexFunc(r.Containers, func(x runchecks.Container) bool { return x.Name == name })
	if i < 0 {
		return c.Status(404).JSON(fiber.Map{"error": fmt.Sprintf("there's nothing to accept: no container %s on %s that Docktrine didn't start and that reaches the node", name, server.Name)})
	}
	found := r.Containers[i]
	if found.Status != runchecks.Foreign {
		return c.Status(409).JSON(fiber.Map{"error": fmt.Sprintf("%s is %s/%s's: deploy that again instead of accepting it", name, found.App, found.Env)})
	}
	found.Accepted = &runchecks.Acceptance{Container: name, Image: found.Image, Reaches: found.Reaches, Reason: reason, By: createdBy(c), At: time.Now().UTC()}
	middleware.AuditDetail(c, "image", found.Image)
	middleware.AuditDetail(c, "reaches", strings.Join(found.Reaches, "; "))
	if err := h.db.AcceptContainer(server, found.Accepted); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(201).JSON(found)
}

// UnacceptContainer godoc
// @Summary Withdraw a container's acceptance
// @Description Nothing happens to the container. It works also when that's gone.
// @Tags nodes
// @Param name path string true "Node name"
// @Param container path string true "The container's name"
// @Success 204
// @Router /nodes/{name}/container-checks/accept/{container} [delete]
func (h *Handler) UnacceptContainer(c *fiber.Ctx) error {
	server, err := h.db.GetServerByName(c.Params("name"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	name := c.Params("container")
	middleware.AuditDetail(c, "container", name)
	there, err := h.db.UnacceptContainer(server, name)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if !there {
		return c.Status(404).JSON(fiber.Map{"error": fmt.Sprintf("%s isn't accepted on %s", cmp.Or(name, "that container"), server.Name)})
	}
	return c.SendStatus(204)
}
