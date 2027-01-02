# 房间实时推送协议（WebSocket）

本文档描述房间内所有人共享的实时通道，供前端重写时对接。

核心思路：**命令走 REST，进展走 WebSocket**。`/chat`、`/kp-turn`、`/kp-stop` 提交后立即返回，KP 的所有进展（新消息、流式文字、点名、等待进度、一段结束）都通过本通道广播给房间内每个在线的人。WebSocket 是只读推送通道，客户端发来的任何数据帧都会被服务端丢弃。

实现位置：`internal/handlers/realtime_hub.go`（事件缓冲与广播）、`internal/handlers/session_ws.go`（握手与保活）。

## 1. 连接

```
GET /api/sessions/:id/ws?token=<JWT>&since=<N>&epoch=<E>
```

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `token` | 是 | 登录 JWT。浏览器的 `WebSocket` 构造函数不能自定义请求头，所以只能走查询参数（也支持 `Authorization: Bearer` 头，供非浏览器客户端使用）。 |
| `since` | 否 | 客户端已处理的最大持久事件 `seq`。首次连接不带或传 0。必须是非负整数，否则返回 400。 |
| `epoch` | 否 | 上次收到的 `hello.epoch`。首次连接不带。 |

升级之前的失败都是普通 JSON 错误（`{"error": "..."}`），此时还没有 WebSocket：

| 状态码 | 含义 |
| --- | --- |
| 400 | `since` 不是合法整数 |
| 401 | 未提供或无效的 token |
| 403 | 账号被封禁，或有密码房间且你不是成员/管理员 |
| 404 | 房间不存在 |

权限口径与 `GET /messages` 一致：无密码房间所有登录用户可订阅；有密码房间仅成员和管理员可订阅。

来源校验：请求没有 `Origin` 头（非浏览器客户端）直接放行；有 `Origin` 时要求其 host 与请求的 `Host` 相同，否则 403。反向代理必须原样透传 `Host` 头。

安全提示：token 会出现在 URL 里，反向代理和访问日志可能记录它。生产环境的代理请对该路径脱敏查询串。

## 2. 帧格式

所有帧都是 JSON 文本帧：

```json
{"seq": 12, "type": "message_new", "data": { ... }}
```

| 字段 | 说明 |
| --- | --- |
| `seq` | 持久事件的序号，每个房间从 1 开始严格递增。临时事件和 `hello`/`resync` 为 `0`。 |
| `type` | 事件类型，见第 5 节。未知类型请忽略，不要报错（便于以后加事件）。 |
| `data` | 事件载荷，结构随 `type` 而定。 |

两类事件：

- **持久事件**（`seq > 0`）：服务端保留最近 256 条，断线重连后可按 `since` 补发。
- **临时事件**（`seq = 0`）：只广播给当前在线的连接，不缓冲、不补发。断线期间发生的临时事件就丢了。

客户端只用持久事件推进 `lastSeq`；收到 `seq = 0` 的帧**不要**更新 `lastSeq`。

## 3. hello 与 resync

### hello

升级成功后的**第一帧**一定是 `hello`：

```json
{"seq": 0, "type": "hello", "data": {"epoch": "k3j9...", "seq": 42, "heartbeat_timeout_ms": 60000}}
```

- `epoch`：服务端进程启动时生成的随机串，**服务重启后会变**。重启会丢掉内存里的事件缓冲，旧 `seq` 不再可比。
- `seq`：此刻房间已发布的最大持久事件序号。
- `heartbeat_timeout_ms`：客户端等待下一帧的最长时间，单位为毫秒。

### resync

紧跟在 `hello` 之后，服务端会在以下任一情况发送 `resync`（`data` 为空对象），**并且不重放任何事件**，之后直接进入实时推送：

1. 你带了 `epoch`，且与服务端当前 `epoch` 不同（服务重启过）。
2. 缓冲里的事件不足以补齐你错过的部分：`since > 0` 且你要的下一条（`since + 1`）已不在缓冲里——被挤出 256 条窗口，或房间缓冲因空闲被回收过。
3. `since` 比服务端当前的最大 `seq` 还大（游标非法，例如前端缓存了另一个房间或另一次部署的值）。

