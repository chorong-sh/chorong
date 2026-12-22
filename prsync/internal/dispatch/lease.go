package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/herdr"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
	"github.com/chorong-sh/chorong/prsync/internal/scan"
	executor "github.com/jaeyeom/go-cmdexec"
)

// SignalLease holds the dispatch checkout when its agentbus workdir
// lease is not free, or, with gate_lease=required, cannot be read.
const SignalLease = "lease"

// ErrAgentbusMissing is returned by a LeaseSource when agentbus is not
// installed.
var ErrAgentbusMissing = errors.New("agentbus not installed")

// ErrLeaseRequired is returned when parallel dispatch starts without
// gate_lease=required or an agentbus-guarded checkout.
var ErrLeaseRequired = errors.New("parallel dispatch requires agentbus lease")

// DispatchedTarget identifies an agent pane dispatched by prsync in
// this run. Empty Machine means the local server.
type DispatchedTarget struct {
	Machine string
	PaneID  string
}

// LeaseStatus is the part of `agentbus lease status --json` the gate reads.
type LeaseStatus struct {
	Checkout string       `json:"checkout"`
	State    string       `json:"state"`
	Holder   *LeaseHolder `json:"holder"`
}

// LeaseHolder is the lease holder. Since and Deadline are RFC 3339, or
// empty for the user's pause.
type LeaseHolder struct {
	Handle   string `json:"handle"`
	Name     string `json:"name"`
	Since    string `json:"since,omitempty"`
	Deadline string `json:"deadline"`
	Why      string `json:"why,omitempty"`
}

// LeaseSource reads the agentbus workdir lease of a checkout.
type LeaseSource interface {
	// Guarded reports whether checkout is in agentbus lease_checkouts.
	// It must not contact the agentbus daemon or hub.
	Guarded(ctx context.Context, checkout string) (bool, error)
	// Status is the checkout's lease.
	Status(ctx context.Context, checkout string) (LeaseStatus, error)
	// All is the hub's lease table, keyed by <machine>:<path> checkouts.
	All(ctx context.Context) ([]LeaseStatus, error)
}

// AgentbusLease reads the lease with the agentbus CLI.
type AgentbusLease struct {
	Exec executor.Executor
	Bin  string
}

// Guarded runs `agentbus lease status --guarded`, which answers from
// the local agentbus config without contacting the daemon or hub.
func (a AgentbusLease) Guarded(ctx context.Context, checkout string) (bool, error) {
	var out struct {
		Guarded bool `json:"guarded"`
	}
	if err := a.run(ctx, &out, "lease", "status", "--guarded", "--json", "--path", checkout); err != nil {
		return false, err
	}
	return out.Guarded, nil
}

// Status runs `agentbus lease status --json`.
func (a AgentbusLease) Status(ctx context.Context, checkout string) (LeaseStatus, error) {
	var out LeaseStatus
	if err := a.run(ctx, &out, "lease", "status", "--json", "--path", checkout); err != nil {
		return LeaseStatus{}, err
	}
	return out, nil
}

// All runs `agentbus lease status --all --json`.
func (a AgentbusLease) All(ctx context.Context) ([]LeaseStatus, error) {
	var out []LeaseStatus
	if err := a.run(ctx, &out, "lease", "status", "--all", "--json"); err != nil {
		return nil, err
	}
	return out, nil
}

