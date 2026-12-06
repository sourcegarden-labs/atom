package daemon

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/sourcegarden-labs/atom/internal/core"
)

// spoolCall runs the worker side while the gate answers, as the daemon's loop would.
func (f *fixture) spoolCall(req Request) Response {
	f.t.Helper()
	done := make(chan Response)
	go func() {
		r, err := SpoolCall(f.work, req, 30*time.Second)
		if err != nil {
			r = Response{Error: "client: " + err.Error()}
		}
		done <- r
	}()
	for {
		select {
		case r := <-done:
			return r
		case <-time.After(50 * time.Millisecond):
			f.d.spoolOnce()
		}
	}
}

func TestSpoolSubmitsForItsOwnTaskOnly(t *testing.T) {
	f := setup(t, codeType)
	write(t, f.work+"/impl.txt", "fair\n")
	r := f.spoolCall(Request{Cmd: "submit", Args: map[string]string{"id": "A-0001"}})
	var task core.Task
	json.Unmarshal(r.Data, &task)
	if !r.OK || task.State != core.AwaitingSignoff {
		t.Fatalf("submit through the spool: %+v", r)
	}
	// another task's id from this directory: refused
	if r := f.spoolCall(Request{Cmd: "show", Args: map[string]string{"id": "A-0002"}}); r.OK || !strings.Contains(r.Error, "belongs to A-0001") {
		t.Fatalf("foreign task: %+v", r)
	}
	// admin commands: refused, whatever the id
	for _, cmd := range []string{"sign", "uphold", "reject", "new", "retry"} {
		if r := f.spoolCall(Request{Cmd: cmd, Args: map[string]string{"id": "A-0001"}}); r.OK || !strings.Contains(r.Error, "admin") {
			t.Fatalf("%s through the spool: %+v", cmd, r)
		}
	}
	// list shows only the own task
	r = f.spoolCall(Request{Cmd: "list"})
	var ts []core.Task
	json.Unmarshal(r.Data, &ts)
	if !r.OK || len(ts) != 1 || ts[0].ID != "A-0001" {
		t.Fatalf("list: %+v", r)
	}
}

func TestSpoolWithoutGateFailsFast(t *testing.T) {
	work := t.TempDir()
	start := time.Now()
	if _, err := SpoolCall(work, Request{Cmd: "show"}, 40*time.Second); err == nil || !strings.Contains(err.Error(), "did not pick up") {
		t.Fatalf("want a pickup error, got %v", err)
	}
	if time.Since(start) > 20*time.Second {
		t.Fatal("waited too long")
	}
}
