import type {
  BrowseItem,
  CnmodsItem,
  OnlineImageDocument,
  OnlineModule,
  OnlineModuleDocument,
  OnlineModuleMeta,
  OnlineStatus,
} from '@/api/adminTypesOnline'

// NOTE: 线上模组页面的纯逻辑：文案、默认选中、编译禁用原因、命中片段切分。不碰 DOM 和网络，方便单测

// NOTE: 只限制生成开局设定的主文档正文，不按字数估算，也不累计补充材料。
export const MAX_COMPILE_BYTES = 512 * 1024
export const MAX_ARCHIVE_BYTES = 50 * 1024 * 1024
export const ARCHIVE_EXTENSIONS = ['.zip', '.docx', '.pdf', '.txt', '.md', '.markdown', '.png', '.jpg', '.jpeg']
// 详情接口里每篇文档只带前 300 字预览（与后端一致）；字数不超过它时预览就是全文
export const PREVIEW_RUNES = 300

const NAMED_ENTITIES: Record<string, string> = {
  nbsp: ' ',
  amp: '&',
  lt: '<',
  gt: '>',
  quot: '"',
  apos: "'",
  ldquo: '\u201c',
  rdquo: '\u201d',
  lsquo: '\u2018',
  rsquo: '\u2019',
  hellip: '\u2026',
  mdash: '\u2014',
  ndash: '\u2013',
}

function decodeEntity(whole: string, body: string): string {
  if (body[0] === '#') {
    const code = body[1] === 'x' || body[1] === 'X' ? parseInt(body.slice(2), 16) : parseInt(body.slice(1), 10)
    if (!Number.isFinite(code) || code <= 0 || code > 0x10ffff) return whole
    return String.fromCodePoint(code)
  }
  return NAMED_ENTITIES[body.toLowerCase()] ?? whole
}

