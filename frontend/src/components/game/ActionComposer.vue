<script setup lang="ts">
import { Backpack, BookOpen, Quote, Send, WandSparkles } from '@lucide/vue'
import { computed, nextTick, ref } from 'vue'
import type { CharacterCard } from '@/api/types'
import BaseButton from '@/components/base/BaseButton.vue'
import type { AskDraft } from '@/game/ask'
import {
  askCharCount,
  askLockNote,
  CHAT_MAX_CHARS,
  cancelEdit,
  draftAnswer,
  insertDialogueQuotes,
  quickCharacterItems,
  quickCharacterSkills,
  quickCharacterSpells,
} from '@/game/ask'
import { gates, type Room } from '@/game/roomState'

const props = defineProps<{ room: Room; draft: AskDraft; card: CharacterCard | null }>()
const emit = defineEmits<{ submit: [text: string] }>()
const input = ref<HTMLTextAreaElement | null>(null)
const quickTab = ref<'' | 'skills' | 'spells' | 'items'>('')
const access = computed(() => gates(props.room))
const locked = computed(() => !access.value.live)
const drafting = computed(() => props.room.floor.running)
const answer = computed(() => draftAnswer(props.room, props.draft))
const count = computed(() => askCharCount(answer.value))
const canSend = computed(() => access.value.canSpeak && !!answer.value && count.value <= CHAT_MAX_CHARS)
const quickSkills = computed(() => quickCharacterSkills(props.card))
const quickSpells = computed(() => quickCharacterSpells(props.card))
const quickItems = computed(() => quickCharacterItems(props.card))

function submit() {
  if (canSend.value) emit('submit', answer.value)
}

function onEnter(event: KeyboardEvent) {
  // NOTE: 部分输入法确认候选词时已结束 composition，但按键码仍为 229。
  if (event.isComposing || event.keyCode === 229 || event.shiftKey) return
  event.preventDefault()
  if (!event.repeat) submit()
}

function focus(caret = props.draft.input.length) {
  input.value?.focus()
  input.value?.setSelectionRange(caret, caret)
}

function toggleQuick(tab: 'skills' | 'spells' | 'items') {
  quickTab.value = quickTab.value === tab ? '' : tab
}

async function quotes() {
  const el = input.value
  if (!el || locked.value) return
  const r = insertDialogueQuotes(props.draft.input, el.selectionStart, el.selectionEnd)
  props.draft.input = r.value
  await nextTick()
  focus(r.caret)
}

async function insert(text: string) {
  if (locked.value) return
  const cur = props.draft.input.trim()
  props.draft.input = cur ? `${cur}\n${text}` : text
  quickTab.value = ''
  await nextTick()
  focus()
}

defineExpose({ focus, insert })
</script>

