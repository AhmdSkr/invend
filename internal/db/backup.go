package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Backup copies the database at dbPath to target while the server may be
// writing to it. It reads through a read-only connection, so it can neither
// migrate nor change the database, and it refuses to overwrite anything.
func Backup(ctx context.Context, dbPath, target string) error {
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("back up %s: %w", dbPath, err)
	}
	if _, err := os.Lstat(target); err == nil {
		return fmt.Errorf("back up %s: target %s already exists", dbPath, target)
	}

	src, err := sql.Open("sqlite", dsn(dbPath, readOnly))
	if err != nil {
		return fmt.Errorf("back up %s: %w", dbPath, err)
	}
	defer src.Close()

	if err := vacuumInto(ctx, src, target); err != nil {
		return fmt.Errorf("back up %s: %w", dbPath, err)
	}
	// A copy that fails the check would fail exactly when it is needed.
	if err := integrityCheck(ctx, target); err != nil {
		os.Remove(target)
		return fmt.Errorf("back up %s: %w", dbPath, err)
	}
	return nil
}

// Restore replaces the database at dbPath with the backup, keeping a snapshot
// of the current one and moving its -wal and -shm beside it. Nothing may have the database open: a running server
// would go on using the replaced file. The backup is copied, never moved, and
// only renamed into place once complete, so any failure leaves the current
// database as it was.
//
// A backup older than migrations is accepted and migrates on the next Open.
// One holding a migration that migrations lacks came from a newer binary and
// is refused.
func Restore(ctx context.Context, dbPath, backup string, migrations fs.FS) error {
	dir := filepath.Dir(dbPath)
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("restore %s: database directory: %w", dbPath, err)
	}
	if err := checkBackup(ctx, backup, migrations); err != nil {
		return fmt.Errorf("restore %s: %w", dbPath, err)
	}

	snapshot := dbPath + ".before-restore-" + stamp()
	old, err := os.Stat(dbPath)
	switch {
	case err == nil:
		if err := snapshotForRestore(ctx, dbPath, snapshot); err != nil {
			return fmt.Errorf("restore %s: %w", dbPath, err)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("restore %s: %w", dbPath, err)
	}

	tmp, err := stage(backup, dir, filepath.Base(dbPath))
	if err != nil {
		return fmt.Errorf("restore %s: %w", dbPath, err)
	}
	defer os.Remove(tmp) // a no-op once renamed
	if old != nil {
		if err := chownLike(tmp, old); err != nil {
			return fmt.Errorf("restore %s: %w", dbPath, err)
		}
	}

	// Left beside the new file, the old WAL would be replayed into it. Moved
	// rather than deleted, it can be put back if the rename fails.
	undo, err := moveAside(dbPath, snapshot+".replaced")
	if err != nil {
		return fmt.Errorf("restore %s: %w", dbPath, err)
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		return fmt.Errorf("restore %s: %w", dbPath, errors.Join(err, undo()))
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("restore %s: restored, but a power cut now could undo it: %w", dbPath, err)
	}
	return nil
}

// checkBackup refuses a backup that is damaged, not from Invend, written by a
// newer binary, holding an edited migration, or with a -wal or -shm beside it.
func checkBackup(ctx context.Context, backup string, migrations fs.FS) error {
	if _, err := os.Stat(backup); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	// Only the main file is copied, so whatever the WAL holds would be lost.
	// Checked first: opening the backup would read through the WAL and pass.
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(backup + suffix); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("backup %s has %s beside it, and restore copies only the main file; "+
				"use a backup made by invend backup, or one copied while nothing had it open", backup, backup+suffix)
		}
	}
	if err := integrityCheck(ctx, backup); err != nil {
		return err
	}

	known, err := readMigrations(migrations)
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", dsn(backup, readOnly))
	if err != nil {
		return fmt.Errorf("open backup %s: %w", backup, err)
	}
	defer db.Close()

	ok, err := initialized(ctx, db)
	if err != nil {
		return fmt.Errorf("backup %s: %w", backup, err)
	}
	if !ok {
		return fmt.Errorf("backup %s is not an Invend database: it has no migration record", backup)
	}

	applied, err := appliedMigrations(ctx, db)
	if err != nil {
		return fmt.Errorf("backup %s: %w", backup, err)
	}
	if _, err := pending(known, applied); err != nil {
		return fmt.Errorf("backup %s: %w", backup, err)
	}
	return nil
}

// snapshotForRestore proves nothing else has the database open, then copies
// it to snapshot. The lock is released before the swap: on Windows an open
// file cannot be replaced.
func snapshotForRestore(ctx context.Context, dbPath, snapshot string) error {
	db, err := sql.Open("sqlite", dsn(dbPath, exclusive))
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer conn.Close()

	err = lockAndCopy(ctx, conn, snapshot)
	// A database too damaged to read is when a restore is needed most. Closing
	// the connection would checkpoint the WAL into it and delete the WAL, so
	// its files are copied as they are first. No server can be running on it.
	if isUnreadable(err) {
		err = copyAside(dbPath, snapshot)
	}
	if err != nil {
		return err
	}
	if err := conn.Close(); err != nil {
		return fmt.Errorf("release database: %w", err)
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("release database: %w", err)
	}
	return nil
}

