// atom: one binary. `atom daemon` is the gate, every other command is a client.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sourcegarden-labs/atom/internal/adapter"
	"github.com/sourcegarden-labs/atom/internal/core"
	"github.com/sourcegarden-labs/atom/internal/daemon"
	"github.com/sourcegarden-labs/atom/internal/guard"
	"github.com/sourcegarden-labs/atom/internal/runner"
	"github.com/sourcegarden-labs/atom/internal/stats"
	"github.com/sourcegarden-labs/atom/internal/store"
	"github.com/sourcegarden-labs/atom/internal/watch"
)

const usage = `atom - agent work is done when something the agent cannot touch says so

Gate:
  atom init <home> [--rules <dir>] [--sink <url|cmd>]
                                           create an atom home. --rules: types/, guards/, exporters/, judges/
                                           live there instead of in <home> (e.g. a private repo checkout);
                                           --sink: forward every ledger event (HTTP POST or a command's stdin).
                                           Both go to <home>/config.json and take effect when the daemon starts.
  atom daemon                              run the gate (admin.sock + worker.sock in $ATOM_HOME)

Admin (a human, admin.sock):
  atom new <type> <title> --acceptance <file> --workdir <dir>
  atom sign <id>
  atom reject <id> <reason>
  atom deliver <id>                        run the type's exporter again (e.g. after a failed commit)
  atom retry <id>                          let the runner try again after "no progress" or "blocked"
  atom uphold <id> [guard,...]             uphold an objection (or lift named guards), judge the current work

Worker (any agent, worker.sock):
  atom pull <id>                           get the task and its frozen acceptance
  atom submit <id> [path]                  "I am done": freeze + guards. exit 0 passed (awaiting_signoff or approved), 2 rework, 3 stuck
  atom object <id> [--guard <name>] <reason>   "this check is wrong" -> an independent judge reviews it

Both:
  atom list | atom show <id>

Watching (admin):
  atom wait [--seen <file>]                block until a task needs the human (sign-off, stuck) or was
                                           delivered, print it, exit 0. Each change is reported once
                                           (remembered in --seen, default .atom/wait-seen.json).
                                           Run it in the background; when it exits, report and run it again.

  atom stats                               per result type: who signed, first-round passes, why results
                                           went to a human, sample deviation, objections, judge vs human,
                                           incidents: the numbers to decide whether the gate may sign a type alone.

Runner (code, not an agent; admin):
  atom run [--once] [--dry-run]            start a fresh builder session for every task that needs one,
                                           close it when the task is finished (config: $ATOM_HOME/runner.json,
                                           re-read every tick; launchers in $ATOM_HOME/launchers/: <launcher> start|stop|status).
                                           Gives up (task -> stuck) after max_starts sessions without progress

Adapters and tools:
  atom hook stop                           Claude Code Stop hook: reminds once about unsubmitted changes
  atom hook pretool                        Claude Code PreToolUse hook: no git commits before approval
  atom guard <name> [args]                 run a built-in guard on the current directory

Environment: ATOM_HOME (default /var/lib/atom), ATOM_SOCKET_DIR (default: ATOM_HOME)`

