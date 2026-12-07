package daemonrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/dialogrelay"
	"github.com/chorong-sh/chorong/decide"
)

const (
	e2eHandle = "w1:p1"
	e2eRule   = "────────────────────────────────"
	e2eIdle   = "⏺ Done.\n" + e2eRule + "\n❯ \n" + e2eRule + "\n  [Opus] repo\n"
)

// e2eDialog is a Claude Code permission prompt for a command of 30 lines.
func e2eDialog(first string) string {
	lines := []string{first}
	for i := 2; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("echo step %d", i))
	}
	command := strings.Join(lines, "\n   ")
	return "⏺ Bash(" + first + ")\n" + e2eRule + "\n Bash command\n\n   " + command + "\n\n Do you want to proceed?\n" +
		" ❯ 1. Yes\n   2. Yes, and don't ask again for echo commands\n   3. No\n\n Esc to cancel · Tab to amend\n"
}

// screenPanes is one pane whose screen a test sets.
type screenPanes struct {
	screen   string
	pressErr error
	pressed  []string
}

func (p *screenPanes) List(context.Context) ([]dialogrelay.Pane, bool, error) {
	return []dialogrelay.Pane{{Handle: e2eHandle, Name: "dev/one", Kind: "claude"}}, false, nil
}

func (p *screenPanes) Read(context.Context, string) (string, error) { return p.screen, nil }

func (p *screenPanes) Press(_ context.Context, handle, key string) error {
	if p.pressErr != nil {
		return p.pressErr
	}
	p.pressed = append(p.pressed, handle+":"+key)
	return nil
}

// buildDecide builds the decide command of this repository, run from dir (the
// test's own directory when dir is empty), and returns its path.
func buildDecide(t *testing.T, dir string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds decide")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go is not on PATH, so decide cannot be built")
	}
	mod := exec.Command(goBin, "env", "GOMOD") //nolint:gosec // G204: fixed arguments
	mod.Dir = dir
	if out, err := mod.Output(); err != nil || strings.TrimSpace(string(out)) == "" || strings.TrimSpace(string(out)) == os.DevNull {
		t.Skip("there is no go.mod above the test's directory, so decide cannot be built")
	}
	bin := filepath.Join(t.TempDir(), "decide")
	build := exec.Command(goBin, "build", "-o", bin, "github.com/chorong-sh/chorong/decide/cmd/decide") //nolint:gosec // G204: fixed arguments
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build decide: %v\n%s", err, out)
	}
	return bin
}

// TestBuildDecideSkipsWithoutAGoMod is a Bazel test sandbox: go is on PATH but
// the module is not there. The real-decide test must skip, not fail.
func TestBuildDecideSkipsWithoutAGoMod(t *testing.T) {
	var sub *testing.T
	t.Run("no go.mod", func(st *testing.T) {
		sub = st
		buildDecide(st, t.TempDir())
	})
	if !sub.Skipped() {
		t.Fatal("buildDecide did not skip in a directory with no go.mod")
	}
}

