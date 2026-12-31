package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"

	"backuppilot/internal/config"
	"backuppilot/internal/notify"
	"backuppilot/internal/secure"
	"backuppilot/internal/storage"
	"backuppilot/internal/store"
)

type Service struct {
	Store        *store.Store
	Box          *secure.Box
	Cfg          *config.Config
	Notifier     *notify.Notifier
	S3PartSize   int64
	StallTimeout time.Duration

	sem     chan struct{}
	mu      sync.Mutex
	running map[int64]context.CancelCauseFunc // run id -> cancel
	planRun map[int64]int64                   // plan id -> active run id
	wg      sync.WaitGroup
}

func NewService(st *store.Store, box *secure.Box, cfg *config.Config, n *notify.Notifier) *Service {
	return &Service{
		Store: st, Box: box, Cfg: cfg, Notifier: n,
		S3PartSize: 32 << 20, StallTimeout: 15 * time.Minute,
		sem:     make(chan struct{}, cfg.MaxConcurrent),
		running: map[int64]context.CancelCauseFunc{},
		planRun: map[int64]int64{},
	}
}

var ErrAlreadyRunning = errors.New("a backup for this plan is already running")

// Trigger starts a backup asynchronously and returns the run id.
func (s *Service) Trigger(planID int64, trigger string) (int64, error) {
	ctx := context.Background()
	p, err := s.Store.GetPlan(ctx, planID)
	if err != nil {
		return 0, err
	}
	src, err := s.Store.GetSource(ctx, p.SourceID)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	if _, busy := s.planRun[planID]; busy {
		s.mu.Unlock()
		return 0, ErrAlreadyRunning
	}
	pid := p.ID
	run := &store.Run{PlanID: &pid, PlanName: p.Name, Kind: "backup", Trigger: trigger, Status: "running",
		Engine: src.Engine, Compression: p.Compression, Encrypted: p.Encrypt}
	if err := s.Store.CreateRun(ctx, run); err != nil {
		s.mu.Unlock()
		return 0, err
	}
	timeout := time.Duration(max(p.TimeoutMinutes, 1)) * time.Minute
	rctx, cancel := context.WithCancelCause(context.Background())
	s.running[run.ID] = cancel
	s.planRun[planID] = run.ID
	s.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.running, run.ID)
			delete(s.planRun, planID)
			s.mu.Unlock()
			cancel(nil)
		}()
		s.sem <- struct{}{} // global concurrency limit
		defer func() { <-s.sem }()
		tctx, tcancel := context.WithTimeoutCause(rctx, timeout, fmt.Errorf("run exceeded the plan timeout of %s", timeout))
		defer tcancel()
		s.runBackup(tctx, run, p, src)
	}()
	return run.ID, nil
}

func (s *Service) Cancel(runID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.running[runID]; ok {
		c(errors.New("cancelled by user"))
		return true
	}
	return false
}

func (s *Service) IsPlanRunning(planID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.planRun[planID]
	return ok
}

