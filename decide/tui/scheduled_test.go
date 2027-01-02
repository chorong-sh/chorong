package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chorong-sh/chorong/decide"
)

func TestFollowDispatchesScheduledMessageOnce(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	const reservations = `[
		{"id":"due","at":"2026-12-01T12:00:00Z","text":"scheduled message","recipient":"Ada","pane":"w1:p9","status":"pending"},
		{"id":"future","at":"2026-12-01T12:01:00Z","text":"future message","recipient":"Ada","pane":"w1:p9","status":"pending"},
		{"id":"abandoned","at":"2026-12-01T11:59:00Z","text":"interrupted message","recipient":"Ada","pane":"w1:p9","status":"dispatching"}
	]`
	path := filepath.Join(dir, "scheduled.json")
	if err := os.WriteFile(path, []byte(reservations), 0o600); err != nil {
		t.Fatal(err)
	}
	var notes []string
	backend := LocalBackend{
		Dir: dir,
		Now: func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) },
		RunSend: func(args []string) error {
			notes = append(notes, args[len(args)-1])
			return nil
		},
	}
	restarted := backend
	for _, b := range []*LocalBackend{&backend, &restarted} {
		if err := b.FollowDue(); err != nil {
			t.Fatal(err)
		}
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "scheduled message") {
		t.Fatalf("dispatch calls = %q, want only the due scheduled message once", notes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "interrupted") || !strings.Contains(string(raw), "delivered") {
		t.Fatalf("want interrupted and delivered outcomes, got %s", raw)
	}
}

func TestScheduleComposerShortcutAndCancel(t *testing.T) {
	for _, kind := range []composerKind{composerNote, composerReply} {
		m, led, item := composerModel(t, kind)
		now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		m.Now = func() time.Time { return now }
		if kind == composerReply {
			if _, err := led.Answer(item.ID, "a", decide.ViaUI); err != nil {
				t.Fatal(err)
			}
			if err := m.Reload(); err != nil {
				t.Fatal(err)
			}
		}
		m.width, m.height = 120, 30
		sends := typeDraft(t, m)
		if !strings.Contains(visibleLine(m.View()), "Send later") {
			t.Fatal("composer missing Send later button")
		}
		shortcut := tea.KeyCtrlL
		wantDelay := 5 * time.Minute
		if kind == composerReply {
			clickOn(t, m, "[Send later", 2)
			if m.schedule == nil {
				t.Fatal("clicking Send later did not open the picker")
			}
			sendKey(t, m, tea.KeyMsg{Type: tea.KeyEsc})
			keys, err := decide.ResolveKeyMap(map[string][]string{"compose.sendLater": {"ctrl+t"}})
			if err != nil {
				t.Fatal(err)
			}
			m.SetKeys(keys)
			shortcut = tea.KeyCtrlT
			wantDelay = 45 * time.Minute
		}
		sendKey(t, m, tea.KeyMsg{Type: shortcut})
		if !strings.Contains(visibleLine(m.View()), "15m") {
			t.Fatal("shortcut did not open the send-time picker")
		}
		if kind == composerReply {
			press(t, m, "45m")
		}
		sendKey(t, m, tea.KeyMsg{Type: tea.KeyEnter})
		if *sends != 0 {
			t.Fatalf("reservation dispatched immediately (%d sends)", *sends)
		}
		messages, err := led.ScheduledMessages()
		if err != nil || len(messages) != 1 || !messages[0].At.Equal(now.Add(wantDelay)) {
			t.Fatalf("want one reservation after %v, got %+v, err = %v", wantDelay, messages, err)
		}
		press(t, m, "gl")
		if view := visibleLine(m.View()); !strings.Contains(view, "Pending · scheduled") || !strings.Contains(view, "hi") {
			t.Fatalf("scheduled view missing reservation:\n%s", view)
		}
		press(t, m, "d")
		if !strings.Contains(visibleLine(m.View()), "No scheduled messages") {
			t.Fatal("the pending reservation was not canceled")
		}
	}
}

func TestSendLaterPresetNavigation(t *testing.T) {
	m, led, _ := composerModel(t, composerNote)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	typeDraft(t, m)
	sendKey(t, m, tea.KeyMsg{Type: tea.KeyCtrlL})
	press(t, m, "j")
	sendKey(t, m, tea.KeyMsg{Type: tea.KeyDown})
	press(t, m, "k")
	if m.schedule.cursor != 1 || m.schedule.custom != "" {
		t.Fatalf("preset selection = %+v, want 15m and empty custom input", m.schedule)
	}
	press(t, m, "\r")
	entries, err := led.ScheduledMessages()
	if err != nil || len(entries) != 1 || !entries[0].At.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("reservations = %+v, err = %v", entries, err)
	}
}

