package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/adapter/fake"
	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/pkg/notify"
)

const (
	relayRule   = "──────────────────────────"
	relayIdle   = "⏺ Done.\n" + relayRule + "\n❯ \n" + relayRule + "\n  [Opus] repo\n"
	relayHandle = "herdr:local/s1/w1:p1"
)

func relayPermissionScreen(cmd string, selected int) string {
	mark := func(n int) string {
		if n == selected {
			return " ❯ "
		}
		return "   "
	}
	return "⏺ Bash(" + cmd + ")\n" + relayRule + "\n Bash command\n\n   " + cmd + "\n\n Do you want to proceed?\n" +
		mark(1) + "1. Yes\n" + mark(2) + "2. No\n\n Esc to cancel · Tab to amend\n"
}

type captureNotifier struct {
	mu     sync.Mutex
	events []notify.Event
	err    error
}

func (n *captureNotifier) Notify(_ context.Context, ev notify.Event) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err != nil {
		return n.err
	}
	n.events = append(n.events, ev)
	return nil
}

func (n *captureNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.events)
}

func (n *captureNotifier) snapshot() []notify.Event {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]notify.Event, len(n.events))
	copy(out, n.events)
	return out
}

func (n *captureNotifier) setErr(err error) {
	n.mu.Lock()
	n.err = err
	n.mu.Unlock()
}

type watcherHarness struct {
	t   *testing.T
	w   *dialogWatcher
	now time.Time
}

