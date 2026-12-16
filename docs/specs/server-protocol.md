# Cairn 协作探索协议

---

## 本质

衍迹（Cairn）将目标导向的探索过程建模为一张有向无环图：从已知事实出发，不断探索产出新事实，直到某些事实共同满足终点。名称取自登山者用石头垒起的路标——每个 Fact 是一块石头，Agent 沿着前人的 cairn 继续探索，同时垒新的 cairn 给后来者。

这套 API 管理这张图的生长过程。多个消费者（人或 Agent）并发读取完整图，各自声明探索意图，各自产出新事实，最终由某个消费者判断终点已达成。对于一些很简单的问题，消费者也可以在项目最初阶段直接围绕起点和终点做一次快速推进，而不必先拆成多轮显式规划；这种“起步即做”的过程仍通过 Intent/Fact 正常落图。

图仍然是知识与因果关系的唯一表达；但协议也允许少量**项目级协调状态**，用于消费者之间做互斥和可见性协作。这类状态不是事实，不属于图，不参与因果推理。当前唯一内置的项目级协调状态是 `Project.reason`，用于标识“某个消费者正在对整个项目做一次 `reason` 判断”。

系统不做任何推理和决策，只负责图的一致性维护。

所有 API 路径统一以 `/api` 为前缀；Web UI 与静态资源仍在根路径，`/api/docs`、`/api/openapi.json` 属于 API。前端使用 history 路由，非 `/api`、非 `/static` 的 GET 路径回落到 `index.html`。

### 设计渊源

这套协议是**黑板架构**（Blackboard Architecture）的现代化重构。1970 年代 CMU 的 Hearsay-II 系统提出了同样的范式：多个专家围绕一块共享黑板工作，各自读取当前状态，各自贡献新知识，没有中央调度。Fact 对应黑板上的内容，Intent 对应专家的行动记录，Hint 对应旁注。区别在于：经典黑板只有"当前状态"，本协议通过 Intent 保留了完整的因果链，使得图同时是知识库和推理路径的审计日志。

协调机制上，这套设计等价于蚁群的**信息素机制**（stigmergy）——个体之间不直接通信，而是通过改变共享环境间接协调。Agent 读图、写 Fact，就是在环境上留下信息素，其他 Agent 据此决策。

每个消费者的工作循环（读图→判断→声明意图→执行→产出事实）构成一个独立的 **OODA 循环**（Observe-Orient-Decide-Act），多个循环通过共享图间接同步。这与军事指挥中的**任务式指挥**（Mission Command）同构——上级只下达目标（goal），各单位根据态势自主决策，Hint 扮演"指挥官意图"的角色。核心优势：决策速度不受中心调度瓶颈限制。

### 状态变化的表达

Fact 只增不改，状态变化通过追加新 Fact 表达。例如在多层网络渗透中：

- `f003`: "获得 host-A 的 root shell"
- `f007`: "通过 host-A 跳板发现内网 10.0.2.0/24"
- `f025`: "host-A shell 已断开"

"shell 断了"本身就是一个新的客观事实。Agent 读图时看到 f003 和 f025，自行判断当前可达性，从 f025 出发声明新的探索意图（重建 shell、换跳板）。不需要修改历史 Fact，不需要标记失效——事实的时序本身就携带了状态变化的信息。

---

## 核心概念

### Project

一个有明确起点和终点的问题实例，包含完整的图数据。

四种状态：

- `active`：进行中，接受探索写操作
- `stopped`：硬停止，不接受探索写操作，可恢复为 `active`
- `blocked`：步数预算耗尽后的自动停止，不再接受新 Intent，但仍允许已声明 Intent 结论、reason 与 complete；可恢复为 `active`，也可调高 `max_steps` 自动解除
- `completed`：当前已完成，不接受探索写操作；若外部确认之前的完成判断有误，可显式调用 `reopen` 撤销完成态并继续

`blocked` 由 Server 自动写入，不由 `PUT /status` 直接设置。项目一旦进入 `blocked`，dispatcher 视为可继续运行（以便跑完未结论的 Intent 并做最后一次 reason / complete 判断），但任何新建 Intent 都会因预算耗尽被拒。

### Fact

图中的节点，代表一个已确认的客观事实。只有描述文本，没有状态标记。只增不改，永久保留。

描述文本应是探索结论的提炼，而非原始数据。当原始输出较大时（如扫描结果），描述应包含关键洞见和原始数据的文件引用，例如："nmap 全端口扫描发现 22/80/443/8080 开放，80 和 8080 均为 HTTP 服务，详细结果见 /tmp/scans/nmap_192.168.1.10.xml"。这保证图保持轻量，同时原始数据仍可追溯。

每个 Project 有两个特殊 Fact，在 Project 创建时写入：

- `origin`：起点
- `goal`：终点

普通 Fact 由系统生成 id，如 `f001`。

### Intent

图中的边，代表从一个或多个 Fact 出发的探索过程。有三种状态：

- **进行中**：Intent 已被某个消费者认领，`worker` 不为 null
- **未认领**：Intent 尚无结论，且当前 `worker` 为 null，等待消费者接手
- **已结论**：`to` 不为 null，探索已完成，产出了结论 Fact

未结论的 Intent（`to=null`）表示这个探索方向已声明但尚未有结论。声明时可只写下方向而不认领，也可同时认领。已结论的 Intent 不可修改。

协议本身不区分 Intent 的“类型”，所有 Intent 在服务端都一视同仁；但消费者可以约定某些**保留语义**。例如可约定一条：

- `from = ["origin"]`
- `description = "bootstrap"`

的 open Intent 表示“项目最初阶段的一次直接推进尝试”。这类保留 intent 仍然走同样的 heartbeat / release / conclude 生命周期，不需要额外接口；区别只在于消费者会把它解释为“先自己分析并执行，先把关键证明性事实落图；若该事实已足以满足 goal，再继续声明 complete”，而不是普通的细分探索方向。

这个约定适合那些可能很快完成、或至少很快得到首个关键突破的问题。这样项目在前端和审计记录中仍然是可见、可理解的：读者能明确看到系统先做过一次 `bootstrap` 尝试，产出了什么关键事实；像 flag、shell、权限证明这类对后续系统有价值的结果，不会因为直接完成项目而绕开事实图。

