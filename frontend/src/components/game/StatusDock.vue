<script setup lang="ts">
import { FastForward, OctagonX } from '@lucide/vue'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import BaseButton from '@/components/base/BaseButton.vue'
import { continueLabel, roomBanner, waitedLabel } from '@/game/banner'
import * as RS from '@/game/roomState'
import type { Room } from '@/game/roomState'

const props = defineProps<{ room: Room }>()
const emit = defineEmits<{ continue: []; stop: [] }>()

const banner = computed(() => roomBanner(props.room))
const gates = computed(() => RS.gates(props.room))

// NOTE: 计时器只在周期运行时走，状态栏隐藏或周期结束后立即停掉
const now = ref(Date.now())
let timer: ReturnType<typeof setInterval> | null = null
function stopTimer() {
  if (timer) clearInterval(timer)
  timer = null
}
watch(
  () => props.room.floor.running,
  (running) => {
    stopTimer()
    if (!running) return
    now.value = Date.now()
    timer = setInterval(() => (now.value = Date.now()), 1000)
  },
  { immediate: true },
)
onBeforeUnmount(stopTimer)
const waited = computed(() => waitedLabel(props.room, now.value))

const toneClass = computed(
  () =>
    ({
      warn: 'text-warning',
      me: 'font-medium text-accent',
      info: 'text-info',
      idle: 'text-fg-muted',
    })[banner.value.tone],
)
</script>

<template>
  <div
    class="flex min-h-11 items-center gap-2 py-1.5 sm:gap-3"
    :data-tone="banner.tone"
    :data-busy="banner.busy ? 'true' : 'false'"
    role="status"
    aria-live="polite"
  >
    <span v-if="banner.busy" class="inline-flex shrink-0 gap-1" :class="toneClass" aria-hidden="true">
      <span v-for="i in 3" :key="i" class="typing-dot size-1.5 rounded-full bg-current" />
    </span>
    <span v-else class="size-2 shrink-0 rounded-full bg-current" :class="toneClass" aria-hidden="true" />
    <span class="line-clamp-2 min-w-0 flex-1 text-sm" :class="toneClass">{{ banner.text }}</span>
    <span v-if="waited" class="shrink-0 text-xs tabular-nums text-fg-subtle">{{ waited }}</span>
    <div class="flex shrink-0 items-center gap-2">
      <BaseButton v-if="gates.canContinue" size="sm" title="跳过未回应的玩家，让 KP 继续推进剧情" @click="emit('continue')">
        <FastForward :size="16" :stroke-width="1.75" />
        {{ continueLabel(room) }}
      </BaseButton>
      <BaseButton v-if="gates.canStop" variant="danger" size="sm" title="打断 KP 当前的发言，本周期已发布的内容会保留" @click="emit('stop')">
        <OctagonX :size="16" :stroke-width="1.75" />
        打断 KP
      </BaseButton>
    </div>
  </div>
</template>

<style scoped>
@media (prefers-reduced-motion: no-preference) {
  .typing-dot {
    animation: typing 1.35s ease-in-out infinite;
  }
  .typing-dot:nth-child(2) {
    animation-delay: 0.15s;
  }
  .typing-dot:nth-child(3) {
    animation-delay: 0.3s;
  }
}
@keyframes typing {
  0%, 60%, 100% {
    opacity: 0.4;
  }
  30% {
    transform: translateY(-3px);
    opacity: 1;
  }
}
</style>
