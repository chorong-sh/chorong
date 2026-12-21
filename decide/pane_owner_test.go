package decide

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/pkg/herdrtest"
)

func installFakeAgentbusList(t *testing.T, listJSON string) {
	t.Helper()
	jsonPath := filepath.Join(t.TempDir(), "agents.json")
	if err := os.WriteFile(jsonPath, []byte(listJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nif [ \"$1\" = \"list\" ]; then\n  cat '" + jsonPath + "'\n  exit 0\nfi\nif [ \"$1\" = \"send\" ]; then\n  printf 'm-1 delivered\\n'\n  exit 0\nfi\necho \"unexpected agentbus args: $*\" >&2\nexit 1\n"
	installProgram(t, "agentbus", script)
}

func TestDeliveryHoldsWhenRawPaneReassignedToAnotherAgent(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "typed")
	writeConfig(t, `{"notifyTemplate":"touch `+marker+`"}`)
	installFakeAgentbusList(t, `[
		{"name":"ops/bob","when":"other work","liveness":"alive","handle":"herdr:local/s1/w1:p1"},
		{"name":"ops/ada","when":"original work","liveness":"alive","handle":"herdr:local/s1/w2:p1"}
	]`)

	clock := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	led := openDeliveryLedger(t, dir, &clock)
	item, err := led.Create(&Item{
		Question:   "ship it?",
		Owner:      "ops/ada",
		Kind:       KindRelay,
		NotifyPane: "w1:p1",
		Options:    []Option{{Key: "a", Label: "Alpha"}, {Key: "b", Label: "Beta"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err = led.Answer(item.ID, "a", ViaUI)
	if err != nil {
		t.Fatal(err)
	}

	got, derr := led.DeliverAnswer(&item, nil)
	if derr == nil || !strings.Contains(derr.Error(), ReasonOwnerPaneChanged) {
		t.Fatalf("DeliverAnswer error = %v, want %q", derr, ReasonOwnerPaneChanged)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("notifier typed into reassigned pane: stat err = %v", err)
	}
	if len(got.Delivery) != 1 {
		t.Fatalf("delivery = %+v, want 1 entry", got.Delivery)
	}
	d := got.Delivery[0]
	if d.Outcome != OutcomeHeld {
		t.Fatalf("outcome = %q, want %q", d.Outcome, OutcomeHeld)
	}
	if !strings.Contains(d.Reason, ReasonOwnerPaneChanged) || !strings.Contains(d.Reason, "ops/ada") || !strings.Contains(d.Reason, "ops/bob") {
		t.Fatalf("reason = %q, want owner pane changed with ops/ada and ops/bob", d.Reason)
	}
	if !slices.Contains(got.Tags, TagUndelivered) {
		t.Fatalf("tags = %v, want %q", got.Tags, TagUndelivered)
	}
	if !strings.Contains(got.DeliveryNotice, ReasonOwnerPaneChanged) || !got.Unread {
		t.Fatalf("deliveryNotice = %q, unread = %v", got.DeliveryNotice, got.Unread)
	}
	msg, ok := Undelivered(&got)
	if !ok || !strings.Contains(msg, ReasonOwnerPaneChanged) {
		t.Fatalf("Undelivered = (%q, %v), want true with %q", msg, ok, ReasonOwnerPaneChanged)
	}
	if mark, ok := MessageMark(&got, answerMessage(t, &got)); !ok || mark.State != OutcomeHeld || !strings.Contains(mark.String(time.UTC), ReasonOwnerPaneChanged) {
		t.Fatalf("MessageMark = (%+v, %v)", mark, ok)
	}
}

func TestDeliveryHoldsWhenRawPaneHasNoRegisteredAgent(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "typed")
	writeConfig(t, `{"notifyTemplate":"touch `+marker+`"}`)
	installFakeAgentbusList(t, `[
		{"name":"ops/ada","when":"moved","liveness":"alive","handle":"herdr:local/s1/w9:p9"}
	]`)

	clock := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	led := openDeliveryLedger(t, dir, &clock)
	item := answeredRelay(t, led, "w1:p1", "")

	got, derr := led.DeliverAnswer(&item, nil)
	if derr == nil || !strings.Contains(derr.Error(), ReasonOwnerPaneChanged) {
		t.Fatalf("DeliverAnswer error = %v, want %q", derr, ReasonOwnerPaneChanged)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("notifier typed into unregistered pane: stat err = %v", err)
	}
	if len(got.Delivery) != 1 || got.Delivery[0].Outcome != OutcomeHeld || !strings.Contains(got.Delivery[0].Reason, "no registered agent") {
		t.Fatalf("delivery = %+v", got.Delivery)
	}
	if !slices.Contains(got.Tags, TagUndelivered) {
		t.Fatalf("tags = %v, want %q", got.Tags, TagUndelivered)
	}
}

func TestDeliveryHoldsWhenOldOwnerDeadOnPane(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "typed")
	writeConfig(t, `{"notifyTemplate":"touch `+marker+`"}`)
	installFakeAgentbusList(t, `[
		{"name":"ada","when":"old","liveness":"dead","handle":"herdr:local/s1/w1:p1"},
		{"name":"bob","when":"new","liveness":"alive","handle":"herdr:local/s1/w1:p1"}
	]`)

	clock := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	led := openDeliveryLedger(t, dir, &clock)
	item := answeredRelay(t, led, "w1:p1", "")

	got, derr := led.DeliverAnswer(&item, nil)
	if derr == nil || !strings.Contains(derr.Error(), ReasonOwnerPaneChanged) {
		t.Fatalf("DeliverAnswer error = %v, want %q", derr, ReasonOwnerPaneChanged)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("notifier typed into pane with dead old owner: stat err = %v", err)
	}
	if len(got.Delivery) != 1 || got.Delivery[0].Outcome != OutcomeHeld || !strings.Contains(got.Delivery[0].Reason, "bob") {
		t.Fatalf("delivery = %+v", got.Delivery)
	}
}

func TestDeliveryDeliversWhenRawPaneStillBelongsToOwner(t *testing.T) {
	cases := []struct {
		name     string
		cfg      string
		agents   string
		owner    string
		asking   string
		pane     string
		machine  string
		isRemote bool
	}{
		{
			name:   "exact bus name on local pane",
			cfg:    `{"notifyTemplate":"touch MARKER"}`,
			agents: `[{"name":"ops/ada","liveness":"alive","handle":"herdr:local/s1/w1:p1"}]`,
			owner:  "ops/ada",
			pane:   "w1:p1",
		},
		{
			name:   "asking agent matches bus name",
			cfg:    `{"notifyTemplate":"touch MARKER"}`,
			agents: `[{"name":"ops/ada","liveness":"alive","handle":"herdr:local/s1/w1:p1"}]`,
			owner:  "review-tab",
			asking: "ops/ada",
			pane:   "w1:p1",
		},
		{
			name:   "contact alias matches bus name",
			cfg:    `{"notifyTemplate":"touch MARKER","contactAliases":{"ada-tab":"ops/ada"}}`,
			agents: `[{"name":"ops/ada","liveness":"alive","handle":"herdr:local/s1/w1:p1"}]`,
			owner:  "ada-tab",
			pane:   "w1:p1",
		},
		{
			name:   "unique short suffix matches bus name",
			cfg:    `{"notifyTemplate":"touch MARKER"}`,
			agents: `[{"name":"ops/ada","liveness":"alive","handle":"herdr:local/s1/w1:p1"}]`,
			owner:  "ada",
			pane:   "w1:p1",
		},
		{
			name:     "remote machine pane matches owner",
			cfg:      `{"notifyTemplate":"true"}`,
			agents:   `[{"name":"ops/ada","liveness":"alive","handle":"herdr:m2/s1/p3"}]`,
			owner:    "ops/ada",
			pane:     "p3",
			machine:  "m2",
			isRemote: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			marker := filepath.Join(dir, "typed")
			writeConfig(t, strings.ReplaceAll(tc.cfg, "MARKER", marker))
			installFakeAgentbusList(t, tc.agents)
			var herdr *herdrtest.Fake
			if tc.isRemote {
				herdr = herdrtest.Install(t)
			}

			clock := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
			led := openDeliveryLedger(t, dir, &clock)
			item, err := led.Create(&Item{
				Question:      "ship it?",
				Owner:         tc.owner,
				AskingAgent:   tc.asking,
				Kind:          KindRelay,
				NotifyPane:    tc.pane,
				NotifyMachine: tc.machine,
				Options:       []Option{{Key: "a", Label: "Alpha"}, {Key: "b", Label: "Beta"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			item, err = led.Answer(item.ID, "a", ViaUI)
			if err != nil {
				t.Fatal(err)
			}

			got, derr := led.DeliverAnswer(&item, nil)
			if derr != nil {
				t.Fatalf("DeliverAnswer error = %v", derr)
			}
			if len(got.Delivery) != 1 || got.Delivery[0].Outcome != OutcomeDelivered {
				t.Fatalf("delivery = %+v, want delivered", got.Delivery)
			}
			if slices.Contains(got.Tags, TagUndelivered) {
				t.Fatalf("tags = %v, should not be undelivered", got.Tags)
			}
			if tc.isRemote {
				if argv := herdr.Argv(); len(argv) == 0 {
					t.Fatal("remote herdr was not invoked")
				}
			} else {
				if _, err := os.Stat(marker); err != nil {
					t.Fatalf("notifier did not run: %v", err)
				}
			}
		})
	}
}

func TestDeliveryRemotePaneMismatchDoesNotType(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, `{"notifyTemplate":"true"}`)
	installFakeAgentbusList(t, `[
		{"name":"ops/bob","liveness":"alive","handle":"herdr:m2/s1/p3"},
		{"name":"ops/ada","liveness":"alive","handle":"herdr:local/s1/p3"}
	]`)
	herdr := herdrtest.Install(t)

	clock := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	led := openDeliveryLedger(t, dir, &clock)
	item := answeredRelay(t, led, "p3", "m2")

	got, derr := led.DeliverAnswer(&item, nil)
	if derr == nil || !strings.Contains(derr.Error(), ReasonOwnerPaneChanged) {
		t.Fatalf("DeliverAnswer error = %v, want %q", derr, ReasonOwnerPaneChanged)
	}
	if argv := herdr.Argv(); len(argv) != 0 {
		t.Fatalf("herdr typed into mismatched remote pane: %q", argv)
	}
	if len(got.Delivery) != 1 || got.Delivery[0].Outcome != OutcomeHeld || got.Delivery[0].Target != "p3@m2" {
		t.Fatalf("delivery = %+v", got.Delivery)
	}
}

func TestDeliveryAgentbusTargetUnaffectedByPaneCheck(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "bus-args")
	writeConfig(t, `{"notifyTemplate":"false"}`)
	// Fail loudly if `agentbus list` is invoked; only `agentbus send` should run.
	installProgram(t, "agentbus", "#!/bin/sh\nif [ \"$1\" = \"list\" ]; then\n  echo 'list should not run' >&2\n  exit 2\nfi\nprintf '%s\\n' \"$1\" \"$2\" > '"+argsFile+"'\nprintf 'm-1 delivered\\n'\n")

	clock := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	led := openDeliveryLedger(t, dir, &clock)
	item := answeredRelay(t, led, "agentbus:ops/ada", "")

	got, derr := led.DeliverAnswer(&item, nil)
	if derr != nil {
		t.Fatalf("DeliverAnswer error = %v", derr)
	}
	if len(got.Delivery) != 1 || got.Delivery[0].Outcome != OutcomeDelivered {
		t.Fatalf("delivery = %+v", got.Delivery)
	}
	if gotArgs := readText(t, argsFile); gotArgs != "send\nops/ada\n" {
		t.Fatalf("bus args = %q", gotArgs)
	}
}

func TestHeldDeliveryCanBeRetriedWhenOwnerReturns(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "typed")
	agentsFile := filepath.Join(dir, "agents.json")
	if err := os.WriteFile(agentsFile, []byte(`[{"name":"bob","liveness":"alive","handle":"herdr:local/s1/w1:p1"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, `{"notifyTemplate":"touch `+marker+`"}`)
	installProgram(t, "agentbus", "#!/bin/sh\nif [ \"$1\" = \"list\" ]; then\n  cat '"+agentsFile+"'\n  exit 0\nfi\nexit 1\n")

	clock := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	led := openDeliveryLedger(t, dir, &clock)
	item := answeredRelay(t, led, "w1:p1", "")

	if _, err := led.DeliverAnswer(&item, nil); err == nil {
		t.Fatal("initial delivery succeeded on wrong owner")
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("typed during held attempt")
	}

	// Owner reclaims the pane before retry backoff elapses.
	if err := os.WriteFile(agentsFile, []byte(`[{"name":"ada","liveness":"alive","handle":"herdr:local/s1/w1:p1"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(DeliveryBackoff(1))
	if err := led.RetryDue(clock, nil); err != nil {
		t.Fatalf("RetryDue error = %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("retry did not deliver once owner reclaimed pane: %v", err)
	}
	got := mustGet(t, led, item.ID)
	if len(got.Delivery) != 2 || got.Delivery[1].Outcome != OutcomeDelivered {
		t.Fatalf("delivery = %+v", got.Delivery)
	}
	if slices.Contains(got.Tags, TagUndelivered) || got.DeliveryNotice != "" || got.NotifyError != "" {
		t.Fatalf("undelivered markers not cleared: tags=%v notice=%q err=%q", got.Tags, got.DeliveryNotice, got.NotifyError)
	}
	if _, ok := Undelivered(&got); ok {
		t.Fatal("Undelivered still true after retry succeeded")
	}
}

func TestHeldDeliveryCanBeRetargetedAfterRetryCap(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "typed")
	busLog := filepath.Join(dir, "bus-send")
	writeConfig(t, `{"notifyTemplate":"touch `+marker+`"}`)
	agentsFile := filepath.Join(dir, "agents.json")
	if err := os.WriteFile(agentsFile, []byte(`[{"name":"bob","liveness":"alive","handle":"herdr:local/s1/w1:p1"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	installProgram(t, "agentbus", "#!/bin/sh\nif [ \"$1\" = \"list\" ]; then\n  cat '"+agentsFile+"'\n  exit 0\nfi\nif [ \"$1\" = \"send\" ]; then\n  printf '%s\\n' \"$2\" >> '"+busLog+"'\n  printf 'm-9 delivered\\n'\n  exit 0\nfi\nexit 1\n")

	clock := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	led := openDeliveryLedger(t, dir, &clock)
	item := answeredRelay(t, led, "w1:p1", "")

	// Exhaust all automatic retry attempts while pane belongs to bob.
	if _, err := led.DeliverAnswer(&item, nil); err == nil {
		t.Fatal("attempt 1 succeeded")
	}
	clock = clock.Add(DeliveryBackoff(1))
	if err := led.RetryDue(clock, nil); err == nil {
		t.Fatal("attempt 2 succeeded")
	}
	clock = clock.Add(DeliveryBackoff(2))
	if err := led.RetryDue(clock, nil); err == nil {
		t.Fatal("attempt 3 succeeded")
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("typed into wrong pane during retries")
	}

	// Re-target to agentbus:ada after cap is reached.
	clock = clock.Add(time.Minute)
	if _, err := led.Reassign(item.ID, Reassign{Pane: "agentbus:ada", SetPane: true}); err != nil {
		t.Fatal(err)
	}
	if err := led.RetryDue(clock, nil); err != nil {
		t.Fatalf("RetryDue after retarget error = %v", err)
	}
	if gotBus := strings.TrimSpace(readText(t, busLog)); gotBus != "ada" {
		t.Fatalf("bus send target = %q, want ada", gotBus)
	}
	got := mustGet(t, led, item.ID)
	last := got.Delivery[len(got.Delivery)-1]
	if last.Outcome != OutcomeDelivered || last.Target != "agentbus:ada" {
		t.Fatalf("last delivery = %+v", last)
	}
	if slices.Contains(got.Tags, TagUndelivered) || got.DeliveryNotice != "" || got.NotifyError != "" {
		t.Fatalf("undelivered markers not cleared: tags=%v notice=%q err=%q", got.Tags, got.DeliveryNotice, got.NotifyError)
	}
}
