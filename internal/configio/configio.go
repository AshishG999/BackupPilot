// Package configio exports/imports the whole configuration as portable JSON.
// References use names (not ids) so a file can be imported into any instance.
package configio

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"backuppilot/internal/backup"
	"backuppilot/internal/notify"
	"backuppilot/internal/secure"
	"backuppilot/internal/storage"
	"backuppilot/internal/store"
)

const Format = "backuppilot-config"

type Document struct {
	Format          string   `json:"format"`
	Version         int      `json:"version"`
	ExportedAt      string   `json:"exported_at"`
	SecretsIncluded bool     `json:"secrets_included"`
	Encrypted       bool     `json:"encrypted"`
	Salt            string   `json:"salt,omitempty"`
	Ciphertext      string   `json:"ciphertext,omitempty"`
	Data            *Payload `json:"data,omitempty"`
}

type Payload struct {
	Sources       []SourceDoc      `json:"sources"`
	Destinations  []DestDoc        `json:"destinations"`
	Plans         []PlanDoc        `json:"plans"`
	Notifications *notify.Settings `json:"notifications,omitempty"`
}

type SourceDoc struct {
	Name    string                `json:"name"`
	Engine  string                `json:"engine"`
	Config  json.RawMessage       `json:"config"`
	Secrets *backup.SourceSecrets `json:"secrets,omitempty"`
}

type DestDoc struct {
	Name    string           `json:"name"`
	Type    string           `json:"type"`
	Config  json.RawMessage  `json:"config"`
	Secrets *storage.Secrets `json:"secrets,omitempty"`
}

type PlanDoc struct {
	Name           string          `json:"name"`
	Source         string          `json:"source"`
	Destinations   []string        `json:"destinations"`
	Enabled        bool            `json:"enabled"`
	SchedulePreset string          `json:"schedule_preset"`
	CronExpr       string          `json:"cron_expr"`
	Compression    string          `json:"compression"`
	Encrypt        bool            `json:"encrypt"`
	Passphrase     string          `json:"passphrase,omitempty"`
	Retention      store.Retention `json:"retention"`
	TimeoutMinutes int             `json:"timeout_minutes"`
}

type IO struct {
	Store      *store.Store
	Box        *secure.Box
	LoadNotify func(context.Context) (*notify.Settings, error)
	SaveNotify func(context.Context, *notify.Settings) error
}

// Export builds the document. Secrets are only included when a passphrase is given,
// in which case the whole payload is encrypted (Argon2id + AES-256-GCM).
func (x *IO) Export(ctx context.Context, includeSecrets bool, passphrase string) (*Document, error) {
	if includeSecrets && len(passphrase) < 12 {
		return nil, &store.UserError{Msg: "exporting secrets requires an encryption passphrase of at least 12 characters"}
	}
	p := &Payload{}
	srcs, err := x.Store.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	srcName := map[int64]string{}
	for _, s := range srcs {
		srcName[s.ID] = s.Name
		d := SourceDoc{Name: s.Name, Engine: s.Engine, Config: s.Config}
		if includeSecrets {
			var sec backup.SourceSecrets
			if err := backup.OpenJSON(x.Box, s.SecretEnc, backup.AADSource, &sec); err != nil {
				return nil, err
			}
			d.Secrets = &sec
		}
		p.Sources = append(p.Sources, d)
	}
	dests, err := x.Store.ListDestinations(ctx)
	if err != nil {
		return nil, err
	}
	dstName := map[int64]string{}
	for _, d := range dests {
		dstName[d.ID] = d.Name
		dd := DestDoc{Name: d.Name, Type: d.Type, Config: d.Config}
		if includeSecrets {
			var sec storage.Secrets
			if err := backup.OpenJSON(x.Box, d.SecretEnc, backup.AADDestination, &sec); err != nil {
				return nil, err
			}
			dd.Secrets = &sec
		}
		p.Destinations = append(p.Destinations, dd)
	}
	plans, err := x.Store.ListPlans(ctx)
	if err != nil {
		return nil, err
	}
	for _, pl := range plans {
		pd := PlanDoc{Name: pl.Name, Source: srcName[pl.SourceID], Enabled: pl.Enabled, SchedulePreset: pl.SchedulePreset,
			CronExpr: pl.CronExpr, Compression: pl.Compression, Encrypt: pl.Encrypt, Retention: pl.Retention, TimeoutMinutes: pl.TimeoutMinutes}
		for _, id := range pl.DestinationIDs {
			pd.Destinations = append(pd.Destinations, dstName[id])
		}
		if includeSecrets && pl.Encrypt {
			var ps backup.PlanSecrets
			backup.OpenJSON(x.Box, pl.SecretEnc, backup.AADPlan, &ps)
			pd.Passphrase = ps.Passphrase
		}
		p.Plans = append(p.Plans, pd)
	}
	if ns, err := x.LoadNotify(ctx); err == nil && ns != nil && ns.WebhookURL != "" {
		if !includeSecrets {
			c := *ns
			c.WebhookURL = "" // webhook URLs often embed tokens
			ns = &c
		}
		p.Notifications = ns
	}
	doc := &Document{Format: Format, Version: 1, ExportedAt: time.Now().UTC().Format(time.RFC3339), SecretsIncluded: includeSecrets}
	if passphrase == "" {
		doc.Data = p
		return doc, nil
	}
	if len(passphrase) < 12 {
		return nil, &store.UserError{Msg: "passphrase must be at least 12 characters"}
	}
	plain, _ := json.Marshal(p)
	salt := secure.RandomBytes(16)
	box, _ := secure.NewBox(secure.DeriveKey(passphrase, salt))
	doc.Encrypted = true
	doc.Salt = base64.StdEncoding.EncodeToString(salt)
	doc.Ciphertext = base64.StdEncoding.EncodeToString(box.Seal(plain, Format))
	return doc, nil
}

