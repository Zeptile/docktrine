package hub

import (
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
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

// expireDevices marks the devices past their expiry, before the gateway's
// config is rendered, so their peers go in the same pass.
func (m *Manager) expireDevices(now time.Time) error {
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
