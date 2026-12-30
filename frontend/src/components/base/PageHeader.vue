<script setup lang="ts">
defineProps<{ title: string; subtitle?: string }>()
</script>

<template>
  <div class="flex flex-wrap items-center justify-between gap-3">
    <div class="min-w-0">
      <h1 class="flex items-center gap-2 font-prose text-xl font-bold tracking-wide text-fg sm:text-2xl">
        <span class="lantern w-12 sm:w-14" aria-hidden="true" />
        {{ title }}
      </h1>
      <p v-if="subtitle" class="mt-1 text-sm text-fg-muted">{{ subtitle }}</p>
    </div>
    <div v-if="$slots.actions" class="flex max-w-full flex-wrap items-center gap-2">
      <slot name="actions" />
    </div>
  </div>
</template>