**超边语义：** `from` 允许多个 Fact id。`from` 包含多个 id 时，这条 Intent 在图中等价于一条超边——多个源节点共同指向同一个目标节点，共享同一个 description、creator 和 worker：

```
f002 ──┐
       ├──(intent)──→ f006
f004 ──┘
```

这完整保留了"多个已知事实共同支撑一次探索"的因果关系，而不是被迫选一个主 Fact 丢失其余上下文。

### Hint

图外输入，策略建议或补充说明。不属于事实图，不影响因果关系，供消费者读图时参考。

Hint 代表外部补充的高纬输入，不属于探索执行本身。因此项目处于 `stopped` 或 `completed` 时，仍允许继续补充 Hint。`stopped` 项目恢复为 `active` 后，后续消费者会在下一次读图时看到这些新增提示；`completed` 项目上的新 Hint 会被保留，若之后需要继续处理该项目，仍应通过 `reopen` 回到 `active`。

除了人工补充的策略提示，Hint 也适合用于消费者之间传递**态势评估**。随着图增长，大量已排除的方向会稀释有效信息。消费者在完成一轮探索后，可将对当前局势的判断写为 Hint（如"SSH 和 SQL 注入方向均已排除，攻击面集中在文件上传功能"），帮助后续消费者快速定位重点，降低每轮读图的认知成本。

---

## 数据结构

### Project

```
id
title           # 项目名称
status          # "active" | "stopped" | "blocked" | "completed"
bootstrap_enabled  # 是否允许消费者在初始态运行 bootstrap，默认 true
max_steps       # 可选的 Intent 步数预算，null 表示不限制
schedule_id     # 由定时任务启动时的任务 id，手动创建与 fork 为 null
created_at
reason          # 当前项目级 reason lease，null 表示当前无人执行 reason
```

### Project.reason

```
worker             # 当前执行 reason 的消费者
trigger            # 本次 reason 的触发原因，由消费者定义
started_at         # 本次 reason 开始时间
last_heartbeat_at  # 最近一次 reason 心跳时间
```

### Fact

```
id              # "origin" | "goal" | 系统生成（如 f001）
description     # 客观事实描述
```

### Intent

```
id
from            # 出发 Fact 的 id 数组，至少一个
to              # 结论 Fact 的 id，null 表示尚无结论
description     # 意图描述
creator         # 声明意图的消费者，创建时写入，不可变
worker          # 执行者标识，语义随状态变化（见下方说明）
last_heartbeat_at  # 最后一次心跳时间，仅尚无结论时有意义，永久保留，不清空
created_at
concluded_at    # 结论时间，null 表示尚无结论
```

`creator` 在创建时写入，标识谁洞察局势提出了这个探索方向，不可变。`worker` 可为空；若创建时同时认领，则 `worker` 必须等于 `creator`，并写入首个 `last_heartbeat_at`。

请求体里的文本字段（如 `title`、`content`、`description`、`creator`、`worker`、`trigger`）以及 `from` 中的 Fact id，服务端都会先做首尾空白裁剪；裁剪后若为空，则返回 `422`。

dispatcher 写入的 `worker` 除人工外均带实例后缀，形如 `claudecode_deepseek-v4-pro@node-a`；同一个 worker 名在不同实例上因此是不同 owner，租约能互相冲突。`proj_001` 这类实例内的区分仍靠 `project_id`。人工请求可以继续用裸名。

如果消费者采用 `bootstrap` 约定，常见做法是使用固定 `creator`，例如 `dispatcher.bootstrap`，以便在图上与普通探索 intent 清晰区分；这只是消费者约定，不是服务端约束。

**worker 字段语义：**

| Intent 状态           | worker 含义                      |
| --------------------- | -------------------------------- |
| 尚无结论，worker=null | 当前无人处理，等待认领           |
| 尚无结论，worker 有值 | 有消费者正在处理                 |
| 尚无结论，worker 超时 | worker 清空为 null，等待重新认领 |
| 已结论                | 产出结论的消费者，永久保留       |

超时清空 worker 只针对尚无结论的 Intent。已结论的 Intent 不参与超时逻辑，worker 永久保留为产出结论的消费者标识。

### Hint

```
id
content
creator         # 提示的作者
created_at
```

### Asset

项目资产图的一个节点。资产按 `(project_id, kind, value)` 去重：消费者只提交原始观测，去重、规范化与父子推断由服务端完成。

```
id              # 项目内编号，如 a001
kind            # "root_domain" | "subdomain" | "ip" | "service" | "app" | "endpoint"
value           # 规范化后的值：域名转小写并去掉末尾点，IP 走 netip 规范化，其余仅裁剪空白
parent_id       # 包含它的更宽资产 id，null 表示顶层
attrs           # 字符串键值，如 {"banner": "nginx/1.25"}
source          # 首次写入者（agent token 的 worker，或 "ui"）
created_at
updated_at
intent_ids      # 锚定到该资产的 Intent
fact_ids        # 锚定到该资产的事实
coverage        # "untested" | "in_progress" | "tested"，由锚定的 Intent 是否有结论推导
```

`coverage` 语义：锚定了至少一个已结论 Intent 为 `tested`；只锚定了未结论 Intent 为 `in_progress`；没有任何锚定为 `untested`。

父子推断：未显式给 `parent_id` 时，`subdomain` 挂在已知的 `root_domain` 下，`service`（`host:port`）与 `endpoint`（URL 或路径）挂在 value 匹配的 `root_domain` / `subdomain` / `ip` 下，取最长匹配。

### NotificationChannel

项目状态变化的外发推送渠道。渠道是图外的运维配置，不影响协议语义，也不参与探索写操作的权限判断。

```
id            # 系统生成，如 chan_001
name          # 展示名称
kind          # "discord" | "telegram" | "webhook"
enabled       # 是否启用；停用的渠道完全跳过
events        # 订阅的事件数组，不可为空
config        # 按 kind 必填的凭据对象
created_at
updated_at
```

`config` 的键随 `kind` 固定：`discord` 需要 `webhook_url`，`telegram` 需要 `bot_token` 与 `chat_id`，`webhook` 需要 `url`。URL 必须是 http(s)；多余键在保存时被丢弃，缺键返回 `422`。

