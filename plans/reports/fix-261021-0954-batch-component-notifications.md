# Batch component status notifications

Date: 2026-10-21

## Outcome

All component status changes detected in one poll now reach each subscriber as
one Telegram message, grouped by status transition. Incident updates still send
one message each.

## Cause

`collectComponentEvents` creates one notification event per changed component,
and `notifySubscribers` sent one message per event. When OpenAI recovers many
components at once (five on 2026-10-21 09:48), subscribers got five identical
looking messages.

## Research notes

- The live summary feed (`status.openai.com/api/v2/summary.json`) listed 25
  components on 2026-10-21, so a full batch is roughly 2 KB and fits one
  message. Telegram caps message text at 4096 characters, so batches split at
  3500 bytes as a safeguard.
- Statuspage does not link component status changes to incidents in the
  summary feed, so "related" changes cannot be matched to a specific incident
  reliably. Changes from the same poll are the practical grouping unit.

## Options considered

| Option | Depends on | Fails first when |
| --- | --- | --- |
| Batch all component changes per poll (chosen) | Related changes land in the same poll | A recovery straddles two polls, which sends two messages instead of five |
| Debounce across polls | Extra pending state and a wait window | Adds alert latency and more checkpoint logic |
| Group by incident | Incident-to-component mapping | The summary feed does not expose it |

## Delivery guarantees kept

- Each component keeps its own delivery key and checkpoints. A failed send
  defers every event in that message, and a retry sends only the events the
  subscriber has not received yet.
- Component filters still apply per subscriber. A filtered subscriber gets only
  the matching components, and a single change keeps the original format.

## Verification

`go test ./...` and `go vet ./...` pass, including new tests for batching,
per-subscriber filtering, chunk splitting, and transition grouping.
