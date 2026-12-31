// Package api exposes the JSON HTTP API and serves the embedded web UI.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"backuppilot/internal/auth"
	"backuppilot/internal/backup"
	"backuppilot/internal/config"
	"backuppilot/internal/configio"
	"backuppilot/internal/notify"
	"backuppilot/internal/scheduler"
	"backuppilot/internal/secure"
	"backuppilot/internal/store"
)

type Server struct {
	Cfg       *config.Config
	Store     *store.Store
	Box       *secure.Box
	Auth      *auth.Auth
	Backup    *backup.Service
	Scheduler *scheduler.Scheduler
	ConfigIO  *configio.IO
	Notifier  *notify.Notifier
	Version   string
	WebFS     fs.FS
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	r.Use(securityHeaders)

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Store.DB.PingContext(r.Context()); err != nil {
			http.Error(w, "db error", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})

	r.Route("/api", func(r chi.Router) {
		r.Use(auth.CSRFGuard(writeErr))
		r.Use(noStore)
		r.Use(middleware.RequestSize(4 << 20)) // config imports and SA keys are small
		r.Post("/auth/login", s.login)
		r.Post("/auth/logout", s.logout)

		allow := map[string]bool{"/api/auth/me": true, "/api/auth/password": true}
		r.Group(func(r chi.Router) {
			r.Use(s.Auth.Require(allow, writeErr))
			r.Get("/auth/me", s.me)
			r.Post("/auth/password", s.changePassword)

			r.Get("/dashboard", s.dashboard)
			r.Get("/system", s.system)

			r.Get("/sources", s.listSources)
			r.Post("/sources", s.saveSource)
			r.Post("/sources/test", s.testSource)
			r.Get("/sources/{id}", s.getSource)
			r.Put("/sources/{id}", s.saveSource)
			r.Delete("/sources/{id}", s.deleteSource)

			r.Get("/destinations", s.listDestinations)
			r.Post("/destinations", s.saveDestination)
			r.Post("/destinations/test", s.testDestination)
			r.Get("/destinations/{id}", s.getDestination)
			r.Put("/destinations/{id}", s.saveDestination)
			r.Delete("/destinations/{id}", s.deleteDestination)
			r.Post("/destinations/{id}/lifecycle", s.applyLifecycle)

			r.Get("/plans", s.listPlans)
			r.Post("/plans", s.savePlan)
			r.Post("/plans/preview", s.previewPlan)
			r.Get("/plans/{id}", s.getPlan)
			r.Put("/plans/{id}", s.savePlan)
			r.Delete("/plans/{id}", s.deletePlan)
			r.Post("/plans/{id}/run", s.runPlan)

			r.Get("/runs", s.listRuns)
			r.Get("/runs/{id}", s.getRun)
			r.Post("/runs/{id}/cancel", s.cancelRun)
			r.Get("/runs/{id}/quick-restore", s.previewQuickRestore)
			r.Post("/runs/{id}/quick-restore", s.quickRestore)
			r.Get("/artifacts", s.listArtifacts)
			r.Get("/artifacts/{id}/download", s.downloadArtifact)
			r.Post("/artifacts/{id}/restore", s.restoreArtifact)

			r.Get("/settings/notifications", s.getNotify)
			r.Put("/settings/notifications", s.putNotify)
			r.Post("/settings/notifications/test", s.testNotify)
			r.Post("/config/export", s.exportConfig)
			r.With(middleware.RequestSize(8<<20)).Post("/config/import", s.importConfig)
			r.Get("/config/sqlite", s.downloadSQLite)
		})
		r.NotFound(func(w http.ResponseWriter, r *http.Request) { writeErr(w, 404, "not found") })
	})

	r.Handle("/*", s.spa())
	return r
}

// spa serves the embedded React build, falling back to index.html for client routes.
func (s *Server) spa() http.Handler {
	files := http.FileServer(http.FS(s.WebFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if f, err := s.WebFS.Open(p); err == nil {
				st, _ := f.Stat()
				f.Close()
				if st != nil && !st.IsDir() {
					if strings.HasPrefix(p, "assets/") {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					}
					files.ServeHTTP(w, r)
					return
				}
			}
		}
		idx, err := fs.ReadFile(s.WebFS, "index.html")
		if err != nil {
			http.Error(w, "web UI not built", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(idx)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// ---------------- helpers ----------------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// fail maps errors to HTTP codes; unexpected errors are logged, not leaked.
func fail(w http.ResponseWriter, err error) {
	var ue *store.UserError
	var rl *auth.RateLimitError
	switch {
	case errors.As(err, &ue):
		writeErr(w, http.StatusBadRequest, ue.Msg)
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", strconv.Itoa(int(rl.Wait.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, rl.Error())
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, backup.ErrAlreadyRunning):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		slog.Error("request failed", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error: "+err.Error())
	}
}

func badRequest(msg string) error { return &store.UserError{Msg: msg} }

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return badRequest("request body is empty")
		}
		return badRequest("invalid JSON: " + err.Error())
	}
	return nil
}

func idParam(r *http.Request) int64 {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id
}

func queryInt(r *http.Request, k string, def int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(k)); err == nil {
		return v
	}
	return def
}

