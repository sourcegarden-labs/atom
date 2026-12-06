// Package core is the atom state machine. It is pure: no I/O, no clock, no guards.
// Every state change in atom is an Event applied through Apply. Apply is the only
// place that decides whether a transition is allowed and who may trigger it.
package core

import (
	"fmt"
	"strings"
	"time"
)

type State string

const (
	Open            State = "open"             // created, acceptance frozen, nobody working yet
	Working         State = "working"          // a worker pulled the task
	Submitted       State = "submitted"        // snapshot taken, guards running
	Rework          State = "rework"           // a guard failed, budget left
	AwaitingSignoff State = "awaiting_signoff" // all guards passed, a human must sign
	Approved        State = "approved"         // signed by a human: this is "done"
	Stuck           State = "stuck"            // budget exhausted or escalated: a human decides
	UnderReview     State = "under_review"     // the worker objected to a check; an independent judge reviews it
)

// Delivery records what happened when approved work was handed over (e.g. committed).
type Delivery struct {
	OK     bool   `json:"ok"`
	By     string `json:"by"`
	Detail string `json:"detail"`
}

// Review is the record of an objection: deterministic facts, the judge's answers, and the
// decision the policy (code, not the judge) took from them.
type Review struct {
	Decision    string             `json:"decision"` // upheld | overruled | escalated
	Mode        string             `json:"mode"`     // live | shadow | human
	Judge       string             `json:"judge,omitempty"`
	Contested   []string           `json:"contested,omitempty"`
	Answers     map[string]float64 `json:"answers,omitempty"`
	JudgeImpact string             `json:"judge_impact,omitempty"`
	Declared    string             `json:"declared_impact,omitempty"`
	Facts       []string           `json:"facts,omitempty"`
	Why         string             `json:"why"`
	// JudgeWould: on an escalated objection, what the judge alone would have decided (upheld |
	// overruled | escalated). Compared with the human's decision, it measures the judge.
	JudgeWould string `json:"judge_would,omitempty"`
}

type Role string

const (
	Admin  Role = "admin"  // a human: creates tasks, signs, rejects
	Worker Role = "worker" // any agent (or person) doing the work: pull, submit, object
	System Role = "system" // the daemon itself: records guard verdicts
)

type Verdict struct {
	Guard  string `json:"guard"`
	Pass   bool   `json:"pass"`
	Reason string `json:"reason,omitempty"`
}

type Event struct {
	Seq           int       `json:"seq"`
	Time          time.Time `json:"time"`
	Task          string    `json:"task"`
	Kind          string    `json:"kind"` // created | pulled | submitted | judged | signed | rejected | objected | reviewed | delivered | worker_started | worker_stopped | gave_up
	Role          Role      `json:"role"`
	Type          string    `json:"type,omitempty"`
	Title         string    `json:"title,omitempty"`
	Workdir       string    `json:"workdir,omitempty"`
	MaxRounds     int       `json:"max_rounds,omitempty"`
	AcceptanceSHA string    `json:"acceptance_sha,omitempty"`
	Version       string    `json:"version,omitempty"` // content hash of a frozen snapshot
	Reason        string    `json:"reason,omitempty"`
	Verdicts      []Verdict `json:"verdicts,omitempty"`
	Contested     []string  `json:"contested,omitempty"`
	Review        *Review   `json:"review,omitempty"`
	Delivery      *Delivery `json:"delivery,omitempty"`
	// Signoff on a judged event: "auto" means the gate's sign-off policy approved a passing
	// result itself; anything else leaves it to a human. Reason says why.
	Signoff string `json:"signoff,omitempty"`
}

type Task struct {
	ID            string    `json:"id"`
	Type          string    `json:"type"`
	Title         string    `json:"title"`
	Workdir       string    `json:"workdir"`
	State         State     `json:"state"`
	Round         int       `json:"round"`
	MaxRounds     int       `json:"max_rounds"`
	AcceptanceSHA string    `json:"acceptance_sha"`
	Baseline      string    `json:"baseline"`          // version of the workdir when the task was created
	Version       string    `json:"version,omitempty"` // last submitted version
	Reason        string    `json:"reason,omitempty"`
	Verdicts      []Verdict `json:"verdicts,omitempty"`
	Contested     []string  `json:"contested,omitempty"`
	Suspended     []string  `json:"suspended,omitempty"` // guards lifted for this task by an upheld objection
	Reviews       []Review  `json:"reviews,omitempty"`   // every review of every objection, in order
	Delivery      *Delivery `json:"delivery,omitempty"`
	SignedBy      string    `json:"signed_by,omitempty"` // human | gate
	Rejections    int       `json:"rejections,omitempty"`
	// NeedsWorker: nobody is working on it and somebody should (new, or sent back by a human or a
	// review). A worker's own rework does not set it: that worker is still on it.
	NeedsWorker  bool `json:"needs_worker"`
	WorkerStarts int  `json:"worker_starts"`
	// WorkerLive: the runner started a builder session for this task and has not stopped it yet.
	WorkerLive bool `json:"worker_live,omitempty"`
	// StartsSinceProgress: builder sessions started since the last submission or objection.
	// The runner gives up after a few, so a session that cannot work never loops unnoticed.
	StartsSinceProgress int       `json:"starts_since_progress,omitempty"`
	Created             time.Time `json:"created"`
	Updated             time.Time `json:"updated"`
}

