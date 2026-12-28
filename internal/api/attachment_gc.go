package api

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"time"

	"github.com/nathanperkins/splitledger/internal/db"
	"github.com/nathanperkins/splitledger/internal/storage"
)

const (
	// DefaultAttachmentGCMinAge requires unreferenced files and attachment rows to be
	// strictly older than 24 hours before garbage collection removes them.
	DefaultAttachmentGCMinAge = 24 * time.Hour
	// DefaultAttachmentGCInterval is how often the background orphan GC sweeps.
	DefaultAttachmentGCInterval = 6 * time.Hour
	// DefaultAttachmentGCInitialDelay avoids adding disk/DB scanning to startup latency.
	DefaultAttachmentGCInitialDelay = time.Minute

	attachmentGCTickTimeout = 2 * time.Minute
)

// AttachmentGCConfig configures the conservative background orphan attachment GC worker.
type AttachmentGCConfig struct {
	MinAge       time.Duration
	Interval     time.Duration
	InitialDelay time.Duration
	NowFn        func() time.Time
}

// AttachmentGCResult summarizes a single RunAttachmentGC execution.
type AttachmentGCResult struct {
	ScannedFiles     int
	DeletedFiles     int
	DeletedRows      int
	SkippedProtected int
	SkippedRecent    int
	SkippedUnsafe    int
	Errors           int
}

type gcStorage interface {
	ListFiles() ([]storage.FileInfo, error)
	DeleteIfRegular(ctx context.Context, uri string) (bool, error)
}

// StartAttachmentGCWorker runs conservative orphan attachment cleanup in a background
// goroutine until ctx is canceled. Returns a wait function that blocks until exit.
func StartAttachmentGCWorker(ctx context.Context, sqlDB *sql.DB, store storage.Adapter, cfg AttachmentGCConfig) func() {
	if sqlDB == nil || store == nil {
		return func() {}
	}
	if _, ok := store.(gcStorage); !ok {
		return func() {}
	}
	minAge := cfg.MinAge
	if minAge <= 0 {
		minAge = DefaultAttachmentGCMinAge
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = DefaultAttachmentGCInterval
	}
	initialDelay := cfg.InitialDelay
	if initialDelay < 0 {
		initialDelay = 0
	}
	nowFn := cfg.NowFn
	if nowFn == nil {
		nowFn = time.Now
	}

	done := make(chan struct{})
	go func() {
		defer close(done)

		if initialDelay > 0 {
			timer := time.NewTimer(initialDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}

		runOnce := func() {
			tickCtx, cancel := context.WithTimeout(ctx, attachmentGCTickTimeout)
			defer cancel()
			res, err := RunAttachmentGC(tickCtx, sqlDB, store, nowFn(), minAge)
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					log.Printf("attachment gc: sweep error: %v", err)
				}
				return
			}
			if res.DeletedFiles > 0 || res.DeletedRows > 0 || res.Errors > 0 {
				log.Printf(
					"attachment gc: scanned=%d deleted_files=%d deleted_rows=%d skipped_protected=%d skipped_recent=%d errors=%d",
					res.ScannedFiles, res.DeletedFiles, res.DeletedRows, res.SkippedProtected, res.SkippedRecent, res.Errors,
				)
			}
		}

		runOnce()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runOnce()
			}
		}
	}()

	return func() { <-done }
}

