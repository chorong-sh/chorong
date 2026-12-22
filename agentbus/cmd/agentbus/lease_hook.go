package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter/herdr"
	"github.com/chorong-sh/chorong/agentbus/internal/checkout"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/leasecache"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
)

// leaseHookTimeout bounds the hook's daemon call; past it the hook
// allows the tool call. Tests shorten it.
var leaseHookTimeout = 3 * time.Second //nolint:pkgvar // tests assign it

const (
	leaseHookScriptName = "agentbus-lease.sh"
	// leaseHookMatcher is the PreToolUse matcher of the Claude Code lease hook.
	leaseHookMatcher = "Edit|Write|MultiEdit|NotebookEdit|Bash"
	// agyLeaseHookScriptName is the Antigravity lease hook script name.
	agyLeaseHookScriptName = leaseHookScriptName
	// agyLeaseHookMatcher is the PreToolUse matcher of the Antigravity lease hook.
	agyLeaseHookMatcher = "write_file|edit_file|write_to_file|replace_file_content|multi_replace_file_content|run_command"
)

type hookFormat int

const (
	hookFormatClaude hookFormat = iota
	hookFormatAgy
)

// leaseHookScript is the lease PreToolUse command. Like the other hook
// scripts it lets the call through when agentbus is missing or fails.
var leaseHookScript = hookWrapperScript(
	"Refuse edits and state-changing git commands in a guarded checkout unless this pane holds the agentbus lease. Fail open.",
	"agentbus lease hook",
)

// leaseHook is the Claude Code and Antigravity PreToolUse hook. It always exits 0. When
// the tool call would change a guarded checkout this pane does not hold,
// it prints a deny decision with the reason and the claim hint. A path
// outside every guarded checkout is decided from the config alone. In
// hub mode the daemon is the hub's, over the tunnel or ssh. When the
// daemon cannot tell within leaseHookTimeout, it allows the call with a
// warning on stderr. A "you hold it" answer is cached for leasecache.TTL.
func leaseHook(ctx context.Context, args, env []string, stdin io.Reader, stdout, stderr io.Writer) int {
	warn := func(format string, a ...any) {
		fmt.Fprintf(stderr, "agentbus lease hook: "+format+"; allowing\n", a...)
	}
	if len(args) != 0 {
		warn("unexpected arguments")
		return 0
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return 0
	}
	format, tool, rootConvID, targets := hookTargets(raw, env)
	if len(targets) == 0 {
		return 0
	}
	if format == hookFormatAgy && rootConvID != "" && envGet(env, "ANTIGRAVITY_ROOT_CONVERSATION_ID") == "" {
		env = append(slices.Clone(env), "ANTIGRAVITY_ROOT_CONVERSATION_ID="+rootConvID)
	}
	cfg, err := hubSettings(env)
	if err != nil {
		warn("%s", err)
		return 0
	}
	roots := guardedRoots(targets, cfg.LeaseCheckouts, env, warn)
	if len(roots) == 0 {
		return 0
	}
	machine, err := leaseMachine(cfg, env)
	if err != nil {
		warn("%s", err)
		return 0
	}
	checks := make([]hookCheckItem, len(roots))
	for i, root := range roots {
		checks[i] = hookCheckItem{
			args: lease.Args{Checkout: machine + ":" + root.root, Hook: true, Tool: tool, Target: root.target},
			note: root.note,
		}
	}
	// In hub mode the whole decision, reaching the hub included, is
	// bounded by leaseHookTimeout.
	route := func(ctx context.Context) (context.Context, error) { return ctx, nil }
	if cfg.Hub != "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, leaseHookTimeoutVal(ctx))
		defer cancel()
		route = func(ctx context.Context) (context.Context, error) {
			return leaseHubRoute(ctx, cfg, env, true, io.Discard)
		}
	}
	if reason, denied := hookDecide(ctx, env, checks, route, warn); denied {
		printDeny(stdout, format, reason)
	}
	return 0
}

// hookTarget is a place a tool call would change: a file, or where a
// git command runs and its subcommand.
type hookTarget struct {
	path string
	// git is the git command, such as "git switch"; empty for a file.
	git string
	// note explains why this path was charged (for example, an
	// unresolved cd target) and is appended to a deny reason when set.
	note string
}

