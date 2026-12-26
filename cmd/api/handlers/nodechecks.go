package handlers

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/nodechecks"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
	"github.com/gofiber/fiber/v2"
)

// Checks of the nodes and of the machine Docktrine runs on: read by
// internal/deploy, judged by internal/nodechecks. The serious ones raise an
// alert, which a check asked for by hand updates too.

const (
	checkNodesEvery = time.Hour
	// Docktrine replaces some of its own containers as it starts
	checkNodesAfter = 2 * time.Minute
	checkTimeout    = 90 * time.Second

	// What an alert calls the gateway when it isn't a node. The check's ID
	// comes after it, and has no spaces
	gatewaySubject = "the gateway"
)

type nodeChecks struct {
	// One change to the alerts at a time
	mu sync.Mutex
	// Read a machine; for tests
	readNode    func(context.Context, *database.Server) nodechecks.Facts
	readGateway func(ctx context.Context, server *database.Server, port string) *nodechecks.Gateway
}

// SetCheckReaders replaces what reads the machines, for tests.
func (h *Handler) SetCheckReaders(node func(context.Context, *database.Server) nodechecks.Facts, gateway func(context.Context, *database.Server, string) *nodechecks.Gateway) {
	h.checks.readNode, h.checks.readGateway = node, gateway
}

// StartNodeChecks checks every node and the gateway each hour.
func (h *Handler) StartNodeChecks(ctx context.Context) {
	go func() {
		t := time.NewTimer(checkNodesAfter)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if err := h.CheckNodes(ctx); err != nil {
				logger.Error(err, "Alerts: checking the nodes")
			}
			t.Reset(checkNodesEvery)
		}
	}()
}

// CheckNodes checks every node and the gateway, and updates the alerts.
func (h *Handler) CheckNodes(ctx context.Context) error {
	servers, err := h.db.GetServers()
	if err != nil {
		return err
	}
	var gateway *database.Server
	if gateway, err = h.gatewayServer(); err != nil {
		return err
	}
	if gateway.Name == "" {
		servers = append(servers, *gateway)
	}
	reports := make([]*nodechecks.Report, len(servers))
	var wg sync.WaitGroup
	for i := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reports[i] = h.checkMachine(ctx, &servers[i])
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return h.alertChecks(reports, true)
}

// gatewayServer is the machine Docktrine runs on: the node it is, or one
// without a name.
func (h *Handler) gatewayServer() (*database.Server, error) {
	servers, err := h.db.GetServers()
	if err != nil {
		return nil, err
	}
	for i := range servers {
		if hub.IsGateway(&servers[i]) {
			return &servers[i], nil
		}
	}
	return &database.Server{Host: "unix://" + database.LocalDockerSocket}, nil
}

func (h *Handler) checkMachine(ctx context.Context, server *database.Server) *nodechecks.Report {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	readNode := h.checks.readNode
	if readNode == nil {
		readNode = deploy.ReadNode
	}
	f := readNode(ctx, server)
	r := &nodechecks.Report{Node: server.Name, Gateway: hub.IsGateway(server), VersionsDate: nodechecks.VersionsDate()}
	if f.Err != nil {
		r.Error = f.Err.Error()
	}
	var setup *nodechecks.Setup
	if server.Name != "" {
		setup = h.nodeSetup(ctx, server, f.Err)
	}
	var gateway *nodechecks.Gateway
	if r.Gateway {
		readGateway := h.checks.readGateway
		if readGateway == nil {
			readGateway = deploy.ReadGateway
		}
		gateway = readGateway(ctx, server, cmp.Or(os.Getenv("PORT"), "3000"))
		gateway.KeyFromEnv = os.Getenv("DOCKTRINE_SECRET_KEY") != ""
		_, err := os.Stat(filepath.Join(database.DataPath(), "secret.key"))
		gateway.KeyFile = err == nil
	}
	r.At = time.Now().UTC()
	r.Checks = nodechecks.Judge(f, setup, gateway, r.At)
	return r
}

