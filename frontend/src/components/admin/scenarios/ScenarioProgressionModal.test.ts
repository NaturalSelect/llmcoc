// NOTE: @vitest-environment jsdom
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { AdminScenario } from '@/api/adminTypesContent'
import { useUiStore } from '@/stores/ui'
import ScenarioProgressionModal from './ScenarioProgressionModal.vue'

const request = vi.fn()
enableAutoUnmount(afterEach)
beforeEach(() => {
  setActivePinia(createPinia())
  request.mockReset().mockResolvedValue(new Response('{"id":9}', { status: 201 }))
  vi.stubGlobal('fetch', request)
})
afterEach(() => vi.unstubAllGlobals())

function source() {
  const clues = [
    { summary: '抽屉里的钥匙', source: '书桌', on_reveal: { id: '旧钥匙', set_flags: ['钥匙'], kp_note: '铜制' } },
    { summary: '地下室地图' },
    { summary: '撕碎的信纸' },
  ]
  return {
    id: 5,
    name: '雨夜',
    data: JSON.stringify({ clues: [...clues].reverse() }),
    content: {
      scenes: [
        {
          id: '旧 场景/一', name: '书房', description: '积满灰尘', triggers: ['推门，照明', '寻找书架'],
          on_enter: { requires_all: ['钥匙'], set_flags: ['开门'], kp_note: '门有响声' },
        },
        { id: 'hall', name: '大厅', description: '漆黑', triggers: null },
      ],
      clues,
    },
  }
}

function openForm(scenario: AdminScenario = source()) {
  const w = mount(ScenarioProgressionModal, { props: { open: true, scenario }, global: { stubs: { teleport: true } } })
  const click = (text: string) => w.findAll('button').find((b) => b.text().includes(text))!.trigger('click')
  const value = (selector: string) => w.get<HTMLInputElement>(selector).element.value
  const submit = () => w.get('form').trigger('submit')
  return { w, click, value, submit }
}

test('按已解码的线索顺序回填；取消丢弃草稿，不改变原模组', async () => {
  const scenario = source()
  const { w, value, click } = openForm(scenario)
  expect(w.text()).toContain('不会修改原模组《雨夜》')
  expect(w.text()).toContain('不影响已有房间')
  expect(w.text()).toContain('仅供 KP 参考，不会自动生效')
  expect(value('#scene-name')).toBe('书房')
  expect(value('#scene-description')).toBe('积满灰尘')
  expect(value('#scene-triggers')).toBe('推门，照明\n寻找书架')
  expect(value('#rule-requires')).toBe('钥匙')
  expect(value('#rule-flags')).toBe('开门')
  expect(value('#rule-note')).toBe('门有响声')
  await w.get('#scene-name').setValue('卧室')
  await w.get('#scene-triggers').setValue('敲门')
  await click('删除规则')
  await click('线索')
  expect(w.text()).toContain('来源：书桌')
  expect(value('#rule-id')).toBe('旧钥匙')
  expect(value('#rule-flags')).toBe('钥匙')
  expect(value('#rule-note')).toBe('铜制')
  await w.get('#rule-flags').setValue('银钥匙')
  await click('取消')
  expect(w.emitted('close')).toHaveLength(1)
  expect(request).not.toHaveBeenCalled()
  expect(scenario).toStrictEqual(source())
  await w.setProps({ open: false })
  await w.setProps({ open: true })
  expect(value('#scene-name')).toBe('书房')
  expect(value('#rule-requires')).toBe('钥匙')
  await click('线索')
  expect(value('#rule-flags')).toBe('钥匙')
})

test('增删两种规则，仅提交完整场景和按原位置留空的线索规则，不拆分文字提示中的逗号', async () => {
  const { w, click, submit } = openForm()
  await w.get('#revision-name').setValue(' 雨夜新版 ')
  await w.get('#scene-name').setValue('藏书室')
  await w.get('#scene-description').setValue('积满灰尘的长桌')
  await w.get('#scene-triggers').setValue('推门，照明\n\n 看账本 ')
  await click('删除规则')
  expect(w.find('#rule-requires').exists()).toBe(false)
  await w.get('#revision-scene').setValue('1')
  await click('添加规则')
  await w.get('#rule-requires').setValue('地图, 信件')
  await w.get('#rule-flags').setValue('到达')
  await w.get('#rule-note').setValue(' 留意灯光 ')
  await click('线索')
  await click('删除规则')
  expect(w.find('#rule-id').exists()).toBe(false)
  await w.get('#revision-clue').setValue('1')
  await click('添加规则')
  await w.get('#rule-id').setValue(' 地图.map_1-a ')
  await w.get('#rule-flags').setValue('地图， 信件')
  await submit()
  await flushPromises()
  expect(request).toHaveBeenCalledTimes(1)
  expect(JSON.parse(request.mock.calls[0][1].body)).toStrictEqual({
    name: '雨夜新版',
    scenes: [
      { id: '旧 场景/一', name: '藏书室', description: '积满灰尘的长桌', triggers: ['推门，照明', '看账本'] },
      {
        id: 'hall', name: '大厅', description: '漆黑', triggers: [],
        on_enter: { requires_all: ['地图', '信件'], set_flags: ['到达'], kp_note: '留意灯光' },
      },
    ],
    clue_rules: [null, { id: '地图.map_1-a', set_flags: ['地图', '信件'] }, null],
  })
  expect(w.emitted('saved')).toHaveLength(1)
})