// RunAttachmentGC performs a single conservative sweep over store and the attachments table.
//
// Safety invariants:
//   - Only flat regular non-symlink files matching storage.ValidateAttachmentID inside the
//     confined storage root are ever considered (via os.Root.Lstat/Remove).
//   - Every expenses.receipt_uri (both active AND soft-deleted expenses) is preserved.
//   - Every users.avatar_uri is preserved (avatars share LocalStorage).
//   - Statement/Splitwise import drafts store no attachment URIs on disk or DB.
//   - Files with mtime newer than now-minAge are preserved.
//   - Attachment DB rows with created_at newer than now-minAge (or unparseable) are preserved.
//   - Each deletion re-verifies non-reference inside a SQLite transaction to avoid TOCTOU races.
func RunAttachmentGC(ctx context.Context, sqlDB *sql.DB, store storage.Adapter, now time.Time, minAge time.Duration) (AttachmentGCResult, error) {
	var res AttachmentGCResult
	if sqlDB == nil || store == nil {
		return res, nil
	}
	gcs, ok := store.(gcStorage)
	if !ok {
		return res, nil
	}
	if minAge <= 0 {
		minAge = DefaultAttachmentGCMinAge
	}
	cutoff := now.UTC().Add(-minAge)

	// Sweep expired or already-consumed staged receipt intakes before loading protected URIs
	// so their unreferenced blobs can be reclaimed cleanly (including files older than minAge).
	nowRFC := now.UTC().Format(db.FixedWidthRFC3339Layout)
	expiredRows, expErr := sqlDB.QueryContext(ctx, `SELECT f.storage_uri FROM staged_receipt_intake_files f JOIN staged_receipt_intakes i ON i.id = f.intake_id WHERE i.expires_at <= ? OR i.consumed_at IS NOT NULL`, nowRFC)
	if expErr != nil {
		res.Errors++
		log.Printf("attachment gc: expired staged intake query failed: %s", truncateForLog(expErr.Error()))
	} else {
		var expiredURIs []string
		scanFailed := false
		for expiredRows.Next() {
			var u string
			if scanErr := expiredRows.Scan(&u); scanErr != nil {
				scanFailed = true
				res.Errors++
				log.Printf("attachment gc: expired staged intake scan failed: %s", truncateForLog(scanErr.Error()))
				break
			}
			expiredURIs = append(expiredURIs, u)
		}
		if rowsErr := expiredRows.Err(); rowsErr != nil {
			scanFailed = true
			res.Errors++
			log.Printf("attachment gc: expired staged intake rows failed: %s", truncateForLog(rowsErr.Error()))
		}
		_ = expiredRows.Close()
		if !scanFailed {
			if _, delDBErr := sqlDB.ExecContext(ctx, `DELETE FROM staged_receipt_intakes WHERE expires_at <= ? OR consumed_at IS NOT NULL`, nowRFC); delDBErr != nil {
				res.Errors++
				log.Printf("attachment gc: delete expired staged intakes failed: %s", truncateForLog(delDBErr.Error()))
			} else {
				for _, u := range expiredURIs {
					deleted, delErr := gcs.DeleteIfRegular(ctx, u)
					if delErr != nil {
						if errors.Is(delErr, storage.ErrNotFound) {
							continue
						}
						if errors.Is(delErr, storage.ErrInvalidID) || errors.Is(delErr, storage.ErrInvalidURI) {
							res.SkippedUnsafe++
							continue
						}
						res.Errors++
						log.Printf("attachment gc: staged intake file delete failed: %s", truncateForLog(delErr.Error()))
						continue
					}
					if deleted {
						res.DeletedFiles++
					} else {
						res.SkippedUnsafe++
					}
				}
			}
		}
	}

	protectedURIs, err := loadProtectedStorageURIs(ctx, sqlDB)
	if err != nil {
		return res, err
	}
	attachmentCreatedAt, err := loadAttachmentCreatedAtMap(ctx, sqlDB)
	if err != nil {
		return res, err
	}

	files, err := gcs.ListFiles()
	if err != nil {
		return res, err
	}

	seenDiskURIs := make(map[string]struct{}, len(files))
	for _, fi := range files {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		res.ScannedFiles++

		uri, err := storage.LocalURI(fi.Name)
		if err != nil {
			res.SkippedUnsafe++
			continue
		}
		seenDiskURIs[uri] = struct{}{}

		if _, protected := protectedURIs[uri]; protected {
			res.SkippedProtected++
			continue
		}
		if !fi.ModTime.UTC().Before(cutoff) {
			res.SkippedRecent++
			continue
		}

		rawCreated, hasAttRow := attachmentCreatedAt[uri]
		if hasAttRow {
			createdTime, parseErr := time.Parse(time.RFC3339Nano, rawCreated)
			if parseErr != nil || !createdTime.UTC().Before(cutoff) {
				res.SkippedRecent++
				continue
			}
		}

		// Re-check references inside a write transaction immediately before deleting from disk
		// so a concurrent expense save or avatar update never loses its file.
		safeToDelete, deletedRow, dbErr := claimAndDeleteUnreferencedAttachment(ctx, sqlDB, uri, hasAttRow, rawCreated)
		if dbErr != nil {
			res.Errors++
			log.Printf("attachment gc: db check failed: %s", truncateForLog(dbErr.Error()))
			continue
		}
		if !safeToDelete {
			res.SkippedProtected++
			continue
		}
		if deletedRow {
			res.DeletedRows++
		}

		deleted, delErr := gcs.DeleteIfRegular(ctx, uri)
		if delErr != nil {
			if errors.Is(delErr, storage.ErrNotFound) {
				continue
			}
			if errors.Is(delErr, storage.ErrInvalidID) || errors.Is(delErr, storage.ErrInvalidURI) {
				res.SkippedUnsafe++
				continue
			}
			res.Errors++
			log.Printf("attachment gc: file delete failed: %s", truncateForLog(delErr.Error()))
			continue
		}
		if deleted {
			res.DeletedFiles++
		} else {
			res.SkippedUnsafe++
		}
	}

	// Prune stale unreferenced attachments DB rows whose files are already missing from disk.
	for uri, rawCreated := range attachmentCreatedAt {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if _, onDisk := seenDiskURIs[uri]; onDisk {
			continue
		}
		if _, protected := protectedURIs[uri]; protected {
			res.SkippedProtected++
			continue
		}
		if _, err := storage.ParseLocalURI(uri); err != nil {
			res.SkippedUnsafe++
			continue
		}
		createdTime, parseErr := time.Parse(time.RFC3339Nano, rawCreated)
		if parseErr != nil || !createdTime.UTC().Before(cutoff) {
			res.SkippedRecent++
			continue
		}
		safe, deletedRow, dbErr := claimAndDeleteUnreferencedAttachment(ctx, sqlDB, uri, true, rawCreated)
		if dbErr != nil {
			res.Errors++
			log.Printf("attachment gc: prune missing-file row failed: %s", truncateForLog(dbErr.Error()))
			continue
		}
		if !safe {
			res.SkippedProtected++
			continue
		}
		if deletedRow {
			res.DeletedRows++
		}
	}

	return res, nil
}

