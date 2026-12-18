<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { Pencil } from '@lucide/vue'
import type { Storyteller } from '@/api/adminTypesContent'
import PagerHeader from '@/components/admin/shared/PagerHeader.vue'
import { usePagedList } from '@/components/admin/shared/pagedList'
import { useToastRun } from '@/components/admin/shared/useToastRun'
import StorytellerFormModal from '@/components/admin/storytellers/StorytellerFormModal.vue'
import BaseButton from '@/components/base/BaseButton.vue'
import EmptyState from '@/components/base/EmptyState.vue'
import PaperCard from '@/components/base/PaperCard.vue'
import StampBadge from '@/components/base/StampBadge.vue'

const run = useToastRun()
const list = usePagedList<Storyteller>('/api/admin/storytellers')

const modalOpen = ref(false)
const editing = ref<Storyteller | null>(null)

onMounted(() => run(() => list.load()))

function openCreate() {
  editing.value = null
  modalOpen.value = true
}

function openEdit(s: Storyteller) {
  editing.value = s
  modalOpen.value = true
}

async function onSaved() {
  modalOpen.value = false
  await run(() => list.load(list.page.value))
}
</script>

<template>
  <div class="space-y-5">
    <PaperCard>
      <PagerHeader
        title="Story Teller · Erica"
        unit="项"
        :page="list.page.value"
        :total-pages="list.totalPages.value"
        :total="list.total.value"
        @prev="run(list.prev)"
        @next="run(list.next)"
        @refresh="run(() => list.load(list.page.value))"
      >
        <template #before>
          <BaseButton size="sm" @click="openCreate">+ 新建预设</BaseButton>
        </template>
      </PagerHeader>

      <div class="mb-4 space-y-1 text-sm leading-relaxed text-fg-muted">
        <p>房主根据名称和简介选择 Erica 的性格与主持节奏。私有提示词不展示给玩家，也不改变 Writer 的文风。</p>
        <p>编辑和停用只影响新房间。原版「冷面吐槽」始终可选，不在此列表中。</p>
      </div>

      <EmptyState v-if="list.items.value.length === 0">暂无可编辑的主持预设</EmptyState>
      <ul v-else class="space-y-2">
        <li
          v-for="s in list.items.value"
          :key="s.id"
          class="flex items-center justify-between gap-3 rounded-lg bg-surface-2 px-3 py-2"
        >
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-center gap-2">
              <span class="truncate text-sm font-medium text-fg">{{ s.name }}</span>
              <StampBadge v-if="s.nsfw" tone="danger">仅限 NSFW</StampBadge>
              <StampBadge :tone="s.is_active ? 'moss' : 'faint'">{{ s.is_active ? '启用' : '已停用' }}</StampBadge>
            </div>
            <p class="mt-0.5 line-clamp-2 text-xs text-fg-subtle">{{ s.description }}</p>
          </div>
          <div class="flex shrink-0 items-center gap-2">
            <BaseButton variant="ghost" size="sm" @click="openEdit(s)">
              <Pencil :size="16" :stroke-width="1.75" />
              编辑
            </BaseButton>
          </div>
        </li>
      </ul>
    </PaperCard>

    <StorytellerFormModal :open="modalOpen" :editing="editing" @close="modalOpen = false" @saved="onSaved" />
  </div>
</template>
