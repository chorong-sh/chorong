// Package daemonrun configures and runs the local agentbus daemon in-process.
package daemonrun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/adapter/herdr"
	"github.com/chorong-sh/chorong/agentbus/internal/adapter/plugin"
	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/dialog"
	"github.com/chorong-sh/chorong/agentbus/internal/hibernate"
	"github.com/chorong-sh/chorong/agentbus/internal/jobs"
	"github.com/chorong-sh/chorong/agentbus/internal/lastturn"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/mailbox"
	"github.com/chorong-sh/chorong/agentbus/internal/memreport"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
	"github.com/chorong-sh/chorong/agentbus/internal/sandbox"
	"github.com/chorong-sh/chorong/pkg/hubcall"
	"github.com/chorong-sh/chorong/pkg/notify"
	"github.com/chorong-sh/chorong/pkg/procinfo"
)

// detectSandbox reports whether this process runs inside a sandbox. Tests may
// replace it.
var detectSandbox = sandbox.Detect

// probeHerdrSocket checks whether dialing the local herdr socket is denied by
// a sandbox (EPERM/EACCES). Tests may replace it.
var probeHerdrSocket = sandbox.ProbeHerdrSocket

// Options configures an in-process daemon run.
type Options struct {
	// Prefix names the caller in stderr diagnostics (default "agentbusd").
	Prefix string
	// SSHAgentSocket overrides cfg.SSHAgentSocket when non-empty.
	SSHAgentSocket string
	// ReloadSignals, when non-nil, overrides SIGHUP subscription for tests.
	ReloadSignals <-chan struct{}
	// Ready, when non-nil, is closed once the daemon has bound its sockets.
	Ready chan<- struct{}
}

// Run validates environment and config, enforces hub-mode and single-instance
// checks, and runs daemon.Serve until ctx is cancelled.
func Run(ctx context.Context, opts Options, env []string, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	prefix := opts.Prefix
	if prefix == "" {
		prefix = "agentbusd"
	}
	if sandboxed, reason := detectSandbox(env); sandboxed {
		fmt.Fprintf(stderr, "%s: refusing to start agentbusd inside a sandbox (%s); run agentbusd unsandboxed on the host\n", prefix, reason)
		return 1
	}
	days, err := retentionDays(env)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, err)
		return 1
	}
	inline, err := inlineBytes(env)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, err)
		return 1
	}
	cfg, err := config.Load(env)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, err)
		return 1
	}
	jobsCfg, err := jobsConfig(env)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, err)
		return 1
	}
	if hub := hubTarget(env, cfg); hub != "" {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, config.RefuseHubDaemon(hub))
		return 1
	}
	if !cfg.IsTransportDisabled("herdr") {
		if err := probeHerdrSocket(env); err != nil {
			fmt.Fprintf(stderr, "%s: refusing to start agentbusd inside a sandbox (herdr socket probe failed: %s); run agentbusd unsandboxed on the host\n", prefix, err)
			return 1
		}
	}
	dirs, err := paths.FromEnv(env)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, err)
		return 1
	}
	status, err := daemon.CheckInstance(dirs)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, err)
		return 1
	}
	if status.Running {
		if status.PID > 0 {
			fmt.Fprintf(stderr, "%s: %s (pid %d)\n", prefix, daemon.ErrAlreadyRunning, status.PID)
		} else {
			fmt.Fprintf(stderr, "%s: %s\n", prefix, daemon.ErrAlreadyRunning)
		}
		return 0
	}

	stderr = &syncWriter{w: stderr}
	sshAgentSocket := cfg.SSHAgentSocket
	if opts.SSHAgentSocket != "" {
		sshAgentSocket = opts.SSHAgentSocket
	}
	adapters, herdrAd, waker := buildAdapters(cfg, sshAgentSocket, env, prefix, stderr)
	notifier, err := buildDaemonNotifier(cfg.Notify, notify.BuildOptions{Stderr: stderr})
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, err)
		return 1
	}
	notifyFn := notifyCallback(prefix, notifier, stderr)
	dialogNotifier, relayAfter := dialogRelayConfig(cfg, notifier)
	if dialogNotifier == nil {
		fmt.Fprintf(stderr, "%s: dialog_relay=off\n", prefix)
	} else {
		fmt.Fprintf(stderr, "%s: dialog_relay_after=%s\n", prefix, relayAfter)
	}
	relayLog := func(format string, a ...any) {
		fmt.Fprintf(stderr, prefix+": "+format+"\n", a...)
	}
	initialJobPolicy := jobsPolicy(prefix, env, cfg, stderr, notifyFn)
	reloader := newConfigReloader(prefix, env, opts.SSHAgentSocket, cfg, initialJobPolicy, herdrAd, waker, stderr)
	reloadSignals := opts.ReloadSignals
	if reloadSignals == nil {
		var stopSIGHUP func()
		reloadSignals, stopSIGHUP = startSIGHUPForwarder(ctx)
		defer stopSIGHUP()
	}
	var wakerIfc mailbox.Waker
	if waker != nil {
		wakerIfc = waker
	}
	if err := daemon.Serve(ctx, dirs, daemon.Config{
		RetentionDays:      days,
		Adapters:           adapters,
		Waker:              wakerIfc,
		WakeModel:          cfg.WakeModel,
		WakeModelByName:    cfg.WakeModelByName,
		WakeTimeout:        cfg.WakeTimeout,
		HibernateExempt:    cfg.HibernateExempt,
		RestartLaunch:      cfg.RestartLaunch,
		RestartPrompt:      cfg.RestartPrompt,
		InlineBytes:        inline,
		ListLivenessMaxAge: cfg.ListLivenessMaxAge,
		HubCaller:          buildHubCaller(adapters),
		LeaseTiming:        leaseTiming(prefix, cfg, stderr),
		LeaseNotify:        cfg.LeaseNotify,
		Notify:             notifyFn,
		// The policy runs only in this daemon, so only on a machine that
		// is not in hub mode: it measures and stops this machine's agents.
		HibernatePolicy:      hibernatePolicy(prefix, cfg, stderr),
		PolicyInterval:       cfg.Policy().Interval,
		LastTurn:             lastturn.ForEnv(env),
		Transcript:           lastturn.TranscriptForEnv(env),
		HoldNoticeAfter:      cfg.HoldNoticeAfter,
		GoneAfter:            cfg.GoneAfter,
		VerifyDeliveryWithin: cfg.VerifyDeliveryWithin,
		AuthErrorPatterns:    cfg.AuthErrorPatterns,
		StaleComposerAfter:   cfg.StaleComposerAfter,
		HibernateWarnWithin:  cfg.HibernateWarnWithin,
		Jobs:                 jobsCfg,
		JobHook:              jobs.ExecHook(reconcileTimeout, nil),
		JobHold:              decideHold(exec.LookPath, runOutput),
		JobPolicy:            initialJobPolicy,
		JobDecider:           gateDecider(exec.LookPath, runOutput),
		JobStatus:            decideStatusSink(exec.LookPath, runOutput),
		DialogRules:          cfg.DialogRules,
		DialogsParallel:      cfg.DialogsParallel,
		DialogsReadTimeout:   cfg.DialogsReadTimeout,
		DialogNotifier:       dialogNotifier,
		DialogRelayAfter:     relayAfter,
		DialogRelayLog:       relayLog,
		ExpectReplySenders:   cfg.ExpectReplySenders,
		Services:             cfg.Services,
		Machine:              cfg.Machine,
		Ready:                opts.Ready,
		Reload:               reloader.reload,
		ReloadSignals:        reloadSignals,
	}); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, err)
		if errors.Is(err, daemon.ErrAlreadyRunning) {
			return 0
		}
		return 1
	}
	return 0
}

