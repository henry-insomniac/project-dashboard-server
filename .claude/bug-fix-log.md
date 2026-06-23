# Bug 修复记录

本文件用于记录 `project-dashboard-server` 的重要 bug、回归、排障结论和修复验证。轻微拼写或纯格式调整不需要记录。

## 记录模板

```markdown
## YYYY-MM-DD - 问题标题

### 现象

用户或系统看到的具体问题。

### 影响

说明影响范围、严重程度和是否阻塞主要流程。

### 原因

定位到的根因。避免只写“逻辑错误”。

### 修复

说明改了什么文件、什么逻辑，以及为什么这样修。

### 验证

列出执行过的命令、手动检查或回归测试。

### 后续

可选。记录需要补充的测试、文档或重构。
```

## 修复记录

## 2026-06-23 - 缺少同一用户跨 token 与跨应用 aud 隔离回归覆盖

### 现象

统一登录方案需要证明“同一个用户还是同一个 `sub`”，同时不能让其他应用的 token 访问 project-dashboard API；原测试只覆盖了签名 token 可用和 unsigned token 不可用。

### 影响

未来认证重构可能误删 `aud` 检查，导致 `btc-center` 等其他应用 token 被误用到项目服务。

### 原因

生产认证实现已有 `iss/aud/sub/exp/RS256` 校验，但缺少针对同一 `sub` 换 token 仍共享项目、错误 `aud` 被拒绝的测试契约。

### 修复

在 `internal/app/app_test.go` 增加 `TestConfiguredAuthKeepsSameSubjectAndRejectsOtherAudience`，固定同一 `sub` 的刷新 token 可读取同一项目，`aud=btc-center` 的 token 返回 401。

### 验证

- `go test ./internal/app -run TestConfiguredAuthKeepsSameSubjectAndRejectsOtherAudience -count=1`
- `go test ./...`

## 已知风险

- 本文件由脚手架初始化，后续应根据项目真实问题持续维护。
- 如果项目尚未建立自动化测试、格式化或 lint 流程，应在 `tech-stack.md` 中补充验证策略。
