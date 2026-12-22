package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/checkout"
	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/leasecache"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
)

// currentBranch reads the branch a claim names; tests replace it.
var currentBranch = checkout.Branch

// localMachine is the machine part of a checkout key on the hub.
const localMachine = "local"

// lease check exit codes. The hook tells "not the holder" from "could
// not decide".
const (
	checkAllowed = 0
	checkDenied  = 1
	checkUsage   = 2
	checkError   = 3
)

// leaseFlagsHelp is the lease command's help: its subcommands and flags.
const leaseFlagsHelp = `claim --for <duration> [--urgent] [--why <text>]
         take the checkout if it is free, else join the queue; never
         blocks. Prints "granted <checkout> until HH:MM; checkout on <branch>"
         ("checkout at <sha> (detached)"; left out when git cannot
         tell) or "queued for <checkout>, position N (holder X, bid ends HH:MM, ...)"
         followed by the same holder line status prints (pane state and
         overdue time). The
         same holder granted again within 1h of a release that switched
         branches gets "(you were on <branch> when you released at
         HH:MM)"; --json adds branch and previous_branch. The wake a
         queued waiter gets names the branch too. Claiming again
         updates --for and --why. --urgent queues ahead of normal
         claims (default: false).
         A free checkout with a dirty or mid-rebase/merge tree is
         granted as needs-adopt.
extend --for <duration>
         holder only: move the soft deadline to now plus --for. Also
         the answer to a check-in: when the bid ends the daemon sends
         "[lease] your bid on <checkout> ended". With a waiter queued,
         a holder still working (or releasing) is extended silently;
         one idle and silent for lease_idle_grace (5m) after the
         check-in, or whose pane is gone, is taken over. Nobody queued:
         one check-in only for a live holder, while an overdue holder
         whose pane is gone is reclaimed automatically as unassigned
         needs-adopt. Takeover tells the old holder "[lease] taken
         over from you: <checkout>; your uncommitted work will be saved
         to <backup ref>" and grants the next waiter as needs-adopt.
         Takeover runs only with lease_takeover = "on"; with "log" (the
         default) the daemon only logs lease_would_take_over. With
         lease_notify set, the daemon also messages each listed name on
         a would-take-over or real takeover (at most once per
         lease_notify_repeat, default 1h, per holder and reason).
leave    leave the queue, or hand a needs-adopt lease on without adopting
status [--all | --guarded]
         holder (with pane state: busy, idle, gone, or unknown with
         adapter error detail, bid end, and overdue time), state, and
         queue; --all lists every checkout the daemon has seen
         (default: false, this checkout). Overdue or dead-pane leases
         also print a "takeover blocked:" line explaining why auto-
         takeover has not fired (e.g. pane unknown detail, 0 queued,
         or lease_takeover=log). Ends with "takeover: log" or
         "takeover: on"; --json adds "takeover", optional
         "pane_detail" on holder, and optional "takeover_blocked".
         --guarded only tells whether --path is in a guarded
         checkout, from lease_checkouts on this machine, without
         contacting the daemon or hub: it prints the checkout key, or
         "<path> is not in a guarded checkout", and exits 0 either way;
         --json prints {"guarded": true, "checkout": "<key>"} or
         {"guarded": false} (default: false)
check    exit 0 when you hold the lease for --path or --path is not
         guarded, 1 with a one-line reason when you do not, 3 when it
         cannot tell; an unguarded path never contacts the daemon
in-use <path>
         read-only check for whether an active lease (held, paused,
         releasing, or needs-adopt) covers <path> on this machine.
         Compares canonical paths on whole path components. Prints at
         most one short line and exits 0 (in use), 1 (not in use), or
         2 (unreachable daemon, parse error, missing path, or timeout).
         Never starts the daemon.
release  holder only: for a needs-adopt lease, skip git and hand it on
         still needs-adopt with the same backup ref to the next live
         waiter (or unassigned). Otherwise refuse a dirty tree (modified,
         staged, or untracked and not ignored; listed) or a rebase, merge
         or cherry-pick in progress; unpushed commits are fine. Then
         switch to the default branch (origin/HEAD) and run git
         pull --rebase --prune (in a linked worktree whose default
         branch another worktree holds or is rebasing: detach at
         origin/<branch>, then fetch and detach at the fetched tip);
         a failed pull is reported and the release goes ahead. The first waiter whose pane is not gone
         is granted and woken with an agentbus message; gone waiters
         are dropped. With nobody waiting the checkout is free. It
         prints one line each for the switch ("switched <from> ->
         <to>" or "already on <to>"), the pull ("pulled: fast-forward
         <sha>..<sha>", "pulled: already up to date" or "pull failed:
         <error>") and who has the checkout now; --json adds
         from_branch, to_branch, pulled_from, pulled_to, pull_error
         and granted_to. resume prints the same; adopt prints the
         switch and pull lines after its backup lines.
adopt [--force]
         needs-adopt leases only (refuses held, releasing, and paused
         leases; to recover a stale or wedged held lease, run
         'agentbus lease takeover' first, then 'agentbus lease adopt'):
         the needs-adopt holder, or the user from a plain terminal pane
         (no agent) or outside herdr. Refuse while a process other than
         a shell, agent CLI, editor, pager or agentbus
         (lease_ignore_procs) or a warn-only program (lease_warn_procs)
         has its working directory in the checkout, naming them and
         showing a lease_ignore_procs config line; --force goes on
         anyway (default: false). Then save any uncommitted work,
         untracked files included, as a commit on
         refs/lease-backup/<UTC time>-<old holder> (never a branch or
         git stash), abort a rebase/merge/cherry-pick/revert after
         recording it, clean, switch to the default branch and pull.
         The lease becomes held by you. status lists the backup refs;
         they are never deleted.
takeover [--force]
         the user only (a plain terminal pane with no agent, or outside
         herdr; refused from an agent's pane): escape hatch to recover
         a stale/overdue, session-mismatched, or gone-pane held,
         releasing, or assigned needs-adopt lease immediately,
         regardless of lease_takeover, queue length, or pane unknown.
         Moves the lease to needs-adopt with a backup ref (evicting the
         current holder without requeuing it and granting the first live
         waiter if any, else unassigned). A live holder whose bid has
         not ended (or a job holder) requires --force (default: false).
         Follow with 'agentbus lease adopt' (and 'agentbus lease resume'
         to free the checkout).
pause [--with <pane or name>]...
         the user only (a pane with no agent, or outside herdr; refused
         from an agent's pane): take the checkout. Free: it is paused,
         held by "user" with no deadline, never checked in on and never
         taken over. Held by an agent: you go to the front of the queue
         and the holder is told "[lease] the user asked for <checkout>;
         please finish up and release"; the usual check-in rules
         follow. When it is granted later, decide (if installed) gets
         a note. --with (repeatable) lets that agent pane (pane id,
         registered name, or handle) edit under the pause: lease check
         passes for it, but it cannot release, extend or resume. Pause
         again to add panes.
unshare <pane or name>...
         the user only: take panes off the pause's --with list
resume [--as-is]
         the user only: release for the user, with the same clean
         check, switch and pull; the --with list clears and the next
         waiter is granted. --as-is skips the switch and pull (a dirty
         tree is still refused) (default: false). While still queued,
         resume withdraws the pause.
hook     the Claude Code PreToolUse hook; reads the hook input on stdin
         and always exits 0. Edit, Write, MultiEdit and NotebookEdit on
         a file in a guarded checkout, and Bash running a git command
         that changes a checkout (checkout, switch, commit, merge,
         rebase, reset, stash, pull, cherry-pick, revert, am, apply,
         clean, restore, rm, mv, add, tag, branch -d/-D/-m, worktree
         except list, prune, worktree add outside guarded checkouts
         without -B/-f/--force, and worktree remove outside guarded
         checkouts (including with -f/--force)) there, after cd or
         git -C (skipping heredoc bodies), are denied unless lease check
         would pass, with its reason and "agentbus lease claim --for
         <duration>". A needs-adopt checkout is denied to everyone,
         the adopter too, until adopt. Read-only git and paths outside
         every guarded checkout pass without contacting the daemon.
         When the daemon (in hub mode, the hub) does not answer within
         3s, the call is allowed with a warning on stderr that says why,
         such as "host unreachable" or "authentication locked". "You
         hold it" is cached for 30s per pane and checkout in
         $XDG_RUNTIME_DIR/agentbus/lease-cache, and dropped on release,
         resume, unshare and takeover; a denial is never cached. Not
         covered: sed -i, shell redirects, and editors you run
         yourself.
install-hook [--write] [--agent <claude|antigravity|all>]
         print the hook script and the settings entry that runs it
         and write nothing; --write saves the script and adds the
         entry to ~/.claude/settings.json (claude, default) or
         ~/.gemini/config/hooks.json (antigravity), or both (all).
         No other command edits your settings.

Every subcommand but hook and install-hook:
--path <path>  the checkout (default: the current directory), resolved to
               its git top-level, which must be in lease_checkouts; must exist
               (except for check). A <machine>:<abs path> key for this machine
               uses the path; another machine's key is refused
--json         print JSON (default: false, text)

Hub mode (hub and machine set): lease_checkouts, git and the process
check stay on this machine, and the checkout key is
<machine>:<top-level>. Only the request and what was found (tree state,
pull error, backup refs) go to the hub, over the tunnel socket when the
hub answers there, else over ssh. A hub that cannot be reached fails a
command with "host unreachable" or "authentication locked"; check and
hook allow within 3s, with that cause on stderr.`

