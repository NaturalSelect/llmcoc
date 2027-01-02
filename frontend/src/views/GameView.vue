<script setup lang="ts">
import { ArrowDown, Hourglass } from '@lucide/vue'
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, postForm } from '@/api/client'
import { classifierApi } from '@/api/classifierApi'
import { companionApi } from '@/api/companionApi'
import { getToken } from '@/api/token'
import type { CharacterCardFull } from '@/api/characterTypes'
import type { ClassifierLog } from '@/api/classifierTypes'
import type { CharacterCard, Session, SessionPlayer } from '@/api/types'
import BaseButton from '@/components/base/BaseButton.vue'
import BaseModal from '@/components/base/BaseModal.vue'
import StampBadge from '@/components/base/StampBadge.vue'
import CharacterDetailModal from '@/components/character/CharacterDetailModal.vue'
import ActionComposer from '@/components/game/ActionComposer.vue'
import AskCard from '@/components/game/AskCard.vue'
import ClassifierOrphanRow from '@/components/game/ClassifierOrphanRow.vue'
import ClockTracker from '@/components/game/ClockTracker.vue'
import DebriefModal from '@/components/game/DebriefModal.vue'
import EncounterTracker from '@/components/game/EncounterTracker.vue'
import GameHeader from '@/components/game/GameHeader.vue'
import GameHud from '@/components/game/GameHud.vue'
import GameSidebar from '@/components/game/GameSidebar.vue'
import HandbookPanel from '@/components/game/HandbookPanel.vue'
import ImagePreview from '@/components/game/ImagePreview.vue'
import InvestigatorListModal from '@/components/game/InvestigatorListModal.vue'
import KpDebugPanel from '@/components/game/KpDebugPanel.vue'
import MessageItem from '@/components/game/MessageItem.vue'
import SpeechBubble from '@/components/game/SpeechBubble.vue'
import StatusDock from '@/components/game/StatusDock.vue'
import AddCompanionModal from '@/components/session/AddCompanionModal.vue'
import JoinSessionModal from '@/components/session/JoinSessionModal.vue'
import { askAnchor, askView, beginSend, createAskDraft, failSend, resetAskDraft, resetDraftForFloor } from '@/game/ask'
import { showWaiting } from '@/game/banner'
import { emptyPlacement, placeClassifierLogs } from '@/game/classifierPlacement'
import { startHistoryMerge } from '@/game/classifier'
import { canAddCompanion, canRemoveCompanion } from '@/game/companion'
import { emptyHandbook, normalizeHandbook } from '@/game/handbookTypes'
import type { HandbookData } from '@/game/handbookTypes'
import { diffHud, endSessionMessage, isInSession, myCard, NO_FLASH, ownCardAccess, playerCardAccess } from '@/game/hud'
import type { HudFlash, HudSnapshot } from '@/game/hud'
import { currentGameTime, isSilentHandoff, msgKind, writerText } from '@/game/messages'
import { buildReplayMarkdown } from '@/game/replayExport'
import { createRoomController } from '@/game/roomController'
import type { Frame, RoomMessage } from '@/game/roomState'
import { buildTimeline } from '@/game/timeline'
import { formatTurnTitle, loadTurnSoundPref, playTurnChime, saveTurnSoundPref } from '@/game/turnAlert'
import { loadHideDarkClocksPref, saveHideDarkClocksPref } from '@/game/darkClockPref'
import { useAuthStore } from '@/stores/auth'
import { useCharactersStore } from '@/stores/characters'
import { useUiStore } from '@/stores/ui'

const FLASH_MS = 700
const SCROLL_THRESHOLD = 120

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const chars = useCharactersStore()
const ui = useUiStore()

