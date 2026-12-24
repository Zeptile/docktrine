package hub

import (
	"fmt"
	"slices"
	"strings"
	"time"

	perm "github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// AlertDevice warns a device's owner DeviceWarnBefore it expires, and once
// it has; renewing or removing it resolves it. Its subject is
// "<owner>/<device>": the owner and network.manage see it.
const AlertDevice = "network-device"

// DeviceAlertOwner is the owner of a device alert's subject.
func DeviceAlertOwner(subject string) string {
	owner, _, _ := strings.Cut(subject, "/")
	return owner
}

// expireDevices removes the temporary devices whose lease is up and marks
// the others past their expiry, before the gateway's
// config is rendered, so their peers go in the same pass.
func (m *Manager) expireDevices(now time.Time) error {
	removed, err := m.db.RemoveLapsedDevices(now)
	for _, d := range removed {
		logger.Info(fmt.Sprintf("WireGuard: %s's temporary device %s (%s) stopped renewing; removed", d.Owner, d.Name, d.Address))
	}
	if len(removed) > 0 {
		m.changed()
	}
	if err != nil {
		return err
	}
	expired, err := m.db.ExpireNetworkDevices(now)
	for _, d := range expired {
		logger.Info(fmt.Sprintf("WireGuard: %s's device %s (%s) expired; the gateway drops it until it's renewed", d.Owner, d.Name, d.Address))
	}
	if len(expired) > 0 {
		m.changed()
	}
	return err
}

// deviceAlerts opens a warning for each device that expires within
// DeviceWarnBefore or has expired, and resolves the others'.
func (m *Manager) deviceAlerts(now time.Time) error {
	devices, err := m.db.ListNetworkDevices(nil)
	if err != nil {
		return err
	}
	open := []string{}
	for _, d := range devices {
		if d.ExpiresAt == nil || d.Temporary || d.ExpiresAt.Sub(now) > database.DeviceWarnBefore {
			continue
		}
		subject := d.Owner + "/" + d.Name
		day := d.ExpiresAt.UTC().Format("2006-01-02")
		var msg string
		if d.Status == wgnet.StatusExpired || !d.ExpiresAt.After(now) {
			msg = fmt.Sprintf("%s's device %s expired on %s: the gateway dropped it. "+
				"Renew it to bring the same config back (docktrine network devices renew %s), or remove it.", d.Owner, d.Name, day, d.Name)
		} else {
			left := d.ExpiresAt.Sub(now)
			when := "in less than a day"
			if days := int(left.Hours() / 24); days == 1 {
				when = "in 1 day"
			} else if days > 1 {
				when = fmt.Sprintf("in %d days", days)
			}
			msg = fmt.Sprintf("%s's device %s expires %s (%s): renew it to keep it (docktrine network devices renew %s).",
				d.Owner, d.Name, when, day, d.Name)
		}
		open = append(open, subject)
		if err := m.db.OpenAlert(AlertDevice, subject, database.AlertWarning, msg); err != nil {
			return err
		}
	}
	return m.db.ResolveAlerts(AlertDevice, open)
}

// deviceAccess is what devices may open, from their owners' access.
type deviceAccess struct {
	// Members of suspended users' devices: their peers are left out, so
	// nothing of theirs reaches the gateway until the user is reinstated
	suspended map[int64]bool
	// By a service's address, the addresses of the devices that may open
	// it: those whose owner has apps.connect on its environment, or
	// databases.connect on the managed database
	reach map[string][]string
	// A service's name by its address
	names map[string]string
	// Private hostnames (docktrine.yaml's http: { private: true }): by
	// environment ID, the devices that may open them, and the exact names
	// of each, for DNS (a wildcard can't be listed)
	hosts     map[int64][]string
	hostnames map[int64][]string
}

// hostDevices are the devices that may open at least one private
// hostname: they may reach the load balancer's web ports on the gateway.
func (d *deviceAccess) hostDevices() []string {
	out := []string{}
	for _, devs := range d.hosts {
		for _, a := range devs {
			if !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	slices.Sort(out)
	return out
}

// hostNames are the private hostnames, each with the devices that may
// open it, answered with the gateway's address: they reach the load
// balancer there, over the tunnel.
func (d *deviceAccess) hostNames(gateway string) []wgnet.DNSName {
	out := []wgnet.DNSName{}
	for env, names := range d.hostnames {
		if len(d.hosts[env]) == 0 {
			continue
		}
		for _, h := range names {
			out = append(out, wgnet.DNSName{Name: h, Address: gateway, Devices: d.hosts[env]})
		}
	}
	return out
}

// hostsKey identifies who may open which private hostnames, so a change
// can wake the load balancer.
func (d *deviceAccess) hostsKey() string {
	envs := make([]int64, 0, len(d.hosts))
	for env := range d.hosts {
		envs = append(envs, env)
	}
	slices.Sort(envs)
	var b strings.Builder
	for _, env := range envs {
		fmt.Fprintf(&b, "%d=%s;", env, strings.Join(d.hosts[env], ","))
	}
	return b.String()
}

// dnsNames are the names of the services the gateway serves, each with
// the devices that may open it: what the network's DNS answers.
func (d *deviceAccess) dnsNames(served []wgnet.GatewayService) []wgnet.DNSName {
	out := []wgnet.DNSName{}
	seen := map[string]bool{}
	for _, s := range served {
		name := d.names[s.Address]
		if name == "" || seen[s.Address] || len(d.reach[s.Address]) == 0 {
			continue
		}
		seen[s.Address] = true
		out = append(out, wgnet.DNSName{Name: name, Address: s.Address, Devices: d.reach[s.Address]})
	}
	return out
}

// devicesAccess works out deviceAccess (design: "Devices", Access). A
// change of role, team, grant or user is pushed by the API (Push); the
// loop catches up with anything else within a pass.
func (m *Manager) devicesAccess() (*deviceAccess, error) {
	d := &deviceAccess{suspended: map[int64]bool{}, reach: map[string][]string{}, names: map[string]string{},
		hosts: map[int64][]string{}, hostnames: map[int64][]string{}}
	devices, err := m.db.ListNetworkDevices(nil)
	if err != nil || len(devices) == 0 {
		return d, err
	}
	users, err := m.db.ListUsers()
	if err != nil {
		return nil, err
	}
	suspended := map[int64]bool{}
	for _, u := range users {
		if u.SuspendedAt != nil {
			suspended[u.ID] = true
		}
	}
	perms, err := m.db.AllUserAccess()
	if err != nil {
		return nil, err
	}
	services, err := m.db.ListPrivateServices()
	if err != nil {
		return nil, err
	}
	envs, err := m.db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	for _, s := range services {
		d.names[s.Address] = wgnet.ServiceName(s.App, s.Environment)
	}
	databases, err := m.db.ListManagedAddresses()
	if err != nil {
		return nil, err
	}
	for _, a := range databases {
		d.names[a.Address] = a.Database + ".internal"
	}
	server := map[int64]string{}
	byID := map[int64]database.Environment{}
	for _, e := range envs {
		server[e.ID] = e.Server
		byID[e.ID] = e
	}
	routes, err := m.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	for _, r := range routes {
		if !r.Enabled || !r.IsPrivateHTTP() || r.EnvironmentID == nil {
			continue
		}
		if _, ok := byID[*r.EnvironmentID]; !ok {
			continue
		}
		names := d.hostnames[*r.EnvironmentID]
		for _, h := range r.Hostnames {
			if !lb.IsWildcard(h) && !slices.Contains(names, h) {
				names = append(names, h)
			}
		}
		d.hostnames[*r.EnvironmentID] = names
	}
	for _, dev := range devices {
		if suspended[dev.OwnerID] {
			d.suspended[dev.ID] = true
			continue
		}
		if dev.Status == wgnet.StatusExpired || dev.Status == wgnet.StatusLeaving {
			continue
		}
		for _, s := range services {
			r := perm.Resource{Server: server[s.EnvironmentID], App: s.App, Env: s.Environment}
			if perms[dev.OwnerID].Can(perm.AppsConnect, r) {
				d.reach[s.Address] = append(d.reach[s.Address], dev.Address)
			}
		}
		for _, a := range databases {
			if perms[dev.OwnerID].Can(perm.DatabasesConnect, perm.Resource{Server: a.Server, Database: a.Database}) {
				d.reach[a.Address] = append(d.reach[a.Address], dev.Address)
			}
		}
		for env := range d.hostnames {
			e := byID[env]
			r := perm.Resource{Server: e.Server, App: e.App, Env: e.Name}
			if perms[dev.OwnerID].Can(perm.AppsConnect, r) {
				d.hosts[env] = append(d.hosts[env], dev.Address)
			}
		}
	}
	return d, nil
}

// withoutSuspended is members less the devices of suspended users.
func (d *deviceAccess) withoutSuspended(members []wgnet.Member) []wgnet.Member {
	if len(d.suspended) == 0 {
		return members
	}
	out := make([]wgnet.Member, 0, len(members))
	for _, mem := range members {
		if !d.suspended[mem.ID] {
			out = append(out, mem)
		}
	}
	return out
}

// PrivateHostAccess is, by environment ID, the addresses of the devices
// that may open the environment's private hostnames: what the load
// balancer's matcher lets in (gateway.Manager.SetPrivateAccess).
func (m *Manager) PrivateHostAccess() (map[int64][]string, error) {
	d, err := m.devicesAccess()
	if err != nil {
		return nil, err
	}
	return d.hosts, nil
}

// SetOnHostAccess sets what's called when who may open which private
// hostnames changed: the load balancer's Push, so its matcher follows
// within seconds.
func (m *Manager) SetOnHostAccess(f func()) { m.onHostAccess = f }

// hostAccessSeen wakes the load balancer when d's private hostnames
// access differs from the last render's.
func (m *Manager) hostAccessSeen(d *deviceAccess) {
	key := d.hostsKey()
	m.hostsMu.Lock()
	changed := key != m.hostsKey
	m.hostsKey = key
	m.hostsMu.Unlock()
	if changed && m.onHostAccess != nil {
		m.onHostAccess()
	}
}
