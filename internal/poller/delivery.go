package poller

import (
	"context"
	"fmt"

	"github.com/tiennm99/openai-status-bot/internal/mongostore"
	"github.com/tiennm99/openai-status-bot/internal/telegram"
)

type deliveryError struct {
	count int
	first error
}

func (e *deliveryError) Error() string {
	if e.count == 1 {
		return fmt.Sprintf("telegram delivery failed for 1 subscriber send: %v", e.first)
	}
	return fmt.Sprintf("telegram delivery failed for %d subscriber sends; first error: %v", e.count, e.first)
}

func (e *deliveryError) Unwrap() error {
	return e.first
}

func (e *deliveryError) add(err error) {
	if err == nil {
		return
	}
	if e.count == 0 {
		e.first = err
	}
	e.count++
}

func (e *deliveryError) addAll(other *deliveryError) {
	if other == nil || other.count == 0 {
		return
	}
	if e.count == 0 {
		e.first = other.first
	}
	e.count += other.count
}

// notifySubscribers sends each subscriber one message covering every event in
// the batch it accepts and has not yet received, splitting only when the text
// would exceed Telegram's message limit. The result maps a batch index to that
// event's delivery failures; an index with no entry fully delivered.
func (r *Runner) notifySubscribers(ctx context.Context, batch []notificationEvent, subscribers []mongostore.Subscriber, removed, failed map[string]bool) (map[int]*deliveryError, error) {
	delivered := make([]map[string]bool, len(batch))
	for i, event := range batch {
		if event.deliveryKey == "" {
			continue
		}
		var err error
		delivered[i], err = r.store.DeliveredSubscribers(ctx, event.deliveryKey)
		if err != nil {
			return nil, err
		}
	}

	failures := map[int]*deliveryError{}
	addFailure := func(indexes []int, err error) {
		for _, i := range indexes {
			if failures[i] == nil {
				failures[i] = &deliveryError{}
			}
			failures[i].add(err)
		}
	}

	for _, subscriber := range subscribers {
		subscriberKey := subscriber.Key()
		if removed[subscriberKey] {
			continue
		}
		pending := make([]int, 0, len(batch))
		for i, event := range batch {
			if subscriber.Accepts(event.eventType, event.componentID, event.componentName) && !delivered[i][subscriberKey] {
				pending = append(pending, i)
			}
		}
		if len(pending) == 0 {
			continue
		}
		if failed[subscriberKey] {
			// This subscriber already hit a retryable failure earlier in the
			// poll. Skip it to avoid hammering, but record these events as
			// incomplete so their checkpoints are deferred and they retry next
			// poll instead of being marked delivered to a subscriber that never
			// got them.
			addFailure(pending, fmt.Errorf("deferred %s after earlier failure", subscriberKey))
			continue
		}
		chunks := messageChunks(batch, pending)
		for n, chunk := range chunks {
			if err := r.notifier.SendMessage(ctx, subscriber, batchText(batch, chunk)); err != nil {
				if telegram.IsTerminalSendError(err) {
					if removeErr := r.store.RemoveSubscriber(ctx, subscriber); removeErr != nil {
						return nil, removeErr
					}
					removed[subscriberKey] = true
					r.logger.Info("removed unreachable telegram subscriber", "subscriber", subscriberKey, "error", err)
					break
				}
				r.logger.Warn("send telegram message", "subscriber", subscriberKey, "error", err)
				failed[subscriberKey] = true
				for _, unsent := range chunks[n:] {
					addFailure(unsent, fmt.Errorf("send to %s: %w", subscriberKey, err))
				}
				break
			}
			for _, i := range chunk {
				if batch[i].deliveryKey == "" {
					continue
				}
				if err := r.store.MarkDelivered(ctx, batch[i].deliveryKey, subscriberKey); err != nil {
					r.logger.Warn("mark telegram delivery", "subscriber", subscriberKey, "event", batch[i].deliveryKey, "error", err)
				}
			}
		}
	}
	return failures, nil
}

// maxMessageLength stays under Telegram's 4096-character text limit with room
// for HTML entities that Telegram strips before counting.
const maxMessageLength = 3500

// messageChunks splits the pending batch indexes into as few messages as fit
// maxMessageLength, keeping their order.
func messageChunks(batch []notificationEvent, pending []int) [][]int {
	chunks := make([][]int, 0, 1)
	current := make([]int, 0, len(pending))
	for _, i := range pending {
		candidate := append(append([]int{}, current...), i)
		if len(current) > 0 && len(batchText(batch, candidate)) > maxMessageLength {
			chunks = append(chunks, current)
			candidate = []int{i}
		}
		current = candidate
	}
	return append(chunks, current)
}

// batchText renders the selected events as one message. A lone event keeps
// its own text; several component changes share a combined summary.
func batchText(batch []notificationEvent, indexes []int) string {
	if len(indexes) == 1 {
		return batch[indexes[0]].text
	}
	changes := make([]ComponentChange, 0, len(indexes))
	for _, i := range indexes {
		changes = append(changes, *batch[i].change)
	}
	return FormatComponentChanges(changes)
}
