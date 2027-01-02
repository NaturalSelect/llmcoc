<script setup lang="ts">
import { Check, CircleAlert, Clock, Eye, Flame, Hand, Pencil, RotateCw, Sparkles } from '@lucide/vue'
import { computed, nextTick } from 'vue'
import type { CharacterCard } from '@/api/types'
import BaseButton from '@/components/base/BaseButton.vue'
import type { AskDraft } from '@/game/ask'
import {
  askLocked,
  askOptions,
  askTag,
  askView,
  characterMadnessLabel,
  draftAnswer,
  findBurnableFailedCheck,
  isCharacterMad,
  reopenDraft,
  startEdit,
  toggleOption,
} from '@/game/ask'
import { statNum } from '@/game/hud'
import type { Room } from '@/game/roomState'

// NOTE: 卡片紧跟在点名消息下面时问题已经在上一条消息里，不再重复；放在消息流末尾兜底时才需要带上问题原文
const props = defineProps<{ room: Room; draft: AskDraft; card?: CharacterCard | null; showQuestion?: boolean }>()
const emit = defineEmits<{ submit: [text: string]; insert: [text: string]; focus: []; selectCharacter: [] }>()

const view = computed(() => askView(props.room, props.draft))
const locked = computed(() => askLocked(props.room))
const options = computed(() => askOptions(props.room))
// NOTE: 已提交的内容以服务端确认过的 room.me.draft 为准；发送中和失败时请求还没确认，显示的是草稿
const sentText = computed(() => (view.value === 'done' ? props.room.me.draft : draftAnswer(props.room, props.draft)))
const currentLuck = computed(() => statNum(props.card, 'luck'))
const burnable = computed(() => findBurnableFailedCheck(props.room, props.card?.name, currentLuck.value))
const inUnderlyingMadness = computed(() => isCharacterMad(props.card))
const madnessLabel = computed(() => characterMadnessLabel(props.card))
const madnessSymptom = computed(() => String((props.card as { madness_symptom?: unknown } | null | undefined)?.madness_symptom || ''))
const showSuggestions = computed(() => props.showQuestion || options.value.length || burnable.value || inUnderlyingMadness.value)

async function edit() {
  if (view.value === 'failed') reopenDraft(props.draft)
  else startEdit(props.room, props.draft)
  await nextTick()
  emit('focus')
}

function pickOption(option: string) {
  toggleOption(props.room, props.draft, option)
  emit('selectCharacter')
}

function prefillBurnLuck() {
  const b = burnable.value
  if (!b || !b.affordable || locked.value) return
  emit('insert', `我决定燃烧 ${b.cost} 点幸运，将刚才的「${b.skill}」检定（骰值 ${b.roll}，目标 ${b.need}）改判为成功。`)
}

function prefillPushRoll() {
  const b = burnable.value
  if (!b || !b.pushable || locked.value) return
  emit('insert', `我决定对刚才失败的「${b.skill}」检定孤注一掷：`)
}

function prefillRealityCheck() {
  if (!inUnderlyingMadness.value || locked.value) return
  emit('insert', '我深吸一口气，试图对照周围细节向 KP 请求一次现实检定，确认刚才感知到的一切是否为幻觉：')
}
</script>

<template>
  <section
    v-if="view === 'card'"
    v-show="showSuggestions"
    class="space-y-2 [overflow-wrap:anywhere]"
    :class="showQuestion ? '' : 'pl-10 sm:pl-12'"
    aria-label="KP 点名"
  >
    <div v-if="showQuestion" class="flex items-center gap-2 text-sm font-medium text-accent">
      <Hand :size="16" :stroke-width="1.75" class="shrink-0" />
      {{ askTag(room) }}
    </div>
    <p v-if="showQuestion && room.spotlight.question" class="whitespace-pre-wrap break-words text-sm text-fg-muted">{{ room.spotlight.question }}</p>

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
          @click="pickOption(opt)"
        >
          <Check v-if="draft.pick.includes(opt)" :size="16" :stroke-width="1.75" class="shrink-0" aria-hidden="true" />{{ opt }}
        </button>
      </div>
    </div>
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
        <BaseButton variant="ghost" size="sm" @click="edit">
          <Pencil :size="16" :stroke-width="1.75" />
          修改
        </BaseButton>
        <BaseButton size="sm" :disabled="locked" @click="emit('submit', sentText)">
          <RotateCw :size="16" :stroke-width="1.75" />
          重试
        </BaseButton>
      </div>
      <BaseButton v-else-if="view === 'done'" variant="ghost" size="sm" @click="edit">
        <Pencil :size="16" :stroke-width="1.75" />
        修改
      </BaseButton>
    </div>
    <p v-if="sentText" class="rounded-2xl rounded-tr-md px-3.5 py-2.5 font-prose text-base leading-relaxed whitespace-pre-wrap" :class="[view === 'failed' ? 'bg-danger/10' : 'bg-accent/20', { 'opacity-70': view === 'sending' }]">{{ sentText }}</p>
  </section>
</template>