事件取值：

| 事件 | 触发点 |
| --- | --- |
| `project_created` | 创建或 fork 项目 |
| `project_stopped` | `active` → `stopped` |
| `project_resumed` | `stopped` / `blocked` → `active` |
| `project_blocked` | 步数预算耗尽且未结论 Intent 全部结后自动置 `blocked` |
| `project_completed` | `complete` 成功 |
| `project_reopened` | `reopen` 成功 |

投递在响应提交之后异步进行，因此发送失败不会让触发它的写操作回滚。消息格式按渠道组织：Discord 用 `content`，Telegram 发往 `sendMessage`，webhook 收到 `{event, project_id, title, text}` 的 JSON POST。凭据以明文存储。

### Settings

```
intent_timeout  # 单位秒，超过此时间无心跳则 worker 清空为 null
reason_timeout  # 单位秒，超过此时间无心跳则 Project.reason 清空为 null
```

### Model

调度器可用的 worker 模型条目。数据库是唯一权威来源，`dispatch.yaml` 里的 `workers` 只在数据库为空时做一次性 seed；dispatcher 每轮调度前都会重新拉取，保存后下一轮生效。

```
name          # 唯一名称，也是调度器里的 worker 标识
类型          # "claudecode" | "codex" | "pi" | "mock"
task_types    # 可执行的任务类型数组，取值 "bootstrap" | "reason" | "explore"，不可为空、不可重复
max_running   # 单 worker 并发上限，正整数
priority      # 调度优先级，升序优先，非负整数
env           # 环境变量对象，字符串键值；容器模式下必须包含该类型所需的模型/端点/密钥键
```

服务端按 `priority` 升序、`name` 升序返回。

响应中的 `used` 由未过期的租约推导（只读，不落库）；新建、更新、删除的请求体可以不带该字段。

### MCP server

可下发给 worker 的 MCP 服务器条目。与 Model 一样，数据库是唯一权威来源，`dispatch.yaml` 里的 `mcp.servers` 只在数据库为空时做一次性 seed；dispatcher 每轮调度前都会重新拉取，保存后下一个任务生效。worker 自己的 `env.MCP_CONFIG` 优先于这张表。

```
name          # 唯一名称，匹配 ^[A-Za-z0-9][A-Za-z0-9_.-]*$
类型          # "stdio" | "http" | "sse"，缺省按 command / url 推断
command       # stdio 的可执行文件，与 url 二选一
args          # stdio 参数数组
env           # stdio 服务器进程的环境变量对象
url           # http / sse 地址，必须是 http(s)，与 command 二选一
headers       # http / sse 请求头对象
```

保存后的内容会以 Claude 兼容的 `{"mcpServers": …}` JSON 注入每个 worker 的 `MCP_CONFIG`。

---

## 接口列表

### 全局设置

#### GET /api/settings

返回全局配置。

响应：

```json
{
  "intent_timeout": 5,
  "reason_timeout": 5,
  "max_workers": 8,
  "max_running_projects": 3,
  "max_project_workers": 4
}
```

并发上限取值为 `0` 表示沿用 dispatcher 的 `dispatch.yaml`；非 0 时服务端值优先，dispatcher 在下一个调度周期生效。

---

#### PUT /api/settings

更新全局配置。

Body：

```json
{
  "intent_timeout": 5,
  "reason_timeout": 5
}
```

`max_project_workers` 大于 `max_workers`（且两者均非 0）时返回 `422`。

---

### Notifications

#### GET /api/notifications

返回全部推送渠道，按 `created_at`、`id` 升序。

#### POST /api/notifications

新建渠道，返回 `201`。字段不合法返回 `422`。

Body：

```json
{
  "name": "team discord",
  "kind": "discord",
  "enabled": true,
  "events": ["project_completed", "project_reopened"],
  "config": {"webhook_url": "https://discord.com/api/webhooks/1/abc"}
}
```

#### PUT /api/notifications/{channel_id}

覆盖式更新渠道（含 `enabled`），可用于整体改写或切换启用状态。不存在返回 `404`。

#### DELETE /api/notifications/{channel_id}

删除渠道，返回 `204`。已发出的消息不受影响。

#### POST /api/notifications/{channel_id}/test

立即发送一条样例消息，忽略 `enabled`，便于在启用前验证凭据。

响应：

```json
{
  "ok": false,
  "status": 401,
  "detail": "{\"message\": \"Unauthorized\", ...}",
  "duration_ms": 132
}
```

发出的消息始终带项目链接：`webhook` 渠道在 JSON 里多一个 `project_url` 字段，`discord` / `telegram` 的正文末尾多一行链接。链接前缀取自服务端启动参数 `--public-url`（或环境变量 `CAIRN_PUBLIC_URL`），未设置时退化为相对路径 `/projects/{project_id}`。

---

### Models

#### GET /api/models

返回全部模型，按 `priority`、`name` 升序。

#### POST /api/models

新建模型。名称重复返回 `409`，字段不合法返回 `422`。

Body：

```json
{
  "name": "claudecode_deepseek-v4-pro",
  "type": "claudecode",
  "task_types": ["bootstrap", "reason", "explore"],
  "max_running": 2,
  "priority": 0,
  "env": {
    "ANTHROPIC_MODEL": "deepseek-v4-pro",
    "ANTHROPIC_BASE_URL": "https://api.deepseek.com/anthropic",
    "ANTHROPIC_AUTH_TOKEN": "password"
  }
}
```

#### PUT /api/models

以整份快照替换模型集合：未出现的名称被删除，出现的名称被新增或更新，单事务提交。名称重复返回 `422`。

Body：

```json
{ "models": [ { "name": "...", "type": "...", "task_types": [], "max_running": 1, "priority": 0, "env": {} } ] }
```

#### PUT /api/models/{name}

更新单个模型，允许改名（`body.name` 与路径不同，冲突时返回 `409`）。模型不存在返回 `404`。

#### GET /api/load

返回全局在跑负载，由未过期的租约推导（过期租约先清理）。dispatcher 每轮调度前读取，多个 dispatcher 据此共享同一份配额。

响应：

```json
{
  "running_tasks": 2,
  "running_projects": 1,
  "projects": { "proj_001": 2 },
  "workers": { "claudecode_deepseek-v4-pro": 2 }
}
```

