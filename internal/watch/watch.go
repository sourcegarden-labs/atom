// Package watch decides which task changes a human has to hear about. `atom wait` blocks until
// there is one, prints it and exits, so an agent session can run it in the background and is woken
// when it ends, without polling and without blocking its main thread.
package watch

import (
	"fmt"
	"sort"

	"github.com/sourcegarden-labs/atom/internal/core"
)

// Item is one thing to report.
type Item struct {
	Task core.Task
	What string // awaiting_signoff | stuck | auto_approved | delivered | delivery_failed
	Key  string // id|what|updated: the same key is reported only once
}

// Notable returns what about t a human should hear, or "".
func Notable(t core.Task) string {
	switch t.State {
	case core.AwaitingSignoff:
		return "awaiting_signoff"
	case core.Stuck:
		return "stuck"
	case core.Approved:
		if t.Delivery == nil {
			if t.WorkerLive {
				return "" // delivery follows when the builder's session closes: report that once
			}
			if t.SignedBy == "gate" {
				return "auto_approved" // no exporter configured: still worth knowing
			}
			return ""
		}
		if t.Delivery.OK {
			return "delivered"
		}
		return "delivery_failed"
	}
	return ""
}

// New returns the items not in seen, sorted by task id.
func New(tasks []core.Task, seen map[string]bool) []Item {
	var out []Item
	for _, t := range tasks {
		what := Notable(t)
		if what == "" {
			continue
		}
		key := fmt.Sprintf("%s|%s|%s", t.ID, what, t.Updated.Format("2006-01-02T15:04:05.000000000Z07:00"))
		if !seen[key] {
			out = append(out, Item{Task: t, What: what, Key: key})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Task.ID < out[j].Task.ID })
	return out
}

// Line is the one-line report for an item.
func Line(it Item) string {
	t := it.Task
	switch it.What {
	case "awaiting_signoff":
		return fmt.Sprintf("%s awaiting_signoff (round %d/%d) %q: gate passed, needs the human's sign-off. Details: atom show %s", t.ID, t.Round, t.MaxRounds, t.Title, t.ID)
	case "stuck":
		return fmt.Sprintf("%s stuck (round %d/%d) %q: %s. Details: atom show %s", t.ID, t.Round, t.MaxRounds, t.Title, t.Reason, t.ID)
	case "auto_approved":
		return fmt.Sprintf("%s approved by the gate %q: %s", t.ID, t.Title, t.Reason)
	case "delivered":
		return fmt.Sprintf("%s delivered %q (signed by %s): %s", t.ID, t.Title, t.SignedBy, t.Delivery.Detail)
	default:
		return fmt.Sprintf("%s delivery failed %q: %s. Retry: atom deliver %s", t.ID, t.Title, t.Delivery.Detail, t.ID)
	}
}
