// Package storage implements backup destinations (local filesystem, S3, GCS).
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
)

var ErrNotFound = errors.New("object not found")

type TestResult struct {
	OK        bool     `json:"ok"`
	Message   string   `json:"message,omitempty"`
	FreeBytes int64    `json:"free_bytes,omitempty"`
	Error     string   `json:"error,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

type Driver interface {
	// Put streams r to key (relative to the destination prefix) and returns bytes written.
	Put(ctx context.Context, key string, r io.Reader) (int64, error)
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	// Delete removes key; a missing object is not an error.
	Delete(ctx context.Context, key string) error
	Test(ctx context.Context) *TestResult
	StorageClass() string
}

// Lifecycler is implemented by cloud drivers that can manage bucket lifecycle rules.
type Lifecycler interface {
	ApplyLifecycle(ctx context.Context) (string, error)
}

type Transition struct {
	Days         int    `json:"days"`
	StorageClass string `json:"storage_class"`
}

type Lifecycle struct {
	Enabled     bool         `json:"enabled"`
	Transitions []Transition `json:"transitions"`
	ExpireDays  int          `json:"expire_days"`
}

// Config is the non-secret part of a destination (stored as plain JSON).
type Config struct {
	Path           string    `json:"path,omitempty"`
	Bucket         string    `json:"bucket,omitempty"`
	Region         string    `json:"region,omitempty"`
	Endpoint       string    `json:"endpoint,omitempty"`
	ForcePathStyle bool      `json:"force_path_style,omitempty"`
	Prefix         string    `json:"prefix,omitempty"`
	StorageClass   string    `json:"storage_class,omitempty"`
	Lifecycle      Lifecycle `json:"lifecycle"`
}

// Secrets are stored encrypted (AES-256-GCM) in SQLite.
type Secrets struct {
	AccessKeyID        string `json:"access_key_id,omitempty"`
	SecretAccessKey    string `json:"secret_access_key,omitempty"`
	ServiceAccountJSON string `json:"service_account_json,omitempty"`
}

type Options struct {
	BackupRoot string
	S3PartSize int64
}

func New(ctx context.Context, typ string, cfg Config, sec Secrets, o Options) (Driver, error) {
	cfg.Prefix = CleanPrefix(cfg.Prefix)
	switch typ {
	case "local":
		return newLocal(cfg, o.BackupRoot)
	case "s3":
		return newS3(ctx, cfg, sec, o)
	case "gcs":
		return newGCS(ctx, cfg, sec)
	}
	return nil, fmt.Errorf("unknown destination type %q", typ)
}

// CleanPrefix normalises "/a//b/" -> "a/b/" ; empty stays empty.
func CleanPrefix(p string) string {
	p = strings.TrimSpace(p)
	p = strings.Trim(path.Clean("/"+p), "/")
	if p == "" || p == "." {
		return ""
	}
	return p + "/"
}

// ---- storage-class knowledge ----

var S3Classes = []string{"STANDARD", "INTELLIGENT_TIERING", "STANDARD_IA", "ONEZONE_IA", "GLACIER_IR", "GLACIER", "DEEP_ARCHIVE"}
var GCSClasses = []string{"STANDARD", "NEARLINE", "COLDLINE", "ARCHIVE"}

// MinStorageDays is the minimum billed storage duration per class (early-delete fee).
func MinStorageDays(typ, class string) int {
	m := map[string]int{}
	switch typ {
	case "s3":
		m = map[string]int{"STANDARD_IA": 30, "ONEZONE_IA": 30, "GLACIER_IR": 90, "GLACIER": 90, "DEEP_ARCHIVE": 180}
	case "gcs":
		m = map[string]int{"NEARLINE": 30, "COLDLINE": 90, "ARCHIVE": 365}
	}
	return m[strings.ToUpper(class)]
}

// NeedsRehydration reports classes whose objects cannot be read directly.
func NeedsRehydration(typ, class string) bool {
	return typ == "s3" && (class == "GLACIER" || class == "DEEP_ARCHIVE")
}

func ValidateConfig(typ string, c *Config) error {
	c.Prefix = CleanPrefix(c.Prefix)
	c.StorageClass = strings.ToUpper(strings.TrimSpace(c.StorageClass))
	var classes []string
	switch typ {
	case "local":
		if strings.TrimSpace(c.Path) == "" {
			return errors.New("local path is required")
		}
		c.Lifecycle = Lifecycle{}
		c.StorageClass = ""
		return nil
	case "s3":
		classes = S3Classes
		if c.Bucket == "" {
			return errors.New("bucket is required")
		}
		if c.Region == "" {
			c.Region = "us-east-1"
		}
	case "gcs":
		classes = GCSClasses
		if c.Bucket == "" {
			return errors.New("bucket is required")
		}
	default:
		return fmt.Errorf("unknown destination type %q", typ)
	}
	if c.StorageClass == "" {
		c.StorageClass = "STANDARD"
	}
	if !contains(classes, c.StorageClass) {
		return fmt.Errorf("storage class %q is not valid for %s (valid: %s)", c.StorageClass, typ, strings.Join(classes, ", "))
	}
	lc := &c.Lifecycle
	if !lc.Enabled {
		return nil
	}
	if c.Prefix == "" {
		return errors.New("a prefix (folder) is required when lifecycle rules are enabled, so the rule only touches BackupPilot files")
	}
	sort.Slice(lc.Transitions, func(i, j int) bool { return lc.Transitions[i].Days < lc.Transitions[j].Days })
	last := 0
	for i := range lc.Transitions {
		t := &lc.Transitions[i]
		t.StorageClass = strings.ToUpper(t.StorageClass)
		if !contains(classes, t.StorageClass) || t.StorageClass == "STANDARD" {
			return fmt.Errorf("invalid transition storage class %q", t.StorageClass)
		}
		if t.Days < 1 || t.Days <= last && i > 0 {
			return errors.New("transition days must be positive and increasing")
		}
		if typ == "s3" && (t.StorageClass == "STANDARD_IA" || t.StorageClass == "ONEZONE_IA") && t.Days < 30 {
			return fmt.Errorf("AWS requires objects to be at least 30 days old before moving to %s", t.StorageClass)
		}
		last = t.Days
	}
	if lc.ExpireDays > 0 && lc.ExpireDays <= last {
		return errors.New("expire days must be greater than the last transition day")
	}
	if len(lc.Transitions) == 0 && lc.ExpireDays == 0 {
		return errors.New("lifecycle enabled but no transitions or expiry configured")
	}
	return nil
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// Manifest is written next to every backup so files are self-describing
// and restorable without BackupPilot's database.
type Manifest struct {
	Tool          string `json:"tool"`
	Plan          string `json:"plan"`
	Source        string `json:"source"`
	Engine        string `json:"engine"`
	ServerVersion string `json:"server_version"`
	ClientTool    string `json:"client_tool"`
	File          string `json:"file"`
	SizeBytes     int64  `json:"size_bytes"`
	SHA256        string `json:"sha256"`
	Compression   string `json:"compression"`
	Encrypted     bool   `json:"encrypted"`
	CreatedAt     string `json:"created_at"`
	RestoreHint   string `json:"restore_hint"`
}

func (m *Manifest) JSON() []byte { b, _ := json.MarshalIndent(m, "", "  "); return b }
