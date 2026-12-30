<script setup lang="ts">
import { ArrowLeft, Award, BookMarked, BookOpen, Bug, Download, Ellipsis, IdCard, LogOut, MessageCircle, Play, RotateCcw, Square, UserPlus, Users, Volume2, VolumeX } from '@lucide/vue'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import type { Session } from '@/api/types'
import BaseButton from '@/components/base/BaseButton.vue'
import { startBlockedReason } from '@/game/companion'
import { isInSession, statusLabel } from '@/game/hud'

type Action = 'investigators' | 'myCard' | 'join' | 'leave' | 'start' | 'end' | 'revive' | 'debrief'

const props = defineProps<{
  session: Session
  user: { id: number; role: string } | null
  busy: { leaving: boolean; ending: boolean; reviving: boolean }
  soundEnabled?: boolean
  oocUnread?: number
  novelMode?: boolean
}>()
const emit = defineEmits<{
  action: [action: Action]
  toggleSound: []
  openOoc: []
  openHandbook: []
  openKpDebug: []
  toggleNovel: []
  exportReplay: []
}>()

const menuOpen = ref(false)
const menuRoot = ref<HTMLElement | null>(null)

const isCreator = computed(() => props.session.created_by === props.user?.id)
const isAdmin = computed(() => props.user?.role === 'admin')
const canDebug = computed(() => isAdmin.value && props.session.status !== 'lobby')
const scenarioName = computed(() => (props.session.scenario as { name?: string } | undefined)?.name || '')

const actions = computed(() => {
  const s = props.session
  const list: Array<{ key: Action; label: string; tone: 'ghost' | 'green' | 'red'; disabled?: boolean; title?: string }> = [
    { key: 'investigators', label: '调查员', tone: 'ghost' },
    { key: 'myCard', label: '我的角色', tone: 'ghost' },
  ]
  if (s.status === 'lobby' && !isInSession(s, props.user?.id)) list.push({ key: 'join', label: '带人物卡加入', tone: 'green' })
  if (s.status === 'lobby' && isInSession(s, props.user?.id)) list.push({ key: 'leave', label: '退出', tone: 'red', disabled: props.busy.leaving })
  if (s.status === 'lobby' && isCreator.value) {
    // NOTE: 没有人或只剩 AI 陪玩时不能开始（后端同样返回 400），把原因放进 title，按钮置灰后玩家才知道缺什么
    const reason = startBlockedReason(s.players)
    list.push({ key: 'start', label: '开始', tone: 'green', disabled: reason !== '', title: reason || undefined })
  }
  if (s.status === 'playing' && (isCreator.value || isAdmin.value)) list.push({ key: 'end', label: '结束', tone: 'red', disabled: props.busy.ending })
  if (s.status === 'ended') list.push({ key: 'debrief', label: '复盘与真相', tone: 'ghost' })
  if (s.status === 'ended' && isAdmin.value) list.push({ key: 'revive', label: '复活', tone: 'green', disabled: props.busy.reviving })
  return list
})

// NOTE: 危险和成功操作用淡色底的 BaseButton 变体，不用实心色块；只有主操作才实心
const variantOf = { ghost: 'ghost', green: 'success', red: 'danger' } as const
const menuToneClass = { ghost: 'text-fg', green: 'text-success', red: 'text-danger' }
const iconOf = { investigators: Users, myCard: IdCard, join: UserPlus, leave: LogOut, start: Play, end: Square, revive: RotateCcw, debrief: Award }

function run(action: Action) {
  menuOpen.value = false
  emit('action', action)
}

function onDocClick(e: MouseEvent) {
  if (menuRoot.value && !menuRoot.value.contains(e.target as Node)) menuOpen.value = false
}
function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape') menuOpen.value = false
}

watch(menuOpen, (open) => {
  if (open) {
    document.addEventListener('click', onDocClick)
    document.addEventListener('keydown', onKey)
  } else {
    document.removeEventListener('click', onDocClick)
    document.removeEventListener('keydown', onKey)
  }
})
onBeforeUnmount(() => {
  document.removeEventListener('click', onDocClick)
  document.removeEventListener('keydown', onKey)
})
</script>

