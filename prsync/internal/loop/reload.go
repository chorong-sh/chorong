package loop

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"text/template"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
)

const (
	reloadTriggerRound  = "round"
	reloadTriggerSIGHUP = "sighup"
)

// RestartOnlyKeys lists config keys that cannot change live in a running loop
// because process-lifetime lock and heartbeat files depend on them.
var RestartOnlyKeys = []string{"state_file"}

type liveConfig struct {
	mu           sync.Mutex
	cfg          config.Config
	roundLogTmpl *template.Template
}

func (l *liveConfig) snapshot() (config.Config, *template.Template) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg, l.roundLogTmpl
}

func (l *liveConfig) reload(ctx context.Context, opts Options, trigger string) {
	if opts.ReloadConfig == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	cur := l.cfg
	log := runlog.FromContext(ctx)

	next, err := opts.ReloadConfig()
	if err != nil {
		logReloadError(log, opts.Stderr, trigger, cur.SourcePath, err)
		return
	}
	if err := next.Validate(); err != nil {
		logReloadError(log, opts.Stderr, trigger, cur.SourcePath, err)
		return
	}
	if next.SourcePath == "" && cur.SourcePath != "" {
		next.SourcePath = cur.SourcePath
	}
	nextTmpl, err := parseRoundLogTemplate(next)
	if err != nil {
		logReloadError(log, opts.Stderr, trigger, cur.SourcePath, err)
		return
	}

	for _, key := range preserveRestartOnlyKeys(cur, &next) {
		log.Warn("loop_config_restart_needed",
			"trigger", trigger,
			"config_path", cur.SourcePath,
			"key", key,
			"reason", "restart needed: "+key,
		)
		if opts.Stderr != nil {
			_, _ = fmt.Fprintf(opts.Stderr, "prsync: loop config reload: restart needed: %s (keeping previous value)\n", key)
		}
	}

	changed := config.DiffKeys(cur, next)
	if changed == nil {
		changed = []string{}
	}
	l.cfg = next
	l.roundLogTmpl = nextTmpl

	if len(changed) > 0 || trigger == reloadTriggerSIGHUP {
		log.Info("loop_config_reload",
			"trigger", trigger,
			"config_path", next.SourcePath,
			"changed", changed,
		)
		if opts.Stderr != nil {
			if len(changed) > 0 {
				_, _ = fmt.Fprintf(opts.Stderr, "prsync: loop config reloaded (%s): changed=%s\n", trigger, strings.Join(changed, ","))
			} else {
				_, _ = fmt.Fprintf(opts.Stderr, "prsync: loop config reloaded (%s): no changes\n", trigger)
			}
		}
	}
}

func preserveRestartOnlyKeys(cur config.Config, next *config.Config) []string {
	var restart []string
	if next.StateFile != cur.StateFile {
		restart = append(restart, "state_file")
		defaultOldInbox := filepath.Join(filepath.Dir(cur.StateFile), "ci_fix_inbox")
		defaultNewInbox := filepath.Join(filepath.Dir(next.StateFile), "ci_fix_inbox")
		if cur.CIFixInbox == defaultOldInbox && next.CIFixInbox == defaultNewInbox {
			next.CIFixInbox = defaultOldInbox
		}
		next.StateFile = cur.StateFile
	}
	return restart
}

func logReloadError(log *slog.Logger, stderr io.Writer, trigger, configPath string, err error) {
	log.Warn("loop_config_reload_error",
		"trigger", trigger,
		"config_path", configPath,
		"error", err.Error(),
	)
	if stderr != nil {
		_, _ = fmt.Fprintf(stderr, "prsync: loop config reload failed (keeping previous config): %v\n", err)
	}
}

func drainSignal(ch <-chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
