// Package runner decides which tasks need a fresh builder session. It is code, not an agent:
// it reacts to states in the ledger and never judges work. Whoever creates the tasks (a human, an
// agent) is not its business; it only starts builders for them and closes their sessions when they are finished.
package runner

import (
	"fmt"
	"strings"
	"time"

	"github.com/sourcegarden-labs/atom/internal/core"
)

type Config struct {
	Launcher      string `json:"launcher"`       // executable in ATOM_HOME/launchers/
	MaxConcurrent int    `json:"max_concurrent"` // worker sessions at once
	IdleMinutes   int    `json:"idle_minutes"`   // a session without activity this long counts as gone
	MaxStarts     int    `json:"max_starts"`     // sessions in a row without progress before the runner gives up
}

func (c Config) WithDefaults() Config {
	if c.MaxConcurrent < 1 {
		c.MaxConcurrent = 2
	}
	if c.IdleMinutes < 1 {
		c.IdleMinutes = 15
	}
	if c.MaxStarts < 1 {
		c.MaxStarts = 2
	}
	return c
}

// Session is what a launcher's `status` says about a live builder session.
// Unknown (the launcher cannot tell): the runner goes by the ledger alone.
type Session struct {
	Known      bool
	Gone       bool      // the session no longer exists
	LastActive time.Time // last output of the session
	// Blocked: the session waits for an answer an unattended run cannot give (folder trust, login,
	// a permission prompt). Starting it again would block again, so the runner gives up at once.
	Blocked string
}

// StopGrace: how long a finished builder keeps its session, so it can write its last words.
const StopGrace = 30 * time.Second

type Action struct {
	Kind   string // start | stop | give_up
	Task   core.Task
	Why    string
	GiveUp bool // with stop: give up right after, the next session would block the same way
}

// Decide returns what to do now: stop builder sessions that are finished or must be replaced,
// start builders for tasks that need one (oldest first, within the concurrency limit), and give
// up on tasks whose last sessions made no progress, so a human hears about it.
// A task never gets a second session while one is live: a replacement is stopped first and
// started on a later tick. sessions may be nil.
func Decide(tasks []core.Task, sessions map[string]Session, now time.Time, c Config) []Action {
	c = c.WithDefaults()
	idle := time.Duration(c.IdleMinutes) * time.Minute
	// silent: no submission, objection or other event in the ledger, and (where the launcher can
	// tell) no output from the session either, for idle; or the session is gone.
	silent := func(t core.Task) (bool, string) {
		if t.State != core.Working && t.State != core.Rework {
			return false, ""
		}
		last := t.Updated
		if s, ok := sessions[t.ID]; ok && s.Known && t.WorkerLive {
			if s.Gone {
				return true, "session gone"
			}
			if s.LastActive.After(last) {
				last = s.LastActive
			}
		}
		if d := now.Sub(last); d >= idle {
			return true, fmt.Sprintf("no activity for %s", d.Round(time.Minute))
		}
		return false, ""
	}
	var out []Action
	active := 0
	for _, t := range tasks {
		quiet, why := silent(t)
		switch {
		case t.WorkerLive && finished(t.State):
			if now.Sub(t.Updated) >= StopGrace {
				out = append(out, Action{Kind: "stop", Task: t, Why: "finished: " + string(t.State)})
			}
		case t.WorkerLive && (t.State == core.Working || t.State == core.Rework) && sessions[t.ID].Blocked != "":
			out = append(out, Action{Kind: "stop", Task: t, Why: "blocked: " + sessions[t.ID].Blocked, GiveUp: true})
		case t.WorkerLive && t.NeedsWorker:
			out = append(out, Action{Kind: "stop", Task: t, Why: "replaced: " + sentBack(t)})
			active++ // until it is gone
		case t.WorkerLive && quiet:
			out = append(out, Action{Kind: "stop", Task: t, Why: "replaced: " + why})
			active++
		case t.WorkerLive:
			active++
		case !t.NeedsWorker && (t.State == core.Working || t.State == core.Rework || t.State == core.Submitted) && !quiet:
			active++ // a builder somebody started by hand
		}
	}
	for _, t := range tasks {
		if t.WorkerLive {
			continue
		}
		var why string
		quiet, qwhy := silent(t)
		switch {
		case t.State == core.Open || ((t.State == core.Working || t.State == core.Rework) && t.NeedsWorker):
			why = "needs a worker"
			if t.State == core.Rework {
				why = "sent back: " + t.Reason
			}
		case quiet:
			why = "worker silent: " + qwhy
		default:
			continue
		}
		if t.StartsSinceProgress >= c.MaxStarts {
			out = append(out, Action{Kind: "give_up", Task: t,
				Why: fmt.Sprintf("%d builder session(s) in a row ended without a submission or objection", t.StartsSinceProgress)})
			continue
		}
		if active >= c.MaxConcurrent {
			continue
		}
		out = append(out, Action{Kind: "start", Task: t, Why: why})
		active++
	}
	return out
}

// finished: the builder's part is over (the gate passed, a human signed, or a human must decide).
func finished(s core.State) bool {
	return s == core.AwaitingSignoff || s == core.Approved || s == core.Stuck
}

func sentBack(t core.Task) string {
	if t.Reason != "" {
		return t.Reason
	}
	return "needs a fresh worker"
}

// Prompt is what a fresh builder session is told. Everything else it reads from the task.
func Prompt(t core.Task) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are the builder for atom task %s: %s.\n", t.ID, t.Title)
	b.WriteString("Read .atom/ACCEPTANCE.md first. Work until the task is done, then run `atom submit " + t.ID + "` and fix what the verdict says.\n")
	b.WriteString("If you believe a check is wrong, do not work around it: run `atom object " + t.ID + " \"<reason>\"`.\n")
	b.WriteString("Do not commit. Commits happen after a human signed.\n")
	if t.Reason != "" && (t.State == core.Rework || t.State == core.Working) {
		b.WriteString("\nWhere it stands: " + t.Reason + "\n")
	}
	return b.String()
}
