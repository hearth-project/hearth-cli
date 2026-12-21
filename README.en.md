<h1 align="center">Hearth</h1>

<p align="center">
  <b>Centralized multi-agent skills library and multi-machine remote control plane.</b><br>
  Store skills once across Codex / Claude Code / AGY (Antigravity) / Comate, and control any of your machines from any coding-agent chat.<br>
  <sub>Self-hosted · end-to-end encrypted · one Go binary for server and client</sub>
</p>

<p align="center">
  <b>English</b> · <a href="README.md">简体中文</a>
</p>

<p align="center">
  <a href="https://github.com/hearth-project/hearth-cli/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/hearth-project/hearth-cli/actions/workflows/ci.yml/badge.svg"></a>
  <img alt="Platforms" src="https://img.shields.io/badge/platform-Linux%20%7C%20macOS-lightgrey">
  <img alt="Arch" src="https://img.shields.io/badge/arch-x86__64%20%7C%20arm64-blue">
  <img alt="E2EE" src="https://img.shields.io/badge/encryption-end--to--end-green">
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/license-Apache--2.0-blue"></a>
</p>

<p align="center">
  <a href="#why-hearth">Why</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#features">Features</a> ·
  <a href="#agent-support">Agent support</a> ·
  <a href="#documentation">Docs</a> ·
  <a href="#development">Development</a>
</p>

---

## Why Hearth

AI coding agents are spread across GPU boxes, ephemeral containers, and laptops. Every new machine means copying skills again, re-wiring MCP servers, and setting up SSH; and when you want an agent on your laptop to inspect a GPU node, run a remote test, start a detached training job, or transfer files, you end up juggling terminals by hand.

Hearth focuses on two core jobs:

- **Centralized multi-agent skills library.** Keep one canonical copy of your skills, sync it across all your machines, and symlink resident skills into Codex, Claude Code, AGY (Antigravity), and Comate. Load non-resident personal and team skills on demand via `hearth mcp` search without bloating agent context.
- **Multi-machine remote control from any agent chat.** Built on direct SSH + WebSocket relay + live GPU/CPU/RAM/disk heartbeats + machine tags + parallel encrypted `hearth cp`, exposed both as `hearth mcp` tools (`list_machines`, `run_on_machine`, `run_on_machines`, `remote_job`, `read_remote_file`, `list_remote_dir`, `copy_between_machines`) and CLI commands (`hearth exec`, `hearth ssh job`, `hearth forward`, `hearth cp`).
- **End-to-end encryption & account safety.** Secrets (SSH keys, git/gh credentials, skill-declared token files) are encrypted on the client; the server stores ciphertext only. Hearth intentionally **does not auto-collect or sync coding-agent subscription OAuth login files** (`~/.codex/auth.json`, `~/.claude/.credentials.json`) across machines so each machine authenticates its own agent directly and avoids account-ban risk.
- **One command per machine.** Install the client to sync skills, register `hearth mcp`, bring up SSH / relay connectivity, and stream live machine resource heartbeats.

```text
  Machine A (Codex / Claude / AGY)                    ┌── Machine B (GPU / container)
  hearth mcp ──▶ list_machines / run_on_machine       │   direct SSH or WebSocket relay
                 run_on_machines / remote_job        ─┼── single & batch exec / bg jobs
                 read_remote_file / list_remote_dir   │   read-only inspect / port forward / cp
                 copy_between_machines / search_skills│
                      │         ┌──────────┐          └── Machine C (Mac / dev box)
                      └────────▶│  Hearth  │◀──────────── sync skills, tags & encrypted secrets
                                │  server  │              live GPU/CPU/RAM/disk heartbeats
                                └──────────┘
```

---

## Quick start

Server and client are the same `hearth` binary (Linux and macOS, x86_64 and ARM64). Deploy the server once, then install the client on each machine.

### 1. Deploy the server (one command)

On a Linux machine every dev machine can reach:

```bash
curl -fsSL https://raw.githubusercontent.com/hearth-project/hearth-cli/main/scripts/deploy-server.sh \
  | sh -s -- --host <server-ip-or-name>
```

This downloads the latest release (or builds from source when there is none and Go 1.26+ is installed), creates a self-signed certificate, and starts the server under a supervisor on port 8787. It prints the client install command; the same command is on the download page `https://<server>:8787/`. Re-run it to upgrade.

| Option | Default | |
| --- | --- | --- |
| `--host` | — (required) | IP or DNS name clients use |
| `--port` | `8787` | listen port |
| `--data` | `/var/lib/hearth` (root) / `~/hearth-server` | database, files, certificate |
| `--registration` | `invite` | `invite`, `open` (internal networks), `approval`, `closed` |
| `--tls-cert`, `--tls-key` | self-signed | your own certificate |

<details>
<summary>Other ways: Docker, systemd, PostgreSQL + S3</summary>