// ---------------- auth ----------------

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	u, err := s.Auth.Login(w, r, req.Username, req.Password)
	if errors.Is(err, auth.ErrInvalid) {
		time.Sleep(300 * time.Millisecond)
		writeErr(w, http.StatusUnauthorized, err.Error())
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	slog.Info("login", "user", u.Username, "ip", s.Auth.ClientIP(r))
	writeJSON(w, 200, map[string]any{"username": u.Username, "must_change_password": u.MustChangePassword})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.Auth.Logout(w, r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	writeJSON(w, 200, map[string]any{"username": sess.User.Username, "must_change_password": sess.User.MustChangePassword, "version": s.Version})
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	var req struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	ip := s.Auth.ClientIP(r)
	if wait := s.Auth.Limiter.Blocked(ip); wait > 0 {
		fail(w, &auth.RateLimitError{Wait: wait})
		return
	}
	if !secure.VerifyPassword(req.Current, sess.User.PasswordHash) {
		s.Auth.Limiter.Fail(ip)
		writeErr(w, http.StatusBadRequest, "current password is incorrect")
		return
	}
	if err := ValidatePassword(req.New, sess.User.Username); err != nil {
		fail(w, err)
		return
	}
	if req.New == req.Current {
		writeErr(w, http.StatusBadRequest, "new password must be different from the current one")
		return
	}
	if err := s.Store.SetPassword(r.Context(), sess.User.ID, secure.HashPassword(req.New), false); err != nil {
		fail(w, err)
		return
	}
	s.Store.DeleteUserSessions(r.Context(), sess.User.ID, sess.TokenHash) // log out other sessions
	slog.Info("password changed", "user", sess.User.Username)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func ValidatePassword(pw, username string) error {
	if len(pw) < 10 {
		return badRequest("password must be at least 10 characters")
	}
	if len(pw) > 256 {
		return badRequest("password is too long")
	}
	if strings.EqualFold(pw, username) || strings.Contains(strings.ToLower(pw), "password") || strings.EqualFold(pw, "backuppilot") {
		return badRequest("password is too easy to guess")
	}
	return nil
}

// ---------------- dashboard & system ----------------

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st, err := s.Store.Stats(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	plans, _ := s.Store.ListPlans(ctx)
	last, _ := s.Store.LastRuns(ctx)
	recent, _, _ := s.Store.ListRuns(ctx, store.RunFilter{Limit: 10})
	type up struct {
		PlanID int64      `json:"plan_id"`
		Name   string     `json:"name"`
		Next   *time.Time `json:"next_run"`
	}
	var upcoming []up
	failing := []string{}
	for _, p := range plans {
		if n := s.Scheduler.Next(p.ID); n != nil {
			upcoming = append(upcoming, up{p.ID, p.Name, n})
		}
		if lr := last[p.ID]; lr != nil && (lr.Status == "failed" || lr.Status == "partial") {
			failing = append(failing, p.Name)
		}
	}
	srcs, _ := s.Store.ListSources(ctx)
	dsts, _ := s.Store.ListDestinations(ctx)
	writeJSON(w, 200, map[string]any{
		"stats": st, "plans": len(plans), "sources": len(srcs), "destinations": len(dsts),
		"upcoming": upcoming, "recent_runs": recent, "failing_plans": failing,
	})
}

// ---------------- notifications ----------------

const notifyKey = "notifications"

func (s *Server) LoadNotify(ctx context.Context) (*notify.Settings, error) {
	v, err := s.Store.GetSetting(ctx, notifyKey)
	if errors.Is(err, store.ErrNotFound) {
		return &notify.Settings{Kind: "generic", OnFailure: true}, nil
	}
	if err != nil {
		return nil, err
	}
	var ns notify.Settings
	if err := backup.OpenJSON(s.Box, []byte(v), backup.AADSettings, &ns); err != nil {
		return nil, err
	}
	return &ns, nil
}

func (s *Server) SaveNotify(ctx context.Context, ns *notify.Settings) error {
	b, err := backup.SealJSON(s.Box, ns, backup.AADSettings)
	if err != nil {
		return err
	}
	return s.Store.SetSetting(ctx, notifyKey, string(b))
}

func (s *Server) getNotify(w http.ResponseWriter, r *http.Request) {
	ns, err := s.LoadNotify(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	out := *ns
	out.WebhookURL = maskURL(ns.WebhookURL)
	writeJSON(w, 200, map[string]any{"settings": out, "configured": ns.WebhookURL != ""})
}

func (s *Server) putNotify(w http.ResponseWriter, r *http.Request) {
	var req notify.Settings
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	cur, _ := s.LoadNotify(r.Context())
	if req.WebhookURL == maskURL(cur.WebhookURL) { // unchanged masked value
		req.WebhookURL = cur.WebhookURL
	}
	if req.WebhookURL != "" && !strings.HasPrefix(req.WebhookURL, "https://") && !strings.HasPrefix(req.WebhookURL, "http://") {
		fail(w, badRequest("webhook URL must start with https://"))
		return
	}
	if req.Kind == "" {
		req.Kind = "generic"
	}
	if err := s.SaveNotify(r.Context(), &req); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) testNotify(w http.ResponseWriter, r *http.Request) {
	ns, err := s.LoadNotify(r.Context())
	if err != nil || ns.WebhookURL == "" {
		fail(w, badRequest("save a webhook URL first"))
		return
	}
	err = s.Notifier.Send(r.Context(), ns, notify.Event{Kind: "test", Plan: "test notification", Status: "success", Duration: "0s"})
	if err != nil {
		fail(w, badRequest("webhook failed: "+err.Error()))
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func maskURL(u string) string {
	if u == "" {
		return ""
	}
	if i := strings.Index(u[min(len(u), 8):], "/"); i >= 0 {
		return u[:8+i] + "/••••••"
	}
	return "••••••"
}
