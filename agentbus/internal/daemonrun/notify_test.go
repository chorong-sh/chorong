package daemonrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/decide"
	"github.com/chorong-sh/chorong/pkg/notify"
)

func TestDecideArgvOffersAdoptOnlyForANeedsAdoptNote(t *testing.T) {
	adopt := decideArgv("decide", lease.NeedsAdoptNote(lease.Takeover{From: "a", BackupRef: "refs/lease-backup/x", Lease: lease.Status{Checkout: "local:/repo"}}))
	if !slices.Contains(adopt, "adopt:I will run agentbus lease adopt") {
		t.Fatalf("needs-adopt argv = %q", adopt)
	}
	if !slices.Contains(adopt, "decision") {
		t.Fatalf("needs-adopt argv missing decision class = %q", adopt)
	}
	note := lease.PausedNote("local:/repo")
	paused := decideArgv("decide", note)
	if !slices.Contains(paused, "note") {
		t.Fatalf("paused argv missing note class = %q", paused)
	}
	if slices.Contains(paused, "--option") || slices.Contains(paused, "--rec") || paused[len(paused)-1] != note {
		t.Fatalf("paused argv = %q", paused)
	}
}

func TestDecideArgvPassesLongLines(t *testing.T) {
	argv := decideArgv("decide", lease.PausedNote("local:/repo"))
	if len(argv) < 3 || argv[1] != "ask" || argv[2] != "--long-lines" {
		t.Fatalf("argv = %q", argv)
	}
}

