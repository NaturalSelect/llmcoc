import { describe, expect, test } from 'vitest'
import type { AgentFormState, ProviderConfig } from '@/api/adminTypesCore'
import {
  buildSavePayload,
  contextWindowPlaceholder,
  hasContextWindow,
  isEmbeddingRole,
  isPainterRole,
  isSystemOneRole,
  pingFailureMessage,
  pingLoadingKey,
  pingSuccessMessage,
  planPing,
  responsesAvailability,
  savedMessage,
} from './agentActions'

function form(over: Partial<AgentFormState> = {}): AgentFormState {
  return {
    id: 1,
    role: 'director',
    provider_config_id: 4,
    model_name: ' gpt-4o ',
    max_tokens: 1500,
    context_window: 0,
    temperature: 0.7,
    disable_temperature: false,
    responses_fast: false,
    responses_continuation: false,
    supports_pdf_input: false,
    supports_image_input: false,
    image_via_chat: false,
    diffusion_mode: false,
    with_jailbreak: false,
    thinking_level: '',
    thinking_budget_tokens: 0,
    is_active: true,
    ...over,
  }
}

const providers: ProviderConfig[] = [
  { id: 4, name: 'Responses', provider: 'openai-responses', base_url: '', api_key_set: true, is_active: true },
  { id: 9, name: 'Chat Completions', provider: 'openai', base_url: '', api_key_set: true, is_active: true },
]

const enabledResponses = { responses_fast: true, responses_continuation: true }

describe('角色判定', () => {
  test('painter 系与上下文窗口角色', () => {
    expect(isPainterRole('painter')).toBe(true)
    expect(isPainterRole('painter_nsfw')).toBe(true)
    expect(isPainterRole('painter_hq')).toBe(true)
    expect(isPainterRole('director')).toBe(false)
    expect(hasContextWindow('director')).toBe(true)
    expect(hasContextWindow('director_nsfw')).toBe(true)
    expect(hasContextWindow('companion')).toBe(true)
    expect(['chore', 'lawyer'].some(hasContextWindow)).toBe(false)
  })

  test('上下文窗口占位文案按角色区分默认值', () => {
    expect(contextWindowPlaceholder('companion')).toContain('100000')
    expect(contextWindowPlaceholder('director')).not.toContain('100000')
    expect(contextWindowPlaceholder('director_nsfw')).toBe(contextWindowPlaceholder('director'))
  })

  test('embedding 只匹配自身，不被当成画图角色', () => {
    expect(isEmbeddingRole('embedding')).toBe(true)
    expect(isEmbeddingRole('painter')).toBe(false)
    expect(isEmbeddingRole('lawyer')).toBe(false)
    expect(isPainterRole('embedding')).toBe(false)
    expect(hasContextWindow('embedding')).toBe(false)
  })

  test('systemone 只匹配自身，不被当成画图或嵌入角色', () => {
    expect(isSystemOneRole('systemone')).toBe(true)
    expect(isSystemOneRole('embedding')).toBe(false)
    expect(isSystemOneRole('lawyer')).toBe(false)
    expect(isPainterRole('systemone')).toBe(false)
    expect(isEmbeddingRole('systemone')).toBe(false)
    expect(hasContextWindow('systemone')).toBe(false)
  })
})

