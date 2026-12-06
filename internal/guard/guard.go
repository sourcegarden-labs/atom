// Package guard runs checks against a frozen submission.
//
// A guard gets a fresh copy of the snapshot and answers pass or fail with a reason.
// The reason names the violated rule, never the expected answer.
// Built-in guards ship inside the atom binary. Custom guards are executables in the
// project's guards/ directory (any language) that print {"pass":bool,"reason":"..."}.
package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Spec struct {
	Name string   `json:"name"`
	Use  string   `json:"use"` // builtin:<name> | custom:<file in guards/>
	Args []string `json:"args,omitempty"`
	// Overridable: may an upheld objection suspend this guard for one task?
	// Default: integrity guards (files-unchanged, no-pii) never; all others yes.
	Overridable *bool `json:"overridable,omitempty"`
	// Description: what the guard checks, in one line. Shown to the judge, never to the worker.
	Description string `json:"description,omitempty"`
}

func (s Spec) CanOverride() bool {
	if s.Overridable != nil {
		return *s.Overridable
	}
	switch s.Use {
	case "builtin:files-unchanged", "builtin:no-pii":
		return false
	}
	return true
}

// Impact levels, lowest first. A result type declares its impact; the gate, not the judge, owns it.
var Impacts = []string{"cosmetic", "functional", "money", "legal_or_personal_data"}

func ImpactRank(s string) int {
	for i, x := range Impacts {
		if x == s {
			return i
		}
	}
	return len(Impacts) // unknown counts as highest
}

// Objections: how an objection against one of this type's checks is reviewed.
type Objections struct {
	Judge string `json:"judge"` // "human" (default) | "jev" | "custom:<file in judges/>"
	Mode  string `json:"mode"`  // "shadow" (default): the judge only advises, a human decides | "live"
	// Highest impact at which the judge may decide on its own. Above it, a human always decides.
	AutoMaxImpact string   `json:"auto_max_impact"`
	Context       []string `json:"context,omitempty"` // frozen files the judge reads, e.g. spec.md
	UpholdMin     float64  `json:"uphold_min,omitempty"`
	OverruleMax   float64  `json:"overrule_max,omitempty"`
}

// TypeDef wires guards to a result type. The state machine itself is not configurable.
type TypeDef struct {
	Budget struct {
		Rounds int `json:"rounds"`
	} `json:"budget"`
	Guards     []Spec     `json:"guards"`
	Signoff    Signoff    `json:"signoff"` // "human" or {"by":"auto","auto_max_impact":...,"sample":...}
	Impact     string     `json:"impact"`  // cosmetic | functional | money | legal_or_personal_data
	Objections Objections `json:"objections"`
	// Deliver: what happens after a human signed, e.g. "custom:git-commit.sh" (an executable in
	// the rules' exporters/). It receives exactly the approved version, never the live workdir.
	Deliver string `json:"deliver,omitempty"`
}

type Env struct {
	TaskID     string
	Round      int
	Dir        string // fresh copy of the snapshot; the guard may do anything in it
	Baseline   string // the workdir as it was when the task was created
	Acceptance string // frozen acceptance file
	GuardsDir  string
	Version    string // the frozen version being judged
	Args       []string
}

type Result struct {
	Pass   bool   `json:"pass"`
	Reason string `json:"reason"`
}

const Timeout = 2 * time.Minute

func Run(s Spec, env Env) Result {
	env.Args = s.Args
	kind, name, ok := strings.Cut(s.Use, ":")
	if !ok {
		return fail("guard %q: use must be builtin:<name> or custom:<file>", s.Name)
	}
	switch kind {
	case "builtin":
		fn, ok := Builtins[name]
		if !ok {
			return fail("unknown builtin guard %q", name)
		}
		return fn(env)
	case "custom":
		return runCustom(name, env)
	}
	return fail("guard %q: unknown kind %q", s.Name, kind)
}

func runCustom(name string, env Env) Result {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		return fail("invalid custom guard name %q", name)
	}
	path := filepath.Join(env.GuardsDir, name)
	if _, err := os.Stat(path); err != nil {
		return fail("custom guard %q not found", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, env.Args...)
	cmd.Dir = env.Dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + env.Dir, "LANG=C.UTF-8",
		"ATOM_TASK_ID=" + env.TaskID, fmt.Sprintf("ATOM_ROUND=%d", env.Round),
		"ATOM_BASELINE=" + env.Baseline, "ATOM_ACCEPTANCE=" + env.Acceptance,
		"ATOM_GUARDS_DIR=" + env.GuardsDir, "ATOM_VERSION=" + env.Version,
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if ctx.Err() != nil {
		return fail("guard %s timed out after %s", name, Timeout)
	}
	var r Result
	if jerr := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &r); jerr != nil {
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		if err != nil {
			return fail("guard %s crashed (%v) %s", name, err, msg)
		}
		return fail("guard %s returned no verdict", name)
	}
	if !r.Pass && r.Reason == "" {
		r.Reason = "failed without reason"
	}
	return r
}

func fail(format string, a ...any) Result {
	return Result{Pass: false, Reason: fmt.Sprintf(format, a...)}
}
func pass() Result { return Result{Pass: true} }
