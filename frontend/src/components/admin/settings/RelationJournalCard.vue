<script setup lang="ts">
import { Save } from '@lucide/vue'
import type { RelationJournalLimits } from '@/api/adminTypesContent'
import BaseButton from '@/components/base/BaseButton.vue'
import BaseInput from '@/components/base/BaseInput.vue'
import PaperCard from '@/components/base/PaperCard.vue'
import SectionHeading from '@/components/base/SectionHeading.vue'
import { JOURNAL_TEXT_FIELDS } from './settingsLogic'

const limits = defineModel<RelationJournalLimits>({ required: true })
defineEmits<{ save: [] }>()
</script>

<template>
  <PaperCard>
    <SectionHeading>关系历史与 NPC 日记</SectionHeading>
    <p class="mt-1 text-sm text-fg-muted">
      每段关系的共同经历和私人日记分别计数。结团追加后超过阈值时，保留最近的原文，把更早的条目合并进摘要。
    </p>
    <div class="mt-4 grid max-w-xl grid-cols-2 gap-3 text-sm text-fg">
      <label class="space-y-1.5">
        <span>压缩阈值（条）</span>
        <BaseInput id="journal-entry-limit" v-model.number="limits.entry_limit" type="number" min="1" step="1" />
      </label>
      <label class="space-y-1.5">
        <span>保留最近原文（条）</span>
        <BaseInput id="journal-keep-recent" v-model.number="limits.keep_recent" type="number" min="1" step="1" :max="limits.entry_limit" />
      </label>
    </div>
    <div class="mt-5 grid max-w-xl grid-cols-[minmax(0,1.5fr)_repeat(2,minmax(0,1fr))] items-center gap-3 text-sm text-fg">
      <span class="text-fg-muted">文字类型</span>
      <span class="text-fg-muted">目标字数</span>
      <span class="text-fg-muted">接收上限</span>
      <template v-for="field in JOURNAL_TEXT_FIELDS" :key="field.key">
        <span>{{ field.label }}</span>
        <BaseInput
          v-model.number="limits[field.key].target"
          :aria-label="field.label + '目标字数'"
          type="number"
          min="1"
          step="1"
          :max="limits[field.key].max"
        />
        <BaseInput
          v-model.number="limits[field.key].max"
          :aria-label="field.label + '接收上限'"
          type="number"
          min="1"
          step="1"
        />
      </template>
    </div>
    <p class="mt-3 text-sm text-fg-muted">
      目标字数用于提示 Director。超过接收上限的内容不写入，摘要过长则保留原文。保存后从下次压缩或结团起生效。
    </p>
    <div class="mt-3 flex justify-end">
      <BaseButton size="sm" @click="$emit('save')">
        <Save :size="16" :stroke-width="1.75" />
        保存关系历史设置
      </BaseButton>
    </div>
  </PaperCard>
</template>
