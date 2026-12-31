package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"backuppilot/internal/backup"
	"backuppilot/internal/configio"
	"backuppilot/internal/engine"
	"backuppilot/internal/scheduler"
	"backuppilot/internal/secure"
	"backuppilot/internal/storage"
	"backuppilot/internal/store"
)

// ============================ sources ============================

type sourceReq struct {
	Name    string               `json:"name"`
	Engine  string               `json:"engine"`
	Config  backup.SourceConfig  `json:"config"`
	Secrets backup.SourceSecrets `json:"secrets"`
}

type sourceView struct {
	*store.Source
	HasPassword bool   `json:"has_password"`
	URLRedacted string `json:"url_redacted,omitempty"`
	UsedBy      int    `json:"used_by"`
}

func (s *Server) viewSource(src *store.Source, plans []*store.Plan) sourceView {
	v := sourceView{Source: src}
	var sec backup.SourceSecrets
	if backup.OpenJSON(s.Box, src.SecretEnc, backup.AADSource, &sec) == nil {
		v.HasPassword = sec.Password != ""
		v.URLRedacted = redactURL(sec.URL)
	}
	for _, p := range plans {
		if p.SourceID == src.ID {
			v.UsedBy++
		}
	}
	return v
}

func redactURL(u string) string {
	if u == "" {
		return ""
	}
	at := strings.LastIndex(u, "@")
	scheme := strings.Index(u, "://")
	if at < 0 || scheme < 0 || at < scheme {
		return u
	}
	creds := u[scheme+3 : at]
	if i := strings.Index(creds, ":"); i >= 0 {
		creds = creds[:i] + ":••••••"
	}
	return u[:scheme+3] + creds + u[at:]
}

func (s *Server) listSources(w http.ResponseWriter, r *http.Request) {
	srcs, err := s.Store.ListSources(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	plans, _ := s.Store.ListPlans(r.Context())
	out := make([]sourceView, 0, len(srcs))
	for _, x := range srcs {
		out = append(out, s.viewSource(x, plans))
	}
	writeJSON(w, 200, out)
}

func (s *Server) getSource(w http.ResponseWriter, r *http.Request) {
	src, err := s.Store.GetSource(r.Context(), idParam(r))
	if err != nil {
		fail(w, err)
		return
	}
	plans, _ := s.Store.ListPlans(r.Context())
	writeJSON(w, 200, s.viewSource(src, plans))
}

// mergeSourceSecrets keeps stored secrets for fields left blank in an edit.
func (s *Server) mergeSourceSecrets(ctx context.Context, id int64, req *sourceReq) {
	if id == 0 {
		return
	}
	cur, err := s.Store.GetSource(ctx, id)
	if err != nil {
		return
	}
	var old backup.SourceSecrets
	if backup.OpenJSON(s.Box, cur.SecretEnc, backup.AADSource, &old) != nil {
		return
	}
	if req.Secrets.Password == "" {
		req.Secrets.Password = old.Password
	}
	if req.Secrets.URL == "" || req.Secrets.URL == redactURL(old.URL) {
		req.Secrets.URL = old.URL
	}
}

func validateSource(req *sourceReq) (*engine.Conn, error) {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 80 {
		return nil, badRequest("name is required (max 80 characters)")
	}
	switch req.Engine {
	case "postgres", "mysql", "mariadb", "mongodb", "redis":
	default:
		return nil, badRequest("engine must be postgres, mysql, mariadb, mongodb or redis")
	}
	if req.Config.Mode == "url" {
		req.Config.Host, req.Config.Port, req.Config.Username = "", 0, ""
		req.Secrets.Password = ""
	} else {
		req.Config.Mode = "fields"
		req.Secrets.URL = ""
	}
	c, err := backup.BuildConn(req.Engine, req.Config, req.Secrets)
	if err != nil {
		return nil, badRequest(err.Error())
	}
	if req.Config.Mode == "fields" && req.Config.Port == 0 {
		req.Config.Port = c.Port
	}
	return c, nil
}

func (s *Server) saveSource(w http.ResponseWriter, r *http.Request) {
	var req sourceReq
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	id := idParam(r)
	s.mergeSourceSecrets(r.Context(), id, &req)
	if _, err := validateSource(&req); err != nil {
		fail(w, err)
		return
	}
	cfg, _ := json.Marshal(req.Config)
	sec, err := backup.SealJSON(s.Box, req.Secrets, backup.AADSource)
	if err != nil {
		fail(w, err)
		return
	}
	src := &store.Source{ID: id, Name: req.Name, Engine: req.Engine, Config: cfg, SecretEnc: sec}
	if id != 0 {
		cur, err := s.Store.GetSource(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		src.ServerVersion = cur.ServerVersion
	}
	if err := s.Store.SaveSource(r.Context(), src); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, s.viewSource(src, nil))
}

func (s *Server) testSource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int64 `json:"id"`
		sourceReq
	}
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	if req.Name == "" {
		req.Name = "test"
	}
	s.mergeSourceSecrets(r.Context(), req.ID, &req.sourceReq)
	c, err := validateSource(&req.sourceReq)
	if err != nil {
		writeJSON(w, 200, engine.TestResult{Error: err.Error()})
		return
	}
	eng, err := s.Backup.Engine(req.Engine)
	if err != nil {
		fail(w, err)
		return
	}
	res := engine.Test(r.Context(), eng, c)
	if res.OK && req.ID != 0 {
		s.Store.SetSourceVersion(r.Context(), req.ID, res.ServerVersion)
	}
	writeJSON(w, 200, res)
}

