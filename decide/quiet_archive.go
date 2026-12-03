package decide

import (
	"fmt"
	"slices"
	"time"
)

// AutoArchiveQuietChoices are the allowed ui.autoArchiveQuietMinutes
// values; 0 is off.
var AutoArchiveQuietChoices = []int{0, 5, 10, 30, 60}

// DefaultAutoArchiveQuietMinutes applies when ui.autoArchiveQuietMinutes
// is unset: off.
const DefaultAutoArchiveQuietMinutes = 0

// CheckAutoArchiveQuietMinutes reports an error when minutes is set to a
// value outside AutoArchiveQuietChoices.
func CheckAutoArchiveQuietMinutes(minutes *int) error {
	if minutes == nil || slices.Contains(AutoArchiveQuietChoices, *minutes) {
		return nil
	}
	return fmt.Errorf("ui.autoArchiveQuietMinutes is %d; want one of %v", *minutes, AutoArchiveQuietChoices)
}

// AutoArchiveQuiet is how long a thread that does not need me stays quiet
// before it is archived; zero is off.
func (c Config) AutoArchiveQuiet() time.Duration {
	m := DefaultAutoArchiveQuietMinutes
	if c.UI.AutoArchiveQuietMinutes != nil {
		m = *c.UI.AutoArchiveQuietMinutes
	}
	return time.Duration(m) * time.Minute
}

// QuietArchivable reports whether it does not need me and has had no new
// message for at least quiet before now, so archiving it hides nothing I
// owe an answer to. It does not need me when it is done-unread, a note
// whose last word is the agent's, or an answered thread whose agent
// reported back without asking again. An open question I have not
// answered, a follow-up with options, a thread waiting on the agent and a
// snoozed one never qualify.
func QuietArchivable(it *Item, quiet time.Duration, now time.Time) bool {
	if quiet <= 0 || now.Sub(it.LastMessageAt()) < quiet {
		return false
	}
	if it.State == StateDoneUnread {
		return true
	}
	if it.State != StateOpen || it.Snoozed() {
		return false
	}
	last := lastWord(it)
	if last == nil || last.Author == Human {
		return false
	}
	if it.EffectiveClass() == ClassNote {
		return true
	}
	return humanAnswered(it) && len(last.Options) == 0
}

// lastWord is the newest message that is not a system note, or nil.
func lastWord(it *Item) *Message {
	for i := len(it.Messages) - 1; i >= 0; i-- {
		if it.Messages[i].Author != "system" {
			return &it.Messages[i]
		}
	}
	return nil
}

func humanAnswered(it *Item) bool {
	if it.Answer != nil {
		return true
	}
	for _, m := range it.Messages {
		if m.Author == Human && (m.OptionKey != "" || m.AnswerType != "") {
			return true
		}
	}
	return false
}
