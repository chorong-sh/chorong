// Package dialog detects pending dialogs and input prompts on agent pane screens.
package dialog

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
)

// PromptMarker starts Claude Code's input line.
const PromptMarker = "❯"

// AgyPromptMarker starts Antigravity CLI's input line.
const AgyPromptMarker = ">"

// maxAgyBelowBox bounds non-blank status lines allowed below a live agy
// composer's footer rule (excluding background-task entries); more lines
// indicate history rules above a dialog or scrolled output.
const maxAgyBelowBox = 4

// maxAgyBgContinuationLines bounds wrapped continuation lines allowed after a
// background-task entry inside Antigravity CLI's background-task footer block.
const maxAgyBgContinuationLines = 3

// PostErrorResendPlaceholder is the placeholder Claude Code shows in
// its composer after an API error ends a turn.
const PostErrorResendPlaceholder = "Resend your message to try again"

const claudeQueuedPlaceholder = "Press up to edit queued messages"

// agyDefaultPlaceholders are Antigravity CLI's built-in empty-composer
// placeholder hints.
var agyDefaultPlaceholders = []string{
	"Auto mode: edits & safe commands auto-approved (shift+tab to cycle)",
	"Type your message or @path/to/file",
}

const agyModeCycleSuffix = "(shift+tab to cycle)"

// DefaultComposerPlaceholders are the known post-error and idle
// placeholder suggestions treated as empty.
var DefaultComposerPlaceholders = []string{
	"Once fixed, resend your message",
	PostErrorResendPlaceholder,
}

// EffectivePlaceholders returns DefaultComposerPlaceholders extended with
// extra, skipping empty entries and duplicates (ignoring case and trailing
// punctuation).
func EffectivePlaceholders(extra []string) []string {
	out := make([]string, 0, len(DefaultComposerPlaceholders)+len(extra))
	seen := make(map[string]bool, len(DefaultComposerPlaceholders)+len(extra))
	for _, list := range [][]string{DefaultComposerPlaceholders, extra} {
		for _, p := range list {
			norm := normalizePlaceholder(p)
			if norm == "" || seen[norm] {
				continue
			}
			seen[norm] = true
			out = append(out, p)
		}
	}
	return out
}

// IsPostErrorResendPlaceholder reports whether s matches
// PostErrorResendPlaceholder ignoring case, surrounding whitespace, and
// trailing punctuation.
func IsPostErrorResendPlaceholder(s string) bool {
	return normalizePlaceholder(s) == normalizePlaceholder(PostErrorResendPlaceholder)
}

// tailLines is how many of the last screen lines a dialog is looked for in.
const tailLines = 20

// maxExcerptLines bounds how many trailing lines Excerpt includes.
const maxExcerptLines = 40

// maxMatchRunes limits the single-line matched text returned by Detect.
const maxMatchRunes = 120

// Rule is a compiled regex rule for detecting a dialog or input prompt.
type Rule struct {
	Name    string
	Pattern *regexp.Regexp
}

// Match describes a matched dialog or input prompt on a screen.
type Match struct {
	Rule string
	Text string
}

// CompileRules compiles config.DialogRule entries into executable Rules.
func CompileRules(cfg []config.DialogRule) ([]Rule, error) {
	if len(cfg) == 0 {
		return nil, nil
	}
	out := make([]Rule, 0, len(cfg))
	for _, r := range cfg {
		if err := config.ValidateDialogRule(r.Name, r.Pattern); err != nil {
			return nil, fmt.Errorf("%w", err)
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			return nil, fmt.Errorf("dialog_rules[%q]: invalid regex %q: %w", r.Name, r.Pattern, err)
		}
		out = append(out, Rule{Name: r.Name, Pattern: re})
	}
	return out, nil
}

// claudeMenuOption is the selected option of a Claude Code menu.
var claudeMenuOption = regexp.MustCompile(`^\s*` + PromptMarker + `\s*\d+\.\s`)

// agyMenuOption is the selected option of an Antigravity CLI menu.
var agyMenuOption = regexp.MustCompile(`^\s*` + AgyPromptMarker + `\s*\d+\.\s`)

