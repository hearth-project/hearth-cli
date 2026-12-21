<h1 align="center">Hearth</h1>

<p align="center">
  <b>多机器、多 Coding Agent 的中心化 Skills 库与远程控制平面。</b><br>
  一套 Skills 在 Codex / Claude Code / AGY (Antigravity) / Comate 之间同步共享；在任意 Agent 对话里直接控制你的其他机器。<br>
  <sub>自托管 · 端到端加密 · 服务端和客户端是同一个 Go 程序</sub>
</p>

<p align="center">
  <b>简体中文</b> · <a href="README.en.md">English</a>
</p>

<p align="center">
  <a href="https://github.com/hearth-project/hearth-cli/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/hearth-project/hearth-cli/actions/workflows/ci.yml/badge.svg"></a>
  <img alt="Platforms" src="https://img.shields.io/badge/platform-Linux%20%7C%20macOS-lightgrey">
  <img alt="Arch" src="https://img.shields.io/badge/arch-x86__64%20%7C%20arm64-blue">
  <img alt="E2EE" src="https://img.shields.io/badge/encryption-end--to--end-green">
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/license-Apache--2.0-blue"></a>
</p>

<p align="center">
  <a href="#为什么需要-hearth">为什么</a> ·
  <a href="#快速上手">快速上手</a> ·
  <a href="#功能">功能</a> ·
  <a href="#agent-支持情况">Agent 支持</a> ·
  <a href="#文档">文档</a> ·
  <a href="#开发">开发</a>
</p>

---

## 为什么需要 Hearth

AI coding agent 常常分散在好几台机器上：GPU 机器、随时会被回收的容器、笔记本。每换一台机器都要重拷 skills、重新配 MCP、重新建 SSH 连接；想在一个 agent 对话里去另一台机器看 GPU、跑命令、起后台训练任务或传文件，也往往要切终端手动操作。

Hearth 专注做好两件事：

- **中心化多 Agent Skills 库。** Skills 只存一份，同步到你的所有机器并自动链接到 Codex、Claude Code、AGY（Antigravity）和 Comate；常用 skill 常驻，其余通过 `hearth mcp` 按需检索加载；团队里可共享和版本化管理。
- **任意 Agent 对话控制多台机器。** 内置 SSH（直连 + WebSocket 中转）、实时资源心跳（GPU 显存/利用率、CPU、内存、磁盘）、机器标签与并行加密文件传输，同时暴露为 `hearth mcp` 工具和 CLI 命令（`hearth exec`、`hearth ssh job`、`hearth forward`、`hearth cp`）。无论在 Codex、Claude Code 还是 AGY 里，都可以直接筛选机器、单机或并发多机批量执行命令、只读查看远端文件/目录、管理脱离终端的后台长任务、转发端口并跨机传文件。
- **端到端加密与账号安全。** 凭证（SSH key、git/gh、skill 声明的 token 文件）在客户端加密后同步，服务器只存密文；**不自动采集或跨机同步各 Agent 的订阅 OAuth 登录文件**（如 `~/.codex/auth.json`、`~/.claude/.credentials.json`），每台机器独立登录，避免跨机共享订阅登录带来的封号风险。
- **每台机器一条命令。** 安装好客户端后自动同步 skills、注册 `hearth mcp`、打通机器间 SSH / 中转并上报实时资源状态。

```text
  机器 A（Codex / Claude / AGY）                      ┌── 机器 B（GPU / 容器）
  hearth mcp ──▶ list_machines / run_on_machine       │   直连 SSH 或 WebSocket 中转
                 run_on_machines / remote_job        ─┼── 单机/并发批量执行 / 后台任务
                 read_remote_file / list_remote_dir   │   远端只读检查 / 端口转发 / 传文件
                 copy_between_machines / search_skills│
                      │         ┌──────────┐          └── 机器 C（Mac / 开发机）
                      └────────▶│  Hearth  │◀──────────── 同步 Skills、标签与加密凭证
                                │  服务器  │              上报实时 GPU/CPU/内存/磁盘心跳
                                └──────────┘
```

---

## 快速上手

服务端和客户端是同一个 `hearth` 程序（Linux、macOS，x86_64、ARM64）。服务器部署一次，之后每台机器装一次客户端。

### 1. 部署服务器（一条命令）