#### POST /api/models/{name}/test

用 dispatcher 自己的 worker 健康检查探测该模型，请求由 **server 主机** 发起（可能与 dispatcher 主机不同），默认超时 10 秒，可用 `timeout` 查询参数调整（上限 60）。模型不存在返回 `404`，环境变量缺失返回 `422`。

响应：

```json
{
  "ok": true,
  "status": 200,
  "detail": "",
  "endpoint": "in-process API ping",
  "duration_ms": 143
}
```

#### DELETE /api/models/{name}

删除模型。模型不存在返回 `404`。

---

### MCP

#### GET /api/mcp

返回全部 MCP 服务器，按 `name` 升序。

#### POST /api/mcp

新建，返回 `201`。重名返回 `409`，字段不合法返回 `422`。

Body：

```json
{ "name": "fs", "type": "stdio", "command": "npx", "args": ["-y", "server"], "env": {}, "url": "", "headers": {} }
```

#### PUT /api/mcp

整体替换，供 dispatcher seed 使用。Body 为 `{"servers": [...]}`；缺 `servers` 或名单内重名返回 `422`，空数组清空整表。

#### PUT /api/mcp/{name}

更新，允许改名。不存在返回 `404`，改成已存在的名字返回 `409`。

#### DELETE /api/mcp/{name}

删除。不存在返回 `404`。

---

### Projects

#### GET /api/projects

返回所有项目列表，含元信息和统计摘要，不含图数据。

响应：

```json
[
  {
    "id": "proj_001",
    "title": "xx渗透测试",
    "status": "active",
    "bootstrap_enabled": true,
    "created_at": "2026-03-21T10:00:00Z",
    "reason": {
      "worker": "dispatcher-worker-A",
      "trigger": "new_facts",
      "started_at": "2026-03-21T10:06:00Z",
      "last_heartbeat_at": "2026-03-21T10:06:03Z"
    },
    "fact_count": 8,
    "intent_count": 5,
    "working_intent_count": 2,
    "unclaimed_intent_count": 1,
    "hint_count": 3
  }
]
```

---

#### POST /api/projects

创建新项目。`origin` 和 `goal` 写入 `facts` 作为特殊 Fact。`hints` 可选。`bootstrap_enabled` 可选，默认为 `true`；为 `false` 时消费者跳过 bootstrap。即使为 `true`，消费者没有 bootstrap 能力时也可直接进入 reason。`max_steps` 可选，为正整数时限制该项目可声明的 Intent 总数，`null` 或缺省表示不限制。

Body：

```json
{
  "title": "xx渗透测试",
  "origin": "目标 http://192.168.1.10",
  "goal": "拿到 flag",
  "bootstrap_enabled": true,
  "max_steps": 20,
  "hints": [
    { "content": "优先看 web 服务", "creator": "human" },
    { "content": "注意 80 端口", "creator": "human" }
  ]
}
```

---

#### POST /api/projects/{project_id}/fork

以源项目的 `origin`、`goal`、选中的或自定义的 `hints`、`bootstrap_enabled` 和 `max_steps` 新建一个项目。不复制事实（除 `origin`/`goal`）与意图，hint id 按新项目重新编号，内容与作者保留或采用请求覆盖，创建时间取当前时间。源项目不存在返回 `404`。

Body（可省略）：

```json
{
  "title": "retry",
  "origin": "目标 http://192.168.1.20",
  "goal": "拿到 admin 权限",
  "hint_ids": ["h001"],
  "hints": [
    { "content": "优先看 web 服务", "creator": "human" }
  ]
}
```

`title` 缺省或全空白时取 `<源标题> (fork)`。`origin`、`goal` 缺省时沿用源项目对应内容，传入全空白字符串返回 `422`。`hints` 与 `hint_ids` 不可同时传入（同时传入返回 `422`）：传入 `hints` 时以该列表作为新项目全部提示（空数组表示不带任何提示，单条 `content`/`creator` 全空白返回 `422`）；未传 `hints` 时按 `hint_ids` 处理——缺省时复制全部 hint，空数组表示一个也不复制，未知 id、重复 id 或全空白 id 返回 `422`。响应为 `201` 与新项目详情。

#### GET /api/projects/{project_id}

返回项目完整数据，包含 facts、intents、hints。

响应：

```json
{
  "project": {
    "id": "proj_001",
    "title": "xx渗透测试",
    "status": "active",
    "bootstrap_enabled": true,
    "created_at": "2026-03-21T10:00:00Z",
    "reason": {
      "worker": "dispatcher-worker-A",
      "trigger": "new_facts",
      "started_at": "2026-03-21T10:06:00Z",
      "last_heartbeat_at": "2026-03-21T10:06:03Z"
    }
  },
  "facts": [
    { "id": "origin", "description": "目标 http://192.168.1.10" },
    { "id": "goal",   "description": "拿到 flag" },
    { "id": "f001",   "description": "发现开放端口 22/80/443" }
  ],
  "intents": [
    {
      "id": "i001",
      "from": ["origin"],
      "to": "f001",
      "description": "nmap 全端口扫描",
      "creator": "agent-A",
      "worker": "agent-A",
      "last_heartbeat_at": "2026-03-21T10:02:00Z",
      "created_at": "2026-03-21T10:01:00Z",
      "concluded_at": "2026-03-21T10:02:00Z"
    },
    {
      "id": "i002",
      "from": ["f001"],
      "to": null,
      "description": "http 服务探测与目录扫描",
      "creator": "agent-A",
      "worker": "agent-B",
      "last_heartbeat_at": "2026-03-21T10:04:00Z",
      "created_at": "2026-03-21T10:03:00Z",
      "concluded_at": null
    }
  ],
  "hints": [
    { "id": "h001", "content": "优先看 web 服务", "creator": "human", "created_at": "2026-03-21T10:00:00Z" },
    { "id": "h002", "content": "注意 80 端口", "creator": "human", "created_at": "2026-03-21T10:00:00Z" }
  ]
}
```

---

#### DELETE /api/projects/{project_id}

删除项目及其所有数据。

