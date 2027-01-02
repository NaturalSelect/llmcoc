<script setup lang="ts">
import { Download, ExternalLink, FileText, Hammer, RefreshCw, ShieldAlert, ShieldCheck, TriangleAlert, Upload } from '@lucide/vue'
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import type { OnlineCompileRequest, OnlineModule, OnlineModuleDetail, OnlineModuleDocumentFull } from '@/api/adminTypesOnline'
import { api, getBlob, postForm } from '@/api/client'
import { errMsg } from '@/components/admin/shared/errMsg'
import StreamLogBox from '@/components/admin/scenarios/StreamLogBox.vue'
import BaseButton from '@/components/base/BaseButton.vue'
import BaseFileInput from '@/components/base/BaseFileInput.vue'
import BaseInput from '@/components/base/BaseInput.vue'
import BaseModal from '@/components/base/BaseModal.vue'
import FormField from '@/components/base/FormField.vue'
import SectionHeading from '@/components/base/SectionHeading.vue'
import Skeleton from '@/components/base/Skeleton.vue'
import StampBadge from '@/components/base/StampBadge.vue'
import { useUiStore } from '@/stores/ui'
import { useOnlineTasksStore } from '@/stores/onlineTasks'
import OnlineTaskProgress from './OnlineTaskProgress.vue'
import { useNow } from './useNow'
import {
  ARCHIVE_EXTENSIONS,
  DOWNLOAD_FAILED_HINT,
  OCR_NOTICE,
  PREVIEW_RUNES,
  canSupplement,
  clipForDisplay,
  compileBlockReason,
  defaultDocument,
  formatBytes,
  formatTime,
  groupDocuments,
  isCompiling,
  isImageDocument,
  moduleMetaLine,
  opinionText,
  primaryBlockReason,
  safeUrl,
  splitByHits,
  statusLabel,
  statusTone,
  validateArchiveFile,
} from './onlineModules'

const BASE = '/api/admin/online-modules'

const props = defineProps<{ open: boolean; moduleId: number | null }>()
const emit = defineEmits<{ close: []; changed: [module: OnlineModule] }>()
const ui = useUiStore()
const tasks = useOnlineTasksStore()

const detail = ref<OnlineModuleDetail | null>(null)
const loading = ref(false)
const loadError = ref('')
const documentsHash = ref('')
const primaryId = ref<number | null>(null)
const supplementaryIds = ref<number[]>([])
const reviewed = ref(false)

// NOTE: 阅读材料不应改变已选主文档或把预览过的材料自动加入模组。
const previewId = ref<number | null>(null)
const texts = reactive<Record<number, string>>({})
const loadingDocId = ref<number | null>(null)
const textError = ref('')
const showFull = ref(false)

const overriding = ref(false)
const uploading = ref(false)
const downloading = ref(false)
// NOTE: 从点击（含 PDF 确认）到 POST 返回期间防重复提交；后台是否正在编译由模组状态决定。
const compileSubmitting = ref(false)
const compileName = ref('')
const fileInput = ref<InstanceType<typeof BaseFileInput> | null>(null)

// 切换条目或关闭弹窗后，较早发出的详情请求不能再覆盖当前内容
let loadSeq = 0

// NOTE: 详情接口只是打开那一刻的快照，之后的状态由 store 的 WebSocket 帧维护。这里取两者中更新的一份。
// 否则详情请求在途期间编译刚好结束时，结束帧会因为弹窗还没有详情而被丢掉，弹窗就会永远停在「编译中」
const mod = computed<OnlineModule | null>(() => {
  const d = detail.value?.module ?? null
  if (!d) return null
  const live = tasks.modules[d.id]
  return live && Date.parse(live.updated_at) >= Date.parse(d.updated_at) ? live : d
})
const docs = computed(() => detail.value?.documents ?? [])
const groups = computed(() => groupDocuments(docs.value))
const preview = computed(() => docs.value.find((d) => d.id === previewId.value))
const textLoading = computed(() => loadingDocId.value === preview.value?.id)
const archiveChanged = computed(() => mod.value?.archive_sha256 !== documentsHash.value)

