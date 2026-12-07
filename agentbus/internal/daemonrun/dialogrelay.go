package daemonrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/dialogrelay"
	"github.com/chorong-sh/chorong/decide"
)

// The topics on an item the dialog relay files. They are how a restarted
// daemon finds its own items and the dialog each one is for.
const (
	relayTopic            = "agentbus-dialog"
	relayPaneTopic        = "pane:"
	relayFingerprintTopic = "dialog-fp:"
)

// relayDecider is the dialog relay's Decider over the decide command. Show
// and Done are the ask gate's.
type relayDecider struct{ decideGate }

// dialogRelayDecider is the dialog relay's Decider, or nil when decide is
// not installed.
func dialogRelayDecider(lookPath func(string) (string, error), output func(ctx context.Context, argv []string) ([]byte, error)) dialogrelay.Decider {
	path, err := lookPath("decide")
	if err != nil {
		return nil
	}
	return relayDecider{decideGate{decide: path, output: output}}
}

// Ask files a request the owner pane does not get: the pull target keeps
// decide from typing the answer into the pane that is stuck. The relay
// reads the answer itself. The question is a short note that passes
// decide's inbox shape checks; the dialog is the verbatim block, which has
// none.
func (d relayDecider) Ask(ctx context.Context, a dialogrelay.Ask) (string, error) {
	args := []string{
		"ask", "--class", "request", "--owner", a.Owner, "--kind", "relay",
		"--notify-pane", "pull", "--options-only",
		"--topic", relayTopic, "--topic", relayPaneTopic + a.Handle, "--topic", relayFingerprintTopic + a.Fingerprint,
	}
	for _, o := range a.Options {
		args = append(args, "--option", o.Key+":"+o.Label)
	}
	if a.Verbatim != "" {
		args = append(args, "--verbatim", a.Verbatim)
	}
	args = append(args, "--json", a.Question)
	var it decide.Item
	if err := d.run(ctx, &it, args...); err != nil {
		return "", err
	}
	if it.ID == "" {
		return "", errors.New("decide ask printed no id")
	}
	return it.ID, nil
}

// Reply writes text into the item's thread.
func (d relayDecider) Reply(ctx context.Context, id, text string) error {
	var it decide.Item
	return d.run(ctx, &it, "reply", "--json", id, text)
}

// Filed lists the relay's items that are open, or answered and not yet
// closed: an answer the relay has not typed yet must survive a restart. A
// snoozed item is in neither list, so it has its own.
func (d relayDecider) Filed(ctx context.Context) ([]dialogrelay.Filed, error) {
	var out []dialogrelay.Filed
	for _, args := range [][]string{
		{"--state", decide.StateOpen},
		{"--state", decide.StateAnswered},
		{"--snoozed"},
	} {
		items, err := d.list(ctx, args...)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			if f, ok := filedFrom(it); ok {
				out = append(out, f)
			}
		}
	}
	return out, nil
}

func (d relayDecider) list(ctx context.Context, args ...string) ([]decide.Item, error) {
	ctx, cancel := context.WithTimeout(ctx, decideTimeout)
	defer cancel()
	out, err := d.output(ctx, append([]string{d.decide, "list"}, append(args, "--json")...))
	if err != nil {
		return nil, err
	}
	var items []decide.Item
	if err := json.Unmarshal(out, &items); err != nil {
		return nil, fmt.Errorf("decide list: parse output: %w", err)
	}
	return items, nil
}

// filedFrom reads the pane and the dialog fingerprint off an item the
// relay filed.
func filedFrom(it decide.Item) (dialogrelay.Filed, bool) {
	f := dialogrelay.Filed{ID: it.ID}
	mine := false
	for _, topic := range decide.ItemTopics(&it) {
		switch {
		case topic == relayTopic:
			mine = true
		case strings.HasPrefix(topic, relayPaneTopic):
			f.Handle = strings.TrimPrefix(topic, relayPaneTopic)
		case strings.HasPrefix(topic, relayFingerprintTopic):
			f.Fingerprint = strings.TrimPrefix(topic, relayFingerprintTopic)
		}
	}
	return f, mine && f.Handle != "" && f.Fingerprint != ""
}

// dialogRelaySettings is the decider and the wait of the dialog relay. The
// relay is off, and the decider nil, with dialog_relay_after = "0s" and
// without decide on PATH.
func dialogRelaySettings(cfg config.Config, lookPath func(string) (string, error), output func(ctx context.Context, argv []string) ([]byte, error)) (dialogrelay.Decider, time.Duration) {
	after := daemon.DefaultDialogRelayAfter
	if cfg.DialogRelayAfter != nil {
		after = *cfg.DialogRelayAfter
	}
	if after <= 0 {
		return nil, 0
	}
	d := dialogRelayDecider(lookPath, output)
	if d == nil {
		return nil, 0
	}
	return d, after
}
