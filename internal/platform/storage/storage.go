// Package storage keeps uploaded files (selfies, attachments) outside the served
// directory. Handlers only ever see an opaque key; the bytes are reachable through
// /files/{id} after a permission check.
package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// ErrInvalidKey is returned for a key that could point outside the storage root.
var ErrInvalidKey = errors.New("storage: invalid key")

// Storage is what the handlers need from a file store.
type Storage interface {
	Put(ctx context.Context, key string, r io.Reader) (int64, error)
	Open(ctx context.Context, key string) (io.ReadCloser, error)
}

// NewKey returns an unguessable key: <tenant>/<year>/<month>/<random>.<ext>.
func NewKey(tenantID int64, ext string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("storage: rand: " + err.Error())
	}
	now := time.Now()
	ext = strings.TrimPrefix(strings.ToLower(ext), ".")
	if ext == "" {
		ext = "bin"
	}
	return fmt.Sprintf("%d/%04d/%02d/%s.%s", tenantID, now.Year(), int(now.Month()), hex.EncodeToString(b[:]), ext)
}

// Local stores files on disk below one root directory.
type Local struct {
	root string
}

// NewLocal returns a store below root. Directories are created when a file is written.
func NewLocal(root string) *Local { return &Local{root: root} }

// Put writes r under key and returns its size. A partly written file is removed.
func (l *Local) Put(_ context.Context, key string, r io.Reader) (int64, error) {
	full, err := l.resolve(key)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return 0, err
	}
	f, err := os.Create(full)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, r)
	if err := errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(full)
		return 0, err
	}
	return n, nil
}

// Open returns the file stored under key. The caller closes it.
func (l *Local) Open(_ context.Context, key string) (io.ReadCloser, error) {
	full, err := l.resolve(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// resolve turns a key into a path and refuses everything that would leave the root.
func (l *Local) resolve(key string) (string, error) {
	if key == "" || strings.Contains(key, "..") || strings.HasPrefix(key, "/") || strings.ContainsRune(key, 0) {
		return "", ErrInvalidKey
	}
	clean := path.Clean(key)
	if clean == "." || strings.HasPrefix(clean, "../") {
		return "", ErrInvalidKey
	}
	root, err := filepath.Abs(l.root)
	if err != nil {
		return "", err
	}
	full, err := filepath.Abs(filepath.Join(l.root, clean))
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(full, root+string(filepath.Separator)) {
		return "", ErrInvalidKey
	}
	return full, nil
}
