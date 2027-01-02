# LLM-COC

一个基于 Go + Gin + PostgreSQL 的克苏鲁（COC7）多人跑团服务端，内置前端页面与多 Agent 管线，可用于房间制在线跑团、剧本管理、人物卡管理与 AI 主持（KP）对话。

## 功能概览

- 用户系统：注册、登录、JWT 鉴权、个人信息。
- 人物卡：创建/编辑/删除、AI 生成人物卡、背包管理。
- 剧本系统：剧本列表、详情、模板下载、上传与 AI 生成（管理员）。
- 房间与会话：创建房间、加入房间、开局、聊天与消息记录。
- 商店系统：商品列表、购买、交易记录、金币充值（管理员）。
- 拍卖行：玩家把仓库里的物品一口价上架，其他玩家用金币整单买下，卖家可随时下架。
- 公告系统：首页展示当前有效公告，支持置顶、有效期、Markdown 正文（管理员维护）。
- 管理后台接口：
  - 用户与权限管理。
  - 邀请码管理。
  - 公告管理。
  - 站点设置（如是否需要邀请码注册）。
  - LLM Provider 与 Agent 参数管理（模型、温度、token 上限等）。

## 技术栈

- Go 1.27.5
- Gin
- GORM + PostgreSQL 17
- JWT（`github.com/golang-jwt/jwt/v5`）
- LLM SDK（`charm.land/fantasy`，统一封装 OpenAI 兼容（chat completions）、OpenAI Responses 与 Anthropic 的对话接口，以及图片生成与嵌入向量）
- 规则缓存向量检索（`github.com/philippgille/chromem-go`，见下方第三方许可证）
- 前端：Vue 3 + TypeScript + Vite + Tailwind CSS 单页应用（源码在 `frontend/`，构建产物嵌入二进制）

## 快速开始

### 1. 准备环境

- Go 1.27.5+
- Node.js 20.19+ 或 22.12+（构建前端用；只跑 `go test` 或用 `--no-web` 复用已有产物时不需要）
- PostgreSQL 17。使用 Docker Compose 时自带数据库，不必另装。只有运行 SQLite 导入工具和离线测试需要 CGO 和 C 编译器。

**从旧站升级请先看下方「旧站迁移」。不要先启动新站，也不要删除旧数据卷。**

### 2. 配置

默认配置文件为 `config.yaml`：

```yaml
server:
  host: "0.0.0.0"
  port: 8080

database:
  dsn: ""
  path: "data/llmcoc.db"

jwt:
  secret: "change-me-to-a-long-random-secret-in-production"
  expire_hours: 168
```

服务端只使用 PostgreSQL，不会回落 SQLite。`database.path` 指向要导入的旧库，也用于定位图片和立绘，不要填入 PostgreSQL 连接串。初始金币和卡槽由后台站点设置管理。

### 3. 本地启动

先创建专用数据库和有建表权限的账号。设置 `DATABASE_URL` 或 `database.dsn`，可用 PostgreSQL URL 或 pgx 键值连接串。以下示例仅用于本机，远程连接应启用证书校验。密码通过 `PGPASSWORD` 或 `.pgpass` 提供，不要提交到仓库。

```bash
export DATABASE_URL='host=127.0.0.1 port=5432 dbname=llmcoc user=llmcoc sslmode=disable'
```

全新安装使用脚本启动：

```bash
./start.sh
```

调试模式（更详细日志）：

```bash
./start.sh --debug
```

开发模式（直接 `go run`）：

```bash
./start.sh --dev
```

脚本会先构建前端（没有 `frontend/node_modules` 时先 `npm ci`），产物输出到 `cmd/server/dist/app` 并由 Go 二进制嵌入；已有产物、只想重启后端时加 `--no-web` 跳过。没有构建产物时页面会返回 503 并提示构建命令。

前端热更新开发：先用 `./start.sh --dev --no-web` 起后端，再在 `frontend/` 下执行 `npm run dev`，打开 `http://localhost:5173`（`/api` 和 WebSocket 会代理到 8080）。

服务默认监听：`http://0.0.0.0:8080`

