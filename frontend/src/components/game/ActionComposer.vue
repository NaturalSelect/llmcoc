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
import { gates, OOC_MAX_CHARS, type Room } from '@/game/roomState'

const props = defineProps<{
  room: Room
  draft: AskDraft
  card: CharacterCard | null
  mode: 'ooc' | 'character'
  canPostOoc: boolean
  canComposeCharacter: boolean
  oocSending: boolean
  novelMode: boolean
}>()
const oocDraft = defineModel<string>('oocDraft', { required: true })
const emit = defineEmits<{
  submit: [text: string]
  sendOoc: [text: string]
  selectMode: [mode: 'ooc' | 'character']
}>()
const input = ref<HTMLTextAreaElement | null>(null)
const quickTab = ref<'' | 'skills' | 'spells' | 'items'>('')
const access = computed(() => gates(props.room))
const characterMode = computed(() => props.mode === 'character')
const showInput = computed(() => characterMode.value ? props.canComposeCharacter : props.canPostOoc && !props.novelMode)
const locked = computed(() => characterMode.value ? !access.value.live : props.oocSending)
const drafting = computed(() => characterMode.value && props.room.floor.running)
const written = computed({
  get: () => characterMode.value ? props.draft.input : oocDraft.value,
  set: (value: string) => {
    if (characterMode.value) props.draft.input = value
    else oocDraft.value = value
  },
})
const answer = computed(() => characterMode.value ? draftAnswer(props.room, props.draft) : oocDraft.value.trim())
const maxChars = computed(() => characterMode.value ? CHAT_MAX_CHARS : OOC_MAX_CHARS)
const count = computed(() => askCharCount(answer.value))
const canSend = computed(() => showInput.value && !locked.value && !!answer.value && count.value <= maxChars.value && (!characterMode.value || access.value.canSpeak))
const inputLabel = computed(() => characterMode.value ? '行动或台词' : '桌边讨论输入')
const sendLabel = computed(() => characterMode.value ? '提交角色行动' : '发送桌边消息')
const placeholder = computed(() => {
  if (!characterMode.value) return '在桌边说点什么…'
  if (drafting.value) return '可以先写草稿，轮到你再发送…'
  return props.draft.pick.length ? '还可以补充行动或台词…' : '说句话，或做个动作…'
})
const quickSkills = computed(() => quickCharacterSkills(props.card))
const quickSpells = computed(() => quickCharacterSpells(props.card))
const quickItems = computed(() => quickCharacterItems(props.card))

function submit() {
  if (!canSend.value) return
  if (characterMode.value) emit('submit', answer.value)
  else emit('sendOoc', answer.value)
}

function onEnter(event: KeyboardEvent) {
  // NOTE: 部分输入法确认候选词时已结束 composition，但按键码仍为 229。
  if (event.isComposing || event.keyCode === 229 || event.shiftKey) return
  event.preventDefault()
  if (!event.repeat) submit()
}

function focus(caret = written.value.length) {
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
  if (!characterMode.value || locked.value) return
  const cur = props.draft.input.trim()
  props.draft.input = cur ? `${cur}\n${text}` : text
  quickTab.value = ''
  await nextTick()
  focus()
}

defineExpose({ focus, insert })
</script>

<template>
  <form class="space-y-1.5 pb-2 sm:pb-3" aria-label="房间发言" @submit.prevent="submit">
    <div class="flex flex-wrap items-center gap-x-2 text-xs text-fg-muted" role="group" aria-label="发言身份">
      <button v-if="canPostOoc" type="button" class="compose-tool" :aria-pressed="!characterMode && !novelMode" @click="emit('selectMode', 'ooc')">玩家 · 桌边</button>
      <button v-if="canComposeCharacter || characterMode" type="button" class="compose-tool" :aria-pressed="characterMode" @click="emit('selectMode', 'character')">角色 · 行动</button>
      <span v-if="characterMode && !canComposeCharacter">等待 KP 点名后提交角色行动</span>
      <span v-else-if="canComposeCharacter && !room.floor.running && !characterMode" class="text-accent">轮到你的角色行动</span>
      <span v-else-if="!characterMode && novelMode">桌边讨论在小说模式中隐藏，选择「玩家 · 桌边」返回聊天。</span>
      <span v-else-if="!characterMode" class="text-fg-subtle">仅在房间聊天中显示，不发送给模型</span>
    </div>
    <p v-if="showInput && characterMode && locked && !drafting" class="text-xs text-warning">{{ askLockNote(room) }}</p>
    <div v-if="showInput && characterMode && quickTab" class="flex max-h-[min(8rem,20dvh)] flex-wrap gap-1.5 overflow-y-auto py-1">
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
    <div v-if="showInput" class="flex items-end gap-2 rounded-2xl border border-line-strong bg-bg/60 p-1.5 pl-3.5 transition focus-within:border-accent focus-within:ring-2 focus-within:ring-accent/15">
      <textarea
        :key="mode"
        ref="input"
        v-model="written"
        rows="1"
        :aria-label="inputLabel"
        :disabled="locked"
        :placeholder="placeholder"
        :class="characterMode ? 'font-prose' : 'font-sans'"
        class="field-sizing-content max-h-[min(9rem,22dvh)] min-h-9 min-w-0 flex-1 resize-none self-center bg-transparent py-1.5 text-base leading-6 text-fg outline-none placeholder:text-fg-subtle disabled:cursor-not-allowed"
        @keydown.enter="onEnter"
      />
      <button
        type="submit"
        :disabled="!canSend"
        class="inline-flex size-9 shrink-0 items-center justify-center rounded-full bg-accent text-accent-fg candlelight transition hover:bg-accent-strong focus-visible:outline-accent disabled:cursor-not-allowed disabled:bg-surface-3 disabled:text-fg-subtle"
        :aria-label="sendLabel"
        :title="drafting ? '轮到你后才能发送' : sendLabel"
      >
        <Send :size="18" aria-hidden="true" />
      </button>
    </div>
    <div v-if="showInput" class="flex flex-wrap items-center gap-x-1 text-xs text-fg-muted">
      <template v-if="characterMode">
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
      </template>
      <div class="ml-auto flex flex-wrap items-center gap-x-3 text-fg-subtle">
        <span v-if="drafting">草稿 · 轮到你后可发送</span>
        <span v-if="characterMode && draft.pick.length" class="text-accent">已选 {{ draft.pick.length }} 项</span>
        <span v-if="count" class="tabular-nums" :class="{ 'text-danger': count > maxChars }">{{ count }}/{{ maxChars }}</span>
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
