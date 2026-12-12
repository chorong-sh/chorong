// Package daemonrun configures and runs the local agentbus daemon in-process.
package daemonrun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/adapter/herdr"
	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/dialog"
	"github.com/chorong-sh/chorong/agentbus/internal/hibernate"
	"github.com/chorong-sh/chorong/agentbus/internal/jobs"
	"github.com/chorong-sh/chorong/agentbus/internal/lastturn"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/memreport"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
	"github.com/chorong-sh/chorong/pkg/notify"
	"github.com/chorong-sh/chorong/pkg/procinfo"
)

// Options configures an in-process daemon run.
type Options struct {
	// Prefix names the caller in stderr diagnostics (default "agentbusd").
	Prefix string
	// SSHAgentSocket overrides cfg.SSHAgentSocket when non-empty.
	SSHAgentSocket string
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
	dirs, err := paths.FromEnv(env)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, err)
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

	sshAgentSocket := cfg.SSHAgentSocket
	if opts.SSHAgentSocket != "" {
		sshAgentSocket = opts.SSHAgentSocket
	}
	ad := &herdr.Adapter{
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
	notifier, err := buildDaemonNotifier(cfg.Notify, notify.BuildOptions{Stderr: stderr})
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, err)
		return 1
	}
	notifyFn := notifyCallback(prefix, notifier, stderr)
	relay, relayAfter := dialogRelaySettings(cfg, exec.LookPath, runOutput)
	if relay == nil {
		fmt.Fprintf(stderr, "%s: dialog_relay=off\n", prefix)
	} else {
		fmt.Fprintf(stderr, "%s: dialog_relay_after=%s\n", prefix, relayAfter)
	}
	relayLog := func(format string, a ...any) {
		fmt.Fprintf(stderr, prefix+": "+format+"\n", a...)
	}
	if err := daemon.Serve(ctx, dirs, daemon.Config{
		RetentionDays:      days,
		Adapters:           []adapter.Adapter{ad},
		Waker:              &hibernate.Waker{Panes: ad, Clock: hibernate.RealClock{}, Timeout: cfg.WakeTimeout},
		WakeModel:          cfg.WakeModel,
		WakeModelByName:    cfg.WakeModelByName,
		WakeTimeout:        cfg.WakeTimeout,
		HibernateExempt:    cfg.HibernateExempt,
		RestartLaunch:      cfg.RestartLaunch,
		RestartPrompt:      cfg.RestartPrompt,
		InlineBytes:        inline,
		ListLivenessMaxAge: cfg.ListLivenessMaxAge,
		HubCaller:          herdr.HubCaller,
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
		JobPolicy:            jobsPolicy(prefix, env, cfg, stderr, notifyFn),
		JobDecider:           gateDecider(exec.LookPath, runOutput),
		JobStatus:            decideStatusSink(exec.LookPath, runOutput),
		DialogRules:          cfg.DialogRules,
		DialogsParallel:      cfg.DialogsParallel,
		DialogsReadTimeout:   cfg.DialogsReadTimeout,
		DialogRelay:          relay,
		DialogRelayAfter:     relayAfter,
		DialogRelayLog:       relayLog,
		ExpectReplySenders:   cfg.ExpectReplySenders,
		Services:             cfg.Services,
		Machine:              cfg.Machine,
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

// hibernatePolicy makes the memory-pressure policy, or is nil when
// hibernate_policy is off. It prints the effective mode to stderr. The
// policy reads this machine's memory and stops only this machine's
// agents, with the same checks as agentbus hibernate.
func hibernatePolicy(prefix string, cfg config.Config, stderr io.Writer) func(hibernate.Bus) *hibernate.Policy {
	p := cfg.Policy()
	if p.Mode == hibernate.PolicyOff {
		fmt.Fprintf(stderr, "%s: hibernate_policy=off\n", prefix)
		return nil
	}
	fmt.Fprintf(stderr, "%s: hibernate_policy=%s below=%s target=%s min_idle=%s interval=%s\n",
		prefix, p.Mode, memreport.HumanBytes(p.Below), memreport.HumanBytes(p.Target), p.MinIdle, p.Interval)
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
