package stats

import (
	"strings"
	"testing"

	"github.com/sourcegarden-labs/atom/internal/core"
)

func ev(task, kind string, f ...func(*core.Event)) core.Event {
	e := core.Event{Task: task, Kind: kind}
	for _, g := range f {
		g(&e)
	}
	return e
}

func typ(t string) func(*core.Event)    { return func(e *core.Event) { e.Type = t } }
func reason(r string) func(*core.Event) { return func(e *core.Event) { e.Reason = r } }
func pass(ok bool) func(*core.Event) {
	return func(e *core.Event) { e.Verdicts = []core.Verdict{{Guard: "g", Pass: ok}} }
}
func auto(e *core.Event)                     { e.Signoff = "auto" }
func review(r core.Review) func(*core.Event) { return func(e *core.Event) { e.Review = &r } }

func TestStats(t *testing.T) {
	events := []core.Event{
		// A: auto-approved in round 1
		ev("A", "created", typ("utility")), ev("A", "judged", pass(true), auto),
		// B: fails once, then passes, drawn as a sample, a human rejects it (deviation), then signs
		ev("B", "created", typ("utility")), ev("B", "judged", pass(false)),
		ev("B", "judged", pass(true), reason("sign-off: human (sample, 20% of automatic approvals)")),
		ev("B", "rejected"),
		ev("B", "judged", pass(true), reason("sign-off: human (a human rejected an earlier round)")),
		ev("B", "signed"),
		// C: money, objection escalated, judge alone would uphold, the human upholds too; waits for sign-off
		ev("C", "created", typ("code")), ev("C", "objected"),
		ev("C", "reviewed", review(core.Review{Decision: "escalated", Mode: "live", Why: "x — judge alone would: upheld (y)"})),
		ev("C", "reviewed", review(core.Review{Decision: "upheld", Mode: "human"})),
		ev("C", "judged", pass(true), reason("sign-off: human (policy of this type)")),
		// D: runner gave up
		ev("D", "created", typ("code")), ev("D", "gave_up"),
		// E: escalated, judge would uphold, the human keeps the check (rejects): disagreement
		ev("E", "created", typ("code")), ev("E", "objected"),
		ev("E", "reviewed", review(core.Review{Decision: "escalated", Mode: "live", JudgeWould: "upheld"})),
		ev("E", "rejected"),
	}
	got := map[string]*Type{}
	for _, s := range Compute(events) {
		got[s.Name] = s
	}
	u, c := got["utility"], got["code"]
	if u.Tasks != 2 || u.Done != 2 || u.SignedByGate != 1 || u.SignedByHuman != 1 {
		t.Fatalf("utility counts: %+v", u)
	}
	if u.FirstPass != 1 || u.JudgedToApp != 1+3 {
		t.Fatalf("first pass / judgements: %+v", u)
	}
	if u.Samples != 1 || u.SamplesRejected != 1 || u.SamplesSigned != 0 {
		t.Fatalf("a rejected sample is the deviation: %+v", u)
	}
	if u.HumanBecause["sample"] != 1 || u.HumanBecause["rejected before"] != 1 {
		t.Fatalf("reasons: %v", u.HumanBecause)
	}
	if c.Tasks != 3 || c.Human != 2 || c.Open != 1 || c.GaveUp != 1 || c.Rejections != 1 {
		t.Fatalf("code counts: %+v", c)
	}
	if c.Objections != 2 || c.Escalated != 2 || c.HumanDecided != 2 || c.JudgeAgreed != 1 {
		t.Fatalf("judge vs human: %+v", c)
	}
	out := Print(Compute(events))
	for _, want := range []string{"deviation 1 of 1 = 100%", "agreed on 1 of 2 = 50%", "gate 1, human 1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("report misses %q:\n%s", want, out)
		}
	}
}