```bash
docker compose -f deploy/docker-compose.yml up -d                       # one container, SQLite + volume
docker compose -f deploy/docker-compose.yml exec hearth hearth server invite
hearth server install-service --data /var/lib/hearth …                  # prints a systemd unit
```

Several instances on PostgreSQL + S3: `deploy/docker-compose.scale.yml`. Everything about running the server (backups, migrations, quotas, administration): [Server guide](docs/en/server.md).
</details>

Invite users with `hearth server invite --data <dir>` (not needed with `--registration open`). After signing up, make yourself an admin: `hearth server admin grant <you@example.com> --data <dir>`. The administration pages are in the macOS menu bar app (`hearth app install`); on other systems use `hearth server admin ...`.

### 2. Install the client (one command per machine)

Copy the command from the server's download page; it looks like this:

```bash
setup=$(curl -fsSL --connect-timeout 10 -m 60 -k https://<server>:8787/install.sh) && sh -c "${setup:?empty Hearth installer}" sh                          # existing account, or open registration
setup=$(curl -fsSL --connect-timeout 10 -m 60 -k https://<server>:8787/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --invite <code>    # first machine on an invite-only server
```

`-k` is only for the first download from a self-signed server; after that the client trusts exactly that server's certificate. On a Mac the same command also installs the menu bar app (`--no-app` or `HEARTH_NO_APP=1` skips it).

The installer puts `hearth` in `~/.local/bin`, adds the `hearth` skill to Codex / DuCX / Claude Code (ducc) / AGY / Comate, assigns the default machine name from the lowercased hostname automatically, and starts SSH (with automatic WebSocket relay) and background sync; pass `--full` to also restore credentials and render all enabled agents immediately.

A new account prints a **recovery key** once. Keep it offline; it lets you recover if you forget the password. Never paste the password or the key into a chat.

### 3. Use it

From any Codex, Claude Code, or AGY conversation with `hearth mcp` connected:

| Say | What happens |
| --- | --- |
| *"list my online idle GPU machines"* | calls MCP `list_machines` to inspect aliases, tags, direct/relay routes, live GPU VRAM/util, CPU/RAM/disk, and workspaces |
| *"run `nvidia-smi` and tests on `rtx4090-01`"* | calls MCP `run_on_machine` and returns structured `exit_code`, `stdout`, `stderr`, and `duration_ms` |
| *"check disk space and git status across all `gpu` machines"* | calls MCP `run_on_machines` concurrently across matching machines and aggregates results |
| *"start a background training job on `rtx4090-01` and check its logs later"* | calls MCP `remote_job` (`start` / `status` / `logs` / `list` / `stop`) for detached jobs |
| *"read lines 1–80 of `train.yaml` on `rtx4090-01`"* | calls MCP `read_remote_file` / `list_remote_dir` for safe read-only remote inspection |
| *"copy `./ckpt` to `rtx4090-01:/data/`"* | calls MCP `copy_between_machines` (backed by parallel encrypted `hearth cp`) |

Or use the CLI directly:

```bash
hearth status                                      # login, sync, local resources, agents, library, next steps
hearth machine list [--tag gpu]                    # machines, live GPU/CPU/RAM/disk, tags, SSH aliases
hearth machine tag rtx4090-01 gpu train               # tag a machine (synced across devices)
hearth exec rtx4090-01 -- nvidia-smi                  # synchronous command on one machine (--cwd/--timeout/--env/--json)
hearth exec --tag gpu -- nvidia-smi                # concurrent batch execution by tag (--all / --machines too)
hearth ssh job start rtx4090-01 -- python train.py    # start a detached remote background job
hearth ssh job status rtx4090-01 <job-id>             # check running/exited state and exit code
hearth ssh job logs rtx4090-01 <job-id> --tail 100    # read tail or incremental --offset logs
hearth ssh job stop rtx4090-01 <job-id>               # stop a running background job
hearth forward rtx4090-01 6006:6006                   # port forwarding over direct SSH or relay (--reverse supported)
hearth cp ./ckpt rtx4090-01:/data/                    # parallel encrypted file transfer
hearth self-update --all                           # upgrade all online machines concurrently (relay-safe restart)
hearth lib mcp-install                             # register hearth MCP in Codex, DuCX, Claude Code (ducc), and AGY
hearth config --edit                               # every setting in one synced file
```

Every step in detail: [Quick start guide](docs/en/quickstart.md).

---

## Features