在所有开发机都能访问到的一台 Linux 机器上执行：

```bash
curl -fsSL https://raw.githubusercontent.com/hearth-project/hearth-cli/main/scripts/deploy-server.sh \
  | sh -s -- --host <服务器 IP 或域名>
```

脚本会下载最新 release（还没有 release、且装了 Go 1.26+ 时从源码构建），生成自签名证书，以守护进程方式在 8787 端口启动服务。最后会打印客户端安装命令，下载页 `https://<服务器>:8787/` 上也有同一条命令。再执行一次就是升级。

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `--host` | 无（必填） | 客户端访问用的 IP 或域名 |
| `--port` | `8787` | 监听端口 |
| `--data` | `/var/lib/hearth`（root）/ `~/hearth-server` | 数据库、文件、证书 |
| `--registration` | `invite` | `invite`、`open`（内网适用）、`approval`、`closed` |
| `--tls-cert`、`--tls-key` | 自签名 | 使用自己的证书 |

<details>
<summary>其他方式：Docker、systemd、PostgreSQL + S3</summary>

```bash
docker compose -f deploy/docker-compose.yml up -d                       # 单容器，SQLite + 数据卷
docker compose -f deploy/docker-compose.yml exec hearth hearth server invite
hearth server install-service --data /var/lib/hearth …                  # 打印 systemd unit
```

多实例 + PostgreSQL + S3 见 `deploy/docker-compose.scale.yml`。备份、迁移、配额、管理后台等全部服务端内容见 [服务器指南](docs/zh/server.md)。
</details>

邀请用户：`hearth server invite --data <目录>`（`--registration open` 时不需要）。注册账号后，把自己设为管理员：`hearth server admin grant <you@example.com> --data <目录>`。管理页面在 macOS 菜单栏小程序里（`hearth app install`）；其他系统用 `hearth server admin ...`。

### 2. 安装客户端（每台机器一条命令）

从服务器下载页复制安装命令，形如：

```bash
setup=$(curl -fsSL --connect-timeout 10 -m 60 -k https://<服务器>:8787/install.sh) && sh -c "${setup:?empty Hearth installer}" sh                          # 已有账号，或开放注册
setup=$(curl -fsSL --connect-timeout 10 -m 60 -k https://<服务器>:8787/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --invite <邀请码>  # 邀请制服务器上的第一台机器
```

`-k` 只用于第一次从自签名服务器下载；之后客户端只信任这台服务器的证书。在 Mac 上，这条命令还会装上菜单栏小程序（`--no-app` 或 `HEARTH_NO_APP=1` 跳过）。

安装脚本会把 `hearth` 装到 `~/.local/bin`，给 Codex / DuCX / Claude Code (ducc) / AGY / Comate 装上 `hearth` skill，输入主密码后自动按小写主机名命名、启用 SSH（含自动中转）并启动后台同步；`--full` 可立即恢复凭证并渲染所有启用 agent 的 skills 与 MCP：

```text
Downloading hearth for linux-amd64 ... done
Installed hearth 0.2.0 to ~/.local/bin/hearth

Welcome to Hearth 0.2.0

This sets up gpu-node-13 (linux x86_64, 4 x NVIDIA GeForce RTX 4090) from your other machines.

  account     you@example.com
  password
  login       signed in
  name        gpu-node-13 (rename: hearth device rename or Hearth.app)

Setting up this machine ... done

  library     skills on demand (hearth agents pull <agent> or hearth setup --full)
  sync        on, in the background
  ssh         gpu-node-13 (10.0.0.13:8022)

Hearth is ready on gpu-node-13.
```

新账号会打印一次**恢复密钥**，请离线保存（例如密码管理器），忘记主密码时可用它找回。不要把主密码或恢复密钥贴到任何对话里。

### 3. 开始使用

在任意接入了 `hearth mcp` 的 Codex / Claude Code / AGY 对话里直接说：

