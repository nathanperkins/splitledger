package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const localSchemePrefix = "local://"

var (
	// ErrInvalidID indicates an attachment identifier failed strict validation.
	ErrInvalidID = errors.New("invalid attachment id")
	// ErrInvalidURI indicates an attachment URI uses an unsupported scheme or invalid identifier.
	ErrInvalidURI = errors.New("invalid attachment uri")
	// ErrNotFound indicates the requested attachment does not exist.
	ErrNotFound = errors.New("attachment not found")

	validAttachmentIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}\.[A-Za-z0-9]{1,8}$`)
)

// Adapter abstracts scheme-based storage for receipt attachments.
type Adapter interface {
	Put(ctx context.Context, id string, data []byte) (uri string, err error)
	Open(ctx context.Context, uri string) (io.ReadCloser, error)
	Delete(ctx context.Context, uri string) error
}

// ValidateAttachmentID strictly validates a flat attachment filename.
func ValidateAttachmentID(id string) error {
	if !validAttachmentIDRe.MatchString(id) {
		return fmt.Errorf("%w: %q", ErrInvalidID, id)
	}
	return nil
}

// ParseLocalURI validates a local://<id> URI and returns its safe identifier.
func ParseLocalURI(uri string) (string, error) {
	if !strings.HasPrefix(uri, localSchemePrefix) {
		return "", fmt.Errorf("%w: unsupported scheme in %q", ErrInvalidURI, uri)
	}
	id := strings.TrimPrefix(uri, localSchemePrefix)
	if err := ValidateAttachmentID(id); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidURI, err)
	}
	return id, nil
}

// LocalURI returns the canonical local:// URI for a validated attachment ID.
func LocalURI(id string) (string, error) {
	if err := ValidateAttachmentID(id); err != nil {
		return "", err
	}
	return localSchemePrefix + id, nil
}

// ContentTypeForExt maps allowlisted attachment extensions to safe MIME types.
func ContentTypeForExt(id string) string {
	switch strings.ToLower(filepath.Ext(id)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	default:
		return "application/octet-stream"
	}
}

// LocalStorage stores attachments inside a confined directory backed by os.Root.
type LocalStorage struct {
	root *os.Root
}

// NewLocalStorage ensures rootDir exists and opens it with os.OpenRoot.
func NewLocalStorage(rootDir string) (*LocalStorage, error) {
	if err := os.MkdirAll(rootDir, 0o750); err != nil {
		return nil, fmt.Errorf("create attachments directory: %w", err)
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, fmt.Errorf("open attachments root: %w", err)
	}
	return &LocalStorage{root: root}, nil
}

// Close releases the underlying os.Root handle.
func (s *LocalStorage) Close() error {
	if s == nil || s.root == nil {
		return nil
	}
	return s.root.Close()
}

// Put writes data to the confined root directory under id and returns local://<id>.
func (s *LocalStorage) Put(_ context.Context, id string, data []byte) (string, error) {
	if err := ValidateAttachmentID(id); err != nil {
		return "", err
	}
	f, err := s.root.OpenFile(id, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o640)
	if err != nil {
		return "", fmt.Errorf("create attachment %q: %w", id, err)
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		_ = s.root.Remove(id)
		return "", fmt.Errorf("write attachment %q: %w", id, writeErr)
	}
	if closeErr != nil {
		_ = s.root.Remove(id)
		return "", fmt.Errorf("close attachment %q: %w", id, closeErr)
	}
	return localSchemePrefix + id, nil
}

// Open returns a reader for the attachment referenced by uri.
func (s *LocalStorage) Open(_ context.Context, uri string) (io.ReadCloser, error) {
	id, err := ParseLocalURI(uri)
	if err != nil {
		return nil, err
	}
	f, err := s.root.Open(id)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("open attachment %q: %w", id, err)
	}
	return f, nil
}

// Delete removes the attachment referenced by uri from the confined root directory.
func (s *LocalStorage) Delete(_ context.Context, uri string) error {
	id, err := ParseLocalURI(uri)
	if err != nil {
		return err
	}
	if err := s.root.Remove(id); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNotFound
		}
		return fmt.Errorf("delete attachment %q: %w", id, err)
	}
	return nil
}

// FileInfo describes a regular attachment file residing directly inside LocalStorage.
type FileInfo struct {
	Name    string
	Size    int64
	ModTime time.Time
}

// ListFiles lists regular, non-symlink files directly inside the confined root directory
// whose names satisfy ValidateAttachmentID. Directories, symlinks, special files, and
// unexpected filenames are skipped safely.
func (s *LocalStorage) ListFiles() ([]FileInfo, error) {
	if s == nil || s.root == nil {
		return nil, errors.New("local storage is closed")
	}
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("read attachments directory: %w", err)
	}
	files := make([]FileInfo, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if err := ValidateAttachmentID(name); err != nil {
			continue
		}
		info, err := s.root.Lstat(name)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("lstat attachment %q: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		files = append(files, FileInfo{
			Name:    name,
			Size:    info.Size(),
			ModTime: info.ModTime(),
		})
	}
	return files, nil
}

// UsageBytes returns the cumulative size in bytes of regular non-symlink files inside root.
func (s *LocalStorage) UsageBytes() (int64, error) {
	if s == nil || s.root == nil {
		return 0, errors.New("local storage is closed")
	}
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return 0, fmt.Errorf("read attachments directory: %w", err)
	}
	var total int64
	for _, entry := range entries {
		info, err := s.root.Lstat(entry.Name())
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return 0, fmt.Errorf("lstat attachment %q: %w", entry.Name(), err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		sz := info.Size()
		if sz > 0 {
			if total > math.MaxInt64-sz {
				total = math.MaxInt64
			} else {
				total += sz
			}
		}
	}
	return total, nil
}

// DeleteIfRegular removes uri from the confined root directory only if it refers to a
// regular non-symlink file. Returns ErrNotFound if absent or ErrInvalidID/ErrInvalidURI
// if uri is unsafe; returns (false, nil) after skipping non-regular entries.
func (s *LocalStorage) DeleteIfRegular(_ context.Context, uri string) (bool, error) {
	if s == nil || s.root == nil {
		return false, errors.New("local storage is closed")
	}
	id, err := ParseLocalURI(uri)
	if err != nil {
		return false, err
	}
	info, err := s.root.Lstat(id)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, ErrNotFound
		}
		return false, fmt.Errorf("lstat attachment %q: %w", id, err)
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	if err := s.root.Remove(id); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, ErrNotFound
		}
		return false, fmt.Errorf("delete attachment %q: %w", id, err)
	}
	return true, nil
}