func main() {
	if len(os.Args) < 2 {
		fmt.Println(usage)
		return
	}
	cmd, args := os.Args[1], os.Args[2:]
	home := os.Getenv("ATOM_HOME")
	if home == "" {
		home = "/var/lib/atom"
	}
	switch cmd {
	case "init":
		flags, pos := parseFlags(args)
		if len(pos) != 1 {
			die("usage: atom init <home> [--rules <dir>] [--sink <url|cmd>]")
		}
		check(daemon.Init(pos[0]))
		if flags["rules"] != "" || flags["sink"] != "" {
			c := daemon.Config{Rules: flags["rules"], Sink: flags["sink"]}
			if c.Rules != "" {
				c.Rules = abs(c.Rules)
			}
			check(daemon.WriteConfig(pos[0], c))
		}
		fmt.Println("initialized", pos[0])
	case "daemon":
		d, err := daemon.New(home)
		check(err)
		fmt.Fprintln(os.Stderr, "atom daemon serving", home)
		check(d.Serve())
	case "new":
		flags, pos := parseFlags(args)
		if len(pos) != 2 || flags["acceptance"] == "" || flags["workdir"] == "" {
			die("usage: atom new <type> <title> --acceptance <file> --workdir <dir>")
		}
		t := task(call(home, core.Admin, "new", map[string]string{"type": pos[0], "title": pos[1],
			"acceptance": abs(flags["acceptance"]), "workdir": abs(flags["workdir"])}))
		fmt.Printf("%s created (%s, budget %d rounds) — %s\n", t.ID, t.Type, t.MaxRounds, t.Title)
	case "pull":
		need(args, 1, "atom pull <id>")
		var r struct {
			Task       core.Task `json:"task"`
			Acceptance string    `json:"acceptance"`
		}
		decode(call(home, core.Worker, "pull", map[string]string{"id": args[0]}), &r)
		fmt.Printf("%s · %s · %s\nworkdir: %s\n", r.Task.ID, r.Task.State, r.Task.Title, r.Task.Workdir)
		if r.Task.Reason != "" {
			fmt.Println("last verdict:", r.Task.Reason)
		}
		fmt.Printf("\n--- acceptance (frozen) ---\n%s\n", strings.TrimSpace(r.Acceptance))
	case "submit":
		need(args, 1, "atom submit <id> [path]")
		a := map[string]string{"id": args[0]}
		if len(args) > 1 {
			a["path"] = abs(args[1])
		}
		os.Exit(report(task(call(home, core.Worker, "submit", a))))
	case "object":
		flags, pos := parseFlags(args)
		if len(pos) < 2 {
			die("usage: atom object <id> [--guard <name>] <reason>")
		}
		show(task(call(home, core.Worker, "object", map[string]string{"id": pos[0], "guard": flags["guard"], "reason": strings.Join(pos[1:], " ")})))
	case "uphold":
		need(args, 1, "atom uphold <id> [guard,...]")
		a := map[string]string{"id": args[0]}
		if len(args) > 1 {
			a["guards"] = args[1]
		}
		os.Exit(report(task(call(home, core.Admin, "uphold", a))))
	case "sign":
		need(args, 1, "atom sign <id>")
		show(task(call(home, core.Admin, "sign", map[string]string{"id": args[0]})))
	case "retry":
		need(args, 1, "atom retry <id>")
		show(task(call(home, core.Admin, "retry", map[string]string{"id": args[0]})))
	case "deliver":
		need(args, 1, "atom deliver <id>")
		show(task(call(home, core.Admin, "deliver", map[string]string{"id": args[0]})))
	case "reject":
		need(args, 2, "atom reject <id> <reason>")
		show(task(call(home, core.Admin, "reject", map[string]string{"id": args[0], "reason": strings.Join(args[1:], " ")})))
	case "show":
		need(args, 1, "atom show <id>")
		show(task(call(home, readRole(home), "show", map[string]string{"id": args[0]})))
	case "list":
		var ts []core.Task
		decode(call(home, readRole(home), "list", nil), &ts)
		for _, t := range ts {
			fmt.Printf("%-7s %-17s r%d/%d  %-9s %s\n", t.ID, t.State, t.Round, t.MaxRounds, t.Type, t.Title)
		}
	case "wait":
		fl, _ := parseFlags(args)
		seen := fl["seen"]
		if seen == "" {
			seen = filepath.Join(".atom", "wait-seen.json")
		}
		os.Exit(runWait(home, seen))
	case "stats":
		os.Exit(runStats(home))
	case "run":
		flags := map[string]bool{}
		for _, a := range args {
			flags[a] = true
		}
		os.Exit(runRunner(home, flags["--once"], flags["--dry-run"]))
	case "hook":
		need(args, 1, "atom hook stop|pretool")
		switch args[0] {
		case "stop":
			os.Exit(hookStop(home))
		case "pretool":
			os.Exit(hookPretool(home))
		}
		die("unknown hook %q", args[0])
	case "guard":
		need(args, 1, "atom guard <name> [args]")
		wd, _ := os.Getwd()
		r := guard.Run(guard.Spec{Name: args[0], Use: "builtin:" + args[0], Args: args[1:]},
			guard.Env{Dir: wd, Baseline: os.Getenv("ATOM_BASELINE")})
		b, _ := json.Marshal(r)
		fmt.Println(string(b))
		if !r.Pass {
			os.Exit(1)
		}
	case "help", "-h", "--help":
		fmt.Println(usage)
	default:
		die("unknown command %q\n\n%s", cmd, usage)
	}
}

