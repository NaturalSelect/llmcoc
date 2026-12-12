// NOTE: @vitest-environment jsdom
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ApiError } from '@/api/client'
import { useAuthStore } from '@/stores/auth'
import { useUiStore } from '@/stores/ui'
import CreateSessionModal from './CreateSessionModal.vue'

const api = vi.hoisted(() => vi.fn())
vi.mock('@/api/client', async (orig) => ({ ...(await orig<typeof import('@/api/client')>()), api }))

const ordinary = { id: 3, name: '即兴翻牌', description: '偏爱旧事回扣', nsfw: false }
const midnight = { id: 6, name: '午夜场', description: '深夜电台', nsfw: true }
const presets = vi.fn()
const create = vi.fn()
const toggle = 'input[type="checkbox"]'

enableAutoUnmount(afterEach)
beforeEach(() => {
  setActivePinia(createPinia())
  create.mockReset().mockResolvedValue({ id: 8 })
  presets.mockReset().mockImplementation(async (nsfw) => nsfw ? [ordinary, midnight] : [ordinary])
  api.mockReset().mockImplementation(async (method, path, body) => {
    if (path.startsWith('/api/scenarios?')) return { items: [{ id: 1, name: '雾中' }] }
    if (path.startsWith('/api/sessions/storytellers?')) return presets(path.endsWith('enable_nsfw=true'))
    if (method === 'POST' && path === '/api/sessions') return create(body)
    throw new Error(path)
  })
})

async function openModal() {
  const wrapper = mount(CreateSessionModal, { props: { open: true }, global: { stubs: { teleport: true } } })
  await flushPromises()
  await wrapper.get('button[aria-pressed]').trigger('click')
  return wrapper
}

test('原版始终可选，选中预设显示简介，建房只提交 ID', async () => {
  const w = await openModal()
  expect(w.get('select').element.value).toBe('0')
  expect(w.text()).toContain('冷面吐槽')
  expect(w.text()).not.toContain('午夜场')
  await w.get('select').setValue('3')
  expect(w.text()).toContain(ordinary.description)
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(create).toHaveBeenCalledWith({
    name: '雾中', scenario_id: 1, storyteller_id: 3, password: '', max_players: 4, enable_nsfw: false, evolve_backstory: false,
  })
  expect(w.emitted('created')).toEqual([[{ id: 8 }]])
})

test('切换分级保留普通预设，关闭时立即移除限定选项，重新打开恢复原版', async () => {
  const w = await openModal()
  await w.get('select').setValue('3')
  await w.get(toggle).setValue(true)
  await flushPromises()
  expect(w.get('select').element.value).toBe('3')
  expect(w.text()).toContain('午夜场')
  await w.get(toggle).setValue(false)
  await flushPromises()
  expect(w.get('select').element.value).toBe('3')
  await w.get(toggle).setValue(true)
  await flushPromises()
  await w.get('select').setValue('6')
  expect(w.text()).toContain(midnight.description)
  await w.get(toggle).setValue(false)
  expect(w.text()).not.toContain('午夜场')
  expect(w.get('select').element.value).toBe('0')
  await w.get('select').setValue('3')
  await w.setProps({ open: false })
  await w.setProps({ open: true })
  await flushPromises()
  expect(w.get('select').element.value).toBe('0')
  expect(presets).toHaveBeenLastCalledWith(false)
})

test('快速切换后不采纳迟到的 NSFW 列表', async () => {
  const w = await openModal()
  let resolve!: (value: unknown) => void
  presets.mockImplementationOnce(() => new Promise((done) => { resolve = done }))
  await w.get(toggle).setValue(true)
  await w.get(toggle).setValue(false)
  await flushPromises()
  await w.get('select').setValue('3')
  resolve([midnight])
  await flushPromises()
  expect(w.text()).not.toContain('午夜场')
  expect(w.get('select').element.value).toBe('3')
})

test('站点禁用或加载失败时仍能创建原版房间', async () => {
  useAuthStore().publicSettings.allowNSFW = false
  presets.mockRejectedValueOnce(new Error('失败'))
  const w = await openModal()
  expect(w.text()).not.toContain('启用 NSFW')
  expect(presets).toHaveBeenCalledWith(false)
  expect(w.findAll('option')).toHaveLength(1)
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(create.mock.calls[0][0]).not.toHaveProperty('storyteller_id')
  expect(w.emitted('created')).toHaveLength(1)
})

test('提交时预设失效，提示并刷新选项，不自动改用原版建房', async () => {
  const w = await openModal()
  await w.get('select').setValue('3')
  create.mockRejectedValueOnce(new ApiError('预设已不可用，请重新选择', 400))
  presets.mockResolvedValueOnce([])
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(useUiStore().toasts.at(-1)?.message).toContain('重新选择')
  expect(presets).toHaveBeenCalledTimes(2)
  expect(w.text()).not.toContain('即兴翻牌')
  expect(w.get('select').element.value).toBe('0')
  expect(create).toHaveBeenCalledTimes(1)
  expect(w.emitted('close')).toBeUndefined()
})
