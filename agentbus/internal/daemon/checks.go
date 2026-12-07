package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/dialog"
	"github.com/chorong-sh/chorong/agentbus/internal/hibernate"
	"github.com/chorong-sh/chorong/agentbus/internal/mailbox"
	"github.com/chorong-sh/chorong/pkg/hubcall"
	"github.com/chorong-sh/chorong/pkg/remotecall"
)

// Default scan settings for op dialogs.
const (
	DefaultDialogsParallel    = 8
	DefaultDialogsReadTimeout = 3 * time.Second
	DefaultDialogsTimeout     = 15 * time.Second
)

// DialogEntry describes one agent pane currently showing a dialog or input prompt.
type DialogEntry struct {
	Pane    string `json:"pane"`
	Name    string `json:"agent_name"` //nolint:tagliatelle // CLI JSON shape
	Handle  string `json:"handle,omitempty"`
	Machine string `json:"machine"`
	Rule    string `json:"rule"`
	Text    string `json:"text"`
}

// DialogsResult carries scan metadata for op dialogs.
type DialogsResult struct {
	Unread     []string `json:"unread,omitempty"`
	Partial    bool     `json:"partial,omitempty"`
	AgentsRead int      `json:"agentsRead,omitempty"`
	ScanMS     int64    `json:"scanMs,omitempty"`
}

func (s *server) dispatchChecks(req Request) Response {
	switch req.Op {
	case "held":
		return s.held(req)
	case "asks":
		return s.asks(req)
	default:
		return s.dialogs(req)
	}
}

func (s *server) held(req Request) Response {
	olderThan, err := nonNegativeDuration(req.OlderThan, "older-than")
	if err != nil {
		return Response{Error: err.Error()}
	}
	items := s.box.HeldMessages(mailbox.HeldFilter{
		OlderThan:  olderThan,
		Reasons:    req.Reasons,
		NotReasons: req.NotReasons,
		To:         req.To,
	})
	return Response{OK: true, HeldMessages: items}
}

func (s *server) asks(req Request) Response {
	unanswered, err := nonNegativeDuration(req.OlderThan, "unanswered")
	if err != nil {
		return Response{Error: err.Error()}
	}
	items := s.box.Asks(mailbox.AskFilter{
		Unanswered: unanswered,
		From:       req.From,
		To:         req.To,
	})
	return Response{OK: true, Asks: items}
}

func nonNegativeDuration(raw, flagName string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%s must be a non-negative duration", flagName)
	}
	return d, nil
}

func positiveCheckDuration(raw, flagName string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", flagName)
	}
	return d, nil
}

type dialogTarget struct {
	ad      adapter.Adapter
	sr      adapter.ScreenReader
	ag      adapter.Agent
	machine string
	pane    string
}

type dialogScanOptions struct {
	parallel       int
	readTimeout    time.Duration
	overallTimeout time.Duration
}

func (s *server) resolveDialogScanOptions(req Request) (dialogScanOptions, error) {
	if req.DialogsParallel < 0 {
		return dialogScanOptions{}, errors.New("dialogs_parallel must be positive")
	}
	readTimeout, err := positiveCheckDuration(req.DialogsReadTimeout, "dialogs_read_timeout")
	if err != nil {
		return dialogScanOptions{}, err
	}
	overallTimeout, err := positiveCheckDuration(req.Timeout, "timeout")
	if err != nil {
		return dialogScanOptions{}, err
	}
	return dialogScanOptions{
		parallel:       cmp.Or(req.DialogsParallel, s.dialogsParallel, DefaultDialogsParallel),
		readTimeout:    cmp.Or(readTimeout, s.dialogsReadTimeout, DefaultDialogsReadTimeout),
		overallTimeout: cmp.Or(overallTimeout, DefaultDialogsTimeout),
	}, nil
}

