# 项目看板服务端方案

## 当前项目状态

仓库当前没有服务端业务代码，只有 `LICENSE`、`AGENTS.md`、`.agents/` 和 `.claude/` 长期上下文文档。因此本方案按从 0 构建服务端能力设计，后续实现时应以实际技术栈落地并同步更新 `project-architecture.md` 与 `tech-stack.md`。

## 产品理解

项目目标是服务 OPC 或小团队的轻量项目看板，不做复杂项目管理系统。服务端要支撑的是高频、低摩擦的项目推进，而不是审批流、工时、甘特图、复杂权限或企业级报表。

服务端设计重点：

- 领域模型必须小而稳定，围绕项目、列、卡片、成员、评论、活动记录展开。
- API 必须适合前端拖拽、乐观更新和快速创建卡片。
- 阻塞状态是一等能力，需要记录阻塞原因，而不是只当作普通列名。
- 排序和移动卡片必须可靠，避免并发操作导致看板顺序错乱。
- 第一版优先单工作区或轻量工作区模型，为后续多成员协作留边界。

## 非目标

第一版服务端不要做：

- 甘特图、Scrum sprint、burndown。
- 工时系统、审批流、复杂自动化。
- 多级组织权限、复杂角色矩阵。
- 自定义字段平台化。
- 复杂 BI 报表。
- WebSocket 实时协作强依赖。

## 推荐技术路线

如果没有既定服务端栈，建议优先：

- 运行时：Node.js。
- API：REST，后续需要强类型客户端时再评估 tRPC 或 OpenAPI。
- 数据库：SQLite 起步，保留迁移 PostgreSQL 的空间。
- ORM：Prisma 或 Drizzle。
- 鉴权：第一版用本地账号或邮箱登录，不引入复杂 SSO。
- 实时性：第一版使用乐观更新、版本号和主动刷新；WebSocket 放到第二阶段。

如果团队更熟 Go，也可以使用 Go + REST + SQLite/PostgreSQL，领域模型不变。

## 核心领域模型

```text
Workspace
Project
Board
Column
Card
ChecklistItem
Comment
Activity
Label
Member
```

推荐关系：

```text
Workspace 1 - N Project
Project   1 - 1 Board
Board     1 - N Column
Column    1 - N Card
Card      1 - N ChecklistItem
Card      1 - N Comment
Card      1 - N Activity
Card      N - N Label
Card      N - 1 Member assignee
```

## 表设计草案

### `workspaces`

- `id`
- `name`
- `created_at`
- `updated_at`

### `members`

- `id`
- `workspace_id`
- `display_name`
- `email`
- `avatar_url`
- `created_at`
- `updated_at`

第一版可弱化成员系统，但不要把负责人直接做成自由文本，否则后续协作会难迁移。

### `projects`

- `id`
- `workspace_id`
- `name`
- `description`
- `status`: `active | archived`
- `sort_order`
- `created_at`
- `updated_at`
- `archived_at`

### `boards`

- `id`
- `project_id`
- `created_at`
- `updated_at`

第一版一个项目一个看板，先不要支持一个项目多个 board。

### `columns`

- `id`
- `board_id`
- `name`
- `type`: `inbox | week | doing | blocked | done | custom`
- `sort_order`
- `wip_limit`
- `created_at`
- `updated_at`

默认列：

- `收集箱`
- `本周`
- `进行中`
- `阻塞`
- `已完成`

### `cards`

- `id`
- `project_id`
- `board_id`
- `column_id`
- `title`
- `description`
- `assignee_id`
- `priority`: `low | normal | high`
- `due_date`
- `blocked_reason`
- `sort_order`
- `version`
- `created_by`
- `created_at`
- `updated_at`
- `completed_at`
- `archived_at`

约束：

- `title` 必填。
- 当卡片进入 `blocked` 类型列时，建议要求 `blocked_reason`。
- 当卡片进入 `done` 类型列时，写入 `completed_at`。
- 离开 `done` 类型列时，清空或保留 `completed_at` 需要产品定夺；建议保留历史，通过 activity 记录状态变化。
- `sort_order` 用于列内排序，拖拽后由服务端批量重排。
- `version` 用于乐观并发控制。