describe('Responses 开关', () => {
  test.each(['director', 'director_nsfw', 'companion', 'lawyer', 'chore', 'architect', 'compiler', 'qa_guard'])(
    '%s 支持两个开关',
    (role) => {
      expect(responsesAvailability(form({ role }), providers)).toEqual({ fast: true, continuation: true })
    },
  )

  test.each(['parser', 'diffusion_translator'])('%s 只支持快速模式，保存和测试都不会提交续接', (role) => {
    const draft = form({ role, ...enabledResponses })
    expect(responsesAvailability(draft, providers)).toEqual({ fast: true, continuation: false })
    expect(buildSavePayload(draft, providers)).toMatchObject({ responses_fast: true, responses_continuation: false })
    const plan = planPing(draft, providers)
    expect(plan).toMatchObject({ payload: { role, responses_fast: true } })
    expect(plan).not.toHaveProperty('payload.responses_continuation')
  })

  test.each(['painter', 'painter_nsfw', 'painter_hq', 'embedding', 'systemone'])(
    '%s 即使绑定 Responses 也不提交隐藏的开关',
    (role) => {
      const draft = form({ role, ...enabledResponses })
      expect(responsesAvailability(draft, providers)).toEqual({ fast: false, continuation: false })
      expect(buildSavePayload(draft, providers)).toMatchObject({ responses_fast: false, responses_continuation: false })
      const plan = planPing(draft, providers)
      expect(plan.ok).toBe(true)
      expect(plan).not.toHaveProperty('payload.responses_fast')
      expect(plan).not.toHaveProperty('payload.responses_continuation')
    },
  )

  test.each(['', 9, 123] as const)('当前绑定 %s 不支持 Responses 时，保存不会提交隐藏的 true', (provider_config_id) => {
    const draft = form({ provider_config_id, ...enabledResponses })
    expect(buildSavePayload(draft, providers)).toMatchObject({ responses_fast: false, responses_continuation: false })
  })
})

describe('buildSavePayload', () => {
  test('仅两种守秘人保存图片输入开关，隐藏字段即使为真也不提交', () => {
    for (const role of ['director', 'director_nsfw']) {
      expect(buildSavePayload(form({ role, supports_image_input: true }), providers).supports_image_input).toBe(true)
    }
    for (const role of ['companion', 'compiler', 'architect', 'painter']) {
      expect(buildSavePayload(form({ role, supports_image_input: true }), providers)).not.toHaveProperty('supports_image_input')
    }
  })

  test('未绑定提供商（空串）提交 null，缺省数值归零，字符串原样提交', () => {
    const p = buildSavePayload(form({ provider_config_id: '', context_window: '', thinking_budget_tokens: '' }), providers)
    expect(p).toStrictEqual({
      provider_config_id: null,
      model_name: ' gpt-4o ',
      max_tokens: 1500,
      context_window: 0,
      temperature: 0.7,
      disable_temperature: false,
      responses_fast: false,
      responses_continuation: false,
      supports_pdf_input: false,
      supports_image_input: false,
      image_via_chat: false,
      diffusion_mode: false,
      with_jailbreak: false,
      thinking_level: '',
      thinking_budget_tokens: 0,
      is_active: true,
    })
  })

  test('保留已绑定的提供商与各开关；清空的 max_tokens 原样提交给后端校验', () => {
    const p = buildSavePayload(
      form({ provider_config_id: 4, disable_temperature: true, with_jailbreak: true, thinking_level: 'xhigh', thinking_budget_tokens: 2048, max_tokens: '', is_active: false, ...enabledResponses }),
      providers,
    )
    expect(p).toMatchObject({
      provider_config_id: 4,
      disable_temperature: true,
      responses_fast: true,
      responses_continuation: true,
      with_jailbreak: true,
      thinking_level: 'xhigh',
      thinking_budget_tokens: 2048,
      max_tokens: '',
      is_active: false,
    })
  })

  test('保存成功文案带角色名称', () => {
    expect(savedMessage('chore')).toContain('Chore 配置已保存')
  })
})