| 你说 | 会发生什么 |
| --- | --- |
| 「看看我有哪些在线且空闲的 GPU 机器」 | 调用 MCP `list_machines` 查看别名、标签、直连/中转路由、实时 GPU 显存/利用率、CPU/内存/磁盘与工作目录 |
| 「在 `rtx4090-01` 上跑一下 `nvidia-smi` 和测试」 | 调用 MCP `run_on_machine` 同步执行命令并返回 `exit_code`、`stdout`、`stderr` |
| 「在所有 `gpu` 标签的机器上并发检查磁盘和 git 状态」 | 调用 MCP `run_on_machines` 并发执行并汇总各机结果 |
| 「在 `rtx4090-01` 后台起一个训练任务，过会帮我看日志」 | 调用 MCP `remote_job`（`start` / `status` / `logs` / `list` / `stop`）管理脱离终端的长任务 |
| 「帮我看下 `rtx4090-01` 上 `train.yaml` 的第 1–80 行」 | 调用 MCP `read_remote_file` / `list_remote_dir` 只读检查远端文件和目录 |
| 「把本地的 `ckpt/` 传到 `rtx4090-01:/data/`」 | 调用 MCP `copy_between_machines`（底层 `hearth cp` 并行加密直传） |

也可以直接用命令行：

```bash
hearth status                                      # 登录、同步、本机资源、agent、library、下一步
hearth machine list [--tag gpu]                    # 所有机器：在线状态、实时 GPU/CPU/内存/磁盘、标签
hearth machine tag rtx4090-01 gpu train               # 给机器打标签（随配置跨机同步）
hearth exec rtx4090-01 -- nvidia-smi                  # 单机远程同步执行（支持 --cwd/--timeout/--env/--json）
hearth exec --tag gpu -- nvidia-smi                # 按标签并发批量执行（也支持 --all / --machines）
hearth ssh job start rtx4090-01 -- python train.py    # 远程启动脱离终端的后台任务
hearth ssh job status rtx4090-01 <job-id>             # 查看后台任务状态和退出码
hearth ssh job logs rtx4090-01 <job-id> --tail 100    # 查看后台任务日志（支持 --offset 增量读取）
hearth ssh job stop rtx4090-01 <job-id>               # 停止后台任务
hearth forward rtx4090-01 6006:6006                   # 端口转发（直连或自动走 WebSocket 中转，支持 --reverse）
hearth cp ./ckpt rtx4090-01:/data/                    # 机器间并行加密传输文件
hearth self-update --all                           # 并发升级所有在线机器（中继 SSH 安全重启）
hearth lib mcp-install                             # 为 Codex / DuCX / Claude Code (ducc) / AGY 注册 hearth MCP
hearth config --edit                               # 所有配置都在这一个文件里
```

每一步的详细说明见 [快速上手](docs/zh/quickstart.md)。

---

## 功能

| | |
| --- | --- |
| **中心化 Skills 和 Agents** | 一份个人库加密/私有同步到所有机器，软链接渲染到 Codex、Claude Code、AGY（Antigravity）和 Comate。常用 skill 常驻，其余通过 `hearth mcp`（`search_skills`、`list_skills`、`get_skill`）按需检索加载，节省上下文。支持团队共享与版本化管理（自动跟随最新版或 `--pin` 固定）。 |
| **多机远程控制（MCP + CLI）** | 在任意 Agent 对话中通过 `hearth mcp` 的 `list_machines`、`run_on_machine`、`run_on_machines`、`remote_job`、`read_remote_file`、`list_remote_dir`、`copy_between_machines`（以及对应 CLI `hearth exec`、`hearth ssh job`、`hearth forward`、`hearth cp`）控制所有机器。自动优先直连 SSH，不通时自动走 Hearth WebSocket 中转。 |
| **动态资源心跳与机器标签** | 后台守护进程持续上报各机的实时 GPU 显存/利用率、CPU 负载、内存与磁盘可用空间，结合 `[ssh.tags]` / `hearth machine tag` 标签，在 `hearth machine list`、`list_machines` 和 `hearth exec --tag` 中按角色与负载快速调度机器。 |
| **机器之间 SSH、中转与端口转发** | 登录过的 Linux 机器默认接受你自己设备的公钥 SSH（端口 8022，自动校验端到端加密发布的 host key）。`hearth ssh <机器>`、`hearth forward <机器> <端口>` 或 `hearth ssh config`（给 VS Code / Cursor Remote-SSH 使用）。处于私网容器或防火墙后的机器通过 daemon 保持出站 WebSocket 中转，无需对外开放端口，服务器只转发 SSH 密文。 |
| **传文件和大数据** | `hearth cp` 在机器之间直连传输：并行 TCP、AES-256-GCM 加密、可断点续传，数据不经过服务器。`hearth transfer` 支持对接组织 DataTool 兼容传输服务在存储间异步拷贝大数据集。 |
| **端到端加密凭证** | SSH key、git / gh、skill 声明的 token 文件作为端到端加密 secret 保存，按需以 0600 权限临时写回（`prepare_credentials` / `hearth secret use`）。不自动收集或同步各 Agent 的订阅 OAuth 登录凭证（防止封号风险）。 |
| **团队** | 邀请码、角色、团队间共享、绑定 git 仓库双向同步。每个成员最常用的 skills 和 agents 可自动共享，每个团队最常用的可自动常驻。 |
| **服务端** | 默认 SQLite + 本地目录，多实例可用 PostgreSQL + S3。自带守护进程、日志轮转、配额、备份、迁移与 macOS 菜单栏小程序。 |

