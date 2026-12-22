package lease

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
)

// Pane is what herdr reports about a holder's pane, reduced to what the
// soft deadline needs.
type Pane string

// Pane states. Busy is working or blocked (mid-turn or waiting on a
// prompt). Idle is idle, done or no-agent. Unknown means the machine
// could not be reached.
const (
	PaneBusy    Pane = "busy"
	PaneIdle    Pane = "idle"
	PaneGone    Pane = "gone"
	PaneUnknown Pane = "unknown"
)

// Default soft-deadline timing.
const (
	DefaultCheckInterval = 2 * time.Minute
	DefaultCheckinRepeat = 15 * time.Minute
	DefaultIdleGrace     = 5 * time.Minute
	DefaultNotifyRepeat  = time.Hour
)

// TakeoverMode is whether a decided takeover is carried out.
type TakeoverMode string

// Takeover modes. Log, the default, only logs a takeover the daemon
// would carry out; On carries it out.
const (
	TakeoverLog TakeoverMode = "log"
	TakeoverOn  TakeoverMode = "on"
)

// Timing is the soft-deadline timing. Interval is how often an overrun
// holder is looked at and how far a busy one is extended. Repeat is the
// least time between check-ins to a busy holder. Grace is how long a
// checked-in holder may stay idle and silent before takeover. NotifyRepeat
// is the least time between repeat lease_notify alerts for the same holder
// and reason. Takeover is whether a takeover is carried out or only logged.
type Timing struct {
	Interval     time.Duration
	Repeat       time.Duration
	Grace        time.Duration
	NotifyRepeat time.Duration
	Takeover     TakeoverMode
}

// WithDefaults fills each zero field with its default. A Takeover other
// than TakeoverOn is TakeoverLog.
func (tm Timing) WithDefaults() Timing {
	if tm.Takeover != TakeoverOn {
		tm.Takeover = TakeoverLog
	}
	if tm.Interval <= 0 {
		tm.Interval = DefaultCheckInterval
	}
	if tm.Repeat <= 0 {
		tm.Repeat = DefaultCheckinRepeat
	}
	if tm.Grace <= 0 {
		tm.Grace = DefaultIdleGrace
	}
	if tm.NotifyRepeat <= 0 {
		tm.NotifyRepeat = DefaultNotifyRepeat
	}
	return tm
}

// Watch names a holder the daemon should look at.
type Watch struct {
	Checkout string
	Holder   string
}

// Decision is what Observe asks the daemon to do. CheckIn is a message
// for the holder. TakeOver is why the holder should be taken over.
// Notify is a would-take-over alert for lease_notify recipients when
// takeover is log-only and the alert is not suppressed by NotifyRepeat.
type Decision struct {
	CheckIn  string
	TakeOver string
	Notify   string
}

// PaneObservation is what the transport reported for a holder's pane.
// SessionMismatch is true when the pane is occupied by a different
// session UUID than the holder handle records.
type PaneObservation struct {
	Pane            Pane
	SessionMismatch bool
}

// CheckInText is the message a holder gets when its bid ends.
func CheckInText(checkout string) string {
	return "[lease] your bid on " + checkout + " ended. Run 'agentbus lease extend --for <d>' or 'agentbus lease release'."
}

// AdoptCheckInText is the message an overdue needs-adopt holder gets
// when its bid ends without adopting.
func AdoptCheckInText(checkout string) string {
	return "[lease] your bid on " + checkout + " ended while needs-adopt. Run 'agentbus lease adopt', 'agentbus lease extend --for <d>', or 'agentbus lease release'."
}

