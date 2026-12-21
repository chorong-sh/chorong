package daemonrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/hibernate"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
	"golang.org/x/sys/unix"
)

func TestLeaseTimingTakeoverMode(t *testing.T) {
	for _, tt := range []struct {
		text, want, warn string
	}{
		{"", "log", ""},
		{"lease_takeover = \"log\"\n", "log", ""},
		{"lease_takeover = \"on\"\n", "on", ""},
		{"lease_takeover = \"maybe\"\n", "log", `agentbusd: config: lease_takeover = "maybe" is not "log" or "on"; using "log"`},
	} {
		cfg, err := config.Parse(tt.text)
		if err != nil {
			t.Fatalf("Parse(%q) = %v; the daemon must still start", tt.text, err)
		}
		var stderr bytes.Buffer
		tm := leaseTiming("agentbusd", cfg, &stderr)
		if string(tm.Takeover) != tt.want {
			t.Errorf("%q: takeover = %q, want %q", tt.text, tm.Takeover, tt.want)
		}
		if !strings.Contains(stderr.String(), "agentbusd: lease_takeover="+tt.want+"\n") {
			t.Errorf("%q: stderr = %q, want the effective mode", tt.text, stderr.String())
		}
		if tt.warn != "" && !strings.Contains(stderr.String(), tt.warn) {
			t.Errorf("%q: stderr = %q, want warning %q", tt.text, stderr.String(), tt.warn)
		}
		if tt.warn == "" && strings.Contains(stderr.String(), "config:") {
			t.Errorf("%q: unexpected warning in %q", tt.text, stderr.String())
		}
	}
}

func TestHibernatePolicyIsOffByDefault(t *testing.T) {
	var stderr bytes.Buffer
	if hibernatePolicy("agentbusd", config.Config{}, &stderr) != nil {
		t.Fatal("no hibernate_policy key made a policy")
	}
	if !strings.Contains(stderr.String(), "agentbusd: hibernate_policy=off\n") {
		t.Fatalf("stderr = %q, want the effective mode", stderr.String())
	}
}

func TestHibernatePolicyFromConfig(t *testing.T) {
	cfg, err := config.Parse(`hibernate_policy = "dry-run"
hibernate_below = "1GiB"
hibernate_target = "2GiB"
hibernate_exempt = ["ops/*"]
`)
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	build := hibernatePolicy("agentbusd", cfg, &stderr)
	if build == nil {
		t.Fatal("dry-run made no policy")
	}
	if !strings.Contains(stderr.String(), "agentbusd: hibernate_policy=dry-run below=1.0 GiB target=2.0 GiB min_idle=30m0s interval=1m0s\n") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	pol := build(nil)
	if pol.Mode != hibernate.PolicyDryRun || pol.Below != 1<<30 || pol.Target != 2<<30 || pol.MinIdle != 30*time.Minute || pol.Memory == nil {
		t.Fatalf("policy = %+v", pol)
	}
	h, ok := pol.Hibernator.(*hibernate.Hibernator)
	if !ok || h.Machine != "" || len(h.Exempt) != 1 || h.Exempt[0] != "ops/*" || h.Procs == nil || h.Panes == nil {
		t.Fatalf("hibernator = %+v, want the local one with hibernate_exempt", pol.Hibernator)
	}
}

