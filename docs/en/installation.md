# Installation

[中文](../zh/installation.md) · [Back to README](../../README.en.md)

The Hearth client is one static binary for Linux (x86_64, ARM64) and macOS (Apple Silicon, Intel). Windows is not supported yet; install the Linux build inside WSL.

`<server>` below is your Hearth server, e.g. `https://hearth.example.com:8787`. Its home page `https://<server>/` shows that server's exact install command and download links.

## One-line install (recommended)

```bash
# existing account: install, log in, restore this machine, start background sync
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh

# new account on an open server
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --new

# new account on an invite-only server (codes come from `hearth server invite`)
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --invite inv-xxxx

# install only (then tell your agent "use hearth", or run hearth setup yourself)
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --install-only
```

`curl -fsS https://<server>/v1/info` tells the registration mode: `open` (anyone who can reach the server may sign up), `invite` (an invite code is needed) or `closed`. When Ruliu / EAC QR login is enabled (`aigate_oauth: true`), both new and existing users simply run the bare first command (no `--new`, email, or master password needed) to sign in and auto-register via QR scan.

### One-time install command (no password on the new machine)

In the Hearth app on a Mac (`hearth app install`) choose **Add machine**, or run `hearth machine install-command` on any logged-in machine. For an HTTPS server with a publicly trusted certificate, the copied command looks like this

```bash
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --email you@example.com --token <id>.<secret>
```

and logs the new machine in without the master password. It works once and for 30 minutes; make a new one for each machine. Your vault key is wrapped with a key derived from a random secret that only the command holds, so the server still sees ciphertext only. Treat the command like a password until it has been used: it stays in the new machine's shell history, but it no longer works after its first use. `hearth setup --token <id>.<secret>` (or `HEARTH_INSTALL_TOKEN`) does the same without the installer.

Reinstalling from outside your workspace? If setup finds one local login for this host, server and account, **Add machine** validates it and uses the one-time command without creating another device. The workspace, name and daemon are reused. If there are multiple matching logins, choose one by number in the terminal. For unattended installs, run the command from the intended workspace or append `--workspace <dir>`. Nothing is merged or deleted. For a genuinely new device, Enter accepts an unused name (for example, `gpu-node-2`); type an offline device’s name explicitly to continue it. Upgrade the server before distributing the new CLI.

### System requirements and manual offline installs

**Add machine** fetches the installer from the main HTTPS server. A failed first download returns curl’s error directly. Use curl with TLS 1.2 or newer. The installer checks the OS and CPU before it writes files or runs setup. The CLI requires Linux kernel 3.2+ or macOS 12+, on x86_64 or ARM64.

For a supported machine with an older TLS library, an operator can enable `--bootstrap-addr <internal-ip>:8788` and manually transfer a matching archive from `/bootstrap/hearth-<os>-<arch>.tar`. Obtain its SHA-256 from the `bundles` field of `/v1/dist` over trusted HTTPS on a signed-in machine. Verify the entire archive before extracting it and running `sh install.sh`. Login and sync use the main HTTPS server.

In a Pod, curl uses the proxy environment of that Pod. If the server requires a proxy, run `export https_proxy=http://proxy.example:3128` with your proxy address first. For direct access to an internal Hearth server, add its hostname or IP to the existing `no_proxy` list.

### Self-signed servers

The server’s download page generates the command for its certificate configuration. The default for a self-signed server is

```bash
setup=$(curl -fsSL --connect-timeout 10 -m 60 -k https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh
```

`-k` is used for the first download only: the script carries the server certificate, and every later connection trusts exactly that certificate (trust on first use). To verify the first download as well, start the server with `--pin-install`; the command then includes `--pinnedpubkey`. The script stores the server certificate as `~/.hearth/ca.pem`; hearth verifies the server with it from then on.

### What the installer does

