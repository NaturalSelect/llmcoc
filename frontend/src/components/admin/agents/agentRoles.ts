import type { AgentConfigRow, AgentFormState } from '@/api/adminTypesCore'

// NOTE: 角色表分三处：ROLE_DEFAULTS（默认值）与 ROLE_LABELS / ROLE_DESCS（名称、描述）。
// 新增角色时三处都要改（见 AGENTS.md「Agent 角色配置」）。

export interface RoleDefaults {
  max_tokens: number
  temperature: number
  context_window?: number
  model_name?: string
  thinking_level?: string
  is_active?: boolean
  // NOTE: 旧代码读取这些字段但 roleDefaults 里没有任何角色设置，保留以便将来按角色覆盖
  disable_temperature?: boolean
  image_via_chat?: boolean
  diffusion_mode?: boolean
  with_jailbreak?: boolean
  thinking_budget_tokens?: number
}

// NOTE: 键的顺序就是「库里缺行时」追加到界面末尾的顺序，不要随意重排
export const ROLE_DEFAULTS: Record<string, RoleDefaults> = {
  director: { max_tokens: 1500, temperature: 0.7, context_window: 0 },
  // NOTE: director_nsfw 与 Director 共用提示词、工具和转录，仅在房间开启NSFW且周期前分类判定可能涉及色情内容时代替 Director，默认关闭；未启用时一律由 Director 执行。
  director_nsfw: { max_tokens: 1500, temperature: 0.7, context_window: 0, is_active: false },
  // NOTE: chore 默认关闭，未启用时回落到普通 Director。
  chore: { max_tokens: 2200, temperature: 0.7, is_active: false },
  lawyer: { max_tokens: 800, temperature: 0.3 },
  painter: { max_tokens: 0, temperature: 0, model_name: 'dall-e-3', thinking_level: 'none', is_active: false },
  // NOTE: painter_nsfw 仅处理标记为 nsfw=true 的配图，默认关闭；未启用时这类配图请求会被拒绝。
  painter_nsfw: { max_tokens: 0, temperature: 0, model_name: 'dall-e-3', thinking_level: 'none', is_active: false },
  // NOTE: painter_hq 只用于调查员立绘，默认关闭；未启用时立绘生成直接报错，不回落 Painter。
  painter_hq: { max_tokens: 0, temperature: 0, model_name: 'gpt-image-1', thinking_level: 'none', is_active: false },
  // NOTE: diffusion_translator 把画面描述翻译成扩散模型标签，仅在 Painter 开启扩散模型模式时被调用；低温度减少擅自添加画面元素。
  diffusion_translator: { max_tokens: 800, temperature: 0.3 },
  architect: { max_tokens: 4000, temperature: 0.7 },
  qa_guard: { max_tokens: 2000, temperature: 0.3 },
  parser: { max_tokens: 4000, temperature: 0.1 },
  // NOTE: 提取开局设定时用低温度减少擅自发挥。
  compiler: { max_tokens: 4000, temperature: 0.15 },
  // NOTE: embedding 给 Lawyer 规则缓存做语义检索，只走嵌入接口，不用 token 上限和温度；默认关闭，未启用时缓存退回标签匹配。
  embedding: { max_tokens: 0, temperature: 0, model_name: 'text-embedding-3-small', thinking_level: 'none', is_active: false },
  // NOTE: systemone 是玩家输入的越权请求分类器，只走 TypeSafe 的 System One 接口：Provider 只取 Base URL 和 API Key，不用 token 上限、温度和提示词；默认关闭，未启用时输入直接放行。
  systemone: { max_tokens: 0, temperature: 0, model_name: 'gemini-decision-1', thinking_level: 'none', is_active: false },
  // NOTE: companion 是 AI 陪玩，被点名时扮演 AI 卡池里的调查员，必须绑定支持 function calling 的模型；默认关闭，未启用时房间里不能添加 AI。
  companion: { max_tokens: 1500, temperature: 0.7, is_active: false },
}

// NOTE: Writer 只下线配置，保留历史用量供管理员对照。
const RETIRED_ROLES = new Set(['scripter', 'npc', 'npc_nsfw', 'dramaturg'])

