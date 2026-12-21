package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/adapter/herdr"
	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/dialog"
	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
	"github.com/chorong-sh/chorong/agentbus/internal/hibernate"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/mailbox"
	"github.com/chorong-sh/chorong/agentbus/internal/memreport"
	"github.com/chorong-sh/chorong/pkg/hubcall"
	"github.com/chorong-sh/chorong/pkg/procinfo"
)

const (
	restartActor        = "agentbus restart"
	restartPollInterval = 200 * time.Millisecond
)

// RestartArgs carries the arguments of op restart.
type RestartArgs struct {
	Target         string              `json:"target"`
	Fresh          bool                `json:"fresh,omitempty"`
	Model          string              `json:"model,omitempty"`
	Machine        string              `json:"machine,omitempty"`
	HandoffTimeout string              `json:"handoffTimeout,omitempty"`
	NoHandoff      bool                `json:"noHandoff,omitempty"`
	NoResend       bool                `json:"noResend,omitempty"`
	DryRun         bool                `json:"dryRun,omitempty"`
	CallerPane     string              `json:"callerPane,omitempty"`
	DialogRules    []config.DialogRule `json:"dialogRules,omitempty"`
}

// RestartReply reports the result of op restart, including partial state on
// dry-run or failure after parking.
type RestartReply struct {
	Name          string                   `json:"name"`
	OldHandle     string                   `json:"old_handle,omitempty"` //nolint:tagliatelle // restart JSON shape
	NewHandle     string                   `json:"new_handle,omitempty"` //nolint:tagliatelle // restart JSON shape
	Fresh         bool                     `json:"fresh,omitempty"`
	DryRun        bool                     `json:"dry_run,omitempty"`        //nolint:tagliatelle // restart JSON shape
	LaunchCommand string                   `json:"launch_command,omitempty"` //nolint:tagliatelle // restart JSON shape
	Parked        bool                     `json:"parked,omitempty"`
	NextCommand   string                   `json:"next_command,omitempty"`  //nolint:tagliatelle // restart JSON shape
	FailedStep    string                   `json:"failed_step,omitempty"`   //nolint:tagliatelle // restart JSON shape
	ParkRefusals  []string                 `json:"park_refusals,omitempty"` //nolint:tagliatelle // restart JSON shape
	Delivered     []mailbox.RestartMessage `json:"delivered,omitempty"`
	Resent        []mailbox.RestartMessage `json:"resent,omitempty"`
	StillHeld     []mailbox.RestartMessage `json:"still_held,omitempty"` //nolint:tagliatelle // restart JSON shape
	NoResend      bool                     `json:"no_resend,omitempty"`  //nolint:tagliatelle // restart JSON shape
}

type restartTarget struct {
	name           string
	registeredName string
	handle         string
	machine        string
	pane           string
	names          []string
	agent          adapter.Agent
	proc           herdr.ForegroundProcess
}

