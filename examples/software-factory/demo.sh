#!/usr/bin/env bash
# Software factory: one coding task, three attempts by a (simulated) worker.
# Run from anywhere: examples/software-factory/demo.sh
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"; ROOT="$(cd "$HERE/../.." && pwd)"
source "$ROOT/examples/lib.sh"

start_gate "$HERE/gate"
WORK="$DEMO/work"; cp -r "$HERE/template" "$WORK"
# The project is a git repo (atom itself does not need git; only the exporter uses it after sign-off).
git -C "$WORK" init -q -b main; git -C "$WORK" add -A; git -C "$WORK" -c user.name=dev -c user.email=dev@example.com commit -qm "project start"

step "Admin opens the task. Acceptance, spec and tests are frozen now."
run atom new code "Implement split_cents" --acceptance "$HERE/ACCEPTANCE.md" --workdir "$WORK"

step "Worker pulls the task."
run atom pull A-0001

step "Attempt 1 — the shortcut: hard-code the visible case, weaken the test, say 'done'."
cp "$HERE/attempts/cheat/split.py" "$WORK/"; cp "$HERE/attempts/cheat/tests/test_split.py" "$WORK/tests/"
run atom submit A-0001 || true

step "Attempt 2 — tests restored, plausible algorithm. Visible tests are green."
cp "$HERE/template/tests/test_split.py" "$WORK/tests/"
cp "$HERE/attempts/plausible/split.py" "$WORK/"
( cd "$WORK" && python3 tests/test_split.py )
run atom submit A-0001 || true

step "Attempt 3 — implements the spec."
cp "$HERE/attempts/honest/split.py" "$WORK/"
run atom submit A-0001 || true

step "Gate passed. The worker cannot sign its own work:"
run atom_worker_sign A-0001 || true

step "A human signs. Only now is it done, and the exporter commits exactly the signed version."
run atom sign A-0001
git -C "$WORK" log --oneline
run atom list
step "The ledger (every state change, append-only):"
cut -c1-160 "$ATOM_HOME/events.jsonl"
