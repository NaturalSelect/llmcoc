<script setup lang="ts">
import { MoonStar } from '@lucide/vue'
</script>

<template>
  <div class="flex flex-col items-center gap-3 rounded-xl border border-dashed border-line-strong bg-surface/80 px-6 py-10 text-center">
    <MoonStar :size="32" :stroke-width="1.5" class="text-accent" aria-hidden="true" />
    <p class="text-sm text-fg-muted"><slot /></p>
    <div v-if="$slots.action"><slot name="action" /></div>
  </div>
</template>
