export type TraceStatus = 'running' | 'ok' | 'error' | 'degraded'
export interface TraceSummary {
  trace_id: string
  root_span_id: string
  name: string
  status: TraceStatus
  started_at: string
  ended_at?: string
  duration_ms: number
  category?: string
  operation?: string
  role?: string
  provider?: string
  model?: string
  event_ids: string[] | null
  turn_id?: string
  thread_id?: string
  action_id?: string
  llm_calls: number
  input_tokens: number
  output_tokens: number
  total_tokens: number
  slot_wait_ms: number
  failed_stage?: string
  error_code?: string
  error_summary?: string
  span_count: number
  dropped_spans?: number
}
type Fields = Record<string, unknown>
export interface LogEvent {
  id: number
  time: string
  level: string
  message: string
  fields: Fields & { trace_id?: string; span_id?: string }
}
export interface Span {
  span_id: string
  parent_span_id?: string
  name: string
  status: TraceStatus
  started_at: string
  duration_ms: number
  offset_ms: number
  depth: number
  error_code?: string
  error_summary?: string
  attributes: Fields
  events?: { name: string; time: string; attributes: Fields }[]
  logs?: LogEvent[]
}
export interface TraceDetail extends TraceSummary {
  spans: Span[]
  related_traces: TraceSummary[]
}
export interface Delta {
  upserts?: TraceSummary[]
  removed?: string[]
  reset?: boolean
}
export interface ErrorCall {
  id: number
  started_at: string
  finished_at: string | null
  duration_ms: number
  role: string
  provider: string
  model: string
  purpose: string
  operation: string
  attempt: number
  state: string
  error_code: string
  http_status: number
  error_detail: string
  trace_id: string
  turn_id: string
  event_id: string
  input_tokens: number
  output_tokens: number
  total_tokens: number
}
export interface ErrorPage { items: ErrorCall[]; next_before_id: number }

export const categories: Record<string, string> = {
  chat: '聊天', route: '联网路由', search: '网页搜索', memory: '记忆与检索', life_feed: '见闻',
  profile: '形象与空间', surf: '自主上网', rsi: '回复改进', sticker: '表情', plugin: '插件', admin: '管理诊断',
}
export const statuses = { running: '执行中', ok: '正常', error: '失败', degraded: '降级' }
export const failed = (s: TraceSummary) => s.status === 'error' || s.status === 'degraded'
export const defaultFilter = () => ({ status: 'all', q: '', category: '', onlyLLM: false })
export function filterTraces(rows: TraceSummary[], filter: ReturnType<typeof defaultFilter>) {
  const query = filter.q.trim().toLowerCase()
  return rows.filter(t => {
    if (filter.status === 'failed' ? !failed(t) : filter.status !== 'all' && filter.status !== t.status) return false
    if (filter.category && filter.category !== t.category || filter.onlyLLM && !t.llm_calls) return false
    return !query || [t.name, t.category, t.operation, t.role, t.provider, t.model, t.trace_id, t.turn_id, t.action_id,
      t.thread_id, t.event_ids?.join(' '), t.failed_stage, t.error_code, t.error_summary].join(' ').toLowerCase().includes(query)
  })
}

// A reset signals a gap in the subscriber queue. Only a fresh snapshot can fill it.
export function mergeDelta(rows: TraceSummary[], delta: Delta): TraceSummary[] | null {
  if (delta.reset) return null
  const index = new Map(rows.map(t => [t.trace_id, t]))
  for (const t of delta.upserts ?? []) index.set(t.trace_id, t)
  for (const id of delta.removed ?? []) index.delete(id)
  return Array.from(index.values()).sort((a, b) => Date.parse(b.started_at) - Date.parse(a.started_at)).slice(0, 400)
}

export function related(a: TraceSummary, b: TraceSummary) {
  return a.trace_id === b.trace_id || !!(a.turn_id && a.turn_id === b.turn_id || a.action_id && a.action_id === b.action_id ||
    a.thread_id && a.thread_id === b.thread_id || a.event_ids?.some(id => b.event_ids?.includes(id)))
}

export function mergeHistory(current: ErrorPage, page: ErrorPage, before: number): ErrorPage {
  if (!before) return page
  if (current.next_before_id !== before) return current
  return { items: current.items.concat(page.items.filter(row => row.id < before)), next_before_id: page.next_before_id }
}

// Percentages relative to the entire timeline, including the queue portion.
export function barSegments(offset: number, duration: number, total: number, wait = 0) {
  const scale = Math.max(total, 1)
  const left = Math.min(Math.max(offset, 0), scale)
  const width = Math.min(Math.max(duration, 0), scale - left)
  const queued = Math.min(Math.max(wait, 0), width)
  return { left: left * 100 / scale, queue: queued * 100 / scale, run: (width - queued) * 100 / scale }
}

const timeOptions: Intl.DateTimeFormatOptions = {
  timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit',
  hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
}
const beijing = new Intl.DateTimeFormat('zh-CN', timeOptions)
const beijingFull = new Intl.DateTimeFormat('zh-CN', { ...timeOptions, year: 'numeric' })
export const timestamp = (iso: string, withYear = false) => (withYear ? beijingFull : beijing).format(new Date(iso))
export const elapsed = (row: Span | TraceSummary, now: number) =>
  row.status === 'running' ? Math.max(row.duration_ms, now - Date.parse(row.started_at)) : row.duration_ms
export const duration = (ms: number) => ms >= 1000 ? (ms / 1000).toFixed(2) + ' s' : Math.round(ms) + ' ms'
export const fieldText = (value: unknown) => typeof value === 'object' ? JSON.stringify(value, null, 2) : String(value ?? '')
export const modelLabel = (t: { provider?: string; model?: string }) => [t.provider, t.model].filter(Boolean).join(' / ')
