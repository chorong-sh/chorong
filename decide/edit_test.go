package decide

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func progressUI(pct int) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"components": [{"id": "root", "component": "Text", "text": "Deploy %d%%"}]}`, pct))
}

func TestEditMessageUpdatesInPlaceAndKeepsHistory(t *testing.T) {
	led := inboxLedger(t)
	clock := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	led.SetClock(func() time.Time { return clock })
	it, err := led.Create(&Item{Owner: "ada", Kind: KindRelay, Class: ClassDecision, Question: "Roll out?", Options: yesNo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := led.ReplyUI(it.ID, "ada", "Deploy 10% done.", "", progressUI(10), nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := led.MarkRead(it.ID); err != nil {
		t.Fatal(err)
	}
	before := mustGet(t, led, it.ID)

	clock = clock.Add(3 * time.Minute)
	got, err := led.EditMessage(it.ID, "ada", "Deploy 60% done.", progressUI(60))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != len(before.Messages) {
		t.Fatalf("messages = %d, want %d: an edit adds no message", len(got.Messages), len(before.Messages))
	}
	last := got.Messages[len(got.Messages)-1]
	if last.Text != "Deploy 60% done." || !strings.Contains(string(last.UI), "60%") {
		t.Fatalf("edited message = %q %s", last.Text, last.UI)
	}
	if last.UpdatedAt == nil || !last.UpdatedAt.Equal(clock) || !last.Time.Equal(before.Messages[len(before.Messages)-1].Time) {
		t.Fatalf("times = sent %v updated %v", last.Time, last.UpdatedAt)
	}
	if len(last.Revisions) != 1 || last.Revisions[0].Text != "Deploy 10% done." || !strings.Contains(string(last.Revisions[0].UI), "10%") {
		t.Fatalf("revisions = %+v", last.Revisions)
	}
	if got.Unread || got.State != before.State {
		t.Fatalf("an edit changed unread %v or state %s", got.Unread, got.State)
	}

	clock = clock.Add(time.Minute)
	got, err = led.EditMessage(it.ID, "ada", "", progressUI(90))
	if err != nil {
		t.Fatal(err)
	}
	last = got.Messages[len(got.Messages)-1]
	if last.Text != "Deploy 60% done." || len(last.Revisions) != 2 || !last.Revisions[1].Time.Equal(clock.Add(-time.Minute)) {
		t.Fatalf("a body-only edit = %q, revisions %+v", last.Text, last.Revisions)
	}
	for i := 0; i < MaxRevisions+5; i++ {
		if _, err := led.EditMessage(it.ID, "ada", "", progressUI(i)); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(mustGet(t, led, it.ID).Messages[len(got.Messages)-1].Revisions); n != MaxRevisions {
		t.Fatalf("revisions = %d, want the newest %d", n, MaxRevisions)
	}
}

func TestEditMessageOnTheAskUpdatesTheQuestion(t *testing.T) {
	led := inboxLedger(t)
	it, err := led.Create(&Item{Owner: "ada", Kind: KindRelay, Class: ClassDecision, Question: "Roll out 10%?", Options: yesNo, UI: progressUI(10)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := led.EditMessage(it.ID, "", "Roll out 50%?", progressUI(50))
	if err != nil {
		t.Fatal(err)
	}
	if got.Question != "Roll out 50%?" || !strings.Contains(string(got.UI), "50%") || !strings.Contains(string(got.Messages[0].UI), "50%") {
		t.Fatalf("item = %q %s / %s", got.Question, got.UI, got.Messages[0].UI)
	}
}

func TestEditMessageRefusals(t *testing.T) {
	led := inboxLedger(t)
	it, err := led.Create(&Item{Owner: "ada", Kind: KindRelay, Class: ClassDecision, Question: "Roll out?", Options: yesNo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := led.ReplyUI(it.ID, "bea", "Deploy 10% done.", "", progressUI(10), nil, false); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		id, by, text string
		ui           json.RawMessage
		want         []string
	}{
		"nothing":         {it.ID, "bea", "", nil, []string{"text", "--ui-file"}},
		"bad body":        {it.ID, "bea", "", uiWith(`{"id": "root", "component": "Button", "child": "x"}`), []string{"Button"}},
		"other sender":    {it.ID, "cy", "x", nil, []string{"no message from cy"}},
		"unattached ref":  {it.ID, "bea", "", uiWith(`{"id": "root", "component": "Image", "url": "attachment:a.png"}`), []string{"not attached"}},
		"unknown item":    {"D-999", "bea", "x", nil, []string{"D-999"}},
		"shape":           {it.ID, "bea", strings.Repeat("word ", 400), nil, []string{"shape"}},
		"whitespace only": {it.ID, "bea", "   ", nil, []string{"text"}},
	}
	for name, tc := range cases {
		_, err := led.EditMessage(tc.id, tc.by, tc.text, tc.ui)
		if err == nil {
			t.Errorf("%s: EditMessage = nil, want an error", name)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q does not mention %q", name, err, w)
			}
		}
	}
	got := mustGet(t, led, it.ID)
	if last := got.Messages[len(got.Messages)-1]; last.UpdatedAt != nil || last.Text != "Deploy 10% done." {
		t.Fatalf("a refused edit changed the message: %+v", last)
	}
	if _, err := led.Answer(it.ID, "yes", ViaUI); err != nil {
		t.Fatal(err)
	}
	after, err := led.EditMessage(it.ID, "bea", "Deploy 100% done.", nil)
	if err != nil {
		t.Fatalf("edit after a human answer = %v, want the card still editable", err)
	}
	if n := len(after.Messages); n != len(got.Messages)+1 || after.Messages[n-2].Text != "Deploy 100% done." || after.State != StateAnswered {
		t.Fatalf("edit after the answer = %+v", after.Messages)
	}
}
