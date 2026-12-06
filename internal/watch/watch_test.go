package watch

import (
	"testing"
	"time"

	"github.com/sourcegarden-labs/atom/internal/core"
)

func TestNewReportsOnce(t *testing.T) {
	now := time.Now()
	tasks := []core.Task{
		{ID: "A-0002", State: core.Working, Updated: now},
		{ID: "A-0001", State: core.AwaitingSignoff, Updated: now},
		{ID: "A-0003", State: core.Approved, Updated: now},
	}
	seen := map[string]bool{}
	items := New(tasks, seen)
	if len(items) != 1 || items[0].Task.ID != "A-0001" {
		t.Fatalf("want only A-0001, got %+v", items)
	}
	seen[items[0].Key] = true
	if got := New(tasks, seen); len(got) != 0 {
		t.Fatalf("reported twice: %+v", got)
	}
	// rejected, reworked, back to sign-off: a new event, reported again
	tasks[1].Updated = now.Add(time.Minute)
	if got := New(tasks, seen); len(got) != 1 {
		t.Fatalf("new sign-off not reported: %+v", got)
	}
	tasks[2].Delivery = &core.Delivery{OK: false, Detail: "commit failed"}
	if got := New(tasks, seen); len(got) != 2 || got[1].What != "delivery_failed" {
		t.Fatalf("failed delivery not reported: %+v", got)
	}
}
