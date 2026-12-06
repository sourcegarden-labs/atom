package runner

import (
	"testing"
	"time"

	"github.com/sourcegarden-labs/atom/internal/core"
)

var now = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func task(id string, s core.State, needs bool, ago time.Duration) core.Task {
	return core.Task{ID: id, State: s, NeedsWorker: needs, Updated: now.Add(-ago)}
}

func ids(as []Action) (out []string) {
	for _, a := range as {
		out = append(out, a.Task.ID)
	}
	return
}

func TestNewAndSentBackTasksGetAWorker(t *testing.T) {
	got := ids(Decide([]core.Task{
		task("new", core.Open, true, 0),
		task("rejected", core.Rework, true, time.Minute),
	}, nil, now, Config{MaxConcurrent: 5}))
	if len(got) != 2 {
		t.Fatalf("got %v", got)
	}
}

func TestOwnReworkIsLeftToTheLiveWorker(t *testing.T) {
	got := Decide([]core.Task{task("busy", core.Rework, false, time.Minute)}, nil, now, Config{MaxConcurrent: 5})
	if len(got) != 0 {
		t.Fatalf("started a second session next to a live worker: %v", ids(got))
	}
}

func TestSilentWorkerIsReplaced(t *testing.T) {
	got := ids(Decide([]core.Task{task("gone", core.Working, false, time.Hour)}, nil, now, Config{MaxConcurrent: 5, IdleMinutes: 15}))
	if len(got) != 1 {
		t.Fatalf("a silent worker should be replaced: %v", got)
	}
}

func TestConcurrencyLimitCountsLiveWorkers(t *testing.T) {
	got := ids(Decide([]core.Task{
		task("live", core.Working, false, time.Minute),
		task("a", core.Open, true, 0),
		task("b", core.Open, true, 0),
	}, nil, now, Config{MaxConcurrent: 2}))
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("limit 2 with one live worker: want [a], got %v", got)
	}
}

func TestFinishedAndHumanStatesAreLeftAlone(t *testing.T) {
	for _, s := range []core.State{core.AwaitingSignoff, core.Approved, core.Stuck, core.UnderReview} {
		if got := Decide([]core.Task{task("x", s, false, time.Hour)}, nil, now, Config{}); len(got) != 0 {
			t.Fatalf("%s must not get a worker", s)
		}
	}
}

func live(t core.Task) core.Task { t.WorkerLive = true; return t }

func kinds(as []Action) (out []string) {
	for _, a := range as {
		out = append(out, a.Kind+" "+a.Task.ID)
	}
	return
}

func TestFinishedBuilderIsStoppedAfterGrace(t *testing.T) {
	for _, s := range []core.State{core.AwaitingSignoff, core.Approved, core.Stuck} {
		if got := kinds(Decide([]core.Task{live(task("x", s, false, StopGrace))}, nil, now, Config{})); len(got) != 1 || got[0] != "stop x" {
			t.Fatalf("%s: want stop, got %v", s, got)
		}
		if got := Decide([]core.Task{live(task("x", s, false, time.Second))}, nil, now, Config{}); len(got) != 0 {
			t.Fatalf("%s: stopped before the grace period: %v", s, kinds(got))
		}
	}
}

func TestBuilderInOwnReworkKeepsItsSession(t *testing.T) {
	if got := Decide([]core.Task{live(task("x", core.Rework, false, time.Minute))}, nil, now, Config{}); len(got) != 0 {
		t.Fatalf("a builder in its own rework must keep going: %v", kinds(got))
	}
}

func TestReplacementStopsFirstAndNeverRunsTwo(t *testing.T) {
	got := kinds(Decide([]core.Task{live(task("x", core.Rework, true, time.Minute))}, nil, now, Config{MaxConcurrent: 5}))
	if len(got) != 1 || got[0] != "stop x" {
		t.Fatalf("sent back with a live session: want only stop, got %v", got)
	}
	got = kinds(Decide([]core.Task{live(task("x", core.Working, false, time.Hour))}, nil, now, Config{MaxConcurrent: 5, IdleMinutes: 15}))
	if len(got) != 1 || got[0] != "stop x" {
		t.Fatalf("silent live session: want only stop, got %v", got)
	}
	// after worker_stopped the task needs a worker (core sets it) and gets a fresh one
	got = kinds(Decide([]core.Task{task("x", core.Working, true, time.Hour)}, nil, now, Config{MaxConcurrent: 5}))
	if len(got) != 1 || got[0] != "start x" {
		t.Fatalf("after the stop: want start, got %v", got)
	}
}