<template>
  <form class="space-y-1.5 pb-2 sm:pb-3" aria-label="回复 KP" @submit.prevent="submit">
    <p v-if="locked && !drafting" class="text-xs text-warning">{{ askLockNote(room) }}</p>
    <div v-if="quickTab" class="flex max-h-[min(8rem,20dvh)] flex-wrap gap-1.5 overflow-y-auto py-1">
      <template v-if="quickTab === 'skills'">
        <BaseButton v-for="sk in quickSkills" :key="sk.name" size="sm" variant="ghost" :disabled="locked" @click="insert(`我尝试运用「${sk.name}」`)">
          {{ sk.name }} <span class="tabular-nums text-fg-subtle">{{ sk.value }}</span>
        </BaseButton>
      </template>
      <template v-else-if="quickTab === 'spells'">
        <BaseButton v-for="sp in quickSpells" :key="sp" size="sm" variant="ghost" :disabled="locked" @click="insert(`我尝试施放「${sp}」`)">{{ sp }}</BaseButton>
      </template>
      <template v-else>
        <BaseButton v-for="it in quickItems" :key="it.name + ':' + it.desc" size="sm" variant="ghost" :disabled="locked" :title="it.desc || undefined" @click="insert(`我取出「${it.name}」`)">
          <span class="truncate">{{ it.name }}</span>
          <span v-if="it.count > 1" class="tabular-nums text-fg-subtle">x{{ it.count }}</span>
        </BaseButton>
      </template>
    </div>
    <div class="flex items-end gap-2 rounded-2xl border border-line-strong bg-bg/60 p-1.5 pl-3.5 transition focus-within:border-accent focus-within:ring-2 focus-within:ring-accent/15">
      <textarea
        ref="input"
        v-model="draft.input"
        rows="1"
        aria-label="行动或台词"
        :disabled="locked"
        :placeholder="drafting ? '可以先写草稿，轮到你再发送…' : draft.pick.length ? '还可以补充行动或台词…' : '说句话，或做个动作…'"
        class="field-sizing-content max-h-[min(9rem,22dvh)] min-h-9 min-w-0 flex-1 resize-none self-center bg-transparent py-1.5 text-base leading-6 text-fg outline-none placeholder:text-fg-subtle disabled:cursor-not-allowed"
        @keydown.enter="onEnter"
      />
      <button
        type="submit"
        :disabled="!canSend"
        class="inline-flex size-9 shrink-0 items-center justify-center rounded-full bg-accent text-accent-fg candlelight transition hover:bg-accent-strong focus-visible:outline-accent disabled:cursor-not-allowed disabled:bg-surface-3 disabled:text-fg-subtle"
        :title="drafting ? '轮到你后才能发送' : draft.editing ? '重新提交' : '提交'"
      >
        <Send :size="18" aria-hidden="true" />
        <span class="sr-only">{{ draft.editing ? '重新提交' : '提交' }}</span>
      </button>
    </div>
    <div class="flex flex-wrap items-center gap-x-1 text-xs text-fg-muted">
      <button type="button" class="compose-tool" :disabled="locked" title="插入台词括号；选中文字时会直接包住选中内容" @click="quotes">
        <Quote :size="16" />台词
      </button>
      <button v-if="quickSkills.length" type="button" class="compose-tool" :disabled="locked" :aria-pressed="quickTab === 'skills'" @click="toggleQuick('skills')">
        <BookOpen :size="16" />技能
      </button>
      <button v-if="quickSpells.length" type="button" class="compose-tool" :disabled="locked" :aria-pressed="quickTab === 'spells'" @click="toggleQuick('spells')">
        <WandSparkles :size="16" />法术
      </button>
      <button v-if="quickItems.length" type="button" class="compose-tool" :disabled="locked" :aria-pressed="quickTab === 'items'" @click="toggleQuick('items')">
        <Backpack :size="16" />物品
      </button>
      <button v-if="draft.editing" type="button" class="compose-tool" @click="cancelEdit(draft)">取消修改</button>
      <div class="ml-auto flex flex-wrap items-center gap-x-3 text-fg-subtle">
        <span v-if="drafting">草稿 · 轮到你后可发送</span>
        <span v-if="draft.pick.length" class="text-accent">已选 {{ draft.pick.length }} 项</span>
        <span v-if="count" class="tabular-nums" :class="{ 'text-danger': count > CHAT_MAX_CHARS }">{{ count }}/{{ CHAT_MAX_CHARS }}</span>
        <span v-else-if="!drafting" class="hidden md:inline">Enter 发送 · Shift + Enter 换行</span>
      </div>
    </div>
  </form>
</template>

<style scoped>
@reference '../../styles/theme.css';
.compose-tool {
  @apply inline-flex min-h-8 items-center gap-1 rounded-lg px-1.5 transition hover:bg-surface-2 hover:text-fg focus-visible:outline-accent disabled:opacity-50 aria-pressed:bg-accent/10 aria-pressed:text-accent sm:px-2;
}
</style>
