package main

import (
	"context"
	"fmt"
	"io"

	"github.com/chorong-sh/chorong/agentbus/internal/checkout"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
)

const oldDaemonHandOnMsg = "running daemon is older than this CLI and does not support handing on a needs-adopt lease; restart it with 'agentbus service restart' (the lease stays needs-adopt)"

// leaseRelease runs release's git steps here, on the checkout's machine,
// between telling the daemon the release began and that it is done. It
// reads lease-status first so a needs-adopt lease takes the dedicated
// lease-hand-on op without sending lease-release-begin or lease-release
// to an older daemon that would drop needs-adopt. For non-needs-adopt
// leases, the clean check runs before lease-release-begin; a failed
// switch puts the lease back to held; a failed pull is reported and the
// release goes ahead.
func leaseRelease(ctx context.Context, f leaseFlags, largs lease.Args, env []string, stdout, stderr io.Writer) int {
	root := checkoutRoot(largs.Checkout)
	call := leaseCaller(ctx, "release", &largs, env, stderr)
	status, ok := call("lease-status")
	if !ok {
		return 1
	}
	state := leaseStatusState(status)
	if state == lease.StateNeedsAdopt {
		return handOnNeedsAdopt(ctx, f, &largs, env, stdout, stderr)
	}
	checkedClean := false
	if state != lease.StateFree && state != lease.StatePaused {
		if !cleanTree("release", root, env, stderr) {
			return 1
		}
		checkedClean = true
	}
	begun, ok := call("lease-release-begin")
	if !ok {
		return 1
	}
	if begun.Lease != nil && begun.Lease.State == lease.StateNeedsAdopt {
		return handOnNeedsAdopt(ctx, f, &largs, env, stdout, stderr)
	}
	if !checkedClean && !cleanTree("release", root, env, stderr) {
		call("lease-release-abort")
		return 1
	}
	return handBack(handOff{sub: "release", verb: "released", abortOp: "lease-release-abort", doneOp: "lease-release"}, call, f, &largs, env, stdout, stderr)
}

func leaseStatusState(r *lease.Reply) lease.State {
	if r == nil {
		return ""
	}
	if len(r.Leases) > 0 {
		return r.Leases[0].State
	}
	if r.Lease != nil {
		return r.Lease.State
	}
	return ""
}

// handOnNeedsAdopt passes a needs-adopt lease on without running any git
// or clean checks. It sends lease-hand-on so a daemon that predates
// needs-adopt hand-on rejects the op without mutating the lease.
func handOnNeedsAdopt(ctx context.Context, f leaseFlags, largs *lease.Args, env []string, stdout, stderr io.Writer) int {
	resp, code := callDaemon(ctx, env, daemon.Request{Op: "lease-hand-on", Env: env, Lease: largs}, stderr)
	if code != 0 {
		return 1
	}
	if !resp.OK || resp.Lease == nil {
		if resp.Error == "unknown op" {
			fmt.Fprintf(stderr, "agentbus lease release: %s\n", oldDaemonHandOnMsg)
			return 1
		}
		fmt.Fprintf(stderr, "agentbus lease release: %s\n", resp.Error)
		return 1
	}
	r := resp.Lease
	if f.jsonOut {
		writeJSON(stdout, struct {
			*lease.Reply
			GrantedTo string `json:"granted_to"` //nolint:tagliatelle // matches the release --json shape
		}{r, r.Granted})
		return 0
	}
	printHandOnNeedsAdopt(stdout, largs.Checkout, *r)
	return 0
}

func printHandOnNeedsAdopt(stdout io.Writer, checkout string, r lease.Reply) {
	for _, handle := range r.Skipped {
		fmt.Fprintf(stdout, "skipped %s (pane gone)\n", handle)
	}
	if r.Granted != "" {
		fmt.Fprintf(stdout, "handed on %s (needs-adopt); granted to %s\n", checkout, who(r.Granted, r.Lease.Holder.Name))
	} else {
		fmt.Fprintf(stdout, "handed on %s (needs-adopt); nobody waiting, unassigned\n", checkout)
	}
}

// leaseResume is release for the user: the daemon checks the caller is
// the user first, then the same clean check and git steps run here.
// --as-is skips the git steps but still refuses a dirty tree. A user
// still queued withdraws the pause and the tree is not looked at.
func leaseResume(ctx context.Context, f leaseFlags, largs lease.Args, env []string, stdout, stderr io.Writer) int {
	root := checkoutRoot(largs.Checkout)
	largs.AsIs = f.asIs
	call := leaseCaller(ctx, "resume", &largs, env, stderr)
	begun, ok := call("lease-resume-begin")
	if !ok {
		return 1
	}
	if begun.Result == lease.ResultLeft {
		fmt.Fprintf(stdout, "withdrew your queued pause of %s\n", largs.Checkout)
		return 0
	}
	if !cleanTree("resume", root, env, stderr) {
		call("lease-resume-abort")
		return 1
	}
	return handBack(handOff{sub: "resume", verb: "resumed", abortOp: "lease-resume-abort", doneOp: "lease-resume", asIs: f.asIs}, call, f, &largs, env, stdout, stderr)
}

