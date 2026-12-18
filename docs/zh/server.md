# 服务器部署与管理

[English](../en/server.md) · [返回 README](../../README.md)

服务器和客户端是同一个 `hearth` 二进制。服务器只保存端到端加密的密文（凭证与机器连接信息）和用户的 library（skills、agents、配置与团队包），没有解密凭证的能力。

## 存储选择

| | 默认 | 可选（多实例、大数据量） |
| --- | --- | --- |
| 元数据（`--db`、`$HEARTH_DB`） | `--data` 目录下的 SQLite | `postgres://user:pass@host/db` |
| 对象（`--blobs`、`$HEARTH_BLOBS`） | `<data>/objects` | `s3://bucket/prefix?endpoint=host:9000&path_style=1`（AWS S3、MinIO、BOS、OSS、COS、Ceph），密钥用 `$HEARTH_S3_ACCESS_KEY` / `$HEARTH_S3_SECRET_KEY` 或 `AWS_*` |

SQLite + 本地目录不缺任何功能，限制在运维层面：单实例、单机磁盘；容器中数据卷必须持久化。需要多实例、负载均衡时换成 PostgreSQL + S3，可以随时用 `hearth server migrate` 迁移。

## 单机部署（推荐起步）

```bash
D=/var/lib/hearth
go build -o /usr/local/bin/hearth ./cmd/hearth            # 或从已有服务器下载对应平台的二进制

# 自签 TLS 证书，--host 写客户端访问用的 IP / 域名（可多次）；用反向代理终结 TLS 时跳过
hearth server gencert --data $D --host hearth.example.com

# 供下载的客户端安装包（linux/darwin × amd64/arm64）；不做这一步只提供服务器本平台的包
scripts/build-dist.sh $D/dist

# 后台运行（自带守护进程：退出或 /healthz 连续 3 次无响应时重启，日志轮转）
hearth server start --data $D --addr 0.0.0.0:8787 \
  --public-url https://hearth.example.com:8787 --registration open
hearth server status --data $D
```

启动时打印带公钥 pin 的安装命令。把服务器首页 `https://hearth.example.com:8787/` 发给用户即可，上面有安装命令、下载链接和 SHA-256（中英文）。

- `--registration`：`invite`（默认，每个新用户需要邀请码）、`open`（内网，任何能访问的人可注册）、`closed`。
- `--public-url`：客户端访问服务器用的地址，开启 `/install.sh`、`/download/*`、下载页。
- 所有参数都有对应环境变量（`HEARTH_DATA`、`HEARTH_ADDR`、`HEARTH_REGISTRATION`、`HEARTH_PUBLIC_URL`、`HEARTH_QUOTA` …），密码不必出现在命令行。
- 除回环地址外拒绝明文 HTTP：用 `server gencert`、`--tls-cert/--tls-key` 或反向代理。

### 开机自启

- **有 systemd**：`hearth server install-service <同样的参数>` 打印 unit 文件（`Restart=always`），保存到 `/etc/systemd/system/hearth.service` 后 `systemctl enable --now hearth`。仓库里也有 `deploy/hearth.service`。
- **容器 / 无 systemd**：把 `hearth server start …` 放进容器入口脚本或 `@reboot` cron；重复执行不会启动第二份。
- `hearth server stop | restart | status --data <目录>`。

### 日志

不记录每个请求。启动打印几行，GC 只在有变化时打印一行；重复错误折叠为每分钟最多 5 条加计数，TLS 握手噪音丢弃。守护进程下日志为 `<data>/server.log`，10 MiB 轮转、保留 5 个（最多 60 MiB）。

## Docker

```bash
docker compose -f deploy/docker-compose.yml up -d                            # 单容器，SQLite + 数据卷
docker compose -f deploy/docker-compose.yml exec hearth hearth server invite  # 邀请码
docker compose -f deploy/docker-compose.scale.yml up -d --scale hearth=2      # PostgreSQL + MinIO + 多实例
```

每次发布都会推送镜像 `ghcr.io/hearth-project/hearth`（标签 `latest`、`<版本号>`、`<主版本>.<次版本>`；linux/amd64 和 linux/arm64），compose 文件默认使用它。加 `--build` 则用本地代码构建镜像。Docker 相关文件有改动时，CI 会构建镜像并启动服务器检查。

设置 `HEARTH_PUBLIC_URL` 并提供 TLS（`hearth server gencert` 写入数据卷，或前置 HTTPS 反向代理）后才提供安装脚本。

## 存储间传输服务配置

