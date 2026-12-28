<script setup lang="ts">
import { Backpack, BookOpen, Check, CircleAlert, Clock, Eye, Flame, Hand, Pencil, Quote, RotateCw, Send, Sparkles, WandSparkles } from '@lucide/vue'
import { computed, nextTick, ref } from 'vue'
import type { CharacterCard } from '@/api/types'
import BaseButton from '@/components/base/BaseButton.vue'
import type { AskDraft } from '@/game/ask'
import {
  askCharCount,
  askLockNote,
  askLocked,
  askOptions,
  askTag,
  askView,
  CHAT_MAX_CHARS,
  cancelEdit,
  characterMadnessLabel,
  draftAnswer,
  findBurnableFailedCheck,
  insertDialogueQuotes,
  isCharacterMad,
  quickCharacterItems,
  quickCharacterSkills,
  quickCharacterSpells,
  reopenDraft,
  startEdit,
  toggleOption,
} from '@/game/ask'
import { statNum } from '@/game/hud'
import type { Room } from '@/game/roomState'

// NOTE: 卡片紧跟在点名消息下面时问题已经在上一条消息里，不再重复；放在消息流末尾兜底时才需要带上问题原文
const props = defineProps<{ room: Room; draft: AskDraft; composer: HTMLElement | null; card?: CharacterCard | null; showQuestion?: boolean }>()
const emit = defineEmits<{ submit: [text: string]; shown: [] }>()

const input = ref<HTMLTextAreaElement | null>(null)
const quickTab = ref<'' | 'skills' | 'spells' | 'items'>('')

const view = computed(() => askView(props.room, props.draft))
const locked = computed(() => askLocked(props.room))
const options = computed(() => askOptions(props.room))
const answer = computed(() => draftAnswer(props.room, props.draft))
const count = computed(() => askCharCount(answer.value))
// NOTE: 已提交的内容以服务端确认过的 room.me.draft 为准；发送中和失败时请求还没确认，显示的是草稿
const sentText = computed(() => (view.value === 'done' ? props.room.me.draft : answer.value))
const currentLuck = computed(() => statNum(props.card, 'luck'))
const burnable = computed(() => findBurnableFailedCheck(props.room, props.card?.name, currentLuck.value))
const inUnderlyingMadness = computed(() => isCharacterMad(props.card))
const madnessLabel = computed(() => characterMadnessLabel(props.card))
const madnessSymptom = computed(() => String((props.card as { madness_symptom?: unknown } | null | undefined)?.madness_symptom || ''))
const quickSkills = computed(() => quickCharacterSkills(props.card))
const quickSpells = computed(() => quickCharacterSpells(props.card))
const quickItems = computed(() => quickCharacterItems(props.card))
const showSuggestions = computed(() => props.showQuestion || options.value.length || burnable.value || inUnderlyingMadness.value)
const canSend = computed(() => !locked.value && !!answer.value && count.value <= CHAT_MAX_CHARS)

function submit() {
  if (!canSend.value) return
  quickTab.value = ''
  emit('submit', answer.value)
}

function onEnter(event: KeyboardEvent) {
  // NOTE: 部分输入法确认候选词时已结束 composition，但按键码仍为 229。
  if (event.isComposing || event.keyCode === 229 || event.shiftKey) return
  event.preventDefault()
  if (!event.repeat) submit()
}

async function edit() {
  startEdit(props.room, props.draft)
  await nextTick()
  input.value?.focus()
}

async function quotes() {
  const el = input.value
  if (!el || locked.value) return
  const r = insertDialogueQuotes(props.draft.input, el.selectionStart, el.selectionEnd)
  props.draft.input = r.value
  await nextTick()
  el.focus()
  el.setSelectionRange(r.caret, r.caret)
}

async function appendText(text: string) {
  if (locked.value) return
  const cur = props.draft.input.trim()
  props.draft.input = cur ? `${cur}\n${text}` : text
  await nextTick()
  const el = input.value
  if (el) {
    el.focus()
    const pos = props.draft.input.length
    el.setSelectionRange(pos, pos)
  }
}

function prefillBurnLuck() {
  const b = burnable.value
  if (!b || !b.affordable || locked.value) return
  void appendText(`我决定燃烧 ${b.cost} 点幸运，将刚才的「${b.skill}」检定（骰值 ${b.roll}，目标 ${b.need}）改判为成功。`)
}

function prefillPushRoll() {
  const b = burnable.value
  if (!b || !b.pushable || locked.value) return
  void appendText(`我决定对刚才失败的「${b.skill}」检定孤注一掷：`)
}

function prefillRealityCheck() {
  if (!inUnderlyingMadness.value || locked.value) return
  void appendText('我深吸一口气，试图对照周围细节向 KP 请求一次现实检定，确认刚才感知到的一切是否为幻觉：')
}

function toggleQuick(tab: 'skills' | 'spells' | 'items') {
  quickTab.value = quickTab.value === tab ? '' : tab
}

function insertSkill(name: string) {
  void appendText(`我尝试运用「${name}」`)
  quickTab.value = ''
}

