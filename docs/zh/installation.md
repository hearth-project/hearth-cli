# 安装指南

[English](../en/installation.md) · [返回 README](../../README.md)

Hearth 客户端是一个静态二进制，支持 Linux（x86_64、ARM64）和 macOS（Apple Silicon、Intel）。Windows 暂不支持，可在 WSL 中按 Linux 方式安装。

下文的 `<server>` 是你们部署的 Hearth 服务器地址，例如 `https://hearth.example.com:8787`。服务器首页 `https://<server>/` 会列出该服务器的完整安装命令和下载链接。

## 一键安装（推荐）

```bash
# 已有账号：安装、登录、恢复这台机器、启动后台同步
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh

# 新账号：开放注册的服务器
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --new

# 新账号：邀请制服务器（邀请码由管理员 `hearth server invite` 生成）
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --invite inv-xxxx

# 只安装，不登录（之后在 agent 里说「用 hearth」，或手动执行 hearth setup）
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --install-only
```

服务器注册方式可用 `curl -fsS https://<server>/v1/info` 查看：`open`（任何能访问服务器的人可注册）、`invite`（需要邀请码）、`closed`（不接受新账号）。如果服务器开启了如流 / EAC 扫码登录（`aigate_oauth: true`），新用户与已有账号均直接运行第一条不带参数的命令即可扫码登录并自动注册，无需加 `--new`，也无需输入邮箱或主密码。

### 一次性安装命令（新机器上不用输密码）

在 Mac 上的 Hearth 小程序（`hearth app install`）里选 **新增开发机**，或在任意已登录的机器上运行 `hearth machine install-command`。使用受信任证书的 HTTPS 服务器时，复制的命令形如

```bash
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --email you@example.com --token <id>.<secret>
```

新机器用它登录，不用输主密码。命令只能用一次，30 分钟内有效；每台机器各生成一条。你的 vault key 用一个随机密钥加密，这个密钥只在命令里，所以服务器看到的仍然只有密文。命令用掉之前请当作密码对待：它会留在新机器的 shell history 里，但用过一次就失效了。不走安装脚本时，`hearth setup --token <id>.<secret>`（或环境变量 `HEARTH_INSTALL_TOKEN`）效果相同。

从工作区外重新安装时，如果找到本机、同一服务器和账号的唯一工作区登录，**新增开发机**会验证并核销一次性命令，沿用原有设备、名称和同步进程，不再新建设备。若找到多份登录，在终端输入编号选择要使用的那一份；无人值守时，直接在目标工作区里执行，或在命令末尾加 `--workspace <目录>`。安装器不会合并或删除已有登录。真正的新机如果遇到重名，回车即可接受未占用的名字（如 `gpu-node-2`）；要接续离线设备则明确输入它的名字。发布新版 CLI 前请先更新服务端。

### 系统要求与手动离线安装

**新增开发机**通过主服务的 HTTPS 地址下载安装脚本。首次下载失败时终端直接显示 curl 的错误。下载需要支持 TLS 1.2 或以上的 curl。安装器先检查系统版本和 CPU 架构，通过后才写文件和运行 setup。CLI 支持 x86_64 和 ARM64，最低系统版本为 Linux 内核 3.2 或 macOS 12。

系统版本达标但 TLS 库过旧时，管理员可启用 `--bootstrap-addr <内网IP>:8788`，从 `/bootstrap/hearth-<os>-<arch>.tar` 获取对应的离线包。在可信机器上通过已验证的 HTTPS 读取 `/v1/dist` 的 `bundles` 字段，核对整个归档的 SHA-256 后再解包并运行 `sh install.sh`。登录和同步使用主服务的 HTTPS 端口。

在 Pod 上执行安装命令时，curl 会沿用该 Pod 的代理环境。需要代理时可先执行 `export https_proxy=http://proxy.example:3128`（换成实际代理地址）。需要直连内网 Hearth 时，把服务主机名或 IP 加入已有的 `no_proxy`。

### 自签证书的服务器

内网服务器使用自签证书时，首页按服务器配置生成安装命令。默认示例为

```bash
setup=$(curl -fsSL --connect-timeout 10 -m 60 -k https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh
```

`-k` 只用于第一次下载安装脚本：脚本里带着服务器证书，之后 hearth 与服务器的所有通信都只信任这一份证书（首次使用即信任）。需要第一次下载也校验时，服务器加 `--pin-install`，安装命令会带上 `--pinnedpubkey`。安装脚本会把服务器证书保存为 `~/.hearth/ca.pem`，之后 hearth 与服务器的通信都用它校验。

### 安装脚本做了什么