func (s *server) restartAgent(req Request) Response {
	if req.Restart == nil || strings.TrimSpace(req.Restart.Target) == "" {
		return Response{Error: "restart needs a target name or handle"}
	}
	args := *req.Restart
	if args.Model != "" {
		if err := config.ValidateWakeModel(args.Model); err != nil {
			return Response{Error: err.Error()}
		}
	}
	handoffTimeout, err := parseRestartTimeout(args.HandoffTimeout, hibernate.DefaultHandoffTimeout)
	if err != nil {
		return Response{Error: err.Error()}
	}
	panes := s.restartPanes()
	if err := s.checkRestartUnsupportedScheme(args.Target); err != nil {
		return *err
	}
	if panes == nil {
		return Response{Error: "park: no pane adapter can control panes for restart", Restart: &RestartReply{FailedStep: "park"}}
	}
	tgt, respErr := s.resolveRestartTarget(req, args, panes)
	if respErr != nil {
		return *respErr
	}

	launchCmd, err := s.resolveRestartLaunch(tgt, args)
	if err != nil {
		return Response{
			Error: "relaunch: " + err.Error(),
			Restart: &RestartReply{
				Name:       tgt.name,
				OldHandle:  tgt.handle,
				Fresh:      args.Fresh,
				DryRun:     args.DryRun,
				FailedStep: "relaunch",
			},
		}
	}

	rules, err := dialog.CompileRules(mergeDialogRules(s.live.Load().dialogRules, args.DialogRules))
	if err != nil {
		return Response{Error: err.Error()}
	}

	if args.DryRun {
		return s.restartDryRun(tgt, args, panes, rules, launchCmd)
	}

	clk := s.restartClock()
	handoffSentAt := s.now().UTC()
	var handoffMsgID string
	var handoffRepliedAt time.Time
	if !args.NoHandoff {
		msgID, repliedAt, err := s.runRestartHandoff(tgt, panes, clk, handoffTimeout)
		if err != nil {
			return Response{
				Error: "handoff: " + err.Error(),
				Restart: &RestartReply{
					Name:          tgt.name,
					OldHandle:     tgt.handle,
					Fresh:         args.Fresh,
					LaunchCommand: launchCmd,
					FailedStep:    "handoff",
				},
			}
		}
		handoffMsgID = msgID
		handoffRepliedAt = repliedAt
		if refreshed, listed, rerr := panes.PaneAgent(s.ctx, tgt.handle); rerr == nil && listed && refreshed.Kind != "" {
			tgt.agent = refreshed
		}
	}

	facts, parkErr := s.checkRestartPark(tgt, panes, rules)
	if parkErr != nil {
		return Response{
			Error: "park: " + parkErr.Error(),
			Restart: &RestartReply{
				Name:          tgt.name,
				OldHandle:     tgt.handle,
				Fresh:         args.Fresh,
				LaunchCommand: launchCmd,
				FailedStep:    "park",
			},
		}
	}
	if len(facts.Reasons) > 0 {
		_ = s.logHibernate(eventlog.Event{
			Event:  eventlog.EventHibernateRefused,
			Name:   tgt.name,
			Detail: "refused",
			Reason: strings.Join(facts.Reasons, "; "),
		})
		return Response{
			Error: "park: " + strings.Join(facts.Reasons, "; "),
			Restart: &RestartReply{
				Name:          tgt.name,
				OldHandle:     tgt.handle,
				Fresh:         args.Fresh,
				LaunchCommand: launchCmd,
				FailedStep:    "park",
				ParkRefusals:  facts.Reasons,
			},
		}
	}

	tgt.proc = facts.Proc
	if updatedCmd, cerr := s.resolveRestartLaunch(tgt, args); cerr == nil {
		launchCmd = updatedCmd
	}

	rec := hibernate.Record{
		Handle:   tgt.handle,
		Pane:     tgt.pane,
		Kind:     tgt.agent.Kind,
		Session:  tgt.agent.SessionID,
		Cwd:      facts.Proc.Cwd,
		Argv:     facts.Proc.Argv,
		Names:    tgt.names,
		At:       s.now().UTC(),
		RSSBytes: facts.RSS,
		Hold:     true,
	}
	if err := s.parkForRestart(tgt, rec, panes, clk, facts.Proc.PID); err != nil {
		return Response{
			Error: "park: " + err.Error(),
			Restart: &RestartReply{
				Name:          tgt.name,
				OldHandle:     tgt.handle,
				Fresh:         args.Fresh,
				LaunchCommand: launchCmd,
				FailedStep:    "park",
			},
		}
	}

	parkedAt := s.now().UTC()
	deliveredBeforePark := s.box.DeliveredSince(tgt.handle, handoffSentAt, handoffMsgID)
	oldTurns, hasTranscript := s.box.ReadTranscript(tgt.agent)
	parkedBefore := s.box.QueuedIDs(tgt.registeredName, tgt.handle)

	nextCmd := "agentbus wake " + tgt.name
	if args.Fresh {
		nextCmd = launchCmd
	}

	newHandle, step, err := s.relaunchAndWait(tgt, args, panes, clk, launchCmd)
	if err != nil {
		return Response{
			Error: step + ": " + err.Error(),
			Restart: &RestartReply{
				Name:          tgt.name,
				OldHandle:     tgt.handle,
				Fresh:         args.Fresh,
				LaunchCommand: launchCmd,
				Parked:        true,
				NextCommand:   nextCmd,
				FailedStep:    step,
			},
		}
	}

	_ = s.box.FlushHandle(s.ctx, newHandle)

	unread := mailbox.UnreadAfterHandoff(deliveredBeforePark, oldTurns, hasTranscript, handoffRepliedAt)
	resent := make([]mailbox.RestartMessage, 0, len(unread))
	resentNewIDs := map[string]bool{}
	for _, u := range unread {
		if args.NoResend {
			resent = append(resent, mailbox.RestartMessage{
				ID:         u.ID,
				OriginalID: u.ID,
				From:       u.From,
				To:         tgt.name,
				State:      "not resent",
			})
			continue
		}
		rm, rerr := s.box.ResendToHolder(s.ctx, u.ID, cmp.Or(tgt.registeredName, newHandle), newHandle)
		if rerr != nil {
			resent = append(resent, mailbox.RestartMessage{
				ID:         u.ID,
				OriginalID: u.ID,
				From:       u.From,
				To:         tgt.name,
				State:      "resend failed: " + rerr.Error(),
			})
			continue
		}
		resentNewIDs[rm.ID] = true
		resent = append(resent, rm)
	}
	if len(resentNewIDs) > 0 {
		_ = s.box.FlushHandle(s.ctx, newHandle)
		for i, rm := range resent {
			if rm.ID != "" && resentNewIDs[rm.ID] {
				if rep := s.box.Report(s.ctx, rm.ID); rep.State != "" && rep.State != "unknown" {
					if rep.HeldReason != "" {
						resent[i].State = "held: " + rep.HeldReason
					} else {
						resent[i].State = rep.State
					}
				}
			}
		}
	}

	delivered, stillHeld := s.box.AccountRestartMessages(tgt.registeredName, tgt.handle, newHandle, parkedAt, parkedBefore, handoffMsgID, resentNewIDs)
	return Response{
		OK:     true,
		Name:   tgt.name,
		Handle: newHandle,
		Restart: &RestartReply{
			Name:          tgt.name,
			OldHandle:     tgt.handle,
			NewHandle:     newHandle,
			Fresh:         args.Fresh,
			LaunchCommand: launchCmd,
			Delivered:     delivered,
			Resent:        resent,
			StillHeld:     stillHeld,
			NoResend:      args.NoResend,
		},
	}
}

