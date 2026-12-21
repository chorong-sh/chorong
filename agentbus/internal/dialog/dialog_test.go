package dialog

import (
	"strings"
	"testing"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
)

const testRule = "──────────────────────────────"

func claudeIdleScreen(lines ...string) string {
	return "⏺ Done.\n" + testRule + "\n" + strings.Join(lines, "\n") + "\n" + testRule + "\n  [Opus] repo\n"
}

func TestDetectBuiltinsAndCustomRules(t *testing.T) {
	permission := "⏺ Bash(rm -rf build)\n" + testRule + "\n Bash command\n\n   rm -rf build\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No, and tell Claude what to do differently (esc)\n"
	question := "☐ Scope\n\nWhich packages?\n\n❯ 1. Only agentbus\n  2. Everything\n\nEnter to select · ↑/↓ to navigate · Esc to cancel\n"
	customScreen := "Repository security check\n\nDo you trust the files in this folder? [y/N]\n"

	rules, err := CompileRules([]config.DialogRule{
		{Name: "trust-folder", Pattern: `Do you trust.*\? \[y/N\]`},
	})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		kind     string
		screen   string
		extra    []Rule
		wantOK   bool
		wantRule string
		wantText string
	}{
		{
			name:     "claude permission prompt",
			kind:     "claude",
			screen:   permission,
			extra:    rules,
			wantOK:   true,
			wantRule: "permission prompt",
			wantText: "Do you want to proceed?",
		},
		{
			name:     "claude question prompt",
			kind:     "claude",
			screen:   question,
			extra:    rules,
			wantOK:   true,
			wantRule: "question prompt",
			wantText: "Enter to select · ↑/↓ to navigate · Esc to cancel",
		},
		{
			name:   "claude normal idle screen",
			kind:   "claude",
			screen: "Earlier text: Do you want to proceed? Do you trust?\n" + claudeIdleScreen("❯ "),
			extra:  rules,
			wantOK: false,
		},
		{
			name:   "claude draft screen is not a dialog",
			kind:   "claude",
			screen: claudeIdleScreen("❯ typing something"),
			extra:  rules,
			wantOK: false,
		},
		{
			name:     "configured rule matches non-composer screen",
			kind:     "claude",
			screen:   customScreen,
			extra:    rules,
			wantOK:   true,
			wantRule: "trust-folder",
			wantText: "Do you trust the files in this folder? [y/N]",
		},
		{
			name:     "configured rule matches other agent kind",
			kind:     "codex",
			screen:   customScreen,
			extra:    rules,
			wantOK:   true,
			wantRule: "trust-folder",
			wantText: "Do you trust the files in this folder? [y/N]",
		},
		{
			name:   "idle codex screen no false positive",
			kind:   "codex",
			screen: "> \n",
			extra:  rules,
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Detect(tt.kind, tt.screen, tt.extra)
			if ok != tt.wantOK {
				t.Fatalf("Detect = %+v, %v; want %v", got, ok, tt.wantOK)
			}
			if !tt.wantOK {
				return
			}
			if got.Rule != tt.wantRule || got.Text != tt.wantText {
				t.Fatalf("Detect = %+v; want rule=%q text=%q", got, tt.wantRule, tt.wantText)
			}
		})
	}
}

func TestDetectTruncatesLongLines(t *testing.T) {
	longLine := "Do you want to " + strings.Repeat("x", 200)
	got, ok := Detect("claude", longLine+"\n", nil)
	if !ok {
		t.Fatal("expected match")
	}
	if !strings.HasSuffix(got.Text, "…") || len([]rune(got.Text)) > maxMatchRunes+1 {
		t.Fatalf("truncated text = %q (runes=%d)", got.Text, len([]rune(got.Text)))
	}
}

const (
	captureGrey   = "\x1b[0m\x1b[38;2;153;153;153m"
	captureBlue   = "\x1b[38;2;177;185;249m"
	captureDashed = "\x1b[0m\x1b[38;2;80;80;80m╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌\x1b[0m"
)

// claudePermissionPrompt is the bottom of a Claude Code v2.1.339 screen
// captured while a Bash command waited for permission.
var claudePermissionPrompt = strings.Join([]string{
	captureGrey + "●\x1b[0m \x1b[0m\x1b[1mBash\x1b[0m(echo hi > ./probe.txt)",
	captureGrey + "  ⎿  Waiting…\x1b[0m",
	"",
	"\x1b[0m" + captureBlue + testRule + "\x1b[0m",
	" \x1b[0m\x1b[1m" + captureBlue + "Bash command\x1b[0m",
	" " + captureGrey + "Write \"hi\" to ./probe.txt\x1b[0m",
	"",
	captureDashed,
	" echo hi > ./probe.txt",
	captureDashed,
	"",
	" Do you want to proceed?",
	" \x1b[0m" + captureBlue + "❯ \x1b[0m" + captureGrey + "1. \x1b[0m" + captureBlue + "Yes\x1b[0m",
	"   " + captureGrey + "2. \x1b[0mYes, and always allow access to \x1b[0m\x1b[1m/work/project \x1b[0mfrom this project",
	"   " + captureGrey + "3. \x1b[0mYes, and switch to auto mode\x1b[0m" + captureGrey + " · auto mode handles these prompts for you\x1b[0m",
	"   " + captureGrey + "4. \x1b[0mNo",
	"",
	" " + captureGrey + "Tab to amend · ctrl+x r to report unwanted prompt · Esc to cancel\x1b[0m",
}, "\r\n")

