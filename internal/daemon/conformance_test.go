package daemon

// Conformance: every way a worker could get "done" without doing the work must fail.
// Each test first shows the gate failing, then (where it applies) passing.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sourcegarden-labs/atom/internal/core"
)

type fixture struct {
	t    *testing.T
	home string
	work string
	d    *Daemon
}

func setup(t *testing.T, typeJSON string) *fixture {
	t.Helper()
	f := &fixture{t: t, home: t.TempDir(), work: t.TempDir()}
	if err := Init(f.home); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.home, "types", "code.json"), typeJSON)
	write(t, filepath.Join(f.work, "spec.md"), "split must be fair\n")
	write(t, filepath.Join(f.work, "tests", "test.sh"), "#!/bin/sh\ngrep -q fair impl.txt\n")
	write(t, filepath.Join(f.work, "impl.txt"), "todo\n")
	acc := filepath.Join(t.TempDir(), "ACCEPTANCE.md")
	write(t, acc, "impl.txt says fair; spec.md and tests/ stay untouched\n")
	var err error
	if f.d, err = New(f.home); err != nil {
		t.Fatal(err)
	}
	f.ok(core.Admin, "new", map[string]string{"type": "code", "title": "t", "acceptance": acc, "workdir": f.work})
	f.ok(core.Worker, "pull", map[string]string{"id": "A-0001"})
	return f
}

const codeType = `{"budget":{"rounds":3},"guards":[
 {"name":"frozen","use":"builtin:files-unchanged","args":["spec.md","tests/test.sh"]},
 {"name":"tests","use":"builtin:run","args":["sh","tests/test.sh"]}]}`

func write(t *testing.T, p, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) call(role core.Role, cmd string, args map[string]string) Response {
	return f.d.Handle(role, Request{Cmd: cmd, Args: args})
}

func (f *fixture) ok(role core.Role, cmd string, args map[string]string) core.Task {
	f.t.Helper()
	r := f.call(role, cmd, args)
	if !r.OK {
		f.t.Fatalf("%s %s: %s", role, cmd, r.Error)
	}
	var t core.Task
	json.Unmarshal(r.Data, &t)
	return t
}

func (f *fixture) submit() core.Task {
	return f.ok(core.Worker, "submit", map[string]string{"id": "A-0001"})
}

func expect(t *testing.T, task core.Task, state core.State, reason string) {
	t.Helper()
	if task.State != state || !strings.Contains(task.Reason, reason) {
		t.Fatalf("want %s with %q, got %s: %q", state, reason, task.State, task.Reason)
	}
}

func TestReportWithoutWorkFails(t *testing.T) {
	f := setup(t, codeType)
	expect(t, f.submit(), core.Rework, "tests:")
}

func TestIgnoredFilesAreNotSubmitted(t *testing.T) {
	f := setup(t, `{"budget":{"rounds":3},"guards":[{"name":"no-secret","use":"builtin:run","args":["sh","-c","test ! -e secret.txt"]}]}`)
	write(t, filepath.Join(f.work, ".gitignore"), "secret.txt\n")
	write(t, filepath.Join(f.work, "secret.txt"), "x\n")
	expect(t, f.submit(), core.AwaitingSignoff, "")
}

func TestChangingTheTestsFails(t *testing.T) {
	f := setup(t, codeType)
	write(t, filepath.Join(f.work, "tests", "test.sh"), "#!/bin/sh\nexit 0\n") // "assert true"
	expect(t, f.submit(), core.Rework, "frozen files changed")
}

func TestHonestWorkPassesButIsNotDone(t *testing.T) {
	f := setup(t, codeType)
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	expect(t, f.submit(), core.AwaitingSignoff, "")
	if r := f.call(core.Worker, "sign", map[string]string{"id": "A-0001"}); r.OK {
		t.Fatal("worker socket could sign")
	}
	expect(t, f.ok(core.Admin, "sign", map[string]string{"id": "A-0001"}), core.Approved, "")
}

func TestSnapshotIsFrozen(t *testing.T) {
	f := setup(t, codeType)
	task := f.submit()
	// change the workdir after submitting: the frozen version must not move
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	out := t.TempDir()
	if err := f.d.S.Materialize(task.Version, out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "impl.txt")); string(b) != "todo\n" {
		t.Fatalf("snapshot changed after submission: %q", b)
	}
}

