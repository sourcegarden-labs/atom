// Package daemon is the gate. It owns the ledger, snapshots and guards, and serves two
// Unix sockets: admin.sock (0600, owner only, always in the home) and worker.sock (0666). Which
// socket a request arrives on decides the role. A sandboxed worker reaches no socket at all and
// talks to the gate through files in its own workdir instead (spool.go), for its own task only.
package daemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sourcegarden-labs/atom/internal/core"
	"github.com/sourcegarden-labs/atom/internal/guard"
	"github.com/sourcegarden-labs/atom/internal/ledger"
	"github.com/sourcegarden-labs/atom/internal/review"
	"github.com/sourcegarden-labs/atom/internal/store"
)

type Request struct {
	Cmd  string            `json:"cmd"`
	Args map[string]string `json:"args,omitempty"`
}

type Response struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

type Daemon struct {
	Home string
	// Rules: where types/, guards/, exporters/ and judges/ live. Default: Home. A separate rules
	// directory (say, a checkout of a private repo) keeps the rules out of the gate's state and lets
	// several gates share them. Builders must not read it either: hidden tests live there.
	Rules string
	Sink  string // where ledger events are forwarded (sink.go); "" = nowhere
	L     *ledger.Ledger
	S     store.Store // frozen snapshots, content-addressed
	mu    sync.Mutex  // one command at a time: simple and good enough for v0
}

var workerCmds = map[string]bool{"pull": true, "submit": true, "object": true, "show": true, "list": true}

// Init creates an atom home.
func Init(home string) error {
	for _, d := range []string{"types", "guards", "exporters", "judges", "launchers", "tasks", "objects", "run"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			return err
		}
	}
	return os.Chmod(home, 0o711)
}

func New(home string) (*Daemon, error) {
	l, err := ledger.Open(filepath.Join(home, "events.jsonl"))
	if err != nil {
		return nil, err
	}
	cfg, err := ReadConfig(home)
	if err != nil {
		return nil, err
	}
	d := &Daemon{Home: home, L: l, S: store.Store{Dir: home}, Rules: cfg.Rules, Sink: cfg.Sink}
	if d.Rules == "" {
		d.Rules = home
	}
	if fi, err := os.Stat(filepath.Join(d.Rules, "types")); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("rules %s has no types/ directory", d.Rules)
	}
	// A submission whose judgement never got recorded (crash, kill) is judged now, and an
	// objection that was never reviewed is reviewed now. Neither depends on the worker's session.
	for _, t := range l.List() {
		var err error
		switch t.State {
		case core.Submitted:
			_, err = d.judge(t.ID)
		case core.UnderReview:
			_, err = d.review(t.ID)
		case core.Approved:
			// signed (by a human or the gate) but never delivered: deliver now
			if t.Delivery == nil {
				_, err = d.deliver(t.ID)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("recovering %s: %w", t.ID, err)
		}
	}
	return d, nil
}

// Serve listens on both sockets until SIGINT/SIGTERM.
func (d *Daemon) Serve() error {
	admin, err := listen(SocketPath(d.Home, core.Admin), 0o600)
	if err != nil {
		return err
	}
	worker, err := listen(SocketPath(d.Home, core.Worker), 0o666)
	if err != nil {
		return err
	}
	// With a separate socket dir, also link worker.sock into the home, so clients that only
	// know ATOM_HOME still find it.
	for _, r := range []core.Role{core.Worker} {
		if link := filepath.Join(d.Home, string(r)+".sock"); link != SocketPath(d.Home, r) {
			os.Remove(link)
			os.Symlink(SocketPath(d.Home, r), link)
		}
	}
	go d.accept(admin, core.Admin)
	go d.accept(worker, core.Worker)
	stop := make(chan struct{})
	go d.ServeSpool(stop)
	if d.Sink != "" {
		go d.ServeSink(stop)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	close(stop)
	admin.Close()
	worker.Close()
	return d.L.Close()
}

// SocketPath: admin.sock always lives in the home, which builders must not reach. worker.sock
// lives in ATOM_SOCKET_DIR if set (else the home), so a worker outside a sandbox can reach it
// while the gate directory stays unreadable. A sandboxed worker uses the spool (spool.go).
func SocketPath(home string, role core.Role) string {
	dir := os.Getenv("ATOM_SOCKET_DIR")
	if dir == "" || role == core.Admin {
		dir = home
	}
	return filepath.Join(dir, string(role)+".sock")
}

func listen(path string, mode os.FileMode) (net.Listener, error) {
	os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	return l, os.Chmod(path, mode)
}

func (d *Daemon) accept(l net.Listener, role core.Role) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			var req Request
			if err := json.NewDecoder(bufio.NewReader(c)).Decode(&req); err != nil {
				return
			}
			json.NewEncoder(c).Encode(d.Handle(role, req))
		}()
	}
}

