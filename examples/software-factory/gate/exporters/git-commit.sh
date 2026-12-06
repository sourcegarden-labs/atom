#!/bin/sh
# Exporter: commits exactly the approved version into the task's workdir. Runs after the result was signed (by a human or, below the risk line, by the gate).
# atom stays git-free; git lives only here. Gets ATOM_DELIVER_DIR (the signed version, fresh copy),
# ATOM_FILES_LIST / ATOM_REMOVED_LIST, ATOM_WORKDIR, ATOM_TASK_ID, ATOM_TITLE, ATOM_VERSION.
set -eu
cd "$ATOM_WORKDIR"
out() { printf '{"ok":%s,"detail":"%s"}\n' "$1" "$2"; exit 0; }
git rev-parse --git-dir >/dev/null 2>&1 || out false "workdir is not a git repository"
while IFS= read -r f; do
  [ -n "$f" ] || continue
  mkdir -p "$(dirname "$f")"; cp "$ATOM_DELIVER_DIR/$f" "$f"; git add -- "$f"
done < "$ATOM_FILES_LIST"
while IFS= read -r f; do
  [ -n "$f" ] && git rm -q --ignore-unmatch -- "$f"
done < "$ATOM_REMOVED_LIST"
git diff --cached --quiet && out true "nothing to commit"
git -c user.name=atom -c user.email=atom@localhost commit -q \
  -m "$ATOM_TASK_ID: $ATOM_TITLE" -m "Approved version ${ATOM_VERSION%"${ATOM_VERSION#????????????}"} (gate passed, signed by ${ATOM_SIGNED_BY:-a human})."
out true "committed $(git rev-parse --short HEAD) on branch $(git rev-parse --abbrev-ref HEAD)"
