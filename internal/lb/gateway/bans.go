package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
)

// Temporary bans: the gateway makes and enforces them, in memory. Every
// few seconds the new ones are stored here, and a gateway that restarted
// gets them all back. Bans added or lifted by hand are stored first and
// then sent, so one the gateway doesn't take now, it gets later. Design:
// "Bans" in docs/roadmap/security.md.

// BansAdmin is the part of lb.AdminClient that has the bans.
type BansAdmin interface {
	Bans(ctx context.Context, after uint64) (*lb.BanPage, error)
	PutBans(ctx context.Context, policy *lb.BanPolicy, bans []lb.Ban) error
	LiftBan(ctx context.Context, address string) error
}

// banSync is how far the gateway's bans were read. Nothing's known when
// Docktrine starts: it reads them all and gives all of its own.
type banSync struct {
	// One exchange, or change to the stored bans, at a time. Taken after
	// Manager.mu, never before it
	mu      sync.Mutex
	started time.Time
	seq     uint64
}

// ErrBansOff is returned for a ban added while they're off.
var ErrBansOff = errors.New("bans are off, so this one would do nothing: turn them on first")

// SyncBans exchanges bans with the gateway, and sets its policy.
func (m *Manager) SyncBans(ctx context.Context) error {
	m.bans.mu.Lock()
	defer m.bans.mu.Unlock()
	return m.syncBans(ctx)
}

// syncBans is SyncBans for callers that hold bans.mu.
func (m *Manager) syncBans(ctx context.Context) error {
	ba, ok := m.admin.(BansAdmin)
	if !ok {
		return nil
	}
	s, err := m.banSettings()
	if err != nil || !s.Active() {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, stateTimeout)
	defer cancel()

	b := &m.bans
	var policy string
	started, after := b.started, b.seq
	for {
		p, err := ba.Bans(ctx, after)
		if lb.NoState(err) {
			// An image from before bans
			return nil
		} else if err != nil {
			return err
		}
		if !p.Started.Equal(started) {
			started = p.Started
			if after > 0 {
				after = 0
				continue
			}
		}
		policy = p.Policy
		if len(p.Bans) > 0 {
			if err := m.db.SaveGatewayBans(p.Bans); err != nil {
				return err
			}
			after = p.Bans[len(p.Bans)-1].Seq
		}
		if !p.More {
			break
		}
	}
	// Known from here on only if all of the below works: else the next
	// exchange gives it everything again
	restarted := !started.Equal(b.started)
	b.started = time.Time{}

	pending, err := m.db.ListBans(database.BanFilter{Pending: true})
	if err != nil {
		return err
	}
	want := lb.MakeBanPolicy(s)
	if !want.Enabled && policy == "" && len(pending) == 0 {
		// Never on: the gateway's left alone
		return nil
	}
	if want.Hash != policy {
		if err := ba.PutBans(ctx, &want, nil); err != nil {
			return err
		}
	}
	if restarted {
		all, err := m.db.ListBans(database.BanFilter{})
		if err != nil {
			return err
		}
		if len(all) > 0 {
			if err := ba.PutBans(ctx, nil, gatewayBans(all)); err != nil {
				return err
			}
			if err := m.db.BansSynced(); err != nil {
				return err
			}
			logger.Info(fmt.Sprintf("Load balancer: gave the gateway its %d bans", len(all)))
		}
	}
	for _, p := range pending {
		if p.Lifted {
			err = ba.LiftBan(ctx, p.Address)
		} else {
			err = ba.PutBans(ctx, nil, gatewayBans([]database.Ban{p}))
		}
		if err == nil {
			err = m.db.BanSynced(p.Address)
		}
		if err != nil {
			return err
		}
	}
	b.started, b.seq = started, after
	return nil
}

func gatewayBans(list []database.Ban) []lb.Ban {
	out := make([]lb.Ban, len(list))
	for i := range list {
		out[i] = list[i].Ban
	}
	return out
}

