// @vitest-environment jsdom
// NOTE: 挂载真实的 GameView，用假的 fetch 和 WebSocket 走一遍：进房、hello、快照、点名问题卡、提交、房主按钮、离开关闭连接
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory } from 'vue-router'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import SpeechBubble from '@/components/game/SpeechBubble.vue'
import { createAppRouter } from '@/router'
import { useAuthStore } from '@/stores/auth'
import { useUiStore } from '@/stores/ui'
import GameView from './GameView.vue'

class FakeWS {
  static all: FakeWS[] = []
  onmessage: ((ev: MessageEvent) => void) | null = null
  onclose: (() => void) | null = null
  readyState = 1
  closed = false
  constructor(readonly url: string) {
    FakeWS.all.push(this)
  }
  close() {
    this.closed = true
    this.readyState = 3
  }
  recv(seq: number, type: string, data: Record<string, unknown> = {}) {
    this.onmessage?.({ data: JSON.stringify({ seq, type, data }) } as MessageEvent)
  }
}

const SPOT_ME = { user_ids: [2], names: ['爱丽丝'], question: '你要怎么做？', kp_floor: false, asked_me: true, stop: '' }
// NOTE: KP 持有发言权、没有点名：流里不会出现问题卡，分类器相关用例用它避免问题卡干扰位置断言
const SPOT_KP = { user_ids: [], names: [], question: '', kp_floor: true, asked_me: false, stop: '' }

const kpMessage = {
  id: 1,
  role: 'assistant',
  kind: 'kp',
  status: 'done',
  content: '雨夜里，门廊的灯忽明忽暗。',
  floor: 1,
  created_at: '2026-11-28T10:00:00',
}

const askMessage = {
  id: 2,
  role: 'assistant',
  kind: 'ask',
  status: 'done',
  content: '你要怎么做？',
  floor: 1,
  created_at: '2026-11-28T10:00:20',
  meta: { options: ['推门进去', '绕到后院'], ask: { user_ids: [2], names: ['爱丽丝'] } },
}

const tableMessage = {
  id: 4,
  session_id: 7,
  user_id: 2,
  username: 'alice',
  content: '休息五分钟吧。',
  created_at: '2026-11-28T10:00:40',
}

const eventMessage = {
  id: 3,
  role: 'assistant',
  kind: 'event',
  status: 'done',
  content: '',
  floor: 1,
  username: 'KP',
  created_at: '2026-11-28T10:00:30',
  meta: {
    events: [
      { type: 'dice', character: '爱丽丝', skill: '侦查', roll: 45, level: '困难' },
      { type: 'dice', hidden: true },
      { type: 'stat', character: '爱丽丝', field: 'hp', from: 10, to: 9 },
    ],
  },
}

function json(body: unknown, status = 200) {
  return { ok: status < 400, status, json: async () => body } as Response
}

// NOTE: 管理员进房、重连后请求的分类器历史接口（limit 写在路径里）；非管理员不会请求
const CLASSIFIER_PATH = '/api/admin/sessions/7/classifier-logs?limit=500'
const KP_DEBUG_PATH = '/api/admin/sessions/7/kp-debug'

function classifierLog(id: number, extra: Record<string, unknown> = {}) {
  return {
    id,
    kind: 'input_guard',
    created_at: '2026-11-28T10:20:30',
    user_id: 2,
    subject: `调查员${id}`,
    floor: 0,
    decision: 'passed',
    status: 'ok',
    error: '',
    choice: 'in_character',
    score: 0.1,
    threshold: 0.8,
    probabilities: { in_character: 0.9, authority_claim: 0.1 },
    request: { player_input: '我推门进去' },
    role: '',
    elapsed_ms: 412,
    request_id: '',
    ...extra,
  }
}

function routeLog(id: number, extra: Record<string, unknown> = {}) {
  return classifierLog(id, {
    kind: 'nsfw_route',
    user_id: 0,
    subject: '爱丽丝',
    decision: 'nsfw',
    choice: 'nsfw',
    score: 0.72,
    threshold: 0.5,
    role: 'director_nsfw',
    probabilities: { sexual_explicit: 0.5, sexual_suggestive: 0.22, clean: 0.28 },
    request: { player_actions: '我推门进去' },
    ...extra,
  })
}

// NOTE: 玩家消息：id 4 起、时间晚于基础消息；floor 对应分类器记录里的 floor
function playerMessage(id: number, floor: number, extra: Record<string, unknown> = {}) {
  return {
    id,
    role: 'user',
    kind: 'player',
    status: 'done',
    content: `行动${id}`,
    floor,
    user_id: 2,
    username: 'alice',
    created_at: `2026-11-28T10:01:${String(id).padStart(2, '0')}`,
    ...extra,
  }
}

interface Setup {
  hostId?: number
  spotlight?: Record<string, unknown>
  extraMessages?: Array<Record<string, unknown>>
  oocHistory?: Array<Record<string, unknown>>
  oocPost?: Response
  players?: Array<Record<string, unknown>>
  status?: string
  asAdmin?: boolean
  maxPlayers?: number
  handbook?: Record<string, unknown>
  classifierLogs?: Array<Record<string, unknown>>
  // NOTE: 自定义分类器历史接口的响应（可以挂起、失败）；不传就按 classifierLogs 返回，用例中途可以改 setup 返回的 classifier.logs
  classifierRespond?: () => Promise<Response>
  kpDebugRespond?: () => Promise<Response> | Response
}

async function setup({
  hostId = 1, spotlight = SPOT_ME, extraMessages = [], oocHistory = [], oocPost,
  players, status = 'playing', asAdmin = false, maxPlayers, handbook, classifierLogs, classifierRespond, kpDebugRespond,
}: Setup = {}) {
  const fetchCalls: Array<{ method: string; path: string }> = []
  const classifier = { logs: classifierLogs ?? [] }
  const session = {
    id: 7,
    name: '雾港旧宅',
    status,
    created_by: hostId,
    max_players: maxPlayers,
    scenario: { name: '旧宅疑云' },
    players: players ?? [{ user_id: 2, user: { username: 'alice' }, character_card: { id: 5, name: '爱丽丝', occupation: '记者', stats: { hp: 9, max_hp: 10, san: 40, max_san: 50, mp: 8, max_mp: 8 } } }],
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (path: string, init?: RequestInit) => {
      const method = init?.method || 'GET'
      fetchCalls.push({ method, path })
      if (path === '/api/auth/me') return json({ id: 2, username: 'alice', role: 'user', coins: 667 })
      if (path === '/api/sessions/7') return json(structuredClone(session))
      // NOTE: 8 号房只给「切换房间」的用例用：能进房、有一条消息
      if (path === '/api/sessions/8') return json({ ...structuredClone(session), id: 8, name: '另一个房间' })
      if (path === '/api/sessions/8/messages') return json([kpMessage])
      if (path === '/api/sessions/7/messages') return json([kpMessage, eventMessage, askMessage, ...extraMessages])
      if (path === '/api/sessions/7/chat-status' || path === '/api/sessions/8/chat-status') {
        return json({ kp_running: false, submitted: false, floor: null, spotlight, waiting: { pending: 1, total: 1, submitted_names: [], pending_names: ['爱丽丝'] } })
      }
      if (path === '/api/sessions/7/ooc' && method === 'POST') return oocPost ?? json(tableMessage)
      if (path === '/api/sessions/7/ooc' && method === 'GET') return json(oocHistory)
      if (path === '/api/sessions/8/ooc' && method === 'GET') return json([])
      if (path === '/api/sessions/7/chat') return json({}, 202)
      if (path === '/api/sessions/7/handbook' && handbook) return json(handbook)
      if (path === '/api/sessions/7/companion-cards') {
        return json({ enabled: true, cards: [{ id: 31, name: '陪玩医生', occupation: '医生', age: 35, gender: '女', portrait_hash: '', hp: 10, max_hp: 10, san: 60, max_san: 60 }] })
      }
      if (path === '/api/admin/messages/4/direction') return json({ id: 4, call_id: 'call_w1', auto: false, direction: '描述门廊，强调霉味' })
      if (path === '/api/admin/messages/5/direction') return json({ id: 5, call_id: '', auto: true, direction: '' })
      if (path === CLASSIFIER_PATH) return classifierRespond ? classifierRespond() : json({ logs: classifier.logs })
      if (path === KP_DEBUG_PATH && kpDebugRespond) return kpDebugRespond()
      if (path === '/api/characters/5') return json({ id: 5, name: '爱丽丝', occupation: '记者', inventory: [{ name: '最新的怀表', count: 1, type: 'misc' }], stats: { hp: 3, max_hp: 10, san: 20, max_san: 50, mp: 8, max_mp: 8 } })
      if (path === '/api/characters/5/portrait') return json({ portrait_hash: 'FF00AA' })
      return json({})
    }),
  )
  vi.stubGlobal('WebSocket', FakeWS)

  const pinia = createPinia()
  setActivePinia(pinia)
  localStorage.setItem('coc_token', 'tok')
  const auth = useAuthStore()
  auth.user = { id: 2, username: 'alice', role: asAdmin ? 'admin' : 'user' }
  auth.meLoaded = true
  auth.shopCosts = { end_session_cost: 200 }

  const router = createAppRouter(createMemoryHistory())
  await router.push('/sessions/7')
  await router.isReady()

  const wrapper = mount(GameView, { global: { plugins: [pinia, router] }, attachTo: document.body })
  await flushPromises()
  const ws = FakeWS.all[FakeWS.all.length - 1]
  ws.recv(0, 'hello', { epoch: 'E1', seq: 3 })
  await flushPromises()
  return { wrapper, ws, router, fetchCalls, session, classifier }
}

