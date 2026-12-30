<script setup lang="ts">
import { ChevronDown } from '@lucide/vue'
import { ref, useId } from 'vue'
import SectionHeading from '@/components/base/SectionHeading.vue'

const props = defineProps<{ title: string; count?: number; initiallyCollapsed?: boolean }>()
const expanded = ref(!props.initiallyCollapsed)
const panelId = useId()
</script>

<template>
  <section class="border-t border-line">
    <SectionHeading>
      <button
        type="button"
        class="flex w-full items-center gap-2 rounded-md py-3 text-left transition hover:text-accent focus-visible:outline-2 focus-visible:outline-accent"
        :aria-expanded="expanded"
        :aria-controls="panelId"
        @click="expanded = !expanded"
      >
        <span class="size-1.5 shrink-0 rotate-45 border border-accent/80" :class="expanded ? 'bg-accent' : ''" aria-hidden="true" />
        {{ title }}
        <span v-if="count != null" class="rounded-full bg-surface-3 px-2 py-0.5 text-xs font-normal tabular-nums text-fg-muted">{{ count }}</span>
        <ChevronDown :size="16" class="ml-auto text-fg-muted transition-transform" :class="expanded ? '' : '-rotate-90'" aria-hidden="true" />
      </button>
    </SectionHeading>
    <div :id="panelId" :hidden="!expanded" class="pb-4">
      <slot v-if="expanded" />
    </div>
  </section>
</template>