// leaseTiming is the lease timing and takeover mode from cfg. It prints
// the config's warnings and the effective lease_takeover to stderr.
func leaseTiming(prefix string, cfg config.Config, stderr io.Writer) lease.Timing {
	for _, w := range cfg.Warnings {
		fmt.Fprintf(stderr, "%s: config: %s\n", prefix, w)
	}
	mode := cfg.TakeoverMode()
	fmt.Fprintf(stderr, "%s: lease_takeover=%s\n", prefix, mode)
	return lease.Timing{
		Interval:     cfg.LeaseCheckInterval,
		Repeat:       cfg.LeaseCheckinRepeat,
		Grace:        cfg.LeaseIdleGrace,
		NotifyRepeat: cfg.LeaseNotifyRepeat,
		Takeover:     lease.TakeoverMode(mode),
	}
}

func buildAdapters(cfg config.Config, sshAgentSocket string, env []string, prefix string, stderr io.Writer) ([]adapter.Adapter, *herdr.Adapter, *hibernate.Waker) {
	var adapters []adapter.Adapter
	var herdrAd *herdr.Adapter
	var waker *hibernate.Waker
	if !cfg.IsTransportDisabled("herdr") {
		herdrAd = &herdr.Adapter{
			Machines:       cfg.Machines,
			Timeout:        cfg.RemoteTimeout,
			HerdrPath:      cfg.HerdrPath,
			Placeholders:   cfg.ComposerPlaceholders,
			SSHAgentSocket: sshAgentSocket,
			Env:            env,
			Log: func(format string, a ...any) {
				fmt.Fprintf(stderr, prefix+": "+format+"\n", a...)
			},
			HoldScrolledPanes: cfg.HoldScrolledPanes(),
		}
		adapters = append(adapters, herdrAd)
		waker = &hibernate.Waker{Panes: herdrAd, Clock: hibernate.RealClock{}, Timeout: cfg.WakeTimeout}
	}
	for _, scheme := range slices.Sorted(maps.Keys(cfg.Transports)) {
		adapters = append(adapters, &plugin.Adapter{
			Scheme: scheme,
			Argv:   slices.Clone(cfg.Transports[scheme]),
		})
	}
	return adapters, herdrAd, waker
}

