package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
)

// countChecks counts the lease-check calls that reach the daemon.
func (w *leaseWorld) countChecks() *atomic.Int32 {
	old := w.hooks.dialDaemon
	if old == nil {
		old = dialDaemon
	}
	var n atomic.Int32
	w.hooks.dialDaemon = func(ctx context.Context, socket string, req daemon.Request) (daemon.Response, error) {
		if req.Op == "lease-check" {
			n.Add(1)
		}
		return old(ctx, socket, req)
	}
	return &n
}

// hook runs agentbus lease hook as pane for one tool call made in cwd.
// It returns the permission decision ("" when the hook printed none),
// its reason, and stderr.
func (w *leaseWorld) hook(t *testing.T, env []string, tool string, input map[string]any, cwd string) (string, string, string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"session_id":      "sess-1",
		"hook_event_name": "PreToolUse",
		"cwd":             cwd,
		"tool_name":       tool,
		"tool_input":      input,
	})
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCmdInCtx(withCmdHooks(context.Background(), w.hooks), []string{"lease", "hook"}, env, strings.NewReader(string(raw)))
	if code != 0 {
		t.Fatalf("lease hook = %d\nstdout %s\nstderr %s", code, stdout, stderr)
	}
	if stdout == "" {
		return "", "", stderr
	}
	var out struct {
		HookSpecificOutput struct {
			HookEventName            string `json:"hookEventName"`
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("hook stdout %q: %v", stdout, err)
	}
	if out.HookSpecificOutput.HookEventName != "PreToolUse" {
		t.Fatalf("hook stdout = %s", stdout)
	}
	return out.HookSpecificOutput.PermissionDecision, out.HookSpecificOutput.PermissionDecisionReason, stderr
}

func (w *leaseWorld) edit(t *testing.T, pane, path string) (string, string, string) {
	t.Helper()
	return w.hook(t, w.as(pane), "Edit", map[string]any{"file_path": path, "old_string": "a", "new_string": "b"}, w.repo)
}

func (w *leaseWorld) bash(t *testing.T, pane, command, cwd string) (string, string, string) {
	t.Helper()
	return w.hook(t, w.as(pane), "Bash", map[string]any{"command": command}, cwd)
}

func assertDenied(t *testing.T, what, decision, reason string) {
	t.Helper()
	if decision != "deny" || !strings.Contains(reason, "agentbus lease claim --for") {
		t.Fatalf("%s = %q %q, want deny with the claim hint", what, decision, reason)
	}
}

func assertAllowed(t *testing.T, what, decision, reason string) {
	t.Helper()
	if decision != "" {
		t.Fatalf("%s = %q %q, want allowed", what, decision, reason)
	}
}

func TestLeaseHookBlocksANonHolderEditAndAllowsTheHolder(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	file := filepath.Join(w.repo, "a.txt")

	decision, reason, _ := w.edit(t, "p2", file)
	assertDenied(t, "edit of a free checkout", decision, reason)

	w.mustLease(t, "p1", "claim", "--for", "40m")
	decision, reason, _ = w.edit(t, "p2", file)
	assertDenied(t, "non-holder edit", decision, reason)
	if !strings.Contains(reason, "held by "+leaseAlice) {
		t.Fatalf("reason = %q", reason)
	}
	for _, tool := range []struct {
		name  string
		input map[string]any
	}{
		{"Write", map[string]any{"file_path": filepath.Join(w.repo, "new.txt"), "content": "x"}},
		{"MultiEdit", map[string]any{"file_path": "a.txt", "edits": []any{}}},
		{"NotebookEdit", map[string]any{"notebook_path": filepath.Join(w.repo, "n.ipynb"), "new_source": "x"}},
	} {
		decision, reason, _ := w.hook(t, w.as("p2"), tool.name, tool.input, w.repo)
		assertDenied(t, "non-holder "+tool.name, decision, reason)
	}

	decision, reason, stderr := w.edit(t, "p1", file)
	assertAllowed(t, "holder edit", decision, reason)
	if stderr != "" {
		t.Fatalf("holder edit stderr = %q", stderr)
	}
}