// guardedRoot is a guarded checkout's top-level, the short target of
// the tool call in it (the file path relative to root, or the git
// command), and any extra deny-reason note.
type guardedRoot struct {
	root, target, note string
}

type hookCheckItem struct {
	args lease.Args
	note string
}

// guardedRoots returns the guarded checkouts that targets are in, from
// the local config and git alone, each with the first target in it. A
// target it cannot place is warned about and skipped.
func guardedRoots(targets []hookTarget, guarded, env []string, warn func(string, ...any)) []guardedRoot {
	var roots []guardedRoot
	for _, target := range targets {
		root, err := checkout.Resolve(target.path, guarded, env)
		if err != nil {
			warn("%s", err)
			continue
		}
		if root == "" || slices.ContainsFunc(roots, func(g guardedRoot) bool { return g.root == root }) {
			continue
		}
		short := target.git
		if short == "" {
			short = relTarget(root, target.path)
		}
		roots = append(roots, guardedRoot{root: root, target: short, note: target.note})
	}
	return roots
}

// relTarget is path relative to root, or path itself when it is not
// under root as written.
func relTarget(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return rel
}

// hookDecide checks each checkout, from the cache or the daemon that
// route leads to, and returns the reason for the first one the caller
// may not change. route runs once, at the first checkout the cache does
// not answer. A checkout the daemon cannot decide is warned about and
// allowed.
func hookDecide(ctx context.Context, env []string, checks []hookCheckItem, route func(context.Context) (context.Context, error), warn func(string, ...any)) (string, bool) {
	dirs, err := paths.FromEnv(env)
	if err != nil {
		warn("%s", err)
		return "", false
	}
	cache := leasecache.Cache{Dir: dirs.LeaseCacheDir()}
	pane := cachePane(env)
	var routed context.Context
	for _, item := range checks {
		args := item.args
		key := args.Checkout
		if cache.Allowed(key, pane) {
			continue
		}
		if routed == nil {
			if routed, err = route(ctx); err != nil {
				warn("%s", err)
				return "", false
			}
		}
		started := time.Now()
		r, err := hookCheck(routed, env, args)
		if err != nil {
			warn("%s", err)
			continue
		}
		if r.Result == lease.ResultAllowed {
			// A cache that cannot be written only costs the next call a round trip.
			_ = cache.Put(key, pane, started)
			continue
		}
		reason := denyReason(*r.Lease, r.Caller, replyNow(r))
		if item.note != "" {
			reason += " (" + item.note + ")"
		}
		return reason, true
	}
	return "", false
}

// hookCheck asks the daemon whether the caller may change the checkout,
// within leaseHookTimeout. args marks the check as the hook's, so the
// daemon logs a denial. It never starts the daemon.
func hookCheck(ctx context.Context, env []string, args lease.Args) (lease.Reply, error) {
	callCtx, cancel := context.WithTimeout(ctx, leaseHookTimeoutVal(ctx))
	defer cancel()
	resp, err := dialBus(callCtx, env, daemon.Request{Op: "lease-check", Env: env, Lease: &args})
	if err != nil {
		return lease.Reply{}, fmt.Errorf("agentbusd did not answer: %w", err)
	}
	if !resp.OK || resp.Lease == nil || resp.Lease.Lease == nil {
		return lease.Reply{}, fmt.Errorf("lease check failed: %s", resp.Error)
	}
	return *resp.Lease, nil
}

// cachePane names the caller for the cache: its hub-mode handle, or its
// herdr pane. Empty means the caller is not cached.
func cachePane(env []string) string {
	if handle := envGet(env, herdr.AsHandleEnv); handle != "" {
		return handle
	}
	pane := envGet(env, "HERDR_PANE_ID")
	if pane == "" {
		return ""
	}
	return envGet(env, "HERDR_SOCKET_PATH") + "#" + pane
}

