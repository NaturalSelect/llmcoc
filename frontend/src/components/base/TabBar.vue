<script setup lang="ts">
defineProps<{ tabs: Array<{ key: string; label: string }> }>()
const model = defineModel<string>({ required: true })
</script>

<template>
  <div class="flex gap-1 overflow-x-auto overflow-y-hidden shadow-[inset_0_-1px_0_var(--color-line)]" role="tablist">
    <button
      v-for="t in tabs"
      :key="t.key"
      type="button"
      role="tab"
      :aria-selected="model === t.key"
      class="shrink-0 rounded-t-lg border-b-2 px-3.5 py-2.5 text-sm font-medium transition"
      :class="model === t.key ? 'border-accent bg-accent/10 text-accent-strong' : 'border-transparent text-fg-muted hover:bg-surface-2 hover:text-fg'"
      @click="model = t.key"
    >
      {{ t.label }}
    </button>
  </div>
</template>
