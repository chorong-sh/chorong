package dialog

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func permissionScreen(command string, selected int) string {
	mark := func(n int) string {
		if n == selected {
			return " ❯ "
		}
		return "   "
	}
	return "⏺ Bash(" + command + ")\n" + testRule + "\n Bash command\n\n   " + command + "\n\n Do you want to proceed?\n" +
		mark(1) + "1. Yes\n" +
		mark(2) + "2. Yes, and don't ask again for rm commands\n" +
		mark(3) + "3. No, and tell Claude what to do differently (esc)\n\n Esc to cancel · Tab to amend\n"
}

func TestParseMenuReadsAPermissionPrompt(t *testing.T) {
	got, ok := ParseMenu("claude", permissionScreen("rm -rf build", 1))
	if !ok {
		t.Fatal("ParseMenu: not a menu")
	}
	if got.Rule != "permission prompt" {
		t.Fatalf("Rule = %q", got.Rule)
	}
	wantOptions := []Option{
		{"1", "Yes"},
		{"2", "Yes, and don't ask again for rm commands"},
		{"3", "No, and tell Claude what to do differently (esc)"},
		{"esc", "Cancel (Esc)"},
	}
	if !reflect.DeepEqual(got.Options, wantOptions) {
		t.Fatalf("Options = %q, want %q", got.Options, wantOptions)
	}
	for _, want := range []string{"Bash command", "rm -rf build", "Do you want to proceed?", "1. Yes", "Esc to cancel"} {
		if !strings.Contains(got.Text, want) {
			t.Fatalf("Text = %q, want it to contain %q", got.Text, want)
		}
	}
	if strings.Contains(got.Text, "⏺") || strings.Contains(got.Text, "❯") {
		t.Fatalf("Text = %q, want the dialog only, without the output above its rule or the cursor", got.Text)
	}
}

func TestParseMenuReadsAQuestionPrompt(t *testing.T) {
	screen := testRule + "\n☐ Scope\n\nWhich packages?\n\n❯ 1. Only agentbus\n  2. Everything\n\nEnter to select · ↑/↓ to navigate · Esc to cancel\n"
	got, ok := ParseMenu("claude", screen)
	if !ok {
		t.Fatal("ParseMenu: not a menu")
	}
	if got.Rule != "question prompt" || !strings.Contains(got.Text, "Which packages?") {
		t.Fatalf("Rule, Text = %q, %q", got.Rule, got.Text)
	}
	want := []Option{{"1", "Only agentbus"}, {"2", "Everything"}, {"esc", "Cancel (Esc)"}}
	if !reflect.DeepEqual(got.Options, want) {
		t.Fatalf("Options = %q, want %q", got.Options, want)
	}
}

func TestParseMenuFingerprintIsTheDialogNotTheCursor(t *testing.T) {
	first, ok1 := ParseMenu("claude", permissionScreen("rm -rf build", 1))
	moved, ok2 := ParseMenu("claude", permissionScreen("rm -rf build", 2))
	other, ok3 := ParseMenu("claude", permissionScreen("rm -rf dist", 1))
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("ParseMenu ok = %v, %v, %v", ok1, ok2, ok3)
	}
	if first.Fingerprint == "" || first.Fingerprint != moved.Fingerprint {
		t.Fatalf("moving the cursor changed the fingerprint: %q vs %q", first.Fingerprint, moved.Fingerprint)
	}
	if first.Fingerprint == other.Fingerprint {
		t.Fatalf("a different command has the same fingerprint %q", first.Fingerprint)
	}
}

// longCommand is a command of 30 lines, more than the lines of text a
// question may take from above the choices.
func longCommand(first string) string {
	lines := []string{first}
	for i := 2; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("echo step %d", i))
	}
	return strings.Join(lines, "\n   ")
}

func TestParseMenuFingerprintCoversTheWholeRequest(t *testing.T) {
	build, ok1 := ParseMenu("claude", permissionScreen(longCommand("rm -rf build"), 1))
	dist, ok2 := ParseMenu("claude", permissionScreen(longCommand("rm -rf dist"), 1))
	if !ok1 || !ok2 {
		t.Fatalf("ParseMenu ok = %v, %v", ok1, ok2)
	}
	if build.Fingerprint == dist.Fingerprint {
		t.Fatalf("two requests that differ only in the first line of a long command have the same fingerprint %q", build.Fingerprint)
	}
}