<template>
  <header class="z-10 flex h-15 shrink-0 items-center gap-1 border-b border-line bg-surface px-2 sm:gap-2 sm:px-4">
    <RouterLink
      to="/sessions"
      class="grid size-9 shrink-0 place-items-center rounded-full text-fg-muted transition hover:bg-surface-2 hover:text-fg focus-visible:outline-accent"
      aria-label="返回房间列表"
    >
      <ArrowLeft :size="20" />
    </RouterLink>
    <span class="lantern hidden w-11 lg:inline-block" aria-hidden="true" />
    <div class="min-w-0 flex-1">
      <h1 class="truncate font-prose text-base font-bold text-fg sm:text-lg" :title="session.name">{{ session.name }}</h1>
      <p class="flex items-center gap-1.5 text-xs text-fg-muted">
        <span class="size-1.5 shrink-0 rounded-full" :class="session.status === 'playing' ? 'bg-success' : session.status === 'lobby' ? 'bg-accent' : 'bg-fg-subtle'" />
        <span class="shrink-0">{{ statusLabel(session.status) }}</span>
        <span class="shrink-0">· {{ session.players?.length ?? 0 }} 人</span>
        <span v-if="scenarioName" class="hidden truncate sm:inline">· {{ scenarioName }}</span>
      </p>
    </div>

    <button
      v-if="canDebug"
      type="button"
      class="hidden size-9 shrink-0 items-center justify-center rounded-full text-fg-muted transition hover:bg-surface-2 hover:text-fg md:inline-flex lg:hidden"
      aria-label="打开 KP 调试"
      title="KP 调试"
      @click="emit('openKpDebug')"
    >
      <Bug :size="16" :stroke-width="1.75" />
    </button>

    <button
      type="button"
      class="inline-flex size-9 shrink-0 items-center justify-center rounded-full text-fg-muted transition hover:bg-surface-2 hover:text-fg lg:hidden"
      aria-label="打开调查手册"
      title="调查手册"
      @click="emit('openHandbook')"
    >
      <BookMarked :size="16" :stroke-width="1.75" />
    </button>

    <button
      type="button"
      class="relative inline-flex size-9 shrink-0 items-center justify-center rounded-full text-fg-muted transition hover:bg-surface-2 hover:text-fg lg:hidden"
      aria-label="打开桌边讨论"
      title="桌边讨论"
      @click="emit('openOoc')"
    >
      <MessageCircle :size="16" :stroke-width="1.75" />
      <span
        v-if="(oocUnread ?? 0) > 0"
        class="absolute -right-0.5 -top-0.5 h-2 w-2 rounded-full bg-accent"
        aria-hidden="true"
      />
    </button>

    <button
      type="button"
      class="inline-flex size-9 shrink-0 items-center justify-center rounded-full transition hover:bg-surface-2 hover:text-fg"
      :class="novelMode ? 'bg-accent/15 text-accent' : 'text-fg-subtle'"
      :aria-pressed="Boolean(novelMode)"
      aria-label="小说阅读模式"
      :title="novelMode ? '小说模式已开启（隐藏骰点与事件，点击还原）' : '切换到小说阅读模式（隐藏骰点与事件）'"
      @click="emit('toggleNovel')"
    >
      <BookOpen :size="16" :stroke-width="1.75" />
    </button>

    <button
      type="button"
      class="hidden size-9 shrink-0 items-center justify-center rounded-full text-fg-muted transition hover:bg-surface-2 hover:text-fg sm:inline-flex"
      aria-label="导出 Markdown 战报"
      title="导出 Markdown 战报"
      @click="emit('exportReplay')"
    >
      <Download :size="16" :stroke-width="1.75" />
    </button>

    <button
      type="button"
      class="hidden size-9 shrink-0 items-center justify-center rounded-full text-fg-muted transition hover:bg-surface-2 hover:text-fg sm:inline-flex"
      :aria-pressed="soundEnabled !== false"
      aria-label="回合提示音开关"
      :title="soundEnabled !== false ? '已开启点名提示音（点击静音）' : '已静音点名提示音（点击开启）'"
      @click="emit('toggleSound')"
    >
      <Volume2 v-if="soundEnabled !== false" :size="16" :stroke-width="1.75" class="text-accent" />
      <VolumeX v-else :size="16" :stroke-width="1.75" />
    </button>

    <div class="hidden shrink-0 items-center gap-2 md:flex">
      <BaseButton
        v-for="a in actions"
        :key="a.key"
        size="sm"
        :variant="variantOf[a.tone]"
        :disabled="a.disabled"
        :title="a.title"
        @click="run(a.key)"
      >
        <component :is="iconOf[a.key]" :size="16" :stroke-width="1.75" />
        {{ a.label }}
      </BaseButton>
    </div>

    <div ref="menuRoot" class="relative shrink-0 md:hidden">
      <BaseButton
        variant="ghost"
        size="sm"
        :aria-expanded="menuOpen"
        aria-controls="game-header-menu"
        aria-label="更多操作"
        @click="menuOpen = !menuOpen"
      >
        <Ellipsis :size="16" :stroke-width="1.75" />
      </BaseButton>
      <div
        v-if="menuOpen"
        id="game-header-menu"
        role="menu"
        class="absolute right-0 top-full z-50 mt-2 max-h-[65dvh] min-w-44 overflow-auto rounded-xl border border-line bg-surface-2 p-1 shadow-panel"
      >
        <button
          type="button"
          role="menuitem"
          class="flex w-full items-center gap-2 rounded-lg px-3 py-2 text-sm text-fg hover:bg-surface-3 sm:hidden"
          @click="menuOpen = false; emit('toggleSound')"
        >
          <Volume2 v-if="soundEnabled !== false" :size="16" /><VolumeX v-else :size="16" />
          {{ soundEnabled !== false ? '关闭提示音' : '开启提示音' }}
        </button>
        <button
          type="button"
          role="menuitem"
          class="flex w-full items-center gap-2 rounded-lg px-3 py-2 text-sm text-fg hover:bg-surface-3 sm:hidden"
          @click="menuOpen = false; emit('exportReplay')"
        >
          <Download :size="16" />导出战报
        </button>
        <button
          v-if="canDebug"
          type="button"
          role="menuitem"
          class="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-sm text-fg hover:bg-surface-3"
          @click="menuOpen = false; emit('openKpDebug')"
        >
          <Bug :size="16" :stroke-width="1.75" />KP 调试
        </button>
        <button
          v-for="a in actions"
          :key="a.key"
          type="button"
          role="menuitem"
          class="flex w-full items-center gap-2 rounded-lg px-3 py-2 text-left text-sm transition hover:bg-surface-3 disabled:cursor-not-allowed disabled:opacity-50"
          :class="menuToneClass[a.tone]"
          :disabled="a.disabled"
          :title="a.title"
          @click="run(a.key)"
        >
          <component :is="iconOf[a.key]" :size="16" :stroke-width="1.75" class="shrink-0" />
          <!-- NOTE: 手机上没有悬停提示，置灰的原因直接写在菜单项里 -->
          <span class="min-w-0">
            <span class="block">{{ a.label }}</span>
            <span v-if="a.disabled && a.title" class="block max-w-48 text-xs text-fg-subtle">{{ a.title }}</span>
          </span>
        </button>
      </div>
    </div>
  </header>
</template>
