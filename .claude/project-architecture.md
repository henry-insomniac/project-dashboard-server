# 项目架构

## 项目定位

`project-dashboard-server`：看板项目服务端

本文件用于记录项目边界、目录职责、关键架构决策和后续扩展原则。内容应以项目真实结构为准，避免只保留通用模板。

## 当前目录结构

```text
.
├── AGENTS.md
├── Dockerfile
├── go.mod
├── cmd/
│   └── api/
│       └── main.go
├── internal/
│   └── app/
│       ├── app.go
│       └── app_test.go
└── .claude/
    ├── README.md
    ├── project-architecture.md
    ├── skill-authoring.md
    ├── bug-fix-log.md
    ├── git-collaboration.md
    └── tech-stack.md
```

## 目录职责

### `AGENTS.md`

Agent 入口文件。用于说明项目目标、协作原则和关键文档索引。任何 Agent 开始工作前都应先阅读该文件。

### `.claude/`

项目长期上下文目录。这里保存架构、规范、协作流程和故障记录，避免重要信息散落在对话或临时笔记中。

### `cmd/api/`

HTTP 服务入口。读取 `ADDR`，并通过 `NewServerFromEnvironment()` 构造服务。

### `internal/app/`

项目看板领域核心模块。当前包含项目、看板、列、卡片的 HTTP API，支持内存存储和 PostgreSQL 存储。

PostgreSQL 表使用 `project_dashboard_` 前缀，避免和共享数据库中的通用表名冲突：

- `project_dashboard_workspaces`
- `project_dashboard_projects`
- `project_dashboard_boards`
- `project_dashboard_columns`
- `project_dashboard_cards`

认证边界：

- `NewServer()`：用于轻量测试和本地内存模式，接受测试 token。
- `NewServerWithDatabaseURL(databaseURL)`：启用 PostgreSQL 存储，持久化项目、看板、列、卡片和移动状态。
- `NewServerWithAuthConfig(config)`：启用严格 JWT 校验，使用 JWKS 验证 RS256 签名，并校验 `iss`、`aud`、`exp`、`sub`。
- `NewServerFromEnvironment()`：生产入口。存在 `DATABASE_URL` 时启用 PostgreSQL；存在 `AUTH_JWKS_URL` 时启用严格 JWT 校验。

### `.agents/skills/`

可选的项目级 Agent Skills 目录。只有在项目明确需要可复用 Agent 工作流时才创建。新增 skill 时，应同步说明触发条件、输入输出、验证方式和安全边界。

## 架构原则

- 让目录结构表达职责边界。
- 优先遵循项目已有模式，不为了新功能随意引入新风格。
- 共享逻辑需要有清晰调用边界和验证方式。
- 外部服务、账号、密钥、网络访问和数据写入必须明确安全边界。
- 项目级 skills 应保持触发条件明确，避免把泛用提示词或个人偏好写成长期能力。
- 架构变更必须同步更新本文件。

## 架构变更记录

| 日期 | 变更 | 原因 | 验证 |
| --- | --- | --- | --- |
| 2026-06-17 | 初始化 Agent 项目文档 | 建立项目长期上下文和协作基线 | 已创建 `AGENTS.md` 与 `.claude` 文档 |
| 2026-06-17 | 增加 JWKS-backed JWT 校验 | 业务 API 不应接受伪造 JWT，只信任 auth-service 签发的 RS256 token | `go test ./...`、`docker build -t project-dashboard-server-tdd-check ./project-dashboard-server`、线上伪造 token 401 / 真实 token 201 |
| 2026-06-17 | 增加 PostgreSQL-backed project store | 项目、看板、卡片和移动状态需要在服务重启后保留 | `TEST_DATABASE_URL=... go test ./...`、`docker build -t project-dashboard-server-tdd-check ./project-dashboard-server` |
