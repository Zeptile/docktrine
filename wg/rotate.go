package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Key rotation, the member's half (design: "Keys"):
//
//	docktrine-wg rotate          makes the next key next to the current one
//	                             (or keeps the one already made) and prints
//	                             both public keys; nothing changes yet
//	docktrine-wg rotate switch   asks the daemon to switch to it in a few
//	                             seconds, and returns at once
//
// Docktrine swaps the member's peer on the gateway to the next key right
// after `switch` returns, so the reply still comes back over the old
// tunnel. The daemon then switches, nudges a handshake, and keeps the new
// key once one comes, or goes back to the old key after SwitchTimeout.

// How long the daemon waits after `rotate switch` before switching, so
// Docktrine's exec gets its answer over the old tunnel first.
var SwitchDelay = 3 * time.Second

// How long the member waits for a handshake with its new key before it
// goes back to the old one.
var SwitchTimeout = time.Minute

func (a *Agent) nextKeyPath() string { return filepath.Join(a.Dir, "next.key") }
func (a *Agent) switchPath() string  { return filepath.Join(a.Dir, "switch.json") }

// RotateResult is what `rotate` prints.
type RotateResult struct {
	PublicKey        string `json:"public_key"`
	PendingPublicKey string `json:"pending_public_key"`
	// When the daemon switches; zero until `rotate switch`
	SwitchAt *time.Time `json:"switch_at,omitempty"`
}

// nextKey returns the next key, made on first use.
func (a *Agent) nextKey() (private, public string, err error) {
	b, err := os.ReadFile(a.nextKeyPath())
	if errors.Is(err, os.ErrNotExist) {
		if private, public, err = wgnet.GenerateKey(); err != nil {
			return "", "", err
		}
		if err := writeFile(a.nextKeyPath(), []byte(private+"\n"), 0o600); err != nil {
			return "", "", err
		}
		a.logf("made the next key: %s", public)
		return private, public, nil
	}
	if err != nil {
		return "", "", err
	}
	private = strings.TrimSpace(string(b))
	if public, err = wgnet.PublicKey(private); err != nil {
		return "", "", fmt.Errorf("%s: %w", a.nextKeyPath(), err)
	}
	return private, public, nil
}

// Rotate makes (or reports) the next key.
func (a *Agent) Rotate() (*RotateResult, error) {
	_, current, err := a.Key()
	if err != nil {
		return nil, err
	}
	_, next, err := a.nextKey()
	if err != nil {
		return nil, err
	}
	res := &RotateResult{PublicKey: current, PendingPublicKey: next}
	if s, err := a.switchState(); err == nil && s != nil {
		res.SwitchAt = &s.At
	}
	return res, nil
}

type switchState struct {
	At time.Time `json:"at"`
}

func (a *Agent) switchState() (*switchState, error) {
	b, err := os.ReadFile(a.switchPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s switchState
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", a.switchPath(), err)
	}
	return &s, nil
}

// ScheduleSwitch asks the daemon to switch to the next key after
// SwitchDelay.
func (a *Agent) ScheduleSwitch() (*RotateResult, error) {
	if _, err := os.Stat(a.nextKeyPath()); err != nil {
		return nil, fmt.Errorf("there's no next key to switch to: run `docktrine-wg rotate` first")
	}
	res, err := a.Rotate()
	if err != nil {
		return nil, err
	}
	at := a.now().Add(SwitchDelay).UTC()
	b, _ := json.Marshal(switchState{At: at})
	if err := writeFile(a.switchPath(), b, 0o600); err != nil {
		return nil, err
	}
	res.SwitchAt = &at
	return res, nil
}

// RunSwitch is the daemon's half: with a switch scheduled and due, it puts
// the next key on the interface, nudges a handshake with the gateway, and
// keeps the key once one comes. With none within SwitchTimeout it goes
// back to the old key and forgets the next one. It reports whether there
// was a switch to run. sleep waits (time.Sleep outside tests).
func (a *Agent) RunSwitch(sleep func(time.Duration)) (bool, error) {
	s, err := a.switchState()
	if err != nil || s == nil {
		if err != nil {
			os.Remove(a.switchPath())
		}
		return false, err
	}
	if wait := s.At.Sub(a.now()); wait > 0 {
		// Not due yet; the daemon comes back
		if wait > SwitchDelay {
			wait = SwitchDelay
		}
		sleep(wait)
	}
	defer os.Remove(a.switchPath())
	c, err := a.Saved()
	if err != nil || c == nil || len(c.Peers) == 0 {
		os.Remove(a.nextKeyPath())
		return true, fmt.Errorf("key rotation: no config with a gateway to shake hands with; staying on the old key")
	}
	name, gw := c.Interface.Name, c.Peers[0]
	_, next, err := a.nextKey()
	if err != nil {
		return true, err
	}
	if late := a.now().Sub(s.At); late > SwitchTimeout {
		// The daemon was down when it was due: Docktrine has given up
		os.Remove(a.nextKeyPath())
		return true, fmt.Errorf("key rotation: the switch was due %s ago; staying on the old key", late.Round(time.Second))
	}

	start := a.now()
	if out, err := a.Run.Run(nil, "wg", "set", name, "private-key", a.nextKeyPath()); err != nil {
		os.Remove(a.nextKeyPath())
		return true, fmt.Errorf("key rotation: wg set private-key: %s", strings.TrimSpace(out))
	}
	a.logf("key rotation: switched to %s; waiting for a handshake", next)
	a.nudge(name, gw)
	for waited := time.Duration(0); waited < SwitchTimeout; waited += time.Second {
		if a.handshakeSince(name, gw.PublicKey, start) {
			if err := os.Rename(a.nextKeyPath(), a.keyPath()); err != nil {
				return true, fmt.Errorf("key rotation: keeping the new key: %w", err)
			}
			a.logf("key rotation: the gateway shook hands with the new key %s; it's the key now", next)
			return true, nil
		}
		if waited > 0 && waited%(10*time.Second) == 0 {
			a.nudge(name, gw)
		}
		sleep(time.Second)
	}
	// Back to the old key: the gateway gets it back from Docktrine too
	out, err := a.Run.Run(nil, "wg", "set", name, "private-key", a.keyPath())
	os.Remove(a.nextKeyPath())
	if err != nil {
		return true, fmt.Errorf("key rotation: no handshake with the new key, and going back failed: %s", strings.TrimSpace(out))
	}
	a.nudge(name, gw)
	return true, fmt.Errorf("key rotation: no handshake with the new key within %s; back on the old key", SwitchTimeout)
}

// nudge makes WireGuard send a keepalive now (setting persistent-keepalive
// on an interface that's up sends one), which starts a handshake.
func (a *Agent) nudge(name string, gw wgnet.Peer) {
	k := gw.PersistentKeepalive
	if k == 0 {
		k = wgnet.DefaultKeepalive
	}
	a.Run.Run(nil, "wg", "set", name, "peer", gw.PublicKey, "persistent-keepalive", strconv.Itoa(k))
}

// handshakeSince reports whether peer shook hands at or after t.
func (a *Agent) handshakeSince(name, peer string, t time.Time) bool {
	out, err := a.Run.Run(nil, "wg", "show", name, "latest-handshakes")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == peer {
			ts, _ := strconv.ParseInt(f[1], 10, 64)
			return ts > 0 && ts >= t.Unix()
		}
	}
	return false
}
