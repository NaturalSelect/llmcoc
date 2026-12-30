<script setup lang="ts">
import { X } from '@lucide/vue'
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'

const props = withDefaults(
  defineProps<{
    open: boolean
    title?: string
    maxWidth?: string
    zIndex?: number
  }>(),
  { title: '', maxWidth: 'max-w-lg', zIndex: 50 },
)
const emit = defineEmits<{ close: [] }>()

const panel = ref<HTMLElement | null>(null)
let opener: HTMLElement | null = null

function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape') emit('close')
}

// NOTE: 打开时记住触发元素，关闭后把焦点还给它，键盘用户不会丢失位置
watch(
  () => props.open,
  async (open) => {
    if (open) {
      opener = document.activeElement as HTMLElement | null
      document.addEventListener('keydown', onKey)
      await nextTick()
      panel.value?.focus()
    } else {
      document.removeEventListener('keydown', onKey)
      opener?.focus?.()
      opener = null
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => document.removeEventListener('keydown', onKey))
</script>

<template>
  <Teleport to="body">
    <div
      v-if="open"
      class="fixed inset-0 flex items-center justify-center bg-bg/80 p-4 backdrop-blur-sm"
      :style="{ zIndex }"
      @click.self="emit('close')"
    >
      <div
        ref="panel"
        tabindex="-1"
        role="dialog"
        aria-modal="true"
        :aria-label="title || undefined"
        class="flex max-h-[90vh] w-full flex-col overflow-hidden rounded-2xl border border-line-strong bg-surface shadow-panel outline-none"
        :class="maxWidth"
      >
        <header v-if="title" class="flex shrink-0 items-center justify-between gap-3 border-b border-line bg-linear-to-r from-surface-3 to-surface px-5 py-3.5">
          <h2 class="min-w-0 font-prose text-lg font-bold break-words text-accent-strong">{{ title }}</h2>
          <button
            type="button"
            class="shrink-0 rounded-md p-1 text-fg-subtle transition hover:bg-surface-3 hover:text-fg"
            aria-label="关闭"
            @click="emit('close')"
          >
            <X :size="18" :stroke-width="1.75" />
          </button>
        </header>
        <div class="min-h-0 flex-1 overflow-y-auto p-5">
          <slot />
        </div>
        <footer v-if="$slots.footer" class="shrink-0 border-t border-line bg-surface px-5 py-3.5">
          <slot name="footer" />
        </footer>
      </div>
    </div>
  </Teleport>
</template>
