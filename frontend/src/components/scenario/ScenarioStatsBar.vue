<script setup lang="ts">
import { computed } from 'vue'
import type { ScenarioContentView } from '@/api/sessionTypes'
import { listLength, startTimeLabel } from './scenarioFormat'

const props = defineProps<{ content: ScenarioContentView; sourceBacked?: boolean }>()

const stats = computed(() => {
  const start = { label: '开局时间', value: startTimeLabel(props.content.game_start_time) }
  // NOTE: 原文模组没有预编译的清单，空数组不能解读成没有线索或角色。
  if (props.sourceBacked) return props.content.game_start_time ? [start] : []
  return [
    start,
    { label: '场景数', value: listLength(props.content.scenes) },
    { label: 'NPC 数', value: listLength(props.content.npcs) },
    { label: '线索数', value: listLength(props.content.clues) },
  ]
})
</script>

<template>
  <dl v-if="stats.length" class="mb-6 grid gap-2" :class="sourceBacked ? 'grid-cols-1' : 'grid-cols-2 sm:grid-cols-4'">
    <div v-for="s in stats" :key="s.label" class="rounded-lg bg-surface-2 px-3 py-2.5 text-center">
      <dt class="mb-0.5 text-xs text-fg-subtle">{{ s.label }}</dt>
      <dd class="text-sm font-semibold tabular-nums text-fg">{{ s.value }}</dd>
    </div>
  </dl>
</template>