// TestDialogRelayThroughTheRealDecide runs the relay against the decide
// command built from this repository, in a ledger of its own. A fake decide
// accepts whatever the relay says; this one has the flags and the inbox shape
// checks that a person's inbox has. It needs a Go toolchain and this
// repository's go.mod to build decide, so it is skipped where there is none.
func TestDialogRelayThroughTheRealDecide(t *testing.T) {
	bin := buildDecide(t, "")
	// The ledger, the config and PATH are the test's own: decide finds no
	// config that could run a notify command, and no herdr or agentbus.
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HERDR_PANE_ID", "")
	if err := os.Unsetenv("HERDR_PANE_ID"); err != nil {
		t.Fatal(err)
	}
	led, err := decide.Open(filepath.Join(state, "decide"))
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	panes := &screenPanes{screen: e2eDialog("rm -rf build")}
	now := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)
	newRouter := func() *dialogrelay.Router {
		return &dialogrelay.Router{
			Panes:   panes,
			Decider: dialogRelayDecider(func(string) (string, error) { return bin, nil }, runOutput),
			After:   time.Minute,
			Now:     func() time.Time { return now },
		}
	}
	tick := func(r *dialogrelay.Router, after time.Duration) {
		t.Helper()
		now = now.Add(after)
		if err := r.Tick(ctx); err != nil {
			t.Fatalf("Tick: %v", err)
		}
	}
	items := func() []decide.Item {
		t.Helper()
		got, err := led.List()
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// next shows a dialog, files it, and returns its item.
	r := newRouter()
	next := func(command string) decide.Item {
		t.Helper()
		before := len(items())
		panes.screen = e2eDialog(command)
		tick(r, 0)
		tick(r, time.Minute)
		got := items()
		if len(got) != before+1 {
			t.Fatalf("%d items after the wait, want %d", len(got), before+1)
		}
		return got[len(got)-1]
	}
	// settle shows a normal screen until the router lets go of the dialog.
	settle := func() {
		t.Helper()
		panes.screen = e2eIdle
		tick(r, 0)
		tick(r, 0)
	}
	answer := func(it decide.Item, key string) {
		t.Helper()
		if _, err := led.Answer(it.ID, key, decide.ViaUI); err != nil {
			t.Fatal(err)
		}
	}
	fetch := func(id string) decide.Item {
		t.Helper()
		got, err := led.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// A dialog of 30 lines is filed, and the answer is typed.
	it := next("rm -rf build")
	if !strings.Contains(it.Verbatim, "echo step 30") || !strings.Contains(it.Verbatim, "Do you want to proceed?") {
		t.Fatalf("verbatim = %q, want the whole dialog", it.Verbatim)
	}
	if keys := optionKeys(it); !slices.Equal(keys, []string{"1", "2", "3", "esc"}) {
		t.Fatalf("option keys = %q", keys)
	}
	answer(it, "1")
	tick(r, 15*time.Second)
	if !slices.Equal(panes.pressed, []string{e2eHandle + ":1"}) {
		t.Fatalf("pressed %q, want the answer typed once", panes.pressed)
	}
	if got := fetch(it.ID); !closed(got) || !strings.Contains(got.Outcome, "typed 1") {
		t.Fatalf("item = %s %q, want closed, typed 1", got.State, got.Outcome)
	}
	settle()

	// An answer that comes after the dialog changed is not typed.
	it = next("rm -rf dist")
	answer(it, "1")
	panes.screen = e2eIdle
	tick(r, 15*time.Second)
	if len(panes.pressed) != 1 {
		t.Fatalf("pressed %q, want nothing typed for a stale answer", panes.pressed)
	}
	if got := fetch(it.ID); !closed(got) || !strings.Contains(got.Outcome, "stale") {
		t.Fatalf("item = %s %q, want closed, stale", got.State, got.Outcome)
	}
	settle()

	// A key press that fails, with a long error, is reported in the thread.
	it = next("rm -rf cache")
	panes.pressErr = errors.New(strings.Repeat("herdr could not reach the pane, ", 20))
	answer(it, "2")
	tick(r, 15*time.Second)
	if got := fetch(it.ID); !closed(got) || !strings.Contains(got.Outcome, "could not type") {
		t.Fatalf("item = %s %q, want closed, could not type", got.State, got.Outcome)
	}
	panes.pressErr = nil
	settle()

	// A snoozed item is still the dialog's item after a restart.
	it = next("rm -rf tmp")
	if _, err := led.Snooze(it.ID, time.Now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	count := len(items())
	r = newRouter() // the daemon restarted
	tick(r, 0)
	tick(r, 10*time.Minute)
	if got := len(items()); got != count {
		t.Fatalf("%d items after a restart, want %d: the snoozed item was filed again", got, count)
	}
}

// closed is an item the relay is done with: decide keeps a done item unread
// until the person has seen it.
func closed(it decide.Item) bool {
	return it.State == decide.StateDone || it.State == decide.StateDoneUnread
}

func optionKeys(it decide.Item) []string {
	var keys []string
	for _, o := range it.Options {
		keys = append(keys, o.Key)
	}
	return keys
}
