// NOTE: @vitest-environment jsdom
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { useUiStore } from '@/stores/ui'
import StorytellerFormModal from './StorytellerFormModal.vue'

const api = vi.hoisted(() => vi.fn())
vi.mock('@/api/client', () => ({ api }))
const editing = { id: 12, name: '炉边慢谈', description: '公开简介', personality: '护短', pacing: '先给一拍喘息', nsfw: true, is_active: true }

function openForm() {
  return mount(StorytellerFormModal, { props: { open: true, editing }, global: { stubs: { teleport: true } } })
}

enableAutoUnmount(afterEach)
beforeEach(() => {
  setActivePinia(createPinia())
  api.mockReset().mockResolvedValue({})
})

test.each([
  ['name', 40], ['description', 200], ['personality', 2000], ['pacing', 1000],
] as const)('%s 必填，去空白后按码点限制字数', async (key, limit) => {
  const w = openForm()
  const field = '#storyteller-' + key
  const text = '𠮷'.repeat(limit)
  for (const invalid of ['   ', text + '字']) {
    await w.get(field).setValue(invalid)
    await w.get('form').trigger('submit')
    expect(api).not.toHaveBeenCalled()
    expect(useUiStore().toasts.at(-1)?.type).toBe('error')
  }
  await w.get(field).setValue(' ' + text + ' ')
  expect(w.get(`[data-count="${key}"]`).text()).toBe(`${limit}/${limit}`)
  await w.get('form').trigger('submit')
  expect(api).toHaveBeenCalledWith('PUT', '/api/admin/storytellers/12', expect.objectContaining({ [key]: text }))
})

test('保存中不重复提交，失败后保留输入，切换到新建时重置', async () => {
  let reject!: (error: Error) => void
  api.mockImplementationOnce(() => new Promise((_, fail) => { reject = fail }))
  const w = openForm()
  await w.get('#storyteller-name').setValue('新名称')
  await w.get('form').trigger('submit')
  await w.get('form').trigger('submit')
  expect(api).toHaveBeenCalledTimes(1)
  reject(new Error('网络中断'))
  await flushPromises()
  expect(useUiStore().toasts.at(-1)?.message).toBe('网络中断')
  expect(w.emitted('saved')).toBeUndefined()
  expect(w.get<HTMLInputElement>('#storyteller-name').element.value).toBe('新名称')
  await w.setProps({ open: false })
  await w.setProps({ open: true, editing: null })
  expect(w.get<HTMLInputElement>('#storyteller-name').element.value).toBe('')
  expect(w.get<HTMLInputElement>('#storyteller-nsfw').element.checked).toBe(false)
  expect(w.get<HTMLInputElement>('#storyteller-active').element.checked).toBe(true)
})
