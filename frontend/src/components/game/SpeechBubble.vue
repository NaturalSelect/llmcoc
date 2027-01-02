<script setup lang="ts">
import { computed } from 'vue'
import { fmtTime } from '@/utils/format'

const props = defineProps<{
  speaker: string
  content?: string
  createdAt?: string
  portrait?: string
  mine?: boolean
  tableTalk?: boolean
  novelMode?: boolean
}>()
const outgoing = computed(() => props.mine && !props.novelMode)
</script>

<template>
  <div
    class="flex items-start gap-2 [overflow-wrap:anywhere] sm:gap-3"
    :class="[novelMode ? '' : 'w-fit max-w-[92%] sm:max-w-[85%]', { 'ml-auto flex-row-reverse': outgoing }]"
  >
    <span
      v-if="!novelMode"
      class="grid size-8 shrink-0 place-items-center overflow-hidden rounded-full text-sm font-semibold ring-1 ring-line-strong sm:size-10"
      :class="mine ? 'bg-surface-3 text-san' : 'bg-info/15 text-info'"
      aria-hidden="true"
    >
      <img v-if="portrait" :src="portrait" alt="" loading="lazy" class="size-full object-cover object-top" />
      <template v-else>{{ [...speaker][0] }}</template>
    </span>
    <div class="min-w-0">
      <div class="mb-1 flex flex-wrap items-baseline gap-x-2 text-xs tabular-nums text-fg-subtle" :class="{ 'flex-row-reverse': outgoing }">
        <span class="text-sm font-medium text-fg-muted">{{ speaker }}</span>
        <span v-if="tableTalk">玩家 · 桌边</span>
        <span>{{ fmtTime(createdAt) }}</span>
        <slot />
      </div>
      <p
        class="w-fit max-w-full leading-relaxed whitespace-pre-wrap text-fg"
        :class="[
          tableTalk ? 'font-sans' : 'font-prose',
          novelMode ? 'text-prose' : ['rounded-2xl px-3.5 py-2.5 shadow-panel', mine ? 'ml-auto rounded-tr-md bg-surface-3 ring-1 ring-san/30' : 'rounded-tl-md bg-surface-2'],
        ]"
      >{{ content }}</p>
    </div>
  </div>
</template>
