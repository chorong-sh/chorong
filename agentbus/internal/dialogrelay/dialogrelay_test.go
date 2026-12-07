package dialogrelay

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/decide"
)

const (
	rule = "────────────────────────────────"
	// idle is a Claude Code screen with its normal input box.
	idle   = "⏺ Done.\n" + rule + "\n❯ \n" + rule + "\n  [Opus] repo\n"
	handle = "w1:p1"
)

func permission(command string) string {
	return "⏺ Bash(" + command + ")\n" + rule + "\n Bash command\n\n   " + command + "\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n\n Esc to cancel · Tab to amend\n"
}

type fakePanes struct {
	panes    []Pane
	partial  bool
	screens  map[string]string
	readErr  error
	pressErr error
	pressed  []string
}

func (p *fakePanes) List(context.Context) ([]Pane, bool, error) { return p.panes, p.partial, nil }

func (p *fakePanes) Read(_ context.Context, h string) (string, error) {
	if p.readErr != nil {
		return "", p.readErr
	}
	return p.screens[h], nil
}

func (p *fakePanes) Press(_ context.Context, h, key string) error {
	if p.pressErr != nil {
		return p.pressErr
	}
	p.pressed = append(p.pressed, h+":"+key)
	return nil
}

type fakeDecider struct {
	asks    []Ask
	askErr  error
	doneErr error
	items   map[string]*decide.Item
	replies map[string][]string
	done    map[string][]string
	filed   []Filed
}

func (d *fakeDecider) Ask(_ context.Context, a Ask) (string, error) {
	if d.askErr != nil {
		return "", d.askErr
	}
	id := fmt.Sprintf("X-%d", len(d.asks)+1)
	d.asks = append(d.asks, a)
	d.items[id] = &decide.Item{ID: id, State: decide.StateOpen}
	d.filed = append(d.filed, Filed{ID: id, Handle: a.Handle, Fingerprint: a.Fingerprint})
	return id, nil
}

func (d *fakeDecider) Show(_ context.Context, id string) (decide.Item, error) {
	return *d.items[id], nil
}

func (d *fakeDecider) Reply(_ context.Context, id, text string) error {
	d.replies[id] = append(d.replies[id], text)
	return nil
}

func (d *fakeDecider) Done(_ context.Context, id, outcome string) error {
	if d.doneErr != nil {
		return d.doneErr
	}
	d.done[id] = append(d.done[id], outcome)
	d.items[id].State = decide.StateDone
	d.filed = slices.DeleteFunc(d.filed, func(f Filed) bool { return f.ID == id })
	return nil
}

func (d *fakeDecider) Filed(context.Context) ([]Filed, error) { return d.filed, nil }

// answer is the person picking key in the inbox.
func (d *fakeDecider) answer(id, key, via, by string) {
	it := d.items[id]
	it.State = decide.StateAnswered
	it.Answer = &decide.Answer{Key: key, Value: key, AnsweredBy: by, Via: via}
}

type harness struct {
	t       *testing.T
	panes   *fakePanes
	decider *fakeDecider
	r       *Router
	now     time.Time
}

func newHarness(t *testing.T, screen string) *harness {
	t.Helper()
	h := &harness{
		t: t,
		panes: &fakePanes{
			panes:   []Pane{{Handle: handle, Name: "dev/one", Kind: "claude"}},
			screens: map[string]string{handle: screen},
		},
		decider: &fakeDecider{
			items:   map[string]*decide.Item{},
			replies: map[string][]string{},
			done:    map[string][]string{},
		},
		now: time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC),
	}
	h.r = h.newRouter()
	return h
}

func (h *harness) newRouter() *Router {
	return &Router{Panes: h.panes, Decider: h.decider, After: 2 * time.Minute, Now: func() time.Time { return h.now }}
}

// tick moves the clock on by d and runs the router once.
func (h *harness) tick(d time.Duration) error {
	h.now = h.now.Add(d)
	return h.r.Tick(context.Background())
}

func (h *harness) mustTick(d time.Duration) {
	h.t.Helper()
	if err := h.tick(d); err != nil {
		h.t.Fatalf("Tick: %v", err)
	}
}

// file runs the router until it has filed the dialog on screen.
func (h *harness) file() string {
	h.t.Helper()
	h.mustTick(0)
	h.mustTick(2 * time.Minute)
	if len(h.decider.asks) != 1 {
		h.t.Fatalf("filed %d items, want 1", len(h.decider.asks))
	}
	return "X-1"
}

