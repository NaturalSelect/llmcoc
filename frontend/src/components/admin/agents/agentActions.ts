import type { AgentFormState, ProviderConfig } from '@/api/adminTypesCore'
import { agentLabel, isKeeperRole } from './agentRoles'

export function isPainterRole(role: string): boolean {
  return role === 'painter' || role === 'painter_nsfw' || role === 'painter_hq'
}

export function isEmbeddingRole(role: string): boolean {
  return role === 'embedding'
}

export function isSystemOneRole(role: string): boolean {
  return role === 'systemone'
}

// NOTE: Director、director_nsfw 和 companion 都按上下文窗口触发 LLM 总结，其余角色不显示该输入框
export function hasContextWindow(role: string): boolean {
  return isKeeperRole(role) || role === 'companion'
}

export function contextWindowPlaceholder(role: string): string {
  return role === 'companion' ? '0 = 使用默认 100000' : '0 = 不整体裁剪历史'
}

// NOTE: 续接只开放给后端已支持的多轮工具角色。
const responsesContinuationRoles = new Set([
  'director', 'director_nsfw', 'companion', 'lawyer', 'chore', 'architect', 'compiler', 'qa_guard',
])

export function responsesAvailability(ag: AgentFormState, providers: readonly ProviderConfig[]) {
  const provider = providers.find((p) => p.id === ag.provider_config_id)
  const fast = provider?.provider === 'openai-responses' &&
    !isPainterRole(ag.role) && !isEmbeddingRole(ag.role) && !isSystemOneRole(ag.role)
  return { fast, continuation: fast && responsesContinuationRoles.has(ag.role) }
}

function responsesFlags(ag: AgentFormState, providers: readonly ProviderConfig[]) {
  const { fast, continuation } = responsesAvailability(ag, providers)
  return {
    responses_fast: fast && ag.responses_fast,
    responses_continuation: continuation && ag.responses_continuation,
  }
}

export function buildSavePayload(ag: AgentFormState, providers: readonly ProviderConfig[]) {
  return {
    provider_config_id: ag.provider_config_id || null,
    model_name: ag.model_name,
    max_tokens: ag.max_tokens,
    context_window: ag.context_window || 0,
    temperature: ag.temperature,
    disable_temperature: ag.disable_temperature || false,
    ...responsesFlags(ag, providers),
    supports_pdf_input: ag.supports_pdf_input,
    ...(isKeeperRole(ag.role) ? { supports_image_input: ag.supports_image_input } : {}),
    image_via_chat: ag.image_via_chat || false,
    diffusion_mode: ag.diffusion_mode || false,
    with_jailbreak: ag.with_jailbreak || false,
    thinking_level: ag.thinking_level || '',
    thinking_budget_tokens: ag.thinking_budget_tokens || 0,
    is_active: ag.is_active,
  }
}

export function savedMessage(role: string): string {
  return agentLabel(role) + ' 配置已保存'
}

export function pingLoadingKey(ag: Pick<AgentFormState, 'role' | 'provider_config_id'>): string {
  return ag.role + ':' + Number(ag.provider_config_id || 0)
}

export interface PingPayload {
  model_name: string
  role: string
  mode?: 'image' | 'embedding' | 'systemone'
  responses_fast?: boolean
  responses_continuation?: boolean
  image_via_chat?: boolean
  diffusion_mode?: boolean
}

export type PingPlan =
  | { ok: false; error: string }
  | { ok: true; providerId: number; role: string; isPainter: boolean; key: string; payload: PingPayload }

export function planPing(ag: AgentFormState, providers: readonly ProviderConfig[]): PingPlan {
  const providerId = ag.provider_config_id ? Number(ag.provider_config_id) : 0
  const modelName = (ag.model_name || '').trim()
  if (!providerId) return { ok: false, error: '请先选择 Provider' }
  if (!modelName) return { ok: false, error: '请先填写模型名称' }

  const role = ag.role || ''
  const isPainter = isPainterRole(role)
  const payload: PingPayload = { model_name: modelName, role }
  if (isPainter) {
    payload.mode = 'image'
    payload.image_via_chat = ag.image_via_chat || false
    payload.diffusion_mode = ag.diffusion_mode || false
  } else if (isEmbeddingRole(role)) {
    payload.mode = 'embedding'
  } else if (isSystemOneRole(role)) {
    payload.mode = 'systemone'
  } else {
    const flags = responsesFlags(ag, providers)
    if (flags.responses_fast) payload.responses_fast = true
    if (flags.responses_continuation) payload.responses_continuation = true
  }
  return { ok: true, providerId, role, isPainter, key: `${role}:${providerId}`, payload }
}

// NOTE: dimensions 只有嵌入模型的响应才带；缺失或非正数时不显示，避免出现「维度 undefined」
export function pingSuccessMessage(role: string, latencyMs: number, dimensions?: number): string {
  if (isPainterRole(role)) return `Painter 图片模型连通正常，延迟 ${latencyMs} ms`
  if (isEmbeddingRole(role)) {
    const dim = dimensions && dimensions > 0 ? `，向量维度 ${dimensions}` : ''
    return `Embedding 嵌入模型连通正常${dim}，延迟 ${latencyMs} ms`
  }
  if (isSystemOneRole(role)) return `System One 输入分类器连通正常，延迟 ${latencyMs} ms`
  return `${agentLabel(role)} 模型连通正常，延迟 ${latencyMs} ms`
}

export function pingFailureMessage(role: string, reason: string): string {
  let prefix = `${agentLabel(role)} 模型测试失败：`
  if (isPainterRole(role)) prefix = 'Painter 图片模型测试失败：'
  else if (isEmbeddingRole(role)) prefix = 'Embedding 嵌入模型测试失败：'
  else if (isSystemOneRole(role)) prefix = 'System One 输入分类器测试失败：'
  return prefix + reason
}
