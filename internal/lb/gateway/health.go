package gateway

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
)

// Alert kinds the load balancer raises. Design: "Alerts".
const (
	// The instance can't be reached, started, or refuses the config
	AlertInstance = "lb-instance"
	// Routes written more than PendingAlertAfter ago aren't loaded yet
	AlertRoutesPending = "lb-routes-pending"
	// A hostname's certificate has less than lb.ExpiryWarning left
	AlertCertExpiry = "cert-expiry"
	// A hostname still has no certificate CertMissingAfter after its route
	// was written
	AlertCertMissing = "cert-missing"
	// Something else on the gateway holds a tcp or udp route's port (one
	// per port)
	AlertPortTaken = "lb-port-taken"
	// A loaded tcp or udp route's port isn't open in the gateway's
	// firewall (one per port)
	AlertFirewall = "lb-firewall"
)

// AlertKinds are every kind above, for whoever lists them.
var AlertKinds = []string{AlertInstance, AlertRoutesPending, AlertCertExpiry, AlertCertMissing, AlertPortTaken, AlertFirewall}

// How long before something counts as wrong.
const (
	PendingAlertAfter = 5 * time.Minute
	CertMissingAfter  = 10 * time.Minute
	// How long a certificate check waits for one hostname
	certCheckTimeout = 5 * time.Second
)

// updateAlerts opens or resolves the instance's alerts after a reconcile.
func (m *Manager) updateAlerts() {
	if err := m.instanceAlerts(); err != nil {
		logger.Warn("Load balancer: alerts: " + err.Error())
	}
}

func (m *Manager) instanceAlerts() error {
	s, err := m.db.GetLBSettings()
	if err != nil {
		return err
	}
	name := m.opts.InstanceName
	var inst *database.LBInstance
	if s.Active() {
		if inst, err = m.db.GetLBInstance(name); err != nil {
			return err
		}
	}
	if inst == nil {
		// Off: nothing it does is wrong
		for _, kind := range AlertKinds {
			if err := m.db.ResolveAlerts(kind, nil); err != nil {
				return err
			}
		}
		m.setServed(nil)
		return nil
	}

	m.mu.Lock()
	lastErr, synced := m.lastErr, m.syncedAt
	err = m.portAlerts(context.Background())
	m.mu.Unlock()
	if err != nil {
		return err
	}
	switch inst.Status {
	case lb.InstanceUnreachable, lb.InstanceFailed:
		if err := m.db.OpenAlert(AlertInstance, name, database.AlertCritical,
			"The load balancer is "+inst.Status+": "+lastErr); err != nil {
			return err
		}
	case lb.InstanceRefused:
		if err := m.db.OpenAlert(AlertInstance, name, database.AlertWarning,
			"The load balancer refused the latest config and keeps running the one before: "+lastErr); err != nil {
			return err
		}
	default:
		if err := m.db.ResolveAlerts(AlertInstance, nil); err != nil {
			return err
		}
	}

	routes, err := m.db.ListLBRoutes()
	if err != nil {
		return err
	}
	var pending []string
	for _, r := range routes {
		if r.Enabled && r.UpdatedAt.After(synced) && time.Since(r.UpdatedAt) > PendingAlertAfter {
			pending = append(pending, r.Name)
		}
	}
	if len(pending) == 0 {
		return m.db.ResolveAlerts(AlertRoutesPending, nil)
	}
	why := "the load balancer hasn't loaded them"
	if inst.PinnedVersion != nil {
		why = "the load balancer is pinned to version " + fmt.Sprint(*inst.PinnedVersion) + " (paused, reverted or in safe mode): `docktrine lb resume` loads them"
	}
	return m.db.OpenAlert(AlertRoutesPending, name, database.AlertWarning,
		fmt.Sprintf("%d route(s) waiting for more than %s: %s; %s", len(pending), PendingAlertAfter, strings.Join(pending, ", "), why))
}

