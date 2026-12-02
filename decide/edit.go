package decide

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MaxRevisions is how many earlier versions an edited message keeps.
const MaxRevisions = 50

// MessageRevision is an earlier version of an edited message: what it
// said until Time, when it was replaced.
type MessageRevision struct {
	Time time.Time       `json:"time"`
	Text string          `json:"text"`
	UI   json.RawMessage `json:"ui,omitempty"`
}

// EditMessage replaces the text, the body, or both of the latest agent
// message on id that by sent (any agent message when by is empty), in
// place: a live progress card. Empty text or ui keeps that part. The item
// stays read or unread as it was and its state does not change; the old
// version goes to the message's Revisions, newest last.
func (l *Ledger) EditMessage(id, by, text string, ui json.RawMessage) (Item, error) {
	hasUI := len(bytes.TrimSpace(ui)) > 0
	if text == "" && !hasUI {
		return Item{}, errors.New("decide edit needs new text, a new body (--ui-file), or both")
	}
	if text != "" {
		if err := validateReplyInput(text, nil); err != nil {
			return Item{}, err
		}
	}
	if err := ValidateUI(ui); err != nil {
		return Item{}, err
	}
	ui = compactUI(ui)
	var updated Item
	err := l.locked(true, func(st *store) error {
		it, err := findItem(st, id)
		if err != nil {
			return err
		}
		if err := it.RejectForeignSender(by); err != nil {
			return err
		}
		ensureMessages(it)
		idx := editableMessage(it, by)
		if idx < 0 {
			if by == "" {
				return fmt.Errorf("decide item %s has no agent message to edit", id)
			}
			return fmt.Errorf("decide item %s has no message from %s to edit", id, by)
		}
		msg := &it.Messages[idx]
		if hasUI {
			if err := l.checkAttachments(ui, msg.Attachments); err != nil {
				return err
			}
		}
		was := msg.Time
		if msg.UpdatedAt != nil {
			was = *msg.UpdatedAt
		}
		msg.Revisions = append(msg.Revisions, MessageRevision{Time: was, Text: msg.Text, UI: msg.UI})
		if n := len(msg.Revisions); n > MaxRevisions {
			msg.Revisions = append([]MessageRevision(nil), msg.Revisions[n-MaxRevisions:]...)
		}
		now := l.clock().UTC()
		msg.UpdatedAt = &now
		if text != "" {
			msg.Text = text
		}
		if hasUI {
			msg.UI = ui
		}
		if idx == 0 {
			it.Question, it.UI = msg.Text, cloneRaw(msg.UI)
		}
		updated = *it
		return nil
	})
	if err != nil {
		return Item{}, err
	}
	return updated, nil
}

// editableMessage is the index of the latest agent message by sent, or -1.
func editableMessage(it *Item, by string) int {
	for i := len(it.Messages) - 1; i >= 0; i-- {
		m := it.Messages[i]
		if m.Author == Human || m.Author == "system" || m.Author == "" {
			continue
		}
		if by == "" || m.By == by || (m.By == "" && strings.EqualFold(m.Author, by)) {
			return i
		}
	}
	return -1
}
