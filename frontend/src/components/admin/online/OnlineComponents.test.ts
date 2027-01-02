// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import type { BrowseItem, DownloadFailure, OnlineModule, OnlineModuleDetail, OnlineModuleDocument } from '@/api/adminTypesOnline'
import { useOnlineTasksStore } from '@/stores/onlineTasks'
import { useUiStore } from '@/stores/ui'
import { FakeWebSocket } from '@/testing/fakeWebSocket'
import OnlineBrowsePanel from './OnlineBrowsePanel.vue'
import OnlineModuleDetailModal from './OnlineModuleDetailModal.vue'

interface Call {
  method: string
  path: string
  body: unknown
}
let calls: Call[] = []
let routes: Record<string, unknown | (() => unknown)> = {}

function stubFetch() {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (path: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET'
      calls.push({ method, path, body: typeof init?.body === 'string' ? JSON.parse(init.body) : init?.body })
      const key = `${method} ${path}`
      const raw = key in routes ? routes[key] : routes[`${method} ${path.split('?')[0]}`]
      if (raw === undefined) return { ok: false, status: 404, json: async () => ({ error: '无路由 ' + key }) }
      const hit = typeof raw === 'function' ? (raw as () => unknown)() : raw
      return { ok: true, status: 200, json: async () => hit }
    }),
  )
}

const module_ = (over: Partial<OnlineModule> = {}): OnlineModule => ({
  id: 7,
  source: 'cnmods',
  source_key: '1850',
  title: '雨夜档案',
  author: '某作者',
  share_url: 'https://example.lanzoul.com/abc',
  meta: { module_age: '现代', min_amount: 2, max_amount: 4, opinion: '<p>好玩&nbsp;的团</p>' },
  status: 'extracted',
  error: '',
  stage: '',
  stage_note: '',
  task_started_at: null,
  archive_name: 'a.zip',
  archive_size: 2048,
  archive_sha256: 'deadbeef',
  license_override_by: null,
  license_override_at: null,
  scenario_id: null,
  created_at: '2026-11-14T08:00:00Z',
  updated_at: '2026-11-14T08:00:00Z',
  ...over,
})

const doc = (over: Partial<OnlineModuleDocument> = {}): OnlineModuleDocument => ({
  id: 11,
  online_module_id: 7,
  path: '雨夜档案.docx',
  kind: 'docx',
  runes: 5000,
  text_bytes: 15000,
  has_original: true,
  truncated: false,
  candidate: true,
  ocr: false,
  garbled: false,
  license_hits: [],
  preview: '这是正文的前三百字预览',
  ...over,
})

const rawPdf = () => doc({
  path: '模组/雨夜档案.pdf', kind: 'pdf', direct_pdf: true, runes: 5000, candidate: false,
})

const detail = (m: Partial<OnlineModule> = {}, docs: OnlineModuleDocument[] = [doc()]): OnlineModuleDetail => ({
  module: module_(m),
  documents: docs,
})

const browseItem = (over: Partial<BrowseItem> = {}): BrowseItem => ({
  keyId: '1850',
  title: '雨夜档案',
  article: '某作者',
  moduleType: 'COC',
  moduleAge: '现代',
  structure: '线性',
  minAmount: 2,
  maxAmount: 4,
  minDuration: 3,
  maxDuration: 4,
  freeLevel: '',
  releaseDate: '2024-05-06 10:00:00',
  url: 'https://example.lanzoul.com/abc',
  opinion: '<p>好玩&nbsp;的团</p>',
  moduleVersion: '1.0',
  occurrencePlace: '上海',
  original: '',
  local: null,
  ...over,
})

const buttons = () => Array.from(document.body.querySelectorAll('button'))
const buttonByText = (text: string) => buttons().find((b) => b.textContent?.trim() === text) as HTMLButtonElement | undefined

// 弹窗和面板依赖的任务进度来自 store；测试里用假 WebSocket 推帧，走和生产一样的路径
function connectTasks() {
  useOnlineTasksStore().acquire()
  FakeWebSocket.last.recv({ type: 'snapshot', data: { modules: [] } })
}
const pushModule = (m: OnlineModule) => FakeWebSocket.last.recv({ type: 'module', data: m })

beforeEach(() => {
  setActivePinia(createPinia())
  localStorage.setItem('coc_token', 't')
  document.body.innerHTML = ''
  calls = []
  routes = {}
  vi.unstubAllGlobals()
  stubFetch()
  FakeWebSocket.install()
})

afterEach(() => {
  useOnlineTasksStore().release()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  localStorage.clear()
})