func (s *server) restartDryRun(tgt restartTarget, args RestartArgs, panes hibernate.RestartPanes, rules []dialog.Rule, launchCmd string) Response {
	facts, err := s.checkRestartPark(tgt, panes, rules)
	if err != nil {
		return Response{
			Error: "park: " + err.Error(),
			Restart: &RestartReply{
				Name:          tgt.name,
				OldHandle:     tgt.handle,
				Fresh:         args.Fresh,
				DryRun:        true,
				LaunchCommand: launchCmd,
				FailedStep:    "park",
			},
		}
	}
	reply := &RestartReply{
		Name:          tgt.name,
		OldHandle:     tgt.handle,
		Fresh:         args.Fresh,
		DryRun:        true,
		LaunchCommand: launchCmd,
		ParkRefusals:  facts.Reasons,
	}
	if len(facts.Reasons) > 0 {
		reply.FailedStep = "park"
		return Response{
			OK:      false,
			Error:   "park: " + strings.Join(facts.Reasons, "; "),
			Restart: reply,
		}
	}
	return Response{OK: true, Name: tgt.name, Handle: tgt.handle, Restart: reply}
}

func (s *server) resolveRestartTarget(req Request, args RestartArgs, panes hibernate.RestartPanes) (restartTarget, *Response) {
	callerMachine := hubcall.LocalMachine
	if caller, remote := s.remoteCaller(req.Env); remote {
		callerMachine = handleMachine(caller)
	}
	machineFilter := args.Machine
	if machineFilter == hubcall.LocalMachine {
		machineFilter = callerMachine
	}

	var handle, registeredName string
	switch {
	case strings.HasPrefix(args.Target, "herdr:"):
		handle = args.Target
		m, _, _, err := hubcall.ParseHandle(handle)
		if err != nil {
			return restartTarget{}, &Response{Error: err.Error(), State: UnknownTarget}
		}
		if machineFilter != "" && m != machineFilter {
			return restartTarget{}, &Response{Error: fmt.Sprintf("%s is on machine %s, not %s", handle, m, machineFilter)}
		}
	default:
		resolved, err := s.reg.Resolve(args.Target)
		if err == nil {
			handle = resolved
			registeredName = args.Target
			if scheme, ok := unsupportedHandleScheme(handle); ok {
				return restartTarget{}, &Response{
					Error:   fmt.Sprintf("restart is not supported for %s handle %s", scheme, handle),
					Restart: &RestartReply{Name: args.Target, OldHandle: handle, FailedStep: "park"},
				}
			}
			if machineFilter != "" && handleMachine(handle) != machineFilter {
				return restartTarget{}, &Response{Error: fmt.Sprintf("%s is on machine %s, not %s", args.Target, handleMachine(handle), machineFilter)}
			}
		} else if machineFilter != "" {
			probe := "herdr:" + machineFilter + "/_/" + args.Target
			ag, listed, perr := panes.PaneAgent(s.ctx, probe)
			if perr != nil {
				return restartTarget{}, &Response{
					Error:   fmt.Sprintf("park: cannot reach pane %s on %s: %v", args.Target, machineFilter, perr),
					Restart: &RestartReply{Name: args.Target, FailedStep: "park"},
				}
			}
			if !listed || ag.Kind == "" {
				return restartTarget{}, &Response{Error: fmt.Sprintf("no live agent in pane %s on %s", args.Target, machineFilter), State: UnknownTarget}
			}
			handle = ag.Handle
		} else {
			return restartTarget{}, &Response{Error: err.Error(), State: UnknownTarget}
		}
	}

	machine, _, pane, err := hubcall.ParseHandle(handle)
	if err != nil {
		return restartTarget{}, &Response{Error: fmt.Sprintf("park: invalid handle %s: %v", handle, err), Restart: &RestartReply{FailedStep: "park"}}
	}
	names := s.reg.NamesOf(handle)
	if registeredName == "" && len(names) > 0 {
		registeredName = names[0]
	}
	displayName := cmp.Or(registeredName, handle)

	if args.CallerPane != "" && machine == callerMachine && pane == args.CallerPane {
		return restartTarget{}, &Response{
			Error:   fmt.Sprintf("cannot restart %s from its own pane; run from another pane", displayName),
			Restart: &RestartReply{Name: displayName, OldHandle: handle, FailedStep: "park"},
		}
	}

	ag, listed, err := panes.PaneAgent(s.ctx, handle)
	if err != nil {
		return restartTarget{}, &Response{
			Error:   fmt.Sprintf("park: cannot inspect pane on %s: %v", machine, err),
			Restart: &RestartReply{Name: displayName, OldHandle: handle, FailedStep: "park"},
		}
	}
	if !listed || ag.Kind == "" {
		if rec, ok := s.reg.Hibernation(handle); ok && hibernate.Asleep(rec.Status) {
			return restartTarget{}, &Response{
				Error:   fmt.Sprintf("%s is already hibernated; run agentbus wake %s", displayName, displayName),
				Restart: &RestartReply{Name: displayName, OldHandle: handle, FailedStep: "park"},
			}
		}
		return restartTarget{}, &Response{
			Error:   fmt.Sprintf("park: no live agent in pane %s on %s", pane, machine),
			Restart: &RestartReply{Name: displayName, OldHandle: handle, FailedStep: "park"},
		}
	}

	info, err := panes.PaneProcessInfo(s.ctx, handle)
	if err != nil {
		return restartTarget{}, &Response{
			Error:   fmt.Sprintf("park: cannot read pane processes on %s: %v", machine, err),
			Restart: &RestartReply{Name: displayName, OldHandle: handle, FailedStep: "park"},
		}
	}
	proc, ok := hibernate.AgentProcess(info)
	if !ok {
		return restartTarget{}, &Response{
			Error:   "park: no foreground process in the pane",
			Restart: &RestartReply{Name: displayName, OldHandle: handle, FailedStep: "park"},
		}
	}
	return restartTarget{
		name:           displayName,
		registeredName: registeredName,
		handle:         handle,
		machine:        machine,
		pane:           pane,
		names:          names,
		agent:          ag,
		proc:           proc,
	}, nil
}