// Watched lists the agent holders whose pane state Observe needs: those
// with a waiter queued, and those past their deadline (so an overdue
// holder can be checked in on once and reclaimed if its pane goes gone).
// A releasing holder counts as held. An adopter of a needs-adopt
// checkout is watched while someone waits, in case its pane goes gone.
// The user and a job are never watched.
func (t *Table) Watched() []Watch {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	var out []Watch
	for k, rec := range t.doc.Leases {
		h := rec.Holder
		if !paneHolder(h) {
			continue
		}
		waiting := len(rec.Queue) > 0
		overdue := !h.Deadline.IsZero() && !now.Before(h.Deadline)
		watch := false
		switch {
		case rec.State == StateNeedsAdopt:
			watch = waiting || overdue
		case !h.TakeoverAt.IsZero():
			watch = (waiting || overdue) && takeable(rec.State)
		case active(rec.State):
			watch = waiting || overdue
		}
		if watch {
			out = append(out, Watch{Checkout: k, Holder: h.Handle})
		}
	}
	slices.SortFunc(out, func(a, b Watch) int { return cmp.Compare(a.Checkout, b.Checkout) })
	return out
}

// Observe applies the soft-deadline rules to w's holder, given its pane
// state p read outside the table lock. It does nothing when w is stale
// (the holder changed or the lease is not held). A releasing holder
// counts as held, so a crashed release does not block the queue. An
// adopter whose pane is gone is taken over while someone waits. A
// takeover decided before but not carried out is asked for again.
// Timers are persisted, so a restart resumes them.
//
// With tm.Takeover log, a takeover is never asked for: the first one
// decided for a holder logs a lease_would_take_over event instead, and
// the next is logged only after the holder claims or extends, or the
// holder changes. A pending takeover from a run with takeover on is
// ignored, so check-ins and auto-extend go on.
func (t *Table) Observe(w Watch, p Pane, tm Timing) (Decision, error) {
	return t.ObservePane(w, PaneObservation{Pane: p}, tm)
}

// ObservePane applies the soft-deadline rules to w's holder given its
// full pane observation (including whether the live pane's session UUID
// no longer matches the holder handle).
func (t *Table) ObservePane(w Watch, obs PaneObservation, tm Timing) (Decision, error) {
	tm = tm.WithDefaults()
	return t.decide(w.Checkout, func(rec *record, now time.Time) (Decision, []eventlog.Event) {
		h := rec.Holder
		if !takeable(rec.State) || !paneHolder(h) || h.Handle != w.Holder {
			return Decision{}, nil
		}
		d, events := softDeadline(rec, w.Checkout, obs, tm, now)
		if d.TakeOver == "" {
			return d, events
		}
		if tm.Takeover == TakeoverOn {
			if h.TakeoverAt.IsZero() {
				h.TakeoverAt = now
			}
			return d, events
		}
		if h.WouldTakeOverAt.IsZero() {
			h.WouldTakeOverAt = now
			events = append(events, wouldTakeOver(rec, d.TakeOver))
		}
		reasonKey := notifyReasonKey(d.TakeOver)
		if shouldNotify(h, reasonKey, now, tm.NotifyRepeat) {
			if h.Notified == nil {
				h.Notified = map[string]time.Time{}
			}
			h.Notified[reasonKey] = now
			firstWaiter := ""
			if len(rec.Queue) > 0 {
				firstWaiter = rec.Queue[0].Handle
			}
			d.Notify = t.alertText(w.Checkout, h, rec.State, d.TakeOver, firstWaiter, rec.BackupRef, false, now)
		}
		d.TakeOver = ""
		return d, events
	})
}

// softDeadline applies the soft-deadline rules to rec's holder and returns
// what to do. It does not mark a takeover decided.
func softDeadline(rec *record, checkout string, obs PaneObservation, tm Timing, now time.Time) (Decision, []eventlog.Event) {
	h := rec.Holder
	p := obs.Pane
	waiting := len(rec.Queue) > 0
	overdue := !h.Deadline.IsZero() && !now.Before(h.Deadline)
	switch {
	case !h.TakeoverAt.IsZero() && tm.Takeover == TakeoverOn:
		if waiting || overdue {
			return Decision{TakeOver: "takeover pending since " + h.TakeoverAt.Format(time.RFC3339)}, nil
		}
		return Decision{}, nil
	case rec.State == StateNeedsAdopt:
		if p == PaneGone && (waiting || overdue) {
			return Decision{TakeOver: "adopter pane gone"}, nil
		}
		if !overdue {
			return Decision{}, nil
		}
		if obs.SessionMismatch {
			return Decision{TakeOver: "adopter session no longer matches live pane"}, nil
		}
		o := &observation{h: h, checkout: checkout, needsAdopt: true, now: now, tm: tm}
		if h.CheckedIn.IsZero() {
			o.checkIn("bid ended at " + h.Deadline.Format(time.RFC3339))
		}
		o.pane(p)
		return o.d, o.events
	}
	if p == PaneGone && (waiting || overdue) {
		return Decision{TakeOver: "pane gone"}, nil
	}
	if !overdue {
		return Decision{}, nil
	}
	o := &observation{h: h, checkout: checkout, now: now, tm: tm}
	if h.CheckedIn.IsZero() {
		o.checkIn("bid ended at " + h.Deadline.Format(time.RFC3339))
	}
	// With nobody waiting: one check-in, then leave a live holder be
	// (an overdue gone pane is reclaimed above).
	if waiting {
		o.pane(p)
	}
	return o.d, o.events
}

