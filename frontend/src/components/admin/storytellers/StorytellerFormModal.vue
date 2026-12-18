<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import type { Storyteller, StorytellerForm } from '@/api/adminTypesContent'
import { api } from '@/api/client'
import { errMsg } from '@/components/admin/shared/errMsg'
import BaseButton from '@/components/base/BaseButton.vue'
import BaseInput from '@/components/base/BaseInput.vue'
import BaseModal from '@/components/base/BaseModal.vue'
import BaseTextarea from '@/components/base/BaseTextarea.vue'
import StampBadge from '@/components/base/StampBadge.vue'
import { useUiStore } from '@/stores/ui'

const props = defineProps<{ open: boolean; editing: Storyteller | null }>()
const emit = defineEmits<{ close: []; saved: [] }>()
const ui = useUiStore()

const TEXT_FIELDS = [
  { key: 'name', label: '名称', max: 40, rows: 1, visibility: '公开', placeholder: '例如：炉边慢谈' },
  {
    key: 'description',
    label: '公开简介',
    max: 200,
    rows: 3,
    visibility: '公开',
    placeholder: '用一两句话告诉房主，Erica 会怎样主持这一桌。',
  },
  {
    key: 'personality',
    label: '性格设定',
    max: 2000,
    rows: 8,
    visibility: '私有',
    placeholder: 'Erica 有什么脾气和习惯？玩家大成功或倒霉时，她会说什么？',
  },
  {
    key: 'pacing',
    label: '主持节奏',
    max: 1000,
    rows: 5,
    visibility: '私有',
    placeholder: '有多种合法安排时，Erica 更喜欢怎样接下一拍？例如脱险后留时间让调查员商量。',
  },
] as const

function emptyForm(): StorytellerForm {
  return { name: '', description: '', personality: '', pacing: '', nsfw: false, is_active: true }
}

// NOTE: 按码点计数，与服务端一致。
function charCount(s: string): number {
  return [...s.trim()].length
}

const form = reactive(emptyForm())
const saving = ref(false)

watch(
  () => props.open,
  (open) => {
    if (open) Object.assign(form, props.editing ? toPayload(props.editing) : emptyForm())
  },
  { immediate: true },
)

function toPayload(f: StorytellerForm): StorytellerForm {
  return {
    name: f.name.trim(),
    description: f.description.trim(),
    personality: f.personality.trim(),
    pacing: f.pacing.trim(),
    nsfw: f.nsfw,
    is_active: f.is_active,
  }
}

function validate(payload: StorytellerForm): string | null {
  for (const f of TEXT_FIELDS) {
    const text = payload[f.key]
    if (!text) return `${f.label}不能为空`
    if (charCount(text) > f.max) return `${f.label}不能超过 ${f.max} 个字符`
  }
  return null
}

async function save() {
  if (saving.value) return
  const target = props.editing
  const payload = toPayload(form)
  const problem = validate(payload)
  if (problem) {
    ui.toast(problem, 'error')
    return
  }
  saving.value = true
  try {
    if (target) {
      await api('PUT', '/api/admin/storytellers/' + target.id, payload)
      ui.toast('主持预设已更新')
    } else {
      await api('POST', '/api/admin/storytellers', payload)
      ui.toast('主持预设已创建')
    }
    emit('saved')
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <BaseModal :open="open" :title="editing ? '编辑主持预设' : '新建主持预设'" max-width="max-w-2xl" @close="emit('close')">
    <form class="space-y-4" @submit.prevent="save">
      <p class="text-xs leading-relaxed text-fg-subtle">
        房主只看到公开内容。私有设定会发给主持模型，请勿填写敏感信息。修改只影响新房间。
      </p>

      <div v-for="f in TEXT_FIELDS" :key="f.key">
        <div class="mb-1.5 flex items-center justify-between gap-2">
          <label :for="'storyteller-' + f.key" class="flex items-center gap-2 text-sm text-fg-muted">
            {{ f.label }} *
            <StampBadge :tone="f.visibility === '公开' ? 'moss' : 'warning'">{{ f.visibility }}</StampBadge>
          </label>
          <span
            class="text-xs tabular-nums"
            :class="charCount(form[f.key]) > f.max ? 'text-danger' : 'text-fg-subtle'"
            :data-count="f.key"
          >
            {{ charCount(form[f.key]) }}/{{ f.max }}
          </span>
        </div>
        <BaseInput v-if="f.rows === 1" :id="'storyteller-' + f.key" v-model="form[f.key]" :placeholder="f.placeholder" />
        <BaseTextarea v-else :id="'storyteller-' + f.key" v-model="form[f.key]" :rows="f.rows" :placeholder="f.placeholder" />
      </div>

      <div class="space-y-3">
        <label class="flex cursor-pointer items-start gap-2 text-sm text-fg-muted">
          <input id="storyteller-nsfw" v-model="form.nsfw" type="checkbox" class="mt-0.5 accent-accent" />
          仅限 NSFW 房间
        </label>
        <label class="flex cursor-pointer items-start gap-2 text-sm text-fg-muted">
          <input id="storyteller-active" v-model="form.is_active" type="checkbox" class="mt-0.5 accent-accent" />
          <span>
            启用
            <span class="block text-xs text-fg-subtle">取消勾选后，房主不能再选择此预设。</span>
          </span>
        </label>
      </div>

      <div class="flex justify-end gap-2 pt-1">
        <BaseButton variant="ghost" @click="emit('close')">取消</BaseButton>
        <BaseButton type="submit" :loading="saving">保存</BaseButton>
      </div>
    </form>
  </BaseModal>
</template>