func printDeny(stdout io.Writer, format hookFormat, reason string) {
	var payload any
	if format == hookFormatAgy {
		payload = map[string]string{
			"decision": "deny",
			"reason":   "agentbus lease: " + reason,
		}
	} else {
		payload = map[string]any{
			"hookSpecificOutput": map[string]string{
				"hookEventName":            "PreToolUse",
				"permissionDecision":       "deny",
				"permissionDecisionReason": "agentbus lease: " + reason,
			},
		}
	}
	out, err := json.Marshal(payload)
	if err != nil {
		return
	}
	fmt.Fprintf(stdout, "%s\n", out)
}

// hookTargets reads a PreToolUse input (Claude Code or Antigravity) and
// returns its format, tool name, optional root conversation ID, and the paths
// the call would change.
func hookTargets(raw []byte, env []string) (hookFormat, string, string, []hookTarget) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return hookFormatClaude, "", "", nil
	}
	format := hookFormatClaude
	if isAgyHookDoc(doc) {
		format = hookFormatAgy
	}
	cwd, _ := doc["cwd"].(string)
	if cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			return format, "", "", nil
		}
		cwd = wd
	}
	if format == hookFormatAgy {
		rootConvID, _ := doc["rootConversationId"].(string)
		toolCall, _ := doc["toolCall"].(map[string]any)
		tool, _ := toolCall["name"].(string)
		args, _ := toolCall["args"].(map[string]any)
		switch tool {
		case "write_file", "edit_file", "write_to_file", "replace_file_content", "multi_replace_file_content":
			return format, tool, rootConvID, toolPathFirst(cwd, args, "Path", "path", "TargetFile", "file_path")
		case "run_command":
			return format, tool, rootConvID, gitTargets(firstString(args, "CommandLine", "command", "commandLine"), cwd, env)
		}
		return format, tool, rootConvID, nil
	}
	tool, _ := doc["tool_name"].(string)
	input, _ := doc["tool_input"].(map[string]any)
	switch tool {
	case "Edit", "Write", "MultiEdit":
		return format, tool, "", toolPathFirst(cwd, input, "file_path")
	case "NotebookEdit":
		return format, tool, "", toolPathFirst(cwd, input, "notebook_path")
	case "Bash":
		command, _ := input["command"].(string)
		return format, tool, "", gitTargets(command, cwd, env)
	}
	return format, tool, "", nil
}

func gitTargets(command, cwd string, env []string) []hookTarget {
	var targets []hookTarget
	for _, c := range gitChangeList(command, cwd, envGet(env, "HOME")) {
		var note string
		if c.unresolved.target != "" {
			note = fmt.Sprintf("%s target %s is not resolvable; counted in %s; use a literal path", c.unresolved.cmd, c.unresolved.target, c.dir)
		}
		targets = append(targets, hookTarget{path: c.dir, git: "git " + c.sub, note: note})
	}
	return targets
}

func toolPathFirst(cwd string, input map[string]any, keys ...string) []hookTarget {
	path := firstString(input, keys...)
	if path == "" {
		return nil
	}
	return []hookTarget{{path: joinDir(cwd, path)}}
}

