<script setup lang="ts">
import {
  Activity,
  BookOpen,
  BookOpenText,
  Brain,
  Clock,
  Code,
  Coins,
  Dices,
  EyeOff,
  Footprints,
  Hand,
  HeartPulse,
  Lock,
  MapPin,
  MessageSquareQuote,
  NotebookPen,
  Package,
  Pin,
  ScrollText,
  Search,
  Shield,
  Skull,
  Sparkles,
  Swords,
  Timer,
  Users,
} from '@lucide/vue'
import { computed, ref } from 'vue'
import type { Component } from 'vue'
import { api } from '@/api/client'
import type { WriterDirection } from '@/api/adminTypesCore'
import type { ClassifierLog } from '@/api/classifierTypes'
import ClassifierChips from '@/components/game/ClassifierChips.vue'
import { describeEvent, eventsOf } from '@/game/events'
import type { EventIcon, EventTone } from '@/game/events'
import {
  askNames,
  diceOf,
  directorTiming,
  illustrationsOf,
  isEndedMessage,
  isMyMessage,
  messageError,
  msgKind,
  msgLabel,
  stripLegacyTags,
  timeOf,
  writerText,
} from '@/game/messages'
import type { Room, RoomMessage } from '@/game/roomState'
import { useAuthStore } from '@/stores/auth'
import { fmtDuration, fmtStepAvg, fmtTime } from '@/utils/format'
import { renderProse } from '@/utils/markdown'

const props = defineProps<{ msg: RoomMessage; room: Room; canPinClue?: boolean; classifierLogs?: readonly ClassifierLog[] }>()
const emit = defineEmits<{ preview: [src: string]; pinClue: [msg: RoomMessage] }>()
const auth = useAuthStore()

const kind = computed(() => msgKind(props.msg))
const mine = computed(() => isMyMessage(props.msg, props.room.userId))
// NOTE: 分类器结果是管理员的调试信息，只挂在玩家消息下。这里再检查一次角色，非管理员即使被传了记录也不会在 DOM 里出现
const classifierShown = computed(() => (auth.isAdmin && kind.value === 'player' ? (props.classifierLogs ?? []) : []))
const time = computed(() => timeOf(props.msg))
// NOTE: 耗时、步数、平均每步是给调参用的引擎指标，只给管理员看
const timing = computed(() => (auth.isAdmin ? directorTiming(props.msg) : null))
const text = computed(() => writerText(props.room, props.msg))
// NOTE: 调试用：管理员可把 writer 正文切成未渲染的原始 markdown，看配图占位到底落在哪一行；状态不随消息保存
const showRaw = ref(false)
// NOTE: 调试用：导演指令可能含模组秘密，不随消息和 WebSocket 下发，管理员点开时才按需拉取；指令创建后不会再变，取到一次就缓存
const showDirection = ref(false)
const direction = ref<WriterDirection | null>(null)
const directionLoading = ref(false)
const directionError = ref('')

async function toggleDirection() {
  showDirection.value = !showDirection.value
  if (!showDirection.value || direction.value || directionLoading.value) return
  directionLoading.value = true
  directionError.value = ''
  try {
    direction.value = await api<WriterDirection>('GET', `/api/admin/messages/${props.msg.id}/direction`)
  } catch (e) {
    directionError.value = e instanceof Error ? e.message : '加载导演指令失败'
  } finally {
    directionLoading.value = false
  }
}
const illustrations = computed(() => illustrationsOf(props.msg))
const error = computed(() => messageError(props.msg))
const names = computed(() => askNames(props.msg))
const dice = computed(() => diceOf(props.msg))
const isPrivate = computed(() => kind.value === 'kp' && Boolean((props.msg.meta as { private?: boolean } | null | undefined)?.private))
const isHallucination = computed(
  () => isPrivate.value && Boolean((props.msg.meta as { hallucination?: boolean } | null | undefined)?.hallucination),
)
const recipientName = computed(() => String((props.msg.meta as { recipient_name?: string } | null | undefined)?.recipient_name || ''))
const showPinButton = computed(() => {
  if (!props.canPinClue || isPrivate.value || props.msg.status !== 'done') return false
  if (kind.value === 'writer') return Boolean(text.value.trim())
  if (kind.value === 'kp' || kind.value === 'ask') return Boolean((props.msg.content || '').trim())
  return false
})
const images = computed(() => (props.msg.status === 'done' ? props.msg.images || [] : []))
const events = computed(() => (kind.value === 'event' ? eventsOf(props.msg).map(describeEvent) : []))

