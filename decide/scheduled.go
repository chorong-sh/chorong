package decide

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	ScheduledPending     = "pending"
	ScheduledDispatching = "dispatching"
	ScheduledInterrupted = "interrupted"
	ScheduledFailed      = "failed"
	ScheduledQueued      = "queued"
	ScheduledDelivered   = "delivered"
	ScheduledRecorded    = "recorded"
)

// ScheduledMessage is a local reservation. A reply captures its resolved
// destinations at reservation time so reassignment cannot redirect it.
type ScheduledMessage struct {
	ID        string        `json:"id"`
	At        time.Time     `json:"at"`
	Text      string        `json:"text"`
	Thread    string        `json:"thread,omitempty"`
	Forward   string        `json:"forward,omitempty"`
	Recipient string        `json:"recipient,omitempty"`
	Pane      string        `json:"pane,omitempty"`
	Targets   []ReplyTarget `json:"targets,omitempty"`
	Status    string        `json:"status"`
	Result    string        `json:"result,omitempty"`
	MessageAt time.Time     `json:"messageAt,omitzero"`
	Error     string        `json:"error,omitempty"`
}

// CanScheduleReply limits scheduling to replies that do not answer a question.
func (it *Item) CanScheduleReply() bool {
	return it.State != StateWithdrawn && !openQuestion(it) &&
		(it.State != StateOpen || (len(it.Options) == 0 && it.EffectiveClass() != ClassApproval))
}

// ScheduleMessage durably records a message without dispatching it.
func (l *Ledger) ScheduleMessage(message ScheduledMessage) (ScheduledMessage, error) {
	if !message.At.After(l.clock()) {
		return ScheduledMessage{}, fmt.Errorf("send time must be in the future")
	}
	if strings.TrimSpace(message.Text) == "" {
		return ScheduledMessage{}, fmt.Errorf("decide text is empty")
	}
	if message.Thread == "" && (message.Recipient == "" || message.Pane == "") {
		return ScheduledMessage{}, fmt.Errorf("select a recipient")
	}
	message.ID = rand.Text()
	message.At = message.At.UTC()
	message.Status = ScheduledPending
	message.Result, message.MessageAt, message.Error = "", time.Time{}, ""
	_, err := l.withScheduled(func(entries *[]ScheduledMessage) bool {
		*entries = append(*entries, message)
		return true
	})
	return message, err
}

// ScheduledMessages lists reservations and resolves queued outcomes from the
// corresponding message delivery records.
func (l *Ledger) ScheduledMessages() ([]ScheduledMessage, error) {
	entries, err := l.withScheduled(nil)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(entries, func(entry ScheduledMessage) bool {
		return entry.Status == ScheduledQueued && entry.Result != ""
	}) {
		return entries, nil
	}
	items, err := l.List()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*Item, len(items))
	for i := range items {
		byID[items[i].ID] = &items[i]
	}
	for i := range entries {
		if entries[i].Status == ScheduledQueued {
			entries[i].refreshDelivery(byID[entries[i].Result])
		}
	}
	return entries, nil
}

// refreshDelivery uses the delivery records for this message alone. A
// reservation may have multiple targets, and all must confirm delivery.
func (entry *ScheduledMessage) refreshDelivery(item *Item) {
	if item == nil {
		return
	}
	at := entry.MessageAt
	if at.IsZero() {
		// Older reservations only identify the thread. A new note
		// created that thread, while a reply could be any message in it.
		if entry.Thread != "" || len(item.Messages) == 0 {
			return
		}
		at = item.Messages[0].Time
	}
	delivered := false
	var failed *Delivery
	for i := range item.Delivery {
		d := &item.Delivery[i]
		if !d.Compose || !d.Message.Equal(at) {
			continue
		}
		if d.State() == OutcomeWaiting || d.Pending() {
			return
		}
		switch d.State() {
		case OutcomeFailed:
			failed = d
		case OutcomeDelivered:
			delivered = true
		}
	}
	if failed != nil {
		entry.Status, entry.Error = ScheduledFailed, failed.Error
	} else if delivered {
		entry.Status = ScheduledDelivered
	}
}

