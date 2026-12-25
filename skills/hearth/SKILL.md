---
name: hearth
description: Hearth - centralized multi-agent skills library (Codex, Claude Code, AGY, Comate) and multi-machine remote control. Checks whether Hearth is installed and logged in; helps sync and share skills across machines and agents, inspect live GPU/CPU/RAM/disk resources and machine tags, run synchronous or concurrent batch commands, manage detached background jobs, read remote files/directories, forward ports, and copy files between machines. Use when the user mentions Hearth, syncing skills across Codex/Claude/AGY, sharing skills with a team, controlling other machines ("在另一台机器跑", "看看 GPU 机器", "批量执行", "远程读文件", "端口转发", "传文件到另一台机器", "查看后台任务日志"), or setting up Hearth on a new machine ("换机器了", "配置 hearth").
---

# Hearth

Hearth provides two core capabilities across the user's machines, end-to-end encrypted on a server they or their team host:

1. **Centralized Skills Library (Codex, DuCX, Claude Code / ducc, AGY, Comate)**: store skills once, sync them encrypted across machines, link resident skills into each enabled agent, and search/load additional personal and team skills on demand via MCP.
2. **Multi-Machine Connectivity & Remote Control**: discover online machines with live resource snapshots (GPU VRAM/utilization, CPU load, RAM, disk free space) and tags, run single-machine or concurrent multi-machine batch commands, manage detached background jobs (`start`, `status`, `logs`, `list`, `stop`), inspect remote files and directories read-only, forward TCP ports (direct SSH or Hearth WebSocket relay), and transfer files directly between machines — available both as MCP tools inside any coding-agent chat and via the `hearth` CLI.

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
- logged in → **C. Daily use**. If `next` lists open items (daemon not running, MCP not registered), mention them in one line and offer to fix them.

Re-run `hearth onboard status --json` after each step; it is cheap and is the source of truth.

## A. Install

**Adding a machine for an already-signed-in user (recommended, passwordless):** ask the user to copy a one-time install command from the Hearth macOS app (`+ 复制接入命令`) or run `hearth machine install-command` on an existing logged-in machine (valid once for 30 minutes). That command includes `--email <email> --token <token>` and logs the new machine in automatically with no password or QR scan needed — run it directly as given.

**First machine or bare server URL:** ask the user for the install command their admin gave them (`setup=$(curl -fsSL --connect-timeout 10 -m 60 [-k] https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh …`), or only the server URL if the server has a normal HTTPS certificate. Install without logging in so you keep control:

```bash
setup=$(curl -fsSL --connect-timeout 10 -m 60 <same curl options> https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --install-only
export PATH="$HOME/.local/bin:$PATH"
hearth onboard status --json
```