### 4. Docker 启动

全新安装在项目根目录的 `.env` 设置 `JWT_SECRET` 和 `POSTGRES_PASSWORD`，分别使用独立的随机值。Compose 只暴露应用端口，PostgreSQL 数据在 `postgres_data`，图片、立绘与缓存仍在 `coc_data`。数据库密码仅在首次初始化卷时生效，之后修改 `.env` 不会改变库中密码。

```bash
docker compose up -d
```

应用和导入工具共用 `ghcr.io/naturalselect/llmcoc:latest` 镜像。需要本地构建时使用 `docker compose build llmcoc`。常规启动不会运行导入工具。

### 旧站迁移：SQLite 到 PostgreSQL 17

1. 确认沿用旧 Compose 项目名和 `coc_data` 卷。记录旧镜像 ID、保存旧版 Compose 配置和原 `JWT_SECRET`。停止入口流量、旧服务及其他写入者，确保停机期间也不会自动重启。

   ```bash
   docker compose stop llmcoc
   docker inspect llmcoc --format '{{.Image}} {{range .Mounts}}{{.Name}}:{{.Destination}} {{end}}'
   ```

2. **停服后备份整个旧卷**，包括 `llmcoc.db`、存在的 `-wal`、`-shm`、配图、立绘和缓存。确认备份可恢复。不要只复制主库，最新提交可能仍在 WAL 中。临时目录要能容纳主库、WAL 和升级副本的额外空间。另给 PostgreSQL 准备独立、可靠的可持久化存储。
3. 切到新配置，在 `.env` 增加 `POSTGRES_PASSWORD`，不要更换 JWT 密钥。先构建包含迁移工具的镜像，或拉取已确认包含该工具的发布版本。只启动数据库和导入工具，不要提前启动应用。

   ```bash
   docker compose build llmcoc
   docker compose run --rm migrate
   ```

   工具只读挂载旧卷，在私有副本检查完整性、补齐旧版表结构和检查外键。只导入当前模型列，废弃列仍保留在旧库。建表、分批复制、逐表核对行数与主键、恢复自增序列在同一 PostgreSQL 事务中进行。已有业务表时拒绝导入。导入中途失败会回滚，检查报错表和批次，在备份副本上修复后重试。不要清空目标库。若提交时连接中断，先核实目标库状态。
4. 确认命令成功退出且末尾显示「全部表已核验，PostgreSQL 事务已提交」。在首次启动前核对表计数，启动后会照常恢复任务、补种默认数据并回收过期房间。

   ```bash
   docker compose exec postgres psql -U llmcoc -d llmcoc -c 'SELECT (SELECT count(*) FROM users) AS users, (SELECT count(*) FROM game_sessions) AS rooms, (SELECT count(*) FROM messages) AS messages;'
   docker compose up -d
   ```

5. 放量前检查旧账号登录、余额与仓库、历史消息、继续对局、立绘和后台配置，验证新记录能写入。需要回退时先停新服务，恢复旧镜像、旧配置与整个旧卷备份。**切换后没有双写**，新站接收写入后直接切回旧库会丢失新增数据。不要执行 `docker compose down -v`。

非 Compose 部署同样需要停服和备份。显式导出 `CONFIG_PATH`、`DATABASE_URL` 和相关凭据后，在仓库根目录先执行 `go run ./cmd/migrate`，成功后再启动服务。迁移命令不会自动加载 `.env`。

## 环境变量

启动脚本会自动加载项目根目录 `.env`（若存在）。

- `DATABASE_URL`：优先于 `database.dsn`，Compose 内已指向自带的 PostgreSQL 服务。
- `POSTGRES_PASSWORD`：Compose 初始化数据库的密码，应用与导入工具通过 `PGPASSWORD` 使用它。
- `CONFIG_PATH`：配置文件路径（默认 `./config.yaml`）
- `LOG_LEVEL`：日志级别，可选 `debug` / `info` / `warn` / `error`（默认 `debug`，`start.sh --debug` 也会强制为 `debug`）
- `JWT_SECRET`：覆盖 `config.yaml` 中的 JWT 密钥
- `RULEBOOK_PATH`：覆盖守秘人规则书的磁盘路径
- `SPELLBOOK_PATH`：覆盖法术书的磁盘路径
- `MONSTERBOOK_PATH`：覆盖怪物书的磁盘路径
- `LAWYER_CACHE_PATH`：Lawyer 规则缓存路径（默认 `data/lawyer_cache.json`）