// nodeSetup is what Docktrine set up on a node; down is why its Docker
// doesn't answer.
func (h *Handler) nodeSetup(ctx context.Context, server *database.Server, down error) *nodechecks.Setup {
	s := &nodechecks.Setup{Node: server.Name, PortsClosed: server.PortsClosed, Minimum: server.MinimumProfile}
	if down == nil {
		s.Ingress = deploy.IngressSocket(ctx, server)
	}
	below, err := h.deployer.BelowMinimum(server.Name, server.MinimumProfile)
	s.BelowErr = err
	for _, b := range below {
		s.Below = append(s.Below, b.App+"/"+b.Environment)
	}
	if h.network == nil {
		s.PortsErr = hub.ErrNotMember
		return s
	}
	switch {
	case down != nil:
		s.PortsErr = errors.New("the node's Docker doesn't answer")
		s.Member = true
	default:
		s.Ports, s.PortsErr = h.network.NodePortsState(ctx, server)
		s.Member = !errors.Is(s.PortsErr, hub.ErrNotMember)
	}
	return s
}

// alertChecks opens and resolves the alerts of the machines that were
// checked. One whose check isn't known any more stays as it was. all says
// that no other machines are left, so that the alerts of removed nodes go.
func (h *Handler) alertChecks(reports []*nodechecks.Report, all bool) error {
	h.checks.mu.Lock()
	defer h.checks.mu.Unlock()
	open, err := h.openSubjects(database.AlertNodeSecurity)
	if err != nil {
		return err
	}
	machines := map[string]bool{}
	for _, r := range reports {
		name := cmp.Or(r.Node, gatewaySubject)
		machines[name] = true
		for _, c := range r.Checks {
			subject := name + " " + c.ID
			switch c.Status {
			case nodechecks.Unknown:
			case nodechecks.Failed:
				open[subject] = true
				severity := database.AlertWarning
				if c.ID == "docker-api" {
					severity = database.AlertCritical
				}
				message := cmp.Or(r.Node, "The machine Docktrine runs on") + ": " + c.Title + ". " + strings.TrimSpace(c.Detail+" "+c.Fix)
				if err := h.db.OpenAlert(database.AlertNodeSecurity, subject, severity, message); err != nil {
					return err
				}
			default:
				delete(open, subject)
			}
		}
	}
	keep := []string{}
	for subject := range open {
		if !all || machines[checkedNode(subject)] {
			keep = append(keep, subject)
		}
	}
	return h.db.ResolveAlerts(database.AlertNodeSecurity, keep)
}

// checkedNode is the node in the subject of an alert of its checks.
func checkedNode(subject string) string {
	return subject[:max(strings.LastIndex(subject, " "), 0)]
}

func (h *Handler) answerChecks(c *fiber.Ctx, server *database.Server) error {
	r := h.checkMachine(c.UserContext(), server)
	if err := h.alertChecks([]*nodechecks.Report{r}, false); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(r)
}

// NodeChecks godoc
// @Summary Check a node's security
// @Description Looks at the node now, which takes a few seconds and two short-lived containers: whether Docker and runc have the fixes for known ways out of a container (versions_date is the day Docktrine's list of those is from), whether Docker's API is open to the network, seccomp, AppArmor or SELinux, the kernel's age, an update that waits for a reboot, the ingress's Docker socket, the node's own ports and its minimum profile. On the machine Docktrine runs on (gateway) also Docktrine's own port, SSH passwords, what runs beside it, where the secrets key is and the limits of its own containers. Each check has a status: ok, warning, failed (serious: it raises the alert node-security) or unknown, which never means fine; fix says what to do. Docktrine also does this every hour, for the alert. error says why a node couldn't be asked.
// @Tags nodes
// @Produce json
// @Param name path string true "Node name"
// @Success 200 {object} nodechecks.Report
// @Router /nodes/{name}/checks [get]
func (h *Handler) NodeChecks(c *fiber.Ctx) error {
	server, err := h.db.GetServerByName(c.Params("name"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	return h.answerChecks(c, server)
}

// GatewayChecks godoc
// @Summary Check the security of the machine Docktrine runs on
// @Description The same as a node's checks, with those that only the gateway has. It works when the gateway isn't a node; node is then empty, and the checks of what Docktrine sets up on nodes are left out.
// @Tags nodes
// @Produce json
// @Success 200 {object} nodechecks.Report
// @Router /gateway/checks [get]
func (h *Handler) GatewayChecks(c *fiber.Ctx) error {
	server, err := h.gatewayServer()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return h.answerChecks(c, server)
}
