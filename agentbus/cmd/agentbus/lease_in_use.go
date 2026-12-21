package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/pkg/pathmatch"
)

// leaseInUseTimeout bounds the daemon/hub round trip for `lease in-use`,
// well within diskreclaim's 15-second check budget.
const leaseInUseTimeout = 5 * time.Second

const (
	inUseFound = 0
	inUseFree  = 1
	inUseError = 2
)

func isLeaseInUseCmd(args []string) bool {
	return len(args) >= 2 && args[0] == "lease" && args[1] == "in-use"
}

func oneLineError(err error) string {
	s := strings.ReplaceAll(err.Error(), "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

func leaseInUseFail(stderr io.Writer, msg string) int {
	msg = strings.ReplaceAll(msg, "\r\n", " ")
	msg = strings.ReplaceAll(msg, "\n", " ")
	msg = strings.ReplaceAll(msg, "\r", " ")
	fmt.Fprintf(stderr, "agentbus lease in-use: %s\n", strings.TrimSpace(msg))
	return inUseError
}

// leaseInUse implements `agentbus lease in-use <path>`:
// exit 0 when an active lease (held, paused, releasing, needs-adopt) on this
// machine covers <path>, exit 1 when none does, and exit 2 on any doubt.
// It is strictly read-only and never starts the daemon.
func leaseInUse(ctx context.Context, args, env []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lease in-use", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, "Usage: agentbus lease in-use <path>")
			return 0
		}
		return leaseInUseFail(stderr, oneLineError(err))
	}
	pos := fs.Args()
	if len(pos) == 0 || pos[0] == "" {
		return leaseInUseFail(stderr, "missing path")
	}
	if len(pos) > 1 {
		return leaseInUseFail(stderr, "expected one path argument")
	}

	target, err := pathmatch.Canonical(pos[0])
	if err != nil {
		return leaseInUseFail(stderr, oneLineError(err))
	}

	cfg, err := hubSettings(env)
	if err != nil {
		return leaseInUseFail(stderr, oneLineError(err))
	}
	thisMachine, err := leaseMachine(cfg, env)
	if err != nil {
		return leaseInUseFail(stderr, oneLineError(err))
	}

	timeout := leaseInUseTimeoutVal(ctx)
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if cfg.Hub != "" {
		var routeErr error
		callCtx, routeErr = leaseHubRouteWithin(callCtx, cfg, env, timeout, io.Discard)
		if routeErr != nil {
			return leaseInUseFail(stderr, oneLineError(routeErr))
		}
	}

	resp, err := dialBus(callCtx, env, daemon.Request{
		Op:    "lease-status",
		Lease: &lease.Args{All: true, NoPane: true},
	})
	if err != nil {
		return leaseInUseFail(stderr, oneLineError(err))
	}
	if !resp.OK || resp.Lease == nil {
		msg := resp.Error
		if msg == "" {
			msg = "missing lease reply"
		}
		return leaseInUseFail(stderr, msg)
	}

	var doubt error
	for _, st := range resp.Lease.Leases {
		machine, root, ok := parseLeaseKey(st.Checkout)
		if !ok {
			if doubt == nil {
				doubt = fmt.Errorf("malformed lease checkout key %q", st.Checkout)
			}
			continue
		}
		if machine != thisMachine {
			continue
		}
		active, err := isActiveLeaseState(st.State)
		if err != nil {
			if doubt == nil {
				doubt = err
			}
			continue
		}
		if !active {
			continue
		}
		canonRoot, err := pathmatch.Canonical(root)
		if err != nil {
			if doubt == nil {
				doubt = err
			}
			continue
		}
		if pathmatch.Covers(canonRoot, target) {
			fmt.Fprintln(stdout, "in use: lease")
			return inUseFound
		}
	}
	if doubt != nil {
		return leaseInUseFail(stderr, oneLineError(doubt))
	}
	fmt.Fprintln(stdout, "not in use")
	return inUseFree
}

func isActiveLeaseState(state lease.State) (bool, error) {
	switch state {
	case lease.StateHeld, lease.StatePaused, lease.StateReleasing, lease.StateNeedsAdopt:
		return true, nil
	case lease.StateFree:
		return false, nil
	default:
		return false, fmt.Errorf("unknown lease state %q", state)
	}
}