如果某个 Dispatcher 仍持有该项目对应的运行容器，容器不由 Server 直接管理；Dispatcher 在后续轮询中发现项目已不存在后，会把该项目视为 `deleted`，取消本地仍在运行的任务，并删除对应的 orphan 容器。

---

#### PUT /api/projects/{project_id}/title

修改项目标题。该操作不改变项目图，也不影响 `reason` lease、open intent claim 或项目状态；无论项目当前是 `active`、`stopped` 还是 `completed`，都允许修改标题。

Body：

```json
{
  "title": "xx渗透测试（复盘）"
}
```

响应：

```json
{
  "id": "proj_001",
  "title": "xx渗透测试（复盘）",
  "status": "completed",
  "created_at": "2026-03-21T10:00:00Z",
  "reason": null
}
```

---

#### PUT /api/projects/{project_id}/status

更新项目状态。仅允许 `active` 和 `stopped` 之间切换。`completed` 项目不可通过该接口再次变更状态；若需要撤销完成态，必须调用专用的 `reopen` 接口。`blocked` 可以通过该接口恢复到 `active` 或切到 `stopped`。该接口属于项目管理操作，不属于探索写操作。

当项目切到 `stopped` 时，Server 会立即把所有尚无结论的 Intent 的 `worker` 清空为 `null`，并把 `project.reason` 清空，使这些 claim 立刻失效。这样项目恢复后可以马上重新认领，不必等待超时。`stopped` 的语义是硬停止：Server 负责拒绝后续探索写操作并清空 open intent claim / reason lease；消费者拿到这个信号后应立刻取消本地仍在运行的任务，并停止对应项目容器。

已知问题：当前协议里，Intent 级只保存“当前 claim 持有者”这一份信息，也就是 `intent.worker`。因此项目一旦被切到 `stopped`，这些 open intent 的 `worker` 会被立即清空；停止后从项目详情里将无法直接看出“该 intent 在停止前最后是由哪个 worker 在推进”。后续可以考虑增加类似 `worker_history` 的 Intent 级历史字段来保留这部分可见性，但当前版本尚未实现。

Body：

```json
{
  "status": "stopped"
}
```

响应：

```json
{
  "id": "proj_001",
  "title": "xx渗透测试",
  "status": "stopped",
  "created_at": "2026-03-21T10:00:00Z",
  "reason": null
}
```

---

#### PUT /api/projects/{project_id}/max_steps

设置或清除项目的 Intent 步数预算。`max_steps` 为正整数，`null` 表示不限制。`completed` 项目返回 `409`。

如果项目因预算耗尽处于 `blocked`，且新上限大于当前已声明的 Intent 数（或改为不限制），项目自动回到 `active`；反之，若 `active` 项目修改上限后已无未结论 Intent，则立即置为 `blocked`。

Body：

```json
{
  "max_steps": 40
}
```

响应为更新后的项目元数据。若此次修改使状态变为 `blocked` 或解除 `blocked`，会分别发出 `project_blocked` / `project_resumed` 通知。

---

#### POST /api/projects/{project_id}/reason/claim

认领项目级 `reason` lease。它不属于图，不产生 Intent/Fact，只表示“当前有人正在对整个项目做一次 `reason` 判断”。单个项目同一时刻最多只能有一个 `reason` lease。

若当前 `project.reason` 为空，则 claim 成功并写入 `worker`、`trigger`、`started_at`、`last_heartbeat_at`。若当前已被其他消费者占用且未超时，返回 409。若当前已被同一 `worker` 占用，则幂等返回当前状态。该接口属于探索写操作，仅 `active` 或 `blocked` 项目允许；`stopped` 或 `completed` 返回 403。

Body：

```json
{
  "worker": "dispatcher-worker-A",
  "trigger": "new_facts"
}
```

响应：

```json
{
  "id": "proj_001",
  "title": "xx渗透测试",
  "status": "active",
  "created_at": "2026-03-21T10:00:00Z",
  "reason": {
    "worker": "dispatcher-worker-A",
    "trigger": "new_facts",
    "started_at": "2026-03-21T10:06:00Z",
    "last_heartbeat_at": "2026-03-21T10:06:00Z"
  }
}
```

---

#### POST /api/projects/{project_id}/reason/heartbeat

当前 `worker` 对项目级 `reason` lease 续约，更新 `last_heartbeat_at`。仅当前持有该 lease 的 `worker` 可以续约；若当前无人持有，返回 409；若被其他消费者占用且未超时，返回 409。该接口属于探索写操作，仅 `active` 或 `blocked` 项目允许；`stopped` 或 `completed` 返回 403。

Body：

```json
{
  "worker": "dispatcher-worker-A"
}
```

---

#### POST /api/projects/{project_id}/reason/release

当前 `worker` 主动释放项目级 `reason` lease，使其立刻回到无人执行 `reason` 的状态。仅当前持有者本人可以释放；若当前已为空，则幂等返回当前状态；若被其他消费者占用且未超时，返回 409。该接口属于探索写操作，仅 `active` 或 `blocked` 项目允许；`stopped` 或 `completed` 返回 403。

Body：

```json
{
  "worker": "dispatcher-worker-A"
}
```

---

### Hints

#### POST /api/projects/{project_id}/hints

向项目补充一条策略提示。Hint 属于图外输入写操作，`active`、`stopped` 和 `completed` 项目均允许。

Body：

```json
{
  "content": "尝试文件上传绕过",
  "creator": "agent-A"
}
```

---

### Intents

#### POST /api/projects/{project_id}/intents

从某个 Fact 出发声明探索意图，产生一条尚无结论的 Intent。可选择只声明，或声明并同时认领。Intent 属于探索写操作，仅 `active` 或 `blocked` 项目允许；`stopped` 或 `completed` 返回 403。

当项目设置了 `max_steps` 且已声明的 Intent 数已达上限时，返回 `403`，并在已无未结论 Intent 时把项目置为 `blocked`。`blocked` 项目仍可对已有未结论 Intent 做 heartbeat / conclude，也可 complete，但不能声明新 Intent。

Body：

```json
{
  "from": ["f001"],
  "description": "http 服务探测与目录扫描",
  "creator": "agent-A",
  "worker": null
}
```