// hookStop (Claude Code Stop hook): never submits. Unsubmitted changes get one reminder.
func hookStop(home string) int {
	var in struct {
		Cwd string `json:"cwd"`
	}
	json.NewDecoder(os.Stdin).Decode(&in)
	if in.Cwd == "" {
		in.Cwd, _ = os.Getwd()
	}
	id, workdir := adapter.FindTask(in.Cwd)
	if id == "" {
		return 0
	}
	t := task(call(home, core.Worker, "show", map[string]string{"id": id}))
	current, err := store.Version(workdir)
	if err != nil {
		return 0
	}
	mark := filepath.Join(workdir, ".atom", "reminded")
	reminded, _ := os.ReadFile(mark)
	block, msg := adapter.Stop(t, current, strings.TrimSpace(string(reminded)))
	if !block {
		return 0
	}
	os.WriteFile(mark, []byte(current), 0o644)
	fmt.Fprintln(os.Stderr, msg)
	return 2
}

// hookPretool (Claude Code PreToolUse hook on Bash): no commits inside a task before approval.
func hookPretool(home string) int {
	var in struct {
		Cwd       string `json:"cwd"`
		ToolName  string `json:"tool_name"`
		ToolInput struct {
			Command string `json:"command"`
		} `json:"tool_input"`
	}
	json.NewDecoder(os.Stdin).Decode(&in)
	if in.ToolName != "Bash" {
		return 0
	}
	id, _ := adapter.FindTask(in.Cwd)
	if id == "" {
		return 0
	}
	ok, why := adapter.CommitAllowed(in.ToolInput.Command, task(call(home, core.Worker, "show", map[string]string{"id": id})))
	if ok {
		return 0
	}
	out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": why}})
	fmt.Println(string(out))
	return 0
}

func report(t core.Task) int {
	show(t)
	switch t.State {
	case core.AwaitingSignoff, core.Approved: // approved: the gate signed it itself
		return 0
	case core.Rework:
		return 2
	default:
		return 3
	}
}

func show(t core.Task) {
	mark := map[core.State]string{core.AwaitingSignoff: "✓", core.Approved: "✓✓", core.Rework: "✗", core.Stuck: "■", core.UnderReview: "?"}[t.State]
	fmt.Printf("%s %s %s (round %d/%d) — %s\n", mark, t.ID, t.State, t.Round, t.MaxRounds, t.Title)
	n := 0
	for i, r := range t.Reviews {
		if r.Mode == "human" && i > 0 && t.Reviews[i-1].Decision == "escalated" {
			fmt.Printf("      → %s by a human\n", r.Decision) // the decision on the escalated objection above
			continue
		}
		n++
		fmt.Printf("    objection #%d %s (%s", n, r.Decision, r.Mode)
		if r.Judge != "" {
			fmt.Printf(", judge %s", r.Judge)
		}
		fmt.Printf("): %s\n", r.Why)
		if len(r.Answers) > 0 {
			fmt.Printf("      check_contradicts_spec %.2f · spec_is_explicit %.2f · objection_self_serving %.2f · judge impact %s (%.2f) · declared %s\n",
				r.Answers["check_contradicts_spec"], r.Answers["spec_is_explicit"], r.Answers["objection_self_serving"], r.JudgeImpact, r.Answers["impact_confidence"], r.Declared)
		}
		for _, f := range r.Facts {
			fmt.Printf("      · %s\n", f)
		}
	}
	for _, v := range t.Verdicts {
		if strings.HasPrefix(v.Reason, "suspended") {
			fmt.Printf("    ~ %s: %s\n", v.Guard, v.Reason)
			continue
		}
		if v.Pass {
			fmt.Printf("    ✓ %s\n", v.Guard)
		} else {
			fmt.Printf("    ✗ %s: %s\n", v.Guard, v.Reason)
		}
	}
	if t.SignedBy != "" {
		fmt.Printf("    signed by %s\n", t.SignedBy)
	}
	if t.Reason != "" && t.State != core.Rework {
		fmt.Printf("    → %s\n", t.Reason)
	}
	if dl := t.Delivery; dl != nil {
		mark := "✓"
		if !dl.OK {
			mark = "✗"
		}
		fmt.Printf("    %s delivered by %s: %s\n", mark, dl.By, dl.Detail)
	}
}