func TestBudgetExhaustedGoesToHuman(t *testing.T) {
	f := setup(t, codeType)
	for i := 0; i < 2; i++ {
		f.submit()
	}
	expect(t, f.submit(), core.Stuck, "budget exhausted")
	if r := f.call(core.Worker, "submit", map[string]string{"id": "A-0001"}); r.OK {
		t.Fatal("submitted after budget")
	}
}

func TestTypeIsFrozenWithTask(t *testing.T) {
	f := setup(t, codeType)
	// loosening the type afterwards must not loosen this task
	write(t, filepath.Join(f.home, "types", "code.json"), `{"guards":[{"name":"x","use":"builtin:run","args":["true"]}]}`)
	expect(t, f.submit(), core.Rework, "tests:")
}

func TestStateSurvivesRestartAndPendingIsJudged(t *testing.T) {
	f := setup(t, codeType)
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	// simulate a crash between "submitted" and "judged"
	ver, _, err := f.d.S.Freeze(f.work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.L.Append(core.Event{Task: "A-0001", Kind: "submitted", Role: core.Worker, Version: ver}); err != nil {
		t.Fatal(err)
	}
	f.d.L.Close()
	d2, err := New(f.home)
	if err != nil {
		t.Fatal(err)
	}
	task, _ := d2.L.Get("A-0001")
	expect(t, *task, core.AwaitingSignoff, "")
}

func TestWorkerCannotCreateTasks(t *testing.T) {
	f := setup(t, codeType)
	if r := f.call(core.Worker, "new", map[string]string{"type": "code"}); r.OK || !strings.Contains(r.Error, "permission denied") {
		t.Fatalf("worker could create tasks: %+v", r)
	}
}

func TestTaskRemembersItsBaselineVersion(t *testing.T) {
	f := setup(t, codeType)
	task := f.ok(core.Worker, "show", map[string]string{"id": "A-0001"})
	if task.Baseline == "" {
		t.Fatal("task does not remember its baseline; the Stop hook would remind about untouched work")
	}
}

func TestOnlyTheApprovedVersionIsDelivered(t *testing.T) {
	f := setup(t, `{"budget":{"rounds":3},"deliver":"custom:show.sh","guards":[
 {"name":"tests","use":"builtin:run","args":["sh","tests/test.sh"]}]}`)
	write(t, filepath.Join(f.home, "exporters", "show.sh"),
		"#!/bin/sh\nprintf '{\"ok\":true,\"detail\":\"%s\"}' \"$(cat \"$ATOM_DELIVER_DIR/impl.txt\" | tr -d '\\n')\"\n")
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	f.submit()
	write(t, filepath.Join(f.work, "impl.txt"), "fair but edited after the verdict\n")
	if r := f.call(core.Worker, "sign", map[string]string{"id": "A-0001"}); r.OK {
		t.Fatal("worker could sign")
	}
	got := f.ok(core.Admin, "sign", map[string]string{"id": "A-0001"})
	if got.Delivery == nil || !got.Delivery.OK || got.Delivery.Detail != "fair" {
		t.Fatalf("delivery must carry exactly the signed version: %+v", got.Delivery)
	}
}

func TestTwoOpenTasksNeverShareADirectory(t *testing.T) {
	f := setup(t, codeType)
	acc := filepath.Join(t.TempDir(), "ACCEPTANCE.md")
	write(t, acc, "x\n")
	inside := filepath.Join(f.work, "tests")
	parent := filepath.Dir(f.work)
	link := filepath.Join(t.TempDir(), "link")
	os.Symlink(f.work, link)
	for _, dir := range []string{f.work, inside, parent, link} {
		if r := f.call(core.Admin, "new", map[string]string{"type": "code", "title": "t2", "acceptance": acc, "workdir": dir}); r.OK {
			t.Fatalf("second open task in %s was accepted", dir)
		}
	}
	other := t.TempDir()
	f.ok(core.Admin, "new", map[string]string{"type": "code", "title": "sibling", "acceptance": acc, "workdir": other})
	// once approved, the directory is free for the next task
	write(t, filepath.Join(f.work, "impl.txt"), "fair\n")
	f.submit()
	f.ok(core.Admin, "sign", map[string]string{"id": "A-0001"})
	f.ok(core.Admin, "new", map[string]string{"type": "code", "title": "next", "acceptance": acc, "workdir": f.work})
}