### Lawyer 规则资料

服务启动时按固定清单从工作目录下的 `rulebooks/` 读取资料，不扫描目录。Docker 镜像把该目录复制到 `/app/rulebooks/`。下表列出服务所需的 Markdown 源文件与 Lawyer 工具使用的虚拟路径：

| `rulebooks/` 下的源文件 | 虚拟路径 |
| --- | --- |
| `COC7th Keeper Rulebook 2002c.md` | `COC_kp.md` |
| `The Grand Grimoire of Cthulhu Mythos Magic 1.1 (1).md` | `COC_spell.md` |
| `COC_monster.md` | `COC_monster.md` |
| `Cthulhu Through the Ages 1.0 (1).md` | `Cthulhu Through the Ages 1.0 (1).md` |
| `Call of Cthulhu Keeper Deck - Curious Characters Cards.md` | `Call of Cthulhu Keeper Deck - Curious Characters Cards.md` |
| `Call of Cthulhu Keeper Deck - Phobia Cards.md` | `Call of Cthulhu Keeper Deck - Phobia Cards.md` |
| `Call of Cthulhu Keeper Deck - Unfortunate Events Cards.md` | `Call of Cthulhu Keeper Deck - Unfortunate Events Cards.md` |
| `Call of Cthulhu Keeper Deck - Weapon Cards.md` | `Call of Cthulhu Keeper Deck - Weapon Cards.md` |
| `Additional Rules.md` | `Additional Rules.md` |
| `Additional Wiki Data.md` | `Additional Wiki Data.md` |

三个资料路径变量只改变对应核心文件的磁盘来源，不改变虚拟路径；其他七个来源不可通过环境变量覆盖。Lawyer 用 `list_files` 查看已加载的虚拟路径和行数，再用现有检索与读取工具查阅；Scripter 的规则书检索仍只查 `COC_kp.md`。

有资料加载失败时，服务记录警告后继续启动，Lawyer 仍可查阅其余资料并在内存中缓存裁定，但不读取或覆盖磁盘缓存，也不读取或落库命中统计。只有十项全部加载成功才启用这两项持久化。缓存按虚拟路径和原始内容的 SHA-256 校验：任一来源内容变化或缓存仍是旧三项哈希格式，都会从冷缓存开始；仅将相同内容移到另一磁盘路径不会导致失效。

守秘人规则书、法术大典、跨时代补充及卡牌来自离线转换，Markdown 内的 PDF 页码按文件顺序标注，不等同于印刷页码。武器卡保留游戏数值，省略的现实武器制作与操作段落在对应位置标明。

Lawyer 仍只搜索文字。文字不足时，`read_image` 可按虚拟路径和 Markdown 图片链接所在行读取随应用打包的 JPEG 或 PNG 图版。目前仅支持守秘人规则书与跨时代补充随附的图版，不读取主机路径、外部图片链接或上传文件。每次查询最多读取三张图片，每张不超过 4 MiB，长宽各不超过 4096 像素。调用该工具时，图片内容随请求发给 Lawyer 配置的模型，因此该模型需要同时支持图像输入和工具调用。图版不写入转录，使用过图版的查询不写入文字裁定缓存。

旧版《怪物之锤》另存于 `docs/rulebooks/Malleus Monstrorum (1).md`，随附原有插图。其数值和规则与第七版不兼容，不加入 Lawyer 的挂载清单或 Docker 运行时资料。对局仍使用原有的第七版双卷怪物图鉴。

## 默认数据与初始化行为

服务首次启动后会自动：

- 初始化数据库并自动迁移表结构。
- 从 `scenarios/` 目录导入剧本。
- 写入默认商店商品。
- 不会自动创建 LLM Provider，首次使用需在后台手动添加并绑定到各 Agent。
- 自动补全所需 Agent 配置项（director、scripter、qa_guard 等）。

