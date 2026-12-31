package backup

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"backuppilot/internal/store"
)

// QuickRestore describes what a one-click restore of a backup run would do:
// which stored copy it reads and which source (the plan's own database) it overwrites.
type QuickRestore struct {
	RunID           int64    `json:"run_id"`
	ArtifactID      int64    `json:"artifact_id"`
	DestinationName string   `json:"destination_name"`
	StorageClass    string   `json:"storage_class"`
	SourceID        int64    `json:"source_id"`
	SourceName      string   `json:"source_name"`
	Engine          string   `json:"engine"`
	Database        string   `json:"database"` // empty = all databases in the dump
	Encrypted       bool     `json:"encrypted"`
	Warnings        []string `json:"warnings"`
}

// archiveClass reports storage classes that need rehydration before they can be read.
func archiveClass(c string) bool {
	switch strings.ToUpper(c) {
	case "GLACIER", "DEEP_ARCHIVE":
		return true
	}
	return false
}

// PlanQuickRestore picks the fastest readable copy of a successful backup run and
// its plan's source as the target. It does not start anything.
func (s *Service) PlanQuickRestore(ctx context.Context, runID int64) (*QuickRestore, error) {
	run, err := s.Store.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run.Kind != "backup" || (run.Status != "success" && run.Status != "partial") {
		return nil, errors.New("only successful backups can be restored")
	}
	if run.PlanID == nil {
		return nil, errors.New("the plan of this backup was deleted: use Restore on a stored copy and pick the target database")
	}
	plan, err := s.Store.GetPlan(ctx, *run.PlanID)
	if err != nil {
		return nil, errors.New("the plan of this backup was deleted: use Restore on a stored copy and pick the target database")
	}
	src, err := s.Store.GetSource(ctx, plan.SourceID)
	if err != nil {
		return nil, errors.New("the database source of this plan no longer exists")
	}
	if src.Engine != run.Engine && !(isMy(src.Engine) && isMy(run.Engine)) {
		return nil, errors.New("the plan's database source changed engine since this backup was taken")
	}

	// Candidates: stored copies on destinations that still exist.
	type cand struct {
		a     *store.Artifact
		local bool
	}
	var cands []cand
	for _, a := range run.Artifacts {
		if a.Status != "stored" || a.DestinationID == nil {
			continue
		}
		d, err := s.Store.GetDestination(ctx, *a.DestinationID)
		if err != nil {
			continue
		}
		cands = append(cands, cand{a, d.Type == "local"})
	}
	if len(cands) == 0 {
		return nil, errors.New("no stored copy of this backup is available")
	}
	// Prefer local disk, then instantly readable object storage, then archive classes.
	rank := func(c cand) int {
		switch {
		case c.local:
			return 0
		case !archiveClass(c.a.StorageClass):
			return 1
		}
		return 2
	}
	sort.SliceStable(cands, func(i, j int) bool { return rank(cands[i]) < rank(cands[j]) })
	best := cands[0].a

	var cfg SourceConfig
	_ = json.Unmarshal(src.Config, &cfg)
	q := &QuickRestore{RunID: run.ID, ArtifactID: best.ID, DestinationName: best.DestinationName, StorageClass: best.StorageClass,
		SourceID: src.ID, SourceName: src.Name, Engine: src.Engine, Database: cfg.Database, Encrypted: run.Encrypted, Warnings: []string{}}
	if archiveClass(best.StorageClass) {
		q.Warnings = append(q.Warnings, "The only copy is in "+best.StorageClass+": it must be rehydrated in your cloud console first, otherwise the restore fails.")
	}
	if run.Status == "partial" {
		q.Warnings = append(q.Warnings, "This backup run was only partially successful.")
	}
	if run.Encrypted {
		var ps PlanSecrets
		if OpenJSON(s.Box, plan.SecretEnc, AADPlan, &ps) != nil || ps.Passphrase == "" {
			return nil, errors.New("this backup is encrypted and the plan has no saved passphrase: use Restore on a stored copy and enter it")
		}
	}
	return q, nil
}