// agyBackgroundTaskLine matches a background-task entry rendered by
// Antigravity CLI below the composer box, e.g.
// "  ● [03:32:44] cron (every 30 minutes) running".
var agyBackgroundTaskLine = regexp.MustCompile(`^\s*●\s+\[\d{1,2}:\d{2}(?::\d{2})?\]\s+\S`)

// Detect checks screen for a built-in dialog (by agent kind) or any matching
// extra regex rule in the trailing lines. For a screen whose normal input box
// parses, Detect reports no dialog so text in prior replies never causes a
// false positive.
func Detect(kind, screen string, extra []Rule) (Match, bool) {
	switch kind {
	case "claude":
		if _, ok := ClaudeComposerEmpty(screen, DefaultComposerPlaceholders); ok {
			return Match{}, false
		}
	case "agy":
		if _, ok := AgyComposerEmpty(screen, DefaultComposerPlaceholders); ok {
			return Match{}, false
		}
	}
	plain := StripANSI(strings.TrimRight(screen, "\n"))
	lines := strings.Split(plain, "\n")
	lines = lines[max(0, len(lines)-tailLines):]
	switch kind {
	case "claude":
		if m, ok := detectClaudeBuiltins(lines); ok {
			return m, true
		}
	case "agy":
		if m, ok := detectAgyBuiltins(lines); ok {
			return m, true
		}
	}
	for _, rule := range extra {
		for _, line := range lines {
			if rule.Pattern.MatchString(line) {
				return Match{Rule: rule.Name, Text: truncateLine(line, maxMatchRunes)}, true
			}
		}
	}
	return Match{}, false
}

// detectClaudeBuiltins tells a question from a permission prompt. Both
// footers can say "Esc to cancel" (a permission prompt adds "Tab to
// amend"), so that line decides last: only a question's footer offers
// "Enter to select", and a permission prompt asks "Do you want to".
func detectClaudeBuiltins(lines []string) (Match, bool) {
	for _, line := range lines {
		if strings.Contains(line, "Enter to select") || strings.Contains(line, "↑/↓ to navigate") {
			return Match{Rule: "question prompt", Text: truncateLine(line, maxMatchRunes)}, true
		}
	}
	for _, line := range lines {
		if strings.Contains(line, "Do you want to") {
			return Match{Rule: "permission prompt", Text: truncateLine(line, maxMatchRunes)}, true
		}
	}
	for _, line := range lines {
		if strings.Contains(line, "Esc to cancel") {
			return Match{Rule: "question prompt", Text: truncateLine(line, maxMatchRunes)}, true
		}
	}
	for _, line := range lines {
		if claudeMenuOption.MatchString(line) {
			return Match{Rule: "permission prompt", Text: truncateLine(line, maxMatchRunes)}, true
		}
	}
	return Match{}, false
}

func detectAgyBuiltins(lines []string) (Match, bool) {
	for _, line := range lines {
		if strings.Contains(line, "Esc to cancel") ||
			strings.Contains(line, "Enter to select") ||
			strings.Contains(line, "↑/↓ to navigate") {
			return Match{Rule: "question prompt", Text: truncateLine(line, maxMatchRunes)}, true
		}
	}
	for _, line := range lines {
		if strings.Contains(line, "Requesting permission for:") ||
			strings.Contains(line, "Run this command?") ||
			strings.Contains(line, "Do you want to") {
			return Match{Rule: "permission prompt", Text: truncateLine(line, maxMatchRunes)}, true
		}
	}
	for _, line := range lines {
		if agyMenuOption.MatchString(line) {
			return Match{Rule: "permission prompt", Text: truncateLine(line, maxMatchRunes)}, true
		}
	}
	for _, line := range lines {
		if strings.Contains(line, "↑/↓ Navigate") {
			return Match{Rule: "question prompt", Text: truncateLine(line, maxMatchRunes)}, true
		}
	}
	return Match{}, false
}

func truncateLine(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\t", " "))
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i] + "…"
		}
		count++
	}
	return s
}

