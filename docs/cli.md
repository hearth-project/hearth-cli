# Hearth command reference

Generated from `hearth --help` by `hearth docs cli > docs/cli.md`; every command also has `--help`.

| Command | Description |
|---|---|
| [`hearth setup`](#hearth-setup) | Log in, enable SSH, and start background sync (new machine; --full also syncs skills and credentials) |
| [`hearth status`](#hearth-status) | Everything at a glance: login, background sync, storage, agents, library and what to do next |
| [`hearth config`](#hearth-config) | Show the single settings file (skills, agents, tools, MCP, workspaces) |
| [`hearth ssh`](#hearth-ssh) | SSH to your machines with Hearth managing the keys (no machine: list them) |
| [`hearth ssh exec`](#hearth-ssh-exec) | Run a non-interactive command on one machine or concurrently across many (--all / --machines / --tag) |
| [`hearth ssh job`](#hearth-ssh-job) | Start and monitor detached background jobs on remote machines |
| [`hearth ssh job start`](#hearth-ssh-job-start) | Start a detached background job on a remote machine |
| [`hearth ssh job status`](#hearth-ssh-job-status) | Show whether a remote job is running and tail its output |
| [`hearth ssh job logs`](#hearth-ssh-job-logs) | Read output logs from a remote job |
| [`hearth ssh job list`](#hearth-ssh-job-list) | List remote background jobs on a machine |
| [`hearth ssh job stop`](#hearth-ssh-job-stop) | Stop a running remote job |
| [`hearth ssh forward`](#hearth-ssh-forward) | Forward TCP ports to/from another machine (direct SSH or Hearth relay automatically) |
| [`hearth ssh enable`](#hearth-ssh-enable) | Accept SSH on this machine (default on Linux) |
| [`hearth ssh disable`](#hearth-ssh-disable) | Stop accepting SSH on this machine (--all: on every machine of the account) |
| [`hearth ssh authorize`](#hearth-ssh-authorize) | Also accept a key that is not a Hearth device (e.g. an existing laptop key) |
| [`hearth ssh status`](#hearth-ssh-status) | This machine's sshd: running, address, accepted keys |
| [`hearth ssh keys`](#hearth-ssh-keys) | Keys your machines accept |
| [`hearth ssh unauthorize`](#hearth-ssh-unauthorize) | Remove a key added with authorize |
| [`hearth ssh config`](#hearth-ssh-config) | Write Host entries for your machines into ~/.ssh/config (kept up to date by the daemon) |
| [`hearth exec`](#hearth-exec) | Run a non-interactive command on one machine or concurrently across many (--all / --machines / --tag) |
| [`hearth forward`](#hearth-forward) | Forward TCP ports to/from another machine (direct SSH or Hearth relay automatically) |
| [`hearth cp`](#hearth-cp) | Copy files or directories between your machines, directly (parallel connections, resumable) |
| [`hearth transfer`](#hearth-transfer) | Copy large directories between storage systems with a DataTool-compatible service (asynchronous, server-side) |
| [`hearth transfer meta`](#hearth-transfer-meta) | What the service can copy: storages, allowed directions, path hints, defaults and limits |
| [`hearth transfer submit`](#hearth-transfer-submit) | Submit a copy task (shows the plan and asks first) |
| [`hearth transfer list`](#hearth-transfer-list) | Tasks submitted from this machine (--all: every task on the service) |
| [`hearth transfer status`](#hearth-transfer-status) | State, progress and error of one task |
| [`hearth transfer cancel`](#hearth-transfer-cancel) | Cancel a task (only your own, unless --force) |
| [`hearth machine`](#hearth-machine) | List machines, tags, live resources, health checks and default workspaces |
| [`hearth machine list`](#hearth-machine-list) | List your machines, tags, live resources, tools and status |
| [`hearth machine inspect`](#hearth-machine-inspect) | Show a machine's public health report |
| [`hearth machine check`](#hearth-machine-check) | Check this machine's health now and report it (the daemon does it every 5 minutes) |
| [`hearth machine add`](#hearth-machine-add) | Add or update a profile (--here: match machines like this one) |
| [`hearth machine tag`](#hearth-machine-tag) | View or update tags on a machine (synced via config.toml [ssh.tags]) |
| [`hearth machine install-command`](#hearth-machine-install-command) | Print a one-time command that installs hearth on a new machine and logs it in (30 minutes, once) |
| [`hearth machine enroll-key`](#hearth-machine-enroll-key) | Create, list, and revoke enrollment keys for unattended worker onboarding |
| [`hearth machine enroll-key create`](#hearth-machine-enroll-key-create) | Create a new machine enrollment key (raw key is shown once) |
| [`hearth machine enroll-key list`](#hearth-machine-enroll-key-list) | List enrollment keys for your account |
| [`hearth machine enroll-key revoke`](#hearth-machine-enroll-key-revoke) | Revoke an enrollment key (and optionally all devices enrolled with it) |
| [`hearth machine wait`](#hearth-machine-wait) | Wait until a machine matching --tag or --alias comes online and is SSH-ready |
| [`hearth machine rm`](#hearth-machine-rm) | Remove a profile |
| [`hearth machine use`](#hearth-machine-use) | Apply profiles to this machine even if they do not match (no names: clear) |
| [`hearth machine facts`](#hearth-machine-facts) | Print the detected facts as JSON |
| [`hearth device`](#hearth-device) | Manage devices |
| [`hearth device list`](#hearth-device-list) | List devices |
| [`hearth device rename`](#hearth-device-rename) | Name a machine (shown as name (host), its SSH host name); one argument: this machine; "" clears it |
| [`hearth device revoke`](#hearth-device-revoke) | Revoke a device's access (rotate any credentials it had) |
| [`hearth join`](#hearth-join) | Join this machine or container as a scoped worker using an enrollment key |
| [`hearth leave`](#hearth-leave) | Sign off this ephemeral worker device and remove its local state |
| [`hearth run`](#hearth-run) | Join as an ephemeral worker, run a command, and leave cleanly on exit |
| [`hearth lib`](#hearth-lib) | Shared skills/agents/instructions library for all agents |
| [`hearth lib import`](#hearth-lib-import) | Copy an agent's existing skills, agents and instructions into the library |
| [`hearth lib sync`](#hearth-lib-sync) | Render the library into every agent (skills symlinked, agents converted) |
| [`hearth lib push`](#hearth-lib-push) | Upload the library to your private space on the server |
| [`hearth lib pull`](#hearth-lib-pull) | Download the library from the server and render it |
| [`hearth lib status`](#hearth-lib-status) | List library contents |
| [`hearth lib config`](#hearth-lib-config) | Show the single settings file (skills, agents, tools, MCP, workspaces) |
| [`hearth lib skills-dir`](#hearth-lib-skills-dir) | Where the one copy of the skills is stored (default <library>/skills); saved in <library>/config.toml |
| [`hearth lib search`](#hearth-lib-search) | Search skills the way the MCP tool does |
| [`hearth lib stats`](#hearth-lib-stats) | Most used skills, last 30 days (MCP get_skill) |
| [`hearth lib usage`](#hearth-lib-usage) | Skill usage counts on the server (ranking: hearth lib stats --server) |
| [`hearth lib usage prune`](#hearth-lib-usage-prune) | Delete the usage counts of deleted, renamed or test skills (default: every skill that no longer exists here) |
| [`hearth lib resident`](#hearth-lib-resident) | Make the most used skills resident (server ranking across your machines) |
| [`hearth lib mcp-install`](#hearth-lib-mcp-install) | Register the Hearth MCP server (skills + multi-machine control) with Codex, Claude Code and AGY |
| [`hearth lib find`](#hearth-lib-find) | Search every source for shared skills and agents |
| [`hearth lib link`](#hearth-lib-link) | Use a shared skill (or --agent) in every agent; from a team it follows the newest version (--pin / --version N freeze it) |
| [`hearth lib unlink`](#hearth-lib-unlink) | Stop using a shared skill (or --agent) |
| [`hearth lib links`](#hearth-lib-links) | List linked shared skills and agents: version, whether it follows newer ones (--check: and the newest) |
| [`hearth lib update`](#hearth-lib-update) | Show (and with --yes apply) newer versions of linked items |
| [`hearth lib publish`](#hearth-lib-publish) | Publish a library skill or agent as a new immutable version (maintainers) |
| [`hearth lib source`](#hearth-lib-source) | Where shared skills/agents come from (searched after the local library, in order) |
| [`hearth lib source add`](#hearth-lib-source-add) | Add a source |
| [`hearth lib source add team`](#hearth-lib-source-add-team) | Use a team's packages |
| [`hearth lib source add git`](#hearth-lib-source-add-git) | Use a git repository of skills (skills/<name>/SKILL.md or a flat list) |
| [`hearth lib source list`](#hearth-lib-source-list) | List sources in lookup order |
| [`hearth lib source rm`](#hearth-lib-source-rm) | Remove a source |
| [`hearth agents`](#hearth-agents) | Which coding agents hearth integrates with (default: codex, claude, agy) |
| [`hearth agents list`](#hearth-agents-list) | Show supported and enabled agents |
| [`hearth agents enable`](#hearth-agents-enable) | Enable an agent (synced setting) |
| [`hearth agents home`](#hearth-agents-home) | Use a per-user config dir for an agent, e.g. '${WORKSPACE}/.codex' (synced) |
| [`hearth agents pull`](#hearth-agents-pull) | Set up an agent on this machine: link skills/agents and register Hearth MCP |
| [`hearth agents disable`](#hearth-agents-disable) | Disable an agent |
| [`hearth team`](#hearth-team) | Teams: share skills and agents with colleagues (create, invite, join, share) |
| [`hearth team create`](#hearth-team-create) | Create a team (you become owner); then invite people with hearth team invite |
| [`hearth team list`](#hearth-team-list) | Teams you belong to or can read, with how many skills and agents each shares |
| [`hearth team invite`](#hearth-team-invite) | Make an invite code; whoever has it (and an account) joins with hearth team join <code> |
| [`hearth team join`](#hearth-team-join) | Join a team with an invite code from one of its members |
| [`hearth team leave`](#hearth-team-leave) | Leave a team |
| [`hearth team share`](#hearth-team-share) | Share skills or agents of your library with a team (a new version each time they change) |
| [`hearth team unshare`](#hearth-team-unshare) | Remove skills or agents from a team, with every version shared (maintainers) |
| [`hearth team share-top`](#hearth-team-share-top) | Share your most used skills and agents with your teams now (automatic every 20 min; [teams] share_top in config.toml) |
| [`hearth team use-top`](#hearth-team-use-top) | Keep your teams' most used skills and agents in all your agents now (automatic every 20 min; [teams] use_top) |
| [`hearth team share-with`](#hearth-team-share-with) | Let another team's members use this team's skills and agents (owners; --off to stop); no other team: list |
| [`hearth team members`](#hearth-team-members) | List members |
| [`hearth team add`](#hearth-team-add) | Add a member or change their role (owner only) |
| [`hearth team remove`](#hearth-team-remove) | Remove a member (owners), or leave (yourself) |
| [`hearth team share-usage`](#hearth-team-share-usage) | Upload your usage counts of this team's published skills (opt-in, last 30 days) |
| [`hearth team stats`](#hearth-team-stats) | Most used skills in a team (last 30 days, from members who share usage) |
| [`hearth team repo`](#hearth-team-repo) | The team's git repository: its skills/ and agents/ sync into the team every day; the team's new items go back as a review |
| [`hearth team repo set`](#hearth-team-repo-set) | Bind a repository to the team (owners); --machine: one of your machines that syncs it |
| [`hearth team repo sync`](#hearth-team-repo-sync) | Sync now: on the syncing machine it runs here; elsewhere it asks that machine to |
| [`hearth team repo unset`](#hearth-team-repo-unset) | Unbind the repository (owners); the team keeps its items |
| [`hearth team packages`](#hearth-team-packages) | Skills and agents published in a team |
| [`hearth mcp-config`](#hearth-mcp-config) | MCP servers for every agent from [mcp.servers] in config.toml (secrets via ${secret:NAME}) |
| [`hearth mcp-config import`](#hearth-mcp-config-import) | Import an agent's mcpServers; credential env values become secrets |
| [`hearth mcp-config sync`](#hearth-mcp-config-sync) | Register the config.toml [mcp.servers] in Codex, DuCX, Claude Code, AGY and Comate |
| [`hearth mcp-config list`](#hearth-mcp-config-list) | List the MCP servers of config.toml |
| [`hearth secret`](#hearth-secret) | End-to-end encrypted credentials (tokens, config files, keys) |
| [`hearth secret set`](#hearth-secret-set) | Store a secret (value from --file, stdin, or a hidden prompt) |
| [`hearth secret restore`](#hearth-secret-restore) | Write file secrets back to their paths (mode 0600); names: only those |
| [`hearth secret bind`](#hearth-secret-bind) | Replace a skill's credential binding with these stored names |
| [`hearth secret unbind`](#hearth-secret-unbind) | Remove a skill's credential binding |
| [`hearth secret get`](#hearth-secret-get) | Print a secret's value |
| [`hearth secret list`](#hearth-secret-list) | List secret names (not values) |
| [`hearth secret rm`](#hearth-secret-rm) | Delete a secret |
| [`hearth secret exec`](#hearth-secret-exec) | Run with a skill’s bound credentials (--for), or all environment secrets when omitted |
| [`hearth secret use`](#hearth-secret-use) | Write the credentials a skill or file secret needs (0600) for a while; removed after --ttl |
| [`hearth secret clean`](#hearth-secret-clean) | Remove the credential files written on demand (hearth secret use, prepare_credentials) now |
| [`hearth init`](#hearth-init) | Make a directory your hearth workspace (state in <dir>/.hearth; --move-login brings the login of ~/.hearth) |
| [`hearth daemon`](#hearth-daemon) | Continuously sync skills library, SSH connectivity, and machine heartbeat in the foreground |
| [`hearth daemon start`](#hearth-daemon-start) | Start the daemon in the background |
| [`hearth daemon stop`](#hearth-daemon-stop) | Stop the background daemon |
| [`hearth daemon restart`](#hearth-daemon-restart) | Restart the background daemon (safe over relay SSH with --detached) |
| [`hearth daemon status`](#hearth-daemon-status) | Show whether the daemon is running |
| [`hearth daemon rc`](#hearth-daemon-rc) | Enable, disable, or inspect managed ~/.bashrc and ~/.zshrc identity blocks |
| [`hearth self-update`](#hearth-self-update) | Replace this binary (or online machines with --all/--tag/--machines) with the server's build |
| [`hearth uninstall`](#hearth-uninstall) | Remove Hearth from this machine (stop daemon, revoke device, clean rc/skills/MCP, remove app and binary) |
| [`hearth login`](#hearth-login) | Log in and register this machine as a device |
| [`hearth logout`](#hearth-logout) | Revoke this device, clear its local login and clean temporary credentials |
| [`hearth whoami`](#hearth-whoami) | Show the local identity and this workspace's hearth login |
| [`hearth passwd`](#hearth-passwd) | Change the master password (other devices keep working) |
| [`hearth recover`](#hearth-recover) | Reset a forgotten password with a Recovery Key (signs out devices) or an administrator reset code |
| [`hearth recovery-key`](#hearth-recovery-key) | Manage the account recovery key |
| [`hearth recovery-key delegate`](#hearth-recovery-key-delegate) | Allow an operator to recover this vault with their public key, or withdraw that access |
| [`hearth recovery-key rotate`](#hearth-recovery-key-rotate) | Issue a new recovery key and invalidate the old one (e.g. it was shown to someone) |
| [`hearth server`](#hearth-server) | Run the sync server (SQLite + local directory by default; PostgreSQL and S3 optional) |
| [`hearth server invite`](#hearth-server-invite) | Create single-use registration invite codes (run on the server host) |
| [`hearth server gencert`](#hearth-server-gencert) | Create a self-signed TLS certificate in the data directory |
| [`hearth server migrate`](#hearth-server-migrate) | Copy all data to other storage backends (e.g. SQLite + directory -> PostgreSQL + S3) |
| [`hearth server backup`](#hearth-server-backup) | Write a consistent backup (SQLite + blob files) into a new directory while the server runs |
| [`hearth server admin`](#hearth-server-admin) | Administer accounts, quotas, invites and storage (run with access to the server's storage) |
| [`hearth server admin stats`](#hearth-server-admin-stats) | Totals for the whole server |
| [`hearth server admin users`](#hearth-server-admin-users) | List accounts with their usage (largest first) |
| [`hearth server admin user`](#hearth-server-admin-user) | Show one account |
| [`hearth server admin disable`](#hearth-server-admin-disable) | Block login and every token of an account (data is kept) |
| [`hearth server admin enable`](#hearth-server-admin-enable) | Re-enable a disabled account, or approve one waiting (registration approval) |
| [`hearth server admin quota`](#hearth-server-admin-quota) | Set an account's storage quota (e.g. 20GiB) |
| [`hearth server admin revoke-devices`](#hearth-server-admin-revoke-devices) | Log out every device of an account (e.g. after a leaked password) |
| [`hearth server admin delete-user`](#hearth-server-admin-delete-user) | Delete an account and all its library, secrets and data |
| [`hearth server admin recovery-keygen`](#hearth-server-admin-recovery-keygen) | Create an offline operator recovery key and print the public key for users |
| [`hearth server admin reset-password`](#hearth-server-admin-reset-password) | Issue a 30-minute bearer reset code for an enrolled account |
| [`hearth server admin grant`](#hearth-server-admin-grant) | Make an account an admin of this server (it gets the administration pages in the Hearth app and can use hearth app admin-call) |
| [`hearth server admin ungrant`](#hearth-server-admin-ungrant) | Remove an admin (not the last one) |
| [`hearth server admin admins`](#hearth-server-admin-admins) | List admins |
| [`hearth server admin invites`](#hearth-server-admin-invites) | List invites (create with `hearth server invite`) |
| [`hearth server admin invites revoke`](#hearth-server-admin-invites-revoke) | Revoke an unused invite |
| [`hearth server admin gc`](#hearth-server-admin-gc) | Run expiry pass and delete orphaned blobs |
| [`hearth server start`](#hearth-server-start) | Run the server in the background under a supervisor (restarts it if it exits or hangs; rotated log) |
| [`hearth server stop`](#hearth-server-stop) | Stop the supervised server (graceful) |
| [`hearth server restart`](#hearth-server-restart) | Restart the supervised server with the flags it was started with |
| [`hearth server status`](#hearth-server-status) | Show the supervised server: pids, uptime, restarts, health |
| [`hearth server install-service`](#hearth-server-install-service) | Print a systemd unit for these server flags (when systemd runs; containers: use `hearth server start`) |
| [`hearth app`](#hearth-app) | The macOS menu bar app: your machines at a glance, and the console in a window |
| [`hearth app data`](#hearth-app-data) | Print the account's overview, library and teams as JSON (the macOS app's own pages read it) |
| [`hearth app admin-data`](#hearth-app-admin-data) | Print the administration pages' documents as JSON (admin accounts only; the macOS app reads it) |
| [`hearth app admin-call`](#hearth-app-admin-call) | Send one request to /v1/admin/... as the signed-in admin and print the JSON reply (the macOS app's admin actions use it) |
| [`hearth app call`](#hearth-app-call) | Send one request to /v1/me... or /v1/admin/... as the signed-in user and print the JSON reply (the macOS app's actions use it) |
| [`hearth app update`](#hearth-app-update) | Check for a newer macOS menu bar app and install it after confirmation |
| [`hearth app install`](#hearth-app-install) | Install (or update) the menu bar app from your server into ~/Applications and start it |
| [`hearth app open`](#hearth-app-open) | Start the menu bar app |
| [`hearth app uninstall`](#hearth-app-uninstall) | Quit and remove the menu bar app |
| [`hearth docs`](#hearth-docs) | Documentation: how to install the agents' software (env), the command reference (cli) |
| [`hearth docs env`](#hearth-docs-env) | How to install and check Node, Codex CLI, Claude Code and AGY |
| [`hearth docs cli`](#hearth-docs-cli) | Print the command reference as Markdown |
| [`hearth mcp`](#hearth-mcp) | Serve centralized skill search and multi-machine remote control over MCP on stdio |
| [`hearth onboard`](#hearth-onboard) | Machine setup status and next steps (used by the hearth agent skill) |
| [`hearth onboard status`](#hearth-onboard-status) | What is set up on this machine and what to do next |
| [`hearth onboard install-skill`](#hearth-onboard-install-skill) | Install the hearth skill into every agent on this machine (--print shows it) |
| [`hearth register`](#hearth-register) | Create an account (prints a one-time recovery key) |

## hearth setup

Log in, enable SSH, and start background sync (new machine; --full also syncs skills and credentials)

```text
hearth setup [flags]

Flags:
      --aigate[=true|false]        sign in with Ruliu/EAC (auto-enabled on EAC servers when no --token is given; pass --aigate=false for master password)
      --alias string               optional name for this machine (default: auto-generated; rename later with hearth device rename or the Hearth app)
      --ca-cert string             PEM certificate to trust for a self-signed server
      --device string              device name (default: hostname)
      --email string               account email (default: this machine's local identity, as hearth login)
      --full[=true|false]          sync library, skills, team sources and managed credentials now instead of lightweight on-demand setup
      --insecure[=true|false]      allow plain HTTP to a non-loopback server
      --invite string              invite code: create the account first (first machine only)
      --new[=true|false]           create the account first (first machine only; on EAC/Ruliu servers bare setup auto-creates accounts on QR scan; password-only servers in invite mode also need --invite)
      --no-app[=true|false]        on a Mac, do not install the menu bar app [$HEARTH_NO_APP=1]
      --no-daemon[=true|false]     do not start background sync
      --no-import[=true|false]     with --full, do not auto-import this machine's skills and agents into the library
      --no-register[=true|false]   never create the account; fail when the login does not exist
      --server string              server URL (default: this login's, $HEARTH_SERVER, or the server hearth was installed from)
      --shared[=true|false]        mark the workspace as shared by multiple people on one Unix account (disables implicit $HOME fallback)
      --switch[=true|false]        replace an existing login to another account or server
      --team string                join a team with this invite code, or create a team of this name
      --token string               one-time install token from an install command (the Hearth app, hearth machine install-command): log in without the password (works once, 30 minutes) [$HEARTH_INSTALL_TOKEN]
```

## hearth status

Everything at a glance: login, background sync, storage, agents, library and what to do next

```text
hearth status [flags]

Flags:
      --json[=true|false]   machine-readable (onboard status plus the daemon heartbeat)
```

## hearth config

Show the single settings file (skills, agents, tools, MCP, workspaces)

```text
hearth config [flags]

Flags:
      --edit[=true|false]   open the file in $EDITOR
```

## hearth ssh

Every Linux machine of your account accepts SSH from your own devices: Hearth gives each device a key,
keeps the public keys (plus each device's ~/.ssh/id_*.pub) end-to-end encrypted, writes the keys of your
active devices into a marked block of ~/.ssh/authorized_keys, and runs the system sshd the way it is set
up by hand on GPU containers (public keys only, the machine's own addresses only, port 8022; an sshd already listening
there is used as it is). Revoking a device removes its keys everywhere within a minute.

  hearth ssh                 machines you can reach
  hearth ssh <machine>       log in (part of the name is enough)
  hearth ssh exec <machine> -- <cmd>     run a command with structured output & timeout
  hearth ssh job start <machine> -- <cmd>  run & monitor a detached background job
  hearth ssh forward <machine> 8000:8000 forward TCP ports (direct or relay)
  hearth ssh -t <machine> -- <command>   run a command that needs a terminal (QR-code login)
  hearth ssh config          Host entries in ~/.ssh/config (VS Code / Cursor Remote-SSH, scp, rsync)

```text
hearth ssh [machine] [-- command ...] [flags]

Flags:
  -t, --tty[=true|false]   give the command a terminal (logins that show a QR code or ask questions): hearth ssh -t <machine> -- <command>
```

## hearth ssh exec

Executes a command on one or more Hearth machines over managed SSH (direct or relay automatically),
with optional working directory, timeout, environment variables, and bounded concurrency.

  hearth exec gpu-a -- nvidia-smi
  hearth exec gpu-a --cwd /workspace/app --timeout 120 -- pytest -q
  hearth exec --all -- uptime
  hearth exec --machines gpu-a,gpu-b -- nvidia-smi --query-gpu=utilization.gpu --format=csv,noheader
  hearth exec --tag gpu --concurrency 4 -- df -h
  hearth ssh exec gpu-a --json -- uname -a

```text
hearth ssh exec [machine] -- <command...> [flags]

Flags:
      --all[=true|false]    run concurrently on all online machines in this account
      --concurrency int     max parallel executions in batch mode (max 20) (default 5)
      --cwd string          working directory on the target machine(s)
  -e, --env stringArray     environment variable KEY=VALUE (repeatable)
      --json[=true|false]   output structured JSON
      --machines strings    comma-separated list of target machines for concurrent batch execution
      --max-bytes int       max stdout/stderr bytes to capture per machine (default 32768)
      --tag string          run concurrently on all online machines carrying this tag
      --timeout int         per-machine timeout in seconds (max 600) (default 60)
```

## hearth ssh job

Start and monitor detached background jobs on remote machines

```text
hearth ssh job
```

## hearth ssh job start

Start a detached background job on a remote machine

```text
hearth ssh job start <machine> -- <command...> [flags]

Flags:
      --cwd string        working directory on the target machine
  -e, --env stringArray   environment variable KEY=VALUE (repeatable)
      --id string         optional custom job id
```

## hearth ssh job status

Show whether a remote job is running and tail its output

```text
hearth ssh job status <machine> <job-id> [flags]

Flags:
      --tail int   trailing log lines to show (default 40)
```

## hearth ssh job logs

Read output logs from a remote job

```text
hearth ssh job logs <machine> <job-id> [flags]

Flags:
      --offset int   byte offset for incremental log reads
      --tail int     trailing log lines to show (default 100)
```

## hearth ssh job list

List remote background jobs on a machine

```text
hearth ssh job list <machine>
```

## hearth ssh job stop

Stop a running remote job

```text
hearth ssh job stop <machine> <job-id> [flags]

Flags:
      --force[=true|false]   escalate to SIGKILL if still running
```

## hearth ssh forward

Forwards one or more TCP ports between this machine and another Hearth machine over
managed SSH (automatically falling back to the Hearth relay when direct SSH is blocked).

Port specs:
  8000                          localhost:8000 -> remote 127.0.0.1:8000
  8080:8000                     localhost:8080 -> remote 127.0.0.1:8000
  8080:10.0.0.5:8000            localhost:8080 -> remote 10.0.0.5:8000
  0.0.0.0:8080:127.0.0.1:8000   bind all interfaces on local port 8080

Examples:
  hearth forward gpu-a 8000:8000
  hearth forward gpu-a 6006 8888
  hearth forward -R gpu-a 9000:3000   expose local :3000 on gpu-a :9000

```text
hearth ssh forward <machine> <port-spec...> [flags]

Flags:
      --bind string            local bind address (or remote bind address with -R) (default "127.0.0.1")
  -R, --reverse[=true|false]   reverse forward (expose a local port on the remote machine)
```

## hearth ssh enable

Accept SSH on this machine (default on Linux)

```text
hearth ssh enable [flags]

Flags:
      --all[=true|false]   every machine of the account (synced setting)
```

## hearth ssh disable

Stop accepting SSH on this machine (--all: on every machine of the account)

```text
hearth ssh disable [flags]

Flags:
      --all[=true|false]   every machine of the account (synced setting)
```

## hearth ssh authorize

Also accept a key that is not a Hearth device (e.g. an existing laptop key)

```text
hearth ssh authorize <public key | file> [flags]

Flags:
      --name string   a name for the key (default: its comment)
```

## hearth ssh status

This machine's sshd: running, address, accepted keys

```text
hearth ssh status
```

## hearth ssh keys

Keys your machines accept

```text
hearth ssh keys
```

## hearth ssh unauthorize

Remove a key added with authorize

```text
hearth ssh unauthorize <id|name>
```

## hearth ssh config

Write Host entries for your machines into ~/.ssh/config (kept up to date by the daemon)

```text
hearth ssh config
```

## hearth exec

Executes a command on one or more Hearth machines over managed SSH (direct or relay automatically),
with optional working directory, timeout, environment variables, and bounded concurrency.

  hearth exec gpu-a -- nvidia-smi
  hearth exec gpu-a --cwd /workspace/app --timeout 120 -- pytest -q
  hearth exec --all -- uptime
  hearth exec --machines gpu-a,gpu-b -- nvidia-smi --query-gpu=utilization.gpu --format=csv,noheader
  hearth exec --tag gpu --concurrency 4 -- df -h
  hearth ssh exec gpu-a --json -- uname -a

```text
hearth exec [machine] -- <command...> [flags]

Flags:
      --all[=true|false]    run concurrently on all online machines in this account
      --concurrency int     max parallel executions in batch mode (max 20) (default 5)
      --cwd string          working directory on the target machine(s)
  -e, --env stringArray     environment variable KEY=VALUE (repeatable)
      --json[=true|false]   output structured JSON
      --machines strings    comma-separated list of target machines for concurrent batch execution
      --max-bytes int       max stdout/stderr bytes to capture per machine (default 32768)
      --tag string          run concurrently on all online machines carrying this tag
      --timeout int         per-machine timeout in seconds (max 600) (default 60)
```

## hearth forward

Forwards one or more TCP ports between this machine and another Hearth machine over
managed SSH (automatically falling back to the Hearth relay when direct SSH is blocked).

Port specs:
  8000                          localhost:8000 -> remote 127.0.0.1:8000
  8080:8000                     localhost:8080 -> remote 127.0.0.1:8000
  8080:10.0.0.5:8000            localhost:8080 -> remote 10.0.0.5:8000
  0.0.0.0:8080:127.0.0.1:8000   bind all interfaces on local port 8080

Examples:
  hearth forward gpu-a 8000:8000
  hearth forward gpu-a 6006 8888
  hearth forward -R gpu-a 9000:3000   expose local :3000 on gpu-a :9000

```text
hearth forward <machine> <port-spec...> [flags]

Flags:
      --bind string            local bind address (or remote bind address with -R) (default "127.0.0.1")
  -R, --reverse[=true|false]   reverse forward (expose a local port on the remote machine)
```

## hearth cp

Copies a file or a directory to, from or between your machines. The control channel goes over
Hearth's SSH; the data goes straight between the two machines over parallel TCP connections,
encrypted with a key that only went through SSH (never through the Hearth server). Large files
travel in chunks over every connection at once; an interrupted copy resumes when run again; files
whose size and time already match are skipped. When the machines cannot connect directly in either
direction, the data goes through SSH port forwards. When both see the target on a shared disk,
it is copied there directly.

  hearth cp ./ckpt gpu-a:/data/            push into /data/ckpt on gpu-a
  hearth cp gpu-a:/data/ckpt .              pull
  hearth cp gpu-a:/data/ckpt gpu-b:/data/   between two machines (straight from gpu-a to gpu-b)

A target that is an existing directory or ends in / receives the source inside it (like cp -r).

```text
hearth cp <[machine:]source> <[machine:]target> [flags]

Flags:
      --compress string           zstd per chunk, kept where it helps: auto (across regions), on, off (default "auto")
      --force[=true|false]        copy files even when their size and time match
  -n, --no-clobber[=true|false]   keep files that already exist at the target
  -q, --quiet[=true|false]        no progress
  -j, --streams int               parallel data connections (default: 16 nearby, up to 64 across regions)
```

## hearth transfer

Submits copy tasks to a transfer service that moves a directory from one storage system to another
on its own side (e.g. between two clusters' shared file systems), tracks them, and cancels them.
The data does not pass through this machine or the Hearth server, and it is not encrypted or versioned
by Hearth: use `hearth cp` or the normal sync for personal state, small files and anything that must
stay end-to-end encrypted. The server admin provides the service address, token and path rules
(transfer.json in the server's data directory); [transfer] in config.toml overrides them
(see docs/en/usage.md).

  hearth transfer meta                      storages, allowed directions, limits
  hearth transfer submit --from a@one:/data/ckpt --to b@two:/data/ckpt
  hearth transfer list | status <id> | cancel <id>

```text
hearth transfer
```

## hearth transfer meta

What the service can copy: storages, allowed directions, path hints, defaults and limits

```text
hearth transfer meta
```

## hearth transfer submit

Copies the source directory to the destination on the service's side. STORAGE is a name from
`hearth transfer meta`; PATH is the path on that storage. A path under a prefix listed in
[transfer.paths."STORAGE"] of config.toml is translated first (so a path as seen on this machine
works); a URL such as afs://... and any other absolute path are sent as given.

The destination directory must be empty. The plan is printed and you confirm it; without a terminal
pass --yes. --dry-run asks the service for a dry run. AFS needs a UGI: [transfer] afs_ugi_secret.

```text
hearth transfer submit --from STORAGE:PATH --to STORAGE:PATH [flags]

Flags:
      --checkers int           parallel checkers (default: the service's, at most its limit)
      --dry-run[=true|false]   ask the service for a dry run
      --from string            source, STORAGE:PATH
      --name string            task name (default: hearth-<destination directory>-<date>)
      --to string              destination, STORAGE:PATH (an empty directory)
      --transfers int          parallel file transfers (default: the service's, at most its limit)
  -y, --yes[=true|false]       do not ask; you confirm the destination directory is empty
```

## hearth transfer list

The service does not tell users apart, so by default only the tasks this machine submitted are shown
(their current state is fetched). --all lists the service's tasks, whoever created them.

```text
hearth transfer list [flags]

Flags:
      --all[=true|false]    every task on the service, not only this machine's
      --json[=true|false]   JSON output
      --keyword string      only tasks whose name or id contains this
  -n, --limit int           at most this many tasks (default 20)
      --status string       only this state (pending, serving, running, cleaning, succeeded, failed, canceling, canceled)
```

## hearth transfer status

State, progress and error of one task

```text
hearth transfer status <task-id> [flags]

Flags:
      --json[=true|false]   JSON output
```

## hearth transfer cancel

Asks the service to stop the task. The service does not tell users apart, so Hearth only cancels tasks
this machine submitted; --force cancels any task id, which can stop somebody else's copy.

```text
hearth transfer cancel <task-id> [flags]

Flags:
      --force[=true|false]   cancel a task this machine did not submit
```

## hearth machine

Inspect your machines, assign synced tags, and optionally define machine profiles in
library/machines.toml (matching by os, arch, gpu, hostname or $HEARTH_LABELS) to set a default
working directory (${WORKSPACE}) on matching machines unless `hearth init` set one.

```text
hearth machine
```

## hearth machine list

List your machines, tags, live resources, tools and status

```text
hearth machine list [flags]

Flags:
      --all[=true|false]    also revoked machines
      --json[=true|false]   machine-readable (the macOS menu bar app reads it)
      --tag string          only show machines with this tag
```

## hearth machine inspect

Show a machine's public health report

```text
hearth machine inspect <machine>
```

## hearth machine check

Check this machine's health now and report it (the daemon does it every 5 minutes)

```text
hearth machine check
```

## hearth machine add

Add or update a profile (--here: match machines like this one)

```text
hearth machine add <name> [flags]

Flags:
      --description string     description
      --here[=true|false]      match machines like this one (by GPU model, else OS and architecture)
      --match stringToString   conditions, e.g. --match gpu=rtx4090,rtx5090 --match arch=x86_64 (keys: os, arch, gpu, hostname, label) (default [])
      --workspace string       working directory on these machines, e.g. /mnt/ssd/$USER/work
```

## hearth machine tag

Assign arbitrary labels (e.g. gpu, train, prod, dev) to any machine in your account.
Tags sync across machines with your library and can be used with `hearth exec --tag`,
`hearth machine list --tag`, and MCP tools (`list_machines`, `run_on_machines`).

  hearth machine tag gpu-a                show tags on gpu-a
  hearth machine tag gpu-a gpu train      add tags
  hearth machine tag --set gpu-a prod     replace tags
  hearth machine tag --rm gpu-a train     remove tags
  hearth machine tag --clear gpu-a        remove all configured tags

```text
hearth machine tag <machine> [tag...] [flags]

Flags:
      --clear[=true|false]     clear all configured tags on the machine
      --no-push[=true|false]   save locally without waiting for library upload (daemon or hearth lib push syncs it)
      --rm[=true|false]        remove the given tags
      --set[=true|false]       replace existing tags instead of adding
```

## hearth machine install-command

Print a one-time command that installs hearth on a new machine and logs it in (30 minutes, once)

```text
hearth machine install-command [flags]

Flags:
      --json[=true|false]   machine-readable (the macOS menu bar app reads it)
```

## hearth machine enroll-key

Enrollment keys let ephemeral containers and job pods join your Hearth account
without a master password or vault key (`hearth join` / `hearth run`).

  hearth machine enroll-key create --name k8s-pool --ttl 7d --tag gpu
  hearth machine enroll-key list
  hearth machine enroll-key revoke k8s-pool --revoke-devices

```text
hearth machine enroll-key
```

## hearth machine enroll-key create

Create a new machine enrollment key (raw key is shown once)

```text
hearth machine enroll-key create [flags]

Flags:
      --ephemeral[=true|false]   mark enrolled devices as ephemeral (default: true for worker, false for full) (default true)
      --idle-ttl string          idle timeout before offline ephemeral devices are GC'd (e.g. 5m, 15m) (default "5m")
      --json[=true|false]        machine-readable JSON output
      --name string              human-friendly name for this enrollment key
      --scope string             device scope: worker (vault-less, SSH/exec only) or full (default "worker")
      --tag strings              default tag(s) applied to enrolled devices (repeatable)
      --ttl string               key lifetime, e.g. 7d, 24h, 30m (default: 7d for worker, 30m for full) (default "7d")
      --uses int                 maximum number of enrollments (0 = unlimited)
```

## hearth machine enroll-key list

List enrollment keys for your account

```text
hearth machine enroll-key list [flags]

Flags:
      --json[=true|false]   machine-readable JSON output
```

## hearth machine enroll-key revoke

Revoke an enrollment key (and optionally all devices enrolled with it)

```text
hearth machine enroll-key revoke <id|name> [flags]

Flags:
      --json[=true|false]             machine-readable JSON output
      --revoke-devices[=true|false]   also revoke all devices enrolled using this key
```

## hearth machine wait

Polls for a matching machine to become online and SSH-ready (direct or relay).
Exits 0 on match, or 124 on timeout.

  hearth machine wait --tag job-42 --timeout 6h --json
  hearth machine wait --alias worker-0 --timeout 10m

```text
hearth machine wait [flags]

Flags:
      --alias string        wait for a machine with this alias
      --json[=true|false]   machine-readable JSON output
      --tag string          wait for a machine with this tag
      --timeout string      maximum time to wait (e.g. 30s, 10m, 6h, 1d) (default "1h")
```

## hearth machine rm

Remove a profile

```text
hearth machine rm <name>
```

## hearth machine use

Apply profiles to this machine even if they do not match (no names: clear)

```text
hearth machine use [name...]
```

## hearth machine facts

Print the detected facts as JSON

```text
hearth machine facts
```

## hearth device

Manage devices

```text
hearth device
```

## hearth device list

List devices

```text
hearth device list
```

## hearth device rename

Name a machine (shown as name (host), its SSH host name); one argument: this machine; "" clears it

```text
hearth device rename [<machine>] <name>
```

## hearth device revoke

Revoke a device's access (rotate any credentials it had)

```text
hearth device revoke <id> [flags]

Flags:
      --yes[=true|false]   revoke without asking
```

## hearth join

Enrolls this machine/container into your Hearth account using an enrollment key,
keeping all state in an isolated local directory (never touching shared GPFS workspaces),
starts managed sshd, and launches the lightweight worker daemon.

  hearth join --server https://hearth.example.com --key hek_... --alias job-0 --tag gpu

```text
hearth join [flags]

Flags:
      --alias string             machine alias (shown as alias (name) and used as SSH host)
      --ca-cert string           PEM certificate to trust for a self-signed server (fallback: $HEARTH_CA_CERT)
      --daemon-interval string   worker daemon heartbeat interval (e.g. 30s, 1m) (default "30s")
      --idle-ttl string          override idle GC timeout for this ephemeral device (e.g. 5m, 30m)
      --insecure[=true|false]    allow plain HTTP to a non-loopback server
      --json[=true|false]        machine-readable JSON output
      --key string               enrollment key (fallback: $HEARTH_ENROLL_KEY)
      --key-file string          read enrollment key from file
      --name string              device name (default: hostname)
      --no-daemon[=true|false]   do not start the background worker daemon
      --server string            server URL (fallback: $HEARTH_SERVER)
      --state-dir string         local state directory (default: /tmp/hearth-<uid>-<job>)
      --tag stringArray          tag to attach to this worker device (repeatable)
```

## hearth leave

Sign off this ephemeral worker device and remove its local state

```text
hearth leave [flags]

Flags:
      --state-dir string   worker state directory (default: $HEARTH_HOME or latest joined worker)
```

## hearth run

Wraps a container or batch job command in a traceless ephemeral worker lifecycle:
joins Hearth, runs <command> in its own process group (forwarding SIGTERM/SIGINT/SIGHUP),
leaves cleanly on exit or signal, and exits with the child's exact exit code.

  hearth run --server https://hearth.example.com --key-file /run/secrets/hearth.key --tag train -- python train.py

```text
hearth run [flags] -- <command> [args...]

Flags:
      --alias string             machine alias (shown as alias (name) and used as SSH host)
      --ca-cert string           PEM certificate to trust for a self-signed server (fallback: $HEARTH_CA_CERT)
      --daemon-interval string   worker daemon heartbeat interval (e.g. 30s, 1m) (default "30s")
      --idle-ttl string          override idle GC timeout for this ephemeral device (e.g. 5m, 30m)
      --insecure[=true|false]    allow plain HTTP to a non-loopback server
      --key string               enrollment key (fallback: $HEARTH_ENROLL_KEY)
      --key-file string          read enrollment key from file
      --name string              device name (default: hostname)
      --no-daemon[=true|false]   do not start the background worker daemon
      --server string            server URL (fallback: $HEARTH_SERVER)
      --state-dir string         local state directory (default: /tmp/hearth-<uid>-<job>)
      --tag stringArray          tag to attach to this worker device (repeatable)
```

## hearth lib

Shared skills/agents/instructions library for all agents

```text
hearth lib
```

## hearth lib import

Copy an agent's existing skills, agents and instructions into the library

```text
hearth lib import codex|ducx|claude|agy|comate [flags]

Flags:
      --from string              agent directory to import from (default: $CODEX_HOME / ~/.claude / $AGY_HOME); a project's .codex or .claude also works
      --overwrite[=true|false]   replace items already in the library
```

## hearth lib sync

Render the library into every agent (skills symlinked, agents converted)

```text
hearth lib sync [flags]

Flags:
      --adopt[=true|false]     back up and replace existing unmanaged skills/agents with the library version
      --dry-run[=true|false]   only show what would change
```

## hearth lib push

Upload the library to your private space on the server

```text
hearth lib push [flags]

Flags:
      --allow-secrets[=true|false]   upload even if the secret scan finds something
```

## hearth lib pull

Download the library from the server and render it

```text
hearth lib pull [flags]

Flags:
      --force[=true|false]   discard unsynced local changes (they are backed up)
```

## hearth lib status

List library contents

```text
hearth lib status
```

## hearth lib config

Show the single settings file (skills, agents, tools, MCP, workspaces)

```text
hearth lib config [flags]

Flags:
      --edit[=true|false]   open the file in $EDITOR
```

## hearth lib skills-dir

Sets skills.dir in <library>/config.toml and moves the existing skills there.
Portable paths (${WORKSPACE}/.agents/skills, ~/.agents/skills, an absolute path) are
resolved on every machine, so the setting follows the library to your other machines.

```text
hearth lib skills-dir [path]
```

## hearth lib search

Search skills the way the MCP tool does

```text
hearth lib search <query> [flags]

Flags:
      --limit int            results (default 5)
      --skills-dir strings   additional skill directories to index
```

## hearth lib stats

Most used skills, last 30 days (MCP get_skill)

```text
hearth lib stats [flags]

Flags:
      --days int              window in days (default 30)
      --server[=true|false]   rank across all machines of this account (usage is uploaded first)
```

## hearth lib usage

Skill usage counts on the server (ranking: hearth lib stats --server)

```text
hearth lib usage
```

## hearth lib usage prune

Without names, lists the skills with usage counts on the server that are not in the library, not linked and
not installed in any agent on this machine, and deletes their counts after a yes. With names, deletes those.
Machines no longer upload counts of skills they do not have, so pruned names do not come back.

```text
hearth lib usage prune [skill ...] [flags]

Flags:
      --dry-run[=true|false]   only list what would be deleted
  -y, --yes[=true|false]       do not ask
```

## hearth lib resident

Make the most used skills resident (server ranking across your machines)

```text
hearth lib resident [flags]

Flags:
      --days int   usage window in days (default 30)
      --top int    how many skills to keep resident (default 5)
```

## hearth lib mcp-install

Register the Hearth MCP server (skills + multi-machine control) with Codex, Claude Code and AGY

```text
hearth lib mcp-install
```

## hearth lib find

Search every source for shared skills and agents

```text
hearth lib find <query> [flags]

Flags:
      --limit int              results (default 10)
      --refresh[=true|false]   fetch git sources even if fetched recently
```

## hearth lib link

Links a shared skill or agent into every agent on all your machines. A package of a trusted team source
follows the team's newest version: the daemon moves the link when a new version is published (every 20
minutes, [teams] follow_updates = false turns that off) and `hearth status` shows what changed.
--pin keeps the current version, --version N links version N and keeps it (also how to go back to an
older one); run the command again without them to follow the newest version again. A git source is
always pinned to a commit: `hearth lib update` shows the newer ones, --yes applies.

```text
hearth lib link <name|source:name> [flags]

Flags:
      --agent[=true|false]   link an agent instead of a skill
      --pin[=true|false]     keep this version: do not follow the team's newer ones
      --version int          link this version of a team's package and keep it
  -y, --yes[=true|false]     confirm linking from an untrusted source
```

## hearth lib unlink

Stop using a shared skill (or --agent)

```text
hearth lib unlink <name> [flags]

Flags:
      --agent[=true|false]   unlink an agent
```

## hearth lib links

List linked shared skills and agents: version, whether it follows newer ones (--check: and the newest)

```text
hearth lib links [flags]

Flags:
      --check[=true|false]   ask the sources for the newest version of each link
```

## hearth lib update

Show (and with --yes apply) newer versions of linked items

```text
hearth lib update [name] [flags]

Flags:
  -y, --yes[=true|false]   apply the updates
```

## hearth lib publish

Publish a library skill or agent as a new immutable version (maintainers)

```text
hearth lib publish skill|agent <name> --team <team> [flags]

Flags:
      --allow-secrets[=true|false]   publish even if the secret scan finds something
      --team string                  team
```

## hearth lib source

Where shared skills/agents come from (searched after the local library, in order)

```text
hearth lib source
```

## hearth lib source add

Add a source

```text
hearth lib source add
```

## hearth lib source add team

Use a team's packages

```text
hearth lib source add team <team> [name]
```

## hearth lib source add git

Use a git repository of skills (skills/<name>/SKILL.md or a flat list)

```text
hearth lib source add git <name> <url> [flags]

Flags:
      --ref string             branch or tag (default: the remote's default branch)
      --subdir string          directory in the repo that contains skills/ (or the skill directories)
      --trusted[=true|false]   skip the review step when linking from this source
```

## hearth lib source list

List sources in lookup order

```text
hearth lib source list
```

## hearth lib source rm

Remove a source

```text
hearth lib source rm <name>
```

## hearth agents

Which coding agents hearth integrates with (default: codex, claude, agy)

```text
hearth agents
```

## hearth agents list

Show supported and enabled agents

```text
hearth agents list
```

## hearth agents enable

Enable an agent (synced setting)

```text
hearth agents enable <agent>
```

## hearth agents home

Use a per-user config dir for an agent, e.g. '${WORKSPACE}/.codex' (synced)

```text
hearth agents home <agent> <dir>
```

## hearth agents pull

Set up an agent on this machine: link skills/agents and register Hearth MCP

```text
hearth agents pull <agent>
```

## hearth agents disable

Disable an agent

```text
hearth agents disable <agent>
```

## hearth team

A team shares skills and agents among its members; a team can also let other teams use them.

  hearth team create <name>                 you become owner
  hearth team invite <name>                 a code for colleagues: hearth team join <code>
  hearth team share <name> <skill> ...      share from your library
  hearth team share-with <name> <other>     let another team use them too

Your teams' skills are found by your agents through skill search; hearth lib link <team>:<skill> keeps one in every agent.

```text
hearth team
```

## hearth team create

Create a team (you become owner); then invite people with hearth team invite

```text
hearth team create <name>
```

## hearth team list

Teams you belong to or can read, with how many skills and agents each shares

```text
hearth team list
```

## hearth team invite

Make an invite code; whoever has it (and an account) joins with hearth team join <code>

```text
hearth team invite <team> [flags]

Flags:
      --days int      valid for this many days (default 7)
      --role string   role of who joins: member (use shared items), maintainer (also share), owner (default "maintainer")
      --uses int      how many people can use it (0 = unlimited until it expires)
```

## hearth team join

Join a team with an invite code from one of its members

```text
hearth team join <invite code>
```

## hearth team leave

Leave a team

```text
hearth team leave <team>
```

## hearth team share

Share skills or agents of your library with a team (a new version each time they change)

```text
hearth team share <team> <skill|agent> ... [flags]

Flags:
      --allow-secrets[=true|false]   share even if the secret scan finds something
```

## hearth team unshare

Remove skills or agents from a team, with every version shared (maintainers)

```text
hearth team unshare <team> <skill|agent> ... [flags]

Flags:
      --type string   skill or agent (default: whichever is shared under that name)
```

## hearth team share-top

Share your most used skills and agents with your teams now (automatic every 20 min; [teams] share_top in config.toml)

```text
hearth team share-top [flags]

Flags:
      --dry-run[=true|false]   only show what would be shared
```

## hearth team use-top

Keep your teams' most used skills and agents in all your agents now (automatic every 20 min; [teams] use_top)

```text
hearth team use-top [flags]

Flags:
      --dry-run[=true|false]   only show what would change
```

## hearth team share-with

Let another team's members use this team's skills and agents (owners; --off to stop); no other team: list

```text
hearth team share-with <team> [other-team] [flags]

Flags:
      --off[=true|false]   stop sharing with that team
```

## hearth team members

List members

```text
hearth team members <team>
```

## hearth team add

Add a member or change their role (owner only)

```text
hearth team add <team> <email> [flags]

Flags:
      --role string   member, maintainer (can publish) or owner (default "member")
```

## hearth team remove

Remove a member (owners), or leave (yourself)

```text
hearth team remove <team> <email>
```

## hearth team share-usage

Upload your usage counts of this team's published skills (opt-in, last 30 days)

```text
hearth team share-usage <team> [flags]

Flags:
      --auto[=true|false]   keep sharing from the daemon (hourly, synced setting)
      --off[=true|false]    stop automatic sharing
```

## hearth team stats

Most used skills in a team (last 30 days, from members who share usage)

```text
hearth team stats <team>
```

## hearth team repo

A team owner binds a git repository and picks one of their own machines to sync it. That machine, with
the owner's git credentials (the server never gets them), fetches the repository every day or when a
maintainer asks, publishes the skills (skills/**/SKILL.md) and agents (agents/*.md) that changed only there
into the team (the team wins: its changed items are never replaced), and proposes the team's new or changed items back as one review:
refs/for/<branch> (icode / Gerrit, one Change-Id until it is merged), or a branch hearth/team-<team>.

  hearth team repo <team>                                show the binding and the last sync
  hearth team repo set <team> <url> --machine <machine>  bind (owners)
  hearth team repo sync <team> [--dry-run]               sync now (on the syncing machine: runs here)
  hearth team repo unset <team>

```text
hearth team repo <team> [flags]

Flags:
      --json[=true|false]   machine-readable
```

## hearth team repo set

Bind a repository to the team (owners); --machine: one of your machines that syncs it

```text
hearth team repo set <team> <url> [flags]

Flags:
      --commit-prefix string   start the review's commit message with this, e.g. the issue id the repository's hooks require (icode: an iCafe card such as proj-123)
      --exclude strings        skills and agents (names, comma-separated) left alone on both sides: neither published into the team nor proposed to the repository
      --machine string         the machine that syncs (one of yours, with git access; default: this one)
      --new-dir string         where new skills from the team go in the repository (skills or a directory under it) (default "skills")
      --push string            how the team's items go back: cr (refs/for/<branch>, a review), branch (hearth/team-<team>), off (default "cr")
      --ref string             branch (default: the repository's default branch)
```

## hearth team repo sync

Sync now: on the syncing machine it runs here; elsewhere it asks that machine to

```text
hearth team repo sync <team> [flags]

Flags:
      --dry-run[=true|false]   only say what it would publish and propose
```

## hearth team repo unset

Unbind the repository (owners); the team keeps its items

```text
hearth team repo unset <team>
```

## hearth team packages

Skills and agents published in a team

```text
hearth team packages <team>
```

## hearth mcp-config

MCP servers for every agent from [mcp.servers] in config.toml (secrets via ${secret:NAME})

```text
hearth mcp-config
```

## hearth mcp-config import

Import an agent's mcpServers; credential env values become secrets

```text
hearth mcp-config import comate|claude|agy [flags]

Flags:
      --file string              path to an mcpServers JSON file
      --overwrite[=true|false]   replace servers already in config.toml
```

## hearth mcp-config sync

Register the config.toml [mcp.servers] in Codex, DuCX, Claude Code, AGY and Comate

```text
hearth mcp-config sync [flags]

Flags:
      --adopt[=true|false]   replace servers with the same name that hearth did not create
```

## hearth mcp-config list

List the MCP servers of config.toml

```text
hearth mcp-config list
```

## hearth secret

End-to-end encrypted credentials (tokens, config files, keys)

```text
hearth secret
```

## hearth secret set

Store a secret (value from --file, stdin, or a hidden prompt)

```text
hearth secret set <NAME> [flags]

Flags:
      --file string         read the value from a file (e.g. ~/.config/gh/hosts.yml); restored to the same path by default
      --restore-to string   path to write the secret to on restore (~/... or absolute)
```

## hearth secret restore

Write file secrets back to their paths (mode 0600); names: only those

```text
hearth secret restore [NAME...] [flags]

Flags:
      --force[=true|false]   overwrite existing files that differ
```

## hearth secret bind

Replace a skill's credential binding with these stored names

```text
hearth secret bind <skill> <NAME>...
```

## hearth secret unbind

Remove a skill's credential binding

```text
hearth secret unbind <skill>
```

## hearth secret get

Print a secret's value

```text
hearth secret get <NAME>
```

## hearth secret list

List secret names (not values)

```text
hearth secret list
```

## hearth secret rm

Delete a secret

```text
hearth secret rm <NAME>
```

## hearth secret exec

Run with a skill’s bound credentials (--for), or all environment secrets when omitted

```text
hearth secret exec [--for <skill>] -- <command> [args...] [flags]

Flags:
      --for string   inject only this skill's bound Hearth credentials
```

## hearth secret use

Writes the credential files of the named skills (kept encrypted by the machine that had them) or the named file
secrets to their places, mode 0600, and prints the paths, never the values. They are removed after --ttl
(default 12h; 0 = keep) by the daemon, or now with hearth secret clean, and are not uploaded from here.

```text
hearth secret use <skill|NAME>... [flags]

Flags:
      --ttl duration   remove the files after this long (0 = keep) (default 12h0m0s)
```

## hearth secret clean

Remove the credential files written on demand (hearth secret use, prepare_credentials) now

```text
hearth secret clean
```

## hearth init

On machines where several people share one Unix account, each person keeps their state, agent config dirs and credentials in their own workspace instead of the shared $HOME.

A workspace has its own login. If this machine is already logged in without one (~/.hearth) and the
workspace is yours, --move-login moves that login and its state there (the daemon restarts); otherwise
log in inside the workspace with hearth setup.

```text
hearth init [dir] [flags]

Flags:
      --move-login[=true|false]   move the login and state of ~/.hearth into this workspace
      --shared[=true|false]       mark this workspace as shared by multiple people on one Unix account (disables implicit $HOME fallback)
```

## hearth daemon

Continuously sync skills library, SSH connectivity, and machine heartbeat in the foreground

```text
hearth daemon [flags]

Flags:
      --interval duration          heartbeat and SSH check interval (default 1m0s)
      --lib-interval duration      library sync interval (default 20m0s)
      --update-interval duration   how often to install a new hearth build from the server (0 = never; hearth self-update --auto off) (default 30m0s)
```

## hearth daemon start

Start the daemon in the background

```text
hearth daemon start
```

## hearth daemon stop

Stop the background daemon

```text
hearth daemon stop
```

## hearth daemon restart

Restart the background daemon (safe over relay SSH with --detached)

```text
hearth daemon restart [flags]

Flags:
      --delay duration          wait before stopping the running daemon
      --detached[=true|false]   detach the restart into its own session so an SSH/relay caller can exit cleanly first
      --grace duration          how long to wait for SIGTERM before SIGKILL (default 10s)
```

## hearth daemon status

Show whether the daemon is running

```text
hearth daemon status
```

## hearth daemon rc

Enable, disable, or inspect managed ~/.bashrc and ~/.zshrc identity blocks

```text
hearth daemon rc [on|off|status]
```

## hearth self-update

The background daemon also does this by itself every few hours (after the server publishes a new build).
Turn that off on this machine with --auto off; a server admin can turn it off for everyone with
`hearth server --no-client-auto-update`.

Pass --all, --tag, or --machines to trigger self-update concurrently across your online machines;
over SSH (including relay tunnels), daemon restarts are detached so the SSH session exits cleanly first.

```text
hearth self-update [flags]

Flags:
      --all[=true|false]   update all online machines concurrently
      --auto string        on | off | status: whether the daemon installs new builds by itself on this machine
      --concurrency int    max concurrent updates with --all/--tag/--machines (default 5)
      --machines strings   update these machines concurrently (comma-separated or repeated)
      --server string      server URL (default: the one you are logged in to)
      --tag string         update all online machines with this tag
```

## hearth uninstall

Removes what Hearth set up on this machine: stops the background daemon and sshd,
revokes this device on the server, removes managed shell rc blocks and installer PATH
lines, unrenders synced skills/agents and removes unmodified bundled hearth skills,
removes synced MCP servers and the "hearth" MCP registration (Codex, DuCX, Claude Code,
AGY), cleans SSH config/keys and temporary credentials, deletes Hearth state in
HEARTH_HOME, removes the macOS menu bar app, unlinks verified installer symlinks, and
deletes the installed hearth binary (non-install dev/temp/Cellar builds are left alone).

Only files Hearth recorded as its own are touched; files you edited since rendering,
modified or symlinked skills, unrelated MCP servers, backups in HEARTH_HOME/backup,
your account data on the server, other machines and other accounts are left alone.

Use --dry-run to inspect every change without modifying anything, or --keep-data to
preserve HEARTH_HOME (local login, configuration, state, synced skills/MCP and backups)
while stopping local services (daemon and active sshd) and removing the "hearth" MCP
registration, unmodified bundled hearth skills, installer PATH entries, macOS menu bar
app, verified installer symlinks and installed binary.

```text
hearth uninstall [flags]

Flags:
      --dry-run[=true|false]     show what would be removed without making any changes
      --keep-data[=true|false]   keep local Hearth data and configuration in HEARTH_HOME
  -y, --yes[=true|false]         uninstall without asking
```

## hearth login

Logs in with the account this machine already knows: an existing login, $HEARTH_IDENTITY, or
global git user.email for --email. Pass --aigate for Ruliu/EAC login (direct OAuth2 by default, or aigate-cli when HEARTH_AIGATE_PATH is set); pass --switch to replace another account.

```text
hearth login [flags]

Flags:
      --aigate[=true|false]     sign in with Ruliu/EAC (auto-enabled on EAC servers; pass --aigate=false for master password)
      --ca-cert string          PEM certificate to trust for a self-signed server
      --device string           device name (default: hostname)
      --email string            account email (default: the local identity)
      --insecure[=true|false]   allow plain HTTP to a non-loopback server
      --server string           server URL (default: the existing login's, else $HEARTH_SERVER or <home>/server-url)
      --switch[=true|false]     replace an existing login to another account or server
      --ui-stdio[=true|false]   silent desktop UI JSON-line protocol on stdin/stdout (no browser, auto-recovers daemon and SSH)
```

## hearth logout

Revoke this device, clear its local login and clean temporary credentials

```text
hearth logout
```

## hearth whoami

Show the local identity and this workspace's hearth login

```text
hearth whoami
```

## hearth passwd

Change the master password (other devices keep working)

```text
hearth passwd
```

## hearth recover

Reset a forgotten password with a Recovery Key (signs out devices) or an administrator reset code

```text
hearth recover [flags]

Flags:
      --ca-cert string            PEM certificate to trust for a self-signed server
      --device string             device name (default: hostname)
      --email string              account email
      --insecure[=true|false]     allow plain HTTP to a non-loopback server
      --reset-code[=true|false]   use an operator-issued code instead of a Recovery Key; only changes the password
      --server string             server URL
```

## hearth recovery-key

Manage the account recovery key

```text
hearth recovery-key
```

## hearth recovery-key delegate

Allow an operator to recover this vault with their public key, or withdraw that access

```text
hearth recovery-key delegate [flags]

Flags:
      --disable[=true|false]   withdraw delegation and outstanding codes
      --to string              operator's X25519 public key
```

## hearth recovery-key rotate

Issue a new recovery key and invalidate the old one (e.g. it was shown to someone)

```text
hearth recovery-key rotate
```

## hearth server

Run the sync server (SQLite + local directory by default; PostgreSQL and S3 optional)

```text
hearth server [flags]

Flags:
      --addr string                          listen address [$HEARTH_ADDR] (default "127.0.0.1:8787")
      --blobs string                         blob store: empty = <data>/objects, file:///path, or s3://bucket/prefix?endpoint=host:9000 [$HEARTH_BLOBS]
      --bootstrap-addr string                optional HTTP listen address for verified offline install bundles, on the public URL host (e.g. 10.0.0.5:8788) [$HEARTH_BOOTSTRAP_ADDR]
      --data string                          data directory (default database, blobs, TLS files) [$HEARTH_DATA] (default "./hearth-data")
      --db string                            metadata database: empty = SQLite in --data, sqlite:///path, or postgres://user:pass@host/db [$HEARTH_DB]
      --device-days int                      forget machines offline for more than N days (offline, reclaimed or revoked: their entry, health report and login; 0 = keep) [$HEARTH_DEVICE_DAYS] (default 1)
      --dist-dir string                      directory with client builds hearth-<os>-<arch> for other platforms (scripts/build-dist.sh; default <data>/dist) [$HEARTH_DIST_DIR]
      --gc-interval duration                 how often to run expiry (default 1h0m0s)
      --no-client-auto-update[=true|false]   client daemons do not install new builds by themselves (hearth self-update still works) [$HEARTH_NO_CLIENT_AUTO_UPDATE=1]
      --pin-install[=true|false]             self-signed certificate: put --pinnedpubkey in the install one-liner, so even the first download is verified (default: plain -k; the installer then pins the certificate) [$HEARTH_PIN_INSTALL=1]
      --public-url string                    URL clients use to reach this server; enables /install.sh [$HEARTH_PUBLIC_URL]
      --quota string                         default storage quota per user, e.g. 10GiB (per-user: hearth server admin quota) [$HEARTH_QUOTA] (default "unlimited")
      --registration string                  who may register: invite, open, approval (admin approves each account) or closed; an admin can change it in the Hearth app [$HEARTH_REGISTRATION] (default "invite")
      --tls-cert string                      TLS certificate file
      --tls-key string                       TLS key file
```

## hearth server invite

Create single-use registration invite codes (run on the server host)

```text
hearth server invite [flags]

Flags:
      --blobs string   blob store: empty = <data>/objects, file:///path, or s3://bucket/prefix?endpoint=host:9000 [$HEARTH_BLOBS]
      --count int      number of invites (default 1)
      --data string    data directory (default database, blobs, TLS files) [$HEARTH_DATA] (default "./hearth-data")
      --db string      metadata database: empty = SQLite in --data, sqlite:///path, or postgres://user:pass@host/db [$HEARTH_DB]
      --ttl duration   how long the invite stays valid (default 168h0m0s)
```

## hearth server gencert

Create a self-signed TLS certificate in the data directory

```text
hearth server gencert [flags]

Flags:
      --data string    server data directory (default "./hearth-data")
      --days int       validity in days (default 825)
      --host strings   IP address or DNS name clients connect to (repeatable)
```

## hearth server migrate

Copies every table and blob from the source (--data/--db/--blobs, default ./hearth-data) to an empty
destination (--to-data/--to-db/--to-blobs). The source is read in one snapshot; stop the server first
for a final cut-over so no writes are lost, then start it with the destination flags.

```text
hearth server migrate [flags]

Flags:
      --blobs string      blob store: empty = <data>/objects, file:///path, or s3://bucket/prefix?endpoint=host:9000 [$HEARTH_BLOBS]
      --data string       data directory (default database, blobs, TLS files) [$HEARTH_DATA] (default "./hearth-data")
      --db string         metadata database: empty = SQLite in --data, sqlite:///path, or postgres://user:pass@host/db [$HEARTH_DB]
      --to-blobs string   destination blob store URL [$HEARTH_TO_BLOBS]
      --to-data string    destination data directory
      --to-db string      destination database URL [$HEARTH_TO_DB]
```

## hearth server backup

Write a consistent backup (SQLite + blob files) into a new directory while the server runs

```text
hearth server backup <new-dir> [flags]

Flags:
      --blobs string   blob store: empty = <data>/objects, file:///path, or s3://bucket/prefix?endpoint=host:9000 [$HEARTH_BLOBS]
      --data string    data directory (default database, blobs, TLS files) [$HEARTH_DATA] (default "./hearth-data")
      --db string      metadata database: empty = SQLite in --data, sqlite:///path, or postgres://user:pass@host/db [$HEARTH_DB]
```

## hearth server admin

Opens the server's database and blob store directly (same --data/--db/--blobs as `hearth server`),
so it works while the server runs and needs no admin password. Changes reach running servers within 30 s.
Pass the same --quota as the server (or set $HEARTH_QUOTA) so default quotas are shown correctly.

```text
hearth server admin

Flags:
      --blobs string        blob store URL [$HEARTH_BLOBS]
      --data string         server data directory [$HEARTH_DATA] (default "./hearth-data")
      --db string           metadata database URL [$HEARTH_DB]
      --json[=true|false]   print JSON
      --quota string        server default quota, as given to hearth server --quota [$HEARTH_QUOTA]
```

## hearth server admin stats

Totals for the whole server

```text
hearth server admin stats
```

## hearth server admin users

List accounts with their usage (largest first)

```text
hearth server admin users
```

## hearth server admin user

Show one account

```text
hearth server admin user <email>
```

## hearth server admin disable

Block login and every token of an account (data is kept)

```text
hearth server admin disable <email>
```

## hearth server admin enable

Re-enable a disabled account, or approve one waiting (registration approval)

```text
hearth server admin enable <email>
```

## hearth server admin quota

Set an account's storage quota (e.g. 20GiB)

```text
hearth server admin quota <email> <size|unlimited|default>
```

## hearth server admin revoke-devices

Log out every device of an account (e.g. after a leaked password)

```text
hearth server admin revoke-devices <email>
```

## hearth server admin delete-user

Delete an account and all its library, secrets and data

```text
hearth server admin delete-user <email> [flags]

Flags:
      --yes[=true|false]   confirm
```

## hearth server admin recovery-keygen

Create an offline operator recovery key and print the public key for users

```text
hearth server admin recovery-keygen <new-private-key-file>
```

## hearth server admin reset-password

Issue a 30-minute bearer reset code for an enrolled account

```text
hearth server admin reset-password <email> [flags]

Flags:
      --key-file string   offline private key file from recovery-keygen
```

## hearth server admin grant

Make an account an admin of this server (it gets the administration pages in the Hearth app and can use hearth app admin-call)

```text
hearth server admin grant <email>
```

## hearth server admin ungrant

Remove an admin (not the last one)

```text
hearth server admin ungrant <email>
```

## hearth server admin admins

List admins

```text
hearth server admin admins
```

## hearth server admin invites

List invites (create with `hearth server invite`)

```text
hearth server admin invites
```

## hearth server admin invites revoke

Revoke an unused invite

```text
hearth server admin invites revoke <id>
```

## hearth server admin gc

Runs one expiry pass (as the server does hourly, with the server's default expiry settings), finishes queued
blob deletes, then removes blobs no database row refers to (older than --min-age).

```text
hearth server admin gc [flags]

Flags:
      --dry-run[=true|false]   only report
      --min-age duration       keep orphans younger than this (uploads in flight) (default 1h0m0s)
```

## hearth server start

Takes the same flags as `hearth server` (e.g. --data, --addr, --public-url, --db). The supervisor holds
<data>/supervisor.lock, logs to <data>/server.log (10 MiB x 5) and restarts the server with backoff when it
exits, or when /healthz fails 3 times in a row. Running it again is a no-op, so it is safe in cron or a
container entrypoint. Without systemd, add it to the entrypoint or `@reboot` cron to survive reboots.

```text
hearth server start [server flags]
```

## hearth server stop

Stop the supervised server (graceful)

```text
hearth server stop [flags]

Flags:
      --data string   server data directory (default "./hearth-data")
```

## hearth server restart

Restart the supervised server with the flags it was started with

```text
hearth server restart [flags]

Flags:
      --data string   server data directory (default "./hearth-data")
```

## hearth server status

Show the supervised server: pids, uptime, restarts, health

```text
hearth server status [flags]

Flags:
      --data string   server data directory (default "./hearth-data")
```

## hearth server install-service

Print a systemd unit for these server flags (when systemd runs; containers: use `hearth server start`)

```text
hearth server install-service [server flags]
```

## hearth app

The macOS menu bar app: your machines at a glance, and the console in a window

```text
hearth app
```

## hearth app data

Print the account's overview, library and teams as JSON (the macOS app's own pages read it)

```text
hearth app data [flags]

Flags:
      --json[=true|false]   machine-readable
```

## hearth app admin-data

Print the administration pages' documents as JSON (admin accounts only; the macOS app reads it)

```text
hearth app admin-data [flags]

Flags:
      --json[=true|false]   machine-readable
```

## hearth app admin-call

Send one request to /v1/admin/... as the signed-in admin and print the JSON reply (the macOS app's admin actions use it)

```text
hearth app admin-call METHOD PATH [JSON-BODY]
```

## hearth app call

Send one request to /v1/me... or /v1/admin/... as the signed-in user and print the JSON reply (the macOS app's actions use it)

```text
hearth app call METHOD PATH [JSON-BODY]
```

## hearth app update

Check for a newer macOS menu bar app and install it after confirmation

```text
hearth app update [flags]

Flags:
      --apply-prepared string       activate a staged automatic update
      --check[=true|false]          only check whether an update is available
      --current-version string      version currently running in the app bundle
      --json[=true|false]           print the result as JSON
      --prepare-auto[=true|false]   stage an eligible automatic update and print its path as JSON
      --yes[=true|false]            download, replace and restart the app
```

## hearth app install

Install (or update) the menu bar app from your server into ~/Applications and start it

```text
hearth app install
```

## hearth app open

Start the menu bar app

```text
hearth app open
```

## hearth app uninstall

Quit and remove the menu bar app

```text
hearth app uninstall
```

## hearth docs

Documentation: how to install the agents' software (env), the command reference (cli)

```text
hearth docs [flags]
```

## hearth docs env

How to install and check Node, Codex CLI, Claude Code and AGY

```text
hearth docs env [flags]

Flags:
      --en[=true|false]   English
```

## hearth docs cli

Print the command reference as Markdown

```text
hearth docs cli [flags]

Flags:
  -h, --help[=true|false]   help for cli
```

## hearth mcp

Serve centralized skill search and multi-machine remote control over MCP on stdio

```text
hearth mcp [flags]

Flags:
      --skills-dir strings   additional skill directories to index (repeatable)
```

## hearth onboard

Machine setup status and next steps (used by the hearth agent skill)

```text
hearth onboard
```

## hearth onboard status

What is set up on this machine and what to do next

```text
hearth onboard status [flags]

Flags:
      --json[=true|false]   JSON for agents
```

## hearth onboard install-skill

Install the hearth skill into every agent on this machine (--print shows it)

```text
hearth onboard install-skill [flags]

Flags:
      --print[=true|false]   print the skill instead of installing it
      --quiet[=true|false]   print nothing (setup tells the user about the skill)
```

## hearth register

Create an account (prints a one-time recovery key)

```text
hearth register [flags]

Flags:
      --ca-cert string          PEM certificate to trust for a self-signed server
      --email string            account email
      --insecure[=true|false]   allow plain HTTP to a non-loopback server
      --invite string           single-use invite code from the server admin
      --server string           server URL
```