`from` 为数组，至少包含一个 Fact id。`worker` 可为 `null` 或等于 `creator`；`null` 表示只声明不认领，等于 `creator` 表示声明并立即认领。多个 Fact 共同驱动同一次探索时，全部列入 `from`，完整保留因果关系。例如：

`from` 不能包含 `goal`。

`asset_ids` 可选，用于把 Intent 锚定到具体资产（见 Assets 一节）；未知资产 id 返回 `404`。

服务端不校验 `description` 的业务语义，因此像 `description = "bootstrap"` 这样的保留 intent 也只是普通 Intent。是否把它解释为“项目最初阶段的直接推进尝试”，由消费者自己约定。

```json
{
  "from": ["f002", "f004"],
  "description": "用 f004 获取的凭据登录 f002 发现的后台",
  "creator": "agent-A",
  "worker": "agent-A"
}
```

响应：新创建的 Intent 对象。

---

#### POST /api/projects/{project_id}/intents/{intent_id}/heartbeat

消费者上报存活，更新 `worker` 和 `last_heartbeat_at`。仅对尚无结论的 Intent 有效。该接口用于续约，或在某条 Intent 已超时变为未认领后重新接手。若当前 `worker` 为 `null`，任意消费者可通过 heartbeat 认领；若当前 `worker` 已被其他消费者占用且未超时，返回 409。Heartbeat 属于探索写操作，仅 `active` 或 `blocked` 项目允许；`stopped` 或 `completed` 返回 403。

消费者通常会按固定心跳周期继续 heartbeat 或轮询项目；项目进入 `stopped` 或 `completed` 后，继续 heartbeat 会返回 403，而轮询读取会看到项目 `status` 变化。由于 Server 在 `stopped` 时会立即清空 open intent 的 `worker`，消费者应把它当作硬停止信号，尽快终止本地推进，而不是继续依赖旧 claim。

Body：

```json
{
  "worker": "agent-B"
}
```

---

#### POST /api/projects/{project_id}/intents/{intent_id}/release

当前 `worker` 主动释放一条尚无结论的 Intent，使其回到未认领状态，供其他消费者立即接手。仅当前 `worker` 本人可以释放；若被其他消费者占用且未超时，返回 409。若该 Intent 当前已未认领，则幂等返回当前状态。`last_heartbeat_at` 保留，不清空。Release 属于探索写操作，仅 `active` 或 `blocked` 项目允许；`stopped` 或 `completed` 返回 403。

Body：

```json
{
  "worker": "agent-B"
}
```

响应：更新后的 Intent 对象。

---

#### POST /api/projects/{project_id}/intents/{intent_id}/conclude

探索结束，产出新 Fact 并将 Intent 结论落定。原子操作。仅对尚无结论的 Intent 有效。claim 规则与 heartbeat 相同：未认领可直接 conclude；由当前 `worker` conclude；若被其他消费者占用且未超时，返回 409。Conclude 属于探索写操作，仅 `active` 或 `blocked` 项目允许；`stopped` 或 `completed` 返回 403。

`worker` 写入后永久保留，标识本次结论由谁产出。

Body：

```json
{
  "worker": "agent-B",
  "description": "80端口运行 nginx 1.18，存在目录遍历"
}
```

响应：

```json
{
  "fact": {
    "id": "f002",
    "description": "80端口运行 nginx 1.18，存在目录遍历"
  },
  "intent": {
    "id": "i002",
    "from": ["f001"],
    "to": "f002",
    "description": "http 服务探测与目录扫描",
    "creator": "agent-A",
    "worker": "agent-B",
    "last_heartbeat_at": "2026-03-21T10:05:00Z",
    "created_at": "2026-03-21T10:03:00Z",
    "concluded_at": "2026-03-21T10:05:00Z"
  }
}
```

---

#### POST /api/projects/{project_id}/complete

消费者判断某些 Facts 共同满足 goal 后调用，声明项目完成。原子操作。Complete 属于探索写操作，仅 `active` 或 `blocked` 项目允许；`stopped` 或 `completed` 返回 403。

创建一条 `from` 指向所列 Facts、`to` 指向 `goal` 的已结论 Intent。完成声明无探索过程，服务端将 `creator` 和 `worker` 均设为请求中的 `worker` 值。Project 状态变为 `completed`，并立即清空当前 `project.reason`。

如果后续外部验证发现这次完成判断有误，可再调用 `POST /api/projects/{project_id}/reopen` 撤销这条完成边，并把纠错信息写成新的 Fact 后继续探索。

`from` 不能包含 `goal`。

Body：

```json
{
  "from": ["f007", "f012", "f015"],
  "description": "三个 shell 均已获取，满足 goal 要求",
  "worker": "agent-A"
}
```

---

#### POST /api/projects/{project_id}/reopen

外部确认项目其实尚未完成时，显式撤销当前完成态。该接口属于项目管理操作，不属于探索写操作；仅 `completed` 项目允许调用。

服务端会：

- 找到当前唯一一条 `to=goal` 的完成边
- 读取它原本的 `from`
- 删除这条完成边，不保留“曾完成过一次”的图内历史
- 新建一个普通 Fact，内容为调用者提供的客观纠错说明
- 新建一条已结论 Intent，`description` 固定为 `external_feedback`，其 `from` 继承原完成边的 `from`，`to` 指向这个新 Fact
- 将 `creator` 和 `worker` 都写为请求中的 `creator`
- 将项目状态改回 `active`
- 清空当前 `project.reason`

这适合诸如“提交的 flag 是错的，需要继续寻找正确 flag”这类图外反馈。反馈本身被记成图中的新 Fact，而 `reopen` 只是触发这次改写的控制动作。

Body：

```json
{
  "description": "flag FLAG{fake} 是错误的，需要继续寻找正确 flag",
  "creator": "judge"
}
```

响应：

```json
{
  "project": {
    "id": "proj_001",
    "title": "xx渗透测试",
    "status": "active",
    "created_at": "2026-03-21T10:00:00Z",
    "reason": null
  },
  "fact": {
    "id": "f016",
    "description": "flag FLAG{fake} 是错误的，需要继续寻找正确 flag"
  },
  "intent": {
    "id": "i021",
    "from": ["f008"],
    "to": "f016",
    "description": "external_feedback",
    "creator": "judge",
    "worker": "judge",
    "last_heartbeat_at": "2026-03-21T10:10:00Z",
    "created_at": "2026-03-21T10:10:00Z",
    "concluded_at": "2026-03-21T10:10:00Z"
  }
}
```

