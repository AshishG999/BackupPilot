package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type Local struct {
	dir string
}

func newLocal(cfg Config, root string) (*Local, error) {
	dir, err := ResolveLocalPath(cfg.Path, root)
	if err != nil {
		return nil, err
	}
	return &Local{dir: dir}, nil
}

// ResolveLocalPath confines local destinations to BACKUP_ROOT (a Docker volume),
// preventing writes to arbitrary container paths such as /data or /etc.
func ResolveLocalPath(p, root string) (string, error) {
	p = strings.TrimSpace(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	p = filepath.Clean(p)
	if p != root && !strings.HasPrefix(p, root+string(filepath.Separator)) {
		return "", fmt.Errorf("local path must be inside %s (the mounted backups volume)", root)
	}
	return p, nil
}

func (l *Local) full(key string) (string, error) {
	p := filepath.Clean(filepath.Join(l.dir, filepath.FromSlash(key)))
	if !strings.HasPrefix(p, l.dir+string(filepath.Separator)) {
		return "", errors.New("invalid key")
	}
	return p, nil
}

func (l *Local) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	p, err := l.full(key)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return 0, err
	}
	tmp := p + ".partial"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return n, err
	}
	return n, os.Rename(tmp, p) // atomic: a file at the final name is always complete
}

func (l *Local) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	p, err := l.full(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	return f, err
}

func (l *Local) Delete(ctx context.Context, key string) error {
	p, err := l.full(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// remove now-empty parent dirs up to the destination root
	for d := filepath.Dir(p); d != l.dir && strings.HasPrefix(d, l.dir); d = filepath.Dir(d) {
		if os.Remove(d) != nil {
			break
		}
	}
	return nil
}

func FreeBytes(dir string) int64 {
	var st syscall.Statfs_t
	for d := dir; ; d = filepath.Dir(d) {
		if syscall.Statfs(d, &st) == nil {
			return int64(st.Bavail) * int64(st.Bsize)
		}
		if d == "/" || d == "." {
			return -1
		}
	}
}

func (l *Local) Test(ctx context.Context) *TestResult {
	if err := os.MkdirAll(l.dir, 0o750); err != nil {
		return &TestResult{Error: fmt.Sprintf("cannot create %s: %v (check the volume mount and its permissions)", l.dir, err)}
	}
	f, err := os.CreateTemp(l.dir, ".backuppilot-test-*")
	if err != nil {
		return &TestResult{Error: fmt.Sprintf("%s is not writable: %v (the container runs as uid %d; chown the host folder)", l.dir, err, os.Getuid())}
	}
	f.Close()
	os.Remove(f.Name())
	free := FreeBytes(l.dir)
	r := &TestResult{OK: true, FreeBytes: free, Message: fmt.Sprintf("%s is writable", l.dir)}
	if free >= 0 && free < 1<<30 {
		r.Warnings = append(r.Warnings, "less than 1 GiB free on this volume")
	}
	return r
}

func (l *Local) StorageClass() string { return "" }
