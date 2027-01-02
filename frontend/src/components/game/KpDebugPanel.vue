<script setup lang="ts">
import { RefreshCw } from '@lucide/vue'
import { computed, ref, watch } from 'vue'
import type { KpDebugSnapshot } from '@/api/adminTypesCore'
import { api } from '@/api/client'
import BaseButton from '@/components/base/BaseButton.vue'
import SectionHeading from '@/components/base/SectionHeading.vue'
import StampBadge from '@/components/base/StampBadge.vue'
import { roomBanner } from '@/game/banner'
import { gates, type Room } from '@/game/roomState'

const props = defineProps<{ room: Room }>()
const snapshot = ref<KpDebugSnapshot | null>(null)
const loading = ref(false)
const error = ref('')
const refresh = ref(0)
const live = computed(() => gates(props.room).live)
const notes = computed(() => snapshot.value?.kp_continuity)
const threads = computed(() => Object.entries(notes.value?.threads ?? {}))
const progress = computed(() => snapshot.value?.progression)
const flags = computed(() => enabledKeys(progress.value?.flags))
const clues = computed(() => enabledKeys(progress.value?.revealed))
const scenes = computed(() => Object.entries(progress.value?.visited ?? {}))

function enabledKeys(entries: Record<string, boolean> | null | undefined) {
  return Object.entries(entries ?? {})
    .filter(([, enabled]) => enabled)
    .map(([key]) => key)
}

// NOTE: 调试通知不补发，重新连上时即使没有新消息也要读一次。旧请求不能盖掉刚写入的计划。
watch(
  [live, () => props.room.kpDebugSeq, refresh],
  async ([connected], _, onCleanup) => {
    if (!connected) return
    let stale = false
    onCleanup(() => {
      stale = true
      loading.value = false
    })
    loading.value = true
    error.value = ''
    try {
      const data = await api<KpDebugSnapshot>('GET', `/api/admin/sessions/${props.room.sessionId}/kp-debug`)
      if (!stale) snapshot.value = data
    } catch (e) {
      if (!stale) error.value = e instanceof Error ? e.message : String(e)
    } finally {
      if (!stale) loading.value = false
    }
  },
  { immediate: true, flush: 'sync' },
)
</script>

<template>
  <section aria-label="KP 调试信息" class="space-y-4 text-sm leading-relaxed [overflow-wrap:anywhere]">
    <div>
      <div class="flex items-center justify-between gap-2">
        <StampBadge tone="warning">仅管理员可见 · 含剧透</StampBadge>
        <BaseButton size="sm" variant="ghost" :loading="loading" :disabled="!live" @click="refresh++">
          <RefreshCw v-if="!loading" :size="14" />刷新
        </BaseButton>
      </div>
      <p class="mt-1 text-xs text-fg-muted">
        房间 #{{ room.sessionId }}<span v-if="room.floor.running && room.floor.number"> · 第 {{ room.floor.number }} 周期</span>
        · {{ roomBanner(room).text }}
      </p>
    </div>
    <p v-if="error" role="alert" class="text-danger">调试信息加载失败：{{ error }}</p>
    <p v-else-if="!snapshot && loading" class="text-fg-muted">正在读取主持短笺…</p>
    <template v-else-if="snapshot">
      <section class="space-y-1.5 rounded-lg border border-accent/30 bg-accent/5 p-3">
        <SectionHeading>KP 暂定计划</SectionHeading>
        <div v-if="notes?.day_plan">
          <p class="text-xs font-medium text-fg-muted">日程 · {{ notes.day_plan.date || '日期未定' }}</p>
          <p class="whitespace-pre-wrap text-fg">{{ notes.day_plan.text }}</p>
        </div>
        <div v-if="notes?.plan">
          <p class="text-xs font-medium text-fg-muted">跨场安排</p>
          <p class="whitespace-pre-wrap text-fg">{{ notes.plan }}</p>
        </div>
        <p v-if="!notes?.day_plan && !notes?.plan" class="text-fg-muted">KP 尚未记录下一步安排。</p>
      </section>
      <dl v-if="snapshot.kp_hint || notes?.adventure || notes?.shift" class="space-y-3">
        <div v-if="snapshot.kp_hint">
          <dt class="text-xs font-medium text-fg-muted">当前场景</dt>
          <dd class="whitespace-pre-wrap">{{ snapshot.kp_hint }}</dd>
        </div>
        <div v-if="notes?.adventure">
          <dt class="text-xs font-medium text-fg-muted">全局目标与冲突</dt>
          <dd class="whitespace-pre-wrap">{{ notes.adventure }}</dd>
        </div>
        <div v-if="notes?.shift">
          <dt class="text-xs font-medium text-fg-muted">局势变化</dt>
          <dd class="whitespace-pre-wrap">{{ notes.shift }}</dd>
        </div>
      </dl>
      <section class="space-y-2 border-t border-line pt-3">
        <SectionHeading :count="threads.length">未了事项</SectionHeading>
        <dl v-if="threads.length" class="space-y-2">
          <div v-for="[name, text] in threads" :key="name" class="rounded-lg bg-surface-2 p-2.5">
            <dt class="font-medium text-accent">{{ name }}</dt>
            <dd class="whitespace-pre-wrap text-fg-muted">{{ text }}</dd>
          </div>
        </dl>
        <p v-else class="text-fg-muted">暂无未了事项记录。</p>
      </section>
      <section class="space-y-2 border-t border-line pt-3">
        <SectionHeading>模组进度</SectionHeading>
        <p v-if="!flags.length && !clues.length && !scenes.length" class="text-fg-muted">暂无模组进度记录。</p>
        <div v-if="flags.length" class="flex flex-wrap items-center gap-1.5">
          <span class="text-xs text-fg-muted">已触发标记</span>
          <StampBadge v-for="flag in flags" :key="flag" tone="moss">{{ flag }}</StampBadge>
        </div>
        <div v-if="clues.length" class="flex flex-wrap items-center gap-1.5">
          <span class="text-xs text-fg-muted">已揭示线索</span>
          <StampBadge v-for="clue in clues" :key="clue" tone="ledger">{{ clue }}</StampBadge>
        </div>
        <div v-if="scenes.length" class="space-y-1">
          <p class="text-xs text-fg-muted">已进入场景</p>
          <div v-for="[id, reason] in scenes" :key="id">
            <StampBadge>{{ id }}</StampBadge>
            <p v-if="reason" class="mt-1 whitespace-pre-wrap text-xs text-warning">变通理由：{{ reason }}</p>
          </div>
        </div>
      </section>
    </template>
  </section>
</template>