func TestFinishedSessionsDoNotBlockNewStarts(t *testing.T) {
	got := kinds(Decide([]core.Task{
		live(task("done", core.AwaitingSignoff, false, time.Second)),
		live(task("busy", core.Working, false, time.Minute)),
		task("new", core.Open, true, 0),
	}, nil, now, Config{MaxConcurrent: 2}))
	if len(got) != 1 || got[0] != "start new" {
		t.Fatalf("want start new, got %v", got)
	}
}

func TestGoneSessionIsReplacedAtOnce(t *testing.T) {
	sess := map[string]Session{"x": {Known: true, Gone: true}}
	got := kinds(Decide([]core.Task{live(task("x", core.Working, false, time.Minute))}, sess, now, Config{}))
	if len(got) != 1 || got[0] != "stop x" {
		t.Fatalf("gone session: want stop, got %v", got)
	}
}

func TestActiveSessionIsNotSilentEvenWithoutLedgerEvents(t *testing.T) {
	sess := map[string]Session{"x": {Known: true, LastActive: now.Add(-time.Minute)}}
	if got := Decide([]core.Task{live(task("x", core.Working, false, 2*time.Hour))}, sess, now, Config{IdleMinutes: 15}); len(got) != 0 {
		t.Fatalf("a working session was replaced: %v", kinds(got))
	}
	sess["x"] = Session{Known: true, LastActive: now.Add(-20 * time.Minute)}
	if got := kinds(Decide([]core.Task{live(task("x", core.Working, false, 2*time.Hour))}, sess, now, Config{IdleMinutes: 15})); len(got) != 1 || got[0] != "stop x" {
		t.Fatalf("an idle session (e.g. waiting at a prompt) must be replaced: %v", got)
	}
}

func TestRunnerGivesUpAfterMaxStartsWithoutProgress(t *testing.T) {
	x := task("x", core.Working, true, time.Minute)
	x.StartsSinceProgress = 2
	got := kinds(Decide([]core.Task{x}, nil, now, Config{MaxStarts: 2}))
	if len(got) != 1 || got[0] != "give_up x" {
		t.Fatalf("want give_up, got %v", got)
	}
	x.StartsSinceProgress = 1
	got = kinds(Decide([]core.Task{x}, nil, now, Config{MaxStarts: 2}))
	if len(got) != 1 || got[0] != "start x" {
		t.Fatalf("want a second try, got %v", got)
	}
}

func TestGivingUpIsNotBlockedByTheConcurrencyLimit(t *testing.T) {
	x := task("x", core.Working, true, time.Minute)
	x.StartsSinceProgress = 5
	got := kinds(Decide([]core.Task{live(task("busy", core.Working, false, time.Minute)), x}, nil, now, Config{MaxConcurrent: 1}))
	if len(got) != 1 || got[0] != "give_up x" {
		t.Fatalf("want give_up despite full slots, got %v", got)
	}
}

func TestBlockedSessionIsStoppedAndGivenUpAtOnce(t *testing.T) {
	sess := map[string]Session{"x": {Known: true, Blocked: "folder trust prompt", LastActive: now}}
	got := Decide([]core.Task{live(task("x", core.Working, false, time.Minute))}, sess, now, Config{IdleMinutes: 15})
	if len(got) != 1 || got[0].Kind != "stop" || !got[0].GiveUp || got[0].Why != "blocked: folder trust prompt" {
		t.Fatalf("blocked session: want stop+give up at once, got %+v", got)
	}
	// a finished task is never "blocked": its session just closes after the grace
	if got := Decide([]core.Task{live(task("x", core.AwaitingSignoff, false, time.Minute))}, sess, now, Config{}); len(got) != 1 || got[0].GiveUp {
		t.Fatalf("finished task: %+v", got)
	}
}
