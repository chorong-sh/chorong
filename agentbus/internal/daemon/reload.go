package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/dialog"
	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
	"github.com/chorong-sh/chorong/agentbus/internal/hibernate"
	"github.com/chorong-sh/chorong/agentbus/internal/jobs"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/mailbox"
	"github.com/chorong-sh/chorong/pkg/notify"
)

// ReloadResult reports the outcome of a config reload.
type ReloadResult struct {
	Applied      []string `json:"applied"`
	NeedsRestart []string `json:"needs_restart"` //nolint:tagliatelle // CLI JSON shape
	Warnings     []string `json:"warnings,omitempty"`
}

// LiveConfig holds the daemon settings applied atomically on a config reload.
type LiveConfig struct {
	WakeModel            string
	WakeModelByName      []config.WakeModelRule
	WakeTimeout          time.Duration
	HibernateExempt      []string
	RestartLaunch        []config.RestartLaunchRule
	RestartPrompt        string
	ListLivenessMaxAge   time.Duration
	LeaseTiming          lease.Timing
	LeaseNotify          []string
	Notify               func(text string)
	HibernatePolicy      func(hibernate.Bus) *hibernate.Policy
	PolicyInterval       time.Duration
	KeepPolicy           bool
	HoldNoticeAfter      *time.Duration
	GoneAfter            *time.Duration
	VerifyDeliveryWithin *time.Duration
	AuthErrorPatterns    []string
	StaleComposerAfter   *time.Duration
	HibernateWarnWithin  *time.Duration
	JobPolicy            *jobs.Policy
	DialogRules          []config.DialogRule
	DialogsParallel      int
	DialogsReadTimeout   time.Duration
	DialogNotifier       notify.Notifier
	DialogRelayAfter     time.Duration
	ExpectReplySenders   []string
	Services             []config.ServiceConfig
	ApplyAdapters        func()
}

// liveSnapshot holds the immutable point-in-time server settings read by
// concurrent RPC handlers and background watchers via atomic.Pointer.
type liveSnapshot struct {
	timing             lease.Timing
	leaseNotify        []string
	notify             func(text string)
	dialogRules        []config.DialogRule
	dialogsParallel    int
	dialogsReadTimeout time.Duration
	wakeTimeout        time.Duration
	wakeModelByName    []config.WakeModelRule
	hibernateExempt    []string
	restartLaunch      []config.RestartLaunchRule
	restartPrompt      string
}

func snapshotFromConfig(cfg Config) *liveSnapshot {
	return &liveSnapshot{
		timing:             cfg.LeaseTiming.WithDefaults(),
		leaseNotify:        slices.Clone(cfg.LeaseNotify),
		notify:             cfg.Notify,
		dialogRules:        slices.Clone(cfg.DialogRules),
		dialogsParallel:    cfg.DialogsParallel,
		dialogsReadTimeout: cfg.DialogsReadTimeout,
		wakeTimeout:        cfg.WakeTimeout,
		wakeModelByName:    slices.Clone(cfg.WakeModelByName),
		hibernateExempt:    slices.Clone(cfg.HibernateExempt),
		restartLaunch:      slices.Clone(cfg.RestartLaunch),
		restartPrompt:      cfg.RestartPrompt,
	}
}

func snapshotFromLive(cfg LiveConfig) *liveSnapshot {
	return &liveSnapshot{
		timing:             cfg.LeaseTiming.WithDefaults(),
		leaseNotify:        slices.Clone(cfg.LeaseNotify),
		notify:             cfg.Notify,
		dialogRules:        slices.Clone(cfg.DialogRules),
		dialogsParallel:    cfg.DialogsParallel,
		dialogsReadTimeout: cfg.DialogsReadTimeout,
		wakeTimeout:        cfg.WakeTimeout,
		wakeModelByName:    slices.Clone(cfg.WakeModelByName),
		hibernateExempt:    slices.Clone(cfg.HibernateExempt),
		restartLaunch:      slices.Clone(cfg.RestartLaunch),
		restartPrompt:      cfg.RestartPrompt,
	}
}

