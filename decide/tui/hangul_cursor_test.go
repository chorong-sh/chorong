package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// caretRune is the text between the caret markers on the screen row that
// shows needle, "" if there is none. Other parts of the screen draw reversed
// text too, so the search stays on that row.
func caretRune(view, needle string) string {
	for _, line := range strings.Split(view, "\n") {
		if !strings.Contains(visibleLine(line), needle) {
			continue
		}
		i := strings.Index(line, cursorOn)
		if i < 0 {
			return ""
		}
		rest := line[i+len(cursorOn):]
		j := strings.Index(rest, cursorOff)
		if j < 0 {
			return ""
		}
		return rest[:j]
	}
	return ""
}

// caretText is the text between the caret markers in lines, and the number
// of rows that carry a caret.
func caretText(lines []screenLine) (string, int) {
	got, rows := "", 0
	for _, l := range lines {
		if !l.cursor {
			continue
		}
		rows++
		rest := l.text[strings.Index(l.text, cursorOn)+len(cursorOn):]
		got = rest[:strings.Index(rest, cursorOff)]
	}
	return got, rows
}

// TestFieldLinesCaretIsOnTheCursorRune puts the field's cursor on every rune
// of the text, one logical line at a time, and wants one caret, drawn on that
// rune, or on a blank past the end of the line. The texts have wide runes
// (Hangul) and wraps at a space and in a word.
func TestFieldLinesCaretIsOnTheCursorRune(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		text  string
		width int
	}{
		{"hangul and ascii on one row", "안녕하세요 hello 한글", 80},
		{"hangul wrapped at spaces", "안녕하세요 안녕하세요 안녕하세요", 12},
		{"hangul split inside a word", "가나다라마바사아자차", 8},
		{"ascii wrapped at spaces", "abc def ghi jkl", 4},
		{"second logical line", "한글\n안녕 hello 세계", 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			field := newComposerField()
			field.SetValue(tt.text)
			for li, line := range strings.Split(tt.text, "\n") {
				runes := []rune(line)
				for col := 0; col <= len(runes); col++ {
					setFieldCursor(&field, li, col)
					got, rows := caretText(fieldLines(tt.text, &field, true, tt.width))
					want := " "
					if col < len(runes) {
						want = string(runes[col])
					}
					if rows != 1 || got != want {
						t.Errorf("line %d col %d: %d caret rows, caret on %q, want one on %q", li, col, rows, got, want)
					}
				}
			}
		})
	}
}

// TestFieldLinesCaretCoversTheWholeGraphemeCluster keeps the cursor a rune
// index but draws the caret on the whole grapheme cluster that holds the
// rune. Reversing part of a cluster splits it, and the row is then measured
// wider than it is: a ZWJ emoji of two wide runes took 4 cells instead of 2,
// and a box cut the row off at the caret.
func TestFieldLinesCaretCoversTheWholeGraphemeCluster(t *testing.T) {
	t.Parallel()
	techie := string([]rune{0x1F469, 0x200D, 0x1F4BB}) // woman, ZWJ, laptop: one cluster of three runes
	eAcute := "e" + string(rune(0x301))                // e and a combining acute: one cluster of two
	zwsp := string(rune(0x200B))                       // no width, and a cluster of its own
	const boxWidth = 6
	tests := []struct {
		name   string
		text   string
		carets []string // the caret's text with the cursor on each rune, then past the end
		tail   string   // the last visible text, which the caret must not push out of the box
	}{
		{"zwj emoji", "한" + techie + "x", []string{"한", techie, techie, techie, "x", " "}, "x"},
		{"combining mark and zero-width space", eAcute + "x" + zwsp + "Y", []string{eAcute, eAcute, "x", zwsp, "Y", " "}, "Y"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			field := newComposerField()
			field.SetValue(tt.text)
			for col, want := range tt.carets {
				setFieldCursor(&field, 0, col)
				lines := fieldLines(tt.text, &field, true, boxWidth)
				got, rows := caretText(lines)
				wantWidth := lipgloss.Width(tt.text)
				if col == len(tt.carets)-1 {
					wantWidth++ // the blank the caret sits on past the end
				}
				if rows != 1 || got != want || len(lines) != 1 || lipgloss.Width(lines[0].text) != wantWidth {
					t.Errorf("col %d: %d caret rows, caret on %q, want one on %q; row width %d, want %d",
						col, rows, got, want, lipgloss.Width(lines[0].text), wantWidth)
				}
				cut := lipgloss.NewStyle().MaxWidth(boxWidth).Render(lines[0].text)
				if !strings.Contains(cut, cursorOn) || !strings.Contains(visibleLine(cut), tt.tail) {
					t.Errorf("col %d: cut to %d cells the row is %q, want the caret and %q kept", col, boxWidth, cut, tt.tail)
				}
			}
		})
	}
}

// TestComposerCaretFollowsArrowKeysOverWideRunes walks the caret with Left
// and Right over text that mixes Hangul (two cells per rune) with ASCII. After
// every key the field's cursor column must be the rune index it should be,
// and the caret drawn in View must sit on the rune at that index.
func TestComposerCaretFollowsArrowKeysOverWideRunes(t *testing.T) {
	t.Parallel()
	const text = "안녕하세요 hello 한글"
	runes := []rune(text)
	// The answer field has no row on screen, so it has no caret to check.
	for name, kind := range map[string]composerKind{
		"reply":   composerReply,
		"outcome": composerOutcome,
		"note":    composerNote,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, _, _ := composerModel(t, kind)
			m.width, m.height = 80, 30
			press(t, m, text)
			check := func(step string, wantCol int) {
				t.Helper()
				_, _, col := composerCursor(m)
				want := " "
				if wantCol < len(runes) {
					want = string(runes[wantCol])
				}
				drawn := caretRune(m.View(), "hello")
				t.Logf("%-10s field col %2d (want %2d)  caret drawn on %q (want %q)", step, col, wantCol, drawn, want)
				if col != wantCol || drawn != want {
					t.Errorf("%s: field col %d, want %d; caret on %q, want %q", step, col, wantCol, drawn, want)
				}
			}
			check("typed", len(runes))
			col := len(runes)
			for i := range 8 {
				sendKey(t, m, tea.KeyMsg{Type: tea.KeyLeft})
				col--
				check("left "+string(rune('1'+i)), col)
			}
			for i := range 4 {
				sendKey(t, m, tea.KeyMsg{Type: tea.KeyRight})
				col++
				check("right "+string(rune('1'+i)), col)
			}
		})
	}
}