---

### Assets

资产是探索写操作的旁路图：它不改变 Fact / Intent 语义，只记录“存在什么”以及“哪些方向碰过它”。以下接口对 UI 与 dispatcher 直接开放；若请求带 `Authorization: Bearer <agent token>`，则按 token 作用域收紧。

Agent token 由 dispatcher 在每个任务开始时申请，6 小时内有效，作用于单个项目；带 token 的写请求只能锚定到自己租约下的 Intent，`source` 取 token 的 worker，且不允许删除资产。

资产在其他接口中的体现：`GET /api/projects/{project_id}` 的 `assets` 字段返回全部资产；Fact 与 Intent 带 `asset_ids`；conclude 时 Intent 的锚定资产继承到它产出的 Fact；fork 复制资产图（含父子关系）但不复制锚定；导出 YAML 增加 `assets` 段（含 coverage 汇总）。

#### GET /api/projects/{project_id}/assets

返回项目资产及覆盖统计。查询参数：`kind`、`coverage`（`all` / `untested` / `in_progress` / `tested`）、`q`（对 value 与 kind 的不区分大小写子串）、`limit`。`coverage` 统计始终基于全部资产，不受过滤影响。

```json
{
  "assets": [
    {
      "id": "a002",
      "kind": "subdomain",
      "value": "a.example.com",
      "parent_id": "a001",
      "attrs": { "banner": "nginx" },
      "source": "explorer@node-a",
      "created_at": "2026-03-21T10:01:00Z",
      "updated_at": "2026-03-21T10:01:00Z",
      "intent_ids": ["i001"],
      "fact_ids": ["f002"],
      "coverage": "tested"
    }
  ],
  "coverage": { "total": 2, "tested": 1, "in_progress": 0, "untested": 1 },
  "kinds": ["root_domain", "subdomain", "ip", "service", "app", "endpoint"]
}
```

#### POST /api/projects/{project_id}/assets

创建或刷新一个资产（upsert）。已存在同 `(kind, value)` 时合并 `attrs`、更新 `updated_at`，不新建行；新建返回 `201`，刷新返回 `200`。

```json
{ "kind": "subdomain", "value": "a.example.com", "attrs": { "banner": "nginx" } }
```

`intent_ids` / `fact_ids` 可选，用于锚定；带 agent token 时忽略请求里的这两个字段，只锚定 token 对应的 Intent。`kind` 不在枚举内、`value` 为空或格式不合法返回 `422`；`parent_id` / `intent_ids` / `fact_ids` 指向不存在的行返回 `404`。

#### GET /api/projects/{project_id}/assets/{asset_id}

返回单个资产（含锚定与 coverage）。不存在返回 `404`。

#### DELETE /api/projects/{project_id}/assets/{asset_id}

删除资产及其锚定，子资产的 `parent_id` 置空。返回 `204`。带 agent token 时返回 `403`。

#### POST /api/projects/{project_id}/intents/{intent_id}/agent_token

为持有该 Intent 租约的 worker 签发资产 token。claim 规则与 heartbeat 相同，被他人占用返回 `409`。

#### POST /api/projects/{project_id}/reason/agent_token

为持有项目 reason 租约的 worker 签发资产 token（不绑定 Intent）。未持有租约返回 `409`。

两个 token 接口的响应：

```json
{
  "token": "…",
  "project_id": "proj_001",
  "intent_id": "i001",
  "worker": "explorer@node-a",
  "expires_at": "2026-03-21T16:00:00Z"
}
```

---

### 导出

#### GET /api/projects/{project_id}/export?format=yaml

返回项目图的 YAML 结构化快照，供消费者读取。不含 `last_heartbeat_at`。尚无结论的 Intent（`to=null`）出现在 YAML 中，`worker` 字段直接反映当前是否有消费者在处理。`project.reason` 不在导出中出现，因为它是项目级协调状态，不属于事实图。读取时服务端仍会执行超时清理，因此导出结果反映的是清理后的当前状态。`created_at` 和 `concluded_at` 按服务端当前时区格式化为 `YYYY-MM-DD HH:mm:ss`。

```yaml
project:
  title: "xx渗透测试"
  origin: "目标 http://192.168.1.10"
  goal: "拿到 flag"
  bootstrap_enabled: true

hints:
  - content: "优先看 web 服务"
    creator: "human"
    created_at: "2026-03-21 18:00:00"
  - content: "注意 80 端口"
    creator: "human"
    created_at: "2026-03-21 18:00:00"

facts:
  - id: origin
    description: "目标 http://192.168.1.10"
  - id: goal
    description: "拿到 flag"
  - id: f001
    description: "发现开放端口 22/80/443"
  - id: f002
    description: "80端口运行 nginx 1.18，存在目录遍历"
  - id: f003
    description: "遍历发现 /backup/db.sql，包含用户表"
  - id: f004
    description: "获得凭据 admin/passwd123"
  - id: f005
    description: "ssh 登录失败，凭据不通用"
  - id: f006
    description: "web后台登录成功，发现文件上传功能"
  - id: f007
    description: "上传 webshell 成功，获得 www-data shell"
  - id: f008
    description: "在 /var/www/html/flag.txt 找到 flag{abc123}"

intents:
  - from: [origin]
    to: f001
    description: "nmap 全端口扫描"
    creator: "agent-A"
    worker: "agent-A"
    created_at: "2026-03-21 18:01:00"
    concluded_at: "2026-03-21 18:02:00"

  - from: [f001]
    to: f002
    description: "http 服务探测与目录扫描"
    creator: "agent-A"
    worker: "agent-B"
    created_at: "2026-03-21 18:02:00"
    concluded_at: "2026-03-21 18:04:00"

  - from: [f002]
    to: f003
    description: "利用目录遍历下载 /backup/db.sql"
    creator: "agent-B"
    worker: "agent-B"
    created_at: "2026-03-21 18:04:00"
    concluded_at: "2026-03-21 18:05:00"

  - from: [f003]
    to: f004
    description: "解析 db.sql 提取用户凭据"
    creator: "agent-A"
    worker: "agent-A"
    created_at: "2026-03-21 18:05:00"
    concluded_at: "2026-03-21 18:05:30"

  - from: [f004]
    to: f005
    description: "尝试 ssh 登录"
    creator: "agent-A"
    worker: "agent-C"
    created_at: "2026-03-21 18:05:30"
    concluded_at: "2026-03-21 18:06:00"

  - from: [f002, f004]
    to: f006
    description: "用 f004 获取的凭据登录 f002 发现的后台"
    creator: "agent-A"
    worker: "agent-B"
    created_at: "2026-03-21 18:05:30"
    concluded_at: "2026-03-21 18:06:00"

  - from: [f006]
    to: f007
    description: "上传 php webshell 绕过扩展名检测"
    creator: "agent-B"
    worker: "agent-B"
    created_at: "2026-03-21 18:06:00"
    concluded_at: "2026-03-21 18:07:00"

  - from: [f007]
    to: f008
    description: "在 shell 中搜索 flag 文件"
    creator: "agent-B"
    worker: "agent-A"
    created_at: "2026-03-21 18:07:00"
    concluded_at: "2026-03-21 18:08:00"

  - from: [f008]
    to: goal
    description: "flag{abc123} 满足 goal 要求"
    creator: "agent-A"
    worker: "agent-A"
    created_at: "2026-03-21 18:08:00"
    concluded_at: "2026-03-21 18:08:01"
```

