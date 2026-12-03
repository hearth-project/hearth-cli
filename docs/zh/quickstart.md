# 快速上手：10 分钟部署服务器和客户端

[English](../en/quickstart.md) · [返回 README](../../README.md)

本文从零开始：先在一台机器上部署 Hearth 服务器，再在开发机上安装客户端、创建账号，最后在第二台机器上一键恢复。示例中的地址都是占位符，请换成你自己的：

| 占位符 | 含义 | 示例 |
| --- | --- | --- |
| `<server-host>` | 客户端访问服务器用的 IP 或域名 | `hearth.example.com` |
| `<you@example.com>` | 你的账号邮箱 | `alice@example.com` |

服务器和客户端是同一个 `hearth` 二进制，支持 Linux / macOS（x86_64、ARM64）。

---

## 第一步：部署服务器（一次）

找一台开发机都能访问的机器（Linux，有一块持久磁盘）。

### 一条命令部署

```bash
curl -fsSL https://raw.githubusercontent.com/hearth-project/hearth-cli/main/scripts/deploy-server.sh \
  | sh -s -- --host <server-host> --registration open        # 内网用 open；公网保持默认 invite
```

脚本会：下载最新 release（还没有 release、且装了 Go 1.26+ 时从源码构建），把服务端和 4 个平台的客户端安装包放到 `/var/lib/hearth`（非 root 时为 `~/hearth-server`），生成自签名证书，以守护进程方式启动服务，最后打印客户端安装命令。再执行一次就是升级并重启。参数：`--port`、`--data`、`--tls-cert/--tls-key`（自己的证书）、`--version`、`--source`（强制从源码构建）。在仓库目录里也可以直接运行 `scripts/deploy-server.sh --host <server-host>`。

下面的 1.1、1.2 是脚本做的事情，想手动部署时照着做。

### 1.1 获取二进制

```bash
git clone https://github.com/hearth-project/hearth-cli hearth && cd hearth
go build -o /usr/local/bin/hearth ./cmd/hearth        # 需要 Go 1.26+
scripts/build-dist.sh /var/lib/hearth/dist             # 给客户端下载用的 4 个平台安装包
```

没有 Go 环境时，可以在任意有 Go 的机器上构建后把 `hearth` 和 `dist/` 拷过去。

### 1.2 生成证书并启动

```bash
D=/var/lib/hearth
hearth server gencert --data $D --host <server-host>          # 自签证书；有正式证书或反向代理时跳过
hearth server start --data $D --addr 0.0.0.0:8787 \
  --public-url https://<server-host>:8787 \
  --registration open                                          # 内网可用 open；对外请用默认的 invite
```

`hearth server start` 在后台运行服务器并自动守护（异常退出或无响应时重启，日志在 `$D/server.log`，自动轮转）。启动输出里有一行**安装命令**，形如：

```text
curl -fsSL -k https://<server-host>:8787/install.sh | sh
```

### 1.3 确认服务正常

```bash
hearth server status --data $D
curl -fsSk https://<server-host>:8787/healthz           # 输出 ok
```

用浏览器打开 `https://<server-host>:8787/`，下载页上有本服务器的安装命令、各平台下载链接和 SHA-256。**把这个地址发给要使用的同事即可。**

