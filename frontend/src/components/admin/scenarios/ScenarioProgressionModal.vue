<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { AdminScenario } from '@/api/adminTypesContent'
import { api } from '@/api/client'
import { errMsg } from '@/components/admin/shared/errMsg'
import BaseButton from '@/components/base/BaseButton.vue'
import BaseInput from '@/components/base/BaseInput.vue'
import BaseModal from '@/components/base/BaseModal.vue'
import BaseSelect from '@/components/base/BaseSelect.vue'
import BaseTextarea from '@/components/base/BaseTextarea.vue'
import EmptyState from '@/components/base/EmptyState.vue'
import FormField from '@/components/base/FormField.vue'
import TabBar from '@/components/base/TabBar.vue'
import { useUiStore } from '@/stores/ui'
import { draftRule, revisionDraft, revisionIssue, revisionPayload } from './scenarioProgression'

const props = defineProps<{ open: boolean; scenario: AdminScenario | null }>()
const emit = defineEmits<{ close: []; saved: [] }>()
const ui = useUiStore()
const saving = ref(false)
const draft = ref(revisionDraft(null))
const tab = ref('scenes')
const sceneIndex = ref(0)
const clueIndex = ref(0)
const scene = computed(() => tab.value === 'scenes' ? draft.value.scenes[sceneIndex.value] : undefined)
const clue = computed(() => tab.value === 'clues' ? draft.value.clues[clueIndex.value] : undefined)
const entry = computed(() => scene.value ?? clue.value)
const triggers = computed({
  get: () => scene.value?.triggers.join('\n') ?? '',
  set: (text: string) => {
    if (scene.value) scene.value.triggers = text.split('\n')
  },
})

watch(
  () => props.open ? props.scenario : null,
  (source) => {
    draft.value = revisionDraft(source)
    tab.value = !draft.value.scenes.length && draft.value.clues.length ? 'clues' : 'scenes'
    sceneIndex.value = 0
    clueIndex.value = 0
  },
  { immediate: true },
)

function close() {
  if (!saving.value) emit('close')
}

