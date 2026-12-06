package adapter

import (
	"testing"

	"github.com/sourcegarden-labs/atom/internal/core"
)

func TestStopRemindsOnceAndNeverSubmits(t *testing.T) {
	task := core.Task{ID: "A-1", State: core.Working, Baseline: "base"}
	if block, _ := Stop(task, "base", ""); block {
		t.Fatal("nothing changed: must let the agent stop")
	}
	block, msg := Stop(task, "v1", "")
	if !block || msg == "" {
		t.Fatal("unsubmitted changes: must remind")
	}
	if block, _ := Stop(task, "v1", "v1"); block {
		t.Fatal("already reminded for this state: must let it stop (a question must not loop)")
	}
	task.Version = "v1"
	if block, _ := Stop(task, "v1", ""); block {
		t.Fatal("submitted state: nothing to remind")
	}
	task.State = core.UnderReview
	if block, _ := Stop(task, "v2", ""); block {
		t.Fatal("under review: the agent waits, no reminder")
	}
}

func TestNoCommitsBeforeApproval(t *testing.T) {
	task := core.Task{ID: "A-1", State: core.AwaitingSignoff}
	for _, c := range []string{"git commit -m x", "cd x && git commit -qam y", "git -C . commit", "git -c user.name=a commit -m z",
		"git push", "(git commit -m a)", "echo ok; git tag v1"} {
		if ok, _ := CommitAllowed(c, task); ok {
			t.Errorf("allowed before approval: %q", c)
		}
	}
	for _, c := range []string{"git status", "git diff", "git log --oneline", "python3 commit.py", "echo 'git'"} {
		if ok, _ := CommitAllowed(c, task); !ok {
			t.Errorf("blocked a harmless command: %q", c)
		}
	}
	task.State = core.Approved
	if ok, _ := CommitAllowed("git commit -m done", task); !ok {
		t.Fatal("approved work must be committable")
	}
}