绑定 OpenAI Responses 的文本 Agent 可单独启用「快速模式」，向上游请求 `service_tier: fast`。模型和网关必须支持该档位，费用可能更高。支持多轮工具调用的 Agent 还可单独启用「WebSocket 续接」。两项默认关闭。

续接只用于多轮工具循环，要求网关支持 `/responses` 的 WebSocket 升级，不回退到 HTTP。它保留 `store: false`，同一对话可以在连接内复用已完整结束的响应，但不能从中断位置接着生成。断线、重启或历史改写后可能需要重发完整历史。总结、结团和单次请求仍用 HTTP。测试按钮可检查所选传输是否可用，不验证跨轮复用。

## 管理员账号说明

项目不会自动创建管理员。首次使用可按以下方式之一获取管理员权限：

1. 先正常注册一个账号。
2. 用 PostgreSQL 把该用户角色改为 `admin`，然后重新登录。

示例（请替换用户名）：

```bash
docker compose exec postgres psql -U llmcoc -d llmcoc -c "UPDATE users SET role='admin' WHERE username='your_username';"
```

## 主要 API 路由（概览）

统一前缀：`/api`

- 鉴权：
  - `POST /auth/register`
  - `POST /auth/login`
  - `GET /auth/me`
  - `GET /auth/settings/public`
- 人物卡：
  - `GET /characters`
  - `POST /characters`
  - `POST /characters/generate`
  - `GET /characters/:id`
  - `PUT /characters/:id`
  - `DELETE /characters/:id`
  - `GET /characters/:id/inventory`：返回结构化物品数组 `[{name, desc, count, type}]`
  - `POST /characters/:id/inventory`：请求体 `{"item": {"name", "desc", "count", "type"}}`，同名同描述的物品叠加数量
  - `DELETE /characters/:id/inventory/:name?desc=&count=`：路径是物品名，`desc` 区分同名物品，`count` 缺省或为 0 表示整堆移除
- 仓库（账号级，物品格式与物品栏一致）：
  - `GET /warehouse`
  - `POST /warehouse/deposit`、`POST /warehouse/withdraw`：请求体 `{"character_card_id", "item": {"name", "desc"}, "count"}`，`count` 缺省或为 0 表示整堆
  - `DELETE /warehouse/items/:name?desc=&count=`
- 剧本：
  - `GET /scenarios`
  - `GET /scenarios/:id`
  - `GET /scenarios/:id/module`
  - `GET /scenarios/template`
  - `POST /scenarios`（管理员）
  - `GET /scenarios/generate/ws`（管理员，WebSocket：连接后发一帧 JSON 请求，推送生成进度）
  - `GET /scenarios/compile-story/ws`（管理员，WebSocket：导入一篇不超过 512 KiB 的故事，协议同上）
  - `POST /scenarios/upload`（管理员：导入手工编写的结构化 JSON，不接收原件）
  - 新生成或导入的故事以原文版发布。模型只提取开团信息、明确的结局理智规则和奖励概念。已有模组和房间不转换；换版请用新名称重新导入原件。
  - 线上模组须审核主文档和选中的附件。发布的私有副本随模组回收，不随线上条目删除。主持可查阅原文；要查看图片，需为实际使用的主持模型开启「图片输入」。开启后所选图片会发给该模型，不会自动展示给玩家。
  - `DELETE /scenarios/:id`（管理员）
- 房间与会话：
  - `GET /sessions`
  - `POST /sessions`
  - `GET /sessions/:id`
  - `POST /sessions/:id/join`
  - `POST /sessions/:id/start`
  - `POST /sessions/:id/end`
  - `GET /sessions/:id/messages`
  - `POST /sessions/:id/chat`（被 KP 点名的玩家提交行动，返回 202，进展走 WebSocket）
  - `POST /sessions/:id/kp-turn`（房主或管理员让 KP 先手开场或继续推进，返回 202）
  - `POST /sessions/:id/kp-stop`（房主或管理员打断 KP 正在进行的周期，返回 202；没有周期在跑返回 409）
  - `GET /sessions/:id/ws`（房间实时推送，协议见 `docs/realtime-protocol.md`）
  - `GET /sessions/:id/chat-status`