func newLivePointer(snap *liveSnapshot) *atomic.Pointer[liveSnapshot] {
	p := new(atomic.Pointer[liveSnapshot])
	p.Store(snap)
	return p
}

// updateLive mutates a copy of the current liveSnapshot atomically. Used by
// internal tests that tweak a single setting directly on a server.
func (s *server) updateLive(fn func(*liveSnapshot)) {
	cur := *s.live.Load()
	fn(&cur)
	s.live.Store(&cur)
}

func (s *server) notifyUser(text string) {
	if fn := s.live.Load().notify; fn != nil {
		fn(text)
	}
}

// managedLoop runs at most one cancellable background goroutine at a time and
// waits for the previous run to stop before starting a replacement.
type managedLoop struct {
	parent context.Context
	mu     sync.Mutex
	closed bool
	cancel context.CancelFunc
	done   chan struct{}
}

func newManagedLoop(parent context.Context) *managedLoop {
	return &managedLoop{parent: parent}
}

func (m *managedLoop) Restart(fn func(ctx context.Context)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
	if m.closed || fn == nil || m.parent.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(m.parent)
	done := make(chan struct{})
	m.cancel = cancel
	m.done = done
	go func() {
		defer close(done)
		fn(ctx)
	}()
}

func (m *managedLoop) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
}

func (m *managedLoop) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.stopLocked()
}

func (m *managedLoop) stopLocked() {
	if m.cancel != nil {
		m.cancel()
		<-m.done
		m.cancel = nil
		m.done = nil
	}
}

func activeNotifier(n notify.Notifier) bool {
	if n == nil {
		return false
	}
	_, isNop := n.(notify.Nop)
	return !isNop
}

func (s *server) initManagedLoops(ctx context.Context, cfg Config) {
	s.dialogLoop = newManagedLoop(ctx)
	s.policyLoop = newManagedLoop(ctx)
	s.dialogRelayTicks = cfg.DialogRelayTicks
	s.dialogRelayLog = cfg.DialogRelayLog
	s.policyTicks = cfg.PolicyTicks

	if activeNotifier(cfg.DialogNotifier) {
		s.startDialogLoop(cfg.DialogNotifier, cfg.DialogRelayAfter, cfg.DialogRules)
	}
	if cfg.HibernatePolicy != nil {
		s.startPolicyLoop(cfg.HibernatePolicy, cfg.PolicyInterval)
	}
}

func (s *server) stopManagedLoops() {
	if s.dialogLoop != nil {
		s.dialogLoop.Close()
	}
	if s.policyLoop != nil {
		s.policyLoop.Close()
	}
}

func (s *server) startDialogLoop(notifier notify.Notifier, after time.Duration, rules []config.DialogRule) {
	watcher := s.newDialogWatcherFrom(notifier, after, rules, s.dialogRelayLog)
	s.dialogWatcher = watcher
	ticksOverride := s.dialogRelayTicks
	s.dialogLoop.Restart(func(ctx context.Context) {
		ticks, stop := tickerOr(ticksOverride, defaultDialogRelayInterval)
		defer stop()
		watcher.watch(ctx, ticks)
	})
}

func (s *server) startPolicyLoop(build func(hibernate.Bus) *hibernate.Policy, interval time.Duration) {
	pol := s.newPolicy(build)
	ticksOverride := s.policyTicks
	every := cmp.Or(interval, time.Minute)
	s.policyLoop.Restart(func(ctx context.Context) {
		ticks, stop := tickerOr(ticksOverride, every)
		defer stop()
		pol.Watch(ctx, ticks)
	})
}

func (s *server) watchReloadSignals(ctx context.Context, sigs <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-sigs:
			_, _ = s.reloadConfig(ctx, "sighup")
		}
	}
}

func (s *server) handleReloadConfig() Response {
	res, err := s.reloadConfig(s.ctx, "reload-config")
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Reload: &res}
}

