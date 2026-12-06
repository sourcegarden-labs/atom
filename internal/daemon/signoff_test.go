package daemon

// The gate signs passing results itself, but only within the type's sign-off policy.

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sourcegarden-labs/atom/internal/core"
)

func signoffType(impact, signoff string) string {
	return fmt.Sprintf(`{"budget":{"rounds":3},"impact":%q,"signoff":%s,"deliver":"custom:ok.sh","guards":[
 {"name":"frozen","use":"builtin:files-unchanged","args":["spec.md","tests/test.sh"]},
 {"name":"tests","use":"builtin:run","args":["sh","tests/test.sh"]}]}`, impact, signoff)
}

func signoffSetup(t *testing.T, typ string) *fixture {
	f := setup(t, typ)
	write(t, filepath.Join(f.home, "exporters", "ok.sh"), "#!/bin/sh\nprintf '{\"ok\":true,\"detail\":\"shipped\"}'\n")
	return f
}

const autoFunctional = `{"by":"auto","auto_max_impact":"functional"}`

func TestGateSignsBelowTheLineAndDelivers(t *testing.T) {
	f := signoffSetup(t, signoffType("cosmetic", autoFunctional))
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	got := f.submit()
	expect(t, got, core.Approved, "signed by the gate")
	if got.SignedBy != "gate" || got.Delivery == nil || !got.Delivery.OK {
		t.Fatalf("want signed by gate and delivered, got %q %+v", got.SignedBy, got.Delivery)
	}
}

func TestGateNeverSignsFailingWork(t *testing.T) {
	f := signoffSetup(t, signoffType("cosmetic", autoFunctional))
	expect(t, f.submit(), core.Rework, "tests:")
}

func TestAboveTheLineAHumanSigns(t *testing.T) {
	f := signoffSetup(t, signoffType("money", autoFunctional))
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	expect(t, f.submit(), core.AwaitingSignoff, "impact money is above the automatic line functional")
	got := f.ok(core.Admin, "sign", map[string]string{"id": "A-0001"})
	if got.SignedBy != "human" || got.Delivery == nil {
		t.Fatalf("want signed by human and delivered: %+v", got)
	}
}

func TestOldStringPolicyStaysHuman(t *testing.T) {
	f := signoffSetup(t, signoffType("cosmetic", `"human"`))
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	expect(t, f.submit(), core.AwaitingSignoff, "policy of this type")
}

func TestSampleGoesToHuman(t *testing.T) {
	f := signoffSetup(t, signoffType("cosmetic", `{"by":"auto","auto_max_impact":"functional","sample":1}`))
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	expect(t, f.submit(), core.AwaitingSignoff, "sample")
}

func TestAfterAHumanRejectedAHumanSigns(t *testing.T) {
	typ := strings.Replace(signoffType("cosmetic", autoFunctional), `"rounds":3`, `"rounds":1`, 1)
	f := signoffSetup(t, typ)
	expect(t, f.submit(), core.Stuck, "budget exhausted")
	f.ok(core.Admin, "reject", map[string]string{"id": "A-0001", "reason": "not what I meant"})
	f.ok(core.Worker, "pull", map[string]string{"id": "A-0001"})
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	expect(t, f.submit(), core.AwaitingSignoff, "a human rejected an earlier round")
}

func TestOnlyTheGateCanRecordAnAutomaticSignature(t *testing.T) {
	f := signoffSetup(t, signoffType("cosmetic", autoFunctional))
	tasks := map[string]*core.Task{}
	for _, task := range f.d.L.List() {
		tasks[task.ID] = task.Clone()
	}
	tasks["A-0001"].State = core.Submitted
	for _, role := range []core.Role{core.Worker, core.Admin} {
		e := core.Event{Task: "A-0001", Kind: "judged", Role: role, Signoff: "auto", Verdicts: []core.Verdict{{Guard: "tests", Pass: true}}}
		if err := core.Apply(tasks, e); err == nil {
			t.Fatalf("%s could record an automatic signature", role)
		}
	}
}

func TestAutoApprovedButUndeliveredIsDeliveredAfterRestart(t *testing.T) {
	f := signoffSetup(t, signoffType("cosmetic", autoFunctional))
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	// simulate a crash between the verdict and the delivery
	f.d.L.Append(core.Event{Task: "A-0001", Kind: "submitted", Role: core.Worker, Version: f.freeze()})
	f.d.L.Append(core.Event{Task: "A-0001", Kind: "judged", Role: core.System, Signoff: "auto", Reason: "auto",
		Verdicts: []core.Verdict{{Guard: "tests", Pass: true}}})
	d, err := New(f.home)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := d.L.Get("A-0001")
	if got.State != core.Approved || got.Delivery == nil || !got.Delivery.OK {
		t.Fatalf("want delivered after restart: %s %+v", got.State, got.Delivery)
	}
}

func (f *fixture) freeze() string {
	v, _, err := f.d.S.Freeze(f.work)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func TestNoDeliveryWhileTheBuilderIsStillInTheWorkdir(t *testing.T) {
	f := signoffSetup(t, signoffType("cosmetic", autoFunctional))
	f.ok(core.Admin, "worker_started", map[string]string{"id": "A-0001"})
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	got := f.submit()
	if got.State != core.Approved || got.Delivery != nil {
		t.Fatalf("approved, but must not deliver while the session lives: %s %+v", got.State, got.Delivery)
	}
	got = f.ok(core.Admin, "worker_stopped", map[string]string{"id": "A-0001", "note": "finished: approved"})
	if got.Delivery == nil || !got.Delivery.OK {
		t.Fatalf("want delivery once the session stopped: %+v", got.Delivery)
	}
}