// ClaudeComposerEmpty finds Claude Code's input box: the lines between the
// last two horizontal rules, the first starting with the prompt marker.
// The shell-mode marker "!" always counts as a draft.
func ClaudeComposerEmpty(screen string, placeholders []string) (empty, ok bool) {
	return composerEmpty(screen, PromptMarker, -1, placeholders)
}

// ClaudeComposerText is the input box with the prompt marker removed.
// Shell mode keeps the "!" line. ok is false when the screen does not parse.
func ClaudeComposerText(screen string) (string, bool) {
	return composerText(screen, PromptMarker, -1)
}

// ClaudeComposerDraftText extracts Claude Code's input box, removes ANSI
// styling, and treats a known placeholder as empty. Dim styling alone does
// not make composer text empty: Claude also dims collapsed pasted text.
func ClaudeComposerDraftText(screen string, placeholders []string) (string, bool) {
	return composerDraftText(screen, PromptMarker, -1, placeholders)
}

// ClaudeComposerPlaceholder reports the matched placeholder when screen
// parses as Claude Code's input box and its only non-blank text is a
// placeholder (rendered entirely in dim/faint style when ANSI styling is
// present, or matching without style info).
func ClaudeComposerPlaceholder(screen string, placeholders []string) (string, bool) {
	return composerPlaceholder(screen, PromptMarker, -1, placeholders)
}

// AgyComposerEmpty finds Antigravity CLI's input box: the lines between the
// last two horizontal rules (stepping past an optional background-task footer
// block between extra rules), the first starting with ">". The shell-mode
// marker "!" always counts as a draft.
func AgyComposerEmpty(screen string, placeholders []string) (empty, ok bool) {
	return composerEmpty(screen, AgyPromptMarker, maxAgyBelowBox, placeholders)
}

// AgyComposerText is Antigravity CLI's input box with ">" removed.
// Shell mode keeps the "!" line. ok is false when the screen does not parse.
func AgyComposerText(screen string) (string, bool) {
	return composerText(screen, AgyPromptMarker, maxAgyBelowBox)
}

// AgyComposerDraftText extracts Antigravity CLI's input box, removes ANSI
// styling, and treats a known placeholder as empty.
func AgyComposerDraftText(screen string, placeholders []string) (string, bool) {
	return composerDraftText(screen, AgyPromptMarker, maxAgyBelowBox, placeholders)
}

func composerEmpty(screen, marker string, maxBelow int, placeholders []string) (empty, ok bool) {
	text, ok := composerDraftText(screen, marker, maxBelow, placeholders)
	if !ok {
		return false, false
	}
	if strings.HasPrefix(text, "!") {
		return false, true
	}
	for _, line := range strings.Split(text, "\n") {
		if !blank(line) {
			return false, true
		}
	}
	return true, true
}

func composerText(screen, marker string, maxBelow int) (string, bool) {
	box, ok := parseComposerBox(screen, marker, maxBelow)
	if !ok {
		return "", false
	}
	return strings.Join(box.plain, "\n"), true
}

func composerDraftText(screen, marker string, maxBelow int, placeholders []string) (string, bool) {
	box, ok := parseComposerBox(screen, marker, maxBelow)
	if !ok {
		return "", false
	}
	if box.shellMode {
		return strings.Join(box.plain, "\n"), true
	}
	if _, matched := matchPlaceholderOnly(box.raw, box.plain, marker, placeholders); matched {
		return "", true
	}
	return strings.Join(box.plain, "\n"), true
}

func composerPlaceholder(screen, marker string, maxBelow int, placeholders []string) (string, bool) {
	box, ok := parseComposerBox(screen, marker, maxBelow)
	if !ok || box.shellMode {
		return "", false
	}
	return matchPlaceholderOnly(box.raw, box.plain, marker, placeholders)
}

type composerBox struct {
	raw       []string
	plain     []string
	shellMode bool
}

