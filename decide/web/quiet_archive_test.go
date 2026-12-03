package web

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/decide"
)

func TestQuietArchivePassArchivesOnlyQuietThreadsThatDoNotNeedMe(t *testing.T) {
	a := newAPI(t)
	led := a.open()
	ask := func() decide.Item {
		return a.create(&decide.Item{Question: "Which?", Options: []decide.Option{{Key: "a", Label: "x"}, {Key: "b", Label: "y"}}})
	}
	fyi := ask()
	if _, err := led.Answer(fyi.ID, "a", decide.ViaUI); err != nil {
		t.Fatal(err)
	}
	if _, err := led.Reply(fyi.ID, "ada", "done", nil, false); err != nil {
		t.Fatal(err)
	}
	open := ask()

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
	if got := a.get(fyi).State; got != decide.StateOpen {
		t.Fatalf("after 5 quiet minutes the FYI thread is %s, want open", got)
	}

	a.server.Clock = func() time.Time { return testNow().Add(15 * time.Minute) }
	a.server.quietArchivePass()
	if got := a.get(fyi).State; got != decide.StateDone {
		t.Errorf("after 15 quiet minutes the FYI thread is %s, want done", got)
	}
	if got := a.get(open).State; got != decide.StateOpen {
		t.Errorf("an unanswered question is %s, want open", got)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], fyi.ID) {
		t.Errorf("logs = %q, want one line naming %s", logs, fyi.ID)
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
	a.wantErr(a.do("PUT", "/api/v1/settings", `{"autoArchiveQuietMinutes":15}`), 400)
	a.wantErr(a.do("PUT", "/api/v1/settings", `{}`), 400)
	if stored != 10 {
		t.Errorf("a refused write stored %d", stored)
	}
}