const draft = reactive(createAskDraft())
const composeMode = ref<'ooc' | 'character'>('ooc')
const oocDraft = ref('')
const oocSending = ref(false)
const chatBox = ref<HTMLElement | null>(null)
const chatContent = ref<HTMLElement | null>(null)
const composer = ref<InstanceType<typeof ActionComposer> | null>(null)
const investigatorsOpen = ref(false)
const joinOpen = ref(false)
const companionOpen = ref(false)
const companionBusy = ref(false)
const handbookOpen = ref(false)
const kpDebugOpen = ref(false)
const debriefOpen = ref(false)
const novelMode = ref(false)
const handbook = ref<HandbookData>(emptyHandbook())
const hideDarkClocks = ref(loadHideDarkClocksPref())
// NOTE: 暗钟只有管理员的手册里才有；普通玩家拿到的列表本来就不含暗钟，所以数量只对管理员计。
const darkClockCount = computed(() => (auth.isAdmin ? handbook.value.clocks.filter((c) => !c.visible).length : 0))
const shownHandbook = computed<HandbookData>(() =>
  hideDarkClocks.value ? { ...handbook.value, clocks: handbook.value.clocks.filter((c) => c.visible) } : handbook.value,
)
const handbookLoading = ref(false)
const pinOpen = ref(false)
const pinTitle = ref('')
const pinContent = ref('')
const pinSource = ref('')
const pinSaving = ref(false)
const soundEnabled = ref(loadTurnSoundPref())
const previewSrc = ref('')
// NOTE: 点开的人物卡，由 CharacterDetailModal 展示；游戏页的 CharacterCard 类型只列了部分字段，弹窗要求完整卡类型（字段全为可选）
const viewCard = ref<CharacterCardFull | null>(null)
const busy = reactive({ leaving: false, ending: false, reviving: false })
const hudFlash = ref<HudFlash>(NO_FLASH)
const originalTitle = typeof document !== 'undefined' ? document.title : ''

let hudLast: HudSnapshot | null = null
let flashTimer: ReturnType<typeof setTimeout> | null = null
let scrollQueued = false
let lastScrollTop = 0
const stickToBottom = ref(true)
const hasNewMessages = ref(false)
let chatResize: ResizeObserver | undefined
let initialScrollPending = true
// NOTE: 分类器历史只认最近一次请求；失败的提示每个房间只弹一次，重连每次都会重试，不能每次都打扰
let classifierLoadGen = 0
let classifierWarned = false

function onChatScroll() {
  const el = chatBox.value
  if (!el) return
  // NOTE: 贴底产生的滚动事件可能晚于下一条消息，只有实际向上翻才中断跟随。
  const movedUp = el.scrollTop < lastScrollTop
  lastScrollTop = el.scrollTop
  if (el.scrollHeight - el.scrollTop - el.clientHeight < SCROLL_THRESHOLD) {
    stickToBottom.value = true
    hasNewMessages.value = false
  } else if (movedUp) {
    stickToBottom.value = false
  }
}

// NOTE: 翻阅历史时只在首次定位、自己提交或主动跳转时回到底部。
function scrollChat(force = false) {
  const el = chatBox.value
  if (!el || (!force && !stickToBottom.value)) return
  el.scrollTop = el.scrollHeight
  lastScrollTop = el.scrollTop
  stickToBottom.value = true
  hasNewMessages.value = false
}

function queueScroll() {
  if (scrollQueued) return
  scrollQueued = true
  requestAnimationFrame(() => {
    scrollQueued = false
    scrollChat()
  })
}

function onFrame(frame: Frame) {
  if (frame.type === 'message_new' || frame.type === 'message_update' || frame.type === 'writer_token' || frame.type === 'writer_reset' || frame.type === 'illustration') queueScroll()
}

function authLost() {
  if (!auth.isLoggedIn) return
  const redirect = route.fullPath
  auth.logout()
  chars.reset()
  void router.replace({ name: 'login', query: { redirect } })
}

const controller = createRoomController({
  api,
  postForm,
  token: getToken,
  user: () => (auth.user ? { id: auth.user.id, role: auth.user.role } : null),
  toast: ui.toast,
  confirm: ui.confirm,
  onAuthLost: authLost,
  onRoomGone: () => void router.replace({ name: 'sessions' }),
  onFrame,
  onSnapshot: () =>
    void nextTick(() => {
      // NOTE: 重连会重新拉快照，只有进房后的第一份才强制定位到底部，之后遵循玩家当前的滚动位置
      scrollChat(initialScrollPending)
      initialScrollPending = false
    }),
  onSynced: () => void loadClassifierLogs(),
})
// NOTE: 控制器是 markRaw 的普通对象，模板不会自动解包它的属性，所以把两个 ref 取出来放在顶层
const { room, session } = controller