用于集群间大数据传输（`hearth transfer`）的共享配置放在 `<data>/transfer.json`，只提供给已登录用户（`GET /v1/transfer/config`）：包含 DataTool 兼容传输服务的地址、token 和路径规则（格式见[使用指南](usage.md#在存储系统之间传大数据)）。文件权限保持 `0600`；token 对所有能登录的用户可见。

## 用户与配额

管理命令直接打开服务器的数据库和对象存储（参数同 `hearth server`），服务器运行时也可执行，不需要管理员密码；改动 30 秒内在所有实例生效。

```bash
hearth server invite --data $D                         # 生成一次性邀请码（默认 7 天有效）
hearth server admin invites | invites revoke <码>
hearth server admin users --data $D                    # 用户及用量，最大的在前
hearth server admin user <邮箱>
hearth server admin quota <邮箱> 20GiB | unlimited | default
hearth server admin disable <邮箱> | enable <邮箱>     # 禁止登录，数据保留
hearth server admin revoke-devices <邮箱>              # 所有设备下线（密码泄露时）
hearth server admin delete-user <邮箱>                 # 删除账号及其全部数据
hearth server admin stats                              # 全服务器统计
hearth server admin gc                                 # 立即执行过期清理并删除孤儿对象
```

默认配额由 `hearth server --quota 10GiB` 设置（默认不限）。超出配额的客户端暂停上传并在 `hearth status` 中提示。

## 管理

服务器没有网页控制台（`/` 页面只显示安装命令和下载）。大家都用 macOS 菜单栏小程序（`hearth app install`，见[使用指南](usage.md#9-mac-菜单栏小程序)）：普通用户看自己的机器、资源库、团队和设置；管理员另有管理页面：概览数据面板（账号、活跃用户、注册趋势、热门 skills、客户端版本分布）、用户管理（每人当前在线的客户端：机器名、IP、版本；禁用 / 启用、配额、管理员、下线设备、删除）、注册审批、邀请码、团队（创建团队并指定 owner、添加 / 移除成员、改角色、共享内容、团队间共享、删除）、运行时设置（注册方式、默认配额、客户端自动更新，无需重启、所有实例 10 秒内生效）、维护（离线设备清理、孤儿对象回收）和审计日志。凭证端到端加密，这里看不到内容。

```bash
hearth server admin grant <邮箱> --data $D     # 在服务器上把账号设为管理员（ungrant 取消，admins 列出）
hearth server admin users|user|stats|quota|disable|enable|revoke-devices|delete-user|invites|gc ...   # 命令行里的同类操作
hearth app admin-data --json                   # 在以管理员账号登录的机器上：管理页面的数据
hearth app admin-call GET /v1/admin/audit      # 向管理接口发一个请求（任何系统都能用）
```

小程序和 `hearth app call` / `admin-call` 用本机已有的登录：客户端先用 bearer token 要一个一次性链接（`POST /v1/web/link`），再兑换（`GET /v1/web/session`）成 12 小时的签名会话 Cookie（HttpOnly、SameSite=Strict）；修改操作还要求 `X-Hearth-Admin` 请求头（防 CSRF）。管理员被取消或账号被禁用后会话立即失效。每个修改都写入审计日志（命令行操作记为 `cli`）。

**注册审批**：把注册方式设为“需审批”（小程序里的服务器设置，或 `hearth server --registration approval`），任何人都能注册，账号在管理员在小程序里通过（或 `hearth server admin approve <邮箱>`）之前不能登录；客户端会提示等待审批。

## 离线设备清理

- 离线超过 `--device-days`（默认 1 天，即 24 小时，`$HEARTH_DEVICE_DAYS`；0 为永久保留）没有上报的机器会被清理：机器条目、环境检查信息和它的登录。之后再回来的机器需要重新 `hearth setup`，账号里的 skills library、团队关系和凭证不受影响。

## 备份与迁移

```bash
hearth server backup /backups/hearth-$(date +%F) --data $D                   # 运行中的一致性备份（SQLite + 对象文件）
hearth server stop --data $D && hearth server migrate --data $D --to-db postgres://… --to-blobs s3://…   # 迁移（先停服务，目标需为空）
```

## 发布新版本客户端

```bash
go build -o /usr/local/bin/hearth ./cmd/hearth
scripts/build-dist.sh $D/dist <版本号>
hearth server restart --data $D
```

之后在线客户端的后台同步进程会在 30 分钟内自动更新（同时更新本机 agent 中的 `hearth` skill）；想立即更新就执行 `hearth self-update`。不希望客户端自动更新时，服务器加 `--no-client-auto-update`。Mac 菜单栏小程序会在后台把自己的版本和服务器上 App 包里标记的版本比较（`/v1/dist` 的 `app_versions`；旧服务器上用发布版本号），服务器上的 App 更新时在菜单中提示「更新 Hearth」，用户确认后下载、校验并替换旧 App，再自动打开新版本。

要提供 Mac 菜单栏小程序（`hearth app install`），在 Mac 上构建，把 zip 放到二进制文件旁边；服务器下次重启时生效：

```bash
desktop/macos/scripts/build-app.sh /tmp/hearth-app <版本号>    # 需要 Swift 5.9 及以上（Xcode 或 Command Line Tools）
cp /tmp/hearth-app/hearth-menubar-darwin.zip $D/dist/
```

发布的 Release 里已经带这个 zip（`hearth-menubar-darwin.zip` 和 `.sha256`，由发布流程在 Mac 上构建，比二进制晚几分钟），`scripts/deploy-server.sh` 会把它和二进制一起放进 `dist/`；还没有时稍后重新运行脚本即可。GitHub 上的 `macos-app` workflow 对每次改动也会构建同一个 zip（artifact 名为 `hearth-menubar`）。小程序是 ad hoc 签名；`hearth app install` 会去掉下载隔离标记，Gatekeeper 不会拦。

## SSH 中转

在私网容器里、防火墙后面、别人连不进去的机器，也能通过服务器接受你其他机器的 SSH（见[使用指南](usage.md#机器之间的-ssh)）。每台机器的 daemon 保持一条出站 WebSocket（`/v1/relay/agent`，每 25 秒 ping 一次）；别的机器要连它时（`/v1/relay/connect`），服务器把这个请求和 daemon 新开的第二条 WebSocket（`/v1/relay/accept`）接起来。`/v1/relay/status` 列出该用户当前连着的机器。SSH 会话在隧道里面，服务器转发的只是密文。服务器上不需要配置；需要知道的几点：

- 服务器前面的反向代理或负载均衡必须放行 `/v1/relay/*` 的 WebSocket 升级，空闲超时要比 25 秒的 ping 间隔长。
- 中转状态只在一个服务进程的内存里。多实例时，同一个账号的机器和客户端必须连到同一个实例，否则会提示机器没有连上中转。
- 每个账号同时最多 64 条中转连接，流量用的是服务器的带宽；大量数据用 `hearth cp` 或 `hearth transfer`。
- 被移除或吊销的设备在约 25 秒内断开。

## 性能

服务端以检索、library 轮询和中转低延迟优先：library 同步支持 304 缓存验证，团队 skill 搜索在内存中用倒排 BM25 索引处理。多实例下各实例缓存有界：撤销的 token 30 秒内在其他实例失效，团队发布的内容 2 秒内可被检索，GC 同一时间只在一个实例运行。基准数据见 [技术参考](../en/reference.md#server-performance)。

## 安全

- 默认邀请制；服务器只保存邀请码的 SHA-256。
- 所有设备、library、凭证与中转接口都需要 token，登录接口按 IP 限流；token 30 天未使用失效。
- 新设备用主密码登录即可解密全部凭证（不需要旧设备审批）。请使用强密码。尚未支持 MFA 和邮箱验证。
- 管理员能看到账号邮箱、用量和元数据大小，看不到凭证内容；library 以明文保存（仅本人可见，团队发布内容团队可见），上传前客户端会扫描并阻止疑似凭证。

## 管理员协助重置密码

用户可以在仍记得主密码时开启管理员恢复。之后即使旧设备全部离线、主密码和 Recovery Key 都丢失，仍能用新密码读回原来的备份。先升级服务端和客户端。

1. 管理员在独立的受保护目录中执行 `hearth server admin recovery-keygen /secure/operator.key`，将终端打印的**公钥**提供给用户。私钥单独保管，与数据库和服务端备份分开。
2. 用户通过可信渠道核对公钥，在已登录的设备上执行 `hearth recovery-key delegate --to <公钥>`，输入当前主密码。这会授权同时持有管理员私钥和恢复密文的人解锁本账号的备份。执行 `hearth recovery-key delegate --disable` 可撤销当前授权和待用重置码。
3. 用户申请重置时，管理员通过可信渠道核实本人，再执行 `hearth server admin reset-password <邮箱> --data <服务端数据目录> --key-file /secure/operator.key`，将重置码私下交付。有效期 30 分钟，每次重发会替换上一个码。兑换中断后也可重发。
4. 接收人在**任意机器**上执行 `hearth recover --reset-code --server <服务地址> --email <目标账号邮箱>`，按提示输入重置码和新密码。知道目标邮箱、持有有效码的人就能兑换。账号保留原来的备份、凭证、团队角色、设备登录和 Recovery Key。要在新机登录，另行执行 `hearth login`。

管理员只能为提前授权的账号签发重置码。未开启的账号仍可用 Recovery Key 找回。如果两者已经丢失，请保留还处于登录状态的旧设备。服务端备份会保存加密的恢复授权，临时重置码除外。

## 如流扫码登录

完整的协议、数据模型、生命周期和验收项见[如流扫码鉴权设计](aigate-auth-design.md)。

场内只需在 EAC 自助注册应用（测试环境 `https://eacbeta.baidu-int.com` 免审批即开；线上 `https://eac.baidu-int.com/app/manage`）并开启「登录认证服务 → SSO 内网统一登录认证服务」，即可直连使用 OAuth2.0 / OIDC 完成如流扫码或单点登录，**无需接入 ApiGo 网关，客户端也无需安装 `aigate-cli`**：

```sh
# 客户端无需配置任何环境变量，直接扫码/SSO 登录
hearth login --aigate --server https://<Hearth服务器>
# 新机器初始化
hearth setup --aigate --server https://<Hearth服务器>
```

终端会打印授权链接并在本机图形环境下自动打开默认浏览器（远程 SSH 终端可直接点击链接在本地浏览器完成扫码；设置 `HEARTH_NO_BROWSER=1` 可禁止自动打开浏览器）。macOS App 的「如流扫码登录」在终端打开同一流程。使用主密码入口或 `--aigate=false` 可选择原主密码登录。

**服务端配置与接入约定**

1. 在 Hearth 服务端配置 EAC 应用凭证：`HEARTH_AIGATE_APP_KEY` 和 `HEARTH_AIGATE_SECRET_KEY`，按需设置 `HEARTH_AIGATE_ENV=PROD|BETA`（默认 `PROD` 对应 `https://uuap.baidu.com`，`BETA` 对应 `https://itebeta.baidu.com`，亦可用 `HEARTH_AIGATE_UUAP_URL` 显式覆盖）。推荐将这些 `HEARTH_AIGATE_*` 键值写入服务端数据目录的 `<data>/aigate.env`（权限 `0600`，支持 `#` 注释、可选 `export ` 前缀与单双引号包裹），服务端启动时会自动加载且仅在进程环境变量未设置时生效（进程环境变量优先级高于文件）；这样既不会让密钥出现在 `ps -ef` 命令行中，也能保证在任意终端执行 `hearth server restart --data <目录>` 时不丢失扫码登录配置。
2. 回调地址由 `HEARTH_AIGATE_REDIRECT_URL` 控制：留空（默认）时自动推导 `<--public-url 或请求 Host>/v1/auth/aigate/callback`（适用于 EAC 应用配置了服务端域名或 IP）；若主端口使用客户端已 pin 的自签名证书并开启了 `--bootstrap-addr` 明文 HTTP 端口，该 HTTP 端口也会同步挂载 `GET /v1/auth/aigate/callback`（仅接收一次性 `code`/`state` 并返回静态结果页，不下发任何会话或密钥，`/start`、`/poll`、`/session` 仍走主 HTTPS 端口），可将 `HEARTH_AIGATE_REDIRECT_URL` 指向 `http://<域名>:<bootstrap端口>/v1/auth/aigate/callback` 以避免浏览器自签证书拦截且无需重签主证书；若 EAC 回调仅允许 `localhost`，设为 `HEARTH_AIGATE_REDIRECT_URL=loopback` 即可自动启用客户端本地回环回调中继（`client_secret` 仍仅保存在服务端）；也可指定其他完整固定回调 URL。
3. 身份 vault 包装根密钥与 EAC `secretKey` 独立：可选配置 `HEARTH_AIGATE_VAULT_KEY`（至少 32 字节），未配置时服务端自动在 `server_kv` 表中持久化 `aigate_vault_key`，轮换 EAC `secretKey` 不会影响存量用户解包 vault。无企业邮箱的特殊/外包账号默认返回 `403`，如需回退为 `<username>@<domain>` 可配置 `HEARTH_AIGATE_EMAIL_DOMAIN`。
4. 认证完成后服务端写入 5 分钟有效的一次性 grant，客户端向 `POST /v1/auth/aigate/session` 提交原始随机 `verifier` 兑换会话与加密 vault key。可信个人身份首次扫码时自动创建 Hearth 账号，因此可以关闭普通注册入口（`--registration closed`）；普通密码注册与一次性安装凭证仍按原流程工作。如需兼容既有 ApiGo + `aigate-cli` 通道，在客户端额外设置 `HEARTH_AIGATE_PATH` 即可。
