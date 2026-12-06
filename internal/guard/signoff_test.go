package guard

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestSignoffParsesBothForms(t *testing.T) {
	var a, b TypeDef
	if err := json.Unmarshal([]byte(`{"signoff":"human"}`), &a); err != nil || a.Signoff.By != "human" {
		t.Fatalf("string form: %v %+v", err, a.Signoff)
	}
	if err := json.Unmarshal([]byte(`{"signoff":{"by":"auto","auto_max_impact":"functional","sample":0.1}}`), &b); err != nil ||
		b.Signoff.By != "auto" || b.Signoff.AutoMaxImpact != "functional" || b.Signoff.Sample != 0.1 {
		t.Fatalf("object form: %v %+v", err, b.Signoff)
	}
}

func TestSignoffRoute(t *testing.T) {
	auto := Signoff{By: "auto", AutoMaxImpact: "functional"}
	cases := []struct {
		name             string
		impact           string
		s                Signoff
		lifted, rejected bool
		want             bool
	}{
		{"human policy", "cosmetic", Signoff{By: "human"}, false, false, false},
		{"empty policy", "cosmetic", Signoff{}, false, false, false},
		{"auto below line", "cosmetic", auto, false, false, true},
		{"auto on line", "functional", auto, false, false, true},
		{"auto above line", "money", auto, false, false, false},
		{"undeclared impact counts as highest", "", auto, false, false, false},
		{"auto without line", "cosmetic", Signoff{By: "auto"}, false, false, false},
		{"lifted check", "cosmetic", auto, true, false, false},
		{"rejected before", "cosmetic", auto, false, true, false},
		{"sample 1.0", "cosmetic", Signoff{By: "auto", AutoMaxImpact: "functional", Sample: 1}, false, false, false},
	}
	for _, c := range cases {
		if got := SignoffRoute(c.impact, c.s, "A-0001", "v", c.lifted, c.rejected); got.Auto != c.want {
			t.Errorf("%s: auto=%v want %v (%s)", c.name, got.Auto, c.want, got.Reason)
		}
	}
}

func TestSampledRate(t *testing.T) {
	n := 0
	for i := 0; i < 10000; i++ {
		if Sampled(fmt.Sprintf("A-%04d", i), "v", 0.2) {
			n++
		}
	}
	if n < 1800 || n > 2200 {
		t.Fatalf("20%% sample drew %d of 10000", n)
	}
	if Sampled("A-0001", "v", 0.5) != Sampled("A-0001", "v", 0.5) {
		t.Fatal("not deterministic")
	}
}
