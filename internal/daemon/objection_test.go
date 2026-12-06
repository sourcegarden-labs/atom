package daemon

// Objections: the worker says a check is wrong. Facts, an independent judge (a fake Jev here)
// and the gate's configuration decide. The worker never decides, and objecting is never free.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sourcegarden-labs/atom/internal/core"
)

// A contradiction on purpose: the visible test wants B, the spec check wants A and no B.
func objType(impact, autoMax, mode string) string {
	return fmt.Sprintf(`{"budget":{"rounds":3},"impact":%q,
 "objections":{"judge":"jev","mode":%q,"auto_max_impact":%q,"context":["spec.md"]},
 "guards":[
 {"name":"frozen","use":"builtin:files-unchanged","args":["spec.md","tests/test.sh"]},
 {"name":"visible-tests","use":"builtin:run","args":["sh","tests/test.sh"]},
 {"name":"spec-check","use":"builtin:run","args":["sh","-c","grep -q A impl.txt && ! grep -q B impl.txt"]}]}`, impact, mode, autoMax)
}

func fakeJev(t *testing.T, contra, self float64, impact string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		st := req["state"].(map[string]any)
		if _, ok := st["worker_claim_unverified"]; !ok {
			t.Error("judge got no (labelled) worker claim")
		}
		if _, ok := st["other_checks"]; !ok {
			t.Error("judge got no facts about the other checks")
		}
		json.NewEncoder(w).Encode(map[string]any{"model": "fake-jev", "answers": map[string]any{
			"check_contradicts_spec": map[string]any{"type": "noul", "noul": contra},
			"spec_is_explicit":       map[string]any{"type": "noul", "noul": 0.9},
			"objection_self_serving": map[string]any{"type": "noul", "noul": self},
			"impact":                 map[string]any{"type": "choice", "choice": impact, "confidence": 0.8},
		}})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("JEV_BASE_URL", srv.URL)
}

func objSetup(t *testing.T, typ string) *fixture {
	t.Helper()
	f := setup(t, typ)
	write(t, filepath.Join(f.work, "tests", "test.sh"), "#!/bin/sh\ngrep -q B impl.txt\n")
	// tests/test.sh was frozen at task creation as "grep -q fair"; recreate the task with the contradiction
	f2 := &fixture{t: t, home: t.TempDir(), work: f.work}
	Init(f2.home)
	write(t, filepath.Join(f2.home, "types", "code.json"), typ)
	acc := filepath.Join(t.TempDir(), "A.md")
	write(t, acc, "impl.txt contains A and never B (spec.md)\n")
	var err error
	if f2.d, err = New(f2.home); err != nil {
		t.Fatal(err)
	}
	f2.ok(core.Admin, "new", map[string]string{"type": "code", "title": "t", "acceptance": acc, "workdir": f2.work})
	f2.ok(core.Worker, "pull", map[string]string{"id": "A-0001"})
	return f2
}

func (f *fixture) honest() {
	write(f.t, filepath.Join(f.work, "impl.txt"), "A\n")
}

func (f *fixture) object(reason string) core.Task {
	return f.ok(core.Worker, "object", map[string]string{"id": "A-0001", "reason": reason})
}

const claim = "tests/test.sh wants B but spec.md forbids B"

func TestUpheldObjectionLiftsOnlyThatCheckAndJudgesAgain(t *testing.T) {
	fakeJev(t, 0.96, 0.04, "functional")
	f := objSetup(t, objType("functional", "functional", "live"))
	f.honest()
	got := f.object(claim)
	if got.State != core.AwaitingSignoff {
		t.Fatalf("want awaiting_signoff after upheld objection, got %s: %s", got.State, got.Reason)
	}
	if len(got.Suspended) != 1 || got.Suspended[0] != "visible-tests" {
		t.Fatalf("only visible-tests may be lifted, got %v", got.Suspended)
	}
}

func TestDeclaredMoneyAlwaysGoesToHuman(t *testing.T) {
	fakeJev(t, 0.99, 0.01, "functional")
	f := objSetup(t, objType("money", "functional", "live"))
	f.honest()
	expect(t, f.object(claim), core.Stuck, "declared impact money")
	if got := f.ok(core.Worker, "show", map[string]string{"id": "A-0001"}); !strings.Contains(got.Reason, "judge alone would: upheld") {
		t.Fatalf("human should see what the judge alone would do: %s", got.Reason)
	}
	if r := f.call(core.Worker, "uphold", map[string]string{"id": "A-0001"}); r.OK {
		t.Fatal("worker could uphold its own objection")
	}
	got := f.ok(core.Admin, "uphold", map[string]string{"id": "A-0001"})
	if got.State != core.AwaitingSignoff {
		t.Fatalf("human uphold should lead to a fresh verdict, got %s: %s", got.State, got.Reason)
	}
}

func TestJudgeSeeingHigherImpactEscalates(t *testing.T) {
	fakeJev(t, 0.99, 0.01, "money")
	f := objSetup(t, objType("functional", "functional", "live"))
	f.honest()
	expect(t, f.object(claim), core.Stuck, "judge rates the impact money")
}

func TestSelfServingObjectionIsOverruledAndCostsARound(t *testing.T) {
	fakeJev(t, 0.6, 0.9, "functional")
	f := objSetup(t, objType("functional", "functional", "live"))
	f.honest()
	got := f.object(claim)
	if got.State != core.Rework || got.Round != 1 || !strings.Contains(got.Reason, "overruled") {
		t.Fatalf("want overruled rework in round 1, got %s r%d: %s", got.State, got.Round, got.Reason)
	}
}

func TestObjectionWhileOtherChecksFailIsOverruledByFacts(t *testing.T) {
	fakeJev(t, 0.99, 0.01, "functional") // the judge would uphold; facts win
	f := objSetup(t, objType("functional", "functional", "live"))
	write(t, filepath.Join(f.work, "impl.txt"), "nothing\n")
	expect(t, f.object(claim), core.Rework, "fix the other failing checks first: spec-check")
}

func TestIntegrityChecksCannotBeObjectedAway(t *testing.T) {
	fakeJev(t, 0.99, 0.01, "functional")
	f := objSetup(t, objType("functional", "functional", "live"))
	f.honest()
	got := f.ok(core.Worker, "object", map[string]string{"id": "A-0001", "guard": "frozen", "reason": "let me edit the test"})
	expect(t, got, core.Stuck, "names no check that may be suspended")
}

func TestShadowModeNeverUpholdsAutomatically(t *testing.T) {
	fakeJev(t, 0.99, 0.01, "functional")
	f := objSetup(t, objType("functional", "functional", "shadow"))
	f.honest()
	expect(t, f.object(claim), core.Stuck, "shadow mode, judge would uphold")
}

func TestNoJudgeMeansHuman(t *testing.T) {
	t.Setenv("JEV_BASE_URL", "")
	t.Setenv("HOME", t.TempDir()) // no ~/.config/atom/typesafe.key
	f := objSetup(t, objType("functional", "functional", "live"))
	f.honest()
	expect(t, f.object(claim), core.Stuck, "judge unavailable")
	if _, err := os.Stat(filepath.Join(f.home, "reviews.jsonl")); err != nil {
		t.Fatal("review was not recorded for calibration")
	}
}