func parseComposerBox(screen, marker string, maxBelow int) (composerBox, bool) {
	rawLines := strings.Split(screen, "\n")
	plainLines := make([]string, len(rawLines))
	for i, l := range rawLines {
		plainLines[i] = strings.TrimSuffix(StripANSI(l), "\r")
	}
	bottom := lastRule(plainLines, len(plainLines))
	if bottom < 0 {
		return composerBox{}, false
	}
	if maxBelow >= 0 {
		if marker == AgyPromptMarker {
			below := plainLines[bottom+1:]
			if _, isDialog := detectAgyBuiltins(below); isDialog {
				return composerBox{}, false
			}
			if countNonBlankAgyFooter(below) > maxBelow {
				return composerBox{}, false
			}
		} else if countNonBlankAfter(plainLines, bottom) > maxBelow {
			return composerBox{}, false
		}
	}
	top := lastRule(plainLines, bottom)
	if top < 0 || top+1 >= bottom {
		return composerBox{}, false
	}
	if marker == AgyPromptMarker && isAgyBackgroundTaskBlock(plainLines[top+1:bottom]) {
		bottom = top
		top = lastRule(plainLines, bottom)
		if top < 0 || top+1 >= bottom {
			return composerBox{}, false
		}
	}
	firstPlain := plainLines[top+1]
	switch {
	case strings.HasPrefix(firstPlain, "!"):
		return composerBox{
			raw:       rawLines[top+1 : bottom],
			plain:     plainLines[top+1 : bottom],
			shellMode: true,
		}, true
	case !strings.HasPrefix(firstPlain, marker):
		return composerBox{}, false
	}
	rawBox := rawLines[top+1 : bottom]
	plainBox := make([]string, 0, len(rawBox))
	for i := top + 1; i < bottom; i++ {
		plain := plainLines[i]
		if i == top+1 {
			plain = strings.TrimPrefix(plain, marker)
		}
		plainBox = append(plainBox, plain)
	}
	return composerBox{raw: rawBox, plain: plainBox}, true
}

func matchPlaceholderOnly(rawLines, plainLines []string, marker string, placeholders []string) (string, bool) {
	nonBlankIdx := -1
	for i, l := range plainLines {
		if blank(l) {
			continue
		}
		if nonBlankIdx >= 0 {
			return "", false
		}
		nonBlankIdx = i
	}
	if nonBlankIdx < 0 {
		return "", false
	}
	line := plainLines[nonBlankIdx]
	matched, ok := matchPlaceholderText(line, placeholders)
	if !ok && marker == PromptMarker && normalizePlaceholder(line) == normalizePlaceholder(claudeQueuedPlaceholder) {
		matched, ok = claudeQueuedPlaceholder, true
	}
	if !ok && marker == AgyPromptMarker {
		matched, ok = matchAgyPlaceholderText(line)
	}
	if !ok {
		return "", false
	}
	if !rawLinePlaceholderStyleOK(rawLines[nonBlankIdx], marker, nonBlankIdx == 0) {
		return "", false
	}
	return matched, true
}

func matchAgyPlaceholderText(line string) (string, bool) {
	if matched, ok := matchPlaceholderText(line, agyDefaultPlaceholders); ok {
		return matched, true
	}
	trimmed := strings.TrimFunc(line, unicode.IsSpace)
	lower := strings.ToLower(trimmed)
	if prefix, ok := strings.CutSuffix(lower, agyModeCycleSuffix); ok {
		last, _ := utf8.DecodeLastRuneInString(prefix)
		if unicode.IsSpace(last) && strings.TrimSpace(prefix) != "" {
			return trimmed, true
		}
	}
	return "", false
}

func matchPlaceholderText(line string, placeholders []string) (string, bool) {
	norm := normalizePlaceholder(line)
	if norm == "" {
		return "", false
	}
	for _, p := range placeholders {
		if pn := normalizePlaceholder(p); pn != "" && norm == pn {
			return p, true
		}
	}
	return "", false
}

func normalizePlaceholder(s string) string {
	s = strings.TrimFunc(s, unicode.IsSpace)
	s = strings.TrimRightFunc(s, func(r rune) bool {
		return unicode.IsPunct(r) || unicode.IsSpace(r)
	})
	return strings.ToLower(s)
}

type sgrState struct {
	dim        bool
	mutedFG    bool
	inverse    bool
	nonDefault bool
}

func (s sgrState) muted() bool {
	return s.dim || s.mutedFG
}

