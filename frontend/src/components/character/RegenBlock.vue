<script setup lang="ts">
import { RefreshCw } from '@lucide/vue'
import { computed, useId } from 'vue'
import BaseButton from '@/components/base/BaseButton.vue'
import BaseTextarea from '@/components/base/BaseTextarea.vue'
import CharacterSection from './CharacterSection.vue'
import { regenTitle, type RegenSpec } from './characterLogic'

const props = defineProps<{ spec: RegenSpec; text: string; guidanceLimit: number; cost: number; coins: number; busy: boolean }>()
const guidance = defineModel<string>('guidance', { required: true })
const emit = defineEmits<{ regen: [] }>()
const countId = useId()
const count = computed(() => [...guidance.value.trim()].length)
const overLimit = computed(() => count.value > props.guidanceLimit)
</script>

<template>
  <CharacterSection :title="spec.heading">
    <p class="font-prose text-prose whitespace-pre-wrap wrap-anywhere text-fg">{{ text }}</p>
    <BaseTextarea
      v-model="guidance"
      rows="3"
      class="mt-3 block"
      :placeholder="spec.placeholder"
      :aria-label="`${spec.heading}指导`"
      :aria-describedby="countId"
      :aria-invalid="overLimit"
    />
    <div class="mt-2 flex flex-wrap items-center justify-between gap-2">
      <span :id="countId" class="text-xs tabular-nums" :class="overLimit ? 'text-danger' : 'text-fg-subtle'">
        {{ count }}/{{ guidanceLimit }} 字<span v-if="overLimit">，请删减 {{ count - guidanceLimit }} 字</span>
      </span>
      <BaseButton
        size="sm"
        variant="secondary"
        :loading="busy"
        :disabled="overLimit || coins < cost"
        :title="regenTitle(spec, cost, coins)"
        @click="emit('regen')"
      >
        <template v-if="busy">生成中…</template>
        <template v-else>
          <RefreshCw :size="16" :stroke-width="1.75" />
          重新生成 -{{ cost }}
        </template>
      </BaseButton>
    </div>
  </CharacterSection>
</template>