func TestLeaseHookBlocksTheAdopterUntilAdopt(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	w.noProcs()
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.dirty(t)
	w.mustLease(t, "p1", "claim", "--for", "40m")
	decision, reason, _ := w.edit(t, "p1", filepath.Join(w.repo, "a.txt"))
	if decision != "deny" || !strings.Contains(reason, "agentbus lease adopt") {
		t.Fatalf("adopter edit before adopt = %q %q", decision, reason)
	}
	w.mustLease(t, "p1", "adopt")
	decision, reason, _ = w.edit(t, "p1", filepath.Join(w.repo, "a.txt"))
	assertAllowed(t, "adopter edit after adopt", decision, reason)
}

func TestLeaseHookNeedsAdoptAllowsWorktreeAddCdAndHeredoc(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	w.noProcs()
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.dirty(t)
	w.mustLease(t, "p1", "claim", "--for", "40m")
	outside := t.TempDir()
	cloneDir := filepath.Join(outside, "clone")

	calls := w.countChecks()
	for _, cmd := range []string{
		"git worktree add " + filepath.Join(outside, "wt"),
		"git worktree add ../elsewhere",
		"git worktree add -b feat ../elsewhere",
		"git worktree remove " + filepath.Join(outside, "wt"),
		"git worktree remove ../elsewhere",
		"git worktree remove -f ../elsewhere",
		"git worktree remove --force " + filepath.Join(outside, "wt"),
		"git -C " + w.repo + " worktree remove ../elsewhere",
		"git worktree prune",
		"git worktree prune -v",
		"git clone --shared " + w.repo + " " + cloneDir,
		"cd " + outside + " && git clone --shared " + w.repo + " " + cloneDir + " && cd " + cloneDir + " && git checkout main",
		"(cd " + outside + " && git checkout main)",
		"cat > notes.txt <<'EOF'\ngit checkout main\nEOF\n",
	} {
		decision, reason, _ := w.bash(t, "p1", cmd, w.repo)
		assertAllowed(t, cmd, decision, reason)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("allowed commands made %d daemon calls", n)
	}

	for _, cmd := range []string{
		"git worktree add sub/wt",
		"git worktree add -f ../elsewhere",
		"git worktree add --force ../elsewhere",
		"git worktree add -B main ../elsewhere",
		"git worktree remove sub/wt",
		"git worktree remove wt",
		"git worktree remove .",
		"git worktree remove " + w.repo,
		"git worktree remove $WT",
		"git worktree remove --unknown ../elsewhere",
		"git worktree remove ../elsewhere ../other",
		"git worktree move ../elsewhere ../other",
		"git worktree lock ../elsewhere",
		"git worktree unlock ../elsewhere",
		"git worktree repair",
		"git worktree",
		"cd " + outside + "; git checkout main",
		"cd " + outside + " | true && git checkout main",
		"cat > notes.txt <<'EOF'\nhello\nEOF\ngit checkout main",
	} {
		decision, reason, _ := w.bash(t, "p1", cmd, w.repo)
		if decision != "deny" || !strings.Contains(reason, "agentbus lease adopt") {
			t.Fatalf("%q = %q %q, want deny with adopt hint", cmd, decision, reason)
		}
	}
}

func TestLeaseHookWorktreeRemoveAndPrune(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	outside := t.TempDir()
	calls := w.countChecks()

	for _, tc := range []struct{ command, cwd string }{
		{"git worktree remove ../elsewhere", w.repo},
		{"git worktree remove -f " + filepath.Join(outside, "wt"), w.repo},
		{"git worktree remove --force ../elsewhere", w.repo},
		{"git -C " + w.repo + " worktree remove ../elsewhere", outside},
		{"git worktree prune", w.repo},
		{"git -C " + w.repo + " worktree prune --expire now", outside},
	} {
		decision, reason, _ := w.bash(t, "p2", tc.command, tc.cwd)
		assertAllowed(t, tc.command, decision, reason)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("outside worktree remove and prune made %d daemon calls", n)
	}

	for _, tc := range []struct{ command, cwd string }{
		{"git worktree remove sub/wt", w.repo},
		{"git worktree remove wt", w.repo},
		{"git worktree remove .", w.repo},
		{"git worktree remove " + w.repo, outside},
		{"git -C " + w.repo + " worktree remove sub/wt", outside},
		{"git worktree remove $WT", w.repo},
		{"git -C " + w.repo + " worktree remove $WT", outside},
		{"git worktree move ../elsewhere ../other", w.repo},
		{"git worktree lock ../elsewhere", w.repo},
		{"git worktree unlock ../elsewhere", w.repo},
		{"git worktree repair", w.repo},
		{"git worktree", w.repo},
	} {
		decision, reason, _ := w.bash(t, "p2", tc.command, tc.cwd)
		assertDenied(t, tc.command, decision, reason)
	}
}

