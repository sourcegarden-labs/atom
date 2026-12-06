package guard

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
)

// Signoff is a result type's sign-off policy: who may sign a result that passed every guard.
//
//	"signoff": "human"                                                   // every result: a human signs
//	"signoff": { "by": "auto", "auto_max_impact": "functional", "sample": 0.2 }
//
// With "auto", a result that passed every guard is approved by the gate itself, unless the type's
// declared impact is above auto_max_impact, an objection lifted a check, a human rejected an
// earlier round, or the result was drawn as a sample. Those go to a human.
type Signoff struct {
	By            string  `json:"by"`              // human (default) | auto
	AutoMaxImpact string  `json:"auto_max_impact"` // highest impact the gate may approve alone
	Sample        float64 `json:"sample"`          // share of would-be automatic approvals a human signs instead
}

// UnmarshalJSON accepts the old string form ("human") as well as the object.
func (s *Signoff) UnmarshalJSON(b []byte) error {
	var str string
	if json.Unmarshal(b, &str) == nil {
		*s = Signoff{By: str}
		return nil
	}
	type plain Signoff
	return json.Unmarshal(b, (*plain)(s))
}

// Route is the gate's decision for a result that passed every guard.
type Route struct {
	Auto   bool
	Reason string // why: shown to the human with the task, kept in the ledger
}

// SignoffRoute decides who signs a result that passed every guard. Pure: same input, same answer.
func SignoffRoute(impact string, s Signoff, taskID, version string, liftedChecks, rejectedBefore bool) Route {
	switch {
	case s.By != "auto":
		return Route{Reason: "sign-off: human (policy of this type)"}
	case s.AutoMaxImpact == "":
		return Route{Reason: "sign-off: human (auto without auto_max_impact)"}
	case ImpactRank(impact) > ImpactRank(s.AutoMaxImpact):
		return Route{Reason: fmt.Sprintf("sign-off: human (impact %s is above the automatic line %s)", orUnknown(impact), s.AutoMaxImpact)}
	case liftedChecks:
		return Route{Reason: "sign-off: human (an objection lifted a check for this task)"}
	case rejectedBefore:
		return Route{Reason: "sign-off: human (a human rejected an earlier round)"}
	case Sampled(taskID, version, s.Sample):
		return Route{Reason: fmt.Sprintf("sign-off: human (sample, %.0f%% of automatic approvals)", s.Sample*100)}
	}
	return Route{Auto: true, Reason: fmt.Sprintf("signed by the gate: all guards passed, impact %s within %s", impact, s.AutoMaxImpact)}
}

// Sampled draws deterministically from task and version, so a replay or a restart decides the same.
func Sampled(taskID, version string, rate float64) bool {
	if rate <= 0 {
		return false
	}
	if rate >= 1 {
		return true
	}
	h := sha256.Sum256([]byte(taskID + "\x00" + version))
	return float64(binary.BigEndian.Uint64(h[:8]))/float64(^uint64(0)) < rate
}

func orUnknown(s string) string {
	if s == "" {
		return "(not declared)"
	}
	return s
}
