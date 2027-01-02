<script setup lang="ts">
import { Info, ListChecks } from '@lucide/vue'
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import type { OnlineModule } from '@/api/adminTypesOnline'
import { api } from '@/api/client'
import OnlineBrowsePanel from '@/components/admin/online/OnlineBrowsePanel.vue'
import OnlineModuleDetailModal from '@/components/admin/online/OnlineModuleDetailModal.vue'
import OnlineModuleList from '@/components/admin/online/OnlineModuleList.vue'
import { RIGHTS_NOTICE } from '@/components/admin/online/onlineModules'
import { errMsg } from '@/components/admin/shared/errMsg'
import { usePagedList } from '@/components/admin/shared/pagedList'
import { useToastRun } from '@/components/admin/shared/useToastRun'
import BaseButton from '@/components/base/BaseButton.vue'
import TabBar from '@/components/base/TabBar.vue'
import { useOnlineTasksStore } from '@/stores/onlineTasks'
import { useUiStore } from '@/stores/ui'

const BASE = '/api/admin/online-modules'
const SECTIONS = [
  { key: 'browse', label: '浏览线上' },
  { key: 'local', label: '已下载' },
]

const ui = useUiStore()
const router = useRouter()
const tasks = useOnlineTasksStore()
const run = useToastRun()
const list = usePagedList<OnlineModule>(BASE)

const section = ref<'browse' | 'local'>('browse')
const browse = ref<InstanceType<typeof OnlineBrowsePanel> | null>(null)
const detailId = ref<number | null>(null)
const detailOpen = ref(false)
const clearing = ref(false)

// NOTE: 下载、上传提取和编译都在后台跑，结果经 WebSocket 推送：每次变化同步浏览区的状态标签，任务结束时再刷新本地列表
const offChange = tasks.onChange(({ module, settled }) => {
  browse.value?.applyModule(module)
  if (settled) void run(() => list.load(list.page.value))
})

// NOTE: 下载失败时服务端已移除条目：浏览区还原成可重新下载并显示原因，本地列表刷新，打开着的详情关掉
const offFailed = tasks.onDownloadFailed((failure) => {
  browse.value?.applyDownloadFailed(failure)
  if (detailId.value === failure.id) detailOpen.value = false
  void run(() => list.load(list.page.value))
})

onMounted(() => {
  tasks.acquire()
  void run(() => list.load())
})
onBeforeUnmount(() => {
  offChange()
  offFailed()
  tasks.release()
})

// 浏览区用 v-show 保留搜索词和页码；本地列表每次切回来都刷新，才能看到刚下载的条目
watch(section, (s) => {
  if (s === 'local') void run(() => list.load(list.page.value))
})

// NOTE: 清空回执与 WebSocket 推送共用同一组编号，只在首次收到时刷新列表。
watch(() => tasks.clearedIds.size, (count) => {
  if (count) void run(() => list.load(1))
})

function openDetail(id: number) {
  detailId.value = id
  detailOpen.value = true
}

// 弹窗里的下载/放行/上传/编译都会改变本地条目：同步浏览区的状态标签并刷新本地列表
function onChanged(m: OnlineModule) {
  browse.value?.applyModule(m)
  void run(() => list.load(list.page.value))
}

async function clearAll() {
  if (clearing.value || !list.total.value) return
  const confirmed = await ui.confirm(
    `确认清空所有线上模组？将永久删除全部页面的下载记录（当前共 ${list.total.value} 个）、暂存原件、提取的文档和编译日志。已发布的模组和房间不受影响。`,
    { danger: true, confirmText: '清空' },
  )
  if (!confirmed) return
  clearing.value = true
  try {
    const { count, ids } = await api<{ count: number; ids: number[] }>('DELETE', BASE)
    tasks.applyCleared(ids)
    ui.toast(`已清空 ${count} 个线上模组`)
    if (!count) await list.load(1)
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    clearing.value = false
  }
}

async function remove(m: OnlineModule) {
  if (!(await ui.confirm(`确认删除「${m.title}」及其提取的文档？已编译入库的模组不受影响。`, { danger: true, confirmText: '删除' }))) return
  try {
    await api('DELETE', `${BASE}/${m.id}`)
    ui.toast('已删除')
    browse.value?.applyDeleted(new Set([m.id]))
    if (detailId.value === m.id) detailOpen.value = false
    await list.reloadAfterDelete()
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  }
}
</script>

<template>
  <div class="space-y-5">
    <div class="flex items-start gap-2 rounded-lg border border-warning/40 bg-warning/10 px-4 py-3" role="note">
      <Info :size="16" :stroke-width="1.75" class="mt-0.5 shrink-0 text-warning" />
      <p class="text-sm text-fg">{{ RIGHTS_NOTICE }}</p>
    </div>

    <div class="flex items-end gap-3">
      <TabBar v-model="section" :tabs="SECTIONS" class="min-w-0 flex-1" />
      <BaseButton variant="secondary" size="sm" @click="router.push({ name: 'admin-online-tasks' })">
        <ListChecks :size="16" :stroke-width="1.75" />
        任务进度
      </BaseButton>
    </div>
    <OnlineBrowsePanel v-show="section === 'browse'" ref="browse" @open="openDetail" />
    <OnlineModuleList
      v-if="section === 'local'"
      :items="list.items.value"
      :page="list.page.value"
      :page-size="list.pageSize.value"
      :total="list.total.value"
      :total-pages="list.totalPages.value"
      :clearing="clearing"
      @goto="(p) => run(() => list.setPage(p))"
      @refresh="run(() => list.load(list.page.value))"
      @page-size="(n) => run(() => list.changePageSize(n))"
      @view="openDetail"
      @delete="remove"
      @clear="clearAll"
    />

    <OnlineModuleDetailModal :open="detailOpen" :module-id="detailId" @close="detailOpen = false" @changed="onChanged" />
  </div>
</template>