// Clone returns a deep copy, so callers can validate an event without touching live state.
func (t *Task) Clone() *Task {
	c := *t
	c.Verdicts = append([]Verdict(nil), t.Verdicts...)
	c.Contested = append([]string(nil), t.Contested...)
	c.Suspended = append([]string(nil), t.Suspended...)
	c.Reviews = append([]Review(nil), t.Reviews...)
	if t.Delivery != nil {
		dl := *t.Delivery
		c.Delivery = &dl
	}
	return &c
}

// Apply validates e against the current state and, only if allowed, mutates tasks.
func Apply(tasks map[string]*Task, e Event) error {
	t := tasks[e.Task]
	if e.Kind == "created" {
		if t != nil {
			return fmt.Errorf("task %s already exists", e.Task)
		}
		if e.Role != Admin {
			return fmt.Errorf("%s may not create tasks", e.Role)
		}
		if e.MaxRounds < 1 {
			return fmt.Errorf("max_rounds must be at least 1")
		}
		if e.AcceptanceSHA == "" {
			return fmt.Errorf("a task needs frozen acceptance criteria")
		}
		tasks[e.Task] = &Task{ID: e.Task, Type: e.Type, Title: e.Title, Workdir: e.Workdir, State: Open,
			MaxRounds: e.MaxRounds, AcceptanceSHA: e.AcceptanceSHA, Baseline: e.Version, NeedsWorker: true, Created: e.Time, Updated: e.Time}
		return nil
	}
	if t == nil {
		return fmt.Errorf("unknown task %s", e.Task)
	}
	need := func(roles []Role, from ...State) error {
		ok := false
		for _, r := range roles {
			ok = ok || e.Role == r
		}
		if !ok {
			return fmt.Errorf("%s may not %s (only %v)", e.Role, verb(e.Kind), roles)
		}
		for _, s := range from {
			if t.State == s {
				return nil
			}
		}
		return fmt.Errorf("cannot %s %s: state is %s", verb(e.Kind), t.ID, t.State)
	}
	switch e.Kind {
	case "pulled":
		if err := need(only(Worker), Open, Working, Rework); err != nil {
			return err
		}
		if t.State == Open {
			t.State = Working
		}
		t.NeedsWorker = false
	case "submitted":
		// System may resubmit the current work after an objection was upheld.
		if err := need([]Role{Worker, System}, Working, Rework); err != nil {
			return err
		}
		t.Round++
		if e.Version == "" {
			return fmt.Errorf("a submission needs a frozen version")
		}
		t.Version, t.Verdicts, t.State = e.Version, nil, Submitted
		if e.Role == Worker {
			t.StartsSinceProgress = 0
		}
	case "judged":
		if err := need(only(System), Submitted); err != nil {
			return err
		}
		if len(e.Verdicts) == 0 {
			return fmt.Errorf("a judgement needs at least one verdict")
		}
		t.Verdicts = append([]Verdict(nil), e.Verdicts...)
		var failed []string
		for _, v := range e.Verdicts {
			if !v.Pass {
				failed = append(failed, v.Guard+": "+v.Reason)
			}
		}
		switch {
		case len(failed) == 0 && e.Signoff == "auto":
			// The type's sign-off policy lets the gate approve a passing result itself.
			t.State, t.Reason, t.SignedBy = Approved, e.Reason, "gate"
		case len(failed) == 0:
			t.State, t.Reason = AwaitingSignoff, e.Reason
		case t.Round >= t.MaxRounds:
			t.State, t.Reason = Stuck, fmt.Sprintf("budget exhausted after %d round(s): %s", t.Round, strings.Join(failed, "; "))
		default:
			t.State, t.Reason = Rework, strings.Join(failed, "; ")
		}
	case "signed":
		if err := need(only(Admin), AwaitingSignoff); err != nil {
			return err
		}
		t.State, t.Reason, t.SignedBy = Approved, "", "human"
	case "rejected":
		if err := need(only(Admin), AwaitingSignoff, Stuck); err != nil {
			return err
		}
		// A human sends it back: fresh budget, the human's reason is the new feedback.
		t.State, t.Round, t.Reason = Rework, 0, "rejected by human: "+e.Reason
		t.StartsSinceProgress = 0
		t.Rejections++
		t.NeedsWorker = true
	case "objected":
		if err := need(only(Worker), Working, Rework); err != nil {
			return err
		}
		// The worker says a check is wrong. Never resolved by the worker: a judge or a human checks the check.
		t.State, t.Reason = UnderReview, "worker objects: "+e.Reason
		t.StartsSinceProgress = 0
		t.Contested = append([]string(nil), e.Contested...)
	case "reviewed":
		if e.Review == nil {
			return fmt.Errorf("a review needs a decision")
		}
		r := *e.Review
		switch {
		case e.Role == System && t.State == UnderReview:
		case e.Role == Admin && (t.State == UnderReview || t.State == Stuck) && r.Decision == "upheld":
		default:
			return fmt.Errorf("%s may not review %s in state %s", e.Role, t.ID, t.State)
		}
		t.Reviews = append(t.Reviews, r)
		switch r.Decision {
		case "upheld":
			if len(r.Contested) == 0 {
				return fmt.Errorf("upholding needs the checks to suspend")
			}
			for _, g := range r.Contested {
				if !contains(t.Suspended, g) {
					t.Suspended = append(t.Suspended, g)
				}
			}
			t.State, t.Reason = Rework, "objection upheld, suspended: "+strings.Join(r.Contested, ", ")
		case "overruled":
			t.Round++ // an objection costs a round, so objecting is not a free way out
			if t.Round >= t.MaxRounds {
				t.State, t.Reason = Stuck, "objection overruled, budget exhausted: "+r.Why
			} else {
				t.State, t.Reason = Rework, "objection overruled: "+r.Why
				t.NeedsWorker = true // the objecting worker usually stopped
			}
		case "escalated":
			t.State, t.Reason = Stuck, "objection escalated to a human: "+r.Why
		default:
			return fmt.Errorf("unknown review decision %q", r.Decision)
		}
	case "worker_started":
		if err := need(only(Admin), Open, Working, Rework); err != nil {
			return err
		}
		t.NeedsWorker = false
		t.WorkerStarts++
		t.WorkerLive = true
		t.StartsSinceProgress++
	case "gave_up":
		// The runner stops starting builders: several sessions in a row did not get anywhere.
		// A human decides (reject = try again with a hint).
		if err := need(only(Admin), Open, Working, Rework); err != nil {
			return err
		}
		if t.WorkerLive {
			return fmt.Errorf("stop the builder session of %s first", t.ID)
		}
		// "blocked: ..." (a session waits for an answer nobody unattended can give) stays as it is.
		reason := e.Reason
		if !strings.HasPrefix(reason, "blocked: ") {
			reason = "no progress: " + reason
		}
		t.State, t.Reason, t.NeedsWorker = Stuck, reason, false
	case "retried":
		// A human fixed what stopped the builders (e.g. trusted the folder) and lets the runner try
		// again. Not a rejection: the work was never judged wrong.
		if err := need(only(Admin), Stuck); err != nil {
			return err
		}
		if !strings.HasPrefix(t.Reason, "no progress: ") && !strings.HasPrefix(t.Reason, "blocked: ") {
			return fmt.Errorf("%s is stuck for a decision about the work (%s): sign, uphold or reject it", t.ID, t.Reason)
		}
		t.State, t.Reason = Open, ""
		if t.Version != "" {
			t.State = Rework
		}
		t.NeedsWorker, t.StartsSinceProgress = true, 0
	case "worker_stopped":
		// The runner closed a builder session: its task is finished or the session gets replaced.
		// Bookkeeping only: it does not count as a change of the task (Updated stays).
		if e.Role != Admin {
			return fmt.Errorf("%s may not stop a worker (only [admin])", e.Role)
		}
		if !t.WorkerLive {
			return fmt.Errorf("no live worker recorded for %s", t.ID)
		}
		t.WorkerLive = false
		if t.State == Open || t.State == Working || t.State == Rework {
			t.NeedsWorker = true // nobody works on it any more, somebody should
		}
		return nil
	case "delivered":
		if err := need(only(System), Approved); err != nil {
			return err
		}
		if e.Delivery == nil {
			return fmt.Errorf("a delivery needs a result")
		}
		dl := *e.Delivery
		t.Delivery = &dl
	default:
		return fmt.Errorf("unknown event kind %q", e.Kind)
	}
	t.Updated = e.Time
	return nil
}

func only(r Role) []Role { return []Role{r} }

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func verb(kind string) string {
	return map[string]string{"pulled": "pull", "submitted": "submit", "judged": "judge",
		"signed": "sign", "rejected": "reject", "objected": "object", "reviewed": "review", "delivered": "deliver", "worker_started": "start a worker for", "worker_stopped": "stop the worker of", "gave_up": "give up on"}[kind]
}
