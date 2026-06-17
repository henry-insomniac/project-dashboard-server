# 项目看板服务端技术方案

## 技术选型结论

服务端建议采用：

```text
Language: Go
Database: PostgreSQL
Cache / Session: Redis 预留，第一版不作为项目看板核心依赖
Deployment: GitHub Actions + Docker Compose + VPS
Domain: https://project.yi-flow.com
```

前端仓库使用 React + Vite，详见 UI 项目的 `.claude/project-technical-plan.md`。

## 当前约束

当前服务端仓库还没有业务代码，只有项目文档与基础仓库结构。本方案用于指导后续从 0 初始化 Go 服务。

部署目标服务器：

```text
Host: 66.42.48.87
Domain: project.yi-flow.com
```

安全约束：

- 不把服务器密码、数据库密码、JWT 密钥、SSH 私钥写入仓库。
- 部署凭据必须放在 GitHub Secrets 或服务器本地 `.env`。
- 建议使用 SSH key + 专用 `deploy` 用户部署，不建议长期使用 root 密码部署。
- 当前 root 密码应在初始化 SSH key 后轮换或禁用密码登录。

## 总体架构

```text
Browser
  -> https://project.yi-flow.com
  -> Caddy / Nginx
      -> Frontend Static Files
      -> /api/* 转发到 Go Project API
  -> Go Project API
      -> PostgreSQL

Future:
  -> Auth Service / Gateway
      -> JWT / JWKS / Session / Applications
      -> PostgreSQL
      -> Redis
```

## 服务端职责边界

项目看板服务只负责业务数据：

- workspace
- project
- board
- column
- card
- checklist
- comment
- label
- activity
- member mapping

项目看板服务不负责：

- 密码存储。
- 登录 session。
- 找回密码。
- 第三方登录。
- 多应用账号中心。

这些应由统一认证服务承担。

## 统一用户系统建议

用户提出希望用户系统做成类似网关的统一服务，后续所有应用共用。建议方向正确，但第一版不要做成复杂 API Gateway，而是先做小而清晰的 Auth Service。

推荐独立服务：

```text
auth.yi-flow.com
```

或后续升级为：

```text
gateway.yi-flow.com
```

第一版建议定位：

```text
Yi Flow Auth Service
统一认证、账号、应用 token 签发服务
```

### 推荐认证流程

```text
1. 用户访问 project.yi-flow.com
2. 前端发现未登录
3. 跳转 auth.yi-flow.com/login
4. 登录成功后回跳 project.yi-flow.com
5. 前端携带 access token 请求 /api/*
6. Project API 通过 JWKS 校验 JWT
7. Project API 从 token 中读取 user_id / roles / workspace claims
```

### Token 策略

```text
Access Token: JWT，短有效期，例如 15 分钟
Refresh Token: 服务端存储 hash，长期有效，例如 7-30 天
JWT 验证: Auth Service 私钥签发，业务服务用 JWKS 公钥校验
```

这样项目看板 API 不需要每次请求都访问 Auth Service。

### Auth Service 第一版范围

第一版只做：

- 注册。
- 登录。
- 登出。
- refresh token。
- `/me`。
- 修改密码。
- 应用 client 管理的最小模型。
- JWKS。

暂不做：

- 企业 SSO。
- 完整 OAuth2/OIDC 兼容。
- 第三方登录。
- 复杂组织权限。
- 统一计费。
- 复杂审计后台。

### Auth Service 数据模型草案

```text
users
  id
  email
  password_hash
  display_name
  avatar_url
  status
  created_at
  updated_at

sessions
  id
  user_id
  refresh_token_hash
  user_agent
  ip
  expires_at
  revoked_at
  created_at

applications
  id
  name
  client_id
  client_secret_hash
  redirect_uris
  created_at
  updated_at

user_identities
  id
  user_id
  provider
  provider_user_id
  created_at
```

项目看板服务保存业务成员映射：

```text
members
  id
  workspace_id
  auth_user_id
  display_name_snapshot
  role
  created_at
  updated_at
```

## Redis 取舍

项目看板第一版不建议直接依赖 Redis。核心数据全部落 PostgreSQL。

Redis 适合后续用于：

- refresh token 黑名单或 session revoke。
- 登录限流。
- 邮箱验证码。
- OAuth state。
- 短期授权码。
- WebSocket 在线状态。
- 通知未读计数。
- 异步任务队列。

结论：

```text
Project Dashboard API: 第一版不用 Redis
Auth Service: 可预留 Redis，第二阶段引入
```

这样避免看板服务被不必要的基础设施拖慢，同时给统一认证服务留扩展空间。

## Go 服务架构

推荐目录：

