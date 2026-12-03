# FAQ and troubleshooting

[中文](../zh/troubleshooting.md) · [Back to README](../../README.en.md)

Start with `hearth onboard status`: it checks install, login, workspace, background sync, agents and the skill, and lists the next steps in order.

## Installing

**`hearth: command not found` after installing.**
It is in `~/.local/bin`. In the current terminal run `export PATH="$HOME/.local/bin:$PATH"`. Current installers add it to `~/.bashrc` / `~/.profile`; older ones did not, so run the install command again.

**`certificate signed by unknown authority` / `x509` errors.**
The server is self-signed and this machine has no copy of its certificate. Re-run the admin's install command (`--install-only` is fine): it stores `~/.hearth/ca.pem`, which workspaces pick up automatically. Or `hearth setup --ca-cert <file>`. Do not replace the pin with `-k`.

**`curl: (90) SSL: public key does not match pinned public key`.**
The server certificate changed, or this is not your server. Ask the admin for the new command; do not drop the pin.

**The installer has no build for this platform.**
Builds exist for linux / darwin x amd64 / arm64; on Windows use WSL. Other platforms: the admin adds them with `scripts/build-dist.sh`, or build from source.

## Login and account

**Asked for an invite code.** The server is invite-only (`/v1/info` says `invite`); get a code from the admin and pass `--invite <code>`.

**`403 account disabled`.** An admin disabled the account.

**Forgot the master password.** `hearth recover` resets it with the recovery key; every device has to log in again. If you also lost the key and previously enabled administrator recovery, ask your operator for a private reset code. On any machine run `hearth recover --reset-code --server <URL> --email <account-email>`. Enter the code and your new password in your terminal. Your backups stay readable and your devices stay signed in. See [enabling administrator recovery](server.md#administrator-assisted-password-reset).

**Someone saw the recovery key.** `hearth recovery-key rotate`; the old key stops working at once.

## Multi-machine remote control & MCP

**The agent chat does not see `list_machines` / `run_on_machine` / `remote_job` / `search_skills`.**
Run `hearth lib mcp-install` to register `hearth mcp` in Codex, Claude Code, and AGY (`${AGY_HOME:-~/.gemini/antigravity}/mcp_config.json`), then open a fresh agent session. `hearth onboard status` shows whether each agent's MCP entry is registered.

**`run_on_machine` / `hearth exec` timed out or truncated output.**
Raise `timeout_sec` (`--timeout`) or `max_output_bytes` for short commands. For tasks longer than 1–2 minutes (training, builds, benchmarks), start a detached job with `remote_job` (`action: "start"`) or `hearth ssh job start <machine> -- <cmd>` and inspect it with `status` and `logs` (`tail_lines` / `offset_bytes`).

**`remote_job` cannot find an older job.**
Job metadata and logs live under `${XDG_RUNTIME_DIR:-/tmp}/hearth-jobs-$(id -u)/` on the remote host and are cleared if the machine or container restarts. Run `hearth ssh job list <machine>` to see existing jobs.

## Library and credentials

**`library: refusing to upload: N likely secret(s) in the library`.**
The library (skills, agents, settings) is stored in plaintext. Credential files inside skills sync encrypted by themselves; a likely secret elsewhere (config, recipes, agent files) refuses the upload, and library sync stops until it is fixed. Move the real values into local auth files, back them up with `hearth secret set <name> --file <file> --restore-to <path>`, and have the skill read the file; mark lines that really are documented examples with a `hearth:allow-secret` comment.

**An auth file is missing on the new machine.** `hearth secret list` shows whether it was stored, `hearth secret restore` writes it back; if it never was, run `hearth learn` or `hearth secret set --file` on the original machine. Note: coding-agent subscription OAuth login files (`~/.codex/auth.json`, `~/.claude/.credentials.json`) are intentionally not synced across machines — sign in directly on each machine.

## SSH between machines

**`hearth ssh <machine>` says the machine does not answer.** The machine's sshd is not reachable from here (a container on a private network, a firewall). If both sides run a current Hearth with `[ssh] relay` not `false`, `hearth ssh`, `hearth cp` and the `~/.ssh/config` entries go through the Hearth server by themselves ([usage](usage.md#ssh-between-your-machines)). When they do not, on the machine: `hearth self-update`, then `hearth daemon stop && hearth daemon start`; the daemon log has a `relay: connected` line when it joined. `hearth ssh status` says whether its sshd runs.

**`that machine is not connected to the relay`.** The machine's daemon is not running, is too old, or has `[ssh] relay = false`. Same steps on the machine. A machine that is switched off or restarted comes back when its daemon starts again.

**`sshd is not running on that machine`.** The daemon is connected, but the sshd it serves is down: `hearth ssh status` on the machine; `hearth ssh enable` starts it.

**Plain `ssh <host>` works for some machines only.** The Hearth block in `~/.ssh/config` gets a `ProxyCommand` line only for a machine that does not answer from this machine but is connected to the relay, and on a Mac a machine that is neither reachable nor on the relay is left out until it is online again; the block is rewritten on every sync. On a Linux machine it exists after `hearth ssh config`.

## Server

**`507` / `storage quota exceeded`.** The account is over its quota and uploads pause. The admin raises it (`hearth server admin quota <email> <size>`), or remove unneeded large library files / secrets.

**The server died and did not come back.** Run it with `hearth server start` (supervised) or systemd (`hearth server install-service`). After a container restart the entrypoint must run `hearth server start` again.

**Old client.** `hearth self-update`.

## Still stuck

Collect `hearth onboard status --json`, `hearth status` and the relevant lines of the background sync log (no secret values) and report them.
