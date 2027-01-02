<script setup lang="ts">
import { Download, ExternalLink, Eye, Search, TriangleAlert } from '@lucide/vue'
import { onMounted, reactive, ref, watch } from 'vue'
import type { BrowseItem, BrowsePage, DownloadFailure, OnlineModule } from '@/api/adminTypesOnline'
import { api } from '@/api/client'
import PagerHeader from '@/components/admin/shared/PagerHeader.vue'
import { errMsg } from '@/components/admin/shared/errMsg'
import BaseButton from '@/components/base/BaseButton.vue'
import BaseInput from '@/components/base/BaseInput.vue'
import EmptyState from '@/components/base/EmptyState.vue'
import PaginationBar from '@/components/base/PaginationBar.vue'
import PaperCard from '@/components/base/PaperCard.vue'
import Skeleton from '@/components/base/Skeleton.vue'
import StampBadge from '@/components/base/StampBadge.vue'
import { useOnlineTasksStore } from '@/stores/onlineTasks'
import { useUiStore } from '@/stores/ui'
import {
  DOWNLOAD_FAILED_HINT,
  DOWNLOAD_RETRY_HINT,
  cnmodsByline,
  cnmodsMetaLine,
  isCompiling,
  opinionText,
  safeUrl,
  statusLabel,
  statusTone,
  toCnmodsItem,
} from './onlineModules'

const BASE = '/api/admin/online-modules'

const emit = defineEmits<{ open: [id: number] }>()
const ui = useUiStore()
const tasks = useOnlineTasksStore()

const keyword = ref('')
// 翻页和刷新沿用已提交的搜索词，输入框里还没提交的内容不生效
const appliedTitle = ref('')
const items = ref<BrowseItem[]>([])
const page = ref(1)
const totalPages = ref(1)
const total = ref(0)
const loading = ref(false)
const loadError = ref('')
// NOTE: 只防 POST 本身的重复点击（接口立即返回 202）；下载是否还在进行看 item.local.status
const downloading = reactive(new Set<string>())
// NOTE: 下载失败的原因，按来源条目 id 存放；结果经 WebSocket 到达：失败条目被服务端移除时由 applyDownloadFailed 写入，
// 遗留的 failed 记录（还留在库里）由 applyModule 写入
const failures = reactive<Record<string, string>>({})

// 快速翻页时较早发出的请求可能后返回，只采用最后一次的结果
let latest = 0

async function load(p: number = page.value): Promise<void> {
  const seq = ++latest
  loading.value = true
  loadError.value = ''
  const query = `?page=${encodeURIComponent(p)}` + (appliedTitle.value ? `&title=${encodeURIComponent(appliedTitle.value)}` : '')
  try {
    const resp = await api<BrowsePage>('GET', `${BASE}/browse${query}`)
    if (seq !== latest) return
    items.value = resp.items || []
    removeCleared()
    page.value = Math.max(1, Number(resp.page || p))
    totalPages.value = Math.max(1, Number(resp.total_pages || 1))
    total.value = Math.max(0, Number(resp.total_elements || 0))
  } catch (e) {
    if (seq !== latest) return
    loadError.value = errMsg(e)
    ui.toast(loadError.value, 'error')
  } finally {
    if (seq === latest) loading.value = false
  }
}

function goto(p: number) {
  void load(Math.min(Math.max(1, p), totalPages.value))
}

function search() {
  appliedTitle.value = keyword.value.trim()
  void load(1)
}

// 本地条目的状态变化（下载、放行、上传、编译）同步到列表行，不重新请求来源站
function applyModule(m: OnlineModule): void {
  if (tasks.clearedIds.has(m.id)) return
  for (const it of items.value) {
    if (it.keyId !== m.source_key) continue
    it.local = { id: m.id, status: m.status, scenario_id: m.scenario_id, stage: m.stage }
    if (m.status === 'failed') failures[it.keyId] = m.error
    else delete failures[it.keyId]
  }
}

// NOTE: 失败的下载不留记录，列表行回到未下载状态（按钮是「下载」），只显示失败原因
function applyDownloadFailed(f: DownloadFailure): void {
  for (const it of items.value) {
    if (it.keyId !== f.source_key) continue
    it.local = null
    failures[it.keyId] = f.error
  }
}

function applyDeleted(ids: ReadonlySet<number>): void {
  for (const it of items.value) {
    if (it.local && ids.has(it.local.id)) {
      it.local = null
      delete failures[it.keyId]
    }
  }
}

function removeCleared(): void {
  applyDeleted(tasks.clearedIds)
}

watch(() => tasks.clearedIds.size, removeCleared)

async function download(item: BrowseItem) {
  if (busy(item)) return
  downloading.add(item.keyId)
  delete failures[item.keyId]
  try {
    const m = await api<OnlineModule>('POST', `${BASE}/download`, toCnmodsItem(item))
    // NOTE: 失败得很快时失败帧可能比 202 先到，此时条目已被移除，不能再按 202 把它标成下载中
    if (item.keyId in failures || tasks.clearedIds.has(m.id)) return
    applyModule(m)
    ui.toast(`已开始下载：${item.title}，可在「任务进度」页查看`)
  } catch (e) {
    // 409：该条目已有下载在进行，后端消息原样提示
    ui.toast(errMsg(e), 'error')
  } finally {
    downloading.delete(item.keyId)
  }
}

