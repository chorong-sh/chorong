package sqlitedb

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenRelativePath(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)

	sub := filepath.Join("sub dir")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"rel.db", filepath.Join("sub dir", "rel.db")} {
		t.Run(rel, func(t *testing.T) {
			db, err := Open(rel, "_pragma=foreign_keys(1)")
			if err != nil {
				t.Fatalf("Open(%q) error = %v", rel, err)
			}
			defer db.Close()

			var mode string
			if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
				t.Fatalf("PRAGMA journal_mode: %v", err)
			}
			if mode != "wal" {
				t.Errorf("journal_mode = %q, want %q", mode, "wal")
			}
			var fk int
			if err := db.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil {
				t.Fatalf("PRAGMA foreign_keys: %v", err)
			}
			if fk != 1 {
				t.Errorf("foreign_keys = %d, want 1", fk)
			}
			if _, err := os.Stat(filepath.Join(tmp, rel)); err != nil {
				t.Fatalf("expected db file at %s: %v", rel, err)
			}
		})
	}
}

func TestOpenExtraParams(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"), "_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()
	// Hold one connection so the query below runs on a second one.
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	var fk int
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Errorf("foreign_keys = %d, want 1", fk)
	}
}

func TestOpen(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	var mode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want %q", mode, "wal")
	}

	var timeout int
	if err := db.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if timeout != 5000 {
		t.Errorf("busy_timeout = %d, want 5000", timeout)
	}

	if _, err := db.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := db.Exec("INSERT INTO t (name) VALUES (?)", "hello"); err != nil {
		t.Fatalf("INSERT: %v", err)
	}
	var name string
	if err := db.QueryRow("SELECT name FROM t WHERE id = 1").Scan(&name); err != nil {
		t.Fatalf("SELECT: %v", err)
	}
	if name != "hello" {
		t.Errorf("name = %q, want %q", name, "hello")
	}
}

func TestOpenReadOnly(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.db")
	if _, err := OpenReadOnly(context.Background(), missing); err == nil {
		t.Fatal("OpenReadOnly(missing) succeeded, want error")
	}
	if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("OpenReadOnly created missing file: stat err = %v", err)
	}

	dbPath := filepath.Join(dir, "wal.db")
	rw, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := rw.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := rw.Exec("INSERT INTO t (name) VALUES (?)", "alpha"); err != nil {
		t.Fatalf("INSERT: %v", err)
	}
	if err := rw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	ro, err := OpenReadOnly(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer ro.Close()

	var name string
	if err := ro.QueryRow("SELECT name FROM t WHERE id = 1").Scan(&name); err != nil {
		t.Fatalf("SELECT: %v", err)
	}
	if name != "alpha" {
		t.Errorf("name = %q, want alpha", name)
	}
	if _, err := ro.Exec("INSERT INTO t (name) VALUES (?)", "beta"); err == nil {
		t.Fatal("write on read-only db succeeded, want error")
	}
}
