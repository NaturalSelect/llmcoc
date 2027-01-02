<script setup lang="ts">
import { computed } from 'vue'
import { Eye, Trash2 } from '@lucide/vue'
import type { OnlineModule } from '@/api/adminTypesOnline'
import PageSizeSelect from '@/components/admin/shared/PageSizeSelect.vue'
import PagerHeader from '@/components/admin/shared/PagerHeader.vue'
import BaseButton from '@/components/base/BaseButton.vue'
import EmptyState from '@/components/base/EmptyState.vue'
import PaginationBar from '@/components/base/PaginationBar.vue'
import PaperCard from '@/components/base/PaperCard.vue'
import StampBadge from '@/components/base/StampBadge.vue'
import { formatTime, moduleMetaLine, statusLabel, statusTone } from './onlineModules'

const props = defineProps<{ items: OnlineModule[]; page: number; pageSize: number; total: number; totalPages: number; clearing?: boolean }>()
const emit = defineEmits<{
  goto: [page: number]
  refresh: []
  pageSize: [size: number]
  view: [id: number]
  delete: [module: OnlineModule]
  clear: []
}>()

// NOTE: PaginationBar 用 v-model:page 给出目标页码，这里原样交给上层的 goto（跳转可以跨多页），页码本身仍由上层的分页列表维护
const pageModel = computed({
  get: () => props.page,
  set: (target: number) => {
    if (target !== props.page) emit('goto', target)
  },
})

function byline(m: OnlineModule): string {
  return [m.author ? '作者 ' + m.author : '', moduleMetaLine(m.meta), formatTime(m.updated_at)].filter(Boolean).join(' · ')
}
</script>

<template>
  <PaperCard>
    <PagerHeader
      unit="个"
      bottom-nav
      :page="page"
      :total-pages="totalPages"
      :total="total"
      @refresh="emit('refresh')"
    >
      <template #before>
        <PageSizeSelect :model-value="pageSize" @update:model-value="emit('pageSize', $event)" />
      </template>
      <template #after>
        <BaseButton variant="danger" size="sm" :disabled="total === 0" :loading="clearing" @click="emit('clear')">
          <Trash2 v-if="!clearing" :size="16" :stroke-width="1.75" />
          清空所有线上模组
        </BaseButton>
      </template>
    </PagerHeader>

    <EmptyState v-if="items.length === 0">还没有下载过线上模组，到「浏览线上」里挑一个吧</EmptyState>
    <ul v-else class="space-y-2">
      <li v-for="m in items" :key="m.id" class="flex items-center gap-3 rounded-lg bg-surface-2 px-3 py-2">
        <div class="min-w-0 flex-1">
          <div class="flex flex-wrap items-center gap-2">
            <p class="truncate text-sm font-medium text-fg">{{ m.title }}</p>
            <StampBadge :tone="statusTone(m.status, m.scenario_id, m.stage)">{{ statusLabel(m.status, m.scenario_id, m.stage) }}</StampBadge>
            <span v-if="m.scenario_id != null" class="text-xs tabular-nums text-fg-subtle">模组 #{{ m.scenario_id }}</span>
          </div>
          <p class="mt-0.5 truncate text-xs tabular-nums text-fg-subtle">{{ byline(m) }}</p>
          <p v-if="m.error" class="mt-0.5 line-clamp-1 text-xs break-words text-danger">{{ m.error }}</p>
        </div>
        <div class="flex shrink-0 items-center gap-2">
          <BaseButton variant="ghost" size="sm" @click="emit('view', m.id)">
            <Eye :size="16" :stroke-width="1.75" />
            详情
          </BaseButton>
          <BaseButton variant="danger" size="sm" :disabled="clearing" @click="emit('delete', m)">
            <Trash2 :size="16" :stroke-width="1.75" />
            删除
          </BaseButton>
        </div>
      </li>
    </ul>
    <PaginationBar v-model:page="pageModel" :total-pages="totalPages" jump />
  </PaperCard>
</template>
