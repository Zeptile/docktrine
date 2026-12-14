package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Key rotation, Docktrine's half (design: "Keys"). For a node that's up:
//
//  1. the node's agent makes its next key (`docktrine-wg rotate`), and is
//     told to switch to it in a few seconds (`rotate switch`);
//  2. the gateway's peer swaps to the next key (same address, same routes:
//     wgnet.Member.GatewayKey);
//  3. the loop commits the key once the gateway sees a handshake with it,
//     or puts the old one back after RotationTimeout. The node goes back
//     to its old key by itself after a minute without a handshake.
//
// A node that isn't up waits as pending, and rotates after its next
// handshake. The commit and the fallback live in the loop, so a Docktrine
// restart halfway through still ends one way or the other.

// RotationTimeout is how long the gateway keeps a member's new key without
// a handshake before it puts the old one back.
var RotationTimeout = 2 * time.Minute

// ErrRotating is returned when a rotation is already switching.
var ErrRotating = errors.New("a key rotation is already under way for that node")

// rotateResult is what `docktrine-wg rotate [switch]` prints.
type rotateResult struct {
	PublicKey        string `json:"public_key"`
	PendingPublicKey string `json:"pending_public_key"`
}

// RotateNode rotates a node's key: now, and waiting for the result (up to
// RotationTimeout), when the node is up; otherwise it's left pending, for
// the loop to start after the node's next handshake. The member comes back
// as it ended: no rotation and no error once the new key is in use.
func (m *Manager) RotateNode(ctx context.Context, s *database.Server) (*wgnet.Member, error) {
	m.nodeMu.Lock()
	member, err := m.db.GetNetworkMemberByServer(s.ID)
	if err != nil || member == nil {
		m.nodeMu.Unlock()
		if member == nil && err == nil {
			err = ErrNotMember
		}
		return nil, err
	}
	switch {
	case member.Rotation() == wgnet.RotationSwitching:
		m.nodeMu.Unlock()
		return nil, ErrRotating
	case member.Status == wgnet.StatusLeaving:
		m.nodeMu.Unlock()
		return nil, fmt.Errorf("%w: it's leaving", ErrNotMember)
	case member.Status != wgnet.StatusUp:
		// Asleep, stale, down or still joining: its agent can't be reached
		err := m.db.RequestNetworkMemberRotation(member.ID, time.Now())
		m.nodeMu.Unlock()
		if err != nil {
			return nil, err
		}
		logger.Info(fmt.Sprintf("WireGuard: %s is %s; its key rotates after its next handshake", s.Name, member.Status))
		return m.db.GetNetworkMember(member.ID)
	}
	err = m.startSwitch(ctx, s, member)
	m.nodeMu.Unlock()
	if err != nil {
		return nil, err
	}
	return m.waitForRotation(ctx, member.ID)
}

