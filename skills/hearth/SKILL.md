---
name: hearth
description: Hearth - centralized multi-agent skills library (Codex, Claude Code, AGY) and multi-machine remote control. Checks whether Hearth is installed and logged in; helps sync and share skills across machines and agents, run commands or detached background jobs on any of the user's machines, copy files between machines, and restore a machine's software environment. Use when the user mentions Hearth, syncing skills across Codex/Claude/AGY, sharing skills with a team, controlling another machine ("在另一台机器跑", "看看 GPU 机器", "远程执行", "传文件到另一台机器", "查看后台任务日志"), or setting up a new machine ("换机器了", "恢复环境", "配置 hearth").
---

# Hearth

Hearth provides two core capabilities across the user's machines, end-to-end encrypted on a server they or their team host:

1. **Centralized Skills Library (Codex, Claude Code, AGY, Comate)**: store skills once, sync them encrypted across machines, link resident skills into each enabled agent, and search/load additional personal and team skills on demand via MCP.
2. **Multi-Machine Connectivity & Remote Control**: discover online machines, run synchronous commands with structured output (`exit_code`, `stdout`, `stderr`, timeout), manage detached background jobs (`start`, `status`, `logs`, `list`, `stop`), and transfer files directly between machines — available both as MCP tools inside any coding-agent chat and via the `hearth` CLI.

Run the commands or MCP tools yourself and talk to the user in their language. Ask everything you need in one message, with your recommended answers filled in.

## Rules

- Never ask for, read, type or store the master password or the recovery key. Commands that need the password run in the user's own terminal. Do not set `HEARTH_PASSWORD` yourself.
- Never print secret contents (SSH keys, API tokens, credentials); refer to them by name.
- Do not sync or copy coding-agent subscription OAuth login files (`~/.codex/auth.json`, `~/.claude/.credentials.json`) between machines; each machine should authenticate its own agent CLI directly.
- Show destructive or mutating commands before running them on a remote machine when they could disrupt running workloads or modify production state.

For a forgotten password, give the user `hearth recover --server <URL> --email <email>` to run in their terminal. If the Recovery Key was also lost and the account previously delegated recovery, add `--reset-code` and direct them to the operator for a code.

## 0. Check the state first (always)

```bash
command -v hearth && hearth onboard status --json
```

- `hearth` not found → **A. Install**.
- `logged_in` is false → **B. Log in and set up this machine**.
- logged in → **C. Daily use**. If `next` lists open items (daemon not running, MCP not registered, recipe steps to do, things to learn), mention them in one line and offer to fix them; `recipes` in `next` → **D**.

Re-run `hearth onboard status --json` after each step; it is cheap and is the source of truth.

## A. Install

Ask the user for the install command their admin gave them (`curl -fsSL [-k] https://<server>/install.sh | sh -s -- …`), or only the server URL if the server has a normal HTTPS certificate. Install without logging in so you keep control:

```bash
curl -fsSL <same curl options> https://<server>/install.sh | sh -s -- --install-only
export PATH="$HOME/.local/bin:$PATH"
hearth onboard status --json
```

