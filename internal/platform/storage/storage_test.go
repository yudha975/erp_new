package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestPutThenOpen(t *testing.T) {
	s := NewLocal(t.TempDir())
	key := NewKey(7, ".JPG")
	if !regexp.MustCompile(`^7/\d{4}/\d{2}/[0-9a-f]{24}\.jpg$`).MatchString(key) {
		t.Fatalf("unexpected key %q", key)
	}
	n, err := s.Put(context.Background(), key, strings.NewReader("selfie"))
	if err != nil || n != 6 {
		t.Fatalf("Put = %d, %v", n, err)
	}
	f, err := s.Open(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if b, _ := io.ReadAll(f); string(b) != "selfie" {
		t.Fatalf("read %q", b)
	}
}

func TestOpenMissing(t *testing.T) {
	f, err := NewLocal(t.TempDir()).Open(context.Background(), "1/2026/01/none.jpg")
	if !errors.Is(err, os.ErrNotExist) || f != nil {
		t.Fatalf("Open = %v, %v", f, err)
	}
}

func TestKeysCannotLeaveTheRoot(t *testing.T) {
	s := NewLocal(t.TempDir())
	for _, key := range []string{"", ".", "/etc/passwd", "../x", "a/../../x", "a\x00b"} {
		if _, err := s.Put(context.Background(), key, strings.NewReader("x")); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Put(%q) = %v, want ErrInvalidKey", key, err)
		}
		if _, err := s.Open(context.Background(), key); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Open(%q) = %v, want ErrInvalidKey", key, err)
		}
	}
}
