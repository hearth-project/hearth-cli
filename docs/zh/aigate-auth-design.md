# Hearth 如流扫码鉴权设计

## 1. 目标

Hearth 支持直连厂内 EAC「登录认证服务」（OAuth2.0 / OIDC，无需 ApiGo 网关和 `aigate-cli`），让用户通过浏览器如流扫码或单点登录完成个人身份认证；同时也兼容 ApiGo `Skill身份鉴权` + `aigate-cli` 模式。首次可信登录自动创建 Hearth 账号和本地 vault，用户不需要先走普通注册页面或邀请码流程。

后续登录支持以下场景

- 已登录设备扫码续期设备 token
- 新设备直接扫码解锁已经绑定的场内身份 vault
- 新设备使用一次性安装凭证导入已有 vault
- 需要时回退到已有 Hearth 主密码解锁

普通密码注册和登录仍然保留，服务端可以继续使用 `open`、`invite`、`approval` 或 `closed` 注册策略。

## 2. 组件和边界

### 2.1 默认模式：EAC OAuth2.0 / OIDC 直连（推荐，零客户端依赖）

```mermaid
sequenceDiagram
    participant C as Hearth CLI 或 macOS App
    participant B as 浏览器（如流扫码/SSO）
    participant E as EAC OAuth2.0 (uuap/itebeta)
    participant H as Hearth 服务端

    C->>H: POST /v1/auth/aigate/start (challenge)
    H-->>C: state + authorize_url（或 need_loopback:true）
    C->>B: 打印并打开 authorize_url
    B->>E: GET /oauth2.0/authorize（如流扫码完成认证）
    E-->>B: 302 redirect_uri?code=...&state=...
    alt 服务端直接回调（默认 / 固定回调域名）
        B->>H: GET /v1/auth/aigate/callback?code=...&state=...
        H->>E: POST /oauth2.0/token + GET /oauth2.0/userinfo
        E-->>H: username + email
        H-->>B: 中文成功 HTML 页面（写入一次性 grant）
        C->>H: POST /v1/auth/aigate/poll (state, challenge)
        H-->>C: status:ready + email
    else loopback 本地回环中继（HEARTH_AIGATE_REDIRECT_URL=loopback）
        B->>C: GET http://localhost:<port>/callback?code=...&state=...
        C->>H: POST /v1/auth/aigate/callback (state, code)
        H->>E: POST /oauth2.0/token + GET /oauth2.0/userinfo
        E-->>H: username + email
        H-->>C: {"email": "..."}（写入一次性 grant）
    end
    C->>H: POST /v1/auth/aigate/session (verifier, bootstrap_key)
    H-->>C: Hearth token 和加密 vault key
```

### 2.2 兼容模式：ApiGo + `aigate-cli`（仅当客户端设置 `HEARTH_AIGATE_PATH` 时启用）

```mermaid
sequenceDiagram
    participant C as Hearth CLI 或 macOS App
    participant A as aigate-cli
    participant G as ApiGo (Skill身份鉴权)
    participant U as UUAP (/session/validate)
    participant H as Hearth 服务端

    C->>A: login -f --qrcode [-a] [-e BETA|PROD]
    A-->>C: 如流扫码并完成身份确认
    C->>A: request -m POST -p <ApiGo路由> [-e BETA|PROD] challenge
    A->>G: 携带用户身份的请求
    G->>H: POST /v1/auth/aigate/attest (Authorization: HS256 JWT)
    H->>U: POST /session/validate (pToken, sToken, appKey, sign)
    U-->>H: {code:200, result:{username, name, email}}
    H-->>G: 写入一次性 grant，返回 {"email": "..."}
    G-->>A: 成功并返回响应体
    C->>H: POST /v1/auth/aigate/session (verifier, bootstrap_key)
    H-->>C: Hearth token 和加密 vault key
```

Hearth 客户端生成随机 `verifier` 和一次性 `bootstrap_key`，全程只将 `challenge = SHA256(verifier)` 经过认证链路，EAC `secretKey` 绝不离开 Hearth 服务端。

## 3. 配置