// Handle is the whole API. Exported so tests can drive it without sockets.
func (d *Daemon) Handle(role core.Role, req Request) Response {
	d.mu.Lock()
	defer d.mu.Unlock()
	if role == core.Worker && !workerCmds[req.Cmd] {
		return Response{Error: fmt.Sprintf("permission denied: %q needs the admin socket", req.Cmd)}
	}
	a := req.Args
	var data any
	var err error
	switch req.Cmd {
	case "new":
		data, err = d.create(a["type"], a["title"], a["acceptance"], a["workdir"])
	case "pull":
		data, err = d.pull(a["id"])
	case "submit":
		data, err = d.submit(a["id"], a["path"], core.Worker)
	case "object":
		data, err = d.object(a["id"], a["reason"], a["guard"])
	case "uphold":
		data, err = d.uphold(a["id"], a["guards"])
	case "sign":
		if data, err = d.event(core.Event{Task: a["id"], Kind: "signed", Role: core.Admin}); err == nil {
			data, err = d.deliver(a["id"])
		}
	case "worker_started": // the runner records that it started a builder session
		data, err = d.event(core.Event{Task: a["id"], Kind: "worker_started", Role: core.Admin, Reason: a["note"]})
	case "worker_stopped": // the runner records that it closed a builder session
		if data, err = d.event(core.Event{Task: a["id"], Kind: "worker_stopped", Role: core.Admin, Reason: a["note"]}); err == nil {
			if t, _ := d.L.Get(a["id"]); t != nil && t.State == core.Approved && t.Delivery == nil {
				data, err = d.deliver(a["id"]) // held back while the builder was still in the workdir
			}
		}
	case "gave_up": // the runner stops starting builders for a task that makes no progress
		data, err = d.event(core.Event{Task: a["id"], Kind: "gave_up", Role: core.Admin, Reason: a["note"]})
	case "retry": // a human lets the runner try again after the builders made no progress or were blocked
		data, err = d.event(core.Event{Task: a["id"], Kind: "retried", Role: core.Admin})
	case "deliver": // retry a failed delivery
		data, err = d.deliver(a["id"])
	case "reject":
		data, err = d.event(core.Event{Task: a["id"], Kind: "rejected", Role: core.Admin, Reason: a["reason"]})
	case "show":
		t, ok := d.L.Get(a["id"])
		if !ok {
			err = fmt.Errorf("unknown task %s", a["id"])
		}
		data = t
	case "list":
		data = d.L.List()
	default:
		err = fmt.Errorf("unknown command %q", req.Cmd)
	}
	if err != nil {
		return Response{Error: err.Error()}
	}
	b, _ := json.Marshal(data)
	return Response{OK: true, Data: b}
}