// leaseFlags is every lease subcommand's flags.
type leaseFlags struct {
	path    string
	jsonOut bool
	bid     string
	urgent  bool
	why     string
	all     bool
	guarded bool
	force   bool
	asIs    bool
	// with is pause's --with list, or unshare's arguments.
	with stringList
}

// stringList is a repeatable string flag.
type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ",") }

func (l *stringList) Set(v string) error {
	*l = append(*l, v)
	return nil
}

func parseLeaseFlags(sub string, args []string, stderr io.Writer) (leaseFlags, error) {
	var f leaseFlags
	fs := flag.NewFlagSet("lease "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.path, "path", "", "the checkout (default: the current directory)")
	fs.BoolVar(&f.jsonOut, "json", false, "print JSON")
	switch sub {
	case "claim":
		fs.StringVar(&f.bid, "for", "", "how long you expect to hold it, such as 40m (required)")
		fs.BoolVar(&f.urgent, "urgent", false, "queue ahead of normal claims")
		fs.StringVar(&f.why, "why", "", "what the lease is for")
	case "extend":
		fs.StringVar(&f.bid, "for", "", "new bid from now, such as 20m (required)")
	case "status":
		fs.BoolVar(&f.all, "all", false, "every checkout the daemon has seen")
		fs.BoolVar(&f.guarded, "guarded", false, "only tell whether --path is guarded, without contacting the daemon")
	case "adopt":
		fs.BoolVar(&f.force, "force", false, "adopt even when other processes work in the checkout")
	case "takeover":
		fs.BoolVar(&f.force, "force", false, "take over even when the holder's pane is live and its bid has not ended")
	case "pause":
		fs.Var(&f.with, "with", "an agent pane or name that may edit under the pause (repeatable)")
	case "resume":
		fs.BoolVar(&f.asIs, "as-is", false, "skip the switch to the default branch and the pull")
	}
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return f, fmt.Errorf("parse flags: %w", err)
	}
	if sub == "unshare" {
		f.with = pos
		if len(f.with) == 0 {
			return f, errors.New("name a pane or agent to unshare")
		}
	} else if len(pos) != 0 {
		return f, errors.New("unexpected arguments")
	}
	if (sub == "claim" || sub == "extend") && strings.TrimSpace(f.bid) == "" {
		return f, errors.New("--for is required, such as --for 40m")
	}
	return f, nil
}

