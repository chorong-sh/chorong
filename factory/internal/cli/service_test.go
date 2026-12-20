package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/source/fake"
	"github.com/chorong-sh/chorong/factory/internal/store"
	"github.com/chorong-sh/chorong/pkg/notify"
	pkgservice "github.com/chorong-sh/chorong/pkg/service"
)

type fakeServiceEnv struct {
	goos string
	uid  int
	vars map[string]string
}

func (e fakeServiceEnv) Getenv(k string) string { return e.vars[k] }
func (e fakeServiceEnv) Getuid() int            { return e.uid }
func (e fakeServiceEnv) GOOS() string           { return e.goos }

type fakeServiceFS struct {
	files map[string][]byte
}

func (f *fakeServiceFS) ReadFile(path string) ([]byte, error) {
	data, ok := f.files[path]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return append([]byte(nil), data...), nil
}

func (f *fakeServiceFS) WriteFileAtomic(path string, data []byte, _ fs.FileMode) error {
	f.files[path] = append([]byte(nil), data...)
	return nil
}

func (f *fakeServiceFS) Remove(path string) error {
	if _, ok := f.files[path]; !ok {
		return fs.ErrNotExist
	}
	delete(f.files, path)
	return nil
}

func (f *fakeServiceFS) Stat(path string) (fs.FileInfo, error) {
	if _, ok := f.files[path]; !ok {
		return nil, fs.ErrNotExist
	}
	return fakeFileInfo{name: filepath.Base(path)}, nil
}

type fakeFileInfo struct {
	name string
}

