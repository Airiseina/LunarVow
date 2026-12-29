<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, shallowRef, watch } from 'vue'
import { Pause, Play, RefreshCw, Search } from 'lucide-vue-next'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, APIError } from '../api'
import TraceWaterfall from '../components/TraceWaterfall.vue'
import TraceSpanDrawer from '../components/TraceSpanDrawer.vue'
import TraceHistory from '../components/TraceHistory.vue'
import TraceLogs from '../components/TraceLogs.vue'
import {
  categories, defaultFilter, duration, elapsed, failed, filterTraces, mergeDelta, modelLabel,
  related, statuses, timestamp, type Delta, type TraceDetail, type TraceSummary,
} from '../traces'

const tabs = { executions: '执行线视图', history: '历史模型报错', logs: '实时日志流' }
const modes = { all: '全部', failed: '仅异常', running: '执行中', ok: '正常' }
const tab = ref<keyof typeof tabs>('executions')
const historyVisited = ref(false)
const rows = shallowRef<TraceSummary[]>([])
const filter = reactive(defaultFilter())
const filtered = computed(() => filterTraces(rows.value, filter))
const failures = computed(() => filterTraces(rows.value, { ...filter, status: 'failed' }).length)
const paused = ref(false), connected = ref(false), loading = ref(false)
const retry = ref(0), connection = ref('正在连接')
const now = ref(Date.now()), error = ref(''), detailError = ref('')
const selected = ref(''), spanID = ref(''), detail = shallowRef<TraceDetail>()
const selectedSpan = computed(() => detail.value?.spans.find(s => s.span_id === spanID.value))
const list = ref<HTMLElement>(), timeline = ref<HTMLElement>()
const base = '/api/admin/executions'
let snapshot: AbortController | undefined, request: AbortController | undefined
let updates: Delta[] = []
let timer: number | undefined

function clearFilter() {
  Object.assign(filter, defaultFilter())
}
function select(id: string, focus = false) {
  if (id !== selected.value) {
    selected.value = id
    spanID.value = ''
    detail.value = undefined
  }
  void loadDetail(id)
  if (focus) nextTick(focusTimeline)
}
function focusTimeline() {
  if (window.matchMedia('(max-width:1100px)').matches) timeline.value?.scrollIntoView({ block: 'start' })
}
async function loadDetail(id: string, jump = false, target = '') {
  window.clearTimeout(timer)
  timer = undefined
  request?.abort()
  const call = request = new AbortController()
  detailError.value = ''
  try {
    const data = await api<TraceDetail>(base + '/' + encodeURIComponent(id), { signal: call.signal })
    if (call.signal.aborted) return
    if (jump) {
      clearFilter()
      selected.value = id
      spanID.value = target
      const { spans, related_traces, ...summary } = data
      rows.value = mergeDelta(rows.value, { upserts: [summary] })!
      tab.value = 'executions'
      nextTick(() => {
        list.value?.querySelector('.chosen')?.scrollIntoView({ block: 'nearest' })
        focusTimeline()
      })
    }
    detail.value = data
  } catch (e) {
    if (call.signal.aborted) return
    const missing = e instanceof APIError && e.status === 404
    const reason = missing && tab.value === 'history'
      ? '该执行线已不在当前进程缓存中，上方为持久化错误诊断' : (e as Error).message
    if (jump) MessagePlugin.info(reason)
    else detailError.value = reason
  } finally {
    if (request === call) request = undefined
  }
}
function jump(id: string, target = '') { void loadDetail(id, true, target) }
watch(filtered, visible => {
  if (tab.value === 'executions' && !visible.some(row => row.trace_id === selected.value)) {
    if (visible.length) select(visible[0].trace_id)
    else {
      request?.abort()
      selected.value = spanID.value = ''
      detail.value = undefined
    }
  }
})