func TestBuildAdaptersAndHubCaller(t *testing.T) {
	cfg, err := config.Parse(`disabled_transports = ["herdr"]

[transports]
zeta = ["/bin/zeta"]
alpha = ["/bin/alpha"]
`)
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	ads, _, waker := buildAdapters(cfg, "", nil, "agentbusd", &stderr)
	if waker != nil {
		t.Fatal("waker should be nil when herdr is disabled")
	}
	if len(ads) != 2 || ads[0].Name() != "alpha" || ads[1].Name() != "zeta" {
		t.Fatalf("adapters = %v, want [alpha zeta] in sorted order", ads)
	}
	hubCaller := buildHubCaller(ads)
	if _, err := hubCaller("herdr:m2/s/p"); err == nil {
		t.Fatal("hubCaller accepted disabled herdr handle")
	}
	if got, err := hubCaller("alpha:m2/ag-1"); err != nil || got != "alpha:m2/ag-1" {
		t.Fatalf("hubCaller(alpha) = %q, %v", got, err)
	}
	if got, err := hubCaller("anon:host-9"); err != nil || got != "anon:host-9" {
		t.Fatalf("hubCaller(anon) = %q, %v", got, err)
	}
	if _, err := hubCaller("unknown:m2/x"); err == nil {
		t.Fatal("hubCaller accepted unconfigured scheme")
	}

	enabledCfg, err := config.Parse(`[transports]
paseo = ["/bin/paseo"]
`)
	if err != nil {
		t.Fatal(err)
	}
	ads2, _, waker2 := buildAdapters(enabledCfg, "", nil, "agentbusd", &stderr)
	if waker2 == nil || len(ads2) != 2 || ads2[0].Name() != "herdr" || ads2[1].Name() != "paseo" {
		t.Fatalf("enabled adapters = %v (waker=%v), want [herdr paseo]", ads2, waker2)
	}

	var hibErr bytes.Buffer
	cfgHib, err := config.Parse(`disabled_transports = ["herdr"]
hibernate_policy = "dry-run"
hibernate_below = "1GiB"
`)
	if err != nil {
		t.Fatal(err)
	}
	if hibernatePolicy("agentbusd", cfgHib, &hibErr) != nil {
		t.Fatal("hibernatePolicy should be nil when herdr is disabled")
	}
	if !strings.Contains(hibErr.String(), "herdr transport disabled") {
		t.Fatalf("stderr = %q, want disabled note", hibErr.String())
	}
}

func shortRuntimeDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestRunRefusesInsideSandboxWithoutTouchingLockOrSocket(t *testing.T) {
	markers := []string{
		"AGENTBUS_SANDBOX=1",
		"AGENTBUS_SANDBOX=true",
		"SANDBOX_RUNTIME=1",
		"CODEX_SANDBOX=seatbelt",
		"CODEX_SANDBOX_NETWORK_DISABLED=1",
		"APP_SANDBOX_CONTAINER_ID=com.example.sandbox",
	}
	for _, marker := range markers {
		t.Run(marker, func(t *testing.T) {
			runtimeDir := shortRuntimeDir(t)
			stateHome := t.TempDir()
			cfgHome := t.TempDir()
			home := t.TempDir()
			env := []string{
				"HOME=" + home,
				"XDG_RUNTIME_DIR=" + runtimeDir,
				"XDG_STATE_HOME=" + stateHome,
				"XDG_CONFIG_HOME=" + cfgHome,
				marker,
			}
			dirs, err := paths.Locate(env)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(dirs.SocketPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dirs.SocketPath, []byte("live-socket-sentinel"), 0o600); err != nil {
				t.Fatal(err)
			}

			var stderr bytes.Buffer
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			code := Run(ctx, Options{Prefix: "agentbusd"}, env, &stderr)
			if code != 1 {
				t.Fatalf("Run(%s) = %d, want 1 (stderr=%q)", marker, code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "refusing to start agentbusd inside a sandbox") {
				t.Fatalf("Run(%s) stderr = %q, want sandbox refusal message", marker, stderr.String())
			}
			if _, err := os.Stat(filepath.Join(dirs.StateDir, "daemon.lock")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("daemon.lock stat = %v, want not created", err)
			}
			got, err := os.ReadFile(dirs.SocketPath)
			if err != nil || string(got) != "live-socket-sentinel" {
				t.Fatalf("socket modified: data=%q err=%v", got, err)
			}
		})
	}
}

func TestRunRefusesOnHerdrSocketPermissionErrorAndAllowsDisabledOrMissing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		errno unix.Errno
	}{
		{name: "EPERM", errno: unix.EPERM},
		{name: "EACCES", errno: unix.EACCES},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origProbe := probeHerdrSocket
			origDetect := detectSandbox
			detectSandbox = func([]string) (bool, string) { return false, "" }
			probeHerdrSocket = func([]string) error {
				return fmt.Errorf("connect /tmp/herdr.sock: %w", &net.OpError{
					Op:  "dial",
					Net: "unix",
					Err: os.NewSyscallError("connect", tc.errno),
				})
			}
			t.Cleanup(func() {
				probeHerdrSocket = origProbe
				detectSandbox = origDetect
			})

			runtimeDir := shortRuntimeDir(t)
			stateHome := t.TempDir()
			cfgHome := t.TempDir()
			env := []string{
				"HOME=" + t.TempDir(),
				"XDG_RUNTIME_DIR=" + runtimeDir,
				"XDG_STATE_HOME=" + stateHome,
				"XDG_CONFIG_HOME=" + cfgHome,
			}
			dirs, err := paths.Locate(env)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(dirs.SocketPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dirs.SocketPath, []byte("live-socket-sentinel"), 0o600); err != nil {
				t.Fatal(err)
			}

			var stderr bytes.Buffer
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			code := Run(ctx, Options{Prefix: "agentbusd"}, env, &stderr)
			if code != 1 {
				t.Fatalf("Run() = %d, want 1 (stderr=%q)", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "refusing to start agentbusd inside a sandbox") {
				t.Fatalf("stderr = %q, want sandbox message", stderr.String())
			}
			if _, err := os.Stat(filepath.Join(dirs.StateDir, "daemon.lock")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("daemon.lock stat = %v, want not created", err)
			}
			got, err := os.ReadFile(dirs.SocketPath)
			if err != nil || string(got) != "live-socket-sentinel" {
				t.Fatalf("socket modified: data=%q err=%v", got, err)
			}
		})
	}

	t.Run("herdr disabled skips herdr probe", func(t *testing.T) {
		origProbe := probeHerdrSocket
		origDetect := detectSandbox
		detectSandbox = func([]string) (bool, string) { return false, "" }
		probeHerdrSocket = func([]string) error {
			t.Fatal("probeHerdrSocket should not be called when herdr transport is disabled")
			return nil
		}
		t.Cleanup(func() {
			probeHerdrSocket = origProbe
			detectSandbox = origDetect
		})

		cfgHome := t.TempDir()
		if err := os.MkdirAll(filepath.Join(cfgHome, "agentbus"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgHome, "agentbus", "config.toml"), []byte("disabled_transports = [\"herdr\"]\nhub = \"me@hub\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		env := []string{
			"HOME=" + t.TempDir(),
			"XDG_RUNTIME_DIR=" + t.TempDir(),
			"XDG_STATE_HOME=" + t.TempDir(),
			"XDG_CONFIG_HOME=" + cfgHome,
		}
		var stderr bytes.Buffer
		code := Run(context.Background(), Options{Prefix: "agentbusd"}, env, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "hub mode") {
			t.Fatalf("Run() = %d, stderr=%q, want hub mode refusal without herdr probe", code, stderr.String())
		}
	})

	t.Run("AGENTBUS_SANDBOX=0 escape hatch bypasses env markers", func(t *testing.T) {
		origProbe := probeHerdrSocket
		probeHerdrSocket = func([]string) error { return nil }
		t.Cleanup(func() { probeHerdrSocket = origProbe })

		env := []string{
			"HOME=" + t.TempDir(),
			"XDG_RUNTIME_DIR=" + t.TempDir(),
			"XDG_STATE_HOME=" + t.TempDir(),
			"XDG_CONFIG_HOME=" + t.TempDir(),
			"SANDBOX_RUNTIME=1",
			"AGENTBUS_SANDBOX=0",
			"AGENTBUS_HUB=me@hub",
		}
		var stderr bytes.Buffer
		code := Run(context.Background(), Options{Prefix: "agentbusd"}, env, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "hub mode") {
			t.Fatalf("Run() = %d, stderr=%q, want hub mode refusal (not sandbox)", code, stderr.String())
		}
	})

	t.Run("OS sandbox detection refuses before touching lock or socket", func(t *testing.T) {
		origDetect := detectSandbox
		detectSandbox = func([]string) (bool, string) {
			return true, "macOS Seatbelt sandbox denied write probe"
		}
		t.Cleanup(func() { detectSandbox = origDetect })

		runtimeDir := shortRuntimeDir(t)
		stateHome := t.TempDir()
		env := []string{
			"HOME=" + t.TempDir(),
			"XDG_RUNTIME_DIR=" + runtimeDir,
			"XDG_STATE_HOME=" + stateHome,
			"XDG_CONFIG_HOME=" + t.TempDir(),
		}
		dirs, err := paths.Locate(env)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(dirs.SocketPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dirs.SocketPath, []byte("live-socket-sentinel"), 0o600); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		code := Run(context.Background(), Options{Prefix: "agentbusd"}, env, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "refusing to start agentbusd inside a sandbox") {
			t.Fatalf("Run() = %d, stderr=%q, want OS sandbox refusal", code, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(dirs.StateDir, "daemon.lock")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("daemon.lock stat = %v, want not created", err)
		}
		got, err := os.ReadFile(dirs.SocketPath)
		if err != nil || string(got) != "live-socket-sentinel" {
			t.Fatalf("socket modified: data=%q err=%v", got, err)
		}
	})
}