// NOTE: 审阅清单和请求出自同一份选择。嵌入图随父文档一起审阅，但不单独提交 ID。
const selection = computed(() => {
  const main = groups.value.find(({ doc }) => doc.id === primaryId.value)
  const ids = new Set(supplementaryIds.value)
  const supplements = groups.value.filter(({ doc }) => ids.has(doc.id) && doc.id !== primaryId.value)
  const selected = main ? [main, ...supplements] : supplements
  const materials = selected.flatMap(({ doc, children }) => [doc, ...children])
  return {
    primary: main?.doc ?? null,
    supplementaryIds: supplements.map(({ doc }) => doc.id),
    materials,
    pdfs: materials.filter((d) => d.direct_pdf),
    hits: materials.filter((d) => d.license_hits?.length),
    archiveHash: documentsHash.value,
  }
})
const shareUrl = computed(() => safeUrl(mod.value?.share_url))
const opinion = computed(() => opinionText(mod.value?.meta?.opinion))
const metaLine = computed(() => moduleMetaLine(mod.value?.meta))
const overridden = computed(() => mod.value?.license_override_at != null)
// NOTE: 后台任务进行中（下载、上传后的提取、编译的 status 都是 downloading）：此时不能再上传或编译，耗时靠 now 每秒刷新（只在任务进行时才有定时器）
const taskRunning = computed(() => mod.value?.status === 'downloading')
const compiling = computed(() => isCompiling(mod.value?.status, mod.value?.stage))
const now = useNow(taskRunning)
// NOTE: 日志在 store 里，关掉弹窗、切换条目再回来都还在；必须经 computed 读取，compileLines 内部读了响应式版本号，新行到达时才会重算
const logLines = computed(() => (mod.value ? tasks.compileLines(mod.value.id) : []))
const showOverride = computed(() => mod.value?.status === 'extracted' && !archiveChanged.value && !overridden.value)

// NOTE: 即使先换选再换回，也不能复用之前的审阅或尚未完成的 PDF 确认。
watch([selection, archiveChanged, taskRunning, uploading], () => { reviewed.value = false }, { flush: 'sync' })

const blockReason = computed(() => {
  if (compiling.value) return null
  if (archiveChanged.value) return '文件已更换，请刷新详情后重新审阅'
  if (mod.value?.status === 'extracted' && !documentsHash.value) return '缺少归档校验值，请重新上传'
  const { primary, materials } = selection.value
  return compileBlockReason(mod.value, primary, materials)
})

const display = computed(() => {
  const d = preview.value
  if (!d) return { segments: [], clipped: false, isPreview: true }
  const full = showFull.value ? texts[d.id] : undefined
  const clip = clipForDisplay(full ?? d.preview ?? '')
  return { segments: splitByHits(clip.text, d.license_hits), clipped: clip.clipped, isPreview: full === undefined }
})

function isCurrent(id: number): boolean {
  return detail.value?.module.id === id
}

function resetState() {
  detail.value = null
  primaryId.value = null
  supplementaryIds.value = []
  previewId.value = null
  documentsHash.value = ''
  loadError.value = ''
  textError.value = ''
  showFull.value = false
  loadingDocId.value = null
  compileName.value = ''
  for (const k of Object.keys(texts)) delete texts[Number(k)]
}

// NOTE: WebSocket 仅更新模组状态，不带文档。必须保留详情响应里的哈希，不能拿新归档的哈希提交旧清单。
function applyDetail(d: OnlineModuleDetail, keepSelection: boolean) {
  const documents = d.documents || []
  const keep = keepSelection && documentsHash.value === d.module.archive_sha256
  detail.value = { module: d.module, documents }
  documentsHash.value = d.module.archive_sha256
  const main = documents.find((doc) => doc.id === primaryId.value)
  if (!keep || !main || primaryBlockReason(main)) primaryId.value = defaultDocument(documents)?.id ?? null
  const validSupplements = new Set(documents.filter(canSupplement).map((doc) => doc.id))
  supplementaryIds.value = keep
    ? supplementaryIds.value.filter((id) => id !== primaryId.value && validSupplements.has(id))
    : []
  if (!keep || !preview.value) {
    previewId.value = primaryId.value ?? documents[0]?.id ?? null
    showFull.value = false
    textError.value = ''
  }
  const alive = new Set(documents.map((x) => x.id))
  for (const k of Object.keys(texts)) if (!keep || !alive.has(Number(k))) delete texts[Number(k)]
}

