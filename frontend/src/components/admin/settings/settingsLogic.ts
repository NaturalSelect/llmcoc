import type { RelationJournalLimits, SiteSettingRow, SiteSettings } from '@/api/adminTypesContent'
import { DEFAULT_REGEN_GUIDANCE_MAX_CHARS } from '@/components/character/characterLogic'

export const BALANCE_RULES_MAX = 2000

// NOTE: 与后端 lawyer_cache_min_similarity 的合法范围一致（余弦相似度），越界后端返回 400
export const LAWYER_SIMILARITY_MIN = -1
export const LAWYER_SIMILARITY_MAX = 1
export const LAWYER_SIMILARITY_DEFAULT = 0.3

// NOTE: 与后端 input_guard_block_threshold 的合法范围一致：下界是开区间（0 会拦下所有输入），越界后端返回 400
export const INPUT_GUARD_THRESHOLD_MAX = 1
export const INPUT_GUARD_THRESHOLD_DEFAULT = 0.8

// NOTE: nsfw_route_threshold 的合法范围与 input_guard_block_threshold 相同（0, 1]，校验和上界直接复用 INPUT_GUARD_THRESHOLD_MAX 与 inputGuardThresholdToSubmit
export const NSFW_ROUTE_THRESHOLD_DEFAULT = 0.5

// NOTE: 每项都有独立的「保存」按钮，顺序与文案跟旧页面保持一致
export const COST_FIELDS = [
  { key: 'initial_coins', label: '初始金币（新用户注册）', min: 0 },
  { key: 'initial_card_slots', label: '初始卡槽数（新用户注册）', min: 0 },
  { key: 'regenerate_appearance_cost', label: '重造外貌费用', min: 0 },
  { key: 'regenerate_backstory_cost', label: '重造背景故事费用', min: 0 },
  { key: 'regenerate_traits_cost', label: '重造性格特征费用', min: 0 },
  { key: 'regenerate_portrait_cost', label: '生成立绘费用', min: 0 },
  { key: 'revive_base_cost', label: '复活基础费用', min: 0 },
  { key: 'sanatorium_cost', label: '疗养院费用（幕间恢复 SAN）', min: 0 },
  { key: 'max_character_drafts', label: '角色草稿最大数量', min: 1 },
  { key: 'character_appearance_max_chars', label: '人物卡外貌描述字数上限', min: 1 },
  { key: 'character_traits_max_chars', label: '人物卡性格特征字数上限', min: 1 },
  { key: 'regenerate_guidance_max_chars', label: '重新生成指导语字数上限（外貌、性格、个人经历）', min: 1 },
  { key: 'end_session_cost', label: '结束游戏费用（每人）', min: 0 },
  { key: 'session_retention_days', label: '已结束房间保留天数（0 为不自动清理）', min: 0 },
  { key: 'max_consecutive_empty_rounds', label: 'Agent 连续未调用工具的轮数上限（达到即停止）', min: 1 },
] as const

export type CostKey = (typeof COST_FIELDS)[number]['key']

export const JOURNAL_TEXT_FIELDS = [
  { key: 'note', label: '关系近况' },
  { key: 'entry', label: '单条经历或日记' },
  { key: 'summary', label: '旧历史摘要' },
  { key: 'draft', label: '本局日记草稿' },
] as const

export const DEFAULT_SITE_SETTINGS: SiteSettings = {
  require_invite_code: false,
  allow_nsfw: true,
  initial_coins: 600,
  initial_card_slots: 3,
  regenerate_appearance_cost: 100,
  regenerate_backstory_cost: 100,
  regenerate_traits_cost: 100,
  regenerate_portrait_cost: 100,
  revive_base_cost: 2000,
  sanatorium_cost: 50,
  max_character_drafts: 3,
  character_appearance_max_chars: 100,
  character_traits_max_chars: 100,
  regenerate_guidance_max_chars: DEFAULT_REGEN_GUIDANCE_MAX_CHARS,
  end_session_cost: 200,
  session_retention_days: 30,
  max_consecutive_empty_rounds: 3,
  relation_journal_limits: {
    entry_limit: 8,
    keep_recent: 3,
    note: { target: 60, max: 80 },
    entry: { target: 200, max: 300 },
    summary: { target: 400, max: 500 },
    draft: { target: 300, max: 400 },
  },
  balance_rules: '',
  lawyer_cache_min_similarity: LAWYER_SIMILARITY_DEFAULT,
  input_guard_block_threshold: INPUT_GUARD_THRESHOLD_DEFAULT,
  nsfw_route_threshold: NSFW_ROUTE_THRESHOLD_DEFAULT,
}

// NOTE: 旧实现写作 parseInt(x) || 默认值，库里存 0 时会被误显示成默认值（如初始金币 0 显示 600），
// 这里只在缺失或无法解析时才用默认值，0 按原值显示
function intOr(raw: string | undefined, fallback: number): number {
  const n = parseInt(raw ?? '', 10)
  return Number.isNaN(n) ? fallback : n
}

// NOTE: 库里的值越界或无法解析时回落默认值，而不是夹到边界：越界说明数据本身不可信
function similarityOr(raw: string | undefined, fallback: number): number {
  const n = parseFloat(raw ?? '')
  return Number.isFinite(n) && n >= LAWYER_SIMILARITY_MIN && n <= LAWYER_SIMILARITY_MAX ? n : fallback
}

// NOTE: 同 similarityOr：越界或无法解析时回落默认值；0 不合法，不能原样显示
function thresholdOr(raw: string | undefined, fallback: number): number {
  const n = parseFloat(raw ?? '')
  return Number.isFinite(n) && n > 0 && n <= INPUT_GUARD_THRESHOLD_MAX ? n : fallback
}