func TestNothingIsFiledBeforeTheWait(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	h.mustTick(0)
	h.mustTick(119 * time.Second)
	if len(h.decider.asks) != 0 {
		t.Fatalf("filed after 1m59s: %+v", h.decider.asks)
	}
	h.mustTick(time.Second)
	if len(h.decider.asks) != 1 {
		t.Fatalf("filed %d items at 2m, want 1", len(h.decider.asks))
	}
	a := h.decider.asks[0]
	if a.Handle != handle || a.Owner != "dev/one" || a.Fingerprint == "" || len(a.Options) != 3 {
		t.Fatalf("Ask = %+v", a)
	}
	for _, want := range []string{"dev/one", "permission prompt", handle} {
		if !strings.Contains(a.Question, want) {
			t.Fatalf("Question = %q, want it to contain %q", a.Question, want)
		}
	}
}

func TestTheDialogGoesInTheVerbatimBlockInFull(t *testing.T) {
	h := newHarness(t, permission(longCommand("rm -rf build")))
	h.file()
	a := h.decider.asks[0]
	for _, want := range []string{"rm -rf build", "echo step 15", "echo step 30", "Do you want to proceed?", "1. Yes", "Esc to cancel"} {
		if !strings.Contains(a.Verbatim, want) {
			t.Fatalf("Verbatim = %q, want it to contain %q", a.Verbatim, want)
		}
	}
	if strings.Contains(a.Question, "echo step") {
		t.Fatalf("Question = %q, want a short note without the request", a.Question)
	}
}

func TestAListingThatMayMissAPaneDoesNotEndAWatch(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	id := h.file()
	// The pane's machine did not answer: the pane is not listed, and not gone.
	h.panes.panes, h.panes.partial = nil, true
	for range 4 {
		h.mustTick(15 * time.Second)
	}
	if len(h.decider.done[id]) != 0 {
		t.Fatalf("done = %q, want the item left open while the listing is partial", h.decider.done[id])
	}
	h.decider.answer(id, "1", decide.ViaUI, decide.Human)
	h.mustTick(15 * time.Second)
	if len(h.panes.pressed) != 0 || len(h.decider.done[id]) != 0 || len(h.decider.replies[id]) != 0 {
		t.Fatalf("pressed %q, replies %q, done %q; want the answer to wait for the pane", h.panes.pressed, h.decider.replies[id], h.decider.done[id])
	}
	// It is back, with the same dialog: the answer is typed.
	h.panes.panes, h.panes.partial = []Pane{{Handle: handle, Name: "dev/one", Kind: "claude"}}, false
	h.mustTick(15 * time.Second)
	if !slices.Equal(h.panes.pressed, []string{handle + ":1"}) {
		t.Fatalf("pressed %q, want the answer typed once the pane is listed again", h.panes.pressed)
	}
	// Whereas a complete listing without the pane means it is gone.
	h2 := newHarness(t, permission("rm -rf build"))
	id2 := h2.file()
	h2.panes.panes = nil
	h2.mustTick(15 * time.Second)
	h2.mustTick(15 * time.Second)
	if len(h2.decider.done[id2]) != 1 {
		t.Fatalf("done = %q, want the item closed when the pane is gone", h2.decider.done[id2])
	}
}

func TestOneItemForADialogHoweverLongItStaysOpen(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	for range 80 {
		h.mustTick(15 * time.Second)
	}
	if len(h.decider.asks) != 1 {
		t.Fatalf("filed %d items in 20 minutes, want 1", len(h.decider.asks))
	}
}

func TestAnswerIsTypedWhenTheSameDialogIsStillThere(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	id := h.file()
	h.decider.answer(id, "2", decide.ViaUI, decide.Human)
	h.mustTick(15 * time.Second)
	if !slices.Equal(h.panes.pressed, []string{handle + ":2"}) {
		t.Fatalf("pressed %q, want the key 2 once", h.panes.pressed)
	}
	if len(h.decider.replies[id]) != 1 || !strings.Contains(h.decider.replies[id][0], "typed 2") {
		t.Fatalf("replies = %q, want one that says typed 2", h.decider.replies[id])
	}
	if len(h.decider.done[id]) != 1 {
		t.Fatalf("done %d times, want 1", len(h.decider.done[id]))
	}
	h.mustTick(15 * time.Second)
	if len(h.panes.pressed) != 1 || len(h.decider.asks) != 1 {
		t.Fatalf("a later tick typed again or filed again: pressed %q, asks %d", h.panes.pressed, len(h.decider.asks))
	}
}

