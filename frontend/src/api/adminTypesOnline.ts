// NOTE: 线上模组（cnmods）接口类型，字段名与后端 handlers/online_module.go 一致。
// 来源站条目 CnmodsItem 保持来源站原样的 camelCase，本站自己的记录用 snake_case

export type OnlineStatus = 'pending' | 'downloading' | 'extracted' | 'failed'

// NOTE: 任务进度 WebSocket 的帧：{type, data}，只有服务端 → 客户端一个方向。
// log 帧是编译日志的一行：index 是该模组日志的绝对行号（从 0 递增），line 已由服务端带好时间前缀。
// download_failed 表示下载失败且条目已被服务端移除（不留失败记录），source_key 是来源站条目 id，error 是失败原因
export interface DownloadFailure {
  id: number
  source_key: string
  title: string
  error: string
}

export type OnlineTaskFrame =
  | { type: 'snapshot'; data: { modules: OnlineModule[] } }
  | { type: 'module'; data: OnlineModule }
  | { type: 'deleted'; data: { id: number } }
  | { type: 'cleared'; data: { ids: number[] } }
  | { type: 'download_failed'; data: DownloadFailure }
  | { type: 'log'; data: { id: number; index: number; line: string } }

// NOTE: GET /:id/compile-log 的响应：lines[i] 的绝对行号是 base + i；没有日志时 base 为 0、lines 为空
export interface CompileLogResponse {
  base: number
  lines: string[]
}

// 来源站条目；url 是蓝奏云分享页，opinion 是 HTML，只能当纯文本显示
export interface CnmodsItem {
  keyId: string
  title: string
  article: string
  moduleType: string
  moduleAge: string
  structure: string
  minAmount: number
  maxAmount: number
  minDuration: number
  maxDuration: number
  freeLevel: string
  releaseDate: string
  url: string
  opinion: string
  moduleVersion: string
  occurrencePlace: string
  original: string
}

export interface LocalRef {
  id: number
  status: OnlineStatus
  scenario_id: number | null
  // NOTE: 浏览接口不带 stage，只有经 WebSocket 同步过的条目才有；用来区分「下载中」和「编译中」
  stage?: string
}

export type BrowseItem = CnmodsItem & { local: LocalRef | null }

// NOTE: 浏览接口不走统一分页信封：页码从 1 开始，总页数和总条数由来源站给出
export interface BrowsePage {
  items: BrowseItem[]
  page: number
  total_pages: number
  total_elements: number
}

export interface OnlineModuleMeta {
  module_age?: string
  structure?: string
  min_amount?: number
  max_amount?: number
  min_duration?: number
  max_duration?: number
  version?: string
  place?: string
  opinion?: string
}

export interface OnlineModule {
  id: number
  source: string
  source_key: string
  title: string
  author: string
  share_url: string
  meta: OnlineModuleMeta
  status: OnlineStatus
  // NOTE: error 非空即「最近一次后台任务失败」，与 status 无关：上传失败会恢复原状态，所以 extracted 也可能带 error
  error: string
  // stage：'' | 'resolve' | 'download' | 'extract' | 'ocr' | 'compile'；stage_note 是阶段备注（如正在 OCR 的文件名、编译的当前步骤）
  // 编译期间 status 仍是 downloading（沿用「后台任务进行中」），靠 stage === 'compile' 区分
  stage: string
  stage_note: string
  // status 为 downloading 时才有值
  task_started_at: string | null
  archive_name: string
  archive_size: number
  archive_sha256: string
  license_override_by: number | null
  license_override_at: string | null
  scenario_id: number | null
  created_at: string
  updated_at: string
}

export interface OnlineModuleDocument {
  id: number
  online_module_id: number
  path: string
  kind: string
  has_original: boolean
  truncated: boolean
  parent_path?: string
  page?: number
  media_note?: string
  runes: number
  text_bytes: number
  candidate: boolean
  direct_pdf?: boolean
  // 正文来自 OCR（PDF 本地抽取为空或乱码时的兜底识别）
  ocr: boolean
  // NOTE: 疑似乱码的提取结果不可用作主文档。
  garbled: boolean
  license_hits: string[]
  // 详情接口里只含前 300 字，全文要单独请求
  preview?: string
}

export interface OnlineImageDocument extends OnlineModuleDocument {
  kind: 'png' | 'jpeg'
}

export interface OnlineCompileRequest {
  document_id: number
  name?: string
  supplementary_document_ids: number[]
  reviewed_document_ids: number[]
  archive_sha256: string
  confirm_review: true
  confirm_pdf_review?: true
}

export interface OnlineModuleDocumentFull extends OnlineModuleDocument {
  text: string
}

export interface OnlineModuleDetail {
  module: OnlineModule
  documents: OnlineModuleDocument[]
}