收到 `resync` 的意思是：**本地状态可能缺事件，请重新拉全量**：

- `GET /api/sessions/:id/messages`
- `GET /api/sessions/:id/chat-status`

然后用 `hello.seq` 作为新的 `lastSeq`（`resync` 之后到达的实时事件 `seq` 都大于它），把 `hello.epoch` 存下来。

没有 `resync` 时，`hello` 之后是 `seq > since` 的缓冲事件（按 `seq` 升序），之后无缝衔接实时事件，不丢不重。

## 4. 保活与重连

### 保活

- 服务端每 15 秒发一个 WebSocket ping，浏览器自动回 pong。服务端连续 60 秒收不到 pong 就断开连接。
- 浏览器脚本看不到 ping，所以服务端同时发送 `{"seq":0,"type":"heartbeat","data":{}}`。心跳只发给当前连接，不占房间序号，不补发，不触发页面更新。
- 客户端从 `hello` 开始计时，收到心跳或业务帧都重新计时。超过 `heartbeat_timeout_ms` 没有收到任何帧时，主动关闭旧连接并带原游标重连，不等 `onclose`。
- 客户端**不需要**发送任何应用层心跳。客户端发的文本/二进制帧会被丢弃，单帧超过 1 KiB 会被断开。
- 服务端写每帧有 10 秒写超时。

### 慢消费者

每个连接在服务端有 64 条待发送队列。队列写满（客户端读得太慢）时，服务端直接断开该连接（关闭码 1013 `try again later`），**不会**拖慢 KP 流程和其他人。客户端按下面的流程带 `since` 重连即可补齐。

### 重连流程

客户端需要持久保存两个值：`lastSeq`（已处理的最大持久事件 seq，初值 0）和 `epoch`（最近一次 `hello.epoch`，初值空）。

1. 连接断开（`onclose`，无论原因）后，等待退避时间再重连。建议指数退避：1s、2s、4s…上限 15s，成功收到 `hello` 后复位。
2. 重连 URL 带上 `since=<lastSeq>&epoch=<epoch>`。
3. 收到 `hello`：保存 `epoch`。
4. 接下来：
   - 收到 `resync`：重新拉 `/messages` 与 `/chat-status`，整体替换本地状态，`lastSeq = hello.seq`。
   - 否则：依次处理补发的持久事件，每处理一条 `lastSeq = event.seq`。
5. 之后正常处理实时事件。

认证失败（握手返回 401/403/404）不要无限重试：401 回登录页，403/404 退出房间页。

### 首次连接与幂等

首次连接（不带 `since`）也会收到缓冲内的持久事件（最多 256 条），这些消息和 `GET /messages` 的内容会重叠。推荐顺序：**先建立 WebSocket，再拉 `/messages`**（避免两者之间漏事件），并让所有事件处理按 `message.id` 幂等（有则更新，无则插入）。同理，重连后同一条消息可能既被 `/messages` 返回又被补发，也靠幂等去重。

首次连接的客户端也可以直接丢弃 `seq <= hello.seq` 的补发事件：它们发生在快照之前，已经包含在随后拉取的全量数据里。快照期间到达的 `seq > hello.seq` 的事件先缓冲，快照应用后再依次应用。

### 其他说明

- 同一用户开多个标签页是多个独立订阅，互不影响。
- 房间没有任何订阅者且空闲 10 分钟后，服务端会回收该房间的缓冲；重建后 `seq` 接着往下数而不是回到 1，所以不会出现新事件的 `seq` 小于等于旧游标的情况。已经追平的客户端重连不受影响；错过了被回收的事件的客户端会得到 `resync`。

## 5. 事件目录

### 路由原则

**前端按 `message.id` 路由事件，不依赖到达顺序。** 流式文字（临时事件）和落库后的更新（持久事件）可能交错到达，渲染时以 `message_id` / `id` 找到对应的消息气泡，再决定如何合并。

### 持久事件

#### `message_new`

新增一条消息。玩家输入、writer 叙事、配图、KP 消息、点名（ask）消息都用它。

```json
{"message": { ...messageResponse... }}
```