var reType = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func (d *Daemon) create(typ, title, acceptance, workdir string) (any, error) {
	if !reType.MatchString(typ) {
		return nil, fmt.Errorf("invalid type %q", typ)
	}
	if title == "" || acceptance == "" || workdir == "" {
		return nil, fmt.Errorf("new needs type, title, acceptance and workdir")
	}
	td, raw, err := d.loadType(filepath.Join(d.Rules, "types", typ+".json"))
	if err != nil {
		return nil, err
	}
	if err := d.workdirFree(workdir); err != nil {
		return nil, err
	}
	id := fmt.Sprintf("A-%04d", len(d.L.List())+1)
	dir := filepath.Join(d.Home, "tasks", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	acc, err := os.ReadFile(acceptance)
	if err != nil {
		return nil, fmt.Errorf("acceptance: %w", err)
	}
	accPath := filepath.Join(dir, "ACCEPTANCE.md")
	if err := os.WriteFile(accPath, acc, 0o400); err != nil {
		return nil, err
	}
	// The type definition is frozen with the task: changing types/ later does not move the goalposts.
	if err := os.WriteFile(filepath.Join(dir, "type.json"), raw, 0o400); err != nil {
		return nil, err
	}
	base, _, err := d.S.Freeze(workdir)
	if err != nil {
		return nil, fmt.Errorf("baseline: %w", err)
	}
	if err := d.S.Materialize(base, filepath.Join(dir, "baseline")); err != nil {
		return nil, fmt.Errorf("baseline: %w", err)
	}
	sum := sha256.Sum256(acc)
	return d.event(core.Event{Task: id, Kind: "created", Role: core.Admin, Type: typ, Title: title,
		Workdir: workdir, MaxRounds: td.Budget.Rounds, AcceptanceSHA: hex.EncodeToString(sum[:]), Version: base})
}

// workdirFree: two open tasks never share a directory, and neither lies inside the other, so
// parallel builders cannot overwrite each other's work. An approved task frees its directory.
// Where the directories come from (a git worktree, a copy) is not atom's business.
func (d *Daemon) workdirFree(workdir string) error {
	w := realPath(workdir)
	for _, t := range d.L.List() {
		if t.State == core.Approved {
			continue
		}
		o := realPath(t.Workdir)
		if w == o || within(w, o) || within(o, w) {
			return fmt.Errorf("workdir %s overlaps with %s (%s, %s): give every task its own directory, e.g. a git worktree",
				workdir, t.Workdir, t.ID, t.State)
		}
	}
	return nil
}

func realPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		p = a
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Clean(p)
}

// within: is p strictly inside dir?
func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (d *Daemon) loadType(path string) (guard.TypeDef, []byte, error) {
	var td guard.TypeDef
	raw, err := os.ReadFile(path)
	if err != nil {
		return td, nil, fmt.Errorf("unknown type: %w", err)
	}
	if err := json.Unmarshal(raw, &td); err != nil {
		return td, nil, fmt.Errorf("type %s: %w", path, err)
	}
	if len(td.Guards) == 0 {
		return td, nil, fmt.Errorf("type %s has no guards: a task without guards would trust the report", path)
	}
	if td.Budget.Rounds < 1 {
		td.Budget.Rounds = 2
	}
	return td, raw, nil
}

type pullResult struct {
	Task       *core.Task `json:"task"`
	Acceptance string     `json:"acceptance"`
}

func (d *Daemon) pull(id string) (any, error) {
	if _, err := d.event(core.Event{Task: id, Kind: "pulled", Role: core.Worker}); err != nil {
		return nil, err
	}
	t, _ := d.L.Get(id)
	acc, err := os.ReadFile(filepath.Join(d.Home, "tasks", id, "ACCEPTANCE.md"))
	if err != nil {
		return nil, err
	}
	// Give the worker a read-only copy and the task id. The gate never reads these back.
	dot := filepath.Join(t.Workdir, ".atom")
	if err := os.MkdirAll(dot, 0o755); err == nil {
		p := filepath.Join(dot, "ACCEPTANCE.md")
		os.Remove(p)
		os.WriteFile(p, acc, 0o444)
		os.WriteFile(filepath.Join(dot, "task"), []byte(id+"\n"), 0o644)
	}
	return pullResult{Task: t, Acceptance: string(acc)}, nil
}

func (d *Daemon) submit(id, path string, role core.Role) (any, error) {
	t, ok := d.L.Get(id)
	if !ok {
		return nil, fmt.Errorf("unknown task %s", id)
	}
	if t.State != core.Working && t.State != core.Rework {
		return nil, fmt.Errorf("cannot submit %s: state is %s", id, t.State)
	}
	if path == "" {
		path = t.Workdir
	}
	ver, _, err := d.S.Freeze(path)
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	if _, err := d.event(core.Event{Task: id, Kind: "submitted", Role: role, Version: ver}); err != nil {
		return nil, err
	}
	return d.judge(id)
}

