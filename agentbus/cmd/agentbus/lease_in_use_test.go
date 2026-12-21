package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
)

func assertSingleLine(t *testing.T, label, s string) {
	t.Helper()
	trimmed := strings.TrimSuffix(s, "\n")
	if trimmed == "" {
		t.Fatalf("%s is empty, want one line", label)
	}
	if strings.Contains(trimmed, "\n") {
		t.Fatalf("%s has multiple lines: %q", label, s)
	}
}

func TestLeaseInUseCoveredAndUncovered(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	sub := filepath.Join(repo, "sub", "deep")
	siblingPrefix := filepath.Join(root, "repo-wt-1")
	siblingCompact := filepath.Join(root, "repo2")
	unrelated := filepath.Join(root, "other")
	for _, d := range []string{sub, siblingPrefix, siblingCompact, unrelated} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linkToRepo := filepath.Join(root, "repo-link")
	if err := os.Symlink(repo, linkToRepo); err != nil {
		t.Fatal(err)
	}

	env := []string{
		"XDG_RUNTIME_DIR=" + shortRuntime(t),
		"XDG_STATE_HOME=" + t.TempDir(),
		"XDG_CONFIG_HOME=" + t.TempDir(),
		"HOME=" + t.TempDir(),
	}

	for _, state := range []lease.State{
		lease.StateHeld,
		lease.StatePaused,
		lease.StateReleasing,
		lease.StateNeedsAdopt,
	} {
		t.Run("active_"+string(state), func(t *testing.T) {
			t.Parallel()
			hooks := cmdHooks{
				dialDaemon: func(_ context.Context, _ string, req daemon.Request) (daemon.Response, error) {
					if req.Op != "lease-status" || req.Lease == nil || !req.Lease.All || !req.Lease.NoPane {
						t.Errorf("unexpected daemon request: %+v", req)
					}
					return daemon.Response{
						OK: true,
						Lease: &lease.Reply{
							Result: lease.ResultStatus,
							Leases: []lease.Status{
								{Checkout: "local:" + repo, State: state},
							},
						},
					}, nil
				},
			}

			for _, covered := range []string{
				repo,
				sub,
				filepath.Join(repo, "deleted-subdir"),
				linkToRepo,
				filepath.Join(linkToRepo, "sub"),
			} {
				code, stdout, stderr := runCmdCtx(withCmdHooks(context.Background(), hooks), []string{"lease", "in-use", covered}, env)
				if code != 0 || stdout != "in use: lease\n" || stderr != "" {
					t.Fatalf("in-use %q (%s) = (%d, %q, %q), want (0, %q, %q)", covered, state, code, stdout, stderr, "in use: lease\n", "")
				}
			}

			for _, uncovered := range []string{
				siblingPrefix,
				siblingCompact,
				root,
				unrelated,
			} {
				code, stdout, stderr := runCmdCtx(withCmdHooks(context.Background(), hooks), []string{"lease", "in-use", uncovered}, env)
				if code != 1 || stdout != "not in use\n" || stderr != "" {
					t.Fatalf("in-use %q (%s) = (%d, %q, %q), want (1, %q, %q)", uncovered, state, code, stdout, stderr, "not in use\n", "")
				}
			}
		})
	}

	t.Run("free_and_other_machine_are_not_in_use", func(t *testing.T) {
		t.Parallel()
		hooks := cmdHooks{
			dialDaemon: func(_ context.Context, _ string, _ daemon.Request) (daemon.Response, error) {
				return daemon.Response{
					OK: true,
					Lease: &lease.Reply{
						Result: lease.ResultStatus,
						Leases: []lease.Status{
							{Checkout: "local:" + repo, State: lease.StateFree},
							{Checkout: "remote1:" + repo, State: lease.StateHeld},
						},
					},
				}, nil
			},
		}
		code, stdout, stderr := runCmdCtx(withCmdHooks(context.Background(), hooks), []string{"lease", "in-use", repo}, env)
		if code != 1 || stdout != "not in use\n" || stderr != "" {
			t.Fatalf("in-use free/remote = (%d, %q, %q), want (1, %q, %q)", code, stdout, stderr, "not in use\n", "")
		}
	})
}

