<script setup lang="ts">
import { onBeforeUnmount, onMounted, reactive, ref, shallowRef } from 'vue'
import { api } from '../api'
import { duration, mergeHistory, modelLabel, timestamp, type ErrorPage } from '../traces'

defineEmits<{ jump: [id: string] }>()
const filter = reactive({ role: '', operation: '', provider: '', q: '' })
const page = shallowRef<ErrorPage>({ items: [], next_before_id: 0 })
const busy = ref(false), error = ref('')
let query = '', request: AbortController | undefined

async function load(before = 0) {
  request?.abort()
  const call = request = new AbortController()
  if (!before) {
    const params = new URLSearchParams()
    for (const [k, v] of Object.entries(filter)) if (v.trim()) params.set(k, v.trim())
    query = params.toString()
    page.value = { items: [], next_before_id: 0 }
  }
  busy.value = true
  error.value = ''
  try {
    const params = new URLSearchParams(query)
    if (before) params.set('before_id', String(before))
    const result = await api<ErrorPage>('/api/admin/executions/history?' + params, { signal: call.signal })
    if (!call.signal.aborted) page.value = mergeHistory(page.value, result, before)
  } catch (e) {
    if (!call.signal.aborted) error.value = (e as Error).message
  } finally {
    if (request === call) busy.value = false
  }
}
function reset() {
  Object.assign(filter, { role: '', operation: '', provider: '', q: '' })
  void load()
}
onMounted(() => load())
onBeforeUnmount(() => request?.abort())
</script>

<template>
  <section class="card history">
    <form class="toolbar" @submit.prevent="load()">
      <input v-model="filter.role" type="search" placeholder="角色，如 chat" aria-label="角色" />
      <input v-model="filter.operation" type="search" placeholder="操作，如 chat.reply" aria-label="操作" />
      <input v-model="filter.provider" type="search" placeholder="供应商" aria-label="供应商" />
      <input v-model="filter.q" type="search" placeholder="搜索错误、模型或 ID" aria-label="搜索历史报错" />
      <t-button type="submit" :loading="busy">查询</t-button><t-button variant="text" @click="reset">清空筛选</t-button>
    </form>
    <p class="muted">按北京时间倒序显示失败的模型调用。重启后仍可查看已记录的错误详情。</p>
    <article v-for="row in page.items" :key="row.id">
      <div class="headline">
        <strong>{{ row.operation || row.purpose || row.role }}</strong>
        <span v-if="row.http_status" class="pill bad">HTTP {{ row.http_status }}</span>
        <strong class="error">{{ row.error_code || '调用失败' }}</strong>
        <time class="muted">{{ timestamp(row.started_at, true) }} · {{ duration(row.duration_ms) }}</time>
      </div>
      <div>{{ row.role }} · {{ modelLabel(row) }} · 第 {{ row.attempt }} 次尝试 · {{ row.total_tokens }} Token</div>
      <p :class="{ muted: !row.error_detail }">{{ row.error_detail || '该记录没有错误摘要' }}</p>
      <div class="meta">
        <small class="muted">#{{ row.id }} <template v-if="row.trace_id">· {{ row.trace_id }}</template></small>
        <button v-if="row.trace_id" @click="$emit('jump', row.trace_id)">查看执行线 →</button>
      </div>
    </article>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div v-else-if="!page.items.length" class="empty">{{ busy ? '正在读取历史记录…' : '没有符合条件的报错记录' }}</div>
    <div v-if="page.next_before_id" class="more">
      <t-button variant="outline" :loading="busy" @click="load(page.next_before_id)">加载更多</t-button>
    </div>
  </section>
</template>

<style scoped>
.history { font-size: 13px; overflow-wrap: anywhere }
.toolbar input { flex: 1 1 130px; min-width: 0 }
.toolbar input:last-of-type { flex-basis: 180px }
article { border-top: 1px solid var(--border); padding: 16px 0 }
.headline,.meta { display: flex; gap: 5px 12px; align-items: center; flex-wrap: wrap }
.headline { margin-bottom: 6px }
.headline strong { font-size: 14px }
time,button:not(.t-button) { margin-left: auto }
article p { padding: 8px 10px; margin: 8px 0; border-radius: 5px; background: var(--bg); white-space: pre-wrap }
.meta button { background: none; border: none; color: var(--primary); padding: 4px 0 }
.more { text-align: center; margin-top: 12px }
@media(max-width:760px) { time { width: 100% } .toolbar input { flex-basis: 100% } }
</style>