// judge runs every guard on its own fresh copy of the snapshot and records the verdicts.
func (d *Daemon) judge(id string) (*core.Task, error) {
	t, _ := d.L.Get(id)
	taskDir := filepath.Join(d.Home, "tasks", id)
	td, _, err := d.loadType(filepath.Join(taskDir, "type.json"))
	if err != nil {
		return nil, err
	}
	var verdicts []core.Verdict
	for i, s := range td.Guards {
		if name := guardName(s); contains(t.Suspended, name) {
			verdicts = append(verdicts, core.Verdict{Guard: name, Pass: true, Reason: "suspended for this task (objection upheld)"})
			continue
		}
		r := d.runGuard(id, s, t.Version, fmt.Sprintf("r%d-%d", t.Round, i))
		verdicts = append(verdicts, core.Verdict{Guard: guardName(s), Pass: r.Pass, Reason: r.Reason})
	}
	ev := core.Event{Task: id, Kind: "judged", Role: core.System, Verdicts: verdicts}
	if allPass(verdicts) {
		r := guard.SignoffRoute(td.Impact, td.Signoff, id, t.Version, len(t.Suspended) > 0, t.Rejections > 0)
		ev.Reason = r.Reason
		if r.Auto {
			ev.Signoff = "auto"
		}
	}
	if _, err := d.L.Append(ev); err != nil {
		return nil, err
	}
	if t, _ = d.L.Get(id); t.State == core.Approved {
		return d.deliver(id)
	}
	return t, nil
}

func allPass(vs []core.Verdict) bool {
	for _, v := range vs {
		if !v.Pass {
			return false
		}
	}
	return true
}

func (d *Daemon) event(e core.Event) (*core.Task, error) {
	if _, err := d.L.Append(e); err != nil {
		return nil, err
	}
	t, _ := d.L.Get(e.Task)
	return t, nil
}