- 商店：
  - `GET /shop/items`
  - `POST /shop/purchase`
  - `GET /shop/transactions`
- 拍卖行（一口价，物品来自账号仓库）：
  - `GET /auction/listings?q=&type=&sort=&page=&page_size=`：在售挂单，`sort` 取 `newest`（默认）、`price_asc`、`price_desc`
  - `GET /auction/mine?status=&page=&page_size=`：自己的挂单，`status` 取 `active`、`sold`、`cancelled`
  - `POST /auction/listings`：请求体 `{"item": {"name", "desc"}, "count", "price"}`，物品立即从仓库移出，`price` 是整单总价
  - `POST /auction/listings/:id/buy`：买下整张挂单，金币不足返回 402，已被买走或已下架返回 409
  - `DELETE /auction/listings/:id`：下架自己的在售挂单，物品退回仓库
- 公告：
  - `GET /announcements`（登录用户可读，只返回当前启用且在有效期内的公告）
- 管理：
  - `GET /admin/users`
  - `POST /admin/recharge`
  - `PUT /admin/users/:id/role`
  - `GET /admin/recharges`
  - `POST /admin/shop/items`
  - `GET /admin/config/providers`
  - `POST /admin/config/providers`
  - `PUT /admin/config/providers/:id`
  - `DELETE /admin/config/providers/:id`
  - `POST /admin/config/providers/:id/ping`
  - `GET /admin/config/agents`
  - `PUT /admin/config/agents/:role`
  - `GET /admin/config/settings`
  - `PUT /admin/config/settings/:key`
  - `GET /admin/invite-codes`
  - `POST /admin/invite-codes`
  - `DELETE /admin/invite-codes/:id`
  - `GET /admin/announcements`
  - `POST /admin/announcements`
  - `PUT /admin/announcements/:id`
  - `DELETE /admin/announcements/:id`

## 开发与测试

默认运行离线测试。完整测试需设置 `TEST_DATABASE_URL` 指向独立、可创建 schema 的 PostgreSQL 17 测试库，库名以 `_test` 结尾，禁止使用运行库。每个集成用例创建并清理独立 schema。CI 自动提供测试库。

```bash
go test -race -count=1 ./...
```

构建服务（需先构建前端）：

```bash
(cd frontend && npm ci && npm run build)
go build -o ./bin/llmcoc ./cmd/server
```

前端检查：

```bash
cd frontend && npm run typecheck && npm test
```

## 项目结构

```text
cmd/migrate           # 停服后只读导入 SQLite 旧站
cmd/server            # 程序入口与嵌入前端（dist/app 为前端构建产物，不入库）
frontend              # Vue 前端源码与测试
internal/config       # 配置加载
internal/models       # 数据模型与数据库初始化
internal/handlers     # HTTP 处理器
internal/middleware   # 鉴权/权限中间件
internal/services     # LLM、Agent、规则与游戏逻辑
scenarios             # 剧本 JSON
data                  # 图片、立绘、缓存和保留的 SQLite 旧库
```

## 生产建议

- 务必更换 `jwt.secret` 或 `JWT_SECRET`。
- 使用强 API Key，并限制管理接口访问来源。
- 结合反向代理（Nginx/Caddy）做 HTTPS 与限流。
- 定期备份 PostgreSQL 和 `data/`，验证恢复。可用 `docker compose exec -T postgres pg_dump -U llmcoc -d llmcoc -Fc > llmcoc.dump` 保存数据库，备份包含账号和密钥，需限制访问。

## 第三方许可证

本项目以 AGPL-3.0 发布。规则缓存的向量检索依赖 [chromem-go](https://github.com/philippgille/chromem-go)（v0.7.0），它采用 MPL-2.0 许可证，源码可在该仓库获取；MPL-2.0 允许与 AGPL-3.0 作品合并分发，本项目未修改它的源码。分发二进制或镜像时请保留其许可证声明。