// rawLinePlaceholderStyleOK reports whether a single non-blank composer line
// is eligible to match a placeholder: either no ANSI style info is present on
// the text, or every visible rune is rendered in dim/faint (SGR 2) or muted
// gray foreground (SGR 38;5;8 / 90) style (allowing a single leading
// reverse-video cursor cell when the rest of the line is muted).
func rawLinePlaceholderStyleOK(raw, marker string, stripPrompt bool) bool {
	var state sgrState
	afterPrompt := !stripPrompt
	hasTextStyle := false
	visibleCount := 0
	mutedCount := 0
	allMuted := true

	for i := 0; i < len(raw); {
		if raw[i] == '\x1b' {
			next := skipEscape(raw, i)
			if params, ok := sgrParams(raw[i:next]); ok {
				applySGR(params, &state)
				if afterPrompt {
					hasTextStyle = true
				}
			}
			i = next
			continue
		}
		if !afterPrompt && strings.HasPrefix(raw[i:], marker) {
			afterPrompt = true
			if state.nonDefault {
				hasTextStyle = true
			}
			i += len(marker)
			continue
		}
		r, size := utf8.DecodeRuneInString(raw[i:])
		i += size
		if !afterPrompt || unicode.IsSpace(r) {
			continue
		}
		visibleCount++
		if state.muted() {
			mutedCount++
		} else if visibleCount != 1 || !state.inverse {
			allMuted = false
		}
	}
	if visibleCount == 0 {
		return false
	}
	if !hasTextStyle {
		return true
	}
	return allMuted && mutedCount > 0
}

func sgrParams(seq string) (string, bool) {
	if len(seq) < 3 || seq[0] != '\x1b' || seq[1] != '[' || seq[len(seq)-1] != 'm' {
		return "", false
	}
	params := seq[2 : len(seq)-1]
	for i := 0; i < len(params); i++ {
		c := params[i]
		if (c < '0' || c > '9') && c != ';' && c != ':' {
			return "", false
		}
	}
	return params, true
}

func applySGR(params string, state *sgrState) {
	if params == "" {
		*state = sgrState{}
		return
	}
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		tok := parts[i]
		if strings.ContainsRune(tok, ':') {
			state.nonDefault = true
			sub := strings.Split(tok, ":")
			if sub[0] == "38" {
				if len(sub) == 3 && sub[1] == "5" {
					v, err := strconv.Atoi(sub[2])
					state.mutedFG = err == nil && v == 8
				} else {
					state.mutedFG = false
				}
			}
			continue
		}
		code := 0
		if tok != "" {
			v, err := strconv.Atoi(tok)
			if err != nil {
				continue
			}
			code = v
		}
		switch code {
		case 0:
			*state = sgrState{}
		case 2:
			state.dim = true
			state.nonDefault = true
		case 7:
			state.inverse = true
			state.nonDefault = true
		case 22:
			state.dim = false
		case 27:
			state.inverse = false
		case 30, 31, 32, 33, 34, 35, 36, 37, 39, 91, 92, 93, 94, 95, 96, 97:
			state.mutedFG = false
			state.nonDefault = true
		case 90:
			state.mutedFG = true
			state.nonDefault = true
		case 38:
			state.nonDefault = true
			if i+1 < len(parts) {
				switch parts[i+1] {
				case "5":
					muted := false
					if i+2 < len(parts) {
						v, err := strconv.Atoi(parts[i+2])
						muted = err == nil && v == 8
					}
					state.mutedFG = muted
					i += 2
				case "2":
					state.mutedFG = false
					i += 4
				default:
					state.mutedFG = false
				}
			} else {
				state.mutedFG = false
			}
		case 48, 58:
			state.nonDefault = true
			if i+1 < len(parts) {
				switch parts[i+1] {
				case "5":
					i += 2
				case "2":
					i += 4
				}
			}
		default:
			state.nonDefault = true
		}
	}
}

// StripANSI removes CSI and OSC escape sequences from s.
func StripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\x1b' {
			i = skipEscape(s, i)
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func skipEscape(s string, i int) int {
	if i+1 >= len(s) {
		return i + 1
	}
	switch s[i+1] {
	case '[':
		return skipCSI(s, i)
	case ']':
		for j := i + 2; j < len(s); j++ {
			if s[j] == '\x07' {
				return j + 1
			}
			if s[j] == '\x1b' && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
		}
		return len(s)
	default:
		return i + 2
	}
}