// runLease runs the lease command: hook reads the Claude Code hook input
// on stdin; the other subcommands do not read stdin.
func runLease(ctx context.Context, args, env []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "hook":
			return leaseHook(ctx, args[1:], env, stdin, stdout, stderr)
		case "in-use":
			return leaseInUse(ctx, args[1:], env, stdout, stderr)
		case "install-hook":
			return leaseInstallHook(args[1:], env, stdout, stderr)
		case "forward":
			// Hidden: the hub's end of a hub-mode lease request over ssh.
			return leaseForward(ctx, args[1:], env, stdin, stdout, stderr)
		}
	}
	return cmdLease(ctx, args, env, stdout, stderr)
}

func cmdLease(ctx context.Context, args, env []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelpFlag(args[0]) {
		cmd, _ := findCommand("lease")
		printCommandHelp(stdout, cmd)
		return 0
	}
	sub := args[0]
	switch sub {
	case "claim", "extend", "leave", "status", "check", "release", "adopt", "takeover", "pause", "unshare", "resume":
	default:
		fmt.Fprintf(stderr, "agentbus lease: unknown subcommand %q\nrun 'agentbus lease --help' for usage\n", sub)
		return 2
	}
	usage := 2
	if sub == "check" {
		usage = checkUsage
	}
	f, err := parseLeaseFlags(sub, args[1:], stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(stderr, "agentbus lease %s: %s\n", sub, err)
		return usage
	}
	if f.guarded {
		if f.all {
			fmt.Fprintln(stderr, "agentbus lease status: --guarded and --all do not go together")
			return usage
		}
		return leaseGuarded(f, env, stdout, stderr)
	}
	largs, cfg, code, ok := leaseArgs(sub, f, env, stdout, stderr)
	if !ok {
		return code
	}
	if cfg.Hub != "" {
		return leaseOnHub(ctx, sub, f, largs, cfg, env, stdout, stderr)
	}
	return runLeaseOp(ctx, sub, f, largs, env, stdout, stderr)
}