func (s *server) dialogs(req Request) Response {
	start := time.Now()
	rules, err := dialog.CompileRules(mergeDialogRules(s.dialogRules, req.DialogRules))
	if err != nil {
		return Response{Error: err.Error()}
	}
	opts, err := s.resolveDialogScanOptions(req)
	if err != nil {
		return Response{Error: err.Error()}
	}
	baseCtx := s.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	scanCtx, cancel := context.WithTimeout(baseCtx, opts.overallTimeout)
	defer cancel()

	targets, invPartial, err := s.collectDialogTargets(baseCtx, scanCtx, req.Machine)
	if err != nil {
		return Response{Error: err.Error()}
	}
	entries, unread, agentsRead, scanPartial, err := s.scanDialogTargets(
		baseCtx, scanCtx, targets, opts.parallel, opts.readTimeout, req.Machine, rules,
	)
	if err != nil {
		return Response{Error: err.Error()}
	}
	slices.SortFunc(entries, func(a, b DialogEntry) int {
		return cmp.Or(cmp.Compare(a.Machine, b.Machine), cmp.Compare(a.Pane, b.Pane), cmp.Compare(a.Handle, b.Handle))
	})
	slices.Sort(unread)
	return Response{
		OK:      true,
		Dialogs: entries,
		DialogsResult: &DialogsResult{
			Unread:     unread,
			Partial:    invPartial || scanPartial,
			AgentsRead: agentsRead,
			ScanMS:     time.Since(start).Milliseconds(),
		},
	}
}

func (s *server) collectDialogTargets(baseCtx, scanCtx context.Context, machineFilter string) ([]dialogTarget, bool, error) {
	targets, partial, _, err := s.listDialogTargets(baseCtx, scanCtx, machineFilter)
	return targets, partial, err
}

// listDialogTargets is collectDialogTargets that also reports whether an
// adapter listed only some of its machines. A pane missing from such a list
// may be there.
func (s *server) listDialogTargets(baseCtx, scanCtx context.Context, machineFilter string) (targets []dialogTarget, partial, warned bool, err error) {
	ads, err := s.reg.Usable(scanCtx)
	if err != nil {
		if baseCtx.Err() == nil && scanCtx.Err() != nil {
			return nil, true, false, nil
		}
		return nil, false, false, fmt.Errorf("usable adapters: %w", err)
	}
	if len(ads) == 0 && len(s.adapters) > 0 {
		return nil, false, false, errors.New("no adapter is reachable")
	}
	for _, ad := range ads {
		if scanCtx.Err() != nil && baseCtx.Err() == nil {
			return targets, true, warned, nil
		}
		sr, ok := adapter.AsScreenReader(ad)
		if !ok {
			continue
		}
		agents, adWarned, err := s.inventoryForDialogs(scanCtx, ad, machineFilter)
		if err != nil {
			if baseCtx.Err() == nil && scanCtx.Err() != nil {
				return targets, true, warned, nil
			}
			return nil, false, false, err
		}
		warned = warned || adWarned
		for _, ag := range agents {
			if !s.shouldScanDialog(ag, machineFilter) {
				continue
			}
			machine, pane := agentMachineAndPane(ag)
			targets = append(targets, dialogTarget{
				ad:      ad,
				sr:      sr,
				ag:      ag,
				machine: machine,
				pane:    pane,
			})
		}
	}
	return targets, false, warned, nil
}

func (s *server) shouldScanDialog(ag adapter.Agent, machineFilter string) bool {
	if ag.Kind == "" && ag.Status == "" {
		return false
	}
	if rec, asleep := s.reg.Hibernation(ag.Handle); asleep && hibernate.Asleep(rec.Status) {
		return false
	}
	if machineFilter != "" {
		machine, _ := agentMachineAndPane(ag)
		if machine != machineFilter {
			return false
		}
	}
	return true
}

// inventoryForDialogs is the adapter's agents. warned is true when the
// adapter listed only some of its machines.
func (s *server) inventoryForDialogs(ctx context.Context, ad adapter.Adapter, machineFilter string) (agents []adapter.Agent, warned bool, err error) {
	agents, invErr := ad.Inventory(ctx)
	if invErr == nil {
		return agents, false, nil
	}
	var warn *adapter.InventoryWarning
	if !errors.As(invErr, &warn) {
		return nil, false, fmt.Errorf("inventory: %w", invErr)
	}
	if machineFilter != "" {
		if msg, bad := machineInventoryError(warn.Lines, machineFilter); bad {
			return nil, false, errors.New(msg)
		}
	}
	return agents, true, nil
}

type dialogProbeOutcome struct {
	entry          DialogEntry
	matched        bool
	readOK         bool
	readTimedOut   bool
	overallExpired bool
	fatalErr       error
}