func TestLeaseHookEditOutsideGuardedCheckoutsMakesNoDaemonCall(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	calls := w.countChecks()
	outside := t.TempDir()
	decision, reason, stderr := w.hook(t, w.as("p2"), "Edit", map[string]any{"file_path": filepath.Join(outside, "f.go")}, outside)
	assertAllowed(t, "unguarded edit", decision, reason)
	decision, reason, _ = w.hook(t, w.as("p2"), "Write", map[string]any{"file_path": "rel.go"}, outside)
	assertAllowed(t, "unguarded relative write", decision, reason)
	decision, reason, _ = w.hook(t, w.as("p2"), "Read", map[string]any{"file_path": filepath.Join(w.repo, "a.txt")}, w.repo)
	assertAllowed(t, "read in the checkout", decision, reason)
	if n := calls.Load(); n != 0 || stderr != "" {
		t.Fatalf("daemon calls = %d, stderr %q", n, stderr)
	}
}

func TestLeaseHookBash(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	calls := w.countChecks()
	elsewhere := t.TempDir()

	for _, command := range []string{"git status", "git log --oneline", "ls && git diff", "make test"} {
		decision, reason, _ := w.bash(t, "p2", command, w.repo)
		assertAllowed(t, command, decision, reason)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("read-only commands made %d daemon calls", n)
	}
	for _, tc := range []struct{ command, cwd string }{
		{"git commit -m x", w.repo},
		{"cd " + w.repo + " && git rebase main", elsewhere},
		{"git -C " + w.repo + " reset --hard", elsewhere},
	} {
		decision, reason, _ := w.bash(t, "p2", tc.command, tc.cwd)
		assertDenied(t, tc.command, decision, reason)
	}
	decision, reason, _ := w.bash(t, "p1", "git commit -m x", w.repo)
	assertAllowed(t, "holder commit", decision, reason)
	decision, reason, _ = w.bash(t, "p2", "git commit -m x", elsewhere)
	assertAllowed(t, "commit outside the checkout", decision, reason)
}