### `checklist_items`

- `id`
- `card_id`
- `title`
- `is_done`
- `sort_order`
- `created_at`
- `updated_at`

### `comments`

- `id`
- `card_id`
- `author_id`
- `body`
- `created_at`
- `updated_at`
- `deleted_at`

### `activities`

- `id`
- `project_id`
- `card_id`
- `actor_id`
- `type`
- `payload_json`
- `created_at`

活动类型建议：

- `card.created`
- `card.updated`
- `card.moved`
- `card.completed`
- `card.blocked`
- `card.unblocked`
- `comment.created`
- `checklist.updated`

### `labels`

- `id`
- `workspace_id`
- `name`
- `color`
- `created_at`
- `updated_at`

### `card_labels`

- `card_id`
- `label_id`

## API 草案

### 项目

```text
GET    /api/projects
POST   /api/projects
GET    /api/projects/:projectId
PATCH  /api/projects/:projectId
POST   /api/projects/:projectId/archive
```

### 看板

```text
GET    /api/projects/:projectId/board
POST   /api/projects/:projectId/columns
PATCH  /api/columns/:columnId
POST   /api/projects/:projectId/columns/reorder
```

`GET /board` 应一次返回看板首屏所需数据：

```text
project
columns
cards
labels
members
```

这样前端首屏不需要瀑布请求。

### 卡片

```text
POST   /api/projects/:projectId/cards
GET    /api/cards/:cardId
PATCH  /api/cards/:cardId
DELETE /api/cards/:cardId
POST   /api/cards/:cardId/move
POST   /api/cards/reorder
```

移动卡片请求建议：

```json
{
  "fromColumnId": "col_1",
  "toColumnId": "col_2",
  "beforeCardId": "card_a",
  "afterCardId": "card_b",
  "version": 7
}
```

服务端职责：

- 校验卡片属于同一 board。
- 计算新的 `sort_order`。
- 更新 `column_id`、`sort_order`、`version`。
- 写入 `activities`。
- 如果目标列类型是 `blocked`，校验或更新 `blocked_reason`。
- 如果目标列类型是 `done`，写入 `completed_at`。

### 子任务、评论、标签

```text
POST   /api/cards/:cardId/checklist-items
PATCH  /api/checklist-items/:itemId
DELETE /api/checklist-items/:itemId

POST   /api/cards/:cardId/comments
PATCH  /api/comments/:commentId
DELETE /api/comments/:commentId

GET    /api/labels
POST   /api/labels
PATCH  /api/labels/:labelId
DELETE /api/labels/:labelId
```

### 总览

```text
GET /api/dashboard/overview
GET /api/my-work
```

`overview` 返回：

- 项目数量。
- 本周卡片数量。
- 进行中卡片数量。
- 阻塞卡片数量。
- 最近完成卡片。
- 每个项目的轻量状态。

## 排序策略

优先采用可插入排序值：

- `sort_order` 使用整数步长，例如 1000、2000、3000。
- 插入两张卡片中间时取中间值。
- 当中间值不可用或过密时，重排整列。

优点是拖拽时不用每次更新整列所有卡片。缺点是需要处理重排。第一版足够可靠。

## 并发策略

第一版不做实时协作，但要防止覆盖：

- 卡片更新带 `version`。
- 服务端更新成功后 `version + 1`。
- 如果版本冲突，返回 `409 Conflict`，前端重新拉取并提示。
- 拖拽移动可以用最后写入为准，但必须保证同一列排序不出现重复或空洞异常。

## 权限策略

第一版建议极简：

- `owner`：管理工作区、项目、成员。
- `member`：创建和编辑项目、卡片、评论。

暂不做每个项目独立权限。OPC 场景可退化为单用户。

## 服务端架构分层