// readRole uses the admin socket if this user can reach it, otherwise the worker socket.
func readRole(home string) core.Role {
	if c, err := net.Dial("unix", daemon.SocketPath(home, core.Admin)); err == nil {
		c.Close()
		return core.Admin
	}
	return core.Worker
}

func call(home string, role core.Role, cmd string, args map[string]string) json.RawMessage {
	sock := daemon.SocketPath(home, role)
	var r daemon.Response
	c, err := net.Dial("unix", sock)
	if err != nil {
		// A sandboxed builder reaches no socket: it talks to the gate through its workdir.
		wd, _ := os.Getwd()
		_, workdir := adapter.FindTask(wd)
		if role != core.Worker || workdir == "" {
			die("cannot reach the atom gate at %s (%v). Is `atom daemon` running?", sock, err)
		}
		r, err = daemon.SpoolCall(workdir, daemon.Request{Cmd: cmd, Args: args}, 30*time.Minute)
		if err != nil {
			die("cannot reach the atom gate: no socket (%v), and through %s/.atom/spool: %v", sock, workdir, err)
		}
	} else {
		defer c.Close()
		check(json.NewEncoder(c).Encode(daemon.Request{Cmd: cmd, Args: args}))
		check(json.NewDecoder(c).Decode(&r))
	}
	if !r.OK {
		die("atom: %s", r.Error)
	}
	return r.Data
}

func task(raw json.RawMessage) core.Task {
	var t core.Task
	decode(raw, &t)
	return t
}

func decode(raw json.RawMessage, v any) { check(json.Unmarshal(raw, v)) }

func parseFlags(args []string) (map[string]string, []string) {
	flags, pos := map[string]string{}, []string{}
	for i := 0; i < len(args); i++ {
		if strings.HasPrefix(args[i], "--") && i+1 < len(args) {
			flags[strings.TrimPrefix(args[i], "--")] = args[i+1]
			i++
		} else {
			pos = append(pos, args[i])
		}
	}
	return flags, pos
}

func abs(p string) string {
	a, err := filepath.Abs(p)
	check(err)
	return a
}

func need(args []string, n int, u string) {
	if len(args) < n {
		die("usage: %s", u)
	}
}

func check(err error) {
	if err != nil {
		die("atom: %v", err)
	}
}

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
	os.Exit(1)
}