func (a AgentbusLease) run(ctx context.Context, out any, args ...string) error {
	res, err := a.Exec.Execute(ctx, executor.ToolConfig{Command: a.Bin, Args: args, Timeout: probeTimeout})
	if err != nil {
		var notFound *executor.ExecutableNotFoundError
		if errors.As(err, &notFound) {
			return fmt.Errorf("%w: %w", ErrAgentbusMissing, err)
		}
		return fmt.Errorf("run %s: %w", a.Bin, err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("%s %s exited %d: %s", a.Bin, strings.Join(args[:2], " "), res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	if err := json.Unmarshal([]byte(res.Output), out); err != nil {
		return fmt.Errorf("decode %s %s: %w", a.Bin, strings.Join(args[:2], " "), err)
	}
	return nil
}

// leaseVerdict is the lease's verdict on the dispatch checkout for one
// sample. When read is true the lease decides and the tab signals are
// skipped; hold is set unless the lease is free (or, in parallel mode, held by
// an agent dispatched in this run). When read is false the tab signals apply,
// plus hold under gate_lease=required, and unavailable is set when the lease
// could not be read.
type leaseVerdict struct {
	read        bool
	free        bool
	status      LeaseStatus
	hold        *Busy
	unavailable *Unavailable
}

// resolveAndReadLease resolves policy's checkout for policy.targetRepo (so a
// PR in another repository does not wait on the main checkout's lease) and
// evaluates the resulting workdir lease.
func (s *snapshotProbes) resolveAndReadLease(ctx context.Context, h Herdr, policy gatePolicy, agents []herdr.Agent) (gatePolicy, leaseVerdict, error) {
	policy, preAll, allErr := s.resolvePolicyCheckout(ctx, h, policy, agents)
	if allErr != nil {
		if policy.parallel {
			if errors.Is(allErr, ErrAgentbusMissing) {
				return policy, leaseVerdict{}, fmt.Errorf("%w: %w", ErrLeaseRequired, allErr)
			}
			return policy, s.leaseUnreadable(ctx, policy, allErr), nil
		}
		return policy, s.leaseUnreadable(ctx, policy, allErr), nil
	}
	if policy.unguardedOther {
		return policy, leaseVerdict{}, nil
	}
	if policy.machine != "" && preAll != nil {
		return policy, s.remoteLeaseFromAll(policy, preAll), nil
	}
	verdict, err := s.lease(ctx, policy)
	if err != nil {
		return policy, leaseVerdict{}, err
	}
	return policy, verdict, nil
}

func (s *snapshotProbes) resolvePolicyCheckout(ctx context.Context, h Herdr, policy gatePolicy, agents []herdr.Agent) (gatePolicy, []LeaseStatus, error) {
	if policy.targetRepo == "" {
		return policy, nil, nil
	}
	if s.run.resolvedCheckoutKnown {
		policy.checkout = s.run.resolvedCheckout
		policy.leaseKey = s.run.resolvedLeaseKey
		policy.unguardedOther = s.run.resolvedUnguardedOther
		return policy, nil, nil
	}
	if policy.machine != "" {
		return s.resolveRemotePolicyCheckout(ctx, policy, agents)
	}
	return s.resolveLocalPolicyCheckout(ctx, h, policy, agents)
}

func (s *snapshotProbes) cacheResolvedCheckout(policy gatePolicy) {
	s.run.resolvedCheckoutKnown = true
	s.run.resolvedCheckout = policy.checkout
	s.run.resolvedLeaseKey = policy.leaseKey
	s.run.resolvedUnguardedOther = policy.unguardedOther
}

func (s *snapshotProbes) resolveLocalPolicyCheckout(ctx context.Context, h Herdr, policy gatePolicy, agents []herdr.Agent) (gatePolicy, []LeaseStatus, error) {
	if policy.repoCheckoutOK {
		if policy.parallel && s.Lease != nil && policy.leaseMode == "required" && s.differsFromMainRepo(policy) {
			guarded, err := s.leaseGuarded(ctx, policy.checkout)
			if err == nil && !guarded {
				policy.unguardedOther = true
			}
		}
		s.cacheResolvedCheckout(policy)
		return policy, nil, nil
	}
	differs := false
	if policy.checkout != "" {
		repo := s.checkoutRepo(policy.checkout)
		if repo == "" || repo == policy.targetRepo {
			s.cacheResolvedCheckout(policy)
			return policy, nil, nil
		}
		// PR's repo differs from the dispatch checkout's repo: never wait on
		// the main checkout's workdir lease.
		differs = true
		policy.checkout = ""
	} else {
		differs = s.differsFromMainRepo(policy)
	}

	// 1. Check current working directory when not using a fake repo resolver.
	if s.CheckoutRepo == nil {
		if dir := checkoutOfRepo(policy.targetRepo); dir != "" {
			policy.checkout = dir
			s.cacheResolvedCheckout(policy)
			return policy, nil, nil
		}
	}

	// 2. Check the PR's matched tab's cwd.
	if policy.targetPane != "" {
		paneAgents := agents
		if len(paneAgents) == 0 && h != nil {
			if list, ok := s.agentsForMachine(ctx, h, ""); ok {
				paneAgents = list
			}
		}
		if dir := s.targetPaneCheckout(paneAgents, "", policy.targetPane, policy.targetRepo); dir != "" {
			policy.checkout = dir
			if policy.parallel && differs && s.Lease != nil && policy.leaseMode == "required" {
				if guarded, err := s.leaseGuarded(ctx, dir); err == nil && !guarded {
					policy.unguardedOther = true
				}
			}
			s.cacheResolvedCheckout(policy)
			return policy, nil, nil
		}
	}

	// 3. Check agentbus lease_checkouts via Lease.All for a local checkout of targetRepo.
	if s.Lease != nil && policy.leaseMode != "off" {
		all, err := s.Lease.All(ctx)
		if err != nil {
			if !differs || errors.Is(err, ErrAgentbusMissing) {
				if differs {
					policy.unguardedOther = true
				}
				return policy, nil, nil
			}
			return policy, nil, err
		}
		for _, st := range all {
			entryMachine, entryPath, ok := strings.Cut(st.Checkout, ":")
			if !ok || entryPath == "" || slices.Contains(policy.cfgMachines, entryMachine) {
				continue
			}
			if s.checkoutRepo(entryPath) != policy.targetRepo {
				continue
			}
			guarded, gErr := s.Lease.Guarded(ctx, entryPath)
			if gErr == nil && guarded {
				policy.checkout = entryPath
				s.run.leaseGuardedKnown = true
				s.run.leaseGuarded = true
				s.cacheResolvedCheckout(policy)
				return policy, nil, nil
			}
		}
	}

	if differs {
		policy.unguardedOther = true
	}
	s.cacheResolvedCheckout(policy)
	return policy, nil, nil
}

func (s *snapshotProbes) resolveRemotePolicyCheckout(ctx context.Context, policy gatePolicy, agents []herdr.Agent) (gatePolicy, []LeaseStatus, error) {
	if policy.repoCheckoutOK {
		s.cacheResolvedCheckout(policy)
		return policy, nil, nil
	}
	differs := policy.checkout == "" || s.differsFromMainRepo(policy)
	if !differs {
		s.cacheResolvedCheckout(policy)
		return policy, nil, nil
	}
	policy.checkout = ""
	policy.leaseKey = ""

	// If the PR's tab on the remote machine sits inside a guarded checkout in
	// agentbus, gate on that checkout's lease.
	if s.Lease != nil && policy.leaseMode != "off" && policy.targetPane != "" {
		if agent, ok := findAgentForTarget(agents, policy.machine, policy.targetPane); ok && (agent.Cwd != "" || agent.ForegroundCwd != "") {
			all, err := s.Lease.All(ctx)
			if err != nil {
				return policy, nil, err
			}
			if matchPath, matchKey := matchRemoteLeaseByCwd(policy.machine, agent, all); matchKey != "" {
				policy.checkout = matchPath
				policy.leaseKey = matchKey
				s.cacheResolvedCheckout(policy)
				return policy, all, nil
			}
			policy.unguardedOther = true
			s.cacheResolvedCheckout(policy)
			return policy, all, nil
		}
	}

	policy.unguardedOther = true
	s.cacheResolvedCheckout(policy)
	return policy, nil, nil
}

func (s *snapshotProbes) differsFromMainRepo(policy gatePolicy) bool {
	if policy.targetRepo == "" || policy.localCheckout == "" {
		return false
	}
	mainRepo := s.checkoutRepo(policy.localCheckout)
	return mainRepo != "" && mainRepo != policy.targetRepo
}

func (s *snapshotProbes) checkoutRepo(dir string) string {
	if dir == "" {
		return ""
	}
	if s.run.repoOfDir != nil {
		if repo, ok := s.run.repoOfDir[dir]; ok {
			return repo
		}
	}
	var repo string
	if s.CheckoutRepo != nil {
		repo, _ = s.CheckoutRepo(dir)
	} else {
		repo, _ = scan.GitHubRepoFromCWD(dir)
	}
	if s.run.repoOfDir == nil {
		s.run.repoOfDir = make(map[string]string)
	}
	s.run.repoOfDir[dir] = repo
	return repo
}

func (s *snapshotProbes) targetPaneCheckout(agents []herdr.Agent, machine, paneID, wantRepo string) string {
	agent, ok := findAgentForTarget(agents, machine, paneID)
	if !ok {
		return ""
	}
	for _, dir := range []string{agent.Cwd, agent.ForegroundCwd} {
		if dir == "" {
			continue
		}
		if s.checkoutRepo(dir) != wantRepo {
			continue
		}
		if s.CheckoutRepo == nil {
			if top := gitTopLevel(dir); top != "" {
				return top
			}
		}
		return dir
	}
	return ""
}

func matchRemoteLeaseByCwd(machine string, agent herdr.Agent, all []LeaseStatus) (checkoutPath, leaseKey string) {
	prefix := machine + ":"
	for _, st := range all {
		entryPath, ok := strings.CutPrefix(st.Checkout, prefix)
		if !ok || entryPath == "" {
			continue
		}
		if !inDispatchCheckout(agent, entryPath) {
			continue
		}
		if len(entryPath) > len(checkoutPath) {
			checkoutPath = entryPath
			leaseKey = st.Checkout
		}
	}
	return checkoutPath, leaseKey
}

func (s *snapshotProbes) lease(ctx context.Context, policy gatePolicy) (leaseVerdict, error) {
	if policy.unguardedOther {
		return leaseVerdict{}, nil
	}
	if policy.parallel {
		return s.parallelLease(ctx, policy)
	}
	if s.Lease == nil || policy.checkout == "" || policy.leaseMode == "off" {
		return leaseVerdict{}, nil
	}
	if policy.machine != "" {
		return s.remoteLease(ctx, policy), nil
	}
	guarded, err := s.leaseGuarded(ctx, policy.checkout)
	if err == nil && !guarded {
		return leaseVerdict{}, nil
	}
	var st LeaseStatus
	if err == nil {
		st, err = s.Lease.Status(ctx, policy.checkout)
	}
	if err != nil {
		return s.leaseUnreadable(ctx, policy, err), nil
	}
	return s.leaseRead(policy, st), nil
}

func (s *snapshotProbes) parallelLease(ctx context.Context, policy gatePolicy) (leaseVerdict, error) {
	if policy.leaseMode != "required" {
		return leaseVerdict{}, fmt.Errorf("%w: gate_lease is %q, want required", ErrLeaseRequired, policy.leaseMode)
	}
	if s.Lease == nil || policy.checkout == "" {
		return leaseVerdict{}, fmt.Errorf("%w: no agentbus lease source or checkout resolved", ErrLeaseRequired)
	}
	if policy.machine != "" {
		all, err := s.Lease.All(ctx)
		if err != nil {
			if errors.Is(err, ErrAgentbusMissing) {
				return leaseVerdict{}, fmt.Errorf("%w: %w", ErrLeaseRequired, err)
			}
			return s.leaseUnreadable(ctx, policy, err), nil
		}
		s.run.leaseWarned = ""
		for _, st := range all {
			if st.Checkout == policy.leaseKey {
				return s.leaseRead(policy, st), nil
			}
		}
		return leaseVerdict{}, fmt.Errorf("%w: checkout %s is not guarded by agentbus", ErrLeaseRequired, policy.leaseKey)
	}
	guarded, err := s.leaseGuarded(ctx, policy.checkout)
	if err != nil {
		return leaseVerdict{}, fmt.Errorf("%w: %w", ErrLeaseRequired, err)
	}
	if !guarded {
		return leaseVerdict{}, fmt.Errorf("%w: checkout %s is not guarded by agentbus", ErrLeaseRequired, policy.checkout)
	}
	st, err := s.Lease.Status(ctx, policy.checkout)
	if err != nil {
		if errors.Is(err, ErrAgentbusMissing) {
			return leaseVerdict{}, fmt.Errorf("%w: %w", ErrLeaseRequired, err)
		}
		return s.leaseUnreadable(ctx, policy, err), nil
	}
	return s.leaseRead(policy, st), nil
}

// remoteLease is the verdict on another machine's checkout, read from
// the hub's lease table (`agentbus lease status --all`) by its
// <machine>:<path> key. A checkout missing from the table is not
// guarded.
func (s *snapshotProbes) remoteLease(ctx context.Context, policy gatePolicy) leaseVerdict {
	if policy.leaseKey == "" {
		return leaseVerdict{}
	}
	all, err := s.Lease.All(ctx)
	if err != nil {
		return s.leaseUnreadable(ctx, policy, err)
	}
	return s.remoteLeaseFromAll(policy, all)
}

func (s *snapshotProbes) remoteLeaseFromAll(policy gatePolicy, all []LeaseStatus) leaseVerdict {
	s.run.leaseWarned = ""
	for _, st := range all {
		if st.Checkout == policy.leaseKey {
			return s.leaseRead(policy, st)
		}
	}
	return leaseVerdict{}
}

func (s *snapshotProbes) leaseUnreadable(ctx context.Context, policy gatePolicy, err error) leaseVerdict {
	s.run.warnLease(ctx, err)
	out := leaseVerdict{unavailable: &Unavailable{Machine: policy.machine, Checkout: policy.checkout, Signal: SignalLease, Error: err.Error()}}
	if policy.leaseMode == "required" {
		out.hold = &Busy{Machine: policy.machine, Checkout: policy.checkout, Signal: SignalLease, Detail: "cannot read the lease: " + err.Error()}
	}
	return out
}

func (s *snapshotProbes) leaseRead(policy gatePolicy, st LeaseStatus) leaseVerdict {
	s.run.leaseWarned = ""
	out := leaseVerdict{read: true, free: st.State == "free", status: st}
	if policy.parallel {
		switch st.State {
		case "free":
			return out
		case "held", "releasing":
			if policy.isDispatched != nil && policy.isDispatched(policy.machine, st.Holder) {
				return out
			}
		}
		out.hold = &Busy{Machine: policy.machine, Checkout: policy.checkout, Signal: SignalLease, Detail: leaseDetail(st)}
		return out
	}
	if st.State != "free" {
		out.hold = &Busy{Machine: policy.machine, Checkout: policy.checkout, Signal: SignalLease, Detail: leaseDetail(st)}
	}
	return out
}

// holderMatchesTarget reports whether holder identifies target's herdr pane.
func holderMatchesTarget(holder *LeaseHolder, target DispatchedTarget) bool {
	if holder == nil || target.PaneID == "" {
		return false
	}
	handle := strings.TrimSpace(holder.Handle)
	if handle == "" {
		return false
	}
	machine := target.Machine
	if machine == "" {
		machine = "local"
	}
	if machine == "local" && handle == target.PaneID {
		return true
	}
	rest, ok := strings.CutPrefix(handle, "herdr:"+machine+"/")
	if !ok {
		return false
	}
	session, pane, ok := strings.Cut(rest, "/")
	return ok && session != "" && pane == target.PaneID
}

// parallelHeldByDispatchedAfterDirty re-checks the local lease after
// dirtyTreeReason observes a dirty working tree, avoiding a false gate_unsafe
// if an already-dispatched worker claimed the lease and wrote to disk between
// Status() and git status.
func (s *snapshotProbes) parallelHeldByDispatchedAfterDirty(ctx context.Context, policy gatePolicy) bool {
	if s.Lease == nil || policy.machine != "" || policy.isDispatched == nil {
		return false
	}
	st, err := s.Lease.Status(ctx, policy.checkout)
	if err != nil {
		return false
	}
	return (st.State == "held" || st.State == "releasing") && policy.isDispatched(policy.machine, st.Holder)
}

// leaseGuarded asks once per gate run whether checkout is guarded; an
// error is asked again on the next sample.
func (s *snapshotProbes) leaseGuarded(ctx context.Context, checkout string) (bool, error) {
	if s.run.leaseGuardedKnown {
		return s.run.leaseGuarded, nil
	}
	guarded, err := s.Lease.Guarded(ctx, checkout)
	if err != nil {
		return false, fmt.Errorf("lease guarded: %w", err)
	}
	s.run.leaseGuarded, s.run.leaseGuardedKnown = guarded, true
	return guarded, nil
}

// warnLease logs gate_lease_unavailable when the error changes.
func (r *gateRun) warnLease(ctx context.Context, err error) {
	if r.leaseWarned == err.Error() {
		return
	}
	r.leaseWarned = err.Error()
	runlog.FromContext(ctx).Warn("gate_lease_unavailable", "error", err.Error())
	writeStatus(ctx, "cannot read the agentbus lease ("+err.Error()+")")
}

// leaseDetail names the holder and the bid's end: "held by pm/foo
// until 14:20", "paused by user", or "needs-adopt by pm/foo".
func leaseDetail(st LeaseStatus) string {
	h := st.Holder
	switch {
	case h == nil:
		return st.State
	case st.State == "held":
		out := "held by " + leaseWho(h)
		if h.Deadline != "" {
			out += " until " + leaseClock(h.Deadline)
		}
		return out
	default:
		return st.State + " by " + leaseWho(h)
	}
}

func leaseWho(h *LeaseHolder) string {
	if h.Name != "" {
		return h.Name
	}
	return h.Handle
}

// leaseClock renders an RFC 3339 time as local HH:MM.
func leaseClock(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ts
	}
	return t.Local().Format("15:04")
}