// 来源站的 opinion 是 HTML，这里只取纯文本。先去标签再解码实体，所以 &lt;b&gt; 这类转义内容会保留为文字，不会被当成标签
export function opinionText(html: string | null | undefined): string {
  if (!html) return ''
  return html
    .replace(/<(script|style)\b[\s\S]*?<\/\1\s*>/gi, '')
    .replace(/<(?:br|\/p|\/div|\/li|\/h[1-6])\b[^>]*>/gi, ' ')
    .replace(/<\/?[a-zA-Z!][^>]*>/g, '')
    .replace(/&(#x[0-9a-f]+|#\d+|[a-z]+);/gi, decodeEntity)
    .replace(/\s+/g, ' ')
    .trim()
}

// 没有本地记录或仍是 pending 都算「未下载」；已有 scenario_id 说明已编译入库，优先显示
// NOTE: 编译期间 status 仍是 downloading（沿用「后台任务进行中」），要靠 stage 区分；
// 重新编译时 scenario_id 还是上一次的，也必须显示「编译中」，所以编译判断排在 scenario_id 前面
export function isCompiling(status: OnlineStatus | null | undefined, stage?: string | null): boolean {
  return status === 'downloading' && stage === 'compile'
}

export function statusLabel(status: OnlineStatus | null | undefined, scenarioId?: number | null, stage?: string | null): string {
  if (isCompiling(status, stage)) return '编译中'
  if (scenarioId != null) return '已编译'
  switch (status) {
    case 'downloading':
      return '下载中'
    case 'extracted':
      return '已提取'
    case 'failed':
      return '失败'
    default:
      return '未下载'
  }
}

export type StatusTone = 'seal' | 'ledger' | 'moss' | 'faint' | 'danger'

export function statusTone(status: OnlineStatus | null | undefined, scenarioId?: number | null, stage?: string | null): StatusTone {
  if (isCompiling(status, stage)) return 'ledger'
  if (scenarioId != null) return 'seal'
  switch (status) {
    case 'downloading':
      return 'ledger'
    case 'extracted':
      return 'moss'
    case 'failed':
      return 'danger'
    default:
      return 'faint'
  }
}

export function isImageDocument(doc: OnlineModuleDocument): doc is OnlineImageDocument {
  return doc.kind === 'png' || doc.kind === 'jpeg'
}

// NOTE: 嵌入图由父文档路径关联，只参与展示和审阅，不作为可单选的文档提交。
export function groupDocuments(docs: readonly OnlineModuleDocument[]) {
  const images = new Map<string, OnlineImageDocument[]>()
  for (const doc of docs) {
    if (!doc.parent_path || !isImageDocument(doc)) continue
    const group = images.get(doc.parent_path) ?? []
    group.push(doc)
    images.set(doc.parent_path, group)
  }
  return docs.filter((doc) => !doc.parent_path).map((doc) => ({
    doc,
    children: images.get(doc.path) ?? [],
    primaryIssue: primaryBlockReason(doc),
  }))
}

export function primaryBlockReason(doc: OnlineModuleDocument): string | null {
  if (doc.parent_path || isImageDocument(doc)) return '图片不能作为主文档'
  if (doc.garbled) return '所选文档的文字提取结果是乱码'
  if (doc.truncated) return '正文已截断，不能作为主文档'
  if (!doc.has_original) return '缺少原件，请重新下载或上传'
  if (!doc.runes || !doc.text_bytes) return '没有可读正文'
  if (!doc.direct_pdf && doc.text_bytes > MAX_COMPILE_BYTES) return '正文超过 512 KiB'
  return null
}

export function canSupplement(doc: OnlineModuleDocument): boolean {
  return !doc.parent_path && doc.has_original
}

// NOTE: 在可用的主文档中优先候选正文，其次原始 PDF，最后是其他正文。
export function defaultDocument(docs: readonly OnlineModuleDocument[]): OnlineModuleDocument | null {
  const readable = docs.filter((d) => !primaryBlockReason(d))
  const textDocs = readable.filter((d) => !d.direct_pdf)
  const longest = (list: OnlineModuleDocument[]) => list.reduce<OnlineModuleDocument | null>(
    (best, d) => (best === null || d.runes > best.runes ? d : best), null,
  )
  return longest(textDocs.filter((d) => d.candidate)) ?? readable.find((d) => d.direct_pdf) ?? longest(textDocs)
}

export function compileBlockReason(
  module: Pick<OnlineModule, 'status' | 'license_override_at'> | null,
  primary: OnlineModuleDocument | null,
  materials: readonly OnlineModuleDocument[] = [],
): string | null {
  if (module?.status !== 'extracted') return '未提取'
  if (!primary) return '请选择一份可读的主文档'
  const issue = primaryBlockReason(primary)
  if (issue) return issue
  if (materials.some((d) => !d.has_original)) return '缺少原件，请重新下载或上传'
  if (module.license_override_at == null && (primary.license_hits?.length || materials.some((d) => d.license_hits?.length))) {
    return '所选文档命中版权筛查，需先放行'
  }
  return null
}

export interface TextSegment {
  text: string
  hit: boolean
}

// 把命中片段在正文里的出现位置切成高亮段。命中片段不一定逐字出现在正文里（提取时可能规整过空白），找不到就不高亮；
// maxMatches 防止全文很长、命中片段很短时生成海量节点
export function splitByHits(text: string, hits: readonly string[] | null | undefined, maxMatches = 200): TextSegment[] {
  if (!text) return []
  const needles = [...new Set((hits ?? []).map((h) => h.trim()).filter(Boolean))]
  const ranges: Array<[number, number]> = []
  for (const needle of needles) {
    let from = 0
    while (ranges.length < maxMatches) {
      const at = text.indexOf(needle, from)
      if (at < 0) break
      ranges.push([at, at + needle.length])
      from = at + needle.length
    }
  }
  if (ranges.length === 0) return [{ text, hit: false }]

  ranges.sort((a, b) => a[0] - b[0] || b[1] - a[1])
  const merged: Array<[number, number]> = []
  for (const r of ranges) {
    const last = merged[merged.length - 1]
    if (last && r[0] <= last[1]) last[1] = Math.max(last[1], r[1])
    else merged.push([r[0], r[1]])
  }

  const out: TextSegment[] = []
  let cursor = 0
  for (const [start, end] of merged) {
    if (start > cursor) out.push({ text: text.slice(cursor, start), hit: false })
    out.push({ text: text.slice(start, end), hit: true })
    cursor = end
  }
  if (cursor < text.length) out.push({ text: text.slice(cursor), hit: false })
  return out
}

// 全文可能有数 MB，整段塞进页面会卡；只截断显示，不影响编译用的正文
export function clipForDisplay(text: string, max = 200_000): { text: string; clipped: boolean } {
  return text.length > max ? { text: text.slice(0, max), clipped: true } : { text, clipped: false }
}

export function formatBytes(n: number | null | undefined): string {
  const v = Number(n || 0)
  if (v < 1024) return v + ' B'
  if (v < 1024 * 1024) return (v / 1024).toFixed(1) + ' KB'
  return (v / 1024 / 1024).toFixed(1) + ' MB'
}

function rangeText(min?: number, max?: number, suffix = ''): string {
  const lo = Number(min || 0)
  const hi = Number(max || 0)
  if (!lo && !hi) return ''
  if (!hi || lo === hi) return (lo || hi) + suffix
  if (!lo) return hi + suffix
  return lo + '-' + hi + suffix
}

interface MetaParts {
  age?: string
  structure?: string
  minAmount?: number
  maxAmount?: number
  minDuration?: number
  maxDuration?: number
  version?: string
  place?: string
}

function joinMeta(m: MetaParts): string {
  const people = rangeText(m.minAmount, m.maxAmount, '人')
  // 来源站没有给出时长单位，这里只显示数值，不猜单位
  const duration = rangeText(m.minDuration, m.maxDuration)
  return [m.age, m.structure, people, duration ? '时长 ' + duration : '', m.place, m.version ? 'v' + m.version.replace(/^v/i, '') : '']
    .filter((s): s is string => !!s)
    .join(' · ')
}

export function cnmodsMetaLine(item: CnmodsItem): string {
  return joinMeta({
    age: item.moduleAge,
    structure: item.structure,
    minAmount: item.minAmount,
    maxAmount: item.maxAmount,
    minDuration: item.minDuration,
    maxDuration: item.maxDuration,
    version: item.moduleVersion,
    place: item.occurrencePlace,
  })
}

export function moduleMetaLine(meta: OnlineModuleMeta | null | undefined): string {
  if (!meta) return ''
  return joinMeta({
    age: meta.module_age,
    structure: meta.structure,
    minAmount: meta.min_amount,
    maxAmount: meta.max_amount,
    minDuration: meta.min_duration,
    maxDuration: meta.max_duration,
    version: meta.version,
    place: meta.place,
  })
}

// 作者与发布日期；来源站没有给出的字段直接省略
export function cnmodsByline(item: Pick<CnmodsItem, 'article' | 'releaseDate'>): string {
  const date = item.releaseDate ? String(item.releaseDate).slice(0, 10) : ''
  return [item.article ? '作者 ' + item.article : '', date].filter(Boolean).join(' · ')
}

// 下载接口的请求体是来源站条目原样，不能带上浏览接口附加的 local
export function toCnmodsItem(item: BrowseItem): CnmodsItem {
  const copy: Partial<BrowseItem> = { ...item }
  delete copy.local
  return copy as CnmodsItem
}

export function validateArchiveFile(file: { name: string; size: number }): string | null {
  const name = file.name.toLowerCase()
  if (!ARCHIVE_EXTENSIONS.some((ext) => name.endsWith(ext))) return `仅支持 ${ARCHIVE_EXTENSIONS.join('、')} 格式`
  if (file.size <= 0) return '文件内容为空'
  if (file.size > MAX_ARCHIVE_BYTES) return '文件过大（最大 50 MiB）'
  return null
}

// 分享页地址来自来源站，只放行 http(s)，避免 javascript: 之类的地址被渲染成链接
export function safeUrl(url: string | null | undefined): string {
  const u = (url ?? '').trim()
  return /^https?:\/\//i.test(u) ? u : ''
}

export function formatTime(iso: string | null | undefined): string {
  if (!iso) return ''
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleString('zh-CN', { hour12: false })
}

const STAGE_LABELS: Record<string, string> = {
  resolve: '解析分享页',
  download: '下载压缩包',
  extract: '提取正文',
  ocr: 'OCR 识别',
  compile: '编译',
}

// NOTE: 未知阶段（后端新增了阶段而前端还没跟上）原样显示，不吞掉
export function stageLabel(stage: string | null | undefined): string {
  if (!stage) return ''
  return STAGE_LABELS[stage] ?? stage
}

// NOTE: 2分05秒；不足一分钟只写秒；负数和非法值按 0 处理（本机时钟比服务器慢时 now - started 可能为负）
export function formatElapsed(ms: number): string {
  const total = Number.isFinite(ms) && ms > 0 ? Math.floor(ms / 1000) : 0
  const m = Math.floor(total / 60)
  const s = total % 60
  return m > 0 ? `${m}分${String(s).padStart(2, '0')}秒` : `${s}秒`
}

function timeOf(iso: string | null | undefined): number {
  if (!iso) return 0
  const t = new Date(iso).getTime()
  return Number.isNaN(t) ? 0 : t
}

// NOTE: 任务已运行多久；没有开始时间（或时间非法）返回 null，调用方不显示耗时
export function taskElapsedMs(m: Pick<OnlineModule, 'task_started_at'>, now: number): number | null {
  const started = timeOf(m.task_started_at)
  return started > 0 ? Math.max(0, now - started) : null
}

// NOTE: 进行中的任务（下载、提取、编译，status 都是 downloading）排最前，开始得晚的在前；其余按更新时间倒序；id 大的在前兜底，保证排序稳定
export function sortTaskModules<T extends Pick<OnlineModule, 'id' | 'status' | 'task_started_at' | 'updated_at'>>(list: readonly T[]): T[] {
  return [...list].sort((a, b) => {
    const ad = a.status === 'downloading'
    const bd = b.status === 'downloading'
    if (ad !== bd) return ad ? -1 : 1
    if (ad) {
      const diff = timeOf(b.task_started_at) - timeOf(a.task_started_at)
      if (diff !== 0) return diff
    }
    return timeOf(b.updated_at) - timeOf(a.updated_at) || b.id - a.id
  })
}

export const DOWNLOAD_FAILED_HINT = '自动下载失败，请打开分享页手动下载后上传'

// NOTE: 失败的下载不留记录，没有上传入口：可以直接重新下载，也可以自己打开分享页
export const DOWNLOAD_RETRY_HINT = '自动下载失败，可以直接重新下载'

export const OCR_NOTICE = '若已启用第三方文字识别（OCR），本地提取为空或乱码的 PDF 可能在编译审核前就会整份上传至 MinerU。直传 PDF 不走 OCR。'
export const RIGHTS_NOTICE = `cnmods 模组作者免费发布，不可商用，多数禁止二改二传，仅限本站跑团使用，不要对外分发。${OCR_NOTICE}`