`message` 是完整的 `messageResponse`（与 `GET /messages` 数组元素同结构），包含 `id`、`role`、`content`、`username`、`created_at`、`images`，以及 `kind`、`status`、`floor`、`meta` 字段。

`kind`（消息在房间里的角色，前端据此分别展示）：

| 值 | 含义 |
| --- | --- |
| `player` | 玩家本轮声明的行动 |
| `writer` | KP 通过 `begin_scene` 开启的公开正文，沿用旧类型名。Markdown 中的 `![说明](illust://<slot>)` 是配图占位，结果由 `illustration` 事件和 `meta.illustrations` 给出 |
| `image` | 旧数据：早期由 KP 的 `generate_image` 产生的独立配图消息，新对局不再产生。画完（`done`，`images` 带落盘地址）或失败（`failed`）后才落库，并经 `message_new` 送达 |
| `kp` | KP 的一次 `narrate` 或 `end_game` 的回复 |
| `ask` | KP 的一次 `ask_players`：点名并交出发言权。同伴直接接话时 `content` 为空，不带推荐行动。保留此消息作为回复位置，不显示 KP 气泡 |
| `system` | 复活提示，复活时经 `message_new` 送达。加入、离开的系统提示不会推送，也不出现在 `GET /messages` 里，客户端以 `session` 事件刷新成员列表 |
| `event` | KP 自上次公开回复以来的结算。`content` 为空，`meta.events` 按工具执行顺序排列。骰点、属性变化、发现和遭遇等随下一次公开叙事、回复或点名发出，排在文字之后、交出发言权之前。密讯不释放结算。结局奖励排在结束语之后；强制停止时仍交付已生效的记录 |

`status`（正文是否就绪）：

| 值 | 含义 |
| --- | --- |
| `done` | 已就绪。除下面两种情况外的消息都是它 |
| `pending` | 只有 `writer` 会带它。第一段公开正文到达时落库并广播空占位，流式草稿只保存在内存。定稿和延后的结算同事务提交，先广播定稿再广播结算，之后才处理同轮点名。无流式增量时直接以 `done` 发布 |
| `failed` | 生成失败，原因在 `meta.error` |

`floor` 是所属周期编号，`system` 消息为 0。`meta` 是结构化附加信息，字段都可省略，只有下表列出的消息类型会带对应字段：

| 字段 | 出现在 | 说明 |
| --- | --- | --- |
| `options` | `ask` | 推荐行动，KP 只在被点名的玩家问过建议时才给，最多 2 条 |
| `dice` | `kp`、`ask` | 旧数据：本拍的骰子结果文字。新消息不再带它，骰子改由 `event` 消息给出 |
| `time_point` | `kp`、`ask` | 剧中时间点，RFC 3339 本地时间 `YYYY-MM-DDTHH:MM`，不带时区和秒，例如 `1924-09-03T21:30`。旧消息可能是 `第N天 HH:MM(距开局已过…)` |
| `ask` | `ask` | `{"user_ids": [...], "names": [...]}`，被点名的玩家 |
| `ended` | `kp` | 为 true 表示这条回复同时结束了游戏 |
| `auto`、`call_id` | `writer` | 仅旧版消息使用，分别表示自动补写和关联的工具调用 ID |
| `nsfw` | `writer`、`image` | 该消息按成人内容生成 |
| `error` | `writer`、`image` | `status=failed` 时的失败原因 |
| `events` | `event` | 本拍的结算事件数组，按调用顺序，见下表 |

`meta.events` 的每一项都有 `type`，其余字段按 `type` 取用、都可省略。只有调查员的变化会产生事件，NPC 的属性、位置和卡片变化不会；公开骰的对象不是调查员时不带 `character`。公开检定的数字由界面展示，KP 交代实际后果。