func (s *server) reloadConfig(ctx context.Context, trigger string) (ReloadResult, error) {
	if s.reloadFn == nil {
		return ReloadResult{}, errors.New("config reload is not configured on this daemon")
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	liveCfg, res, err := s.reloadFn(ctx)
	if err != nil {
		_ = s.log.Append(eventlog.Event{
			Event:  eventlog.EventConfigReload,
			Actor:  "daemon",
			Detail: "reload failed via " + trigger,
			Reason: err.Error(),
		})
		return ReloadResult{}, err
	}
	s.applyLiveConfig(liveCfg)
	if res.Applied == nil {
		res.Applied = []string{}
	}
	if res.NeedsRestart == nil {
		res.NeedsRestart = []string{}
	}
	_ = s.log.Append(eventlog.Event{
		Event:  eventlog.EventConfigReload,
		Actor:  "daemon",
		Detail: formatReloadLogDetail(trigger, res),
	})
	return res, nil
}

func (s *server) applyLiveConfig(cfg LiveConfig) {
	snap := snapshotFromLive(cfg)
	s.live.Store(snap)

	s.reg.SetListMaxAge(cfg.ListLivenessMaxAge)
	s.applyServices(cfg.Services)
	s.box.ApplyReload(mailbox.ReloadConfig{
		WakeModel:            cfg.WakeModel,
		WakeModelByName:      cfg.WakeModelByName,
		HoldNoticeAfter:      cfg.HoldNoticeAfter,
		GoneAfter:            cfg.GoneAfter,
		VerifyDeliveryWithin: cfg.VerifyDeliveryWithin,
		AuthErrorPatterns:    cfg.AuthErrorPatterns,
		StaleComposerAfter:   cfg.StaleComposerAfter,
		HibernateWarnWithin:  cfg.HibernateWarnWithin,
		ExpectReplySenders:   cfg.ExpectReplySenders,
	})
	if cfg.JobPolicy != nil {
		s.jobs.SetPolicy(*cfg.JobPolicy)
	}
	if cfg.ApplyAdapters != nil {
		cfg.ApplyAdapters()
	}
	s.updateLeaseInterval(snap.timing.Interval)
	s.updateDialogWatcher(cfg.DialogNotifier, cfg.DialogRelayAfter, cfg.DialogRules)
	if !cfg.KeepPolicy && s.policyLoop != nil {
		if cfg.HibernatePolicy == nil {
			s.policyLoop.Stop()
		} else {
			s.startPolicyLoop(cfg.HibernatePolicy, cfg.PolicyInterval)
		}
	}
}

func (s *server) updateLeaseInterval(d time.Duration) {
	if s.leaseIntervalCh == nil || d <= 0 {
		return
	}
	select {
	case s.leaseIntervalCh <- d:
	default:
		select {
		case <-s.leaseIntervalCh:
		default:
		}
		select {
		case s.leaseIntervalCh <- d:
		default:
		}
	}
}

func (s *server) updateDialogWatcher(notifier notify.Notifier, after time.Duration, rawRules []config.DialogRule) {
	if s.dialogLoop == nil {
		return
	}
	if !activeNotifier(notifier) {
		s.dialogLoop.Stop()
		s.dialogWatcher = nil
		return
	}
	if s.dialogWatcher != nil {
		rules, err := dialog.CompileRules(rawRules)
		if err != nil && s.dialogRelayLog != nil {
			s.dialogRelayLog("dialog relay: compile rules: %v", err)
		}
		s.dialogWatcher.update(notifier, cmp.Or(after, DefaultDialogRelayAfter), rules)
		return
	}
	s.startDialogLoop(notifier, after, rawRules)
}

func formatReloadLogDetail(trigger string, res ReloadResult) string {
	var parts []string
	if len(res.Applied) > 0 {
		parts = append(parts, "applied="+strings.Join(res.Applied, ","))
	}
	if len(res.NeedsRestart) > 0 {
		parts = append(parts, "needs_restart="+strings.Join(res.NeedsRestart, ","))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("reloaded via %s: no changes", trigger)
	}
	return fmt.Sprintf("reloaded via %s: %s", trigger, strings.Join(parts, "; "))
}