func (s *server) resolveRestartLaunch(tgt restartTarget, args RestartArgs) (string, error) {
	rec := hibernate.Record{
		Handle:  tgt.handle,
		Pane:    tgt.pane,
		Kind:    tgt.agent.Kind,
		Session: tgt.agent.SessionID,
		Cwd:     tgt.proc.Cwd,
		Argv:    tgt.proc.Argv,
		Names:   tgt.names,
		Hold:    true,
	}
	if !args.Fresh {
		if !s.box.HasWaker() {
			return "", errors.New("daemon has no waker")
		}
		model := s.box.ResolveWakeModel(rec, args.Model)
		return hibernate.WakeCommandWithModel(rec, model)
	}
	keys := make([]string, 0, 2+len(tgt.names))
	keys = append(keys, tgt.name, tgt.handle)
	keys = append(keys, tgt.names...)
	snap := s.live.Load()
	flags := hibernate.ResolveLaunchFlags(snap.restartLaunch, keys...)
	model := hibernate.ResolveFreshModel(args.Model, snap.wakeModelByName, rec, keys...)
	prompt := hibernate.FormatRestartPrompt(snap.restartPrompt, tgt.name)
	return hibernate.FreshCommand(rec, flags, model, prompt)
}

func (s *server) runRestartHandoff(tgt restartTarget, panes hibernate.RestartPanes, clk hibernate.Clock, timeout time.Duration) (string, time.Time, error) {
	sendTo := cmp.Or(tgt.registeredName, tgt.handle)
	res, err := s.box.PostHandoff(s.ctx, restartActor, sendTo, hibernate.DefaultHandoffRequest)
	if err != nil {
		return "", time.Time{}, err
	}
	deadline := clk.Now().Add(timeout)
	var repliedAt time.Time
	for {
		_ = s.box.FlushHandle(s.ctx, tgt.handle)
		answers, err := s.box.Replies(res.ID)
		if err != nil {
			return res.ID, time.Time{}, err
		}
		for _, ans := range answers {
			if ans.Addressed {
				repliedAt = s.now().UTC()
				break
			}
		}
		if !repliedAt.IsZero() {
			break
		}
		if !clk.Now().Before(deadline) {
			return res.ID, time.Time{}, fmt.Errorf("timed out after %s waiting for reply to %s", timeout, res.ID)
		}
		if err := clk.Sleep(s.ctx, restartPollInterval); err != nil {
			return res.ID, time.Time{}, err
		}
	}
	// Let the agent finish its tool turn and settle into idle/done before park checks.
	for {
		ag, listed, err := panes.PaneAgent(s.ctx, tgt.handle)
		if err != nil || !listed || hibernate.Resting(ag.Status) {
			return res.ID, repliedAt, nil
		}
		if !clk.Now().Before(deadline) {
			return res.ID, repliedAt, nil
		}
		if err := clk.Sleep(s.ctx, restartPollInterval); err != nil {
			return res.ID, repliedAt, err
		}
	}
}