func (i fakeFileInfo) Name() string       { return i.name }
func (i fakeFileInfo) Size() int64        { return 0 }
func (i fakeFileInfo) Mode() fs.FileMode  { return 0o644 }
func (i fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (i fakeFileInfo) IsDir() bool        { return false }
func (i fakeFileInfo) Sys() any           { return nil }

type serviceCmdCall struct {
	name  string
	args  []string
	stdin string
}

type fakeServiceRunner struct {
	bins  map[string]string
	calls []serviceCmdCall
	onRun func(name string, args []string, stdin []byte) ([]byte, []byte, error)
}

func (r *fakeServiceRunner) LookPath(file string) (string, error) {
	if p, ok := r.bins[file]; ok {
		return p, nil
	}
	return "", errors.New("not found: " + file)
}

func (r *fakeServiceRunner) Run(_ context.Context, name string, args []string, stdin []byte) ([]byte, []byte, error) {
	r.calls = append(r.calls, serviceCmdCall{
		name:  name,
		args:  append([]string(nil), args...),
		stdin: string(stdin),
	})
	if r.onRun != nil {
		return r.onRun(name, args, stdin)
	}
	return nil, nil, nil
}

type fakeNotifyRunner struct {
	bins map[string]string
}

func (r *fakeNotifyRunner) LookPath(file string) (string, error) {
	if p, ok := r.bins[file]; ok {
		return p, nil
	}
	return "", errors.New("not found: " + file)
}

func (r *fakeNotifyRunner) Run(context.Context, []string, []byte) ([]byte, []byte, error) {
	return nil, nil, nil
}

func withServiceTestEnv(t *testing.T, goos string) (*fakeServiceFS, *fakeServiceRunner) {
	t.Helper()
	fsys := &fakeServiceFS{files: map[string][]byte{}}
	runner := &fakeServiceRunner{
		bins: map[string]string{
			"launchctl": "/bin/launchctl",
			"systemctl": "/usr/bin/systemctl",
			"crontab":   "/usr/bin/crontab",
		},
	}
	sys := &pkgservice.System{
		Env: fakeServiceEnv{
			goos: goos,
			uid:  501,
			vars: map[string]string{
				"HOME":           "/home/tester",
				"XDG_STATE_HOME": "/home/tester/.local/state",
			},
		},
		FS:     fsys,
		Runner: runner,
	}
	prevSys := testServiceSystem
	prevExe := testServiceExecutable
	prevLook := testServiceLookPath
	prevEnv := testServiceEnviron
	testServiceSystem = sys
	testServiceExecutable = func() (string, error) { return "/opt/chorong/bin/factory", nil }
	testServiceLookPath = func(file string) (string, error) {
		switch file {
		case "git":
			return "/usr/bin/git", nil
		case "gh":
			return "/opt/homebrew/bin/gh", nil
		case "herdr":
			return "/Users/tester/.local/bin/herdr", nil
		case "agentbus":
			return "/Users/tester/.local/bin/agentbus", nil
		default:
			return "", errors.New("not found")
		}
	}
	testServiceEnviron = func() []string {
		return []string{
			"HOME=/home/tester",
			"PATH=/usr/bin:/bin",
		}
	}
	t.Cleanup(func() {
		testServiceSystem = prevSys
		testServiceExecutable = prevExe
		testServiceLookPath = prevLook
		testServiceEnviron = prevEnv
	})
	return fsys, runner
}

func TestServiceInstallDryRunBackendsAndPATH(t *testing.T) {
	cfgPath := writeDoctorConfig(t, nextSource{name: "acme"})

	t.Run("launchd schedule", func(t *testing.T) {
		fsys, runner := withServiceTestEnv(t, "darwin")
		stdout, stderr, code := runCmd(t, "service", "install", "--backend", "launchd", "--dry-run", "--config", cfgPath)
		if code != ExitOK || stderr != "" {
			t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		if len(fsys.files) != 0 || len(runner.calls) != 0 {
			t.Fatalf("dry-run touched fs (%d) or runner (%d)", len(fsys.files), len(runner.calls))
		}
		for _, want := range []string{
			"# /home/tester/Library/LaunchAgents/sh.chorong.factory.plist",
			"<string>/opt/chorong/bin/factory</string>",
			"<string>tick</string>",
			"<string>--apply</string>",
			"<integer>600</integer>",
			"/opt/chorong/bin",
			"/opt/homebrew/bin",
			"/Users/tester/.local/bin",
		} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("missing %q in:\n%s", want, stdout)
			}
		}
	})

	t.Run("systemd daemon with source", func(t *testing.T) {
		fsys, _ := withServiceTestEnv(t, "linux")
		stdout, stderr, code := runCmd(t, "service", "install", "--backend", "systemd", "--mode", "daemon", "--interval", "5m", "--source", "jira:acme", "--dry-run", "--config", cfgPath)
		if code != ExitOK || stderr != "" {
			t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		if len(fsys.files) != 0 {
			t.Fatalf("dry-run wrote %d files", len(fsys.files))
		}
		for _, want := range []string{
			"# /home/tester/.config/systemd/user/factory.service",
			"run --interval 5m0s --apply",
			"--source jira:acme",
			"Restart=on-failure",
		} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("missing %q in:\n%s", want, stdout)
			}
		}
	})

	t.Run("cron schedule with expression and all", func(t *testing.T) {
		fsys, runner := withServiceTestEnv(t, "linux")
		stdout, stderr, code := runCmd(t, "service", "install", "--backend", "cron", "--cron", "*/15 * * * *", "--all", "--dry-run", "--config", cfgPath)
		if code != ExitOK || stderr != "" {
			t.Fatalf("code=%d stderr=%q stdout=%q", code, stderr, stdout)
		}
		if len(fsys.files) != 0 || len(runner.calls) != 0 {
			t.Fatalf("dry-run touched fs or runner")
		}
		for _, want := range []string{
			"# crontab:factory",
			"*/15 * * * *",
			"/opt/chorong/bin/factory tick --apply",
			"--all",
		} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("missing %q in:\n%s", want, stdout)
			}
		}
	})
}