// cleanTree refuses, listing why, a dirty tree or one with a rebase,
// merge, cherry-pick or revert in progress.
func cleanTree(sub, root string, env []string, stderr io.Writer) bool {
	tree, err := checkout.Inspect(root, env)
	if err != nil {
		fmt.Fprintf(stderr, "agentbus lease %s: %s\n", sub, err)
		return false
	}
	if tree.Operation != "" {
		fmt.Fprintf(stderr, "agentbus lease %s: %s in progress in %s; finish or abort it first\n", sub, tree.Operation, root)
		return false
	}
	if len(tree.Changed) > 0 {
		fmt.Fprintf(stderr, "agentbus lease %s: %s is not clean; commit or remove these first:\n", sub, root)
		for _, line := range tree.Changed {
			fmt.Fprintf(stderr, "  %s\n", line)
		}
		return false
	}
	return true
}

// handOff names one way of giving the checkout back.
type handOff struct {
	sub, verb       string
	abortOp, doneOp string
	// asIs skips the switch and pull.
	asIs bool
}

// handBack switches to the default branch and pulls (unless as-is),
// tells the daemon, and prints who got the checkout. A failed switch
// aborts and the hold stays; a failed pull is reported and the hand-off
// goes ahead.
func handBack(h handOff, call func(op string) (*lease.Reply, bool), f leaseFlags, largs *lease.Args, env []string, stdout, stderr io.Writer) int {
	root := checkoutRoot(largs.Checkout)
	var steps gitSteps
	var err error
	if h.asIs {
		steps, err = stayAsIs(root, env)
	} else {
		steps, err = switchAndPull(root, env)
	}
	if err != nil {
		fmt.Fprintf(stderr, "agentbus lease %s: %s\nthe lease is still yours\n", h.sub, err)
		call(h.abortOp)
		return 1
	}
	largs.PullError = steps.PullErr
	largs.Branch = steps.ToBranch
	if !steps.asIs && steps.FromBranch != steps.ToBranch {
		largs.FromBranch = steps.FromBranch
	}
	r, ok := call(h.doneOp)
	if !ok {
		return 1
	}
	if f.jsonOut {
		writeJSON(stdout, struct {
			*lease.Reply
			gitSteps
			GrantedTo string `json:"granted_to"` //nolint:tagliatelle // matches the step fields
		}{r, steps, r.Granted})
		return 0
	}
	steps.print(stdout)
	for _, handle := range r.Skipped {
		fmt.Fprintf(stdout, "skipped %s (pane gone)\n", handle)
	}
	if r.Granted != "" {
		fmt.Fprintf(stdout, "%s %s; granted to %s\n", h.verb, largs.Checkout, who(r.Granted, r.Lease.Holder.Name))
	} else {
		fmt.Fprintf(stdout, "%s %s; checkout free\n", h.verb, largs.Checkout)
	}
	return 0
}

// gitSteps is what the switch to the default branch and the pull did,
// for the step lines and --json. The pulled SHAs are short and equal
// when the pull found nothing new; both are empty when it failed.
//
//nolint:tagliatelle // snake_case like the stable status shape
type gitSteps struct {
	FromBranch string `json:"from_branch"`
	ToBranch   string `json:"to_branch"`
	PulledFrom string `json:"pulled_from,omitempty"`
	PulledTo   string `json:"pulled_to,omitempty"`
	PullErr    string `json:"pull_error,omitempty"`
	// asIs: resume --as-is skipped the switch and the pull.
	asIs bool
	// rebased: the pull replayed local commits, so it was no fast-forward.
	rebased bool
}

// switchAndPull switches root to the default branch and pulls. A failed
// switch is an error; a failed pull is recorded in the steps.
func switchAndPull(root string, env []string) (gitSteps, error) {
	from, err := checkout.Branch(root, env)
	if err != nil {
		return gitSteps{}, fmt.Errorf("read the current branch: %w", err)
	}
	to, err := checkout.SwitchDefault(root, env)
	if err != nil {
		return gitSteps{}, fmt.Errorf("switch to the default branch: %w", err)
	}
	s := gitSteps{FromBranch: from, ToBranch: to}
	before, err := checkout.Head(root, env)
	if err == nil {
		err = checkout.Pull(root, env)
	}
	var after string
	if err == nil {
		after, err = checkout.Head(root, env)
	}
	if err != nil {
		s.PullErr = err.Error()
		return s, nil
	}
	s.PulledFrom, s.PulledTo = before, after
	s.rebased = before != after && !checkout.IsAncestor(root, before, after, env)
	return s, nil
}

// stayAsIs records the branch resume --as-is leaves checked out.
func stayAsIs(root string, env []string) (gitSteps, error) {
	branch, err := checkout.Branch(root, env)
	if err != nil {
		return gitSteps{}, fmt.Errorf("read the current branch: %w", err)
	}
	return gitSteps{FromBranch: branch, ToBranch: branch, asIs: true}, nil
}

// print writes one line for the switch and one for the pull.
func (s gitSteps) print(w io.Writer) {
	switch {
	case s.asIs:
		fmt.Fprintf(w, "kept %s as is; no switch or pull\n", s.FromBranch)
		return
	case s.FromBranch == s.ToBranch:
		fmt.Fprintf(w, "already on %s\n", s.ToBranch)
	default:
		fmt.Fprintf(w, "switched %s -> %s\n", s.FromBranch, s.ToBranch)
	}
	switch {
	case s.PullErr != "":
		fmt.Fprintf(w, "pull failed: %s\n", s.PullErr)
	case s.PulledFrom == s.PulledTo:
		fmt.Fprintln(w, "pulled: already up to date")
	case s.rebased:
		fmt.Fprintf(w, "pulled: rebased %s -> %s\n", s.PulledFrom, s.PulledTo)
	default:
		fmt.Fprintf(w, "pulled: fast-forward %s..%s\n", s.PulledFrom, s.PulledTo)
	}
}
