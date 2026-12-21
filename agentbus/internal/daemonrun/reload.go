package daemonrun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter/herdr"
	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/dialog"
	"github.com/chorong-sh/chorong/agentbus/internal/hibernate"
	"github.com/chorong-sh/chorong/agentbus/internal/jobs"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/pkg/notify"
	"golang.org/x/sys/unix"
)

// syncWriter serializes concurrent writes to stderr from request handlers,
// watchers, and config reloads.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p) //nolint:wrapcheck // transparent io.Writer wrapper
}

// startSIGHUPForwarder subscribes to SIGHUP and coalesces signals into a
// buffered channel until ctx ends. The returned stop function unsubscribes
// and waits for the forwarder goroutine to exit.
func startSIGHUPForwarder(ctx context.Context) (<-chan struct{}, func()) {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, unix.SIGHUP)
	out := make(chan struct{}, 1)
	fwdCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-fwdCtx.Done():
				return
			case <-sigCh:
				select {
				case out <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out, func() {
		signal.Stop(sigCh)
		cancel()
		<-done
	}
}

type configReloader struct {
	prefix        string
	env           []string
	sshAgentFlag  string
	stderr        io.Writer
	startupCfg    config.Config
	currentCfg    config.Config
	currentPolicy jobs.Policy
	herdrAdapter  *herdr.Adapter
	waker         *hibernate.Waker
	notifierOpts  notify.BuildOptions
}

func newConfigReloader(
	prefix string,
	env []string,
	sshAgentFlag string,
	startupCfg config.Config,
	initialPolicy jobs.Policy,
	herdrAd *herdr.Adapter,
	waker *hibernate.Waker,
	stderr io.Writer,
) *configReloader {
	return &configReloader{
		prefix:        prefix,
		env:           slices.Clone(env),
		sshAgentFlag:  sshAgentFlag,
		stderr:        stderr,
		startupCfg:    startupCfg,
		currentCfg:    startupCfg,
		currentPolicy: initialPolicy,
		herdrAdapter:  herdrAd,
		waker:         waker,
		notifierOpts:  notify.BuildOptions{Stderr: stderr},
	}
}