// lockAndCopy takes the database for conn alone and copies it to target.
// VACUUM INTO reads through the WAL, so nothing needs checkpointing first.
func lockAndCopy(ctx context.Context, conn *sql.Conn, target string) error {
	// In exclusive locking mode the lock outlives the transaction, so it is
	// held for the copy that follows.
	if _, err := conn.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		if isBusy(err) {
			return fmt.Errorf("database is in use; stop the server first: %w", err)
		}
		return fmt.Errorf("lock database: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("lock database: %w", err)
	}
	if err := vacuumInto(ctx, conn, target); err != nil {
		return fmt.Errorf("snapshot before restoring: %w", err)
	}
	return nil
}

// stage copies backup to a synced, owner-only temp file in dir and returns
// its path. Being in the same directory makes the later rename atomic.
func stage(backup, dir, base string) (path string, err error) {
	src, err := os.Open(backup)
	if err != nil {
		return "", fmt.Errorf("open backup: %w", err)
	}
	defer src.Close()

	tmp, err := os.CreateTemp(dir, base+".restore-*")
	if err != nil {
		return "", fmt.Errorf("stage backup: %w", err)
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if _, err := io.Copy(tmp, src); err != nil {
		return "", fmt.Errorf("stage backup: %w", err)
	}
	// CreateTemp already uses 0600 on Unix; this states it rather than relies on it.
	if err := tmp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		return "", fmt.Errorf("stage backup: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("stage backup: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("stage backup: %w", err)
	}
	return tmp.Name(), nil
}

// integrityCheck fails unless SQLite finds the file at path sound.
func integrityCheck(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", dsn(path, readOnly))
	if err != nil {
		return fmt.Errorf("check %s: %w", path, err)
	}
	defer db.Close()

	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return fmt.Errorf("check %s: %w", path, err)
	}
	defer rows.Close()
	var problems []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return fmt.Errorf("check %s: %w", path, err)
		}
		problems = append(problems, line)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("check %s: %w", path, err)
	}
	if len(problems) != 1 || problems[0] != "ok" {
		return fmt.Errorf("check %s: integrity check failed: %s", path, strings.Join(problems, "; "))
	}
	return nil
}

func isBusy(err error) bool {
	return sqliteCode(err) == sqlite3.SQLITE_BUSY
}

// isUnreadable reports whether SQLite found the file damaged or not a
// database at all.
func isUnreadable(err error) bool {
	code := sqliteCode(err)
	return code == sqlite3.SQLITE_CORRUPT || code == sqlite3.SQLITE_NOTADB
}

// sqliteCode returns the primary result code in err's chain, or -1.
func sqliteCode(err error) int {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return -1
	}
	return se.Code() & 0xff
}

// copyAside copies the database file at path, and its -wal and -shm if
// present, to target with the same suffixes, byte for byte.
func copyAside(path, target string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		src, err := os.Open(path + suffix)
		if errors.Is(err, fs.ErrNotExist) && suffix != "" {
			continue
		}
		if err != nil {
			return fmt.Errorf("snapshot before restoring: %w", err)
		}
		err = copyFile(src, target+suffix)
		src.Close()
		if err != nil {
			return fmt.Errorf("snapshot before restoring: %w", err)
		}
	}
	return syncDir(filepath.Dir(target))
}

// moveAside renames the -wal and -shm beside dbPath, if present, to aside
// with the same suffixes, and returns a function that moves them back.
func moveAside(dbPath, aside string) (undo func() error, err error) {
	var moved []string
	undo = func() error {
		var errs []error
		for _, suffix := range moved {
			if err := os.Rename(aside+suffix, dbPath+suffix); err != nil {
				errs = append(errs, fmt.Errorf("put back %s: %w", dbPath+suffix, err))
			}
		}
		return errors.Join(errs...)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		err := moveFile(dbPath+suffix, aside+suffix)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, errors.Join(fmt.Errorf("move %s aside: %w", dbPath+suffix, err), undo())
		}
		moved = append(moved, suffix)
	}
	return undo, nil
}

func moveFile(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	// Rename would replace an existing file on Unix.
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s already exists", to)
	}
	return os.Rename(from, to)
}

func copyFile(src io.Reader, target string) (err error) {
	dst, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := dst.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(target)
		}
	}()
	if _, err := io.Copy(dst, src); err != nil {
		return err
	}
	return dst.Sync()
}

// syncDir makes a rename in dir survive a power cut. Windows cannot sync a
// directory and does not need to.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("sync %s: %w", dir, err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("sync %s: %w", dir, err)
	}
	return nil
}