export function isKeeperRole(role: string): boolean {
  return role === 'director' || role === 'director_nsfw'
}

export function hasRoleStats(role: string): boolean {
  return !RETIRED_ROLES.has(role)
}

export function isHiddenRole(role: string): boolean {
  return !hasRoleStats(role) || role === 'writer' || role === 'writer_nsfw'
}

export const EXPECTED_ROLES: string[] = Object.keys(ROLE_DEFAULTS).filter((r) => !isHiddenRole(r))

const FALLBACK_DEFAULTS: RoleDefaults = { max_tokens: 1024, temperature: 0.7 }

const ROLE_LABELS: Record<string, string> = {
  director: '🎬 Director',
  director_nsfw: '🔞 NSFW Director',
  chore: '🧹 Chore',
  lawyer: '⚖️ Lawyer',
  painter: '🎨 Painter',
  painter_nsfw: '🔞 NSFW Painter',
  painter_hq: '🖼️ 持久 Painter',
  diffusion_translator: '🏷️ Diffusion Translator',
  architect: '🏗️ Architect',
  qa_guard: '🔍 QA Guard',
  parser: '🔧 Parser',
  // NOTE: compiler — 故事转模组编译
  compiler: '🛠️ Compiler',
  embedding: '🧬 Embedding',
  systemone: '🛡️ System One',
  companion: '🤝 AI 陪玩',
}

const ROLE_DESCS: Record<string, string> = {
  director: '场景导演 — 主持对局、撰写剧情正文并安排配图，压缩上下文时提取 NPC 日记，结团时整理关系和个人经历；需绑定支持 function calling 的模型',
  director_nsfw: '成人向导演 — 仅在房间开启NSFW，且周期开始前由 System One 分类判定本周期可能涉及色情内容时，代替 Director 执行；与 Director 共用提示词、工具和记忆；需要同时启用 systemone 才会生效；未启用时一律由 Director 执行（默认关闭）；上下文窗口按本角色所绑模型单独填写',
  chore: '杂活 — 人物卡生成与调整、剧中角色和 AI 卡池取名、立绘外貌描述；人物卡生成和外貌重生成需要支持 function calling 的模型；未配置、未启用或未绑定可用 Provider 时回落到普通 Director（默认关闭）',
  lawyer: '规则顾问 — 查阅规则书提供裁决依据',
  painter: '画图代理 — 根据画面描述生成剧情正文中的配图（默认关闭）',
  painter_nsfw: '成人向画图 — 标记为 nsfw=true 的配图请求只路由到它；未启用时这类配图请求会被直接拒绝，不回落默认 Painter（默认关闭）',
  painter_hq: '持久画图 — 生成调查员立绘等长期保存的图片，如 gpt-image-1；开启扩散模式时需要同时启用 diffusion_translator；未启用时立绘生成直接报错，不回落默认 Painter（默认关闭）',
  diffusion_translator: '扩散提示词翻译 — Painter 开启扩散模型模式时，把自然语言画面描述翻译成标签式提示词；未启用时扩散模式的配图会失败',
  architect: '模组设计 — 创作故事原文，供守秘人主持时查阅',
  qa_guard: '质量审查 — 审查模组可玩性、规则合规与线索设计',
  parser: 'JSON修复 — 低温度结构化输出，修复其他Agent的JSON格式错误',
  compiler: '模组编译 — 从主文档提取开局设定，故事原文保留给守秘人查阅；建议配置低温度模型',
  embedding: '语义检索 — Lawyer 规则缓存的向量检索；只支持 OpenAI 兼容的 /embeddings 接口（Anthropic 类型不支持），如 text-embedding-3-small；未启用时退回标签匹配；换模型后已有缓存向量会在后台重算（默认关闭）',
  systemone: '输入分类 — 由 System One 分类器（TypeSafe 的 Jev，或经 new-api 网关转发的 gemini-decision-1）承担两项分类：玩家提交前判断是否在自称作者或管理员、索要谜底或注入提示词，命中则拒收该输入；Director 运行前判断本周期是否可能涉及色情内容，用于切换到 director_nsfw；玩家行动、KP 的公开发言和调查员已装备物品会发送给第三方；未启用时不分类，调用失败时输入放行、Director 沿用上个周期的角色（默认关闭）。直连 TypeSafe：API Key 填 TypeSafe 的 Key，Base URL 留空，模型填 jev-latest；经 new-api 网关：API Key 填网关令牌，Base URL 填网关根地址，末尾的 /v1 会被自动去掉，所以可以和聊天角色共用同一个 Provider（http 也可以，但 Key 和玩家输入会明文传输，只应在内网使用），模型填 gemini-decision-1',
  companion: 'AI 陪玩 — 房主可以从 AI 卡池里挑一张卡加入房间，KP 点到它时由这个角色在 ReAct 循环里查看房间并提交回应；必须绑定支持 function calling 的模型；未启用时房间里不能添加 AI，已在房间里的 AI 则每次自动提交一条兜底行动（默认关闭）',
}