// CancelScheduled removes a reservation before the dispatcher claims it.
func (l *Ledger) CancelScheduled(id string) error {
	var canceled bool
	_, err := l.withScheduled(func(entries *[]ScheduledMessage) bool {
		for i, entry := range *entries {
			if entry.ID == id && entry.Status == ScheduledPending {
				*entries = slices.Delete(*entries, i, i+1)
				canceled = true
				return true
			}
		}
		return false
	})
	if err == nil && !canceled {
		return fmt.Errorf("that message is no longer pending")
	}
	return err
}

// ScheduledDispatchResult links a reservation to the message produced by dispatch.
type ScheduledDispatchResult struct {
	Status    string
	Thread    string
	MessageAt time.Time
}

// DispatchScheduled claims due reservations before invoking send. A separate
// process lock lets readers and cancellations proceed while delivery runs.
// Finding a claim after taking that lock means its dispatcher has exited.
func (l *Ledger) DispatchScheduled(now time.Time, send func(ScheduledMessage) (ScheduledDispatchResult, error)) error {
	//nolint:gosec // operator-local state file
	f, err := os.OpenFile(filepath.Join(l.dir, "scheduled-dispatch.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open scheduled dispatch lock: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err := flock(f, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil
		}
		return err
	}
	entries, err := l.withScheduled(func(entries *[]ScheduledMessage) bool {
		changed := false
		for i := range *entries {
			entry := &(*entries)[i]
			if entry.Status == ScheduledDispatching {
				entry.Status = ScheduledInterrupted
				entry.Error = "Delivery could not be confirmed. Check the Inbox before sending again."
				changed = true
			}
		}
		return changed
	})
	if err != nil {
		return err
	}
	slices.SortStableFunc(entries, func(a, b ScheduledMessage) int { return a.At.Compare(b.At) })
	for _, entry := range entries {
		if entry.Status != ScheduledPending || entry.At.After(now) {
			continue
		}
		claimed, err := l.updateScheduled(entry.ID, ScheduledPending, ScheduledDispatchResult{Status: ScheduledDispatching}, "")
		if err != nil {
			return err
		}
		if !claimed {
			continue
		}
		result, sendErr := send(entry)
		var detail string
		if sendErr != nil {
			result.Status, detail = ScheduledFailed, sendErr.Error()
		}
		if _, err := l.updateScheduled(entry.ID, ScheduledDispatching, result, detail); err != nil {
			return err
		}
	}
	return nil
}

func (l *Ledger) updateScheduled(id, from string, result ScheduledDispatchResult, detail string) (bool, error) {
	var changed bool
	_, err := l.withScheduled(func(entries *[]ScheduledMessage) bool {
		for i := range *entries {
			entry := &(*entries)[i]
			if entry.ID == id && entry.Status == from {
				entry.Status = result.Status
				entry.Result = result.Thread
				entry.MessageAt = result.MessageAt
				entry.Error = detail
				changed = true
				return true
			}
		}
		return false
	})
	return changed, err
}

func (l *Ledger) withScheduled(change func(*[]ScheduledMessage) bool) (entries []ScheduledMessage, err error) {
	f, err := l.acquire()
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, release(f)) }()
	path := filepath.Join(l.dir, "scheduled.json")
	raw, err := os.ReadFile(path) //nolint:gosec // operator-local state file
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, fmt.Errorf("decode scheduled messages: %w", err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("read scheduled messages: %w", err)
	}
	if change == nil || !change(&entries) {
		return entries, nil
	}
	raw, err = json.Marshal(entries)
	if err != nil {
		return nil, fmt.Errorf("encode scheduled messages: %w", err)
	}
	if err := writeAtomic(path, raw, 0o600, l.dir, l.noSync); err != nil {
		return nil, err
	}
	if l.noSync {
		return entries, nil
	}
	// Persist the rename before a committed claim may lead to delivery.
	dir, err := os.Open(l.dir)
	if err != nil {
		return nil, fmt.Errorf("open scheduled state directory: %w", err)
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return nil, fmt.Errorf("sync scheduled state directory: %w", err)
	}
	return entries, nil
}
