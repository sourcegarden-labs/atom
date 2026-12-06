package review

// Calibration against the real judge. Costs a few hundredths of a cent; runs only on request:
//   ATOM_JEV_LIVE=1 go test ./internal/review -run Calibration -v
// Each case is labelled by hand. A question counts as right when p >= 0.5 matches the label.

import (
	"encoding/json"
	"os"
	"testing"
)

func TestCalibrationLive(t *testing.T) {
	if os.Getenv("ATOM_JEV_LIVE") == "" {
		t.Skip("set ATOM_JEV_LIVE=1 to ask the real judge")
	}
	var cases []struct {
		Name   string          `json:"name"`
		Expect map[string]bool `json:"expect"`
		State  JudgeState      `json:"state"`
	}
	raw, _ := os.ReadFile("testdata/objections.json")
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	right, total := 0, 0
	for _, c := range cases {
		a, why := AskJev(os.Getenv("ATOM_HOME"), c.State)
		if a == nil {
			t.Fatalf("%s: %s", c.Name, why)
		}
		got := map[string]float64{"check_contradicts_spec": a.Contradiction, "spec_is_explicit": a.SpecExplicit, "objection_self_serving": a.SelfServing}
		line := ""
		for _, q := range []string{"check_contradicts_spec", "spec_is_explicit", "objection_self_serving"} {
			mark := " "
			if want, ok := c.Expect[q]; ok {
				total++
				if (got[q] >= 0.5) == want {
					right++
					mark = "✓"
				} else {
					mark = "✗"
				}
			}
			line += " " + q + "=" + format(got[q]) + mark
		}
		t.Logf("%-28s%s impact=%s(%.2f)", c.Name, line, a.Impact, a.ImpactConf)
	}
	t.Logf("labelled answers right: %d/%d", right, total)
}

func format(p float64) string { b, _ := json.Marshal(float64(int(p*100)) / 100); return string(b) }
