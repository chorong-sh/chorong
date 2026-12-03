package web

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/decide"
)

func TestQuietArchivePassHidesReadQuietThreadsAndChangesNoState(t *testing.T) {
	a := newAPI(t)
	led := a.open()
	note := func() decide.Item { return a.create(&decide.Item{Class: decide.ClassNote, Question: "Deployed."}) }
	read := note()
	waiting := a.create(&decide.Item{Question: "Which?", Options: []decide.Option{{Key: "a", Label: "x"}, {Key: "b", Label: "y"}}})
	for _, id := range []string{read.ID, waiting.ID} {
		if _, err := led.MarkRead(id); err != nil {
			t.Fatal(err)
		}
	}
	unread := note()

	var mu sync.Mutex
	var logs []string
	a.server.Logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logs = append(logs, fmt.Sprintf(format, args...))
	}
	quiet := 10 * time.Minute
	a.server.QuietArchive = func() (time.Duration, error) { return quiet, nil }

	a.server.Clock = func() time.Time { return testNow().Add(5 * time.Minute) }
	a.server.quietArchivePass()
	if early := a.get(read); early.QuietArchived() {
		t.Fatal("hidden after 5 quiet minutes")
	}

	a.server.Clock = func() time.Time { return testNow().Add(15 * time.Minute) }
	a.server.quietArchivePass()
	got := a.get(read)
	if !got.QuietArchived() {
		t.Error("a read note quiet for 15 minutes is not hidden")
	}
	if got.State != decide.StateOpen {
		t.Errorf("hiding changed the state to %s", got.State)
	}
	if u := a.get(unread); u.QuietArchived() {
		t.Error("an unread note was hidden")
	}
	if w := a.get(waiting); w.QuietArchived() {
		t.Error("a read question still waiting for my answer was hidden")
	}
	if len(logs) != 1 || !strings.Contains(logs[0], read.ID) {
		t.Errorf("logs = %q, want one line naming %s", logs, read.ID)
	}

	quiet = 0
	a.server.quietArchivePass()
	if len(logs) != 1 {
		t.Errorf("off still archived: %q", logs)
	}
}

func TestSettingsReadAndStoreTheQuietArchiveMinutes(t *testing.T) {
	a := newAPI(t)
	stored := -1
	a.server.QuietArchive = func() (time.Duration, error) { return 30 * time.Minute, nil }
	a.server.SetQuietArchive = func(m int) error { stored = m; return nil }

	got := a.wantOK(a.do("GET", "/api/v1/settings", ""), 200)
	if got["autoArchiveQuietMinutes"] != float64(30) {
		t.Errorf("GET settings = %v", got)
	}
	a.wantOK(a.do("PUT", "/api/v1/settings", `{"autoArchiveQuietMinutes":10}`), 200)
	if stored != 10 {
		t.Errorf("stored %d, want 10", stored)
	}
	a.wantOK(a.do("PUT", "/api/v1/settings", `{"autoArchiveQuietMinutes":-1}`), 200)
	if stored != -1 {
		t.Errorf("stored %d, want -1 (Off)", stored)
	}
	a.wantOK(a.do("PUT", "/api/v1/settings", `{"autoArchiveQuietMinutes":10}`), 200)
	a.wantErr(a.do("PUT", "/api/v1/settings", `{"autoArchiveQuietMinutes":15}`), 400)
	a.wantErr(a.do("PUT", "/api/v1/settings", `{}`), 400)
	if stored != 10 {
		t.Errorf("a refused write stored %d", stored)
	}
}

// An open page learns of a quiet archive from the event stream, so the
// row leaves without a reload.
func TestQuietArchivePassSendsADelta(t *testing.T) {
	a, srv := newSSE(t)
	n := a.create(&decide.Item{Class: decide.ClassNote, Question: "Deployed."})
	if _, err := a.open().MarkRead(n.ID); err != nil {
		t.Fatal(err)
	}
	c := openSSE(t, srv, "/api/v1/events", nil)
	if f := c.next(true); f.event != "resync" {
		t.Fatalf("first frame = %+v", f)
	}
	a.server.QuietArchive = func() (time.Duration, error) { return 10 * time.Minute, nil }
	a.server.Clock = func() time.Time { return testNow().Add(15 * time.Minute) }
	a.server.quietArchivePass()
	d := c.next(true)
	ch, _ := d.data["changes"].([]any)
	if d.event != "delta" || len(ch) != 1 {
		t.Fatalf("frame = %+v", d)
	}
	if item, _ := ch[0].(map[string]any)["item"].(map[string]any); item["id"] != n.ID {
		t.Errorf("delta item = %v, want %s", item, n.ID)
	}
}

