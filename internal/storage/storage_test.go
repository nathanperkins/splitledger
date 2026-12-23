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