beforeEach(() => {
  FakeWS.all = []
  document.body.innerHTML = ''
  localStorage.clear()
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

type Wrapper = Awaited<ReturnType<typeof setup>>['wrapper']
const OOC_INPUT = 'footer textarea[aria-label="桌边讨论输入"]'
const ACTION_INPUT = 'footer textarea[aria-label="行动或台词"]'
const OOC_SUBMIT = 'footer button[aria-label="发送桌边消息"]'
const ACTION_SUBMIT = 'footer button[aria-label="提交角色行动"]'

function footerButton(wrapper: Wrapper, text: string) {
  const button = wrapper.findAll('footer button').find((b) => b.text() === text)
  if (!button) throw new Error(`底栏里没有「${text}」按钮`)
  return button
}

describe('GameView', () => {
  test('进房后渲染头部、状态条、历史消息和问题卡；连接带 token', async () => {
    const { wrapper, ws } = await setup()
    expect(ws.url).toContain('/api/sessions/7/ws?token=tok')

    const text = wrapper.text()
    expect(text).toContain('雾港旧宅')
    expect(text).toContain('旧宅疑云')
    expect(text).toContain('游戏中')
    expect(text).toContain('爱丽丝')
    expect(text).toContain('雨夜里，门廊的灯忽明忽暗。')
    expect(text).not.toContain('轮到你了')
    expect(text).toContain('你要怎么做？')
    expect(text).toContain('推门进去')
    expect(wrapper.find('[role="status"]').text()).toContain('KP 在等你回应')
    wrapper.unmount()
  })

  test('结团时刷新一次账户余额，不按全桌结算事件累加', async () => {
    const { wrapper, ws, session, fetchCalls } = await setup({ hostId: 2 })
    const auth = useAuthStore()
    auth.user!.coins = 600
    ws.recv(4, 'floor_start', { floor: 2 })
    ws.recv(5, 'session', { status: 'playing', reason: 'cards' })
    await flushPromises()
    expect(auth.user?.coins).toBe(600)
    session.status = 'ended'
    ws.recv(6, 'floor_end', { floor: 2, reason: 'end_game' })
    ws.recv(7, 'session', { status: 'ended', reason: 'cards' })
    await flushPromises()
    ws.recv(8, 'session', { status: 'ended', reason: 'cards' })
    await flushPromises()
    expect(auth.user?.coins).toBe(667)
    expect(fetchCalls.filter((c) => c.path === '/api/auth/me')).toHaveLength(1)
    expect(wrapper.text()).not.toContain('打断 KP')
    expect(wrapper.text()).not.toContain('已等待')
    wrapper.unmount()
  })

  test('工具事件渲染成紧凑列表：公开骰、暗骰、属性变化，没有 KP 表头', async () => {
    const { wrapper } = await setup()
    const list = wrapper.find('ul[aria-label="KP 结算"]')
    expect(list.exists()).toBe(true)
    const rows = list.findAll('li').map((li) => li.findAll('span, b').map((n) => n.text()).join(' '))
    expect(rows).toStrictEqual(['爱丽丝 侦查 45 难度 困难', 'KP 暗骰了一次', '爱丽丝 HP 10 → 9'])
    expect(list.element.closest('article')?.querySelector('.font-medium')).toBeNull()
    wrapper.unmount()
  })

  test('房主不是管理员时，侧栏和移动端都没有 KP 调试入口，也不请求调试数据', async () => {
    const { wrapper, ws, fetchCalls } = await setup({ hostId: 2 })
    ws.recv(4, 'floor_start', { floor: 2 })
    ws.recv(5, 'floor_end', { floor: 2 })
    await flushPromises()
    await wrapper.get('button[aria-label="更多操作"]').trigger('click')
    expect(wrapper.find('button[aria-label*="KP 调试"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('KP 调试')
    expect(fetchCalls.some(({ path }) => path.startsWith('/api/admin/'))).toBe(false)
    wrapper.unmount()
  })

  test('管理员侧栏按需读取 KP 计划和进度，收到通知才刷新，私笺不进消息流', async () => {
    const notes = {
      day_plan: { date: '1924-09-03', text: '站长傍晚下班，午后留白。' },
      plan: '若仍在车站，接上回电。<b>暂定</b>',
      adventure: '寻找失踪证人',
      shift: '两份签名不同',
      threads: { 回电: '站员答应午后回电' },
    }
    const progress = { flags: { key_found: true, locked: false }, revealed: { brass_key: true }, visited: { hall: '', cellar: '从后窗进入' } }
    const respond = vi.fn(() => json({ kp_hint: '等旅客决定', kp_continuity: notes, progression: progress }))
    const { wrapper, ws } = await setup({ asAdmin: true, kpDebugRespond: respond })
    ws.recv(0, 'kp_debug_update')
    expect(respond).not.toHaveBeenCalled()
    await wrapper.get('aside button[aria-label="KP 调试"]').trigger('click')
    await flushPromises()
    const panel = wrapper.get('[aria-label="KP 调试信息"]')
    for (const expected of [notes.day_plan.date, notes.day_plan.text, notes.plan, notes.adventure, notes.shift, notes.threads.回电, '等旅客决定', 'key_found', 'brass_key', 'hall', 'cellar', '变通理由：从后窗进入']) {
      expect(panel.text()).toContain(expected)
    }
    expect(panel.find('b').exists()).toBe(false)
    expect(panel.text()).not.toContain('locked')
    expect(wrapper.get('[role="log"]').text()).not.toContain('回电')
    expect(wrapper.get('[role="log"]').text()).not.toContain(notes.day_plan.text)
    ws.recv(4, 'floor_start', { floor: 2 })
    ws.recv(0, 'kp_status', { text: 'KP 正在整理记忆…' })
    await flushPromises()
    expect(panel.text()).toContain('第 2 周期')
    expect(panel.text()).toContain('KP 正在整理记忆')
    expect(respond).toHaveBeenCalledTimes(1)
    respond.mockReturnValue(json({ kp_hint: '', kp_continuity: null, progression: null }))
    ws.recv(0, 'kp_debug_update')
    await flushPromises()
    expect(panel.text()).toContain('尚未记录下一步安排')
    expect(panel.text()).toContain('暂无模组进度记录')
    expect(panel.text()).not.toContain('回电')
    expect(panel.text()).not.toContain(notes.day_plan.text)
    await wrapper.findAll('aside button').find((b) => b.text() === '状态')!.trigger('click')
    ws.recv(0, 'kp_debug_update')
    await flushPromises()
    expect(respond).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[aria-label="KP 调试信息"]').exists()).toBe(false)
    wrapper.unmount()
  })

  test('调试面板忽略过期请求，无缝重连补拉短笺，换房后清空', async () => {
    let release!: (r: Response) => void
    const first = new Promise<Response>((resolve) => { release = resolve })
    const respond = vi.fn(() => Promise.resolve(json({ kp_continuity: { plan: '等证人下车' } }))).mockReturnValueOnce(first)
    const { wrapper, ws, router } = await setup({ asAdmin: true, kpDebugRespond: respond })
    await wrapper.get('aside button[aria-label="KP 调试"]').trigger('click')
    ws.recv(0, 'kp_debug_update')
    await flushPromises()
    release(json({ kp_continuity: { plan: '旧安排' } }))
    await flushPromises()
    expect(wrapper.text()).toContain('等证人下车')
    expect(wrapper.text()).not.toContain('旧安排')

    respond.mockResolvedValue(json({ kp_continuity: { plan: '等候下一班车' } }))
    ws.onclose?.()
    document.dispatchEvent(new Event('visibilitychange'))
    FakeWS.all.at(-1)!.recv(0, 'hello', { epoch: 'E1', seq: 3 })
    await flushPromises()
    expect(wrapper.text()).toContain('等候下一班车')
    expect(respond).toHaveBeenCalledTimes(3)
    await router.push('/sessions/8')
    await flushPromises()
    expect(wrapper.find('[aria-label="KP 调试信息"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('等候下一班车')
    wrapper.unmount()
  })

  test('移动端管理员在结团后仍能打开调试弹窗，读取失败可重试并关闭', async () => {
    const respond = vi.fn(() => json({ kp_hint: '已离开车站' })).mockReturnValueOnce(json({ error: '查询失败' }, 500))
    const { wrapper, ws } = await setup({ asAdmin: true, status: 'ended', kpDebugRespond: respond })
    await wrapper.get('button[aria-label="更多操作"]').trigger('click')
    await wrapper.findAll('[role="menuitem"]').find((item) => item.text() === 'KP 调试')!.trigger('click')
    await flushPromises()
    const modal = document.querySelector<HTMLElement>('[role="dialog"][aria-label="KP 调试"]')!
    expect(modal.textContent).toContain('查询失败')
    modal.querySelector<HTMLButtonElement>('[aria-label="KP 调试信息"] button')!.click()
    await flushPromises()
    expect(modal.textContent).toContain('已离开车站')
    expect(modal.textContent).not.toContain('查询失败')
    modal.querySelector<HTMLButtonElement>('button[aria-label="关闭"]')!.click()
    await flushPromises()
    ws.recv(0, 'kp_debug_update')
    await flushPromises()
    expect(respond).toHaveBeenCalledTimes(2)
    expect(document.body.textContent).not.toContain('已离开车站')
    wrapper.unmount()
  })

  test('暗钟只在管理员的时钟条上出现，按钮可隐藏并记住选择；普通玩家没有按钮', async () => {
    const handbook = {
      clocks: [
        { name: '血月仪式', current: 2, max: 4, visible: true },
        { name: '教团暗杀倒计时', current: 3, max: 4, visible: false },
      ],
    }
    const admin = await setup({ asAdmin: true, handbook })
    const bar = () => admin.wrapper.find('[aria-label="危机时钟"]')
    expect(bar().text()).toContain('教团暗杀倒计时')
    expect(bar().text()).toContain('隐藏暗钟')

    await admin.wrapper.find('[data-testid="toggle-dark-clocks"]').trigger('click')
    expect(bar().text()).toContain('血月仪式')
    expect(bar().text()).not.toContain('教团暗杀倒计时')
    expect(bar().text()).toContain('显示暗钟 (1)')
    expect(localStorage.getItem('coc_hide_dark_clocks')).toBe('1')

    await admin.wrapper.find('[data-testid="toggle-dark-clocks"]').trigger('click')
    expect(bar().text()).toContain('教团暗杀倒计时')
    expect(localStorage.getItem('coc_hide_dark_clocks')).toBe('0')
    admin.wrapper.unmount()

    document.body.innerHTML = ''
    FakeWS.all = []
    const player = await setup({ handbook: { clocks: [handbook.clocks[0]] } })
    expect(player.wrapper.find('[aria-label="危机时钟"]').text()).toContain('血月仪式')
    expect(player.wrapper.find('[data-testid="toggle-dark-clocks"]').exists()).toBe(false)
    player.wrapper.unmount()
  })

  test('暗钟全部被隐藏时时钟条仍保留按钮，可以再显示出来', async () => {
    localStorage.setItem('coc_hide_dark_clocks', '1')
    const { wrapper } = await setup({
      asAdmin: true,
      handbook: { clocks: [{ name: '教团暗杀倒计时', current: 3, max: 4, visible: false }] },
    })
    const bar = wrapper.find('[aria-label="危机时钟"]')
    expect(bar.text()).not.toContain('教团暗杀倒计时')
    expect(bar.text()).toContain('显示暗钟 (1)')

    await wrapper.find('[data-testid="toggle-dark-clocks"]').trigger('click')
    expect(wrapper.find('[aria-label="危机时钟"]').text()).toContain('教团暗杀倒计时')
    wrapper.unmount()
  })

  test('KP 耗时和步数只对管理员显示，普通玩家看不到引擎指标', async () => {
    const timed = { id: 9, role: 'assistant', kind: 'kp', status: 'done', content: '门开了。', floor: 1, director_elapsed_ms: 60900, director_steps: 1 }
    const player = await setup({ extraMessages: [timed] })
    expect(player.wrapper.text()).toContain('门开了。')
    expect(player.wrapper.text()).not.toMatch(/\d+(\.\d+)?s · \d+ 步/)
    expect(player.wrapper.text()).not.toContain('/步')
    player.wrapper.unmount()

    document.body.innerHTML = ''
    FakeWS.all = []
    const admin = await setup({ extraMessages: [timed], asAdmin: true })
    expect(admin.wrapper.text()).toContain('60.9s · 1 步 · 均 60.9s/步')
    admin.wrapper.unmount()
  })

  test('被点名时仍默认桌边，两份草稿独立，桌边发 JSON、角色行动发表单', async () => {
    const { wrapper } = await setup()
    const posts = () => vi.mocked(fetch).mock.calls.filter(([, init]) => init?.method === 'POST')
    expect(wrapper.get('section[aria-label="KP 点名"]').text()).toContain('绕到后院')
    expect(footerButton(wrapper, '玩家 · 桌边').attributes('aria-pressed')).toBe('true')
    expect(footerButton(wrapper, '角色 · 行动').attributes('aria-pressed')).toBe('false')
    expect(wrapper.find(ACTION_INPUT).exists()).toBe(false)
    await wrapper.get(OOC_INPUT).setValue(` ${tableMessage.content} `)
    await footerButton(wrapper, '角色 · 行动').trigger('click')
    expect(wrapper.find(OOC_INPUT).exists()).toBe(false)
    expect(wrapper.get(ACTION_INPUT).element).toHaveProperty('value', '')
    await wrapper.get(ACTION_INPUT).setValue('我推开门。')
    await footerButton(wrapper, '玩家 · 桌边').trigger('click')
    expect(wrapper.get(OOC_INPUT).element).toHaveProperty('value', ` ${tableMessage.content} `)
    expect(posts()).toHaveLength(0)

    await wrapper.get(OOC_SUBMIT).trigger('click')
    await flushPromises()
    expect(posts().map(([path]) => path)).toEqual(['/api/sessions/7/ooc'])
    const request = posts()[0][1]!
    expect(new Headers(request.headers).get('Content-Type')).toBe('application/json')
    expect(JSON.parse(String(request.body))).toEqual({ content: tableMessage.content })
    expect(wrapper.get('[role="log"]').text()).toContain(tableMessage.content)
    expect(wrapper.get(OOC_INPUT).element).toHaveProperty('value', '')
    expect(wrapper.find('[data-testid="ask-sent"]').exists()).toBe(false)

    await footerButton(wrapper, '角色 · 行动').trigger('click')
    expect(wrapper.get(ACTION_INPUT).element).toHaveProperty('value', '我推开门。')
    await wrapper.get(ACTION_SUBMIT).trigger('click')
    await flushPromises()
    expect(posts().map(([path]) => path)).toEqual(['/api/sessions/7/ooc', '/api/sessions/7/chat'])
    const form = posts()[1][1]?.body
    expect(form).toBeInstanceOf(FormData)
    expect((form as FormData).get('content')).toBe('我推开门。')
    expect(wrapper.get('[data-testid="ask-sent"]').text()).toContain('我推开门。')
    expect(footerButton(wrapper, '角色 · 行动').attributes('aria-pressed')).toBe('true')
    expect(wrapper.find('footer textarea').exists()).toBe(false)
    await footerButton(wrapper, '玩家 · 桌边').trigger('click')
    expect(wrapper.get(OOC_INPUT).element).toHaveProperty('value', '')
    wrapper.unmount()
  })

  test('桌边发送失败保留草稿，提示原因，不改发角色行动', async () => {
    const { wrapper, fetchCalls } = await setup({ oocPost: json({ error: '桌边发送失败' }, 403) })
    await wrapper.get(OOC_INPUT).setValue(tableMessage.content)
    await wrapper.get(OOC_SUBMIT).trigger('click')
    await flushPromises()
    expect(fetchCalls.filter((c) => c.method === 'POST')).toEqual([{ method: 'POST', path: '/api/sessions/7/ooc' }])
    expect(useUiStore().toasts.map((t) => t.message)).toContain('桌边发送失败')
    expect(wrapper.get(OOC_INPUT).element).toHaveProperty('value', tableMessage.content)
    expect(wrapper.get(OOC_SUBMIT).attributes('disabled')).toBeUndefined()
    expect(wrapper.get('[role="log"]').text()).not.toContain(tableMessage.content)
    wrapper.unmount()
  })

  test('KP 开始推进、收到桌边消息和再次点名都不会切走玩家草稿或自动提交', async () => {
    const { wrapper, ws, fetchCalls } = await setup({ spotlight: SPOT_KP })
    await wrapper.get(OOC_INPUT).setValue('要不要先对一下线索？')
    ws.recv(4, 'floor_start', { floor: 2 })
    await flushPromises()
    expect(wrapper.get(OOC_INPUT).element).toHaveProperty('value', '要不要先对一下线索？')
    ws.recv(5, 'ooc_message', tableMessage)
    ws.recv(6, 'message_new', { message: { ...askMessage, id: 4, floor: 2 } })
    ws.recv(7, 'spotlight', SPOT_ME)
    ws.recv(8, 'floor_end', { floor: 2, reason: 'ask' })
    await flushPromises()
    expect(wrapper.get('[role="log"]').text()).toContain(tableMessage.content)
    expect(wrapper.findAll('section[aria-label="KP 点名"]')).toHaveLength(1)
    expect(footerButton(wrapper, '玩家 · 桌边').attributes('aria-pressed')).toBe('true')
    expect(footerButton(wrapper, '角色 · 行动').attributes('aria-pressed')).toBe('false')
    expect(wrapper.get(OOC_INPUT).element).toHaveProperty('value', '要不要先对一下线索？')
    expect(fetchCalls.some((c) => c.method === 'POST')).toBe(false)
    wrapper.unmount()
  })

  test('同 id 的桌边与角色发言按时间穿插，桌边只署用户名；小说模式只保留游戏发言', async () => {
    const { wrapper, ws } = await setup({
      spotlight: SPOT_KP,
      extraMessages: [playerMessage(4, 2)],
      oocHistory: [{ ...tableMessage, character_name: '爱丽丝' }],
    })
    const log = wrapper.get('[role="log"]')
    const text = log.text()
    expect(text).toContain(askMessage.content)
    expect(text.indexOf(tableMessage.content)).toBeGreaterThan(text.indexOf(askMessage.content))
    expect(text.indexOf('行动4')).toBeGreaterThan(text.indexOf(tableMessage.content))
    const bubbles = wrapper.findAllComponents(SpeechBubble)
    const table = bubbles.find((b) => b.text().includes('玩家 · 桌边'))!
    const character = bubbles.find((b) => b.text().includes('行动4'))!
    expect(table.get('p').text()).toBe(tableMessage.content)
    expect(table.text()).toContain('alice')
    expect(table.text()).not.toContain('爱丽丝')
    expect(table.get('p').classes()).toContain('font-sans')
    expect(character.text()).toContain('爱丽丝')
    expect(character.text()).not.toContain('玩家 · 桌边')
    expect(character.get('p').classes()).toContain('font-prose')

    const novel = wrapper.get('button[aria-label="小说阅读模式"]')
    await novel.trigger('click')
    ws.recv(4, 'ooc_message', { ...tableMessage, id: 5, content: '休息结束。' })
    await flushPromises()
    expect(log.text()).not.toContain('玩家 · 桌边')
    expect(log.text()).not.toContain(tableMessage.content)
    expect(log.text()).not.toContain('休息结束。')
    expect(log.text()).toContain('行动4')
    await novel.trigger('click')
    expect(log.text()).toContain(tableMessage.content)
    expect(log.text()).toContain('休息结束。')
    wrapper.unmount()
  })

  test('完整战报也不导出同一消息流里的桌边讨论', async () => {
    const { wrapper } = await setup({ oocHistory: [tableMessage], extraMessages: [playerMessage(4, 2)] })
    const createObjectURL = vi.fn((_blob: Blob) => 'blob:replay')
    vi.stubGlobal('URL', { createObjectURL, revokeObjectURL: vi.fn() })
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    await wrapper.get('button[aria-label="导出 Markdown 战报"]').trigger('click')
    const markdown = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result))
      reader.onerror = () => reject(reader.error)
      reader.readAsText(createObjectURL.mock.calls[0][0])
    })
    expect(markdown).toContain('行动4')
    expect(markdown).not.toContain(tableMessage.content)
    wrapper.unmount()
  })

  test('问题卡的快捷填入切到角色，物品工具只修改角色草稿', async () => {
    const { wrapper, fetchCalls } = await setup({
      players: [{ user_id: 2, character_card: { name: '爱丽丝', madness_state: 'temporary', inventory: [{ name: '怀表', count: 1 }] } }],
    })
    await wrapper.get(OOC_INPUT).setValue('等我一下')
    const ask = wrapper.get('section[aria-label="KP 点名"]')
    await ask.findAll('button').find((b) => b.text().includes('请求现实检定'))!.trigger('click')
    await flushPromises()
    expect(wrapper.get<HTMLTextAreaElement>(ACTION_INPUT).element.value).toContain('现实检定')
    await footerButton(wrapper, '物品').trigger('click')
    await footerButton(wrapper, '怀表').trigger('click')
    expect(wrapper.get<HTMLTextAreaElement>(ACTION_INPUT).element.value).toContain('我取出「怀表」')
    await footerButton(wrapper, '玩家 · 桌边').trigger('click')
    expect(wrapper.get(OOC_INPUT).element).toHaveProperty('value', '等我一下')
    expect(fetchCalls.some((c) => c.method === 'POST')).toBe(false)
    wrapper.unmount()
  })

  test('勾选推荐行动切到角色但不自动提交，成功后收成「已提交」摘要', async () => {
    const { wrapper, fetchCalls } = await setup()
    const option = wrapper.findAll('button').find((b) => b.text().includes('绕到后院'))!
    await option.trigger('click')
    expect(footerButton(wrapper, '角色 · 行动').attributes('aria-pressed')).toBe('true')
    expect(fetchCalls.some((c) => c.method === 'POST')).toBe(false)
    await wrapper.get(ACTION_INPUT).setValue('小心点')
    const submit = wrapper.get(ACTION_SUBMIT)
    expect(submit.attributes('disabled')).toBeUndefined()
    await submit.trigger('click')
    await flushPromises()

    expect(fetchCalls).toContainEqual({ method: 'POST', path: '/api/sessions/7/chat' })
    expect(wrapper.text()).toContain('已提交你的行动')
    expect(wrapper.text()).toContain('绕到后院')
    expect(wrapper.find('footer textarea').exists()).toBe(false)
    await footerButton(wrapper, '玩家 · 桌边').trigger('click')
    await wrapper.get('[data-testid="ask-sent"]').get('button').trigger('click')
    await flushPromises()
    expect(footerButton(wrapper, '角色 · 行动').attributes('aria-pressed')).toBe('true')
    expect(wrapper.get(ACTION_INPUT).element).toHaveProperty('value', '绕到后院\n小心点')
    wrapper.unmount()
  })

  // NOTE: 在 setup 的假 fetch 之上，只接管 /chat：respond 返回 Promise 就能让请求一直挂着
  function stubChat(respond: () => Promise<Response> | Response) {
    const base = globalThis.fetch
    const calls = { count: 0 }
    vi.stubGlobal(
      'fetch',
      vi.fn((path: string, init?: RequestInit) => {
        if (path !== '/api/sessions/7/chat') return base(path, init)
        calls.count++
        return Promise.resolve(respond())
      }),
    )
    return calls
  }

  async function fillAndSubmit(wrapper: Wrapper) {
    await wrapper.findAll('button').find((b) => b.text().includes('绕到后院'))!.trigger('click')
    await wrapper.get(ACTION_INPUT).setValue('小心点')
    await wrapper.get(ACTION_SUBMIT).trigger('click')
    await flushPromises()
  }

  test('提交请求还在途时：立刻收成「发送中」并保留内容，不能重复提交；确认后变成「已提交」', async () => {
    const { wrapper } = await setup()
    let release: (r: Response) => void = () => {}
    const calls = stubChat(() => new Promise<Response>((resolve) => (release = resolve)) as unknown as Response)
    await fillAndSubmit(wrapper)

    const sent = wrapper.find('[data-testid="ask-sent"]')
    expect(sent.attributes('data-state')).toBe('sending')
    expect(sent.attributes('aria-busy')).toBe('true')
    expect(sent.text()).toContain('发送中')
    expect(sent.text()).toContain('绕到后院')
    expect(sent.text()).toContain('小心点')
    expect(wrapper.find('footer textarea').exists()).toBe(false)
    expect(wrapper.find('footer button[type="submit"]').exists()).toBe(false)
    expect(sent.text()).not.toContain('修改')
    expect(calls.count).toBe(1)

    release(json({}, 202))
    await flushPromises()
    expect(wrapper.find('[data-testid="ask-sent"]').attributes('data-state')).toBe('done')
    expect(wrapper.text()).toContain('已提交你的行动')
    expect(wrapper.text()).not.toContain('发送中')
    expect(calls.count).toBe(1)
    wrapper.unmount()
  })

  test('提交失败：显示「发送失败」并保留内容，点重试再发一次，成功后变成「已提交」', async () => {
    const { wrapper } = await setup()
    let status = 422
    const calls = stubChat(() => json({ error: '输入被拦截' }, status))
    await fillAndSubmit(wrapper)

    const failed = wrapper.find('[data-testid="ask-sent"]')
    expect(failed.attributes('data-state')).toBe('failed')
    expect(failed.text()).toContain('发送失败')
    expect(failed.text()).toContain('绕到后院')
    expect(failed.text()).toContain('小心点')
    expect(useUiStore().toasts.map((t) => t.message)).toContain('输入被拦截')
    expect(calls.count).toBe(1)

    status = 202
    await wrapper.findAll('button').find((b) => b.text().includes('重试'))!.trigger('click')
    await flushPromises()
    expect(calls.count).toBe(2)
    expect(wrapper.find('[data-testid="ask-sent"]').attributes('data-state')).toBe('done')
    expect(wrapper.text()).toContain('已提交你的行动')
    wrapper.unmount()
  })

  test('网络错误同样标成发送失败；点「修改」回到问题卡，勾选和写好的内容都还在', async () => {
    const { wrapper } = await setup()
    stubChat(() => Promise.reject(new TypeError('Failed to fetch')) as unknown as Response)
    await fillAndSubmit(wrapper)
    expect(wrapper.find('[data-testid="ask-sent"]').attributes('data-state')).toBe('failed')
    expect(useUiStore().toasts.map((t) => t.message)).toContain('网络错误，请重试')

    await footerButton(wrapper, '玩家 · 桌边').trigger('click')
    await wrapper.get(OOC_INPUT).setValue('我再想想')
    await wrapper.findAll('button').find((b) => b.text().includes('修改'))!.trigger('click')
    await flushPromises()
    expect(footerButton(wrapper, '角色 · 行动').attributes('aria-pressed')).toBe('true')
    expect(wrapper.find('[data-testid="ask-sent"]').exists()).toBe(false)
    expect(wrapper.get(ACTION_INPUT).element).toHaveProperty('value', '小心点')
    const picked = wrapper.findAll('button').find((b) => b.text().includes('绕到后院'))!
    expect(picked.attributes('aria-pressed')).toBe('true')
    wrapper.unmount()
  })

  test('回车发送，换行、长按和输入法确认都不会误发', async () => {
    const { wrapper, fetchCalls } = await setup()
    await footerButton(wrapper, '角色 · 行动').trigger('click')
    const box = wrapper.get(ACTION_INPUT)
    await box.setValue('我把门推开。')
    const sends = () => fetchCalls.filter((r) => r.path.endsWith('/chat'))
    for (const options of [{ shiftKey: true }, { isComposing: true }, { keyCode: 229 }, { repeat: true }]) {
      await box.trigger('keydown', { key: 'Enter', ...options })
    }
    expect(sends()).toHaveLength(0)
    await box.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(sends()).toHaveLength(1)
    expect(wrapper.get('[data-testid="ask-sent"]').text()).toContain('我把门推开。')
    expect(wrapper.find('footer textarea').exists()).toBe(false)
    wrapper.unmount()
  })

  test('自己的发言靠右并使用本局立绘，其他人靠左；小说模式隐藏聊天头像', async () => {
    const { wrapper } = await setup({
      spotlight: SPOT_KP,
      extraMessages: [playerMessage(4, 2), playerMessage(5, 2, { user_id: 3, username: '周医生' })],
      players: [{ user_id: 2, character_card: { name: '爱丽丝', portrait_hash: 'AB12CD' } }],
    })
    const log = wrapper.get('[role="log"]')
    const mine = log.findAll('article').find((a) => a.text().includes('行动4'))!
    const peer = log.findAll('article').find((a) => a.text().includes('行动5'))!
    expect(mine.get('img').attributes('src')).toBe('/api/portraits/ab12cd')
    expect(mine.get('p').classes()).toContain('ml-auto')
    expect(peer.get('p').classes()).not.toContain('ml-auto')
    expect(peer.text()).toContain('周医生')
    await wrapper.get('button[aria-label="小说阅读模式"]').trigger('click')
    expect(mine.find('img').exists()).toBe(false)
    expect(mine.get('p').classes()).toContain('font-prose')
    wrapper.unmount()
  })

  test('没有推荐行动时仍可回复，断线保留草稿，恢复前不能发送', async () => {
    const { wrapper, ws, fetchCalls } = await setup({ extraMessages: [{ ...askMessage, id: 4, meta: { ask: askMessage.meta.ask } }] })
    await footerButton(wrapper, '角色 · 行动').trigger('click')
    const input = wrapper.get(ACTION_INPUT)
    expect(wrapper.text()).not.toContain('推荐行动')
    await input.setValue('「你听见了吗？」')
    ws.onclose?.()
    await flushPromises()
    expect(wrapper.get(ACTION_INPUT).attributes('disabled')).toBeDefined()
    expect(wrapper.get(ACTION_SUBMIT).attributes('disabled')).toBeDefined()
    await input.trigger('keydown', { key: 'Enter' })
    expect(fetchCalls.some((r) => r.path.endsWith('/chat'))).toBe(false)
    document.dispatchEvent(new Event('visibilitychange'))
    FakeWS.all[FakeWS.all.length - 1].recv(0, 'hello', { epoch: 'E1', seq: 3 })
    await flushPromises()
    expect(wrapper.get(ACTION_INPUT).element).toHaveProperty('value', '「你听见了吗？」')
    expect(wrapper.get(ACTION_SUBMIT).attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  test('KP 写作时可起草，正文后无声点名不打断输入也不自动发送', async () => {
    const { wrapper, ws } = await setup({ spotlight: SPOT_KP })
    const calls = stubChat(() => json({}, 202))
    ws.recv(4, 'floor_start', { floor: 2 })
    ws.recv(5, 'message_new', { message: { id: 4, floor: 2, kind: 'writer', status: 'pending' } })
    await flushPromises()
    await footerButton(wrapper, '角色 · 行动').trigger('click')
    const input = wrapper.get(ACTION_INPUT)
    const submit = wrapper.get(ACTION_SUBMIT)
    expect(input.attributes('disabled')).toBeUndefined()
    expect(input.attributes('placeholder')).toContain('草稿')
    expect(wrapper.text()).not.toContain('推荐行动')
    const box = input.element as HTMLTextAreaElement
    box.focus()
    await input.setValue('等涨潮再推船。')
    box.setSelectionRange(3, 3)
    await input.trigger('keydown', { key: 'Enter' })
    await wrapper.get('footer form').trigger('submit')
    expect(submit.attributes('disabled')).toBeDefined()
    expect(calls.count).toBe(0)

    ws.recv(6, 'message_update', { id: 4, status: 'done', content: '潮水漫过礁石。' })
    ws.recv(7, 'message_new', { message: { ...askMessage, id: 5, floor: 2, content: '', meta: { ask: askMessage.meta.ask } } })
    ws.recv(8, 'spotlight', { ...SPOT_ME, question: '' })
    await flushPromises()
    expect(submit.attributes('disabled')).toBeDefined()
    ws.recv(9, 'floor_end', { floor: 2, reason: 'ask' })
    await flushPromises()
    expect(wrapper.get(ACTION_INPUT).element).toBe(box)
    expect(document.activeElement).toBe(box)
    expect(box.selectionStart).toBe(3)
    expect(box.value).toBe('等涨潮再推船。')
    expect(wrapper.get('[role="status"]').text()).toContain('轮到你接话')
    expect(wrapper.get('[role="log"]').findAll('article').at(-1)?.text()).toContain('潮水漫过礁石。')
    expect(wrapper.text()).not.toContain('推荐行动')
    expect(submit.attributes('disabled')).toBeUndefined()
    expect(calls.count).toBe(0)
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(calls.count).toBe(1)
    expect(wrapper.get('[data-testid="ask-sent"]').text()).toContain('等涨潮再推船。')
    wrapper.unmount()
  })

  test('起草中断线后保留原文，重连到 KP 回合也不能发送', async () => {
    const { wrapper, ws, fetchCalls } = await setup({ spotlight: SPOT_KP })
    ws.recv(4, 'floor_start', { floor: 2 })
    await flushPromises()
    await footerButton(wrapper, '角色 · 行动').trigger('click')
    await wrapper.get(ACTION_INPUT).setValue('我在门边等着。')
    ws.onclose?.()
    await flushPromises()
    expect(wrapper.get(ACTION_INPUT).attributes('disabled')).toBeDefined()
    document.dispatchEvent(new Event('visibilitychange'))
    const next = FakeWS.all.at(-1)!
    next.recv(0, 'hello', { epoch: 'E2', seq: 4 })
    next.recv(5, 'floor_start', { floor: 2 })
    await flushPromises()
    const input = wrapper.get(ACTION_INPUT)
    expect(input.element).toHaveProperty('value', '我在门边等着。')
    expect(input.attributes('disabled')).toBeUndefined()
    await input.trigger('keydown', { key: 'Enter' })
    expect(fetchCalls.some((r) => r.path.endsWith('/chat'))).toBe(false)
    wrapper.unmount()
  })

  test('前一轮回执迟到不会覆盖新草稿，也不带回已选行动', async () => {
    const { wrapper, ws } = await setup()
    let release!: (r: Response) => void
    stubChat(() => new Promise<Response>((resolve) => (release = resolve)))
    await fillAndSubmit(wrapper)
    ws.recv(4, 'floor_start', { floor: 2 })
    await flushPromises()
    expect(wrapper.get(ACTION_INPUT).element).toHaveProperty('value', '')
    await wrapper.get(ACTION_INPUT).setValue('我把本子合上。')
    ws.recv(5, 'message_new', { message: { ...askMessage, id: 5, floor: 2 } })
    ws.recv(6, 'spotlight', SPOT_ME)
    ws.recv(7, 'floor_end', { floor: 2, reason: 'ask' })
    release(json({}, 202))
    await flushPromises()
    expect(wrapper.get(ACTION_INPUT).element).toHaveProperty('value', '我把本子合上。')
    const options = wrapper.get('section[aria-label="KP 点名"]').findAll('button[aria-pressed]')
    expect(options.map((b) => b.attributes('aria-pressed'))).toEqual(['false', 'false'])
    expect(wrapper.find('[data-testid="ask-sent"]').exists()).toBe(false)
    wrapper.unmount()
  })

  test('先轮到别人时保留角色草稿，切换房间后回到桌边并清空两份草稿', async () => {
    const { wrapper, ws, router } = await setup({ spotlight: SPOT_KP })
    ws.recv(4, 'floor_start', { floor: 2 })
    await flushPromises()
    await wrapper.get(OOC_INPUT).setValue('喝口水吧')
    await footerButton(wrapper, '角色 · 行动').trigger('click')
    await wrapper.get(ACTION_INPUT).setValue('我递给她一杯水。')
    ws.recv(5, 'spotlight', { user_ids: [3], names: ['鲍勃'] })
    ws.recv(6, 'floor_end', { floor: 2, reason: 'ask' })
    await flushPromises()
    expect(wrapper.find('footer textarea').exists()).toBe(false)
    ws.recv(7, 'floor_start', { floor: 3 })
    await flushPromises()
    expect(wrapper.get(ACTION_INPUT).element).toHaveProperty('value', '我递给她一杯水。')
    await router.push('/sessions/8')
    await flushPromises()
    const next = FakeWS.all.at(-1)!
    next.recv(0, 'hello', { epoch: 'E1', seq: 3 })
    await flushPromises()
    next.recv(4, 'floor_start', { floor: 1 })
    await flushPromises()
    expect(footerButton(wrapper, '玩家 · 桌边').attributes('aria-pressed')).toBe('true')
    expect(wrapper.get(OOC_INPUT).element).toHaveProperty('value', '')
    await footerButton(wrapper, '角色 · 行动').trigger('click')
    expect(wrapper.get(ACTION_INPUT).element).toHaveProperty('value', '')
    wrapper.unmount()
  })

  test('非房主、非管理员的旁观者不能在桌边发言，也没有角色草稿入口', async () => {
    const { wrapper, ws } = await setup({ spotlight: SPOT_KP, players: [] })
    ws.recv(4, 'floor_start', { floor: 2 })
    await flushPromises()
    expect(wrapper.find('footer form').exists()).toBe(false)
    expect(wrapper.find('footer textarea').exists()).toBe(false)
    wrapper.unmount()
  })

  test('旁观的管理员与已死亡的调查员在 KP 回合只能参与桌边讨论', async () => {
    for (const players of [[], [{ user_id: 2, character_card: { name: '爱丽丝', wound_state: 'dead' } }]]) {
      const { wrapper, ws } = await setup({ spotlight: SPOT_KP, players, asAdmin: true })
      ws.recv(4, 'floor_start', { floor: 2 })
      await flushPromises()
      expect(wrapper.find(OOC_INPUT).exists()).toBe(true)
      expect(wrapper.findAll('footer button').some((b) => b.text() === '角色 · 行动')).toBe(false)
      wrapper.unmount()
    }
  })

  test('没有选择也没有输入时提交按钮不可用', async () => {
    const { wrapper } = await setup()
    expect(wrapper.get(OOC_SUBMIT).attributes('disabled')).toBeDefined()
    await footerButton(wrapper, '角色 · 行动').trigger('click')
    const submit = wrapper.get(ACTION_SUBMIT)
    expect(submit.attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  test('问题卡紧跟在点名消息后面，提交后的摘要也留在原位，不在底部状态栏里', async () => {
    const { wrapper } = await setup()
    const log = wrapper.find('[role="log"]')
    const askArticle = log.findAll('article').find((a) => a.text().includes(askMessage.content))!
    expect(askArticle).toBeDefined()
    const card = log.find('section[aria-label="KP 点名"]')
    expect(card.exists()).toBe(true)
    expect(askArticle.element.nextElementSibling).toBe(card.element)
    expect(card.text()).not.toContain('你要怎么做？')
    expect(wrapper.find('[role="status"]').element.parentElement?.querySelector('section')).toBeNull()

    await wrapper.findAll('button').find((b) => b.text().includes('推门进去'))!.trigger('click')
    await wrapper.get(ACTION_SUBMIT).trigger('click')
    await flushPromises()
    const done = log.findAll('section').find((s) => s.text().includes('已提交你的行动'))!
    expect(askArticle.element.nextElementSibling).toBe(done.element)
    wrapper.unmount()
  })

  test('多人房间保留每次交接的对象', async () => {
    const { wrapper } = await setup({ players: [{ user_id: 2 }, { user_id: 3 }] })
    expect(wrapper.get('[role="log"]').text()).toContain('点名：爱丽丝')
    wrapper.unmount()
  })

  test('短对白只出现一次，能摘录，回复框固定在消息流外的底栏', async () => {
    const line = '老周：「稿子能等，船可不等人。」'
    const { wrapper } = await setup({
      spotlight: { ...SPOT_ME, question: line },
      extraMessages: [playerMessage(4, 2), { ...askMessage, id: 5, floor: 2, content: line, meta: { ask: askMessage.meta.ask } }],
    })
    const log = wrapper.get('[role="log"]')
    expect(log.text().split(line)).toHaveLength(2)
    expect(log.text()).not.toContain('点名：')
    const reply = log.findAll('article').find((a) => a.text().includes(line))!
    expect(log.find('textarea').exists()).toBe(false)
    await footerButton(wrapper, '角色 · 行动').trigger('click')
    expect(wrapper.find(ACTION_INPUT).exists()).toBe(true)
    expect(wrapper.findAll('textarea')).toHaveLength(1)
    await reply.get('button[title="收入线索板"]').trigger('click')
    expect((document.querySelector('#pin-clue-content') as HTMLTextAreaElement).value).toBe(line)
    wrapper.unmount()
  })

  test('同伴接话保留发言权和提交回执，不在玩家之间插入空的 KP 气泡或旧选项', async () => {
    const line = '「爱丽丝，你看的是哪座钟？」'
    const { wrapper, ws } = await setup({
      spotlight: { ...SPOT_ME, question: '' },
      extraMessages: [
        playerMessage(4, 2, { user_id: 1, content: line }),
        { ...askMessage, id: 5, floor: 2, content: '', meta: { ask: askMessage.meta.ask } },
      ],
    })
    const log = wrapper.get('[role="log"]')
    expect(log.findAll('article').at(-1)?.text()).toContain(line)
    expect(log.text()).not.toContain('推门进去')
    expect(wrapper.get('[role="status"]').text()).toContain('轮到你接话')
    await footerButton(wrapper, '角色 · 行动').trigger('click')
    await wrapper.get(ACTION_INPUT).setValue('「车站那座。」')
    await wrapper.get(ACTION_INPUT).trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(log.text()).toContain('已提交你的行动')
    ws.recv(4, 'floor_start', { floor: 3 })
    ws.recv(5, 'message_new', { message: playerMessage(6, 3, { content: '「车站那座。」' }) })
    ws.recv(6, 'message_new', { message: { ...askMessage, id: 7, floor: 3, content: '', meta: { ask: { user_ids: [1], names: ['鲍勃'] } } } })
    ws.recv(7, 'spotlight', { user_ids: [1], names: ['鲍勃'], question: '', kp_floor: false })
    ws.recv(8, 'floor_end', { floor: 3, reason: 'ask' })
    await flushPromises()
    expect(wrapper.find('footer textarea').exists()).toBe(false)
    expect(wrapper.get('[role="status"]').text()).toContain('等 鲍勃 接话')
    expect(log.findAll('article').slice(-2).map((a) => a.text())).toEqual([expect.stringContaining(line), expect.stringContaining('车站那座')])
    wrapper.unmount()
  })

  test('没有对应点名消息时，输入框上方保留完整的交接内容', async () => {
    const line = '信封正面一个字也没有。'
    const { wrapper } = await setup({ spotlight: { ...SPOT_ME, question: line }, extraMessages: [playerMessage(4, 2)] })
    const card = wrapper.get('section[aria-label="KP 点名"]')
    expect(card.text()).toContain('轮到你了')
    expect(card.text()).toContain(line)
    wrapper.unmount()
  })

  test('KP 空闲时房主只有桌边输入框，并能看到继续按钮', async () => {
    const { wrapper } = await setup({ hostId: 2, spotlight: SPOT_KP })
    expect(wrapper.find(OOC_INPUT).exists()).toBe(true)
    expect(wrapper.find(ACTION_INPUT).exists()).toBe(false)
    expect(wrapper.text()).toContain('让 KP 继续')
    wrapper.unmount()
  })

  test('管理员被点名时也能看到继续按钮', async () => {
    const { wrapper } = await setup({ hostId: 1, asAdmin: true })
    expect(wrapper.find('section[aria-label="KP 点名"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('让 KP 继续')
    wrapper.unmount()
  })

  test('非房主看不到继续按钮；非房主非管理员在头部看不到结束按钮', async () => {
    const { wrapper } = await setup({ hostId: 1 })
    expect(wrapper.text()).not.toContain('让 KP 继续')
    expect(wrapper.text()).not.toContain('结束')
    wrapper.unmount()
  })

  test('房主点结束：金额写进确认框，取消则不请求', async () => {
    const { wrapper, fetchCalls } = await setup({ hostId: 2 })
    const ui = useUiStore()
    const end = wrapper.findAll('header button').find((b) => b.text() === '结束')!
    await end.trigger('click')
    expect(ui.confirmState?.message).toBe(
      '确认提前结束游戏？将消耗200金币。手动结束不会触发 AI 评分与技能成长，仅结算基础金币与释放人物卡。',
    )
    ui.resolveConfirm(false)
    await flushPromises()
    expect(fetchCalls.some((c) => c.path.endsWith('/end'))).toBe(false)
    wrapper.unmount()
  })

  test('调查员列表能打开并标出自己', async () => {
    const { wrapper } = await setup()
    const ui = useUiStore()
    const list = wrapper.findAll('header button').find((b) => b.text() === '调查员')!
    await list.trigger('click')
    expect(document.body.textContent).toContain('调查员状态')
    expect(document.body.textContent).toContain('YOU')
    expect(ui.toasts).toHaveLength(0)
    wrapper.unmount()
  })

  test('点「我的角色」打开人物卡详情弹窗，关闭后收起', async () => {
    const { wrapper, fetchCalls } = await setup()
    const mine = wrapper.findAll('header button').find((b) => b.text() === '我的角色')!
    await mine.trigger('click')
    await flushPromises()
    expect(document.body.textContent).toContain('记者')
    expect(fetchCalls).toContainEqual({ method: 'GET', path: '/api/characters/5' })
    expect(document.body.textContent).toContain('最新的怀表')
    const close = [...document.body.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === '关闭')
    expect(close).toBeTruthy()
    close!.click()
    await flushPromises()
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    wrapper.unmount()
  })

  test('生成失败的叙事和配图只显示服务端给出的原因，不再叠一层前缀', async () => {
    const { wrapper } = await setup({
      extraMessages: [
        { id: 4, role: 'assistant', kind: 'writer', status: 'failed', content: '', floor: 1, meta: { error: '叙事生成失败' } },
        { id: 5, role: 'assistant', kind: 'image', status: 'failed', content: '', floor: 1, meta: { error: '配图生成失败' } },
        { id: 6, role: 'assistant', kind: 'writer', status: 'failed', content: '', floor: 1 },
      ],
    })
    const text = wrapper.text()
    expect(text).not.toContain('叙事生成失败：')
    expect(text).not.toContain('配图失败：')
    expect(text.match(/叙事生成失败/g)).toHaveLength(2)
    expect(text.match(/配图生成失败/g)).toHaveLength(1)
    wrapper.unmount()
  })

  test('房主在大厅态房间里没带人物卡：「开始」禁用，可以直接从房间里打开加入弹窗', async () => {
    const { wrapper } = await setup({ hostId: 2, players: [], status: 'lobby' })
    const buttons = () => wrapper.findAll('header button')
    expect(buttons().find((b) => b.text() === '开始')!.attributes('disabled')).toBeDefined()

    await buttons().find((b) => b.text() === '带人物卡加入')!.trigger('click')
    await flushPromises()
    expect(document.body.textContent).toContain('加入房间')
    expect(document.body.textContent).toContain('雾港旧宅')
    wrapper.unmount()
  })

  test('房主已带人物卡时「开始」可点，且不再显示加入入口', async () => {
    const { wrapper } = await setup({ hostId: 2, status: 'lobby' })
    const texts = wrapper.findAll('header button').map((b) => b.text())
    expect(texts).not.toContain('带人物卡加入')
    expect(wrapper.findAll('header button').find((b) => b.text() === '开始')!.attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  // NOTE: AI 陪玩占一个玩家席位，身份只看 user.role === 'bot'；AI 的卡来自卡池，不是房主自己的卡
  const AI_PLAYER = {
    user_id: 9,
    user: { username: 'AI陪玩', role: 'bot' },
    character_card: { id: 31, name: '陪玩医生', occupation: '医生', stats: { hp: 10, max_hp: 10, san: 60, max_san: 60, mp: 8, max_mp: 8 } },
  }
  const HUMAN_PLAYER = {
    user_id: 2,
    user: { username: 'alice', role: 'user' },
    character_card: { id: 5, name: '爱丽丝', occupation: '记者', stats: { hp: 9, max_hp: 10, san: 40, max_san: 50, mp: 8, max_mp: 8 } },
  }
  const sideButton = (wrapper: Awaited<ReturnType<typeof setup>>['wrapper'], text: string) => wrapper.find('aside').findAll('button').find((b) => b.text() === text)

  test('AI 陪玩：房间里只有 AI 时「开始」禁用并写明原因，侧栏 AI 行带徽标，房主能移除', async () => {
    const { wrapper } = await setup({ hostId: 2, status: 'lobby', players: [AI_PLAYER] })
    const start = wrapper.findAll('header button').find((b) => b.text() === '开始')!
    expect(start.attributes('disabled')).toBeDefined()
    expect(start.attributes('title')).toBe('房间里只有 AI 陪玩，至少需要一名真人玩家才能开始')
    const side = wrapper.find('aside')
    expect(side.text()).toContain('陪玩医生')
    expect(side.find('[title="AI 陪玩"]').exists()).toBe(true)
    expect(sideButton(wrapper, '移除 AI')).toBeDefined()
    expect(sideButton(wrapper, '添加 AI 陪玩')).toBeUndefined()
    wrapper.unmount()
  })

  test('AI 陪玩：有真人时「开始」可点；没有 AI 且未满员时房主能添加，点开后从卡池拉卡', async () => {
    const { wrapper, fetchCalls } = await setup({ hostId: 2, status: 'lobby', maxPlayers: 4, players: [HUMAN_PLAYER] })
    expect(wrapper.findAll('header button').find((b) => b.text() === '开始')!.attributes('disabled')).toBeUndefined()
    expect(sideButton(wrapper, '移除 AI')).toBeUndefined()
    expect(wrapper.find('aside [title="AI 陪玩"]').exists()).toBe(false)
    await sideButton(wrapper, '添加 AI 陪玩')!.trigger('click')
    await flushPromises()
    expect(fetchCalls).toContainEqual({ method: 'GET', path: '/api/sessions/7/companion-cards' })
    expect(document.body.textContent).toContain('陪玩医生')
    wrapper.unmount()
  })

  test('AI 陪玩：房间已满不能添加；非房主看得到 AI 徽标但没有增删入口', async () => {
    const full = await setup({ hostId: 2, status: 'lobby', maxPlayers: 1, players: [HUMAN_PLAYER] })
    expect(sideButton(full.wrapper, '添加 AI 陪玩')).toBeUndefined()
    full.wrapper.unmount()

    const guest = await setup({ hostId: 1, status: 'lobby', maxPlayers: 4, players: [HUMAN_PLAYER, AI_PLAYER] })
    expect(guest.wrapper.find('aside [title="AI 陪玩"]').exists()).toBe(true)
    expect(sideButton(guest.wrapper, '添加 AI 陪玩')).toBeUndefined()
    expect(sideButton(guest.wrapper, '移除 AI')).toBeUndefined()
    guest.wrapper.unmount()
  })

  test('AI 陪玩：游戏开始后不再有增删入口', async () => {
    const { wrapper } = await setup({ hostId: 2, status: 'playing', maxPlayers: 4, players: [HUMAN_PLAYER, AI_PLAYER] })
    expect(sideButton(wrapper, '移除 AI')).toBeUndefined()
    expect(sideButton(wrapper, '添加 AI 陪玩')).toBeUndefined()
    expect(wrapper.find('aside [title="AI 陪玩"]').exists()).toBe(true)
    wrapper.unmount()
  })

  test('AI 陪玩：移除要先确认，取消不请求；确认后 DELETE 并刷新房间', async () => {
    const { wrapper, fetchCalls } = await setup({ hostId: 2, status: 'lobby', players: [HUMAN_PLAYER, AI_PLAYER] })
    const ui = useUiStore()
    await sideButton(wrapper, '移除 AI')!.trigger('click')
    expect(ui.confirmState).toMatchObject({ danger: true, confirmText: '移除' })
    ui.resolveConfirm(false)
    await flushPromises()
    expect(fetchCalls.some((c) => c.method === 'DELETE')).toBe(false)

    const refreshesBefore = fetchCalls.filter((c) => c.path === '/api/sessions/7').length
    await sideButton(wrapper, '移除 AI')!.trigger('click')
    ui.resolveConfirm(true)
    await flushPromises()
    expect(fetchCalls).toContainEqual({ method: 'DELETE', path: '/api/sessions/7/companion' })
    expect(fetchCalls.filter((c) => c.path === '/api/sessions/7').length).toBeGreaterThan(refreshesBefore)
    expect(ui.toasts.at(-1)?.message).toBe('已移除 AI 陪玩')
    wrapper.unmount()
  })

  test('房主没带人物卡进房：调查员列表给出空状态，点「我的角色」提示怎么加入', async () => {
    const { wrapper } = await setup({ hostId: 2, players: [] })
    const ui = useUiStore()
    await wrapper.findAll('header button').find((b) => b.text() === '调查员')!.trigger('click')
    expect(document.body.textContent).toContain('还没有调查员加入')
    const close = [...document.body.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === '关闭')!
    close.click()
    await flushPromises()

    await wrapper.findAll('header button').find((b) => b.text() === '我的角色')!.trigger('click')
    expect(ui.toasts.some((t) => t.message.includes('没有以调查员身份参与'))).toBe(true)
    wrapper.unmount()
  })

  test('右侧栏：人物卡带立绘时在姓名左侧显示小立绘，没有时不渲染图片', async () => {
    const withPortrait = await setup({
      players: [{ user_id: 2, user: { username: 'alice' }, character_card: { id: 5, name: '爱丽丝', occupation: '记者', portrait_hash: 'AB12CD', stats: { hp: 9, max_hp: 10, san: 40, max_san: 50, mp: 8, max_mp: 8 } } }],
    })
    const img = withPortrait.wrapper.find('aside img')
    expect(img.exists()).toBe(true)
    expect(img.attributes('src')).toBe('/api/portraits/ab12cd')
    withPortrait.wrapper.unmount()

    const without = await setup()
    expect(without.wrapper.find('aside img').exists()).toBe(false)
    without.wrapper.unmount()
  })

  test('详情弹窗生成立绘成功后刷新房间，右侧栏拿到新立绘', async () => {
    const { wrapper, fetchCalls, session } = await setup()
    useAuthStore().user!.coins = 500
    expect(wrapper.find('aside img').exists()).toBe(false)
    await wrapper.findAll('header button').find((b) => b.text() === '我的角色')!.trigger('click')
    await flushPromises()

    const generate = [...document.body.querySelectorAll('button')].find((b) => b.textContent?.includes('生成立绘')) as HTMLButtonElement
    generate.click()
    await flushPromises()
    ;(session.players[0]!.character_card as Record<string, unknown>).portrait_hash = 'ff00aa'
    const sessionFetches = () => fetchCalls.filter((c) => c.path === '/api/sessions/7').length
    const before = sessionFetches()
    useUiStore().resolveConfirm(true)
    await flushPromises()

    expect(fetchCalls).toContainEqual({ method: 'POST', path: '/api/characters/5/portrait' })
    expect(sessionFetches()).toBeGreaterThan(before)
    expect(wrapper.find('aside img').attributes('src')).toBe('/api/portraits/ff00aa')
    wrapper.unmount()
  })

  test('writer 正文里的配图占位：画完的显示图片，待画的显示占位，illustration 帧到达后替换，点图片打开预览', async () => {
    const hashA = 'ab'.repeat(32)
    const hashB = 'cd'.repeat(32)
    const { wrapper, ws } = await setup({
      extraMessages: [
        {
          id: 4,
          role: 'assistant',
          kind: 'writer',
          status: 'done',
          floor: 1,
          content: '门开了。\n\n![门廊](illust://1)\n\n![远景](illust://2)\n\n![失败的](illust://3)',
          meta: { illustrations: [{ slot: 1, status: 'done', hash: hashA }, { slot: 3, status: 'failed' }] },
        },
      ],
    })
    const prose = wrapper.find('.prose-md')
    expect(prose.findAll('img').map((i) => i.attributes('src'))).toStrictEqual([`/api/images/${hashA}`])
    expect(prose.findAll('.illust-pending')).toHaveLength(1)
    expect(prose.text()).toContain('配图生成中…')
    expect(prose.text()).not.toContain('illust://')

    ws.recv(4, 'illustration', { message_id: 4, slot: 2, status: 'done', hash: hashB })
    await flushPromises()
    expect(wrapper.find('.prose-md').findAll('img').map((i) => i.attributes('src'))).toStrictEqual([`/api/images/${hashA}`, `/api/images/${hashB}`])
    expect(wrapper.find('.prose-md .illust-pending').exists()).toBe(false)

    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    await wrapper.findAll('.prose-md img')[1]!.trigger('click')
    const shown = document.body.querySelector('[role="dialog"] img')
    expect(shown?.getAttribute('src')).toBe(`/api/images/${hashB}`)
    wrapper.unmount()
  })

  test('管理员可以把 writer 正文切成原始 markdown 调试，再切回渲染；普通玩家没有这个按钮', async () => {
    const hash = 'ab'.repeat(32)
    const writer = {
      id: 4,
      role: 'assistant',
      kind: 'writer',
      status: 'done',
      floor: 1,
      content: '门开了。\n\n![门廊](illust://1)\n\n他走进去。',
      meta: { illustrations: [{ slot: 1, status: 'done', hash }] },
    }
    const admin = await setup({ asAdmin: true, extraMessages: [writer] })
    const toggle = () => admin.wrapper.findAll('button').find((b) => b.text().includes('源码'))!
    expect(admin.wrapper.find('[data-testid="writer-raw"]').exists()).toBe(false)
    expect(admin.wrapper.find('.prose-md img').exists()).toBe(true)

    await toggle().trigger('click')
    const raw = admin.wrapper.find('[data-testid="writer-raw"]')
    expect(raw.text()).toBe('门开了。\n\n![门廊](illust://1)\n\n他走进去。')
    expect(admin.wrapper.find('.prose-md img').exists()).toBe(false)
    expect(toggle().attributes('aria-pressed')).toBe('true')

    await toggle().trigger('click')
    expect(admin.wrapper.find('[data-testid="writer-raw"]').exists()).toBe(false)
    expect(admin.wrapper.find('.prose-md img').exists()).toBe(true)
    admin.wrapper.unmount()

    const player = await setup({ extraMessages: [writer] })
    expect(player.wrapper.findAll('button').some((b) => b.text().includes('源码'))).toBe(false)
    player.wrapper.unmount()
  })

  test('管理员可以按需查看 writer 的导演指令：只请求一次、能和源码同时打开、空指令有提示；普通玩家没有按钮也不请求', async () => {
    const writer = { id: 4, role: 'assistant', kind: 'writer', status: 'done', floor: 1, content: '门开了。', meta: { call_id: 'call_w1' } }
    const legacy = { id: 5, role: 'assistant', kind: 'writer', status: 'done', floor: 1, content: '旧正文。', meta: { auto: true } }
    const scene = { ...legacy, id: 6, content: '主持人直接写的正文。', meta: {} }
    const directionCalls = (calls: Array<{ method: string; path: string }>, id: number) =>
      calls.filter((c) => c.method === 'GET' && c.path === `/api/admin/messages/${id}/direction`).length

    const admin = await setup({ asAdmin: true, extraMessages: [writer, legacy, scene] })
    expect(admin.wrapper.text()).toContain(scene.content)
    expect(admin.wrapper.findAll('button').filter((b) => b.text().includes('指令'))).toHaveLength(2)
    const toggle = (label: string, idx: number) => admin.wrapper.findAll('button').filter((b) => b.text().includes(label))[idx]!
    expect(admin.wrapper.find('[data-testid="writer-direction"]').exists()).toBe(false)
    expect(directionCalls(admin.fetchCalls, 4)).toBe(0)

    await toggle('指令', 0).trigger('click')
    await flushPromises()
    expect(admin.wrapper.find('[data-testid="writer-direction"]').text()).toBe('描述门廊，强调霉味')
    expect(admin.wrapper.text()).toContain('call_w1')
    expect(admin.wrapper.find('.prose-md').exists()).toBe(true)
    expect(toggle('指令', 0).attributes('aria-pressed')).toBe('true')
    expect(directionCalls(admin.fetchCalls, 4)).toBe(1)

    await toggle('源码', 0).trigger('click')
    expect(admin.wrapper.find('[data-testid="writer-direction"]').exists()).toBe(true)
    expect(admin.wrapper.find('[data-testid="writer-raw"]').exists()).toBe(true)

    await toggle('指令', 0).trigger('click')
    expect(admin.wrapper.find('[data-testid="writer-direction"]').exists()).toBe(false)
    await toggle('指令', 0).trigger('click')
    await flushPromises()
    expect(admin.wrapper.find('[data-testid="writer-direction"]').text()).toBe('描述门廊，强调霉味')
    expect(directionCalls(admin.fetchCalls, 4)).toBe(1)

    await toggle('指令', 1).trigger('click')
    await flushPromises()
    expect(admin.wrapper.text()).toContain('没有记录指令')
    expect(admin.wrapper.text()).toContain('自动补写')
    admin.wrapper.unmount()

    const player = await setup({ extraMessages: [writer] })
    expect(player.wrapper.findAll('button').some((b) => b.text().includes('指令'))).toBe(false)
    expect(player.fetchCalls.some((c) => c.path.startsWith('/api/admin/'))).toBe(false)
    player.wrapper.unmount()
  })

  test('流式中的 writer 正文：配图占位显示「配图生成中…」，没写完的图片语法不显示原始标记', async () => {
    const { wrapper, ws } = await setup({
      extraMessages: [{ id: 4, role: 'assistant', kind: 'writer', status: 'pending', floor: 1, content: '', meta: {} }],
    })
    ws.recv(0, 'writer_token', { message_id: 4, offset: 0, text: '门开了。\n\n![门廊](illust://1)\n\n他走进去![远景](ill' })
    await flushPromises()
    const prose = wrapper.find('.prose-md')
    expect(prose.findAll('.illust-pending')).toHaveLength(1)
    expect(prose.text()).toContain('他走进去')
    expect(prose.text()).not.toContain('![')
    expect(prose.text()).not.toContain('illust')
    wrapper.unmount()
  })

  test('旁白（kp / ask）按 markdown 渲染，支持代码块和行内代码；脚本和外链图片被去掉', async () => {
    const kp = {
      id: 4,
      role: 'assistant',
      kind: 'kp',
      status: 'done',
      floor: 1,
      content: '**注意**：门上刻着 `XIII`。\n\n```\nline 1\n  line 2\n```\n\n<script>alert(1)</script>\n\n![x](https://evil.example/a.png)',
    }
    const ask = { ...askMessage, id: 5, content: '你要*怎么*做？' }
    const { wrapper } = await setup({ extraMessages: [kp, ask] })

    const kpBox = wrapper.findAll('.narration-md').find((n) => n.text().includes('注意'))!
    expect(kpBox.find('strong').text()).toBe('注意')
    expect(kpBox.find('p code').text()).toBe('XIII')
    expect(kpBox.find('pre code').text()).toBe('line 1\n  line 2')
    expect(kpBox.find('script').exists()).toBe(false)
    expect(kpBox.find('img').exists()).toBe(false)
    expect(kpBox.html()).not.toContain('evil')

    expect(wrapper.findAll('.narration-md em').map((e) => e.text())).toStrictEqual(['怎么'])
    wrapper.unmount()
  })

  test('离开页面时关闭 WebSocket', async () => {
    const { wrapper, ws } = await setup()
    expect(ws.closed).toBe(false)
    wrapper.unmount()
    expect(ws.closed).toBe(true)
  })
})

// NOTE: 分类器结果内嵌在消息流里（仅管理员）：玩家消息下是 chip，还没成为玩家消息的输入分类是独立行；非管理员的页面里没有任何相关内容，也不请求
describe('GameView 分类器内嵌', () => {
  type Calls = Array<{ method: string; path: string }>

  const adminCalls = (calls: Calls) => calls.filter((c) => c.path.startsWith('/api/admin/sessions/'))
  const messageCalls = (calls: Calls) => calls.filter((c) => c.path === '/api/sessions/7/messages').length

  function articleOf(wrapper: Wrapper, text: string) {
    const found = wrapper.find('[role="log"]').findAll('article').find((a) => a.text().includes(text))
    if (!found) throw new Error(`消息流里没有包含「${text}」的消息`)
    return found
  }

  // NOTE: 按 DOM 顺序列出消息流里的消息、问题卡和孤儿行，用来断言孤儿行落在哪里。
  // jsdom 的逗号选择器结果按选择器分组、不保证文档顺序，所以要自己按文档位置排序
  function streamOrder(wrapper: Wrapper): string[] {
    const log = wrapper.find('[role="log"]').element
    const nodes = [...log.querySelectorAll('article, section[aria-label="KP 点名"], [data-testid="classifier-orphan"]')]
    nodes.sort((a, b) => (a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING ? -1 : 1))
    return nodes.map((el) => {
      if (el.matches('[data-testid="classifier-orphan"]')) return `orphan:${el.querySelector('[data-testid="orphan-subject"]')?.textContent}`
      if (el.tagName === 'SECTION') return 'ask-card'
      if (el.querySelector('ul[aria-label="KP 结算"]')) return 'event'
      const text = el.textContent ?? ''
      if (text.includes('雨夜里')) return 'kp'
      if (text.includes(askMessage.content)) return 'ask'
      return `player:${/行动(\d+)/.exec(text)?.[1]}`
    })
  }

  const chipKinds = (article: ReturnType<typeof articleOf>) => article.findAll('[data-testid="chip-kind"]').map((n) => n.text())

  test('管理员：消息加载后请求一次历史（limit=500），玩家消息下出现 chip，头部不再有「分类器」入口', async () => {
    const admin = await setup({
      asAdmin: true,
      spotlight: SPOT_KP,
      extraMessages: [playerMessage(4, 2)],
      classifierLogs: [classifierLog(1, { floor: 2 }), routeLog(2, { floor: 2 })],
    })
    expect(adminCalls(admin.fetchCalls)).toStrictEqual([{ method: 'GET', path: CLASSIFIER_PATH }])
    const paths = admin.fetchCalls.map((c) => c.path)
    expect(paths.indexOf(CLASSIFIER_PATH)).toBeGreaterThan(paths.indexOf('/api/sessions/7/messages'))

    const article = articleOf(admin.wrapper, '行动4')
    const chips = article.find('[data-testid="classifier-chips"]')
    expect(chips.exists()).toBe(true)
    expect(chips.findAll('[data-testid="chip-kind"]').map((n) => n.text())).toStrictEqual(['输入分类', 'NSFW 路由'])
    expect(chips.findAll('[data-testid="chip-decision"]').map((n) => n.text())).toStrictEqual(['放行', '走 NSFW Director'])
    expect(chips.findAll('[data-testid="chip-score"]').map((n) => n.text())).toStrictEqual(['0.10 / 0.80', '0.72 / 0.50'])
    expect(admin.wrapper.find('[data-testid="classifier-orphan"]').exists()).toBe(false)

    // NOTE: 自己的消息，chip 行靠右对齐，和气泡一致；点开后详情在 chip 下面，末尾有去系统设置的链接
    expect(chips.find('div.flex').classes()).toContain('ml-auto')
    const first = chips.findAll('[data-testid="classifier-chip"]')[0]
    expect(first.attributes('aria-expanded')).toBe('false')
    expect(article.find('[data-testid="classifier-detail"]').exists()).toBe(false)
    await first.trigger('click')
    expect(first.attributes('aria-expanded')).toBe('true')
    const detail = article.find('[data-testid="classifier-detail"]')
    expect(detail.exists()).toBe(true)
    expect(detail.attributes('id')).toBe(first.attributes('aria-controls'))
    const link = detail.find('a[href="/admin/settings"]')
    expect(link.attributes('target')).toBe('_blank')

    expect(admin.wrapper.findAll('header button').some((b) => b.text().includes('分类器'))).toBe(false)
    await admin.wrapper.find('button[aria-label="更多操作"]').trigger('click')
    expect(admin.wrapper.findAll('[role="menuitem"]').some((b) => b.text().includes('分类器'))).toBe(false)
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    admin.wrapper.unmount()
  })

  test('管理员：同一周期多名玩家时，输入分类各挂各的消息，路由 chip 只挂在该周期最后一条玩家消息', async () => {
    const admin = await setup({
      asAdmin: true,
      spotlight: SPOT_KP,
      extraMessages: [playerMessage(4, 2), playerMessage(5, 2, { user_id: 3, username: 'bob' })],
      classifierLogs: [
        classifierLog(1, { floor: 2, user_id: 2 }),
        classifierLog(2, { floor: 2, user_id: 3, subject: '鲍勃' }),
        routeLog(3, { floor: 2 }),
        routeLog(4, { floor: 9 }),
      ],
    })
    expect(chipKinds(articleOf(admin.wrapper, '行动4'))).toStrictEqual(['输入分类'])
    expect(chipKinds(articleOf(admin.wrapper, '行动5'))).toStrictEqual(['输入分类', 'NSFW 路由'])
    // NOTE: 别人的消息不靠右；没有对应玩家消息的周期（9）不展示
    expect(articleOf(admin.wrapper, '行动5').find('[data-testid="classifier-chips"] div.flex').classes()).not.toContain('ml-auto')
    expect(admin.wrapper.findAll('[data-testid="classifier-chip"]')).toHaveLength(3)
    admin.wrapper.unmount()
  })

  test('非管理员：不请求分类器接口，页面里没有任何分类器内容，即使收到了实时帧', async () => {
    const player = await setup({
      spotlight: SPOT_KP,
      extraMessages: [playerMessage(4, 2)],
      classifierLogs: [classifierLog(1, { floor: 2 }), classifierLog(2, { floor: 0 })],
    })
    player.ws.recv(0, 'classifier_log', { log: classifierLog(3, { floor: 2 }) })
    player.ws.recv(0, 'classifier_log', { log: classifierLog(4, { floor: 0 }) })
    await flushPromises()

    expect(player.fetchCalls.some((c) => c.path.startsWith('/api/admin/'))).toBe(false)
    expect(articleOf(player.wrapper, '行动4').exists()).toBe(true)
    expect(player.wrapper.find('[data-testid^="classifier"]').exists()).toBe(false)
    expect(player.wrapper.html()).not.toContain('classifier')
    expect(player.wrapper.text()).not.toContain('输入分类')
    expect(player.wrapper.findAll('header button').some((b) => b.text().includes('分类器'))).toBe(false)
    player.wrapper.unmount()
  })

  test('孤儿行（输入分类 floor 为 0）按 created_at 放在紧挨着的前一条消息之后；前一条是点名消息时放在问题卡之后', async () => {
    const admin = await setup({
      asAdmin: true,
      classifierLogs: [
        classifierLog(1, { subject: '最早', created_at: '2026-11-28T09:59:00' }),
        classifierLog(2, { subject: '开场后', created_at: '2026-11-28T10:00:10' }),
        classifierLog(3, { subject: '问题卡后', created_at: '2026-11-28T10:00:25', decision: 'blocked', score: 0.9 }),
        classifierLog(4, { subject: '结算后', created_at: '2026-11-28T10:00:40' }),
        classifierLog(5, { subject: '同刻', created_at: '2026-11-28T10:00:10' }),
      ],
    })
    expect(streamOrder(admin.wrapper)).toStrictEqual([
      'orphan:最早',
      'kp',
      'orphan:开场后',
      'orphan:同刻',
      'ask',
      'ask-card',
      'orphan:问题卡后',
      'event',
      'orphan:结算后',
    ])

    // NOTE: 孤儿行不在任何消息里面；展示提交者、输入摘要、判定 chip 和说明
    const rows = admin.wrapper.findAll('[data-testid="classifier-orphan"]')
    expect(rows.every((r) => r.element.closest('article') === null)).toBe(true)
    const blocked = rows.find((r) => r.text().includes('问题卡后'))!
    expect(blocked.find('[data-testid="orphan-input"]').text()).toBe('「我推门进去」')
    expect(blocked.find('[data-testid="chip-decision"]').text()).toBe('已拒收')
    expect(blocked.find('[data-testid="orphan-note"]').text()).toBe('已拒收，未进入对局')
    const waiting = rows.find((r) => r.text().includes('结算后'))!
    expect(waiting.find('[data-testid="chip-decision"]').text()).toBe('放行')
    expect(waiting.find('[data-testid="orphan-note"]').text()).toBe('尚未成为行动（等待其他玩家，或被后一次提交取代）')

    await waiting.find('[data-testid="classifier-chip"]').trigger('click')
    expect(waiting.find('[data-testid="classifier-detail"]').exists()).toBe(true)
    expect(rows.find((r) => r.text().includes('同刻'))!.find('[data-testid="classifier-detail"]').exists()).toBe(false)
    admin.wrapper.unmount()
  })

  test('问题卡在消息流末尾时，挂在最后一条消息后面的孤儿行排在问题卡之后', async () => {
    // NOTE: 点名消息之后已有玩家发言，问题卡找不到锚点，放到消息流末尾（紧跟最后一条消息）
    const admin = await setup({
      asAdmin: true,
      extraMessages: [playerMessage(4, 2)],
      classifierLogs: [
        classifierLog(1, { subject: '玩家前', created_at: '2026-11-28T10:00:45' }),
        classifierLog(2, { subject: '最末', created_at: '2026-11-28T10:30:00' }),
      ],
    })
    expect(streamOrder(admin.wrapper)).toStrictEqual(['kp', 'ask', 'event', 'orphan:玩家前', 'player:4', 'ask-card', 'orphan:最末'])
    admin.wrapper.unmount()
  })

  test('小说阅读模式下，孤儿行和 chip 都隐藏，切回来后恢复', async () => {
    const admin = await setup({
      asAdmin: true,
      spotlight: SPOT_KP,
      extraMessages: [playerMessage(4, 2)],
      classifierLogs: [classifierLog(1, { floor: 2 }), classifierLog(2, { subject: '孤儿', created_at: '2026-11-28T10:00:25' })],
    })
    const rows = () => admin.wrapper.findAll('[data-testid="classifier-orphan"]').length
    const chips = () => admin.wrapper.findAll('[data-testid="classifier-chip"]').length
    expect([rows(), chips()]).toStrictEqual([1, 2])

    const toggle = admin.wrapper.find('button[aria-label="小说阅读模式"]')
    await toggle.trigger('click')
    expect([rows(), chips()]).toStrictEqual([0, 0])
    expect(admin.wrapper.find('ul[aria-label="KP 结算"]').exists()).toBe(false)
    expect(articleOf(admin.wrapper, '行动4').exists()).toBe(true)

    await toggle.trigger('click')
    expect([rows(), chips()]).toStrictEqual([1, 2])
    admin.wrapper.unmount()
  })

  test('实时帧用同一个 id 改写 floor：chip 从孤儿行移到玩家消息下面', async () => {
    const admin = await setup({
      asAdmin: true,
      spotlight: SPOT_KP,
      extraMessages: [playerMessage(4, 2)],
      classifierLogs: [classifierLog(1, { subject: '爱丽丝', created_at: '2026-11-28T10:00:50' })],
    })
    expect(streamOrder(admin.wrapper)).toStrictEqual(['kp', 'ask', 'event', 'orphan:爱丽丝', 'player:4'])
    expect(chipKinds(articleOf(admin.wrapper, '行动4'))).toStrictEqual([])

    admin.ws.recv(0, 'classifier_log', { log: classifierLog(1, { subject: '爱丽丝', created_at: '2026-11-28T10:00:50', floor: 2 }) })
    await flushPromises()
    expect(streamOrder(admin.wrapper)).toStrictEqual(['kp', 'ask', 'event', 'player:4'])
    expect(chipKinds(articleOf(admin.wrapper, '行动4'))).toStrictEqual(['输入分类'])

    // NOTE: 同一周期的路由记录随后到达，挂在同一条消息上；重复到达同一帧不会多出 chip
    admin.ws.recv(0, 'classifier_log', { log: routeLog(2, { floor: 2 }) })
    admin.ws.recv(0, 'classifier_log', { log: routeLog(2, { floor: 2 }) })
    await flushPromises()
    expect(chipKinds(articleOf(admin.wrapper, '行动4'))).toStrictEqual(['输入分类', 'NSFW 路由'])
    expect(adminCalls(admin.fetchCalls)).toHaveLength(1)
    admin.wrapper.unmount()
  })

  test('历史响应晚于实时事件到达时，以实时事件为准，不会把新的 floor 盖回旧值', async () => {
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    const admin = await setup({
      asAdmin: true,
      spotlight: SPOT_KP,
      extraMessages: [playerMessage(4, 2)],
      classifierRespond: async () => {
        await gate
        return json({ logs: [classifierLog(1, { subject: '旧快照', floor: 0, created_at: '2026-11-28T10:00:50' }), classifierLog(2, { subject: '只在历史里', created_at: '2026-11-28T10:00:55' })] })
      },
    })
    // NOTE: 请求还没返回时，实时帧先把 1 号记录改成了周期 2 的行动
    admin.ws.recv(0, 'classifier_log', { log: classifierLog(1, { subject: '最新', floor: 2, created_at: '2026-11-28T10:00:50' }) })
    await flushPromises()
    release()
    await flushPromises()

    expect(streamOrder(admin.wrapper)).toStrictEqual(['kp', 'ask', 'event', 'orphan:只在历史里', 'player:4'])
    expect(chipKinds(articleOf(admin.wrapper, '行动4'))).toStrictEqual(['输入分类'])
    admin.wrapper.unmount()
  })

  test('重连后重新拉快照时再请求一次历史，补回断线期间丢掉的临时事件', async () => {
    const admin = await setup({
      asAdmin: true,
      spotlight: SPOT_KP,
      extraMessages: [playerMessage(4, 2)],
      classifierLogs: [classifierLog(1, { subject: '爱丽丝', created_at: '2026-11-28T10:00:50' })],
    })
    expect(adminCalls(admin.fetchCalls)).toHaveLength(1)
    expect(streamOrder(admin.wrapper)).toContain('orphan:爱丽丝')

    // NOTE: 断线期间服务端把输入记成了周期 2 的行动并写了路由记录，这两个实时帧都丢了
    admin.classifier.logs = [classifierLog(1, { subject: '爱丽丝', created_at: '2026-11-28T10:00:50', floor: 2 }), routeLog(2, { floor: 2 })]
    admin.ws.recv(9, 'message_new', { message: playerMessage(9, 3) })
    const ws2 = FakeWS.all[FakeWS.all.length - 1]
    expect(ws2).not.toBe(admin.ws)
    expect(adminCalls(admin.fetchCalls)).toHaveLength(1)
    ws2.recv(0, 'hello', { epoch: 'E1', seq: 9 })
    await flushPromises()

    expect(adminCalls(admin.fetchCalls)).toStrictEqual([
      { method: 'GET', path: CLASSIFIER_PATH },
      { method: 'GET', path: CLASSIFIER_PATH },
    ])
    expect(streamOrder(admin.wrapper)).toStrictEqual(['kp', 'ask', 'event', 'player:4'])
    expect(chipKinds(articleOf(admin.wrapper, '行动4'))).toStrictEqual(['输入分类', 'NSFW 路由'])
    admin.wrapper.unmount()
  })

  test('无缝重连（不需要快照）也会在 hello 之后重拉一次历史', async () => {
    const admin = await setup({
      asAdmin: true,
      spotlight: SPOT_KP,
      extraMessages: [playerMessage(4, 2)],
      classifierLogs: [classifierLog(1, { subject: '爱丽丝', created_at: '2026-11-28T10:00:50' })],
    })
    const snapshots = messageCalls(admin.fetchCalls)
    admin.classifier.logs = [classifierLog(1, { subject: '爱丽丝', created_at: '2026-11-28T10:00:50', floor: 2 })]

    // NOTE: 连接断开后立刻重连（页面重新可见），带着游标，服务端不要求快照
    admin.ws.onclose?.()
    document.dispatchEvent(new Event('visibilitychange'))
    const ws2 = FakeWS.all[FakeWS.all.length - 1]
    expect(ws2).not.toBe(admin.ws)
    expect(ws2.url).toContain('since=')
    ws2.recv(0, 'hello', { epoch: 'E1', seq: 3 })
    await flushPromises()

    expect(messageCalls(admin.fetchCalls)).toBe(snapshots)
    expect(adminCalls(admin.fetchCalls)).toHaveLength(2)
    expect(streamOrder(admin.wrapper)).toStrictEqual(['kp', 'ask', 'event', 'player:4'])
    expect(chipKinds(articleOf(admin.wrapper, '行动4'))).toStrictEqual(['输入分类'])
    admin.wrapper.unmount()
  })

  test('历史请求失败只在控制台和轻提示里说明：整页照常，同一个房间只提示一次', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const admin = await setup({
      asAdmin: true,
      spotlight: SPOT_KP,
      extraMessages: [playerMessage(4, 2)],
      classifierRespond: async () => json({ error: '服务异常' }, 500),
    })
    const toasts = () => useUiStore().toasts.map((t) => t.message)
    expect(toasts()).toHaveLength(1)
    expect(toasts()[0]).toContain('分类器记录加载失败')
    expect(warn).toHaveBeenCalledTimes(1)
    expect(articleOf(admin.wrapper, '行动4').exists()).toBe(true)

    admin.ws.recv(9, 'message_new', { message: playerMessage(9, 3) })
    FakeWS.all[FakeWS.all.length - 1].recv(0, 'hello', { epoch: 'E1', seq: 9 })
    await flushPromises()
    expect(adminCalls(admin.fetchCalls)).toHaveLength(2)
    expect(warn).toHaveBeenCalledTimes(2)
    expect(toasts()).toHaveLength(1)
    expect(articleOf(admin.wrapper, '行动4').exists()).toBe(true)
    admin.wrapper.unmount()
  })

  test('切换房间后迟到的历史响应被丢弃：失败也不会给新房间弹提示', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    const admin = await setup({
      asAdmin: true,
      classifierRespond: async () => {
        await gate
        return json({ error: '服务异常' }, 500)
      },
    })
    await admin.router.push('/sessions/8')
    await flushPromises()
    expect(admin.wrapper.text()).toContain('另一个房间')

    release()
    await flushPromises()
    expect(warn).not.toHaveBeenCalled()
    expect(useUiStore().toasts).toStrictEqual([])
    admin.wrapper.unmount()
  })
})

// NOTE: jsdom 没有布局，scrollHeight / clientHeight 恒为 0；这里用可变的假高度模拟内容增长，滚动位置由用户滚动事件驱动
describe('GameView 滚动跟随', () => {
  const KP_FLOOR = { user_ids: [], names: [], question: '', kp_floor: true, asked_me: false, stop: '' }
  const kpMessage2 = { id: 10, role: 'assistant', kind: 'kp', status: 'done', content: '风停了。', floor: 2 }
  const askMessage2 = {
    id: 10,
    role: 'assistant',
    kind: 'ask',
    status: 'done',
    content: '接下来怎么办？',
    floor: 2,
    meta: { options: [], ask: { user_ids: [2], names: ['爱丽丝'] } },
  }
  const writerPending = { id: 10, role: 'assistant', kind: 'writer', status: 'pending', content: '', floor: 2, meta: {} }

  async function enterRoom() {
    const geo = { height: 2000, viewport: 500 }
    vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockImplementation(() => geo.height)
    vi.spyOn(Element.prototype, 'clientHeight', 'get').mockImplementation(() => geo.viewport)
    let top = 0
    vi.spyOn(Element.prototype, 'scrollTop', 'get').mockImplementation(() => top)
    vi.spyOn(Element.prototype, 'scrollTop', 'set').mockImplementation((v) => { top = Math.min(v, geo.height - geo.viewport) })
    const frames: FrameRequestCallback[] = []
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => frames.push(cb))
    const room = await setup({ spotlight: KP_FLOOR })
    const log = room.wrapper.find('[role="log"]').element as HTMLElement
    const userScroll = (top: number) => {
      log.scrollTop = top
      log.dispatchEvent(new Event('scroll'))
    }
    // NOTE: 先等界面更新，再放行动画帧，和浏览器里「帧回调在渲染之后」的次序一致
    const settle = async () => {
      await flushPromises()
      for (const cb of frames.splice(0)) cb(0)
    }
    return { ...room, geo, log, userScroll, settle }
  }

  test('首次进房的快照把页面放到最新消息处', async () => {
    const { wrapper, log } = await enterRoom()
    expect(log.scrollTop).toBe(1500)
    wrapper.unmount()
  })

  test('贴底后迟到的滚动通知和向下的布局偏移都不会中断跟随', async () => {
    const { wrapper, ws, geo, log, settle } = await enterRoom()
    ws.recv(4, 'message_new', { message: askMessage2 })
    geo.height += 600
    log.dispatchEvent(new Event('scroll'))
    await settle()
    expect(log.scrollTop).toBe(2100)

    ws.recv(5, 'spotlight', { ...SPOT_ME, question: askMessage2.content })
    geo.viewport -= 200
    log.scrollTop += 10
    log.dispatchEvent(new Event('scroll'))
    await settle()
    expect(log.scrollTop).toBe(2300)
    expect(wrapper.get('footer').text()).not.toContain('回到最新')
    wrapper.unmount()
  })

  test('正文排版和输入框改变高度时跟随，翻阅历史时不跟随', async () => {
    const observe = vi.fn()
    const disconnect = vi.fn()
    let resize!: () => void
    vi.stubGlobal('ResizeObserver', class {
      constructor(cb: () => void) { resize = cb }
      observe = observe
      disconnect = disconnect
    })
    const { wrapper, geo, log, userScroll, settle } = await enterRoom()
    expect(observe).toHaveBeenCalledWith(log)
    expect(observe).toHaveBeenCalledWith(log.firstElementChild)
    geo.height += 400
    resize()
    await settle()
    expect(log.scrollTop).toBe(1900)
    geo.viewport -= 150
    resize()
    await settle()
    expect(log.scrollTop).toBe(2050)
    userScroll(400)
    geo.height += 300
    resize()
    await settle()
    expect(log.scrollTop).toBe(400)
    wrapper.unmount()
    expect(disconnect).toHaveBeenCalled()
  })

  test('玩家向上翻阅时，点名问题卡出现不会把页面拉到底部', async () => {
    const { wrapper, ws, geo, log, userScroll, settle } = await enterRoom()
    userScroll(300)

    ws.recv(4, 'message_new', { message: askMessage2 })
    ws.recv(5, 'spotlight', { user_ids: [2], names: ['爱丽丝'], question: '接下来怎么办？', kp_floor: false, stop: '' })
    geo.height = 2400
    await settle()

    expect(wrapper.find('section[aria-label="KP 点名"]').exists()).toBe(true)
    expect(log.scrollTop).toBe(300)
    wrapper.unmount()
  })

  test('停在底部的玩家，点名问题卡在点名消息之后才出现，页面仍跟到卡片底部', async () => {
    const { wrapper, ws, geo, log, settle } = await enterRoom()

    ws.recv(4, 'message_new', { message: askMessage2 })
    await settle()
    ws.recv(5, 'spotlight', { user_ids: [2], names: ['爱丽丝'], question: '接下来怎么办？', kp_floor: false, stop: '' })
    geo.height = 2300
    await settle()

    expect(wrapper.find('section[aria-label="KP 点名"]').exists()).toBe(true)
    expect(log.scrollTop).toBe(1800)
    wrapper.unmount()
  })

  test('桌边新消息提示正在翻阅的玩家，但不拉回底部', async () => {
    const { wrapper, ws, geo, log, userScroll, settle } = await enterRoom()
    userScroll(300)
    ws.recv(4, 'ooc_message', tableMessage)
    geo.height = 2250
    await settle()
    expect(log.scrollTop).toBe(300)
    expect(wrapper.get('footer').text()).toContain('有新消息')
    await footerButton(wrapper, '有新消息').trigger('click')
    expect(log.scrollTop).toBe(1750)
    expect(wrapper.get('footer').text()).not.toContain('有新消息')
    wrapper.unmount()
  })

  test('玩家向上翻阅时，旁白流式生成不会拉回底部；回到底部后恢复跟随', async () => {
    const { wrapper, ws, geo, log, userScroll, settle } = await enterRoom()
    userScroll(300)

    ws.recv(4, 'message_new', { message: writerPending })
    ws.recv(0, 'writer_token', { message_id: 10, offset: 0, text: '门开了。' })
    geo.height = 2200
    await settle()
    expect(log.scrollTop).toBe(300)

    userScroll(1700)
    ws.recv(0, 'writer_token', { message_id: 10, offset: 4, text: '他走进去。' })
    geo.height = 2400
    await settle()
    expect(log.scrollTop).toBe(1900)
    wrapper.unmount()
  })

  test('向上翻阅时提示新消息，主动回到最新后恢复跟随', async () => {
    const { wrapper, ws, geo, log, userScroll, settle } = await enterRoom()
    userScroll(300)
    await settle()
    expect(wrapper.get('footer').text()).toContain('回到最新')
    ws.recv(4, 'message_new', { message: kpMessage2 })
    geo.height = 2300
    await settle()
    expect(log.scrollTop).toBe(300)
    await wrapper.findAll('footer button').find((b) => b.text() === '有新消息')!.trigger('click')
    expect(log.scrollTop).toBe(1800)
    expect(wrapper.get('footer').text()).not.toContain('有新消息')
    ws.recv(5, 'message_new', { message: { ...kpMessage2, id: 11 } })
    geo.height = 2500
    await settle()
    expect(log.scrollTop).toBe(2000)
    wrapper.unmount()
  })

  test('停在底部的玩家，新消息一次长高很多也继续跟随', async () => {
    const { wrapper, ws, geo, log, settle } = await enterRoom()

    ws.recv(4, 'message_new', { message: kpMessage2 })
    geo.height = 3000
    await settle()

    expect(log.scrollTop).toBe(2500)
    wrapper.unmount()
  })

  test('重连后重新拉取的快照不会把正在翻阅的玩家拉到底部', async () => {
    const { wrapper, ws, geo, log, userScroll, settle } = await enterRoom()
    userScroll(300)

    // NOTE: 序号出现缺口，控制器会丢弃游标、重连并重新拉一次快照
    ws.recv(9, 'message_new', { message: kpMessage2 })
    const ws2 = FakeWS.all[FakeWS.all.length - 1]
    expect(ws2).not.toBe(ws)
    ws2.recv(0, 'hello', { epoch: 'E1', seq: 9 })
    geo.height = 2400
    await settle()

    expect(log.scrollTop).toBe(300)
    wrapper.unmount()
  })
})
