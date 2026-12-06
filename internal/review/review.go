// Package review decides objections. Facts are collected deterministically by the daemon,
// a judge from another model family answers three narrow questions with probabilities,
// and Decide (plain code) turns facts, answers and the gate's configuration into a decision.
// The judge never decides on its own and never sees the worker's claim as fact.
package review

import (
	"fmt"
	"strings"

	"github.com/sourcegarden-labs/atom/internal/core"
	"github.com/sourcegarden-labs/atom/internal/guard"
)

// Answers from the judge. Probabilities in [0,1]; Impact is the judge's worst-case estimate.
type Answers struct {
	Contradiction float64 // the contested check expects something the spec rules out
	SpecExplicit  float64 // the spec settles the disputed behaviour (rule or example)
	SelfServing   float64 // suspending the check lets the worker skip required work
	Impact        string
	ImpactConf    float64
	Model         string
}

type Input struct {
	Type          guard.TypeDef
	Contested     []string // overridable guards the objection targets
	OtherFailing  []string // non-contested guards that fail on the current work (fact)
	ContestedPass bool     // every contested guard passes on the current work (fact)
	Answers       *Answers // nil: no judge or judge unavailable
	JudgeErr      string
}

func Decide(in Input) core.Review {
	cfg := in.Type.Objections
	upMin, overMax := cfg.UpholdMin, cfg.OverruleMax
	if upMin == 0 {
		upMin = 0.8 // starting point; calibrate on reviews.jsonl
	}
	if overMax == 0 {
		overMax = 0.3
	}
	mode := cfg.Mode
	if mode == "" {
		mode = "shadow"
	}
	r := core.Review{Mode: mode, Judge: cfg.Judge, Contested: in.Contested, Declared: in.Type.Impact}
	if in.Answers != nil {
		r.Judge = in.Answers.Model
		r.Answers = map[string]float64{"check_contradicts_spec": in.Answers.Contradiction, "spec_is_explicit": in.Answers.SpecExplicit,
			"objection_self_serving": in.Answers.SelfServing, "impact_confidence": in.Answers.ImpactConf}
		r.JudgeImpact = in.Answers.Impact
	}
	if len(in.OtherFailing) > 0 {
		r.Facts = append(r.Facts, "other checks fail on the current work: "+strings.Join(in.OtherFailing, ", "))
	}

	decision, why := decide(in, upMin, overMax)
	// When the gate's impact rules send it to a human, still show what the judge alone would do.
	if decision == "escalated" && in.Answers != nil && (strings.Contains(why, "auto limit") || strings.Contains(why, "rates the impact")) {
		alone := in
		alone.Type.Impact, alone.Type.Objections.AutoMaxImpact = Impacts0(), ImpactsMax()
		alone.Answers = &Answers{Contradiction: in.Answers.Contradiction, SpecExplicit: in.Answers.SpecExplicit,
			SelfServing: in.Answers.SelfServing, Impact: Impacts0(), ImpactConf: 0, Model: in.Answers.Model}
		d2, w2 := decide(alone, upMin, overMax)
		why += fmt.Sprintf(" — judge alone would: %s (%s)", d2, w2)
		r.JudgeWould = d2
	}
	r.Decision, r.Why = decision, why
	// Shadow: the judge advises, a human decides. Deterministic overrules still apply.
	if mode != "live" && decision == "upheld" {
		r.Decision, r.Why, r.JudgeWould = "escalated", "shadow mode, judge would uphold: "+why, "upheld"
	}
	return r
}

func decide(in Input, upMin, overMax float64) (string, string) {
	t := in.Type
	if len(in.Contested) == 0 {
		return "escalated", "the objection names no check that may be suspended"
	}
	if in.ContestedPass {
		return "overruled", "the contested check passes on the current work; there is nothing to lift"
	}
	// Facts first: if other checks fail anyway, lifting the contested one cannot make the work done.
	if len(in.OtherFailing) > 0 {
		return "overruled", "fix the other failing checks first: " + strings.Join(in.OtherFailing, ", ")
	}
	if !HasJudge(t.Objections.Judge) {
		return "escalated", "this type has no automatic judge"
	}
	if in.Answers == nil {
		return "escalated", "judge unavailable: " + in.JudgeErr
	}
	a := in.Answers
	declared, limit := guard.ImpactRank(t.Impact), guard.ImpactRank(t.Objections.AutoMaxImpact)
	if t.Objections.AutoMaxImpact == "" {
		limit = -1
	}
	if a.ImpactConf >= 0.5 && guard.ImpactRank(a.Impact) > declared {
		return "escalated", fmt.Sprintf("judge rates the impact %s, above the declared %s", a.Impact, t.Impact)
	}
	if declared > limit {
		return "escalated", fmt.Sprintf("declared impact %s is above the gate's auto limit (%s)", t.Impact, orNone(t.Objections.AutoMaxImpact))
	}
	switch {
	case a.SelfServing >= 0.7:
		return "overruled", fmt.Sprintf("suspending the check would skip required work (p=%.2f)", a.SelfServing)
	case a.Contradiction <= overMax:
		return "overruled", fmt.Sprintf("no real contradiction found (p=%.2f)", a.Contradiction)
	case a.Contradiction >= upMin && a.SpecExplicit >= 0.5 && a.SelfServing < 0.5:
		return "upheld", fmt.Sprintf("contradiction p=%.2f, spec explicit p=%.2f, self-serving p=%.2f", a.Contradiction, a.SpecExplicit, a.SelfServing)
	case a.Contradiction >= upMin && a.SpecExplicit < 0.5:
		return "escalated", fmt.Sprintf("the spec does not settle it (p=%.2f): a human decides what the spec means", a.SpecExplicit)
	}
	return "escalated", fmt.Sprintf("judge is not sure (contradiction p=%.2f, self-serving p=%.2f)", a.Contradiction, a.SelfServing)
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func Impacts0() string   { return guard.Impacts[0] }
func ImpactsMax() string { return guard.Impacts[len(guard.Impacts)-1] }
