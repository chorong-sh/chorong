package decide

import (
	"fmt"
	"slices"
	"time"
)

// QuietArchiveOff never hides a thread: answered and done threads stay in
// decide web's inbox until I archive them. 0 is "immediately": nothing is
// hidden either, but the inbox drops a thread the moment it is answered
// or done, as before the quiet archive existed.
const QuietArchiveOff = -1

// AutoArchiveQuietChoices are the allowed ui.autoArchiveQuietMinutes
// values: Off, immediately, or a wait in minutes.
var AutoArchiveQuietChoices = []int{QuietArchiveOff, 0, 5, 10, 30, 60}

// DefaultAutoArchiveQuietMinutes applies when ui.autoArchiveQuietMinutes
// is unset: immediately.
const DefaultAutoArchiveQuietMinutes = 0

// CheckAutoArchiveQuietMinutes reports an error when minutes is set to a
// value outside AutoArchiveQuietChoices.
func CheckAutoArchiveQuietMinutes(minutes *int) error {
	if minutes == nil || slices.Contains(AutoArchiveQuietChoices, *minutes) {
		return nil
	}
	return fmt.Errorf("ui.autoArchiveQuietMinutes is %d; want one of %v", *minutes, AutoArchiveQuietChoices)
}

// AutoArchiveQuiet is how long a read thread stays quiet before it is
// hidden. Zero (immediately) and negative (Off) hide nothing.
func (c Config) AutoArchiveQuiet() time.Duration {
	m := DefaultAutoArchiveQuietMinutes
	if c.UI.AutoArchiveQuietMinutes != nil {
		m = *c.UI.AutoArchiveQuietMinutes
	}
	return time.Duration(m) * time.Minute
}

// QuietArchivable reports whether the quiet archive should hide it now:
// I have read it, no message came in the last quiet, and it is not
// already hidden, snoozed or withdrawn. Answered and done threads count,
// so they leave the inbox the same way. A question still waiting for my
// answer is never hidden, nor is an answered or open thread whose last
// word is mine: its agent never picked my answer up, and decide web marks
// it so I can see the session is stuck.
func QuietArchivable(it *Item, quiet time.Duration, now time.Time) bool {
	if quiet <= 0 || it.State == StateWithdrawn || it.Snoozed() || it.QuietArchived() || openQuestion(it) || awaitingAgent(it) {
		return false
	}
	return !hasUnread(it) && now.Sub(it.LastMessageAt()) >= quiet
}

// QuietArchived reports whether the quiet archive or Archive hid it and
// no message came since.
func (it *Item) QuietArchived() bool {
	return it.ArchivedAt != nil && !it.LastMessageAt().After(*it.ArchivedAt)
}

// QuietArchive hides id from the inbox when every message is at or before
// seen; a newer message returns ErrNewerMessage. Unlike Archive it leaves
// the state, outcome and messages alone, so an agent waiting on the item
// sees no change and I can still answer it. Its next message shows it
// again.
func (l *Ledger) QuietArchive(id string, seen time.Time) (Item, error) {
	var updated Item
	err := l.locked(true, func(st *store) error {
		it, err := findItem(st, id)
		if err != nil {
			return err
		}
		if it.LastMessageAt().After(seen) {
			return ErrNewerMessage
		}
		now := l.clock().UTC()
		it.ArchivedAt = &now
		updated = *it
		return nil
	})
	if err != nil {
		return Item{}, err
	}
	return updated, nil
}

// WaitingButHidden reports whether it is hidden though it is a question
// still waiting for my answer, which the quiet archive never hides. Such
// a thread was hidden before that rule existed.
func WaitingButHidden(it *Item) bool {
	return it.QuietArchived() && openQuestion(it)
}

// QuietUnhide clears archivedAt when id is still a question waiting for
// my answer, so it shows in the inbox again. Otherwise it changes
// nothing.
func (l *Ledger) QuietUnhide(id string) (Item, error) {
	var updated Item
	err := l.locked(true, func(st *store) error {
		it, err := findItem(st, id)
		if err != nil {
			return err
		}
		if WaitingButHidden(it) {
			it.ArchivedAt = nil
		}
		updated = *it
		return nil
	})
	if err != nil {
		return Item{}, err
	}
	return updated, nil
}

// awaitingAgent reports whether it is answered or open and its newest
// message other than a system note is mine.
func awaitingAgent(it *Item) bool {
	if it.State != StateAnswered && it.State != StateOpen {
		return false
	}
	for i := len(it.Messages) - 1; i >= 0; i-- {
		if it.Messages[i].Author != "system" {
			return it.Messages[i].Author == Human
		}
	}
	return false
}