func loadProtectedStorageURIs(ctx context.Context, sqlDB *sql.DB) (map[string]struct{}, error) {
	protected := make(map[string]struct{})

	// Protect ALL expenses.receipt_uri values (both active and soft-deleted so restore always works).
	expRows, err := sqlDB.QueryContext(ctx, `SELECT receipt_uri FROM expenses WHERE receipt_uri IS NOT NULL AND receipt_uri <> ''`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = expRows.Close() }()
	for expRows.Next() {
		var uri string
		if err := expRows.Scan(&uri); err != nil {
			return nil, err
		}
		protected[uri] = struct{}{}
	}
	if err := expRows.Err(); err != nil {
		return nil, err
	}

	// Protect ALL expense_attachments.attachment_uri values (multi-page receipts on active & soft-deleted expenses).
	eaRows, err := sqlDB.QueryContext(ctx, `SELECT attachment_uri FROM expense_attachments WHERE attachment_uri <> ''`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = eaRows.Close() }()
	for eaRows.Next() {
		var uri string
		if err := eaRows.Scan(&uri); err != nil {
			return nil, err
		}
		protected[uri] = struct{}{}
	}
	if err := eaRows.Err(); err != nil {
		return nil, err
	}

	// Protect ALL users.avatar_uri values (avatars share LocalStorage with receipts).
	userRows, err := sqlDB.QueryContext(ctx, `SELECT avatar_uri FROM users WHERE avatar_uri IS NOT NULL AND avatar_uri <> ''`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = userRows.Close() }()
	for userRows.Next() {
		var uri string
		if err := userRows.Scan(&uri); err != nil {
			return nil, err
		}
		protected[uri] = struct{}{}
	}
	if err := userRows.Err(); err != nil {
		return nil, err
	}

	// Protect ALL active (unconsumed, unexpired) staged_receipt_intake_files storage URIs.
	intakeRows, err := sqlDB.QueryContext(ctx, `SELECT f.storage_uri FROM staged_receipt_intake_files f JOIN staged_receipt_intakes i ON i.id = f.intake_id WHERE i.consumed_at IS NULL AND f.storage_uri <> ''`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = intakeRows.Close() }()
	for intakeRows.Next() {
		var uri string
		if err := intakeRows.Scan(&uri); err != nil {
			return nil, err
		}
		protected[uri] = struct{}{}
	}
	if err := intakeRows.Err(); err != nil {
		return nil, err
	}

	return protected, nil
}

