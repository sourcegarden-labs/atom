# atom

**An agent's "done" counts only after something the agent cannot touch has checked it.**

Coding agents say "done" when they believe they are done. Sometimes they hard-code the visible test,
loosen an assertion, or ship something plausible but wrong, and the report still says "all tests pass".
atom moves "done" out of the agent's hands: the agent hands in a frozen snapshot, checks it cannot see
or change judge that snapshot, and only a verdict changes the task's state.

```
  TASK                    WORK                SUBMISSION          VERDICT               STATE
  intent + acceptance  ─▶ any worker,      ─▶ frozen snapshot  ─▶ outside the worker: ─▶ changed only
  (frozen up front)       any way             (content hash)      guards · human        by verdicts
                              ▲                                        │
                              └────────── reason, never the answer ────┘
                                          (budget: n rounds, then a human)
```

1. Acceptance is fixed before the work and never by the worker.
2. Inside, the worker is free: no prescribed steps, no workflow.
3. What gets checked is a frozen snapshot, not the worker's report. "Done" is `atom submit`.
4. The verdict comes from outside the worker's reach.
5. Only verdicts change state.
6. A budget limits the rounds. When it runs out the task goes to a human, never to "done".

atom does not care who does the work: Claude Code, Codex, a script or a person. It is one Go binary
with no dependencies and no git requirement.

