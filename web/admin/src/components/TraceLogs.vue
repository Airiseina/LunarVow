<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref, shallowRef } from 'vue'
import { Pause, Play, Trash2 } from 'lucide-vue-next'
import { api } from '../api'
import { fieldText, type LogEvent } from '../traces'

defineEmits<{ jump: [id: string, span?: string] }>()
const events = shallowRef<LogEvent[]>([]), selected = ref<LogEvent>()
const paused = ref(false), status = ref('正在连接'), filter = ref(''), level = ref(''), drawer = ref(false), error = ref('')
const filtered = computed(() => events.value.filter(e => (!level.value || e.level === level.value) &&
  JSON.stringify(e).toLowerCase().includes(filter.value.toLowerCase())).reverse())
function inspect(e: LogEvent) { selected.value = e; drawer.value = true }
function append(e: LogEvent) {
  if (!paused.value && !events.value.some(v => v.id === e.id)) events.value = [...events.value, e].slice(-200)
}
let initial: AbortController
let source: EventSource | undefined
async function connect() {
  initial?.abort()
  source?.close()
  const call = initial = new AbortController()
  error.value = ''
  status.value = '正在连接'
  let opened = false
  try {
    const snapshot = await api<LogEvent[]>('/api/admin/traces', { signal: call.signal })
    if (call.signal.aborted) return
    events.value = snapshot.slice(-200)
    source = new EventSource('/api/admin/traces/stream')
    source.onopen = () => { opened = true; status.value = '已连接' }
    source.onerror = () => { status.value = opened ? '正在重连' : '连接失败' }
    source.addEventListener('trace', event => append(JSON.parse((event as MessageEvent).data)))
  } catch (e) {
    if (!call.signal.aborted) {
      status.value = '初始日志加载失败'
      error.value = (e as Error).message
    }
  }
}
onMounted(connect)
onBeforeUnmount(() => { initial?.abort(); source?.close() })
</script>

<template>
  <section class="card">
    <div class="toolbar">
      <input v-model="filter" class="grow" type="search" placeholder="搜索会话、记忆名称或环节" aria-label="搜索日志" />
      <select v-model="level" aria-label="日志级别"><option value="">全部级别</option><option>DEBUG</option><option>INFO</option><option>WARN</option><option>ERROR</option></select>
      <t-button variant="outline" @click="paused = !paused"><Play v-if="paused" :size="14" /><Pause v-else :size="14" />{{ paused ? '继续' : '暂停' }}</t-button>
      <t-button variant="text" @click="events = []"><Trash2 :size="14" />清空当前视图</t-button>
      <small class="muted">{{ filtered.length }} / 200 条 · {{ paused ? '已暂停' : status }}</small>
    </div>
    <p v-if="error || status === '连接失败' || status === '正在重连'" role="alert" class="error">
      {{ error || status }} <button @click="connect">重试</button>
    </p>
    <div v-for="event in filtered" :key="event.id" class="trace-row" @click="inspect(event)">
      <span class="muted">{{ event.time }}</span>
      <span class="pill" :class="{ bad: event.level === 'ERROR' }">{{ event.level }}</span>
      <span>{{ event.message }}<span class="trace-fields muted">{{ Object.entries(event.fields).map(([k,v]) => k + '=' + fieldText(v)).join(' · ') }}</span></span>
      <span class="links">
        <button v-if="event.fields.trace_id" @click.stop="$emit('jump', event.fields.trace_id, event.fields.span_id)">查看执行线 →</button>
        <button @click.stop="inspect(event)">详情 →</button>
      </span>
    </div>
    <div v-if="!filtered.length && !error" class="empty">{{ events.length ? '没有符合筛选条件的日志' : status === '已连接' ? '等待新的运行事件…' : status }}</div>
  </section>
  <t-drawer v-model:visible="drawer" header="事件详情" size="min(600px, 100vw)" :footer="false" :close-btn="true">
    <template v-if="selected">
      <span class="pill">{{ selected.level }}</span>
      <h2>{{ selected.message }}</h2><p class="muted">{{ selected.time }} · #{{ selected.id }}</p>
      <div v-for="(value, key) in selected.fields" :key="key" class="candidate"><strong>{{ key }}</strong><pre>{{ fieldText(value) }}</pre></div>
    </template>
  </t-drawer>
</template>

<style scoped>
.trace-row { cursor: pointer; overflow-wrap: anywhere }
.trace-row .pill { white-space: nowrap; padding-inline: 5px; text-align: center }
.trace-fields { display: block }
.links { display: flex; gap: 8px; flex-wrap: wrap; align-items: center }
.links button { padding: 0; border: 0; background: transparent; color: var(--primary) }
h2 { margin-top: 20px; overflow-wrap: anywhere }
@media(max-width:760px) { .links { grid-column: 1 / -1 } }
</style>