// NOTE: 用 hasOwn 而不是直接下标，避免 role 恰好是 constructor 之类的原型属性名时取到函数
function pick(table: Record<string, string>, role: string): string | undefined {
  return Object.hasOwn(table, role) ? table[role] : undefined
}

export function agentLabel(role: string): string {
  return pick(ROLE_LABELS, role) || role
}

export function agentDesc(role: string): string {
  return pick(ROLE_DESCS, role) || ''
}

function rowToForm(r: AgentConfigRow): AgentFormState {
  return {
    id: r.id,
    role: r.role,
    // NOTE: 后端未绑定时返回 null，下拉框用空串表示「使用全局配置」
    provider_config_id: r.provider_config_id ?? '',
    model_name: r.model_name,
    max_tokens: r.max_tokens,
    context_window: r.context_window,
    temperature: r.temperature,
    disable_temperature: r.disable_temperature,
    responses_fast: r.responses_fast ?? false,
    responses_continuation: r.responses_continuation ?? false,
    supports_pdf_input: r.supports_pdf_input ?? false,
    supports_image_input: isKeeperRole(r.role) && (r.supports_image_input ?? false),
    image_via_chat: r.image_via_chat,
    diffusion_mode: r.diffusion_mode,
    with_jailbreak: r.with_jailbreak,
    thinking_level: r.thinking_level,
    thinking_budget_tokens: r.thinking_budget_tokens,
    is_active: r.is_active,
  }
}

function defaultsToForm(role: string): AgentFormState {
  const d = ROLE_DEFAULTS[role] ?? FALLBACK_DEFAULTS
  return {
    id: 'new-' + role,
    role,
    provider_config_id: '',
    model_name: d.model_name || '',
    max_tokens: d.max_tokens,
    context_window: d.context_window || 0,
    temperature: d.temperature,
    disable_temperature: d.disable_temperature || false,
    responses_fast: false,
    responses_continuation: false,
    supports_pdf_input: false,
    supports_image_input: false,
    image_via_chat: d.image_via_chat || false,
    diffusion_mode: d.diffusion_mode || false,
    with_jailbreak: d.with_jailbreak || false,
    thinking_level: d.thinking_level || '',
    thinking_budget_tokens: d.thinking_budget_tokens || 0,
    is_active: d.is_active !== undefined ? d.is_active : true,
  }
}

// NOTE: 与旧 loadAdminAgents 一致：先放库里已有的行（按后端顺序，同角色后者覆盖前者，隐藏角色除外），
// 再把库里缺行的预期角色按 ROLE_DEFAULTS 顺序补在末尾，保证每个可配置角色在界面上都存在
export function buildAgentForms(rows: AgentConfigRow[] | null | undefined): AgentFormState[] {
  const byRole = new Map<string, AgentConfigRow>()
  for (const r of rows || []) {
    if (!isHiddenRole(r.role)) byRole.set(r.role, r)
  }
  const forms = [...byRole.values()].map(rowToForm)
  for (const role of EXPECTED_ROLES) {
    if (!byRole.has(role)) forms.push(defaultsToForm(role))
  }
  return forms
}
