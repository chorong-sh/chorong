package cli

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/store"
	"github.com/chorong-sh/chorong/pkg/sqlitedb"
)

func assertOneLine(t *testing.T, label, s string) {
	t.Helper()
	trimmed := strings.TrimSuffix(s, "\n")
	if trimmed == "" {
		t.Fatalf("%s is empty, want one line", label)
	}
	if strings.Contains(trimmed, "\n") {
		t.Fatalf("%s has multiple lines: %q", label, s)
	}
}

func writeInUseConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "factory.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInUseCoveredAndUncovered(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(root, "repo")
	srcSub := filepath.Join(srcDir, "pkg", "sub")
	siblingPrefix := filepath.Join(root, "repo-wt-1")
	siblingCompact := filepath.Join(root, "repo2")
	laneLocalDir := filepath.Join(root, "lane-local")
	laneLocalSub := filepath.Join(laneLocalDir, "dir")
	laneRemoteDir := filepath.Join(root, "lane-remote")
	wtDir := filepath.Join(root, "wt-slot-1")
	wtSub := filepath.Join(wtDir, "nested")
	unrelated := filepath.Join(root, "other")

	for _, d := range []string{srcSub, siblingPrefix, siblingCompact, laneLocalSub, laneRemoteDir, wtSub, unrelated} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	srcLink := filepath.Join(root, "repo-link")
	if err := os.Symlink(srcDir, srcLink); err != nil {
		t.Fatal(err)
	}

	cfgPath := writeInUseConfig(t, fmt.Sprintf(`
[[source]]
name = "chorong"
kind = "github"
repo = "acme/chorong"
cwd = %q
base = "main"
start_prompt = "work {id}"

[[lane]]
name = "local-lane"
checkout = %q
max_workers = 1

[[lane]]
name = "remote-lane"
machine = "mac1"
checkout = %q
max_workers = 1
labels = ["mac"]

[lanes]
default = ["local-lane"]
`, srcDir, laneLocalDir, laneRemoteDir))

	ts := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	for _, state := range []store.ClaimState{store.Claimed, store.Started, store.HandedOff} {
		t.Run("source_checkout_"+string(state), func(t *testing.T) {
			t.Parallel()
			dbPath := filepath.Join(t.TempDir(), "factory.db")
			seedDB(t, dbPath, func(st *store.Store) {
				if err := st.InsertClaim(context.Background(), store.Claim{
					Source:    "github:chorong",
					ID:        "acme/chorong#1",
					ClaimedAt: ts,
					State:     state,
					UpdatedAt: ts,
				}); err != nil {
					t.Fatal(err)
				}
			})

			for _, covered := range []string{
				srcDir,
				srcSub,
				filepath.Join(srcDir, "missing-subdir"),
				srcLink,
				filepath.Join(srcLink, "pkg"),
			} {
				stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, "in-use", covered)
				if code != 0 || stdout != "in use: claim\n" || stderr != "" {
					t.Fatalf("in-use %q = (%d, %q, %q), want (0, %q, %q)", covered, code, stdout, stderr, "in use: claim\n", "")
				}
			}

			for _, uncovered := range []string{
				siblingPrefix,
				siblingCompact,
				root,
				unrelated,
				laneLocalDir,
			} {
				stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, "in-use", uncovered)
				if code != 1 || stdout != "not in use\n" || stderr != "" {
					t.Fatalf("in-use %q = (%d, %q, %q), want (1, %q, %q)", uncovered, code, stdout, stderr, "not in use\n", "")
				}
			}
		})
	}

	t.Run("local_lane_checkout", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "factory.db")
		seedDB(t, dbPath, func(st *store.Store) {
			if err := st.InsertClaim(context.Background(), store.Claim{
				Source:    "github:chorong",
				ID:        "acme/chorong#2",
				ClaimedAt: ts,
				Lane:      "local-lane",
				State:     store.Started,
				UpdatedAt: ts,
			}); err != nil {
				t.Fatal(err)
			}
		})

		for _, covered := range []string{laneLocalDir, laneLocalSub} {
			stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, "in-use", covered)
			if code != 0 || stdout != "in use: claim\n" || stderr != "" {
				t.Fatalf("lane covered %q = (%d, %q, %q)", covered, code, stdout, stderr)
			}
		}
		for _, uncovered := range []string{srcDir, laneLocalDir + "-sibling", unrelated} {
			stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, "in-use", uncovered)
			if code != 1 || stdout != "not in use\n" || stderr != "" {
				t.Fatalf("lane uncovered %q = (%d, %q, %q)", uncovered, code, stdout, stderr)
			}
		}
	})

	t.Run("worktree_claim", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "factory.db")
		seedDB(t, dbPath, func(st *store.Store) {
			if err := st.InsertClaim(context.Background(), store.Claim{
				Source:    "github:chorong",
				ID:        "acme/chorong#3",
				ClaimedAt: ts,
				Worktree:  wtDir,
				State:     store.Started,
				UpdatedAt: ts,
			}); err != nil {
				t.Fatal(err)
			}
		})

		for _, covered := range []string{wtDir, wtSub} {
			stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, "in-use", covered)
			if code != 0 || stdout != "in use: claim\n" || stderr != "" {
				t.Fatalf("worktree covered %q = (%d, %q, %q)", covered, code, stdout, stderr)
			}
		}
		for _, uncovered := range []string{srcDir, wtDir + "-other", unrelated} {
			stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, "in-use", uncovered)
			if code != 1 || stdout != "not in use\n" || stderr != "" {
				t.Fatalf("worktree uncovered %q = (%d, %q, %q)", uncovered, code, stdout, stderr)
			}
		}
	})

	t.Run("inactive_and_remote_lane_claims_not_in_use", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "factory.db")
		seedDB(t, dbPath, func(st *store.Store) {
			for i, state := range []store.ClaimState{store.Done, store.Released, store.Failed} {
				at := ts.Add(time.Duration(i) * time.Minute)
				if err := st.InsertClaim(context.Background(), store.Claim{
					Source:    "github:chorong",
					ID:        fmt.Sprintf("acme/chorong#%d", 10+i),
					ClaimedAt: at,
					State:     state,
					UpdatedAt: at,
				}); err != nil {
					t.Fatal(err)
				}
			}
			// Active claim on remote lane does not cover local checkout.
			if err := st.InsertClaim(context.Background(), store.Claim{
				Source:    "github:chorong",
				ID:        "acme/chorong#20",
				ClaimedAt: ts.Add(time.Hour),
				Lane:      "remote-lane",
				State:     store.Started,
				UpdatedAt: ts.Add(time.Hour),
			}); err != nil {
				t.Fatal(err)
			}
		})

		for _, target := range []string{srcDir, laneRemoteDir} {
			stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, "in-use", target)
			if code != 1 || stdout != "not in use\n" || stderr != "" {
				t.Fatalf("inactive/remote %q = (%d, %q, %q), want (1, not in use, empty)", target, code, stdout, stderr)
			}
		}
	})
}