func (r *configReloader) reload(_ context.Context) (daemon.LiveConfig, daemon.ReloadResult, error) {
	newCfg, err := config.Load(r.env)
	if err != nil {
		r.logError(err)
		return daemon.LiveConfig{}, daemon.ReloadResult{}, err
	}
	if _, err := dialog.CompileRules(newCfg.DialogRules); err != nil {
		r.logError(err)
		return daemon.LiveConfig{}, daemon.ReloadResult{}, fmt.Errorf("dialog_rules: %w", err)
	}
	notifier, err := buildDaemonNotifier(newCfg.Notify, r.notifierOpts)
	if err != nil {
		r.logError(err)
		return daemon.LiveConfig{}, daemon.ReloadResult{}, err
	}
	pol, err := reloadJobsPolicy(r.env, newCfg)
	if err != nil {
		r.logError(err)
		return daemon.LiveConfig{}, daemon.ReloadResult{}, err
	}

	sshFlagPinned := r.sshAgentFlag != ""
	needsRestart := diffRestartOnlyKeys(r.startupCfg, newCfg, sshFlagPinned)
	applied := diffLiveKeys(r.currentCfg, newCfg, r.currentPolicy, pol, sshFlagPinned)

	notifyFn := notifyCallback(r.prefix, notifier, r.stderr)
	dialogNotifier, relayAfter := dialogRelayConfig(newCfg, notifier)
	keepPolicy := !hasPolicyChange(applied)
	var hibPol func(hibernate.Bus) *hibernate.Policy
	if !keepPolicy {
		hibPol = buildHibernatePolicy(r.prefix, r.startupCfg.IsTransportDisabled("herdr"), newCfg, r.stderr, false)
	}

	sshAgentSocket := newCfg.SSHAgentSocket
	if sshFlagPinned {
		sshAgentSocket = r.sshAgentFlag
	}
	live := daemon.LiveConfig{
		WakeModel:            newCfg.WakeModel,
		WakeModelByName:      slices.Clone(newCfg.WakeModelByName),
		WakeTimeout:          newCfg.WakeTimeout,
		HibernateExempt:      slices.Clone(newCfg.HibernateExempt),
		RestartLaunch:        slices.Clone(newCfg.RestartLaunch),
		RestartPrompt:        newCfg.RestartPrompt,
		ListLivenessMaxAge:   newCfg.ListLivenessMaxAge,
		LeaseTiming:          leaseTimingValue(newCfg),
		LeaseNotify:          slices.Clone(newCfg.LeaseNotify),
		Notify:               notifyFn,
		HibernatePolicy:      hibPol,
		PolicyInterval:       newCfg.Policy().Interval,
		KeepPolicy:           keepPolicy,
		HoldNoticeAfter:      cloneDurationPtr(newCfg.HoldNoticeAfter),
		GoneAfter:            cloneDurationPtr(newCfg.GoneAfter),
		VerifyDeliveryWithin: cloneDurationPtr(newCfg.VerifyDeliveryWithin),
		AuthErrorPatterns:    cloneNullableStrings(newCfg.AuthErrorPatterns),
		StaleComposerAfter:   cloneDurationPtr(newCfg.StaleComposerAfter),
		HibernateWarnWithin:  cloneDurationPtr(newCfg.HibernateWarnWithin),
		JobPolicy:            &pol,
		DialogRules:          slices.Clone(newCfg.DialogRules),
		DialogsParallel:      newCfg.DialogsParallel,
		DialogsReadTimeout:   newCfg.DialogsReadTimeout,
		DialogNotifier:       dialogNotifier,
		DialogRelayAfter:     relayAfter,
		ExpectReplySenders:   slices.Clone(newCfg.ExpectReplySenders),
		Services:             cloneServices(newCfg.Services),
		ApplyAdapters: func() {
			if r.herdrAdapter != nil {
				r.herdrAdapter.UpdateConfig(herdr.RuntimeConfig{
					Machines:          newCfg.Machines,
					Timeout:           newCfg.RemoteTimeout,
					HerdrPath:         newCfg.HerdrPath,
					Placeholders:      newCfg.ComposerPlaceholders,
					HoldScrolledPanes: newCfg.HoldScrolledPanes(),
					SSHAgentSocket:    sshAgentSocket,
				})
			}
			if r.waker != nil {
				r.waker.SetTimeout(newCfg.WakeTimeout)
			}
		},
	}

	res := daemon.ReloadResult{
		Applied:      applied,
		NeedsRestart: needsRestart,
		Warnings:     slices.Clone(newCfg.Warnings),
	}
	r.currentCfg = newCfg
	r.currentPolicy = pol

	for _, w := range newCfg.Warnings {
		fmt.Fprintf(r.stderr, "%s: config: %s\n", r.prefix, w)
	}
	r.logSuccess(res)
	return live, res, nil
}

func (r *configReloader) logError(err error) {
	fmt.Fprintf(r.stderr, "%s: config reload failed: %s\n", r.prefix, err)
}

func (r *configReloader) logSuccess(res daemon.ReloadResult) {
	var parts []string
	if len(res.Applied) > 0 {
		parts = append(parts, "applied="+strings.Join(res.Applied, ","))
	}
	if len(res.NeedsRestart) > 0 {
		parts = append(parts, "needs_restart="+strings.Join(res.NeedsRestart, ","))
	}
	if len(parts) == 0 {
		fmt.Fprintf(r.stderr, "%s: config reloaded (no changes)\n", r.prefix)
		return
	}
	fmt.Fprintf(r.stderr, "%s: config reloaded: %s\n", r.prefix, strings.Join(parts, "; "))
}

func reloadJobsPolicy(env []string, cfg config.Config) (jobs.Policy, error) {
	path := cfg.JobsPolicy
	explicit := path != ""
	if !explicit {
		cfgPath, err := config.Path(env)
		if err != nil {
			return jobs.Policy{}, fmt.Errorf("locate jobs policy: %w", err)
		}
		path = filepath.Join(filepath.Dir(cfgPath), "jobs-policy.json")
	}
	p, err := jobs.LoadPolicy(path)
	if err != nil {
		if !explicit && errors.Is(err, jobs.ErrNoPolicy) {
			return jobs.Policy{}, nil
		}
		return jobs.Policy{}, fmt.Errorf("jobs_policy: %w", err)
	}
	return p, nil
}