// leaseInstallHook prints the lease hook script and settings entry, and
// with --write installs them in the target agent's settings.
func leaseInstallHook(args, env []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lease install-hook", flag.ContinueOnError)
	fs.SetOutput(stderr)
	write := fs.Bool("write", false, "write the script and add it to the agent's settings")
	agent := fs.String("agent", hookAgentClaude, "target agent: claude, antigravity, or all")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "agentbus lease install-hook: unexpected arguments")
		return 2
	}
	claude, agy, err := parseHookAgent(*agent)
	if err != nil {
		fmt.Fprintf(stderr, "agentbus lease install-hook: %s\n", err)
		return 2
	}
	home, err := homeFrom(env)
	if err != nil {
		fmt.Fprintf(stderr, "agentbus lease install-hook: %s\n", err)
		return 1
	}
	if !*write {
		return printLeaseInstallPreview(stdout, stderr, home, claude, agy, *agent)
	}
	if claude {
		scriptPath, err := writeHookScript(home, leaseHookScriptName, leaseHookScript)
		if err != nil {
			fmt.Fprintf(stderr, "agentbus lease install-hook: %s\n", err)
			return 1
		}
		settingsPath := filepath.Join(home, ".claude", "settings.json")
		if err := mergeLeaseHook(settingsPath, scriptPath); err != nil {
			fmt.Fprintf(stderr, "agentbus lease install-hook: %s\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "installed hook %s in %s\n", scriptPath, settingsPath)
	}
	if agy {
		scriptPath, err := writeAgyHookScript(home, agyLeaseHookScriptName, leaseHookScript)
		if err != nil {
			fmt.Fprintf(stderr, "agentbus lease install-hook: %s\n", err)
			return 1
		}
		hooksPath := agyHooksPath(home)
		if err := mergeAgyLeaseHook(hooksPath, scriptPath); err != nil {
			fmt.Fprintf(stderr, "agentbus lease install-hook: %s\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "installed hook %s in %s\n", scriptPath, hooksPath)
	}
	return 0
}

func printLeaseInstallPreview(stdout, stderr io.Writer, home string, claude, agy bool, agentFlag string) int {
	if claude {
		scriptPath := filepath.Join(home, ".claude", "hooks", leaseHookScriptName)
		settingsPath := filepath.Join(home, ".claude", "settings.json")
		entry, err := json.MarshalIndent(leaseHookEntry(leaseHookMatcher, scriptPath), "      ", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "agentbus lease install-hook: %s\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Nothing was written. To install the lease hook, save this as %s (mode 0755):\n\n%s\n", scriptPath, indent(strings.TrimSuffix(leaseHookScript, "\n")))
		fmt.Fprintf(stdout, "\nand add this entry to hooks.PreToolUse in %s:\n\n      %s\n", settingsPath, entry)
	}
	if agy {
		if claude {
			fmt.Fprintln(stdout)
		}
		scriptPath := filepath.Join(home, ".gemini", "config", "hooks", agyLeaseHookScriptName)
		hooksPath := agyHooksPath(home)
		entry, err := json.MarshalIndent(map[string]any{
			"agentbus-lease": map[string]any{
				"PreToolUse": []any{leaseHookEntry(agyLeaseHookMatcher, scriptPath)},
			},
		}, "      ", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "agentbus lease install-hook: %s\n", err)
			return 1
		}
		if !claude {
			fmt.Fprintf(stdout, "Nothing was written. To install the Antigravity lease hook, save this as %s (mode 0755):\n\n%s\n", scriptPath, indent(strings.TrimSuffix(leaseHookScript, "\n")))
		} else {
			fmt.Fprintf(stdout, "For Antigravity, also save that script as %s (mode 0755)\n", scriptPath)
		}
		fmt.Fprintf(stdout, "\nand merge this entry into %s:\n\n      %s\n", hooksPath, entry)
	}
	writeCmd := "agentbus lease install-hook --write"
	if agentFlag != "" && agentFlag != hookAgentClaude {
		writeCmd = fmt.Sprintf("agentbus lease install-hook --agent %s --write", agentFlag)
	}
	fmt.Fprintf(stdout, "\nOr run '%s' to do both.\n", writeCmd)
	return 0
}

func leaseHookEntry(matcher, command string) map[string]any {
	return map[string]any{
		"matcher": matcher,
		"hooks": []any{
			map[string]any{"type": "command", "command": command},
		},
	}
}

// mergeLeaseHook adds the lease hook to the Claude Code settings at path once.
// An entry that already runs the script gets the current matcher and
// command; other entries are left alone.
func mergeLeaseHook(path, command string) error {
	doc, err := readSettings(path)
	if err != nil {
		return err
	}
	hooks, err := ensureObject(doc, "hooks")
	if err != nil {
		return err
	}
	if err := upsertPreToolUseHook(hooks, leaseHookMatcher, command, leaseHookScriptName); err != nil {
		return err
	}
	data, err := encodeSettings(doc)
	if err != nil {
		return err
	}
	return writeAtomic(path, data, 0o600)
}

func mergeAgyLeaseHook(path, command string) error {
	doc, err := readSettings(path)
	if err != nil {
		return err
	}
	spec, err := ensureObject(doc, "agentbus-lease")
	if err != nil {
		return err
	}
	if err := upsertPreToolUseHook(spec, agyLeaseHookMatcher, command, agyLeaseHookScriptName); err != nil {
		return err
	}
	data, err := encodeSettings(doc)
	if err != nil {
		return err
	}
	return writeAtomic(path, data, 0o600)
}