async function loadDetail(id: number, keepSelection: boolean): Promise<void> {
  const seq = ++loadSeq
  const d = await api<OnlineModuleDetail>('GET', `${BASE}/${id}`)
  if (seq !== loadSeq) return
  applyDetail(d, keepSelection)
}

async function openDetail(id: number) {
  resetState()
  loading.value = true
  const seq = loadSeq + 1
  // NOTE: 刷新页面或换了一台设备后 store 里没有这个模组的日志，打开时补拉一次；失败不影响详情，也不等它
  void tasks.loadCompileLog(id)
  try {
    await loadDetail(id, false)
  } catch (e) {
    if (seq === loadSeq) loadError.value = errMsg(e)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

async function refresh() {
  const m = mod.value
  if (!m) return
  try {
    await loadDetail(m.id, true)
    if (detail.value) emit('changed', detail.value.module)
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  }
}

watch(
  () => [props.open, props.moduleId] as const,
  ([open, id]) => {
    loadSeq++
    if (open && id != null) void openDetail(id)
    else loading.value = false
  },
  { immediate: true },
)

watch(() => props.open && props.moduleId != null && tasks.clearedIds.has(props.moduleId), (cleared) => {
  if (!cleared) return
  loadSeq++
  resetState()
  emit('close')
})

async function loadText(docId: number): Promise<void> {
  const m = mod.value
  if (!m || texts[docId] !== undefined || loadingDocId.value === docId) return
  loadingDocId.value = docId
  textError.value = ''
  try {
    const full = await api<OnlineModuleDocumentFull>('GET', `${BASE}/${m.id}/documents/${docId}`)
    if (isCurrent(m.id) && documentsHash.value === m.archive_sha256) texts[docId] = full.text ?? ''
  } catch (e) {
    if (isCurrent(m.id) && previewId.value === docId) textError.value = errMsg(e)
  } finally {
    if (loadingDocId.value === docId) loadingDocId.value = null
  }
}

async function toggleFull() {
  const d = preview.value
  if (!d || isImageDocument(d)) return
  if (showFull.value) {
    showFull.value = false
    return
  }
  showFull.value = true
  await loadText(d.id)
}

async function downloadOriginal() {
  const m = mod.value
  const d = preview.value
  if (!m || !d?.has_original || downloading.value || archiveChanged.value) return
  downloading.value = true
  try {
    const blob = await getBlob(`${BASE}/${m.id}/documents/${d.id}/original`)
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = d.path.split(/[/\\]/).pop() || `document-${d.id}.${d.kind}`
    document.body.appendChild(link)
    link.click()
    link.remove()
    setTimeout(() => URL.revokeObjectURL(url), 0)
  } catch (e) {
    ui.toast('原件下载失败：' + errMsg(e), 'error')
  } finally {
    downloading.value = false
  }
}

function showPreview(id: number) {
  if (id === previewId.value) return
  previewId.value = id
  textError.value = ''
  showFull.value = false
}

function choosePrimary(id: number) {
  primaryId.value = id
  supplementaryIds.value = supplementaryIds.value.filter((other) => other !== id)
  showPreview(id)
}

async function override() {
  const m = mod.value
  const current = selection.value
  const seq = loadSeq
  if (!m || !current.hits.length || !showOverride.value || overriding.value) return
  const hits = current.hits.map((d) => `「${d.path}」（${d.license_hits.join('、')}）`).join('、')
  const ok = await ui.confirm(
    `${hits}命中了版权声明筛查。你确认已阅读原文并认为可以编译？放行对整个归档生效，会记录你的账号和时间。`,
    { danger: true, confirmText: '放行' },
  )
  if (!ok || seq !== loadSeq || current !== selection.value || !showOverride.value) return
  overriding.value = true
  try {
    const updated = await api<OnlineModule>('POST', `${BASE}/${m.id}/license-override`)
    if (isCurrent(m.id) && detail.value) detail.value.module = updated
    emit('changed', updated)
    ui.toast('已放行')
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    overriding.value = false
  }
}

// NOTE: 自动下载失败后的兜底：管理员手动下载后上传。服务端校验通过就返回 202 和模组记录，提取在后台跑，
// 进度和结果经 WebSocket 推送，所以这里不能当详情用，等任务结束再重新加载详情
async function upload() {
  const m = mod.value
  if (!m || uploading.value || compileSubmitting.value || taskRunning.value) return
  const file = fileInput.value?.file()
  if (!file) {
    ui.toast('请选择要上传的文件', 'error')
    return
  }
  const invalid = validateArchiveFile(file)
  if (invalid) {
    ui.toast(invalid, 'error')
    return
  }
  uploading.value = true
  try {
    const form = new FormData()
    form.append('file', file)
    const { status, data } = await postForm(`${BASE}/${m.id}/archive`, form)
    if (status < 200 || status >= 300) {
      ui.toast(data?.error || `上传失败（HTTP ${status}）`, 'error')
      return
    }
    const next = data as OnlineModule
    fileInput.value?.clear()
    // NOTE: 任务很快时，结束帧可能先于 202 响应到达；此时 store 里已经是更新的非 downloading 状态，
    // 再套用 202 里的 downloading 会让弹窗永远停在「处理中」，所以直接按已结束处理
    const latest = tasks.modules[m.id]
    if (latest && latest.status !== 'downloading' && Date.parse(latest.updated_at) >= Date.parse(next.updated_at)) {
      void reloadAfterSettle({ ...latest })
    } else if (isCurrent(m.id) && detail.value) {
      detail.value.module = next
    }
    emit('changed', next)
    ui.toast('已开始提取，完成后会通知你')
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    uploading.value = false
  }
}

// NOTE: 后台任务结束后重新加载详情（文档已被替换），保留选中项；加载失败时至少把模组状态更新到最新
async function reloadAfterSettle(module: OnlineModule) {
  try {
    await loadDetail(module.id, true)
  } catch (e) {
    ui.toast(errMsg(e), 'error')
    if (isCurrent(module.id) && detail.value) detail.value.module = module
  }
  if (isCurrent(module.id) && detail.value) emit('changed', detail.value.module)
}

// NOTE: 结束判断用弹窗自己当前持有的状态，不用 store 的 settled：上传返回 202 时弹窗已经拿到 downloading 状态，
// 即使 store 没见过中间帧（任务秒结束），也能识别「离开 downloading」并重新加载。
// 存入前浅拷贝：编译完成后会就地改 scenario_id，不能连带改到 store 里共享的对象
// 编译不会改动文档，结束时不需要重新加载详情，只要换上最新的模组记录（scenario_id、error）
const offChange = tasks.onChange(({ module }) => {
  const cur = detail.value?.module
  if (!props.open || !detail.value || !cur || cur.id !== module.id) return
  const extracted = cur.status === 'downloading' && cur.stage !== 'compile'
  if (module.status !== 'downloading' && (extracted || module.archive_sha256 !== documentsHash.value)) {
    void reloadAfterSettle({ ...module })
  } else {
    detail.value.module = { ...module }
  }
})

onBeforeUnmount(() => {
  loadSeq++
  offChange()
})

// NOTE: 编译结束（compiling 从真变假，且还是同一个模组）通知外层刷新列表。不用 onChange 的 settled 标记：
// 那个标记只看 store 见过的上一帧，而这里要覆盖「弹窗里刚点了编译、store 还没见过中间帧」的情况；
// 切换到另一个模组导致的 compiling 变化不算，所以要比较 id。结果提示由 store 统一弹，这里不重复
watch(
  () => [mod.value?.id ?? null, compiling.value] as const,
  ([id, now], [prevId, was]) => {
    if (was && !now && props.open && id !== null && id === prevId && mod.value) emit('changed', mod.value)
  },
)

// NOTE: 编译是后台任务：POST 校验通过就返回 202 和模组记录，进度、日志和结果都经 WebSocket 进 store，
// 关掉弹窗不会中断编译，也不会丢日志。完成提示由 store 在看到 downloading → 非 downloading 时统一弹，这里不重复弹
async function compile() {
  const m = mod.value
  const current = selection.value
  const { primary, pdfs, archiveHash } = current
  if (!m || !primary || !reviewed.value || taskRunning.value || uploading.value || compileSubmitting.value || blockReason.value) return

  compileSubmitting.value = true
  const name = compileName.value.trim()
  try {
    if (pdfs.length) {
      const seq = loadSeq
      const paths = pdfs.map((d) => `「${d.path}」`).join('、')
      const consent = primary.direct_pdf
        ? `确认已审阅原始文件，并有权将整份 PDF 发送给配置的模型提供商作为主文档：${primary.path}？`
        : '确认已审阅补充材料并有权用于主持查阅？'
      const confirmed = await ui.confirm(
        `原始 PDF ${paths} 的文字筛查不能代替原件审核。补充材料不随开团信息提取请求发送。${consent}`,
        { danger: true, confirmText: primary.direct_pdf ? '确认发送并编译' : '确认审核并编译' },
      )
      if (!confirmed || seq !== loadSeq || current !== selection.value || !reviewed.value || blockReason.value) return
    }
    const request: OnlineCompileRequest = {
      document_id: primary.id,
      supplementary_document_ids: current.supplementaryIds,
      reviewed_document_ids: [primary.id, ...current.supplementaryIds],
      archive_sha256: archiveHash,
      confirm_review: true,
      ...(name ? { name } : {}),
      ...(pdfs.length ? { confirm_pdf_review: true } : {}),
    }
    reviewed.value = false
    const next = await api<OnlineModule>('POST', `${BASE}/${m.id}/compile`, request)
    // NOTE: 先提示「已开始」再写 store：任务很快时结束帧可能先于 202 到达，store 会在 upsertModule 里补「完成」提示，顺序才对
    ui.toast('已开始编译，进度显示在下方，也可在「任务进度」页查看')
    // NOTE: 此时 store 里已经有更新的状态，upsertModule 会拒绝套用 202 里的 downloading，
    // 否则弹窗会永远停在「编译中」。已结束就按结束处理（重新加载详情并通知外层），和 upload() 一致
    const adopted = tasks.upsertModule(next)
    const latest = tasks.modules[m.id] ?? next
    if (!adopted && latest.status !== 'downloading') {
      if (isCurrent(m.id)) void reloadAfterSettle({ ...latest })
      else emit('changed', latest)
    } else {
      emit('changed', latest)
    }
  } catch (e) {
    ui.toast(errMsg(e), 'error')
  } finally {
    compileSubmitting.value = false
  }
}
</script>

<template>
  <BaseModal :open="open" :title="mod?.title || '线上模组详情'" max-width="max-w-3xl" @close="emit('close')">
    <div v-if="loading" class="space-y-3" aria-busy="true">
      <Skeleton class="h-24" />
      <Skeleton class="h-32" />
    </div>
    <p v-else-if="loadError" class="text-sm text-danger" role="alert">加载失败：{{ loadError }}</p>

    <div v-else-if="mod" class="space-y-6">
      <section class="space-y-3">
        <div class="flex flex-wrap items-center gap-2">
          <StampBadge :tone="statusTone(mod.status, mod.scenario_id, mod.stage)">{{ statusLabel(mod.status, mod.scenario_id, mod.stage) }}</StampBadge>
          <span v-if="mod.scenario_id != null" class="text-sm tabular-nums text-fg">已编译为模组 #{{ mod.scenario_id }}</span>
          <a
            v-if="shareUrl"
            :href="shareUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex items-center gap-1 text-sm text-accent hover:text-accent-strong hover:underline"
          >
            <ExternalLink :size="14" :stroke-width="1.75" />
            打开分享页
          </a>
          <BaseButton variant="ghost" size="sm" class="ml-auto" @click="refresh">
            <RefreshCw :size="16" :stroke-width="1.75" />
            刷新
          </BaseButton>
        </div>

        <div class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
          <span class="text-fg-subtle">作者</span>
          <span class="break-words text-fg">{{ mod.author || '未知' }}</span>
          <template v-if="metaLine">
            <span class="text-fg-subtle">信息</span>
            <span class="break-words tabular-nums text-fg">{{ metaLine }}</span>
          </template>
          <template v-if="mod.archive_name">
            <span class="text-fg-subtle">压缩包</span>
            <span class="break-words tabular-nums text-fg">{{ mod.archive_name }}（{{ formatBytes(mod.archive_size) }}）</span>
          </template>
          <template v-if="mod.archive_sha256">
            <span class="text-fg-subtle">SHA-256</span>
            <span class="font-mono text-xs break-all text-fg-muted">{{ mod.archive_sha256 }}</span>
          </template>
          <span class="text-fg-subtle">更新时间</span>
          <span class="tabular-nums text-fg">{{ formatTime(mod.updated_at) }}</span>
        </div>

        <p v-if="opinion" class="rounded-lg bg-surface-2 px-3 py-2 text-xs break-words text-fg-muted">{{ opinion }}</p>

        <div v-if="mod.status === 'failed'" class="rounded-lg border border-danger/40 bg-danger/10 p-3" role="alert">
          <p class="flex items-center gap-1.5 text-sm text-fg">
            <TriangleAlert :size="16" :stroke-width="1.75" class="shrink-0 text-danger" />
            {{ DOWNLOAD_FAILED_HINT }}
          </p>
          <p v-if="mod.error" class="mt-1 text-xs break-words text-fg-muted">{{ mod.error }}</p>
        </div>
        <OnlineTaskProgress v-else-if="mod.status === 'downloading'" :module="mod" :now="now" />
        <p v-if="mod.error && mod.status !== 'failed'" class="text-sm break-words text-danger" role="alert">
          最近一次任务失败：{{ mod.error }}
        </p>
      </section>

      <section v-if="docs.length > 0" class="space-y-3">
        <SectionHeading :count="docs.length">模组材料</SectionHeading>
        <p class="text-sm text-fg-muted">
          选一份有可读正文的主文档交给模型提取开团信息（文字最多 512 KiB，直传 PDF 最多 20 MiB）。补充材料默认不选，嵌入图随所属文档自动纳入。点击文件名可单独审阅。
        </p>
        <ul class="max-h-80 space-y-2 overflow-y-auto" aria-label="文档列表">
          <li v-for="{ doc: d, children, primaryIssue } in groups" :key="d.id" class="space-y-2 rounded-lg bg-surface-2 p-3">
            <button
              type="button"
              :aria-pressed="d.id === previewId"
              class="flex w-full flex-wrap items-center gap-2 text-left text-sm hover:text-accent"
              :class="d.id === previewId ? 'text-accent' : 'text-fg'"
              @click="showPreview(d.id)"
            >
              <FileText :size="16" :stroke-width="1.75" class="shrink-0" />
              <span class="min-w-0 flex-1 break-all">{{ d.path }}</span>
              <StampBadge v-if="d.direct_pdf" tone="ledger">原始 PDF</StampBadge>
              <StampBadge v-else>{{ d.kind }}</StampBadge>
              <template v-if="!isImageDocument(d)">
                <span class="text-xs tabular-nums text-fg-muted">{{ d.runes }} 字 · {{ formatBytes(d.text_bytes) }}</span>
                <StampBadge v-if="d.candidate" tone="seal">候选正文</StampBadge>
                <StampBadge v-if="d.ocr" tone="ledger">OCR 识别</StampBadge>
                <StampBadge v-if="d.garbled" tone="danger">疑似乱码</StampBadge>
                <StampBadge v-if="d.truncated" tone="danger">已截断</StampBadge>
              </template>
              <StampBadge v-if="!d.has_original" tone="faint">无原件</StampBadge>
              <StampBadge v-if="d.license_hits?.length" tone="danger">命中版权筛查</StampBadge>
            </button>
            <div class="flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-fg-muted">
              <label class="flex items-center gap-1.5">
                <input
                  type="radio" name="document_id" :value="d.id" :checked="primaryId === d.id" :aria-label="'主文档：' + d.path"
                  :disabled="!!primaryIssue" class="accent-accent" @change="choosePrimary(d.id)"
                />
                主文档
              </label>
              <label class="flex items-center gap-1.5">
                <input
                  v-model="supplementaryIds" type="checkbox" name="supplementary_document_ids" :value="d.id"
                  :aria-label="'补充材料：' + d.path" :disabled="primaryId === d.id || !canSupplement(d)" class="accent-accent"
                />
                补充材料
              </label>
              <span v-if="primaryIssue" class="text-xs text-fg-subtle">{{ primaryIssue }}</span>
            </div>
            <p v-if="d.media_note" class="text-xs break-words text-warning">{{ d.media_note }}</p>
            <ul v-if="children.length" class="ml-2 space-y-1 border-l border-line pl-3">
              <li v-for="image in children" :key="image.id">
                <button
                  type="button" :aria-pressed="previewId === image.id" class="text-left text-xs break-all hover:text-accent"
                  :class="previewId === image.id ? 'text-accent' : 'text-fg-muted'" @click="showPreview(image.id)"
                >
                  嵌入图<span v-if="image.page"> · 第 {{ image.page }} 页</span>：{{ image.path }}
                  <span v-if="!image.has_original">（无原件）</span>
                  <span v-if="image.media_note" class="text-warning">{{ image.media_note }}</span>
                </button>
              </li>
            </ul>
          </li>
        </ul>

        <div v-if="preview" class="flex flex-wrap items-center justify-between gap-2 text-sm text-fg-muted">
          <span class="break-all">审阅：{{ preview.path }}</span>
          <BaseButton v-if="preview.has_original" variant="secondary" size="sm" :loading="downloading" :disabled="archiveChanged" @click="downloadOriginal">
            <Download v-if="!downloading" :size="16" :stroke-width="1.75" />
            下载原件
          </BaseButton>
          <span v-else class="text-warning">未保存原件，无法下载。{{ preview.runes ? '仅有提取文字。' : '' }}</span>
        </div>
        <p v-if="preview && isImageDocument(preview)" class="text-sm text-fg-muted">
          图片不做自动版权筛查，请下载原件审阅。
        </p>
        <div v-else-if="preview" class="space-y-2">
          <div class="flex items-center justify-between gap-2">
            <span class="text-sm text-fg-muted">{{ display.isPreview ? '预览' : '提取文字' }}</span>
            <BaseButton
              v-if="preview.runes > PREVIEW_RUNES"
              variant="ghost"
              size="sm"
              :loading="textLoading"
              @click="toggleFull"
            >
              {{ showFull ? '收起' : preview.truncated ? '查看提取片段' : '查看全文' }}
            </BaseButton>
          </div>
          <p v-if="showFull && textError" class="text-xs text-danger" role="alert">全文加载失败：{{ textError }}</p>
          <div
            class="max-h-72 overflow-y-auto rounded-lg bg-bg p-3 text-sm leading-relaxed break-words whitespace-pre-wrap text-fg-muted"
            data-testid="doc-text"
          >
            <template v-for="(seg, i) in display.segments" :key="i">
              <mark v-if="seg.hit" class="rounded-md bg-warning/30 px-0.5 text-fg">{{ seg.text }}</mark>
              <template v-else>{{ seg.text }}</template>
            </template>
            <span v-if="display.segments.length === 0" class="text-fg-subtle">（没有可预览的内容）</span>
          </div>
          <p v-if="display.clipped" class="text-xs text-fg-subtle">提取文字过长，这里只显示前 20 万字。请核对完整材料后再确认。</p>
        </div>
      </section>

      <section
        v-if="selection.hits.length"
        class="rounded-lg border border-warning/40 bg-warning/10 p-3"
        :aria-label="'版权命中片段'"
      >
        <p class="flex items-center gap-1.5 text-sm font-medium text-fg">
          <ShieldAlert :size="16" :stroke-width="1.75" class="shrink-0 text-warning" />
          所选文档命中了版权声明筛查
        </p>
        <p class="mt-1 text-xs text-fg-muted">下面是命中的片段，请先阅读原文确认作者是否允许 AI 改编，再决定是否放行。</p>
        <ul class="mt-2 flex flex-wrap gap-2">
          <li v-for="doc in selection.hits" :key="doc.id" class="rounded-md bg-surface-3 px-2 py-1 text-xs break-all text-fg">
            {{ doc.path }}：{{ doc.license_hits.join('、') }}
          </li>
        </ul>
        <div class="mt-3 flex flex-wrap items-center gap-3">
          <BaseButton v-if="showOverride" variant="danger" size="sm" :loading="overriding" @click="override">
            <ShieldCheck :size="16" :stroke-width="1.75" />
            放行
          </BaseButton>
          <p v-else-if="overridden" class="flex items-center gap-1.5 text-sm text-success">
            <ShieldCheck :size="16" :stroke-width="1.75" />
            已于 {{ formatTime(mod.license_override_at) }} 放行
          </p>
        </div>
      </section>

      <section class="space-y-2">
        <SectionHeading>手动上传</SectionHeading>
        <p class="text-xs text-fg-subtle">
          支持 {{ ARCHIVE_EXTENSIONS.join('、') }}，最大 50 MiB。提取成功后会替换全部暂存材料并清除放行记录，不影响已发布的模组。
          图片不能作为主文档。如需附图，请将图片和主文档一起打包成 ZIP 上传。
        </p>
        <p class="text-xs text-fg-muted">{{ OCR_NOTICE }}</p>
        <div class="flex flex-wrap items-center gap-2">
          <BaseFileInput
            ref="fileInput"
            :accept="ARCHIVE_EXTENSIONS.join(',')"
            aria-label="选择要上传的模组文件"
            class="flex-1"
          />
          <BaseButton variant="secondary" :loading="uploading" :disabled="taskRunning || compileSubmitting" @click="upload">
            <Upload v-if="!uploading" :size="16" :stroke-width="1.75" />
            {{ uploading ? '上传中…' : '上传' }}
          </BaseButton>
        </div>
      </section>

      <section class="space-y-2">
        <SectionHeading>编译为模组</SectionHeading>
        <FormField label="模组名称（可选）">
          <BaseInput v-model="compileName" type="text" :placeholder="'留空使用「' + mod.title + '」'" />
        </FormField>
        <p class="text-sm text-fg-muted">
          发布后，所选材料仅供守秘人（KP）私下查阅，不向玩家开放原件。只有本轮主持的模型支持并已启用图片输入时才能看图，否则只能参考可用文字和文件信息，看不到图像内容。
        </p>
        <ul v-if="selection.materials.length" aria-label="本次审阅清单" class="space-y-1 rounded-lg bg-surface-2 p-3 text-sm text-fg">
          <li v-for="d in selection.materials" :key="d.id" class="break-all">
            {{ d.parent_path ? '随附嵌入图' : d.id === primaryId ? '主文档' : '补充材料' }}：{{ d.path }}
            <span v-if="!d.has_original" class="text-warning">（无原件）</span>
            <span v-if="d.truncated" class="text-warning">（文字已截断）</span>
            <span v-if="d.garbled" class="text-warning">（疑似乱码）</span>
          </li>
        </ul>
        <p v-if="selection.materials.length" class="text-xs text-fg-subtle">自动筛查只检查提取文字，未命中不代表已获授权。原始 PDF 和图片请自行核对。</p>
        <label v-if="selection.primary" class="flex items-start gap-2 text-sm text-fg">
          <input v-model="reviewed" type="checkbox" name="confirm_review" :disabled="!!blockReason || taskRunning || uploading || compileSubmitting" class="mt-1 accent-accent" />
          我已审阅上述全部材料（含嵌入图），确认有权交由配置的模型提供商处理。
        </label>
        <div class="flex flex-wrap items-center gap-3">
          <BaseButton :loading="compiling || compileSubmitting" :disabled="!!blockReason || !reviewed" @click="compile">
            <Hammer v-if="!compiling && !compileSubmitting" :size="16" :stroke-width="1.75" />
            {{ compiling || compileSubmitting ? '编译中…' : mod.scenario_id != null ? '重新编译' : '编译' }}
          </BaseButton>
          <p v-if="blockReason" class="text-sm text-fg-muted" data-testid="compile-block-reason">{{ blockReason }}</p>
        </div>
        <!-- NOTE: 日志是服务端共享的进度记录，本地清空一关一开弹窗就会归来，所以不提供清空按钮 -->
        <StreamLogBox v-if="compiling || logLines.length" title="编译进度" :lines="logLines" :running="compiling" :clearable="false" />
      </section>
    </div>
  </BaseModal>
</template>