func TestServiceInstallNoLoadAndLifecycle(t *testing.T) {
	cfgPath := writeDoctorConfig(t, nextSource{name: "acme"})
	fsys, runner := withServiceTestEnv(t, "darwin")

	// Install with --no-load writes plist without invoking launchctl.
	stdout, stderr, code := runCmd(t, "service", "install", "--backend", "launchd", "--no-load", "--config", cfgPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("no-load code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	plistPath := "/home/tester/Library/LaunchAgents/sh.chorong.factory.plist"
	if _, ok := fsys.files[plistPath]; !ok {
		t.Fatalf("plist was not written to %s", plistPath)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("no-load ran commands: %+v", runner.calls)
	}
	if !strings.Contains(stdout, "loaded=false") {
		t.Fatalf("stdout = %q", stdout)
	}

	// Install with loading calls launchctl bootstrap.
	stdout, stderr, code = runCmd(t, "service", "install", "--backend", "launchd", "--config", cfgPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("install code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "loaded=true") {
		t.Fatalf("stdout = %q", stdout)
	}

	// Start, stop, restart, status --json, uninstall.
	for _, sub := range []string{"start", "stop", "restart"} {
		stdout, stderr, code = runCmd(t, "service", sub, "--backend", "launchd", "--config", cfgPath)
		if code != ExitOK || stderr != "" {
			t.Fatalf("%s code=%d stderr=%q stdout=%q", sub, code, stderr, stdout)
		}
	}

	runner.onRun = func(name string, args []string, _ []byte) ([]byte, []byte, error) {
		if name == "launchctl" && len(args) > 0 && args[0] == "print" {
			return []byte("state = running\npid = 4242\nlast exit code = 0\n"), nil, nil
		}
		return nil, nil, nil
	}
	stdout, stderr, code = runCmd(t, "service", "status", "--json", "--backend", "launchd", "--config", cfgPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("status --json code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var st pkgservice.Status
	if err := json.Unmarshal([]byte(stdout), &st); err != nil {
		t.Fatalf("status json: %v\n%s", err, stdout)
	}
	if !st.Installed || !st.Running || st.PID != 4242 {
		t.Fatalf("status = %+v", st)
	}

	stdout, stderr, code = runCmd(t, "service", "uninstall", "--backend", "launchd", "--config", cfgPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("uninstall code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if _, ok := fsys.files[plistPath]; ok {
		t.Fatalf("plist still exists after uninstall")
	}
}

func TestServiceFlagValidationErrors(t *testing.T) {
	cfgPath := writeDoctorConfig(t, nextSource{name: "acme"})
	withServiceTestEnv(t, "linux")

	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{
			name:     "interval and cron together",
			args:     []string{"service", "install", "--interval", "5m", "--cron", "*/5 * * * *", "--config", cfgPath},
			wantCode: ExitUsage,
			wantErr:  "expected --interval or --cron, found both",
		},
		{
			name:     "cron in daemon mode",
			args:     []string{"service", "install", "--mode", "daemon", "--cron", "*/5 * * * *", "--config", cfgPath},
			wantCode: ExitUsage,
			wantErr:  "cannot be set in daemon mode",
		},
		{
			name:     "cron backend with daemon mode",
			args:     []string{"service", "install", "--backend", "cron", "--mode", "daemon", "--config", cfgPath},
			wantCode: ExitError,
			wantErr:  "does not support mode",
		},
		{
			name:     "all and source together",
			args:     []string{"service", "install", "--all", "--source", "jira:acme", "--config", cfgPath},
			wantCode: ExitUsage,
			wantErr:  "expected --all or --source, found both",
		},
		{
			name:     "interval below 1m",
			args:     []string{"service", "install", "--interval", "10s", "--config", cfgPath},
			wantCode: ExitUsage,
			wantErr:  ">= 1m",
		},
		{
			name:     "extra positional argument",
			args:     []string{"service", "status", "extra"},
			wantCode: ExitUsage,
			wantErr:  "expected no arguments",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, stderr, code := runCmd(t, tc.args...)
			if code != tc.wantCode || !strings.Contains(stderr, tc.wantErr) {
				t.Fatalf("code=%d (want %d), stderr=%q (want %q)", code, tc.wantCode, stderr, tc.wantErr)
			}
		})
	}
}

func TestDoctorServiceAndNotifyChecks(t *testing.T) {
	doctorToolOK(t)
	withServiceTestEnv(t, "darwin")
	prevNotify := testNotifyRunner
	testNotifyRunner = &fakeNotifyRunner{
		bins: map[string]string{
			"agentbus": "/usr/local/bin/agentbus",
		},
	}
	t.Cleanup(func() { testNotifyRunner = prevNotify })

	cfgPath := writeDoctorConfig(t, nextSource{name: "acme"})
	appendConfig(t, cfgPath, `
[service]
backend = "launchd"
mode = "schedule"

[[notify]]
kind = "agentbus"
to = "coordinator"
events = ["stuck", "error"]
`)
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	seedDB(t, dbPath, func(st *store.Store) {
		ctx := context.Background()
		if err := st.SetSyncState(ctx, "jira:acme", day1, day1); err != nil {
			t.Fatal(err)
		}
		if err := st.SetMe(ctx, "jira:acme", "alice"); err != nil {
			t.Fatal(err)
		}
	})
	useHerdrGH(t, emptyWorkspaces, emptyTabs, emptyPRs)

	stdout, stderr, code := runCmd(t, "doctor", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("doctor ok code=%d stderr=%q\nstdout:\n%s", code, stderr, stdout)
	}
	for _, want := range []string{
		"ok    service",
		"launchd (schedule, not installed)",
		"ok    notify",
		"1 sink(s) ready",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("missing %q in:\n%s", want, stdout)
		}
	}

	// Missing notify binary triggers fail check in doctor.
	testNotifyRunner = &fakeNotifyRunner{bins: map[string]string{}}
	useHerdrGH(t, emptyWorkspaces, emptyTabs, emptyPRs)
	stdout, stderr, code = runCmd(t, "doctor", "--config", cfgPath, "--db", dbPath)
	if code != 2 || stderr != "" {
		t.Fatalf("doctor missing bin code=%d (want 2) stderr=%q\nstdout:\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "fail  notify") || !strings.Contains(stdout, "agentbus") {
		t.Fatalf("expected fail notify in:\n%s", stdout)
	}
}

func TestTickCLIEmitsNotifyFileAndSurvivesSinkError(t *testing.T) {
	notifyPath := filepath.Join(t.TempDir(), "events.jsonl")
	cfgPath, cwd := writeStartConfig(t, "\n[[notify]]\nkind = \"file\"\nformat = \"jsonl\"\npath = "+`"`+notifyPath+`"`+"\n\n[[notify]]\nkind = \"command\"\nargv = [\"missing-notify-hook\"]\n", "")
	dbPath := filepath.Join(t.TempDir(), "factory.db")

	prevNotify := testNotifyRunner
	testNotifyRunner = &fakeNotifyRunner{bins: map[string]string{}}
	t.Cleanup(func() { testNotifyRunner = prevNotify })

	src := startFake()
	useSources(t, map[string]*fake.Source{"acme": src})

	mock := tickMock(t, emptyTabs, true, cwd)
	stdout, stderr, code := runCmd(t, "tick", "--apply", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK {
		t.Fatalf("tick code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "started PRJ-1 in factory/PRJ-1\n") {
		t.Fatalf("stdout = %q", stdout)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(notifyPath) //nolint:gosec // G304: temp test file
	if err != nil {
		t.Fatal(err)
	}
	var ev notify.Event
	if err := json.Unmarshal(bytes.TrimSpace(raw), &ev); err != nil {
		t.Fatalf("unmarshal event: %v\n%s", err, raw)
	}
	if ev.Source != "factory" || ev.Kind != "started" || ev.Subject != "PRJ-1" {
		t.Fatalf("event = %+v", ev)
	}
}

func TestFactoryTickAndRunSingletonLock(t *testing.T) {
	cfgPath, cwd := writeStartConfig(t, "", "")
	dbPath := filepath.Join(t.TempDir(), "factory.db")

	src := startFake()
	useSources(t, map[string]*fake.Source{"acme": src})

	// Hold the factory lock externally before invoking tick and run.
	lockPath := factoryLockPath(dbPath)
	held, err := pkgservice.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock(%s): %v", lockPath, err)
	}

	stdout, stderr, code := runCmd(t, "tick", "--apply", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK {
		_ = held.Close()
		t.Fatalf("locked tick code=%d (want 0), stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "already running") || !strings.Contains(stderr, lockPath) {
		_ = held.Close()
		t.Fatalf("locked tick stderr = %q, want already running + lock path", stderr)
	}

	stdout, stderr, code = runCmd(t, "run", "--interval", "1m", "--apply", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK {
		_ = held.Close()
		t.Fatalf("locked run code=%d (want 0), stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "already running") || !strings.Contains(stderr, lockPath) {
		_ = held.Close()
		t.Fatalf("locked run stderr = %q, want already running + lock path", stderr)
	}

	if err := held.Close(); err != nil {
		t.Fatalf("close lock: %v", err)
	}

	// After releasing the lock, tick proceeds normally.
	mock := tickMock(t, emptyTabs, true, cwd)
	stdout, stderr, code = runCmd(t, "tick", "--apply", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || !strings.Contains(stdout, "started PRJ-1 in factory/PRJ-1\n") {
		t.Fatalf("unlocked tick code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
}

func TestFactoryTickAndRunPerSourceLocking(t *testing.T) {
	dir := t.TempDir()
	cwdAlpha := t.TempDir()
	cwdAcme := t.TempDir()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgBody := fmt.Sprintf(`[lease]
gate = "off"

[[source]]
name = "alpha"
kind = "jira"
site = "https://example.atlassian.net"
email = "dev@example.com"
token_file = %q
jql = "project = ALP"
claim_status = "In Progress"
cwd = %q
base = "main"
start_prompt = "Implement {id} {title}"

[[source]]
name = "acme"
kind = "jira"
site = "https://example.atlassian.net"
email = "dev@example.com"
token_file = %q
jql = "project = PRJ"
claim_status = "In Progress"
cwd = %q
base = "main"
start_prompt = "Implement {id} {title}"
`, token, cwdAlpha, token, cwdAcme)
	cfgPath := filepath.Join(dir, "factory.toml")
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "factory.db")

	alphaSrc := &fake.Source{
		SourceName: "jira:alpha",
		Account:    "ada",
		Items: map[string]source.Item{
			"ALP-1": {Source: "jira:alpha", ID: "ALP-1", Title: "Fix alpha", State: "To Do"},
		},
	}
	acmeSrc := startFake()
	useSources(t, map[string]*fake.Source{"alpha": alphaSrc, "acme": acmeSrc})

	// Simulate an active runner scoped to jira:alpha (shared global lock + exclusive source lock).
	globalPath := factoryLockPath(dbPath)
	alphaLockPath := factorySourceLockPath(dbPath, "jira:alpha")
	globalShared, err := pkgservice.AcquireSharedLock(globalPath)
	if err != nil {
		t.Fatalf("AcquireSharedLock(%s): %v", globalPath, err)
	}
	defer func() { _ = globalShared.Close() }()
	alphaLock, err := pkgservice.AcquireLock(alphaLockPath)
	if err != nil {
		t.Fatalf("AcquireLock(%s): %v", alphaLockPath, err)
	}
	defer func() { _ = alphaLock.Close() }()

	// Overlapping tick/run for the SAME source (jira:alpha) is skipped.
	stdout, stderr, code := runCmd(t, "tick", "--apply", "--source", "jira:alpha", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK {
		t.Fatalf("same-source tick code=%d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "already running") || !strings.Contains(stderr, alphaLockPath) {
		t.Fatalf("same-source tick stderr = %q, want already running + %s", stderr, alphaLockPath)
	}

	stdout, stderr, code = runCmd(t, "run", "--interval", "1m", "--apply", "--source", "jira:alpha", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK {
		t.Fatalf("same-source run code=%d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "already running") || !strings.Contains(stderr, alphaLockPath) {
		t.Fatalf("same-source run stderr = %q, want already running + %s", stderr, alphaLockPath)
	}

	// An unscoped (--all) tick/run is blocked while any single-source runner is active.
	stdout, stderr, code = runCmd(t, "tick", "--apply", "--all", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK {
		t.Fatalf("all tick while single-source locked code=%d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "already running") || !strings.Contains(stderr, globalPath) {
		t.Fatalf("all tick stderr = %q, want already running + %s", stderr, globalPath)
	}

	stdout, stderr, code = runCmd(t, "run", "--interval", "1m", "--apply", "--all", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK {
		t.Fatalf("all run while single-source locked code=%d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "already running") || !strings.Contains(stderr, globalPath) {
		t.Fatalf("all run stderr = %q, want already running + %s", stderr, globalPath)
	}

	// A DIFFERENT source (jira:acme) runs simultaneously without being blocked by jira:alpha.
	mock := tickMock(t, emptyTabs, true, cwdAcme)
	stdout, stderr, code = runCmd(t, "tick", "--apply", "--source", "jira:acme", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || !strings.Contains(stdout, "started PRJ-1 in factory/PRJ-1\n") {
		t.Fatalf("other-source tick code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
}

func TestFactorySourceLockPathDistinct(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	p1 := factorySourceLockPath(dbPath, "github:foo.bar")
	p2 := factorySourceLockPath(dbPath, "github:foo/bar")
	if p1 == p2 {
		t.Fatalf("expected distinct lock paths, both = %q", p1)
	}
	if !strings.Contains(filepath.Base(p1), "github_foo_bar") {
		t.Fatalf("lock path %q missing readable source slug", p1)
	}
	if got := factorySourceLockPath(dbPath, ""); got != factoryLockPath(dbPath) {
		t.Fatalf("empty source key lock path = %q, want %q", got, factoryLockPath(dbPath))
	}
	if got := factorySourceLockPath(":memory:", "github:chorong"); got != "" {
		t.Fatalf(":memory: lock path = %q, want empty", got)
	}
}

func TestFactoryServiceConformance(t *testing.T) {
	cfgPath := writeDoctorConfig(t, nextSource{name: "acme"})
	pkgservice.RunCLIConformance(t, pkgservice.ConformanceConfig{
		SupportsDaemon:   true,
		SupportsSchedule: true,
		ExtraInstallArgs: []string{"--config", cfgPath},
		Run: func(sys *pkgservice.System, args []string) (string, string, int) {
			prevSys := testServiceSystem
			prevExe := testServiceExecutable
			prevLook := testServiceLookPath
			prevEnv := testServiceEnviron
			testServiceSystem = sys
			testServiceExecutable = func() (string, error) { return "/opt/chorong/bin/factory", nil }
			testServiceLookPath = func(file string) (string, error) { return "/usr/bin/" + file, nil }
			testServiceEnviron = func() []string { return []string{"HOME=/home/tester", "PATH=/usr/bin:/bin"} }
			defer func() {
				testServiceSystem = prevSys
				testServiceExecutable = prevExe
				testServiceLookPath = prevLook
				testServiceEnviron = prevEnv
			}()
			return runCmd(t, append([]string{"service"}, args...)...)
		},
	})
}