type Result struct {
	Created  int      `json:"created"`
	Updated  int      `json:"updated"`
	Warnings []string `json:"warnings"`
}

// Decode parses (and decrypts) an export document.
func Decode(raw []byte, passphrase string) (*Document, error) {
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, &store.UserError{Msg: "not a valid JSON export file"}
	}
	if doc.Format != Format {
		return nil, &store.UserError{Msg: "not a BackupPilot configuration export"}
	}
	if doc.Version != 1 {
		return nil, &store.UserError{Msg: fmt.Sprintf("unsupported export version %d", doc.Version)}
	}
	if doc.Encrypted {
		if passphrase == "" {
			return nil, &store.UserError{Msg: "this export is encrypted: enter its passphrase"}
		}
		salt, err1 := base64.StdEncoding.DecodeString(doc.Salt)
		ct, err2 := base64.StdEncoding.DecodeString(doc.Ciphertext)
		if err1 != nil || err2 != nil {
			return nil, &store.UserError{Msg: "corrupt export file"}
		}
		box, _ := secure.NewBox(secure.DeriveKey(passphrase, salt))
		plain, err := box.Open(ct, Format)
		if err != nil {
			return nil, &store.UserError{Msg: "wrong passphrase (or corrupt file)"}
		}
		doc.Data = &Payload{}
		if err := json.Unmarshal(plain, doc.Data); err != nil {
			return nil, err
		}
	}
	if doc.Data == nil {
		return nil, &store.UserError{Msg: "export contains no data"}
	}
	return &doc, nil
}