| | |
| --- | --- |
| **Centralized skills and agents** | One library rendered into Codex, Claude Code, AGY (Antigravity), and Comate (single copy, symlinked). Resident skills load directly; all other personal and team skills are discovered on demand through `hearth mcp` (`search_skills`, `list_skills`, `get_skill`), keeping context small. Team packages are versioned and can follow updates or stay `--pin`ned. |
| **Multi-machine remote control (MCP + CLI)** | Control every machine in your account from any coding-agent chat via `hearth mcp` (`list_machines`, `run_on_machine`, `run_on_machines`, `remote_job`, `read_remote_file`, `list_remote_dir`, `copy_between_machines`) or from any terminal (`hearth exec`, `hearth ssh job`, `hearth forward`, `hearth cp`). Uses direct SSH when reachable and falls back to the Hearth WebSocket relay automatically. |
| **Live resource heartbeats & machine tags** | The background daemon streams live GPU VRAM/utilization, CPU load, RAM, and disk free space on every heartbeat. Combine with synced tags (`hearth machine tag`, `[ssh.tags]`) to filter machines in `hearth machine list`, `list_machines`, and `hearth exec --tag`. |
| **SSH, WebSocket relay & port forwarding** | Logged-in Linux machines accept public-key-only SSH from your own active devices (port 8022, verified against end-to-end encrypted host keys). Works via `hearth ssh`, `hearth forward`, `hearth ssh config` (VS Code / Cursor Remote-SSH), and through outbound WebSocket relay for private containers behind firewalls (server relays SSH ciphertext only). |
| **Files and big data** | `hearth cp` copies between your machines directly: parallel TCP, AES-256-GCM, resumable, never through the server. `hearth transfer` hands large datasets to an organisation's DataTool-compatible transfer service. |
| **End-to-end encrypted credentials** | SSH keys, git / gh logins, and skill-declared token files sync as end-to-end encrypted secrets and materialize on demand with mode 0600 (`prepare_credentials` / `hearth secret use`). Agent subscription OAuth login files are intentionally excluded from auto-sync to avoid account-ban risks. |
| **Teams** | Invite codes, roles, team-to-team sharing, and bidirectional git repository sync. Top personal skills/agents can auto-share to teams, and top team packages can auto-link across your agents. |
| **Server** | SQLite + a local directory by default; PostgreSQL + S3 for multi-instance deployments. Includes supervisor, log rotation, quotas, online backups, migrations, and a macOS menu bar app. |

---

## Agent support

| Capability | Codex / DuCX | Claude Code (incl. ducc) | AGY (Antigravity) | Comate |
| --- | :---: | :---: | :---: | :---: |
| centralized skills rendered (symlinks) | ✅ (`~/.codex` / `~/.baidu-cx`) | ✅ (`~/.claude`) | ✅ (`~/.gemini/antigravity`) | ✅ |
| agents and instruction files rendered | ✅ | ✅ | — | — |
| auto-register `hearth` MCP (skills + remote control) | ✅ | ✅ | ✅ (`mcp_config.json`) | manual |
| project-local skill directory search | `.codex/skills`, `.agents/skills` | `.claude/skills` | `.agent/skills` | — |
| `hearth` skill installed automatically | ✅ | ✅ | ✅ | ✅ |
| auto-sync subscription OAuth login files | ❌ (disabled by design) | ❌ (disabled by design) | ❌ (per-machine login) | — |

`hearth agents list` shows enabled and supported agents on your machine. Adding another agent: [Agent integration](docs/en/agent-integration.md).

---

## Documentation

| Topic | English | 中文 |
| --- | --- | --- |
| Server and clients in 10 minutes | [Quick start](docs/en/quickstart.md) | [快速上手](docs/zh/quickstart.md) |
| Install, upgrade, uninstall the client | [Installation](docs/en/installation.md) | [安装指南](docs/zh/installation.md) |
| Node / Codex CLI / Claude Code / AGY on a new machine | [Client software setup](docs/en/client-env.md) | [客户端软件环境](docs/zh/client-env.md) |
| Remote control, skills library, credentials, teams | [Usage](docs/en/usage.md) | [使用指南](docs/zh/usage.md) |
| Running and administering the server | [Server](docs/en/server.md) | [服务器](docs/zh/server.md) |
| FAQ and troubleshooting | [Troubleshooting](docs/en/troubleshooting.md) | [故障排查](docs/zh/troubleshooting.md) |
| Adding an agent | [Agent integration](docs/en/agent-integration.md) | [Agent 接入](docs/zh/agent-integration.md) |
| Every command | [CLI reference](docs/cli.md) | — |
| How it works inside | [Technical reference](docs/en/reference.md) | — |
| The agent skill | [skills/hearth/SKILL.md](skills/hearth/SKILL.md) | — |

---

## Development

```bash
go test -race ./...                                                          # SQLite + local files
HEARTH_TEST_POSTGRES=postgres://… HEARTH_TEST_S3=fake go test -race ./...   # PostgreSQL + S3
scripts/deploy-server.sh --host 127.0.0.1 --source --data /tmp/hearth       # a local server from this checkout
hearth docs cli > docs/cli.md                                                # regenerate the CLI reference
```

Contributions are welcome: see [CONTRIBUTING](CONTRIBUTING.md) and the [Code of Conduct](CODE_OF_CONDUCT.md). Getting help: [SUPPORT](SUPPORT.md). Security issues: [SECURITY](SECURITY.md). Changes: [CHANGELOG](CHANGELOG.md).

## License

[Apache License 2.0](LICENSE)