func TestParseMenuFingerprintCoversTheChoiceDescriptions(t *testing.T) {
	plain, ok1 := ParseMenu("claude", claudeQuestionPrompt)
	changed, ok2 := ParseMenu("claude", strings.Replace(claudeQuestionPrompt, "Choose Alpha.", "Choose Alpha and ship it.", 1))
	if !ok1 || !ok2 {
		t.Fatalf("ParseMenu ok = %v, %v", ok1, ok2)
	}
	if plain.Fingerprint == changed.Fingerprint {
		t.Fatalf("a changed description of a choice leaves the fingerprint %q", plain.Fingerprint)
	}
}

func TestParseMenuRefusesADialogWhoseTopIsNotOnScreen(t *testing.T) {
	screen := permissionScreen(longCommand("rm -rf build"), 1)
	// The visible screen starts in the middle of the command.
	lines := strings.Split(screen, "\n")
	rule := slices.Index(lines, testRule)
	cut := rule + slices.IndexFunc(lines[rule:], func(l string) bool { return strings.Contains(l, "echo step 10") })
	if got, ok := ParseMenu("claude", strings.Join(lines[cut:], "\n")); ok {
		t.Fatalf("ParseMenu = %+v, true; want no menu when the start of the request is off screen", got)
	}
}

func TestParseMenuUsesTheLastMenuNotAnOldList(t *testing.T) {
	history := "⏺ Two steps:\n  1. build\n  2. test\n  3. ship\n\n"
	got, ok := ParseMenu("claude", history+permissionScreen("rm -rf build", 1))
	if !ok {
		t.Fatal("ParseMenu: not a menu")
	}
	if got.Options[0].Label != "Yes" || len(got.Options) != 4 {
		t.Fatalf("Options = %q, want the dialog's own choices", got.Options)
	}
}

func TestParseMenuRefusesWhatItCannotRead(t *testing.T) {
	tests := []struct {
		name, kind, screen string
	}{
		{"a normal input box", "claude", claudeIdleScreen("❯ ")},
		{"another kind of agent", "agy", permissionScreen("rm -rf build", 1)},
		{"a dialog with one numbered choice", "claude", "Do you want to proceed?\n ❯ 1. Yes\n\n Esc to cancel · Tab to amend\n"},
		{"a dialog with no numbered choices", "claude", "Do you want to proceed?\n\n Esc to cancel · Tab to amend\n"},
		{"numbers that do not count up from 1", "claude", "Do you want to proceed?\n ❯ 2. Yes\n   3. No\n\n Esc to cancel · Tab to amend\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, ok := ParseMenu(tt.kind, tt.screen); ok {
				t.Fatalf("ParseMenu = %+v, true; want not a menu", got)
			}
		})
	}
}

const (
	grey   = "\x1b[0m\x1b[38;2;153;153;153m"
	blue   = "\x1b[38;2;177;185;249m"
	dashed = "\x1b[0m\x1b[38;2;80;80;80m╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌\x1b[0m"
)

// claudePermissionPrompt is the bottom of a Claude Code v2.1.339 screen
// captured with `herdr agent read --source visible --format ansi` while a
// Bash command waited for permission. The scrollback above is dropped, the
// home path is replaced and the rules are shorter; the rest, including the
// CRLF line ends, is as captured.
var claudePermissionPrompt = strings.Join([]string{
	grey + "●\x1b[0m \x1b[0m\x1b[1mBash\x1b[0m(echo hi > ./probe.txt)",
	grey + "  ⎿  Waiting…\x1b[0m",
	"",
	"\x1b[0m" + blue + testRule + "\x1b[0m",
	" \x1b[0m\x1b[1m" + blue + "Bash command\x1b[0m",
	" " + grey + "Write \"hi\" to ./probe.txt\x1b[0m",
	"",
	dashed,
	" echo hi > ./probe.txt",
	dashed,
	"",
	" Do you want to proceed?",
	" \x1b[0m" + blue + "❯ \x1b[0m" + grey + "1. \x1b[0m" + blue + "Yes\x1b[0m",
	"   " + grey + "2. \x1b[0mYes, and always allow access to \x1b[0m\x1b[1m/work/project \x1b[0mfrom this project",
	"   " + grey + "3. \x1b[0mYes, and switch to auto mode\x1b[0m" + grey + " · auto mode handles these prompts for you\x1b[0m",
	"   " + grey + "4. \x1b[0mNo",
	"",
	" " + grey + "Tab to amend · ctrl+x r to report unwanted prompt · Esc to cancel\x1b[0m",
}, "\r\n")

