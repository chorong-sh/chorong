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
	lookup       string
	resetFor     string
	resets       []scheduleResetOption
	cursor       int
	custom       string
	routeWarning string
	error        string
}

// ScheduleResets holds the upcoming reset times for one recipient.
type ScheduleResets struct {
	FiveHour time.Time
	Weekly   time.Time
}

type scheduleResetOption struct {
	label string
	at    time.Time
}

type scheduleResetMsg struct {
	picker    *schedulePicker
	recipient string
	resets    ScheduleResets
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
	m.schedule = &schedulePicker{message: message, lookup: m.scheduleRecipient(message)}
}

func (m *Model) scheduleRecipient(message decide.ScheduledMessage) string {
	if message.Thread == "" {
		return message.Recipient
	}
	if m.detail != nil && m.detail.ID == message.Thread && !m.detail.HasOtherWorker() && !m.detail.NotifyClosed && len(m.detail.DigestManagers) == 0 {
		return m.detail.Owner
	}
	return ""
}

func (m *Model) scheduleResetCmd() tea.Cmd {
	p, lookup := m.schedule, m.scheduleResets
	if p == nil || p.lookup == "" || lookup == nil {
		return nil
	}
	recipient := p.lookup
	p.lookup = ""
	return func() tea.Msg { return scheduleResetMsg{picker: p, recipient: recipient, resets: lookup(recipient)} }
}

func (m *Model) applyScheduleResets(msg scheduleResetMsg) {
	p := m.schedule
	if p == nil || p != msg.picker {
		return
	}
	p.resetFor = msg.recipient
	customSelected := p.cursor == len(sendDelays)
	now := m.now()
	for _, preset := range []scheduleResetOption{{"After 5h reset", msg.resets.FiveHour}, {"After weekly reset", msg.resets.Weekly}} {
		if preset.at.After(now) {
			preset.at = preset.at.Add(time.Second)
			p.resets = append(p.resets, preset)
		}
	}
	if customSelected {
		p.cursor += len(p.resets)
	}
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
	customIndex := len(sendDelays) + len(p.resets)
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
		} else if p.cursor < customIndex {
			if m.scheduleRecipient(p.message) != p.resetFor {
				p.error = "The recipient changed. Reopen Send later to refresh the reset times."
				return
			}
			p.message.At = p.resets[p.cursor-len(sendDelays)].at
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
		for i, preset := range p.resets {
			lines = append(lines, scheduleRow(len(sendDelays)+i == p.cursor, preset.label+"  "+preset.at.In(m.zone()).Format("Jan 2 15:04")))
		}
		customIndex := len(sendDelays) + len(p.resets)
		text := p.custom
		if p.cursor == customIndex {
			text = withCursor(text, len([]rune(text)))
		}
		lines = append(lines, scheduleRow(p.cursor == customIndex, "Custom time  "+text),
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
	led, err := m.scheduler().ledger()
	if err == nil {
		list.entries, err = led.ScheduledMessages()
	}
	if err != nil {
		list.error = err.Error()
		return
	}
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
	list.cursor = min(list.cursor, max(0, len(list.entries)-1))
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
		list.error = ""
		m.refreshScheduledList()
	case "d":
		if len(list.entries) == 0 || list.entries[list.cursor].Status != decide.ScheduledPending {
			return
		}
		list.error = ""
		led, err := m.scheduler().ledger()
		if err == nil {
			err = led.CancelScheduled(list.entries[list.cursor].ID)
		}
		if err != nil {
			list.error = err.Error()
		}
		m.refreshScheduledList()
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
			entry.At.In(m.zone()).Format("Jan 2 15:04"), entry.Status, target, preview)))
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