async function save() {
  if (saving.value || !props.scenario || props.scenario.source_backed) return
  const payload = revisionPayload(draft.value)
  const problem = revisionIssue(payload)
  if (problem) {
    if (problem.scene !== undefined) {
      tab.value = 'scenes'
      sceneIndex.value = problem.scene
    } else if (problem.clue !== undefined) {
      tab.value = 'clues'
      clueIndex.value = problem.clue
    }
    ui.toast(problem.message, 'error')
    return
  }
  saving.value = true
  try {
    await api('POST', `/api/admin/scenarios/${props.scenario.id}/revisions`, payload)
    ui.toast('已另存新版模组《' + payload.name + '》')
    emit('saved')
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <BaseModal :open="open && !scenario?.source_backed" title="编辑场景与自动进度" max-width="max-w-2xl" @close="close">
    <form id="scenario-revision" @submit.prevent="save">
      <fieldset :disabled="saving" class="min-w-0 space-y-4">
        <p class="text-sm leading-relaxed text-fg-muted">
          另存新版会创建独立模组，不会修改原模组《{{ scenario?.name }}》，也不影响已有房间。
        </p>
        <FormField label="新版模组名称 *" hint="请使用未被占用的名称。">
          <BaseInput id="revision-name" v-model="draft.name" />
        </FormField>
        <TabBar v-model="tab" :tabs="[
          { key: 'scenes', label: `场景（${draft.scenes.length}）` },
          { key: 'clues', label: `线索（${draft.clues.length}）` },
        ]" />
        <template v-if="scene">
          <FormField label="选择场景">
            <BaseSelect id="revision-scene" v-model="sceneIndex">
              <option v-for="(s, i) in draft.scenes" :key="i" :value="i">
                {{ i + 1 }}. {{ s.name || s.id }}{{ s.rule ? ' · 已配置规则' : '' }}
              </option>
            </BaseSelect>
          </FormField>
          <div class="grid gap-3 sm:grid-cols-2">
            <FormField label="场景名称 *">
              <BaseInput id="scene-name" v-model="scene.name" />
            </FormField>
            <FormField label="场景 ID *" hint="模组内唯一，供 KP 登记地点。">
              <BaseInput id="scene-id" v-model="scene.id" />
            </FormField>
          </div>
          <FormField label="场景描述">
            <BaseTextarea id="scene-description" v-model="scene.description" :rows="4" />
          </FormField>
          <FormField label="文字提示" hint="每行一条，仅供 KP 参考，不会自动生效。">
            <BaseTextarea id="scene-triggers" v-model="triggers" :rows="2" />
          </FormField>
        </template>
        <template v-else-if="clue">
          <FormField label="选择线索">
            <BaseSelect id="revision-clue" v-model="clueIndex">
              <option v-for="(c, i) in draft.clues" :key="i" :value="i">
                {{ i + 1 }}. {{ c.rule ? '已配置规则 · ' : '' }}{{ c.summary || c.source }}
              </option>
            </BaseSelect>
          </FormField>
          <div class="space-y-1 rounded-lg bg-surface-2 p-3 text-sm leading-relaxed break-words text-fg">
            <p v-if="clue.source" class="text-xs text-fg-subtle">来源：{{ clue.source }}</p>
            <p>{{ clue.summary }}</p>
          </div>
        </template>
        <EmptyState v-else>{{ tab === 'scenes' ? '暂无场景' : '暂无线索' }}</EmptyState>

        <section v-if="entry" class="space-y-3 rounded-lg border border-line p-3">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h3 class="text-sm font-semibold text-accent">自动进度 · {{ scene ? '首次进入' : '首次揭示' }}</h3>
            <BaseButton v-if="entry.rule" variant="danger" size="sm" @click="entry.rule = null">删除规则</BaseButton>
            <BaseButton v-else variant="secondary" size="sm" @click="entry.rule = draftRule()">添加规则</BaseButton>
          </div>
          <p v-if="scene" class="text-xs leading-relaxed text-fg-muted">
            全队首次进入时检查全部前置标记，成功后设置标记或提醒 KP。KP 可注明已成功的变通办法放行，不补发缺少的标记。三项至少填一项。
          </p>
          <p v-else class="text-xs leading-relaxed text-fg-muted">KP 首次登记这条公开线索时，全队获得标记或 KP 收到提醒。玩家笔记不会触发规则。两项至少填一项。</p>
          <template v-if="entry.rule">
            <p class="text-xs text-fg-subtle">规则标识和标记限 1–64 个中英文字符、数字、点、下划线或短横线。多个标记用逗号分隔。</p>
            <FormField v-if="scene" label="前置标记" hint="每个标记都要能通过揭示线索或进入其他场景获得。">
              <BaseInput id="rule-requires" v-model="entry.rule.requires" placeholder="留空表示无前置条件" />
            </FormField>
            <FormField v-else label="线索规则标识 *">
              <BaseInput id="rule-id" v-model="entry.rule.id" placeholder="例如：书房.旧信" />
            </FormField>
            <FormField label="设置标记">
              <BaseInput id="rule-flags" v-model="entry.rule.flags" placeholder="例如：获得钥匙，发现暗门" />
            </FormField>
            <FormField label="KP 提醒" hint="最多 1000 字。">
              <BaseTextarea id="rule-note" v-model="entry.rule.note" :rows="3" />
            </FormField>
          </template>
        </section>
      </fieldset>
    </form>
    <template #footer>
      <div class="flex justify-end gap-2">
        <BaseButton variant="ghost" :disabled="saving" @click="close">取消</BaseButton>
        <BaseButton type="submit" form="scenario-revision" :loading="saving">另存新版</BaseButton>
      </div>
    </template>
  </BaseModal>
</template>