// startSwitch runs steps 1 and 2. On failure the rotation ends with the
// error recorded, and the node keeps its key.
func (m *Manager) startSwitch(ctx context.Context, s *database.Server, member *wgnet.Member) error {
	fail := func(err error) error {
		if e := m.db.FailNetworkMemberRotation(member.ID, err.Error()); e != nil {
			logger.Warn("WireGuard: " + e.Error())
		}
		logger.Warn(fmt.Sprintf("WireGuard: rotating %s's key: %s", s.Name, err))
		return err
	}
	agent, err := m.nodeAgent(s)
	if err != nil {
		return fail(fmt.Errorf("connecting to %s: %w", s.Name, err))
	}
	// The connection to the node runs through the tunnel the switch
	// rebuilds: closed before the gateway swaps keys, since closing it
	// waits for ssh, which hangs on a dead tunnel (a failed switch)
	closed := false
	closeAgent := func() {
		if closed {
			return
		}
		closed = true
		done := make(chan struct{})
		go func() { agent.Close(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
	defer closeAgent()
	ectx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := agent.Exec(ectx, nil, "rotate")
	if err != nil {
		return fail(fmt.Errorf("making %s's new key: %w", s.Name, err))
	}
	var next rotateResult
	if err := json.Unmarshal(out, &next); err != nil {
		return fail(fmt.Errorf("docktrine-wg rotate: %w: %s", err, out))
	}
	if next.PublicKey != member.PublicKey {
		return fail(fmt.Errorf("%s's agent has another key than the one the gateway knows it by: remove the node from the network and join it again", s.Name))
	}
	if wgnet.CheckKey(next.PendingPublicKey) != nil || next.PendingPublicKey == member.PublicKey {
		return fail(fmt.Errorf("docktrine-wg rotate gave no new key: %s", out))
	}
	// The switch happens a few seconds after this answer, which still
	// comes back over the old tunnel
	if _, err := agent.Exec(ectx, nil, "rotate", "switch"); err != nil {
		return fail(fmt.Errorf("switching %s to its new key: %w", s.Name, err))
	}
	closeAgent()
	if err := m.db.StartNetworkMemberSwitch(member.ID, next.PendingPublicKey, time.Now()); err != nil {
		return fail(err)
	}
	logger.Info(fmt.Sprintf("WireGuard: rotating %s's key; the gateway has the new one", s.Name))
	if err := m.Reconcile(ctx); err != nil {
		// The loop tries again, and falls back if it never manages
		logger.Warn("WireGuard: " + err.Error())
		m.Push()
	}
	return nil
}

// waitForRotation waits for the loop to commit or undo a switching
// rotation, reconciling every few seconds to see it sooner.
func (m *Manager) waitForRotation(ctx context.Context, id int64) (*wgnet.Member, error) {
	deadline := time.Now().Add(RotationTimeout + 30*time.Second)
	for {
		member, err := m.db.GetNetworkMember(id)
		if err != nil {
			return nil, err
		}
		if member == nil {
			return nil, ErrNotMember
		}
		if member.Rotation() != wgnet.RotationSwitching {
			if member.RotationError != "" {
				return member, errors.New(member.RotationError)
			}
			return member, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return member, fmt.Errorf("the rotation is still under way; the network page shows how it ends")
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
		if err := m.Reconcile(ctx); err != nil {
			logger.Warn("WireGuard: " + err.Error())
		}
	}
}

// finishRotation commits or undoes a switching rotation from what the
// gateway reports about the member's new key (peer nil: not on the gateway
// yet). It reports whether the gateway's config changed.
func (m *Manager) finishRotation(mem wgnet.Member, handshake *time.Time, now time.Time) (bool, error) {
	if mem.Rotation() != wgnet.RotationSwitching || mem.RotationStartedAt == nil {
		return false, nil
	}
	// Handshake times are whole seconds
	if handshake != nil && !handshake.Before(mem.RotationStartedAt.Truncate(time.Second)) {
		if err := m.db.CommitNetworkMemberRotation(mem.ID); err != nil {
			return false, err
		}
		logger.Info(fmt.Sprintf("WireGuard: %s's new key is in use", m.memberName(mem)))
		return false, nil
	}
	if now.Sub(*mem.RotationStartedAt) < RotationTimeout {
		return false, nil
	}
	reason := fmt.Sprintf("no handshake with the new key within %s; the gateway has the old key back, and the node went back to it", RotationTimeout)
	if err := m.db.FailNetworkMemberRotation(mem.ID, reason); err != nil {
		return false, err
	}
	logger.Warn(fmt.Sprintf("WireGuard: rotating %s's key: %s", m.memberName(mem), reason))
	return true, nil
}

// memberName is the node's name, or the member's kind and address.
func (m *Manager) memberName(mem wgnet.Member) string {
	if mem.ServerID != nil {
		if s := m.serverByID(*mem.ServerID); s != nil {
			return s.Name
		}
	}
	if mem.Kind == wgnet.KindDocktrine {
		return "Docktrine"
	}
	return mem.Kind + " " + mem.Address
}

// rotating holds the members whose pending rotation the loop started.
var rotating sync.Map

// startPendingRotations starts the rotations that waited for a member to
// be up, each in the background.
func (m *Manager) startPendingRotations(ctx context.Context) {
	members, err := m.db.ListNetworkMembers()
	if err != nil {
		return
	}
	for _, mem := range members {
		if mem.Kind != wgnet.KindNode || mem.ServerID == nil || mem.Rotation() != wgnet.RotationPending || mem.Status != wgnet.StatusUp {
			continue
		}
		if _, busy := rotating.LoadOrStore(mem.ID, true); busy {
			continue
		}
		go func(id, serverID int64) {
			defer rotating.Delete(id)
			m.nodeMu.Lock()
			defer m.nodeMu.Unlock()
			mem, err := m.db.GetNetworkMember(id)
			if err != nil || mem == nil || mem.Rotation() != wgnet.RotationPending || mem.Status != wgnet.StatusUp {
				return
			}
			s := m.serverByID(serverID)
			if s == nil {
				return
			}
			logger.Info(fmt.Sprintf("WireGuard: %s is up again; rotating its key", s.Name))
			m.startSwitch(ctx, s, mem)
		}(mem.ID, *mem.ServerID)
	}
}

func (m *Manager) serverByID(id int64) *database.Server {
	servers, err := m.db.GetServers()
	if err != nil {
		return nil
	}
	for i := range servers {
		if servers[i].ID == id {
			return &servers[i]
		}
	}
	return nil
}
