package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// LocalSocketName is the local admin socket, in Docktrine's data
// directory. It has no login: whoever can open it (root on the gateway,
// mode 0600) can see and repair the load balancer without going through
// it.
const LocalSocketName = "lb.sock"

// LocalSocketPath is where the server opens the local admin socket.
func LocalSocketPath() string {
	return filepath.Join(database.DataPath(), LocalSocketName)
}

// ServeLocal serves the local admin socket at path until ctx is done:
//
//	GET  /status
//	GET  /history?limit=N
//	POST /revert?version=N
//	POST /pause
//	POST /resume
//	POST /safe-mode
//	GET  /bans
//	POST /unban?address=<a> (all=true for every one)
func (m *Manager) ServeLocal(ctx context.Context, path string) error {
	// A socket left by a server that didn't stop cleanly
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return err
	}
	srv := &http.Server{Handler: m.localHandler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (m *Manager) localHandler() http.Handler {
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any, err error) {
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, ErrOff) {
				status = http.StatusConflict
			}
			w.WriteHeader(status)
			v = map[string]string{"error": err.Error()}
		}
		json.NewEncoder(w).Encode(v)
	}
	// Everything that changes the load balancer is in the audit log
	act := func(action string, run func(context.Context) (any, error), target func() string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			v, err := run(r.Context())
			outcome := database.AuditOK
			if err != nil {
				outcome = database.AuditFailed
			}
			m.db.RecordAudit(&database.AuditEvent{
				Actor: "command line", Via: "system", Action: action,
				Target: target(), Outcome: outcome,
			})
			reply(w, v, err)
		}
	}
	instance := func() string { return "lb:" + m.opts.InstanceName }

	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		st, err := m.Status(r.Context())
		reply(w, st, err)
	})
	mux.HandleFunc("GET /history", func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		h, err := m.History(limit)
		reply(w, h, err)
	})
	mux.HandleFunc("POST /revert", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
		if err != nil {
			reply(w, nil, fmt.Errorf("version must be a number"))
			return
		}
		act("lb.revert", func(ctx context.Context) (any, error) { return m.Revert(ctx, id, nil) },
			func() string { return instance() + "@" + strconv.FormatInt(id, 10) })(w, r)
	})
	mux.HandleFunc("POST /pause", act("lb.pause", func(ctx context.Context) (any, error) { return m.Pause(ctx) }, instance))
	mux.HandleFunc("POST /safe-mode", act("lb.safe_mode", func(ctx context.Context) (any, error) { return m.SafeMode(ctx) }, instance))
	mux.HandleFunc("POST /resume", act("lb.resume", func(ctx context.Context) (any, error) {
		if err := m.Resume(ctx); err != nil {
			return nil, err
		}
		return m.Status(ctx)
	}, instance))
	mux.HandleFunc("GET /bans", func(w http.ResponseWriter, r *http.Request) {
		list, _, err := m.Bans(r.Context(), "", 0)
		out := []lb.Ban{}
		for _, b := range list {
			out = append(out, b.Ban)
		}
		reply(w, out, err)
	})
	mux.HandleFunc("POST /unban", func(w http.ResponseWriter, r *http.Request) {
		address, target := "", "every ban"
		if r.URL.Query().Get("all") != "true" {
			var err error
			if address, err = lb.ParseBanAddress(r.URL.Query().Get("address")); err != nil {
				reply(w, nil, err)
				return
			}
			target = address
		}
		act("firewall.ban.lift", func(ctx context.Context) (any, error) { return m.LiftBans(ctx, address) },
			func() string { return target })(w, r)
	})
	return mux
}
