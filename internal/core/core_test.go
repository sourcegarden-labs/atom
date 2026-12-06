package core

import (
	"strings"
	"testing"
)

func newTasks(t *testing.T, rounds int) map[string]*Task {
	t.Helper()
	ts := map[string]*Task{}
	must(t, Apply(ts, Event{Task: "A-1", Kind: "created", Role: Admin, MaxRounds: rounds, AcceptanceSHA: "x"}))
	must(t, Apply(ts, Event{Task: "A-1", Kind: "pulled", Role: Worker}))
	return ts
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fail(name string) []Verdict { return []Verdict{{Guard: name, Pass: false, Reason: "nope"}} }
func ok() []Verdict              { return []Verdict{{Guard: "g", Pass: true}} }

func TestWorkerCannotSignOrJudge(t *testing.T) {
	ts := newTasks(t, 2)
	must(t, Apply(ts, Event{Task: "A-1", Kind: "submitted", Role: Worker, Version: "v"}))
	if err := Apply(ts, Event{Task: "A-1", Kind: "judged", Role: Worker, Verdicts: ok()}); err == nil {
		t.Fatal("a worker recorded its own verdict")
	}
	must(t, Apply(ts, Event{Task: "A-1", Kind: "judged", Role: System, Verdicts: ok()}))
	if err := Apply(ts, Event{Task: "A-1", Kind: "signed", Role: Worker}); err == nil {
		t.Fatal("a worker signed its own work")
	}
	must(t, Apply(ts, Event{Task: "A-1", Kind: "signed", Role: Admin}))
	if ts["A-1"].State != Approved {
		t.Fatalf("state %s", ts["A-1"].State)
	}
}

func TestNoTaskWithoutAcceptance(t *testing.T) {
	if err := Apply(map[string]*Task{}, Event{Task: "A-1", Kind: "created", Role: Admin, MaxRounds: 2}); err == nil {
		t.Fatal("created a task without frozen acceptance")
	}
}

func TestPassingGuardsNeverMeanDone(t *testing.T) {
	ts := newTasks(t, 2)
	must(t, Apply(ts, Event{Task: "A-1", Kind: "submitted", Role: Worker, Version: "v"}))
	must(t, Apply(ts, Event{Task: "A-1", Kind: "judged", Role: System, Verdicts: ok()}))
	if ts["A-1"].State != AwaitingSignoff {
		t.Fatalf("guards passing must lead to awaiting_signoff, got %s", ts["A-1"].State)
	}
}

func TestBudgetEndsInStuckNeverDone(t *testing.T) {
	ts := newTasks(t, 2)
	for round := 1; round <= 2; round++ {
		must(t, Apply(ts, Event{Task: "A-1", Kind: "submitted", Role: Worker, Version: "v"}))
		must(t, Apply(ts, Event{Task: "A-1", Kind: "judged", Role: System, Verdicts: fail("tests")}))
	}
	if s := ts["A-1"].State; s != Stuck {
		t.Fatalf("after budget expected stuck, got %s", s)
	}
	if err := Apply(ts, Event{Task: "A-1", Kind: "submitted", Role: Worker, Version: "v"}); err == nil {
		t.Fatal("submitted after budget was exhausted")
	}
	must(t, Apply(ts, Event{Task: "A-1", Kind: "rejected", Role: Admin, Reason: "try X"}))
	if ts["A-1"].State != Rework || ts["A-1"].Round != 0 || !strings.Contains(ts["A-1"].Reason, "try X") {
		t.Fatalf("human reject should give fresh budget: %+v", ts["A-1"])
	}
}

func TestObjectionIsReviewedNeverSelfResolved(t *testing.T) {
	ts := newTasks(t, 3)
	must(t, Apply(ts, Event{Task: "A-1", Kind: "objected", Role: Worker, Reason: "test contradicts spec", Contested: []string{"visible-tests"}}))
	if ts["A-1"].State != UnderReview {
		t.Fatalf("objection must go to review, got %s", ts["A-1"].State)
	}
	up := &Review{Decision: "upheld", Contested: []string{"visible-tests"}}
	if err := Apply(ts, Event{Task: "A-1", Kind: "reviewed", Role: Worker, Review: up}); err == nil {
		t.Fatal("a worker reviewed its own objection")
	}
	must(t, Apply(ts, Event{Task: "A-1", Kind: "reviewed", Role: System, Review: up}))
	if ts["A-1"].State != Rework || ts["A-1"].Suspended[0] != "visible-tests" || len(ts["A-1"].Reviews) != 1 {
		t.Fatalf("upheld objection: %+v", ts["A-1"])
	}
}

func TestOverruledObjectionCostsARound(t *testing.T) {
	ts := newTasks(t, 1)
	must(t, Apply(ts, Event{Task: "A-1", Kind: "objected", Role: Worker, Contested: []string{"x"}}))
	must(t, Apply(ts, Event{Task: "A-1", Kind: "reviewed", Role: System, Review: &Review{Decision: "overruled", Why: "no contradiction"}}))
	if ts["A-1"].State != Stuck {
		t.Fatalf("objecting must not be a free way out of the budget, got %s", ts["A-1"].State)
	}
}

func TestEscalatedObjectionGoesToHumanWhoMayUphold(t *testing.T) {
	ts := newTasks(t, 3)
	must(t, Apply(ts, Event{Task: "A-1", Kind: "objected", Role: Worker, Contested: []string{"x"}}))
	must(t, Apply(ts, Event{Task: "A-1", Kind: "reviewed", Role: System, Review: &Review{Decision: "escalated", Why: "money"}}))
	if ts["A-1"].State != Stuck {
		t.Fatalf("escalated must be stuck, got %s", ts["A-1"].State)
	}
	must(t, Apply(ts, Event{Task: "A-1", Kind: "reviewed", Role: Admin, Review: &Review{Decision: "upheld", Mode: "human", Contested: []string{"x"}}}))
	if ts["A-1"].State != Rework {
		t.Fatalf("human uphold should reopen, got %s", ts["A-1"].State)
	}
}

func TestEmptyJudgementRejected(t *testing.T) {
	ts := newTasks(t, 2)
	must(t, Apply(ts, Event{Task: "A-1", Kind: "submitted", Role: Worker, Version: "v"}))
	if err := Apply(ts, Event{Task: "A-1", Kind: "judged", Role: System}); err == nil {
		t.Fatal("a judgement without verdicts was accepted")
	}
}

func TestStoppingAWorker(t *testing.T) {
	ts := newTasks(t, 2)
	if err := Apply(ts, Event{Task: "A-1", Kind: "worker_stopped", Role: Admin}); err == nil {
		t.Fatal("stopped a worker nobody started")
	}
	must(t, Apply(ts, Event{Task: "A-1", Kind: "worker_started", Role: Admin}))
	if err := Apply(ts, Event{Task: "A-1", Kind: "worker_stopped", Role: Worker}); err == nil {
		t.Fatal("a worker stopped a session")
	}
	// replaced while working: the task needs a worker again
	must(t, Apply(ts, Event{Task: "A-1", Kind: "worker_stopped", Role: Admin}))
	if ts["A-1"].WorkerLive || !ts["A-1"].NeedsWorker {
		t.Fatalf("after stop while working: live=%v needs=%v", ts["A-1"].WorkerLive, ts["A-1"].NeedsWorker)
	}
	// finished: stopping is bookkeeping, it neither asks for a worker nor counts as a change
	must(t, Apply(ts, Event{Task: "A-1", Kind: "worker_started", Role: Admin}))
	must(t, Apply(ts, Event{Task: "A-1", Kind: "submitted", Role: Worker, Version: "v"}))
	must(t, Apply(ts, Event{Task: "A-1", Kind: "judged", Role: System, Verdicts: ok()}))
	before := ts["A-1"].Updated
	must(t, Apply(ts, Event{Task: "A-1", Kind: "worker_stopped", Role: Admin, Time: before.Add(1e9)}))
	if ts["A-1"].NeedsWorker || ts["A-1"].State != AwaitingSignoff || !ts["A-1"].Updated.Equal(before) {
		t.Fatalf("stop after the gate passed changed the task: %+v", ts["A-1"])
	}
}

func TestGivingUpNeedsAStoppedSessionAndEndsInStuck(t *testing.T) {
	ts := newTasks(t, 2)
	must(t, Apply(ts, Event{Task: "A-1", Kind: "worker_started", Role: Admin}))
	must(t, Apply(ts, Event{Task: "A-1", Kind: "worker_started", Role: Admin}))
	if ts["A-1"].StartsSinceProgress != 2 {
		t.Fatalf("starts since progress: %d", ts["A-1"].StartsSinceProgress)
	}
	if err := Apply(ts, Event{Task: "A-1", Kind: "gave_up", Role: Admin, Reason: "x"}); err == nil {
		t.Fatal("gave up while a session is live")
	}
	must(t, Apply(ts, Event{Task: "A-1", Kind: "worker_stopped", Role: Admin}))
	if err := Apply(ts, Event{Task: "A-1", Kind: "gave_up", Role: Worker, Reason: "x"}); err == nil {
		t.Fatal("a worker gave up a task")
	}
	must(t, Apply(ts, Event{Task: "A-1", Kind: "gave_up", Role: Admin, Reason: "2 sessions"}))
	if ts["A-1"].State != Stuck || ts["A-1"].NeedsWorker {
		t.Fatalf("after giving up: %s needs=%v", ts["A-1"].State, ts["A-1"].NeedsWorker)
	}
	// a human tries again: fresh count
	must(t, Apply(ts, Event{Task: "A-1", Kind: "rejected", Role: Admin, Reason: "trust the folder first"}))
	if ts["A-1"].StartsSinceProgress != 0 || !ts["A-1"].NeedsWorker {
		t.Fatalf("after reject: starts=%d needs=%v", ts["A-1"].StartsSinceProgress, ts["A-1"].NeedsWorker)
	}
}

func TestASubmissionCountsAsProgress(t *testing.T) {
	ts := newTasks(t, 3)
	must(t, Apply(ts, Event{Task: "A-1", Kind: "worker_started", Role: Admin}))
	must(t, Apply(ts, Event{Task: "A-1", Kind: "submitted", Role: Worker, Version: "v"}))
	if ts["A-1"].StartsSinceProgress != 0 {
		t.Fatal("a submission did not reset the count")
	}
}

func TestBlockedAndRetried(t *testing.T) {
	ts := newTasks(t, 3)
	must(t, Apply(ts, Event{Task: "A-1", Kind: "worker_started", Role: Admin}))
	must(t, Apply(ts, Event{Task: "A-1", Kind: "worker_stopped", Role: Admin}))
	must(t, Apply(ts, Event{Task: "A-1", Kind: "gave_up", Role: Admin, Reason: "blocked: folder not trusted"}))
	if ts["A-1"].State != Stuck || ts["A-1"].Reason != "blocked: folder not trusted" {
		t.Fatalf("blocked: %s %q", ts["A-1"].State, ts["A-1"].Reason)
	}
	if err := Apply(ts, Event{Task: "A-1", Kind: "retried", Role: Worker}); err == nil {
		t.Fatal("a worker retried")
	}
	must(t, Apply(ts, Event{Task: "A-1", Kind: "retried", Role: Admin}))
	if x := ts["A-1"]; x.State != Open || !x.NeedsWorker || x.StartsSinceProgress != 0 || x.Rejections != 0 {
		t.Fatalf("after retry: %+v", x)
	}
	// stuck for a decision about the work: retry is refused, a human must sign, uphold or reject
	ts2 := newTasks(t, 1)
	must(t, Apply(ts2, Event{Task: "A-1", Kind: "submitted", Role: Worker, Version: "v"}))
	must(t, Apply(ts2, Event{Task: "A-1", Kind: "judged", Role: System, Verdicts: []Verdict{{Guard: "g", Pass: false, Reason: "r"}}}))
	if ts2["A-1"].State != Stuck {
		t.Fatalf("want stuck, got %s", ts2["A-1"].State)
	}
	if err := Apply(ts2, Event{Task: "A-1", Kind: "retried", Role: Admin}); err == nil {
		t.Fatal("retried a task stuck on its verdicts")
	}
}
