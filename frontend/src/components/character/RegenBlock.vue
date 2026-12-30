<script setup lang="ts">
import { RefreshCw } from '@lucide/vue'
import BaseButton from '@/components/base/BaseButton.vue'
import BaseInput from '@/components/base/BaseInput.vue'
import CharacterSection from './CharacterSection.vue'
import { regenTitle, type RegenSpec } from './characterLogic'

defineProps<{ spec: RegenSpec; text: string; cost: number; coins: number; busy: boolean }>()
const guidance = defineModel<string>('guidance', { required: true })
const emit = defineEmits<{ regen: [] }>()
</script>

<template>
  <CharacterSection :title="spec.heading">
    <p class="font-prose text-prose whitespace-pre-wrap wrap-anywhere text-fg">{{ text }}</p>
    <div class="mt-3 flex flex-wrap items-center gap-2">
      <BaseInput v-model="guidance" maxlength="200" class="min-w-0 flex-[1_1_15rem]" :placeholder="spec.placeholder" :aria-label="`${spec.heading}指导`" />
      <BaseButton size="sm" variant="secondary" :loading="busy" :disabled="busy || coins < cost" :title="regenTitle(spec, cost, coins)" @click="emit('regen')">
        <template v-if="busy">生成中…</template>
        <template v-else>
          <RefreshCw :size="16" :stroke-width="1.75" />
          重新生成 -{{ cost }}
        </template>
      </BaseButton>
    </div>
  </CharacterSection>
</template>