func (s *server) checkRestartPark(tgt restartTarget, panes hibernate.RestartPanes, rules []dialog.Rule) (hibernate.ParkFacts, error) {
	st, err := s.leases.Status(lease.Args{All: true})
	if err != nil {
		return hibernate.ParkFacts{}, fmt.Errorf("read the lease table: %w", err)
	}
	return hibernate.CheckPark(s.ctx, hibernate.ParkCheckInput{
		Panes:       panes,
		Agent:       tgt.agent,
		Handle:      tgt.handle,
		Names:       tgt.names,
		Leases:      st.Leases,
		Exempt:      s.live.Load().hibernateExempt,
		DialogRules: rules,
		Local:       tgt.machine == hubcall.LocalMachine,
		Procs:       s.restartProcs(),
		Cwd:         s.restartCwd(),
		Self:        os.Getpid(),
	}), nil
}

func (s *server) parkForRestart(tgt restartTarget, rec hibernate.Record, panes hibernate.RestartPanes, clk hibernate.Clock, pid int) error {
	st, err := s.leases.Status(lease.Args{All: true})
	if err != nil {
		return fmt.Errorf("read the lease table: %w", err)
	}
	if reasons := hibernate.LeaseReasons(st.Leases, tgt.handle); len(reasons) > 0 {
		return errors.New(strings.Join(reasons, "; "))
	}
	if _, err := s.reg.BeginHibernation(rec); err != nil {
		return fmt.Errorf("write the hibernation record: %w", err)
	}
	if err := hibernate.StopPane(s.ctx, panes, clk, tgt.handle, tgt.agent.Kind, pid, 0); err != nil {
		_, _ = s.reg.EndHibernation(tgt.handle, hibernate.StatusStopFailed, err.Error())
		_ = s.logHibernate(eventlog.Event{
			Event:  eventlog.EventHibernateRefused,
			Name:   tgt.name,
			Detail: hibernate.StatusStopFailed,
			Reason: err.Error(),
		})
		return err
	}
	if _, err := s.reg.EndHibernation(tgt.handle, hibernate.StatusHibernated, ""); err != nil {
		return fmt.Errorf("mark the hibernation record: %w", err)
	}
	_ = s.logHibernate(eventlog.Event{
		Event:  eventlog.EventHibernated,
		Name:   tgt.name,
		Detail: memreport.HumanBytes(rec.RSSBytes) + " freed",
	})
	_ = panes.PaneRun(s.ctx, tgt.handle, hibernate.NoteCommand(tgt.name, true))
	return nil
}

