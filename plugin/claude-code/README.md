# atom plugin for Claude Code

Configuration only. Two hooks, both call the `atom` binary:

| Hook | What it does |
|---|---|
| `Stop` → `atom hook stop` | Never submits. If the task's files changed since the last submission, the stop is blocked **once** with: submit with `atom submit <id>`, or say what is missing. Asking a question costs a reminder, not a round. |
| `PreToolUse` (Bash) → `atom hook pretool` | Inside a task, `git commit`, `push`, `merge`, `rebase`, `tag`, … are denied until the task is `approved`. The history only gets finished, signed work. |

"Done" is `atom submit <id>`: a deliberate act. The agent reads the verdict in the command's output
and fixes what failed, or objects with `atom object <id> "<reason>"` if it believes a check is wrong.

## Isolation (do this, the plugin cannot)

The gate must be out of the agent's reach. Run the agent in Claude Code's sandbox and deny it
`ATOM_HOME` (hidden tests, ledger, `admin.sock`). Inside the sandbox no Unix socket is reachable (on
Linux the sandbox blocks them all, which also keeps terminal multiplexer or Docker sockets out of reach), so
`atom submit` falls back to files in the task's own workdir (`.atom/spool/`); the gate answers there
as the worker role, and only for the task that owns that directory. Unattended means fail closed:

```json
{
  "permissions": { "deny": ["Read(//var/lib/atom/**)", "Edit(//var/lib/atom/**)", "Read(~/.config/atom/**)"] },
  "sandbox": { "enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false,
               "autoAllowBashIfSandboxed": true,
               "filesystem": { "denyRead": ["/var/lib/atom", "~/.config/atom"] },
               "network": { "allowedDomains": [], "strictAllowlist": true } }
}
```

On Ubuntu 24.04 the sandbox needs an AppArmor profile that lets `/usr/bin/bwrap` create user
namespaces (see Claude Code's sandboxing docs); without it Claude Code would run unsandboxed, which
`failIfUnavailable` turns into a refusal instead.

The commit block matches command text. It stops an agent following its habits, not one set on
getting around it; the sandbox and the gate's own snapshot are what make that pointless.

## Install

```
claude --plugin-dir ./plugin/claude-code        # for a session
claude plugin install ./plugin/claude-code      # permanently
```