Keep the curl options exactly as given (a self-signed server's command has `-k`, sometimes `--pinnedpubkey`). Then continue with **B**.

## B. Log in and set up this machine

1. Collect in one message (skip what `onboard status` already knows):
   - server URL only if `onboard status` has none; account email only if `onboard status` shows no `email`. Ask for an invite code only if `registration` is `invite`.
   - workspace: `hearth setup` proposes it after login from the user's machines of the same kind. On a shared Unix account, `~/.hearth` may belong to another person: use `--workspace <dir>`, never `--switch`.
   - which agents to integrate (default: `codex`, `claude`, `agy`).
   - team (optional): an invite code to join a team, or a name to create one (`--team <code-or-name>`).
2. Prepare agents if requested:

   ```bash
   # only when setup cannot ask (no terminal), or the user already said where:
   mkdir -p <workspace> && hearth init <workspace> && cd <workspace>
   hearth agents enable codex   # / claude / agy / comate; disable unwanted ones
   ```

3. The user runs one command in their own terminal (it prompts for the master password):

   ```bash
   cd <workspace> && hearth setup
   cd <workspace> && hearth setup --invite <code>   # new account on an invite-only server
   ```

   `setup` logs in, sets up SSH keys + relay connectivity, syncs the skills library, registers the Hearth MCP server for Codex, Claude Code, and AGY, and starts the background daemon. Pass `--full` to restore credentials, shell lines, and agent setup immediately instead of on demand. Wait until the user says it finished.
4. Finish following `next` in `onboard status`:
   - MCP integration: if an agent was installed after setup, run `hearth lib mcp-install` (registers `hearth mcp` for Codex, Claude Code, and AGY's `mcp_config.json`).
   - `hearth daemon start` if the daemon is not running.
   - Software setup: follow **D** if recipe steps remain.

## C. Daily use (logged in)

Settings (skills directory, resident skills, enabled agents, tool versions, MCP servers, SSH options) live in one synced file: `hearth config` shows it, `hearth config --edit` opens it.

### 1. Multi-machine remote control (MCP tools & CLI)

When the `hearth` MCP server is connected (registered automatically for Codex, Claude Code, and AGY), prefer calling the MCP tools directly:

- `list_machines` (`online_only?: bool`) — list all machines in the account with alias, online/offline status, direct or relay SSH route, hardware (OS/arch/GPU), and workspace path.
- `run_on_machine` (`machine`, `command`, `cwd?`, `env?`, `timeout_sec?`, `max_output_bytes?`) — run a short command synchronously on a remote machine (or `"local"`), returning structured `exit_code`, `stdout`, `stderr`, `duration_ms`, and `route` (`direct` / `relay` / `local`). Defaults `cwd` to the remote machine's workspace.
- `remote_job` (`machine`, `action`: `start|status|logs|list|stop`, `command?`, `job_id?`, `cwd?`, `env?`, `tail_lines?`, `offset_bytes?`, `force?`) — launch and monitor detached long-running commands (training runs, builds, benchmarks, servers) that survive disconnects.
- `copy_between_machines` (`source`, `target`, `force?`, `no_clobber?`) — fast encrypted direct file/directory transfer between this machine and remote machines, or between two remote machines (`machine:/path`).

Equivalent CLI commands (usable in any shell or when MCP is not attached):

```bash
hearth ssh                                               # list SSH-reachable machines and aliases
hearth machine list                                      # all machines, hardware, health status
hearth exec <machine> -- nvidia-smi                      # run a synchronous command (also: hearth ssh exec)
hearth exec <machine> --cwd /workspace --timeout 60 -- make test
hearth ssh job start <machine> -- python train.py        # start a detached background job
hearth ssh job list <machine>                            # list jobs on that machine
hearth ssh job status <machine> <job-id>                 # check running/exited + exit code
hearth ssh job logs <machine> <job-id> --tail 100        # read tail or --offset N --max-bytes M
hearth ssh job stop <machine> <job-id>                   # terminate a running job
hearth cp ./local.tar.gz <machine>:/data/                # parallel encrypted file transfer
hearth cp <src-machine>:/ckpt <dst-machine>:/ckpt        # machine-to-machine copy
hearth ssh -t <machine> -- <interactive-command>         # interactive terminal when needed
```

Recommended workflow for controlling another machine:
1. Call `list_machines` (or `hearth machine list`) first to get the exact machine alias and verify it is online.
2. Use `run_on_machine` / `hearth exec` for fast checks, git status, builds, or quick commands (up to a few minutes).
3. Use `remote_job` (`action: "start"`) for long-running tasks (> 1–2 minutes) so the conversation stays responsive; poll with `status` and `logs` (using `offset` or `tail_lines`).
4. Use `copy_between_machines` / `hearth cp` instead of `scp`/`rsync` for moving code, datasets, or checkpoints.

### 2. Centralized Skills Library (Codex, Claude Code, AGY)

Skills are stored once in the Hearth library (`hearth lib skills-dir` shows the location) and rendered/linked into all enabled agents (`codex`, `claude`, `agy`, `comate`):

```bash
hearth agents list                        # supported and enabled agents
hearth agents enable|disable <agent>      # codex, claude, agy, comate
hearth agents pull <agent>                # link skills and register Hearth MCP for an agent on this machine
hearth lib list                           # list skills and agents in the library
hearth lib status                         # sync state
hearth lib push | pull                    # sync library with server
hearth lib skills-dir '<path>'            # move skills directory (syncs to other machines)
hearth lib mcp-install                    # register Hearth MCP in Codex, Claude Code, and AGY
```

- **Resident vs on-demand skills**: resident skills (`[skills] resident`) are symlinked directly into each agent's skills directory (`~/.codex/skills`, `~/.claude/skills`, `~/.gemini/antigravity/skills`). Non-resident personal and team skills are discovered on demand via the MCP tools `search_skills`, `list_skills`, and `get_skill`.
- **AGY (Antigravity)**: skills are linked into `${AGY_HOME:-~/.gemini/antigravity}/skills` and MCP is registered in `${AGY_HOME:-~/.gemini/antigravity}/mcp_config.json`. Project-local `.agent/skills` and `.agents/skills` are also searched by `hearth mcp`.
- **Skill credentials**: if a skill declares required credential paths (`metadata.hearth.credentials`), call `prepare_credentials` (MCP) or `hearth secret use <skill>` to materialize temporary `0600` files (auto-removed after 12 hours), or run env secrets with `hearth secret exec -- <command>`.

### 3. Teams: share skills and agents

```bash
hearth team list                                   # teams, role, shared counts
hearth team create <name>                          # create a team (owner)
hearth team invite <name> [--role member|maintainer] [--days 7] [--uses N]
hearth team join <code>
hearth team share <name> <skill|agent> ...         # publish from library (secret scan runs first)
hearth team packages <name>                        # list shared items
hearth team share-with <name> <other-team> [--off] # cross-team read-only sharing
hearth team repo set <name> <git-url> --machine <m>
hearth team repo sync <name> [--dry-run]
hearth lib link <team>:<skill>                     # pin/link a team skill into every agent
hearth lib links [--check]
hearth team use-top [--dry-run]
hearth team leave <name>
```

### 4. Learn this machine's setup

The background daemon automatically records new skills, env vars, CLI versions, and MCP servers every 20 minutes. Review items that need a choice:

```bash
hearth learn --list --json
hearth learn --accept id1,id2 --here id3 --never id4 --step '$ pip install -U uv'
```

### 5. SSH configuration and large transfers

- `hearth ssh config`: writes Host entries for all reachable machines into `~/.ssh/config` (kept fresh automatically by the daemon) for `ssh`, VS Code / Cursor Remote-SSH, and Codex Desktop.
- `hearth ssh status | keys | authorize <pubkey|file> | disable`: inspect or manage SSH access.
- `hearth device list | rename [<machine>] <name> | revoke <id>`: manage devices.
- `hearth transfer meta | submit | list | status | cancel`: cluster-to-cluster large dataset transfers when configured by the server admin.

## D. Restore this machine's environment

When setting up software on a new machine (or remotely on another machine via `run_on_machine` / `hearth exec`):

1. Read the plan and guide:

   ```bash
   hearth recipe plan --json
   hearth docs env
   uname -sm
   ```

2. Show pending `todo` steps to the user and ask which to run (recommend all).
3. For each step, run its `check` first; if it passes, mark `hearth recipe done <key>`. Otherwise run the step (or hand interactive `hearth recipe login <key> --on <machine>` commands to the user for their terminal), verify `check`, then mark done.
4. Once an agent is installed, run `hearth agents pull <agent>` to link its skills and register Hearth MCP.
5. Finish with `hearth onboard status --json` and `hearth machine check`.

## Status and troubleshooting

```bash
hearth status             # overview: account, online machines, SSH, daemon, storage, agents, library, next steps
hearth status --json      # machine-readable status + daemon heartbeat
hearth self-update        # update binary from server (daemon also auto-updates every 30 min)
```