func newWatcherHarness(t *testing.T, ad *fake.Adapter, notifier notify.Notifier, cfgFn func(*Config)) *watcherHarness {
	t.Helper()
	h := &watcherHarness{t: t, now: time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)}
	cfg := Config{
		Adapters:         []adapter.Adapter{ad},
		Now:              func() time.Time { return h.now },
		DialogNotifier:   notifier,
		DialogRelayAfter: time.Minute,
	}
	if cfgFn != nil {
		cfgFn(&cfg)
	}
	srv, err := newServer(context.Background(), t.TempDir(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.w = srv.newDialogWatcher(cfg)
	return h
}

func (h *watcherHarness) tick(advance time.Duration) error {
	h.now = h.now.Add(advance)
	return h.w.tick(context.Background())
}

func (h *watcherHarness) mustTick(advance time.Duration) {
	h.t.Helper()
	if err := h.tick(advance); err != nil {
		h.t.Fatalf("tick: %v", err)
	}
}

func TestDialogWatcherNotifiesOnceAfterWaitAndResetsOnChangeOrClose(t *testing.T) {
	screen := relayPermissionScreen("rm -rf build", 1)
	ad := &fake.Adapter{
		AdapterName:     "herdr",
		InventoryAgents: []adapter.Agent{{Handle: relayHandle, PaneID: "w1:p1", Kind: "claude", Status: "blocked"}},
		ReadScreenFunc:  func(context.Context, string) (string, error) { return screen, nil },
	}
	n := &captureNotifier{}
	h := newWatcherHarness(t, ad, n, nil)

	// Not notified before the wait threshold.
	h.mustTick(0)
	h.mustTick(59 * time.Second)
	if got := n.count(); got != 0 {
		t.Fatalf("notified %d times before wait threshold", got)
	}

	// Moving the cursor keeps the same watch and notifies at the threshold.
	screen = relayPermissionScreen("rm -rf build", 2)
	h.mustTick(time.Second)
	if got := n.count(); got != 1 {
		t.Fatalf("notified %d times at threshold, want 1", got)
	}

	ev := n.snapshot()[0]
	if ev.Source != "agentbus" || ev.Kind != DialogWaitingKind || ev.Severity != notify.SeverityWarn {
		t.Fatalf("event header = %+v", ev)
	}
	if !strings.Contains(ev.Body, relayHandle) || !strings.Contains(ev.Body, "answer in the original terminal") {
		t.Fatalf("event body = %q", ev.Body)
	}
	verbatim, _ := ev.Metadata["verbatim"].(string)
	if !strings.Contains(verbatim, "rm -rf build") || !strings.Contains(verbatim, "2. No") {
		t.Fatalf("verbatim = %q, want dialog excerpt", verbatim)
	}

	// Staying open does not re-notify.
	for range 5 {
		h.mustTick(2 * time.Minute)
	}
	if got := n.count(); got != 1 {
		t.Fatalf("notified %d times for same dialog, want 1", got)
	}

	// A single missed read does not drop the watch.
	screen = relayIdle
	h.mustTick(15 * time.Second)
	screen = relayPermissionScreen("rm -rf build", 1)
	h.mustTick(2 * time.Minute)
	if got := n.count(); got != 1 {
		t.Fatalf("notified %d times after one missed read, want 1", got)
	}

	// A different dialog resets the timer and notifies again after the wait.
	screen = relayPermissionScreen("rm -rf dist", 1)
	h.mustTick(0)
	h.mustTick(59 * time.Second)
	if got := n.count(); got != 1 {
		t.Fatalf("notified early for changed dialog: %d", got)
	}
	h.mustTick(time.Second)
	if got := n.count(); got != 2 {
		t.Fatalf("notified %d times after changed dialog wait, want 2", got)
	}

	// Two consecutive non-matching reads clear the watch; reopening notifies again.
	screen = relayIdle
	h.mustTick(15 * time.Second)
	h.mustTick(15 * time.Second)
	screen = relayPermissionScreen("rm -rf dist", 1)
	h.mustTick(0)
	h.mustTick(time.Minute)
	if got := n.count(); got != 3 {
		t.Fatalf("notified %d times after reopen, want 3", got)
	}
}

func TestDialogWatcherSupportsAgyCustomRulesAndScrolledPrompts(t *testing.T) {
	agyPerm := "Command\n" + relayRule + "\nRequesting permission for:\n   ls\n\nRun this command?\n> 1. Yes\n  2. No\n"
	customScreen := "Security check\n\nDo you trust this folder? [y/N]\n"
	var scrolled []string
	for range 30 {
		scrolled = append(scrolled, "   echo step")
	}
	scrolled = append(scrolled, " Do you want to proceed?", " ❯ 1. Yes", "   2. No", " Esc to cancel")

	const (
		agyHandle      = "herdr:local/s1/w1:p2"
		customHandle   = "herdr:local/s1/w1:p3"
		scrolledHandle = "herdr:local/s1/w1:p4"
	)
	ad := &fake.Adapter{
		AdapterName: "herdr",
		InventoryAgents: []adapter.Agent{
			{Handle: agyHandle, PaneID: "w1:p2", Kind: "agy", Status: "blocked"},
			{Handle: customHandle, PaneID: "w1:p3", Kind: "codex", Status: "blocked"},
			{Handle: scrolledHandle, PaneID: "w1:p4", Kind: "claude", Status: "blocked"},
		},
		PaneScreens: map[string]string{
			agyHandle:      agyPerm,
			customHandle:   customScreen,
			scrolledHandle: strings.Join(scrolled, "\n"),
		},
	}
	n := &captureNotifier{}
	h := newWatcherHarness(t, ad, n, func(cfg *Config) {
		cfg.DialogRules = []config.DialogRule{{Name: "trust-folder", Pattern: `Do you trust.*\? \[y/N\]`}}
	})

	h.mustTick(0)
	h.mustTick(time.Minute)
	if got := n.count(); got != 3 {
		t.Fatalf("notified %d times, want 3", got)
	}

	rules := map[string]string{}
	for _, ev := range n.snapshot() {
		handle, _ := ev.Metadata["handle"].(string)
		rule, _ := ev.Metadata["rule"].(string)
		rules[handle] = rule
	}
	if rules[agyHandle] != "permission prompt" || rules[customHandle] != "trust-folder" || rules[scrolledHandle] != "permission prompt" {
		t.Fatalf("rules = %v", rules)
	}
}

func TestDialogWatcherPreservesWatchOnPartialInventoryAndReadErrors(t *testing.T) {
	agents := []adapter.Agent{{Handle: relayHandle, PaneID: "w1:p1", Kind: "claude", Status: "blocked"}}
	inventory := func() ([]adapter.Agent, error) { return agents, nil }
	var readErr error
	var logs []string
	ad := &fake.Adapter{
		AdapterName:   "herdr",
		InventoryFunc: func() ([]adapter.Agent, error) { return inventory() },
		ReadScreenFunc: func(context.Context, string) (string, error) {
			if readErr != nil {
				return "", readErr
			}
			return relayPermissionScreen("rm -rf build", 1), nil
		},
	}
	n := &captureNotifier{}
	h := newWatcherHarness(t, ad, n, func(cfg *Config) {
		cfg.DialogRelayLog = func(format string, args ...any) {
			logs = append(logs, fmt.Sprintf(format, args...))
		}
	})

	// Start watch, then suffer read errors: watch survives and identical error logs once.
	h.mustTick(0)
	readErr = errors.New("herdr: timeout")
	for range 3 {
		h.mustTick(10 * time.Second)
	}
	readErr = nil
	h.mustTick(30 * time.Second)
	if got := n.count(); got != 1 {
		t.Fatalf("notified %d times after transient read error, want 1", got)
	}

	// Partial inventory keeps the watch intact (does not clear and re-notify later).
	inventory = func() ([]adapter.Agent, error) {
		return nil, &adapter.InventoryWarning{Lines: []string{"machine m2 unreachable"}}
	}
	for range 4 {
		h.mustTick(15 * time.Second)
	}
	inventory = func() ([]adapter.Agent, error) { return agents, nil }
	h.mustTick(2 * time.Minute)
	if got := n.count(); got != 1 {
		t.Fatalf("notified %d times after partial inventory, want 1", got)
	}

	// Complete inventory without pane clears watch and prunes readErrs.
	readErr = errors.New("herdr: gone")
	h.mustTick(0)
	if len(h.w.readErrs) != 1 {
		t.Fatalf("readErrs = %v, want 1 entry", h.w.readErrs)
	}
	inventory = func() ([]adapter.Agent, error) { return nil, nil }
	h.mustTick(15 * time.Second)
	h.mustTick(15 * time.Second)
	if len(h.w.watches) != 0 || len(h.w.readErrs) != 0 {
		t.Fatalf("watches=%v readErrs=%v, want both cleared when pane disappears", h.w.watches, h.w.readErrs)
	}

	timeoutLogs := 0
	for _, line := range logs {
		if strings.Contains(line, "herdr: timeout") {
			timeoutLogs++
		}
	}
	if timeoutLogs != 1 {
		t.Fatalf("timeout error logged %d times, want 1: %q", timeoutLogs, logs)
	}
}

func TestDialogWatcherRetriesFailedNotifyAndScansConcurrently(t *testing.T) {
	var inFlight, maxInFlight atomic.Int32
	var agents []adapter.Agent
	for i := range 4 {
		agents = append(agents, adapter.Agent{
			Handle: fmt.Sprintf("herdr:local/s1/w1:p%d", i+1),
			PaneID: fmt.Sprintf("w1:p%d", i+1),
			Kind:   "claude",
			Status: "blocked",
		})
	}
	screen := relayPermissionScreen("echo ok", 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	ad := &fake.Adapter{
		AdapterName:     "herdr",
		InventoryAgents: agents,
		ReadScreenFunc: func(ctx context.Context, _ string) (string, error) {
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			if cur >= 2 {
				releaseOnce.Do(func() { close(release) })
			}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return screen, nil
		},
	}
	n := &captureNotifier{}
	n.setErr(errors.New("sink unavailable"))
	h := newWatcherHarness(t, ad, n, func(cfg *Config) {
		cfg.DialogsParallel = 4
	})

	h.mustTick(0)
	if err := h.tick(time.Minute); err == nil {
		t.Fatal("tick = nil, want notify failure")
	}
	if got := n.count(); got != 0 {
		t.Fatalf("notified %d times while sink failing", got)
	}
	if maxInFlight.Load() < 2 {
		t.Fatalf("max concurrent reads = %d, want >= 2", maxInFlight.Load())
	}

	n.setErr(nil)
	h.mustTick(15 * time.Second)
	if got := n.count(); got != 4 {
		t.Fatalf("notified %d times after sink recovered, want 4", got)
	}
}

func TestDialogWatcherRunsInDaemonServeAndSkipsNopNotifier(t *testing.T) {
	fixedTick := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)

	// notify.Nop must not even start polling.
	var reads atomic.Int32
	nopAd := &fake.Adapter{
		AdapterName:     "herdr",
		InventoryAgents: []adapter.Agent{{Handle: relayHandle, PaneID: "w1:p1", Kind: "claude", Status: "blocked"}},
		ReadScreenFunc: func(context.Context, string) (string, error) {
			reads.Add(1)
			return relayPermissionScreen("echo hi", 1), nil
		},
	}
	nopTicks := make(chan time.Time, 1)
	nopTicks <- fixedTick
	stopNop := startWith(t, jobsDirs(t), Config{
		Adapters:         []adapter.Adapter{nopAd},
		DialogNotifier:   notify.Nop{},
		DialogRelayAfter: time.Millisecond,
		DialogRelayTicks: nopTicks,
	})
	stopNop()
	if reads.Load() != 0 || len(nopTicks) != 1 {
		t.Fatalf("notify.Nop polled %d times (remaining ticks=%d), want 0 and 1", reads.Load(), len(nopTicks))
	}

	// Active notifier receives event via daemon.Serve.
	var mu sync.Mutex
	now := fixedTick
	ticks := make(chan time.Time)
	ad := &fake.Adapter{
		AdapterName:     "herdr",
		InventoryAgents: []adapter.Agent{{Handle: relayHandle, PaneID: "w1:p1", Kind: "claude", Status: "blocked"}},
		PaneScreens:     map[string]string{relayHandle: relayPermissionScreen("echo hi", 1)},
	}
	n := &captureNotifier{}
	stop := startWith(t, jobsDirs(t), Config{
		Adapters: []adapter.Adapter{ad},
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		DialogNotifier:   n,
		DialogRelayAfter: time.Minute,
		DialogRelayTicks: ticks,
	})
	defer stop()

	// Send two ticks so the first completes before advancing the clock.
	ticks <- fixedTick
	ticks <- fixedTick
	mu.Lock()
	now = now.Add(time.Minute)
	mu.Unlock()
	ticks <- fixedTick
	waitFor(t, func() bool { return n.count() == 1 })
}