// Answered and done threads I have read stay until they go quiet, then
// the pass hides them like any other read thread.
func TestQuietArchivePassHidesAnsweredAndDoneThreads(t *testing.T) {
	a := newAPI(t)
	led := a.open()
	ans := a.create(&decide.Item{Question: "Which?", Options: []decide.Option{{Key: "a", Label: "x"}, {Key: "b", Label: "y"}}})
	if _, err := led.Answer(ans.ID, "a", decide.ViaUI); err != nil {
		t.Fatal(err)
	}
	if _, err := led.Reply(ans.ID, ans.Owner, "PR opened.", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := led.MarkRead(ans.ID); err != nil {
		t.Fatal(err)
	}
	// stuck is answered, and its agent never picked the answer up.
	stuck := a.create(&decide.Item{Question: "Which?", Options: []decide.Option{{Key: "a", Label: "x"}, {Key: "b", Label: "y"}}})
	if _, err := led.Answer(stuck.ID, "a", decide.ViaUI); err != nil {
		t.Fatal(err)
	}
	done := a.create(&decide.Item{Question: "Ship it?", Options: []decide.Option{{Key: "y", Label: "Yes"}}})
	if _, err := led.MarkRead(done.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := led.Done(done.ID, "shipped"); err != nil {
		t.Fatal(err)
	}
	a.server.QuietArchive = func() (time.Duration, error) { return 10 * time.Minute, nil }
	a.server.Clock = func() time.Time { return testNow().Add(5 * time.Minute) }
	a.server.quietArchivePass()
	for _, it := range []decide.Item{ans, done} {
		if got := a.get(it); got.QuietArchived() {
			t.Fatalf("%s hidden after 5 quiet minutes", it.ID)
		}
	}
	a.server.Clock = func() time.Time { return testNow().Add(15 * time.Minute) }
	a.server.quietArchivePass()
	for _, it := range []decide.Item{ans, done} {
		if got := a.get(it); !got.QuietArchived() {
			t.Errorf("%s (%s) not hidden after 15 quiet minutes", it.ID, got.State)
		}
	}
	if got := a.get(stuck); got.QuietArchived() {
		t.Errorf("an answer the agent never picked up was hidden (%s)", got.State)
	}
}

func TestResyncCarriesTheQuietArchiveMinutes(t *testing.T) {
	a, srv := newSSE(t)
	a.server.QuietArchive = func() (time.Duration, error) { return 30 * time.Minute, nil }
	c := openSSE(t, srv, "/api/v1/events", nil)
	if f := c.next(true); f.event != "resync" || f.data["quietArchiveMinutes"] != float64(30) {
		t.Fatalf("resync quietArchiveMinutes = %v", f.data["quietArchiveMinutes"])
	}
}

// A question still waiting for my answer that was hidden before that
// rule existed comes back on the next pass, without waiting for a new
// message. Other hidden threads stay hidden.
func TestQuietArchivePassUnhidesAWaitingQuestion(t *testing.T) {
	for _, quiet := range []time.Duration{10 * time.Minute, 0, -time.Minute} {
		a := newAPI(t)
		led := a.open()
		waiting := a.create(&decide.Item{Question: "Which?", Options: []decide.Option{{Key: "a", Label: "x"}, {Key: "b", Label: "y"}}})
		note := a.create(&decide.Item{Class: decide.ClassNote, Question: "Deployed."})
		for _, it := range []decide.Item{waiting, note} {
			if _, err := led.QuietArchive(it.ID, it.LastMessageAt()); err != nil {
				t.Fatal(err)
			}
		}
		a.server.QuietArchive = func() (time.Duration, error) { return quiet, nil }
		a.server.quietArchivePass()
		if got := a.get(waiting); got.QuietArchived() || got.ArchivedAt != nil {
			t.Errorf("quiet %v: a hidden question waiting for my answer stays hidden (archivedAt %v)", quiet, got.ArchivedAt)
		}
		if got := a.get(note); !got.QuietArchived() {
			t.Errorf("quiet %v: a hidden note came back", quiet)
		}
	}
}

// Off never hides a thread: the pass leaves even a read, long-quiet note
// alone, and the page learns the mode as -1.
func TestQuietArchiveOffHidesNothing(t *testing.T) {
	a, srv := newSSE(t)
	led := a.open()
	n := a.create(&decide.Item{Class: decide.ClassNote, Question: "Deployed."})
	if _, err := led.MarkRead(n.ID); err != nil {
		t.Fatal(err)
	}
	a.server.QuietArchive = func() (time.Duration, error) { return -time.Minute, nil }
	a.server.Clock = func() time.Time { return testNow().Add(24 * time.Hour) }
	a.server.quietArchivePass()
	if got := a.get(n); got.QuietArchived() {
		t.Error("Off hid a read note")
	}
	c := openSSE(t, srv, "/api/v1/events", nil)
	if f := c.next(true); f.data["quietArchiveMinutes"] != float64(-1) {
		t.Errorf("resync quietArchiveMinutes = %v, want -1", f.data["quietArchiveMinutes"])
	}
}

// An answer the agent never picked up that was hidden before that rule
// comes back while it is under a day old; older ones stay hidden.
func TestQuietArchivePassUnhidesARecentStuckAnswer(t *testing.T) {
	for _, tc := range []struct {
		since time.Duration
		back  bool
	}{{5 * time.Hour, true}, {30 * time.Hour, false}} {
		a := newAPI(t)
		led := a.open()
		it := a.create(&decide.Item{Question: "Which?", Options: []decide.Option{{Key: "a", Label: "x"}, {Key: "b", Label: "y"}}})
		ans, err := led.Answer(it.ID, "a", decide.ViaUI)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := led.QuietArchive(it.ID, ans.LastMessageAt()); err != nil {
			t.Fatal(err)
		}
		a.server.QuietArchive = func() (time.Duration, error) { return 10 * time.Minute, nil }
		a.server.Clock = func() time.Time { return testNow().Add(tc.since) }
		a.server.quietArchivePass()
		if got := a.get(it); got.QuietArchived() == tc.back {
			t.Errorf("%v after my answer: hidden %v, want hidden %v", tc.since, got.QuietArchived(), !tc.back)
		}
	}
}
