package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ---------------- Users & sessions ----------------

type User struct {
	ID                 int64
	Username           string
	PasswordHash       string
	MustChangePassword bool
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(ctx context.Context, username, hash string, mustChange bool) error {
	t := now()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO users(username,password_hash,must_change_password,created_at,updated_at) VALUES(?,?,?,?,?)`,
		username, hash, b2i(mustChange), t, t)
	return err
}

func (s *Store) scanUser(row *sql.Row) (*User, error) {
	u := &User{}
	var mc int
	if err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &mc); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.MustChangePassword = mc == 1
	return u, nil
}

func (s *Store) UserByName(ctx context.Context, username string) (*User, error) {
	return s.scanUser(s.DB.QueryRowContext(ctx, `SELECT id,username,password_hash,must_change_password FROM users WHERE username=?`, username))
}

func (s *Store) UserByID(ctx context.Context, id int64) (*User, error) {
	return s.scanUser(s.DB.QueryRowContext(ctx, `SELECT id,username,password_hash,must_change_password FROM users WHERE id=?`, id))
}

func (s *Store) FirstUser(ctx context.Context) (*User, error) {
	return s.scanUser(s.DB.QueryRowContext(ctx, `SELECT id,username,password_hash,must_change_password FROM users ORDER BY id LIMIT 1`))
}

func (s *Store) SetPassword(ctx context.Context, userID int64, hash string, mustChange bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET password_hash=?, must_change_password=?, updated_at=? WHERE id=?`, hash, b2i(mustChange), now(), userID)
	return err
}

func (s *Store) CreateSession(ctx context.Context, tokenHash string, userID int64, ttl time.Duration, ip, ua string) error {
	t := now()
	if len(ua) > 300 {
		ua = ua[:300]
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO sessions(token_hash,user_id,created_at,last_seen_at,expires_at,ip,user_agent) VALUES(?,?,?,?,?,?,?)`,
		tokenHash, userID, t, t, t+int64(ttl.Seconds()), ip, ua)
	return err
}

// TouchSession validates a session and extends its idle expiry. Absolute lifetime is 7 days.
func (s *Store) TouchSession(ctx context.Context, tokenHash string, ttl time.Duration) (int64, error) {
	var uid, created, expires int64
	err := s.DB.QueryRowContext(ctx, `SELECT user_id, created_at, expires_at FROM sessions WHERE token_hash=?`, tokenHash).Scan(&uid, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	t := now()
	if t > expires || t > created+7*24*3600 {
		s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash=?`, tokenHash)
		return 0, ErrNotFound
	}
	if t-expires+int64(ttl.Seconds()) > 60 { // avoid a write on every request
		s.DB.ExecContext(ctx, `UPDATE sessions SET last_seen_at=?, expires_at=? WHERE token_hash=?`, t, t+int64(ttl.Seconds()), tokenHash)
	}
	return uid, nil
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash=?`, tokenHash)
	return err
}

func (s *Store) DeleteUserSessions(ctx context.Context, userID int64, exceptHash string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=? AND token_hash<>?`, userID, exceptHash)
	return err
}

func (s *Store) PurgeExpiredSessions(ctx context.Context) {
	s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now())
}

// ---------------- Settings ----------------

func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return v, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// ---------------- Sources ----------------