func loadAttachmentCreatedAtMap(ctx context.Context, sqlDB *sql.DB) (map[string]string, error) {
	rows, err := sqlDB.QueryContext(ctx, `SELECT uri, created_at FROM attachments`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]string)
	for rows.Next() {
		var uri, createdAt string
		if err := rows.Scan(&uri, &createdAt); err != nil {
			return nil, err
		}
		out[uri] = createdAt
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func claimAndDeleteUnreferencedAttachment(
	ctx context.Context,
	sqlDB *sql.DB,
	uri string,
	expectRow bool,
	expectedCreatedAt string,
) (safeToDelete bool, deletedRow bool, err error) {
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return false, false, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	var refCount int
	if err := conn.QueryRowContext(
		ctx,
		`SELECT
			(SELECT COUNT(*) FROM expenses WHERE receipt_uri = ?) +
			(SELECT COUNT(*) FROM expense_attachments WHERE attachment_uri = ?) +
			(SELECT COUNT(*) FROM users WHERE avatar_uri = ?) +
			(SELECT COUNT(*) FROM staged_receipt_intake_files f JOIN staged_receipt_intakes i ON i.id = f.intake_id WHERE i.consumed_at IS NULL AND f.storage_uri = ?)`,
		uri, uri, uri, uri,
	).Scan(&refCount); err != nil {
		return false, false, err
	}
	if refCount > 0 {
		return false, false, nil
	}

	if expectRow {
		res, err := conn.ExecContext(
			ctx,
			`DELETE FROM attachments
			 WHERE uri = ? AND created_at = ?
			   AND NOT EXISTS (SELECT 1 FROM expenses WHERE receipt_uri = ?)
			   AND NOT EXISTS (SELECT 1 FROM expense_attachments WHERE attachment_uri = ?)
			   AND NOT EXISTS (SELECT 1 FROM users WHERE avatar_uri = ?)
			   AND NOT EXISTS (SELECT 1 FROM staged_receipt_intake_files f JOIN staged_receipt_intakes i ON i.id = f.intake_id WHERE i.consumed_at IS NULL AND f.storage_uri = ?)`,
			uri, expectedCreatedAt, uri, uri, uri, uri,
		)
		if err != nil {
			return false, false, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return false, false, err
		}
		if affected == 0 {
			// Row either disappeared or changed timestamp concurrently; skip safely until next sweep.
			return false, false, nil
		}
		deletedRow = true
	} else {
		// Disk-only orphan: verify no attachment row appeared concurrently before removing file.
		var attCount int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM attachments WHERE uri = ?`, uri).Scan(&attCount); err != nil {
			return false, false, err
		}
		if attCount > 0 {
			return false, false, nil
		}
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return false, false, err
	}
	committed = true
	return true, deletedRow, nil
}