func TestStaleAnswerTypesNothing(t *testing.T) {
	tests := []struct{ name, screen string }{
		{"another dialog is on the pane", permission("rm -rf dist")},
		{"no dialog is on the pane", idle},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, permission("rm -rf build"))
			id := h.file()
			h.panes.screens[handle] = tt.screen
			h.decider.answer(id, "1", decide.ViaUI, decide.Human)
			h.mustTick(15 * time.Second)
			if len(h.panes.pressed) != 0 {
				t.Fatalf("typed %q into a pane whose dialog changed", h.panes.pressed)
			}
			if len(h.decider.replies[id]) != 1 || !strings.Contains(h.decider.replies[id][0], "nothing was typed") {
				t.Fatalf("replies = %q, want one that says nothing was typed", h.decider.replies[id])
			}
			if len(h.decider.done[id]) != 1 {
				t.Fatalf("done %d times, want 1", len(h.decider.done[id]))
			}
		})
	}
}

func TestOnlyTheInboxAnswersAreTyped(t *testing.T) {
	tests := []struct{ name, via, by string }{
		{"the person on the command line", decide.ViaCLI, decide.Human},
		{"an agent", decide.ViaUI, "dev/two"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, permission("rm -rf build"))
			id := h.file()
			h.decider.answer(id, "1", tt.via, tt.by)
			h.mustTick(15 * time.Second)
			if len(h.panes.pressed) != 0 || len(h.decider.replies[id]) != 0 || len(h.decider.done[id]) != 0 {
				t.Fatalf("acted on it: pressed %q, replies %q, done %q", h.panes.pressed, h.decider.replies[id], h.decider.done[id])
			}
			h.decider.answer(id, "1", decide.ViaUI, decide.Human)
			h.mustTick(15 * time.Second)
			if !slices.Equal(h.panes.pressed, []string{handle + ":1"}) {
				t.Fatalf("pressed %q after the inbox answer, want the key 1", h.panes.pressed)
			}
		})
	}
}

func TestAKeyThatIsNotAChoiceIsRefused(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	id := h.file()
	h.decider.answer(id, "9", decide.ViaUI, decide.Human)
	h.mustTick(15 * time.Second)
	if len(h.panes.pressed) != 0 {
		t.Fatalf("typed %q for a key the dialog does not offer", h.panes.pressed)
	}
	if len(h.decider.replies[id]) != 1 || !strings.Contains(h.decider.replies[id][0], "not a choice") {
		t.Fatalf("replies = %q, want one that says not a choice", h.decider.replies[id])
	}
	if len(h.decider.done[id]) != 1 {
		t.Fatalf("done %d times, want 1", len(h.decider.done[id]))
	}
}

func TestEscIsTypedAsEsc(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	id := h.file()
	h.decider.answer(id, "esc", decide.ViaUI, decide.Human)
	h.mustTick(15 * time.Second)
	if !slices.Equal(h.panes.pressed, []string{handle + ":esc"}) {
		t.Fatalf("pressed %q, want esc", h.panes.pressed)
	}
}

func TestADialogThatClosesByItselfClosesItsItem(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	id := h.file()
	h.panes.screens[handle] = idle
	h.mustTick(15 * time.Second)
	if len(h.decider.done[id]) != 0 {
		t.Fatal("closed the item after one read without the dialog, which may be a half-drawn screen")
	}
	h.mustTick(15 * time.Second)
	if len(h.decider.done[id]) != 1 || !strings.Contains(h.decider.done[id][0], "closed in the pane") {
		t.Fatalf("done = %q, want one that says closed in the pane", h.decider.done[id])
	}
	if len(h.panes.pressed) != 0 {
		t.Fatalf("typed %q", h.panes.pressed)
	}
	// The same dialog again is a new dialog: it waits, then gets its own item.
	h.panes.screens[handle] = permission("rm -rf build")
	h.mustTick(15 * time.Second)
	h.mustTick(2 * time.Minute)
	if len(h.decider.asks) != 2 {
		t.Fatalf("filed %d items, want a second one for the new dialog", len(h.decider.asks))
	}
}

func TestOneMissedReadDoesNotRestartTheWait(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	h.mustTick(0)
	h.panes.screens[handle] = idle
	h.mustTick(time.Minute)
	h.panes.screens[handle] = permission("rm -rf build")
	h.mustTick(time.Minute)
	if len(h.decider.asks) != 1 {
		t.Fatalf("filed %d items at 2m, want 1: the wait started at the first read", len(h.decider.asks))
	}
}