func leaseTimingValue(cfg config.Config) lease.Timing {
	return lease.Timing{
		Interval:     cfg.LeaseCheckInterval,
		Repeat:       cfg.LeaseCheckinRepeat,
		Grace:        cfg.LeaseIdleGrace,
		NotifyRepeat: cfg.LeaseNotifyRepeat,
		Takeover:     lease.TakeoverMode(cfg.TakeoverMode()),
	}
}

func diffRestartOnlyKeys(startup, next config.Config, sshFlagPinned bool) []string {
	out := []string{}
	if !slices.Equal(startup.DisabledTransports, next.DisabledTransports) {
		out = append(out, "disabled_transports")
	}
	if startup.Hub != next.Hub {
		out = append(out, "hub")
	}
	if startup.Machine != next.Machine {
		out = append(out, "machine")
	}
	if sshFlagPinned && startup.SSHAgentSocket != next.SSHAgentSocket {
		out = append(out, "ssh_agent_socket")
	}
	if !transportsEqual(startup.Transports, next.Transports) {
		out = append(out, "transports")
	}
	return out
}

func diffLiveKeys(cur, next config.Config, curPolicy, nextPolicy jobs.Policy, sshFlagPinned bool) []string {
	out := []string{}
	if !nullableStringSliceEqual(cur.AuthErrorPatterns, next.AuthErrorPatterns) {
		out = append(out, "auth_error_patterns")
	}
	if !slices.Equal(cur.ComposerPlaceholders, next.ComposerPlaceholders) {
		out = append(out, "composer_placeholders")
	}
	if !durationPtrEqual(cur.DialogRelayAfter, next.DialogRelayAfter) {
		out = append(out, "dialog_relay_after")
	}
	if !slices.Equal(cur.DialogRules, next.DialogRules) {
		out = append(out, "dialog_rules")
	}
	if cur.DialogsParallel != next.DialogsParallel {
		out = append(out, "dialogs_parallel")
	}
	if cur.DialogsReadTimeout != next.DialogsReadTimeout {
		out = append(out, "dialogs_read_timeout")
	}
	if !slices.Equal(cur.ExpectReplySenders, next.ExpectReplySenders) {
		out = append(out, "expect_reply_senders")
	}
	if !durationPtrEqual(cur.GoneAfter, next.GoneAfter) {
		out = append(out, "gone_after")
	}
	if cur.HerdrPath != next.HerdrPath {
		out = append(out, "herdr_path")
	}
	if cur.HibernateBelow != next.HibernateBelow {
		out = append(out, "hibernate_below")
	}
	if !slices.Equal(cur.HibernateExempt, next.HibernateExempt) {
		out = append(out, "hibernate_exempt")
	}
	if cur.HibernateInterval != next.HibernateInterval {
		out = append(out, "hibernate_interval")
	}
	if cur.HibernateMinIdle != next.HibernateMinIdle {
		out = append(out, "hibernate_min_idle")
	}
	if cur.HibernatePolicy != next.HibernatePolicy {
		out = append(out, "hibernate_policy")
	}
	if cur.HibernateTarget != next.HibernateTarget {
		out = append(out, "hibernate_target")
	}
	if !durationPtrEqual(cur.HibernateWarnWithin, next.HibernateWarnWithin) {
		out = append(out, "hibernate_warn_within")
	}
	if !durationPtrEqual(cur.HoldNoticeAfter, next.HoldNoticeAfter) {
		out = append(out, "hold_notice_after")
	}
	if cur.JobsPolicy != next.JobsPolicy || !jobsPolicyEqual(curPolicy, nextPolicy) {
		out = append(out, "jobs_policy")
	}
	if cur.LeaseCheckInterval != next.LeaseCheckInterval {
		out = append(out, "lease_check_interval")
	}
	if cur.LeaseCheckinRepeat != next.LeaseCheckinRepeat {
		out = append(out, "lease_checkin_repeat")
	}
	if cur.LeaseIdleGrace != next.LeaseIdleGrace {
		out = append(out, "lease_idle_grace")
	}
	if !slices.Equal(cur.LeaseNotify, next.LeaseNotify) {
		out = append(out, "lease_notify")
	}
	if cur.LeaseNotifyRepeat != next.LeaseNotifyRepeat {
		out = append(out, "lease_notify_repeat")
	}
	if cur.LeaseTakeover != next.LeaseTakeover {
		out = append(out, "lease_takeover")
	}
	if cur.ListLivenessMaxAge != next.ListLivenessMaxAge {
		out = append(out, "list_liveness_max_age")
	}
	if !slices.Equal(cur.Machines, next.Machines) {
		out = append(out, "machines")
	}
	if !notifySlicesEqual(cur.Notify, next.Notify) {
		out = append(out, "notify")
	}
	if cur.RemoteTimeout != next.RemoteTimeout {
		out = append(out, "remote_timeout")
	}
	if !restartLaunchEqual(cur.RestartLaunch, next.RestartLaunch) {
		out = append(out, "restart_launch")
	}
	if cur.RestartPrompt != next.RestartPrompt {
		out = append(out, "restart_prompt")
	}
	if cur.ScrolledPane != next.ScrolledPane {
		out = append(out, "scrolled_pane")
	}
	if !servicesEqual(cur.Services, next.Services) {
		out = append(out, "services")
	}
	if !sshFlagPinned && cur.SSHAgentSocket != next.SSHAgentSocket {
		out = append(out, "ssh_agent_socket")
	}
	if !durationPtrEqual(cur.StaleComposerAfter, next.StaleComposerAfter) {
		out = append(out, "stale_composer_after")
	}
	if !durationPtrEqual(cur.VerifyDeliveryWithin, next.VerifyDeliveryWithin) {
		out = append(out, "verify_delivery_within")
	}
	if cur.WakeModel != next.WakeModel {
		out = append(out, "wake_model")
	}
	if !slices.Equal(cur.WakeModelByName, next.WakeModelByName) {
		out = append(out, "wake_model_by_name")
	}
	if cur.WakeTimeout != next.WakeTimeout {
		out = append(out, "wake_timeout")
	}
	return out
}