### 3.1 自助开通（仅需 EAC，无需 ApiGo）

1. 在 EAC 注册应用（测试环境 `https://eacbeta.baidu-int.com` 免审批即开；线上 `https://eac.baidu-int.com/app/manage`），获取 `appKey` 和 `secretKey`，并开启「登录认证服务 → SSO 内网统一登录认证服务」。
2. 在 EAC 应用回调域名白名单中填写 Hearth 服务端域名/IP（对应直接回调 `<server>/v1/auth/aigate/callback`），或若仅允许 `localhost` 则在服务端配置 `HEARTH_AIGATE_REDIRECT_URL=loopback` 自动启用本地回环中继。
3. *(可选)* 若仍需兼容 `aigate-cli` + ApiGo 通道，可在 ApiGo 自助发布 `Skill身份鉴权` 路由指向 `/v1/auth/aigate/attest`。

### 3.2 服务端环境变量与 `<data>/aigate.env`

可将以下配置写入服务端数据目录的 `<data>/aigate.env`（权限 `0600`，支持 `#` 注释、可选 `export ` 前缀和单双引号包裹），服务端启动时自动加载且进程环境变量优先级高于文件。这样密钥不会出现在 `ps -ef` 中，任意终端执行 `hearth server restart --data <目录>` 也不会丢失扫码登录配置。

```sh
export HEARTH_AIGATE_APP_KEY='<EAC appKey>'
export HEARTH_AIGATE_SECRET_KEY='<EAC secretKey>'
# 可选：PROD（默认，https://uuap.baidu.com）或 BETA（https://itebeta.baidu.com）
export HEARTH_AIGATE_ENV='PROD'
# 可选：显式覆盖 EAC/UUAP 基础地址（如 https://uauth.baidu.com 或带 /session/validate 的地址）
# export HEARTH_AIGATE_UUAP_URL='https://itebeta.baidu.com'
# 可选：回调模式。留空=自动推导 <publicURL或请求Host>/v1/auth/aigate/callback；
#       loopback（或 http://localhost / http://127.0.0.1）=客户端本地回环中继；
#       完整 URL=固定回调地址（若主端口使用客户端已 pin 的自签证书，也可指向 --bootstrap-addr 的 http://<域名>:<端口>/v1/auth/aigate/callback）
# export HEARTH_AIGATE_REDIRECT_URL='loopback'
# 可选：独立的身份 vault 根密钥（>=32 字节）；未配置时自动在数据库 server_kv 中生成持久化 32 字节密钥，与 EAC secretKey 解耦
# export HEARTH_AIGATE_VAULT_KEY='<至少 32 个字符的随机值>'
# 可选：无 email 的特殊/外包账号回退域名（合成 <username>@<domain>）；留空则拒绝无邮箱账号并返回 403
# export HEARTH_AIGATE_EMAIL_DOMAIN='uuap.local'
```

身份 vault 包装根密钥与 EAC `secretKey` 彻底解耦：未设置 `HEARTH_AIGATE_VAULT_KEY` 时，服务端在 `server_kv` 表中持久化 `aigate_vault_key`（多实例共享数据库天然一致），因此轮换 EAC `secretKey` 不会影响存量用户的 `enc_vault_key_identity` 解包。

兼容旧静态网关单测/私有代理模式时，也可单独配置 `HEARTH_AIGATE_GATEWAY_KEY`（>= 32 字节），但不可与 `HEARTH_AIGATE_APP_KEY`/`HEARTH_AIGATE_SECRET_KEY` 同时配置。

### 3.3 客户端环境变量

默认 **EAC 直连模式不需要任何环境变量，也不需要安装 `aigate-cli`**：

```sh
hearth login --aigate --server https://<Hearth服务器>
hearth setup --aigate --server https://<Hearth服务器>
# 可选：禁用自动打开浏览器（仅打印链接）
# export HEARTH_NO_BROWSER=1
```

仅在使用可选的 ApiGo + `aigate-cli` 兼容模式时才需要设置 `HEARTH_AIGATE_PATH`（以及可选 `HEARTH_AIGATE_ENV=BETA|PROD`、`HEARTH_AIGATE_DUAL_TICKET=1`）。

