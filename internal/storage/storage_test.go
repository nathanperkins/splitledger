package storage_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/nathanperkins/splitledger/internal/storage"
)

func TestLocalStorageRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("new local storage: %v", err)
	}
	defer func() { _ = store.Close() }()

	payload := []byte("fake-jpeg-bytes")
	uri, err := store.Put(ctx, "abc123.jpg", payload)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if uri != "local://abc123.jpg" {
		t.Fatalf("uri = %q, want local://abc123.jpg", uri)
	}

	if _, err := store.Put(ctx, "abc123.jpg", []byte("overwrite-attempt")); err == nil {
		t.Fatal("expected Put to reject overwriting existing attachment id")
	}

	rc, err := store.Open(ctx, uri)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}

	if err := store.Delete(ctx, uri); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := store.Open(ctx, uri); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestValidateAttachmentIDRejections(t *testing.T) {
	invalid := []string{
		"",
		"../etc/passwd",
		"..%2F..%2Fetc%2Fpasswd",
		"sub/file.jpg",
		".hidden.jpg",
		"a\\b.jpg",
		"file\x00.jpg",
		"noext",
		"bad name.jpg",
		"../abc.jpg",
	}
	for _, id := range invalid {
		if err := storage.ValidateAttachmentID(id); !errors.Is(err, storage.ErrInvalidID) {
			t.Errorf("ValidateAttachmentID(%q) = %v, want ErrInvalidID", id, err)
		}
	}

	if err := storage.ValidateAttachmentID("abc_123-XYZ.jpeg"); err != nil {
		t.Errorf("expected valid id, got %v", err)
	}
}

func TestLocalStorageRejectsSymlinkEscapeAndBadSchemes(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(rootDir, "escape.txt")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	store, err := storage.NewLocalStorage(rootDir)
	if err != nil {
		t.Fatalf("new local storage: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.Open(ctx, "local://escape.txt"); err == nil {
		t.Fatal("expected os.Root to reject symlink escaping storage root")
	}
	if _, err := store.Open(ctx, "gs://bucket/abc123.jpg"); !errors.Is(err, storage.ErrInvalidURI) {
		t.Fatalf("expected ErrInvalidURI for gs:// scheme, got %v", err)
	}
}

func TestContentTypeForExt(t *testing.T) {
	cases := map[string]string{
		"a.jpg":  "image/jpeg",
		"a.JPEG": "image/jpeg",
		"a.png":  "image/png",
		"a.webp": "image/webp",
		"a.pdf":  "application/pdf",
		"a.html": "application/octet-stream",
		"a.svg":  "application/octet-stream",
		"a.txt":  "application/octet-stream",
	}
	for id, want := range cases {
		if got := storage.ContentTypeForExt(id); got != want {
			t.Errorf("ContentTypeForExt(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestLocalStorageUsageListAndDeleteIfRegular(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "secret.jpg")
	if err := os.WriteFile(outsideFile, []byte("outside-secret-data"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(rootDir, "escape.jpg")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if err := os.Mkdir(filepath.Join(rootDir, "subdir.jpg"), 0o750); err != nil {
		t.Fatalf("create subdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, ".hidden.jpg"), []byte("dotfile"), 0o600); err != nil {
		t.Fatalf("write dotfile: %v", err)
	}

	store, err := storage.NewLocalStorage(rootDir)
	if err != nil {
		t.Fatalf("new local storage: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.Put(ctx, "valid1.jpg", []byte("123456")); err != nil {
		t.Fatalf("put valid1: %v", err)
	}
	if _, err := store.Put(ctx, "valid2.png", []byte("abcd")); err != nil {
		t.Fatalf("put valid2: %v", err)
	}

	used, err := store.UsageBytes()
	if err != nil {
		t.Fatalf("UsageBytes: %v", err)
	}
	// valid1 (6) + valid2 (4) + .hidden.jpg (7) = 17; symlink and subdir skipped.
	if used != 17 {
		t.Fatalf("UsageBytes = %d, want 17", used)
	}

	files, err := store.ListFiles()
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("ListFiles len = %d (%+v), want 2", len(files), files)
	}

	// Symlink and directory must never be deleted by DeleteIfRegular.
	deleted, err := store.DeleteIfRegular(ctx, "local://escape.jpg")
	if err != nil || deleted {
		t.Fatalf("DeleteIfRegular symlink = (%t, %v), want (false, nil)", deleted, err)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outside symlink target should remain untouched: %v", err)
	}
	deleted, err = store.DeleteIfRegular(ctx, "local://subdir.jpg")
	if err != nil || deleted {
		t.Fatalf("DeleteIfRegular subdir = (%t, %v), want (false, nil)", deleted, err)
	}

	// Invalid URI rejected.
	if _, err := store.DeleteIfRegular(ctx, "local://../secret.jpg"); !errors.Is(err, storage.ErrInvalidURI) {
		t.Fatalf("DeleteIfRegular traversal err = %v, want ErrInvalidURI", err)
	}

	// Regular file removed cleanly.
	deleted, err = store.DeleteIfRegular(ctx, "local://valid1.jpg")
	if err != nil || !deleted {
		t.Fatalf("DeleteIfRegular valid1 = (%t, %v), want (true, nil)", deleted, err)
	}
	if _, err := store.DeleteIfRegular(ctx, "local://valid1.jpg"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("second DeleteIfRegular err = %v, want ErrNotFound", err)
	}
}
