package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/chorong-sh/chorong/factory/internal/agentbus"
	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/gate"
	"github.com/chorong-sh/chorong/factory/internal/gh"
	"github.com/chorong-sh/chorong/factory/internal/herdr"
	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/start"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

// laneStartInput is what runStart already resolved before lanes apply.
type laneStartInput struct {
	st        *store.Store
	cfg       *config.Config
	it        source.Item
	src       config.Source
	caller    string
	callerBus string
	machine   string // --machine, a lane name or a lane machine. Empty picks a lane.
}

// laneChoice is the lane start uses and the gate result Start sees.
type laneChoice struct {
	view    laneView
	gateRes gate.Result
	// chosen is false when no lane passed and view is only shown in the
	// blocked plan.
	chosen bool
}

// runLaneStart routes the item to its lanes, checks the global gate once,
// then checks each lane in preference order and takes the first that
// passes. The plan, the claim, and every herdr call for the worker use
// that lane. No passing lane is a gate refusal that names each lane.
func runLaneStart(ctx context.Context, cmd *cobra.Command, in laneStartInput, opts start.Options) error {
	routed, err := in.cfg.RouteLanes(in.it.Labels)
	if err != nil {
		return fmt.Errorf("start %s: %w", in.it.ID, err)
	}
	if in.machine != "" {
		lane, err := in.cfg.PickLane(in.machine, routed)
		if err != nil {
			return fmt.Errorf("start %s: %w", in.it.ID, err)
		}
		routed = []config.Lane{lane}
	}
	snap, err := loadSnapshot(ctx, in.st, in.src)
	if err != nil {
		return err
	}
	exec := newCommandExec()
	if exec == nil {
		return errors.New("start: expected an executor, found nil")
	}
	owner, err := start.LeaseOwner(in.it, in.src, in.src.Kind)
	if err != nil {
		return err //nolint:wrapcheck // internal factory error already carries context
	}
	env := laneEnv{exec: exec, cfg: in.cfg, localTabs: snap.Tabs, localLoaded: true, owner: owner}
	choice, err := chooseLane(ctx, env, in, routed, snap.OpenPRs, opts)
	if err != nil {
		return err
	}
	if choice.chosen {
		snap, err = withLaneSessions(ctx, snap, choice.view)
		if err != nil {
			return err
		}
	}
	backend, err := oneSource(in.cfg, in.it.Source)
	if err != nil {
		return err
	}
	host, err := startHostname()
	if err != nil {
		return err
	}
	starter := &start.Starter{
		Src:      backend,
		Cfg:      config.LaneSource(in.src, choice.view.lane),
		Kind:     in.src.Kind,
		Defaults: in.cfg.Defaults,
		Rules:    in.cfg.AgentRules,
		Store:    in.st,
		Hostname: host,
		Now:      nowUTC,
		Out:      cmd.OutOrStdout(),
		Caller:   in.caller,
		Lane:     choice.view.lane.Name,
		Machine:  choice.view.lane.Machine,
		Wake:     promptWaker(in.cfg, exec),

		CallerBus: resolveCallerBus(ctx, in.cfg, exec, in.callerBus),
		Sleep:     startSleep,
	}
	if !choice.view.lane.Remote() {
		starter.Stash = gate.GitStashCount(exec)
		starter.LeaseStatus = gate.LeaseReader(agentbus.NewClient(exec, "agentbus"))
		starter.WorktreeAdd = gate.GitWorktreeAdd(exec)
		starter.WorktreeRemove = gate.GitWorktreeRemove(exec)
		starter.BranchDelete = gate.GitBranchDelete(exec)
	}
	agent, err := start.NewHerdr(choice.view.client)
	if err != nil {
		return err //nolint:wrapcheck // internal factory error already carries context
	}
	starter.Herdr = agent
	return starter.Start(ctx, in.it.ID, snap, choice.gateRes, opts) //nolint:wrapcheck // propagate context cancellation
}

// chooseLane checks the global gate and then each routed lane in order.
// The first lane that passes is used. --force takes the first lane that
// answered, without its gate. When no lane passes, the result is a refusal
// that names the global reasons and every lane, and the plan shows the
// first lane that answered, or the first routed lane.
func chooseLane(ctx context.Context, env laneEnv, in laneStartInput, routed []config.Lane, pulls []gh.PR, opts start.Options) (laneChoice, error) {
	if len(routed) == 0 {
		return laneChoice{}, fmt.Errorf("start %s: expected at least one lane, found none", in.it.ID)
	}
	claims, err := in.st.ActiveClaims(ctx)
	if err != nil {
		return laneChoice{}, err //nolint:wrapcheck // propagate context cancellation
	}
	itemDone, err := gateItemDone(ctx, in.st, in.cfg, claims)
	if err != nil {
		return laneChoice{}, err
	}
	started, err := in.st.LastStartedAt(ctx, in.it.Source)
	if err != nil {
		return laneChoice{}, err //nolint:wrapcheck // propagate context cancellation
	}
	defaults := in.cfg.Defaults
	defaults.MinStartInterval = in.src.EffectiveMinStartInterval(in.cfg.Defaults.MinStartInterval)
	env.claims = claims
	globalIn := globalInputs(in.cfg, env.localTabs, claims, pulls, started, nil, itemDone)
	globalIn.SkipMaxInFlight = opts.FixPass
	global := gate.CheckGlobal(globalIn, defaults)
	var lines []string
	var shown *laneView
	for _, lane := range routed {
		view, err := env.check(ctx, lane)
		if err != nil {
			return laneChoice{}, err
		}
		if view.result.Skipped == "" && shown == nil {
			shown = &view
		}
		if view.result.OK || (opts.Force && view.result.Skipped == "") {
			return laneChoice{view: view, gateRes: global, chosen: true}, nil
		}
		lines = append(lines, "lane "+view.result.Line())
	}
	if opts.Force {
		return laneChoice{}, fmt.Errorf("start %s: expected a lane that answers, found none: %s", in.it.ID, strings.Join(lines, "; "))
	}
	if shown == nil {
		shown = &laneView{lane: routed[0], client: herdr.NewClient(env.exec, "herdr").OnMachine(routed[0].Machine)}
	}
	reasons := append(append([]string{}, global.Reasons...), lines...)
	return laneChoice{view: *shown, gateRes: gate.Result{
		OK:                 false,
		Reasons:            reasons,
		InFlight:           global.InFlight,
		Claims:             global.Claims,
		OpenPRs:            global.OpenPRs,
		Overlap:            global.Overlap,
		ExcludedClaims:     global.ExcludedClaims,
		ExcludedDoneClaims: global.ExcludedDoneClaims,
		MaxInFlight:        global.MaxInFlight,
		Notes:              global.Notes,
	}}, nil
}