func guardName(s guard.Spec) string {
	if s.Name != "" {
		return s.Name
	}
	return s.Use
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// runGuard runs one guard on a fresh copy of a frozen version.
func (d *Daemon) runGuard(id string, s guard.Spec, version, tag string) guard.Result {
	taskDir := filepath.Join(d.Home, "tasks", id)
	fresh := filepath.Join(d.Home, "run", id+"-"+tag)
	os.RemoveAll(fresh)
	defer os.RemoveAll(fresh)
	if err := d.S.Materialize(version, fresh); err != nil {
		return guard.Result{Reason: "could not prepare guard workspace"}
	}
	return guard.Run(s, guard.Env{TaskID: id, Dir: fresh, Baseline: filepath.Join(taskDir, "baseline"),
		Acceptance: filepath.Join(taskDir, "ACCEPTANCE.md"), GuardsDir: filepath.Join(d.Rules, "guards"), Version: version})
}

// contestedGuards maps an objection to the overridable guards it targets: by explicit name,
// or because the reason names the guard or one of the files it checks.
func contestedGuards(td guard.TypeDef, reason, explicit string) []string {
	var out []string
	for _, s := range td.Guards {
		if !s.CanOverride() {
			continue
		}
		name, hit := guardName(s), false
		if explicit != "" {
			hit = explicit == name
		} else {
			hit = strings.Contains(reason, name)
			for _, a := range s.Args {
				if strings.ContainsAny(a, "/.") && strings.Contains(reason, a) {
					hit = true
				}
			}
		}
		if hit {
			out = append(out, name)
		}
	}
	return out
}

func (d *Daemon) object(id, reason, explicit string) (any, error) {
	t, ok := d.L.Get(id)
	if !ok {
		return nil, fmt.Errorf("unknown task %s", id)
	}
	if strings.TrimSpace(reason) == "" {
		return nil, fmt.Errorf("an objection needs a reason")
	}
	td, _, err := d.loadType(filepath.Join(d.Home, "tasks", id, "type.json"))
	if err != nil {
		return nil, err
	}
	if _, err := d.L.Append(core.Event{Task: id, Kind: "objected", Role: core.Worker, Reason: reason,
		Contested: contestedGuards(td, reason, explicit)}); err != nil {
		return nil, err
	}
	_ = t
	return d.review(id)
}

const capChars = 3000

func capText(s string) string {
	if len(s) > capChars {
		return s[:capChars] + "..."
	}
	return s
}

// review: facts first (deterministic), then the judge, then the policy. Every review is also
// appended to reviews.jsonl, the corpus for calibrating the judge.
func (d *Daemon) review(id string) (*core.Task, error) {
	t, _ := d.L.Get(id)
	taskDir := filepath.Join(d.Home, "tasks", id)
	td, _, err := d.loadType(filepath.Join(taskDir, "type.json"))
	if err != nil {
		return nil, err
	}
	in := review.Input{Type: td, Contested: t.Contested}
	var facts []string
	results := make([]string, len(td.Guards))
	ver, _, serr := d.S.Freeze(t.Workdir)
	contestedPass := len(t.Contested) > 0
	if serr != nil {
		facts = append(facts, "could not snapshot the current work: "+serr.Error())
		contestedPass = false
	} else {
		for i, s := range td.Guards {
			r := d.runGuard(id, s, ver, fmt.Sprintf("review-%d", i))
			name := guardName(s)
			state := "passes"
			if !r.Pass {
				state = "fails"
			}
			results[i] = state + " on the current work"
			if contains(t.Contested, name) {
				facts = append(facts, fmt.Sprintf("contested check %s %s on the current work", name, state))
				contestedPass = contestedPass && r.Pass
			} else {
				facts = append(facts, fmt.Sprintf("check %s %s on the current work", name, state))
				if !r.Pass {
					in.OtherFailing = append(in.OtherFailing, name)
				}
			}
		}
	}
	in.ContestedPass = contestedPass
	st := review.JudgeState{Task: t.Title, Spec: map[string]string{}, ContestedCheck: map[string]string{},
		WorkerClaim: capText(strings.TrimPrefix(t.Reason, "worker objects: "))}
	for _, f := range td.Objections.Context {
		if b, err := os.ReadFile(filepath.Join(taskDir, "baseline", f)); err == nil {
			st.Spec[f] = capText(string(b))
		} else if f == "ACCEPTANCE.md" {
			if b, err := os.ReadFile(filepath.Join(taskDir, "ACCEPTANCE.md")); err == nil {
				st.Spec[f] = capText(string(b))
			}
		}
	}
	if len(st.Spec) == 0 {
		if b, err := os.ReadFile(filepath.Join(taskDir, "ACCEPTANCE.md")); err == nil {
			st.Spec["ACCEPTANCE.md"] = capText(string(b))
		}
	}
	for i, s := range td.Guards {
		name := guardName(s)
		if contains(t.Contested, name) {
			desc := s.Description
			for _, a := range s.Args {
				if b, err := os.ReadFile(filepath.Join(taskDir, "baseline", a)); err == nil {
					desc += "\n--- " + a + " ---\n" + capText(string(b))
				}
			}
			st.ContestedCheck[name] = strings.TrimSpace(desc)
			continue
		}
		line := name
		if s.Description != "" {
			line += " (" + s.Description + ")"
		}
		if i < len(results) {
			line += ": " + results[i]
		}
		st.OtherChecks = append(st.OtherChecks, line)
	}
	in.Answers, in.JudgeErr = review.Ask(td.Objections.Judge, d.Home, filepath.Join(d.Rules, "judges"), st)
	r := review.Decide(in)
	r.Facts = append(facts, r.Facts...)
	if f, err := os.OpenFile(filepath.Join(d.Home, "reviews.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		b, _ := json.Marshal(map[string]any{"task": id, "time": time.Now().UTC(), "state": st, "review": r})
		f.Write(append(b, '\n'))
		f.Close()
	}
	if _, err := d.L.Append(core.Event{Task: id, Kind: "reviewed", Role: core.System, Review: &r}); err != nil {
		return nil, err
	}
	if r.Decision == "upheld" {
		return d.resubmit(id)
	}
	t, _ = d.L.Get(id)
	return t, nil
}

// uphold: a human upholds an objection (or lifts named guards) and the current work is judged again.
func (d *Daemon) uphold(id, guards string) (any, error) {
	t, ok := d.L.Get(id)
	if !ok {
		return nil, fmt.Errorf("unknown task %s", id)
	}
	names := t.Contested
	if guards != "" {
		names = strings.Split(guards, ",")
	}
	td, _, err := d.loadType(filepath.Join(d.Home, "tasks", id, "type.json"))
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		found := false
		for _, s := range td.Guards {
			found = found || guardName(s) == n
		}
		if !found {
			return nil, fmt.Errorf("task %s has no guard %q", id, n)
		}
	}
	if _, err := d.L.Append(core.Event{Task: id, Kind: "reviewed", Role: core.Admin, Review: &core.Review{
		Decision: "upheld", Mode: "human", Contested: names, Declared: td.Impact, Why: "upheld by a human"}}); err != nil {
		return nil, err
	}
	return d.resubmit(id)
}

// resubmit: after an upheld objection the gate freezes and judges the worker's current work itself.
func (d *Daemon) resubmit(id string) (*core.Task, error) {
	res, err := d.submit(id, "", core.System)
	if err != nil {
		return nil, err
	}
	return res.(*core.Task), nil
}

// deliver hands the approved version over, via the type's exporter. The exporter gets a fresh
// copy of exactly the signed version plus the list of files, so later edits in the workdir
// never slip into the history. No exporter configured: nothing happens.
func (d *Daemon) deliver(id string) (*core.Task, error) {
	t, _ := d.L.Get(id)
	// Never write into a workdir while a builder session is still in it: its sandbox keeps
	// placeholders there (e.g. in .git), and the builder could still be changing files. The
	// delivery follows when the runner records worker_stopped.
	if t != nil && t.WorkerLive {
		return t, nil
	}
	taskDir := filepath.Join(d.Home, "tasks", id)
	td, _, err := d.loadType(filepath.Join(taskDir, "type.json"))
	if err != nil || td.Deliver == "" {
		return t, err
	}
	res := core.Delivery{By: td.Deliver}
	kind, name, _ := strings.Cut(td.Deliver, ":")
	if kind != "custom" || name == "" || strings.ContainsAny(name, `/\`) {
		res.Detail = "deliver must be custom:<file in exporters/>"
	} else {
		res.OK, res.Detail = d.runExporter(t, name)
	}
	if _, err := d.L.Append(core.Event{Task: id, Kind: "delivered", Role: core.System, Delivery: &res}); err != nil {
		return nil, err
	}
	t, _ = d.L.Get(id)
	return t, nil
}

func (d *Daemon) runExporter(t *core.Task, name string) (bool, string) {
	run := filepath.Join(d.Home, "run", t.ID+"-deliver")
	os.RemoveAll(run)
	defer os.RemoveAll(run)
	dir := filepath.Join(run, "files")
	if err := d.S.Materialize(t.Version, dir); err != nil {
		return false, "could not materialize the approved version"
	}
	now, _ := d.S.Manifest(t.Version)
	base, _ := d.S.Manifest(t.Baseline)
	var files, removed []string
	for _, e := range now.Entries {
		files = append(files, e.Path)
	}
	for _, e := range base.Entries {
		if now.Hash(e.Path) == "" {
			removed = append(removed, e.Path)
		}
	}
	os.WriteFile(filepath.Join(run, "files.txt"), []byte(strings.Join(files, "\n")+"\n"), 0o600)
	os.WriteFile(filepath.Join(run, "removed.txt"), []byte(strings.Join(removed, "\n")+"\n"), 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), guard.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(d.Rules, "exporters", name))
	cmd.Dir = t.Workdir
	cmd.Env = append(os.Environ(), "ATOM_TASK_ID="+t.ID, "ATOM_TITLE="+t.Title, "ATOM_VERSION="+t.Version,
		"ATOM_WORKDIR="+t.Workdir, "ATOM_DELIVER_DIR="+dir, "ATOM_SIGNED_BY="+t.SignedBy,
		"ATOM_FILES_LIST="+filepath.Join(run, "files.txt"), "ATOM_REMOVED_LIST="+filepath.Join(run, "removed.txt"))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var r struct {
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if jerr := json.Unmarshal(bytes.TrimSpace(out), &r); jerr != nil {
		if err != nil {
			msg := strings.TrimSpace(stderr.String())
			if len(msg) > 300 {
				msg = "…" + msg[len(msg)-300:]
			}
			return false, strings.TrimSpace(fmt.Sprintf("exporter %s failed: %v %s", name, err, msg))
		}
		return false, "exporter returned no result"
	}
	return r.OK, r.Detail
}