尚无结论的 Intent 示例（`worker` 不为 null 表示有消费者正在处理）：

```yaml
  - from: [f003]
    to: null
    description: "尝试利用目录遍历读取敏感文件"
    creator: "agent-A"
    worker: "agent-C"
    created_at: "2026-03-21 18:09:00"
    concluded_at: null
```

---

#### GET /api/projects/{project_id}/export?format=timeline

返回项目的时间线纯文本，按事件发生时间排序。YAML 快照展示图的结构拓扑，timeline 展示事件的先后顺序和因果链，两者互补。事件类型包括 `PROJECT CREATED`、`HINT`、`INTENT DECLARED`、`INTENT CONCLUDED`、`PROJECT COMPLETED`。若项目曾经完成后又被 `reopen`，由于旧的 `goal` 边已被撤销，timeline 中不会保留之前那次 `PROJECT COMPLETED` 事件。

---

## 消费者典型使用流程

```
1. 读取结构化项目数据
   用于调度、状态判断、intent 选择与协议写回

2. GET /api/projects/{id}/export?format=yaml
   读取图快照（仅供 Dispatcher 渲染给 Agent）

3. 若项目仍处于最初阶段：
   典型判定是 facts 只有 `origin` 和 `goal`，且没有普通 intent；
   某些消费者会允许“没有任何 intent”，或“只存在保留 bootstrap intent”都视为初始态
   若 `project.bootstrap_enabled=false`，或消费者不具备 bootstrap 能力，则直接进入 reason；
   a. 若尚不存在保留 bootstrap intent：
      POST /api/projects/{id}/intents
        { from: ["origin"], description: "bootstrap", creator: "dispatcher.bootstrap", worker: null }
   b. POST /api/projects/{id}/intents/{intent_id}/heartbeat
        { worker: "dispatcher-worker-A" }
      认领成功后，直接做一轮 `bootstrap`
   c. 推进过程中持续 heartbeat
   d. 若拿到了关键证明性事实：
      POST /api/projects/{id}/intents/{intent_id}/conclude
        { worker: "dispatcher-worker-A", description: "发现登录页存在默认口令 admin:admin" }
      若该新 fact 已足以满足 goal，也可继续：
      POST /api/projects/{id}/complete
        { from: ["新写入的 fact id"], description: "为什么该事实已足以满足 goal", worker: "dispatcher-worker-A" }
   e. 若本轮 bootstrap 失败且需要放弃：
      POST /api/projects/{id}/intents/{intent_id}/release
        { worker: "dispatcher-worker-A" }
   f. 回到步骤 1

4. 若图中存在未认领的普通 Intent（worker=null）：
   a. 选择一条可认领 Intent
   b. POST /api/projects/{id}/intents/{intent_id}/heartbeat
        { worker: "dispatcher-worker-A" }
      认领成功后，派发一次 `explore`
   c. 探索过程中持续 heartbeat
   d. 探索成功时：
      POST /api/projects/{id}/intents/{intent_id}/conclude
        { worker: "dispatcher-worker-A", description: "发现 /search 参数存在报错注入" }
   e. 若探索失败且需要放弃：
      POST /api/projects/{id}/intents/{intent_id}/release
        { worker: "dispatcher-worker-A" }
   f. 回到步骤 1

5. 若图中没有未认领 Intent：
   a. POST /api/projects/{id}/reason/claim
        { worker: "dispatcher-worker-A", trigger: "new_facts" }
      认领成功后，派发一次 `reason`
   b. 推进过程中持续 POST /api/projects/{id}/reason/heartbeat
        { worker: "dispatcher-worker-A" }
   c. 若 `reason` 返回完成结论：
      POST /api/projects/{id}/complete
        { from: ["f008"], description: "flag{abc} 满足 goal 要求", worker: "dispatcher-worker-A" }
      流程结束
   d. 若 `reason` 返回新的 intent：
      POST /api/projects/{id}/intents
        { from: ["f003"], description: "尝试 SQL 注入", creator: "dispatcher-worker-A", worker: null }
      然后 POST /api/projects/{id}/reason/release
        { worker: "dispatcher-worker-A" }
   e. 若 `reason` 未返回完成结论，也未返回新 intent：
      POST /api/projects/{id}/reason/release
        { worker: "dispatcher-worker-A" }
      本轮不写图
   f. 若 `reason` 执行失败、超时或需要放弃：
      POST /api/projects/{id}/reason/release
        { worker: "dispatcher-worker-A" }
   g. 回到步骤 1

6. 若项目已 `completed`，但图外验证确认之前的完成判断有误：
   a. POST /api/projects/{id}/reopen
        { description: "flag FLAG{fake} 是错误的，需要继续寻找正确 flag", creator: "judge" }
   b. 项目回到 `active`，图中新增一条 `external_feedback` 结论边和一个纠错 Fact
   c. 回到步骤 1
```
