package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/dialog"
	"github.com/chorong-sh/chorong/pkg/notify"
)

// Defaults and event kind for the dialog watcher.
const (
	// DefaultDialogRelayAfter is how long a dialog stays open on a pane
	// before a notification is sent.
	DefaultDialogRelayAfter = 2 * time.Minute
	// DialogWaitingKind is the notify.Event.Kind emitted when a dialog
	// remains open past DialogRelayAfter.
	DialogWaitingKind = "dialog_waiting"

	// defaultDialogRelayInterval is how often the watcher scans panes when
	// Config.DialogRelayTicks is nil.
	defaultDialogRelayInterval = 30 * time.Second
	// dialogGoneAfter is how many non-matching scans in a row must pass
	// before a dialog watch is cleared, avoiding half-drawn screen glitches.
	dialogGoneAfter = 2
)

type dialogWatch struct {
	key      string
	since    time.Time
	missed   int
	notified bool
}

type dialogWatcher struct {
	s        *server
	mu       sync.RWMutex
	notifier notify.Notifier
	after    time.Duration
	rules    []dialog.Rule
	logf     func(format string, args ...any)

	watches  map[string]*dialogWatch
	readErrs map[string]string
}

func (s *server) newDialogWatcher(cfg Config) *dialogWatcher {
	return s.newDialogWatcherFrom(cfg.DialogNotifier, cfg.DialogRelayAfter, s.live.Load().dialogRules, cfg.DialogRelayLog)
}

func (s *server) newDialogWatcherFrom(notifier notify.Notifier, after time.Duration, rawRules []config.DialogRule, logf func(format string, args ...any)) *dialogWatcher {
	rules, err := dialog.CompileRules(rawRules)
	if err != nil && logf != nil {
		logf("dialog relay: compile rules: %v", err)
	}
	return &dialogWatcher{
		s:        s,
		notifier: notifier,
		after:    cmp.Or(after, DefaultDialogRelayAfter),
		rules:    rules,
		logf:     logf,
		watches:  make(map[string]*dialogWatch),
		readErrs: make(map[string]string),
	}
}

func (w *dialogWatcher) update(notifier notify.Notifier, after time.Duration, rules []dialog.Rule) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.notifier = notifier
	w.after = after
	w.rules = rules
}

func (w *dialogWatcher) watch(ctx context.Context, ticks <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			if err := w.tick(ctx); err != nil && ctx.Err() == nil {
				w.log("dialog relay: %v", err)
			}
		}
	}
}

func (w *dialogWatcher) tick(ctx context.Context) error {
	w.mu.RLock()
	notifier := w.notifier
	after := w.after
	rules := w.rules
	w.mu.RUnlock()
	if notifier == nil || after <= 0 {
		return nil
	}
	scanCtx, cancel := context.WithTimeout(ctx, DefaultDialogsTimeout)
	defer cancel()

	targets, invPartial, invWarned, err := w.s.listDialogTargets(ctx, scanCtx, "")
	if err != nil {
		return err
	}
	snap := w.s.live.Load()
	parallel := cmp.Or(snap.dialogsParallel, DefaultDialogsParallel)
	readTimeout := cmp.Or(snap.dialogsReadTimeout, DefaultDialogsReadTimeout)
	report, err := w.s.scanDialogTargets(ctx, scanCtx, targets, parallel, readTimeout, "", rules)
	if err != nil {
		return err
	}
	partial := invPartial || invWarned || report.partial
	listed := make(map[string]bool, len(targets))
	for _, t := range targets {
		listed[t.ag.Handle] = true
	}
	w.recordReadErrors(listed, report, partial)

	now := w.s.now()
	matched := make(map[string]bool, len(report.entries))
	var errs []error
	for _, entry := range report.entries {
		matched[entry.Handle] = true
		excerpt := report.excerpts[entry.Handle]
		key := entry.Rule + "\x00" + excerpt
		cur := w.watches[entry.Handle]
		if cur == nil || cur.key != key {
			cur = &dialogWatch{key: key, since: now}
			w.watches[entry.Handle] = cur
		}
		cur.missed = 0
		if !cur.notified && now.Sub(cur.since) >= after {
			ev := dialogWaitingEvent(entry, excerpt, after, now)
			if err := notifier.Notify(ctx, ev); err != nil {
				errs = append(errs, fmt.Errorf("notify %s: %w", entry.Handle, err))
			} else {
				cur.notified = true
				w.log("dialog relay: notified %s (%s)", entry.Handle, entry.Rule)
			}
		}
	}
	for handle, cur := range w.watches {
		if matched[handle] {
			continue
		}
		if report.readOK[handle] || (!listed[handle] && !partial) {
			cur.missed++
			if cur.missed >= dialogGoneAfter {
				delete(w.watches, handle)
			}
		}
	}
	return errors.Join(errs...)
}

func (w *dialogWatcher) recordReadErrors(listed map[string]bool, report dialogScanReport, partial bool) {
	for handle, err := range report.readErrs {
		msg := err.Error()
		if w.readErrs[handle] != msg {
			w.log("dialog relay: read %s: %v", handle, err)
			w.readErrs[handle] = msg
		}
	}
	for handle := range report.readOK {
		delete(w.readErrs, handle)
	}
	if !partial {
		for handle := range w.readErrs {
			if !listed[handle] {
				delete(w.readErrs, handle)
			}
		}
	}
}

func (w *dialogWatcher) log(format string, args ...any) {
	if w.logf != nil {
		w.logf(format, args...)
	}
}

func dialogWaitingEvent(entry DialogEntry, excerpt string, after time.Duration, now time.Time) notify.Event {
	who := cmp.Or(entry.Name, entry.Pane, entry.Handle)
	title := fmt.Sprintf("%s is waiting on a %s", oneLine(who, 40), oneLine(entry.Rule, 30))
	body := fmt.Sprintf("pane: %s\nopen for more than %s\nanswer in the original terminal",
		oneLine(entry.Handle, 100), formatDialogWait(after))
	return notify.Event{
		Version:   notify.EventVersion,
		Source:    "agentbus",
		Kind:      DialogWaitingKind,
		Severity:  notify.SeverityWarn,
		Title:     title,
		Body:      body,
		Subject:   who,
		Timestamp: now.UTC(),
		Metadata: map[string]any{
			"handle":     entry.Handle,
			"pane":       entry.Pane,
			"machine":    entry.Machine,
			"agent_name": entry.Name,
			"rule":       entry.Rule,
			"text":       entry.Text,
			"verbatim":   excerpt,
		},
	}
}

func formatDialogWait(d time.Duration) string {
	return strings.Replace(d.String(), "m0s", "m", 1)
}

func oneLine(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxRunes {
		return string(r[:maxRunes-1]) + "…"
	}
	return s
}