// TakeoverBlockedReason explains why automatic takeover has not
// reclaimed an overdue or dead-pane lease, or returns "" when takeover
// is not blocked.
func TakeoverBlockedReason(s Status, mode TakeoverMode, now time.Time) string {
	if s.Holder == nil || !IsPaneHolder(s.Holder.Handle) {
		return ""
	}
	if s.State != StateHeld && s.State != StateReleasing && s.State != StateNeedsAdopt {
		return ""
	}
	if s.Holder.Pane == PaneBusy {
		return ""
	}
	overdue := Overdue(s.Holder.Deadline, now) != ""
	gone := s.Holder.Pane == PaneGone
	if !overdue && !gone {
		return ""
	}
	var reasons []string
	if mode != TakeoverOn {
		reasons = append(reasons, `lease_takeover=log (logging only; set lease_takeover = "on" or run 'agentbus lease takeover')`)
	}
	switch s.Holder.Pane {
	case PaneUnknown:
		if s.Holder.PaneDetail != "" {
			reasons = append(reasons, "pane unknown ("+s.Holder.PaneDetail+")")
		} else {
			reasons = append(reasons, "pane unknown")
		}
	case PaneIdle:
		if s.State != StateNeedsAdopt && len(s.Queue) == 0 {
			reasons = append(reasons, "0 queued (idle holder is only taken over when a waiter is queued)")
		}
	case PaneGone:
		if !overdue && len(s.Queue) == 0 {
			reasons = append(reasons, "0 queued (gone pane before deadline is only taken over when a waiter is queued)")
		}
	}
	return strings.Join(reasons, "; ")
}

// wouldTakeOver is the event for a takeover that lease_takeover "log"
// keeps from being carried out.
func wouldTakeOver(rec *record, reason string) eventlog.Event {
	detail := "takeover log-only; nobody waiting"
	if len(rec.Queue) > 0 {
		detail = "takeover log-only; first waiter " + rec.Queue[0].Handle
	}
	return eventlog.Event{Event: eventlog.EventLeaseWouldTakeOver, Actor: rec.Holder.Handle, Detail: detail, Reason: reason}
}

// notifyReasonKey normalizes a takeover reason into a stable deduplication key
// so changing silence durations do not re-trigger notices before NotifyRepeat.
func notifyReasonKey(reason string) string {
	if strings.HasPrefix(reason, "idle") {
		return "idle"
	}
	return reason
}

func shouldNotify(h *holder, reasonKey string, now time.Time, repeat time.Duration) bool {
	last, ok := h.Notified[reasonKey]
	return !ok || now.Sub(last) >= repeat
}

