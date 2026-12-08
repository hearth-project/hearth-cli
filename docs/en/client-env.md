# Client software setup guide

On a new machine `hearth setup` restores data and credentials only: the login, the hearth skill, skills / agents, managed credential files (SSH keys, git/gh, skill tokens), and SSH / relay connectivity (coding-agent subscription OAuth logins are authenticated directly per machine). **Hearth does not install software.** Use this guide (also printed by `hearth docs env`) when installing Node.js, Codex CLI, Claude Code, AGY, or Comate on a new machine.

## 0. Look at the machine first

```bash
uname -sm                  # OS and architecture: Linux x86_64 / Linux aarch64 / Darwin arm64 ...
id -un; echo $HOME         # user and home (on a shared account, go to your own workspace)
hearth status              # logged in? what was restored?
for c in node npm codex claude agy; do printf '%-12s ' $c; command -v $c >/dev/null && $c --version 2>&1 | head -1 || echo missing; done
type -a codex              # another command of the same name may come first on some images
```

Download names per architecture: `x86_64` → `x64` / `x86_64`, `aarch64` (ARM servers, GB-series) → `arm64` / `aarch64`, Apple silicon → `darwin-arm64`. **Pick the package from `uname -m`; do not copy another machine's command.**

## 1. Hearth client

- Install / restore a new machine: the one-line command on the server's download page (`setup=$(curl -fsSL --connect-timeout 10 -m 60 <server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh`). It installs `hearth`, the hearth skill for each agent, logs in and restores your data.
- Check: `hearth status` (version, account, background sync).
- Latest version: the server's download page (`<server>/`) or <https://github.com/hearth-project/hearth-cli/releases>; installed clients: `hearth self-update` (checked every 30 minutes by default).

## 2. Node.js (for the npm installs of Codex CLI and Claude Code)

- Requirement: Codex CLI needs a recent Node (see `engines` on <https://www.npmjs.com/package/@openai/codex>, currently ≥ 22); Claude Code: <https://www.npmjs.com/package/@anthropic-ai/claude-code>.
- Check: `node --version; npm --version`.
- Latest: <https://nodejs.org/en/download>; LTS binaries under `https://nodejs.org/dist/latest-v24.x/` (`SHASUMS256.txt` holds the checksums). Mirrors help when it is slow, e.g. `https://npmmirror.com/mirrors/node/`.
- When the system Node is too old (v18 on many container images), **leave it alone** and install into your own directory:

```bash
V=v24.4.1                                   # the latest LTS
case $(uname -m) in aarch64|arm64) A=arm64;; *) A=x64;; esac
OS=$(uname -s | tr A-Z a-z)                 # linux / darwin
F=node-$V-$OS-$A.tar.xz
cd /tmp && curl -fsSLO https://nodejs.org/dist/$V/$F
curl -fsSL https://nodejs.org/dist/$V/SHASUMS256.txt | grep " $F\$" | sha256sum -c -   # macOS: shasum -a 256 -c -
mkdir -p ~/.hearth/opt && tar -xJf $F -C ~/.hearth/opt && rm $F
~/.hearth/opt/node-$V-$OS-$A/bin/node --version
```

## 3. Codex CLI

- Latest: `npm view @openai/codex version`, or <https://github.com/openai/codex/releases> (standalone binaries without Node too).
- Install: with a recent system Node, `npm install -g @openai/codex@<version>`; add `--registry=<mirror>` when the npm registry is slow.
- With the Node of step 2, add a wrapper that pins it instead of changing PATH:

```bash
NODE_HOME=~/.hearth/opt/node-v24.4.1-linux-x64      # the directory of step 2
PATH=$NODE_HOME/bin:$PATH npm install -g @openai/codex@<version>
mkdir -p ~/.local/bin && cat > ~/.local/bin/codex <<EOS
#!/bin/sh
export PATH="$NODE_HOME/bin:\$PATH"
exec "$NODE_HOME/bin/codex" "\$@"
EOS
chmod +x ~/.local/bin/codex
```

- Check: `codex --version`; `type -a codex` should list yours first. Login: Hearth does not sync Codex subscription OAuth files (`~/.codex/auth.json`) across machines — sign in on this machine with `codex login`.
- Once installed, run `hearth agents pull codex` to link your skills and register the `hearth` MCP server.

## 4. Claude Code

- Latest: `npm view @anthropic-ai/claude-code version`; docs: <https://docs.anthropic.com/en/docs/claude-code/setup>.
- Install: `curl -fsSL https://claude.ai/install.sh | bash` (no Node needed) or `npm install -g @anthropic-ai/claude-code`.
- Check: `claude --version`. Login: Hearth does not sync Claude subscription OAuth files (`~/.claude/.credentials.json`) across machines — run `claude` and sign in directly on this machine.
- Once installed, run `hearth agents pull claude` to link your skills and register the `hearth` MCP server.

## 5. AGY (Antigravity), Comate and other agents

- AGY install: `curl -fsSL https://antigravity.google/cli/install.sh | bash`.
- Check: `agy --version`.
- Once installed, run `hearth agents pull agy` / `hearth agents pull comate` (or `hearth lib mcp-install`) to sync your centralized skills and register the `hearth` MCP server (`${AGY_HOME:-~/.gemini/antigravity}/mcp_config.json` for AGY). Install Comate and other agents as their docs say, and sign in to each agent's subscription account directly on this machine.

## 6. Final check

| Check | Command | Expect |
|---|---|---|
| Hearth | `hearth status` | logged in, background sync running |
| Codex | `codex --version`; `codex exec --skip-git-repo-check 'reply with ok'` | a version; ok |
| Claude Code | `claude --version` | a version |
| AGY | `agy --version` | a version |
| Skills & MCP | `hearth lib mcp-install` && `hearth machine check` | registered, ok |
| Credentials | `ssh -T git@github.com` (or your git server); `gh auth status` | authenticated |