| `type` | 字段 | 说明 |
| --- | --- | --- |
| `dice` | `character`、`skill`、`roll`、`level`、`target`、`need`、`result`、`detail`，无 `skill` 时加 `expr` | 一次公开骰；没有检定名的骰子(伤害、损失)用 `expr` 说明掷的是什么。暗骰只有 `{"type":"dice","hidden":true}`，不存技能、点数和角色 |
| `stat` | `character`、`field`、`from`、`to`，`field=skill` 时加 `skill`，可带 `detail` | 数值变化，`to` 是钳制后的实际值；结算时自动恢复的 HP/MP/SAN 带 `detail="结算恢复"`。`field` 取 `hp`/`max_hp`/`san`/`max_san`/`mp`/`max_mp`/`pow`/`cthulhu_mythos`/`armor`/`str`/`con`/`siz`/`dex`/`app`/`int`/`edu` |
| `wound` | `character`、`state` | 伤势转换：`none`/`major`/`dying`/`dead`/`unconscious`/`conscious` |
| `item` | `character`、`category`、`op`、`name`、`detail` | `category` 取 `inventory`/`spell`/`monster`/`relation`，仅历史消息可能包含 `asset`；`op` 取 `add`/`remove`/`change`，`change` 时 `detail` 是“旧 → 新” |
| `madness` | `character`、`state`、`symptom`、`duration` | `state` 取 `temporary`/`indefinite`/`permanent`，解除时为 `none` |
| `location` | `character`、`location` | 调查员移动到新地点 |
| `time` | `time` | 推进后的剧中时间点，格式同 `time_point`，不带推进理由；后端拒绝早于当前时间的推进 |
| `combat` / `chase` | `op`、`round` | `op` 取 `start`/`end`/`round`，`round` 时带新的轮次。不带参与者和结束理由 |
| `coins` | `character`、`amount` | 结算发放的金币，只出现在结局那一轮 |
| `backstory` | `character`、`detail` | 房间开启经历改写且胜利时，存活调查员改写后的个人经历全文 |

#### `message_update`

更新已有的正文占位。只更新出现的字段，`error`、`nsfw` 写入 `meta`，不要覆盖走 `illustration` 事件的配图结果。

```json
{"id": 123, "status": "done", "content": "...", "error": "..."}
```

| 字段 | 说明 |
| --- | --- |
| `id` | 目标消息 ID（必有） |
| `status` | 新状态（必有），取值 `done` 或 `failed` |
| `content` | 可选，终态全文，直接覆盖本地内容（用来纠正可能丢失的 `writer_token`） |
| `error` | 可选，失败原因 |
| `nsfw` | 可选，正文的成人内容标记 |

#### `floor_start`

KP 开始一个周期（一次发言权）。

```json
{"floor": 3, "reason": "player"}
```

`reason`：

| 值 | 含义 |
| --- | --- |
| `opening` | 开场 |
| `player` | 玩家（被点名者）回应触发 |
| `host_continue` | 房主点击"继续"（不再等待未回应的被点名玩家） |
| `resume` | 上一个周期因上下文过长被迫结束，服务端总结后自动续跑，没有新的玩家输入（兜底路径，较少出现） |

周期中途上下文逼近窗口时，服务端先发一条 `kp_status`（"KP 正在整理记忆…"），就地总结较早的剧情后继续同一个周期，客户端看不到额外的 `floor_end` / `floor_start`。只有当前周期本身就超出窗口，或总结失败时，才会走 `resume`：同一次提交产生两对 `floor_start` / `floor_end`，先是 `floor_end(reason=context)`，紧接着一个新编号的 `floor_start(reason=resume)`。续跑没有产出任何消息就不会再续，之后以 `floor_end(reason=context)` 收尾。

#### `waiting`

等待被点名玩家到齐的进度（`waitingPayload`）：

```json
{
  "pending": 1,
  "total": 2,
  "submitted_names": ["爱丽丝"],
  "pending_names": ["鲍勃"]
}
```

| 字段 | 说明 |
| --- | --- |
| `pending` / `total` | 还没提交的人数 / 需要提交的总人数 |
| `submitted_names` / `pending_names` | 已提交 / 未提交玩家的显示名，按房间玩家顺序排列，可直接渲染徽章 |

#### `spotlight`

KP 交出（或收回）发言权。

```json
{"user_ids": [3], "names": ["鲍勃"], "question": "你打算怎么开门？", "kp_floor": false, "stop": ""}
```