// banSettings are the settings bans depend on, the network's included. It
// doesn't take m.mu.
func (m *Manager) banSettings() (lb.Settings, error) {
	s, err := m.db.GetLBSettings()
	if err != nil {
		return s, err
	}
	n, err := m.db.GetNetwork()
	if err == nil && n != nil && n.Enabled {
		s.Network = n.CIDR
	}
	return s, err
}

// BanRefused is a ban that can't be made, and why.
type BanRefused struct{ Address, Why string }

func (e *BanRefused) Error() string { return "can't ban " + e.Address + ": " + e.Why }

// AddBan bans an address (as lb.ParseBanAddress returns it) for some time,
// in place of the ban it has. The ban is pending when the gateway didn't
// take it yet.
func (m *Manager) AddBan(ctx context.Context, address, reason, by string, length time.Duration) (*database.Ban, error) {
	m.bans.mu.Lock()
	defer m.bans.mu.Unlock()
	s, err := m.banSettings()
	if err != nil {
		return nil, err
	}
	if !s.Active() {
		return nil, ErrOff
	}
	if !s.Bans.Enabled {
		return nil, ErrBansOff
	}
	if why := lb.NeverBanned(address, s); why != "" {
		return nil, &BanRefused{address, why}
	}
	id := make([]byte, 8)
	rand.Read(id)
	now := time.Now().UTC().Truncate(time.Millisecond)
	b := database.Ban{CreatedBy: by, Ban: lb.Ban{Address: address, Since: now, Until: now.Add(length),
		Reason: reason, RequestID: hex.EncodeToString(id), Manual: true}}
	if err := m.db.AddBan(b); err != nil {
		return nil, err
	}
	m.sendBans(ctx)
	list, err := m.db.ListBans(database.BanFilter{Query: address, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("the ban of %s was lifted right away", address)
	}
	return &list[0], nil
}

// Lifted is what LiftBans did.
type Lifted struct {
	Lifted int64 `json:"lifted"`
	// The gateway didn't take it yet and still refuses them; it gets it
	// within seconds of answering
	Pending bool `json:"pending"`
}

// LiftBans lifts an address's ban, or with "" every one there is.
func (m *Manager) LiftBans(ctx context.Context, address string) (*Lifted, error) {
	m.bans.mu.Lock()
	defer m.bans.mu.Unlock()
	// One the gateway made since the last exchange is lifted too
	m.sendBans(ctx)
	n, err := m.db.LiftBans(address, time.Now())
	if err != nil {
		return nil, err
	}
	m.sendBans(ctx)
	left, err := m.db.CountBans(database.BanFilter{Pending: true, Query: address})
	return &Lifted{Lifted: n, Pending: left > 0}, err
}

// sendBans is syncBans where a gateway that doesn't answer isn't an error:
// what's pending says so.
func (m *Manager) sendBans(ctx context.Context) {
	if err := m.syncBans(ctx); err != nil {
		logger.Warn("Load balancer: bans: " + err.Error())
	}
}

// Bans returns the bans that aren't over, the latest first, and how many
// there are.
func (m *Manager) Bans(ctx context.Context, query string, limit int) ([]database.Ban, int, error) {
	m.bans.mu.Lock()
	m.sendBans(ctx)
	m.bans.mu.Unlock()
	f := database.BanFilter{ActiveAt: time.Now(), Query: query, Limit: limit}
	list, err := m.db.ListBans(f)
	if err != nil {
		return nil, 0, err
	}
	n, err := m.db.CountBans(f)
	return list, n, err
}

// NoBans reports whether the gateway's image is known to be too old for
// bans. It's false while the gateway is off or doesn't answer.
func (m *Manager) NoBans(ctx context.Context) bool { return m.Live(ctx).NoBans }

var _ BansAdmin = (*lb.AdminClient)(nil)