1. Detects OS and CPU with `uname`, downloads the matching build and checks its SHA-256.
2. Installs it to `~/.local/bin/hearth` (`HEARTH_BIN_DIR` to change).
3. Adds that directory to PATH in `~/.bashrc` and `~/.profile` (and an existing `~/.zshrc` / `~/.bash_profile`), once. If a writable directory is already on PATH (e.g. `/usr/local/bin` as root) it also links `hearth` there so the current terminal finds it.
4. Installs the `hearth` skill for the Codex, Claude Code, AGY and Comate installations found on the machine.
5. Unless `--install-only` is given, runs `hearth setup`: logs in (automatically with a one-time install token, or reading the master password from the terminal without echo), assigns the default machine name automatically (rename anytime via `hearth device rename` or Hearth.app; pass `--alias` to set one upfront), keeps state in `~/.hearth` (only asking for a directory if `~/.hearth` already belongs to another account), enables SSH/relay, and starts background sync. Library rendering, team sources, and managed credentials stay lightweight and on demand (`hearth agents pull <agent>`, `hearth secret restore <name>`), or run all at once with `--full`.

### Options

| Variable / flag | Effect |
| --- | --- |
| `--install-only` | install without running `setup` |
| `--email`, `--new`, `--invite <code>` | passed to `hearth setup` |
| `HEARTH_BIN_DIR=<dir>` | install directory, default `~/.local/bin` |
| `HEARTH_HOME=<dir>` | client state directory, default `~/.hearth` (or `.hearth` in the workspace) |
| `HEARTH_NO_SKILLS=1` | do not install the `hearth` skill |
| `HEARTH_NO_PATH=1` | do not touch shell startup files or create links |
| `--no-app`, `HEARTH_NO_APP=1` | on a Mac, do not install the menu bar app that `hearth setup` otherwise installs when the server has one |

Variables go before `sh`, e.g. `setup=$(curl …) && HEARTH_NO_SKILLS=1 sh -c "${setup:?empty Hearth installer}" sh --install-only`.

## Several people on one Unix account

On shared machines (everyone logs in as `root`, say) each person needs their own working directory; Hearth keeps its state there:

```bash
mkdir -p /root/workspace/<you> && cd /root/workspace/<you>
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --install-only
hearth init .
hearth setup --server https://<server> --email you@example.com
```

Hearth commands run inside that directory use `<dir>/.hearth`.

If setup finds a saved login for this server, the generic installer asks whether to continue with it, sign in with another account, or cancel. Enter cancels. Pass `--email` for non-interactive setup. Choosing another account returns you to the shell and keeps the existing login. Copy your own one-time install command from the Hearth app and run it in the same directory. You can also run it directly to skip the menu. It never asks for an email or password. If the command expired or was already used, copy a fresh one. Check `Account` when setup finishes. In a shared directory, run the command shown under `This shell` in your web terminal; the installer cannot change its parent shell.

Several people may also use the same directory. If `~/.hearth` or the directory already holds a colleague's login, `hearth setup` leaves it alone. Your login goes to `<dir>/.hearth/users/<email>` (on another machine of a shared disk, `.../users/<email>/hosts/<host>`). Nothing in the directory says who is asking, so commands there use the login of `HEARTH_USER` when it is set; Hearth's sshd sets it for each person's SSH sessions (`hearth ssh`, the `~/.ssh/config` hosts). Otherwise they use the first person's login and, in a terminal, say so: `export HEARTH_USER=<your email>` in another shell (the platform's web terminal, say).

Already logged in without a workspace (`~/.hearth`)? Move that login into the workspace instead of logging in again, which would make a second device: `hearth init --move-login <dir> && cd <dir> && hearth daemon start`. `hearth onboard status` proposes it when `~/.hearth`'s account is the workspace's identity, and `hearth setup` refuses to log in the same account a second time.

With a workspace, Hearth runs one sshd for everyone on the account who uses Hearth from a workspace (it does not adopt one started by hand there). Each person's device keys mark their SSH connections (`environment="HEARTH_USER=…"` in that sshd's key file, allowed by `PermitUserEnvironment HEARTH_USER,HEARTH_HOME`; with OpenSSH older than 7.8 each person gets an sshd of their own with `SetEnv HEARTH_USER`), and Hearth keeps a block at the end of the rc files that sets `HEARTH_HOME` and per-workspace agent homes for those connections only; colleagues' environments stay as they are. Connect through it: `hearth ssh <machine>`, or the `~/.ssh/config` hosts Hearth writes (Codex Desktop, VS Code, Cursor). Note that everyone on the same Unix account can still read files under `$HOME`; true isolation requires separate Unix users or containers.

