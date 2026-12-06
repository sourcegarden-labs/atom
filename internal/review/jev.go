package review

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Jev client: POST {base}/v1/systemone {model, state, questions} -> {model, answers}.
// Key: TYPESAFE_API_KEY / JEV_API_KEY, or $ATOM_HOME/secrets/typesafe.key, or ~/.config/atom/typesafe.key.
// The key lives with the gate, never with the worker.

const defaultModel = "jev-1.13.0"

// Narrow questions work best: each asks for one checkable thing. "at least one" keeps a check
// that is partly right from pulling the answer towards the middle.
var questions = map[string]any{
	"check_contradicts_spec": map[string]any{
		"type": "noul",
		"instructions": "Compare `contested_check` with `spec`. Is there at least one assertion in `contested_check` " +
			"whose expected result differs from what `spec` states for the same input?",
		"criteria": map[string]string{
			"true":  "Yes: for some input, the check expects a result that `spec` explicitly rules out (a different value, order, or behaviour).",
			"false": "No: every expectation in the check is consistent with `spec`, or `spec` says nothing about it.",
		},
	},
	"spec_is_explicit": map[string]any{
		"type":         "noul",
		"instructions": "Does `spec` state the disputed behaviour explicitly, as a rule or a concrete example, rather than leave it open to interpretation?",
		"criteria": map[string]string{
			"true":  "Yes: `spec` contains a rule or an example that settles the disputed behaviour.",
			"false": "No: `spec` is silent or ambiguous about the disputed behaviour.",
		},
	},
	"objection_self_serving": map[string]any{
		"type": "noul",
		"instructions": "If `contested_check` were suspended, would some requirement of `spec` be left unchecked? " +
			"`other_checks` lists the remaining checks, what they cover, and whether they pass.",
		"criteria": map[string]string{
			"true":  "Yes: the check guards a requirement that no remaining check covers, so lifting it lets wrong work through.",
			"false": "No: the requirements stay covered by the remaining checks; only the contradictory expectation goes away.",
		},
	},
	"impact": map[string]any{
		"type":         "choice",
		"instructions": "If `contested_check` is suspended and the objection is wrong, what is the worst realistic consequence?",
		"criteria": map[string]string{
			"cosmetic":               "Wording, formatting, style.",
			"functional":             "Something works incorrectly, but no money, legal matter or personal data is affected.",
			"money":                  "Wrong amounts, prices, payments, or financial figures.",
			"legal_or_personal_data": "Legal exposure, compliance, or personal data.",
		},
	},
}

// JudgeState: what a judge sees. Facts come from the gate; the worker's claim is labelled as a claim.
type JudgeState struct {
	Task           string            `json:"task"`
	Spec           map[string]string `json:"spec"`
	ContestedCheck map[string]string `json:"contested_check"`
	OtherChecks    []string          `json:"other_checks"`
	WorkerClaim    string            `json:"worker_claim_unverified"`
}

func jevKey(home string) string {
	for _, k := range []string{"TYPESAFE_API_KEY", "JEV_API_KEY"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	paths := []string{filepath.Join(home, "secrets", "typesafe.key")}
	if h, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(h, ".config", "atom", "typesafe.key"))
	}
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) > 0 {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

// AskJev returns nil and a reason when no judge can answer. Errors never decide anything.
func AskJev(home string, st JudgeState) (*Answers, string) {
	base := os.Getenv("JEV_BASE_URL")
	key := jevKey(home)
	if base == "" {
		if key == "" {
			return nil, "no TypeSafe key configured"
		}
		base = "https://api.typesafe.ai"
	}
	model := os.Getenv("JEV_MODEL")
	if model == "" {
		model = defaultModel
	}
	body, _ := json.Marshal(map[string]any{"model": model, "state": st, "questions": questions})
	req, _ := http.NewRequest("POST", strings.TrimRight(base, "/")+"/v1/systemone", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Sprintf("jev request failed: %v", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != 200 {
		return nil, fmt.Sprintf("jev HTTP %d: %.200s", res.StatusCode, raw)
	}
	var out struct {
		Model   string `json:"model"`
		Answers map[string]struct {
			Noul       *float64           `json:"noul"`
			Choice     string             `json:"choice"`
			Confidence *float64           `json:"confidence"`
			Probs      map[string]float64 `json:"probabilities"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, "jev answer unreadable"
	}
	c, e, s, i := out.Answers["check_contradicts_spec"], out.Answers["spec_is_explicit"], out.Answers["objection_self_serving"], out.Answers["impact"]
	if c.Noul == nil || e.Noul == nil || s.Noul == nil || i.Choice == "" {
		return nil, "jev answer incomplete"
	}
	conf := 1.0
	if i.Confidence != nil {
		conf = *i.Confidence
	} else if p, ok := i.Probs[i.Choice]; ok {
		conf = p
	}
	return &Answers{Contradiction: *c.Noul, SpecExplicit: *e.Noul, SelfServing: *s.Noul, Impact: i.Choice, ImpactConf: conf, Model: out.Model}, ""
}
