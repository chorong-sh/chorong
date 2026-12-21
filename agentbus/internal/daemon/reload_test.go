package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
)

func callDaemonSocket(t *testing.T, sock string, req Request) Response {
	t.Helper()
	conn, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", sock, err)
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		t.Fatalf("encode %s: %v", req.Op, err)
	}
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		t.Fatalf("decode %s: %v", req.Op, err)
	}
	return resp
}

func TestReloadConfigRPCSuccessFailureAndNeedsRestart(t *testing.T) {
	t.Parallel()
	dirs := paths.Dirs{
		SocketPath: filepath.Join(shortDir(t), "daemon.sock"),
		StateDir:   filepath.Join(t.TempDir(), "state"),
	}

	var mode atomic.Int32
	var adaptersApplied atomic.Int32
	stop := startWith(t, dirs, Config{
		PollInterval: time.Hour,
		LeaseTiming:  lease.Timing{Takeover: lease.TakeoverLog},
		Reload: func(context.Context) (LiveConfig, ReloadResult, error) {
			switch mode.Load() {
			case 0:
				live := LiveConfig{
					LeaseTiming: lease.Timing{Takeover: lease.TakeoverOn},
					DialogRules: []config.DialogRule{{Name: "custom", Pattern: "Allow?"}},
					ApplyAdapters: func() {
						adaptersApplied.Add(1)
					},
				}
				res := ReloadResult{Applied: []string{"dialog_rules", "lease_takeover"}}
				return live, res, nil
			case 1:
				return LiveConfig{}, ReloadResult{}, errors.New("config.toml: line 1: unknown key bogus")
			default:
				live := LiveConfig{LeaseTiming: lease.Timing{Takeover: lease.TakeoverLog}}
				res := ReloadResult{
					Applied:      []string{"lease_takeover"},
					NeedsRestart: []string{"hub", "transports"},
				}
				return live, res, nil
			}
		},
	})
	defer stop()

	// Before reload: lease-status reports log.
	st := callDaemonSocket(t, dirs.SocketPath, Request{Op: "lease-status", Lease: &lease.Args{All: true}})
	if !st.OK || st.Lease.Takeover != lease.TakeoverLog {
		t.Fatalf("initial lease-status = %+v, want takeover=log", st)
	}

	// 1. Valid reload applies live settings atomically.
	resp := callDaemonSocket(t, dirs.SocketPath, Request{Op: "reload-config"})
	if !resp.OK || resp.Reload == nil {
		t.Fatalf("reload-config (valid) = %+v", resp)
	}
	if !slices.Equal(resp.Reload.Applied, []string{"dialog_rules", "lease_takeover"}) || len(resp.Reload.NeedsRestart) != 0 {
		t.Fatalf("reload result = %+v", resp.Reload)
	}
	if adaptersApplied.Load() != 1 {
		t.Fatalf("ApplyAdapters calls = %d, want 1", adaptersApplied.Load())
	}
	st = callDaemonSocket(t, dirs.SocketPath, Request{Op: "lease-status", Lease: &lease.Args{All: true}})
	if !st.OK || st.Lease.Takeover != lease.TakeoverOn {
		t.Fatalf("lease-status after valid reload = %+v, want takeover=on", st)
	}

	// 2. Invalid reload keeps old config (takeover=on) and reports the error.
	mode.Store(1)
	resp = callDaemonSocket(t, dirs.SocketPath, Request{Op: "reload-config"})
	if resp.OK || !strings.Contains(resp.Error, "unknown key bogus") {
		t.Fatalf("reload-config (invalid) = %+v, want error", resp)
	}
	st = callDaemonSocket(t, dirs.SocketPath, Request{Op: "lease-status", Lease: &lease.Args{All: true}})
	if !st.OK || st.Lease.Takeover != lease.TakeoverOn {
		t.Fatalf("lease-status after invalid reload = %+v, want old takeover=on preserved", st)
	}

	// 3. Mixed reload applies live keys and lists restart-only keys.
	mode.Store(2)
	resp = callDaemonSocket(t, dirs.SocketPath, Request{Op: "reload-config"})
	if !resp.OK || resp.Reload == nil {
		t.Fatalf("reload-config (mixed) = %+v", resp)
	}
	if !slices.Equal(resp.Reload.Applied, []string{"lease_takeover"}) || !slices.Equal(resp.Reload.NeedsRestart, []string{"hub", "transports"}) {
		t.Fatalf("mixed reload result = %+v", resp.Reload)
	}
	st = callDaemonSocket(t, dirs.SocketPath, Request{Op: "lease-status", Lease: &lease.Args{All: true}})
	if !st.OK || st.Lease.Takeover != lease.TakeoverLog {
		t.Fatalf("lease-status after mixed reload = %+v, want takeover=log", st)
	}

	// Event log records all three reload attempts (including the failure reason).
	lines, err := eventlog.Open(dirs.StateDir).Read(eventlog.Filter{Event: eventlog.EventConfigReload})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 3 {
		t.Fatalf("config_reload events = %d (%q), want 3", len(lines), lines)
	}
	if !strings.Contains(lines[0], "applied=dialog_rules,lease_takeover") {
		t.Errorf("event[0] = %q", lines[0])
	}
	if !strings.Contains(lines[1], "reload failed") || !strings.Contains(lines[1], "unknown key bogus") {
		t.Errorf("event[1] = %q", lines[1])
	}
	if !strings.Contains(lines[2], "needs_restart=hub,transports") {
		t.Errorf("event[2] = %q", lines[2])
	}
}

func TestReloadSignalsTriggersSameReloadPath(t *testing.T) {
	t.Parallel()
	dirs := paths.Dirs{
		SocketPath: filepath.Join(shortDir(t), "daemon.sock"),
		StateDir:   filepath.Join(t.TempDir(), "state"),
	}
	sigs := make(chan struct{}, 1)
	applied := make(chan struct{}, 1)
	stop := startWith(t, dirs, Config{
		PollInterval:  time.Hour,
		LeaseTiming:   lease.Timing{Takeover: lease.TakeoverLog},
		ReloadSignals: sigs,
		Reload: func(context.Context) (LiveConfig, ReloadResult, error) {
			live := LiveConfig{
				LeaseTiming: lease.Timing{Takeover: lease.TakeoverOn},
				ApplyAdapters: func() {
					select {
					case applied <- struct{}{}:
					default:
					}
				},
			}
			return live, ReloadResult{Applied: []string{"lease_takeover"}}, nil
		},
	})
	defer stop()

	sigs <- struct{}{}
	select {
	case <-applied:
	case <-time.After(2 * time.Second):
		t.Fatal("ReloadSignals did not trigger reload")
	}

	st := callDaemonSocket(t, dirs.SocketPath, Request{Op: "lease-status", Lease: &lease.Args{All: true}})
	if !st.OK || st.Lease.Takeover != lease.TakeoverOn {
		t.Fatalf("lease-status did not reflect SIGHUP reload: %+v", st)
	}

	followCtx, cancelFollow := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancelFollow()
	var lines []string
	_ = eventlog.Open(dirs.StateDir).Follow(followCtx, eventlog.Filter{Event: eventlog.EventConfigReload}, func(line string) error {
		lines = append(lines, line)
		cancelFollow()
		return nil
	})
	if len(lines) != 1 || !strings.Contains(lines[0], "reloaded via sighup") {
		t.Fatalf("config_reload events = %q, want 1 sighup event", lines)
	}
}