func skipCSI(s string, i int) int {
	for j := i + 2; j < len(s); j++ {
		if s[j] >= 0x40 && s[j] <= 0x7e {
			return j + 1
		}
	}
	return len(s)
}

// LinesBelowRule is the number of non-blank lines after the last
// horizontal rule of screen, or -1 when it has no rule. Claude Code draws
// only its status lines below the input box.
func LinesBelowRule(screen string) int {
	lines := strings.Split(StripANSI(screen), "\n")
	rule := lastRule(lines, len(lines))
	if rule < 0 {
		return -1
	}
	return countNonBlankAfter(lines, rule)
}

func countNonBlankAfter(lines []string, rule int) int {
	n := 0
	for _, line := range lines[rule+1:] {
		if !blank(line) {
			n++
		}
	}
	return n
}

func countNonBlankAgyFooter(lines []string) int {
	n := 0
	for _, line := range lines {
		if blank(line) || agyBackgroundTaskLine.MatchString(line) {
			continue
		}
		n++
	}
	return n
}

func isAgyBackgroundTaskBlock(lines []string) bool {
	if _, isDialog := detectAgyBuiltins(lines); isDialog {
		return false
	}
	hasTask := false
	continuations := 0
	for _, line := range lines {
		if blank(line) {
			continue
		}
		if agyBackgroundTaskLine.MatchString(line) {
			hasTask = true
			continuations = 0
			continue
		}
		trimmed := strings.TrimSpace(line)
		if !hasTask ||
			strings.HasPrefix(trimmed, AgyPromptMarker) ||
			strings.HasPrefix(trimmed, "!") ||
			strings.HasPrefix(trimmed, "●") {
			return false
		}
		continuations++
		if continuations > maxAgyBgContinuationLines {
			return false
		}
	}
	return hasTask
}

func lastRule(lines []string, before int) int {
	for i := before - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" && strings.Trim(line, "─") == "" {
			return i
		}
	}
	return -1
}

func blank(s string) bool {
	return strings.TrimFunc(s, unicode.IsSpace) == ""
}

// Excerpt returns the visible dialog portion of screen as plain text suitable
// for notifications and deduplication. When a solid horizontal rule opens the
// dialog within maxExcerptLines of the bottom, Excerpt starts after that rule;
// otherwise it returns the trailing dialog lines. Menu cursor markers are
// replaced with spaces so moving the selection does not change the excerpt.
func Excerpt(screen string) string {
	lines := strings.Split(StripANSI(strings.TrimRight(screen, "\r\n")), "\n")
	end := len(lines)
	for end > 0 && blank(lines[end-1]) {
		end--
	}
	lines = lines[:end]
	if len(lines) == 0 {
		return ""
	}
	start := max(0, len(lines)-tailLines)
	for rule := lastRule(lines, len(lines)); rule >= 0; rule = lastRule(lines, rule) {
		if len(lines)-(rule+1) > maxExcerptLines {
			start = max(0, len(lines)-maxExcerptLines)
			break
		}
		if countNonBlankAfter(lines, rule) >= 2 {
			start = rule + 1
			break
		}
	}
	rows := make([]string, 0, len(lines)-start)
	for _, l := range lines[start:] {
		l = normalizeDialogCursor(l)
		l = strings.TrimRightFunc(l, unicode.IsSpace)
		if l == "" && (len(rows) == 0 || rows[len(rows)-1] == "") {
			continue
		}
		rows = append(rows, l)
	}
	return strings.Join(rows, "\n")
}

func normalizeDialogCursor(line string) string {
	trimmed := strings.TrimLeft(line, " ")
	indent := len(line) - len(trimmed)
	switch {
	case strings.HasPrefix(trimmed, PromptMarker):
		return strings.Repeat(" ", indent) + " " + trimmed[len(PromptMarker):]
	case agyMenuOption.MatchString(line):
		return strings.Repeat(" ", indent) + " " + trimmed[len(AgyPromptMarker):]
	default:
		return line
	}
}