// alertText builds the bus message sent to lease_notify recipients when a
// takeover is decided in log mode or carried out.
func (t *Table) alertText(checkout string, h *holder, state State, reason, firstWaiter, backupRef string, takenOver bool, now time.Time) string {
	holderStr := formatActor(h.Handle, t.names(h.Handle))
	waiterStr := "none"
	if firstWaiter != "" {
		waiterStr = formatActor(firstWaiter, t.names(firstWaiter))
	}
	var bidPart string
	if ov := Overdue(stamp(h.Deadline), now); ov != "" {
		bidPart = "overdue by " + ov
	} else if !h.Deadline.IsZero() {
		bidPart = "bid ends " + h.Deadline.Local().Format("15:04")
	}
	var b strings.Builder
	if takenOver {
		fmt.Fprintf(&b, "[lease] %s: took over from %s; %s", checkout, holderStr, reason)
	} else {
		fmt.Fprintf(&b, "[lease] %s: holder %s; %s", checkout, holderStr, reason)
	}
	if bidPart != "" {
		fmt.Fprintf(&b, ", %s", bidPart)
	}
	fmt.Fprintf(&b, "; first waiter: %s", waiterStr)
	if takenOver && backupRef != "" {
		fmt.Fprintf(&b, "; backup %s", backupRef)
	}
	fmt.Fprintf(&b, ". %s", alertAction(checkout, state, takenOver))
	return b.String()
}

func alertAction(checkout string, state State, takenOver bool) string {
	machine, path, ok := strings.Cut(checkout, ":")
	if !ok {
		path = checkout
	}
	var cmd string
	if takenOver || state == StateNeedsAdopt {
		cmd = "agentbus lease adopt --path " + shellArg(path)
	} else {
		cmd = "agentbus lease pause --path " + shellArg(path)
	}
	if ok && machine != "" && machine != "local" {
		return "Run on " + machine + ": " + cmd
	}
	return "Run: " + cmd
}

func formatActor(handle, name string) string {
	if name == "" {
		return handle
	}
	return name + " (" + handle + ")"
}

func shellArg(s string) string {
	if s == "" {
		return "''"
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '/', r == '.', r == '-', r == '_', r == '+', r == ':', r == '@', r == '=':
		default:
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}

// observation is one Observe of an overrun holder.
type observation struct {
	h          *holder
	checkout   string
	needsAdopt bool
	now        time.Time
	tm         Timing
	d          Decision
	events     []eventlog.Event
}

func (o *observation) checkIn(detail string) {
	o.h.CheckedIn = o.now
	if o.needsAdopt {
		o.d.CheckIn = AdoptCheckInText(o.checkout)
	} else {
		o.d.CheckIn = CheckInText(o.checkout)
	}
	o.events = append(o.events, eventlog.Event{Event: eventlog.EventLeaseCheckIn, Actor: o.h.Handle, Detail: detail})
}

// pane applies the pane state of an overrun holder with a waiter queued.
func (o *observation) pane(p Pane) {
	h, now := o.h, o.now
	switch p {
	case PaneBusy:
		h.SilentSince = time.Time{}
		h.Deadline = now.Add(o.tm.Interval)
		o.events = append(o.events, eventlog.Event{Event: eventlog.EventLeaseAutoExtend, Actor: h.Handle, Detail: "until " + h.Deadline.Format(time.RFC3339), Reason: "pane busy"})
		if o.d.CheckIn == "" && now.Sub(h.CheckedIn) >= o.tm.Repeat {
			o.checkIn("still busy " + Short(now.Sub(h.CheckedIn).Round(time.Second)) + " after the last check-in")
		}
	case PaneIdle, PaneGone:
		if h.SilentSince.IsZero() {
			h.SilentSince = now
		}
		if silent := now.Sub(h.SilentSince); silent >= o.tm.Grace {
			o.d.TakeOver = fmt.Sprintf("idle and silent for %s after the check-in", Short(silent.Round(time.Second)))
		}
	default:
		// The machine is unreachable: never take over, and the silence
		// has to be seen again from the start.
		h.SilentSince = time.Time{}
	}
}

// active is a state whose holder gets the soft-deadline rules.
func active(s State) bool {
	return s == StateHeld || s == StateReleasing
}

// decide runs change on a known checkout through update.
func (t *Table) decide(checkout string, change func(*record, time.Time) (Decision, []eventlog.Event)) (Decision, error) {
	var d Decision
	_, err := t.update(checkout, func(rec *record, now time.Time) (Reply, []eventlog.Event, error) {
		var events []eventlog.Event
		d, events = change(rec, now)
		return Reply{}, events, nil
	})
	return d, err
}