const user = computed(() => (auth.user ? { id: auth.user.id, role: auth.user.role } : null))
const card = computed(() => myCard(session.value, auth.user?.id))
const gameTime = computed(() => currentGameTime(room.value))
const waiting = computed(() => showWaiting(room.value))
const asking = computed(() => askView(room.value, draft))
const canDraft = computed(() => room.value?.status === 'playing' && room.value.floor.running && card.value && card.value.wound_state !== 'dead')
const canComposeCharacter = computed(() => Boolean(canDraft.value || asking.value === 'card'))
const askAt = computed(() => askAnchor(room.value))
const canJoin = computed(() => session.value?.status === 'lobby' && !isInSession(session.value, auth.user?.id))
// NOTE: 房主或管理员才能增删 AI 陪玩（后端同样校验）；lobby、有无 AI、是否满员由 game/companion.ts 判断
const canManageCompanion = computed(() => Boolean(session.value && (session.value.created_by === auth.user?.id || auth.isAdmin)))
const companionAddable = computed(() => canAddCompanion(session.value, canManageCompanion.value))
const companionRemovable = computed(() => canRemoveCompanion(session.value, canManageCompanion.value))

async function enter(id: number) {
  resetAskDraft(draft)
  composeMode.value = 'ooc'
  oocDraft.value = ''
  oocSending.value = false
  hudLast = null
  hudFlash.value = NO_FLASH
  stickToBottom.value = true
  hasNewMessages.value = false
  initialScrollPending = true
  classifierWarned = false
  kpDebugOpen.value = false
  await controller.enter(id)
  // NOTE: 进房失败（房间不存在或无权限）时 enter 已经弹过提示，回到大厅
  if (!room.value) void router.replace({ name: 'sessions' })
}

// HP/SAN 下降时闪一次高亮
watch(
  () => [session.value?.id, card.value] as const,
  ([sid, c]) => {
    const r = diffHud(hudLast, sid, c)
    hudLast = r.next
    if (!r.flash.hp && !r.flash.san) return
    hudFlash.value = r.flash
    if (flashTimer) clearTimeout(flashTimer)
    flashTimer = setTimeout(() => (hudFlash.value = NO_FLASH), FLASH_MS)
  },
)

// NOTE: 重连时也可能直接从快照进入 KP 回合，收不到单独的 floor_start。
watch(
  () => room.value?.floor.running,
  (running) => {
    if (running) resetDraftForFloor(draft)
  },
  { flush: 'sync' },
)

// NOTE: 主动发送时立即定位到回执。确认或失败后不再打断翻阅历史的玩家。
watch(asking, (view) => {
  if (view) void nextTick(() => scrollChat(view === 'sending'))
})

const canPostOoc = computed(() =>
  Boolean(session.value && (isInSession(session.value, auth.user?.id) || session.value.created_by === auth.user?.id || auth.isAdmin)),
)

// NOTE: 管理员专用：进房、重连和快照应用之后拉一次历史并入 room.classifierLogs。classifier_log 是不补发的临时帧，
// 快照和断线期间到达的都会丢（包括「输入成为玩家行动」时改写 floor 的那一次），靠这次拉取补回；不轮询
// 请求期间已经被实时事件更新过的记录以实时事件为准（startHistoryMerge）
async function loadClassifierLogs() {
  const r = room.value
  const sid = r?.sessionId
  if (!auth.isAdmin || !r || !sid) return
  const gen = ++classifierLoadGen
  const apply = startHistoryMerge(r.classifierLogs)
  try {
    const history = await classifierApi.list(sid)
    if (gen !== classifierLoadGen || room.value !== r) return
    apply(history)
  } catch (e) {
    if (gen !== classifierLoadGen || room.value !== r) return
    console.warn('加载分类器记录失败', e)
    if (!classifierWarned) {
      classifierWarned = true
      ui.toast(`分类器记录加载失败：${errMsg(e)}`, 'error')
    }
  }
}

watch(
  () => room.value?.status,
  (status, previous) => {
    if (status === 'ended' && previous === 'playing') {
      void auth.loadMe().catch(() => ui.toast('结算后刷新账户余额失败，请刷新页面', 'error'))
    }
  },
)