// Subscribe before loading the snapshot. Replay batches arriving while it is in flight.
async function refresh() {
  snapshot?.abort()
  const call = snapshot = new AbortController()
  updates = []
  loading.value = true
  error.value = ''
  try {
    let items = await api<TraceSummary[]>(base + '?limit=400', { signal: call.signal })
    if (call.signal.aborted) return
    for (const d of updates) items = mergeDelta(items, d)!
    rows.value = items
    now.value = Date.now()
    if (selected.value && items.some(t => t.trace_id === selected.value)) void loadDetail(selected.value)
  } catch (e) {
    if (!call.signal.aborted) error.value = (e as Error).message
  } finally {
    if (call === snapshot) {
      snapshot = undefined
      updates = []
      loading.value = false
    }
  }
}
function receive(d: Delta) {
  if (d.reset) { void refresh(); return }
  if (snapshot) { updates.push(d); return }
  rows.value = mergeDelta(rows.value, d)!
  const active = rows.value.find(r => r.trace_id === selected.value)
  const affected = active && (d.upserts?.some(r => related(active, r)) ||
    detail.value?.related_traces.some(r => d.removed?.includes(r.trace_id)))
  if (!affected || timer !== undefined) return
  // Combine log bursts without cancelling a slow detail response on each delta.
  function update() {
    timer = undefined
    if (!selected.value) return
    if (request) timer = window.setTimeout(update, 300)
    else void loadDetail(selected.value)
  }
  timer = window.setTimeout(update, 300)
}
watch([tab, paused, retry], ([mode, stopped], _, cleanup) => {
  if (mode === 'history') historyVisited.value = true
  if (mode !== 'executions') spanID.value = ''
  if (mode !== 'executions' || stopped) return
  connection.value = '正在连接'
  let opened = false
  const stream = new EventSource(base + '/stream')
  stream.onopen = () => { opened = true; connection.value = '已连接'; connected.value = true; void refresh() }
  stream.onerror = () => {
    connected.value = false
    connection.value = opened ? '正在重连' : '连接失败'
    if (!rows.value.length && !snapshot) void refresh()
  }
  stream.addEventListener('delta', event => receive(JSON.parse((event as MessageEvent).data)))
  const clock = window.setInterval(() => { now.value = Date.now() }, 1000)
  cleanup(() => {
    stream.close()
    connected.value = false
    snapshot?.abort()
    window.clearInterval(clock)
    window.clearTimeout(timer)
    timer = undefined
  })
}, { immediate: true })
watch(tab, () => {
  request?.abort()
  snapshot?.abort()
})
onBeforeUnmount(() => { request?.abort(); snapshot?.abort() })
</script>

<template>
  <div class="page-heading">
    <div><h1>链路日志</h1><p>查看每一步准入、检索、生成与送达。</p></div>
    <span v-if="tab === 'executions'" class="pill connection" :class="{ good: connected, bad: !connected && !paused }">
      {{ paused ? '已暂停' : connection }}
    </span>
  </div>
  <nav class="tabs trace-tabs" aria-label="链路日志视图">
    <button v-for="(label, key) in tabs" :key="key" :class="{ active: tab === key }" :aria-pressed="tab === key" @click="tab = key">{{ label }}</button>
  </nav>
  <TraceHistory v-if="historyVisited" v-show="tab === 'history'" @jump="jump" />
  <TraceLogs v-if="tab === 'logs'" @jump="jump" />
  <template v-if="tab === 'executions'">
    <section class="card filters">
      <div class="toolbar">
        <div class="query"><Search :size="15"/><input v-model="filter.q" type="search" aria-label="搜索执行线" placeholder="搜索操作、模型、错误或 ID" /></div>
        <select v-model="filter.category" aria-label="业务分类">
          <option value="">全部业务</option>
          <option v-for="(label, key) in categories" :key="key" :value="key">{{ label }}</option>
        </select>
        <label class="check"><input v-model="filter.onlyLLM" type="checkbox" />仅含模型调用</label>
      </div>
      <div class="toolbar">
        <div class="modes">
          <button v-for="(label, key) in modes" :key="key" :class="{ active: filter.status === key }" :aria-pressed="filter.status === key" @click="filter.status = key">
            {{ label }}<b v-if="key === 'failed'">{{ failures }}</b>
          </button>
        </div>
        <div class="live-tools">
          <button v-if="!paused && !connected && connection !== '正在连接'" @click="retry++">重试连接</button>
          <t-button variant="text" @click="clearFilter">清空筛选</t-button>
          <t-button variant="outline" @click="paused = !paused"><Play v-if="paused" :size="14" /><Pause v-else :size="14" />{{ paused ? '继续' : '暂停' }}</t-button>
          <t-button variant="outline" :loading="loading" @click="refresh"><RefreshCw :size="14" />刷新</t-button>
        </div>
      </div>
    </section>
    <p v-if="error" class="error" role="alert">执行记录加载失败：{{ error }} <button @click="refresh">重试</button></p>
    <div v-if="filtered.length" class="split-traces">
      <section class="card trace-list">
        <header><strong>执行记录 · {{ filtered.length }}</strong><small class="muted">北京时间</small></header>
        <div ref="list" class="records">
          <button v-for="row in filtered" :key="row.trace_id"
            v-memo="[row, selected === row.trace_id, row.status === 'running' ? now : 0]"
            :class="[row.status, { chosen: selected === row.trace_id }]" :aria-pressed="selected === row.trace_id" @click="select(row.trace_id, true)">
            <span class="pair">
              <span><i class="trace-dot" />{{ statuses[row.status] }} · {{ categories[row.category ?? ''] || row.category || '其他' }}</span>
              <time>{{ timestamp(row.started_at) }}</time>
            </span>
            <span class="pair"><strong>{{ row.operation || row.name }}</strong><span>{{ duration(elapsed(row, now)) }}</span></span>
            <span v-if="row.model || row.provider" class="muted">{{ modelLabel(row) }}</span>
            <span class="muted">模型调用 {{ row.llm_calls }} 次 · {{ row.total_tokens.toLocaleString() }} Token</span>
            <span v-if="failed(row)" class="error-strip">{{ [row.failed_stage, row.error_code, row.error_summary].filter(Boolean).join(' · ') || '执行异常' }}</span>
          </button>
        </div>
      </section>
      <div ref="timeline" class="timeline">
        <p v-if="detailError" class="error" role="alert">{{ detailError }} <button @click="loadDetail(selected)">重试</button></p>
        <TraceWaterfall v-if="detail" :detail="detail" :now="now" :selected="spanID" @jump="jump" @inspect="spanID = $event" />
        <div v-else-if="!detailError" class="card empty">正在加载执行线…</div>
      </div>
    </div>
    <div v-else-if="!error" class="card empty">{{ loading ? '正在读取执行记录…' : rows.length ? '没有符合筛选条件的执行记录' : '等待新的执行记录…' }}</div>
    <TraceSpanDrawer v-if="detail && selectedSpan" :detail="detail" :span="selectedSpan" :now="now" @close="spanID = ''" />
  </template>