1. 用 `uname` 判断系统和架构，下载对应安装包并校验 SHA-256。
2. 安装到 `~/.local/bin/hearth`（`HEARTH_BIN_DIR` 可改）。
3. 把该目录写入 `~/.bashrc`、`~/.profile`（以及已存在的 `~/.zshrc`、`~/.bash_profile`），只写一次；PATH 中已有可写目录（如以 root 运行时的 `/usr/local/bin`）时，再建一个软链接，当前终端也能直接用。
4. 给本机已有的 Codex、Claude Code、AGY、Comate 安装 `hearth` skill。
5. 除非指定 `--install-only`，运行 `hearth setup`：完成登录（使用一次性安装命令时免密自动登录，否则在终端无回显输入主密码），自动分配默认机器名（不再交互询问，之后随时可用 `hearth device rename` 或 Hearth.app 修改，也可通过 `--alias` 指定），默认使用 `~/.hearth`（仅在共享账号冲突时询问目录），开启 SSH/中继并启动后台同步。资料库渲染、团队源与受管凭证默认按需拉取（`hearth agents pull <agent>`、`hearth secret restore <名字>`），加 `--full` 则立即全部同步。

### 安装选项

| 变量 / 参数 | 作用 |
| --- | --- |
| `--install-only` | 只安装，不运行 `setup` |
| `--email`、`--new`、`--invite <码>` | 传给 `hearth setup` |
| `HEARTH_BIN_DIR=<目录>` | 安装目录，默认 `~/.local/bin` |
| `HEARTH_HOME=<目录>` | 客户端状态目录，默认 `~/.hearth`（或工作区下的 `.hearth`） |
| `HEARTH_NO_SKILLS=1` | 不安装 `hearth` skill |
| `HEARTH_NO_PATH=1` | 不修改 shell 启动文件、不建软链接 |
| `--no-app`、`HEARTH_NO_APP=1` | 在 Mac 上，不安装菜单栏小程序（服务器提供时 `hearth setup` 默认会装） |

变量写在 `sh` 前面，例如 `setup=$(curl …) && HEARTH_NO_SKILLS=1 sh -c "${setup:?empty Hearth installer}" sh --install-only`。

## 多人共用一个 Linux 账号

共享机器上（多人都用 `root` 等同一账号），每个人必须有自己的工作目录，Hearth 的状态和同步目录放在里面：

```bash
mkdir -p /root/workspace/<你的名字> && cd /root/workspace/<你的名字>
setup=$(curl -fsSL --connect-timeout 10 -m 60 https://<server>/install.sh) && sh -c "${setup:?empty Hearth installer}" sh --install-only
hearth init .
hearth setup --server https://<server> --email you@example.com
```

之后在该目录下运行的 hearth 命令都使用 `<工作目录>/.hearth`。

通用安装命令在当前目录发现同一服务器的已有登录时，会先询问是继续使用该账号、登录另一个账号，还是取消。回车默认取消；非交互安装请指定 `--email`。选择「其他账号」后安装器退出，保留原登录。在自己的 Hearth App 里复制一次性安装命令，回到同一目录的终端粘贴并运行。也可以直接运行这条命令，跳过账号选择。无需输入邮箱或密码；命令过期或已用过时请重新复制。安装结束后核对 `Account`。共享目录下，在当前网页终端执行 `This shell` 提示的命令；安装程序无法替父终端切换账号。

多人也可以共用同一个目录。`~/.hearth` 或这个目录里已经有同事的登录时，`hearth setup` 不动它，你的登录放在 `<工作目录>/.hearth/users/<邮箱>`（共享盘的其他机器上是 `.../users/<邮箱>/hosts/<主机名>`）。目录本身分不出是谁在操作，所以在这里运行的命令按 `HEARTH_USER` 选登录；Hearth 的 sshd 会给每个人的会话设置它（`hearth ssh`、`~/.ssh/config` 里的主机）。没有设置时用第一个人的登录，在终端里会提示；在其他 shell（比如平台的网页终端）里请先 `export HEARTH_USER=<你的邮箱>`。

如果之前已经在没有工作目录的情况下登录过（`~/.hearth`），请把这份登录移进工作目录，而不是再登录一次（那样会多出一台设备）：`hearth init --move-login <目录> && cd <目录> && hearth daemon start`。`~/.hearth` 的账号与工作目录的身份一致时，`hearth onboard status` 会给出这一步；`hearth setup` 不会在同一台机器上把同一账号再登录一次。

有工作目录时，同一账号上所有从工作目录使用 Hearth 的人共用一个 sshd（这种情况下不接管手动启动的 sshd）。每个人的设备公钥会给自己的 SSH 连接打上标记（该 sshd 公钥文件里的 `environment="HEARTH_USER=…"`，由 `PermitUserEnvironment HEARTH_USER,HEARTH_HOME` 放行；OpenSSH 低于 7.8 时仍是每人一个 sshd，用 `SetEnv HEARTH_USER` 标记）；rc 文件末尾有一段由 Hearth 维护的配置，只对这些连接重新设置你的 `HEARTH_HOME` 和工作目录内各 agent 配置目录，同事的环境不受影响。请通过它连接：`hearth ssh <机器>`，或 Hearth 写进 `~/.ssh/config` 的主机（Codex Desktop、VS Code、Cursor）。同一 Unix 账号下的人仍然能读到彼此的文件；真正隔离需要使用不同的 Unix 用户或容器。

