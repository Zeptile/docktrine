package hub

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// SeedFromEnv is the network a new install starts with, from the
// settings the installer writes with --wireguard-endpoint:
// DOCKTRINE_NETWORK_ENDPOINT (the gateway's public name, required),
// DOCKTRINE_NETWORK_PORT and DOCKTRINE_NETWORK_CIDR (defaults when empty).
// ok is false when there's no endpoint: the network stays off.
func SeedFromEnv() (n wgnet.Network, ok bool, err error) {
	n.Endpoint = strings.TrimSpace(os.Getenv("DOCKTRINE_NETWORK_ENDPOINT"))
	if n.Endpoint == "" {
		return n, false, nil
	}
	n.CIDR = strings.TrimSpace(os.Getenv("DOCKTRINE_NETWORK_CIDR"))
	if v := strings.TrimSpace(os.Getenv("DOCKTRINE_NETWORK_PORT")); v != "" {
		port, err := strconv.Atoi(v)
		if err != nil {
			return n, false, fmt.Errorf("DOCKTRINE_NETWORK_PORT isn't a number: %q", v)
		}
		n.ListenPort = port
	}
	check := n
	if _, err := check.Validate(); err != nil {
		return n, false, err
	}
	return n, true, nil
}

// Seed turns on the network a new install asked for, once: it does
// nothing when that already happened (even if the network was turned off
// since) or when a network is on, and tries again every retry while the
// gateway's agent can't start (its image is still pulling, Docker isn't
// up), until ctx is done. A CIDR that clashes is a mistake to fix by
// hand, so it isn't tried again until the next start.
func (m *Manager) Seed(ctx context.Context, n wgnet.Network, retry time.Duration) {
	for {
		done, err := m.seedOnce(ctx, n)
		if done {
			return
		}
		logger.Warn("WireGuard: turning on the network from DOCKTRINE_NETWORK_ENDPOINT: " + err.Error())
		if errors.Is(err, ErrOverlap) {
			logger.Warn("WireGuard: set DOCKTRINE_NETWORK_CIDR to a free range and restart, or run: docktrine network enable --cidr <range>")
			return
		}
		t := time.NewTimer(retry)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// seedOnce reports done when there's nothing left to do, or the error
// that kept it from turning the network on.
func (m *Manager) seedOnce(ctx context.Context, n wgnet.Network) (bool, error) {
	seeded, err := m.db.NetworkSeeded()
	if err != nil {
		return false, err
	}
	if seeded {
		return true, nil
	}
	existing, err := m.db.GetNetwork()
	if err != nil {
		return false, err
	}
	if existing == nil {
		res, err := m.Enable(ctx, n)
		if err != nil && !errors.Is(err, database.ErrNetworkExists) {
			return false, err
		}
		if res != nil {
			for _, w := range res.Warnings {
				logger.Warn("WireGuard: " + w)
			}
		}
	}
	if err := m.db.MarkNetworkSeeded(); err != nil {
		return false, err
	}
	return true, nil
}