// claudeQuestionPrompt is an AskUserQuestion screen from the same capture.
// Each choice has a description under it, and Claude Code adds the last
// choice, "Type something else".
var claudeQuestionPrompt = strings.Join([]string{
	testRule,
	"  \x1b[0m\x1b[1mAsk\x1b[0m" + grey + " · \x1b[0mChoice",
	"  ",
	"  Which option do you pick?",
	"  \x1b[0m" + blue + "❯ \x1b[0m" + grey + "1. \x1b[0m" + blue + "Alpha\x1b[0m",
	"       " + grey + "Choose Alpha.\x1b[0m",
	"    " + grey + "2.\x1b[0m Beta",
	"       " + grey + "Choose Beta.\x1b[0m",
	"    " + grey + "3. Type something else\x1b[0m",
	"",
	"  " + grey + "↑/↓ to navigate · Enter to select · Esc to cancel\x1b[0m",
}, "\r\n")

func TestParseMenuReadsTheCapturedPermissionPrompt(t *testing.T) {
	got, ok := ParseMenu("claude", claudePermissionPrompt)
	if !ok {
		t.Fatal("ParseMenu: not a menu")
	}
	want := []Option{
		{"1", "Yes"},
		{"2", "Yes, and always allow access to /work/project from this project"},
		{"3", "Yes, and switch to auto mode · auto mode handles these prompts for you"},
		{"4", "No"},
		{"esc", "Cancel (Esc)"},
	}
	if got.Rule != "permission prompt" || !reflect.DeepEqual(got.Options, want) {
		t.Fatalf("Rule, Options = %q, %q; want permission prompt, %q", got.Rule, got.Options, want)
	}
	wantText := " Bash command\n Write \"hi\" to ./probe.txt\n\n" + strings.Repeat("╌", 30) + "\n echo hi > ./probe.txt\n" + strings.Repeat("╌", 30) + "\n\n" +
		" Do you want to proceed?\n   1. Yes\n   2. Yes, and always allow access to /work/project from this project\n" +
		"   3. Yes, and switch to auto mode · auto mode handles these prompts for you\n   4. No\n\n" +
		" Tab to amend · ctrl+x r to report unwanted prompt · Esc to cancel"
	if got.Text != wantText {
		t.Fatalf("Text = %q, want %q", got.Text, wantText)
	}
}

func TestParseMenuReadsTheCapturedQuestionPrompt(t *testing.T) {
	got, ok := ParseMenu("claude", claudeQuestionPrompt)
	if !ok {
		t.Fatal("ParseMenu: not a menu")
	}
	// "Type something else" opens a text box; typing its number answers nothing.
	want := []Option{{"1", "Alpha"}, {"2", "Beta"}, {"esc", "Cancel (Esc)"}}
	if got.Rule != "question prompt" || !reflect.DeepEqual(got.Options, want) {
		t.Fatalf("Rule, Options = %q, %q; want question prompt, %q", got.Rule, got.Options, want)
	}
	wantText := "  Ask · Choice\n\n  Which option do you pick?\n    1. Alpha\n       Choose Alpha.\n    2. Beta\n       Choose Beta.\n    3. Type something else\n\n" +
		"  ↑/↓ to navigate · Enter to select · Esc to cancel"
	if got.Text != wantText {
		t.Fatalf("Text = %q, want %q", got.Text, wantText)
	}
}