function busy(item: BrowseItem): boolean {
  return downloading.has(item.keyId) || item.local?.status === 'downloading'
}

// NOTE: 编译期间条目已有提取好的正文，状态却是 downloading；这时不能显示「下载中…」按钮，和 extracted 一样隐藏
function compiling(item: BrowseItem): boolean {
  return isCompiling(item.local?.status, item.local?.stage)
}

function downloadLabel(item: BrowseItem): string {
  if (busy(item)) return '下载中…'
  return item.local?.status === 'failed' ? '重新下载' : '下载'
}

function showFailure(item: BrowseItem): boolean {
  return item.keyId in failures || item.local?.status === 'failed'
}

// NOTE: 遗留的 failed 记录还能手动上传；新的失败不留记录，只能重新下载
function failureHint(item: BrowseItem): string {
  return item.local?.status === 'failed' ? DOWNLOAD_FAILED_HINT : DOWNLOAD_RETRY_HINT
}

onMounted(() => void load(1))

defineExpose({ applyModule, applyDeleted, applyDownloadFailed, reload: () => load() })
</script>

<template>
  <PaperCard>
    <PagerHeader
      unit="个"
      bottom-nav
      :page="page"
      :total-pages="totalPages"
      :total="total"
      @prev="goto(page - 1)"
      @next="goto(page + 1)"
      @refresh="load()"
    >
      <template #before>
        <form class="flex items-center gap-2" @submit.prevent="search">
          <div class="w-56">
            <BaseInput v-model="keyword" type="search" placeholder="按标题搜索" aria-label="按标题搜索" />
          </div>
          <BaseButton type="submit" variant="secondary" size="sm" :disabled="loading">
            <Search :size="16" :stroke-width="1.75" />
            搜索
          </BaseButton>
        </form>
      </template>
    </PagerHeader>

    <div v-if="loading && items.length === 0" class="space-y-2" aria-busy="true">
      <Skeleton class="h-20" />
      <Skeleton class="h-20" />
      <Skeleton class="h-20" />
    </div>
    <EmptyState v-else-if="items.length === 0">
      {{ loadError ? '加载失败：' + loadError : '没有找到模组' }}
    </EmptyState>
    <ul v-else class="space-y-2 transition-opacity" :class="{ 'opacity-60': loading }">
      <li v-for="item in items" :key="item.keyId" class="rounded-lg bg-surface-2 px-3 py-3">
        <div class="flex items-start gap-3">
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-center gap-2">
              <p class="truncate text-sm font-medium text-fg">{{ item.title }}</p>
              <StampBadge :tone="statusTone(item.local?.status, item.local?.scenario_id, item.local?.stage)">
                {{ statusLabel(item.local?.status, item.local?.scenario_id, item.local?.stage) }}
              </StampBadge>
              <StampBadge v-if="item.moduleType">{{ item.moduleType }}</StampBadge>
            </div>
            <p v-if="cnmodsByline(item)" class="mt-0.5 text-xs text-fg-subtle">{{ cnmodsByline(item) }}</p>
            <p v-if="cnmodsMetaLine(item)" class="mt-0.5 text-xs tabular-nums text-fg-subtle">{{ cnmodsMetaLine(item) }}</p>
            <p v-if="opinionText(item.opinion)" class="mt-1 line-clamp-2 text-xs break-words text-fg-muted">{{ opinionText(item.opinion) }}</p>
          </div>
          <div class="flex shrink-0 items-center gap-2">
            <BaseButton v-if="item.local?.status !== 'extracted' && !compiling(item)" size="sm" :loading="busy(item)" @click="download(item)">
              <Download v-if="!busy(item)" :size="16" :stroke-width="1.75" />
              {{ downloadLabel(item) }}
            </BaseButton>
            <BaseButton v-if="item.local" variant="ghost" size="sm" @click="emit('open', item.local.id)">
              <Eye :size="16" :stroke-width="1.75" />
              详情
            </BaseButton>
          </div>
        </div>

        <div v-if="showFailure(item)" class="mt-3 rounded-lg border border-danger/40 bg-danger/10 p-3" role="alert">
          <p class="flex items-center gap-1.5 text-sm text-fg">
            <TriangleAlert :size="16" :stroke-width="1.75" class="shrink-0 text-danger" />
            {{ failureHint(item) }}
          </p>
          <p v-if="failures[item.keyId]" class="mt-1 text-xs break-words text-fg-muted">{{ failures[item.keyId] }}</p>
          <a
            v-if="safeUrl(item.url)"
            :href="safeUrl(item.url)"
            target="_blank"
            rel="noopener noreferrer"
            class="mt-2 inline-flex items-center gap-1 text-sm text-accent hover:text-accent-strong hover:underline"
          >
            <ExternalLink :size="14" :stroke-width="1.75" />
            打开分享页
          </a>
        </div>
      </li>
    </ul>
    <PaginationBar :page="page" :total-pages="totalPages" jump @update:page="goto" />
  </PaperCard>
</template>
