# 客户端软件环境安装指南

新机器上 `hearth setup` 只恢复数据和鉴权：登录、hearth skill、skills / agents、受管凭证文件（SSH key、git/gh、skill token）与 SSH / 中转连接（各 Agent 的订阅 OAuth 登录需在本机独立完成）。**软件不由 Hearth 安装**。在新机器上安装 Node.js、Codex CLI、Claude Code、AGY 或 Comate 时，可参考本指南（`hearth docs env` 会打印同一份内容）。

## 0. 先看清楚这台机器

```bash
uname -sm                  # 系统和架构：Linux x86_64 / Linux aarch64 / Darwin arm64 ...
id -un; echo $HOME         # 当前用户和 home（多人共用账号时进入自己的工作目录）
hearth status              # Hearth 是否登录、同步状态与本机资源
for c in node npm codex claude agy; do printf '%-12s ' $c; command -v $c >/dev/null && $c --version 2>&1 | head -1 || echo missing; done
type -a codex              # 同名命令（有的镜像自带别的 codex）排在前面时要区分
```

架构对应的下载名：`x86_64` → `x64` / `x86_64`，`aarch64`（ARM 服务器、GB 系列）→ `arm64` / `aarch64`，Mac Apple 芯片 → `darwin-arm64`。**按 `uname -m` 选包，不要照抄别的机器的命令。**

## 1. Hearth 客户端

- 安装 / 新机器恢复：服务器下载页上的一行命令（`setup=$(curl -fsSL --connect-timeout 10 -m 60 <server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh`），会装好 `hearth`、给各 agent 装 hearth skill、登录并同步数据。
- 检查：`hearth status`（版本、账号、后台同步）。
- 最新版本：服务器下载页（`<server>/`），或 GitHub Releases <https://github.com/hearth-project/hearth-cli/releases>；已安装的用 `hearth self-update`（默认每 30 分钟自动检查）。

## 2. Node.js（Codex CLI、Claude Code 的 npm 安装需要）

- 版本要求：Codex CLI 需要较新的 Node（以 <https://www.npmjs.com/package/@openai/codex> 的 `engines` 为准，目前 ≥ 22）；Claude Code 的要求见 <https://www.npmjs.com/package/@anthropic-ai/claude-code>。
- 检查：`node --version; npm --version`。
- 最新版本：<https://nodejs.org/en/download>，长期支持版的二进制在 `https://nodejs.org/dist/latest-v24.x/`（`SHASUMS256.txt` 是校验值）。下载慢时可用镜像，如 `https://npmmirror.com/mirrors/node/`。
- 系统自带的 Node 太旧（很多容器镜像是 v18）时，**不要替换系统 Node**，装到自己的目录：

```bash
V=v24.4.1                                   # 用最新的 LTS 版本号
case $(uname -m) in aarch64|arm64) A=arm64;; *) A=x64;; esac
OS=$(uname -s | tr A-Z a-z)                 # linux / darwin
F=node-$V-$OS-$A.tar.xz
cd /tmp && curl -fsSLO https://nodejs.org/dist/$V/$F
curl -fsSL https://nodejs.org/dist/$V/SHASUMS256.txt | grep " $F\$" | sha256sum -c -   # Mac: shasum -a 256 -c -
mkdir -p ~/.hearth/opt && tar -xJf $F -C ~/.hearth/opt && rm $F
~/.hearth/opt/node-$V-$OS-$A/bin/node --version
```

## 3. Codex CLI

- 最新版本：`npm view @openai/codex version`，或 <https://github.com/openai/codex/releases>（也有不依赖 Node 的独立二进制）。
- 安装：系统 Node 够新时 `npm install -g @openai/codex@<版本>`；npm 官方源慢时加 `--registry=<镜像>`。
- 用第 2 步自己目录里的 Node 时，装完写一个包装脚本固定 Node，不改 PATH：

```bash
NODE_HOME=~/.hearth/opt/node-v24.4.1-linux-x64      # 第 2 步的目录
PATH=$NODE_HOME/bin:$PATH npm install -g @openai/codex@<版本>
mkdir -p ~/.local/bin && cat > ~/.local/bin/codex <<EOS
#!/bin/sh
export PATH="$NODE_HOME/bin:\$PATH"
exec "$NODE_HOME/bin/codex" "\$@"
EOS
chmod +x ~/.local/bin/codex
```

- 检查：`codex --version`；`type -a codex` 第一个应是你装的。登录状态：Hearth 不会跨机同步 Codex 订阅 OAuth 文件（`~/.codex/auth.json`），请在本机直接执行 `codex login`。
- 装好后执行 `hearth agents pull codex` 链接中心化 skills 并注册 `hearth` MCP 服务。

## 4. Claude Code

- 最新版本：`npm view @anthropic-ai/claude-code version`；官方文档 <https://docs.anthropic.com/en/docs/claude-code/setup>。
- 安装：官方安装脚本 `curl -fsSL https://claude.ai/install.sh | bash`（不依赖 Node），或 `npm install -g @anthropic-ai/claude-code`。
- 检查：`claude --version`。登录：Hearth 不会跨机同步 Claude 订阅 OAuth 文件（`~/.claude/.credentials.json`），请在本机直接运行 `claude` 按提示登录。
- 装好后执行 `hearth agents pull claude` 链接中心化 skills 并注册 `hearth` MCP 服务。

## 5. AGY（Antigravity）、Comate 等其他 agent

- AGY 安装：官方安装脚本 `curl -fsSL https://antigravity.google/cli/install.sh | bash`。
- 检查：`agy --version`。
- 装好后执行 `hearth agents pull agy` / `hearth agents pull comate`（或 `hearth lib mcp-install`）即可同步中心化 skills 并注册 `hearth` MCP 服务（AGY 写入 `${AGY_HOME:-~/.gemini/antigravity}/mcp_config.json`）。Comate 等其他 agent 按各自官方文档安装；各 agent 的订阅账号请在本机独立登录。

## 6. 最后检查

| 检查 | 命令 | 期望 |
|---|---|---|
| Hearth | `hearth status` | 已登录，后台同步 running |
| Codex | `codex --version`；`codex exec --skip-git-repo-check 'reply with ok'` | 版本号；回复 ok |
| Claude Code | `claude --version` | 版本号 |
| AGY | `agy --version` | 版本号 |
| Skills 与 MCP | `hearth lib mcp-install` && `hearth machine check` | 已注册，ok |
| 凭证 | `ssh -T git@github.com`（或你的 git 服务器）；`gh auth status` | 认证成功 |
