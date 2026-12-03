package decide

import (
	"errors"
	"testing"
	"time"
)

func TestQuietArchivable(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	read := func(m int) *time.Time { t := ago(m); return &t }
	ask := func(m int) Message {
		return Message{Author: "ada", Time: ago(m), Text: "Which?", Options: []Option{{Key: "a", Label: "x"}}}
	}
	mine := func(m int) Message { return Message{Author: Human, Time: ago(m), Text: "a: x", OptionKey: "a"} }
	snooze := now.Add(time.Hour)
	tenMin := 10 * time.Minute
	for _, tc := range []struct {
		name  string
		it    Item
		quiet time.Duration
		want  bool
	}{
		{"read and quiet long enough", Item{State: StateOpen, ReadAt: read(25), Messages: []Message{ask(30)}}, tenMin, true},
		{"a read note", Item{Kind: KindRelay, Class: ClassNote, State: StateOpen, ReadAt: read(25), Messages: []Message{ask(30)}}, tenMin, true},
		{"an unanswered question stays", Item{Kind: KindRelay, State: StateOpen, Options: []Option{{Key: "a"}}, ReadAt: read(15), Messages: []Message{ask(20)}}, tenMin, false},
		{"an unanswered free-text question stays", Item{Kind: KindRelay, Class: ClassFact, State: StateOpen, FreeText: true, ReadAt: read(15), Messages: []Message{ask(20)}}, tenMin, false},
		{"my answer is the last word, the agent never picked it up", Item{State: StateAnswered, Messages: []Message{ask(30), mine(20)}}, tenMin, false},
		{"my answer is the last word but over a day old", Item{State: StateAnswered, Messages: []Message{ask(1600), mine(1500)}}, tenMin, true},
		{"my reply is the last word on an open thread", Item{State: StateOpen, ReadAt: read(25), Messages: []Message{ask(40), mine(30)}}, tenMin, false},
		{"the agent reported back after my answer", Item{State: StateOpen, ReadAt: read(15), Messages: []Message{ask(40), mine(30), {Author: "ada", Time: ago(20), Text: "PR opened"}}}, tenMin, true},
		{"an answered question the agent reopened with a reply", Item{Kind: KindRelay, State: StateOpen, FreeText: true, Answer: &Answer{Key: "a", AnsweredAt: read(30)}, ReadAt: read(15), Messages: []Message{ask(40), mine(30), {Author: "ada", Time: ago(20), Text: "PR opened"}}}, tenMin, true},
		{"a follow-up question after my answer stays", Item{Kind: KindRelay, State: StateOpen, FreeText: true, Options: []Option{{Key: "a"}}, Answer: &Answer{Key: "a", AnsweredAt: read(30)}, ReadAt: read(15), Messages: []Message{ask(40), mine(30), ask(20)}}, tenMin, false},
		{"done with my reply as the last word", Item{State: StateDone, ReadAt: read(15), Messages: []Message{ask(40), mine(20)}}, tenMin, true},
		{"read but still within the quiet time", Item{State: StateOpen, ReadAt: read(1), Messages: []Message{ask(5)}}, tenMin, false},
		{"unread", Item{State: StateOpen, Messages: []Message{ask(30)}}, tenMin, false},
		{"marked unread", Item{State: StateOpen, Unread: true, ReadAt: read(25), Messages: []Message{ask(30)}}, tenMin, false},
		{"off", Item{State: StateOpen, ReadAt: read(25), Messages: []Message{ask(30)}}, 0, false},
		{"snoozed", Item{State: StateOpen, ReadAt: read(25), SnoozedUntil: &snooze, Messages: []Message{ask(30)}}, tenMin, false},
		{"done and read", Item{State: StateDone, ReadAt: read(25), Messages: []Message{ask(30)}}, tenMin, true},
		{"done and read, still within the quiet time", Item{State: StateDone, ReadAt: read(1), Messages: []Message{ask(5)}}, tenMin, false},
		{"done but unread", Item{State: StateDoneUnread, Unread: true, Messages: []Message{ask(30)}}, tenMin, false},
		{"answered, still within the quiet time", Item{State: StateAnswered, Messages: []Message{ask(30), mine(5)}}, tenMin, false},
		{"withdrawn", Item{State: StateWithdrawn, ReadAt: read(25), Messages: []Message{ask(30)}}, tenMin, false},
		{"already hidden", Item{State: StateOpen, ReadAt: read(25), ArchivedAt: read(15), Messages: []Message{ask(30)}}, tenMin, false},
		{"hidden, then a new message I read", Item{State: StateOpen, ReadAt: read(15), ArchivedAt: read(25), Messages: []Message{ask(30), ask(20)}}, tenMin, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := QuietArchivable(&tc.it, tc.quiet, now); got != tc.want {
				t.Errorf("QuietArchivable = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestQuietArchivedEndsWithTheNextMessage(t *testing.T) {
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	it := Item{ArchivedAt: &at, Messages: []Message{{Author: "ada", Time: at.Add(-time.Minute)}}}
	if !it.QuietArchived() {
		t.Fatal("QuietArchived = false right after the archive")
	}
	it.Messages = append(it.Messages, Message{Author: "ada", Time: at.Add(time.Minute)})
	if it.QuietArchived() {
		t.Error("a newer message left the thread hidden")
	}
}

// The quiet archive only hides a thread: an agent waiting on it sees the
// same state and messages, I can still answer it, and its next message
// brings it back.
func TestQuietArchiveChangesNothingAnAgentReads(t *testing.T) {
	l, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tick := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { tick = tick.Add(time.Second); return tick }
	q, err := l.Create(&Item{Class: ClassDecision, Kind: KindRelay, Owner: "ada", Question: "Which?", Options: []Option{{Key: "a", Label: "x"}, {Key: "b", Label: "y"}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := l.QuietArchive(q.ID, q.LastMessageAt())
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateOpen || len(got.Messages) != len(q.Messages) || got.Outcome != "" || !got.QuietArchived() {
		t.Fatalf("after QuietArchive: state %s, %d messages, outcome %q, hidden %v", got.State, len(got.Messages), got.Outcome, got.QuietArchived())
	}
	ans, err := l.Answer(q.ID, "a", ViaUI)
	if err != nil {
		t.Fatalf("answering a hidden question: %v", err)
	}
	if ans.State != StateAnswered {
		t.Fatalf("state after answer = %s", ans.State)
	}
	if _, err := l.QuietArchive(q.ID, ans.LastMessageAt()); err != nil {
		t.Fatal(err)
	}
	shown, err := l.Get(q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if shown.State != StateAnswered || shown.Answer == nil {
		t.Errorf("a hidden answered thread shows state %s, answer %v; want answered", shown.State, shown.Answer)
	}
	if _, err := l.QuietArchive(q.ID, ans.LastMessageAt().Add(-time.Second)); !errors.Is(err, ErrNewerMessage) {
		t.Errorf("an archive older than the last message: err = %v, want ErrNewerMessage", err)
	}
	back, err := l.Reply(q.ID, "ada", "done", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if back.QuietArchived() {
		t.Error("the agent's next message left the thread hidden")
	}
}

func TestCheckAutoArchiveQuietMinutes(t *testing.T) {
	for _, n := range []int{-1, 0, 5, 10, 30, 60} {
		if err := CheckAutoArchiveQuietMinutes(&n); err != nil {
			t.Errorf("%d: %v", n, err)
		}
	}
	if err := CheckAutoArchiveQuietMinutes(nil); err != nil {
		t.Errorf("unset: %v", err)
	}
	for _, n := range []int{-2, 1, 15, 120} {
		if err := CheckAutoArchiveQuietMinutes(&n); err == nil {
			t.Errorf("%d: want an error", n)
		}
	}
	five := 5
	if got := (Config{UI: InboxUI{AutoArchiveQuietMinutes: &five}}).AutoArchiveQuiet(); got != 5*time.Minute {
		t.Errorf("AutoArchiveQuiet = %v", got)
	}
	off := QuietArchiveOff
	if got := (Config{UI: InboxUI{AutoArchiveQuietMinutes: &off}}).AutoArchiveQuiet(); got >= 0 {
		t.Errorf("Off AutoArchiveQuiet = %v, want negative", got)
	}
	if got := (Config{}).AutoArchiveQuiet(); got != time.Duration(DefaultAutoArchiveQuietMinutes)*time.Minute {
		t.Errorf("default AutoArchiveQuiet = %v", got)
	}
}

// A manual Archive closes the thread and hides it at once, so it leaves
// an inbox that keeps answered and done threads until they go quiet.
func TestArchiveHidesTheThread(t *testing.T) {
	l, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tick := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { tick = tick.Add(time.Second); return tick }
	for _, done := range []bool{false, true} {
		q, err := l.Create(&Item{Class: ClassDecision, Kind: KindRelay, Owner: "ada", Question: "Ship it?", Options: []Option{{Key: "y", Label: "Yes"}}})
		if err != nil {
			t.Fatal(err)
		}
		if done {
			if _, err := l.Done(q.ID, "shipped"); err != nil {
				t.Fatal(err)
			}
		}
		cur, err := l.Get(q.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := l.Archive(q.ID, cur.LastMessageAt())
		if err != nil {
			t.Fatal(err)
		}
		if got.State != StateDone || !got.QuietArchived() {
			t.Errorf("already done %v: after Archive state %s, hidden %v; want done and hidden", done, got.State, got.QuietArchived())
		}
	}
}