| 字段 | 说明 |
| --- | --- |
| `user_ids` / `names` | 被点名的玩家；只有他们此刻可以发言 |
| `question` | KP 的提问。同伴直接接话时为空串，仍按 `user_ids` 判断发言权 |
| `kp_floor` | 为 true 表示 `user_ids` 为空、发言权仍在 KP 手里（玩家都不能发言，等待 KP 继续） |
| `stop` | KP 持有发言权时，上一个周期被强制结束的原因：`host_stop`、`loop`、`stall`、`error`、`context`。空串表示没有强制结束 |

`stop` 非空时玩家提交会被拒绝，需要房主调用 `kp-turn` 让 KP 继续。游戏已结束的房间不会再收到新的 `spotlight`。

#### `floor_end`

KP 这一个周期结束。

```json
{"floor": 3, "reason": "ask", "messages": 5}
```

`messages` 是这个周期发布的消息条数（数字，不是消息列表），不含 `event` 消息；具体消息已经通过 `message_new` 逐条送达。

`reason`：

| 值 | 含义 |
| --- | --- |
| `ask` | KP 点名玩家，等待回应 |
| `end_game` | 游戏结束 |
| `host_stop` | 房主或管理员调用 `kp-stop` 手动打断 |
| `loop` | 防循环中止：同一批工具调用在滑动窗口内重复过多 |
| `stall` | 连续多轮没有产生任何玩家可见消息 |
| `error` | LLM 调用或消息发布失败，或服务关闭 |
| `context` | 当前周期本身超出上下文窗口，或中途总结失败；通常紧跟一个 `reason=resume` 的 `floor_start`。正常的上下文压缩在周期内就地完成，不产生这个事件 |
| `done` | 周期正常跑完但既没有点名也没有结束游戏（兜底值） |

除 `ask` 和 `end_game` 外，其余 `reason` 都表示发言权回到了 KP。客户端对未知的 `reason` 应按"此周期已结束"处理，不要报错。

#### `session`

房间状态或成员发生变化的信号。它不携带房间数据，客户端收到后重新请求 `GET /api/sessions/:id` 即可。

```json
{"status": "playing", "reason": "cards"}
```

`status` 是事件发出时房间的状态（`lobby` / `playing` / `ended`），`reason`：

| 值 | 含义 | 发出时机 |
| --- | --- | --- |
| `join` | 有人加入大厅 | 加入成功后 |
| `leave` | 有人离开大厅 | 离开成功后。最后一人离开导致房间解散时不发 |
| `start` | 房主开局 | 开局不再附带 `message_new` |
| `end` | 房主或管理员结束游戏，或管理员批量结束 | 房间状态改成 `ended` 之后，结算开始之前 |
| `revive` | 管理员复活房间 | 复活提示的 `message_new` 之后 |
| `cards` | 人物卡可能已变化 | 每发布一条 `kp` / `ask` 消息之后，每发布一条含骰子和时间以外事件的 `event` 消息之后，以及每个周期的 `floor_end` 之后 |

`cards` 在一拍内可能连发多次，客户端应当对重拉请求做防抖。`status` 以事件为准：`end_game` 结束的房间，周期内和 `floor_end` 之后的 `session` 都是 `ended`。

#### `ooc_message`

桌边讨论（OOC）的新消息，由 `POST /api/sessions/:id/ooc` 发布，载荷为单条 `SessionOOCMessage`。对房间内所有订阅者广播，不进入游戏消息或任何模型请求。进房和重连后用 `GET /api/sessions/:id/ooc` 补拉近期桌边消息，与回执和实时事件按桌边消息 ID 合并去重。桌边与游戏消息的 ID 独立，只在前端展示时按创建时间交错排列。

#### `handbook_update`

调查手册（线索板、共享笔记、危机时钟等）发生变化的信号，载荷为 `{"reason": "clue" | "note" | "clock"}`。客户端收到后按需重新拉取 `GET /api/sessions/:id/handbook`。

#### `encounter_update`

遭遇追踪（战斗/追逐回合与行动者变化）发生变化的信号，客户端收到后重新拉取 `GET /api/sessions/:id/handbook` 刷新遭遇状态。

