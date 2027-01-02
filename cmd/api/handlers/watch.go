package handlers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
)

// The watch opens and resolves the alerts nothing else looks after: failed
// sign-ins, failed backups, API keys that expire or have no owner, unreachable nodes and
// the audit log's hashes.
// Each is worked out from the database, so a restart neither misses nor
// repeats one. Design: docs/roadmap/security.md, "Alerts".

const (
	watchEvery = time.Minute
	// Reads the whole audit log
	verifyAuditEvery = time.Hour

	// Failed sign-ins within loginWindow that open an alert: from one
	// address, and for one user from several
	signInsFromAddress = 5
	signInsForUser     = 20
	// Addresses with an alert of their own; the rest share one
	signInAlerts       = 20
	otherSignInAddress = "other addresses"

	// Readings in a row, five minutes apart, without an answer from a node
	nodeFailures = 2

	auditChainSubject = "audit log"
)

// StartWatch keeps those alerts up to date. Nodes are looked at by the
// sampler, which connects to them anyway.
func (h *Handler) StartWatch(ctx context.Context) {
	go func() {
		t := time.NewTicker(watchEvery)
		defer t.Stop()
		var verified time.Time
		for {
			now := time.Now()
			if err := h.Watch(now); err != nil {
				logger.Error(err, "Alerts: sign-ins, backups and API keys")
			}
			if now.Sub(verified) >= verifyAuditEvery {
				verified = now
				if err := h.WatchAudit(); err != nil {
					logger.Error(err, "Alerts: checking the audit log")
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// Watch updates the alerts about failed sign-ins, backups and API keys.
func (h *Handler) Watch(now time.Time) error {
	return errors.Join(h.watchSignIns(now), h.watchBackups(now), h.watchKeys(now), h.watchKeyOwners())
}

// watchKeys warns before an API key expires, and once it has: renewing or
// revoking it resolves the alert. Keys made for a week or less are meant to
// end, so they don't warn.
func (h *Handler) watchKeys(now time.Time) error {
	keys, err := h.db.ListAPIKeys(nil)
	if err != nil {
		return err
	}
	keep := []string{}
	for _, k := range keys {
		if k.ExpiresAt == nil || k.ExpiresAt.Sub(now) > database.KeyWarnBefore ||
			k.ExpiresAt.Sub(k.CreatedAt) <= database.KeyWarnBefore+time.Minute {
			continue
		}
		whose := "The API key " + k.Name + ", which has no owner,"
		if k.Owner != "" {
			whose = k.Owner + "'s API key " + k.Name
		}
		day := k.ExpiresAt.UTC().Format("2006-01-02")
		msg := fmt.Sprintf("%s expired on %s, and is refused. Renew it (docktrine keys renew), or revoke it", whose, day)
		if !k.Expired(now) {
			when := "in less than a day"
			if days := int(k.ExpiresAt.Sub(now).Hours() / 24); days == 1 {
				when = "in 1 day"
			} else if days > 1 {
				when = fmt.Sprintf("in %d days", days)
			}
			msg = fmt.Sprintf("%s expires %s (%s). Renew it to keep it working (docktrine keys renew)", whose, when, day)
		}
		keep = append(keep, k.Name)
		if err := h.db.OpenAlert(database.AlertKeyExpiry, k.Name, database.AlertWarning, msg); err != nil {
			return err
		}
	}
	return h.db.ResolveAlerts(database.AlertKeyExpiry, keep)
}

// watchKeyOwners warns about each API key without an owner, once there are
// users to give it to: assigning or revoking it resolves the alert.
func (h *Handler) watchKeyOwners() error {
	users, err := h.db.CountUsers()
	if err != nil {
		return err
	}
	keep := []string{}
	if users > 0 {
		keys, err := h.db.ListAPIKeys(nil)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if k.UserID != nil {
				continue
			}
			keep = append(keep, k.Name)
			if err := h.db.OpenAlert(database.AlertKeyNoOwner, k.Name, database.AlertWarning,
				"The API key "+k.Name+" has no owner, so it can do everything and nobody answers for it. Give it one (docktrine keys assign), or revoke it"); err != nil {
				return err
			}
		}
	}
	return h.db.ResolveAlerts(database.AlertKeyNoOwner, keep)
}

func (h *Handler) openSubjects(kind string) (map[string]bool, error) {
	list, err := h.db.ListAlerts(false, 0)
	if err != nil {
		return nil, err
	}
	open := map[string]bool{}
	for _, a := range list {
		if a.Kind == kind {
			open[a.Subject] = true
		}
	}
	return open, nil
}

// signIns is what failed from one address, or for one user.
type signIns struct {
	subject string
	count   int
	// Usernames, or addresses
	others map[string]bool
	// Usernames nobody has. They aren't repeated: people type their
	// password there by mistake
	unknown int
}

func (h *Handler) watchSignIns(now time.Time) error {
	failed, err := h.db.FailedSignIns(now.Add(-loginWindow))
	if err != nil {
		return err
	}
	open, err := h.openSubjects(database.AlertSignIn)
	if err != nil {
		return err
	}
	addresses, users := map[string]*signIns{}, map[string]*signIns{}
	in := func(m map[string]*signIns, subject string) *signIns {
		if m[subject] == nil {
			m[subject] = &signIns{subject: subject, others: map[string]bool{}}
		}
		return m[subject]
	}
	for _, f := range failed {
		address := limitedAddress(f.IP)
		a := in(addresses, address)
		a.count += f.Count
		if !f.Exists {
			a.unknown++
			continue
		}
		a.others[f.Username] = true
		u := in(users, "user "+f.Username)
		u.count += f.Count
		u.others[address] = true
	}

	keep := []string{}
	raise := func(subject, message string) error {
		keep = append(keep, subject)
		return h.db.OpenAlert(database.AlertSignIn, subject, database.AlertWarning, message)
	}
	const within = "in the last 15 minutes"
	list := slices.SortedFunc(maps.Values(addresses), func(a, b *signIns) int {
		return cmp.Or(b.count-a.count, cmp.Compare(a.subject, b.subject))
	})
	own, rest, restCount := 0, 0, 0
	for _, a := range list {
		switch {
		case a.count < signInsFromAddress:
			// It stays open until the address has been quiet for the window
			if open[a.subject] {
				keep = append(keep, a.subject)
			}
		case own < signInAlerts:
			own++
			names := slices.Sorted(maps.Keys(a.others))
			if a.unknown > 0 {
				names = append(names, fmt.Sprintf("%d name(s) nobody has", a.unknown))
			}
			if err := raise(a.subject, fmt.Sprintf("%d failed sign-ins from %s %s, as %s", a.count, a.subject, within, joinNames(names))); err != nil {
				return err
			}
		default:
			rest++
			restCount += a.count
			if open[a.subject] {
				keep = append(keep, a.subject)
			}
		}
	}
	if rest > 0 {
		if err := raise(otherSignInAddress, fmt.Sprintf("%d failed sign-ins from %d more addresses %s", restCount, rest, within)); err != nil {
			return err
		}
	}
	for _, u := range users {
		switch {
		case u.count >= signInsForUser && len(u.others) > 1:
			if err := raise(u.subject, fmt.Sprintf("%d failed sign-ins for %s from %d addresses %s", u.count, u.subject, len(u.others), within)); err != nil {
				return err
			}
		case open[u.subject]:
			keep = append(keep, u.subject)
		}
	}
	return h.db.ResolveAlerts(database.AlertSignIn, keep)
}

// watchBackups opens an alert for each environment whose newest backup failed or
// isn't where it should be, and for each whose daily one wasn't taken.
func (h *Handler) watchBackups(now time.Time) error {
	failed, err := h.db.FailedBackups()
	if err != nil {
		return err
	}
	keep := []string{}
	for _, b := range failed {
		name := b.App + "/" + b.Environment
		keep = append(keep, name)
		msg := fmt.Sprintf("Backup #%d of %s failed: %s. ", b.ID, name, b.Message)
		if b.LastGood != nil {
			msg += "The last good one is from " + b.LastGood.UTC().Format("2006-01-02 15:04 MST")
		} else {
			msg += "It has no good one"
		}
		if err := h.db.OpenAlert(database.AlertBackupFailed, name, database.AlertWarning, msg); err != nil {
			return err
		}
	}
	states, err := h.deployer.BackupStates(now)
	if err != nil {
		return err
	}
	late := []string{}
	for _, s := range states {
		if s.State == deploy.BackupsDestroyed {
			continue
		}
		name := s.App + "/" + s.Environment
		good := "It has none that can be restored"
		if s.Newest != nil {
			good = "The newest that can be restored is from " + s.Newest.At.UTC().Format("2006-01-02 15:04 MST")
		}
		if why := s.Missing(); why != "" && !slices.Contains(keep, name) {
			keep = append(keep, name)
			if err := h.db.OpenAlert(database.AlertBackupFailed, name, database.AlertWarning, why+". "+good); err != nil {
				return err
			}
		}
		if s.Late {
			late = append(late, name)
			if err := h.db.OpenAlert(database.AlertBackupLate, name, database.AlertWarning, fmt.Sprintf("%s is to be backed up every day at %s UTC, and wasn't%s. %s",
				name, s.DailyAt, h.deployer.WhyNotDaily(s.App, s.Environment), good)); err != nil {
				return err
			}
		}
	}
	return errors.Join(h.db.ResolveAlerts(database.AlertBackupFailed, keep), h.db.ResolveAlerts(database.AlertBackupLate, late))
}

// WatchAudit checks the audit log's hashes.
func (h *Handler) WatchAudit() error {
	v, err := h.db.VerifyAudit()
	if err != nil {
		return err
	}
	if v.OK {
		return h.db.ResolveAlerts(database.AlertAuditChain, nil)
	}
	return h.db.OpenAlert(database.AlertAuditChain, auditChainSubject, database.AlertCritical, fmt.Sprintf(
		"The audit log was changed outside Docktrine: event #%d: %s", *v.BrokenAt, v.Reason))
}

// watchNodes follows a round of readings of every node: errs has why each
// couldn't be read, or nil.
func (h *Handler) watchNodes(servers []database.Server, errs map[string]error) error {
	members, err := h.db.ListNetworkMembers()
	if err != nil {
		return err
	}
	// Nodes that sleep come and go
	intermittent := map[int64]bool{}
	for _, m := range members {
		if m.ServerID != nil && m.Intermittent {
			intermittent[*m.ServerID] = true
		}
	}
	failures := map[string]int{}
	keep := []string{}
	for _, s := range servers {
		var down *deploy.UnreachableError
		if intermittent[s.ID] || !errors.As(errs[s.Name], &down) {
			continue
		}
		failures[s.Name] = h.sampler.failures[s.Name] + 1
		// After one failure an open alert stays, also across a restart
		keep = append(keep, s.Name)
		if failures[s.Name] < nodeFailures {
			continue
		}
		if err := h.db.OpenAlert(database.AlertNodeUnreachable, s.Name, database.AlertCritical, fmt.Sprintf(
			"The Docker on %s doesn't answer Docktrine: %v", s.Name, down)); err != nil {
			return err
		}
	}
	h.sampler.failures = failures
	return h.db.ResolveAlerts(database.AlertNodeUnreachable, keep)
}