Keep the curl options exactly as given (a self-signed server's command has `-k`, sometimes `--pinnedpubkey`). Then continue with **B**.

## B. Log in and set up this machine

1. Collect in one message (skip what `onboard status` already knows):
   - server URL only if `onboard status` has none. On password-only servers (without Ruliu/EAC QR login), also ask for account email if `onboard status` shows no `email`, and an invite code if `registration` is `invite`. On EAC/AIGate servers, skip email and invite prompts — QR scan identifies and auto-registers the user automatically.
   - workspace: `hearth setup` proposes it after login from the user's machines of the same kind. On a shared Unix account, `~/.hearth` may belong to another person: use `--workspace <dir>`, never `--switch`.
   - which agents to integrate (default: `codex`, `ducx`, `claude`, `agy`).
   - team (optional): an invite code to join a team, or a name to create one (`--team <code-or-name>`).
2. Prepare agents if requested:

   ```bash
   # only when setup cannot ask (no terminal), or the user already said where:
   mkdir -p <workspace> && hearth init <workspace> && cd <workspace>
   hearth agents enable ducx    # / codex / claude / agy / comate; disable unwanted ones
   ```

3. The user runs one command in their own terminal:

   ```bash
   cd <workspace> && hearth setup
   cd <workspace> && hearth setup --invite <code>   # new account on an invite-only server
   ```

   On servers with AIGate / Ruliu EAC enabled, new and existing users simply run bare `install.sh` or `hearth setup` (no `--new`, email, or master password needed): `hearth setup` automatically detects EAC, prints a scannable QR code and short URL directly in the terminal, and auto-registers new accounts on scan (pass `--aigate=false` only if master-password login is explicitly desired). On password-only servers, it prompts for the master password. If the user is already signed in on another machine, copying a one-time install command from Hearth app (`+ 复制接入命令`) or `hearth machine install-command` skips both QR and password prompts. `setup` logs in, assigns the default machine name automatically (no interactive name/workspace prompt; rename anytime with `hearth device rename` or Hearth.app), enables SSH + relay connectivity, and starts the background daemon. Skills, MCP registration, and managed credentials stay lightweight and on demand (`hearth agents pull <agent>`, or pass `--full` to sync everything immediately). Wait until the user says it finished.
4. Finish following `next` in `onboard status`:
   - MCP integration: if an agent was installed after setup, run `hearth lib mcp-install` (registers `hearth mcp` for Codex, DuCX, Claude Code / ducc, and AGY's `mcp_config.json`).
   - `hearth daemon start` (or `hearth daemon restart`) if the daemon is not running.
   - Verify with `hearth machine check`.

## C. Daily use (logged in)

Settings (skills directory, resident skills, enabled agents, MCP servers, SSH options, machine tags) live in one synced file: `hearth config` shows it, `hearth config --edit` opens it.

### 1. Multi-machine remote control (MCP tools & CLI)

When the `hearth` MCP server is connected (registered automatically for Codex, Claude Code, and AGY), prefer calling the MCP tools directly:

- `list_machines` (`online_only?: bool`, `tag?: string`) — list all machines in the account with alias, online/offline status, direct or relay SSH route, hardware (OS/arch/GPU), live resource snapshot (GPU VRAM/utilization, CPU load, RAM, disk free space), tags, and workspace path.
- `run_on_machine` (`machine`, `command`, `cwd?`, `env?`, `timeout_sec?`, `max_output_bytes?`) — run a short command synchronously on a remote machine (or `"local"`), returning structured `exit_code`, `stdout`, `stderr`, `duration_ms`, and `route` (`direct` / `relay` / `local`). Defaults `cwd` to the remote machine's workspace.
- `run_on_machines` (`machines?`, `tag?`, `all?`, `command`, `cwd?`, `env?`, `timeout_sec?`, `concurrency?`, `max_output_bytes?`) — run the same command concurrently across multiple machines selected by explicit list, tag, or `all: true` (online SSH-reachable machines), returning per-machine structured results and summary counts.
- `remote_job` (`machine`, `action`: `start|status|logs|list|stop`, `command?`, `job_id?`, `cwd?`, `env?`, `tail_lines?`, `offset_bytes?`, `force?`) — launch and monitor detached long-running commands (training runs, builds, benchmarks, servers) that survive disconnects.
- `read_remote_file` (`machine`, `path`, `start_line?`, `limit?`, `max_bytes?`) — read-only slice of a remote text file with line numbers and binary detection.
- `list_remote_dir` (`machine`, `path?`, `all?`, `limit?`) — read-only directory listing on a remote machine (defaults to its workspace).
- `copy_between_machines` (`source`, `target`, `force?`, `no_clobber?`) — fast encrypted direct file/directory transfer between this machine and remote machines, or between two remote machines (`machine:/path`).

Equivalent CLI commands (usable in any shell or when MCP is not attached):

```bash
hearth ssh                                                     # list SSH-reachable machines and aliases
hearth machine list [--tag <tag>]                              # machines, live resources (GPU/CPU/RAM/disk), tags
hearth machine tag <machine> gpu prod                          # add synced tags (--set / --rm / --clear)
hearth exec <machine> -- nvidia-smi                            # synchronous command on one machine
hearth exec --tag gpu -- nvidia-smi                            # concurrent batch execution by tag
hearth exec --all --concurrency 8 -- df -h /                   # concurrent batch execution on all online machines
hearth exec --machines box1,box2 --json -- git status          # concurrent batch execution on explicit list
hearth ssh job start <machine> -- python train.py              # start a detached background job
hearth ssh job list <machine>                                  # list jobs on that machine
hearth ssh job status <machine> <job-id>                       # check running/exited + exit code
hearth ssh job logs <machine> <job-id> --tail 100              # read tail or --offset N --max-bytes M
hearth ssh job stop <machine> <job-id>                         # terminate a running job
hearth forward <machine> 8000:8000                             # local port forward (direct SSH or relay)
hearth forward <machine> --reverse 9000:3000                   # reverse port forward (remote -> local)
hearth cp ./local.tar.gz <machine>:/data/                      # parallel encrypted file transfer
hearth cp <src-machine>:/ckpt <dst-machine>:/ckpt              # machine-to-machine copy
hearth ssh -t <machine> -- <interactive-command>               # interactive terminal when needed
```

Recommended workflow for controlling other machines:
1. Call `list_machines` (optionally with `online_only: true` or `tag`) first to see aliases, online status, and live GPU/CPU/RAM/disk availability.
2. Prefer `read_remote_file` and `list_remote_dir` for read-only inspection of remote logs, configs, and source files.
3. Use `run_on_machine` / `hearth exec` for single-machine checks, builds, or quick commands; use `run_on_machines` / `hearth exec --tag|--all|--machines` when checking or updating multiple machines at once.
4. Use `remote_job` (`action: "start"`) for long-running tasks (> 1–2 minutes) so the conversation stays responsive; poll with `status` and `logs` (using `offset` or `tail_lines`).
5. Use `copy_between_machines` / `hearth cp` instead of `scp`/`rsync` for moving code, datasets, or checkpoints; suggest `hearth forward <machine> <port>` in the user's terminal for accessing remote TensorBoard, Jupyter, vLLM, or web UIs locally.

### 2. Centralized Skills Library (Codex, DuCX, Claude Code / ducc, AGY, Comate)

Skills are stored once in the Hearth library (`hearth lib skills-dir` shows the location) and rendered/linked into all enabled agents (`codex`, `ducx`, `claude`, `agy`, `comate`):

```bash
hearth agents list                        # supported and enabled agents
hearth agents enable|disable <agent>      # codex, ducx, claude, agy, comate
hearth agents pull <agent>                # link skills and register Hearth MCP for an agent on this machine
hearth lib status                         # list skills and agents in the library
hearth lib push | pull                    # sync library with server
hearth lib skills-dir '<path>'            # move skills directory (syncs to other machines)
hearth lib mcp-install                    # register Hearth MCP in Codex, DuCX, Claude Code (ducc), and AGY
```

- **Resident vs on-demand skills**: resident skills (`[skills] resident`) are symlinked directly into each agent's skills directory (`~/.codex/skills`, `~/.baidu-cx/skills`, `~/.claude/skills`, `~/.gemini/antigravity/skills`). Non-resident personal and team skills are discovered on demand via the MCP tools `search_skills`, `list_skills`, and `get_skill`.
- **AGY (Antigravity)**: skills are linked into `${AGY_HOME:-~/.gemini/antigravity}/skills` and MCP is registered in `${AGY_HOME:-~/.gemini/antigravity}/mcp_config.json`. Project-local `.agent/skills` and `.agents/skills` are also searched by `hearth mcp`.
- **Skill credentials**: use the tool's existing local login when it works. When a trusted skill needs Hearth credentials, run `hearth secret exec --for <skill> -- <command>` directly. For a workflow that needs files before execution, call `prepare_credentials` with `names: ["<skill>"]`. It returns paths and usage instructions. An existing binding follows the signed-in account across machines. If a binding is missing, ask the owner to run `hearth secret bind <skill> <NAME>...` once. If the provider rejects the credential, ask the owner to update its value or permissions. Never read the value into chat, create a binding on the skill's own request, or fall back to unscoped secret execution.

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

### 4. SSH configuration, machine management, and large transfers

- `hearth ssh config`: writes Host entries for all reachable machines into `~/.ssh/config` (kept fresh automatically by the daemon) for `ssh` and VS Code / Cursor Remote-SSH.
- `hearth ssh status | keys | authorize <pubkey|file> | disable`: inspect or manage SSH access.
- `hearth device list | rename [<machine>] <name> | revoke <id>`: manage devices.
- `hearth self-update [--all | --tag <tag> | --machines m1,m2]`: update this machine or all online machines concurrently (relay-safe detached daemon restart over SSH).
- `hearth daemon start | stop | restart | status`: manage the background sync and relay daemon.
- `hearth transfer meta | submit | list | status | cancel`: cluster-to-cluster large dataset transfers when configured by the server admin.