func (s *Server) deleteSource(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteSource(r.Context(), idParam(r)); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ============================ destinations ============================

type destReq struct {
	Name    string          `json:"name"`
	Type    string          `json:"type"`
	Config  storage.Config  `json:"config"`
	Secrets storage.Secrets `json:"secrets"`
}

type destView struct {
	*store.Destination
	HasAccessKey      bool   `json:"has_access_key"`
	HasServiceAccount bool   `json:"has_service_account"`
	AccessKeyHint     string `json:"access_key_hint,omitempty"`
	UsedBy            int    `json:"used_by"`
	StoredBytes       int64  `json:"stored_bytes"`
	StoredCount       int    `json:"stored_count"`
}

func (s *Server) viewDest(ctx context.Context, d *store.Destination, plans []*store.Plan) destView {
	v := destView{Destination: d}
	var sec storage.Secrets
	if backup.OpenJSON(s.Box, d.SecretEnc, backup.AADDestination, &sec) == nil {
		v.HasAccessKey = sec.AccessKeyID != ""
		v.HasServiceAccount = sec.ServiceAccountJSON != ""
		if len(sec.AccessKeyID) > 4 {
			v.AccessKeyHint = "…" + sec.AccessKeyID[len(sec.AccessKeyID)-4:]
		}
	}
	for _, p := range plans {
		for _, id := range p.DestinationIDs {
			if id == d.ID {
				v.UsedBy++
			}
		}
	}
	s.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(size_bytes),0) FROM artifacts WHERE destination_id=? AND status='stored'`, d.ID).Scan(&v.StoredCount, &v.StoredBytes)
	return v
}

func (s *Server) listDestinations(w http.ResponseWriter, r *http.Request) {
	ds, err := s.Store.ListDestinations(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	plans, _ := s.Store.ListPlans(r.Context())
	out := make([]destView, 0, len(ds))
	for _, d := range ds {
		out = append(out, s.viewDest(r.Context(), d, plans))
	}
	writeJSON(w, 200, out)
}

func (s *Server) getDestination(w http.ResponseWriter, r *http.Request) {
	d, err := s.Store.GetDestination(r.Context(), idParam(r))
	if err != nil {
		fail(w, err)
		return
	}
	plans, _ := s.Store.ListPlans(r.Context())
	writeJSON(w, 200, s.viewDest(r.Context(), d, plans))
}

func (s *Server) mergeDestSecrets(ctx context.Context, id int64, req *destReq) {
	if id == 0 {
		return
	}
	cur, err := s.Store.GetDestination(ctx, id)
	if err != nil {
		return
	}
	var old storage.Secrets
	if backup.OpenJSON(s.Box, cur.SecretEnc, backup.AADDestination, &old) != nil {
		return
	}
	if req.Secrets.AccessKeyID == "" {
		req.Secrets.AccessKeyID = old.AccessKeyID
	}
	if req.Secrets.SecretAccessKey == "" {
		req.Secrets.SecretAccessKey = old.SecretAccessKey
	}
	if req.Secrets.ServiceAccountJSON == "" {
		req.Secrets.ServiceAccountJSON = old.ServiceAccountJSON
	}
}

func (s *Server) validateDest(req *destReq) error {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 80 {
		return badRequest("name is required (max 80 characters)")
	}
	if err := storage.ValidateConfig(req.Type, &req.Config); err != nil {
		return badRequest(err.Error())
	}
	switch req.Type {
	case "local":
		p, err := storage.ResolveLocalPath(req.Config.Path, s.Cfg.BackupRoot)
		if err != nil {
			return badRequest(err.Error())
		}
		req.Config.Path = p
		req.Secrets = storage.Secrets{}
	case "s3":
		req.Secrets.ServiceAccountJSON = ""
		if (req.Secrets.AccessKeyID == "") != (req.Secrets.SecretAccessKey == "") {
			return badRequest("provide both access key ID and secret access key (or neither to use an IAM role)")
		}
	case "gcs":
		req.Secrets.AccessKeyID, req.Secrets.SecretAccessKey = "", ""
		if j := strings.TrimSpace(req.Secrets.ServiceAccountJSON); j != "" {
			var probe struct {
				Type        string `json:"type"`
				ClientEmail string `json:"client_email"`
			}
			if json.Unmarshal([]byte(j), &probe) != nil || probe.Type != "service_account" {
				return badRequest("service account key must be the JSON key file of a service account")
			}
		}
	}
	return nil
}

func (s *Server) saveDestination(w http.ResponseWriter, r *http.Request) {
	var req destReq
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	id := idParam(r)
	s.mergeDestSecrets(r.Context(), id, &req)
	if err := s.validateDest(&req); err != nil {
		fail(w, err)
		return
	}
	var prevLifecycle bool
	if id != 0 {
		cur, err := s.Store.GetDestination(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		var oc storage.Config
		json.Unmarshal(cur.Config, &oc)
		prevLifecycle = oc.Lifecycle.Enabled
	}
	cfg, _ := json.Marshal(req.Config)
	sec, err := backup.SealJSON(s.Box, req.Secrets, backup.AADDestination)
	if err != nil {
		fail(w, err)
		return
	}
	d := &store.Destination{ID: id, Name: req.Name, Type: req.Type, Config: cfg, SecretEnc: sec}
	if err := s.Store.SaveDestination(r.Context(), d); err != nil {
		fail(w, err)
		return
	}
	resp := map[string]any{"destination": s.viewDest(r.Context(), d, nil)}
	if req.Type != "local" && (req.Config.Lifecycle.Enabled || prevLifecycle) {
		msg, err := s.lifecycle(r.Context(), d)
		if err != nil {
			resp["lifecycle_error"] = err.Error()
		} else {
			resp["lifecycle_message"] = msg
		}
	}
	writeJSON(w, 200, resp)
}

func (s *Server) lifecycle(ctx context.Context, d *store.Destination) (string, error) {
	drv, err := s.Backup.Driver(ctx, d)
	if err != nil {
		return "", err
	}
	lc, ok := drv.(storage.Lifecycler)
	if !ok {
		return "", badRequest("lifecycle rules are only supported for S3 and GCS")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return lc.ApplyLifecycle(ctx)
}

func (s *Server) applyLifecycle(w http.ResponseWriter, r *http.Request) {
	d, err := s.Store.GetDestination(r.Context(), idParam(r))
	if err != nil {
		fail(w, err)
		return
	}
	msg, err := s.lifecycle(r.Context(), d)
	if err != nil {
		fail(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, map[string]string{"message": msg})
}

func (s *Server) testDestination(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int64 `json:"id"`
		destReq
	}
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	if req.Name == "" {
		req.Name = "test"
	}
	s.mergeDestSecrets(r.Context(), req.ID, &req.destReq)
	if err := s.validateDest(&req.destReq); err != nil {
		writeJSON(w, 200, storage.TestResult{Error: err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	drv, err := storage.New(ctx, req.Type, req.Config, req.Secrets, storage.Options{BackupRoot: s.Cfg.BackupRoot})
	if err != nil {
		writeJSON(w, 200, storage.TestResult{Error: err.Error()})
		return
	}
	writeJSON(w, 200, drv.Test(ctx))
}

func (s *Server) deleteDestination(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteDestination(r.Context(), idParam(r)); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ============================ plans ============================

type planReq struct {
	Name           string          `json:"name"`
	SourceID       int64           `json:"source_id"`
	DestinationIDs []int64         `json:"destination_ids"`
	Enabled        bool            `json:"enabled"`
	SchedulePreset string          `json:"schedule_preset"`
	CronExpr       string          `json:"cron_expr"`
	Compression    string          `json:"compression"`
	Encrypt        bool            `json:"encrypt"`
	Passphrase     string          `json:"passphrase"`
	Retention      store.Retention `json:"retention"`
	TimeoutMinutes int             `json:"timeout_minutes"`
}

type planView struct {
	*store.Plan
	SourceName    string     `json:"source_name"`
	Engine        string     `json:"engine"`
	NextRun       *time.Time `json:"next_run"`
	LastRun       *store.Run `json:"last_run"`
	Running       bool       `json:"running"`
	HasPassphrase bool       `json:"has_passphrase"`
	Warnings      []string   `json:"warnings"`
}

func (s *Server) viewPlan(ctx context.Context, p *store.Plan, last map[int64]*store.Run) planView {
	v := planView{Plan: p, NextRun: s.Scheduler.Next(p.ID), Running: s.Backup.IsPlanRunning(p.ID), Warnings: []string{}}
	if src, err := s.Store.GetSource(ctx, p.SourceID); err == nil {
		v.SourceName, v.Engine = src.Name, src.Engine
	}
	if last != nil {
		v.LastRun = last[p.ID]
	}
	if p.Encrypt {
		var ps backup.PlanSecrets
		v.HasPassphrase = backup.OpenJSON(s.Box, p.SecretEnc, backup.AADPlan, &ps) == nil && ps.Passphrase != ""
	}
	v.Warnings = s.costWarnings(ctx, p)
	return v
}

// costWarnings flags retention/storage-class combinations that cause early-deletion
// fees or surprise deletions — a common source of cloud bill shock.
func (s *Server) costWarnings(ctx context.Context, p *store.Plan) []string {
	out := []string{}
	maxAge := backup.ApproxMaxAgeDays(p.Retention, scheduler.IntervalHours(p.CronExpr))
	if p.Retention.IsZero() {
		out = append(out, "No retention policy: backups are kept forever and storage will grow without limit.")
	}
	for _, id := range p.DestinationIDs {
		d, err := s.Store.GetDestination(ctx, id)
		if err != nil || d.Type == "local" {
			continue
		}
		var c storage.Config
		json.Unmarshal(d.Config, &c)
		if m := storage.MinStorageDays(d.Type, c.StorageClass); m > 0 && maxAge < m {
			out = append(out, fmt.Sprintf("%q uploads to %s (minimum %d days billed) but retention deletes backups after ~%d days: you will pay early-deletion fees.", d.Name, c.StorageClass, m, maxAge))
		}
		if storage.NeedsRehydration(d.Type, c.StorageClass) {
			out = append(out, fmt.Sprintf("%q uses %s: restores need a manual rehydration first (hours).", d.Name, c.StorageClass))
		}
		if !c.Lifecycle.Enabled {
			continue
		}
		for _, t := range c.Lifecycle.Transitions {
			if m := storage.MinStorageDays(d.Type, t.StorageClass); t.Days < maxAge && maxAge < t.Days+m {
				out = append(out, fmt.Sprintf("%q moves backups to %s after %d days, but retention deletes them at ~%d days (< %d + %d min. days): early-deletion fees apply.", d.Name, t.StorageClass, t.Days, maxAge, t.Days, m))
			}
			if storage.NeedsRehydration(d.Type, t.StorageClass) {
				out = append(out, fmt.Sprintf("%q moves older backups to %s: those need rehydration before restore.", d.Name, t.StorageClass))
			}
		}
		if e := c.Lifecycle.ExpireDays; e > 0 && e < maxAge {
			out = append(out, fmt.Sprintf("%q bucket lifecycle deletes objects after %d days, before the plan's retention (~%d days) would.", d.Name, e, maxAge))
		}
	}
	return out
}

func (s *Server) listPlans(w http.ResponseWriter, r *http.Request) {
	plans, err := s.Store.ListPlans(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	last, _ := s.Store.LastRuns(r.Context())
	out := make([]planView, 0, len(plans))
	for _, p := range plans {
		out = append(out, s.viewPlan(r.Context(), p, last))
	}
	writeJSON(w, 200, out)
}

func (s *Server) getPlan(w http.ResponseWriter, r *http.Request) {
	p, err := s.Store.GetPlan(r.Context(), idParam(r))
	if err != nil {
		fail(w, err)
		return
	}
	last, _ := s.Store.LastRuns(r.Context())
	writeJSON(w, 200, s.viewPlan(r.Context(), p, last))
}

func (s *Server) savePlan(w http.ResponseWriter, r *http.Request) {
	var req planReq
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	ctx := r.Context()
	id := idParam(r)
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 80 {
		fail(w, badRequest("name is required (max 80 characters)"))
		return
	}
	if _, err := s.Store.GetSource(ctx, req.SourceID); err != nil {
		fail(w, badRequest("select a database source"))
		return
	}
	if len(req.DestinationIDs) == 0 {
		fail(w, badRequest("select at least one storage destination"))
		return
	}
	seen := map[int64]bool{}
	dests := []int64{}
	for _, d := range req.DestinationIDs {
		if seen[d] {
			continue
		}
		if _, err := s.Store.GetDestination(ctx, d); err != nil {
			fail(w, badRequest(fmt.Sprintf("destination #%d not found", d)))
			return
		}
		seen[d] = true
		dests = append(dests, d)
	}
	if req.SchedulePreset == "" {
		req.SchedulePreset = "custom"
	}
	if req.CronExpr == "" {
		req.CronExpr = scheduler.Presets[req.SchedulePreset]
	}
	if _, err := scheduler.Validate(req.CronExpr); err != nil {
		fail(w, badRequest(err.Error()))
		return
	}
	switch req.Compression {
	case "":
		req.Compression = "zstd"
	case "zstd", "gzip", "none":
	default:
		fail(w, badRequest("compression must be zstd, gzip or none"))
		return
	}
	r0 := req.Retention
	if r0.KeepLast < 0 || r0.KeepDays < 0 || r0.KeepDaily < 0 || r0.KeepWeekly < 0 || r0.KeepMonthly < 0 || r0.KeepYearly < 0 {
		fail(w, badRequest("retention values cannot be negative"))
		return
	}
	if req.TimeoutMinutes <= 0 {
		req.TimeoutMinutes = 360
	}
	p := &store.Plan{ID: id, Name: req.Name, SourceID: req.SourceID, DestinationIDs: dests, Enabled: req.Enabled,
		SchedulePreset: req.SchedulePreset, CronExpr: strings.TrimSpace(req.CronExpr), Compression: req.Compression,
		Encrypt: req.Encrypt, Retention: req.Retention, TimeoutMinutes: req.TimeoutMinutes}
	if id != 0 {
		cur, err := s.Store.GetPlan(ctx, id)
		if err != nil {
			fail(w, err)
			return
		}
		p.SecretEnc = cur.SecretEnc
	}
	if req.Encrypt {
		if req.Passphrase != "" {
			if len(req.Passphrase) < 12 {
				fail(w, badRequest("encryption passphrase must be at least 12 characters"))
				return
			}
			p.SecretEnc, _ = backup.SealJSON(s.Box, backup.PlanSecrets{Passphrase: req.Passphrase}, backup.AADPlan)
		} else if len(p.SecretEnc) == 0 {
			fail(w, badRequest("set an encryption passphrase (store it somewhere safe: it is required to restore)"))
			return
		}
	}
	if err := s.Store.SavePlan(ctx, p); err != nil {
		fail(w, err)
		return
	}
	s.Scheduler.Upsert(p)
	writeJSON(w, 200, s.viewPlan(ctx, p, nil))
}

func (s *Server) previewPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CronExpr string `json:"cron_expr"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	sched, err := scheduler.Validate(req.CronExpr)
	if err != nil {
		writeJSON(w, 200, map[string]any{"error": err.Error()})
		return
	}
	var next []time.Time
	t := time.Now()
	for i := 0; i < 5; i++ {
		t = sched.Next(t)
		next = append(next, t)
	}
	writeJSON(w, 200, map[string]any{"next": next, "timezone": time.Local.String()})
}