func TestLeaseHookUnresolvedCDAndHomeTarget(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	elsewhere := t.TempDir()

	// Unresolvable variable target falls back to cwd and explains why.
	decision, reason, _ := w.bash(t, "p2", "S=/tmp/x; cd $S && git commit -m msg", w.repo)
	assertDenied(t, "cd $S", decision, reason)
	wantNote := "cd target $S is not resolvable; counted in " + w.repo + "; use a literal path"
	if !strings.Contains(reason, wantNote) {
		t.Fatalf("cd $S reason = %q, want %q", reason, wantNote)
	}

	// pushd with an unresolvable variable target names pushd and the target.
	decision, reason, _ = w.bash(t, "p2", "pushd $S && git commit -m msg", w.repo)
	assertDenied(t, "pushd $S", decision, reason)
	wantPushd := "pushd target $S is not resolvable; counted in " + w.repo + "; use a literal path"
	if !strings.Contains(reason, wantPushd) {
		t.Fatalf("pushd $S reason = %q, want %q", reason, wantPushd)
	}

	// Literal $HOME/... and ${HOME}/... outside the guarded checkout resolve statically and are allowed.
	calls := w.countChecks()
	for _, cmd := range []string{
		`cd "$HOME/x" && git commit -m msg`,
		`cd "${HOME}/x" && git commit -m msg`,
		`cd ~/x && git commit -m msg`,
		`cd "$HOME" && git commit -m msg`,
	} {
		decision, reason, _ = w.bash(t, "p2", cmd, w.repo)
		assertAllowed(t, cmd, decision, reason)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("$HOME outside-checkout commands made %d daemon calls", n)
	}

	// Literal $HOME/... pointing INTO the guarded checkout is resolved and denied without an unresolved note.
	homeParent := append([]string{"HOME=" + filepath.Dir(w.repo)}, w.as("p2")...)
	inHomeCmd := `cd "$HOME/` + filepath.Base(w.repo) + `" && git commit -m msg`
	decision, reason, _ = w.hook(t, homeParent, "Bash", map[string]any{"command": inHomeCmd}, elsewhere)
	assertDenied(t, "cd $HOME/<repo>", decision, reason)
	if strings.Contains(reason, "not resolvable") {
		t.Fatalf("cd $HOME/<repo> reason = %q, should not say not resolvable", reason)
	}

	// $HOME/... with an additional variable or unset HOME is not resolvable.
	decision, reason, _ = w.bash(t, "p2", `cd "$HOME/$SUB" && git commit -m msg`, w.repo)
	assertDenied(t, "cd $HOME/$SUB", decision, reason)
	if want := "cd target $HOME/$SUB is not resolvable; counted in " + w.repo + "; use a literal path"; !strings.Contains(reason, want) {
		t.Fatalf("cd $HOME/$SUB reason = %q, want %q", reason, want)
	}
	noHome := append([]string{"HOME="}, w.as("p2")...)
	decision, reason, _ = w.hook(t, noHome, "Bash", map[string]any{"command": `cd "$HOME/x" && git commit -m msg`}, w.repo)
	assertDenied(t, "cd $HOME/x without HOME", decision, reason)
	if want := "cd target $HOME/x is not resolvable; counted in " + w.repo + "; use a literal path"; !strings.Contains(reason, want) {
		t.Fatalf("cd $HOME/x without HOME reason = %q, want %q", reason, want)
	}

	// Literal cd with ; and explicit git -C do not emit an unresolved-cd note.
	decision, reason, _ = w.bash(t, "p2", "cd "+elsewhere+"; git commit -m msg", w.repo)
	assertDenied(t, "cd literal;", decision, reason)
	if strings.Contains(reason, "not resolvable") {
		t.Fatalf("cd literal; reason = %q, should not say not resolvable", reason)
	}
	decision, reason, _ = w.bash(t, "p2", "cd $S && git -C "+w.repo+" commit -m msg", elsewhere)
	assertDenied(t, "cd $S && git -C <repo>", decision, reason)
	if strings.Contains(reason, "not resolvable") {
		t.Fatalf("cd $S && git -C <repo> reason = %q, should not say not resolvable", reason)
	}

	// Antigravity run_command gets the same behavior.
	decision, reason, _ = w.agyHook(t, w.as("p2"), "run_command", map[string]any{"CommandLine": "cd $S && git commit -m msg"}, w.repo)
	assertDenied(t, "agy cd $S", decision, reason)
	if !strings.Contains(reason, wantNote) {
		t.Fatalf("agy cd $S reason = %q, want %q", reason, wantNote)
	}
	decision, reason, _ = w.agyHook(t, w.as("p2"), "run_command", map[string]any{"CommandLine": `cd "$HOME/x" && git commit -m msg`}, w.repo)
	assertAllowed(t, "agy cd $HOME/x", decision, reason)
}

