package dialog

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Option is one choice of a menu dialog. Key is what a person types to
// pick it: the menu number, or "esc".
type Option struct {
	Key   string
	Label string
}

// Menu is a Claude Code dialog read from a screen: what it asks and the
// choices it offers.
type Menu struct {
	// Rule is the dialog's kind, as Detect names it.
	Rule string
	// Text is the whole dialog as it stands on the screen, from the rule
	// that opens it to its footer, without the cursor.
	Text string
	// Options are the numbered choices, then "esc" when the footer offers
	// Esc to cancel.
	Options []Option
	// Fingerprint names this dialog, not the cursor on it: the same dialog
	// read twice has the same one.
	Fingerprint string
}

// KeyEsc is the key of the cancel option.
const KeyEsc = "esc"

// footerMarkers are the words of the line under the choices.
var footerMarkers = []string{"Esc to cancel", "Enter to select", "to navigate"}

// typeSomethingElse is a choice Claude Code adds to a question. Picking it
// opens a text box instead of answering, so it is not offered.
const typeSomethingElse = "Type something else"

// menuOption is a numbered choice, with or without the selection arrow.
var menuOption = regexp.MustCompile(`^\s*(?:` + PromptMarker + `\s*)?(\d)\.\s*(\S.*?)\s*$`)

// ParseMenu reads the dialog a Claude Code agent shows on screen. ok is
// false for another kind of agent, for a screen with no built-in dialog,
// for a dialog whose numbered choices cannot be read, and for a dialog
// whose opening rule is not on the screen: its request cannot be read in
// full, so it is neither shown to a person nor answered.
func ParseMenu(kind, screen string) (Menu, bool) {
	if kind != "claude" {
		return Menu{}, false
	}
	match, ok := Detect(kind, screen, nil)
	if !ok {
		return Menu{}, false
	}
	lines := strings.Split(StripANSI(strings.TrimRight(screen, "\n")), "\n")
	first := lastOptionOne(lines)
	if first < 0 {
		return Menu{}, false
	}
	top := openingRule(lines, first)
	if top < 0 {
		return Menu{}, false
	}
	var options []Option
	numbered, end := 0, first
	for i := first; i < len(lines); i++ {
		sub := menuOption.FindStringSubmatch(lines[i])
		if sub == nil || sub[1] != string(rune('1'+numbered)) {
			continue
		}
		numbered++
		end = i
		if sub[2] != typeSomethingElse {
			options = append(options, Option{Key: sub[1], Label: sub[2]})
		}
	}
	if numbered < 2 {
		return Menu{}, false
	}
	for i := first; i < len(lines); i++ {
		if !slices.ContainsFunc(footerMarkers, func(m string) bool { return strings.Contains(lines[i], m) }) {
			continue
		}
		end = i
		if strings.Contains(lines[i], "Esc to cancel") && !slices.ContainsFunc(options, func(o Option) bool { return o.Key == KeyEsc }) {
			options = append(options, Option{Key: KeyEsc, Label: "Cancel (Esc)"})
		}
	}
	if len(options) < 2 {
		return Menu{}, false
	}
	menu := Menu{Rule: match.Rule, Text: dialogText(lines[top+1 : end+1]), Options: options}
	menu.Fingerprint = fingerprint(menu)
	return menu, true
}

// lastOptionOne is the index of the last line that is choice 1, or -1.
// An older numbered list in the output above is not the menu.
func lastOptionOne(lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if sub := menuOption.FindStringSubmatch(lines[i]); sub != nil && sub[1] == "1" {
			return i
		}
	}
	return -1
}

// openingRule is the index of the solid rule above line first that opens
// the dialog, or -1 when it is not on the screen. Dashed rules inside the
// dialog do not open it.
func openingRule(lines []string, first int) int {
	for i := first - 1; i >= 0; i-- {
		text := strings.TrimSpace(lines[i])
		if text != "" && strings.Trim(text, "─") == "" {
			return i
		}
	}
	return -1
}

// dialogText joins the dialog's lines the way a person reads them: the
// cursor is a space, trailing space is gone, and a run of blank lines is
// one. Nothing else changes, so a request that differs anywhere differs here.
func dialogText(lines []string) string {
	rows := make([]string, 0, len(lines))
	for _, l := range lines {
		if t := strings.TrimLeft(l, " "); strings.HasPrefix(t, PromptMarker) {
			l = strings.Repeat(" ", len(l)-len(t)) + " " + t[len(PromptMarker):]
		}
		if l = strings.TrimRightFunc(l, unicode.IsSpace); l == "" && (len(rows) == 0 || rows[len(rows)-1] == "") {
			continue
		}
		rows = append(rows, l)
	}
	return strings.TrimRight(strings.Join(rows, "\n"), "\n")
}

func fingerprint(m Menu) string {
	h := sha256.New()
	h.Write([]byte(m.Rule + "\x00" + m.Text))
	for _, o := range m.Options {
		h.Write([]byte("\x00" + o.Key + "\x00" + o.Label))
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}