func (s *Server) deletePlan(w http.ResponseWriter, r *http.Request) {
	id := idParam(r)
	if s.Backup.IsPlanRunning(id) {
		fail(w, badRequest("plan is running; cancel the run first"))
		return
	}
	if err := s.Store.DeletePlan(r.Context(), id); err != nil {
		fail(w, err)
		return
	}
	s.Scheduler.Remove(id)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) runPlan(w http.ResponseWriter, r *http.Request) {
	runID, err := s.Backup.Trigger(idParam(r), "manual")
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 202, map[string]int64{"run_id": runID})
}

// ============================ runs & artifacts ============================

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	runs, total, err := s.Store.ListRuns(r.Context(), store.RunFilter{
		PlanID: int64(queryInt(r, "plan_id", 0)), Status: r.URL.Query().Get("status"),
		Limit: queryInt(r, "limit", 50), Offset: queryInt(r, "offset", 0),
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"runs": runs, "total": total})
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	run, err := s.Store.GetRun(r.Context(), idParam(r))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, run)
}

func (s *Server) cancelRun(w http.ResponseWriter, r *http.Request) {
	if !s.Backup.Cancel(idParam(r)) {
		fail(w, badRequest("run is not active"))
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) listArtifacts(w http.ResponseWriter, r *http.Request) {
	where, args := "status='stored'", []any{}
	if pid := queryInt(r, "plan_id", 0); pid > 0 {
		where += " AND plan_id=?"
		args = append(args, pid)
	}
	arts, err := s.Store.ListArtifacts(r.Context(), where, args...)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, arts)
}