// Shutdown cancels running jobs and waits (bounded) for them to record their state.
func (s *Service) Shutdown(timeout time.Duration) {
	s.mu.Lock()
	for _, c := range s.running {
		c(errors.New("BackupPilot is shutting down"))
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// ---------------------------------------------------------------- run log

type runLog struct {
	mu  sync.Mutex
	b   strings.Builder
	max int
}

func (l *runLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.b.Len() < l.max {
		l.b.Write(p)
		if l.b.Len() >= l.max {
			l.b.WriteString("\n… log truncated …\n")
		}
	}
	return len(p), nil
}

func (l *runLog) Printf(format string, a ...any) {
	fmt.Fprintf(l, "%s  %s\n", time.Now().UTC().Format("15:04:05"), fmt.Sprintf(format, a...))
}

func (l *runLog) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// ---------------------------------------------------------------- stream plumbing

// progressWriter counts bytes, hashes them and records the last activity time.
type progressWriter struct {
	w    io.Writer
	h    hash.Hash
	n    atomic.Int64
	last atomic.Int64
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	if p.h != nil {
		p.h.Write(b[:n])
	}
	p.n.Add(int64(n))
	p.last.Store(time.Now().UnixNano())
	return n, err
}

// fanout writes to all live destination pipes; a failed destination is dropped
// without aborting the others. It errors only when every destination failed.
type fanout struct {
	sinks []*sink
}

type sink struct {
	pw  *io.PipeWriter
	err error
}

func (f *fanout) Write(p []byte) (int, error) {
	alive := 0
	for _, s := range f.sinks {
		if s.err != nil {
			continue
		}
		if _, err := s.pw.Write(p); err != nil {
			s.err = err
			continue
		}
		alive++
	}
	if alive == 0 {
		return 0, errors.New("all destinations failed")
	}
	return len(p), nil
}

func (f *fanout) close(err error) {
	for _, s := range f.sinks {
		if err != nil {
			s.pw.CloseWithError(err)
		} else {
			s.pw.Close()
		}
	}
}

func compressWriter(w io.Writer, algo string) (io.WriteCloser, string, error) {
	switch algo {
	case "zstd", "":
		zw, err := zstd.NewWriter(w, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(2))
		return zw, ".zst", err
	case "gzip":
		gw, err := gzip.NewWriterLevel(w, gzip.DefaultCompression)
		return gw, ".gz", err
	case "none":
		return nopCloser{w}, "", nil
	}
	return nil, "", fmt.Errorf("unknown compression %q", algo)
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

func decompressReader(r io.Reader, algo string) (io.ReadCloser, error) {
	switch algo {
	case "zstd", "":
		zr, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
		if err != nil {
			return nil, err
		}
		return zr.IOReadCloser(), nil
	case "gzip":
		return gzip.NewReader(r)
	case "none":
		return io.NopCloser(r), nil
	}
	return nil, fmt.Errorf("unknown compression %q", algo)
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func Slug(s string) string {
	s = strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if s == "" {
		s = "backup"
	}
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}

// ---------------------------------------------------------------- backup

type destJob struct {
	dest *store.Destination
	drv  storage.Driver
	art  *store.Artifact
	n    int64
	err  error
}

func (s *Service) runBackup(ctx context.Context, run *store.Run, p *store.Plan, src *store.Source) {
	lg := &runLog{max: 256 * 1024}
	lg.Printf("backup started (plan %q, trigger %s)", p.Name, run.Trigger)
	fail := func(err error) {
		if c := context.Cause(ctx); c != nil && ctx.Err() != nil {
			err = fmt.Errorf("%w (%v)", err, c)
		}
		run.Status = "failed"
		run.Error = err.Error()
		run.SHA256, run.SizeBytes = "", 0
		lg.Printf("ERROR: %v", err)
		run.Log = lg.String()
		s.Store.FinishRun(context.Background(), run)
		s.notify(run)
	}

	conn, err := s.sourceConn(src)
	if err != nil {
		fail(err)
		return
	}
	eng, err := s.Engine(src.Engine)
	if err != nil {
		fail(err)
		return
	}
	passphrase := ""
	if p.Encrypt {
		var ps PlanSecrets
		if err := OpenJSON(s.Box, p.SecretEnc, AADPlan, &ps); err != nil || ps.Passphrase == "" {
			fail(fmt.Errorf("encryption enabled but passphrase unavailable: %v", err))
			return
		}
		passphrase = ps.Passphrase
	}

	// Resolve destinations up front.
	var jobs []*destJob
	for _, did := range p.DestinationIDs {
		d, err := s.Store.GetDestination(ctx, did)
		if err != nil {
			lg.Printf("destination #%d: %v", did, err)
			continue
		}
		drv, err := s.Driver(ctx, d)
		if err != nil {
			lg.Printf("destination %q: %v", d.Name, err)
			continue
		}
		jobs = append(jobs, &destJob{dest: d, drv: drv})
	}
	if len(jobs) == 0 {
		fail(errors.New("no usable destinations"))
		return
	}

	// File name: <plan-slug>/<plan-slug>_<UTC timestamp><ext>[.zst][.enc]
	stamp := run.StartedAt.UTC().Format("20060102-150405Z")
	extByEngine := map[string]string{"postgres": ".dump", "mysql": ".sql", "mariadb": ".sql", "mongodb": ".archive", "redis": ".redis"}
	_, cext, err := compressWriter(io.Discard, p.Compression)
	if err != nil {
		fail(err)
		return
	}
	key := fmt.Sprintf("%s/%s_%s%s%s", Slug(p.Name), Slug(p.Name), stamp, extByEngine[src.Engine], cext)
	if p.Encrypt {
		key += ".enc"
	}
	run.Filename = key

	// Start one streaming uploader per destination.
	fo := &fanout{}
	var upWG sync.WaitGroup
	for _, j := range jobs {
		pr, pw := io.Pipe()
		fo.sinks = append(fo.sinks, &sink{pw: pw})
		did := j.dest.ID
		j.art = &store.Artifact{RunID: run.ID, PlanID: run.PlanID, DestinationID: &did, DestinationName: j.dest.Name,
			ObjectKey: key, StorageClass: j.drv.StorageClass(), Status: "uploading"}
		s.Store.CreateArtifact(ctx, j.art)
		upWG.Add(1)
		go func(j *destJob, pr *io.PipeReader) {
			defer upWG.Done()
			j.n, j.err = j.drv.Put(ctx, key, pr)
			if j.err != nil {
				pr.CloseWithError(j.err)
			} else {
				// drain anything left so the writer never blocks (should be nothing)
				io.Copy(io.Discard, pr)
				pr.Close()
			}
		}(j, pr)
	}

	// Pipeline: dump -> raw counter -> compressor -> [encryptor] -> hash/progress -> fanout
	hasher := sha256.New()
	out := &progressWriter{w: fo, h: hasher}
	out.last.Store(time.Now().UnixNano())
	var encW io.WriteCloser
	var compTarget io.Writer = out
	if p.Encrypt {
		if encW, err = secure.NewEncryptWriter(out, passphrase); err != nil {
			fo.close(err)
			upWG.Wait()
			fail(err)
			return
		}
		compTarget = encW
	}
	compW, _, _ := compressWriter(compTarget, p.Compression)
	raw := &progressWriter{w: compW}
	raw.last.Store(time.Now().UnixNano())

	// Stall watchdog: abort if no bytes flow for StallTimeout (hung upload or dump).
	wctx, wcancel := context.WithCancelCause(ctx)
	defer wcancel(nil)
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-wctx.Done():
				return
			case <-t.C:
				lastActivity := max(raw.last.Load(), out.last.Load())
				if time.Since(time.Unix(0, lastActivity)) > s.StallTimeout {
					wcancel(fmt.Errorf("stalled: no data flowed for %s", s.StallTimeout))
					return
				}
			}
		}
	}()

	info, dumpErr := eng.Dump(wctx, conn, raw, lg)
	if info != nil {
		run.ServerVersion, run.ClientTool = info.ServerVersion, info.ClientTool
	}
	if dumpErr == nil && raw.n.Load() == 0 {
		dumpErr = errors.New("dump tool exited successfully but produced no data")
	}
	if dumpErr == nil {
		if err := compW.Close(); err != nil {
			dumpErr = fmt.Errorf("compress: %w", err)
		}
	}
	if dumpErr == nil && encW != nil {
		if err := encW.Close(); err != nil {
			dumpErr = fmt.Errorf("encrypt: %w", err)
		}
	}
	if dumpErr != nil && wctx.Err() != nil {
		dumpErr = fmt.Errorf("%v (%v)", dumpErr, context.Cause(wctx))
	}
	fo.close(dumpErr)
	upWG.Wait()
	wcancel(nil)

	run.SizeBytes = out.n.Load()
	run.SHA256 = hex.EncodeToString(hasher.Sum(nil))
	lg.Printf("dump finished: %s raw, %s stored (%s)", human(raw.n.Load()), human(run.SizeBytes), strings.TrimPrefix(cextOr(p.Compression), "."))

	okCount := 0
	for _, j := range jobs {
		a := j.art
		a.SizeBytes = j.n
		switch {
		case dumpErr != nil:
			a.Status, a.Error = "failed", "dump failed"
			if j.err == nil { // uploader may have succeeded on a truncated stream: remove it
				j.drv.Delete(context.Background(), key)
			}
		case j.err != nil:
			a.Status, a.Error = "failed", j.err.Error()
			lg.Printf("destination %q FAILED: %v", j.dest.Name, j.err)
		case j.n != run.SizeBytes:
			a.Status, a.Error = "failed", fmt.Sprintf("size mismatch: wrote %d of %d bytes", j.n, run.SizeBytes)
			lg.Printf("destination %q FAILED: %s", j.dest.Name, a.Error)
			j.drv.Delete(context.Background(), key)
		default:
			a.Status = "stored"
			okCount++
			lg.Printf("destination %q: stored %s (%s)", j.dest.Name, key, human(j.n))
		}
		s.Store.UpdateArtifact(context.Background(), a)
	}

	if dumpErr != nil {
		fail(dumpErr)
		return
	}
	if okCount == 0 {
		fail(errors.New("upload failed on every destination"))
		return
	}

	// Self-describing sidecar manifest + retention, per successful destination.
	man := &storage.Manifest{
		Tool: "BackupPilot", Plan: p.Name, Source: src.Name, Engine: src.Engine,
		ServerVersion: run.ServerVersion, ClientTool: run.ClientTool, File: key,
		SizeBytes: run.SizeBytes, SHA256: run.SHA256, Compression: p.Compression, Encrypted: p.Encrypt,
		CreatedAt: run.StartedAt.Format(time.RFC3339), RestoreHint: restoreHint(src.Engine, p.Compression, p.Encrypt),
	}
	bctx := context.Background()
	for _, j := range jobs {
		if j.art.Status != "stored" {
			continue
		}
		if _, err := j.drv.Put(bctx, key+".manifest.json", strings.NewReader(string(man.JSON()))); err != nil {
			lg.Printf("destination %q: manifest upload failed: %v", j.dest.Name, err)
		}
		s.applyRetention(bctx, p, j.dest, j.drv, lg)
	}

	if okCount == len(jobs) && len(jobs) == len(p.DestinationIDs) {
		run.Status = "success"
	} else {
		run.Status = "partial"
		run.Error = fmt.Sprintf("stored on %d of %d destinations", okCount, len(p.DestinationIDs))
	}
	lg.Printf("backup %s in %s", run.Status, time.Since(run.StartedAt).Round(time.Second))
	run.Log = lg.String()
	s.Store.FinishRun(bctx, run)
	s.Store.SetSourceVersion(bctx, src.ID, run.ServerVersion)
	s.notify(run)
}

func cextOr(c string) string {
	if c == "" {
		return "zstd"
	}
	return c
}

func restoreHint(eng, comp string, enc bool) string {
	var steps []string
	if enc {
		steps = append(steps, "backuppilot decrypt -in FILE -out FILE.dec  (passphrase via BP_PASSPHRASE env)")
	}
	if eng == "redis" {
		return "BP_PASSPHRASE=... BP_REDIS_URL=redis://[:PASSWORD@]HOST:6379 backuppilot redis-restore -in FILE  (handles .zst/.gz/.enc itself)"
	}
	switch comp {
	case "zstd", "":
		steps = append(steps, "zstd -d FILE")
	case "gzip":
		steps = append(steps, "gunzip FILE")
	}
	switch eng {
	case "postgres":
		steps = append(steps, "pg_restore --clean --if-exists --no-owner -d DBNAME FILE")
	case "mysql", "mariadb":
		steps = append(steps, "mysql DBNAME < FILE")
	case "mongodb":
		steps = append(steps, "mongorestore --archive=FILE --drop")
	}
	return strings.Join(steps, "  →  ")
}

// applyRetention deletes old artifacts for (plan, destination). Errors on one
// item never stop the rest; a file that is already gone counts as deleted.
func (s *Service) applyRetention(ctx context.Context, p *store.Plan, d *store.Destination, drv storage.Driver, lg *runLog) {
	if p.Retention.IsZero() {
		return
	}
	items, err := s.Store.ListArtifacts(ctx, `plan_id=? AND destination_id=? AND status='stored'`, p.ID, d.ID)
	if err != nil {
		lg.Printf("retention: %v", err)
		return
	}
	keep := SelectKeep(items, p.Retention, time.Now())
	deleted := 0
	for _, a := range items {
		if keep[a.ID] {
			continue
		}
		if err := drv.Delete(ctx, a.ObjectKey); err != nil && !errors.Is(err, storage.ErrNotFound) {
			lg.Printf("retention: could not delete %s on %q: %v", a.ObjectKey, d.Name, err)
			continue
		}
		drv.Delete(ctx, a.ObjectKey+".manifest.json")
		t := time.Now().UTC()
		a.Status, a.DeletedAt = "deleted", &t
		s.Store.UpdateArtifact(ctx, a)
		deleted++
	}
	lg.Printf("retention on %q: kept %d, deleted %d", d.Name, len(keep), deleted)
}

func (s *Service) notify(run *store.Run) {
	if s.Notifier == nil {
		return
	}
	go s.Notifier.RunFinished(context.Background(), notify.Event{
		Kind: run.Kind, Plan: run.PlanName, Status: run.Status, Error: run.Error,
		SizeBytes: run.SizeBytes, Duration: time.Since(run.StartedAt).Round(time.Second).String(), RunID: run.ID,
	})
}

func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// ---------------------------------------------------------------- download & restore

// OpenArtifact returns the raw stored stream (still compressed/encrypted).
func (s *Service) OpenArtifact(ctx context.Context, a *store.Artifact) (io.ReadCloser, error) {
	if a.DestinationID == nil {
		return nil, errors.New("destination was deleted")
	}
	d, err := s.Store.GetDestination(ctx, *a.DestinationID)
	if err != nil {
		return nil, err
	}
	drv, err := s.Driver(ctx, d)
	if err != nil {
		return nil, err
	}
	return drv.Get(ctx, a.ObjectKey)
}

type RestoreRequest struct {
	ArtifactID     int64
	TargetSourceID int64
	TargetDatabase string // optional override
	Passphrase     string // optional override (if plan deleted / passphrase changed)
}

// Restore starts an asynchronous restore and returns its run id.
func (s *Service) Restore(req RestoreRequest) (int64, error) {
	ctx := context.Background()
	a, err := s.Store.GetArtifact(ctx, req.ArtifactID)
	if err != nil {
		return 0, err
	}
	if a.Status != "stored" {
		return 0, errors.New("this backup file is not available (status: " + a.Status + ")")
	}
	orig, err := s.Store.GetRun(ctx, a.RunID)
	if err != nil {
		return 0, err
	}
	target, err := s.Store.GetSource(ctx, req.TargetSourceID)
	if err != nil {
		return 0, err
	}
	if target.Engine != orig.Engine && !(isMy(target.Engine) && isMy(orig.Engine)) {
		return 0, fmt.Errorf("cannot restore a %s backup into a %s source", orig.Engine, target.Engine)
	}
	passphrase := req.Passphrase
	if orig.Encrypted && passphrase == "" && orig.PlanID != nil {
		if p, err := s.Store.GetPlan(ctx, *orig.PlanID); err == nil {
			var ps PlanSecrets
			if OpenJSON(s.Box, p.SecretEnc, AADPlan, &ps) == nil {
				passphrase = ps.Passphrase
			}
		}
	}
	if orig.Encrypted && passphrase == "" {
		return 0, errors.New("backup is encrypted: enter the passphrase")
	}
	run := &store.Run{PlanID: orig.PlanID, PlanName: orig.PlanName, Kind: "restore", Trigger: "manual", Status: "running",
		Engine: target.Engine, Compression: orig.Compression, Encrypted: orig.Encrypted}
	if err := s.Store.CreateRun(ctx, run); err != nil {
		return 0, err
	}
	rctx, cancel := context.WithCancelCause(context.Background())
	s.mu.Lock()
	s.running[run.ID] = cancel
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() { s.mu.Lock(); delete(s.running, run.ID); s.mu.Unlock(); cancel(nil) }()
		s.sem <- struct{}{}
		defer func() { <-s.sem }()
		s.runRestore(rctx, run, orig, a, target, req.TargetDatabase, passphrase)
	}()
	return run.ID, nil
}

