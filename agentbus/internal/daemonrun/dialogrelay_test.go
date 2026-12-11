package daemonrun

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/dialogrelay"
)

func lookDecide(name string) (string, error) { return "/bin/" + name, nil }

func TestDialogRelayDeciderIsNilWithoutDecide(t *testing.T) {
	d := dialogRelayDecider(func(string) (string, error) { return "", errors.New("not found") },
		func(context.Context, []string) ([]byte, error) { t.Fatal("ran decide"); return nil, nil })
	if d != nil {
		t.Fatal("a relay decider without decide on PATH")
	}
}

func TestDialogRelayAskFilesAnInformationalRequest(t *testing.T) {
	var argv []string
	d := dialogRelayDecider(lookDecide, func(_ context.Context, a []string) ([]byte, error) {
		argv = a
		return []byte(`{"id":"X-7"}`), nil
	})
	id, err := d.Ask(context.Background(), dialogrelay.Ask{
		Owner: "dev/one", Question: "dev/one is waiting on a permission prompt", Verbatim: "Do you want to proceed?\n  1. Yes",
		Handle: "w1:p1", Fingerprint: "abc",
	})
	if err != nil || id != "X-7" {
		t.Fatalf("Ask = %q, %v", id, err)
	}
	// No --long-lines: decide refuses it. The dialog goes in --verbatim, which
	// has no shape checks, and the question stays short.
	want := []string{
		"/bin/decide", "ask", "--class", "request", "--owner", "dev/one", "--kind", "relay",
		"--notify-pane", "pull", "--options-only",
		"--topic", "agentbus-dialog", "--topic", "pane:w1:p1", "--topic", "dialog-fp:abc",
		"--verbatim", "Do you want to proceed?\n  1. Yes",
		"--json", "dev/one is waiting on a permission prompt",
	}
	if !slices.Equal(argv, want) {
		t.Fatalf("argv = %q\nwant   %q", argv, want)
	}
}

func TestDialogRelayDonePreservesClosedItems(t *testing.T) {
	for _, state := range []string{"open", "done", "done-unread", "withdrawn"} {
		t.Run(state, func(t *testing.T) {
			var calls []string
			d := dialogRelayDecider(lookDecide, func(_ context.Context, a []string) ([]byte, error) {
				calls = append(calls, strings.Join(a[1:], " "))
				return []byte(`{"id":"X-7","state":"` + state + `"}`), nil
			})
			if err := d.Done(context.Background(), "X-7", "dialog closed in the pane"); err != nil {
				t.Fatal(err)
			}
			want := []string{"show --json X-7"}
			if state == "open" {
				want = append(want, "done --json X-7 dialog closed in the pane")
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("calls = %q, want %q", calls, want)
			}
		})
	}
}

func TestDialogRelayFiledReadsItsOwnOpenAndAnsweredItems(t *testing.T) {
	open := `[
 {"id":"X-1","state":"open","tags":["topic:agentbus-dialog","topic:pane:w1:p1","topic:dialog-fp:abc"]},
 {"id":"X-2","state":"open","tags":["topic:release"]},
 {"id":"X-3","state":"open","tags":["topic:agentbus-dialog"]}
]`
	answered := `[{"id":"X-4","state":"answered","tags":["topic:agentbus-dialog","topic:pane:w1:p2","topic:dialog-fp:def"]}]`
	// decide list leaves a snoozed item out of every state, so it has its own list.
	snoozed := `[{"id":"X-5","state":"open","snoozedUntil":"2026-12-09T09:00:00Z","tags":["topic:agentbus-dialog","topic:pane:w1:p3","topic:dialog-fp:ghi"]}]`
	var lists []string
	d := dialogRelayDecider(lookDecide, func(_ context.Context, a []string) ([]byte, error) {
		lists = append(lists, strings.Join(a[1:], " "))
		switch {
		case slices.Contains(a, "--snoozed"):
			return []byte(snoozed), nil
		case slices.Contains(a, "open"):
			return []byte(open), nil
		}
		return []byte(answered), nil
	})
	got, err := d.Filed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []dialogrelay.Filed{
		{ID: "X-1", Handle: "w1:p1", Fingerprint: "abc"},
		{ID: "X-4", Handle: "w1:p2", Fingerprint: "def"},
		{ID: "X-5", Handle: "w1:p3", Fingerprint: "ghi"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Filed = %+v, want %+v", got, want)
	}
	wantLists := []string{"list --state open --json", "list --state answered --json", "list --snoozed --json"}
	if !slices.Equal(lists, wantLists) {
		t.Fatalf("lists = %q, want %q: legacy answered and snoozed notifications are recovered", lists, wantLists)
	}
}

func TestDialogRelaySettings(t *testing.T) {
	never := func(context.Context, []string) ([]byte, error) { t.Fatal("ran decide"); return nil, nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	zero, five := time.Duration(0), 5*time.Minute
	tests := []struct {
		name      string
		cfg       config.Config
		look      func(string) (string, error)
		wantOn    bool
		wantAfter time.Duration
	}{
		{"on by default", config.Config{}, lookDecide, true, daemon.DefaultDialogRelayAfter},
		{"a longer wait", config.Config{DialogRelayAfter: &five}, lookDecide, true, five},
		{"0s turns it off", config.Config{DialogRelayAfter: &zero}, lookDecide, false, 0},
		{"off without decide on PATH", config.Config{}, missing, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, after := dialogRelaySettings(tt.cfg, tt.look, never)
			if (d != nil) != tt.wantOn || after != tt.wantAfter {
				t.Fatalf("settings = %v, %v; want on %v, after %v", d != nil, after, tt.wantOn, tt.wantAfter)
			}
		})
	}
}
