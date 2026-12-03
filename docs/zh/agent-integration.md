# Agent 接入规范（Agent Integration）

[English](../en/agent-integration.md) · [返回 README](../../README.md)

本文档定义 Hearth 如何接入一个 Coding Agent。核心目标是：**一份中心化 Skills / Agents 库和一套 `hearth mcp` 服务同时驱动所有 Agent；每个 Agent 的目录布局与 MCP 配置格式被收敛到清晰的目标层。**

代码位置：

| 层 | 路径 | 职责 |
|---|---|---|
| Agent 注册表 | `internal/client/agents.go` | 支持列表（`SupportedAgents`）、默认启用列表（`codex, claude, agy`）、目录覆盖与安装检测 |
| Skills / Agents 渲染 | `internal/library/library.go` | 各 Agent 的根目录解析（如 `AGYRoot()`）、skills 软链接目标、agents 与指令渲染 |
| MCP 配置同步 | `internal/mcpcfg/mcpcfg.go`、`cmd/hearth/mcp.go` | 为各 Agent 注册 `hearth` MCP 服务及同步共享 MCP 服务器 |
| Skill 安装与检查 | `cmd/hearth/onboard.go`、`cmd/hearth/agents.go` | 安装内置 `hearth` skill、检测 MCP 注册状态、`hearth agents pull` |

## 1. 接入一个新 Agent 需要实现什么

新增一个 Agent 时的最小改动：

1. **`internal/library/library.go`**：
   - 增加根目录解析函数（支持环境变量覆盖，例如 `AGY_HOME` > `ANTIGRAVITY_HOME` > `~/.gemini/antigravity`）。
   - 定义 `library.Target`（skills 软链接目录、可选 agents 目录与格式、可选指令文件），并按需加入 `DefaultTargets()`。
2. **`internal/client/agents.go`**：
   - 将新 Agent 加入 `SupportedAgents`（以及按需加入 `DefaultEnabledAgents`），并在 `AgentInstalledHere` / 目录映射里补齐检测逻辑。
3. **`internal/mcpcfg/mcpcfg.go` 与 `cmd/hearth/mcp.go`**：
   - 实现读写该 Agent MCP 配置文件的逻辑（保留用户已有其他 MCP 服务器，仅维护 `hearth` 或受管条目），并把项目级 skills 目录（如 `.agent/skills`）加入 `hearth mcp` 搜索源。
4. **`cmd/hearth/onboard.go`**：
   - 在 `mcpRegistered`、label 映射与 `install-skill` 路径中纳入新 Agent。
5. **测试与文档**：
   - 为技能渲染、MCP 注册（含保留已有条目）、项目目录搜索补充单元测试，并更新本能力矩阵。

## 2. 安全原则（防封号）

- **严禁自动采集或跨机同步订阅 OAuth 登录凭证**：例如 `~/.codex/auth.json`、`~/.claude/.credentials.json` 或同类订阅登录态。每台机器应由用户独立登录该 Agent CLI，Hearth 只同步 skills、agents、非敏感配置、MCP 配置和用户显式管理的工具/skill 凭证。
- **不覆盖用户自建条目**：内置 `hearth` skill 带有受管标记，更新时只覆盖受管副本；MCP 注册只更新 `hearth` 条目，不删除其他 MCP 服务器。

## 3. 当前能力矩阵

| Agent | 默认启用 | 根目录 / 环境变量 | Skills 软链接 | Agents & 指令渲染 | `hearth` MCP 自动注册 | 项目级 Skills 目录 |
|---|---|---|---|---|---|---|
| Codex | 是 | `CODEX_HOME` / `~/.codex` | `~/.codex/skills/<name>` | `agents/*.toml` + `AGENTS.md` | `codex mcp add` | `.codex/skills`, `.agents/skills` |
| Claude Code | 是 | `CLAUDE_CONFIG_DIR` / `~/.claude` | `~/.claude/skills/<name>` | `agents/*.md` + `CLAUDE.md` | `claude mcp add --scope user` | `.claude/skills` |
| AGY (Antigravity) | 是 | `AGY_HOME` / `ANTIGRAVITY_HOME` / `~/.gemini/antigravity` | `<root>/skills/<name>` | — | `<root>/mcp_config.json` | `.agent/skills` |
| Comate | 否（可选启用） | `~/.comate` | `~/.comate/skills/<name>` | — | 通过 `hearth mcp-config` | — |

## 4. 常用命令

```bash
hearth agents list                        # 查看支持与已启用的 agent
hearth agents enable|disable <agent>      # 启用或禁用（codex / claude / agy / comate）
hearth agents pull <agent>                # 在本机渲染该 agent 的 skills 并注册 hearth MCP
hearth lib mcp-install                    # 为本机所有已启用的 agent 注册 hearth MCP
hearth onboard install-skill              # 为本机 agent 安装或刷新内置 hearth skill
```