let handbookLoadGen = 0
async function loadHandbook() {
  const sid = session.value?.id
  if (!sid) return
  const gen = ++handbookLoadGen
  handbookLoading.value = true
  try {
    const res = await api<unknown>('GET', `/api/sessions/${sid}/handbook`)
    if (gen !== handbookLoadGen || sid !== session.value?.id) return
    handbook.value = normalizeHandbook(res)
  } catch {
    // NOTE: 后台同步失败时不打扰玩家阅读，保留上一次有效手册数据
  } finally {
    if (gen === handbookLoadGen) handbookLoading.value = false
  }
}

watch(
  () => [session.value?.id, session.value?.status] as const,
  ([sid, status], prev) => {
    if (!sid) {
      handbook.value = emptyHandbook()
      return
    }
    if (prev && prev[0] !== sid) handbook.value = emptyHandbook()
    if (status === 'playing' || status === 'ended') void loadHandbook()
  },
)

watch(
  () => (room.value ? room.value.handbookSeq + room.value.encounterSeq : 0),
  (seq, prev) => {
    if (seq > 0 && seq !== prev) void loadHandbook()
  },
)

watch(handbookOpen, (open) => {
  if (open) void loadHandbook()
})

function openPinClue(msg: RoomMessage) {
  const raw = msgKind(msg) === 'writer' && room.value ? writerText(room.value, msg) : msg.content || ''
  const plain = raw
    .replace(/!\[[^\]]*\]\([^)]*\)/g, '')
    .replace(/[*_`>#]/g, '')
    .replace(/\s+/g, ' ')
    .trim()
  if (!plain) return
  pinTitle.value = plain.slice(0, 24) + (plain.length > 24 ? '…' : '')
  pinContent.value = plain.slice(0, 400)
  pinSource.value = msgKind(msg) === 'writer' ? '叙事摘录' : 'KP 旁白'
  pinOpen.value = true
}

async function savePinnedClue() {
  if (!session.value || pinSaving.value) return
  const title = pinTitle.value.trim()
  const content = pinContent.value.trim()
  if (!title || !content) return
  pinSaving.value = true
  try {
    await api('POST', `/api/sessions/${session.value.id}/clues`, {
      title,
      content,
      source: pinSource.value.trim(),
    })
    pinOpen.value = false
    ui.toast('已收入线索板')
    void loadHandbook()
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    pinSaving.value = false
  }
}

function toggleSound() {
  soundEnabled.value = !soundEnabled.value
  saveTurnSoundPref(soundEnabled.value)
}

function toggleDarkClocks() {
  hideDarkClocks.value = !hideDarkClocks.value
  saveHideDarkClocksPref(hideDarkClocks.value)
}

watch(
  () => [Boolean(room.value?.spotlight.askedMe && room.value?.status === 'playing'), (session.value?.name as string) || ''] as const,
  ([myTurn, sessionName], prev) => {
    if (typeof document !== 'undefined') {
      const base = sessionName ? `${sessionName} · LLM-COC` : originalTitle
      document.title = formatTurnTitle(base, myTurn)
    }
    const wasMyTurn = prev ? prev[0] : false
    if (myTurn && !wasMyTurn && soundEnabled.value) {
      playTurnChime()
    }
  },
)

watch(
  () => route.params.id,
  (id, old) => {
    if (id && id !== old && route.name === 'game') void enter(Number(id))
  },
)

onMounted(() => {
  if (chatBox.value && chatContent.value && typeof ResizeObserver !== 'undefined') {
    chatResize = new ResizeObserver(queueScroll)
    chatResize.observe(chatBox.value)
    chatResize.observe(chatContent.value)
  }
  void enter(Number(route.params.id))
  if (!Object.keys(auth.shopCosts).length) void auth.loadShopCosts()
})

onBeforeUnmount(() => {
  chatResize?.disconnect()
  controller.leave()
  if (flashTimer) clearTimeout(flashTimer)
  if (typeof document !== 'undefined' && originalTitle) document.title = originalTitle
})

function errMsg(e: unknown): string {
  return e instanceof Error ? e.message : String(e)
}

async function selectComposeMode(mode: 'ooc' | 'character') {
  composeMode.value = mode
  if (mode === 'ooc') novelMode.value = false
  await nextTick()
  composer.value?.focus()
}

async function insertCharacterText(text: string) {
  composeMode.value = 'character'
  await nextTick()
  await composer.value?.insert(text)
}

async function sendOoc(text: string) {
  const current = room.value
  if (!current || composeMode.value !== 'ooc' || novelMode.value || !canPostOoc.value || oocSending.value) return
  oocSending.value = true
  const sent = await controller.sendOoc(text)
  if (room.value !== current) return
  oocSending.value = false
  if (!sent) return
  oocDraft.value = ''
  await nextTick()
  if (room.value === current && !novelMode.value) scrollChat(true)
}

let sendGeneration = 0
async function submit(text: string) {
  if (!beginSend(draft)) return
  const generation = ++sendGeneration
  const sent = await controller.sendChat(text)
  if (generation !== sendGeneration || draft.send !== 'sending') return
  if (sent) {
    resetAskDraft(draft)
  } else {
    failSend(draft)
  }
}

async function leaveSession(s: Session) {
  if (!(await ui.confirm('确认退出该房间？', { danger: true, confirmText: '退出' }))) return
  busy.leaving = true
  try {
    const r = await api<{ message?: string }>('POST', '/api/sessions/' + s.id + '/leave')
    ui.toast(r.message || '已退出房间')
    await router.replace({ name: 'sessions' })
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    busy.leaving = false
  }
}

async function startSession(s: Session) {
  try {
    await api('POST', '/api/sessions/' + s.id + '/start')
    ui.toast('游戏已开始！')
  } catch (e) {
    ui.toast(errMsg(e), 'error')
    return
  }
  // NOTE: 状态变化经 WebSocket 的 session 事件送达，不需要手工刷新；开场需要房主主动触发一次 KP
  await controller.openScene()
}

async function endSession(s: Session) {
  const cost = Number(auth.shopCosts.end_session_cost ?? 200)
  if (!(await ui.confirm(endSessionMessage(s.players?.length || 0, cost), { confirmText: '结束游戏' }))) return
  busy.ending = true
  try {
    const r = await api<{ message?: string }>('POST', '/api/sessions/' + s.id + '/end')
    ui.toast(r.message || '游戏已结束，角色成长已结算。')
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    busy.ending = false
  }
}

async function reviveSession(s: Session) {
  if (!(await ui.confirm(`确认复活房间「${(s.name as string) || s.id}」？`, { confirmText: '复活' }))) return
  busy.reviving = true
  try {
    const r = await api<{ message?: string }>('POST', '/api/sessions/' + s.id + '/revive')
    ui.toast(r.message || '房间已复活')
    await controller.refreshSession()
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    busy.reviving = false
  }
}

function openCard(access: ReturnType<typeof ownCardAccess>) {
  if (access.ok) viewCard.value = access.card as CharacterCardFull
  else ui.toast(access.error, 'error')
}

const visibleMessages = computed(() => {
  const msgs = room.value?.messages ?? []
  return novelMode.value ? msgs.filter((m) => msgKind(m) !== 'event') : msgs
})

const timeline = computed(() => buildTimeline(visibleMessages.value, novelMode.value ? [] : room.value?.ooc ?? []))

// NOTE: 分类器结果只给管理员，小说阅读模式下和骰点事件一样隐藏；非管理员这里恒为空，模板里没有任何分类器内容
const classifierPlacement = computed(() => {
  const r = room.value
  return auth.isAdmin && r && !novelMode.value ? placeClassifierLogs(r.messages, r.classifierLogs) : emptyPlacement()
})
// NOTE: 没有点名消息可挂的问题卡放在消息流末尾、紧跟最后一条消息，所以挂在最后一条消息后面的孤儿行要排在它之后
const tailAsk = computed(() => asking.value !== '' && askAt.value === null)
const lastMessageId = computed(() => visibleMessages.value[visibleMessages.value.length - 1]?.id ?? null)

watch([lastMessageId, novelMode], ([id, novel], [prev, wasNovel]) => {
  if (novel !== wasNovel) queueScroll()
  else if (!stickToBottom.value && id && prev && id > prev) hasNewMessages.value = true
})

watch(() => room.value?.ooc, (lines, previous) => {
  if (novelMode.value || !lines?.length || lines.length <= (previous?.length ?? 0)) return
  if (!stickToBottom.value) hasNewMessages.value = true
  else queueScroll()
})

function orphansAfter(id: number): ClassifierLog[] | undefined {
  return tailAsk.value && id === lastMessageId.value ? undefined : classifierPlacement.value.after.get(id)
}

const tailOrphans = computed(() =>
  tailAsk.value && lastMessageId.value !== null ? (classifierPlacement.value.after.get(lastMessageId.value) ?? []) : [],
)

function exportReplay() {
  if (!session.value || !room.value) return
  const md = buildReplayMarkdown(session.value, room.value.messages, {
    includeEvents: !novelMode.value,
    writerTextOf: (m) => writerText(room.value!, m),
  })
  const baseName = ((session.value.name as string) || `session-${session.value.id}`).replace(/[\\/:*?"<>|]+/g, '_')
  const fileName = `${baseName}${novelMode.value ? '-小说版' : '-战报'}.md`
  const blob = new Blob([md], { type: 'text/markdown;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = fileName
  link.click()
  URL.revokeObjectURL(url)
  ui.toast(novelMode.value ? '已导出小说版 Markdown 战报' : '已导出 Markdown 战报')
}

function onAction(action: 'investigators' | 'myCard' | 'join' | 'leave' | 'start' | 'end' | 'revive' | 'debrief') {
  const s = session.value
  if (!s) return
  if (action === 'investigators') investigatorsOpen.value = true
  else if (action === 'join') joinOpen.value = true
  else if (action === 'myCard') openCard(ownCardAccess(s, user.value))
  else if (action === 'leave') void leaveSession(s)
  else if (action === 'start') void startSession(s)
  else if (action === 'end') void endSession(s)
  else if (action === 'debrief') debriefOpen.value = true
  else void reviveSession(s)
}

function onSelectPlayer(p: SessionPlayer) {
  openCard(playerCardAccess(p, user.value))
}

function openJoinFromList() {
  investigatorsOpen.value = false
  joinOpen.value = true
}

function openCompanionPicker() {
  investigatorsOpen.value = false
  companionOpen.value = true
}

async function removeCompanion() {
  const s = session.value
  if (!s || companionBusy.value) return
  if (!(await ui.confirm('确认移除房间里的 AI 陪玩？它占用的人物卡会回到卡池。', { danger: true, confirmText: '移除' }))) return
  companionBusy.value = true
  try {
    await companionApi.remove(s.id)
    ui.toast('已移除 AI 陪玩')
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    companionBusy.value = false
  }
  // NOTE: 不论成败都重新拉一次房间：失败多半是别的页面已经改过名单，刷新后按钮状态才对得上
  await controller.refreshSession()
}

defineExpose({ viewCard })
</script>

<template>
  <div class="flex min-h-0 flex-1 overflow-hidden">
    <div class="mx-auto flex min-h-0 w-full max-w-7xl" :class="novelMode ? 'bg-bg' : 'bg-bg/80'">
      <section class="flex min-h-0 min-w-0 flex-1 flex-col">
        <GameHeader
          v-if="session"
          :session="session"
          :user="user"
          :busy="busy"
          :sound-enabled="soundEnabled"
          :novel-mode="novelMode"
          @action="onAction"
          @toggle-sound="toggleSound"
          @open-handbook="handbookOpen = true"
          @open-kp-debug="kpDebugOpen = true"
          @toggle-novel="novelMode = !novelMode"
          @export-replay="exportReplay"
        />
        <GameHud v-if="card" class="lg:hidden" :card="card" :flash="hudFlash" :time="gameTime" />
        <ClockTracker :clocks="shownHandbook.clocks" :dark-count="darkClockCount" :dark-hidden="hideDarkClocks" @toggle-dark="toggleDarkClocks" />
        <EncounterTracker :combat="handbook.combat" :chase="handbook.chase" />

        <div ref="chatBox" class="min-h-0 flex-1 overflow-y-auto overscroll-contain" role="log" aria-label="房间消息" aria-live="off" @scroll.passive="onChatScroll" @load.capture="queueScroll">
          <div ref="chatContent" class="mx-auto max-w-3xl px-3 py-4 sm:px-5 sm:py-6" :class="novelMode ? 'space-y-6' : 'space-y-4'">
            <template v-if="room">
              <ClassifierOrphanRow v-for="log in classifierPlacement.leading" :key="log.id" :log="log" />
              <template v-for="entry in timeline" :key="entry.key">
                <SpeechBubble
                  v-if="entry.source === 'ooc'"
                  :speaker="entry.message.username || '玩家'"
                  :content="entry.message.content"
                  :created-at="entry.message.created_at"
                  :mine="entry.message.user_id === room.userId"
                  table-talk
                />
                <template v-else>
                  <MessageItem
                    v-if="!isSilentHandoff(entry.message)"
                    :msg="entry.message"
                    :room="room"
                    :players="session?.players"
                    :novel-mode="novelMode"
                    :can-pin-clue="canPostOoc"
                    :classifier-logs="classifierPlacement.byMessage.get(entry.message.id)"
                    @preview="previewSrc = $event"
                    @pin-clue="openPinClue"
                  />
                  <AskCard
                    v-if="entry.message.id === askAt"
                    :room="room"
                    :draft="draft"
                    :card="card"
                    @insert="insertCharacterText"
                    @select-character="composeMode = 'character'"
                    @focus="selectComposeMode('character')"
                    @submit="submit"
                  />
                  <ClassifierOrphanRow v-for="log in orphansAfter(entry.message.id)" :key="log.id" :log="log" />
                </template>
              </template>
              <template v-if="tailAsk">
                <AskCard
                  :room="room"
                  :draft="draft"
                  :card="card"
                  show-question
                  @insert="insertCharacterText"
                  @select-character="composeMode = 'character'"
                  @focus="selectComposeMode('character')"
                  @submit="submit"
                />
                <ClassifierOrphanRow v-for="log in tailOrphans" :key="log.id" :log="log" />
              </template>

              <div v-if="waiting" class="mx-auto flex w-fit flex-wrap items-center justify-center gap-x-3 gap-y-1 py-1">
                <p class="flex items-center gap-2 text-sm text-fg-muted">
                  <Hourglass :size="16" :stroke-width="1.75" class="shrink-0" />
                  等待其他调查员提交行动…
                </p>
                <div v-if="room.waiting.submittedNames.length" class="flex flex-wrap items-center gap-1.5">
                  <span class="shrink-0 text-xs text-fg-subtle">已提交：</span>
                  <StampBadge v-for="n in room.waiting.submittedNames" :key="n" tone="moss">{{ n }}</StampBadge>
                </div>
                <div v-if="room.waiting.pendingNames.length" class="flex flex-wrap items-center gap-1.5">
                  <span class="shrink-0 text-xs text-fg-subtle">待提交：</span>
                  <StampBadge v-for="n in room.waiting.pendingNames" :key="n" tone="faint">{{ n }}</StampBadge>
                </div>
              </div>
            </template>
          </div>
        </div>

        <footer v-if="room" class="shrink-0 border-t border-line bg-surface/95 pb-[env(safe-area-inset-bottom)]">
          <div class="relative mx-auto w-full max-w-3xl px-3 sm:px-5">
            <button
              v-if="!stickToBottom"
              type="button"
              class="absolute right-3 bottom-full z-10 mb-3 inline-flex items-center gap-1.5 rounded-full border border-line-strong bg-surface-2 px-3 py-2 text-sm shadow-panel transition hover:bg-surface-3 focus-visible:outline-accent sm:right-5"
              :class="hasNewMessages ? 'text-accent' : 'text-fg'"
              @click="scrollChat(true)"
            >
              <ArrowDown :size="16" aria-hidden="true" />
              {{ hasNewMessages ? '有新消息' : '回到最新' }}
            </button>
            <StatusDock :room="room" @continue="controller.hostContinue()" @stop="controller.hostStop()" />
            <ActionComposer
              v-if="canPostOoc || canComposeCharacter"
              ref="composer"
              v-model:ooc-draft="oocDraft"
              :room="room"
              :draft="draft"
              :card="card"
              :mode="composeMode"
              :can-post-ooc="canPostOoc"
              :can-compose-character="canComposeCharacter"
              :ooc-sending="oocSending"
              :novel-mode="novelMode"
              @select-mode="selectComposeMode"
              @send-ooc="sendOoc"
              @submit="submit"
            />
          </div>
        </footer>
      </section>

      <GameSidebar
        class="hidden w-80 shrink-0 flex-col overflow-hidden border-l border-line bg-surface lg:flex"
        :session="session"
        :room="room"
        :card="card"
        :flash="hudFlash"
        :time="gameTime"
        :user-id="auth.user?.id"
        :handbook="shownHandbook"
        :handbook-loading="handbookLoading"
        :can-add-companion="companionAddable"
        :can-remove-companion="companionRemovable"
        :companion-busy="companionBusy"
        @select="onSelectPlayer"
        @refresh-handbook="loadHandbook()"
        @add-companion="companionOpen = true"
        @remove-companion="removeCompanion"
      />
    </div>

    <InvestigatorListModal
      :open="investigatorsOpen"
      :session="session"
      :room="room"
      :user-id="auth.user?.id"
      :can-join="canJoin"
      :can-add-companion="companionAddable"
      :can-remove-companion="companionRemovable"
      :companion-busy="companionBusy"
      @close="investigatorsOpen = false"
      @select="onSelectPlayer"
      @join="openJoinFromList"
      @add-companion="openCompanionPicker"
      @remove-companion="removeCompanion"
    />
    <BaseModal v-if="auth.isAdmin && room" :open="kpDebugOpen" title="KP 调试" max-width="max-w-md" @close="kpDebugOpen = false">
      <KpDebugPanel :room="room" />
    </BaseModal>
    <BaseModal :open="handbookOpen" title="调查手册" max-width="max-w-md" @close="handbookOpen = false">
      <div class="-mx-5 -mb-5 flex h-96 flex-col">
        <HandbookPanel
          :session="session"
          :data="shownHandbook"
          :loading="handbookLoading"
          :user-id="auth.user?.id"
          :can-edit="canPostOoc"
          @refresh="loadHandbook()"
        />
      </div>
    </BaseModal>
    <BaseModal :open="pinOpen" title="收入线索板" max-width="max-w-md" @close="pinOpen = false">
      <form class="space-y-3" @submit.prevent="savePinnedClue">
        <div class="space-y-1">
          <label class="block text-xs text-fg-muted" for="pin-clue-title">线索标题</label>
          <input
            id="pin-clue-title"
            v-model="pinTitle"
            type="text"
            maxlength="100"
            class="w-full rounded-lg border border-line bg-surface-2 px-3 py-2 text-sm text-fg focus:border-accent focus:outline-none"
          />
        </div>
        <div class="space-y-1">
          <label class="block text-xs text-fg-muted" for="pin-clue-source">来源（选填）</label>
          <input
            id="pin-clue-source"
            v-model="pinSource"
            type="text"
            maxlength="100"
            class="w-full rounded-lg border border-line bg-surface-2 px-3 py-2 text-sm text-fg focus:border-accent focus:outline-none"
          />
        </div>
        <div class="space-y-1">
          <label class="block text-xs text-fg-muted" for="pin-clue-content">线索内容</label>
          <input
            id="pin-clue-content"
            v-model="pinContent"
            type="text"
            maxlength="1000"
            class="w-full rounded-lg border border-line bg-surface-2 px-3 py-2 text-sm text-fg focus:border-accent focus:outline-none"
          />
        </div>
        <div class="flex justify-end gap-2 pt-1">
          <BaseButton variant="ghost" size="sm" @click="pinOpen = false">取消</BaseButton>
          <BaseButton type="submit" size="sm" :loading="pinSaving" :disabled="!pinTitle.trim() || !pinContent.trim()">保存线索</BaseButton>
        </div>
      </form>
    </BaseModal>
    <DebriefModal :open="debriefOpen" :session-id="session?.id ?? null" @close="debriefOpen = false" />
    <JoinSessionModal :open="joinOpen" :session="session" @close="joinOpen = false" @joined="controller.refreshSession()" />
    <AddCompanionModal :open="companionOpen" :session="session" @close="companionOpen = false" @changed="controller.refreshSession()" />
    <ImagePreview :src="previewSrc" @close="previewSrc = ''" />
    <CharacterDetailModal :open="viewCard !== null" :card="viewCard" @close="viewCard = null" @portrait="controller.refreshSession()" />
  </div>
</template>