// Import upserts by name. mode "replace" first removes all plans, destinations and sources.
// Run history is kept. The caller must re-sync the scheduler afterwards.
func (x *IO) Import(ctx context.Context, doc *Document, mode string) (*Result, error) {
	res := &Result{Warnings: []string{}}
	p := doc.Data
	if mode == "replace" {
		plans, _ := x.Store.ListPlans(ctx)
		for _, pl := range plans {
			if err := x.Store.DeletePlan(ctx, pl.ID); err != nil {
				return nil, err
			}
		}
		ds, _ := x.Store.ListDestinations(ctx)
		for _, d := range ds {
			if err := x.Store.DeleteDestination(ctx, d.ID); err != nil {
				return nil, err
			}
		}
		ss, _ := x.Store.ListSources(ctx)
		for _, s := range ss {
			if err := x.Store.DeleteSource(ctx, s.ID); err != nil {
				return nil, err
			}
		}
	}
	srcIDs := map[string]int64{}
	for _, sd := range p.Sources {
		if sd.Name == "" {
			continue
		}
		cur, err := x.Store.GetSourceByName(ctx, sd.Name)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		s := &store.Source{Name: sd.Name, Engine: sd.Engine, Config: sd.Config}
		if cur != nil {
			s.ID, s.SecretEnc, s.ServerVersion = cur.ID, cur.SecretEnc, cur.ServerVersion
		}
		if sd.Secrets != nil {
			if s.SecretEnc, err = backup.SealJSON(x.Box, sd.Secrets, backup.AADSource); err != nil {
				return nil, err
			}
		} else if cur == nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("source %q imported without password/URL: edit it and re-enter credentials", sd.Name))
		}
		if err := x.Store.SaveSource(ctx, s); err != nil {
			return nil, fmt.Errorf("source %q: %w", sd.Name, err)
		}
		count(res, cur != nil)
		srcIDs[s.Name] = s.ID
	}
	dstIDs := map[string]int64{}
	for _, dd := range p.Destinations {
		if dd.Name == "" {
			continue
		}
		cur, err := x.Store.GetDestinationByName(ctx, dd.Name)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		d := &store.Destination{Name: dd.Name, Type: dd.Type, Config: dd.Config}
		if cur != nil {
			d.ID, d.SecretEnc = cur.ID, cur.SecretEnc
		}
		if dd.Secrets != nil {
			if d.SecretEnc, err = backup.SealJSON(x.Box, dd.Secrets, backup.AADDestination); err != nil {
				return nil, err
			}
		} else if cur == nil && dd.Type != "local" {
			res.Warnings = append(res.Warnings, fmt.Sprintf("destination %q imported without credentials: edit it and re-enter keys (or rely on IAM/ADC)", dd.Name))
		}
		if err := x.Store.SaveDestination(ctx, d); err != nil {
			return nil, fmt.Errorf("destination %q: %w", dd.Name, err)
		}
		count(res, cur != nil)
		dstIDs[d.Name] = d.ID
	}
	for _, pd := range p.Plans {
		sid, ok := srcIDs[pd.Source]
		if !ok {
			if s, err := x.Store.GetSourceByName(ctx, pd.Source); err == nil {
				sid = s.ID
			} else {
				res.Warnings = append(res.Warnings, fmt.Sprintf("plan %q skipped: source %q not found", pd.Name, pd.Source))
				continue
			}
		}
		pl := &store.Plan{Name: pd.Name, SourceID: sid, Enabled: pd.Enabled, SchedulePreset: pd.SchedulePreset, CronExpr: pd.CronExpr,
			Compression: pd.Compression, Encrypt: pd.Encrypt, Retention: pd.Retention, TimeoutMinutes: pd.TimeoutMinutes}
		if pl.TimeoutMinutes <= 0 {
			pl.TimeoutMinutes = 360
		}
		for _, dn := range pd.Destinations {
			id, ok := dstIDs[dn]
			if !ok {
				if d, err := x.Store.GetDestinationByName(ctx, dn); err == nil {
					id = d.ID
				} else {
					res.Warnings = append(res.Warnings, fmt.Sprintf("plan %q: destination %q not found", pd.Name, dn))
					continue
				}
			}
			pl.DestinationIDs = append(pl.DestinationIDs, id)
		}
		if len(pl.DestinationIDs) == 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("plan %q skipped: no destinations", pd.Name))
			continue
		}
		cur, _ := x.Store.GetPlanByName(ctx, pd.Name)
		if cur != nil {
			pl.ID, pl.SecretEnc = cur.ID, cur.SecretEnc
		}
		if pd.Passphrase != "" {
			pl.SecretEnc, _ = backup.SealJSON(x.Box, backup.PlanSecrets{Passphrase: pd.Passphrase}, backup.AADPlan)
		} else if pl.Encrypt && len(pl.SecretEnc) == 0 {
			pl.Enabled = false
			res.Warnings = append(res.Warnings, fmt.Sprintf("plan %q uses encryption but no passphrase was exported; it was disabled until you set one", pd.Name))
		}
		if err := x.Store.SavePlan(ctx, pl); err != nil {
			return nil, fmt.Errorf("plan %q: %w", pd.Name, err)
		}
		count(res, cur != nil)
	}
	if p.Notifications != nil {
		ns := *p.Notifications
		if ns.WebhookURL == "" {
			if cur, err := x.LoadNotify(ctx); err == nil && cur != nil {
				ns.WebhookURL = cur.WebhookURL
			}
		}
		x.SaveNotify(ctx, &ns)
	}
	return res, nil
}

func count(r *Result, updated bool) {
	if updated {
		r.Updated++
	} else {
		r.Created++
	}
}