// leaseOnHub runs one lease subcommand in hub mode: its local part was
// done here, and its daemon requests go to the hub.
func leaseOnHub(ctx context.Context, sub string, f leaseFlags, largs lease.Args, cfg config.Config, env []string, stdout, stderr io.Writer) int {
	if sub == "check" {
		return hubCheck(ctx, cfg, f, largs, env, stdout, stderr)
	}
	routed, err := leaseHubRoute(ctx, cfg, env, false, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "agentbus lease %s: %s\n", sub, err)
		return 1
	}
	if sub == "pause" || sub == "unshare" {
		largs.With = resolveWith(routed, cfg.Machine, largs.With, env)
	}
	code := runLeaseOp(routed, sub, f, largs, env, stdout, stderr)
	if code == 0 && (sub == "release" || sub == "leave" || sub == "resume" || sub == "unshare" || sub == "takeover") {
		// The hub drops its own cache; this machine's hook cache is here.
		dropLocalCache(env, largs.Checkout)
	}
	return code
}

// runLeaseOp runs one lease subcommand against the daemon ctx routes to.
func runLeaseOp(ctx context.Context, sub string, f leaseFlags, largs lease.Args, env []string, stdout, stderr io.Writer) int {
	failed := 1
	if sub == "check" {
		failed = checkError
	}
	switch sub {
	case "release":
		return leaseRelease(ctx, f, largs, env, stdout, stderr)
	case "adopt":
		return leaseAdopt(ctx, f, largs, env, stdout, stderr)
	case "resume":
		return leaseResume(ctx, f, largs, env, stdout, stderr)
	}
	resp, code := callDaemon(ctx, env, daemon.Request{Op: "lease-" + sub, Env: env, Lease: &largs}, stderr)
	if code != 0 {
		return failed
	}
	if !resp.OK || resp.Lease == nil {
		fmt.Fprintf(stderr, "agentbus lease %s: %s\n", sub, resp.Error)
		return failed
	}
	return printLease(sub, f, *resp.Lease, largs.Branch, env, stdout, stderr)
}

// hubCheck is lease check in hub mode. Like the hook, it gives up within
// leaseHookTimeout and allows, with the reason on stderr, when the hub
// cannot be reached.
func hubCheck(ctx context.Context, cfg config.Config, f leaseFlags, largs lease.Args, env []string, stdout, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(ctx, leaseHookTimeoutVal(ctx))
	defer cancel()
	allow := func(err error) int {
		fmt.Fprintf(stderr, "agentbus lease check: %s; allowing\n", err)
		if f.jsonOut {
			writeJSON(stdout, checkJSON{Allowed: true, Guarded: true, Checkout: largs.Checkout, Reason: err.Error()})
		}
		return checkAllowed
	}
	routed, err := leaseHubRoute(ctx, cfg, env, true, stderr)
	if err != nil {
		return allow(err)
	}
	resp, err := dialBus(routed, env, daemon.Request{Op: "lease-check", Env: env, Lease: &largs})
	if err != nil {
		return allow(err)
	}
	if !resp.OK || resp.Lease == nil {
		fmt.Fprintf(stderr, "agentbus lease check: %s\n", resp.Error)
		return checkError
	}
	return printCheck(f.jsonOut, *resp.Lease, stdout, stderr)
}

