package daemonrun

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p) //nolint:wrapcheck // bytes.Buffer.Write never fails
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func callSocket(t *testing.T, sock string, req daemon.Request) daemon.Response {
	t.Helper()
	conn, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", sock, err)
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		t.Fatalf("encode %s: %v", req.Op, err)
	}
	var resp daemon.Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		t.Fatalf("decode %s: %v", req.Op, err)
	}
	return resp
}

func writeConfigFile(t *testing.T, cfgHome, body string) {
	t.Helper()
	dir := filepath.Join(cfgHome, "agentbus")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestEveryConfigFieldClassified guards against adding a new config.Config
// field without classifying it for live reload vs needs-restart.
func TestEveryConfigFieldClassified(t *testing.T) {
	classified := map[string]string{
		// Live-reloadable daemon keys:
		"Machines":             "live",
		"RemoteTimeout":        "live",
		"ListLivenessMaxAge":   "live",
		"SSHAgentSocket":       "live",
		"HerdrPath":            "live",
		"JobsPolicy":           "live",
		"LeaseCheckInterval":   "live",
		"LeaseCheckinRepeat":   "live",
		"LeaseIdleGrace":       "live",
		"LeaseTakeover":        "live",
		"LeaseNotify":          "live",
		"LeaseNotifyRepeat":    "live",
		"HibernateExempt":      "live",
		"WakeTimeout":          "live",
		"WakeModel":            "live",
		"WakeModelByName":      "live",
		"RestartLaunch":        "live",
		"RestartPrompt":        "live",
		"HibernatePolicy":      "live",
		"HibernateBelow":       "live",
		"HibernateTarget":      "live",
		"HibernateMinIdle":     "live",
		"HibernateInterval":    "live",
		"HoldNoticeAfter":      "live",
		"DialogRelayAfter":     "live",
		"GoneAfter":            "live",
		"VerifyDeliveryWithin": "live",
		"AuthErrorPatterns":    "live",
		"ComposerPlaceholders": "live",
		"StaleComposerAfter":   "live",
		"ScrolledPane":         "live",
		"HibernateWarnWithin":  "live",
		"DialogRules":          "live",
		"DialogsParallel":      "live",
		"DialogsReadTimeout":   "live",
		"ExpectReplySenders":   "live",
		"Notify":               "live",
		"Services":             "live",

		// Restart-only daemon keys:
		"Hub":                "restart",
		"Machine":            "restart",
		"Transports":         "restart",
		"DisabledTransports": "restart",

		// Client-only keys (read per CLI invocation, not held by daemon):
		"HubSocket":        "client",
		"SSHIdentityAgent": "client",
		"LeaseCheckouts":   "client",
		"LeaseIgnoreProcs": "client",
		"LeaseWarnProcs":   "client",
		"Service":          "client",

		// Non-key metadata:
		"Warnings": "meta",
	}

	rt := reflect.TypeFor[config.Config]()
	for i := range rt.NumField() {
		name := rt.Field(i).Name
		if _, ok := classified[name]; !ok {
			t.Errorf("config.Config.%s is not classified for reload; update reload.go and TestEveryConfigFieldClassified", name)
		}
	}
	for name := range classified {
		if _, ok := rt.FieldByName(name); !ok {
			t.Errorf("classified field %s no longer exists on config.Config", name)
		}
	}
}

func TestRunReloadConfigValidInvalidAndMixed(t *testing.T) {
	origDetect := detectSandbox
	origProbe := probeHerdrSocket
	detectSandbox = func([]string) (bool, string) { return false, "" }
	probeHerdrSocket = func([]string) error { return nil }
	t.Cleanup(func() {
		detectSandbox = origDetect
		probeHerdrSocket = origProbe
	})

	runtimeDir := shortRuntimeDir(t)
	stateHome := t.TempDir()
	cfgHome := t.TempDir()
	home := t.TempDir()
	env := []string{
		"HOME=" + home,
		"XDG_RUNTIME_DIR=" + runtimeDir,
		"XDG_STATE_HOME=" + stateHome,
		"XDG_CONFIG_HOME=" + cfgHome,
	}
	writeConfigFile(t, cfgHome, "lease_takeover = \"log\"\nwake_model = \"sonnet\"\n")

	dirs, err := paths.FromEnv(env)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := make(chan struct{})
	sigs := make(chan struct{}, 1)
	var stderr lockedBuffer
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, Options{
			Prefix:        "agentbusd",
			ReloadSignals: sigs,
			Ready:         ready,
		}, env, &stderr)
	}()
	select {
	case <-ready:
	case code := <-done:
		t.Fatalf("Run exited early (%d): %s", code, stderr.String())
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatalf("daemon did not become ready: %s", stderr.String())
	}
	t.Cleanup(func() {
		cancel()
		select {
		case code := <-done:
			if code != 0 {
				t.Errorf("Run exited %d: %s", code, stderr.String())
			}
		case <-time.After(3 * time.Second):
			t.Error("daemon did not exit on cancel")
		}
	})

	// Initial state: takeover is log.
	st := callSocket(t, dirs.SocketPath, daemon.Request{Op: "lease-status", Lease: &lease.Args{All: true}})
	if !st.OK || st.Lease.Takeover != lease.TakeoverLog {
		t.Fatalf("initial lease-status = %+v, want log", st)
	}

	// 1. Valid reload: live changes apply immediately.
	writeConfigFile(t, cfgHome, "lease_takeover = \"on\"\nwake_model = \"haiku\"\n")
	resp := callSocket(t, dirs.SocketPath, daemon.Request{Op: "reload-config"})
	if !resp.OK || resp.Reload == nil {
		t.Fatalf("valid reload = %+v", resp)
	}
	if !slices.Equal(resp.Reload.Applied, []string{"lease_takeover", "wake_model"}) || len(resp.Reload.NeedsRestart) != 0 {
		t.Fatalf("valid reload result = %+v", resp.Reload)
	}
	st = callSocket(t, dirs.SocketPath, daemon.Request{Op: "lease-status", Lease: &lease.Args{All: true}})
	if !st.OK || st.Lease.Takeover != lease.TakeoverOn {
		t.Fatalf("lease-status after valid reload = %+v, want on", st)
	}

	// 2. Invalid file: old config is preserved and error is reported in reply, stderr, and event log.
	writeConfigFile(t, cfgHome, "lease_takeover = \"log\"\nunknown_setting = \"bad\"\n")
	resp = callSocket(t, dirs.SocketPath, daemon.Request{Op: "reload-config"})
	if resp.OK || !strings.Contains(resp.Error, "unknown key unknown_setting") {
		t.Fatalf("invalid reload = %+v, want unknown key error", resp)
	}
	st = callSocket(t, dirs.SocketPath, daemon.Request{Op: "lease-status", Lease: &lease.Args{All: true}})
	if !st.OK || st.Lease.Takeover != lease.TakeoverOn {
		t.Fatalf("lease-status after invalid reload = %+v, want old takeover=on preserved", st)
	}
	if !strings.Contains(stderr.String(), "config reload failed") || !strings.Contains(stderr.String(), "unknown key unknown_setting") {
		t.Fatalf("stderr missing reload error: %q", stderr.String())
	}

	// 3. Mixed live + restart-only changes: applies live keys and lists restart-only keys.
	writeConfigFile(t, cfgHome, strings.Join([]string{
		`lease_takeover = "log"`,
		`wake_model = "opus"`,
		`machine = "linux2"`,
		`disabled_transports = ["herdr"]`,
		`[transports]`,
		`paseo = ["/bin/paseo"]`,
	}, "\n")+"\n")
	resp = callSocket(t, dirs.SocketPath, daemon.Request{Op: "reload-config"})
	if !resp.OK || resp.Reload == nil {
		t.Fatalf("mixed reload = %+v", resp)
	}
	if !slices.Equal(resp.Reload.Applied, []string{"lease_takeover", "wake_model"}) {
		t.Fatalf("mixed applied = %v, want [lease_takeover wake_model]", resp.Reload.Applied)
	}
	if !slices.Equal(resp.Reload.NeedsRestart, []string{"disabled_transports", "machine", "transports"}) {
		t.Fatalf("mixed needs_restart = %v, want [disabled_transports machine transports]", resp.Reload.NeedsRestart)
	}
	st = callSocket(t, dirs.SocketPath, daemon.Request{Op: "lease-status", Lease: &lease.Args{All: true}})
	if !st.OK || st.Lease.Takeover != lease.TakeoverLog {
		t.Fatalf("lease-status after mixed reload = %+v, want log", st)
	}

	// 4. Subsequent reload with only a live change still lists pending restart-only keys until restarted.
	writeConfigFile(t, cfgHome, strings.Join([]string{
		`lease_takeover = "on"`,
		`wake_model = "opus"`,
		`machine = "linux2"`,
		`disabled_transports = ["herdr"]`,
		`[transports]`,
		`paseo = ["/bin/paseo"]`,
	}, "\n")+"\n")
	sigs <- struct{}{}
	followCtx, cancelFollow := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancelFollow()
	var seenSighup string
	_ = eventlog.Open(dirs.StateDir).Follow(followCtx, eventlog.Filter{Event: eventlog.EventConfigReload}, func(line string) error {
		if strings.Contains(line, "reloaded via sighup") {
			seenSighup = line
			cancelFollow()
		}
		return nil
	})
	if seenSighup == "" {
		t.Fatalf("did not observe sighup reload event in log (stderr=%q)", stderr.String())
	}
	if !strings.Contains(seenSighup, "applied=lease_takeover") || !strings.Contains(seenSighup, "needs_restart=disabled_transports,machine,transports") {
		t.Fatalf("sighup log line = %q", seenSighup)
	}
	st = callSocket(t, dirs.SocketPath, daemon.Request{Op: "lease-status", Lease: &lease.Args{All: true}})
	if !st.OK || st.Lease.Takeover != lease.TakeoverOn {
		t.Fatalf("lease-status after sighup reload = %+v, want on", st)
	}
}
