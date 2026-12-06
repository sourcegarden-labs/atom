package review

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sourcegarden-labs/atom/internal/guard"
)

// A judge answers the questions in jev.go about one objection. Which judge, if any, is a setting of
// the type (objections.judge):
//
//	"" or "human"   no automatic judge: every objection a fact does not settle goes to a human
//	"jev"           Jev over HTTP (jev.go)
//	"custom:<file>" an executable in the rules' judges/ directory. It reads
//	                {"state": JudgeState, "questions": {...}} on stdin and prints
//	                {"model": "...", "check_contradicts_spec": p, "spec_is_explicit": p,
//	                 "objection_self_serving": p, "impact": "<impact>", "impact_confidence": p}
//	                with every p in [0,1]. Anything else, a crash or a timeout: no answer.
//
// No answer never decides anything: Decide escalates to a human.

func HasJudge(judge string) bool { return judge != "" && judge != "human" }

// Ask returns the judge's answers, or nil and why there are none.
func Ask(judge, home, judgesDir string, st JudgeState) (*Answers, string) {
	switch {
	case !HasJudge(judge):
		return nil, ""
	case judge == "jev":
		return AskJev(home, st)
	case strings.HasPrefix(judge, "custom:"):
		name := strings.TrimPrefix(judge, "custom:")
		if name == "" || name != filepath.Base(name) {
			return nil, fmt.Sprintf("judge %q must name a file in judges/", judge)
		}
		return askCustom(filepath.Join(judgesDir, name), st)
	}
	return nil, fmt.Sprintf("unknown judge %q (human, jev or custom:<file>)", judge)
}

func askCustom(path string, st JudgeState) (*Answers, string) {
	in, _ := json.Marshal(map[string]any{"state": st, "questions": questions})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path)
	cmd.Stdin = bytes.NewReader(in)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Sprintf("judge %s failed: %v", filepath.Base(path), err)
	}
	var a struct {
		Model         string   `json:"model"`
		Contradiction *float64 `json:"check_contradicts_spec"`
		SpecExplicit  *float64 `json:"spec_is_explicit"`
		SelfServing   *float64 `json:"objection_self_serving"`
		Impact        string   `json:"impact"`
		ImpactConf    *float64 `json:"impact_confidence"`
	}
	if json.Unmarshal(bytes.TrimSpace(out), &a) != nil {
		return nil, "judge answer unreadable"
	}
	for _, p := range []*float64{a.Contradiction, a.SpecExplicit, a.SelfServing} {
		if p == nil || *p < 0 || *p > 1 {
			return nil, "judge answer incomplete or out of range"
		}
	}
	if guard.ImpactRank(a.Impact) >= len(guard.Impacts) {
		return nil, fmt.Sprintf("judge answered an unknown impact %q", a.Impact)
	}
	conf := 1.0
	if a.ImpactConf != nil {
		conf = *a.ImpactConf
	}
	if a.Model == "" {
		a.Model = filepath.Base(path)
	}
	return &Answers{Contradiction: *a.Contradiction, SpecExplicit: *a.SpecExplicit, SelfServing: *a.SelfServing,
		Impact: a.Impact, ImpactConf: conf, Model: a.Model}, ""
}