// dropLocalCache forgets this machine's hook cache for checkout. A cache
// that cannot be written is left to expire.
func dropLocalCache(env []string, checkout string) {
	if dirs, err := paths.FromEnv(env); err == nil {
		_ = leasecache.Cache{Dir: dirs.LeaseCacheDir()}.Drop(checkout)
	}
}

// printStatusText prints each checkout's status and, for a checkout on
// this machine, its lease backup refs.
func printStatusText(r lease.Reply, env []string, stdout io.Writer) {
	cfg, _ := hubSettings(env)
	machine, _ := leaseMachine(cfg, env)
	now := replyNow(r)
	for i, s := range r.Leases {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		printStatus(stdout, s, now, r.Takeover)
		root, local := strings.CutPrefix(s.Checkout, machine+":")
		if machine == "" || !local {
			continue
		}
		// A checkout that is gone or not a repository lists no backups.
		if refs, err := checkout.Backups(root, env); err == nil && len(refs) > 0 {
			fmt.Fprintln(stdout, "backups:")
			for _, ref := range refs {
				fmt.Fprintf(stdout, "  %s\n", ref)
			}
		}
	}
}

// leaseArgs does the local part of a lease command: read the config,
// resolve the checkout, and inspect the tree for a claim. When it is not
// ok, the command exits with the code it returns; an unguarded check
// passes here without a daemon or hub call.
func leaseArgs(sub string, f leaseFlags, env []string, stdout, stderr io.Writer) (lease.Args, config.Config, int, bool) {
	failed := 1
	if sub == "check" {
		failed = checkError
	}
	cfg, err := hubSettings(env)
	if err != nil {
		fmt.Fprintf(stderr, "agentbus lease %s: %s\n", sub, err)
		return lease.Args{}, cfg, failed, false
	}
	largs := lease.Args{For: f.bid, Urgent: f.urgent, Why: f.why, All: f.all, Force: f.force, With: f.with}
	if sub != "status" || !f.all {
		key, code := leaseKey(sub, f, cfg, env, stdout, stderr)
		if key == "" {
			return lease.Args{}, cfg, code, false
		}
		largs.Checkout = key
	}
	if sub == "claim" {
		tree, err := checkout.Inspect(checkoutRoot(largs.Checkout), env)
		if err != nil {
			fmt.Fprintf(stderr, "agentbus lease claim: %s\n", err)
			return lease.Args{}, cfg, failed, false
		}
		largs.Tree = tree.Reason()
		// A branch git cannot read is left out; the claim goes ahead.
		if branch, err := currentBranch(checkoutRoot(largs.Checkout), env); err == nil {
			largs.Branch = branch
		}
	}
	return largs, cfg, 0, true
}

// leaseKey resolves --path to its checkout key, <machine>:<top-level>.
// An empty key comes with the exit code: check passes an unguarded
// path, the rest refuse it.
func leaseKey(sub string, f leaseFlags, cfg config.Config, env []string, stdout, stderr io.Writer) (string, int) {
	failed := 1
	if sub == "check" {
		failed = checkError
	}
	path, err := resolveLeasePath(sub, f, cfg, env)
	if err != nil {
		fmt.Fprintf(stderr, "agentbus lease %s: %s\n", sub, err)
		return "", failed
	}
	root, err := checkout.Resolve(path, cfg.LeaseCheckouts, env)
	if err != nil {
		fmt.Fprintf(stderr, "agentbus lease %s: %s\n", sub, err)
		return "", failed
	}
	if root != "" {
		machine, err := leaseMachine(cfg, env)
		if err != nil {
			fmt.Fprintf(stderr, "agentbus lease %s: %s\n", sub, err)
			return "", failed
		}
		return machine + ":" + root, 0
	}
	if sub == "check" {
		if f.jsonOut {
			writeJSON(stdout, checkJSON{Allowed: true, Reason: "not a guarded checkout"})
		}
		return "", checkAllowed
	}
	cfgPath, _ := config.Path(env)
	fmt.Fprintf(stderr, "agentbus lease %s: %s is not in a guarded checkout; list the checkout in lease_checkouts in %s\n", sub, path, cfgPath)
	return "", 1
}

