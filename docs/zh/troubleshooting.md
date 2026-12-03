# 常见问题与故障排查

[English](../en/troubleshooting.md) · [返回 README](../../README.md)

先运行 `hearth onboard status`，它会检查安装、登录、工作区、后台同步、agent、skill，并给出按顺序的下一步。

## 安装

**装完后提示 `hearth: command not found`。**
安装在 `~/.local/bin`。当前终端执行 `export PATH="$HOME/.local/bin:$PATH"`；新版安装脚本会写入 `~/.bashrc` / `~/.profile`，旧版不会，重新执行一次安装命令即可。

**`certificate signed by unknown authority` / `x509` 错误。**
服务器是自签证书，而本机没有它的证书副本。重新执行管理员给的安装命令（可加 `--install-only`），会保存 `~/.hearth/ca.pem`；工作区模式下也会自动使用这份证书。也可以 `hearth setup --ca-cert <文件>`。

**`curl: (90) SSL: public key does not match pinned public key`。**
服务器证书换过，或连到了别的服务器。向管理员要新的安装命令；不要去掉 pin。

**安装脚本提示没有对应平台的包。**
目前提供 linux / darwin × amd64 / arm64；Windows 请用 WSL。其他平台需管理员用 `scripts/build-dist.sh` 补充，或自行从源码构建。

## 登录与账号

**新用户被要求邀请码。** 服务器是邀请制（`/v1/info` 返回 `invite`），向管理员要邀请码，`--invite <码>`。

**`403 account disabled`。** 账号被管理员禁用。

**忘记主密码。** `hearth recover` 用恢复密钥重设，所有设备需要重新登录。如果恢复密钥也丢了，且账号提前启用了管理员恢复，请管理员私下发一个重置码。在任意机器运行 `hearth recover --reset-code --server <服务地址> --email <目标账号邮箱>`，按提示输入重置码和新密码。旧备份仍可读取，现有设备保持登录。[管理员恢复的开通方法](server.md#管理员协助重置密码)。

**恢复密钥被别人看到了。** `hearth recovery-key rotate`，旧的立即失效。

## 多机远程控制与 MCP

**Agent 对话里没有看到 `list_machines` / `run_on_machine` / `remote_job` / `search_skills`。**
运行 `hearth lib mcp-install` 重新为 Codex、Claude Code 和 AGY（`${AGY_HOME:-~/.gemini/antigravity}/mcp_config.json`）注册 `hearth mcp`，然后重启或新开一个 agent 对话；用 `hearth onboard status` 可检查各 agent 的 MCP 是否已注册。

**`run_on_machine` / `hearth exec` 命令超时或输出被截断。**
短命令可通过 `timeout_sec`（CLI `--timeout`）调大超时，或 `max_output_bytes` 调整输出上限；超过 1～2 分钟的训练、编译或常驻任务请改用 `remote_job`（`action: "start"`）或 `hearth ssh job start <机器> -- <命令>`，再用 `status` 和 `logs`（支持 `tail_lines` 或 `offset_bytes`）查看进度。

**`remote_job` 找不到已结束的任务。**
后台任务状态存放在远端 `${XDG_RUNTIME_DIR:-/tmp}/hearth-jobs-$(id -u)/`，容器重启或清理 `/tmp` 后会被清除；先用 `hearth ssh job list <机器>` 确认当前存在的任务。

## library 与凭证

**`library: refusing to upload: N likely secret(s) in the library`。**
library（skills、agents、配置）在服务器上明文保存。skill 里的凭证文件会自动加密同步；其他位置（配置、recipes、agent 文件）发现疑似凭证会拒绝上传，后续 library 同步都会停住。把真实值移到本地认证文件，用 `hearth secret set <名字> --file <文件> --restore-to <路径>` 加密备份，skill 从文件读取；确实是文档示例的行加注释 `hearth:allow-secret`。

**新机器上缺少某个认证文件。** `hearth secret list` 确认已保存，`hearth secret restore` 写回；没有保存过就在原机器 `hearth learn` 或 `hearth secret set --file`。注意：Codex / Claude Code / AGY 的订阅 OAuth 登录文件不会自动跨机同步，请在新机器直接登录对应 CLI。

## 机器之间的 SSH

**`hearth ssh <机器>` 提示机器没有响应。** 这台机器的 sshd 从当前位置连不上（私网容器、防火墙）。如果两端都是较新的 Hearth，且 `[ssh] relay` 没有设成 `false`，`hearth ssh`、`hearth cp` 和 `~/.ssh/config` 里的条目会自动经服务器中转（见[使用指南](usage.md#机器之间的-ssh)）。没有生效时，在那台机器上先 `hearth self-update`，再 `hearth daemon stop && hearth daemon start`；daemon 日志里出现 `relay: connected` 说明已接入。`hearth ssh status` 可以看它的 sshd 是否在运行。

**`that machine is not connected to the relay`（机器没有连上中转）。** 那台机器的 daemon 没在运行、版本太旧，或设了 `[ssh] relay = false`。在那台机器上照上面做。机器关机或重启过的，daemon 重新启动后会自己回来。

**`sshd is not running on that machine`（那台机器上 sshd 没有运行）。** daemon 已连上，但它转发的 sshd 没起来：在那台机器上看 `hearth ssh status`，`hearth ssh enable` 可以启动。

**直接 `ssh <host>` 只有部分机器能用。** `~/.ssh/config` 里的 Hearth 块只会给「从本机连不通、但已连上中转」的机器写 `ProxyCommand`；在 Mac 上，既连不通也没连上中转的机器暂时不写，上线后自动加回。这个块每次同步都会重写。Linux 机器执行 `hearth ssh config` 后才有这个块。

## 服务器

**`507` / `storage quota exceeded`。** 达到配额，客户端暂停上传。管理员可调高配额（`hearth server admin quota <邮箱> <大小>`），或清理不需要的 library 大文件与凭证。

**服务器挂了没有自动拉起。** 用 `hearth server start` 运行（自带守护进程），或 systemd（`hearth server install-service`）。容器重启后需在入口脚本里再次执行 `hearth server start`。

**客户端版本落后。** `hearth self-update`。

## 仍未解决

收集 `hearth onboard status --json`、`hearth status` 和后台同步日志的相关几行（不要包含凭证内容）再反馈。
