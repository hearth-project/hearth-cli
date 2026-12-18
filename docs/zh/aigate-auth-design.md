# Hearth 如流扫码鉴权设计

## 1. 目标

Hearth 接入场内 `aigate-cli`，让用户通过如流扫码完成个人身份认证。首次可信扫码自动创建 Hearth 账号和本地 vault，用户不需要先走普通注册页面或邀请码流程。

后续登录支持以下场景

- 已登录设备扫码续期设备 token
- 新设备直接扫码解锁已经绑定的场内身份 vault
- 新设备使用一次性安装凭证导入已有 vault
- 需要时回退到已有 Hearth 主密码解锁

普通密码注册和登录仍然保留，服务端可以继续使用 `open`、`invite`、`approval` 或 `closed` 注册策略。

## 2. 组件和边界

```mermaid
sequenceDiagram
    participant C as Hearth CLI 或 macOS App
    participant A as aigate-cli
    participant G as 场内个人身份网关
    participant H as Hearth 服务端

    C->>A: login -f --qrcode
    A-->>C: 如流扫码并完成身份确认
    C->>A: user -p email
    C->>A: request POST /open-plat/... challenge
    A->>G: 携带平台个人身份的请求
    G->>H: POST /v1/auth/aigate/attest
    H-->>G: 一次性授权 grant
    G-->>A: 成功
    C->>H: POST /v1/auth/aigate/session
    H-->>C: Hearth token 和加密 vault key
```

`aigate-cli` 负责如流登录和调用已发布的开放平台路径。它不直接访问 Hearth 数据库，也不向 Hearth 提供可伪造的身份头。

场内网关负责校验扫码者身份，并覆盖转发到 Hearth 的受信请求头。Hearth 只信任配置的网关密钥和网关生成的个人身份字段。

Hearth 客户端负责生成随机 challenge、bootstrap key 和设备登录请求。bootstrap key 只用于本次会话返回 vault key 的加密包装。

## 3. 配置

服务端配置网关和 Hearth 之间的共享密钥

```sh
export HEARTH_AIGATE_GATEWAY_KEY='<至少 32 个字符的随机值>'
```

客户端配置平台发布的个人身份 POST 路径

```sh
export HEARTH_AIGATE_PATH='/open-plat/<实际路径>'
```

服务端实例必须使用相同的 `HEARTH_AIGATE_GATEWAY_KEY`。这个密钥同时用于验证网关请求和生成场内身份 vault 包装的稳定派生密钥，因此轮换密钥前需要安排账号迁移方案。

macOS App 不保存密码，也不实现扫码控件。App 打开终端执行 `hearth login --aigate`，终端继承 `aigate-cli` 和 `HEARTH_AIGATE_PATH` 的配置。

## 4. 网关协议

### 4.1 身份授权

网关向 Hearth 发起

```http
POST /v1/auth/aigate/attest
Authorization: Bearer <HEARTH_AIGATE_GATEWAY_KEY>
X-Hearth-Identity-Type: PERSONAL
X-Hearth-Subject: <稳定且唯一的个人标识>
X-Hearth-Email: <已验证的场内邮箱>
Content-Type: application/json
```

```json
{"challenge":"<64 位十六进制 SHA-256 摘要>"}
```

Hearth 校验网关密钥、身份类型、邮箱、subject 和 challenge 格式，写入五分钟有效的一次性 grant。成功响应只返回邮箱

```json
{"email":"user@example.org"}
```

网关必须丢弃调用者自带的同名身份头，并使用平台认证结果覆盖这些字段。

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

端到端测试位于 [cmd/hearth/aigate_test.go](../../cmd/hearth/aigate_test.go)。测试使用本地模拟 `/open-plat/test/login` 网关，Hearth 服务端、SQLite、HTTP、加密、CLI 子进程和 vault 均使用真实实现。

覆盖场景

- 关闭普通注册后首次扫码自动创建账号
- 新空目录直接扫码解锁身份 vault
- 同设备扫码续期
- 一次性安装凭证创建新设备并完成 vault round trip
- grant 重放失败
- grant 过期失败
- subject 变化失败
- 安装凭证重用失败
- 非受信网关失败

本地测试命令

```sh
go test ./cmd/hearth -run '^TestAIGateQRLogin$' -count=1 -v
swift build --package-path desktop/macos
```

当前联调使用模拟网关，因为平台还没有提供 Hearth 专用的真实 `/open-plat/...` 发布路径。接入真实网关时，只需要替换 `HEARTH_AIGATE_PATH` 和网关转发配置。

## 10. 当前产品决策

首次扫码创建的账号没有用户输入的主密码，默认依赖场内身份扫码或一次性安装凭证完成后续设备接入。普通密码账号仍按原流程工作。若产品需要让身份账号同时具备独立主密码和 Recovery Key，需要另行增加“首次扫码后设置主密码”的客户端流程。