// parseLeaseKey splits a <machine>:<abs path> checkout key passed to --path.
// A local path that happens to contain a colon (such as /tmp/a:b) does not
// match because the prefix before the colon is empty or contains a slash.
func parseLeaseKey(raw string) (string, string, bool) {
	machine, path, ok := strings.Cut(raw, ":")
	if !ok || machine == "" || strings.Contains(machine, "/") || !filepath.IsAbs(path) {
		return "", "", false
	}
	return machine, path, true
}

// resolveLeasePath returns the local path --path names, or the current
// directory when --path is omitted. It recognises <machine>:<abs path> keys
// explicitly (using the path for this machine and refusing keys on another
// machine) and rejects nonexistent paths for every subcommand except check.
func resolveLeasePath(sub string, f leaseFlags, cfg config.Config, env []string) (string, error) {
	if f.path == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("current directory: %w", err)
		}
		return wd, nil
	}
	path := f.path
	if machine, target, ok := parseLeaseKey(path); ok {
		thisMachine, err := leaseMachine(cfg, env)
		if err != nil {
			return "", err
		}
		if machine != thisMachine {
			return "", fmt.Errorf("%s is a lease on %s; run the command on %s", path, machine, machine)
		}
		path = target
	}
	if sub != "check" {
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("%s does not exist", path)
			}
			return "", err
		}
	}
	return path, nil
}

type guardedJSON struct {
	Guarded  bool   `json:"guarded"`
	Checkout string `json:"checkout,omitempty"`
}

// leaseGuarded is status --guarded: whether --path is in a guarded
// checkout, from this machine's config only. It never contacts the
// daemon or the hub, so a caller can skip unguarded checkouts cheaply.
func leaseGuarded(f leaseFlags, env []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "agentbus lease status: %s\n", err)
		return 1
	}
	cfg, err := hubSettings(env)
	if err != nil {
		return fail(err)
	}
	path, err := resolveLeasePath("status", f, cfg, env)
	if err != nil {
		return fail(err)
	}
	root, err := checkout.Resolve(path, cfg.LeaseCheckouts, env)
	if err != nil {
		return fail(err)
	}
	out := guardedJSON{Guarded: root != ""}
	if out.Guarded {
		machine, err := leaseMachine(cfg, env)
		if err != nil {
			return fail(err)
		}
		out.Checkout = machine + ":" + root
	}
	switch {
	case f.jsonOut:
		writeJSON(stdout, out)
	case out.Guarded:
		fmt.Fprintln(stdout, out.Checkout)
	default:
		fmt.Fprintf(stdout, "%s is not in a guarded checkout\n", path)
	}
	return 0
}

