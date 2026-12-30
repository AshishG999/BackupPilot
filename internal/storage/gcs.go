package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

type GCS struct {
	cfg    Config
	client *storage.Client
}

func newGCS(ctx context.Context, cfg Config, sec Secrets) (*GCS, error) {
	var opts []option.ClientOption
	if sec.ServiceAccountJSON != "" {
		opts = append(opts, option.WithCredentialsJSON([]byte(sec.ServiceAccountJSON)))
	}
	c, err := storage.NewClient(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("gcs client: %w", err)
	}
	return &GCS{cfg: cfg, client: c}, nil
}

func (g *GCS) obj(key string) *storage.ObjectHandle {
	return g.client.Bucket(g.cfg.Bucket).Object(g.cfg.Prefix + key)
}

func (g *GCS) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := g.obj(key).NewWriter(ctx)
	w.ChunkSize = 16 << 20 // resumable upload, bounded memory
	w.ContentType = contentType(key)
	if g.cfg.StorageClass != "" {
		w.StorageClass = g.cfg.StorageClass
	}
	n, err := io.Copy(w, r)
	if err != nil {
		cancel() // abort the resumable upload so no partial object is created
		w.Close()
		return n, err
	}
	return n, friendlyGCS(w.Close())
}

func (g *GCS) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	rc, err := g.obj(key).NewReader(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return nil, ErrNotFound
	}
	return rc, friendlyGCS(err)
}

func (g *GCS) Delete(ctx context.Context, key string) error {
	err := g.obj(key).Delete(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return nil
	}
	return friendlyGCS(err)
}

func (g *GCS) Test(ctx context.Context) *TestResult {
	o := g.obj(".backuppilot-test")
	w := o.NewWriter(ctx)
	if _, err := w.Write([]byte("ok")); err != nil {
		return &TestResult{Error: friendlyGCS(err).Error()}
	}
	if err := w.Close(); err != nil {
		return &TestResult{Error: "write test object failed: " + friendlyGCS(err).Error()}
	}
	if err := o.Delete(ctx); err != nil {
		return &TestResult{Error: "delete test object failed (needs storage.objects.delete for retention): " + friendlyGCS(err).Error()}
	}
	return &TestResult{OK: true, Message: fmt.Sprintf("read/write access to gs://%s/%s confirmed", g.cfg.Bucket, g.cfg.Prefix)}
}

func (g *GCS) StorageClass() string { return g.cfg.StorageClass }

var gcsOrder = []string{"STANDARD", "NEARLINE", "COLDLINE", "ARCHIVE"}

// isOurs: rules created by BackupPilot are scoped to exactly our prefix.
func (g *GCS) isOurs(r storage.LifecycleRule) bool {
	return slices.Equal(r.Condition.MatchesPrefix, []string{g.cfg.Prefix}) &&
		(r.Action.Type == storage.SetStorageClassAction || r.Action.Type == storage.DeleteAction)
}

// ApplyLifecycle merges our prefix-scoped rules into the bucket lifecycle, keeping others.
func (g *GCS) ApplyLifecycle(ctx context.Context) (string, error) {
	b := g.client.Bucket(g.cfg.Bucket)
	attrs, err := b.Attrs(ctx)
	if err != nil {
		return "", fmt.Errorf("read bucket: %w", friendlyGCS(err))
	}
	var rules []storage.LifecycleRule
	for _, r := range attrs.Lifecycle.Rules {
		if !g.isOurs(r) {
			rules = append(rules, r)
		}
	}
	others := len(rules)
	lc := g.cfg.Lifecycle
	if lc.Enabled {
		for _, t := range lc.Transitions {
			// only move objects that are currently in a "warmer" class
			idx := slices.Index(gcsOrder, t.StorageClass)
			warmer := append([]string{}, gcsOrder[:max(idx, 0)]...)
			warmer = append(warmer, "MULTI_REGIONAL", "REGIONAL", "DURABLE_REDUCED_AVAILABILITY")
			rules = append(rules, storage.LifecycleRule{
				Action:    storage.LifecycleAction{Type: storage.SetStorageClassAction, StorageClass: t.StorageClass},
				Condition: storage.LifecycleCondition{AgeInDays: int64(t.Days), MatchesPrefix: []string{g.cfg.Prefix}, MatchesStorageClasses: warmer},
			})
		}
		if lc.ExpireDays > 0 {
			rules = append(rules, storage.LifecycleRule{
				Action:    storage.LifecycleAction{Type: storage.DeleteAction},
				Condition: storage.LifecycleCondition{AgeInDays: int64(lc.ExpireDays), MatchesPrefix: []string{g.cfg.Prefix}},
			})
		}
	}
	if _, err := b.Update(ctx, storage.BucketAttrsToUpdate{Lifecycle: &storage.Lifecycle{Rules: rules}}); err != nil {
		return "", fmt.Errorf("update lifecycle: %w", friendlyGCS(err))
	}
	if !lc.Enabled {
		return fmt.Sprintf("BackupPilot lifecycle rules removed (%d other rule(s) preserved)", others), nil
	}
	return fmt.Sprintf("lifecycle rules applied to prefix %q (%d other rule(s) preserved)", g.cfg.Prefix, others), nil
}

func friendlyGCS(err error) error {
	if err == nil {
		return nil
	}
	var ge *googleapi.Error
	if errors.As(err, &ge) {
		switch ge.Code {
		case 401:
			return errors.New("invalid service account credentials")
		case 403:
			return fmt.Errorf("permission denied: grant the service account Storage Object Admin on this bucket (%s)", ge.Message)
		case 404:
			return errors.New("bucket not found")
		}
	}
	if errors.Is(err, storage.ErrBucketNotExist) {
		return errors.New("bucket not found")
	}
	return err
}