macOS App 不保存密码，也不实现扫码控件。App 点击「如流扫码登录」在终端执行 `hearth login --aigate`，未配置 `HEARTH_AIGATE_PATH` 时直接拉起默认浏览器完成 EAC 如流扫码。

## 4. 认证协议

### 4.1 EAC OAuth2.0 / OIDC 直连端点（默认）

1. **`POST /v1/auth/aigate/start`**：提交 `{"challenge":"<64-hex>","loopback_redirect_uri":"<可选>"}`。若服务端为 `loopback` 模式且未传 `loopback_redirect_uri`，返回 `{"need_loopback":true}`；否则生成 32 位 hex `state`（5 分钟 TTL，内存上限保护）并返回 `{"state":"...","authorize_url":"<base>/oauth2.0/authorize?...","expires_in":300}`。
2. **`GET /v1/auth/aigate/callback`**（浏览器直接回调，返回中文 HTML）与 **`POST /v1/auth/aigate/callback`**（客户端 loopback 中继，返回 `{"email":"..."}`）：原子消费 `state`，服务端以 `client_id` + `client_secret` POST `<base>/oauth2.0/token` 换取 `access_token`/`username`，再以 Bearer `access_token` GET `<base>/oauth2.0/userinfo` 获取 `sub`/`email`，写入 5 分钟一次性 `aigate_grants`。
3. **`POST /v1/auth/aigate/poll`**：提交 `{"state":"...","challenge":"..."}`（双向绑定校验防窥探），返回 `{"status":"pending"}` 或 `{"status":"ready","email":"..."}`（失败返回 403 并立即清理挂起状态）。

### 4.2 ApiGo Skill 身份鉴权 + UUAP `/session/validate`（兼容模式）

ApiGo 验权后向 Hearth `POST /v1/auth/aigate/attest` 携带以 EAC `secretKey` 签发的 HS256 JWT（`Authorization` 头兼容裸 JWT 与 `Bearer <jwt>`），服务端验签后调用 UUAP `/session/validate` 置换 `username`/`email` 并写入 `aigate_grants`，返回 `{"email":"..."}`。

### 4.2 Hearth 会话

客户端向 Hearth 发起

```http
POST /v1/auth/aigate/session
Content-Type: application/json
```

首次扫码请求包含

```json
{
  "verifier":"<64 位十六进制随机值>",
  "device_name":"my-machine",
  "email":"user@example.org",
  "bootstrap_key":"<32 字节随机值>"
}
```

请求中的 `verifier` 对应网关收到的 challenge。服务端重新计算并消费 grant，确保扫码授权只使用一次。

已有本地会话时，客户端附带

```http
Authorization: Bearer <当前设备 token>
```

新设备也可以提交一次性安装凭证字段 `install_id` 和 `install_auth`。主密码回退时提交 `auth_key`，服务端返回使用主密码 KEK 包装的 vault key。

成功响应使用 Hearth 标准登录响应，包含 `token`、`device_id`、`expires_at` 和加密的 `enc_vault_key`。所有响应禁止缓存。

## 5. 账号和 vault 生命周期

### 首次扫码

1. 网关验证个人身份并写入 grant。
2. Hearth 根据邮箱查询账号。
3. 账号不存在时，服务端在同一事务中创建 active 用户、随机 vault key 和设备。
4. vault key 使用稳定的场内身份派生密钥存储在 `users.enc_vault_key_identity`。
5. 服务端使用本次 bootstrap key 重新包装 vault key 返回客户端。
6. 客户端解包后保存本地 vault、设备配置和 token。
7. 服务端写入 `aigate_accounts`，绑定 Hearth 用户和稳定 subject。

普通注册策略不参与这条路径，因此 `registration=closed` 仍允许可信个人身份首次扫码建号。

### 已有设备续期

客户端使用本地完整设备 token 和新扫码 grant。服务端校验设备、用户和 subject，更新 token 过期时间。客户端继续使用本地 vault key，不接收新的 vault 数据。