</template>

<style scoped>
.connection { white-space: nowrap }
.trace-tabs { margin-bottom: 16px }
.filters { padding: 14px 18px; margin-bottom: 16px }
.filters .toolbar { margin-bottom: 0 }
.filters .toolbar + .toolbar { margin-top: 12px; justify-content: space-between }
.query { position: relative; flex: 1 1 240px; min-width: 0 }
.query svg { position: absolute; top: 50%; left: 12px; transform: translateY(-50%); color: var(--muted) }
.query input { width: 100%; padding-left: 34px }
.filters select, .query input { padding-block: 6px }
.filters .check { font-size: 13px; color: var(--text); cursor: pointer }
.filters input[type=checkbox] { accent-color: var(--primary) }
.live-tools,.modes { display: flex; flex-wrap: wrap; gap: 6px; align-items: center }
.live-tools :deep(svg) { margin-right: 4px }
.modes button { font-size: 13px; padding: 5px 10px; color: var(--muted); border: none; background: transparent; border-radius: 6px }
.modes button:hover { background: var(--hover) }
.modes button.active { color: var(--primary); background: var(--soft); font-weight: 600 }
.modes b { font-size: 11px; padding: 1px 6px; border-radius: 9px; margin-left: 3px; color: var(--danger); background: color-mix(in srgb,var(--danger) 12%,transparent) }
.split-traces { display: grid; grid-template-columns: minmax(280px,29%) minmax(0,1fr); gap: 16px; align-items: start }
.timeline { min-width: 0; scroll-margin-top: 68px }
.trace-list { padding: 0; overflow: hidden; min-width: 0 }
.trace-list header { display: flex; justify-content: space-between; padding: 12px 15px; border-bottom: 1px solid var(--border) }
.records { overflow-y: auto; max-height: max(450px,calc(100vh - 405px)); scrollbar-width: thin }
.records button { display: grid; width: 100%; gap: 3px; padding: 12px 14px; border: 0; border-left: 3px solid transparent; background: none; color: var(--text); text-align: left; font-size: 12px; overflow-wrap: anywhere }
.records button + button { border-top: 1px solid var(--border) }
.records button:hover { background: var(--hover) }
.records button.chosen { background: var(--soft); border-left-color: var(--primary) }
.pair { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 3px 6px }
.pair strong { font-size: 14px }
.pair time { font-size: 11px; color: var(--muted) }
.trace-dot { display: inline-block; width: 7px; height: 7px; background: var(--state); border-radius: 50%; margin: 0 6px 1px 0 }
.ok { --state: var(--success) }
.error { --state: var(--danger) }
.degraded { --state: #d98a21 }
.running { --state: var(--primary) }
@media(prefers-reduced-motion:no-preference) {
  .running .trace-dot { animation: pulse 1.6s ease infinite }
  @keyframes pulse { 50% { box-shadow: 0 0 0 4px var(--soft); opacity: .6 } }
}
.error-strip { margin-top: 4px; padding: 6px 8px; border-left: 2px solid var(--state); background: color-mix(in srgb,var(--state) 10%,transparent); border-radius: 3px }
@media(max-width:1100px) {
  .split-traces { grid-template-columns: minmax(0,1fr); gap: 12px }
  .trace-list { margin-bottom: 0 }
  .records { max-height: 270px }
}
@media(max-width:760px) {
  .trace-tabs { max-width: 100%; gap: 2px; display: grid; grid-template-columns: repeat(3,1fr) }
  .trace-tabs button { padding: 5px 1px; font-size: 12px }
  .filters { padding: 10px }
  .modes { flex-wrap: wrap; gap: 2px }
  .modes button { font-size: 12px; padding: 4px }
  .records { max-height: 225px }
}
</style>