```text
cmd/
  api/
    main.go
internal/
  config/
  http/
  auth/
  workspace/
  project/
  board/
  card/
  checklist/
  comment/
  label/
  member/
  activity/
  dashboard/
  db/
  migration/
  shared/
migrations/
```

推荐分层：

```text
HTTP Handler
  -> Request Validation
  -> Application Service
  -> Domain Rule
  -> Repository
  -> PostgreSQL
```

## 推荐依赖

Go 依赖建议保持克制：

```text
Router: chi 或 Gin
Database: pgx
Migration: golang-migrate/migrate
Validation: go-playground/validator 或手写轻量校验
Config: envconfig / cleanenv / 手写 env 解析
Logging: slog
Auth/JWT: lestrrat-go/jwx 或 golang-jwt/jwt
```

如果追求 SQL 明确可控，推荐：

```text
pgx + sqlc
```

如果追求开发速度，推荐：

```text
pgx + bun
```

本项目领域不复杂，优先选择可维护、可审查的 SQL。

## 核心 API 第一阶段

```text
GET    /api/health

GET    /api/projects
POST   /api/projects
GET    /api/projects/:projectId
PATCH  /api/projects/:projectId
POST   /api/projects/:projectId/archive

GET    /api/projects/:projectId/board

POST   /api/cards
GET    /api/cards/:cardId
PATCH  /api/cards/:cardId
DELETE /api/cards/:cardId
POST   /api/cards/:cardId/move

POST   /api/cards/:cardId/checklist-items
PATCH  /api/checklist-items/:itemId
DELETE /api/checklist-items/:itemId

POST   /api/cards/:cardId/comments
GET    /api/dashboard/overview
GET    /api/my-work
```

## 卡片移动事务

卡片拖拽是核心体验，服务端必须保证排序可靠。

移动卡片应在事务中完成：

```text
begin
  lock target card
  validate source board / target column
  calculate sort_order
  update card column_id / sort_order / version
  set completed_at if moving to done
  require or keep blocked_reason if moving to blocked
  insert activity card.moved
commit
```

并发策略：

- 卡片带 `version` 字段。
- 更新时校验 version。
- 冲突返回 `409 Conflict`。
- 前端收到冲突后重新拉取 board snapshot。

## PostgreSQL 方案

数据库名建议：

```text
project_dashboard
```

环境变量：

```text
DATABASE_URL=postgres://project_dashboard:${POSTGRES_PASSWORD}@postgres:5432/project_dashboard?sslmode=disable
```

生产环境中 `POSTGRES_PASSWORD` 只放服务器 `.env` 或 GitHub Secrets。

迁移：

```text
migrations/
  000001_init.up.sql
  000001_init.down.sql
```

部署前或服务启动前执行：

```bash
migrate -path migrations -database "$DATABASE_URL" up
```

## Docker Compose 部署

服务器建议目录：

```text
/opt/project-dashboard/
  docker-compose.yml
  .env
  caddy/
    Caddyfile
  postgres-data/
```

容器：

```text
caddy
api
postgres
```

前端静态产物可以：

- 由 Caddy 镜像直接托管。
- 或构建成独立 frontend 镜像，再由 Caddy 反向代理。

第一版建议由 Caddy 托管静态文件，减少运行时复杂度。

## GitHub Actions 部署

推荐使用 GitHub Container Registry：

```text
push main
  -> run tests
  -> build api image
  -> push ghcr.io/...
  -> ssh server
  -> docker compose pull
  -> docker compose up -d
  -> run migration
```

GitHub Secrets 建议：

```text
VPS_HOST
VPS_USER
VPS_PORT
VPS_SSH_KEY
APP_DOMAIN
POSTGRES_DB
POSTGRES_USER
POSTGRES_PASSWORD
JWT_PUBLIC_KEY
JWT_ISSUER
```

禁止写入仓库：

```text
root password
database password
JWT private key
SSH private key
cookie secret
```

## HTTPS 与反向代理

推荐 Caddy，自动签发和续期 Let's Encrypt 证书。

路由：

```text
project.yi-flow.com {
  encode gzip zstd

  handle /api/* {
    reverse_proxy api:8080
  }

  handle {
    root * /srv/www
    try_files {path} /index.html
    file_server
  }
}
```

## 备份

PostgreSQL 必须备份。

第一版：

```text
每天 pg_dump
gzip 压缩
保留最近 7-14 天
```

后续：

```text
备份上传对象存储
备份恢复演练
```

## 服务端 SVG 架构图

