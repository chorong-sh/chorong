package decide

import (
	"testing"
	"time"
)

func TestQuietArchivable(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	ask := Message{Author: "ada", Time: ago(60), Text: "Which?", Options: []Option{{Key: "a", Label: "x"}}}
	answer := Message{Author: Human, Time: ago(50), Text: "a: x", OptionKey: "a", OptionLabel: "x"}
	report := func(m int) Message { return Message{Author: "ada", Time: ago(m), Text: "done"} }
	followUp := Message{Author: "ada", Time: ago(20), Text: "Next?", Options: []Option{{Key: "b", Label: "y"}}}
	answered := &Answer{Value: "a", Key: "a", Label: "x"}
	snooze := now.Add(time.Hour)
	tenMin := 10 * time.Minute
	for _, tc := range []struct {
		name  string
		it    Item
		quiet time.Duration
		want  bool
	}{
		{"FYI quiet long enough", Item{State: StateOpen, Answer: answered, Messages: []Message{ask, answer, report(20)}}, tenMin, true},
		{"FYI still within the quiet time", Item{State: StateOpen, Answer: answered, Messages: []Message{ask, answer, report(5)}}, tenMin, false},
		{"off", Item{State: StateOpen, Answer: answered, Messages: []Message{ask, answer, report(20)}}, 0, false},
		{"done-unread", Item{State: StateDoneUnread, Messages: []Message{report(30)}}, tenMin, true},
		{"note", Item{State: StateOpen, Class: ClassNote, Messages: []Message{report(30)}}, tenMin, true},
		{"open question never answered", Item{State: StateOpen, Messages: []Message{ask}}, tenMin, false},
		{"follow-up with options after my answer", Item{State: StateOpen, Answer: answered, Messages: []Message{ask, answer, followUp}}, tenMin, false},
		{"my message is the last word", Item{State: StateOpen, Answer: answered, Messages: []Message{ask, answer}}, tenMin, false},
		{"answered, agent has not reported", Item{State: StateAnswered, Answer: answered, Messages: []Message{ask, answer}}, tenMin, false},
		{"snoozed", Item{State: StateOpen, Answer: answered, SnoozedUntil: &snooze, Messages: []Message{ask, answer, report(20)}}, tenMin, false},
		{"already done", Item{State: StateDone, Messages: []Message{report(30)}}, tenMin, false},
		{"withdrawn", Item{State: StateWithdrawn, Messages: []Message{report(30)}}, tenMin, false},
		{"system note last does not count as the agent", Item{State: StateOpen, Messages: []Message{ask, {Author: "system", Time: ago(30), Text: "moved"}}}, tenMin, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := QuietArchivable(&tc.it, tc.quiet, now); got != tc.want {
				t.Errorf("QuietArchivable = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCheckAutoArchiveQuietMinutes(t *testing.T) {
	for _, n := range []int{0, 5, 10, 30, 60} {
		if err := CheckAutoArchiveQuietMinutes(&n); err != nil {
			t.Errorf("%d: %v", n, err)
		}
	}
	if err := CheckAutoArchiveQuietMinutes(nil); err != nil {
		t.Errorf("unset: %v", err)
	}
	for _, n := range []int{-1, 1, 15, 120} {
		if err := CheckAutoArchiveQuietMinutes(&n); err == nil {
			t.Errorf("%d: want an error", n)
		}
	}
	five := 5
	if got := (Config{UI: InboxUI{AutoArchiveQuietMinutes: &five}}).AutoArchiveQuiet(); got != 5*time.Minute {
		t.Errorf("AutoArchiveQuiet = %v", got)
	}
	if got := (Config{}).AutoArchiveQuiet(); got != time.Duration(DefaultAutoArchiveQuietMinutes)*time.Minute {
		t.Errorf("default AutoArchiveQuiet = %v", got)
	}
}