#### `classifier_log`

System One 分类器每调用一次发布一条，供管理员在游戏页的消息流里排查阈值（嵌在对应的玩家消息下面）。它是**临时事件（`seq = 0`）**，只发给管理员连接：非管理员收不到，也不会因此在 `seq` 上出现空洞；不进缓冲、不补发，断线期间的记录要靠历史接口补回。载荷为 `{"log": ClassifierLog}`：

```json
{"log": {
  "id": 12, "kind": "input_guard", "created_at": "2026-11-28T10:20:30Z",
  "user_id": 3, "subject": "梅布尔", "floor": 0,
  "decision": "blocked", "status": "ok", "error": "",
  "choice": "authority_claim", "score": 0.85, "threshold": 0.8,
  "probabilities": {"in_character": 0.1, "authority_claim": 0.55, "spoiler_request": 0.2, "prompt_injection": 0.1, "table_talk": 0.05},
  "request": {"player_input": "…", "player_character": "…", "recent_table_log": "…"},
  "role": "", "elapsed_ms": 412, "request_id": "req_abc"
}}
```

| 字段 | 说明 |
| --- | --- |
| `id` | 房间内全局唯一、单调递增的记录 id，客户端去重和排序的依据 |
| `kind` | `input_guard`（玩家输入分类，命中则拒收）或 `nsfw_route`（KP 周期开始前的 NSFW 路由） |
| `created_at` | RFC 3339 时间 |
| `user_id` / `subject` | `input_guard`：提交者的用户 id 和扮演的调查员名；`nsfw_route`：`user_id` 恒为 0，`subject` 是本周期提交行动的调查员名（多个用「、」连接，可为空串） |
| `floor` | `nsfw_route`：周期编号，等于该周期玩家消息的 `floor`。`input_guard`：提交时为 0；这条输入后来成为玩家行动（周期开始、玩家消息落库）时，服务端把它改成那条消息的 `floor`，并用同一个 `id` 再推一次本事件，客户端按 `id` 覆盖更新。被拦截、被同一玩家后一次提交取代、还在等其他玩家的输入保持 0。管理员的输入不过输入分类，没有 `input_guard` 记录 |
| `decision` | `input_guard`：`blocked`（已拒收）/ `passed`（放行，含分类器出错时的放行）；`nsfw_route`：`nsfw`（本周期用 `director_nsfw`）/ `clean`（用 `director`）/ `failed`（调用失败或响应异常，沿用上个周期的角色） |
| `status` / `error` | `ok` 或 `error`；`error` 表示调用失败、超时或响应异常，此时 `choice` 为空串、`probabilities` 为空对象、`score` 为 0，`error` 是人读原因（`ok` 时为空串） |
| `choice` | 概率最高的选项名 |
| `score` / `threshold` | 判定用的分数和判定当时生效的阈值，`score >= threshold` 为命中。`input_guard` 的分数是 `authority_claim + spoiler_request + prompt_injection` 之和，`nsfw_route` 是 `sexual_explicit + sexual_suggestive` 之和 |
| `probabilities` | 选项名到概率的映射 |
| `request` | 当时发给分类器的 state（键值都是字符串，可能含多行文本）。含玩家输入和公开聊天记录，属于**不可信文本**，客户端只能按纯文本渲染 |
| `role` | `nsfw_route`：本周期实际执行的 Director 角色（`director` / `director_nsfw`）；`input_guard` 为空串 |
| `elapsed_ms` / `request_id` | 分类请求耗时（毫秒）和上游请求 id（可能为空串） |

客户端必须按 `log.id` 处理：历史接口和实时事件会重叠，同一个 `id` 再次到达是更新（`input_guard` 的 `floor` 会被改写），要覆盖已有记录；到达顺序不保证与 `id` 一致，要按 `id` 升序插入，并只保留最近 500 条（游戏页的实现在 `frontend/src/game/classifier.ts` 的 `mergeClassifierLogs`，由 `roomState` 的 `classifier_log` 分支调用）。快照期间收到的该事件会被丢弃，所以客户端在进房、每次快照应用之后和无缝重连之后都重新拉一次历史。

