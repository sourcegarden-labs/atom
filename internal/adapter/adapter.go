// Package adapter holds the agent-side rules as pure functions, so they are testable.
// The Claude Code plugin calls them through `atom hook stop` and `atom hook pretool`.
package adapter

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/sourcegarden-labs/atom/internal/core"
)

// Stop decides what happens when the agent wants to end its turn.
// "Done" is `atom submit`, a deliberate act. The hook never submits by itself.
// Unsubmitted changes block the stop once per state of the files, so a question
// in the middle of the work costs one reminder, not a round.
func Stop(t core.Task, current, remindedFor string) (block bool, msg string) {
	if t.State != core.Working && t.State != core.Rework {
		return false, ""
	}
	last := t.Version
	if last == "" {
		last = t.Baseline
	}
	if current == last || current == remindedFor {
		return false, ""
	}
	return true, fmt.Sprintf("atom: task %s has changes that are not submitted. If the work is finished, run `atom submit %s` "+
		"and read the verdict. If it is not finished, say what is missing; you may stop then.", t.ID, t.ID)
}

var reCommit = regexp.MustCompile(`(^|[;&|(\s])git(\s+-[^\s]+(\s+[^\s-][^\s]*)?)*\s+(commit|push|merge|rebase|cherry-pick|am|tag)\b`)

// CommitAllowed: the history stays clean. Inside a task, an agent may only commit once the
// work is approved (gate passed and a human signed).
func CommitAllowed(cmd string, t core.Task) (bool, string) {
	if !reCommit.MatchString(cmd) || t.State == core.Approved {
		return true, ""
	}
	return false, fmt.Sprintf("atom: no commits while %s is %s. Commits happen only after the gate passed and a human signed. "+
		"Submit your work with `atom submit %s` instead.", t.ID, t.State, t.ID)
}

// FindTask walks up from dir to the nearest .atom/task. Returns the task id and the workdir.
func FindTask(dir string) (id, workdir string) {
	for d := dir; ; d = filepath.Dir(d) {
		if b, err := os.ReadFile(filepath.Join(d, ".atom", "task")); err == nil {
			return strings.TrimSpace(string(b)), d
		}
		if d == filepath.Dir(d) {
			return "", ""
		}
	}
}
