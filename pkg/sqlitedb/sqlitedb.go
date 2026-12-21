// Package sqlitedb opens SQLite databases with the pure-Go modernc.org/sqlite
// driver, so it works in cgo-free builds such as Bazel's pure=true mode.
package sqlitedb

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// Open opens the SQLite database at path in WAL mode with a 5 second busy
// timeout. The pragmas are part of the DSN, so every pooled connection gets
// them. Each of params is appended to the DSN as another query parameter,
// such as "_pragma=foreign_keys(1)" or "_txlock=immediate".
func Open(path string, params ...string) (*sql.DB, error) {
	dsn := "file:" + (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath() +
		"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	for _, p := range params {
		dsn += "&" + p
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	return db, nil
}

// OpenReadOnly opens an existing SQLite database at path in read-only mode
// without creating the file or modifying journal mode. The busy timeout is
// bounded by ctx's deadline when present (up to 5 seconds).
func OpenReadOnly(ctx context.Context, path string, params ...string) (*sql.DB, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	busyMS := 5000
	if deadline, ok := ctx.Deadline(); ok {
		rem := int(time.Until(deadline).Milliseconds())
		if rem <= 0 {
			return nil, fmt.Errorf("open sqlite %s: %w", path, context.DeadlineExceeded)
		}
		if rem < busyMS {
			busyMS = rem
		}
	}
	dsn := "file:" + (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath() +
		fmt.Sprintf("?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(%d)", busyMS)
	for _, p := range params {
		dsn += "&" + p
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	return db, nil
}