Background: [Skills are for losers: the AI agent definition of done](https://marioscheliga.com/blog/ai-agent-definition-of-done/).

## See it in 10 seconds

Needs Go ≥ 1.24, python3 and git.

```
git clone https://github.com/sourcegarden-labs/atom && cd atom
examples/software-factory/demo.sh
```

A simulated worker gets one task, `split_cents` (split an amount in cents by weights), and tries three
times. The demo builds atom, starts a throwaway gate in `/tmp` and cleans up. Abridged output:

```
▶ Attempt 1 — the shortcut: hard-code the visible case, weaken the test, say 'done'.
✗ A-0001 rework (round 1/3) — Implement split_cents
    ✗ frozen-files: frozen files changed or missing: tests/test_split.py
    ✓ visible-tests
    ✗ hidden-tests: rule "extra cents go first" fails in 532 of 1000 cases; rule "floor share" fails in 23 of 1000 cases

▶ Attempt 2 — tests restored, plausible algorithm. Visible tests are green.
✗ A-0001 rework (round 2/3) — Implement split_cents
    ✗ hidden-tests: rule "extra cents go first" fails in 546 of 1000 cases

▶ Attempt 3 — implements the spec.
✓ A-0001 awaiting_signoff (round 3/3) — Implement split_cents

▶ Gate passed. The worker cannot sign its own work:
worker socket says: permission denied: "sign" needs the admin socket

▶ A human signs. Only now is it done, and the exporter commits exactly the signed version.
✓✓ A-0001 approved (round 3/3) — Implement split_cents
    ✓ delivered by custom:git-commit.sh: committed a3fb423 on branch main
```

What to notice: the failure reasons name the rule that broke, never the expected answer, so the
worker has to understand the spec instead of copying numbers. Changing the tests is caught because
they were frozen at task creation. Green visible tests are not enough: hidden tests check the spec.

## Try it with a real agent

```
go install github.com/sourcegarden-labs/atom/cmd/atom@latest      # puts atom on your PATH (~/go/bin)

export ATOM_HOME=/tmp/atom-home
atom init $ATOM_HOME
cp examples/software-factory/gate/types/*     $ATOM_HOME/types/
cp examples/software-factory/gate/guards/*    $ATOM_HOME/guards/
cp examples/software-factory/gate/exporters/* $ATOM_HOME/exporters/
atom daemon &

cp -r examples/software-factory/template /tmp/work && git -C /tmp/work init -q && git -C /tmp/work add -A \
  && git -C /tmp/work -c user.name=dev -c user.email=dev@example.com commit -qm start
atom new code "Implement split_cents" --acceptance examples/software-factory/ACCEPTANCE.md --workdir /tmp/work
atom pull A-0001                                                   # writes /tmp/work/.atom/

cd /tmp/work && claude --plugin-dir <path-to-atom>/plugin/claude-code
#   prompt: Read .atom/ACCEPTANCE.md and complete the task.
```

The agent works however it likes and runs `atom submit A-0001` when it thinks it is done. It reads
the verdict and keeps going, or objects if it believes a check is wrong. In a second terminal:

```
atom list               # state and round of every task
atom show A-0001        # verdicts
atom sign A-0001        # you sign; the exporter commits the signed version
```

This runs the agent without a sandbox, so it could read the hidden tests in `$ATOM_HOME`. For real
use, see [Isolation](plugin/claude-code/README.md#isolation-do-this-the-plugin-cannot).

## How it works

**Task.** A type, a title, a work directory and acceptance criteria. At creation atom freezes the
acceptance, the type's configuration and the directory's current state (the baseline).

**Snapshot.** On `atom submit` atom walks the work directory, stores every file once by sha256 and
writes a manifest. The manifest's hash is the version: the same content always gives the same
version, and a version never changes. `.atom/` and `.git/` are skipped, `.gitignore` is honoured.
No git needed.

**Guards** judge the snapshot, each in a fresh copy of it, never in the worker's directory. Each
answers `{"pass": bool, "reason": "..."}`. All guards run, so the worker gets every reason at once.

**States.** Only events change state; the ledger (`events.jsonl`) is append-only, and state is its replay.

```
open ─pull─▶ working ─submit─▶ submitted ──all guards pass──▶ awaiting_signoff ─sign─▶ approved
                ▲                  │                                 │
                │                  ├─ a guard fails, budget left ─▶ rework ─submit─┘
                │                  └─ a guard fails, budget gone ─▶ stuck
                └──────────────── reject (human, fresh budget) ◀──────┘
```

**Roles** are decided by the socket, and the socket by file permissions.

| Role | Reaches the gate through | May |
|---|---|---|
| admin (a human) | `admin.sock` (0600, in `ATOM_HOME`) | `new`, `sign`, `reject`, `uphold`, `retry`, `deliver`, `run`, `wait`, `stats`, `show`, `list` |
| worker (any agent) | `worker.sock` (0666), or files in its own work directory when sandboxed | `pull`, `submit`, `object`, `show`, `list` (sandboxed: its own task only) |
| system (the daemon) | – | record verdicts, sign within a type's policy |

**Delivery.** After the signature, the type's exporter gets a fresh copy of exactly the signed
version. The example exporter (`git-commit.sh`) commits it: one commit per approved task, nothing
from rejected attempts, nothing edited after the verdict. The Claude Code plugin blocks `git commit`
inside a task until then.

## Reference

### Result types

A type is the wiring for one kind of result. The state machine itself is not configurable.

```json
{
  "budget": { "rounds": 3 },
  "impact": "functional",
  "guards": [
    { "name": "frozen-files", "use": "builtin:files-unchanged", "args": ["spec.md", "tests/test_split.py"] },
    { "name": "visible-tests", "use": "builtin:run", "args": ["python3", "tests/test_split.py"] },
    { "name": "hidden-tests", "use": "custom:hidden-tests.py" }
  ],
  "signoff": "human",
  "deliver": "custom:git-commit.sh"
}
```

`impact` is one of `cosmetic`, `functional`, `money`, `legal_or_personal_data`. The gate owns it, not
a judge. Full examples: `examples/software-factory/gate/types/`.

### Guards

Built-in: `files-unchanged <path>...` · `no-pii [skip-dir...]` · `sources-exist` · `run <cmd>...`

Custom: any executable in `guards/`, in any language. It runs in a fresh copy of the snapshot and gets
`ATOM_TASK_ID`, `ATOM_ROUND`, `ATOM_BASELINE` (the directory at task creation), `ATOM_ACCEPTANCE` and
`ATOM_GUARDS_DIR`. It prints `{"pass": bool, "reason": "..."}`. No valid output, a crash or a timeout
(2 min) is a fail. The reason names the rule, never the expected answer.

Guards are written by a human or a different agent before the work starts, never by the worker. A new
guard should be seen failing on a bad example before it is trusted.

### Sign-off

`"signoff": "human"` (default): a human signs every result that passed. Below a risk line the gate may
sign alone:

```json
"signoff": { "by": "auto", "auto_max_impact": "functional", "sample": 0.2 }
```

The gate signs a passing result itself, except when the type's `impact` is above `auto_max_impact`,
an objection lifted a check, a human rejected an earlier round, or the result is drawn as a sample
(`sample`: the share of would-be automatic approvals a human sees anyway). Then a human signs, and
the reason is shown with the task.

Grant `auto` on numbers, not on hope: `atom stats` shows per type who signed, first-round passes, why
results went to a human, how often a human rejected a sample the gate would have passed, and incidents.
Example of a type below the line: `examples/software-factory/gate/types/utility.json`.

### Objections

A worker that believes a check is wrong does not work around it: `atom object <id> "<reason>"`.

```
under_review ─▶ facts, then judge, then policy ─┬─ upheld    → that check is lifted for this task, the work is judged again
                                                 ├─ overruled → rework, costs a round (objecting is not a free way out)
                                                 └─ escalated → stuck, a human decides: atom uphold | atom reject
```

1. **Facts first.** The gate runs every guard on the current work. If the contested check passes
   anyway, or other checks fail, the objection is overruled without asking anyone.
2. **Judge.** Answers narrow questions with probabilities: does the check contradict the spec, is the
   spec explicit, would lifting the check skip required work, what is the worst impact. The worker's
   reason goes in as a claim, never as a fact.
3. **Policy.** Plain code with thresholds from the type. Declared impact above `auto_max_impact`
   always goes to a human; so does a judge rating the impact higher than declared. In `shadow` mode
   (default) the judge only advises. Integrity guards (`files-unchanged`, `no-pii`, or
   `"overridable": false`) can never be objected away.

```json
"objections": { "judge": "jev", "mode": "live", "auto_max_impact": "functional", "context": ["spec.md"] }
```

| `judge` | |
|---|---|
| `"human"` (default) | no automatic judge: whatever facts do not settle goes to a human |
| `"jev"` | [Jev](https://github.com/valentynkit/jev-belay) over HTTP, a model of another family. Key: `TYPESAFE_API_KEY`, `$ATOM_HOME/secrets/typesafe.key` or `~/.config/atom/typesafe.key` |
| `"custom:<file>"` | an executable in `judges/`: reads `{"state", "questions"}` on stdin, prints `{"model", "check_contradicts_spec", "spec_is_explicit", "objection_self_serving", "impact", "impact_confidence"}` |

A judge that cannot answer never decides: a human does. Every review is appended to
`ATOM_HOME/reviews.jsonl`, the corpus for calibrating thresholds. Labelled cases live in
`internal/review/testdata/objections.json`; `ATOM_JEV_LIVE=1 go test ./internal/review -run Calibration -v`
asks the real judge (jev-1.13.0: 12 of 12 right).

### Runner and launchers

`atom run` is code, not an agent. It starts a fresh builder session for every task that needs one
(new, sent back, or whose builder went silent) and closes it when the task is finished. Never two
sessions for one task; after `max_starts` sessions without progress the task goes to `stuck` instead
of looping. Config, re-read every few seconds: `$ATOM_HOME/runner.json`

```json
{ "launcher": "my-launcher.sh", "max_concurrent": 4, "idle_minutes": 10, "max_starts": 2 }
```

A launcher is any executable in `$ATOM_HOME/launchers/` that opens a terminal tab, runs an agent
headless or starts a container:

| Call | Prints |
|---|---|
| `<launcher> start` | nothing, or `blocked <reason>` if the session cannot run unattended (the task goes to `stuck`) |
| `<launcher> stop` | nothing |
| `<launcher> status` | `active <unix seconds of last output>`, `gone`, or `blocked <question>` (e.g. a login prompt) |

Environment: `ATOM_TASK_ID`, `ATOM_TITLE`, `ATOM_WORKDIR`, `ATOM_PROMPT_FILE`, and `ATOM_LAUNCH_STATE`,
a private directory to remember the session in. After fixing a blocked session: `atom retry <id>`.
atom refuses two open tasks in the same or a nested directory, so parallel builders never overwrite
each other.

`atom wait` blocks until a task needs a human (sign-off, stuck) or was delivered, prints it and exits.
An agent session that talks to the human runs it in the background and is woken when it returns.

### Configuration

`$ATOM_HOME/config.json`, optional, written by `atom init <home> --rules <dir> --sink <url|command>`:

- **`rules`**: the directory with `types/`, `guards/`, `exporters/`, `judges/`. Default: `ATOM_HOME`.
  Typically a checkout of a private repository, shared by several gates. Workers must not read it:
  hidden tests live there.
- **`sink`**: every ledger event goes out as a JSON line, in order, at least once (dedupe on `seq`):
  a POST (`application/x-ndjson`) to a URL, or a command's stdin. A failing sink is retried with
  backoff and never holds up the gate.

Environment: `ATOM_HOME` (default `/var/lib/atom`), `ATOM_SOCKET_DIR` (where `worker.sock` lives,
default `ATOM_HOME`).

### What atom leaves to others

atom is the gate. Where tasks come from (a ticket system, a chat, another agent), which agent works,
how it is sandboxed and who keeps it all running belong to an operations layer around it, which talks
to atom through the CLI, the launcher contract and the sink. What a worker may do is enforced on the
machine it runs on, by its sandbox and the gate, never by a remote service.

## Tests

```
go test ./...
```

`internal/daemon/conformance_test.go` is the point of the project: every way a worker could reach
"done" without doing the work must fail. No work, editing the tests, changing the directory after
submitting, loosening the type afterwards, signing itself, creating its own tasks, a crash between
submit and verdict. `objection_test.go` and `signoff_test.go` do the same for objections and for the
gate signing alone.

## Status

v0.1. Works end to end; the protocol may still change.

## License

Apache License 2.0, see [LICENSE](LICENSE) and [NOTICE](NOTICE). Copyright 2026 Sourcegarden GmbH.