func (s *Server) downloadArtifact(w http.ResponseWriter, r *http.Request) {
	a, err := s.Store.GetArtifact(r.Context(), idParam(r))
	if err != nil {
		fail(w, err)
		return
	}
	if a.Status != "stored" {
		fail(w, badRequest("file is not available (status: "+a.Status+")"))
		return
	}
	rc, err := s.Backup.OpenArtifact(r.Context(), a)
	if err != nil {
		fail(w, badRequest(err.Error()))
		return
	}
	defer rc.Close()
	name := strings.NewReplacer(`"`, "", "\n", "", "\r", "").Replace(path.Base(a.ObjectKey))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if a.SizeBytes > 0 {
		w.Header().Set("Content-Length", fmt.Sprint(a.SizeBytes))
	}
	io.Copy(w, rc)
}

func (s *Server) restoreArtifact(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetSourceID int64  `json:"target_source_id"`
		TargetDatabase string `json:"target_database"`
		Passphrase     string `json:"passphrase"`
		Confirm        string `json:"confirm"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	target, err := s.Store.GetSource(r.Context(), req.TargetSourceID)
	if err != nil {
		fail(w, badRequest("select the target database source"))
		return
	}
	if strings.TrimSpace(req.Confirm) != target.Name {
		fail(w, badRequest(fmt.Sprintf("type the target source name %q to confirm: existing data will be overwritten", target.Name)))
		return
	}
	runID, err := s.Backup.Restore(backup.RestoreRequest{ArtifactID: idParam(r), TargetSourceID: target.ID,
		TargetDatabase: strings.TrimSpace(req.TargetDatabase), Passphrase: req.Passphrase})
	if err != nil {
		fail(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 202, map[string]int64{"run_id": runID})
}

// previewQuickRestore shows what a one-click restore of a backup run would overwrite.
func (s *Server) previewQuickRestore(w http.ResponseWriter, r *http.Request) {
	q, err := s.Backup.PlanQuickRestore(r.Context(), idParam(r))
	if err != nil {
		fail(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, q)
}

// quickRestore restores a backup run into its plan's own database using the fastest stored copy
// and the plan's saved passphrase. The client echoes the previewed source id, so a plan edited
// between preview and click is rejected instead of restoring somewhere unexpected.
func (s *Server) quickRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceID int64 `json:"source_id"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	q, err := s.Backup.PlanQuickRestore(r.Context(), idParam(r))
	if err != nil {
		fail(w, badRequest(err.Error()))
		return
	}
	if req.SourceID != q.SourceID {
		fail(w, badRequest("the plan's database changed since you opened this dialog: reopen it and try again"))
		return
	}
	runID, err := s.Backup.Restore(backup.RestoreRequest{ArtifactID: q.ArtifactID, TargetSourceID: q.SourceID})
	if err != nil {
		fail(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 202, map[string]int64{"run_id": runID})
}

// ============================ config export / import ============================

func (s *Server) exportConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IncludeSecrets bool   `json:"include_secrets"`
		Passphrase     string `json:"passphrase"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	doc, err := s.ConfigIO.Export(r.Context(), req.IncludeSecrets, req.Passphrase)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="backuppilot-config-%s.json"`, time.Now().UTC().Format("20060102-150405")))
	writeJSON(w, 200, doc)
}

