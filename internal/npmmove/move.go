package npmmove

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type api struct {
	base, key string
	http      *http.Client
}

// newAPI talks to the running Docktrine: DOCKTRINE_MIGRATE_API and the
// temporary key in DOCKTRINE_MIGRATE_KEY, both from the installer.
func newAPI() *api {
	return &api{base: os.Getenv("DOCKTRINE_MIGRATE_API"), key: os.Getenv("DOCKTRINE_MIGRATE_KEY"), http: &http.Client{Timeout: 2 * time.Minute}}
}

func (a *api) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", a.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return fmt.Errorf("asking Docktrine: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("Docktrine answered %s", resp.Status)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// A host's record in moves.json.
const (
	moving = "moving"
	moved  = "moved"
	failed = "failed"
)

type moveRecord struct {
	Status string `json:"status"`
	Why    string `json:"why,omitempty"`
	// How its hostnames answered just before
	Before map[string]Seen `json:"before,omitempty"`
}

func (s *store) moves() (map[string]moveRecord, error) {
	m := map[string]moveRecord{}
	if err := s.read("moves.json", &m); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return m, nil
}

// movesStep lists what's left to move, "id hostnames" a line. A move a
// killed run left half done comes first, wherever its hostnames are now.
func movesStep(s *store, out io.Writer) error {
	var p Plan
	if err := s.read("plan.json", &p); err != nil {
		return err
	}
	m, err := s.moves()
	if err != nil {
		return err
	}
	for _, half := range []bool{true, false} {
		for _, h := range p.Hosts {
			if was := m[h.ID].Status == moving; was != half || (!was && (h.Class != ClassMove || h.Skipped)) {
				continue
			}
			fmt.Fprintf(out, "%s %s\n", h.ID, strings.Join(h.Hostnames, ", "))
		}
	}
	return nil
}

type moveResult struct {
	Changed bool   `json:"changed"`
	Loaded  bool   `json:"loaded"`
	Warning string `json:"warning"`
}

// moveStep moves one NPM host's hostnames to the load balancer, and back
// when they answer worse.
func moveStep(ctx context.Context, s *store, id string, certWait time.Duration, out io.Writer) error {
	var p Plan
	if err := s.read("plan.json", &p); err != nil {
		return err
	}
	var h *Host
	for i := range p.Hosts {
		if p.Hosts[i].ID == id {
			h = &p.Hosts[i]
		}
	}
	if h == nil {
		return fmt.Errorf("no host %q in the plan", id)
	}
	m, err := s.moves()
	if err != nil {
		return err
	}
	pr, a := newProber(), newAPI()
	rec := m[id]
	if rec.Status != moving || rec.Before == nil {
		rec = moveRecord{Status: moving, Before: pr.lookAll(ctx, h.Hostnames, 2)}
		var base map[string]Seen
		if s.read("baseline.json", &base) == nil {
			for _, n := range h.Hostnames {
				if w := worse(n, base[n], rec.Before[n]); w != "" {
					// Comparing with an outage would let anything through
					return exitCode{exitWorse, n + " doesn't answer as it did when the migration started (" + w + "), so it wasn't moved"}
				}
			}
		}
	}
	save := func(status, why string) error {
		rec.Status, rec.Why = status, why
		m[id] = rec
		return s.write("moves.json", m)
	}
	if err := save(moving, ""); err != nil {
		return err
	}

	why := ""
	for _, n := range h.Hostnames {
		var r moveResult
		if err := a.post(ctx, "/routes/move", map[string]any{"hostname": n, "to": "lb"}, &r); err != nil {
			why = err.Error()
			break
		}
		if r.Changed && !r.Loaded {
			why = "the load balancer isn't taking changes (see docktrine lb status)"
			break
		}
	}
	limit := map[string]time.Duration{}
	for _, n := range h.Hostnames {
		limit[n] = certWait
	}
	if why == "" {
		for n, w := range pr.until(ctx, rec.Before, limit) {
			why = n + ": " + w
		}
	}
	if why == "" {
		return save(moved, "")
	}

	// Back to NPM, which still has it
	var backErr error
	for _, n := range h.Hostnames {
		if err := a.post(ctx, "/routes/move", map[string]any{"hostname": n, "to": "npm"}, nil); err != nil {
			backErr = err
		}
	}
	if backErr != nil {
		// Still "moving": the next run tries again
		return exitCode{exitStuck, why + "\nand it couldn't go back to NPM: " + backErr.Error()}
	}
	for n := range limit {
		limit[n] = 30 * time.Second
	}
	still := pr.until(ctx, rec.Before, limit)
	if err := save(failed, why); err != nil {
		return err
	}
	for n, w := range still {
		return exitCode{exitStuck, why + "\nand back on NPM, " + n + " still answers worse: " + w}
	}
	return exitCode{exitWorse, why}
}

// unmoveStep puts every hostname NPM has back on it, while NPM is behind
// the load balancer: the gentle half of the way back.
func unmoveStep(ctx context.Context, s *store, out io.Writer) error {
	var p Plan
	if err := s.read("plan.json", &p); err != nil {
		return err
	}
	a := newAPI()
	var bad []string
	for _, h := range p.Hosts {
		for _, n := range h.OnLB {
			if err := a.post(ctx, "/routes/move", map[string]any{"hostname": n, "to": "npm"}, nil); err != nil {
				bad = append(bad, n+": "+err.Error())
				continue
			}
			fmt.Fprintf(out, "%s is back on NPM\n", n)
		}
	}
	// Its hostnames go through the moves again the next time
	if err := os.Remove(s.dir + "/moves.json"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(bad) > 0 {
		return errors.New(strings.Join(bad, "\n"))
	}
	return nil
}
