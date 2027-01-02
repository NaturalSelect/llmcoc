<script setup lang="ts">
import { onMounted, ref } from 'vue'
import type { AdminScenario, ScenarioGenerationLog } from '@/api/adminTypesContent'
import { api } from '@/api/client'
import ScenarioCreateCard from '@/components/admin/scenarios/ScenarioCreateCard.vue'
import ScenarioGenerationLogModal from '@/components/admin/scenarios/ScenarioGenerationLogModal.vue'
import ScenarioListPanel from '@/components/admin/scenarios/ScenarioListPanel.vue'
import ScenarioProgressionModal from '@/components/admin/scenarios/ScenarioProgressionModal.vue'
import { errMsg } from '@/components/admin/shared/errMsg'
import { usePagedList } from '@/components/admin/shared/pagedList'
import { useToastRun } from '@/components/admin/shared/useToastRun'
import ScenarioDetailModal from '@/components/scenario/ScenarioDetailModal.vue'
import { useUiStore } from '@/stores/ui'

const ui = useUiStore()
const run = useToastRun()
const list = usePagedList<AdminScenario>('/api/admin/scenarios')

const editing = ref<AdminScenario | null>(null)
const viewing = ref<AdminScenario | null>(null)
const detailOpen = ref(false)

const logOpen = ref(false)
const logLoading = ref(false)
const genLog = ref<ScenarioGenerationLog | null>(null)

onMounted(() => run(() => list.load()))

// NOTE: 新模组按创建时间倒序排在最前，生成、导入、编译和另存后都回到第 1 页。
const reloadFirstPage = () => list.load(1)

function onRevisionSaved() {
  editing.value = null
  return run(reloadFirstPage)
}

function edit(s: AdminScenario) {
  if (!s.source_backed) editing.value = s
}

function view(s: AdminScenario) {
  viewing.value = s
  detailOpen.value = true
}

async function viewLog(s: AdminScenario) {
  if (!s?.id) return
  genLog.value = {
    scenario_id: s.id,
    scenario_name: s.name || '',
    has_log: false,
    log_text: '',
    has_story: false,
    story_document: '',
  }
  logLoading.value = true
  logOpen.value = true
  try {
    const resp = await api<ScenarioGenerationLog>('GET', '/api/admin/scenarios/' + s.id + '/generation-log')
    genLog.value = resp || genLog.value
  } catch (e) {
    ui.toast(errMsg(e), 'error')
    logOpen.value = false
  }
  logLoading.value = false
}

async function remove(id: number) {
  if (!(await ui.confirm('确认删除该模组？此操作不可逆。', { danger: true, confirmText: '删除' }))) return
  try {
    await api('DELETE', '/api/scenarios/' + id)
    ui.toast('模组已删除')
    await list.reloadAfterDelete()
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  }
}

async function clearAll() {
  if (!(await ui.confirm('确认清空所有模组？此操作不可逆，将删除全部已有模组。', { danger: true, confirmText: '清空' }))) return
  try {
    await api('DELETE', '/api/scenarios')
    ui.toast('模组已清空')
    await list.load(1)
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  }
}
</script>

<template>
  <div class="space-y-5">
    <ScenarioListPanel
      :items="list.items.value"
      :page="list.page.value"
      :page-size="list.pageSize.value"
      :total="list.total.value"
      :total-pages="list.totalPages.value"
      @prev="run(list.prev)"
      @next="run(list.next)"
      @refresh="run(() => list.load(list.page.value))"
      @page-size="(n) => run(() => list.changePageSize(n))"
      @clear="clearAll"
      @view="view"
      @edit="edit"
      @log="viewLog"
      @delete="remove"
    />
    <ScenarioCreateCard :reload="reloadFirstPage" />

    <ScenarioDetailModal :open="detailOpen" :scenario="viewing" @close="detailOpen = false" />
    <ScenarioProgressionModal :open="editing !== null" :scenario="editing" @close="editing = null" @saved="onRevisionSaved" />
    <ScenarioGenerationLogModal :open="logOpen" :loading="logLoading" :log="genLog" @close="logOpen = false" />
  </div>
</template>