func TestAChangedDialogClosesTheOldItemAndWaitsAgain(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	id := h.file()
	h.panes.screens[handle] = permission("rm -rf dist")
	h.mustTick(15 * time.Second)
	if len(h.decider.done[id]) != 1 || !strings.Contains(h.decider.done[id][0], "closed in the pane") {
		t.Fatalf("done = %q, want the old item closed", h.decider.done[id])
	}
	h.mustTick(119 * time.Second)
	if len(h.decider.asks) != 1 {
		t.Fatalf("filed the new dialog after under 2m")
	}
	h.mustTick(time.Second)
	if len(h.decider.asks) != 2 {
		t.Fatalf("filed %d items, want the new dialog filed at 2m", len(h.decider.asks))
	}
}

func TestARestartDoesNotFileTheSameDialogTwice(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	id := h.file()
	h.r = h.newRouter() // the daemon restarted
	h.mustTick(0)
	h.mustTick(10 * time.Minute)
	if len(h.decider.asks) != 1 {
		t.Fatalf("filed %d items after a restart, want still 1", len(h.decider.asks))
	}
	h.decider.answer(id, "1", decide.ViaUI, decide.Human)
	h.mustTick(15 * time.Second)
	if !slices.Equal(h.panes.pressed, []string{handle + ":1"}) {
		t.Fatalf("pressed %q, want the answer typed by the new router", h.panes.pressed)
	}
}

func TestAWithdrawnItemIsNotFiledAgain(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	id := h.file()
	h.decider.items[id].State = decide.StateWithdrawn
	for range 40 {
		h.mustTick(15 * time.Second)
	}
	if len(h.decider.asks) != 1 || len(h.panes.pressed) != 0 {
		t.Fatalf("asks %d, pressed %q; want nothing more for a dialog whose item was withdrawn", len(h.decider.asks), h.panes.pressed)
	}
}

func TestOnlyClaudeMenusAreFiled(t *testing.T) {
	tests := []struct{ name, kind, screen string }{
		{"another kind of agent", "agy", permission("rm -rf build")},
		{"a dialog with no numbered choices", "claude", "Do you want to proceed?\n\n Esc to cancel · Tab to amend\n"},
		{"no dialog", "claude", idle},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, tt.screen)
			h.panes.panes[0].Kind = tt.kind
			h.mustTick(0)
			h.mustTick(10 * time.Minute)
			if len(h.decider.asks) != 0 {
				t.Fatalf("filed %+v", h.decider.asks)
			}
		})
	}
}

func TestATypingFailureIsReportedAndNotRetried(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	id := h.file()
	h.panes.pressErr = errors.New("herdr: pane gone")
	h.decider.answer(id, "1", decide.ViaUI, decide.Human)
	h.mustTick(15 * time.Second)
	if len(h.decider.replies[id]) != 1 || !strings.Contains(h.decider.replies[id][0], "could not type") {
		t.Fatalf("replies = %q, want one that says could not type", h.decider.replies[id])
	}
	if len(h.decider.done[id]) != 1 {
		t.Fatalf("done %d times, want 1", len(h.decider.done[id]))
	}
	h.panes.pressErr = nil
	h.mustTick(15 * time.Second)
	if len(h.panes.pressed) != 0 {
		t.Fatalf("typed %q on a retry", h.panes.pressed)
	}
}

func TestAnItemThatCannotBeClosedIsClosedOnALaterTick(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	id := h.file()
	h.panes.screens[handle] = idle
	h.decider.doneErr = errors.New("decide: timeout")
	h.mustTick(15 * time.Second)
	if err := h.tick(15 * time.Second); err == nil {
		t.Fatal("Tick = nil, want the error of the close that failed")
	}
	h.decider.doneErr = nil
	h.mustTick(15 * time.Second)
	if len(h.decider.done[id]) != 1 {
		t.Fatalf("done %d times, want the close retried once decide is back", len(h.decider.done[id]))
	}
	h.mustTick(15 * time.Second)
	if len(h.decider.done[id]) != 1 {
		t.Fatalf("done %d times, want the close not repeated", len(h.decider.done[id]))
	}
}

