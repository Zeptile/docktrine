package hub

import (
	"fmt"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Alert kinds the network raises. Design: "Network surfaces".
const (
	// A member with no handshake for wgnet.DownAfter; never an
	// intermittent one, which is asleep instead
	AlertMember = "network-member"
	// The gateway's agent isn't running, or refuses its config
	AlertHub = "network-hub"
	// The network's DNS can't answer devices (port 53 taken, say)
	AlertDNS = "network-dns"
)

// AlertKinds are the kinds above, for whoever lists them.
var AlertKinds = []string{AlertMember, AlertHub, AlertDNS}

// The subject of the hub's alert.
const hubSubject = "gateway"

// updateAlerts opens or resolves the network's alerts after a reconcile
// that returned reconcileErr. With the network off it resolves them all.
func (m *Manager) updateAlerts(reconcileErr error) {
	if err := m.networkAlerts(reconcileErr, time.Now()); err != nil {
		logger.Warn("WireGuard: alerts: " + err.Error())
	}
}

func (m *Manager) networkAlerts(reconcileErr error, now time.Time) error {
	n, err := m.db.GetNetwork()
	if err != nil {
		return err
	}
	if n == nil || !n.Enabled {
		for _, kind := range append(AlertKinds, AlertDevice) {
			if err := m.db.ResolveAlerts(kind, nil); err != nil {
				return err
			}
		}
		return nil
	}
	if reconcileErr != nil {
		if err := m.db.OpenAlert(AlertHub, hubSubject, database.AlertCritical,
			"The gateway's WireGuard agent (docktrine-wg) isn't working: "+reconcileErr.Error()); err != nil {
			return err
		}
	} else if err := m.db.ResolveAlerts(AlertHub, nil); err != nil {
		return err
	}
	if reconcileErr == nil && m.dnsError != "" {
		if err := m.db.OpenAlert(AlertDNS, hubSubject, database.AlertWarning,
			"The network's DNS isn't answering devices: "+m.dnsError+". They still reach services by address."); err != nil {
			return err
		}
	} else if reconcileErr == nil {
		if err := m.db.ResolveAlerts(AlertDNS, nil); err != nil {
			return err
		}
	}

	members, err := m.db.ListNetworkMembers()
	if err != nil {
		return err
	}
	down := []string{}
	for _, mem := range members {
		// The gateway's own trouble is the hub's alert; devices come and go
		if mem.Kind == wgnet.KindGateway || mem.Kind == wgnet.KindDevice || mem.Intermittent || mem.Status != wgnet.StatusDown {
			continue
		}
		name := m.memberName(mem)
		down = append(down, name)
		msg := fmt.Sprintf("%s (%s) has had no WireGuard handshake with the gateway", name, mem.Address)
		if mem.LastHandshakeAt != nil {
			msg += fmt.Sprintf(" for %s (last from %s)", now.Sub(*mem.LastHandshakeAt).Round(time.Minute), orUnknown(mem.Endpoint))
		} else {
			msg += " since the gateway restarted"
		}
		msg += ": is it on, and can it reach the gateway's UDP port? Mark it intermittent if it sleeps."
		if err := m.db.OpenAlert(AlertMember, name, database.AlertCritical, msg); err != nil {
			return err
		}
	}
	if err := m.db.ResolveAlerts(AlertMember, down); err != nil {
		return err
	}
	return m.deviceAlerts(now)
}

func orUnknown(s string) string {
	if s == "" {
		return "an unknown address"
	}
	return s
}