func TestInUseRelativePath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(srcDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := writeInUseConfig(t, fmt.Sprintf(`
[[source]]
name = "chorong"
kind = "github"
repo = "acme/chorong"
cwd = %q
base = "main"
start_prompt = "work {id}"
`, srcDir))
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	ts := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	seedDB(t, dbPath, func(st *store.Store) {
		if err := st.InsertClaim(context.Background(), store.Claim{
			Source:    "github:chorong",
			ID:        "acme/chorong#1",
			ClaimedAt: ts,
			State:     store.Started,
			UpdatedAt: ts,
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Chdir(root)
	stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, "in-use", filepath.Join("repo", "sub"))
	if code != 0 || stdout != "in use: claim\n" || stderr != "" {
		t.Fatalf("relative in-use = (%d, %q, %q), want (0, in use: claim, empty)", code, stdout, stderr)
	}
}

func TestInUseErrorsAndDoubtExit2OrHigher(t *testing.T) {
	root := t.TempDir()
	cfgPath := writeInUseConfig(t, fmt.Sprintf(`
[[source]]
name = "chorong"
kind = "github"
repo = "acme/chorong"
cwd = %q
base = "main"
start_prompt = "work {id}"
`, root))

	t.Run("store_missing_does_not_create_db", func(t *testing.T) {
		missingDB := filepath.Join(t.TempDir(), "nested", "factory.db")
		stdout, stderr, code := runWriteCmd(t, cfgPath, missingDB, "in-use", root)
		if code < 2 || stdout != "" {
			t.Fatalf("missing db = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertOneLine(t, "stderr", stderr)
		if _, err := os.Stat(missingDB); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("in-use created missing db file: stat err = %v", err)
		}
		if _, err := os.Stat(filepath.Dir(missingDB)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("in-use created missing db parent dir: stat err = %v", err)
		}
	})

	t.Run("store_is_directory", func(t *testing.T) {
		dirDB := t.TempDir()
		stdout, stderr, code := runWriteCmd(t, cfgPath, dirDB, "in-use", root)
		if code < 2 || stdout != "" {
			t.Fatalf("dir db = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertOneLine(t, "stderr", stderr)
	})

	t.Run("corrupt_config_parse_failure", func(t *testing.T) {
		badCfg := writeInUseConfig(t, "not = [valid toml\n")
		dbPath := filepath.Join(t.TempDir(), "factory.db")
		seedDB(t, dbPath, func(*store.Store) {})
		stdout, stderr, code := runWriteCmd(t, badCfg, dbPath, "in-use", root)
		if code < 2 || stdout != "" {
			t.Fatalf("bad config = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertOneLine(t, "stderr", stderr)
	})

	t.Run("corrupt_db_file_parse_failure", func(t *testing.T) {
		badDB := filepath.Join(t.TempDir(), "factory.db")
		if err := os.WriteFile(badDB, []byte("this is not a sqlite database"), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := runWriteCmd(t, cfgPath, badDB, "in-use", root)
		if code < 2 || stdout != "" {
			t.Fatalf("corrupt db = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertOneLine(t, "stderr", stderr)
	})

	t.Run("corrupt_claim_row_parse_failure", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "factory.db")
		seedDB(t, dbPath, func(*store.Store) {})
		rawDB, err := sqlitedb.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer rawDB.Close()
		if _, err := rawDB.Exec(`INSERT INTO claims(source, id, claimed_at, machine, tab_id, workspace_id, state, detail, updated_at, prs_json) VALUES ('github:chorong', 'acme/chorong#9', 'not-a-timestamp', '', '', '', 'started', '', 'not-a-timestamp', '')`); err != nil {
			t.Fatal(err)
		}
		if err := rawDB.Close(); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, "in-use", root)
		if code < 2 || stdout != "" {
			t.Fatalf("corrupt row = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertOneLine(t, "stderr", stderr)
	})

	t.Run("unknown_source_on_active_claim_is_doubt", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "factory.db")
		ts := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		seedDB(t, dbPath, func(st *store.Store) {
			if err := st.InsertClaim(context.Background(), store.Claim{
				Source:    "github:removed-source",
				ID:        "acme/removed#1",
				ClaimedAt: ts,
				State:     store.Started,
				UpdatedAt: ts,
			}); err != nil {
				t.Fatal(err)
			}
		})
		stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, "in-use", root)
		if code < 2 || stdout != "" {
			t.Fatalf("unknown source = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertOneLine(t, "stderr", stderr)
	})

	t.Run("timeout_when_context_expired", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "factory.db")
		seedDB(t, dbPath, func(*store.Store) {})
		ctx, cancel := context.WithDeadline(context.Background(), time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
		defer cancel()
		var stdout, stderr bytes.Buffer
		code := Execute(ctx, []string{"in-use", "--config", cfgPath, "--db", dbPath, root}, &stdout, &stderr)
		if code < 2 || stdout.Len() != 0 {
			t.Fatalf("expired ctx = (%d, %q, %q), want code>=2 and empty stdout", code, stdout.String(), stderr.String())
		}
		assertOneLine(t, "stderr", stderr.String())
	})

	t.Run("timeout_on_locked_store", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "factory.db")
		seedDB(t, dbPath, func(*store.Store) {})
		// Switch to rollback journal mode so BEGIN EXCLUSIVE blocks readers too.
		locker, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?_pragma=journal_mode(DELETE)&_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		defer locker.Close()
		conn, err := locker.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.ExecContext(context.Background(), "BEGIN EXCLUSIVE"); err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") }()

		prev := inUseTimeout
		inUseTimeout = 50 * time.Millisecond
		t.Cleanup(func() { inUseTimeout = prev })

		stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, "in-use", root)
		if code < 2 || stdout != "" {
			t.Fatalf("locked store = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertOneLine(t, "stderr", stderr)
	})

	t.Run("missing_and_bad_args", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "factory.db")
		seedDB(t, dbPath, func(*store.Store) {})
		for _, args := range [][]string{
			{"in-use"},
			{"in-use", ""},
			{"in-use", root, root},
		} {
			stdout, stderr, code := runWriteCmd(t, cfgPath, dbPath, args...)
			if code < 2 || stdout != "" {
				t.Fatalf("args %v = (%d, %q, %q), want code>=2 and empty stdout", args, code, stdout, stderr)
			}
			assertOneLine(t, "stderr", stderr)
		}
	})
}