func buildHubCaller(adapters []adapter.Adapter) func(string) (string, error) {
	return func(raw string) (string, error) {
		if _, err := hubcall.AnonCaller(raw); err == nil {
			return raw, nil
		}
		checked, err := hubcall.RemoteCaller(raw)
		if err != nil {
			return "", err //nolint:wrapcheck // hubcall names the invalid handle
		}
		if _, ok := adapter.ForHandle(adapters, checked); !ok {
			scheme, _ := adapter.Scheme(checked)
			return "", fmt.Errorf("transport %q is not active on this hub", scheme)
		}
		return checked, nil
	}
}

// hibernatePolicy makes the memory-pressure policy, or is nil when
// hibernate_policy is off. It prints the effective mode to stderr. The
// policy reads this machine's memory and stops only this machine's
// agents, with the same checks as agentbus hibernate.
func hibernatePolicy(prefix string, cfg config.Config, stderr io.Writer) func(hibernate.Bus) *hibernate.Policy {
	return buildHibernatePolicy(prefix, cfg.IsTransportDisabled("herdr"), cfg, stderr, true)
}

func buildHibernatePolicy(prefix string, herdrDisabled bool, cfg config.Config, stderr io.Writer, logMode bool) func(hibernate.Bus) *hibernate.Policy {
	p := cfg.Policy()
	if p.Mode == hibernate.PolicyOff {
		if logMode {
			fmt.Fprintf(stderr, "%s: hibernate_policy=off\n", prefix)
		}
		return nil
	}
	if herdrDisabled {
		if logMode {
			fmt.Fprintf(stderr, "%s: hibernate_policy=%s ignored (herdr transport disabled)\n", prefix, p.Mode)
		}
		return nil
	}
	if logMode {
		fmt.Fprintf(stderr, "%s: hibernate_policy=%s below=%s target=%s min_idle=%s interval=%s\n",
			prefix, p.Mode, memreport.HumanBytes(p.Below), memreport.HumanBytes(p.Target), p.MinIdle, p.Interval)
	}
	dialogRules, _ := dialog.CompileRules(cfg.DialogRules)
	return func(bus hibernate.Bus) *hibernate.Policy {
		return &hibernate.Policy{
			Mode: p.Mode, Below: p.Below, Target: p.Target, MinIdle: p.MinIdle,
			Memory: procinfo.LocalMemory(),
			Bus:    bus,
			Hibernator: &hibernate.Hibernator{
				Panes: &herdr.Adapter{},
				Bus:   bus,
				Procs: func(ctx context.Context) ([]procinfo.Process, error) {
					return procinfo.LocalTable().List(ctx) //nolint:wrapcheck // the hibernator names the process table
				},
				Cwd:         procinfo.LocalCwd,
				Clock:       hibernate.RealClock{},
				Exempt:      cfg.HibernateExempt,
				DialogRules: dialogRules,
				Self:        os.Getpid(),
			},
		}
	}
}

// hubTarget is AGENTBUS_HUB, or the config's hub. Non-empty means the
// daemon belongs on the hub, not here.
func hubTarget(env []string, cfg config.Config) string {
	for _, entry := range env {
		if key, val, ok := strings.Cut(entry, "="); ok && key == "AGENTBUS_HUB" && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val)
		}
	}
	return cfg.Hub
}

// retentionDays reads AGENTBUS_LOG_RETENTION_DAYS. Unset means the default.
func retentionDays(env []string) (int, error) {
	days := 0
	for _, entry := range env {
		key, val, ok := strings.Cut(entry, "=")
		if !ok || key != "AGENTBUS_LOG_RETENTION_DAYS" {
			continue
		}
		if val == "" {
			days = 0
			continue
		}
		n, err := strconv.Atoi(val)
		if err != nil || n <= 0 {
			return 0, errors.New("AGENTBUS_LOG_RETENTION_DAYS must be a positive number of days")
		}
		days = n
	}
	return days, nil
}

// inlineBytes reads AGENTBUS_INLINE_BYTES. Unset means the default.
func inlineBytes(env []string) (int, error) {
	for _, entry := range env {
		key, val, ok := strings.Cut(entry, "=")
		if !ok || key != "AGENTBUS_INLINE_BYTES" {
			continue
		}
		if val == "" {
			return 0, nil
		}
		n, err := strconv.Atoi(val)
		if err != nil || n <= 0 {
			return 0, errors.New("AGENTBUS_INLINE_BYTES must be a positive number of bytes")
		}
		return n, nil
	}
	return 0, nil
}