```text
HTTP Route
  -> Request Validation
  -> Application Service
  -> Domain Rule
  -> Repository / ORM
  -> Database
```

建议目录：

```text
src/
  app/
  modules/
    projects/
    boards/
    cards/
    comments/
    labels/
    members/
    dashboard/
  db/
  auth/
  shared/
```

## 服务端 SVG 架构图

```svg
<svg width="920" height="620" viewBox="0 0 920 620" xmlns="http://www.w3.org/2000/svg">
  <style>
    .box { fill:#ffffff; stroke:#1f2937; stroke-width:1.5; rx:8; }
    .soft { fill:#f8fafc; stroke:#64748b; stroke-width:1.2; rx:8; }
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

  <text x="40" y="38" class="title">项目看板服务端架构</text>

  <rect x="40" y="80" width="190" height="140" class="box"/>
  <text x="65" y="115" class="title">HTTP API</text>
  <text x="65" y="145" class="text">Projects</text>
  <text x="65" y="170" class="text">Boards / Columns</text>
  <text x="65" y="195" class="text">Cards / Comments</text>

  <rect x="290" y="80" width="220" height="140" class="box"/>
  <text x="315" y="115" class="title">Application Service</text>
  <text x="315" y="145" class="text">创建卡片</text>
  <text x="315" y="170" class="text">移动卡片</text>
  <text x="315" y="195" class="text">项目总览</text>

  <rect x="570" y="80" width="270" height="140" class="box"/>
  <text x="595" y="115" class="title">Domain Rules</text>
  <text x="595" y="145" class="text">阻塞原因</text>
  <text x="595" y="170" class="text">完成时间</text>
  <text x="595" y="195" class="text">排序与版本冲突</text>

  <rect x="170" y="320" width="250" height="170" class="soft"/>
  <text x="195" y="355" class="title">Repository / ORM</text>
  <text x="195" y="385" class="text">Project Repository</text>
  <text x="195" y="410" class="text">Board Repository</text>
  <text x="195" y="435" class="text">Card Repository</text>
  <text x="195" y="460" class="text">Activity Repository</text>

  <rect x="520" y="320" width="250" height="170" class="soft"/>
  <text x="545" y="355" class="title">Database</text>
  <text x="545" y="385" class="text">SQLite 起步</text>
  <text x="545" y="410" class="text">PostgreSQL 可迁移</text>
  <text x="545" y="435" class="text">Activity Log</text>
  <text x="545" y="460" class="text">软删除与归档</text>

  <path d="M230 150 L290 150" class="arrow"/>
  <path d="M510 150 L570 150" class="arrow"/>
  <path d="M690 220 L420 330" class="arrow"/>
  <path d="M420 405 L520 405" class="arrow"/>
  <path d="M295 320 L135 220" class="arrow"/>

  <text x="242" y="140" class="small">校验后调用</text>
  <text x="522" y="140" class="small">执行业务规则</text>
  <text x="525" y="275" class="small">持久化</text>
  <text x="438" y="395" class="small">读写</text>
  <text x="125" y="275" class="small">响应前端</text>
</svg>
```

## 分期计划

### 第一阶段：单项目看板闭环

- 项目 CRUD。
- 默认 board 和默认列创建。
- 卡片 CRUD。
- 卡片拖拽移动和排序。
- checklist。
- 标签。
- 负责人。
- 截止时间。
- 阻塞原因。

### 第二阶段：小团队协作

- 评论。
- 活动记录。
- 我的工作。
- 项目总览。
- 简单成员管理。

### 第三阶段：增强体验

- 项目模板。
- 批量操作。
- 归档视图。
- 轻量通知。
- WebSocket 或 SSE 同步。

## 关键验收标准

- 首屏一次请求能拿到一个项目看板的完整可渲染数据。
- 拖拽排序在刷新后保持正确。
- 阻塞卡片能在项目总览中被突出。
- 卡片详情能承载描述、子任务、评论、活动记录。
- API 对前端乐观更新友好，冲突时有明确错误码。