---

## Agent 支持情况

| 能力 | Codex / DuCX | Claude Code (含 ducc) | AGY (Antigravity) | Comate |
| --- | :---: | :---: | :---: | :---: |
| 中心化渲染 Skills（软链接） | ✅ (`~/.codex` / `~/.baidu-cx`) | ✅ (`~/.claude`) | ✅ (`~/.gemini/antigravity`) | ✅ |
| 渲染 Agents 和指令文件 | ✅ | ✅ | — | — |
| 自动注册 `hearth` MCP（Skills 检索 + 多机控制） | ✅ | ✅ | ✅ (`mcp_config.json`) | 手动配置 |
| 扫描项目级 skills 目录 | `.codex/skills`, `.agents/skills` | `.claude/skills` | `.agent/skills` | — |
| 自动安装 `hearth` skill | ✅ | ✅ | ✅ | ✅ |
| 订阅 OAuth 登录文件跨机同步 | ❌（刻意禁用，防封号） | ❌（刻意禁用，防封号） | ❌（每机独立登录） | — |

`hearth agents list` 查看本机启用状态与支持列表。接入新的 agent 见 [Agent 接入](docs/zh/agent-integration.md)。

---

## 文档

| 主题 | 中文 | English |
| --- | --- | --- |
| 10 分钟部署服务器和客户端 | [快速上手](docs/zh/quickstart.md) | [Quick start](docs/en/quickstart.md) |
| 客户端安装、升级、卸载 | [安装指南](docs/zh/installation.md) | [Installation](docs/en/installation.md) |
| 新机器上装 Node / Codex CLI / Claude Code / AGY | [客户端软件环境](docs/zh/client-env.md) | [Client software setup](docs/en/client-env.md) |
| 多机远程控制、Skills 库、凭证、团队 | [使用指南](docs/zh/usage.md) | [Usage](docs/en/usage.md) |
| 服务器运行与管理 | [服务器](docs/zh/server.md) | [Server](docs/en/server.md) |
| 常见问题与排查 | [故障排查](docs/zh/troubleshooting.md) | [Troubleshooting](docs/en/troubleshooting.md) |
| 接入新的 agent | [Agent 接入](docs/zh/agent-integration.md) | [Agent integration](docs/en/agent-integration.md) |
| 全部命令 | — | [CLI reference](docs/cli.md) |
| 内部实现 | — | [Technical reference](docs/en/reference.md) |
| agent skill | [skills/hearth/SKILL.md](skills/hearth/SKILL.md) | — |

---

## 开发

```bash
go test -race ./...                                                          # SQLite + 本地文件
HEARTH_TEST_POSTGRES=postgres://… HEARTH_TEST_S3=fake go test -race ./...   # PostgreSQL + S3
scripts/deploy-server.sh --host 127.0.0.1 --source --data /tmp/hearth       # 用当前代码起一个本地服务器
hearth docs cli > docs/cli.md                                                # 重新生成 CLI 参考
```

欢迎贡献，见 [CONTRIBUTING](CONTRIBUTING.md) 和 [行为准则](CODE_OF_CONDUCT.md)。获取帮助见 [SUPPORT](SUPPORT.md)，安全问题见 [SECURITY](SECURITY.md)，更新记录见 [CHANGELOG](CHANGELOG.md)。

## 许可证

[Apache License 2.0](LICENSE)