test('保存期间不重复请求；重名 409 显示原始错误、保留输入，改名后重试成功', async () => {
  let finish!: (response: Response) => void
  request.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve }))
  const { w, submit, value } = openForm()
  await w.get('#revision-name').setValue('已有名称')
  await w.get('#rule-note').setValue('不要漏掉烛火')
  await submit()
  await submit()
  expect(request).toHaveBeenCalledTimes(1)
  expect(w.get('button[type="submit"]').attributes('disabled')).toBeDefined()
  await w.get('button[aria-label="关闭"]').trigger('click')
  expect(w.emitted('close')).toBeUndefined()
  finish(new Response('{"error":"已有同名模组，请换一个名称"}', { status: 409 }))
  await flushPromises()
  expect(useUiStore().toasts.at(-1)).toMatchObject({ type: 'error', message: '已有同名模组，请换一个名称' })
  expect(w.emitted('saved')).toBeUndefined()
  expect(value('#revision-name')).toBe('已有名称')
  expect(value('#rule-note')).toBe('不要漏掉烛火')
  await w.get('#revision-name').setValue('新名称')
  await submit()
  await flushPromises()
  expect(request).toHaveBeenCalledTimes(2)
  const payload = JSON.parse(request.mock.calls[1][1].body)
  expect(payload.name).toBe('新名称')
  expect(payload.scenes[0].on_enter.kp_note).toBe('不要漏掉烛火')
  expect(payload.clue_rules).toEqual([source().content.clues[0].on_reveal, null, null])
  expect(w.emitted('saved')).toHaveLength(1)
})

test('线索规则校验标识、标记、非空效果和按码点计数的提醒', async () => {
  const { w, click, submit } = openForm({ id: 1, name: '线索集', content: { clues: [{ summary: '脚印' }] } })
  await click('添加规则')
  for (const id of ['', '有 空格', 'a'.repeat(65)]) {
    await w.get('#rule-id').setValue(id)
    await submit()
    expect(useUiStore().toasts.at(-1)?.message).toContain('规则标识')
  }
  await w.get('#rule-id').setValue('a'.repeat(64))
  await submit()
  expect(useUiStore().toasts.at(-1)?.message).toContain('请设置标记或填写 KP 提醒')
  await w.get('#rule-flags').setValue('非法/标记')
  await submit()
  expect(useUiStore().toasts.at(-1)?.message).toContain('标记格式')
  await w.get('#rule-flags').setValue('')
  const note = '𠮷'.repeat(1000)
  await w.get('#rule-note').setValue(note + '字')
  await submit()
  expect(useUiStore().toasts.at(-1)?.message).toContain('1000')
  expect(request).not.toHaveBeenCalled()
  await w.get('#rule-note').setValue(note)
  await submit()
  expect(request).toHaveBeenCalledTimes(1)
})

test('旧模组可以补齐场景 ID，在提交前定位重复的 ID', async () => {
  const scenes = [{ name: '一层' }, { name: '二层', id: 'upper' }]
  const { w, submit, value } = openForm({ id: 1, name: '老宅', content: { scenes } })
  await submit()
  expect(useUiStore().toasts.at(-1)?.message).toContain('缺少 ID')
  await w.get('#scene-id').setValue('upper')
  await submit()
  expect(value('#revision-scene')).toBe('1')
  expect(useUiStore().toasts.at(-1)?.message).toContain('ID 重复')
  expect(request).not.toHaveBeenCalled()
  await w.get('#revision-scene').setValue('0')
  await w.get('#scene-id').setValue(' ground ')
  await submit()
  expect(JSON.parse(request.mock.calls[0][1].body).scenes[0].id).toBe('ground')
})

test('首访规则不可为空；循环依赖定位到不可达场景，有可达来源后允许逆序多级解锁', async () => {
  const scenes = [
    { id: '终点', name: '终点', on_enter: { requires_all: ['乙'] } },
    { id: '中转', name: '中转', on_enter: { requires_all: ['甲'], set_flags: ['乙'] } },
    { id: '起点', name: '起点' },
  ]
  const { w, click, submit, value } = openForm({ id: 1, name: '迷宫', content: { scenes } })
  await w.get('#revision-scene').setValue('2')
  await click('添加规则')
  await submit()
  expect(useUiStore().toasts.at(-1)?.message).toContain('至少一项')
  await w.get('#rule-requires').setValue('乙')
  await w.get('#rule-flags').setValue('甲')
  await submit()
  expect(useUiStore().toasts.at(-1)?.message).toContain('前置标记「乙」没有可达来源')
  expect(value('#revision-scene')).toBe('0')
  expect(request).not.toHaveBeenCalled()
  await w.get('#revision-scene').setValue('2')
  await w.get('#rule-requires').setValue('')
  await submit()
  expect(request).toHaveBeenCalledTimes(1)
})