func (s *Server) importConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Document   json.RawMessage `json:"document"`
		Passphrase string          `json:"passphrase"`
		Mode       string          `json:"mode"`
	}
	if err := decode(r, &req); err != nil {
		fail(w, err)
		return
	}
	if req.Mode != "replace" {
		req.Mode = "merge"
	}
	doc, err := configio.Decode(req.Document, req.Passphrase)
	if err != nil {
		fail(w, err)
		return
	}
	res, err := s.ConfigIO.Import(r.Context(), doc, req.Mode)
	if err != nil {
		fail(w, err)
		return
	}
	plans, _ := s.Store.ListPlans(r.Context())
	s.Scheduler.Sync(plans)
	writeJSON(w, 200, res)
}

func (s *Server) downloadSQLite(w http.ResponseWriter, r *http.Request) {
	tmp := filepath.Join(s.Cfg.DataDir, ".snapshot-"+secure.RandomToken(8)+".db")
	defer os.Remove(tmp)
	if err := s.Store.Snapshot(r.Context(), tmp); err != nil {
		fail(w, err)
		return
	}
	f, err := os.Open(tmp)
	if err != nil {
		fail(w, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="backuppilot-%s.db"`, time.Now().UTC().Format("20060102-150405")))
	io.Copy(w, f)
}

// ============================ system ============================

func (s *Server) system(w http.ResponseWriter, r *http.Request) {
	fp, _ := s.Store.GetSetting(r.Context(), "key_fingerprint")
	writeJSON(w, 200, map[string]any{
		"version":                s.Version,
		"timezone":               time.Local.String(),
		"data_dir":               s.Cfg.DataDir,
		"backup_root":            s.Cfg.BackupRoot,
		"backup_root_free_bytes": storage.FreeBytes(s.Cfg.BackupRoot),
		"max_concurrent":         s.Cfg.MaxConcurrent,
		"tools":                  engine.ToolVersions(s.Cfg.PGBinRoot),
		"key_fingerprint":        fp,
		"s3_classes":             storage.S3Classes,
		"gcs_classes":            storage.GCSClasses,
		"presets":                scheduler.Presets,
	})
}