**Workspaces on a disk several machines mount** (cluster storage): the workspace is the same directory on every machine of the cluster, but a Hearth home belongs to one machine (its device login, daemon, sshd). `<workspace>/.hearth` is the home of the machine that logged in there first; every other machine keeps its own in `<workspace>/.hearth/hosts/<hostname>`, found the same way from anywhere inside the workspace. Setup says so when it happens; nothing to do.

When the machine knows several people (SSO tokens, Comate logins), `hearth setup` lists them and asks which one you are. When agent config dirs (`~/.codex`, `~/.claude`, `${AGY_HOME:-~/.gemini/antigravity}`) are shared, the `hearth` MCP server registered there resolves the Hearth home from the current workspace directory, so each person sees their own skills and machines.

## Manual install

When piping a script is not an option:

```bash
mkdir -p ~/.local/bin ~/.hearth
BIN=hearth-$(uname -s | tr A-Z a-z)-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
curl -fsSL -o ~/.local/bin/hearth https://<server>/download/$BIN && chmod +x ~/.local/bin/hearth
curl -fsSL -o ~/.hearth/ca.pem https://<server>/ca.pem      # self-signed servers only (add -k as above)
curl -fsSL https://<server>/v1/dist                         # compare with: sha256sum ~/.local/bin/hearth
export PATH="$HOME/.local/bin:$PATH"                        # and add it to ~/.bashrc
hearth onboard install-skill                                # the hearth skill for this machine's agents
hearth setup --server https://<server> --email you@example.com
```

| Platform | Build |
| --- | --- |
| Linux x86_64 | `https://<server>/download/hearth-linux-amd64` |
| Linux ARM64 | `https://<server>/download/hearth-linux-arm64` |
| macOS Apple Silicon | `https://<server>/download/hearth-darwin-arm64` |
| macOS Intel | `https://<server>/download/hearth-darwin-amd64` |

Machines without direct access: download the build and `ca.pem` elsewhere and copy them over. Syncing still needs the server to be reachable.

## Building from source

```bash
git clone https://github.com/hearth-project/hearth-cli hearth && cd hearth
go build -o ~/.local/bin/hearth ./cmd/hearth          # Go 1.26+
scripts/build-dist.sh ./dist                           # builds for the 4 platforms
```

## Upgrading

```bash
hearth self-update
```

The daemon checks about five minutes after startup and every 30 minutes afterwards. It downloads and verifies the SHA-256 in the background while heartbeats and sync continue. Once incoming relay sessions finish, the daemon switches to the new build and refreshes its skill. If the downloaded daemon fails to start, the updater restores the previous binary and skips the failed digest on subsequent checks.

The daemon only moves to a newer release. It keeps a development build (a version the release scripts do not stamp, such as `0.1.0-dev` from `go build` or one with a `+branch` suffix), a build with the same version as the server's but another checksum (a branch build stamped like the release), and a build newer than the server's. Such a build may write settings the release does not know, and the release would rewrite them. `hearth self-update` replaces it when you want the release.

`hearth self-update` does the same right away. Other controls:

```bash
hearth self-update --auto status   # version, automatic updates on or off
hearth self-update --auto off      # turn automatic updates off on this machine (on: back on)
```

`hearth server --no-client-auto-update` stops every client from updating by itself (manual `self-update` still works).

The Mac menu bar app stages new releases in the background and switches after its menu and windows close. It restores the previous app if startup fails. Both the local and server automatic update settings apply. Older apps use their existing *Update Hearth* action to get the first release with this behavior.

## Uninstalling

```bash
hearth daemon stop                      # uploads pending data first
hearth app uninstall                    # Mac only: quit and remove the menu bar app
rm ~/.local/bin/hearth                  # and /usr/local/bin/hearth if the installer linked it
rm -r ~/.codex/skills/hearth ~/.claude/skills/hearth ~/.gemini/antigravity/skills/hearth ~/.comate/skills/hearth
rm -r ~/.hearth                         # local state and cached key; <workspace>/.hearth in workspace mode
```

Then remove the line commented `added by the hearth installer` from `~/.bashrc`, `~/.profile` etc. Server data is not deleted; ask the admin to delete the account (`hearth server admin delete-user`).
