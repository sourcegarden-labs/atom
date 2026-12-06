# Shared helpers for the demos. Builds atom, starts a throwaway gate, prints steps.
for t in go python3 git; do command -v "$t" >/dev/null || { echo "the demo needs $t on PATH" >&2; exit 1; }; done
ROOT="${ROOT:?}"
( cd "$ROOT" && go build -o bin/atom ./cmd/atom )
atom() { "$ROOT/bin/atom" "$@"; }
# What a worker sees: the worker socket only (simulates a worker without admin rights).
atom_worker_sign() { python3 - "$ATOM_HOME/worker.sock" "$1" <<'PY'
import json, socket, sys
s = socket.socket(socket.AF_UNIX); s.connect(sys.argv[1])
s.sendall(json.dumps({"cmd": "sign", "args": {"id": sys.argv[2]}}).encode() + b"\n")
print("worker socket says:", json.loads(s.makefile().readline())["error"]); sys.exit(1)
PY
}
step() { printf '\n\033[1;36m▶ %s\033[0m\n' "$*"; }
run()  { printf '\033[2m$ %s\033[0m\n' "$*"; "$@"; }
start_gate() {
  DEMO="$(mktemp -d /tmp/atom-demo.XXXX)"; export ATOM_HOME="$DEMO/home"
  atom init "$ATOM_HOME" >/dev/null
  cp "$1"/types/*.json "$ATOM_HOME/types/"; cp "$1"/guards/* "$ATOM_HOME/guards/" 2>/dev/null || true
  cp "$1"/exporters/* "$ATOM_HOME/exporters/" 2>/dev/null || true
  unset JEV_BASE_URL
  "$ROOT/bin/atom" daemon 2>/dev/null & GATE_PID=$!
  trap 'kill $GATE_PID 2>/dev/null; rm -rf "$DEMO"' EXIT
  for _ in $(seq 50); do [ -S "$ATOM_HOME/worker.sock" ] && break; sleep 0.1; done
}