describe('OnlineModuleDetailModal', () => {
  const mountModal = () =>
    mount(OnlineModuleDetailModal, { props: { open: true, moduleId: 7 }, attachTo: document.body, global: { plugins: [] } })

  const primary = (id: number) => document.querySelector<HTMLInputElement>(`input[name="document_id"][value="${id}"]`)!
  const supplement = (id: number) => document.querySelector<HTMLInputElement>(`input[name="supplementary_document_ids"][value="${id}"]`)!
  const reviewBox = () => document.querySelector<HTMLInputElement>('input[name="confirm_review"]')!
  const reviewList = () => document.querySelector('[aria-label="本次审阅清单"]')?.textContent ?? ''
  async function review() {
    if (!reviewBox().checked) reviewBox().click()
    await flushPromises()
    expect(reviewBox().checked).toBe(true)
  }
  const singleRequest = {
    document_id: 11, supplementary_document_ids: [], reviewed_document_ids: [11], archive_sha256: 'deadbeef', confirm_review: true,
  }

  test('其他管理员清空时关闭已删除条目的详情，移除审阅材料', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({}, [doc()])
    connectTasks()
    const w = mountModal()
    await flushPromises()
    expect(reviewList()).toContain('主文档')
    FakeWebSocket.last.recv({ type: 'cleared', data: { ids: [6] } })
    await flushPromises()
    expect(w.emitted('close')).toBeUndefined()
    FakeWebSocket.last.recv({ type: 'cleared', data: { ids: [7, 8] } })
    await flushPromises()
    expect(w.emitted('close')).toHaveLength(1)
    expect(reviewList()).toBe('')
    w.unmount()
  })

  test('命中版权且未放行：编译按钮禁用并写明原因；放行后还需单独审阅', async () => {
    let current = detail({}, [doc({ license_hits: ['禁止投喂AI'], preview: '前文禁止投喂AI后文' })])
    routes['GET /api/admin/online-modules/7'] = () => current
    routes['POST /api/admin/online-modules/7/license-override'] = () => {
      current = detail({ license_override_at: '2026-11-14T09:00:00Z', license_override_by: 1 }, current.documents)
      return current.module
    }
    const w = mountModal()
    await flushPromises()

    const compile = buttonByText('编译')!
    expect(compile.disabled).toBe(true)
    expect(document.body.querySelector('[data-testid="compile-block-reason"]')?.textContent).toBe('所选文档命中版权筛查，需先放行')
    // 命中片段在预览里高亮
    expect(document.body.querySelector('mark')?.textContent).toBe('禁止投喂AI')

    const ui = useUiStore()
    buttonByText('放行')!.click()
    await flushPromises()
    expect(ui.confirmState).toMatchObject({ danger: true, confirmText: '放行' })
    expect(ui.confirmState?.message).toContain('你确认已阅读原文并认为可以编译')
    ui.resolveConfirm(true)
    await flushPromises()

    expect(calls.some((c) => c.method === 'POST' && c.path === '/api/admin/online-modules/7/license-override')).toBe(true)
    await review()
    expect(buttonByText('编译')!.disabled).toBe(false)
    expect(document.body.querySelector('[data-testid="compile-block-reason"]')).toBeNull()
    expect(w.emitted('changed')).toHaveLength(1)
    w.unmount()
  })

  test('乱码文档：显示「疑似乱码」徽标并禁用编译；OCR 文档显示「OCR 识别」徽标', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({}, [
      doc({ id: 1, path: 'bad.pdf', kind: 'pdf', runes: 9000, garbled: true, candidate: false }),
      doc({ id: 2, path: 'scan.pdf', kind: 'pdf', runes: 5000, ocr: true }),
    ])
    const w = mountModal()
    await flushPromises()

    const text = document.body.textContent ?? ''
    expect(text).toContain('疑似乱码')
    expect(text).toContain('OCR 识别')
    expect(primary(1).disabled).toBe(true)
    expect(primary(2).checked).toBe(true)
    expect(text).toContain('所选文档的文字提取结果是乱码')
    await review()
    expect(buttonByText('编译')!.disabled).toBe(false)
    w.unmount()
  })

  test('可读的直传 PDF 优先于非候选文本，提供正文预览；下载用 Authorization 头并保存原文件名', async () => {
    const pdfPath = '/api/admin/online-modules/7/documents/11/original'
    routes['GET /api/admin/online-modules/7'] = detail({}, [doc({ id: 12, candidate: false }), rawPdf()])
    const pdf = new Blob(['%PDF-1.7'], { type: 'application/pdf' })
    const baseFetch = globalThis.fetch
    const fetchPdf = vi.fn(async (_path: string, _init?: RequestInit) => ({ ok: true, blob: async () => pdf }))
    vi.stubGlobal('fetch', (path: string, init?: RequestInit) => path === pdfPath ? fetchPdf(path, init) : baseFetch(path, init))
    const createObjectURL = vi.fn(() => 'blob:original-pdf')
    const revokeObjectURL = vi.fn()
    vi.stubGlobal('URL', class extends URL {
      static createObjectURL = createObjectURL
      static revokeObjectURL = revokeObjectURL
    })
    const saved: Array<{ name: string; href: string }> = []
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      saved.push({ name: this.download, href: this.href })
    })
    const w = mountModal()
    await flushPromises()

    const selected = document.body.querySelector('button[aria-pressed="true"]')!
    expect(selected.textContent).toContain('原始 PDF')
    expect(selected.textContent).toContain('5000 字')
    expect(document.body.querySelector('[data-testid="doc-text"]')?.textContent).toContain('这是正文的前三百字预览')
    expect(buttonByText('查看全文')).toBeDefined()
    expect(calls.some((c) => c.path.includes('/documents/'))).toBe(false)
    expect(fetchPdf).not.toHaveBeenCalled()
    buttonByText('下载原件')!.click()
    await flushPromises()

    expect(fetchPdf).toHaveBeenCalledExactlyOnceWith(pdfPath, { method: 'GET', headers: { Authorization: 'Bearer t' } })
    expect(createObjectURL).toHaveBeenCalledWith(pdf)
    expect(saved).toEqual([{ name: '雨夜档案.pdf', href: 'blob:original-pdf' }])
    await vi.waitFor(() => expect(revokeObjectURL).toHaveBeenCalledWith('blob:original-pdf'))
    w.unmount()
  })

  test('取消放行确认：不发请求，编译仍禁用', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({}, [doc({ license_hits: ['x'] })])
    const w = mountModal()
    await flushPromises()
    const ui = useUiStore()
    buttonByText('放行')!.click()
    await flushPromises()
    ui.resolveConfirm(false)
    await flushPromises()
    expect(calls.some((c) => c.path.endsWith('/license-override'))).toBe(false)
    expect(buttonByText('编译')!.disabled).toBe(true)
    w.unmount()
  })

  test('默认选中可用的候选文档，主文档超过 512 KiB 时禁选；未提取时禁用编译', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({}, [
      doc({ id: 1, path: 'big.pdf', runes: 9000, candidate: false }),
      doc({ id: 2, path: 'main.docx', runes: 180_000, text_bytes: 540_000 }),
      doc({ id: 3, path: 'short.txt', runes: 800 }),
    ])
    const w = mountModal()
    await flushPromises()
    const pressed = Array.from(document.body.querySelectorAll('button[aria-pressed="true"]'))
    expect(pressed).toHaveLength(1)
    expect(pressed[0]!.textContent).toContain('short.txt')
    expect(primary(2).disabled).toBe(true)
    expect(supplement(2).disabled).toBe(false)
    expect(document.body.textContent).toContain('正文超过 512 KiB')
    w.unmount()

    routes['GET /api/admin/online-modules/7'] = detail({ status: 'failed', error: '被拦截' }, [])
    const w2 = mountModal()
    await flushPromises()
    expect(buttonByText('编译')!.disabled).toBe(true)
    expect(document.body.querySelector('[data-testid="compile-block-reason"]')?.textContent).toBe('未提取')
    expect(document.body.textContent).toContain('自动下载失败，请打开分享页手动下载后上传')
    w2.unmount()
  })

  test('旧档无原件时不自动取全文，提示重新提取且禁用发布', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({}, [doc({ id: 5, runes: 300_000, text_bytes: 300_000, has_original: false })])
    const w = mountModal()
    await flushPromises()
    expect(calls.some((c) => c.path.includes('/documents/'))).toBe(false)
    expect(document.body.textContent).toContain('未保存原件，无法下载')
    expect(buttonByText('下载原件')).toBeUndefined()
    expect(document.body.textContent).toContain('请重新下载或上传')
    expect(buttonByText('编译')!.disabled).toBe(true)
    w.unmount()
  })

  // NOTE: 编译是后台任务：POST 只返回 202 / 错误 JSON，进度、日志和结果全部经 store（WebSocket）到达。这里只替换 compile 的 POST，其余请求走默认路由
  function stubCompilePost(respond: () => Response | Promise<Response>) {
    const base = globalThis.fetch as unknown as (path: string, init?: RequestInit) => Promise<Response>
    vi.stubGlobal('fetch', (path: string, init?: RequestInit) => {
      if (path.endsWith('/compile') && init?.method === 'POST') {
        calls.push({ method: 'POST', path, body: JSON.parse(String(init.body)) })
        return Promise.resolve(respond())
      }
      return base(path, init)
    })
  }
  const accepted202 = (m: OnlineModule) => ({ ok: true, status: 202, json: async () => m }) as unknown as Response
  const compiling = (over: Partial<OnlineModule> = {}) =>
    module_({
      status: 'downloading',
      stage: 'compile',
      stage_note: '准备编译',
      task_started_at: '2026-11-14T09:00:00Z',
      updated_at: '2026-11-14T09:00:00Z',
      ...over,
    })
  const detailGets = () => calls.filter((c) => c.method === 'GET' && c.path === '/api/admin/online-modules/7').length
  const logBox = () => document.body.querySelector('[role="log"]')
  const logTexts = () => Array.from(logBox()?.querySelectorAll('div') ?? []).map((d) => d.textContent)
  const toastPairs = () => useUiStore().toasts.map((t) => [t.message, t.type])
  const STARTED = '已开始编译，进度显示在下方，也可在「任务进度」页查看'

  test('没有可读主文档时仍可检查材料，但不能确认或提交', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({}, [
      doc({ id: 1, path: '空白.txt', runes: 0, text_bytes: 0 }),
      doc({ id: 2, path: '地图.png', kind: 'png' }),
      doc({ id: 3, path: '截断.txt', truncated: true }),
      doc({ id: 4, path: '乱码.txt', garbled: true }),
      { ...rawPdf(), has_original: false },
    ])
    const w = mountModal()
    await flushPromises()
    for (const id of [1, 2, 3, 4, 11]) {
      expect(primary(id).checked).toBe(false)
      expect(primary(id).disabled).toBe(true)
    }
    expect(supplement(11).disabled).toBe(true)
    supplement(2).click()
    await flushPromises()
    expect(reviewBox()).toBeNull()
    expect(document.body.textContent).toContain('请选择一份可读的主文档')
    expect(buttonByText('编译')!.disabled).toBe(true)
    w.unmount()
  })

  test('补充材料默认全不选；嵌入图跟随父文档审阅，切换选择撤销确认，只提交明确选择的 ID', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({}, [
      doc({ id: 20, path: '门牌.png', kind: 'png', parent_path: '雨夜档案.docx', page: 8, media_note: '图片较小' }),
      doc(),
      doc({ id: 12, path: '附录.docx', candidate: false }),
      doc({ id: 13, path: '地图.jpeg', kind: 'jpeg' }),
      doc({ id: 21, path: '残片.jpeg', kind: 'jpeg', parent_path: '附录.docx' }),
      doc({ id: 14, path: '忽略.txt', candidate: false, license_hits: ['禁止改编'] }),
    ])
    stubCompilePost(() => accepted202(compiling()))
    const w = mountModal()
    await flushPromises()
    expect(primary(11).checked).toBe(true)
    expect(supplement(11).disabled).toBe(true)
    expect(supplement(12).checked).toBe(false)
    expect(supplement(13).checked).toBe(false)
    expect(supplement(20)).toBeNull()
    expect(primary(21)).toBeNull()
    expect(primary(11).closest('li')!.textContent).toContain('第 8 页')
    expect(primary(11).closest('li')!.textContent).toContain('图片较小')
    expect(reviewList()).toContain('门牌.png')
    expect(reviewList()).not.toMatch(/附录|地图|残片|忽略/)
    expect(document.body.textContent).toContain('仅供守秘人（KP）私下查阅')
    expect(document.body.textContent).toContain('否则只能参考可用文字')
    expect(buttonByText('编译')!.disabled).toBe(true)
    await review()
    supplement(14).click()
    await flushPromises()
    expect(reviewBox().checked).toBe(false)
    expect(reviewBox().disabled).toBe(true)
    expect(document.body.textContent).toContain('需先放行')
    supplement(14).click()
    await flushPromises()
    expect(reviewBox().checked).toBe(false)
    supplement(12).click()
    await flushPromises()
    expect(reviewList()).toContain('残片.jpeg')
    await review()
    primary(12).click()
    await flushPromises()
    expect(reviewBox().checked).toBe(false)
    expect(supplement(12).checked).toBe(false)
    expect(reviewList()).not.toContain('门牌.png')
    expect(reviewList()).toContain('主文档：附录.docx')
    supplement(11).click()
    await flushPromises()
    supplement(13).click()
    await flushPromises()
    expect(reviewList()).toContain('门牌.png')
    expect(reviewList()).toContain('地图.jpeg')
    await review()
    buttonByText('编译')!.click()
    await flushPromises()
    expect(calls.find((c) => c.path.endsWith('/compile'))!.body).toStrictEqual({
      document_id: 12, supplementary_document_ids: [11, 13], reviewed_document_ids: [12, 11, 13],
      archive_sha256: 'deadbeef', confirm_review: true,
    })
    w.unmount()
  })

  test('补充材料含原始 PDF 也要单独确认，确认中撤选材料不发送', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({}, [doc({ id: 1 }), rawPdf()])
    stubCompilePost(() => accepted202(compiling()))
    const w = mountModal()
    await flushPromises()
    const ui = useUiStore()
    supplement(11).click()
    await flushPromises()
    await review()
    buttonByText('编译')!.click()
    expect(ui.confirmState?.message).toContain('模组/雨夜档案.pdf')
    expect(ui.confirmState?.message).toContain('补充材料不随开团信息提取请求发送')
    expect(ui.confirmState?.confirmText).toBe('确认审核并编译')
    supplement(11).click()
    await flushPromises()
    ui.resolveConfirm(true)
    await flushPromises()
    expect(calls.some((c) => c.path.endsWith('/compile'))).toBe(false)
    expect(reviewBox().checked).toBe(false)
    supplement(11).click()
    await flushPromises()
    await review()
    buttonByText('编译')!.click()
    ui.resolveConfirm(true)
    await flushPromises()
    expect(calls.find((c) => c.path.endsWith('/compile'))!.body).toStrictEqual({
      document_id: 1, supplementary_document_ids: [11], reviewed_document_ids: [1, 11],
      archive_sha256: 'deadbeef', confirm_review: true, confirm_pdf_review: true,
    })
    w.unmount()
  })

  test('仅收到新归档结束帧时重载清单，同 ID 也不能沿用旧审阅；详情落后时禁止提交', async () => {
    let current = detail({}, [doc(), doc({ id: 12, path: '附录.txt', candidate: false })])
    routes['GET /api/admin/online-modules/7'] = () => current
    connectTasks()
    const w = mountModal()
    await flushPromises()
    supplement(12).click()
    await flushPromises()
    await review()
    const changed = module_({ archive_sha256: '12345678', updated_at: '2026-11-14T09:00:00Z' })
    pushModule(changed)
    await flushPromises()
    expect(reviewBox().checked).toBe(false)
    expect(reviewBox().disabled).toBe(true)
    expect(document.body.textContent).toContain('请刷新详情后重新审阅')
    current = detail(changed, current.documents)
    buttonByText('刷新')!.click()
    await flushPromises()
    expect(reviewBox().checked).toBe(false)
    expect(supplement(12).checked).toBe(false)
    expect(buttonByText('编译')!.disabled).toBe(true)
    await review()
    stubCompilePost(() => accepted202(compiling({ archive_sha256: changed.archive_sha256, updated_at: '2026-11-14T09:00:01Z' })))
    buttonByText('编译')!.click()
    await flushPromises()
    expect(calls.find((c) => c.path.endsWith('/compile'))!.body).toStrictEqual({ ...singleRequest, archive_sha256: '12345678' })
    w.unmount()
  })

  test('原始 PDF 编译必须单独确认已审阅并获准发送；取消不发请求，确认才发送 review 标记', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({ license_override_at: '2026-11-14T09:00:00Z' }, [rawPdf()])
    stubCompilePost(() => accepted202(compiling()))
    const w = mountModal()
    await flushPromises()
    const ui = useUiStore()
    const compilePosts = () => calls.filter((c) => c.path.endsWith('/compile'))

    await review()
    buttonByText('编译')!.click()
    await flushPromises()
    expect(ui.confirmState).toMatchObject({ danger: true, confirmText: '确认发送并编译' })
    expect(ui.confirmState?.message).toContain('文字筛查不能代替原件审核')
    expect(ui.confirmState?.message).toContain('已审阅原始文件，并有权将整份 PDF 发送给配置的模型提供商')
    expect(compilePosts()).toHaveLength(0)
    ui.resolveConfirm(false)
    await flushPromises()
    expect(compilePosts()).toHaveLength(0)

    await review()
    buttonByText('编译')!.click()
    expect(compilePosts()).toHaveLength(0)
    ui.resolveConfirm(true)
    await flushPromises()
    expect(compilePosts()).toStrictEqual([
      { method: 'POST', path: '/api/admin/online-modules/7/compile', body: { ...singleRequest, confirm_pdf_review: true } },
    ])
    w.unmount()
  })

  test('原始 PDF 确认在切换文档后失效，不误提交任一文档', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({}, [rawPdf(), doc({ id: 12, candidate: false })])
    const w = mountModal()
    await flushPromises()
    await review()
    buttonByText('编译')!.click()
    const ui = useUiStore()
    expect(ui.confirmState).not.toBeNull()
    primary(12).click()
    await flushPromises()
    expect(reviewBox().checked).toBe(false)
    primary(11).click()
    await flushPromises()
    ui.resolveConfirm(true)
    await flushPromises()
    expect(calls.some((c) => c.path.endsWith('/compile'))).toBe(false)
    w.unmount()
  })

  test('编译：POST 202 后把返回的模组写进 store，只提示已开始；弹窗改显示编译进度，按钮和上传都禁用，不再发详情请求', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail()
    connectTasks()
    const accepted = compiling()
    stubCompilePost(() => accepted202(accepted))
    const w = mountModal()
    await flushPromises()
    await review()
    buttonByText('编译')!.click()
    await flushPromises()

    const post = calls.find((c) => c.method === 'POST' && c.path === '/api/admin/online-modules/7/compile')!
    expect(post.body).toStrictEqual(singleRequest)
    // 和下载、上传一致：202 的记录直接 upsert 进 store，任务进度页立刻可见
    expect(useOnlineTasksStore().modules[7]).toMatchObject({ status: 'downloading', stage: 'compile' })
    expect(toastPairs()).toStrictEqual([[STARTED, 'success']])
    expect(w.emitted('changed')).toHaveLength(1)
    expect(detailGets()).toBe(1)

    const progress = document.body.querySelector('[data-testid="task-progress"]')!
    expect(progress.textContent).toContain('编译')
    expect(progress.textContent).toContain('准备编译')
    expect(document.body.textContent).toContain('编译中')
    expect(buttonByText('编译中…')!.disabled).toBe(true)
    expect(buttonByText('上传')!.disabled).toBe(true)
    expect(document.body.querySelector('[data-testid="compile-block-reason"]')).toBeNull()
    w.unmount()
  })

  test('编译：带自定义名称时请求体含 name；名称两端空白被去掉', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail()
    stubCompilePost(() => accepted202(compiling()))
    const w = mountModal()
    await flushPromises()
    const input = document.body.querySelector('input[type="text"]') as HTMLInputElement
    input.value = '  我的雨夜  '
    input.dispatchEvent(new Event('input'))
    await review()
    buttonByText('编译')!.click()
    await flushPromises()
    expect(calls.find((c) => c.path.endsWith('/compile'))!.body).toStrictEqual({ ...singleRequest, name: '我的雨夜' })
    w.unmount()
  })

  test('编译：409 等校验失败原样提示后端消息，撤销审阅，不通知外层', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail()
    connectTasks()
    stubCompilePost(
      () => ({ ok: false, status: 409, json: async () => ({ error: '已存在同名模组「雨夜档案」，请换一个名称' }) }) as unknown as Response,
    )
    const w = mountModal()
    await flushPromises()
    await review()
    buttonByText('编译')!.click()
    await flushPromises()

    expect(toastPairs()).toStrictEqual([['已存在同名模组「雨夜档案」，请换一个名称', 'error']])
    expect(useOnlineTasksStore().modules[7]).toBeUndefined()
    expect(w.emitted('changed')).toBeUndefined()
    expect(document.body.querySelector('[data-testid="task-progress"]')).toBeNull()
    expect(reviewBox().checked).toBe(false)
    expect(buttonByText('编译')!.disabled).toBe(true)
    await review()
    expect(buttonByText('编译')!.disabled).toBe(false)
    w.unmount()
  })

  test('编译：请求在途时按钮 loading 且禁用，重复点击只发一次请求', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail()
    let finish: (r: Response) => void = () => {}
    const pending = new Promise<Response>((res) => (finish = res))
    stubCompilePost(() => pending)
    const w = mountModal()
    await flushPromises()
    await review()
    buttonByText('编译')!.click()
    await flushPromises()
    const busy = buttonByText('编译中…')!
    expect(busy.disabled).toBe(true)
    busy.click()
    await flushPromises()
    expect(calls.filter((c) => c.path.endsWith('/compile'))).toHaveLength(1)

    finish(accepted202(compiling()))
    await flushPromises()
    expect(calls.filter((c) => c.path.endsWith('/compile'))).toHaveLength(1)
    w.unmount()
  })

  test('竞态：结束帧先于 202 到达时，不套用 202 里的 downloading（否则永远停在「编译中」），按已结束处理：重载详情、通知外层、补完成提示', async () => {
    let compiled = false
    routes['GET /api/admin/online-modules/7'] = () => detail(compiled ? { scenario_id: 42, updated_at: '2026-11-14T09:00:05Z' } : {})
    connectTasks()
    let finish: (r: Response) => void = () => {}
    const pending = new Promise<Response>((res) => (finish = res))
    stubCompilePost(() => pending)
    const w = mountModal()
    await flushPromises()
    await review()
    buttonByText('编译')!.click()
    await flushPromises()

    // 任务秒结束：WebSocket 的结束帧先到，store 没见过任何 downloading 帧
    compiled = true
    pushModule(module_({ scenario_id: 42, updated_at: '2026-11-14T09:00:05Z' }))
    await flushPromises()
    expect(toastPairs()).toStrictEqual([])

    finish(accepted202(compiling()))
    await flushPromises()

    expect(useOnlineTasksStore().modules[7]!.status).toBe('extracted')
    expect(document.body.querySelector('[data-testid="task-progress"]')).toBeNull()
    expect(document.body.textContent).toContain('已编译为模组 #42')
    expect(reviewBox().checked).toBe(false)
    await review()
    expect(buttonByText('重新编译')!.disabled).toBe(false)
    expect(detailGets()).toBe(2)
    expect(w.emitted('changed')).toHaveLength(1)
    expect(toastPairs()).toStrictEqual([
      [STARTED, 'success'],
      ['编译完成，已入库：雨夜档案', 'success'],
    ])
    w.unmount()
  })

  test('编译完成（WebSocket 推来结束帧）：显示「已编译为模组 #id」，通知外层刷新，由 store 弹一次完成提示；不重新加载文档', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail({ status: 'downloading', stage: 'compile', task_started_at: '2026-11-14T09:00:00Z' })
    connectTasks()
    pushModule(compiling())
    const w = mountModal()
    await flushPromises()
    expect(document.body.querySelector('[data-testid="task-progress"]')!.textContent).toContain('编译')
    expect(buttonByText('编译中…')!.disabled).toBe(true)

    pushModule(compiling({ stage_note: '正在生成场景' }))
    await flushPromises()
    expect(document.body.querySelector('[data-testid="task-progress"]')!.textContent).toContain('正在生成场景')

    pushModule(module_({ scenario_id: 42, updated_at: '2026-11-14T09:05:00Z' }))
    await flushPromises()
    expect(document.body.querySelector('[data-testid="task-progress"]')).toBeNull()
    expect(document.body.textContent).toContain('已编译为模组 #42')
    expect(reviewBox().checked).toBe(false)
    await review()
    expect(buttonByText('重新编译')!.disabled).toBe(false)
    expect(buttonByText('上传')!.disabled).toBe(false)
    expect(w.emitted('changed')).toHaveLength(1)
    expect((w.emitted('changed')![0]![0] as OnlineModule).scenario_id).toBe(42)
    // 编译不改文档，结束后不需要重新加载详情
    expect(detailGets()).toBe(1)
    expect(toastPairs()).toStrictEqual([['编译完成，已入库：雨夜档案', 'success']])
    w.unmount()
  })

  test('编译失败（结束帧带 error）：沿用「最近一次任务失败」显示，scenario_id 不变，可以重试；store 弹一次错误提示', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail({ status: 'downloading', stage: 'compile', scenario_id: 5 })
    connectTasks()
    pushModule(compiling({ scenario_id: 5 }))
    const w = mountModal()
    await flushPromises()
    // 重新编译：旧的 scenario_id 还在，徽标也必须是「编译中」
    expect(document.body.textContent).toContain('编译中')

    pushModule(module_({ scenario_id: 5, error: '模组编译失败: 逻辑审查未通过', updated_at: '2026-11-14T09:05:00Z' }))
    await flushPromises()
    expect(document.body.textContent).toContain('最近一次任务失败：模组编译失败: 逻辑审查未通过')
    expect(document.body.textContent).toContain('已编译为模组 #5')
    expect(reviewBox().checked).toBe(false)
    await review()
    expect(buttonByText('重新编译')!.disabled).toBe(false)
    expect(w.emitted('changed')).toHaveLength(1)
    expect(toastPairs()).toStrictEqual([['雨夜档案：模组编译失败: 逻辑审查未通过', 'error']])
    w.unmount()
  })

  test('打开弹窗时补拉编译日志：行号为 base + i，原样显示（不再加时间前缀）', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail()
    routes['GET /api/admin/online-modules/7/compile-log'] = { base: 10, lines: ['[09:00:00] —— 开始编译 ——', '[09:00:01] 提取场景'] }
    const w = mountModal()
    await flushPromises()
    expect(calls.some((c) => c.method === 'GET' && c.path === '/api/admin/online-modules/7/compile-log')).toBe(true)
    expect(logTexts()).toStrictEqual(['[09:00:00] —— 开始编译 ——', '[09:00:01] 提取场景'])
    w.unmount()
  })

  test('没有日志的模组不显示日志框', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail()
    routes['GET /api/admin/online-modules/7/compile-log'] = { base: 0, lines: [] }
    const w = mountModal()
    await flushPromises()
    expect(logBox()).toBeNull()
    w.unmount()
  })

  test('补拉日志失败不影响弹窗：详情照常显示，没有日志框，也没有错误提示', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail()
    // 没有配置 compile-log 路由 → 404
    const w = mountModal()
    await flushPromises()
    expect(document.body.textContent).toContain('雨夜档案')
    expect(logBox()).toBeNull()
    expect(toastPairs()).toStrictEqual([])
    w.unmount()
  })

  test('实时 log 帧追加到日志框；关闭再打开弹窗日志还在（日志在 store 里），重新打开会再补拉一次', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail({ status: 'downloading', stage: 'compile' })
    routes['GET /api/admin/online-modules/7/compile-log'] = { base: 0, lines: [] }
    connectTasks()
    pushModule(compiling())
    const w = mountModal()
    await flushPromises()
    const frame = (index: number, line: string) => FakeWebSocket.last.recv({ type: 'log', data: { id: 7, index, line } })
    frame(0, '[09:00:00] —— 开始编译 ——')
    frame(1, '[09:00:03] 读取故事')
    await flushPromises()
    expect(logTexts()).toStrictEqual(['[09:00:00] —— 开始编译 ——', '[09:00:03] 读取故事'])
    // 别的模组的日志不会串进来
    FakeWebSocket.last.recv({ type: 'log', data: { id: 99, index: 0, line: '别人的' } })
    await flushPromises()
    expect(logTexts()).toHaveLength(2)

    await w.setProps({ open: false })
    await flushPromises()
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    frame(2, '[09:00:05] 关着弹窗时来的行')

    const before = calls.filter((c) => c.path.endsWith('/compile-log')).length
    await w.setProps({ open: true })
    await flushPromises()
    expect(calls.filter((c) => c.path.endsWith('/compile-log')).length).toBe(before + 1)
    expect(logTexts()).toStrictEqual(['[09:00:00] —— 开始编译 ——', '[09:00:03] 读取故事', '[09:00:05] 关着弹窗时来的行'])
    w.unmount()
  })

  test('日志框：新行到达时滚到底；弹窗重新打开时直接定位到最新一行', async () => {
    // NOTE: jsdom 没有布局，scrollHeight 恒为 0；用可变的假高度模拟内容增长
    let height = 100
    const spy = vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockImplementation(() => height)
    try {
      routes['GET /api/admin/online-modules/7'] = () => detail({ status: 'downloading', stage: 'compile' })
      routes['GET /api/admin/online-modules/7/compile-log'] = { base: 0, lines: [] }
      connectTasks()
      pushModule(compiling())
      const w = mountModal()
      await flushPromises()
      FakeWebSocket.last.recv({ type: 'log', data: { id: 7, index: 0, line: 'a' } })
      await flushPromises()
      expect(logBox()!.scrollTop).toBe(100)

      height = 250
      FakeWebSocket.last.recv({ type: 'log', data: { id: 7, index: 1, line: 'b' } })
      await flushPromises()
      expect(logBox()!.scrollTop).toBe(250)

      await w.setProps({ open: false })
      await flushPromises()
      height = 400
      await w.setProps({ open: true })
      await flushPromises()
      expect(logBox()!.scrollTop).toBe(400)
      w.unmount()
    } finally {
      spy.mockRestore()
    }
  })

  test('卸载弹窗不会中断编译：不取消任何请求，store 里的日志保留，之后的结束帧不再触发弹窗的任何请求', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail({ status: 'downloading', stage: 'compile' })
    connectTasks()
    pushModule(compiling())
    const w = mountModal()
    await flushPromises()
    FakeWebSocket.last.recv({ type: 'log', data: { id: 7, index: 0, line: '[09:00:00] x' } })
    const n = calls.length
    w.unmount()
    expect(useOnlineTasksStore().compileLines(7)).toStrictEqual(['[09:00:00] x'])
    pushModule(module_({ scenario_id: 1, updated_at: '2026-11-14T09:05:00Z' }))
    await flushPromises()
    expect(calls.length).toBe(n)
  })

  test('日志框没有「清空日志」按钮（日志是服务端共享的，本地清空重开弹窗就回来了）', async () => {
    routes['GET /api/admin/online-modules/7'] = () => detail()
    routes['GET /api/admin/online-modules/7/compile-log'] = { base: 0, lines: ['[09:00:00] x'] }
    const w = mountModal()
    await flushPromises()
    expect(logBox()).not.toBeNull()
    expect(buttonByText('清空日志')).toBeUndefined()
    w.unmount()
  })

  test('上传兜底：multipart 字段名为 file，返回 202 + 模组记录，只提示已开始，不当详情套用', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({ status: 'failed', error: 'x' }, [])
    const accepted = module_({ status: 'downloading', stage: 'extract', task_started_at: '2026-11-14T09:00:00Z' })
    const post = vi.fn(async (_path: string, init?: RequestInit) => {
      calls.push({ method: 'POST', path: _path, body: init?.body })
      return { ok: true, status: 202, json: async () => accepted } as unknown as Response
    })
    const base = globalThis.fetch as unknown as (path: string, init?: RequestInit) => Promise<Response>
    vi.stubGlobal('fetch', (path: string, init?: RequestInit) => (path.endsWith('/archive') ? post(path, init) : base(path, init)))

    const w = mountModal()
    await flushPromises()
    const input = document.body.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(input, 'files', { value: [new File(['zip'], 'mod.zip')], configurable: true })
    buttonByText('上传')!.click()
    await flushPromises()

    const sent = calls.find((c) => c.path === '/api/admin/online-modules/7/archive')!.body as FormData
    expect(sent).toBeInstanceOf(FormData)
    expect((sent.get('file') as File).name).toBe('mod.zip')
    expect(useUiStore().toasts.map((t) => [t.message, t.type])).toStrictEqual([['已开始提取，完成后会通知你', 'success']])
    expect(w.emitted('changed')).toStrictEqual([[accepted]])
    // 弹窗改为显示进度，而不是把 202 的响应当详情渲染；上传期间不再发详情请求
    expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/admin/online-modules/7')).toHaveLength(1)
    expect(document.body.querySelector('[data-testid="task-progress"]')?.textContent).toContain('提取正文')
    expect(document.body.textContent).not.toContain('自动下载失败，请打开分享页')
    w.unmount()
  })

  test('下载中：显示阶段、备注和已用时，禁用上传；原来的「点刷新」文案不再出现', async () => {
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
    vi.setSystemTime(new Date('2026-11-14T09:02:05Z'))
    routes['GET /api/admin/online-modules/7'] = detail(
      { status: 'downloading', stage: 'ocr', stage_note: 'scan.pdf', task_started_at: '2026-11-14T09:00:00Z' },
      [],
    )
    const w = mountModal()
    await flushPromises()

    const progress = document.body.querySelector('[data-testid="task-progress"]')!
    expect(progress.textContent).toContain('OCR 识别')
    expect(progress.textContent).toContain('scan.pdf')
    expect(progress.textContent).toContain('2分05秒')
    expect(document.body.textContent).not.toContain('稍后点')
    expect(buttonByText('上传')!.disabled).toBe(true)

    vi.advanceTimersByTime(1000)
    await flushPromises()
    expect(document.body.querySelector('[data-testid="task-progress"]')!.textContent).toContain('2分06秒')
    w.unmount()
    expect(vi.getTimerCount()).toBe(0)
    vi.useRealTimers()
  })

  test('下载中：收到该模组的 WebSocket 更新后阶段文字随之变化；结束后重新加载详情并通知外层', async () => {
    let current = detail({ status: 'downloading', stage: 'download', task_started_at: '2026-11-14T09:00:00Z' }, [])
    routes['GET /api/admin/online-modules/7'] = () => current
    connectTasks()
    const w = mountModal()
    await flushPromises()
    expect(document.body.querySelector('[data-testid="task-progress"]')!.textContent).toContain('下载压缩包')

    pushModule(module_({ status: 'downloading', stage: 'extract', task_started_at: '2026-11-14T09:00:00Z' }))
    await flushPromises()
    expect(document.body.querySelector('[data-testid="task-progress"]')!.textContent).toContain('提取正文')
    // 别的模组的更新不影响当前弹窗
    pushModule(module_({ id: 99, status: 'failed', error: '别人的' }))
    await flushPromises()
    expect(document.body.textContent).not.toContain('别人的')

    const before = calls.filter((c) => c.path === '/api/admin/online-modules/7').length
    current = detail({ status: 'extracted', archive_name: 'done.zip' }, [doc({ id: 31, path: 'done.docx' })])
    pushModule(current.module)
    await flushPromises()

    expect(calls.filter((c) => c.path === '/api/admin/online-modules/7').length).toBe(before + 1)
    expect(document.body.querySelector('[data-testid="task-progress"]')).toBeNull()
    expect(document.body.textContent).toContain('done.docx')
    expect(w.emitted('changed')).toHaveLength(1)
    expect(buttonByText('上传')!.disabled).toBe(false)
    w.unmount()
  })

  test('结束时保留已选文档（keepSelection）', async () => {
    // 重新上传期间详情里还是旧文档，状态是下载中
    let current = detail({ status: 'downloading', stage: 'extract' }, [
      doc({ id: 1, path: 'a.docx', runes: 9000 }),
      doc({ id: 2, path: 'b.docx', runes: 100, candidate: false }),
    ])
    routes['GET /api/admin/online-modules/7'] = () => current
    connectTasks()
    const w = mountModal()
    await flushPromises()
    const rows = () => Array.from(document.body.querySelectorAll<HTMLButtonElement>('button[aria-pressed]'))
    rows().find((b) => b.textContent?.includes('b.docx'))!.click()
    await flushPromises()

    current = detail({ status: 'extracted' }, current.documents)
    pushModule(current.module)
    await flushPromises()
    expect(rows().find((b) => b.getAttribute('aria-pressed') === 'true')!.textContent).toContain('b.docx')
    w.unmount()
  })

  test('error 非空且状态不是 failed：显示「最近一次任务失败」；failed 状态走原来的手动下载提示，不重复显示', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({ status: 'extracted', error: '压缩包损坏' })
    const w = mountModal()
    await flushPromises()
    expect(document.body.textContent).toContain('最近一次任务失败：压缩包损坏')
    await review()
    expect(buttonByText('编译')!.disabled).toBe(false)
    w.unmount()

    routes['GET /api/admin/online-modules/7'] = detail({ status: 'failed', error: '被拦截' }, [])
    const w2 = mountModal()
    await flushPromises()
    expect(document.body.textContent).not.toContain('最近一次任务失败')
    expect(document.body.textContent).toContain('被拦截')
    w2.unmount()

    routes['GET /api/admin/online-modules/7'] = detail({ status: 'extracted', error: '' })
    const w3 = mountModal()
    await flushPromises()
    expect(document.body.textContent).not.toContain('最近一次任务失败')
    w3.unmount()
  })

  test('卸载后不再响应 store 的变化', async () => {
    routes['GET /api/admin/online-modules/7'] = detail({ status: 'downloading', stage: 'download' }, [])
    connectTasks()
    const w = mountModal()
    await flushPromises()
    const n = calls.length
    w.unmount()
    pushModule(module_({ status: 'extracted' }))
    await flushPromises()
    expect(calls.length).toBe(n)
  })

  test('上传前说明整份 PDF 可能在编译审核前交给第三方识别，并列出可选材料格式', async () => {
    routes['GET /api/admin/online-modules/7'] = detail()
    const w = mountModal()
    await flushPromises()
    expect(document.body.textContent).toContain('编译审核前就会整份上传至 MinerU')
    expect(document.body.textContent).toContain('直传 PDF 不走 OCR')
    const input = document.body.querySelector<HTMLInputElement>('input[type="file"]')!
    expect(input.accept.split(',')).toEqual(expect.arrayContaining(['.txt', '.md', '.markdown', '.png', '.jpg', '.jpeg']))
    w.unmount()
  })

  test('上传：扩展名不合法时提示且不发请求', async () => {
    routes['GET /api/admin/online-modules/7'] = detail()
    const w = mountModal()
    await flushPromises()
    const input = document.body.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(input, 'files', { value: [new File(['x'], 'a.rar')], configurable: true })
    buttonByText('上传')!.click()
    await flushPromises()
    expect(calls.some((c) => c.path.endsWith('/archive'))).toBe(false)
    expect(useUiStore().toasts.map((t) => t.message)).toStrictEqual([expect.stringContaining('仅支持 .zip')])
    w.unmount()
  })
})