describe('planPing', () => {
  test('未选提供商 / 未填模型名给出旧文案，提供商优先判断', () => {
    expect(planPing(form({ provider_config_id: '', model_name: '' }), providers)).toStrictEqual({ ok: false, error: '请先选择 Provider' })
    expect(planPing(form({ model_name: '   ' }), providers)).toStrictEqual({ ok: false, error: '请先填写模型名称' })
  })

  test('文本角色：模型名去空格，不带 mode', () => {
    expect(planPing(form(), providers)).toStrictEqual({
      ok: true,
      providerId: 4,
      role: 'director',
      isPainter: false,
      key: 'director:4',
      payload: { model_name: 'gpt-4o', role: 'director' },
    })
  })

  test('画图角色：附带 image 模式与两个开关', () => {
    const plan = planPing(form({ role: 'painter_nsfw', provider_config_id: 2, model_name: 'dall-e-3', diffusion_mode: true }), providers)
    expect(plan).toMatchObject({
      ok: true,
      isPainter: true,
      key: 'painter_nsfw:2',
      payload: { model_name: 'dall-e-3', role: 'painter_nsfw', mode: 'image', image_via_chat: false, diffusion_mode: true },
    })
  })

  test('embedding 角色：附带 embedding 模式，不带画图开关', () => {
    const plan = planPing(form({ role: 'embedding', provider_config_id: 3, model_name: ' text-embedding-3-small ' }), providers)
    expect(plan).toStrictEqual({
      ok: true,
      providerId: 3,
      role: 'embedding',
      isPainter: false,
      key: 'embedding:3',
      payload: { model_name: 'text-embedding-3-small', role: 'embedding', mode: 'embedding' },
    })
  })

  test('systemone 角色：附带 systemone 模式，不带画图开关', () => {
    const plan = planPing(form({ role: 'systemone', provider_config_id: 4, model_name: ' jev-latest ' }), providers)
    expect(plan).toStrictEqual({
      ok: true,
      providerId: 4,
      role: 'systemone',
      isPainter: false,
      key: 'systemone:4',
      payload: { model_name: 'jev-latest', role: 'systemone', mode: 'systemone' },
    })
  })

  test('非 Responses 提供商忽略隐藏的 true', () => {
    const plan = planPing(form({ provider_config_id: 9, ...enabledResponses }), providers)
    expect(plan).toMatchObject({ ok: true, providerId: 9 })
    expect(plan).not.toHaveProperty('payload.responses_fast')
    expect(plan).not.toHaveProperty('payload.responses_continuation')
  })

  test('提供商 ID 无法转成数字时视为未选', () => {
    expect(planPing(form({ provider_config_id: 'abc' as unknown as number }), providers)).toStrictEqual({ ok: false, error: '请先选择 Provider' })
  })
})

describe('pingLoadingKey 与提示文案', () => {
  test('未绑定时键为 role:0', () => {
    expect(pingLoadingKey({ role: 'lawyer', provider_config_id: '' })).toBe('lawyer:0')
    expect(pingLoadingKey({ role: 'lawyer', provider_config_id: 5 })).toBe('lawyer:5')
  })

  test('成功与失败文案区分画图角色', () => {
    expect(pingSuccessMessage('painter', 120)).toBe('Painter 图片模型连通正常，延迟 120 ms')
    expect(pingSuccessMessage('lawyer', 80)).toBe('⚖️ Lawyer 模型连通正常，延迟 80 ms')
    expect(pingFailureMessage('painter_nsfw', 'boom')).toBe('Painter 图片模型测试失败：boom')
    expect(pingFailureMessage('lawyer', 'boom')).toBe('⚖️ Lawyer 模型测试失败：boom')
  })

  test('embedding 成功文案带维度与延迟；响应没带维度时只显示延迟', () => {
    expect(pingSuccessMessage('embedding', 95, 1536)).toBe('Embedding 嵌入模型连通正常，向量维度 1536，延迟 95 ms')
    expect(pingSuccessMessage('embedding', 95)).toBe('Embedding 嵌入模型连通正常，延迟 95 ms')
    expect(pingSuccessMessage('embedding', 95, 0)).toBe('Embedding 嵌入模型连通正常，延迟 95 ms')
    expect(pingSuccessMessage('lawyer', 80, 1536)).toBe('⚖️ Lawyer 模型连通正常，延迟 80 ms')
    expect(pingFailureMessage('embedding', 'boom')).toBe('Embedding 嵌入模型测试失败：boom')
  })

  test('systemone 成功与失败文案区分输入分类器', () => {
    expect(pingSuccessMessage('systemone', 210)).toBe('System One 输入分类器连通正常，延迟 210 ms')
    expect(pingFailureMessage('systemone', 'boom')).toBe('System One 输入分类器测试失败：boom')
  })
})
