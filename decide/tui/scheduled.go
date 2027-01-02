package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chorong-sh/chorong/decide"
)

type schedulePicker struct {
	message      decide.ScheduledMessage
	cursor       int
	custom       string
	routeWarning string
	error        string
}

type scheduledList struct {
	entries []decide.ScheduledMessage
	cursor  int
	error   string
}

var sendDelays = [...]time.Duration{5 * time.Minute, 15 * time.Minute, 30 * time.Minute}

func (m *Model) scheduler() *LocalBackend {
	backend, _ := m.store().(*LocalBackend)
	return backend
}

func (m *Model) canSchedule(kind composerKind) bool {
	if m.scheduler() == nil || m.outboxEditing != "" {
		return false
	}
	if kind == composerNote {
		return true
	}
	return kind == composerReply && m.detail != nil && m.pendingAnswerKey == "" && m.detail.CanScheduleReply()
}

func (m *Model) beginSchedule(kind composerKind) {
	if !m.canSchedule(kind) {
		return
	}
	message := decide.ScheduledMessage{Text: m.composerText(kind)}
	if strings.TrimSpace(message.Text) == "" {
		m.status = "Write a message first"
		return
	}
	switch kind {
	case composerNote:
		target, ok := m.selectedTarget()
		if !ok {
			m.status = "Select a recipient"
			return
		}
		message.Recipient, message.Pane, message.Forward = target.Name, target.Pane, m.forward
		if target.Bus {
			message.Pane = decide.BusPanePrefix + target.Name
		}
	case composerReply:
		message.Thread = m.detail.ID
	}
	m.schedule = &schedulePicker{message: message}
}

func (m *Model) scheduleKey(key tea.KeyMsg) {
	p := m.schedule
	if key.Type == tea.KeyEsc {
		m.schedule = nil
		return
	}
	if p.routeWarning != "" {
		if route := replyRouteChoice(key.String()); route != "" {
			m.reserveScheduled(route)
		}
		return
	}
	customIndex := len(sendDelays)
	switch key.Type {
	case tea.KeyUp:
		p.cursor = max(0, p.cursor-1)
	case tea.KeyDown, tea.KeyTab:
		p.cursor = min(customIndex, p.cursor+1)
	case tea.KeyShiftTab:
		p.cursor = max(0, p.cursor-1)
	case tea.KeyBackspace:
		if p.cursor == customIndex {
			p.custom = dropLastRune(p.custom)
			p.error = ""
		}
	case tea.KeyRunes:
		if key.Alt || !allPrintableRunes(key.Runes) {
			return
		}
		if p.cursor < customIndex {
			switch key.String() {
			case "j":
				p.cursor++
				return
			case "k":
				p.cursor = max(0, p.cursor-1)
				return
			}
		}
		p.cursor = customIndex
		p.custom += string(key.Runes)
		p.error = ""
	case tea.KeyEnter:
		p.error = ""
		if p.cursor < len(sendDelays) {
			p.message.At = m.now().Add(sendDelays[p.cursor])
		} else {
			at, err := m.parseCustomTime(p.custom)
			if err != nil {
				p.error = err.Error()
				return
			}
			p.message.At = at
		}
		if p.message.Thread != "" && m.detail != nil && m.detail.ID == p.message.Thread && m.detail.HasOtherWorker() {
			p.routeWarning = decide.RouteWarning(m.detail)
			return
		}
		m.reserveScheduled(decide.RouteOwner)
	}
}

func (m *Model) reserveScheduled(route string) {
	p := m.schedule
	saved, err := m.scheduler().scheduleMessage(p.message, route)
	if err != nil {
		p.error = err.Error()
		return
	}
	if saved.Thread == "" {
		m.deleteDraft(composerNote)
		m.clearNote()
	} else {
		m.clearReplyDraft()
	}
	m.status = "Scheduled for " + saved.At.In(m.zone()).Format("Jan 2 15:04")
	if keys := m.actionFirst("goto.scheduled"); keys != "" {
		m.status += " · " + keys + " scheduled messages"
	}
	m.schedule = nil
}

func (m *Model) scheduleLines() []screenLine {
	p := m.schedule
	lines := []screenLine{{text: "Send later"}}
	if p.routeWarning != "" {
		lines = append(lines, screenLine{text: p.routeWarning}, screenLine{text: routeChoices()})
	} else {
		for i, delay := range sendDelays {
			lines = append(lines, scheduleRow(i == p.cursor, fmt.Sprintf("%dm", int(delay.Minutes()))))
		}
		text := p.custom
		if p.cursor == len(sendDelays) {
			text = withCursor(text, len([]rune(text)))
		}
		lines = append(lines, scheduleRow(p.cursor == len(sendDelays), "Custom time  "+text),
			screenLine{text: "↑/↓ or j/k choose · Enter schedule · Esc back"},
			screenLine{text: "Custom time  " + customTimeExamples})
	}
	if p.error != "" {
		lines = append(lines, screenLine{text: plainText(p.error)})
	}
	return boxLines(lines)
}