type Source struct {
	ID            int64           `json:"id"`
	Name          string          `json:"name"`
	Engine        string          `json:"engine"`
	Config        json.RawMessage `json:"config"`
	SecretEnc     []byte          `json:"-"`
	ServerVersion string          `json:"server_version"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

const sourceCols = `id,name,engine,config_json,secret_enc,server_version,created_at,updated_at`

func scanSource(sc interface{ Scan(...any) error }) (*Source, error) {
	x := &Source{}
	var cfg string
	var c, u int64
	if err := sc.Scan(&x.ID, &x.Name, &x.Engine, &cfg, &x.SecretEnc, &x.ServerVersion, &c, &u); err != nil {
		return nil, err
	}
	x.Config = json.RawMessage(cfg)
	x.CreatedAt, x.UpdatedAt = time.Unix(c, 0).UTC(), time.Unix(u, 0).UTC()
	return x, nil
}

func (s *Store) ListSources(ctx context.Context) ([]*Source, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+sourceCols+` FROM sources ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Source{}
	for rows.Next() {
		x, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) GetSource(ctx context.Context, id int64) (*Source, error) {
	x, err := scanSource(s.DB.QueryRowContext(ctx, `SELECT `+sourceCols+` FROM sources WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return x, err
}

func (s *Store) GetSourceByName(ctx context.Context, name string) (*Source, error) {
	x, err := scanSource(s.DB.QueryRowContext(ctx, `SELECT `+sourceCols+` FROM sources WHERE name=?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return x, err
}

func (s *Store) SaveSource(ctx context.Context, x *Source) error {
	t := now()
	if x.ID == 0 {
		res, err := s.DB.ExecContext(ctx, `INSERT INTO sources(name,engine,config_json,secret_enc,server_version,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`,
			x.Name, x.Engine, string(x.Config), x.SecretEnc, x.ServerVersion, t, t)
		if err != nil {
			return uniqueErr(err)
		}
		x.ID, _ = res.LastInsertId()
		return nil
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE sources SET name=?,engine=?,config_json=?,secret_enc=?,server_version=?,updated_at=? WHERE id=?`,
		x.Name, x.Engine, string(x.Config), x.SecretEnc, x.ServerVersion, t, x.ID)
	return uniqueErr(err)
}

func (s *Store) SetSourceVersion(ctx context.Context, id int64, v string) {
	s.DB.ExecContext(ctx, `UPDATE sources SET server_version=? WHERE id=?`, v, id)
}

func (s *Store) DeleteSource(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sources WHERE id=?`, id)
	return fkErr(err, "source is used by a backup plan; delete or change the plan first")
}

// ---------------- Destinations ----------------

type Destination struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Type      string          `json:"type"`
	Config    json.RawMessage `json:"config"`
	SecretEnc []byte          `json:"-"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

const destCols = `id,name,type,config_json,secret_enc,created_at,updated_at`

func scanDest(sc interface{ Scan(...any) error }) (*Destination, error) {
	x := &Destination{}
	var cfg string
	var c, u int64
	if err := sc.Scan(&x.ID, &x.Name, &x.Type, &cfg, &x.SecretEnc, &c, &u); err != nil {
		return nil, err
	}
	x.Config = json.RawMessage(cfg)
	x.CreatedAt, x.UpdatedAt = time.Unix(c, 0).UTC(), time.Unix(u, 0).UTC()
	return x, nil
}

func (s *Store) ListDestinations(ctx context.Context) ([]*Destination, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+destCols+` FROM destinations ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Destination{}
	for rows.Next() {
		x, err := scanDest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) GetDestination(ctx context.Context, id int64) (*Destination, error) {
	x, err := scanDest(s.DB.QueryRowContext(ctx, `SELECT `+destCols+` FROM destinations WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return x, err
}

func (s *Store) GetDestinationByName(ctx context.Context, name string) (*Destination, error) {
	x, err := scanDest(s.DB.QueryRowContext(ctx, `SELECT `+destCols+` FROM destinations WHERE name=?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return x, err
}

func (s *Store) SaveDestination(ctx context.Context, x *Destination) error {
	t := now()
	if x.ID == 0 {
		res, err := s.DB.ExecContext(ctx, `INSERT INTO destinations(name,type,config_json,secret_enc,created_at,updated_at) VALUES(?,?,?,?,?,?)`,
			x.Name, x.Type, string(x.Config), x.SecretEnc, t, t)
		if err != nil {
			return uniqueErr(err)
		}
		x.ID, _ = res.LastInsertId()
		return nil
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE destinations SET name=?,type=?,config_json=?,secret_enc=?,updated_at=? WHERE id=?`,
		x.Name, x.Type, string(x.Config), x.SecretEnc, t, x.ID)
	return uniqueErr(err)
}

func (s *Store) DeleteDestination(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM destinations WHERE id=?`, id)
	return fkErr(err, "destination is used by a backup plan; remove it from the plan first")
}

// ---------------- Plans ----------------

type Retention struct {
	KeepLast    int `json:"keep_last"`
	KeepDays    int `json:"keep_days"`
	KeepDaily   int `json:"keep_daily"`
	KeepWeekly  int `json:"keep_weekly"`
	KeepMonthly int `json:"keep_monthly"`
	KeepYearly  int `json:"keep_yearly"`
}

func (r Retention) IsZero() bool { return r == Retention{} }

type Plan struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	SourceID       int64     `json:"source_id"`
	DestinationIDs []int64   `json:"destination_ids"`
	Enabled        bool      `json:"enabled"`
	SchedulePreset string    `json:"schedule_preset"`
	CronExpr       string    `json:"cron_expr"`
	Compression    string    `json:"compression"`
	Encrypt        bool      `json:"encrypt"`
	SecretEnc      []byte    `json:"-"`
	Retention      Retention `json:"retention"`
	TimeoutMinutes int       `json:"timeout_minutes"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

const planCols = `id,name,source_id,enabled,schedule_preset,cron_expr,compression,encrypt,secret_enc,retention_json,timeout_minutes,created_at,updated_at`

func scanPlan(sc interface{ Scan(...any) error }) (*Plan, error) {
	p := &Plan{}
	var en, enc int
	var ret string
	var c, u int64
	if err := sc.Scan(&p.ID, &p.Name, &p.SourceID, &en, &p.SchedulePreset, &p.CronExpr, &p.Compression, &enc, &p.SecretEnc, &ret, &p.TimeoutMinutes, &c, &u); err != nil {
		return nil, err
	}
	p.Enabled, p.Encrypt = en == 1, enc == 1
	_ = json.Unmarshal([]byte(ret), &p.Retention)
	p.CreatedAt, p.UpdatedAt = time.Unix(c, 0).UTC(), time.Unix(u, 0).UTC()
	return p, nil
}

func (s *Store) loadPlanDests(ctx context.Context, plans []*Plan) error {
	if len(plans) == 0 {
		return nil
	}
	idx := map[int64]*Plan{}
	for _, p := range plans {
		p.DestinationIDs = []int64{}
		idx[p.ID] = p
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT plan_id, destination_id FROM plan_destinations ORDER BY destination_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var pid, did int64
		if err := rows.Scan(&pid, &did); err != nil {
			return err
		}
		if p := idx[pid]; p != nil {
			p.DestinationIDs = append(p.DestinationIDs, did)
		}
	}
	return rows.Err()
}

func (s *Store) ListPlans(ctx context.Context) ([]*Plan, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+planCols+` FROM plans ORDER BY name`)
	if err != nil {
		return nil, err
	}
	out := []*Plan{}
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	rows.Close()
	return out, s.loadPlanDests(ctx, out)
}

func (s *Store) GetPlan(ctx context.Context, id int64) (*Plan, error) {
	p, err := scanPlan(s.DB.QueryRowContext(ctx, `SELECT `+planCols+` FROM plans WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return p, s.loadPlanDests(ctx, []*Plan{p})
}

func (s *Store) GetPlanByName(ctx context.Context, name string) (*Plan, error) {
	var id int64
	err := s.DB.QueryRowContext(ctx, `SELECT id FROM plans WHERE name=?`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.GetPlan(ctx, id)
}

func (s *Store) SavePlan(ctx context.Context, p *Plan) error {
	ret, _ := json.Marshal(p.Retention)
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t := now()
	if p.ID == 0 {
		res, err := tx.ExecContext(ctx, `INSERT INTO plans(name,source_id,enabled,schedule_preset,cron_expr,compression,encrypt,secret_enc,retention_json,timeout_minutes,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			p.Name, p.SourceID, b2i(p.Enabled), p.SchedulePreset, p.CronExpr, p.Compression, b2i(p.Encrypt), p.SecretEnc, string(ret), p.TimeoutMinutes, t, t)
		if err != nil {
			return uniqueErr(err)
		}
		p.ID, _ = res.LastInsertId()
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE plans SET name=?,source_id=?,enabled=?,schedule_preset=?,cron_expr=?,compression=?,encrypt=?,secret_enc=?,retention_json=?,timeout_minutes=?,updated_at=? WHERE id=?`,
			p.Name, p.SourceID, b2i(p.Enabled), p.SchedulePreset, p.CronExpr, p.Compression, b2i(p.Encrypt), p.SecretEnc, string(ret), p.TimeoutMinutes, t, p.ID); err != nil {
			return uniqueErr(err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM plan_destinations WHERE plan_id=?`, p.ID); err != nil {
			return err
		}
	}
	for _, d := range p.DestinationIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO plan_destinations(plan_id,destination_id) VALUES(?,?)`, p.ID, d); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeletePlan(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM plans WHERE id=?`, id)
	return err
}

// ---------------- Runs & artifacts ----------------

type Run struct {
	ID            int64       `json:"id"`
	PlanID        *int64      `json:"plan_id"`
	PlanName      string      `json:"plan_name"`
	Kind          string      `json:"kind"`
	Trigger       string      `json:"trigger"`
	Status        string      `json:"status"`
	Engine        string      `json:"engine"`
	ServerVersion string      `json:"server_version"`
	ClientTool    string      `json:"client_tool"`
	Filename      string      `json:"filename"`
	SizeBytes     int64       `json:"size_bytes"`
	SHA256        string      `json:"sha256"`
	Encrypted     bool        `json:"encrypted"`
	Compression   string      `json:"compression"`
	Error         string      `json:"error"`
	Log           string      `json:"log,omitempty"`
	StartedAt     time.Time   `json:"started_at"`
	FinishedAt    *time.Time  `json:"finished_at"`
	DurationMs    int64       `json:"duration_ms"`
	Artifacts     []*Artifact `json:"artifacts,omitempty"`
}

const runCols = `id,plan_id,plan_name,kind,trigger,status,engine,server_version,client_tool,filename,size_bytes,sha256,encrypted,compression,error,started_at,finished_at`

func scanRun(sc interface{ Scan(...any) error }, withLog bool) (*Run, error) {
	r := &Run{}
	var pid sql.NullInt64
	var fin sql.NullInt64
	var st int64
	var enc int
	dst := []any{&r.ID, &pid, &r.PlanName, &r.Kind, &r.Trigger, &r.Status, &r.Engine, &r.ServerVersion, &r.ClientTool, &r.Filename, &r.SizeBytes, &r.SHA256, &enc, &r.Compression, &r.Error, &st, &fin}
	if withLog {
		dst = append(dst, &r.Log)
	}
	if err := sc.Scan(dst...); err != nil {
		return nil, err
	}
	if pid.Valid {
		v := pid.Int64
		r.PlanID = &v
	}
	r.Encrypted = enc == 1
	r.StartedAt = time.Unix(st, 0).UTC()
	r.FinishedAt = nullTime(fin)
	if r.FinishedAt != nil {
		r.DurationMs = r.FinishedAt.Sub(r.StartedAt).Milliseconds()
	} else {
		r.DurationMs = time.Since(r.StartedAt).Milliseconds()
	}
	return r, nil
}

func (s *Store) CreateRun(ctx context.Context, r *Run) error {
	r.StartedAt = time.Now().UTC()
	res, err := s.DB.ExecContext(ctx, `INSERT INTO runs(plan_id,plan_name,kind,trigger,status,engine,compression,encrypted,started_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		r.PlanID, r.PlanName, r.Kind, r.Trigger, r.Status, r.Engine, r.Compression, b2i(r.Encrypted), r.StartedAt.Unix())
	if err != nil {
		return err
	}
	r.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) FinishRun(ctx context.Context, r *Run) error {
	t := time.Now().UTC()
	r.FinishedAt = &t
	_, err := s.DB.ExecContext(ctx, `UPDATE runs SET status=?,server_version=?,client_tool=?,filename=?,size_bytes=?,sha256=?,error=?,log=?,finished_at=? WHERE id=?`,
		r.Status, r.ServerVersion, r.ClientTool, r.Filename, r.SizeBytes, r.SHA256, r.Error, r.Log, t.Unix(), r.ID)
	return err
}

// FailInterruptedRuns marks runs left "running" by a crash/restart as failed.
func (s *Store) FailInterruptedRuns(ctx context.Context) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE runs SET status='failed', error='interrupted: BackupPilot restarted while this run was in progress', finished_at=? WHERE status='running'`, now())
	if err != nil {
		return 0, err
	}
	s.DB.ExecContext(ctx, `UPDATE artifacts SET status='failed', error='interrupted' WHERE status='uploading'`)
	return res.RowsAffected()
}

type RunFilter struct {
	PlanID int64
	Status string
	Limit  int
	Offset int
}

func (s *Store) ListRuns(ctx context.Context, f RunFilter) ([]*Run, int, error) {
	where := []string{"1=1"}
	args := []any{}
	if f.PlanID > 0 {
		where = append(where, "plan_id=?")
		args = append(args, f.PlanID)
	}
	if f.Status != "" {
		where = append(where, "status=?")
		args = append(args, f.Status)
	}
	w := strings.Join(where, " AND ")
	var total int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE `+w, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 50
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+runCols+` FROM runs WHERE `+w+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*Run{}
	for rows.Next() {
		r, err := scanRun(rows, false)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

func (s *Store) GetRun(ctx context.Context, id int64) (*Run, error) {
	r, err := scanRun(s.DB.QueryRowContext(ctx, `SELECT `+runCols+`,log FROM runs WHERE id=?`, id), true)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Artifacts, err = s.ListArtifacts(ctx, `run_id=?`, id)
	return r, err
}

// LastRuns returns the most recent run per plan id.
func (s *Store) LastRuns(ctx context.Context) (map[int64]*Run, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+runCols+` FROM runs WHERE id IN (SELECT MAX(id) FROM runs WHERE plan_id IS NOT NULL AND kind='backup' GROUP BY plan_id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*Run{}
	for rows.Next() {
		r, err := scanRun(rows, false)
		if err != nil {
			return nil, err
		}
		if r.PlanID != nil {
			out[*r.PlanID] = r
		}
	}
	return out, rows.Err()
}

type RunStats struct {
	Total24h   int   `json:"total_24h"`
	Success24h int   `json:"success_24h"`
	Failed24h  int   `json:"failed_24h"`
	Running    int   `json:"running"`
	StoredSize int64 `json:"stored_bytes"`
	StoredN    int   `json:"stored_count"`
}

func (s *Store) Stats(ctx context.Context) (*RunStats, error) {
	st := &RunStats{}
	since := now() - 24*3600
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN status='success' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status IN ('failed','partial') THEN 1 ELSE 0 END),0)
		FROM runs WHERE kind='backup' AND started_at>=?`, since).Scan(&st.Total24h, &st.Success24h, &st.Failed24h)
	if err != nil {
		return nil, err
	}
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE status='running'`).Scan(&st.Running)
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(size_bytes),0) FROM artifacts WHERE status='stored'`).Scan(&st.StoredN, &st.StoredSize)
	return st, nil
}

func (s *Store) PruneRunHistory(ctx context.Context, keepDays int) {
	// keep run rows that still reference stored artifacts
	s.DB.ExecContext(ctx, `DELETE FROM runs WHERE started_at < ? AND status<>'running' AND id NOT IN (SELECT run_id FROM artifacts WHERE status='stored')`, now()-int64(keepDays)*86400)
}

type Artifact struct {
	ID              int64      `json:"id"`
	RunID           int64      `json:"run_id"`
	PlanID          *int64     `json:"plan_id"`
	DestinationID   *int64     `json:"destination_id"`
	DestinationName string     `json:"destination_name"`
	ObjectKey       string     `json:"object_key"`
	SizeBytes       int64      `json:"size_bytes"`
	StorageClass    string     `json:"storage_class"`
	Status          string     `json:"status"` // uploading|stored|failed|deleted
	Error           string     `json:"error"`
	CreatedAt       time.Time  `json:"created_at"`
	DeletedAt       *time.Time `json:"deleted_at"`
}

const artCols = `id,run_id,plan_id,destination_id,destination_name,object_key,size_bytes,storage_class,status,error,created_at,deleted_at`

func scanArt(sc interface{ Scan(...any) error }) (*Artifact, error) {
	a := &Artifact{}
	var pid, did, del sql.NullInt64
	var c int64
	if err := sc.Scan(&a.ID, &a.RunID, &pid, &did, &a.DestinationName, &a.ObjectKey, &a.SizeBytes, &a.StorageClass, &a.Status, &a.Error, &c, &del); err != nil {
		return nil, err
	}
	if pid.Valid {
		v := pid.Int64
		a.PlanID = &v
	}
	if did.Valid {
		v := did.Int64
		a.DestinationID = &v
	}
	a.CreatedAt = time.Unix(c, 0).UTC()
	a.DeletedAt = nullTime(del)
	return a, nil
}

func (s *Store) CreateArtifact(ctx context.Context, a *Artifact) error {
	a.CreatedAt = time.Now().UTC()
	res, err := s.DB.ExecContext(ctx, `INSERT INTO artifacts(run_id,plan_id,destination_id,destination_name,object_key,storage_class,status,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		a.RunID, a.PlanID, a.DestinationID, a.DestinationName, a.ObjectKey, a.StorageClass, a.Status, a.CreatedAt.Unix())
	if err != nil {
		return err
	}
	a.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) UpdateArtifact(ctx context.Context, a *Artifact) error {
	var del any
	if a.DeletedAt != nil {
		del = a.DeletedAt.Unix()
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE artifacts SET size_bytes=?,status=?,error=?,deleted_at=? WHERE id=?`, a.SizeBytes, a.Status, a.Error, del, a.ID)
	return err
}

func (s *Store) ListArtifacts(ctx context.Context, where string, args ...any) ([]*Artifact, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+artCols+` FROM artifacts WHERE `+where+` ORDER BY created_at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Artifact{}
	for rows.Next() {
		a, err := scanArt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) GetArtifact(ctx context.Context, id int64) (*Artifact, error) {
	a, err := scanArt(s.DB.QueryRowContext(ctx, `SELECT `+artCols+` FROM artifacts WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// ---------------- helpers ----------------

type UserError struct{ Msg string }

func (e *UserError) Error() string { return e.Msg }

func uniqueErr(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return &UserError{"name already exists"}
	}
	return err
}

func fkErr(err error, msg string) error {
	if err != nil && strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		return &UserError{msg}
	}
	return err
}
