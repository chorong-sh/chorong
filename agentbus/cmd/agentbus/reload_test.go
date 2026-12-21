package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/client"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
	"golang.org/x/sys/unix"
)

func writeTestConfig(t *testing.T, env []string, body string) {
	t.Helper()
	cfgHome := envGet(env, "XDG_CONFIG_HOME")
	dir := filepath.Join(cfgHome, "agentbus")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitForDaemonReady(t *testing.T, dirs paths.Dirs, stderr *syncBuffer) {
	t.Helper()
	waitCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	// Wait for the daemon's start event in the event log (written after socket bind).
	var started bool
	_ = eventlog.Open(dirs.StateDir).Follow(waitCtx, eventlog.Filter{Event: eventlog.EventStart}, func(string) error {
		started = true
		cancel()
		return nil
	})
	if !started {
		msg := ""
		if stderr != nil {
			msg = stderr.String()
		}
		t.Fatalf("daemon did not become ready (stderr=%q)", msg)
	}
}

func waitForReloadEvents(t *testing.T, stateDir string, wantCount int) []string {
	t.Helper()
	waitCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var lines []string
	_ = eventlog.Open(stateDir).Follow(waitCtx, eventlog.Filter{Event: eventlog.EventConfigReload}, func(line string) error {
		lines = append(lines, line)
		if len(lines) >= wantCount {
			cancel()
		}
		return nil
	})
	if len(lines) < wantCount {
		t.Fatalf("saw %d config_reload events (%q), want at least %d", len(lines), lines, wantCount)
	}
	return lines
}

func leaseTakeoverMode(t *testing.T, sock string) lease.TakeoverMode {
	t.Helper()
	resp, err := client.Call(t.Context(), sock, daemon.Request{Op: "lease-status", Lease: &lease.Args{All: true}})
	if err != nil || !resp.OK || resp.Lease == nil {
		t.Fatalf("lease-status: resp=%+v err=%v", resp, err)
	}
	return resp.Lease.Takeover
}

func TestReloadConfigCLIValidInvalidAndMixed(t *testing.T) {
	t.Parallel()
	env, dirs := daemonCmdEnv(t)
	writeTestConfig(t, env, "lease_takeover = \"log\"\nwake_model = \"sonnet\"\n")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan int, 1)
	var runOut, runErr syncBuffer
	go func() {
		done <- run(ctx, []string{"daemon"}, env, strings.NewReader(""), &runOut, &runErr)
	}()
	waitForDaemonReady(t, dirs, &runErr)
	t.Cleanup(func() {
		cancel()
		select {
		case code := <-done:
			if code != 0 {
				t.Errorf("daemon exited %d (stderr=%q)", code, runErr.String())
			}
		case <-time.After(3 * time.Second):
			t.Error("daemon did not stop on context cancel")
		}
	})

	if got := leaseTakeoverMode(t, dirs.SocketPath); got != lease.TakeoverLog {
		t.Fatalf("initial takeover = %q, want log", got)
	}

	// 1. Valid reload applies live keys and reports them.
	writeTestConfig(t, env, "lease_takeover = \"on\"\nwake_model = \"haiku\"\n")
	code, stdout, stderr := runCmd([]string{"reload-config"}, env)
	if code != 0 || stderr != "" {
		t.Fatalf("reload-config (valid): code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "config reloaded") || !strings.Contains(stdout, "applied: lease_takeover, wake_model") {
		t.Fatalf("reload-config (valid) stdout = %q", stdout)
	}
	if strings.Contains(stdout, "needs restart") {
		t.Fatalf("reload-config (valid) unexpectedly mentioned needs restart: %q", stdout)
	}
	if got := leaseTakeoverMode(t, dirs.SocketPath); got != lease.TakeoverOn {
		t.Fatalf("takeover after valid reload = %q, want on", got)
	}

	// 2. Reload with no changes reports no changes.
	code, stdout, stderr = runCmd([]string{"reload-config"}, env)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "no changes") {
		t.Fatalf("reload-config (no changes): code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// 3. Invalid config keeps old config and reports the error in output and daemon log.
	writeTestConfig(t, env, "lease_takeover = \"log\"\nbogus_key = \"nope\"\n")
	code, stdout, stderr = runCmd([]string{"reload-config"}, env)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "unknown key bogus_key") {
		t.Fatalf("reload-config (invalid): code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if got := leaseTakeoverMode(t, dirs.SocketPath); got != lease.TakeoverOn {
		t.Fatalf("takeover after invalid reload = %q, want old value on", got)
	}
	if !strings.Contains(runErr.String(), "unknown key bogus_key") {
		t.Fatalf("daemon stderr missing invalid config error: %q", runErr.String())
	}

	// 4. Mixed live and restart-only changes (including hub) apply live keys and list restart-only keys.
	writeTestConfig(t, env, strings.Join([]string{
		`lease_takeover = "log"`,
		`wake_model = "opus"`,
		`hub = "me@hub"`,
		`machine = "linux2"`,
		`[transports]`,
		`paseo = ["/bin/paseo"]`,
	}, "\n")+"\n")
	code, stdout, stderr = runCmd([]string{"reload-config"}, env)
	if code != 0 || stderr != "" {
		t.Fatalf("reload-config (mixed): code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "applied: lease_takeover, wake_model") || !strings.Contains(stdout, "needs restart: hub, machine, transports") {
		t.Fatalf("reload-config (mixed) stdout = %q", stdout)
	}
	if got := leaseTakeoverMode(t, dirs.SocketPath); got != lease.TakeoverLog {
		t.Fatalf("takeover after mixed reload = %q, want log", got)
	}

	// 5. JSON output includes applied and needs_restart arrays.
	code, stdout, stderr = runCmd([]string{"reload-config", "--json"}, env)
	if code != 0 || stderr != "" {
		t.Fatalf("reload-config --json: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var gotJSON daemon.ReloadResult
	if err := json.Unmarshal([]byte(stdout), &gotJSON); err != nil {
		t.Fatalf("decode reload-config --json: %v (%q)", err, stdout)
	}
	if len(gotJSON.Applied) != 0 || !slices.Equal(gotJSON.NeedsRestart, []string{"hub", "machine", "transports"}) {
		t.Fatalf("reload-config --json = %+v", gotJSON)
	}

	// Event log records every reload attempt including the invalid failure.
	lines, err := eventlog.Open(dirs.StateDir).Read(eventlog.Filter{Event: eventlog.EventConfigReload})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 5 {
		t.Fatalf("config_reload events = %d (%q), want 5", len(lines), lines)
	}
	if !strings.Contains(lines[2], "reload failed") || !strings.Contains(lines[2], "unknown key bogus_key") {
		t.Errorf("invalid reload log line = %q", lines[2])
	}
}

func TestDaemonReloadsOnRealSIGHUP(t *testing.T) {
	t.Parallel()
	env, dirs := daemonCmdEnv(t)
	writeTestConfig(t, env, "lease_takeover = \"log\"\n")

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "daemon") //nolint:gosec // G204: fixed test binary, no shell
	cmd.Env = append(slicesClone(env), "AGENTBUS_TEST_HOOK=1")
	var daemonStderr bytes.Buffer
	cmd.Stderr = &daemonStderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})

	waitForDaemonReady(t, dirs, nil)

	// 1. Valid SIGHUP reload applies live config.
	writeTestConfig(t, env, "lease_takeover = \"on\"\n")
	if err := unix.Kill(cmd.Process.Pid, unix.SIGHUP); err != nil {
		t.Fatalf("kill SIGHUP: %v", err)
	}
	lines := waitForReloadEvents(t, dirs.StateDir, 1)
	if !strings.Contains(lines[0], "reloaded via sighup") || !strings.Contains(lines[0], "applied=lease_takeover") {
		t.Fatalf("sighup valid event = %q", lines[0])
	}
	if got := leaseTakeoverMode(t, dirs.SocketPath); got != lease.TakeoverOn {
		t.Fatalf("takeover after SIGHUP valid reload = %q, want on", got)
	}

	// 2. Invalid SIGHUP reload keeps old config and logs the error.
	writeTestConfig(t, env, "lease_takeover = \"log\"\nbad_field = \"x\"\n")
	if err := unix.Kill(cmd.Process.Pid, unix.SIGHUP); err != nil {
		t.Fatalf("kill SIGHUP (invalid): %v", err)
	}
	lines = waitForReloadEvents(t, dirs.StateDir, 2)
	if !strings.Contains(lines[1], "reload failed via sighup") || !strings.Contains(lines[1], "unknown key bad_field") {
		t.Fatalf("sighup invalid event = %q", lines[1])
	}
	if got := leaseTakeoverMode(t, dirs.SocketPath); got != lease.TakeoverOn {
		t.Fatalf("takeover after SIGHUP invalid reload = %q, want old on", got)
	}

	// 3. Mixed SIGHUP reload applies live keys and records needs_restart.
	writeTestConfig(t, env, "lease_takeover = \"log\"\ndisabled_transports = [\"herdr\"]\n")
	if err := unix.Kill(cmd.Process.Pid, unix.SIGHUP); err != nil {
		t.Fatalf("kill SIGHUP (mixed): %v", err)
	}
	lines = waitForReloadEvents(t, dirs.StateDir, 3)
	if !strings.Contains(lines[2], "applied=lease_takeover") || !strings.Contains(lines[2], "needs_restart=disabled_transports") {
		t.Fatalf("sighup mixed event = %q", lines[2])
	}
	if got := leaseTakeoverMode(t, dirs.SocketPath); got != lease.TakeoverLog {
		t.Fatalf("takeover after SIGHUP mixed reload = %q, want log", got)
	}

	code, stdout, stderr := runCmd([]string{"daemon", "stop"}, env)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "stopped agentbusd") {
		t.Fatalf("daemon stop: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestReloadConfigFailsWithoutStartingDaemon(t *testing.T) {
	t.Parallel()
	env, _ := daemonCmdEnv(t)
	code, stdout, stderr := runCmd([]string{"reload-config"}, env)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "agentbus reload-config:") {
		t.Fatalf("reload-config when stopped: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestReloadConfigBadUsageExitsTwo(t *testing.T) {
	t.Parallel()
	env, _ := daemonCmdEnv(t)
	for _, argv := range [][]string{
		{"reload-config", "extra"},
		{"reload-config", "--bogus"},
	} {
		code, _, _ := runCmd(argv, env)
		if code != 2 {
			t.Errorf("%v: code=%d, want 2", argv, code)
		}
	}
}