func TestAnAnswerIsTypedOnceEvenIfTheItemCannotBeClosed(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	id := h.file()
	h.decider.answer(id, "1", decide.ViaUI, decide.Human)
	h.decider.doneErr = errors.New("decide: timeout")
	if err := h.tick(15 * time.Second); err == nil {
		t.Fatal("Tick = nil, want the error of the close that failed")
	}
	if err := h.tick(15 * time.Second); err == nil {
		t.Fatal("Tick = nil, want the close tried again")
	}
	h.decider.doneErr = nil
	h.mustTick(15 * time.Second)
	if !slices.Equal(h.panes.pressed, []string{handle + ":1"}) {
		t.Fatalf("pressed %q, want the key 1 once", h.panes.pressed)
	}
	if len(h.decider.done[id]) != 1 || len(h.decider.replies[id]) != 1 {
		t.Fatalf("done %d times, replies %q; want the item closed once and one reply", len(h.decider.done[id]), h.decider.replies[id])
	}
}

// inboxShape is the shape decide checks a message against, with its default limits.
var inboxShape = decide.ShapeLimits{MaxLineLength: 160, MaxFirstLineLength: 100, MaxParagraphLines: 3, MaxMessageChars: 1200}

func TestEveryTextTheRouterSendsFitsTheInboxShape(t *testing.T) {
	check := func(what, text string) {
		t.Helper()
		if err := decide.CheckShape(text, inboxShape); err != nil {
			t.Errorf("%s fails the inbox shape check: %v\n%q", what, err, text)
		}
	}
	long := strings.Repeat("the pane did not answer ", 20)
	dialog := permission(longCommand("rm -rf build"))
	for _, tt := range []struct {
		name  string
		after string // the screen when the answer comes in
		key   string
		press error
	}{
		{"typed", dialog, "1", nil},
		{"stale", idle, "1", nil},
		{"not a choice", dialog, "9", nil},
		{"typing failed", dialog, "1", errors.New(long)},
	} {
		h := newHarness(t, dialog)
		id := h.file()
		check("the question", h.decider.asks[0].Question)
		h.panes.screens[handle] = tt.after
		h.panes.pressErr = tt.press
		h.decider.answer(id, tt.key, decide.ViaUI, decide.Human)
		h.mustTick(15 * time.Second)
		for _, text := range h.decider.replies[id] {
			check(tt.name+" reply", text)
		}
		for _, text := range h.decider.done[id] {
			check(tt.name+" outcome", text)
		}
		if len(h.decider.replies[id]) == 0 {
			t.Errorf("%s: no reply was sent", tt.name)
		}
	}
}

// longCommand is a command of 30 lines.
func longCommand(first string) string {
	lines := []string{first}
	for i := 2; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("echo step %d", i))
	}
	return strings.Join(lines, "\n   ")
}

func TestAFailedAskIsTriedAgainNextTick(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	h.mustTick(0)
	h.decider.askErr = errors.New("decide: down")
	if err := h.tick(2 * time.Minute); err == nil {
		t.Fatal("Tick = nil, want the ask error")
	}
	h.decider.askErr = nil
	h.mustTick(15 * time.Second)
	if len(h.decider.asks) != 1 {
		t.Fatalf("filed %d items, want 1 once decide is back", len(h.decider.asks))
	}
}

func TestAReadErrorIsLoggedOnceUntilItChanges(t *testing.T) {
	h := newHarness(t, idle)
	var logs []string
	h.r.Log = func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	h.panes.readErr = errors.New("handle is missing a session or pane")
	for range 5 {
		h.mustTick(30 * time.Second)
	}
	if len(logs) != 1 {
		t.Fatalf("logged %d times for the same read error on 5 ticks, want 1: %q", len(logs), logs)
	}
	h.panes.readErr = errors.New("herdr: timeout")
	h.mustTick(30 * time.Second)
	if len(logs) != 2 {
		t.Fatalf("logged %d times after the error changed, want 2: %q", len(logs), logs)
	}
	h.panes.readErr = nil
	h.mustTick(30 * time.Second)
	h.panes.readErr = errors.New("herdr: timeout")
	h.mustTick(30 * time.Second)
	if len(logs) != 3 {
		t.Fatalf("logged %d times when the error came back after a read worked, want 3: %q", len(logs), logs)
	}
}

func TestAFailedReadKeepsTheWait(t *testing.T) {
	h := newHarness(t, permission("rm -rf build"))
	h.mustTick(0)
	h.panes.readErr = errors.New("herdr: timeout")
	h.mustTick(time.Minute)
	h.panes.readErr = nil
	h.mustTick(time.Minute)
	if len(h.decider.asks) != 1 {
		t.Fatalf("filed %d items at 2m, want 1: a failed read is not a closed dialog", len(h.decider.asks))
	}
}