func isMy(e string) bool { return e == "mysql" || e == "mariadb" }

func (s *Service) runRestore(ctx context.Context, run, orig *store.Run, a *store.Artifact, target *store.Source, db, passphrase string) {
	lg := &runLog{max: 256 * 1024}
	lg.Printf("restore of %s (from %q, run #%d) into source %q started", a.ObjectKey, a.DestinationName, orig.ID, target.Name)
	run.Filename = a.ObjectKey
	finish := func(err error) {
		if err != nil {
			run.Status, run.Error = "failed", err.Error()
			lg.Printf("ERROR: %v", err)
		} else {
			run.Status = "success"
			lg.Printf("restore finished in %s", time.Since(run.StartedAt).Round(time.Second))
		}
		run.Log = lg.String()
		s.Store.FinishRun(context.Background(), run)
		s.notify(run)
	}
	conn, err := s.sourceConn(target)
	if err != nil {
		finish(err)
		return
	}
	if db != "" {
		conn.Database = db
	}
	eng, err := s.Engine(target.Engine)
	if err != nil {
		finish(err)
		return
	}
	rc, err := s.OpenArtifact(ctx, a)
	if err != nil {
		finish(fmt.Errorf("open backup: %w", err))
		return
	}
	defer rc.Close()
	hasher := sha256.New()
	var r io.Reader = io.TeeReader(rc, hasher)
	if orig.Encrypted {
		if r, err = secure.NewDecryptReader(r, passphrase); err != nil {
			finish(err)
			return
		}
	}
	dr, err := decompressReader(r, orig.Compression)
	if err != nil {
		finish(err)
		return
	}
	defer dr.Close()
	err = eng.Restore(ctx, conn, dr, lg)
	if err == nil && orig.SHA256 != "" {
		io.Copy(io.Discard, rc) // hash any trailing bytes
		if got := hex.EncodeToString(hasher.Sum(nil)); got != orig.SHA256 {
			lg.Printf("WARNING: checksum mismatch (expected %s, got %s)", orig.SHA256, got)
		} else {
			lg.Printf("checksum verified (sha256 %s…)", got[:16])
		}
	}
	finish(err)
}