func TestLeaseInUseRelativePath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"XDG_RUNTIME_DIR=" + shortRuntime(t),
		"XDG_STATE_HOME=" + t.TempDir(),
		"XDG_CONFIG_HOME=" + t.TempDir(),
		"HOME=" + t.TempDir(),
	}
	hooks := cmdHooks{
		dialDaemon: func(_ context.Context, _ string, _ daemon.Request) (daemon.Response, error) {
			return daemon.Response{
				OK: true,
				Lease: &lease.Reply{
					Result: lease.ResultStatus,
					Leases: []lease.Status{
						{Checkout: "local:" + repo, State: lease.StateHeld},
					},
				},
			}, nil
		},
	}
	t.Chdir(root)
	code, stdout, stderr := runCmdCtx(withCmdHooks(context.Background(), hooks), []string{"lease", "in-use", filepath.Join("repo", "sub")}, env)
	if code != 0 || stdout != "in use: lease\n" || stderr != "" {
		t.Fatalf("relative in-use = (%d, %q, %q), want (0, in use: lease, empty)", code, stdout, stderr)
	}
}

func TestLeaseInUseWithLiveDaemon(t *testing.T) {
	t.Parallel()

	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()

	// Before any claim, the checkout is not in use.
	code, stdout, stderr := runCmdCtx(context.Background(), []string{"lease", "in-use", w.repo}, w.base)
	if code != 1 || stdout != "not in use\n" || stderr != "" {
		t.Fatalf("before claim = (%d, %q, %q), want (1, not in use, empty)", code, stdout, stderr)
	}

	// Claim the checkout -> repo and its subdir are in use, sibling prefix is not.
	w.mustLease(t, "p1", "claim", "--for", "40m", "--why", "testing in-use")
	sub := filepath.Join(w.repo, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	sibling := w.repo + "-sibling"
	for _, tc := range []struct {
		name     string
		path     string
		wantCode int
		wantOut  string
	}{
		{name: "exact", path: w.repo, wantCode: 0, wantOut: "in use: lease\n"},
		{name: "subdir", path: sub, wantCode: 0, wantOut: "in use: lease\n"},
		{name: "sibling_prefix", path: sibling, wantCode: 1, wantOut: "not in use\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCmdCtx(context.Background(), []string{"lease", "in-use", tc.path}, w.base)
			if code != tc.wantCode || stdout != tc.wantOut || stderr != "" {
				t.Fatalf("in-use %s = (%d, %q, %q), want (%d, %q, %q)", tc.name, code, stdout, stderr, tc.wantCode, tc.wantOut, "")
			}
		})
	}
}