func (s *server) scanDialogTargets(
	baseCtx, scanCtx context.Context,
	targets []dialogTarget,
	parallel int,
	readTimeout time.Duration,
	machineFilter string,
	rules []dialog.Rule,
) ([]DialogEntry, []string, int, bool, error) {
	if len(targets) == 0 {
		return nil, nil, 0, false, nil
	}
	workers := min(max(parallel, 1), len(targets))
	workerCtx, cancelWorkers := context.WithCancel(scanCtx)
	defer cancelWorkers()

	var (
		mu         sync.Mutex
		nextIdx    int
		fatalErr   error
		partial    bool
		agentsRead int
		entries    []DialogEntry
		unread     []string
	)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if fatalErr != nil || nextIdx >= len(targets) {
					mu.Unlock()
					return
				}
				if workerCtx.Err() != nil {
					if scanCtx.Err() != nil && baseCtx.Err() == nil {
						partial = true
					}
					mu.Unlock()
					return
				}
				t := targets[nextIdx]
				nextIdx++
				mu.Unlock()

				out := s.scanOneDialog(baseCtx, scanCtx, workerCtx, t, readTimeout, machineFilter, rules)

				mu.Lock()
				switch {
				case out.fatalErr != nil:
					if fatalErr == nil {
						fatalErr = out.fatalErr
						cancelWorkers()
					}
				case out.overallExpired:
					partial = true
				case out.readTimedOut:
					unread = append(unread, t.ag.Handle)
				case out.readOK:
					agentsRead++
					if out.matched {
						entries = append(entries, out.entry)
					}
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return entries, unread, agentsRead, partial, fatalErr
}

func (s *server) scanOneDialog(
	baseCtx, scanCtx, workerCtx context.Context,
	t dialogTarget,
	readTimeout time.Duration,
	machineFilter string,
	rules []dialog.Rule,
) dialogProbeOutcome {
	readCtx, cancel := context.WithTimeout(workerCtx, readTimeout)
	defer cancel()

	screen, err := t.sr.ReadScreen(readCtx, t.ag.Handle)
	if err != nil {
		if baseCtx.Err() != nil {
			return dialogProbeOutcome{fatalErr: baseCtx.Err()}
		}
		if scanCtx.Err() != nil {
			return dialogProbeOutcome{overallExpired: true}
		}
		if readCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return dialogProbeOutcome{readTimedOut: true}
		}
		if remotecall.AsUnreachable(err) != nil && machineFilter != "" {
			return dialogProbeOutcome{fatalErr: fmt.Errorf("read screen: %w", err)}
		}
		return dialogProbeOutcome{}
	}
	match, matched := dialog.Detect(t.ag.Kind, screen, rules)
	if !matched {
		return dialogProbeOutcome{readOK: true}
	}
	name := ""
	if names := s.reg.NamesOf(t.ag.Handle); len(names) > 0 {
		name = names[0]
	}
	return dialogProbeOutcome{
		readOK:  true,
		matched: true,
		entry: DialogEntry{
			Pane:    t.pane,
			Name:    name,
			Handle:  t.ag.Handle,
			Machine: t.machine,
			Rule:    match.Rule,
			Text:    match.Text,
		},
	}
}

func mergeDialogRules(base, extra []config.DialogRule) []config.DialogRule {
	if len(extra) == 0 {
		return base
	}
	if len(base) == 0 {
		return extra
	}
	seen := make(map[string]bool, len(base))
	out := make([]config.DialogRule, 0, len(base)+len(extra))
	for _, r := range base {
		seen[r.Name+"\x00"+r.Pattern] = true
		out = append(out, r)
	}
	for _, r := range extra {
		k := r.Name + "\x00" + r.Pattern
		if !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	return out
}

func agentMachineAndPane(ag adapter.Agent) (machine, pane string) {
	m, _, p, err := hubcall.ParseHandle(ag.Handle)
	if err == nil {
		machine = m
		pane = p
	}
	if machine == "" {
		machine = hubcall.LocalMachine
	}
	if ag.PaneID != "" {
		pane = ag.PaneID
	}
	return machine, pane
}

func machineInventoryError(lines []string, machine string) (string, bool) {
	prefix := "machine " + machine + " "
	for _, line := range lines {
		if strings.HasPrefix(line, prefix) || strings.Contains(line, prefix) {
			return line, true
		}
	}
	return "", false
}