describe('OnlineBrowsePanel', () => {
  test('下载：202 立即返回，提示「已开始下载」并把行标成下载中，不再有「最长约 3 分钟」的提示', async () => {
    routes['GET /api/admin/online-modules/browse'] = { items: [browseItem()], page: 1, total_pages: 3, total_elements: 25 }
    routes['POST /api/admin/online-modules/download'] = module_({ status: 'downloading', stage: 'resolve', task_started_at: '2026-11-14T09:00:00Z' })
    const w = mount(OnlineBrowsePanel, { attachTo: document.body })
    await flushPromises()

    expect(document.body.textContent).toContain('未下载')
    expect(document.body.textContent).toContain('好玩 的团')
    expect(document.body.textContent).toContain('共 25 个')
    expect(document.body.textContent).toContain('1 / 3')
    expect(document.body.querySelector('[role="alert"]')).toBeNull()

    buttonByText('下载')!.click()
    await flushPromises()

    const sent = calls.find((c) => c.path === '/api/admin/online-modules/download')!.body as Record<string, unknown>
    expect(sent.keyId).toBe('1850')
    expect('local' in sent).toBe(false)
    expect(useUiStore().toasts.map((t) => [t.message, t.type])).toStrictEqual([['已开始下载：雨夜档案，可在「任务进度」页查看', 'success']])
    // 请求已结束，但条目仍是 downloading：按钮保持「下载中…」并禁用，防止重复下载
    expect(buttonByText('下载中…')!.disabled).toBe(true)
    expect(document.body.textContent).toContain('下载中')
    expect(document.body.textContent).not.toContain('最长约 3 分钟')
    expect(document.body.querySelector('[role="alert"]')).toBeNull()
    w.unmount()
  })

  test('下载结果经 WebSocket 到达：applyModule 收到 failed 时显示失败提示和分享页链接；之后重新下载会清掉提示', async () => {
    routes['GET /api/admin/online-modules/browse'] = {
      items: [browseItem({ local: { id: 7, status: 'downloading', scenario_id: null } })],
      page: 1,
      total_pages: 1,
      total_elements: 1,
    }
    const w = mount(OnlineBrowsePanel, { attachTo: document.body })
    await flushPromises()
    expect(buttonByText('下载中…')!.disabled).toBe(true)
    expect(document.body.querySelector('[role="alert"]')).toBeNull()

    const panel = w.vm as unknown as { applyModule: (m: OnlineModule) => void }
    panel.applyModule(module_({ status: 'failed', error: '下载被蓝奏云拦截' }))
    await flushPromises()

    const alert = document.body.querySelector('[role="alert"]')!
    expect(alert.textContent).toContain('自动下载失败，请打开分享页手动下载后上传')
    expect(alert.textContent).toContain('下载被蓝奏云拦截')
    const link = alert.querySelector('a')!
    expect(link.getAttribute('href')).toBe('https://example.lanzoul.com/abc')
    expect(link.getAttribute('rel')).toContain('noopener')
    expect(document.body.textContent).toContain('失败')
    expect(buttonByText('重新下载')).toBeDefined()

    // 新一轮任务开始（或上传后恢复为已提取）：失败提示消失
    panel.applyModule(module_({ status: 'downloading', stage: 'resolve' }))
    await flushPromises()
    expect(document.body.querySelector('[role="alert"]')).toBeNull()
    w.unmount()
  })

  test('下载失败且条目已被移除：行回到未下载，显示原因和「直接重新下载」提示（没有手动上传的说法），不留详情入口；再次下载清掉提示', async () => {
    routes['GET /api/admin/online-modules/browse'] = {
      items: [browseItem({ local: { id: 7, status: 'downloading', scenario_id: null } })],
      page: 1,
      total_pages: 1,
      total_elements: 1,
    }
    const w = mount(OnlineBrowsePanel, { attachTo: document.body })
    await flushPromises()
    expect(buttonByText('详情')).toBeDefined()

    const panel = w.vm as unknown as { applyDownloadFailed: (f: DownloadFailure) => void }
    panel.applyDownloadFailed({ id: 7, source_key: '1850', title: '雨夜档案', error: '下载超时，请稍后重新下载' })
    await flushPromises()

    const alert = document.body.querySelector('[role="alert"]')!
    expect(alert.textContent).toContain('自动下载失败，可以直接重新下载')
    expect(alert.textContent).not.toContain('上传')
    expect(alert.textContent).toContain('下载超时，请稍后重新下载')
    expect(alert.querySelector('a')!.getAttribute('href')).toBe('https://example.lanzoul.com/abc')
    expect(document.body.textContent).toContain('未下载')
    expect(buttonByText('下载')!.disabled).toBe(false)
    expect(buttonByText('重新下载')).toBeUndefined()
    expect(buttonByText('详情')).toBeUndefined()

    routes['POST /api/admin/online-modules/download'] = module_({ status: 'downloading', stage: 'resolve' })
    buttonByText('下载')!.click()
    await flushPromises()
    expect(document.body.querySelector('[role="alert"]')).toBeNull()
    w.unmount()
  })

  test('失败帧比 202 先到：不会再按 202 把已被移除的条目标成下载中', async () => {
    routes['GET /api/admin/online-modules/browse'] = { items: [browseItem()], page: 1, total_pages: 1, total_elements: 1 }
    let finish: (m: OnlineModule) => void = () => {}
    const pending = new Promise<OnlineModule>((resolve) => (finish = resolve))
    const base = globalThis.fetch as unknown as (path: string, init?: RequestInit) => Promise<Response>
    vi.stubGlobal('fetch', (path: string, init?: RequestInit) => {
      if (path.endsWith('/download')) return pending.then((m) => ({ ok: true, status: 202, json: async () => m }) as unknown as Response)
      return base(path, init)
    })
    const w = mount(OnlineBrowsePanel, { attachTo: document.body })
    await flushPromises()

    buttonByText('下载')!.click()
    await flushPromises()
    ;(w.vm as unknown as { applyDownloadFailed: (f: DownloadFailure) => void }).applyDownloadFailed({
      id: 7,
      source_key: '1850',
      title: '雨夜档案',
      error: '下载被蓝奏云拦截，请稍后重新下载',
    })
    finish(module_({ status: 'downloading', stage: 'resolve' }))
    await flushPromises()

    expect(document.body.textContent).not.toContain('下载中')
    expect(document.body.querySelector('[role="alert"]')!.textContent).toContain('下载被蓝奏云拦截')
    expect(buttonByText('下载')!.disabled).toBe(false)
    w.unmount()
  })

  test('409：已有下载在进行，原样提示后端消息，行状态不变', async () => {
    routes['GET /api/admin/online-modules/browse'] = { items: [browseItem()], page: 1, total_pages: 1, total_elements: 1 }
    const base = globalThis.fetch as unknown as (path: string, init?: RequestInit) => Promise<Response>
    vi.stubGlobal('fetch', (path: string, init?: RequestInit) =>
      path.endsWith('/download')
        ? Promise.resolve({ ok: false, status: 409, json: async () => ({ error: '该模组正在下载中' }) } as unknown as Response)
        : base(path, init),
    )
    const w = mount(OnlineBrowsePanel, { attachTo: document.body })
    await flushPromises()
    buttonByText('下载')!.click()
    await flushPromises()
    expect(useUiStore().toasts.map((t) => [t.message, t.type])).toStrictEqual([['该模组正在下载中', 'error']])
    // POST 结束后短暂的防重复状态已解除
    expect(buttonByText('下载')!.disabled).toBe(false)
    w.unmount()
  })

  test('POST 在途期间按钮 loading 且禁用，重复点击只发一次请求；请求结束后防重复状态解除', async () => {
    routes['GET /api/admin/online-modules/browse'] = { items: [browseItem()], page: 1, total_pages: 1, total_elements: 1 }
    let finish: (m: OnlineModule) => void = () => {}
    const pending = new Promise<OnlineModule>((resolve) => (finish = resolve))
    const base = globalThis.fetch as unknown as (path: string, init?: RequestInit) => Promise<Response>
    vi.stubGlobal('fetch', (path: string, init?: RequestInit) => {
      if (path.endsWith('/download')) {
        calls.push({ method: 'POST', path, body: undefined })
        return pending.then((m) => ({ ok: true, status: 202, json: async () => m }) as unknown as Response)
      }
      return base(path, init)
    })
    const w = mount(OnlineBrowsePanel, { attachTo: document.body })
    await flushPromises()

    const btn = buttonByText('下载')!
    btn.click()
    await flushPromises()
    const busy = buttonByText('下载中…')!
    expect(busy.disabled).toBe(true)
    busy.click()
    await flushPromises()
    expect(calls.filter((c) => c.path.endsWith('/download'))).toHaveLength(1)

    finish(module_({ status: 'downloading', stage: 'resolve' }))
    await flushPromises()
    expect(document.body.textContent).toContain('下载中')
    expect(document.body.querySelector('[role="alert"]')).toBeNull()

    // 之后任务结束（WebSocket 推送）：按钮恢复为不可见（已提取），状态标签更新
    ;(w.vm as unknown as { applyModule: (m: OnlineModule) => void }).applyModule(module_({ status: 'extracted' }))
    await flushPromises()
    expect(document.body.textContent).toContain('已提取')
    expect(buttonByText('下载')).toBeUndefined()
    w.unmount()
  })

  test('搜索带 title 参数并回到第 1 页，翻页沿用已提交的搜索词', async () => {
    routes['GET /api/admin/online-modules/browse'] = { items: [browseItem()], page: 1, total_pages: 3, total_elements: 25 }
    const w = mount(OnlineBrowsePanel, { attachTo: document.body })
    await flushPromises()
    expect(calls[0]!.path).toBe('/api/admin/online-modules/browse?page=1')

    const input = document.body.querySelector('input[type="search"]') as HTMLInputElement
    input.value = ' 雨夜 '
    input.dispatchEvent(new Event('input'))
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(calls.at(-1)!.path).toBe('/api/admin/online-modules/browse?page=1&title=' + encodeURIComponent('雨夜'))

    // NOTE: 翻页在列表下方（图标按钮，靠 aria-label 定位），头部不再有文字的上一页/下一页
    expect(buttonByText('下一页')).toBeUndefined()
    const nextBtn = document.body.querySelector('button[aria-label="下一页"]') as HTMLButtonElement
    const list = document.body.querySelector('ul') as HTMLElement
    expect(list.compareDocumentPosition(nextBtn) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    nextBtn.click()
    await flushPromises()
    expect(calls.at(-1)!.path).toBe('/api/admin/online-modules/browse?page=2&title=' + encodeURIComponent('雨夜'))

    const jump = document.body.querySelector('input[aria-label="跳转到页码"]') as HTMLInputElement
    jump.value = '3'
    jump.dispatchEvent(new Event('input'))
    jump.closest('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
    await flushPromises()
    expect(calls.at(-1)!.path).toBe('/api/admin/online-modules/browse?page=3&title=' + encodeURIComponent('雨夜'))
    w.unmount()
  })

  test('编译中的条目显示「编译中」，不显示下载按钮；applyModule 带上 stage，编译结束后恢复', async () => {
    routes['GET /api/admin/online-modules/browse'] = {
      items: [browseItem({ local: { id: 7, status: 'downloading', scenario_id: 5, stage: 'compile' } })],
      page: 1,
      total_pages: 1,
      total_elements: 1,
    }
    const w = mount(OnlineBrowsePanel, { attachTo: document.body })
    await flushPromises()
    expect(document.body.textContent).toContain('编译中')
    expect(document.body.textContent).not.toContain('下载中')
    expect(buttonByText('下载中…')).toBeUndefined()
    expect(buttonByText('下载')).toBeUndefined()

    const panel = w.vm as unknown as { applyModule: (m: OnlineModule) => void }
    panel.applyModule(module_({ status: 'extracted', scenario_id: 5 }))
    await flushPromises()
    expect(document.body.textContent).not.toContain('编译中')
    expect(document.body.textContent).toContain('已编译')

    // 浏览接口不带 stage 时（页面刚加载）按旧逻辑显示下载中
    panel.applyModule(module_({ status: 'downloading', stage: 'download' }))
    await flushPromises()
    expect(document.body.textContent).toContain('下载中')
    w.unmount()
  })

  test('已编译的条目显示「已编译」，已提取的条目不再显示下载按钮', async () => {
    routes['GET /api/admin/online-modules/browse'] = {
      items: [
        browseItem({ keyId: '1', title: 'A', local: { id: 1, status: 'extracted', scenario_id: 9 } }),
        browseItem({ keyId: '2', title: 'B', local: { id: 2, status: 'extracted', scenario_id: null } }),
      ],
      page: 1,
      total_pages: 1,
      total_elements: 2,
    }
    const w = mount(OnlineBrowsePanel, { attachTo: document.body })
    await flushPromises()
    expect(document.body.textContent).toContain('已编译')
    expect(document.body.textContent).toContain('已提取')
    expect(buttonByText('下载')).toBeUndefined()
    expect(buttons().filter((b) => b.textContent?.trim() === '详情')).toHaveLength(2)
    w.unmount()
  })
})
