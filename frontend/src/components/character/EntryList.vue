<script setup lang="ts">
import { Trash2 } from '@lucide/vue'
import BaseButton from '@/components/base/BaseButton.vue'
import { parseTimePoint } from '@/game/roomState'
import type { Entry } from './characterLogic'

defineProps<{ entries: Entry[]; busy?: boolean }>()
const emit = defineEmits<{ remove: [entry: Entry] }>()
</script>

<template>
  <ul v-if="entries.length" class="space-y-2">
    <li v-for="(e, idx) in entries" :key="e.key || idx" class="rounded-lg bg-surface-2 px-3 py-2 wrap-anywhere">
      <div class="flex items-start justify-between gap-3">
        <div class="min-w-0">
          <p class="text-sm font-medium text-fg">{{ e.title }}</p>
          <p v-for="(line, i) in e.lines" :key="i" class="text-xs leading-relaxed whitespace-pre-wrap text-fg-muted">{{ line }}</p>
        </div>
        <BaseButton variant="danger" size="sm" class="shrink-0" :disabled="busy" :aria-label="`删除 ${e.title}`" @click="emit('remove', e)">
          <Trash2 :size="16" :stroke-width="1.75" />
          删除
        </BaseButton>
      </div>
      <details v-if="e.journal" class="mt-2 border-t border-line pt-1">
        <summary
          class="cursor-pointer rounded-md py-1 text-sm font-medium text-accent focus-visible:outline focus-visible:outline-accent"
          :aria-label="`与${e.title}的共同经历`"
        >
          共同经历
        </summary>
        <div v-if="e.journal.summary" class="my-2 rounded-md bg-surface px-3 py-2">
          <h3 class="mb-1 text-xs font-medium text-fg-subtle">旧事摘要</h3>
          <p class="text-sm leading-relaxed whitespace-pre-wrap text-fg-muted">{{ e.journal.summary }}</p>
        </div>
        <template v-if="e.journal.entries.length">
          <h3 class="mt-2 text-xs font-medium text-fg-subtle">近期原文</h3>
          <ol class="divide-y divide-line">
            <li v-for="entry in e.journal.entries" :key="entry.session_id" class="py-2">
              <p v-if="entry.game_time" class="mb-1 text-xs tabular-nums text-fg-muted">
                剧中时间：<time :datetime="entry.game_time">{{ parseTimePoint(entry.game_time)?.label }}</time>
              </p>
              <p class="text-sm leading-relaxed whitespace-pre-wrap text-fg">{{ entry.text }}</p>
            </li>
          </ol>
        </template>
      </details>
    </li>
  </ul>
  <p v-else class="text-xs text-fg-subtle">—</p>
</template>