func scheduleRow(selected bool, text string) screenLine {
	prefix := "  "
	if selected {
		prefix = "> "
	}
	return screenLine{text: prefix + plainText(text)}
}

func (m *Model) openScheduledList() {
	if m.scheduler() == nil {
		m.status = "Scheduled messages are available in the local Inbox"
		return
	}
	m.scheduled = &scheduledList{}
	m.refreshScheduledList()
}

func (m *Model) refreshScheduledList() {
	list := m.scheduled
	var selected string
	if len(list.entries) > 0 {
		selected = list.entries[list.cursor].ID
	}
	var entries []decide.ScheduledMessage
	led, err := m.scheduler().ledger()
	if err == nil {
		entries, err = led.ScheduledMessages()
	}
	if err != nil {
		list.error = err.Error()
		return
	}
	list.entries, list.error = entries, ""
	slices.SortStableFunc(list.entries, func(a, b decide.ScheduledMessage) int {
		if a.Status == decide.ScheduledPending && b.Status == decide.ScheduledPending {
			return a.At.Compare(b.At)
		}
		if a.Status == decide.ScheduledPending {
			return -1
		}
		if b.Status == decide.ScheduledPending {
			return 1
		}
		return b.At.Compare(a.At)
	})
	if i := slices.IndexFunc(list.entries, func(entry decide.ScheduledMessage) bool {
		return entry.ID == selected
	}); i >= 0 {
		list.cursor = i
	} else {
		list.cursor = min(list.cursor, max(0, len(list.entries)-1))
	}
}

func (m *Model) scheduledListKey(key tea.KeyMsg) {
	list := m.scheduled
	switch key.String() {
	case "esc":
		m.scheduled = nil
	case "up", "k":
		list.cursor = max(0, list.cursor-1)
	case "down", "j":
		list.cursor = min(max(0, len(list.entries)-1), list.cursor+1)
	case "r":
		m.refreshScheduledList()
	case "d":
		if len(list.entries) == 0 || list.entries[list.cursor].Status != decide.ScheduledPending {
			return
		}
		led, err := m.scheduler().ledger()
		if err == nil {
			err = led.CancelScheduled(list.entries[list.cursor].ID)
		}
		m.refreshScheduledList()
		if err != nil {
			list.error = err.Error()
		}
	}
}

func (m *Model) scheduledListLines() []screenLine {
	list := m.scheduled
	lines := []screenLine{{text: "Scheduled messages"}}
	if len(list.entries) == 0 {
		lines = append(lines, screenLine{text: "No scheduled messages"})
	}
	var rows []screenLine
	for i, entry := range list.entries {
		target := entry.Recipient
		if entry.Thread != "" {
			target = entry.Thread
		}
		preview, _, _ := strings.Cut(entry.Text, "\n")
		rows = append(rows, scheduleRow(i == list.cursor, fmt.Sprintf("%s  %s  %s  %s",
			scheduledStatusLabel(entry.Status), entry.At.In(m.zone()).Format("Jan 2 15:04"), target, preview)))
	}
	lines = append(lines, windowLines(rows, list.cursor, max(1, (m.height-9)/2))...)
	if len(list.entries) != 0 {
		entry := list.entries[list.cursor]
		if entry.Result != "" && entry.Result != entry.Thread {
			lines = append(lines, screenLine{text: "Thread " + entry.Result})
		}
		if entry.Error != "" {
			lines = append(lines, screenLine{text: plainText(entry.Error)})
		}
		for _, line := range wrapIndexed(entry.Text, max(16, m.contentWidth()-4)) {
			if m.height > 0 && len(lines) >= max(4, m.height-5) {
				break
			}
			lines = append(lines, screenLine{text: plainText(line.text)})
		}
	}
	if list.error != "" {
		lines = append(lines, screenLine{text: plainText(list.error)})
	}
	lines = append(lines, screenLine{text: "↑/↓ move · d cancel pending · r refresh · Esc back"})
	return boxLines(lines)
}

func scheduledStatusLabel(status string) string {
	switch status {
	case decide.ScheduledPending:
		return "Pending · scheduled"
	case decide.ScheduledDispatching:
		return "Dispatching"
	case decide.ScheduledQueued:
		return "Queued · awaiting delivery"
	case decide.ScheduledDelivered:
		return "Delivered"
	case decide.ScheduledRecorded:
		return "Recorded locally"
	case decide.ScheduledFailed:
		return "Failed"
	case decide.ScheduledInterrupted:
		return "Interrupted"
	default:
		return status
	}
}