export function positiveInteger(raw: unknown): number | null {
  const n = Number(raw)
  return Number.isSafeInteger(n) && n > 0 ? n : null
}

export function journalLimitsError(limits: RelationJournalLimits): string | null {
  const positive = (n: number) => Number.isSafeInteger(n) && n > 0
  if (!limits || !positive(limits.entry_limit) || !positive(limits.keep_recent)) return '条数必须是正整数'
  if (limits.keep_recent > limits.entry_limit) return '保留条数不能超过压缩阈值'
  for (const { key, label } of JOURNAL_TEXT_FIELDS) {
    const limit = limits[key]
    if (!limit || !positive(limit.target) || !positive(limit.max)) return `${label}的字数必须是正整数`
    if (limit.target > limit.max) return `${label}的目标字数不能超过接收上限`
  }
  return null
}

function parseJournalLimits(raw: string | undefined): RelationJournalLimits {
  const defaults = structuredClone(DEFAULT_SITE_SETTINGS.relation_journal_limits)
  if (!raw) return defaults
  try {
    const limits: RelationJournalLimits = JSON.parse(raw)
    return journalLimitsError(limits) ? defaults : limits
  } catch {
    return defaults
  }
}

export function parseSiteSettings(rows: SiteSettingRow[] | null | undefined): SiteSettings {
  const map: Record<string, string> = {}
  for (const r of rows || []) map[r.key] = r.value
  const d = DEFAULT_SITE_SETTINGS
  return {
    require_invite_code: map.require_invite_code === 'true',
    // NOTE: 只有显式存成 'false' 才算关闭，缺失按开启处理
    allow_nsfw: map.allow_nsfw !== 'false',
    initial_coins: intOr(map.initial_coins, d.initial_coins),
    initial_card_slots: intOr(map.initial_card_slots, d.initial_card_slots),
    regenerate_appearance_cost: intOr(map.regenerate_appearance_cost, d.regenerate_appearance_cost),
    regenerate_backstory_cost: intOr(map.regenerate_backstory_cost, d.regenerate_backstory_cost),
    regenerate_traits_cost: intOr(map.regenerate_traits_cost, d.regenerate_traits_cost),
    regenerate_portrait_cost: intOr(map.regenerate_portrait_cost, d.regenerate_portrait_cost),
    revive_base_cost: intOr(map.revive_base_cost, d.revive_base_cost),
    sanatorium_cost: intOr(map.sanatorium_cost, d.sanatorium_cost),
    max_character_drafts: intOr(map.max_character_drafts, d.max_character_drafts),
    character_appearance_max_chars: positiveInteger(map.character_appearance_max_chars) ?? d.character_appearance_max_chars,
    character_traits_max_chars: positiveInteger(map.character_traits_max_chars) ?? d.character_traits_max_chars,
    regenerate_guidance_max_chars: positiveInteger(map.regenerate_guidance_max_chars) ?? d.regenerate_guidance_max_chars,
    end_session_cost: intOr(map.end_session_cost, d.end_session_cost),
    session_retention_days: intOr(map.session_retention_days, d.session_retention_days),
    max_consecutive_empty_rounds: positiveInteger(map.max_consecutive_empty_rounds) ?? d.max_consecutive_empty_rounds,
    relation_journal_limits: parseJournalLimits(map.relation_journal_limits),
    balance_rules: map.balance_rules !== undefined ? map.balance_rules : '',
    lawyer_cache_min_similarity: similarityOr(map.lawyer_cache_min_similarity, d.lawyer_cache_min_similarity),
    input_guard_block_threshold: thresholdOr(map.input_guard_block_threshold, d.input_guard_block_threshold),
    nsfw_route_threshold: thresholdOr(map.nsfw_route_threshold, d.nsfw_route_threshold),
  }
}

// NOTE: 沿用旧校验：空值、无法解析、负数都拒绝；提交的是输入框的原始字符串（不取整），与旧实现一致。
// 返回要提交的字符串，非法时返回 null
export function costValueToSubmit(raw: unknown): string | null {
  const val = String(raw ?? '')
  if (!val || Number.isNaN(parseInt(val, 10)) || parseInt(val, 10) < 0) return null
  return val
}

// NOTE: 提交前校验：空值、非数字、越界都拒绝；返回要提交的字符串，非法时返回 null。
// 用 Number 而不是 parseFloat，避免 "0.5abc" 被当成 0.5 放行
export function similarityValueToSubmit(raw: unknown): string | null {
  const val = String(raw ?? '').trim()
  if (!val) return null
  const n = Number(val)
  if (!Number.isFinite(n) || n < LAWYER_SIMILARITY_MIN || n > LAWYER_SIMILARITY_MAX) return null
  return String(n)
}

// NOTE: 提交前校验：空值、非数字、不大于 0、大于 1 都拒绝；返回要提交的字符串，非法时返回 null。
// 同样用 Number 而不是 parseFloat
export function inputGuardThresholdToSubmit(raw: unknown): string | null {
  const val = String(raw ?? '').trim()
  if (!val) return null
  const n = Number(val)
  if (!Number.isFinite(n) || n <= 0 || n > INPUT_GUARD_THRESHOLD_MAX) return null
  return String(n)
}

// NOTE: 按 Unicode 字符计数（emoji 等代理对算一个），与后端按 rune 计数的 2000 上限一致
export function balanceRulesLength(s: string | null | undefined): number {
  return [...(s || '')].length
}
