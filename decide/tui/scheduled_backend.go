package tui

import (
	"fmt"
	"time"

	"github.com/chorong-sh/chorong/decide"
)

func (b *LocalBackend) scheduleMessage(message decide.ScheduledMessage, route string) (decide.ScheduledMessage, error) {
	led, err := b.ledger()
	if err != nil {
		return decide.ScheduledMessage{}, err
	}
	if message.Thread != "" {
		item, err := led.Get(message.Thread)
		if err != nil {
			return decide.ScheduledMessage{}, fmt.Errorf("look up scheduled reply: %w", err)
		}
		if !item.CanScheduleReply() {
			return decide.ScheduledMessage{}, fmt.Errorf("only plain thread replies can be scheduled")
		}
		if route != "" {
			if err := decide.CheckRoute(route); err != nil {
				return decide.ScheduledMessage{}, fmt.Errorf("schedule reply: %w", err)
			}
		}
		if (route == decide.RouteWorker || route == decide.RouteBoth) && !item.HasOtherWorker() {
			return decide.ScheduledMessage{}, fmt.Errorf("the thread no longer has a separate worker")
		}
		cfg, err := decide.LoadConfig()
		if err != nil {
			return decide.ScheduledMessage{}, fmt.Errorf("load decide config: %w", err)
		}
		message.Targets = decide.ReplyTargets(&item, cfg, route)
	}
	return led.ScheduleMessage(message) //nolint:wrapcheck // storage reports the error
}

func (b *LocalBackend) dispatchScheduled(message decide.ScheduledMessage) (decide.ScheduledDispatchResult, error) {
	if message.Thread == "" {
		item, err := b.sendAttachAt(message.Forward, Target{Name: message.Recipient, Pane: message.Pane}, message.Text, time.Time{}, nil)
		result := decide.ScheduledDispatchResult{Status: decide.ScheduledRecorded, Thread: item.ID}
		if len(item.Messages) > 0 {
			result.MessageAt = item.Messages[0].Time
		}
		for _, delivery := range item.Delivery {
			result.Status = scheduledDeliveryStatus(result.Status, delivery)
		}
		return result, err
	}
	item, err := b.with(func(led *decide.Ledger) (decide.Item, error) {
		return led.ComposeScheduledReply(message.Thread, message.Text) //nolint:wrapcheck // ledger names the error
	})
	if err != nil {
		return decide.ScheduledDispatchResult{Thread: message.Thread}, err
	}
	_, status, err := b.deliverReply(item, decide.Config{}, message.Targets, message.Text)
	return decide.ScheduledDispatchResult{
		Status: status, Thread: item.ID, MessageAt: item.Messages[len(item.Messages)-1].Time,
	}, err
}

func scheduledDeliveryStatus(status string, delivery decide.Delivery) string {
	switch delivery.State() {
	case decide.OutcomeWaiting:
		return decide.ScheduledQueued
	case decide.OutcomeDelivered:
		if status != decide.ScheduledQueued {
			return decide.ScheduledDelivered
		}
	}
	return status
}