**工作目录在多台机器共同挂载的盘上**（集群存储）：同一个工作目录在集群每台机器上都一样，但 Hearth 目录属于一台机器（它的设备登录、daemon、sshd）。`<工作目录>/.hearth` 归第一台在那里登录的机器，其他机器各用 `<工作目录>/.hearth/hosts/<主机名>`，在工作目录里任何位置运行 hearth 都会找到自己的那份。setup 遇到这种情况会说明，不需要额外操作。

机器上能找到多个人的身份（SSO token、Comate 登录）时，`hearth setup` 会把他们列出来，让你选自己是哪一个。各 agent 的配置目录（`~/.codex`、`~/.claude`、`${AGY_HOME:-~/.gemini/antigravity}`）若是共用的，注册在里面的 `hearth` MCP 服务会按当前工作目录解析对应的 Hearth 登录，每个人访问的是自己的 skills 和机器列表。

## 手动安装

不能用管道执行脚本时：

```bash
mkdir -p ~/.local/bin ~/.hearth
BIN=hearth-$(uname -s | tr A-Z a-z)-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
curl -fsSL -o ~/.local/bin/hearth https://<server>/download/$BIN && chmod +x ~/.local/bin/hearth
curl -fsSL -o ~/.hearth/ca.pem https://<server>/ca.pem      # 仅自签证书的服务器（命令同样加 -k）
curl -fsSL https://<server>/v1/dist                         # 对照 SHA-256：sha256sum ~/.local/bin/hearth
export PATH="$HOME/.local/bin:$PATH"                        # 并写入 ~/.bashrc
hearth onboard install-skill                                # 给本机 agent 装 skill
hearth setup --server https://<server> --email you@example.com
```

| 平台 | 安装包 |
| --- | --- |
| Linux x86_64 | `https://<server>/download/hearth-linux-amd64` |
| Linux ARM64 | `https://<server>/download/hearth-linux-arm64` |
| macOS Apple Silicon | `https://<server>/download/hearth-darwin-arm64` |
| macOS Intel | `https://<server>/download/hearth-darwin-amd64` |

离线机器：在能访问服务器的机器上下载安装包和 `ca.pem`，拷贝过去后按上面的步骤放置。离线机器仍需能访问服务器才能同步。

## 从源码构建

```bash
git clone https://github.com/hearth-project/hearth-cli hearth && cd hearth
go build -o ~/.local/bin/hearth ./cmd/hearth          # Go 1.26+
scripts/build-dist.sh ./dist                           # 4 个平台的安装包
```

## 升级

```bash
hearth self-update
```

daemon 默认在启动约 5 分钟后检查更新，之后每 30 分钟检查一次。新版在后台下载并校验 SHA-256，心跳和同步继续运行。通过这台机器中继的 SSH、文件传输和端口转发结束后，daemon 会自动切换版本并刷新 skill。若下载的新版本启动失败，会恢复旧版，并跳过该构建，直到服务端发布其他构建。

后台进程只会升级到更新的正式版。以下几种版本会保留不动：开发版（不是发布脚本打的版本号，比如 `go build` 出来的 `0.1.0-dev`，或带 `+分支` 后缀的版本）、版本号和服务器相同但校验和不同的版本（按正式版格式打号的分支构建），以及比服务器更新的版本。这类版本可能写了正式版不认识的配置，换成正式版会被重写。需要换回正式版时运行 `hearth self-update`。

`hearth self-update` 立即执行同样的更新。其他控制：

```bash
hearth self-update --auto status   # 当前版本、是否自动更新
hearth self-update --auto off      # 本机关闭自动更新（on 重新打开）
```

服务器端用 `hearth server --no-client-auto-update` 可以让所有客户端都不自动更新（手动 `self-update` 仍可用）。

支持后台更新的 Mac 菜单栏小程序会自动下载新正式版，等菜单和操作窗口关闭后再切换。若新 App 启动失败，会恢复旧版。自动更新沿用上面的本机和服务端开关。旧版 App 首次迁移仍使用原有的「更新 Hearth」入口。

## 卸载

```bash
hearth daemon stop                      # 先停止后台同步（会先上传未同步的内容）
hearth app uninstall                    # 仅 Mac：退出并删除菜单栏小程序
rm ~/.local/bin/hearth                  # 以及 /usr/local/bin/hearth（若安装脚本建了软链接）
rm -r ~/.codex/skills/hearth ~/.claude/skills/hearth ~/.gemini/antigravity/skills/hearth ~/.comate/skills/hearth
rm -r ~/.hearth                         # 本机状态和缓存的密钥；工作区模式下是 <工作目录>/.hearth
```

最后删除 `~/.bashrc`、`~/.profile` 等文件中带 `added by the hearth installer` 注释的一行。服务器上的数据不会因此删除；需要删除账号请联系管理员（`hearth server admin delete-user`）。