// NOTE: 正文是 v-html 渲染的，图片没有自己的事件，在容器上委托点击；renderProse 只会产出后端图片接口的 img
function onProseClick(e: MouseEvent) {
  if (e.target instanceof HTMLImageElement) {
    const src = e.target.getAttribute('src')
    if (src) emit('preview', src)
  }
}

const EVENT_ICONS: Record<EventIcon, Component> = {
  dice: Dices,
  hidden: EyeOff,
  hp: HeartPulse,
  san: Brain,
  mp: Sparkles,
  stat: Activity,
  armor: Shield,
  wound: Skull,
  item: Package,
  spell: BookOpen,
  monster: Skull,
  relation: Users,
  asset: Coins,
  madness: Brain,
  location: MapPin,
  time: Clock,
  combat: Swords,
  chase: Footprints,
  coins: Coins,
  backstory: NotebookPen,
  clue: Search,
  clock: Timer,
}

const EVENT_TONES: Record<EventTone, string> = {
  plain: 'text-fg-subtle',
  hp: 'text-hp',
  san: 'text-san',
  mp: 'text-mp',
  danger: 'text-danger',
}
</script>

<template>
  <article :class="msg._new ? 'fade-up' : ''">
    <!-- NOTE: 剧情（writer）是无框的衬线连续正文，像书页；旁白（kp / ask）是 KP 开口说话，放进淡琥珀底的对话框；系统消息居中且两侧用发丝线 -->
    <div v-if="kind === 'system'" class="flex items-center gap-3 text-xs text-fg-subtle">
      <span class="h-px flex-1 bg-line" aria-hidden="true" />
      <p class="max-w-[85%] whitespace-pre-wrap text-center">{{ msg.content }}</p>
      <span class="h-px flex-1 bg-line" aria-hidden="true" />
    </div>

    <!-- 玩家发言：安静的气泡，不用彩色边框 -->
    <div v-else-if="kind === 'player'" class="w-fit max-w-full rounded-xl bg-surface-2 px-4 py-3 sm:max-w-[85%]" :class="mine ? 'ml-auto' : ''">
      <div class="mb-1 flex flex-wrap items-baseline gap-x-2">
        <span class="text-sm font-medium text-accent">{{ msgLabel(msg) }}</span>
        <span class="text-xs tabular-nums text-fg-subtle">{{ fmtTime(msg.created_at as string | undefined) }}</span>
        <span v-if="time" class="ml-auto inline-flex items-center gap-1 text-xs tabular-nums text-fg-subtle" :title="time.elapsed || undefined">
          <Clock :size="16" :stroke-width="1.75" class="shrink-0" />
          {{ time.label }}
        </span>
      </div>
      <p class="whitespace-pre-wrap text-sm leading-relaxed text-fg">{{ msg.content }}</p>
    </div>

    <!-- KP 工具结算：紧凑的一行一条，不带表头，不判成败(成败由 KP 在叙事里说) -->
    <ul v-else-if="kind === 'event'" class="space-y-1 text-xs text-fg-muted" aria-label="KP 结算">
      <li v-for="(ev, idx) in events" :key="idx" class="flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
        <component :is="EVENT_ICONS[ev.icon]" :size="16" :stroke-width="1.75" class="shrink-0" :class="EVENT_TONES[ev.tone]" />
        <span :class="ev.tone === 'danger' ? 'text-danger' : ''">{{ ev.text }}</span>
        <b v-if="ev.value" class="font-semibold tabular-nums" :class="ev.tone === 'plain' ? 'text-accent' : EVENT_TONES[ev.tone]">{{ ev.value }}</b>
        <span v-if="ev.note" class="text-fg-subtle">{{ ev.note }}</span>
      </li>
    </ul>

    <div
      v-else
      :class="
        isPrivate
          ? 'rounded-xl border border-info/40 bg-info/10 px-4 py-3'
          : kind === 'kp' || kind === 'ask'
            ? 'rounded-xl bg-accent/10 px-4 py-3'
            : ''
      "
    >
      <div class="mb-1.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-fg-subtle">
        <span
          class="inline-flex items-center gap-1 font-medium"
          :class="isPrivate ? 'text-info' : kind === 'kp' || kind === 'ask' ? 'text-accent' : ''"
        >
          <template v-if="isPrivate">
            <Lock :size="14" :stroke-width="1.75" class="shrink-0" />
            密讯 · 仅 {{ recipientName || '你' }} 可见
          </template>
          <template v-else-if="kind === 'ask' && names.length">
            <Hand :size="16" :stroke-width="1.75" class="shrink-0" />
            点名：{{ names.join('、') }}
          </template>
          <template v-else>
            <BookOpenText v-if="kind === 'writer'" :size="16" :stroke-width="1.75" class="shrink-0" />
            <MessageSquareQuote v-else-if="kind === 'kp' || kind === 'ask'" :size="16" :stroke-width="1.75" class="shrink-0" />
            {{ msgLabel(msg) }}
          </template>
        </span>
        <span
          v-if="isHallucination"
          class="inline-flex items-center rounded-md bg-san/15 px-1.5 py-0.5 text-xs font-medium text-san"
          title="潜伏疯狂期幻觉耳语（仅管理员及结团复盘可见）"
        >
          幻觉
        </span>
        <span class="tabular-nums">{{ fmtTime(msg.created_at as string | undefined) }}</span>
        <span
          v-if="timing"
          class="inline-flex items-center gap-1 tabular-nums"
          title="KP 主持耗时、调用轮数及平均每步延迟，不含后台配图"
        >
          <Timer :size="16" :stroke-width="1.75" class="shrink-0" />
          {{ fmtDuration(timing.elapsedMs) }} · {{ timing.steps }} 步 · 均 {{ fmtStepAvg(timing.elapsedMs, timing.steps) }}/步
        </span>
        <button
          v-if="kind === 'writer' && auth.isAdmin && (msg.meta?.call_id || msg.meta?.auto)"
          type="button"
          class="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 transition hover:bg-surface-3 hover:text-fg"
          :class="showDirection ? 'bg-surface-3 text-accent' : ''"
          :aria-pressed="showDirection"
          title="调试：显示旧版叙事的导演指令"
          @click="toggleDirection"
        >
          <ScrollText :size="16" :stroke-width="1.75" class="shrink-0" />
          指令
        </button>
        <button
          v-if="kind === 'writer' && auth.isAdmin"
          type="button"
          class="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 transition hover:bg-surface-3 hover:text-fg"
          :class="showRaw ? 'bg-surface-3 text-accent' : ''"
          :aria-pressed="showRaw"
          title="调试：显示正文的原始 markdown"
          @click="showRaw = !showRaw"
        >
          <Code :size="16" :stroke-width="1.75" class="shrink-0" />
          源码
        </button>
        <button
          v-if="showPinButton"
          type="button"
          class="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 transition hover:bg-surface-3 hover:text-accent"
          title="收入线索板"
          aria-label="收入线索板"
          @click="emit('pinClue', msg)"
        >
          <Pin :size="13" :stroke-width="1.75" class="shrink-0" />
          收线索
        </button>
        <span v-if="time" class="ml-auto inline-flex items-center gap-1 tabular-nums" :title="time.elapsed || undefined">
          <Clock :size="16" :stroke-width="1.75" class="shrink-0" />
          {{ time.label }}
        </span>
      </div>

      <div v-if="kind === 'writer'">
        <div v-if="showDirection && auth.isAdmin" class="mb-3" data-testid="writer-direction-block">
          <p class="mb-1 text-xs text-fg-subtle">
            导演指令
            <template v-if="direction?.auto"> · 自动补写</template>
            <template v-if="direction?.call_id"> · {{ direction.call_id }}</template>
          </p>
          <p v-if="directionLoading" class="text-xs text-fg-subtle">加载中…</p>
          <p v-else-if="directionError" class="text-xs text-danger">{{ directionError }}</p>
          <p v-else-if="direction && !direction.direction" class="text-xs text-fg-subtle">这条消息没有记录指令（功能上线前的旧消息）</p>
          <pre
            v-else-if="direction"
            class="overflow-x-auto rounded-lg bg-surface-2 p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap text-fg"
            data-testid="writer-direction"
          >{{ direction.direction }}</pre>
        </div>
        <!-- NOTE: renderProse 只放行段落/强调/引用/分隔线/代码和后端图片接口的配图，是这里（含下面的旁白）唯一允许 v-html 的来源 -->
        <p v-if="msg.status === 'failed'" class="text-sm text-danger">{{ error || '叙事生成失败' }}</p>
        <template v-else>
          <pre
            v-if="showRaw && text.trim()"
            class="overflow-x-auto rounded-lg bg-surface-2 p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap text-fg"
            :class="msg.status === 'pending' ? 'cursor-last' : ''"
            data-testid="writer-raw"
          >{{ text }}</pre>
          <div
            v-else-if="text.trim()"
            class="prose-md font-prose text-prose text-fg"
            :class="msg.status === 'pending' ? 'cursor-last' : ''"
            v-html="renderProse(text, illustrations)"
            @click="onProseClick"
          />
          <p v-else-if="msg.status === 'pending'" class="cursor font-prose text-prose text-fg-subtle">KP 正在撰写叙事…</p>
        </template>
      </div>

      <div v-else-if="kind === 'image'">
        <p v-if="msg.status === 'failed'" class="text-sm text-danger">{{ error || '配图生成失败' }}</p>
        <div v-if="images.length" class="grid gap-3">
          <img
            v-for="(img, idx) in images"
            :key="idx"
            :src="img"
            alt="KP生成的场景图"
            loading="lazy"
            decoding="async"
            class="w-full max-w-full cursor-zoom-in rounded-xl bg-surface-2 object-contain transition-opacity hover:opacity-90"
            @click="emit('preview', img)"
          />
        </div>
      </div>

      <div v-else-if="kind === 'kp' || kind === 'ask'">
        <!-- NOTE: 旁白同样是 AI 生成的不可信文字，和 writer 正文走同一个 renderProse，没有配图，所以不传 illustrations -->
        <div class="narration-md text-base leading-relaxed text-fg" v-html="renderProse(msg.content)" />
        <p v-if="isEndedMessage(msg)" class="mt-3 text-sm font-medium text-accent">— 游戏结束 —</p>
        <div v-if="dice.length" class="mt-3 flex flex-wrap gap-2">
          <span
            v-for="(d, idx) in dice"
            :key="idx"
            class="inline-flex items-center gap-1.5 rounded-full bg-surface-3 px-2.5 py-1 text-xs tabular-nums text-fg"
          >
            <Dices :size="16" :stroke-width="1.75" class="shrink-0 text-fg-subtle" />
            <template v-if="'raw' in d">{{ d.raw }}</template>
            <template v-else>
              <span :title="d.what || undefined">{{ d.what || '骰点' }}{{ d.hidden ? '（暗骰）' : '' }}</span>
              <b class="font-semibold text-accent">{{ d.roll }}</b>
              <span v-if="d.level" class="text-fg-subtle">难度 {{ d.level }}</span>
            </template>
          </span>
        </div>
      </div>

      <p v-else class="whitespace-pre-wrap font-prose text-prose text-fg">{{ stripLegacyTags(msg.content) }}</p>
    </div>

    <ClassifierChips v-if="classifierShown.length" :logs="classifierShown" :end="mine" />
  </article>
</template>

<style scoped>
.cursor::after,
.cursor-last > :last-child::after {
  content: '▍';
  margin-left: 1px;
  animation: blink 1s steps(2, start) infinite;
}
.fade-up {
  animation: fadeUp 0.3s ease-out;
}
@keyframes blink {
  to {
    visibility: hidden;
  }
}
@keyframes fadeUp {
  from {
    opacity: 0;
    transform: translateY(6px);
  }
}
@media (prefers-reduced-motion: reduce) {
  .cursor::after,
  .cursor-last > :last-child::after,
  .fade-up {
    animation: none;
  }
}
</style>
