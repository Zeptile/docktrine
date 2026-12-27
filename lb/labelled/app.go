package main

import (
	"crypto/rand"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

//go:embed site
var site embed.FS

// serveApp is every host's backend:
//
//	shop.example.com    the app's page
//	api.example.com     its API, called by the page from another domain
//	spa.example.com     answers any path and method with 200, as a single-page
//	                    app does: the worst case for "the app answered it"
//	login.example.com   sends whoever isn't signed in to /login
func serveApp(addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("shop.example.com/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
			http.SetCookie(w, &http.Cookie{Name: "visit", Value: rand.Text(), Domain: "example.com", Path: "/"})
		}
		http.ServeFileFS(w, r, site, "site/"+name)
	})
	mux.HandleFunc("spa.example.com/", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<!doctype html><title>App</title><div id=root></div>")
	})
	mux.HandleFunc("login.example.com/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/login" {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		io.WriteString(w, "<!doctype html><title>Sign in</title>")
	})

	api := http.NewServeMux()
	ok := func(v any) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
		}
	}
	class := map[string]any{"id": "c1a9", "name": "Morning yoga", "seats": 12}
	api.HandleFunc("GET /api/classes", ok([]any{class}))
	api.HandleFunc("GET /api/classes/{id}", ok(class))
	api.HandleFunc("GET /api/search", ok([]any{class}))
	api.HandleFunc("POST /api/bookings", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			SessionID string `json:"sessionId"`
			Seat      int    `json:"seat"`
		}
		if json.NewDecoder(r.Body).Decode(&b) != nil || b.SessionID == "" {
			http.Error(w, "sessionId is missing", http.StatusBadRequest)
			return
		}
		u := strings.ToLower(rand.Text())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"id":"%s-%s"}`, u[:8], u[8:12])
	})
	api.HandleFunc("PATCH /api/bookings/{id}", ok(map[string]any{"changed": true}))
	api.HandleFunc("DELETE /api/bookings/{id}", ok(map[string]any{"cancelled": true}))
	api.HandleFunc("PUT /api/profile", ok(map[string]any{"saved": true}))
	api.HandleFunc("POST /api/reviews", ok(map[string]any{"posted": true}))
	api.HandleFunc("POST /api/import", ok(map[string]any{"rows": 2}))
	api.HandleFunc("POST /api/track", ok(map[string]any{}))
	api.HandleFunc("POST /api/support", ok(map[string]any{"sent": true}))
	api.HandleFunc("PATCH /api/admin/hours", ok(map[string]any{"saved": true}))
	api.HandleFunc("POST /api/hooks/payments", ok(map[string]any{"received": true}))
	mux.HandleFunc("api.example.com/", func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o == "http://shop.example.com" {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", o)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Headers", "content-type")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		api.ServeHTTP(w, r)
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	return srv.ListenAndServe()
}
