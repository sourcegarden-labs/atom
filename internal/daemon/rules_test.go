package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sourcegarden-labs/atom/internal/core"
)

// The rules (types, guards, exporters, judges) may live outside the gate's home, e.g. in a private
// repository shared by several gates. The home then holds only state.
func TestRulesLiveOutsideTheHome(t *testing.T) {
	home, rules, work := t.TempDir(), t.TempDir(), t.TempDir()
	if err := Init(home); err != nil {
		t.Fatal(err)
	}
	if err := WriteConfig(home, Config{Rules: rules}); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(rules, "types", "code.json"), `{"guards":[{"name":"g","use":"custom:fair.sh"}]}`)
	write(t, filepath.Join(rules, "guards", "fair.sh"),
		"#!/bin/sh\nif grep -q fair impl.txt; then echo '{\"pass\":true}'; else echo '{\"pass\":false,\"reason\":\"not fair\"}'; fi\n")
	write(t, filepath.Join(work, "impl.txt"), "todo\n")
	acc := filepath.Join(t.TempDir(), "A.md")
	write(t, acc, "fair\n")
	d, err := New(home)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, home: home, work: work, d: d}
	f.ok(core.Admin, "new", map[string]string{"type": "code", "title": "t", "acceptance": acc, "workdir": work})
	f.ok(core.Worker, "pull", map[string]string{"id": "A-0001"})
	expect(t, f.submit(), core.Rework, "not fair")
	write(t, filepath.Join(work, "impl.txt"), "fair\n")
	expect(t, f.submit(), core.AwaitingSignoff, "")
	// a type that exists only in the home is not used once rules point elsewhere
	write(t, filepath.Join(home, "types", "other.json"), `{"guards":[{"name":"g","use":"builtin:run","args":["true"]}]}`)
	if r := f.call(core.Admin, "new", map[string]string{"type": "other", "title": "t", "acceptance": acc, "workdir": t.TempDir()}); r.OK {
		t.Fatal("a type from the home was used although rules point elsewhere")
	}
}

func TestRulesWithoutTypesRefuseToStart(t *testing.T) {
	home := t.TempDir()
	Init(home)
	WriteConfig(home, Config{Rules: t.TempDir()})
	if _, err := New(home); err == nil || !strings.Contains(err.Error(), "no types/") {
		t.Fatalf("want a refusal, got %v", err)
	}
}

func lines(t *testing.T, p string) []string {
	b, _ := os.ReadFile(p)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// Every event reaches the sink once and in order; a failing sink loses nothing.
func TestSinkForwardsEveryEventOnceInOrder(t *testing.T) {
	f := setup(t, codeType) // created + pulled
	out := filepath.Join(t.TempDir(), "events")
	f.d.Sink = "cat >> " + out
	if n, err := f.d.sinkOnce(); err != nil || n != 2 {
		t.Fatalf("first round: %d %v", n, err)
	}
	if n, _ := f.d.sinkOnce(); n != 0 {
		t.Fatalf("resent %d events", n)
	}
	f.submit() // submitted + judged
	f.d.Sink = "cat > /dev/null; exit 1"
	if _, err := f.d.sinkOnce(); err == nil {
		t.Fatal("a failing sink was not reported")
	}
	f.d.Sink = "cat >> " + out
	if n, err := f.d.sinkOnce(); err != nil || n != 2 {
		t.Fatalf("after the failure: %d %v", n, err)
	}
	got := lines(t, out)
	for i, want := range []string{`"seq":1,`, `"seq":2,`, `"seq":3,`, `"seq":4,`} {
		if i >= len(got) || !strings.Contains(got[i], want) {
			t.Fatalf("event %d: want %s in %v", i, want, got)
		}
	}
	if len(got) != 4 {
		t.Fatalf("want 4 events, got %d", len(got))
	}
}

// A judge is a setting: a custom executable answers the same questions Jev does.
func TestCustomJudgeDecides(t *testing.T) {
	typ := strings.Replace(objType("functional", "functional", "live"), `"judge":"jev"`, `"judge":"custom:j.sh"`, 1)
	f := objSetup(t, typ)
	write(t, filepath.Join(f.home, "judges", "j.sh"), `#!/bin/sh
grep -q worker_claim_unverified || exit 1
echo '{"model":"mine","check_contradicts_spec":0.97,"spec_is_explicit":0.9,"objection_self_serving":0.03,"impact":"functional","impact_confidence":0.8}'
`)
	f.honest()
	if got := f.object(claim); got.State != core.AwaitingSignoff {
		t.Fatalf("custom judge should uphold: %s %s", got.State, got.Reason)
	}
}

func TestBrokenCustomJudgeGoesToHuman(t *testing.T) {
	typ := strings.Replace(objType("functional", "functional", "live"), `"judge":"jev"`, `"judge":"custom:j.sh"`, 1)
	f := objSetup(t, typ)
	write(t, filepath.Join(f.home, "judges", "j.sh"), "#!/bin/sh\necho '{\"check_contradicts_spec\":2}'\n")
	f.honest()
	expect(t, f.object(claim), core.Stuck, "judge unavailable: judge answer incomplete")
}
