// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { afterEach, describe, expect, test, vi } from 'vitest'
import DebriefModal from './DebriefModal.vue'

afterEach(() => vi.unstubAllGlobals())

async function openDebrief(data: Record<string, unknown>) {
  vi.stubGlobal('fetch', vi.fn(async () => ({
    ok: true, json: async () => ({ scenario_name: '雨夜', dice_stats: [], clues_found: 1, ...data }),
  })))
  const wrapper = mount(DebriefModal, {
    props: { open: true, sessionId: 7 },
    global: { plugins: [createPinia()], stubs: { teleport: true } },
  })
  await flushPromises()
  return wrapper
}

describe('结团复盘', () => {
  test('原文模组不虚构总数或完整真相，确认后仅展示 KP 已揭示的线索', async () => {
    const w = await openDebrief({
      source_backed: true, total_clues: null, archive: '秘密原文',
      truth: { clues: [{ summary: '雨中脚印', source: '小巷' }], core_truth: '秘密真相', endings: null, npcs: null },
    })
    expect(w.text()).toContain('已发现线索：1 条')
    expect(w.text()).not.toMatch(/\/|雨中脚印|秘密/)
    await w.findAll('[role="tab"]')[1]!.trigger('click')
    expect(w.text()).not.toMatch(/完整真相|全部结局|雨中脚印/)
    await w.findAll('button').find((b) => b.text() === '确认查看本局记录')!.trigger('click')
    expect(w.text()).toContain('本局 KP 已揭示的线索')
    expect(w.text()).toContain('雨中脚印')
    expect(w.text()).not.toMatch(/全量线索|真实|秘密/)
    expect(fetch).toHaveBeenCalledTimes(1)
    w.unmount()
  })

  test('原文模组无可用线索时不显示空列表', async () => {
    const w = await openDebrief({ source_backed: true, total_clues: null, clues_found: 0, truth: { clues: null } })
    await w.findAll('[role="tab"]')[1]!.trigger('click')
    await w.findAll('button').find((b) => b.text() === '确认查看本局记录')!.trigger('click')
    expect(w.text()).toContain('暂无 KP 揭示的线索记录')
    expect(w.find('article').exists()).toBe(false)
    w.unmount()
  })

  test('旧版模组保留分母、真相和全量线索', async () => {
    const w = await openDebrief({ total_clues: 4, truth: { core_truth: '真相内容', clues: [{ summary: '隐藏纸条' }] } })
    expect(w.text()).toContain('线索收集：1 / 4')
    await w.findAll('[role="tab"]')[1]!.trigger('click')
    await w.findAll('button').find((b) => b.text() === '确认揭晓模组真相与全部结局')!.trigger('click')
    expect(w.text()).toContain('真相内容')
    expect(w.text()).toContain('模组全量线索')
    expect(w.text()).toContain('隐藏纸条')
    w.unmount()
  })
})