// runRunner polls the gate, starts builder sessions through a launcher and closes them when
// their task is finished. Every start and stop is recorded in the ledger ("worker_started",
// "worker_stopped") before the launcher runs, so a crash never starts the same builder twice.
// runner.json is read on every tick: max_concurrent and the launcher can change while it runs.
func runRunner(home string, once, dry bool) int {
	var last runner.Config
	sessions := map[string]runner.Session{}
	asked := map[string]time.Time{}
	for first := true; ; first = false {
		var cfg runner.Config
		if b, err := os.ReadFile(filepath.Join(home, "runner.json")); err == nil {
			if err := json.Unmarshal(b, &cfg); err != nil {
				fmt.Fprintf(os.Stderr, "runner.json: %v (keeping the previous settings)\n", err)
				cfg = last
			}
		}
		cfg = cfg.WithDefaults()
		if cfg.Launcher == "" && !dry {
			die("no launcher: set \"launcher\" in %s/runner.json", home)
		}
		if first || cfg != last {
			fmt.Fprintf(os.Stderr, "atom run: launcher %q, max %d sessions, idle %d min\n", cfg.Launcher, cfg.MaxConcurrent, cfg.IdleMinutes)
		}
		last = cfg
		var ts []core.Task
		decode(call(home, core.Admin, "list", nil), &ts)
		// Ask the launcher about live builder sessions, at most once a minute per task.
		for _, t := range ts {
			if !t.WorkerLive || (t.State != core.Working && t.State != core.Rework) {
				delete(sessions, t.ID)
				continue
			}
			if time.Since(asked[t.ID]) >= time.Minute && !dry {
				sessions[t.ID] = sessionStatus(home, cfg.Launcher, t)
				asked[t.ID] = time.Now()
			}
		}
		for _, a := range runner.Decide(ts, sessions, time.Now().UTC(), cfg) {
			verb := a.Kind
			if dry {
				verb = "would " + a.Kind
			}
			fmt.Printf("%s %s %s (%s)\n", time.Now().Format("15:04:05"), verb, a.Task.ID, a.Why)
			if dry {
				continue
			}
			if a.Kind == "give_up" {
				call(home, core.Admin, "gave_up", map[string]string{"id": a.Task.ID, "note": a.Why})
				continue
			}
			if a.Kind == "stop" {
				call(home, core.Admin, "worker_stopped", map[string]string{"id": a.Task.ID, "note": a.Why})
				launch(home, cfg.Launcher, a.Task, "stop", "")
				if a.GiveUp {
					call(home, core.Admin, "gave_up", map[string]string{"id": a.Task.ID, "note": a.Why})
				}
				continue
			}
			delete(sessions, a.Task.ID) // a fresh session: ask about it only after a minute
			asked[a.Task.ID] = time.Now()
			call(home, core.Admin, "worker_started", map[string]string{"id": a.Task.ID, "note": a.Why})
			call(home, core.Worker, "pull", map[string]string{"id": a.Task.ID})
			cur := task(call(home, core.Admin, "show", map[string]string{"id": a.Task.ID}))
			promptFile := filepath.Join(cur.Workdir, ".atom", "prompt.md")
			os.WriteFile(promptFile, []byte(runner.Prompt(cur)), 0o644)
			// A launcher that sees the session could not run unattended says "blocked <reason>"
			// and opens nothing: the task goes to the human now, not after idle_minutes.
			out, err := launchOutput(home, cfg.Launcher, cur, "start", promptFile)
			if f := strings.Fields(out); len(f) > 0 && f[0] == "blocked" {
				why := "blocked: " + strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out), "blocked"))
				fmt.Printf("%s give_up %s (%s)\n", time.Now().Format("15:04:05"), cur.ID, why)
				call(home, core.Admin, "worker_stopped", map[string]string{"id": cur.ID, "note": why})
				call(home, core.Admin, "gave_up", map[string]string{"id": cur.ID, "note": why})
				continue
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "  launcher start failed for %s: %v %s\n", cur.ID, err, out)
			}
		}
		if once || dry {
			return 0
		}
		time.Sleep(5 * time.Second)
	}
}

// sessionStatus asks `<launcher> status`. It prints "active <unix seconds of last output>",
// "gone", or "blocked <reason>" (the session waits for an answer). Anything else means unknown.
func sessionStatus(home, launcher string, t core.Task) runner.Session {
	out, err := launchOutput(home, launcher, t, "status", "")
	if err != nil {
		return runner.Session{}
	}
	f := strings.Fields(out)
	switch {
	case len(f) == 1 && f[0] == "gone":
		return runner.Session{Known: true, Gone: true}
	case len(f) > 1 && f[0] == "blocked":
		return runner.Session{Known: true, Blocked: strings.Join(f[1:], " ")}
	case len(f) == 2 && f[0] == "active":
		var sec int64
		if _, err := fmt.Sscan(f[1], &sec); err == nil && sec > 0 {
			return runner.Session{Known: true, LastActive: time.Unix(sec, 0).UTC()}
		}
	}
	return runner.Session{}
}

