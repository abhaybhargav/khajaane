package main

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"slices"
	"strings"

	bolt "go.etcd.io/bbolt"
)

//go:embed web/*
var dashboardFiles embed.FS

type dashboardRole struct {
	Name       string   `json:"name"`
	Operations []string `json:"operations"`
}
type dashboardOperation struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}
type dashboardSnapshot struct {
	Roles        []dashboardRole      `json:"roles"`
	Operations   []dashboardOperation `json:"operations"`
	Events       []auditEntry         `json:"events"`
	AuditEnabled bool                 `json:"auditEnabled"`
}

func (b *broker) dashboard(auth *dashboardAuth) http.Handler {
	files, _ := fs.Sub(dashboardFiles, "web")
	mux := http.NewServeMux()
	static := http.FileServerFS(files)
	for _, path := range []string{"/dashboard.css", "/dashboard.js"} {
		mux.Handle("GET "+path, static)
	}
	mux.Handle("GET /{$}", auth.require(static, false))
	mux.HandleFunc("GET /login", auth.loginPage)
	mux.HandleFunc("POST /auth/login", auth.sameOrigin(auth.localLogin))
	mux.HandleFunc("POST /auth/logout", auth.sameOrigin(auth.logout))
	if auth.oidc != nil {
		mux.HandleFunc("GET /auth/oidc/start", auth.oidcStart)
		mux.HandleFunc("GET /auth/oidc/callback", auth.oidcCallback)
	}
	mux.Handle("GET /api/overview", auth.require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		snapshot, err := b.snapshot()
		if err != nil {
			http.Error(w, "Audit state unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snapshot)
	}), true))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "same-origin")
		if !strings.EqualFold(r.Host, auth.origin.Host) {
			http.Error(w, "Unrecognized dashboard host", http.StatusForbidden)
			return
		}
		if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") && r.URL.Path == "/api/overview" {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (b *broker) snapshot() (dashboardSnapshot, error) {
	view := dashboardSnapshot{
		AuditEnabled: b.db != nil, Roles: []dashboardRole{},
		Operations: []dashboardOperation{}, Events: []auditEntry{},
	}
	for name, role := range b.config.Roles {
		ops := append([]string{}, role.Operations...)
		slices.Sort(ops)
		view.Roles = append(view.Roles, dashboardRole{name, ops})
	}
	for name, op := range b.config.Operations {
		kind := "HTTP"
		if op.Postgres != nil {
			kind = "PostgreSQL"
		}
		view.Operations = append(view.Operations, dashboardOperation{name, kind})
	}
	slices.SortFunc(view.Roles, func(a, z dashboardRole) int { return strings.Compare(a.Name, z.Name) })
	slices.SortFunc(view.Operations, func(a, z dashboardOperation) int { return strings.Compare(a.Name, z.Name) })
	if b.db == nil {
		return view, nil
	}
	err := b.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(auditBucket)
		if bucket == nil {
			return nil
		}
		cur := bucket.Cursor()
		for key, value := cur.Last(); key != nil && len(view.Events) < 100; key, value = cur.Prev() {
			var entry auditEntry
			if err := json.Unmarshal(value, &entry); err != nil {
				return err
			}
			view.Events = append(view.Events, entry)
		}
		return nil
	})
	return view, err
}