> 公司内部的配置（内网 git、代理、内部工具安装配方、SSO token 位置）放进 `$D/site/`，用户安装时自动拿到，见 [站点默认配置](server.md#站点默认配置组织内部的配方和文件)。
>
> 开机自启：有 systemd 时执行 `hearth server install-service --data $D --addr 0.0.0.0:8787 --public-url https://<server-host>:8787 --registration open` 生成 unit；容器里把上面的 `hearth server start …` 写进入口脚本。邀请制（`--registration invite`）下，用 `hearth server invite --data $D` 给每个新用户生成邀请码。

---

## 第二步：第一台开发机（创建账号）

在开发机终端执行下载页上的安装命令。开放注册的服务器上，账号不存在时 setup 会让你再输一次密码并直接创建账号（邀请制服务器在末尾加 `-s -- --invite <邀请码>`）：

```bash
curl -fsSL -k https://<server-host>:8787/install.sh | sh
```

安装脚本会：

1. 下载本机对应的安装包、校验 SHA-256，装到 `~/.local/bin/hearth` 并写入 PATH；
2. 给本机的 Codex / Claude Code / AGY / Comate 装上 `hearth` skill；
3. 让你设置**主密码**（不回显），创建账号，打印一次**恢复密钥**；
4. 把本机 Codex / Claude Code / AGY / Comate 里已有的 skills 和 agents 复制进你的个人库（看起来含凭证的不会复制，会列出来；`--no-import` 跳过），下一台机器直接就有；
5. 启动 SSH（含自动中转）和后台同步：每 20 分钟同步 library（skills、agents、配置）与环境状态，每 5 分钟刷新 `~/.ssh/config`。

安装脚本不装其他软件。之后的新机器上，软件环境由 agent 来装，推荐在另一台机器上发起（见第三步）：agent 按你记录的恢复流程（`hearth recipe plan`）和 [客户端软件环境安装指南](client-env.md) 装 Node、Codex CLI、Claude Code、codex-mixin 等。

> 恢复密钥只显示一次，请保存到密码管理器。忘记主密码时可用它找回。不要把主密码或恢复密钥发给任何人或 agent。

登录后 setup 会询问这台机器的工作目录（第一台机器推荐用户目录；之后的机器推荐你同类型机器用的目录）。多人共用同一个 Linux 账号时，在这里输入你自己的目录（也可以在安装前 `mkdir -p ~/work/<名字> && cd ~/work/<名字> && hearth init .`）。

### 记录这台机器的环境

新加的 skills、环境变量、工具版本、MCP 配置和 shell 配置（`~/.bashrc` 里你自己加的部分）由后台同步自动记录；凭证（SSH key、git / gh 登录、skill 声明的凭证文件）也默认自动记录，端到端加密（`hearth learn --auto-credentials=false` 可改为逐项自己决定）。为避免账号风控风险，Hearth **不会**自动采集或跨机同步 Codex / Claude Code / AGY 的订阅 OAuth 登录文件，请在每台机器独立完成 agent 登录。也可以在终端执行 `hearth learn` 或在 agent 里说「用 hearth 记录这台机器的配置」。

### 看一下现在的状态

```bash
hearth status
hearth agents list            # 查看已启用的 agent（默认 codex、claude、agy）
hearth lib list               # 已同步的 skills 与 agents
hearth machine list           # 在线机器、GPU 与 SSH 别名
```

---

## 第三步：第二台机器（安装、同步 Skills，并远程控制）

**3.1 在新机器上**执行同一条安装命令：

```bash
curl -fsSL -k https://<server-host>:8787/install.sh | sh
```

输入主密码后，setup 会推荐工作目录（按同 GPU 型号 / 同 GPU 系列 / 同系统架构匹配），并自动完成：

- 同步个人库和团队共享的 skills、agents、MCP 配置，并为 Codex / Claude Code / AGY 注册 `hearth mcp`；
- 启用设备间公钥 SSH 与自动 WebSocket 中转；
- 恢复受管凭证与 shell 片段（加 `--full` 立即全部写回，否则按需恢复）；
- 启动后台同步守护进程。

**3.2 在任意另一台已登录 Hearth 的机器上**控制这台新机器或恢复软件环境。无论你在 Codex、Claude Code 还是 AGY 对话里，都可以直接说：

- 「看看我有哪些在线机器」（`list_machines`）
- 「在 `b-node-gpu-0126` 上跑一下 `nvidia-smi`」（`run_on_machine`）
- 「在 `b-node-gpu-0126` 后台启动训练任务并帮我看日志」（`remote_job`）
- 「把 `./ckpt` 传到 `b-node-gpu-0126:/data/`」（`copy_between_machines`）
- 「恢复 `b-node-gpu-0126` 的 Codex 环境」

---

## 常用命令速查

| 想做的事 | 命令 |
| --- | --- |
| 查看同步状态 | `hearth status`、`hearth daemon status` |
| 查看在线机器 | `hearth machine list`、`hearth ssh` |
| 远程同步执行命令 | `hearth exec <机器> -- <命令>` |
| 远程后台长任务 | `hearth ssh job start\|status\|logs\|list\|stop <机器> ...` |
| 机器间传文件 | `hearth cp <源> <目标>` |
| 管理多 Agent Skills 与 MCP | `hearth agents list`、`hearth lib list`、`hearth lib mcp-install` |
| 保存一个认证文件 | `hearth secret set <名字> --file <文件>` |
| 升级客户端 | 后台进程自动更新；立即更新：`hearth self-update` |
| 管理用户 / 配额（服务器上） | `hearth server admin users --data $D`、`hearth server admin quota <邮箱> 20GiB --data $D` |

## 下一步

- [安装指南](installation.md)：手动 / 离线安装、选项、卸载
- [客户端软件环境安装指南](client-env.md)：Node、Codex CLI、Claude Code、codex-mixin 怎么装、怎么检查、去哪下最新版
- [使用指南](usage.md)：多机远程控制、Skills 库、凭证、learn、团队
- [服务器部署与管理](server.md)：Docker、systemd、PostgreSQL + S3、备份迁移
- [故障排查](troubleshooting.md)