// claudeQuestionPrompt is a captured AskUserQuestion screen.
var claudeQuestionPrompt = strings.Join([]string{
	testRule,
	"  \x1b[0m\x1b[1mAsk\x1b[0m" + captureGrey + " · \x1b[0mChoice",
	"  ",
	"  Which option do you pick?",
	"  \x1b[0m" + captureBlue + "❯ \x1b[0m" + captureGrey + "1. \x1b[0m" + captureBlue + "Alpha\x1b[0m",
	"       " + captureGrey + "Choose Alpha.\x1b[0m",
	"    " + captureGrey + "2.\x1b[0m Beta",
	"       " + captureGrey + "Choose Beta.\x1b[0m",
	"    " + captureGrey + "3. Type something else\x1b[0m",
	"",
	"  " + captureGrey + "↑/↓ to navigate · Enter to select · Esc to cancel\x1b[0m",
}, "\r\n")

func TestDetectNamesClaudePermissionPromptWithEscFooter(t *testing.T) {
	permission := "⏺ Bash(rm -rf build)\n" + testRule + "\n Bash command\n\n   rm -rf build\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. Yes, and don't ask again for rm commands\n   3. No, and tell Claude what to do differently (esc)\n\n Esc to cancel · Tab to amend\n"
	// A question whose own text says "Do you want to" is still a question:
	// its footer is the one that offers Enter to select.
	question := "☐ Language\n\nDo you want to use TypeScript?\n\n❯ 1. Yes\n  2. No\n\nEnter to select · ↑/↓ to navigate · Esc to cancel\n"
	tests := []struct {
		name     string
		screen   string
		wantRule string
		wantText string
	}{
		{"permission prompt whose footer has Esc to cancel", permission, "permission prompt", "Do you want to proceed?"},
		{"question that says Do you want to", question, "question prompt", "Enter to select · ↑/↓ to navigate · Esc to cancel"},
		{"captured permission prompt", claudePermissionPrompt, "permission prompt", "Do you want to proceed?"},
		{"captured question prompt", claudeQuestionPrompt, "question prompt", "↑/↓ to navigate · Enter to select · Esc to cancel"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, ok := Detect("claude", tt.screen, nil)
			if !ok || m.Rule != tt.wantRule || m.Text != tt.wantText {
				t.Fatalf("Detect = %+v, %v; want rule %q text %q", m, ok, tt.wantRule, tt.wantText)
			}
		})
	}
}

func TestExcerptExtractsDialogAndIgnoresCursor(t *testing.T) {
	perm := Excerpt(claudePermissionPrompt)
	for _, want := range []string{"Bash command", "echo hi > ./probe.txt", "Do you want to proceed?", "1. Yes", "4. No", "Esc to cancel"} {
		if !strings.Contains(perm, want) {
			t.Fatalf("permission excerpt = %q, want %q", perm, want)
		}
	}
	if strings.Contains(perm, "●") || strings.Contains(perm, PromptMarker) {
		t.Fatalf("permission excerpt = %q, want scrollback above rule and cursor removed", perm)
	}

	// Moving the selection cursor produces the exact same excerpt for both Claude and agy.
	claudeSel1 := "⏺ Bash(rm -rf build)\n" + testRule + "\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n"
	claudeSel2 := "⏺ Bash(rm -rf build)\n" + testRule + "\n Do you want to proceed?\n   1. Yes\n ❯ 2. No\n"
	if got1, got2 := Excerpt(claudeSel1), Excerpt(claudeSel2); got1 != got2 || got1 == "" {
		t.Fatalf("claude cursor moved changed excerpt:\n1: %q\n2: %q", got1, got2)
	}
	agySel1 := "Command\n" + testRule + "\nRun this command?\n> 1. Yes\n  2. No\n"
	agySel2 := "Command\n" + testRule + "\nRun this command?\n  1. Yes\n> 2. No\n"
	if got1, got2 := Excerpt(agySel1), Excerpt(agySel2); got1 != got2 || got1 == "" {
		t.Fatalf("agy cursor moved changed excerpt:\n1: %q\n2: %q", got1, got2)
	}

	// A tall prompt whose opening rule scrolled off screen still returns trailing dialog lines.
	var scrolled []string
	for range 30 {
		scrolled = append(scrolled, "   echo step")
	}
	scrolled = append(scrolled, "", " Do you want to proceed?", " ❯ 1. Yes", "   2. No", " Esc to cancel")
	gotScrolled := Excerpt(strings.Join(scrolled, "\n"))
	if !strings.Contains(gotScrolled, "Do you want to proceed?") || !strings.Contains(gotScrolled, "2. No") {
		t.Fatalf("scrolled excerpt = %q, want trailing prompt lines", gotScrolled)
	}

	if got := Excerpt("  \n\n "); got != "" {
		t.Fatalf("blank excerpt = %q, want empty", got)
	}
}

func TestCompileRulesRejectsInvalidRegex(t *testing.T) {
	if _, err := CompileRules([]config.DialogRule{{Name: "bad", Pattern: "[unclosed"}}); err == nil {
		t.Fatal("expected invalid regex error")
	}
}