type checkJSON struct {
	Allowed  bool   `json:"allowed"`
	Guarded  bool   `json:"guarded"`
	Checkout string `json:"checkout,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// printLease prints a lease reply. branch is the branch a claim read
// before it, named when the claim is granted.
func printLease(sub string, f leaseFlags, r lease.Reply, branch string, env []string, stdout, stderr io.Writer) int {
	if r.Result != lease.ResultGranted {
		branch = ""
	}
	switch {
	case sub == "check":
		return printCheck(f.jsonOut, r, stdout, stderr)
	case sub == "status":
		printStatusReply(f, r, env, stdout)
		return 0
	case f.jsonOut:
		writeJSON(stdout, struct {
			lease.Reply
			Branch string `json:"branch,omitempty"`
		}{r, branch})
		return 0
	}
	s := r.Lease
	switch r.Result {
	case lease.ResultGranted:
		line := "granted " + s.Checkout + " until " + clock(s.Holder.Deadline)
		if on := lease.OnBranch(branch); on != "" {
			line += "; " + on
		}
		if r.PreviousBranch != "" {
			line += fmt.Sprintf(" (you were on %s when you released at %s)", r.PreviousBranch, clock(r.ReleasedAt))
		}
		if s.State == lease.StateNeedsAdopt {
			line += " (needs-adopt: the tree is not clean; run agentbus lease adopt before changing it)"
		}
		fmt.Fprintln(stdout, line)
	case lease.ResultQueued:
		now := replyNow(r)
		line := fmt.Sprintf("queued for %s, position %d (holder %s)", s.Checkout, r.Position, holderLabel(s.Holder, now))
		if r.Asked != "" {
			line += "; asked " + r.Asked + " to finish up and release"
		}
		fmt.Fprintln(stdout, line)
		if s.Holder != nil {
			fmt.Fprintln(stdout, holderLine(s.Holder, now))
		}
		printWith(stdout, s.With)
	case lease.ResultPaused:
		fmt.Fprintf(stdout, "paused %s\n", s.Checkout)
		printWith(stdout, s.With)
	case lease.ResultUnshared:
		fmt.Fprintf(stdout, "unshared %s\n", strings.Join(f.with, ", "))
		printWith(stdout, s.With)
	case lease.ResultExtended:
		fmt.Fprintf(stdout, "extended until %s\n", clock(s.Holder.Deadline))
	case lease.ResultLeft:
		fmt.Fprintf(stdout, "left the queue for %s\n", s.Checkout)
	case lease.ResultReleased:
		printHandOnNeedsAdopt(stdout, s.Checkout, r)
	case lease.ResultTakenOver:
		fmt.Fprintf(stdout, "took over %s from %s (needs-adopt; backup %s)\n", s.Checkout, r.From, s.BackupRef)
		for _, skipped := range r.Skipped {
			fmt.Fprintf(stdout, "skipped gone waiter: %s\n", skipped)
		}
		switch r.Granted {
		case "":
			fmt.Fprintln(stdout, "next: run 'agentbus lease adopt' (then 'agentbus lease resume' to free it)")
		case lease.UserHolder:
			fmt.Fprintln(stdout, "granted to user (needs-adopt); run 'agentbus lease adopt'")
		default:
			fmt.Fprintf(stdout, "granted to %s (needs-adopt)\n", r.Granted)
		}
	}
	return 0
}

// statusJSON is the status --json shape: the stable lease.Status plus
// the daemon's effective lease_takeover ("log" or "on") and optional
// takeover_blocked diagnostic when overdue/dead.
type statusJSON struct {
	lease.Status
	Takeover        lease.TakeoverMode `json:"takeover,omitempty"`
	TakeoverBlocked string             `json:"takeover_blocked,omitempty"` //nolint:tagliatelle // stable status shape
}

// printStatusReply prints status: one object for a checkout, an array
// for --all, or text. Each object carries the takeover mode; text ends
// with it.
func printStatusReply(f leaseFlags, r lease.Reply, env []string, stdout io.Writer) {
	now := replyNow(r)
	switch {
	case f.jsonOut && f.all:
		out := make([]statusJSON, 0, len(r.Leases))
		for _, s := range r.Leases {
			out = append(out, statusJSON{
				Status:          s,
				Takeover:        r.Takeover,
				TakeoverBlocked: lease.TakeoverBlockedReason(s, r.Takeover, now),
			})
		}
		writeJSON(stdout, out)
	case f.jsonOut:
		s := r.Leases[0]
		writeJSON(stdout, statusJSON{
			Status:          s,
			Takeover:        r.Takeover,
			TakeoverBlocked: lease.TakeoverBlockedReason(s, r.Takeover, now),
		})
	default:
		printStatusText(r, env, stdout)
		if r.Takeover != "" {
			fmt.Fprintf(stdout, "takeover: %s\n", r.Takeover)
		}
	}
}

func printCheck(jsonOut bool, r lease.Reply, stdout, stderr io.Writer) int {
	s := r.Lease
	out := checkJSON{Allowed: r.Result == lease.ResultAllowed, Guarded: true, Checkout: s.Checkout}
	if !out.Allowed {
		out.Reason = denyReason(*s, r.Caller, replyNow(r))
	}
	if jsonOut {
		writeJSON(stdout, out)
	} else if !out.Allowed {
		fmt.Fprintf(stderr, "agentbus lease check: %s\n", out.Reason)
	}
	if out.Allowed {
		return checkAllowed
	}
	return checkDenied
}

// denyReason is the one-line reason lease check gives.
func denyReason(s lease.Status, caller string, now time.Time) string {
	const hint = "claim it with: agentbus lease claim --for <duration>"
	switch {
	case s.Holder == nil:
		return "nobody holds " + s.Checkout + "; " + hint
	case s.State == lease.StateNeedsAdopt && lease.SamePaneHandle(s.Holder.Handle, caller):
		return s.Checkout + " needs adopt before any change; run: agentbus lease adopt"
	case s.State == lease.StateNeedsAdopt:
		return s.Checkout + " needs adopt by " + holderLabel(s.Holder, now) + "; " + hint
	case s.Holder.Handle == lease.UserHolder:
		return s.Checkout + " is paused by the user; " + hint
	default:
		return s.Checkout + " is held by " + holderLabel(s.Holder, now) + "; " + hint
	}
}

// holderLabel is the holder, its bid end (and overdue time), and its pane state.
func holderLabel(h *lease.HolderView, now time.Time) string {
	out := who(h.Handle, h.Name)
	if h.Deadline != "" {
		out += ", bid ends " + clock(h.Deadline)
		if ov := lease.Overdue(h.Deadline, now); ov != "" {
			out += ", overdue by " + ov
		}
	}
	if h.Pane != "" {
		out += ", pane " + string(h.Pane)
	}
	return out
}

func holderLine(h *lease.HolderView, now time.Time) string {
	line := "holder: " + who(h.Handle, h.Name) + ", since " + clock(h.Since)
	if h.Deadline != "" {
		line += ", bid ends " + clock(h.Deadline)
		if ov := lease.Overdue(h.Deadline, now); ov != "" {
			line += ", overdue by " + ov
		}
	}
	if h.Pane != "" {
		line += ", pane " + string(h.Pane)
		if h.PaneDetail != "" {
			line += " (" + h.PaneDetail + ")"
		}
	}
	if h.Why != "" {
		line += ", why: " + h.Why
	}
	return line
}

func replyNow(r lease.Reply) time.Time {
	if r.Now != "" {
		if ts, err := time.Parse(time.RFC3339, r.Now); err == nil {
			return ts
		}
	}
	return time.Now()
}

func who(handle, name string) string {
	if name == "" {
		return handle
	}
	return name + " (" + handle + ")"
}

func printStatus(w io.Writer, s lease.Status, now time.Time, mode lease.TakeoverMode) {
	fmt.Fprintf(w, "%s: %s\n", s.Checkout, s.State)
	if h := s.Holder; h != nil {
		fmt.Fprintln(w, holderLine(h, now))
	}
	if reason := lease.TakeoverBlockedReason(s, mode, now); reason != "" {
		fmt.Fprintf(w, "takeover blocked: %s\n", reason)
	}
	if s.BackupRef != "" {
		fmt.Fprintf(w, "backup: %s\n", s.BackupRef)
	}
	printWith(w, s.With)
	if len(s.Queue) == 0 {
		return
	}
	fmt.Fprintln(w, "queue:")
	for i, q := range s.Queue {
		line := fmt.Sprintf("  %d. %s, for %s, since %s", i+1, who(q.Handle, q.Name), q.For, clock(q.Since))
		if q.Urgent {
			line += ", urgent"
		}
		fmt.Fprintln(w, line)
	}
}

// printWith prints the panes the user's pause is shared with.
func printWith(w io.Writer, with []string) {
	if len(with) > 0 {
		fmt.Fprintf(w, "with: %s\n", strings.Join(with, ", "))
	}
}

// clock renders an RFC3339 time as local HH:MM.
func clock(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ts
	}
	return t.Local().Format("15:04")
}

func writeJSON(w io.Writer, v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(w, "{\"error\": %q}\n", err.Error())
		return
	}
	fmt.Fprintln(w, string(data))
}