func (s *server) relaunchAndWait(tgt restartTarget, args RestartArgs, panes hibernate.RestartPanes, clk hibernate.Clock, launchCmd string) (string, string, error) {
	if !args.Fresh {
		if _, err := s.box.WakeWithModel(s.ctx, tgt.handle, args.Model); err != nil {
			return "", "relaunch", err
		}
		return tgt.handle, "", nil
	}
	if a, listed, err := panes.PaneAgent(s.ctx, tgt.handle); err != nil {
		return "", "relaunch", fmt.Errorf("read the pane's agent: %w", err)
	} else if listed && a.Kind != "" && a.Handle != tgt.handle {
		return "", "relaunch", fmt.Errorf("pane already runs another session (%s); agent stays parked", a.Handle)
	}
	if info, err := panes.PaneProcessInfo(s.ctx, tgt.handle); err != nil {
		return "", "relaunch", fmt.Errorf("read the pane's processes: %w", err)
	} else if !info.AtShell() {
		return "", "relaunch", errors.New("pane is not at its shell; agent stays parked")
	}
	if err := panes.PaneRun(s.ctx, tgt.handle, launchCmd); err != nil {
		return "", "relaunch", err
	}

	timeout := s.live.Load().wakeTimeout
	if timeout <= 0 {
		timeout = hibernate.DefaultWakeTimeout
	}
	deadline := clk.Now().Add(timeout)
	for {
		if tgt.registeredName != "" {
			if h, err := s.reg.Resolve(tgt.registeredName); err == nil && h != "" && h != tgt.handle {
				return h, "", nil
			}
		} else {
			if a, listed, err := panes.PaneAgent(s.ctx, tgt.handle); err == nil && listed && a.Kind != "" && a.Handle != tgt.handle && hibernate.Resting(a.Status) {
				_ = s.reg.ClearHibernation(tgt.handle)
				return a.Handle, "", nil
			}
		}
		if !clk.Now().Before(deadline) {
			return "", "wait", fmt.Errorf("timed out after %s waiting for %s to register", timeout, tgt.name)
		}
		if err := clk.Sleep(s.ctx, restartPollInterval); err != nil {
			return "", "wait", err
		}
	}
}

func (s *server) checkRestartUnsupportedScheme(target string) *Response {
	if scheme, ok := unsupportedHandleScheme(target); ok {
		return &Response{
			Error:   fmt.Sprintf("restart is not supported for %s handle %s", scheme, target),
			Restart: &RestartReply{Name: target, OldHandle: target, FailedStep: "park"},
		}
	}
	if resolved, err := s.reg.Resolve(target); err == nil {
		if scheme, ok := unsupportedHandleScheme(resolved); ok {
			return &Response{
				Error:   fmt.Sprintf("restart is not supported for %s handle %s", scheme, resolved),
				Restart: &RestartReply{Name: target, OldHandle: resolved, FailedStep: "park"},
			}
		}
	}
	return nil
}

func unsupportedHandleScheme(handle string) (string, bool) {
	if !strings.Contains(handle, "/") {
		return "", false
	}
	scheme, ok := adapter.Scheme(handle)
	return scheme, ok && scheme != "herdr"
}

func (s *server) restartPanes() hibernate.RestartPanes {
	if s.restartPanesOverride != nil {
		return s.restartPanesOverride
	}
	for _, ad := range s.adapters {
		if p, ok := ad.(hibernate.RestartPanes); ok {
			return p
		}
	}
	return nil
}

func (s *server) restartClock() hibernate.Clock {
	if s.restartClockOverride != nil {
		return s.restartClockOverride
	}
	return hibernate.RealClock{}
}

func (s *server) restartProcs() func(context.Context) ([]procinfo.Process, error) {
	if s.restartProcsOverride != nil {
		return s.restartProcsOverride
	}
	return func(ctx context.Context) ([]procinfo.Process, error) {
		return procinfo.LocalTable().List(ctx) //nolint:wrapcheck // restart names the process table
	}
}

func (s *server) restartCwd() procinfo.CwdFunc {
	if s.restartCwdOverride != nil {
		return s.restartCwdOverride
	}
	return procinfo.LocalCwd
}

func parseRestartTimeout(raw string, def time.Duration) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("handoff-timeout %q must be a positive duration", raw)
	}
	return d, nil
}