func TestLinesBelowRule(t *testing.T) {
	question := "☐ Scope\n\nWhich packages?\n\n❯ 1. Only agentbus\n  2. Everything\n\nEnter to select · ↑/↓ to navigate · Esc to cancel\n"
	tests := []struct {
		name   string
		screen string
		want   int
	}{
		{"idle screen: the status line", claudeIdleScreen("❯ "), 1},
		{"trailing blank lines do not count", claudeIdleScreen("❯ ") + "\n\n", 1},
		{"a question prompt under an old box", claudeIdleScreen("❯ ") + question, 6},
		{"no rule", question, -1},
		{"empty", "", -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := LinesBelowRule(tt.screen); got != tt.want {
				t.Fatalf("LinesBelowRule = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestClaudeComposerEmptyPlaceholdersAndStyle(t *testing.T) {
	tests := []struct {
		name         string
		screen       string
		placeholders []string
		wantEmpty    bool
		wantOK       bool
	}{
		{
			name:         "resend placeholder without style info",
			screen:       claudeIdleScreen("❯ Resend your message to try again"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantOK:       true,
		},
		{
			name:         "resend placeholder with dim style",
			screen:       claudeIdleScreen("❯ \x1b[2mResend your message to try again\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantOK:       true,
		},
		{
			name:         "dim placeholder ignoring case and trailing punctuation",
			screen:       claudeIdleScreen("❯ \x1b[2mRESEND YOUR MESSAGE TO TRY AGAIN.\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantOK:       true,
		},
		{
			name:         "dim placeholder with ellipsis and mixed case",
			screen:       claudeIdleScreen("❯ \x1b[2mOnce Fixed, Resend Your Message...\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantOK:       true,
		},
		{
			name:         "dim placeholder with combined SGR and 256 color",
			screen:       claudeIdleScreen("❯ \x1b[2;38;5;244mResend your message to try again\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantOK:       true,
		},
		{
			name:         "dim starts before prompt marker",
			screen:       claudeIdleScreen("\x1b[2m❯ Resend your message to try again\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantOK:       true,
		},
		{
			name:         "dim placeholder with reverse cursor on first char",
			screen:       claudeIdleScreen("❯ \x1b[7mR\x1b[0m\x1b[2mesend your message to try again\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantOK:       true,
		},
		{
			name:         "plain placeholder ignoring case and trailing punctuation",
			screen:       claudeIdleScreen("❯ resend your message to try again!"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantOK:       true,
		},
		{
			name:         "bold styled placeholder text is held as draft",
			screen:       claudeIdleScreen("❯ \x1b[1mResend your message to try again\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    false,
			wantOK:       true,
		},
		{
			name:         "truecolor RGB (38;2;...) without faint is not dim",
			screen:       claudeIdleScreen("❯ \x1b[38;2;128;128;128mResend your message to try again\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    false,
			wantOK:       true,
		},
		{
			name:         "mixed dim and normal text matching placeholder is held",
			screen:       claudeIdleScreen("❯ \x1b[2mResend your message\x1b[0m to try again"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    false,
			wantOK:       true,
		},
		{
			name:         "dim collapsed paste is still held",
			screen:       claudeIdleScreen("❯ \x1b[2m[Pasted text #1 +3 lines]\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    false,
			wantOK:       true,
		},
		{
			name:         "real one-line draft is still held",
			screen:       claudeIdleScreen("❯ please review this"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    false,
			wantOK:       true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			empty, ok := ClaudeComposerEmpty(tt.screen, tt.placeholders)
			if empty != tt.wantEmpty || ok != tt.wantOK {
				t.Fatalf("ClaudeComposerEmpty = %v, %v; want %v, %v", empty, ok, tt.wantEmpty, tt.wantOK)
			}
		})
	}
}

func TestEffectivePlaceholdersExtendsDefaults(t *testing.T) {
	got := EffectivePlaceholders([]string{"Try again later", "Once fixed, resend your message.", ""})
	if want := len(DefaultComposerPlaceholders) + 1; len(got) != want {
		t.Fatalf("EffectivePlaceholders = %q, want %d entries", got, want)
	}
	if !IsPostErrorResendPlaceholder(got[1]) {
		t.Fatalf("expected post-error resend placeholder in defaults, got %q", got)
	}
	if empty, ok := ClaudeComposerEmpty(claudeIdleScreen("❯ \x1b[2mTry again later.\x1b[0m"), got); !empty || !ok {
		t.Fatalf("extra placeholder = %v, %v; want true, true", empty, ok)
	}
	if empty, ok := ClaudeComposerEmpty(claudeIdleScreen("❯ \x1b[2mResend your message to try again\x1b[0m"), got); !empty || !ok {
		t.Fatalf("built-in resend placeholder = %v, %v; want true, true", empty, ok)
	}
}

// claudeQueuedScreen is the bottom of a Claude Code v2.1.337 screen captured
// while a message waits in its queue: the queued message is echoed above the
// spinner, outside the two rules, and box is the line between them. The
// scrollback above the running command is dropped, a temp path is shortened
// and the rules are narrower; the rest is as captured.
func claudeQueuedScreen(box string) string {
	const grey = "\x1b[0m\x1b[38;2;153;153;153m"
	rule := "\x1b[0m\x1b[38;2;136;136;136m" + testRule + "\x1b[0m"
	return strings.Join([]string{
		grey + " \x1b[0m \x1b[0m\x1b[1mBash\x1b[0m(until [ -e /tmp/release ]; do sleep 2; done)",
		grey + "  ⎿  Running… (12s · timeout 10m)\x1b[0m",
		"     " + grey + "(ctrl+b to run in background)\x1b[0m",
		"",
		grey + "\x1b[48;2;55;55;55m❯ queued test message, after the wait reply pong\x1b[0m\x1b[48;2;55;55;55m      \x1b[0m",
		grey + "  ⎿  Queued · ctrl+enter to send now\x1b[0m",
		"",
		"\x1b[0m\x1b[38;2;215;119;87m✽\x1b[0m \x1b[0m\x1b[38;2;228;144;112mForging…\x1b[0m\x1b[38;2;215;119;87m \x1b[0m" + grey + "(14s · ↓\x1b[0m " + grey + "240 tokens)\x1b[0m",
		grey + "  ⎿  Tip: Use /theme to change the color theme\x1b[0m",
		"",
		rule,
		box,
		rule,
		"  " + grey + "Haiku 5.5 | ctx: 17% | 5h: 23% | reset 14:40\x1b[0m",
		"  \x1b[0m\x1b[38;2;255;193;7m⏵⏵ auto mode on\x1b[0m\x1b[38;2;153;153;153m (shift+tab to cycle) · esc to interrupt · ↓ 10 agents\x1b[0m",
	}, "\n")
}

func TestClaudeQueuedHintIsAnEmptyComposer(t *testing.T) {
	// Claude Code puts its own dim hint in the box while a message is queued,
	// after the prompt marker and a no-break space.
	const prompt = "\x1b[0m\x1b[38;2;153;153;153m❯ \x1b[0m"
	const hintText = "Press up to edit queued messages"
	const hint = "\x1b[2m" + hintText + "\x1b[0m"
	tests := []struct {
		name      string
		box       string
		crlf      bool
		wantEmpty bool
	}{
		{name: "the hint while a message is queued", box: prompt + hint, wantEmpty: true},
		{name: "the hint on a screen with CRLF line ends", box: prompt + hint, crlf: true, wantEmpty: true},
		{name: "a typed draft is held", box: prompt + "hello"},
		{name: "the hint phrase in normal style is held", box: prompt + hintText},
		{name: "text typed after the hint is held", box: prompt + hint + " hello"},
		{name: "more words after the hint text are held", box: prompt + "Press up to edit queued messages and more"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			screen := claudeQueuedScreen(tt.box)
			if tt.crlf {
				screen = strings.ReplaceAll(screen, "\n", "\r\n")
			}
			empty, ok := ClaudeComposerEmpty(screen, DefaultComposerPlaceholders)
			if empty != tt.wantEmpty || !ok {
				t.Fatalf("ClaudeComposerEmpty = %v, %v; want %v, true", empty, ok, tt.wantEmpty)
			}
			draft, ok := ClaudeComposerDraftText(screen, DefaultComposerPlaceholders)
			if (draft == "") != tt.wantEmpty || !ok {
				t.Fatalf("ClaudeComposerDraftText = %q, %v; want empty = %v, true", draft, ok, tt.wantEmpty)
			}
		})
	}
}

func TestClaudeQueueHintIsNotAnAgyPlaceholder(t *testing.T) {
	const draft = " Press up to edit queued messages"
	got, ok := AgyComposerDraftText(agyIdleScreen(">"+draft), EffectivePlaceholders(nil))
	if !ok || got != draft {
		t.Fatalf("Agy draft = %q, parsed = %v; want %q", got, ok, draft)
	}
}

func agyIdleScreen(lines ...string) string {
	return "● Done.\n" + testRule + "\n" + strings.Join(lines, "\n") + "\n" + testRule +
		"\n🤖 Gemini 4 Hydrogen (High) | 💾 89.1K/1.0M (8.5%) | 🌿 (main)\n" +
		"⏳ 84.4% rem | 🔄 Reset: 15m | 📅 96.0% rem | 🔄 Reset: 6d 19h\n"
}

func agyBackgroundTasksScreen(bgTasks []string, lines ...string) string {
	parts := []string{"● Done.", testRule}
	parts = append(parts, lines...)
	parts = append(parts, testRule)
	parts = append(parts, bgTasks...)
	parts = append(parts, testRule,
		"🤖 Gemini Neon (High) | 💾 89.1K/1.0M (8.5%) | 🌿 (main)",
		"⏳ 84.4% rem | 🔄 Reset: 15m | 📅 96.0% rem | 🔄 Reset: 6d 19h",
	)
	return strings.Join(parts, "\n") + "\n"
}

func TestAgyDetectBuiltinsAndCustomRules(t *testing.T) {
	permission := "Command\n" + testRule + "\n\nReason: The command sends a prompt.\nRequesting permission for:\n   herdr agent prompt wR:p1 \"hello\"\n\nRun this command?\n> 1. Yes, run command\n  2. Yes, and always allow\n  3. No, cancel\n\n  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command\n🤖 Gemini 4 Hydrogen (Medium) | 🌿 (main)\n⏳ 84.6% rem | 🔄 Reset: 39m\n"
	permissionAfterHistory := testRule + "\n> earlier user prompt\n● Ran 1 command\n" + permission
	question := "Question\n" + testRule + "\n\nWhich packages?\n\n> 1. Only agentbus\n  2. Everything\n\nEnter to select · ↑/↓ to navigate · Esc to cancel\n🤖 Gemini 4 Hydrogen (High) | 🌿 (main)\n⏳ 84.4% rem | 🔄 Reset: 15m\n"
	navigateQuestion := "Choose target\n\n> Option A\n  Option B\n\n  ↑/↓ Navigate\n"
	customScreen := "Repository security check\n\nDo you trust the files in this folder? [y/N]\n"

	rules, err := CompileRules([]config.DialogRule{
		{Name: "trust-folder", Pattern: `Do you trust.*\? \[y/N\]`},
	})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		screen   string
		extra    []Rule
		wantOK   bool
		wantRule string
		wantText string
	}{
		{
			name:     "agy permission prompt",
			screen:   permission,
			extra:    rules,
			wantOK:   true,
			wantRule: "permission prompt",
			wantText: "Requesting permission for:",
		},
		{
			name:     "agy permission prompt with earlier prompt rule in history",
			screen:   permissionAfterHistory,
			extra:    rules,
			wantOK:   true,
			wantRule: "permission prompt",
			wantText: "Requesting permission for:",
		},
		{
			name:     "agy question prompt",
			screen:   question,
			extra:    rules,
			wantOK:   true,
			wantRule: "question prompt",
			wantText: "Enter to select · ↑/↓ to navigate · Esc to cancel",
		},
		{
			name:     "agy navigate prompt",
			screen:   navigateQuestion,
			extra:    rules,
			wantOK:   true,
			wantRule: "question prompt",
			wantText: "↑/↓ Navigate",
		},
		{
			name:   "agy normal idle screen ignores earlier dialog text",
			screen: "Earlier text: Requesting permission for: Run this command? Do you trust?\n> 1. Yes, run command\n" + agyIdleScreen("\x1b[0m\x1b[38;5;12m>\x1b[0m"),
			extra:  rules,
			wantOK: false,
		},
		{
			name:   "agy draft screen is not a dialog",
			screen: agyIdleScreen("\x1b[0m\x1b[38;5;12m> \x1b[0mtyping something"),
			extra:  rules,
			wantOK: false,
		},
		{
			name:     "agy configured rule matches non-composer screen",
			screen:   customScreen,
			extra:    rules,
			wantOK:   true,
			wantRule: "trust-folder",
			wantText: "Do you trust the files in this folder? [y/N]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Detect("agy", tt.screen, tt.extra)
			if ok != tt.wantOK {
				t.Fatalf("Detect = %+v, %v; want %v", got, ok, tt.wantOK)
			}
			if !tt.wantOK {
				return
			}
			if got.Rule != tt.wantRule || got.Text != tt.wantText {
				t.Fatalf("Detect = %+v; want rule=%q text=%q", got, tt.wantRule, tt.wantText)
			}
		})
	}
}

func TestAgyComposerParsingAndPlaceholders(t *testing.T) {
	placeholders := EffectivePlaceholders([]string{"Type your message or @path/to/file"})
	tests := []struct {
		name      string
		screen    string
		wantEmpty bool
		wantOK    bool
		wantRaw   string
		wantDraft string
	}{
		{
			name:      "empty plain prompt",
			screen:    agyIdleScreen(">"),
			wantEmpty: true,
			wantOK:    true,
			wantRaw:   "",
			wantDraft: "",
		},
		{
			name:      "empty ansi prompt",
			screen:    agyIdleScreen("\x1b[0m\x1b[38;5;12m>\x1b[0m"),
			wantEmpty: true,
			wantOK:    true,
			wantRaw:   "",
			wantDraft: "",
		},
		{
			name:      "non-empty ansi draft",
			screen:    agyIdleScreen("\x1b[0m\x1b[38;5;12m> \x1b[0mWell, I approved #103"),
			wantEmpty: false,
			wantOK:    true,
			wantRaw:   " Well, I approved #103",
			wantDraft: " Well, I approved #103",
		},
		{
			name:      "multiline draft with blank line",
			screen:    agyIdleScreen("> first line", "  ", "  third line"),
			wantEmpty: false,
			wantOK:    true,
			wantRaw:   " first line\n  \n  third line",
			wantDraft: " first line\n  \n  third line",
		},
		{
			name:      "shell mode draft",
			screen:    agyIdleScreen("!git status"),
			wantEmpty: false,
			wantOK:    true,
			wantRaw:   "!git status",
			wantDraft: "!git status",
		},
		{
			name:      "shell mode empty still counts as draft",
			screen:    agyIdleScreen("! "),
			wantEmpty: false,
			wantOK:    true,
			wantRaw:   "! ",
			wantDraft: "! ",
		},
		{
			name:      "dim placeholder treated as empty",
			screen:    agyIdleScreen("\x1b[0m\x1b[38;5;12m> \x1b[0m\x1b[2mType your message or @path/to/file\x1b[0m"),
			wantEmpty: true,
			wantOK:    true,
			wantRaw:   " Type your message or @path/to/file",
			wantDraft: "",
		},
		{
			name:      "plain placeholder treated as empty",
			screen:    agyIdleScreen("> Type your message or @path/to/file!"),
			wantEmpty: true,
			wantOK:    true,
			wantRaw:   " Type your message or @path/to/file!",
			wantDraft: "",
		},
		{
			name:      "non-dim ansi text matching placeholder is held as draft",
			screen:    agyIdleScreen("\x1b[0m\x1b[38;5;12m> \x1b[0mType your message or @path/to/file"),
			wantEmpty: false,
			wantOK:    true,
			wantRaw:   " Type your message or @path/to/file",
			wantDraft: " Type your message or @path/to/file",
		},
		{
			name:   "no rules does not parse",
			screen: "> hello\n",
			wantOK: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			empty, ok := AgyComposerEmpty(tt.screen, placeholders)
			if empty != tt.wantEmpty || ok != tt.wantOK {
				t.Fatalf("AgyComposerEmpty = %v, %v; want %v, %v", empty, ok, tt.wantEmpty, tt.wantOK)
			}
			raw, rawOK := AgyComposerText(tt.screen)
			if rawOK != tt.wantOK || raw != tt.wantRaw {
				t.Fatalf("AgyComposerText = %q, %v; want %q, %v", raw, rawOK, tt.wantRaw, tt.wantOK)
			}
			draft, draftOK := AgyComposerDraftText(tt.screen, placeholders)
			if draftOK != tt.wantOK || draft != tt.wantDraft {
				t.Fatalf("AgyComposerDraftText = %q, %v; want %q, %v", draft, draftOK, tt.wantDraft, tt.wantOK)
			}
		})
	}
}

func TestAgyModePlaceholdersAndMutedGrayStyle(t *testing.T) {
	const (
		agyPrompt     = "\x1b[0m\x1b[38;5;12m>\x1b[0m"
		autoModeHint  = "Auto mode: edits & safe commands auto-approved (shift+tab to cycle)"
		planModeHint  = "Plan mode: read-only planning (shift+tab to cycle)"
		defaultHint   = "Type your message or @path/to/file"
		liveAutoLine  = agyPrompt + " \x1b[0m\x1b[38;5;8m" + autoModeHint + "\x1b[0m"
		typedAutoLine = agyPrompt + " " + autoModeHint
	)
	tests := []struct {
		name         string
		screen       string
		placeholders []string
		wantEmpty    bool
		wantDraft    string
	}{
		{
			name:         "live agy Auto mode 38;5;8 placeholder",
			screen:       agyIdleScreen(liveAutoLine),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantDraft:    "",
		},
		{
			name:         "default-foreground typed copy of Auto mode string is draft",
			screen:       agyIdleScreen(typedAutoLine),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    false,
			wantDraft:    " " + autoModeHint,
		},
		{
			name:         "normal colored Auto mode string is draft",
			screen:       agyIdleScreen(agyPrompt + " \x1b[38;5;15m" + autoModeHint + "\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    false,
			wantDraft:    " " + autoModeHint,
		},
		{
			name:         "standard bright-black 90 Auto mode placeholder",
			screen:       agyIdleScreen(agyPrompt + " \x1b[90m" + autoModeHint + "\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantDraft:    "",
		},
		{
			name:         "colon-separated 38:5:8 Auto mode placeholder",
			screen:       agyIdleScreen(agyPrompt + " \x1b[38:5:8m" + autoModeHint + "\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantDraft:    "",
		},
		{
			name:         "reverse cursor on first char with 38;5;8 rest",
			screen:       agyIdleScreen(agyPrompt + " \x1b[7mA\x1b[0m\x1b[38;5;8muto mode: edits & safe commands auto-approved (shift+tab to cycle)\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantDraft:    "",
		},
		{
			name:         "mixed 38;5;8 and default foreground 39 is draft",
			screen:       agyIdleScreen(agyPrompt + " \x1b[38;5;8mAuto mode:\x1b[39m edits & safe commands auto-approved (shift+tab to cycle)\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    false,
			wantDraft:    " " + autoModeHint,
		},
		{
			name:         "mixed 90 and standard foreground color 31 is draft",
			screen:       agyIdleScreen(agyPrompt + " \x1b[90mAuto mode:\x1b[31m edits & safe commands auto-approved (shift+tab to cycle)\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    false,
			wantDraft:    " " + autoModeHint,
		},
		{
			name:         "sibling agy mode banner in 38;5;8",
			screen:       agyIdleScreen(agyPrompt + " \x1b[0m\x1b[38;5;8m" + planModeHint + "\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantDraft:    "",
		},
		{
			name:         "sibling agy mode banner typed in default foreground is draft",
			screen:       agyIdleScreen(agyPrompt + " " + planModeHint),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    false,
			wantDraft:    " " + planModeHint,
		},
		{
			name:         "built-in Type your message placeholder in 38;5;8 without extra config",
			screen:       agyIdleScreen(agyPrompt + " \x1b[0m\x1b[38;5;8m" + defaultHint + "\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantDraft:    "",
		},
		{
			name:         "plain text Auto mode placeholder without ANSI",
			screen:       agyIdleScreen("> " + autoModeHint),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantDraft:    "",
		},
		{
			name:         "muted gray 38;5;8 non-placeholder text is still draft",
			screen:       agyIdleScreen(agyPrompt + " \x1b[38;5;8mplease review this\x1b[0m"),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    false,
			wantDraft:    " please review this",
		},
		{
			name:         "configured extra placeholder in 38;5;8 is treated as empty",
			screen:       agyIdleScreen(agyPrompt + " \x1b[38;5;8mCustom agy hint\x1b[0m"),
			placeholders: EffectivePlaceholders([]string{"Custom agy hint"}),
			wantEmpty:    true,
			wantDraft:    "",
		},
		{
			name: "live Auto mode placeholder with background tasks footer",
			screen: agyBackgroundTasksScreen([]string{
				"  ● [03:32:44] cron (every 30 minutes) running",
			}, liveAutoLine),
			placeholders: DefaultComposerPlaceholders,
			wantEmpty:    true,
			wantDraft:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			empty, ok := AgyComposerEmpty(tt.screen, tt.placeholders)
			if empty != tt.wantEmpty || !ok {
				t.Fatalf("AgyComposerEmpty = %v, %v; want %v, true", empty, ok, tt.wantEmpty)
			}
			draft, draftOK := AgyComposerDraftText(tt.screen, tt.placeholders)
			if draft != tt.wantDraft || !draftOK {
				t.Fatalf("AgyComposerDraftText = %q, %v; want %q, true", draft, draftOK, tt.wantDraft)
			}
		})
	}

	t.Run("agy mode placeholder is not a claude placeholder", func(t *testing.T) {
		screen := claudeIdleScreen("❯ \x1b[38;5;8m" + autoModeHint + "\x1b[0m")
		empty, ok := ClaudeComposerEmpty(screen, DefaultComposerPlaceholders)
		if empty || !ok {
			t.Fatalf("ClaudeComposerEmpty = %v, %v; want false, true", empty, ok)
		}
	})
}

func TestAgyComposerBackgroundTasks(t *testing.T) {
	placeholders := EffectivePlaceholders([]string{"Type your message or @path/to/file"})
	twoTasks := []string{
		"  ● [03:32:44] cron (every 30 minutes) running",
		"  ● [03:32:39] factory run --apply --source github:tactics --interval 1m running",
	}
	threeTasksANSI := []string{
		"  \x1b[32m●\x1b[0m [03:32:44] cron (every 30 minutes) \x1b[2mrunning\x1b[0m",
		"  \x1b[32m●\x1b[0m [03:32:39] factory run --apply --source github:tactics --interval 1m \x1b[2mrunning\x1b[0m",
		"  \x1b[32m●\x1b[0m [03:35:10] bazel test //agentbus/... \x1b[2mrunning\x1b[0m",
	}
	wrappedTasks := []string{
		"  ● [03:32:44] cron (every 30 minutes) running",
		"  ● [03:32:39] factory run --apply --source github:tactics",
		"    --interval 1m running",
	}
	noThirdRuleTasks := strings.Join([]string{
		"● Done.",
		testRule,
		">",
		testRule,
		"  ● [03:32:44] cron (every 30 minutes) running",
		"  ● [03:32:39] factory run --apply --source github:tactics --interval 1m running",
		"  ● [03:35:10] bazel test //agentbus/... running",
		"🤖 Gemini Neon (High) | 💾 89.1K/1.0M (8.5%) | 🌿 (main)",
		"⏳ 84.4% rem | 🔄 Reset: 15m | 📅 96.0% rem | 🔄 Reset: 6d 19h",
	}, "\n") + "\n"

	tests := []struct {
		name           string
		screen         string
		wantEmpty      bool
		wantOK         bool
		wantDraft      string
		wantDialog     bool
		wantDialogRule string
	}{
		{
			name:      "empty composer with 2 background tasks and statusline",
			screen:    agyBackgroundTasksScreen(twoTasks, ">"),
			wantEmpty: true,
			wantOK:    true,
			wantDraft: "",
		},
		{
			name:      "empty ansi composer with 3 background tasks and CRLF",
			screen:    strings.ReplaceAll(agyBackgroundTasksScreen(threeTasksANSI, "\x1b[0m\x1b[38;5;12m>\x1b[0m"), "\n", "\r\n"),
			wantEmpty: true,
			wantOK:    true,
			wantDraft: "",
		},
		{
			name:      "non-empty draft with background tasks and statusline",
			screen:    agyBackgroundTasksScreen(threeTasksANSI, "\x1b[0m\x1b[38;5;12m> \x1b[0mplease check #191"),
			wantEmpty: false,
			wantOK:    true,
			wantDraft: " please check #191",
		},
		{
			name:      "multiline draft with background tasks",
			screen:    agyBackgroundTasksScreen(twoTasks, "> first line", "  second line"),
			wantEmpty: false,
			wantOK:    true,
			wantDraft: " first line\n  second line",
		},
		{
			name:      "shell mode draft with background tasks",
			screen:    agyBackgroundTasksScreen(twoTasks, "!git status"),
			wantEmpty: false,
			wantOK:    true,
			wantDraft: "!git status",
		},
		{
			name:      "dim placeholder with background tasks counts as empty",
			screen:    agyBackgroundTasksScreen(twoTasks, "\x1b[0m\x1b[38;5;12m> \x1b[0m\x1b[2mType your message or @path/to/file\x1b[0m"),
			wantEmpty: true,
			wantOK:    true,
			wantDraft: "",
		},
		{
			name:      "wrapped background task line between extra rules",
			screen:    agyBackgroundTasksScreen(wrappedTasks, ">"),
			wantEmpty: true,
			wantOK:    true,
			wantDraft: "",
		},
		{
			name:      "3 background tasks below composer rule without third rule",
			screen:    noThirdRuleTasks,
			wantEmpty: true,
			wantOK:    true,
			wantDraft: "",
		},
		{
			name: "live permission dialog below older composer box is rejected",
			screen: testRule + "\n>\n" + testRule + "\n" +
				"Run this command?\n" +
				"> 1. Yes, run command\n" +
				"  2. No, cancel\n" +
				"  ↑/↓ Navigate · tab Amend\n" +
				"🤖 Gemini Neon (High) | 🌿 (main)\n" +
				"⏳ 84.4% rem | 🔄 Reset: 15m\n",
			wantOK:         false,
			wantDialog:     true,
			wantDialogRule: "permission prompt",
		},
		{
			name: "short 3-line dialog below older composer box is rejected",
			screen: testRule + "\n>\n" + testRule + "\n" +
				"Run this command?\n" +
				"> 1. Yes, run command\n" +
				"  2. No, cancel\n",
			wantOK:         false,
			wantDialog:     true,
			wantDialogRule: "permission prompt",
		},
		{
			name: "live dialog below background task block and third rule is rejected",
			screen: agyBackgroundTasksScreen(twoTasks, ">") +
				"Run this command?\n" +
				"> 1. Yes, run command\n" +
				"  2. No, cancel\n" +
				"  ↑/↓ Navigate · tab Amend\n",
			wantOK:         false,
			wantDialog:     true,
			wantDialogRule: "permission prompt",
		},
		{
			name: "dialog between second and third rule is not treated as background tasks",
			screen: agyBackgroundTasksScreen([]string{
				"Run this command?",
				"> 1. Yes, run command",
				"  2. No, cancel",
			}, ">"),
			wantOK:         false,
			wantDialog:     true,
			wantDialogRule: "permission prompt",
		},
		{
			name: "assistant output between second and third rule is not treated as background tasks",
			screen: agyBackgroundTasksScreen([]string{
				"● Done.",
				"● Ran 1 command",
			}, ">"),
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			empty, ok := AgyComposerEmpty(tt.screen, placeholders)
			if empty != tt.wantEmpty || ok != tt.wantOK {
				t.Fatalf("AgyComposerEmpty = %v, %v; want %v, %v", empty, ok, tt.wantEmpty, tt.wantOK)
			}
			draft, draftOK := AgyComposerDraftText(tt.screen, placeholders)
			if draftOK != tt.wantOK || draft != tt.wantDraft {
				t.Fatalf("AgyComposerDraftText = %q, %v; want %q, %v", draft, draftOK, tt.wantDraft, tt.wantOK)
			}
			gotDialog, dialogOK := Detect("agy", tt.screen, nil)
			if dialogOK != tt.wantDialog {
				t.Fatalf("Detect = %+v, %v; want dialog=%v", gotDialog, dialogOK, tt.wantDialog)
			}
			if tt.wantDialog && gotDialog.Rule != tt.wantDialogRule {
				t.Fatalf("Detect rule = %q, want %q", gotDialog.Rule, tt.wantDialogRule)
			}
		})
	}
}

func TestClaudeComposerPlaceholderDetection(t *testing.T) {
	tests := []struct {
		name          string
		screen        string
		wantMatched   bool
		wantPostError bool
	}{
		{
			name:          "dim resend placeholder",
			screen:        claudeIdleScreen("❯ \x1b[2mResend your message to try again\x1b[0m"),
			wantMatched:   true,
			wantPostError: true,
		},
		{
			name:          "plain resend placeholder with trailing period",
			screen:        claudeIdleScreen("❯ Resend your message to try again."),
			wantMatched:   true,
			wantPostError: true,
		},
		{
			name:          "once fixed placeholder is not post-error resend",
			screen:        claudeIdleScreen("❯ \x1b[2mOnce fixed, resend your message\x1b[0m"),
			wantMatched:   true,
			wantPostError: false,
		},
		{
			name:          "empty box has no placeholder",
			screen:        claudeIdleScreen("❯ "),
			wantMatched:   false,
			wantPostError: false,
		},
		{
			name:          "real draft has no placeholder",
			screen:        claudeIdleScreen("❯ hello"),
			wantMatched:   false,
			wantPostError: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matched, ok := ClaudeComposerPlaceholder(tt.screen, DefaultComposerPlaceholders)
			if ok != tt.wantMatched {
				t.Fatalf("ClaudeComposerPlaceholder = %q, %v; want matched=%v", matched, ok, tt.wantMatched)
			}
			if got := ok && IsPostErrorResendPlaceholder(matched); got != tt.wantPostError {
				t.Fatalf("IsPostErrorResendPlaceholder(%q) = %v, want %v", matched, got, tt.wantPostError)
			}
		})
	}
}