func TestLeaseHookFailsOpenWhenTheDaemonIsDown(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	decision, reason, stderr := w.edit(t, "p2", filepath.Join(w.repo, "a.txt"))
	assertAllowed(t, "edit with the daemon down", decision, reason)
	if !strings.Contains(stderr, "agentbus lease hook:") || !strings.Contains(stderr, "allowing") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestLeaseHookFailsOpenAtTheTimeout(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	w.hooks.leaseHookTimeout = 50 * time.Millisecond
	w.hooks.dialDaemon = func(ctx context.Context, _ string, _ daemon.Request) (daemon.Response, error) {
		<-ctx.Done()
		return daemon.Response{}, errors.New("read response: i/o timeout")
	}
	start := time.Now()
	decision, reason, stderr := w.edit(t, "p2", filepath.Join(w.repo, "a.txt"))
	assertAllowed(t, "edit with a slow daemon", decision, reason)
	if time.Since(start) > 2*time.Second || !strings.Contains(stderr, "allowing") {
		t.Fatalf("took %s, stderr %q", time.Since(start), stderr)
	}
}

func TestLeaseHookFailsOpenInHubModeWithoutMachine(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	calls := w.countChecks()
	env := append(w.as("p2"), hubEnv+"=me@hub")
	decision, reason, stderr := w.hook(t, env, "Edit", map[string]any{"file_path": filepath.Join(w.repo, "a.txt")}, w.repo)
	assertAllowed(t, "hub-mode edit", decision, reason)
	if !strings.Contains(stderr, "hub mode needs machine") || calls.Load() != 0 {
		t.Fatalf("stderr = %q, daemon calls %d", stderr, calls.Load())
	}
}

func TestLeaseHookCachesTheHolderUntilRelease(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	calls := w.countChecks()
	file := filepath.Join(w.repo, "a.txt")

	for i := range 3 {
		decision, reason, _ := w.edit(t, "p1", file)
		assertAllowed(t, "holder edit", decision, reason)
		if n := calls.Load(); n != 1 {
			t.Fatalf("after edit %d: daemon calls = %d, want 1", i+1, n)
		}
	}
	// Denials are never cached.
	for range 2 {
		decision, reason, _ := w.edit(t, "p2", file)
		assertDenied(t, "non-holder edit", decision, reason)
	}
	if n := calls.Load(); n != 3 {
		t.Fatalf("after denials: daemon calls = %d, want 3", n)
	}

	w.mustLease(t, "p1", "release")
	decision, reason, _ := w.edit(t, "p1", file)
	assertDenied(t, "edit after release", decision, reason)
	if n := calls.Load(); n != 4 {
		t.Fatalf("after release: daemon calls = %d, want 4", n)
	}
}

// hookDenials are the lease_hook_deny events the daemon whose state is
// in stateDir logged for key.
func hookDenials(t *testing.T, stateDir, key string) []eventlog.Event {
	t.Helper()
	lines, err := eventlog.Open(stateDir).Read(eventlog.Filter{Name: key, Event: eventlog.EventLeaseHookDeny})
	if err != nil {
		t.Fatal(err)
	}
	var out []eventlog.Event
	for _, line := range lines {
		ev, err := eventlog.Parse(line)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
	}
	return out
}

func TestLeaseHookSendsTheToolAndTarget(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	var got []lease.Args
	w.hooks.dialDaemon = func(_ context.Context, _ string, req daemon.Request) (daemon.Response, error) {
		got = append(got, *req.Lease)
		return daemon.Response{OK: true, Lease: &lease.Reply{Result: lease.ResultDenied, Lease: &lease.Status{Checkout: req.Lease.Checkout, State: lease.StateFree}}}, nil
	}
	decision, reason, _ := w.edit(t, "p2", filepath.Join(w.repo, "sub", "b.txt"))
	assertDenied(t, "edit", decision, reason)
	decision, reason, _ = w.bash(t, "p2", "git -C "+w.repo+" switch -c x", t.TempDir())
	assertDenied(t, "git switch", decision, reason)
	want := []lease.Args{
		{Checkout: "local:" + w.repo, Hook: true, Tool: "Edit", Target: filepath.Join("sub", "b.txt")},
		{Checkout: "local:" + w.repo, Hook: true, Tool: "Bash", Target: "git switch"},
	}
	if len(got) != len(want) {
		t.Fatalf("requests = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Checkout != want[i].Checkout || got[i].Hook != want[i].Hook || got[i].Tool != want[i].Tool || got[i].Target != want[i].Target {
			t.Errorf("request %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestLeaseHookDenialIsLoggedOnce(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	key := "local:" + w.repo

	decision, reason, _ := w.edit(t, "p2", filepath.Join(w.repo, "a.txt"))
	assertDenied(t, "non-holder edit", decision, reason)
	evs := hookDenials(t, w.dirs.StateDir, key)
	if len(evs) != 1 {
		t.Fatalf("lease_hook_deny events = %+v, want one", evs)
	}
	if evs[0].Actor != leaseBob {
		t.Fatalf("event = %+v", evs[0])
	}
	for _, want := range []string{"tool Edit", "target a.txt", "holder " + leaseAlice, "state held"} {
		if !strings.Contains(evs[0].Detail, want) {
			t.Errorf("detail %q lacks %q", evs[0].Detail, want)
		}
	}

	decision, reason, _ = w.edit(t, "p1", filepath.Join(w.repo, "a.txt"))
	assertAllowed(t, "holder edit", decision, reason)
	if code, _, _ := w.lease(t, "p2", "check"); code == 0 {
		t.Fatal("bob's lease check passed")
	}
	if evs := hookDenials(t, w.dirs.StateDir, key); len(evs) != 1 {
		t.Fatalf("after an allow and a plain check: lease_hook_deny events = %+v, want one", evs)
	}
}

func TestLeaseInstallHookWithoutWritePrintsOnly(t *testing.T) {
	noDaemon(t)
	home := t.TempDir()
	env := []string{"HOME=" + home}
	code, stdout, stderr := runCmd([]string{"lease", "install-hook"}, env)
	if code != 0 {
		t.Fatalf("install-hook = %d\nstdout %s\nstderr %s", code, stdout, stderr)
	}
	for _, want := range []string{leaseHookScriptName, "agentbus lease hook", `"matcher": "` + leaseHookMatcher + `"`, "--write"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout is missing %q:\n%s", want, stdout)
		}
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("install-hook wrote %v under HOME", entries)
	}
}

func TestLeaseInstallHookWriteMergesUserSettings(t *testing.T) {
	noDaemon(t)
	home := t.TempDir()
	project := t.TempDir()
	projSettings := []byte("{\"theme\":\"project\"}\n")
	writeFile(t, filepath.Join(project, ".claude", "settings.json"), projSettings)
	writeFile(t, filepath.Join(home, ".claude", "settings.json"), []byte(`{
  "theme": "dim",
  "hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "/tmp/other"}]}]}
}
`))
	t.Chdir(project)
	env := []string{"HOME=" + home}
	for range 2 {
		code, stdout, stderr := runCmd([]string{"lease", "install-hook", "--write"}, env)
		if code != 0 {
			t.Fatalf("install-hook --write = %d\nstdout %s\nstderr %s", code, stdout, stderr)
		}
	}
	script := filepath.Join(home, ".claude", "hooks", leaseHookScriptName)
	assertMode(t, script, 0o755)
	body, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "command -v agentbus") || !strings.Contains(string(body), "agentbus lease hook") {
		t.Fatalf("script = %q", body)
	}
	assertBytes(t, filepath.Join(project, ".claude", "settings.json"), projSettings)
	doc := readJSON(t, filepath.Join(home, ".claude", "settings.json"))
	if doc["theme"] != "dim" || !hasBashHook(t, doc) || countMatchers(t, doc, leaseHookMatcher) != 1 {
		t.Fatalf("settings = %#v", doc)
	}
}

func (w *leaseWorld) agyHook(t *testing.T, env []string, tool string, args map[string]any, cwd string) (string, string, string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"conversationId": "conv-1",
		"hookEventName":  "PreToolUse",
		"cwd":            cwd,
		"toolCall": map[string]any{
			"id":   "toolu_01",
			"name": tool,
			"args": args,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCmdInCtx(withCmdHooks(context.Background(), w.hooks), []string{"lease", "hook"}, env, strings.NewReader(string(raw)))
	if code != 0 {
		t.Fatalf("lease hook = %d\nstdout %s\nstderr %s", code, stdout, stderr)
	}
	if stdout == "" {
		return "", "", stderr
	}
	var out struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("agy hook stdout %q: %v", stdout, err)
	}
	return out.Decision, out.Reason, stderr
}

func TestLeaseHookAgy(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	file := filepath.Join(w.repo, "a.txt")
	outside := t.TempDir()
	elsewhere := t.TempDir()

	// Outside guarded checkout and read-only tools make no daemon call.
	calls := w.countChecks()
	decision, reason, stderr := w.agyHook(t, w.as("p2"), "write_file", map[string]any{"Path": filepath.Join(outside, "f.go")}, outside)
	assertAllowed(t, "agy unguarded write_file", decision, reason)
	decision, reason, _ = w.agyHook(t, w.as("p2"), "read_file", map[string]any{"Path": file}, w.repo)
	assertAllowed(t, "agy read_file in checkout", decision, reason)
	for _, command := range []string{"git status", "git log --oneline", "ls && git diff", "make test"} {
		decision, reason, _ = w.agyHook(t, w.as("p2"), "run_command", map[string]any{"CommandLine": command}, w.repo)
		assertAllowed(t, "agy "+command, decision, reason)
	}
	if n := calls.Load(); n != 0 || stderr != "" {
		t.Fatalf("daemon calls = %d, stderr %q", n, stderr)
	}

	// Free checkout denies mutating tools.
	decision, reason, _ = w.agyHook(t, w.as("p2"), "write_file", map[string]any{"Path": file, "Content": "x"}, w.repo)
	assertDenied(t, "agy write_file on free checkout", decision, reason)

	// Holder allowed, non-holder denied.
	w.mustLease(t, "p1", "claim", "--for", "40m")
	for _, tc := range []struct {
		name string
		args map[string]any
		cwd  string
	}{
		{"write_file", map[string]any{"Path": filepath.Join(w.repo, "new.txt"), "Content": "x"}, w.repo},
		{"edit_file", map[string]any{"Path": "a.txt", "Target": "a", "Replacement": "b"}, w.repo},
		{"run_command", map[string]any{"CommandLine": "git commit -m x"}, w.repo},
		{"run_command", map[string]any{"CommandLine": "cd " + w.repo + " && git rebase main"}, elsewhere},
		{"run_command", map[string]any{"CommandLine": "git -C " + w.repo + " reset --hard"}, elsewhere},
	} {
		decision, reason, _ = w.agyHook(t, w.as("p2"), tc.name, tc.args, tc.cwd)
		assertDenied(t, "agy non-holder "+tc.name, decision, reason)
		if !strings.Contains(reason, "held by "+leaseAlice) {
			t.Fatalf("agy %s reason = %q", tc.name, reason)
		}
	}

	decision, reason, stderr = w.agyHook(t, w.as("p1"), "edit_file", map[string]any{"Path": file}, w.repo)
	assertAllowed(t, "agy holder edit_file", decision, reason)
	if stderr != "" {
		t.Fatalf("agy holder edit stderr = %q", stderr)
	}
	decision, reason, _ = w.agyHook(t, w.as("p1"), "run_command", map[string]any{"CommandLine": "git commit -m x"}, w.repo)
	assertAllowed(t, "agy holder run_command", decision, reason)
}

func TestLeaseHookAgyFailsOpenOnError(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	w.hooks.leaseHookTimeout = 50 * time.Millisecond
	w.hooks.dialDaemon = func(ctx context.Context, _ string, _ daemon.Request) (daemon.Response, error) {
		<-ctx.Done()
		return daemon.Response{}, errors.New("read response: i/o timeout")
	}
	decision, reason, stderr := w.agyHook(t, w.as("p2"), "write_file", map[string]any{"Path": filepath.Join(w.repo, "a.txt")}, w.repo)
	assertAllowed(t, "agy write_file on timeout", decision, reason)
	if !strings.Contains(stderr, "agentbus lease hook:") || !strings.Contains(stderr, "allowing") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestLeaseInstallHookAntigravityAndAll(t *testing.T) {
	noDaemon(t)
	home := t.TempDir()
	project := t.TempDir()
	projHooks := []byte(`{"custom":{"PreToolUse":[]}}` + "\n")
	writeFile(t, filepath.Join(project, ".agents", "hooks.json"), projHooks)
	hooksPath := filepath.Join(home, ".gemini", "config", "hooks.json")
	writeFile(t, hooksPath, []byte(`{
  "lint-checker": {
    "PostToolUse": [{"matcher": "run_command", "hooks": [{"type": "command", "command": "/tmp/lint.sh"}]}]
  },
  "agentbus": {
    "PreInvocation": [{"type": "command", "command": "/tmp/preinv.sh"}]
  }
}
`))
	t.Chdir(project)
	env := []string{"HOME=" + home}

	// Preview writes nothing.
	code, stdout, stderr := runCmd([]string{"lease", "install-hook", "--agent", "antigravity"}, env)
	if code != 0 {
		t.Fatalf("preview = %d\nstdout %s\nstderr %s", code, stdout, stderr)
	}
	for _, want := range []string{agyLeaseHookScriptName, "hooks.json", "agentbus-lease", agyLeaseHookMatcher, "--write"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("preview stdout missing %q:\n%s", want, stdout)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini", "config", "hooks", agyLeaseHookScriptName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview wrote script: %v", err)
	}

	// Write twice to verify idempotency and preservation of unrelated hooks.
	for range 2 {
		code, stdout, stderr = runCmd([]string{"lease", "install-hook", "--agent", "antigravity", "--write"}, env)
		if code != 0 {
			t.Fatalf("install-hook --agent antigravity --write = %d\nstdout %s\nstderr %s", code, stdout, stderr)
		}
	}
	script := filepath.Join(home, ".gemini", "config", "hooks", agyLeaseHookScriptName)
	assertMode(t, script, 0o755)
	assertBytes(t, filepath.Join(project, ".agents", "hooks.json"), projHooks)
	doc := readJSON(t, hooksPath)
	if _, ok := doc["lint-checker"]; !ok {
		t.Fatalf("lint-checker clobbered: %#v", doc)
	}
	if _, ok := doc["agentbus"]; !ok {
		t.Fatalf("agentbus clobbered: %#v", doc)
	}
	leaseSpec, _ := doc["agentbus-lease"].(map[string]any)
	pre, _ := leaseSpec["PreToolUse"].([]any)
	if len(pre) != 1 {
		t.Fatalf("agentbus-lease PreToolUse = %#v, want 1 entry", pre)
	}
	entry, _ := pre[0].(map[string]any)
	if entry["matcher"] != agyLeaseHookMatcher {
		t.Fatalf("matcher = %#v, want %q", entry["matcher"], agyLeaseHookMatcher)
	}

	// --agent all installs Claude hooks as well.
	code, stdout, stderr = runCmd([]string{"lease", "install-hook", "--agent", "all", "--write"}, env)
	if code != 0 {
		t.Fatalf("install-hook --agent all --write = %d\nstdout %s\nstderr %s", code, stdout, stderr)
	}
	claudeDoc := readJSON(t, filepath.Join(home, ".claude", "settings.json"))
	if countMatchers(t, claudeDoc, leaseHookMatcher) != 1 {
		t.Fatalf("claude settings = %#v", claudeDoc)
	}

	for _, bad := range []string{"bogus", ""} {
		if code, _, _ := runCmd([]string{"lease", "install-hook", "--agent", bad}, env); code != 2 {
			t.Errorf("--agent %q exited %d, want 2", bad, code)
		}
	}
}

func TestLeaseHookAgyForwardsRootConversationID(t *testing.T) {
	t.Parallel()
	const (
		parentUUID   = "a64cb56d-1111-2222-3333-444444444444"
		subagentUUID = "63462b65-4075-4313-aca0-fb17d4d66ad4"
	)
	w := newLeaseWorld(t)
	var gotEnv []string
	oldDial := dialDaemon
	w.hooks.dialDaemon = func(ctx context.Context, sock string, req daemon.Request) (daemon.Response, error) {
		if req.Op == "lease-check" {
			gotEnv = slices.Clone(req.Env)
		}
		return oldDial(ctx, sock, req)
	}
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()

	raw, err := json.Marshal(map[string]any{
		"conversationId":     subagentUUID,
		"rootConversationId": parentUUID,
		"hookEventName":      "PreToolUse",
		"cwd":                w.repo,
		"toolCall": map[string]any{
			"id":   "toolu_01",
			"name": "write_file",
			"args": map[string]any{"Path": filepath.Join(w.repo, "a.txt")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runCmdInCtx(withCmdHooks(context.Background(), w.hooks), []string{"lease", "hook"}, w.as("p1"), strings.NewReader(string(raw)))
	if code != 0 || stderr != "" {
		t.Fatalf("lease hook = %d, stderr %q", code, stderr)
	}
	if !slices.Contains(gotEnv, "ANTIGRAVITY_ROOT_CONVERSATION_ID="+parentUUID) {
		t.Fatalf("lease-check env missing ANTIGRAVITY_ROOT_CONVERSATION_ID=%s; got %v", parentUUID, gotEnv)
	}
}