func hasPolicyChange(applied []string) bool {
	for _, k := range applied {
		switch k {
		case "hibernate_policy", "hibernate_below", "hibernate_target", "hibernate_min_idle", "hibernate_interval", "hibernate_exempt", "dialog_rules":
			return true
		}
	}
	return false
}

func durationPtrEqual(a, b *time.Duration) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func cloneDurationPtr(d *time.Duration) *time.Duration {
	if d == nil {
		return nil
	}
	v := *d
	return &v
}

func nullableStringSliceEqual(a, b []string) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	return slices.Equal(a, b)
}

func cloneNullableStrings(s []string) []string {
	if s == nil {
		return nil
	}
	return slices.Clone(s)
}

func transportsEqual(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || !slices.Equal(av, bv) {
			return false
		}
	}
	return true
}

func restartLaunchEqual(a, b []config.RestartLaunchRule) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Pattern != b[i].Pattern || !slices.Equal(a[i].Flags, b[i].Flags) {
			return false
		}
	}
	return true
}

func servicesEqual(a, b []config.ServiceConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].When != b[i].When || !slices.Equal(a[i].Units, b[i].Units) {
			return false
		}
	}
	return true
}

func cloneServices(in []config.ServiceConfig) []config.ServiceConfig {
	if len(in) == 0 {
		return nil
	}
	out := make([]config.ServiceConfig, len(in))
	for i, s := range in {
		out[i] = config.ServiceConfig{Name: s.Name, Units: slices.Clone(s.Units), When: s.When}
	}
	return out
}

func notifySlicesEqual(a, b []notify.SinkConfig) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sinkConfigEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

func sinkConfigEqual(a, b notify.SinkConfig) bool {
	return a.Kind == b.Kind &&
		slices.Equal(a.Events, b.Events) &&
		a.MinSeverity == b.MinSeverity &&
		a.Timeout == b.Timeout &&
		a.Bin == b.Bin &&
		a.To == b.To &&
		a.Class == b.Class &&
		a.DecideKind == b.DecideKind &&
		a.Owner == b.Owner &&
		slices.Equal(a.Argv, b.Argv) &&
		a.Format == b.Format &&
		a.Path == b.Path
}

func jobsPolicyEqual(a, b jobs.Policy) bool {
	return a.Default == b.Default &&
		maps.Equal(a.Kinds, b.Kinds) &&
		slices.Equal(a.Floor, b.Floor)
}
