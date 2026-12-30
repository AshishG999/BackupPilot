package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"backuppilot/internal/storage"
)

// TestBackupPilotS3Driver runs BackupPilot's real S3 driver (AWS SDK v2) against s3server.
func TestBackupPilotS3Driver(t *testing.T) {
	srv := &server{accessKey: "testkey", buckets: map[string]map[string]*object{"backups": {}},
		lifecycle: map[string][]byte{}, uploads: map[string]*upload{}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx := context.Background()

	cfg := storage.Config{Bucket: "backups", Region: "us-east-1", Endpoint: ts.URL, ForcePathStyle: true, Prefix: "bp/",
		Lifecycle: storage.Lifecycle{Enabled: true, Transitions: []storage.Transition{{Days: 30, StorageClass: "STANDARD_IA"}}, ExpireDays: 365}}
	sec := storage.Secrets{AccessKeyID: "testkey", SecretAccessKey: "secret"}
	drv, err := storage.New(ctx, "s3", cfg, sec, storage.Options{S3PartSize: 5 << 20})
	if err != nil {
		t.Fatal(err)
	}

	if r := drv.Test(ctx); !r.OK {
		t.Fatalf("Test: %s", r.Error)
	}

	// single PutObject
	if _, err := drv.Put(ctx, "small.json", strings.NewReader(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	// multipart: 12 MiB with 5 MiB parts = 3 parts
	big := make([]byte, 12<<20)
	_, _ = rand.Read(big)
	n, err := drv.Put(ctx, "big.dump", bytes.NewReader(big))
	if err != nil || n != int64(len(big)) {
		t.Fatalf("multipart put: n=%d err=%v", n, err)
	}
	rc, err := drv.Get(ctx, "big.dump")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, big) {
		t.Fatalf("multipart round trip mismatch: %d bytes", len(got))
	}
	if obj := srv.buckets["backups"]["bp/big.dump"]; !strings.HasSuffix(obj.etag, `-3"`) {
		t.Fatalf("expected 3-part multipart etag, got %s", obj.etag)
	}

	// delete is idempotent; missing objects map to ErrNotFound
	for i := 0; i < 2; i++ {
		if err := drv.Delete(ctx, "small.json"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := drv.Get(ctx, "small.json"); err != storage.ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	// lifecycle: applied, merged with a foreign rule, then removed with the foreign rule kept
	srv.lifecycle["backups"] = []byte(`<LifecycleConfiguration><Rule><ID>other</ID><Status>Enabled</Status><Filter><Prefix>x/</Prefix></Filter><Expiration><Days>7</Days></Expiration></Rule></LifecycleConfiguration>`)
	lc := drv.(storage.Lifecycler)
	if msg, err := lc.ApplyLifecycle(ctx); err != nil || !strings.Contains(msg, "1 other rule(s) preserved") {
		t.Fatalf("apply lifecycle: %q %v", msg, err)
	}
	if x := string(srv.lifecycle["backups"]); !strings.Contains(x, "backuppilot:bp") || !strings.Contains(x, "<ID>other</ID>") || !strings.Contains(x, "STANDARD_IA") {
		t.Fatalf("lifecycle not merged: %s", x)
	}
	cfg.Lifecycle.Enabled = false
	drv2, _ := storage.New(ctx, "s3", cfg, sec, storage.Options{})
	if _, err := drv2.(storage.Lifecycler).ApplyLifecycle(ctx); err != nil {
		t.Fatal(err)
	}
	if x := string(srv.lifecycle["backups"]); strings.Contains(x, "backuppilot:bp") || !strings.Contains(x, "<ID>other</ID>") {
		t.Fatalf("lifecycle rule not removed cleanly: %s", x)
	}

	// wrong access key and missing bucket produce friendly errors
	bad, _ := storage.New(ctx, "s3", cfg, storage.Secrets{AccessKeyID: "nope", SecretAccessKey: "x"}, storage.Options{})
	if r := bad.Test(ctx); r.OK || !strings.Contains(r.Error, "invalid access key") {
		t.Fatalf("wrong key: %+v", r)
	}
	cfg.Bucket = "does-not-exist"
	missing, _ := storage.New(ctx, "s3", cfg, sec, storage.Options{})
	if r := missing.Test(ctx); r.OK || !strings.Contains(r.Error, "bucket does not exist") {
		t.Fatalf("missing bucket: %+v", r)
	}
}
