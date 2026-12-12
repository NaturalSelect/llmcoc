// NOTE: @vitest-environment jsdom
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import AdminView from './AdminView.vue'
import StorytellersTab from './StorytellersTab.vue'

const api = vi.hoisted(() => vi.fn())
vi.mock('@/api/client', () => ({ api }))
const path = '/api/admin/storytellers'
const firstPage = path + '?page=1&page_size=20'
const preset = { name: '午夜场', description: '深夜电台', personality: '私有性格', pacing: '私有节奏', nsfw: true, is_active: true }
const page = { items: [{ id: 5, ...preset }], page: 1, total: 2, total_pages: 2 }

enableAutoUnmount(afterEach)
beforeEach(() => {
  setActivePinia(createPinia())
  api.mockReset().mockResolvedValue(page)
})

test('后台路由直达 Story Teller，列表只展示简介和状态', async () => {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/admin/:tab?', name: 'admin', component: AdminView }] })
  await router.push('/admin/storytellers')
  const w = mount(AdminView, { global: { plugins: [router] } })
  await vi.waitFor(() => expect(w.text()).toContain('深夜电台'))
  expect(w.get('[role="tab"][aria-selected="true"]').text()).toBe('Story Teller')
  expect(api).toHaveBeenCalledWith('GET', firstPage)
  expect(w.get('li').text()).toContain('仅限 NSFW')
  expect(w.get('li').text()).not.toContain('私有')
  expect(w.text()).toContain('冷面吐槽')
})

test('新建时只提交可编辑字段，成功后关闭弹窗并刷新', async () => {
  const w = mount(StorytellersTab, { global: { stubs: { teleport: true } } })
  await flushPromises()
  await w.findAll('button').find((b) => b.text().includes('新建预设'))!.trigger('click')
  const input = { name: '即兴翻牌', description: '爱起哄', personality: '随性', pacing: '接住玩家的奇招' }
  for (const [field, text] of Object.entries(input)) await w.get('#storyteller-' + field).setValue(` ${text} `)
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(api).toHaveBeenNthCalledWith(2, 'POST', path, { ...input, nsfw: false, is_active: true })
  expect(api).toHaveBeenNthCalledWith(3, 'GET', firstPage)
  expect(w.find('[role="dialog"]').exists()).toBe(false)
})

test('翻页编辑时可同时关闭限定和启用，保存后仍刷新当前页', async () => {
  const w = mount(StorytellersTab, { global: { stubs: { teleport: true } } })
  await flushPromises()
  api.mockResolvedValueOnce({ ...page, page: 2 })
  await w.findAll('button').find((b) => b.text() === '下一页')!.trigger('click')
  await flushPromises()
  await w.get('li button').trigger('click')
  expect(w.get<HTMLTextAreaElement>('#storyteller-personality').element.value).toBe(preset.personality)
  await w.get('#storyteller-nsfw').setValue(false)
  await w.get('#storyteller-active').setValue(false)
  const updated = { ...preset, nsfw: false, is_active: false }
  api.mockResolvedValueOnce(updated).mockResolvedValueOnce({ ...page, page: 2, items: [{ id: 5, ...updated }] })
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(api).toHaveBeenNthCalledWith(3, 'PUT', path + '/5', updated)
  expect(api).toHaveBeenNthCalledWith(4, 'GET', path + '?page=2&page_size=20')
  expect(w.get('li').text()).toContain('已停用')
  expect(w.get('li').text()).not.toContain('仅限 NSFW')
})
