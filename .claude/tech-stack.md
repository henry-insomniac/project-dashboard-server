# 技术栈与技术规范

## 当前状态

`project-dashboard-server` 当前使用 Go 提供项目看板 API。认证侧通过 auth-service 的 JWKS 验证 RS256 JWT，业务数据通过 PostgreSQL 持久化。

## 文档规范

- 主要文档使用 Markdown。
- 中文为主，命令、文件名、API、包名保留英文原文。
- 文件名使用小写短横线，顶层约定文件除外，例如 `AGENTS.md`。
- 文档标题层级从一个一级标题开始，不跳级。
- 命令、路径、环境变量使用反引号标记。

## 代码规范

- 语言版本：Go `1.24.5`。
- 包管理器：Go modules。
- 格式化工具：`gofmt`。
- 测试框架：Go 标准库 `testing` + `httptest`。
- 数据库驱动：`github.com/lib/pq`。
- JWT 验证：标准库 `crypto/rsa`、`crypto/sha256`、`crypto`，通过 `AUTH_JWKS_URL` 拉取 JWKS。
- 构建：`go build ./cmd/api`。
- 容器构建：`Dockerfile`，builder 镜像为 `golang:1.24-alpine`。

## 环境变量

- `ADDR`：HTTP 监听地址，默认 `:8080`。
- `DATABASE_URL`：PostgreSQL 连接串。存在时启用 PostgreSQL store。
- `AUTH_JWKS_URL`：auth-service JWKS 地址。存在时启用严格 JWT 校验。
- `AUTH_ISSUER`：JWT `iss`，默认 `https://auth.yi-flow.com`。
- `AUTH_AUDIENCE`：JWT `aud`，默认 `project-dashboard`。

## 脚本规范

- 脚本必须支持从仓库根目录运行，或在文档中明确工作目录。
- 脚本失败时应返回非零退出码，并输出可定位问题的信息。
- 不在脚本中硬编码个人绝对路径。
- 涉及外部服务的脚本必须说明鉴权方式、权限边界和失败处理。

## 依赖规范

新增依赖前需要说明：

- 依赖解决什么问题。
- 是否已有项目内工具、系统工具或标准库可替代。
- 是否会增加安装、运行或维护成本。
- 是否需要网络、账号或密钥。

## 安全规范

- 不提交 `.env`、密钥、令牌、Cookie、账号凭据。
- 示例配置使用 `.env.example` 或文档片段，不使用真实值。
- 涉及外部 API 的流程必须说明鉴权方式和权限边界。
- 涉及文件删除、发布、推送、远程写入的操作必须有明确前置检查。

## 验证规范

默认测试：

```bash
go test ./...
```

PostgreSQL 集成测试：

```bash
TEST_DATABASE_URL='postgres://dev_time:dev_time@localhost:5432/dev_time?sslmode=disable' go test ./...
```

构建验证：

```bash
go build ./cmd/api
```

Docker 构建验证：

```bash
docker build -t project-dashboard-server-tdd-check ./project-dashboard-server
```
