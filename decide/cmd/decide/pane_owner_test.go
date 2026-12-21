package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chorong-sh/chorong/decide"
)

func TestAnswerRawPaneChangedIsHeldShownUndeliveredAndRetargetable(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("DECIDE_HUB", "")
	t.Setenv("DECIDE_AS_HANDLE", "")

	marker := filepath.Join(state, "typed")
	busLog := filepath.Join(state, "bus-send")
	agentsFile := filepath.Join(state, "agents.json")
	if err := os.WriteFile(agentsFile, []byte(`[{"name":"ops/bob","liveness":"alive","handle":"herdr:local/s1/w1:p1"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	busScript := "#!/bin/sh\nif [ \"$1\" = \"list\" ]; then\n  cat '" + agentsFile + "'\n  exit 0\nfi\nif [ \"$1\" = \"send\" ]; then\n  printf '%s\\n' \"$2\" >> '" + busLog + "'\n  printf 'm-5 delivered\\n'\n  exit 0\nfi\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "agentbus"), []byte(busScript), 0o755); err != nil { //nolint:gosec // test sentinel script
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeNotifyConfig(t, "touch '"+marker+"'", "")

	stdout, stderr, code := runCLI("ask", "--class", "decision", "--owner", "ops/ada", "--kind", "relay", "--notify-pane", "w1:p1", "--option", "a:Yes", "--option", "b:No", "--rec", "a", "Proceed?")
	if code != 0 {
		t.Fatalf("ask = %d, stderr=%q", code, stderr)
	}
	id := strings.TrimSpace(stdout)

	// Answering while w1:p1 belongs to ops/bob holds delivery without typing.
	_, stderr, code = runCLI("answer", "--via", "ui", id, "a")
	if code == 0 || !strings.Contains(stderr, decide.ReasonOwnerPaneChanged) {
		t.Fatalf("answer = %d, stderr=%q, want error containing %q", code, stderr, decide.ReasonOwnerPaneChanged)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("answer typed into reassigned pane: stat err = %v", err)
	}

	// Visible in `decide list --undelivered --json`.
	listOut, listErr, listCode := runCLI("list", "--undelivered", "--json")
	if listCode != 0 {
		t.Fatalf("list --undelivered = %d, stderr=%q", listCode, listErr)
	}
	var undelivered []decide.Item
	if err := json.Unmarshal([]byte(listOut), &undelivered); err != nil {
		t.Fatal(err)
	}
	if len(undelivered) != 1 || undelivered[0].ID != id {
		t.Fatalf("undelivered = %+v, want only %s", undelivered, id)
	}
	if !strings.Contains(undelivered[0].DeliveryNotice, decide.ReasonOwnerPaneChanged) || !strings.Contains(undelivered[0].DeliveryNotice, "ops/bob") {
		t.Fatalf("deliveryNotice = %q", undelivered[0].DeliveryNotice)
	}

	// Visible in `decide show`.
	showOut, showErr, showCode := runCLI("show", id)
	if showCode != 0 {
		t.Fatalf("show = %d, stderr=%q", showCode, showErr)
	}
	if !strings.Contains(showOut, "held (owner pane changed: owner ops/ada, found ops/bob)") {
		t.Fatalf("show = %q", showOut)
	}

	// Re-target via `decide reassign` and deliver via `decide follow --once`.
	if _, stderr, code := runCLI("reassign", id, "--notify-pane", "agentbus:ops/ada"); code != 0 {
		t.Fatalf("reassign = %d, stderr=%q", code, stderr)
	}
	if _, stderr, code := runCLI("follow", "--once"); code != 0 {
		t.Fatalf("follow --once = %d, stderr=%q", code, stderr)
	}
	busData, err := os.ReadFile(busLog)
	if err != nil {
		t.Fatalf("agentbus send did not run after retarget: %v", err)
	}
	if strings.TrimSpace(string(busData)) != "ops/ada" {
		t.Fatalf("bus send = %q, want ops/ada", string(busData))
	}

	// No longer undelivered.
	listOut, listErr, listCode = runCLI("list", "--undelivered", "--json")
	if listCode != 0 {
		t.Fatalf("list --undelivered after retry = %d, stderr=%q", listCode, listErr)
	}
	if strings.TrimSpace(listOut) != "[]" {
		t.Fatalf("undelivered after retry = %q, want []", listOut)
	}
}