func TestDecideNotifierRetriesWithoutLongLinesOnAnOlderDecide(t *testing.T) {
	var argvs [][]string
	var stderr strings.Builder
	notify := decideNotifier(func(string) (string, error) { return "decide", nil },
		func(_ context.Context, argv []string) error {
			argvs = append(argvs, argv)
			if slices.Contains(argv, "--long-lines") {
				return errors.New("decide: exit status 2: flag provided but not defined: -long-lines")
			}
			return nil
		}, &stderr)
	notify("note")
	if len(argvs) != 2 || slices.Contains(argvs[1], "--long-lines") || argvs[1][len(argvs[1])-1] != "note" {
		t.Fatalf("argvs = %q", argvs)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunQuietErrorCarriesStderr(t *testing.T) {
	err := runQuiet(context.Background(), []string{"sh", "-c", "echo 'flag provided but not defined: -long-lines' >&2; exit 2"})
	if !olderDecide(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestDecideNotifierIsNilWithoutDecide(t *testing.T) {
	ran := false
	notify := decideNotifier(func(string) (string, error) { return "", errors.New("not found") },
		func(context.Context, []string) error { ran = true; return nil }, &strings.Builder{})
	if notify != nil {
		t.Fatal("a notifier without decide on PATH")
	}
	if ran {
		t.Fatal("ran a command")
	}
}

func TestDecideNotifierAsksWithTheNoteAsOneArgument(t *testing.T) {
	var got []string
	var stderr strings.Builder
	notify := decideNotifier(func(name string) (string, error) { return "/fake/bin/" + name, nil },
		func(_ context.Context, argv []string) error { got = argv; return nil }, &stderr)
	note := "agentbus lease: local:/repo needs adopt; it's yours"
	notify(note)
	if len(got) == 0 || got[0] != "/fake/bin/decide" || got[1] != "ask" || got[len(got)-1] != note {
		t.Fatalf("argv = %q", got)
	}
	if !slices.Contains(got, "--owner") || !slices.Contains(got, "agentbus") || !slices.Contains(got, "relay") {
		t.Fatalf("argv = %q", got)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestDecideNotifierReportsAFailure(t *testing.T) {
	var stderr strings.Builder
	notify := decideNotifier(func(string) (string, error) { return "decide", nil },
		func(context.Context, []string) error { return errors.New("boom") }, &stderr)
	notify("note")
	if !strings.Contains(stderr.String(), "decide note: boom") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

type fakeNotifyRunner struct {
	bins  map[string]string
	calls [][]string
	runFn func(ctx context.Context, argv []string, stdin []byte) ([]byte, []byte, error)
}

func (r *fakeNotifyRunner) LookPath(file string) (string, error) {
	if p, ok := r.bins[file]; ok {
		return p, nil
	}
	return "", errors.New("not found: " + file)
}

func (r *fakeNotifyRunner) Run(ctx context.Context, argv []string, stdin []byte) ([]byte, []byte, error) {
	r.calls = append(r.calls, slices.Clone(argv))
	if r.runFn != nil {
		return r.runFn(ctx, argv, stdin)
	}
	return nil, nil, nil
}

func TestBuildDaemonNotifierUnconfiguredFallback(t *testing.T) {
	// Without decide on PATH, degrades cleanly to notify.Nop{}.
	n, err := buildDaemonNotifier(nil, notify.BuildOptions{
		Runner: &fakeNotifyRunner{},
	})
	if err != nil {
		t.Fatalf("buildDaemonNotifier(nil) error = %v", err)
	}
	if _, ok := n.(notify.Nop); !ok {
		t.Fatalf("got %T, want notify.Nop", n)
	}
	var stderr bytes.Buffer
	cb := notifyCallback("agentbusd", n, &stderr)
	cb(lease.PausedNote("local:/repo"))
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q", stderr.String())
	}

	// With decide on PATH, retains needs-adopt options and --long-lines/--class fallback.
	runner := &fakeNotifyRunner{
		bins: map[string]string{"decide": "/usr/local/bin/decide"},
		runFn: func(_ context.Context, argv []string, _ []byte) ([]byte, []byte, error) {
			if slices.Contains(argv, "--long-lines") {
				return nil, []byte("flag provided but not defined: -long-lines"), errors.New("exit status 2")
			}
			if slices.Contains(argv, "--class") {
				return nil, []byte("flag provided but not defined: -class"), errors.New("exit status 2")
			}
			return nil, nil, nil
		},
	}
	n, err = buildDaemonNotifier(nil, notify.BuildOptions{Runner: runner, Stderr: &stderr})
	if err != nil {
		t.Fatalf("buildDaemonNotifier(nil) with decide error = %v", err)
	}
	cb = notifyCallback("agentbusd", n, &stderr)
	cb(lease.NeedsAdoptNote(lease.Takeover{
		From:      "a",
		BackupRef: "refs/lease-backup/x",
		Lease:     lease.Status{Checkout: "local:/repo"},
	}))
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if len(runner.calls) != 3 {
		t.Fatalf("calls = %q, want 3 calls (long-lines fallback + class fallback + success)", runner.calls)
	}
	last := runner.calls[2]
	if !slices.Contains(last, "adopt:I will run agentbus lease adopt") || slices.Contains(last, "--long-lines") || slices.Contains(last, "--class") {
		t.Fatalf("final argv = %q", last)
	}
}

func TestBuildDaemonNotifierConfiguredSinks(t *testing.T) {
	// Explicit none sink suppresses decide even when decide is on PATH.
	runner := &fakeNotifyRunner{
		bins: map[string]string{"decide": "/usr/local/bin/decide"},
	}
	n, err := buildDaemonNotifier([]notify.SinkConfig{{Kind: notify.KindNone}}, notify.BuildOptions{Runner: runner})
	if err != nil {
		t.Fatalf("buildDaemonNotifier(none) error = %v", err)
	}
	if _, ok := n.(notify.Nop); !ok {
		t.Fatalf("got %T, want notify.Nop", n)
	}

	// File + stderr + command sinks parsed from agentbus config.toml.
	logPath := filepath.Join(t.TempDir(), "notify.jsonl")
	rawCfg := `
[[notify]]
kind = "file"
path = "` + logPath + `"
format = "jsonl"
min_severity = "warn"

[[notify]]
kind = "stderr"
format = "text"
events = ["lease_paused"]

[[notify]]
kind = "command"
argv = ["my-hook", "--notify"]
`
	cfg, err := config.Parse(rawCfg)
	if err != nil {
		t.Fatalf("config.Parse() error = %v", err)
	}
	var stderr bytes.Buffer
	var cmdPayloads [][]byte
	cmdRunner := &fakeNotifyRunner{
		bins: map[string]string{"my-hook": "/usr/local/bin/my-hook"},
		runFn: func(_ context.Context, _ []string, stdin []byte) ([]byte, []byte, error) {
			cmdPayloads = append(cmdPayloads, slices.Clone(stdin))
			return nil, nil, nil
		},
	}
	n, err = buildDaemonNotifier(cfg.Notify, notify.BuildOptions{
		Runner: cmdRunner,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("buildDaemonNotifier(cfg.Notify) error = %v", err)
	}
	cb := notifyCallback("agentbusd", n, &stderr)

	paused := lease.PausedNote("local:/repo")
	adopt := lease.NeedsAdoptNote(lease.Takeover{
		From:      "a",
		BackupRef: "refs/lease-backup/x",
		Lease:     lease.Status{Checkout: "local:/repo"},
	})
	jobNote := "agentbus job j-1 (merge owner/repo#1) is lost: runner m1 stopped sending heartbeats."

	cb(paused)
	cb(adopt)
	cb(jobNote)

	// stderr sink only listens to lease_paused.
	if !strings.Contains(stderr.String(), "lease_paused") || !strings.Contains(stderr.String(), paused) {
		t.Fatalf("stderr = %q, want lease_paused note", stderr.String())
	}
	if strings.Contains(stderr.String(), "needs_adopt") {
		t.Fatalf("stderr unexpectedly received needs_adopt: %q", stderr.String())
	}

	// file sink has min_severity=warn, so it receives needs_adopt and job_reconcile, not lease_paused.
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("file lines = %d (%q), want 2", len(lines), string(data))
	}
	var ev1, ev2 notify.Event
	if err := json.Unmarshal([]byte(lines[0]), &ev1); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &ev2); err != nil {
		t.Fatal(err)
	}
	if ev1.Source != "agentbus" || ev1.Kind != "needs_adopt" || ev1.Severity != notify.SeverityWarn || ev1.Subject != "local:/repo" || ev1.Body != adopt {
		t.Fatalf("ev1 = %+v", ev1)
	}
	if ev2.Source != "agentbus" || ev2.Kind != "job_reconcile" || ev2.Severity != notify.SeverityWarn || ev2.Subject != "j-1" || ev2.Body != jobNote {
		t.Fatalf("ev2 = %+v", ev2)
	}

	// command sink receives all 3 events.
	if len(cmdPayloads) != 3 {
		t.Fatalf("command sink calls = %d, want 3", len(cmdPayloads))
	}
}

func TestDialogRelayConfig(t *testing.T) {
	zero, five := time.Duration(0), 5*time.Minute
	active := &agentbusDecideNotifier{bin: "decide"}
	tests := []struct {
		name      string
		cfg       config.Config
		notifier  notify.Notifier
		wantOn    bool
		wantAfter time.Duration
	}{
		{"on by default with active notifier", config.Config{}, active, true, daemon.DefaultDialogRelayAfter},
		{"custom wait duration", config.Config{DialogRelayAfter: &five}, active, true, five},
		{"0s turns it off", config.Config{DialogRelayAfter: &zero}, active, false, 0},
		{"nop notifier turns it off", config.Config{}, notify.Nop{}, false, 0},
		{"nil notifier turns it off", config.Config{}, nil, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, after := dialogRelayConfig(tt.cfg, tt.notifier)
			if (got != nil) != tt.wantOn || after != tt.wantAfter {
				t.Fatalf("dialogRelayConfig = %v, %v; want on=%v after=%v", got != nil, after, tt.wantOn, tt.wantAfter)
			}
		})
	}
}

func TestAgentbusDecideNotifierDialogWaitingUsesNoteAndVerbatim(t *testing.T) {
	runner := &fakeNotifyRunner{
		bins: map[string]string{"decide": "/bin/decide"},
	}
	n, err := buildDaemonNotifier(nil, notify.BuildOptions{Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	ev := notify.Event{
		Version:  notify.EventVersion,
		Source:   "agentbus",
		Kind:     daemon.DialogWaitingKind,
		Severity: notify.SeverityWarn,
		Title:    "dev/one is waiting on a permission prompt",
		Body:     "pane: herdr:local/s1/w1:p1\nopen for more than 2m\nanswer in the original terminal",
		Subject:  "dev/one",
		Metadata: map[string]any{
			"agent_name": "dev/one",
			"verbatim":   "Do you want to proceed?\n  1. Yes\n  2. No",
		},
	}
	if err := n.Notify(context.Background(), ev); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(runner.calls))
	}
	wantQuestion := "dev/one is waiting on a permission prompt\n\n- pane: herdr:local/s1/w1:p1\n- open for more than 2m\n- answer in the original terminal"
	want := []string{
		"/bin/decide", "ask", "--class", "note", "--owner", "dev/one", "--kind", "relay",
		"--notify-pane", "pull", "--verbatim", "Do you want to proceed?\n  1. Yes\n  2. No",
		wantQuestion,
	}
	if !slices.Equal(runner.calls[0], want) {
		t.Fatalf("argv = %q\nwant   %q", runner.calls[0], want)
	}
	// The formatted note must satisfy decide's inbox shape checks without --long-lines.
	shape := decide.ShapeLimits{MaxLineLength: 160, MaxFirstLineLength: 100, MaxParagraphLines: 3, MaxMessageChars: 1200}
	if err := decide.CheckShape(wantQuestion, shape); err != nil {
		t.Fatalf("CheckShape failed: %v", err)
	}
}