### 新设备直接扫码

已绑定的 subject 可以解开服务端保存的身份包装，再使用新设备的 bootstrap key 重新包装返回。客户端无需输入主密码，也无需安装凭证。

### 一次性安装

已有设备生成一次性安装命令。新设备通过 `hearth setup --aigate --token ...` 提交安装凭证，服务端原子删除凭证并返回安装包装。安装凭证只能成功兑换一次。

### 身份绑定变化

一个 Hearth 用户只能绑定一个稳定 subject。邮箱相同但 subject 变化时，会在 vault 重新包装前返回 `403`，不会创建新设备，也不会覆盖已有绑定。

## 6. 持久化数据

服务端新增两张表

- `aigate_grants` 保存短期 challenge、subject、邮箱和过期时间。grant 不参与备份迁移，过期记录会清理。
- `aigate_accounts` 保存 Hearth 用户到稳定 subject 的唯一绑定。

现有 `users` 表的身份字段用于保存身份包装和绑定校验材料。密码注册用户没有身份包装时，首次绑定仍需要主密码或安装凭证完成 vault 解锁。

## 7. 安全约束

- 网关密钥只配置在 Hearth 服务端和受信网关后端，不进入客户端或 Skill。
- challenge 只传摘要，原始 verifier 只在客户端和 Hearth 会话接口之间传输。
- grant 有效期五分钟并且成功兑换后立即删除。
- subject 使用唯一约束，防止同一个场内身份绑定多个 Hearth 账号。
- session 事务同时处理账号创建、grant 消费、安装凭证消费、身份绑定和设备签发。
- 失败请求回滚数据库事务，安装凭证和 grant 可以按设计重试，已消费成功的授权不能重放。
- HTTPS 是生产环境要求。网关到 Hearth 的请求必须覆盖并保护受信身份头。

## 8. 客户端入口

命令行入口

```sh
hearth login --aigate --server https://hearth.example.com
hearth setup --aigate --server https://hearth.example.com
hearth setup --aigate --token '<一次性安装命令中的 token>'
```

设置 `HEARTH_AIGATE_PATH` 后，`login` 和交互式 `setup` 默认启用 AIGate。可以使用 `--aigate=false` 强制使用原主密码流程。

macOS App 在登录过期页面提供两个入口

- 如流扫码登录，打开 `hearth login --aigate`
- 主密码登录，打开 `hearth login --aigate=false`

## 9. 测试和验收

端到端测试位于 [cmd/hearth/aigate_test.go](../../cmd/hearth/aigate_test.go)，包含：

- `TestAIGateEACDirectOAuth2`：EAC OAuth2.0 / OIDC 直连模式（服务端直接回调 + `loopback` 本地回环中继、state 校验与防重放、`access_denied` 错误快速返回、无邮箱回退/拒绝、双设备 E2EE vault 解锁）
- `TestAIGateApiGoUUAP`：ApiGo HS256 JWT + 模拟 UUAP `/session/validate` 字典序 `sign` 校验兼容测试
- `TestAIGateQRLogin`：旧静态密钥网关兼容测试

本地测试命令

```sh
go test ./cmd/hearth -run 'TestAIGate' -count=1 -v
swift build --package-path desktop/macos
```

测试环境联调只需在 `https://eacbeta.baidu-int.com` 免审批创建应用，服务端配置 `HEARTH_AIGATE_ENV=BETA`、`HEARTH_AIGATE_APP_KEY`、`HEARTH_AIGATE_SECRET_KEY`（按 EAC 白名单选择默认直连回调或 `HEARTH_AIGATE_REDIRECT_URL=loopback`），客户端直接运行 `hearth login --aigate --server ...` 即可完成真实如流扫码闭环。

## 10. 当前产品决策

首次扫码创建的账号没有用户输入的主密码，默认依赖场内身份扫码或一次性安装凭证完成后续设备接入。普通密码账号仍按原流程工作。若产品需要让身份账号同时具备独立主密码和 Recovery Key，需要另行增加“首次扫码后设置主密码”的客户端流程。
