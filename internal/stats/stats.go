// Package stats turns the ledger into the numbers that decide how much the gate may do alone: a result
// type should get automatic sign-off only when they say so, and lose it after an incident.
package stats

import (
	"fmt"
	"sort"
	"strings"

	"github.com/sourcegarden-labs/atom/internal/core"
)

// Type holds the numbers for one result type. Counts are of tasks unless the name says otherwise.
type Type struct {
	Name  string
	Tasks int
	Open  int // not finished: open, working, rework, under review
	Human int // waiting for a human: awaiting_signoff or stuck
	Done  int // approved

	SignedByGate  int // approved by the gate's sign-off policy, no human looked
	SignedByHuman int
	// Why passing results went to a human instead of the gate, counted per judgement.
	HumanBecause map[string]int

	FirstPass   int // approved tasks whose first judgement already passed
	JudgedToApp int // judgements up to approval, summed over approved tasks (average = /Done)

	Rejections int // a human sent a result back
	GaveUp     int // the runner stopped trying: no progress
	DeliveryKO int // delivery attempts that failed

	Samples         int // passing results drawn as a sample for a human
	SamplesSigned   int
	SamplesRejected int // the gate would have approved it, a human did not: the sample deviation

	Objections int // objections raised by builders
	Upheld     int // by the judge
	Overruled  int // by the judge
	Escalated  int // to a human
	// Of the escalations a human decided, how often the judge alone would have decided the same.
	HumanDecided, JudgeAgreed int
}