历史记录用管理员接口补拉，不轮询：

- `GET /api/admin/sessions/:id/classifier-logs?limit=N`：仅管理员，`limit` 默认 200、最大 500，返回 `{"logs": [ClassifierLog…]}`，按 `id` 升序（旧到新），是该房间最近的 N 条。

### 临时事件（`seq = 0`）

#### `kp_status`

KP 当前状态的提示文案，用于"KP 正在思考…"这类状态栏。

```json
{"text": "KP 正在思考…"}
```

#### `companion_status`

房间里的 AI 陪玩正在回应时的状态提示，用于状态栏的"某某 正在思考…"。`text` 为空串表示这次回应已经结束（提交了行动、被房主接管取消或失败兜底之后都会发一条空串）。同一房间的陪玩任务连续重跑时只在开头发一次文案、全部结束才发空串。

```json
{"text": "陪玩调查员 正在思考…"}
```

- 它是临时事件，没有序号也不会补发：重连后以 `GET /api/sessions/:id/chat-status` 的 `companion_status` 字符串字段为准（没有任务在跑时为空串）。
- 客户端在收到 `floor_start` 时也清空它：房主点继续让 KP 接管，说明 AI 那次回应已被取消。

#### `writer_token`

KP 已开启的公开正文片段，不包含控制标签、推理或工具参数。服务端每 100ms 合并一次，不是逐 token 推送。

```json
{"message_id": 123, "offset": 40, "text": "雨夜，钟声响了"}
```

- `offset`：`text` 在这条消息正文里的起始位置，单位是 UTF-16 码元（与 JS 字符串下标一致）。客户端用 `本地文本.slice(0, offset) + text` 合并；`offset` 大于本地长度说明中间有帧丢了，丢弃该帧。
- 建立连接时如果房间里有 writer 正在生成，服务端在 `hello`（和补发/`resync`）之后紧跟一帧 `offset=0` 的已生成全文，重连或中途进房的客户端由它接上流式正文。这帧可能先于快照到达，客户端在快照期间也要接收它。
- 同一条消息的最后一帧先于它的 `message_update` 发出。`message_update` 的 `content` 是终态全文，客户端以它为准覆盖本地拼接的内容。

#### `writer_reset`

上游断流或正文格式不合规时，服务端重试当前正文请求。此事件通知客户端清空该消息的流式草稿。

```json
{"message_id": 123, "offset": 0}
```

- `offset`：要保留的正文长度，单位是 UTF-16 码元。`0`（或缺省）表示整段作废，客户端清掉 `message_id` 对应的本地流式文字；旧协议的非零值表示客户端保留前 `offset` 个码元（`本地文本.slice(0, offset)`）。
- 之后的 `writer_token` 从 `offset` 处接着开始。
- 若断线期间发生过重试，重连时先发重置帧，再补发当前草稿。
- 重试用尽、生成失败或被房主打断时，`message_update` 把占位标为 `failed`，正文清空。

#### `illustration`

writer 正文里一张配图画完或失败。持久事件（带 `seq`），断线重连时可以补发；超出补发缓冲时，客户端靠快照里消息的 `meta.illustrations` 拿到结果。

```json
{"message_id": 123, "slot": 1, "status": "done", "hash": "3f2a…"}
```

| 字段 | 说明 |
| --- | --- |
| `message_id` | 目标 writer 消息 ID |
| `slot` | 对应正文里的 `illust://<slot>`，每条消息从 1 开始 |
| `status` | `done` 或 `failed` |
| `hash` | `done` 时的图片哈希，图片地址是 `/api/images/<hash>` |

- 正文里有 `illust://<slot>` 而 `meta.illustrations` 里没有这个 slot，表示还在画，客户端显示「配图生成中」；`failed` 的配图不显示。
- 结果同时写进该消息的 `meta.illustrations`（`[{"slot", "status", "hash"}]`），`GET /messages` 返回的就是这份数据。
- 配图在后台并发绘制，不等待也不随房主打断取消；点名和 KP 叙事不等配图，所以这个事件可能晚于 `message_update` 很久才到。