func TestSendLaterCustomTimeUsesSnoozeValidation(t *testing.T) {
	m, led, _ := composerModel(t, composerNote)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.FixedZone("KST", 9*60*60))
	m.Now = func() time.Time { return now }
	m.UTC = true
	typeDraft(t, m)
	sendKey(t, m, tea.KeyMsg{Type: tea.KeyCtrlL})

	press(t, m, "jjjkj\r")
	_, wantErr := decide.ParseSnooze("kj", now.UTC())
	if m.schedule == nil || m.schedule.custom != "kj" || m.schedule.error != wantErr.Error() {
		t.Fatalf("invalid custom selection = %+v, want retained input and %v", m.schedule, wantErr)
	}
	if entries, err := led.ScheduledMessages(); err != nil || len(entries) != 0 {
		t.Fatalf("invalid time created reservations = %+v, err = %v", entries, err)
	}
	press(t, m, "\x7f\x7fmon 9:00")
	if m.schedule.error != "" {
		t.Fatalf("validation error after editing = %q", m.schedule.error)
	}
	press(t, m, "\r")
	want, err := decide.ParseSnooze("mon 9:00", now.UTC())
	if err != nil {
		t.Fatal(err)
	}
	entries, err := led.ScheduledMessages()
	if err != nil || len(entries) != 1 || !entries[0].At.Equal(want) {
		t.Fatalf("reservations = %+v, want %v, err = %v", entries, want, err)
	}
}