function insertSpell(name: string) {
  void appendText(`我尝试施放「${name}」`)
  quickTab.value = ''
}

function insertItem(name: string) {
  void appendText(`我取出「${name}」`)
  quickTab.value = ''
}
</script>

<template>
  <section
    v-if="view === 'card'"
    class="space-y-2 [overflow-wrap:anywhere]"
    v-show="showSuggestions"
    :class="showQuestion ? '' : 'pl-10 sm:pl-12'"
    aria-label="KP 点名"
  >
    <div v-if="showQuestion" class="flex items-center gap-2 text-sm font-medium text-accent">
      <Hand :size="16" :stroke-width="1.75" class="shrink-0" />
      {{ askTag(room) }}
    </div>
    <p v-if="showQuestion" class="whitespace-pre-wrap break-words text-sm text-fg-muted">{{ room.spotlight.question || '请写下你的行动' }}</p>

    <div v-if="burnable" class="space-y-2 rounded-xl border border-line bg-surface-2 p-3">
      <div class="flex flex-wrap items-center justify-between gap-2 text-xs">
        <span class="font-medium text-fg">
          命运抉择：{{ burnable.skill }}检定失败（{{ burnable.roll }} / 目标 {{ burnable.need }}）
        </span>
        <span class="tabular-nums text-fg-subtle">当前幸运 {{ currentLuck }}</span>
      </div>
      <div class="flex flex-wrap gap-2">
        <BaseButton
          variant="secondary"
          size="sm"
          :disabled="locked || !burnable.affordable"
          :title="burnable.affordable ? '声明消耗幸运值改判为成功' : `当前幸运 ${currentLuck}，不足 ${burnable.cost} 点`"
          @click="prefillBurnLuck"
        >
          <Sparkles :size="14" :stroke-width="1.75" />
          燃烧 {{ burnable.cost }} 点幸运改判成功
        </BaseButton>
        <BaseButton
          v-if="burnable.pushable"
          variant="ghost"
          size="sm"
          :disabled="locked"
          title="付出额外代价或换一种方式重掷，失败后果将更严重"
          @click="prefillPushRoll"
        >
          <Flame :size="14" :stroke-width="1.75" />
          孤注一掷
        </BaseButton>
      </div>
    </div>

    <div
      v-if="inUnderlyingMadness"
      class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-san/35 bg-san/10 px-3 py-2 text-xs"
      :title="madnessSymptom ? `当前症状：${madnessSymptom}` : undefined"
    >
      <div class="min-w-0 flex-1 text-fg-muted">
        <span class="font-medium text-san">潜伏疯狂期（{{ madnessLabel }}）</span>
        <span class="ml-1.5 text-fg-subtle">若怀疑眼前所见非实，可主动要求现实检定</span>
      </div>
      <BaseButton variant="secondary" size="sm" :disabled="locked" @click="prefillRealityCheck">
        <Eye :size="14" :stroke-width="1.75" />
        请求现实检定
      </BaseButton>
    </div>

    <div v-if="options.length > 0" class="space-y-2">
      <p class="text-xs text-fg-subtle">推荐行动 · 可多选</p>
      <div class="flex flex-wrap gap-2">
        <button
          v-for="opt in options"
          :key="opt"
          type="button"
          class="inline-flex max-w-full items-center gap-1.5 rounded-2xl border px-3 py-1.5 text-left text-sm transition focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent disabled:cursor-not-allowed disabled:opacity-50"
          :class="draft.pick.includes(opt) ? 'border-accent bg-accent/15 text-accent' : 'border-line bg-surface-2 text-fg hover:border-line-strong hover:bg-surface-3'"
          :aria-pressed="draft.pick.includes(opt)"
          :disabled="locked"
          @click="toggleOption(room, draft, opt)"
        >
          <Check v-if="draft.pick.includes(opt)" :size="16" :stroke-width="1.75" class="shrink-0" aria-hidden="true" />{{ opt }}
        </button>
      </div>
    </div>

    <!-- NOTE: 选项和回执跟着点名消息，输入区固定在消息流外，两处共用同一份草稿。 -->
    <Teleport v-if="composer" :to="composer">
      <form class="space-y-1.5 pb-2 sm:pb-3" aria-label="回复 KP" @submit.prevent="submit">
        <p v-if="locked" class="text-xs text-warning">{{ askLockNote(room) }}</p>
        <div v-if="quickTab" class="flex max-h-[min(8rem,20dvh)] flex-wrap gap-1.5 overflow-y-auto py-1">
          <template v-if="quickTab === 'skills'">
            <BaseButton v-for="sk in quickSkills" :key="sk.name" size="sm" variant="ghost" :disabled="locked" @click="insertSkill(sk.name)">
              {{ sk.name }} <span class="tabular-nums text-fg-subtle">{{ sk.value }}</span>
            </BaseButton>
          </template>
          <template v-else-if="quickTab === 'spells'">
            <BaseButton v-for="sp in quickSpells" :key="sp" size="sm" variant="ghost" :disabled="locked" @click="insertSpell(sp)">{{ sp }}</BaseButton>
          </template>
          <template v-else>
            <BaseButton v-for="it in quickItems" :key="it.name + ':' + it.desc" size="sm" variant="ghost" :disabled="locked" :title="it.desc || undefined" @click="insertItem(it.name)">
              <span class="truncate">{{ it.name }}</span>
              <span v-if="it.count > 1" class="tabular-nums text-fg-subtle">x{{ it.count }}</span>
            </BaseButton>
          </template>
        </div>
        <div class="flex items-end gap-2 rounded-2xl border border-line-strong bg-surface-2 p-1.5 pl-3.5 transition focus-within:border-accent">
          <textarea
            ref="input"
            v-model="draft.input"
            rows="1"
            aria-label="行动或台词"
            :disabled="locked"
            :placeholder="draft.pick.length ? '还可以补充行动或台词…' : '说句话，或做个动作…'"
            class="field-sizing-content max-h-[min(9rem,22dvh)] min-h-9 min-w-0 flex-1 resize-none self-center bg-transparent py-1.5 text-base leading-6 text-fg outline-none placeholder:text-fg-subtle disabled:cursor-not-allowed"
            @keydown.enter="onEnter"
          />
          <button
            type="submit"
            :disabled="!canSend"
            class="inline-flex size-9 shrink-0 items-center justify-center rounded-full bg-accent text-accent-fg transition hover:bg-accent-strong focus-visible:outline-accent disabled:cursor-not-allowed disabled:bg-surface-3 disabled:text-fg-subtle"
            :title="room.me.submitted ? '重新提交' : '提交'"
          >
            <Send :size="18" aria-hidden="true" />
            <span class="sr-only">{{ room.me.submitted ? '重新提交' : '提交' }}</span>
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
          <button v-if="room.me.submitted" type="button" class="compose-tool" @click="cancelEdit(draft)">取消修改</button>
          <div class="ml-auto flex flex-wrap items-center gap-x-3 text-fg-subtle">
            <span v-if="draft.pick.length" class="text-accent">已选 {{ draft.pick.length }} 项</span>
            <span v-if="count" class="tabular-nums" :class="{ 'text-danger': count > CHAT_MAX_CHARS }">{{ count }}/{{ CHAT_MAX_CHARS }}</span>
            <span v-else class="hidden md:inline">Enter 发送 · Shift + Enter 换行</span>
          </div>
        </div>
      </form>
    </Teleport>
  </section>

  <!-- NOTE: 提交的三种结果共用一块：发送中（时钟、内容变暗）、失败（红色提示，内容保留，可重试或改写）、已提交（对勾）。像聊天软件发消息，点下去立刻有反馈，不会让人盯着没反应的按钮 -->
  <section
    v-else-if="view === 'sending' || view === 'failed' || view === 'done'"
    class="ml-auto flex w-fit max-w-[90%] flex-col-reverse items-end gap-1 text-sm [overflow-wrap:anywhere] sm:max-w-[80%]"
    :aria-busy="view === 'sending'"
    data-testid="ask-sent"
    :data-state="view"
  >
    <div class="flex flex-wrap items-center justify-end gap-2 text-xs">
      <span v-if="view === 'sending'" class="inline-flex items-center gap-1.5 text-fg-subtle" aria-live="polite">
        <Clock :size="16" :stroke-width="1.75" class="shrink-0 animate-pulse motion-reduce:animate-none" aria-hidden="true" />
        发送中…
      </span>
      <span v-else-if="view === 'failed'" class="inline-flex items-center gap-1.5 text-danger" role="alert">
        <CircleAlert :size="16" :stroke-width="1.75" class="shrink-0" aria-hidden="true" />
        发送失败，内容已保留
      </span>
      <span v-else class="inline-flex items-center gap-1.5 text-success">
        <Check :size="16" :stroke-width="1.75" class="shrink-0" aria-hidden="true" />
        已提交你的行动
      </span>
      <div v-if="view === 'failed'" class="flex items-center gap-1">
        <BaseButton variant="ghost" size="sm" @click="reopenDraft(draft)">
          <Pencil :size="16" :stroke-width="1.75" />
          修改
        </BaseButton>
        <BaseButton size="sm" :disabled="locked" @click="submit">
          <RotateCw :size="16" :stroke-width="1.75" />
          重试
        </BaseButton>
      </div>
      <BaseButton v-else-if="view === 'done'" variant="ghost" size="sm" @click="edit">
        <Pencil :size="16" :stroke-width="1.75" />
        修改
      </BaseButton>
    </div>
    <p v-if="sentText" class="rounded-2xl rounded-tr-md px-3.5 py-2.5 text-base leading-relaxed whitespace-pre-wrap" :class="[view === 'failed' ? 'bg-danger/10' : 'bg-accent/20', { 'opacity-70': view === 'sending' }]">{{ sentText }}</p>
  </section>
</template>

<style scoped>
@reference '../../styles/theme.css';
.compose-tool {
  @apply inline-flex min-h-8 items-center gap-1 rounded-lg px-1.5 transition hover:bg-surface-2 hover:text-fg focus-visible:outline-accent disabled:opacity-50 aria-pressed:bg-accent/10 aria-pressed:text-accent sm:px-2;
}
</style>