// CheckCertificates connects to the load balancer as a visitor would, for
// each hostname it serves over TLS, and reads the certificate it gets: its
// issuer and expiry, or that it has none yet. It raises or resolves the
// certificate alerts, and keeps the result for Certificates.
func (m *Manager) CheckCertificates(ctx context.Context) ([]lb.ServedCertificate, error) {
	s, err := m.db.GetLBSettings()
	if err != nil {
		return nil, err
	}
	if !s.Active() {
		m.setServed(nil)
		return nil, nil
	}
	routes, err := m.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	certs, err := m.db.ListLBCertificates(nil)
	if err != nil {
		return nil, err
	}
	written := map[string]time.Time{}
	for _, rule := range lb.Rules(routes) {
		if t, ok := written[rule.Hostname]; !ok || rule.Route.UpdatedAt.After(t) {
			written[rule.Hostname] = rule.Route.UpdatedAt
		}
	}

	now := time.Now()
	served := []lb.ServedCertificate{}
	var expiring, missing []string
	for _, h := range lb.ServedHostnames(routes) {
		sc := m.servedCertificate(ctx, h, certs, now)
		served = append(served, sc)
		switch {
		case sc.Expiring(now):
			expiring = append(expiring, h)
			severity, left := database.AlertWarning, sc.NotAfter.Sub(now)
			if left < 3*24*time.Hour {
				severity = database.AlertCritical
			}
			msg := fmt.Sprintf("The certificate for %s expires on %s (%s left) and hasn't been renewed",
				h, sc.NotAfter.Format(time.DateOnly), timeLeft(left))
			if sc.CertificateID != nil {
				msg = fmt.Sprintf("The uploaded certificate for %s expires on %s (%s left): upload a new one",
					h, sc.NotAfter.Format(time.DateOnly), timeLeft(left))
			}
			if err := m.db.OpenAlert(AlertCertExpiry, h, severity, msg); err != nil {
				return nil, err
			}
		case sc.Missing && now.Sub(written[h]) > CertMissingAfter:
			missing = append(missing, h)
			msg := fmt.Sprintf("%s has no certificate yet: visitors get a certificate error", h)
			if sc.Error != "" {
				msg += " (" + sc.Error + ")"
			}
			if err := m.db.OpenAlert(AlertCertMissing, h, database.AlertCritical, msg); err != nil {
				return nil, err
			}
		}
	}
	if err := m.db.ResolveAlerts(AlertCertExpiry, expiring); err != nil {
		return nil, err
	}
	if err := m.db.ResolveAlerts(AlertCertMissing, missing); err != nil {
		return nil, err
	}
	m.setServed(served)
	return served, nil
}

// servedCertificate is the certificate the load balancer gives hostname.
func (m *Manager) servedCertificate(ctx context.Context, hostname string, certs []lb.Certificate, now time.Time) lb.ServedCertificate {
	ctx, cancel := context.WithTimeout(ctx, certCheckTimeout)
	defer cancel()
	d := tls.Dialer{
		NetDialer: &net.Dialer{},
		// Reading what's served, not trusting it: Pebble, staging and
		// self-signed certificates are reported too
		Config: &tls.Config{ServerName: lb.CheckName(hostname), InsecureSkipVerify: true},
	}
	conn, err := d.DialContext(ctx, "tcp", m.opts.TLSAddress)
	if err != nil {
		return lb.ServedCertificate{Hostname: hostname, Missing: true, Error: err.Error(), CheckedAt: now.UTC()}
	}
	defer conn.Close()
	peer := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(peer) == 0 {
		return lb.ServedCertificate{Hostname: hostname, Missing: true, Error: "no certificate", CheckedAt: now.UTC()}
	}
	return lb.Describe(hostname, peer[0], certs, now)
}

// timeLeft says how long is left in days, or hours under two days.
func timeLeft(d time.Duration) string {
	if d < 48*time.Hour {
		return fmt.Sprintf("%d hours", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

func (m *Manager) setServed(served []lb.ServedCertificate) {
	m.servedMu.Lock()
	defer m.servedMu.Unlock()
	m.served = served
}

// Served returns what the last certificate check found, nil before the
// first one or while the load balancer is off.
func (m *Manager) Served() []lb.ServedCertificate {
	m.servedMu.Lock()
	defer m.servedMu.Unlock()
	return m.served
}