func TestScheduledDispatchClaimBlocksConcurrentPassAndCancel(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	led := openLedger(t, dir)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	led.SetClock(func() time.Time { return now })
	message, err := led.ScheduleMessage(decide.ScheduledMessage{
		At: now.Add(time.Minute), Text: "note", Recipient: "ada", Pane: "p1",
	})
	if err != nil {
		t.Fatal(err)
	}
	started, finish := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	var dispatchErr error
	defer func() {
		close(finish)
		<-done
		if dispatchErr != nil {
			t.Error(dispatchErr)
		}
	}()
	go func() {
		defer close(done)
		dispatchErr = led.DispatchScheduled(message.At, func(decide.ScheduledMessage) (decide.ScheduledDispatchResult, error) {
			close(started)
			<-finish
			return decide.ScheduledDispatchResult{Status: decide.ScheduledDelivered, Thread: "thread"}, nil
		})
	}()
	select {
	case <-started:
	case <-done:
		t.Fatalf("dispatch ended before claim: %v", dispatchErr)
	case <-time.After(5 * time.Second):
		t.Fatal("dispatch did not claim the message")
	}
	second := openLedger(t, dir)
	if err := second.DispatchScheduled(message.At, func(decide.ScheduledMessage) (decide.ScheduledDispatchResult, error) {
		t.Error("a second dispatcher reached delivery")
		return decide.ScheduledDispatchResult{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := second.CancelScheduled(message.ID); err == nil {
		t.Fatal("canceled a message after dispatch had started")
	}
}

func TestScheduledReplyKeepsRouteAndReportsQueued(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	led := openLedger(t, dir)
	item := mustCreate(t, led, &decide.Item{
		Owner: "ada", NotifyPane: "agentbus:ada", Question: "thread", Kind: decide.KindRelay,
		Worker: "bea", WorkerNotifyPane: "agentbus:bea",
	})
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var recipients []string
	b := LocalBackend{
		Dir: dir, Now: func() time.Time { return now },
		BusRun: func(_ context.Context, args []string) ([]byte, error) {
			recipients = append(recipients, args[1])
			return []byte("m-7f3a queued\n"), nil
		},
	}
	at := now.Add(time.Minute)
	if _, err := b.scheduleMessage(decide.ScheduledMessage{At: at, Thread: item.ID, Text: "hello"}, decide.RouteBoth); err != nil {
		t.Fatal(err)
	}
	if _, err := led.Assign(item.ID, decide.Assign{Worker: "cy"}); err != nil {
		t.Fatal(err)
	}
	now = at
	if err := b.FollowDue(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(recipients, []string{"ada", "bea"}) {
		t.Fatalf("reply went to %v, want original owner and worker", recipients)
	}
	got, err := led.ScheduledMessages()
	if err != nil || len(got) != 1 || got[0].Status != decide.ScheduledQueued || got[0].Result != item.ID {
		t.Fatalf("reservations = %+v, err = %v", got, err)
	}
}

func TestScheduledFailureAndNewOptionsNeedManualReview(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	led := openLedger(t, dir)
	item := mustCreate(t, led, &decide.Item{
		Owner: "ada", NotifyPane: "p1", Question: "thread", Kind: decide.KindRelay,
	})
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	calls := 0
	b := LocalBackend{Dir: dir, Now: func() time.Time { return now }, RunSend: func([]string) error {
		calls++
		return errors.New("transport lost connection")
	}}
	at := now.Add(time.Minute)
	if _, err := b.scheduleMessage(decide.ScheduledMessage{At: at, Thread: item.ID, Text: "hello"}, ""); err != nil {
		t.Fatal(err)
	}
	opt := []decide.Option{{Key: "a", Label: "Alpha"}}
	if _, err := led.Reply(item.ID, "ada", "choose", opt, true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.scheduleMessage(decide.ScheduledMessage{At: at, Thread: item.ID, Text: "another"}, ""); err == nil {
		t.Fatal("scheduled text for an open options question")
	}
	if _, err := b.scheduleMessage(decide.ScheduledMessage{At: at, Recipient: "ada", Pane: "p1", Text: "hello"}, ""); err != nil {
		t.Fatal(err)
	}
	now = at
	for range 2 {
		if err := b.FollowDue(); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("attempts = %d, want one new-message attempt and no reply attempt", calls)
	}
	got, err := led.ScheduledMessages()
	if err != nil || len(got) != 2 || got[0].Status != decide.ScheduledFailed || got[1].Status != decide.ScheduledFailed ||
		!strings.Contains(got[0].Error, "option") || !strings.Contains(got[1].Error, "lost connection") {
		t.Fatalf("reservations = %+v, err = %v", got, err)
	}
	thread, err := led.Get(item.ID)
	if err != nil || thread.Answer != nil {
		t.Fatalf("scheduled reply acted on options: %+v, err = %v", thread.Answer, err)
	}
}

func TestScheduleRejectsReplyThatWouldAnswerAnOpenQuestion(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	led := openLedger(t, dir)
	item := mustCreate(t, led, &decide.Item{
		Owner: "ada", Question: "Please answer", Kind: decide.KindRelay, FreeText: true,
	})
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	b := LocalBackend{Dir: dir, Now: func() time.Time { return now }}
	_, err := b.scheduleMessage(decide.ScheduledMessage{
		At: now.Add(time.Minute), Thread: item.ID, Text: "Plain reply",
	}, "")
	if err == nil {
		t.Fatal("scheduled a reply that would answer an open question and could trigger follow-up delivery")
	}
}

func TestScheduledSidebarOpensReservations(t *testing.T) {
	m := New(t.TempDir())
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	m.width, m.height = 120, 26
	led, err := m.scheduler().ledger()
	if err != nil {
		t.Fatal(err)
	}
	_, err = led.ScheduleMessage(decide.ScheduledMessage{
		At: now.Add(time.Hour), Recipient: "ada", Pane: "p1", Text: "scheduled from inbox",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Reload(); err != nil {
		t.Fatal(err)
	}
	clickOn(t, m, "Scheduled", 0)
	if view := visibleLine(m.View()); !strings.Contains(view, "Pending · scheduled") || !strings.Contains(view, "scheduled from inbox") {
		t.Fatalf("scheduled view missing reservation:\n%s", view)
	}
	press(t, m, "d")
	entries, err := led.ScheduledMessages()
	if err != nil || len(entries) != 0 {
		t.Fatalf("after cancel: entries = %+v, err = %v", entries, err)
	}
	sendKey(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.scheduled != nil || !strings.Contains(visibleLine(m.View()), "[Inbox]") {
		t.Fatal("Esc did not return to the inbox")
	}
}

func TestScheduledViewTracksConfirmedDelivery(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	led := openLedger(t, dir)
	item := mustCreate(t, led, &decide.Item{
		Owner: "ada", NotifyPane: "agentbus:ada", Question: "thread", Kind: decide.KindRelay,
		Worker: "bea", WorkerNotifyPane: "agentbus:bea",
	})
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	next := 0
	status := ""
	b := &LocalBackend{
		Dir: dir, Now: func() time.Time { return now },
		BusRun: func(_ context.Context, args []string) ([]byte, error) {
			if args[0] == "status" {
				return []byte(status), nil
			}
			next++
			return []byte(fmt.Sprintf("m-%d queued for delivery\n", next)), nil
		},
	}
	at := now.Add(time.Minute)
	reservation, err := b.scheduleMessage(decide.ScheduledMessage{At: at, Thread: item.ID, Text: "hello"}, decide.RouteBoth)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.scheduleMessage(decide.ScheduledMessage{
		At: at.Add(time.Minute), Recipient: "ada", Pane: "agentbus:ada", Text: "later",
	}, ""); err != nil {
		t.Fatal(err)
	}
	m := NewWithBackend(b)
	m.width, m.height = 120, 30
	press(t, m, "gl")
	check := func(want string) {
		t.Helper()
		if selected := m.scheduled.entries[m.scheduled.cursor]; selected.ID != reservation.ID {
			t.Fatalf("selected %q after refresh, want %q", selected.Text, reservation.Text)
		}
		if view := visibleLine(m.View()); !strings.Contains(view, "> "+want) {
			t.Fatalf("Scheduled missing %q:\n%s", want, view)
		}
	}
	check("Pending · scheduled")
	now = at
	if err := b.FollowDue(); err != nil {
		t.Fatal(err)
	}
	sendKeyMsg(t, m, m.listCmd()())
	check("Queued · awaiting delivery")

	status = "{\"id\":\"m-1\",\"state\":\"delivered\"}\n{\"id\":\"m-2\",\"state\":\"held\"}\n"
	if err := b.CheckDeliveries(context.Background()); err != nil {
		t.Fatal(err)
	}
	sendKeyMsg(t, m, m.listCmd()())
	check("Queued · awaiting delivery")

	led.SetClock(func() time.Time { return now.Add(time.Second) })
	other, err := led.Compose(item.ID, "unrelated reply", decide.ViaUI, "")
	if err != nil {
		t.Fatal(err)
	}
	otherAt := other.Messages[len(other.Messages)-1].Time
	if _, err := led.RecordCompose(item.ID, otherAt, decide.Delivery{
		Target: "agentbus:ada", BusID: "m-unrelated", Outcome: decide.OutcomeWaiting,
	}); err != nil {
		t.Fatal(err)
	}

	status = "{\"id\":\"m-2\",\"state\":\"delivered\"}\n"
	if err := b.CheckDeliveries(context.Background()); err != nil {
		t.Fatal(err)
	}
	sendKeyMsg(t, m, m.listCmd()())
	check("Delivered")
}

func TestScheduledLegacyQueuedMessages(t *testing.T) {
	led := openLedger(t, t.TempDir())
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	led.SetClock(func() time.Time { return now })
	item, err := led.ForwardThread("", "ada", "agentbus:ada", "original note", decide.ViaUI)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := led.RecordCompose(item.ID, item.Messages[0].Time, decide.Delivery{
		Target: "agentbus:ada", Outcome: decide.OutcomeDelivered,
	}); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{}
	for _, tt := range []struct{ thread, text, status string }{
		{"", "original note", decide.ScheduledDelivered},
		{item.ID, "reply with no saved timestamp", decide.ScheduledQueued},
	} {
		entry, err := led.ScheduleMessage(decide.ScheduledMessage{
			At: now.Add(time.Minute), Recipient: "ada", Pane: "agentbus:ada", Thread: tt.thread, Text: tt.text,
		})
		if err != nil {
			t.Fatal(err)
		}
		want[entry.ID] = tt.status
	}
	if err := led.DispatchScheduled(now.Add(time.Minute), func(decide.ScheduledMessage) (decide.ScheduledDispatchResult, error) {
		return decide.ScheduledDispatchResult{Status: decide.ScheduledQueued, Thread: item.ID}, nil
	}); err != nil {
		t.Fatal(err)
	}

	entries, err := led.ScheduledMessages()
	if err != nil || len(entries) != len(want) {
		t.Fatalf("reservations = %+v, err = %v", entries, err)
	}
	for _, entry := range entries {
		if entry.Status != want[entry.ID] {
			t.Errorf("%q status = %q, want %q", entry.Text, entry.Status, want[entry.ID])
		}
	}
}