```svg
<svg width="980" height="650" viewBox="0 0 980 650" xmlns="http://www.w3.org/2000/svg">
  <style>
    .box { fill:#ffffff; stroke:#1f2937; stroke-width:1.5; rx:8; }
    .soft { fill:#f8fafc; stroke:#64748b; stroke-width:1.2; rx:8; }
    .future { fill:#fff7ed; stroke:#d97706; stroke-width:1.2; rx:8; }
    .title { font:600 18px Arial; fill:#111827; }
    .text { font:14px Arial; fill:#374151; }
    .small { font:12px Arial; fill:#6b7280; }
    .arrow { stroke:#334155; stroke-width:1.6; fill:none; marker-end:url(#arrow); }
  </style>
  <defs>
    <marker id="arrow" markerWidth="10" markerHeight="10" refX="8" refY="3" orient="auto">
      <path d="M0,0 L8,3 L0,6 Z" fill="#334155"/>
    </marker>
  </defs>

  <text x="40" y="38" class="title">Project Dashboard 技术架构</text>

  <rect x="40" y="80" width="180" height="110" class="box"/>
  <text x="65" y="115" class="title">Browser</text>
  <text x="65" y="145" class="text">React + Vite</text>
  <text x="65" y="170" class="text">Light / Dark</text>

  <rect x="285" y="80" width="190" height="110" class="box"/>
  <text x="310" y="115" class="title">Caddy</text>
  <text x="310" y="145" class="text">HTTPS</text>
  <text x="310" y="170" class="text">Static + /api proxy</text>

  <rect x="540" y="80" width="190" height="110" class="box"/>
  <text x="565" y="115" class="title">Go API</text>
  <text x="565" y="145" class="text">Project Board</text>
  <text x="565" y="170" class="text">Cards / Activity</text>

  <rect x="785" y="80" width="150" height="110" class="box"/>
  <text x="810" y="115" class="title">PostgreSQL</text>
  <text x="810" y="145" class="text">Business Data</text>
  <text x="810" y="170" class="text">Migrations</text>

  <rect x="305" y="300" width="190" height="130" class="future"/>
  <text x="330" y="335" class="title">Auth Service</text>
  <text x="330" y="365" class="text">Login / Session</text>
  <text x="330" y="390" class="text">JWT / JWKS</text>
  <text x="330" y="415" class="text">Applications</text>

  <rect x="560" y="300" width="170" height="130" class="future"/>
  <text x="585" y="335" class="title">Auth DB</text>
  <text x="585" y="365" class="text">Users</text>
  <text x="585" y="390" class="text">Sessions</text>
  <text x="585" y="415" class="text">Clients</text>

  <rect x="785" y="300" width="150" height="130" class="future"/>
  <text x="810" y="335" class="title">Redis</text>
  <text x="810" y="365" class="text">Rate Limit</text>
  <text x="810" y="390" class="text">Revoke</text>
  <text x="810" y="415" class="text">Short Tokens</text>

  <rect x="285" y="520" width="445" height="80" class="soft"/>
  <text x="310" y="555" class="title">GitHub Actions</text>
  <text x="310" y="585" class="text">test -> build image -> push GHCR -> SSH deploy -> compose up</text>

  <path d="M220 135 L285 135" class="arrow"/>
  <path d="M475 135 L540 135" class="arrow"/>
  <path d="M730 135 L785 135" class="arrow"/>
  <path d="M635 190 L430 300" class="arrow"/>
  <path d="M495 365 L560 365" class="arrow"/>
  <path d="M730 365 L785 365" class="arrow"/>
  <path d="M505 520 L600 190" class="arrow"/>

  <text x="232" y="125" class="small">HTTPS</text>
  <text x="488" y="125" class="small">/api</text>
  <text x="742" y="125" class="small">SQL</text>
  <text x="455" y="260" class="small">JWT 校验</text>
  <text x="742" y="355" class="small">future</text>
</svg>
```

## 落地顺序

1. 初始化 Go API 项目。
2. 接入 PostgreSQL、migration、health check。
3. 实现 project / board / card 核心 API。
4. 实现卡片移动事务和 activity。
5. 接入 JWT 校验接口，先支持本地开发 token。
6. 搭建 Docker Compose。
7. 配置 GitHub Actions 测试和部署。
8. 配置 Caddy 和 `project.yi-flow.com`。
9. 增加数据库备份。
10. 单独启动 Auth Service 规划或仓库初始化。

## 验收标准

- `/api/health` 可用于部署健康检查。
- `GET /api/projects/:id/board` 一次返回看板首屏数据。
- 卡片拖拽刷新后顺序稳定。
- PostgreSQL migration 可重复执行且失败可定位。
- GitHub Actions 可从 main 分支部署到目标服务器。
- 仓库中不存在任何明文生产密钥或服务器密码。
