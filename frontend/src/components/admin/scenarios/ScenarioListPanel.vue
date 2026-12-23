<script setup lang="ts">
import { Eye, Pencil, ScrollText, Trash2 } from '@lucide/vue'
import type { AdminScenario } from '@/api/adminTypesContent'
import { splitTags } from '@/components/scenario/scenarioFormat'
import BaseButton from '@/components/base/BaseButton.vue'
import EmptyState from '@/components/base/EmptyState.vue'
import PaperCard from '@/components/base/PaperCard.vue'
import StampBadge from '@/components/base/StampBadge.vue'
import PageSizeSelect from '@/components/admin/shared/PageSizeSelect.vue'
import PagerHeader from '@/components/admin/shared/PagerHeader.vue'
import { scenarioMeta } from './scenarioMeta'

defineProps<{ items: AdminScenario[]; page: number; pageSize: number; total: number; totalPages: number }>()
const emit = defineEmits<{
  prev: []
  next: []
  refresh: []
  clear: []
  pageSize: [size: number]
  view: [scenario: AdminScenario]
  edit: [scenario: AdminScenario]
  log: [scenario: AdminScenario]
  delete: [id: number]
}>()
</script>

<template>
  <PaperCard>
    <PagerHeader
      title="已有模组"
      unit="个"
      :page="page"
      :total-pages="totalPages"
      :total="total"
      @prev="emit('prev')"
      @next="emit('next')"
      @refresh="emit('refresh')"
    >
      <template #before>
        <PageSizeSelect :model-value="pageSize" @update:model-value="emit('pageSize', $event)" />
      </template>
      <template #after>
        <BaseButton variant="danger" size="sm" @click="emit('clear')">清空所有模组</BaseButton>
      </template>
    </PagerHeader>

    <EmptyState v-if="items.length === 0">暂无模组</EmptyState>
    <ul v-else class="space-y-2">
      <li v-for="s in items" :key="s.id" class="flex flex-col gap-3 rounded-lg bg-surface-2 px-3 py-2 md:flex-row md:items-center">
        <div class="min-w-0 flex-1">
          <div class="flex flex-wrap items-center gap-2">
            <p class="truncate text-sm text-fg">{{ s.name }}</p>
            <StampBadge v-for="tag in splitTags(s.tags)" :key="tag">{{ tag }}</StampBadge>
          </div>
          <p class="mt-0.5 text-xs tabular-nums text-fg-subtle">{{ scenarioMeta(s) }}</p>
        </div>
        <div class="flex shrink-0 flex-wrap items-center gap-2">
          <BaseButton variant="ghost" size="sm" @click="emit('view', s)">
            <Eye :size="16" :stroke-width="1.75" />
            查看
          </BaseButton>
          <BaseButton variant="ghost" size="sm" @click="emit('edit', s)">
            <Pencil :size="16" :stroke-width="1.75" />
            编辑
          </BaseButton>
          <BaseButton variant="ghost" size="sm" @click="emit('log', s)">
            <ScrollText :size="16" :stroke-width="1.75" />
            LLM记录
          </BaseButton>
          <BaseButton variant="danger" size="sm" @click="emit('delete', s.id)">
            <Trash2 :size="16" :stroke-width="1.75" />
            删除
          </BaseButton>
        </div>
      </li>
    </ul>
  </PaperCard>
</template>