func TestLeaseInUseErrorsAndDoubtExit2OrHigher(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	t.Run("daemon_unreachable_does_not_start_daemon", func(t *testing.T) {
		t.Parallel()
		env := []string{
			"XDG_RUNTIME_DIR=" + shortRuntime(t),
			"XDG_STATE_HOME=" + t.TempDir(),
			"XDG_CONFIG_HOME=" + t.TempDir(),
			"HOME=" + t.TempDir(),
		}
		hooks := cmdHooks{
			ensureDaemonUp: func(context.Context, paths.Dirs, []string) error {
				t.Fatal("lease in-use must not start agentbusd")
				return nil
			},
		}
		code, stdout, stderr := runCmdCtx(withCmdHooks(context.Background(), hooks), []string{"lease", "in-use", dir}, env)
		if code < 2 || stdout != "" {
			t.Fatalf("unreachable = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertSingleLine(t, "stderr", stderr)
	})

	t.Run("corrupt_config_parse_failure", func(t *testing.T) {
		t.Parallel()
		cfgHome := t.TempDir()
		writeFile(t, filepath.Join(cfgHome, "agentbus", "config.toml"), []byte("not = [valid toml\n"))
		env := []string{
			"XDG_RUNTIME_DIR=" + shortRuntime(t),
			"XDG_STATE_HOME=" + t.TempDir(),
			"XDG_CONFIG_HOME=" + cfgHome,
			"HOME=" + t.TempDir(),
		}
		code, stdout, stderr := runCmdCtx(context.Background(), []string{"lease", "in-use", dir}, env)
		if code < 2 || stdout != "" {
			t.Fatalf("corrupt config = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertSingleLine(t, "stderr", stderr)
	})

	t.Run("malformed_daemon_json_parse_failure", func(t *testing.T) {
		t.Parallel()
		env := []string{
			"XDG_RUNTIME_DIR=" + shortRuntime(t),
			"XDG_STATE_HOME=" + t.TempDir(),
			"XDG_CONFIG_HOME=" + t.TempDir(),
			"HOME=" + t.TempDir(),
		}
		dirs, err := paths.FromEnv(env)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(dirs.SocketPath), 0o700); err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("unix", dirs.SocketPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = conn.Write([]byte("{not valid json\n"))
		}()

		code, stdout, stderr := runCmdCtx(context.Background(), []string{"lease", "in-use", dir}, env)
		if code < 2 || stdout != "" {
			t.Fatalf("bad json = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertSingleLine(t, "stderr", stderr)
	})

	t.Run("unknown_lease_state_is_parse_failure", func(t *testing.T) {
		t.Parallel()
		env := []string{
			"XDG_RUNTIME_DIR=" + shortRuntime(t),
			"XDG_STATE_HOME=" + t.TempDir(),
			"XDG_CONFIG_HOME=" + t.TempDir(),
			"HOME=" + t.TempDir(),
		}
		hooks := cmdHooks{
			dialDaemon: func(_ context.Context, _ string, _ daemon.Request) (daemon.Response, error) {
				return daemon.Response{
					OK: true,
					Lease: &lease.Reply{
						Result: lease.ResultStatus,
						Leases: []lease.Status{
							{Checkout: "local:" + dir, State: lease.State("mystery-state")},
						},
					},
				}, nil
			},
		}
		code, stdout, stderr := runCmdCtx(withCmdHooks(context.Background(), hooks), []string{"lease", "in-use", dir}, env)
		if code < 2 || stdout != "" {
			t.Fatalf("unknown state = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertSingleLine(t, "stderr", stderr)
	})

	t.Run("malformed_checkout_key_is_parse_failure", func(t *testing.T) {
		t.Parallel()
		env := []string{
			"XDG_RUNTIME_DIR=" + shortRuntime(t),
			"XDG_STATE_HOME=" + t.TempDir(),
			"XDG_CONFIG_HOME=" + t.TempDir(),
			"HOME=" + t.TempDir(),
		}
		hooks := cmdHooks{
			dialDaemon: func(_ context.Context, _ string, _ daemon.Request) (daemon.Response, error) {
				return daemon.Response{
					OK: true,
					Lease: &lease.Reply{
						Result: lease.ResultStatus,
						Leases: []lease.Status{
							{Checkout: "not-a-checkout-key", State: lease.StateHeld},
						},
					},
				}, nil
			},
		}
		code, stdout, stderr := runCmdCtx(withCmdHooks(context.Background(), hooks), []string{"lease", "in-use", dir}, env)
		if code < 2 || stdout != "" {
			t.Fatalf("bad key = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertSingleLine(t, "stderr", stderr)
	})

	t.Run("timeout_on_hanging_daemon", func(t *testing.T) {
		t.Parallel()
		env := []string{
			"XDG_RUNTIME_DIR=" + shortRuntime(t),
			"XDG_STATE_HOME=" + t.TempDir(),
			"XDG_CONFIG_HOME=" + t.TempDir(),
			"HOME=" + t.TempDir(),
		}
		dirs, err := paths.FromEnv(env)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(dirs.SocketPath), 0o700); err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("unix", dirs.SocketPath)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		t.Cleanup(func() {
			close(done)
			_ = ln.Close()
		})
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			<-done
		}()

		hooks := cmdHooks{leaseInUseTimeout: 50 * time.Millisecond}
		code, stdout, stderr := runCmdCtx(withCmdHooks(context.Background(), hooks), []string{"lease", "in-use", dir}, env)
		if code < 2 || stdout != "" {
			t.Fatalf("timeout = (%d, %q, %q), want code>=2 and empty stdout", code, stdout, stderr)
		}
		assertSingleLine(t, "stderr", stderr)
	})

	t.Run("missing_and_bad_args", func(t *testing.T) {
		t.Parallel()
		env := []string{
			"XDG_RUNTIME_DIR=" + shortRuntime(t),
			"XDG_STATE_HOME=" + t.TempDir(),
			"XDG_CONFIG_HOME=" + t.TempDir(),
			"HOME=" + t.TempDir(),
		}
		for _, args := range [][]string{
			{"lease", "in-use"},
			{"lease", "in-use", ""},
			{"lease", "in-use", dir, dir},
		} {
			code, stdout, stderr := runCmdCtx(context.Background(), args, env)
			if code < 2 || stdout != "" {
				t.Fatalf("args %v = (%d, %q, %q), want code>=2 and empty stdout", args, code, stdout, stderr)
			}
			assertSingleLine(t, "stderr", stderr)
		}
	})
}
