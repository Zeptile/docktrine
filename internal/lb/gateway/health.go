package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"strconv"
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

// AlertKinds are every kind above and the firewall's (waf_alerts.go), for
// whoever lists them.
var AlertKinds = []string{AlertInstance, AlertRoutesPending, AlertCertExpiry, AlertCertMissing, AlertPortTaken, AlertFirewall, AlertWAFBlocks, AlertWAFClient, AlertWAFSuggestion}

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
	lastErr, synced, kept := m.lastErr, m.syncedAt, m.runtime.Kept()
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
		if kept != "" {
			err = m.db.OpenAlert(AlertInstance, name, database.AlertWarning, "The load balancer wasn't updated: "+kept)
		} else {
			err = m.db.ResolveAlerts(AlertInstance, nil)
		}
		if err != nil {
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
// each hostname it serves over TLS (on 443, or a tcp route's own port),
// and reads the certificate it gets: its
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

	now := time.Now()
	served := []lb.ServedCertificate{}
	var expiring, missing []string
	for _, target := range lb.CertTargets(routes, m.TakenPorts()) {
		h := target.Hostname
		sc := m.servedCertificate(ctx, target, certs, now)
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
		case sc.Missing && now.Sub(target.Written) > CertMissingAfter:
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

// servedCertificate is the certificate the load balancer gives a
// hostname on its port: 443, or a tcp route's (after an SSLRequest for
// Postgres, as psql sends).
func (m *Manager) servedCertificate(ctx context.Context, target lb.CertTarget, certs []lb.Certificate, now time.Time) lb.ServedCertificate {
	ctx, cancel := context.WithTimeout(ctx, certCheckTimeout)
	defer cancel()
	hostname := target.Hostname
	failed := func(err error) lb.ServedCertificate {
		return lb.ServedCertificate{Hostname: hostname, Port: target.Port, Missing: true, Error: err.Error(), CheckedAt: now.UTC()}
	}
	leaf, err := HandshakeLeaf(ctx, m.PortAddress(target.Port), lb.CheckName(hostname), target.Postgres)
	if err != nil {
		return failed(err)
	}
	sc := lb.Describe(hostname, leaf, certs, now)
	sc.Port = target.Port
	return sc
}

// PortAddress is where Docktrine reaches a gateway port: TLSAddress's
// host, with port in place of 443.
func (m *Manager) PortAddress(port int) string {
	host, p, err := net.SplitHostPort(m.opts.TLSAddress)
	if err != nil || port == 0 || strconv.Itoa(port) == p {
		return m.opts.TLSAddress
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// sslRequest is what a Postgres client sends to ask for TLS: length 8,
// code 80877103.
var sslRequest = []byte{0, 0, 0, 8, 0x04, 0xd2, 0x16, 0x2f}

// HandshakeLeaf connects to address, does a TLS handshake as serverName
// (after an SSLRequest when postgres) and returns the certificate it gets,
// without trusting it: Pebble, staging and self-signed ones are read too.
func HandshakeLeaf(ctx context.Context, address, serverName string, postgres bool) (*x509.Certificate, error) {
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	defer raw.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(dl)
	}
	cfg := &tls.Config{ServerName: serverName, InsecureSkipVerify: true}
	if postgres {
		if _, err := raw.Write(sslRequest); err != nil {
			return nil, err
		}
		answer := make([]byte, 1)
		if _, err := io.ReadFull(raw, answer); err != nil {
			return nil, fmt.Errorf("no answer to the SSLRequest: %w", err)
		}
		if answer[0] != 'S' {
			return nil, fmt.Errorf("the SSLRequest was refused (%q)", answer[0])
		}
		cfg.NextProtos = []string{"postgresql"}
	}
	conn := tls.Client(raw, cfg)
	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	peer := conn.ConnectionState().PeerCertificates
	if len(peer) == 0 {
		return nil, fmt.Errorf("no certificate")
	}
	return peer[0], nil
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