// Compute reads events in ledger order. Unknown kinds are ignored, so old ledgers still count.
func Compute(events []core.Event) []*Type {
	byType := map[string]*Type{}
	typeOf := map[string]string{}
	state := map[string]core.State{}
	judgements := map[string]int{}
	firstPassed := map[string]bool{}
	sampled := map[string]bool{}     // the current passing result was drawn as a sample
	escalated := map[string]string{} // task -> what the judge alone would have done, while a human decides

	get := func(task string) *Type {
		name := typeOf[task]
		if byType[name] == nil {
			byType[name] = &Type{Name: name, HumanBecause: map[string]int{}}
		}
		return byType[name]
	}
	for _, e := range events {
		if e.Kind == "created" {
			typeOf[e.Task] = e.Type
			get(e.Task).Tasks++
			state[e.Task] = core.Open
			continue
		}
		s := get(e.Task)
		switch e.Kind {
		case "judged":
			judgements[e.Task]++
			pass := len(e.Verdicts) > 0
			for _, v := range e.Verdicts {
				pass = pass && v.Pass
			}
			if judgements[e.Task] == 1 {
				firstPassed[e.Task] = pass
			}
			if !pass {
				continue
			}
			if e.Signoff == "auto" {
				s.SignedByGate++
				state[e.Task] = core.Approved
				s.JudgedToApp += judgements[e.Task]
				if firstPassed[e.Task] {
					s.FirstPass++
				}
				continue
			}
			state[e.Task] = core.AwaitingSignoff
			why := humanBecause(e.Reason)
			s.HumanBecause[why]++
			if why == "sample" {
				s.Samples++
				sampled[e.Task] = true
			}
		case "signed":
			s.SignedByHuman++
			state[e.Task] = core.Approved
			s.JudgedToApp += judgements[e.Task]
			if firstPassed[e.Task] {
				s.FirstPass++
			}
			if sampled[e.Task] {
				s.SamplesSigned++
				delete(sampled, e.Task)
			}
		case "rejected":
			s.Rejections++
			state[e.Task] = core.Rework
			if sampled[e.Task] {
				s.SamplesRejected++
				delete(sampled, e.Task)
			}
			if would, ok := escalated[e.Task]; ok { // the human kept the check: the objection is overruled
				s.HumanDecided++
				if would == "overruled" {
					s.JudgeAgreed++
				}
				delete(escalated, e.Task)
			}
		case "objected":
			s.Objections++
			state[e.Task] = core.UnderReview
		case "reviewed":
			if e.Review == nil {
				continue
			}
			r := e.Review
			if r.Mode == "human" {
				if would, ok := escalated[e.Task]; ok {
					s.HumanDecided++
					if would == r.Decision {
						s.JudgeAgreed++
					}
					delete(escalated, e.Task)
				}
				state[e.Task] = core.Rework
				continue
			}
			switch r.Decision {
			case "upheld":
				s.Upheld++
				state[e.Task] = core.Rework
			case "overruled":
				s.Overruled++
				state[e.Task] = core.Rework
			case "escalated":
				s.Escalated++
				state[e.Task] = core.Stuck
				if would := judgeWould(r); would != "" {
					escalated[e.Task] = would
				}
			}
		case "gave_up":
			s.GaveUp++
			state[e.Task] = core.Stuck
		case "delivered":
			if e.Delivery != nil && !e.Delivery.OK {
				s.DeliveryKO++
			}
		}
	}
	for task, st := range state {
		s := get(task)
		switch st {
		case core.Approved:
			s.Done++
		case core.AwaitingSignoff, core.Stuck:
			s.Human++
		default:
			s.Open++
		}
	}
	out := make([]*Type, 0, len(byType))
	for _, t := range byType {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// humanBecause shortens the gate's routing reason (guard.SignoffRoute) to a key.
func humanBecause(reason string) string {
	switch {
	case strings.Contains(reason, "sample"):
		return "sample"
	case strings.Contains(reason, "above the automatic line"):
		return "impact above the line"
	case strings.Contains(reason, "lifted a check"):
		return "objection lifted a check"
	case strings.Contains(reason, "rejected an earlier round"):
		return "rejected before"
	default:
		return "policy: always a human"
	}
}

// judgeWould reads the judge's own decision; ledgers from before the field have it only in Why.
func judgeWould(r *core.Review) string {
	if r.JudgeWould != "" {
		return r.JudgeWould
	}
	if _, after, ok := strings.Cut(r.Why, "judge alone would: "); ok {
		return strings.Fields(after)[0]
	}
	if strings.HasPrefix(r.Why, "shadow mode, judge would uphold") {
		return "upheld"
	}
	return ""
}

// Print writes the report for humans. Rates come with their counts: 1 of 1 is not 100% evidence.
func Print(ts []*Type) string {
	var b strings.Builder
	if len(ts) == 0 {
		return "no tasks yet\n"
	}
	for _, t := range ts {
		fmt.Fprintf(&b, "%s: %d task(s): %d approved, %d waiting for a human, %d in progress\n", t.Name, t.Tasks, t.Done, t.Human, t.Open)
		if t.Done > 0 {
			fmt.Fprintf(&b, "  sign-off        gate %d, human %d\n", t.SignedByGate, t.SignedByHuman)
			fmt.Fprintf(&b, "  first round     %s passed the gate on the first try; %.1f judgement(s) per approval\n",
				rate(t.FirstPass, t.Done), float64(t.JudgedToApp)/float64(t.Done))
		}
		if len(t.HumanBecause) > 0 {
			keys := make([]string, 0, len(t.HumanBecause))
			for k := range t.HumanBecause {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, len(keys))
			for i, k := range keys {
				parts[i] = fmt.Sprintf("%s %d", k, t.HumanBecause[k])
			}
			fmt.Fprintf(&b, "  to a human      %s\n", strings.Join(parts, ", "))
		}
		if t.Samples > 0 {
			fmt.Fprintf(&b, "  samples         %d drawn, %d signed, %d rejected: deviation %s\n",
				t.Samples, t.SamplesSigned, t.SamplesRejected, rate(t.SamplesRejected, t.SamplesSigned+t.SamplesRejected))
		}
		if t.Objections > 0 {
			fmt.Fprintf(&b, "  objections      %d: judge upheld %d, overruled %d, escalated %d (%s)\n",
				t.Objections, t.Upheld, t.Overruled, t.Escalated, rate(t.Escalated, t.Objections))
		}
		if t.HumanDecided > 0 {
			fmt.Fprintf(&b, "  judge vs human  agreed on %s of escalations a human decided\n", rate(t.JudgeAgreed, t.HumanDecided))
		}
		if t.Rejections+t.GaveUp+t.DeliveryKO > 0 {
			fmt.Fprintf(&b, "  incidents       rejected by a human %d, runner gave up %d, delivery failed %d\n", t.Rejections, t.GaveUp, t.DeliveryKO)
		}
	}
	return b.String()
}

func rate(n, of int) string {
	if of == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%d of %d = %.0f%%", n, of, 100*float64(n)/float64(of))
}
