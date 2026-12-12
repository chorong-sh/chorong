package daemon

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/adapter/fake"
	"github.com/chorong-sh/chorong/agentbus/internal/dialogrelay"
)

const relayPermission = "⏺ Bash(rm -rf build)\n──────────────────────────\n Bash command\n\n   rm -rf build\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n\n Esc to cancel · Tab to amend\n"

// relayDecide is a decide inbox with one item.
type relayDecide struct {
	mu    sync.Mutex
	asked []dialogrelay.Ask
	done  []string
}

func (d *relayDecide) Ask(_ context.Context, a dialogrelay.Ask) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked = append(d.asked, a)
	return "X-1", nil
}

func (d *relayDecide) Done(_ context.Context, _, outcome string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.done = append(d.done, outcome)
	return nil
}

func (d *relayDecide) Filed(context.Context) ([]dialogrelay.Filed, error) { return nil, nil }

func (d *relayDecide) askedCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.asked)
}

func (d *relayDecide) count(list *[]string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(*list)
}

const relayHandle = "herdr:local/s1/w1:p1"

// relayRun is a daemon whose dialog relay runs when the test says so.
type relayRun struct {
	t     *testing.T
	ticks chan time.Time
	mu    sync.Mutex
	now   time.Time
}

// startRelay serves a daemon over ad with a relay that waits a minute. The
// relay reads the panes once for each tick.
func startRelay(t *testing.T, ad *fake.Adapter, d *relayDecide) (*relayRun, func()) {
	t.Helper()
	r := &relayRun{t: t, ticks: make(chan time.Time), now: time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)}
	stop := startWith(t, jobsDirs(t), Config{
		Adapters: []adapter.Adapter{ad},
		Now: func() time.Time {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.now
		},
		DialogRelay:      d,
		DialogRelayAfter: time.Minute,
		DialogRelayTicks: r.ticks,
	})
	return r, stop
}

func (r *relayRun) tick() {
	r.t.Helper()
	select {
	case r.ticks <- time.Now():
	case <-time.After(2 * time.Second):
		r.t.Fatal("no relay is reading ticks")
	}
}

// ticks runs the relay n times and waits for the last run to finish: the
// relay takes the next tick only after it is done with the one before.
func (r *relayRun) tickN(n int) {
	r.t.Helper()
	for range n + 1 {
		r.tick()
	}
}

func (r *relayRun) advance(d time.Duration) {
	r.mu.Lock()
	r.now = r.now.Add(d)
	r.mu.Unlock()
}

func TestDialogRelayFilesAndClosesNotification(t *testing.T) {
	var screenMu sync.Mutex
	screen := relayPermission
	ad := &fake.Adapter{
		AdapterName:     "herdr",
		InventoryAgents: []adapter.Agent{{Handle: relayHandle, PaneID: "w1:p1", Kind: "claude", Status: "blocked"}},
		ReadScreenFunc: func(context.Context, string) (string, error) {
			screenMu.Lock()
			defer screenMu.Unlock()
			return screen, nil
		},
	}
	d := &relayDecide{}
	r, stop := startRelay(t, ad, d)
	defer stop()

	r.tickN(1)
	if n := d.askedCount(); n != 0 {
		t.Fatalf("filed %d items the moment the dialog was seen", n)
	}
	r.advance(time.Minute)
	r.tick()
	waitFor(t, func() bool { return d.askedCount() == 1 })
	d.mu.Lock()
	a := d.asked[0]
	d.mu.Unlock()
	if a.Handle != relayHandle || !strings.Contains(a.Verbatim, "2. No") {
		t.Fatalf("Ask = %+v, want the pane and both choices in the verbatim text", a)
	}
	screenMu.Lock()
	screen = ""
	screenMu.Unlock()
	r.tickN(2)
	if n := d.count(&d.done); n != 1 {
		t.Fatalf("closed %d notifications after the menu disappeared, want 1", n)
	}
}

func TestDialogRelayKeepsItsItemWhileTheInventoryIsPartial(t *testing.T) {
	agents := []adapter.Agent{{Handle: relayHandle, PaneID: "w1:p1", Kind: "claude", Status: "blocked"}}
	var mu sync.Mutex
	inventory := func() ([]adapter.Agent, error) { return agents, nil }
	ad := &fake.Adapter{
		AdapterName: "herdr",
		InventoryFunc: func() ([]adapter.Agent, error) {
			mu.Lock()
			defer mu.Unlock()
			return inventory()
		},
		PaneScreens: map[string]string{relayHandle: relayPermission},
	}
	setInventory := func(f func() ([]adapter.Agent, error)) {
		mu.Lock()
		inventory = f
		mu.Unlock()
	}
	d := &relayDecide{}
	r, stop := startRelay(t, ad, d)
	defer stop()

	r.tickN(1)
	r.advance(time.Minute)
	r.tick()
	waitFor(t, func() bool { return d.askedCount() == 1 })

	// A machine does not answer: the pane is missing from the list, which
	// does not mean it is gone, however many times it happens.
	setInventory(func() ([]adapter.Agent, error) {
		return nil, &adapter.InventoryWarning{Lines: []string{"machine m2 unreachable: host unreachable"}}
	})
	r.tickN(4)
	if n := d.count(&d.done); n != 0 {
		t.Fatalf("closed the item %d times while a machine did not answer", n)
	}

	// The inventory is whole again and the pane is not in it: it is gone.
	setInventory(func() ([]adapter.Agent, error) { return []adapter.Agent{}, nil })
	r.tickN(2)
	waitFor(t, func() bool { return d.count(&d.done) == 1 })
}