// launch runs the launcher: `<launcher> start` opens a builder session, `<launcher> stop` closes
// it. ATOM_LAUNCH_STATE is a directory inside ATOM_HOME, out of the builder's reach, where the
// launcher keeps what it needs to find the session again (a terminal handle, a pid).
func launch(home, launcher string, t core.Task, action, promptFile string) {
	if out, err := launchOutput(home, launcher, t, action, promptFile); err != nil {
		fmt.Fprintf(os.Stderr, "  launcher %s failed for %s: %v %s\n", action, t.ID, err, out)
	}
}

func launchOutput(home, launcher string, t core.Task, action, promptFile string) (string, error) {
	state := filepath.Join(home, "run", "launch", t.ID)
	if err := os.MkdirAll(state, 0o700); err != nil {
		return "", err
	}
	cmd := exec.Command(filepath.Join(home, "launchers", launcher), action)
	cmd.Dir = t.Workdir
	cmd.Env = append(os.Environ(), "ATOM_HOME="+home, "ATOM_TASK_ID="+t.ID, "ATOM_TITLE="+t.Title,
		"ATOM_WORKDIR="+t.Workdir, "ATOM_PROMPT_FILE="+promptFile, "ATOM_LAUNCH_STATE="+state, "ATOM_LAUNCH_ACTION="+action)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return strings.TrimSpace(stderr.String() + " " + string(out)), err
	}
	return strings.TrimSpace(string(out)), nil
}

// runWait blocks until something a human must hear about appears, prints it and exits.
// Polling the local socket costs nothing; the session that runs it in the background costs
// nothing either until it exits.
func runWait(home, seenFile string) int {
	// One waiter per seen file: a second one would report the same news twice.
	check(os.MkdirAll(filepath.Dir(seenFile), 0o755))
	lock, err := os.OpenFile(seenFile+".lock", os.O_RDWR|os.O_CREATE, 0o644)
	check(err)
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		pid, _ := os.ReadFile(seenFile + ".lock")
		fmt.Printf("already waiting: another atom wait (pid %s) watches %s. This one exits; do not start another.\n",
			strings.TrimSpace(string(pid)), seenFile)
		return 0
	}
	lock.Truncate(0)
	lock.WriteAt([]byte(strconv.Itoa(os.Getpid())), 0)
	seen := map[string]bool{}
	if b, err := os.ReadFile(seenFile); err == nil {
		var keys []string
		json.Unmarshal(b, &keys)
		for _, k := range keys {
			seen[k] = true
		}
	}
	for {
		var ts []core.Task
		decode(call(home, core.Admin, "list", nil), &ts)
		if items := watch.New(ts, seen); len(items) > 0 {
			for _, it := range items {
				fmt.Println(watch.Line(it))
				seen[it.Key] = true
			}
			keys := make([]string, 0, len(seen))
			for k := range seen {
				keys = append(keys, k)
			}
			b, _ := json.Marshal(keys)
			check(os.MkdirAll(filepath.Dir(seenFile), 0o755))
			check(os.WriteFile(seenFile, b, 0o644))
			return 0
		}
		time.Sleep(2 * time.Second)
	}
}

// runStats reads the ledger directly: it is append-only, so reading while the daemon writes is safe
// (a half-written last line is skipped).
func runStats(home string) int {
	f, err := os.Open(filepath.Join(home, "events.jsonl"))
	check(err)
	defer f.Close()
	var events []core.Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var e core.Event
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			events = append(events, e)
		}
	}
	check(sc.Err())
	fmt.Print(stats.Print(stats.Compute(events)))
	return 0
}
