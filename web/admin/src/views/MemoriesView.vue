<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { Brain, Search, Plus } from 'lucide-vue-next'
import { api, post, gatewayAPI } from '../api'
import { useResource } from '../useResource'
import DataTable from '../components/DataTable.vue'

interface MemoryEdit {
  id: number
  thread: string
  subject: string
  fact_key: string
  body: string
  format: string
  memory_type: string
  visibility: string
  visibility_level: string
  external_allowed: boolean
  card?: Record<string, unknown>
}
type MemoryRow = Omit<MemoryEdit, 'thread'> & { thread_id: string | null }
interface IndexConfig {
  raptor_enabled: boolean | null
  graph_enabled: boolean | null
  raptor_effective: boolean
  graph_effective: boolean
}

const layers = { L0: '轨迹', L1: '记忆', L2: '索引', L3: '画像' }
const layer = ref<keyof typeof layers>('L1'), platform = ref('all')
const preset = ref(''), manualSubject = ref('')
const subject = computed(() => preset.value === 'manual' ? manualSubject.value.trim() : preset.value)
const rows = ref<any[]>([]), loading = ref(false), error = ref(''), pendingFilter = ref(false)
const platforms = useResource(async () => [...new Set((await gatewayAPI.list()).platforms.map(p => p.platform))])
const indexConfig = useResource(() => api<IndexConfig>('/api/admin/memories/config'))
const threads = ref<any[]>([]), threadError = ref('')
const drawer = ref(false), busy = ref(false), savingIndex = ref(false)
const recallSubject = ref(''), selectedThread = ref(''), query = ref(''), diagnosis = ref<any>(), recalling = ref(false)
const recallThread = computed(() => threads.value.find(t => t.id === selectedThread.value))
const sourceColumns = computed(() => [{ key:'platform', label:'来源' }, ...columns.value])
const bindingLabel = (row:any) => row.binding_status==='bound' ? '已绑定 QQ '+row.bound_qq_actor_id : '未绑定（仅 L0 瞬时）'
const diagnosticTime = (value: string) => new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai' })
const columns = computed(() => layer.value === 'L1' ? [{ key: 'fact_key', label: '记忆名称' }, { key: 'subject', label: '所属好友' }, { key: 'format', label: '格式' }, { key: 'memory_type', label: '类型' }, { key: 'visibility_level', label: '可见性' }, { key: 'body', label: '内容' }, { key: 'active', label: '有效' }] : layer.value === 'L0' ? [{ key: 'subject', label: '发言人' }, { key: 'role', label: '角色' }, { key: 'body', label: '对话原文' }, { key: 'received_at', label: '时间' }] : [{ key: 'scope_key', label: '范围' }, { key: 'body', label: '内容' }, { key: layer.value === 'L2' ? 'kind' : 'generation', label: layer.value === 'L2' ? '类型' : '版本' }])

function rowKey(row: any, index: number) {
  return layer.value === 'L0'
    ? [row.source_id, row.thread_id, row.id, row.seq, row.role, index].join('/')
    : row.id ?? index
}

let requestSequence = 0
watch([layer, platform, preset, manualSubject], () => {
  ++requestSequence
  rows.value = []
  error.value = ''
  loading.value = false
  pendingFilter.value = true
  drawer.value = false
}, { flush: 'sync' })

async function load() {
  const request = ++requestSequence
  pendingFilter.value = false
  loading.value = true
  error.value = ''
  rows.value = []
  try {
    const params = new URLSearchParams({ layer: layer.value, platform: platform.value, subject: subject.value })
    const result = await api('/api/admin/memories?' + params)
    if (request === requestSequence) rows.value = result || []
  } catch (e: any) {
    if (request === requestSequence) error.value = e.message
  } finally {
    if (request === requestSequence) loading.value = false
  }
}

async function loadThreads() {
  threadError.value = ''
  try { threads.value = await api('/api/admin/threads') || [] }
  catch (e: any) { threadError.value = e.message }
}

async function saveIndex() {
  if (!indexConfig.data) return
  savingIndex.value = true
  const { raptor_enabled, graph_enabled } = indexConfig.data
  try {
    await api('/api/admin/memories/config', { method: 'PUT', body: JSON.stringify({ raptor_enabled, graph_enabled }) })
    MessagePlugin.success('索引开关已热更新')
    await indexConfig.load()
  } catch (e: any) { MessagePlugin.error(e.message) }
  finally { savingIndex.value = false }
}

function memoryForm(row?: MemoryRow): MemoryEdit {
  return {
    id: row?.id ?? 0,
    thread: row?.thread_id ?? '',
    subject: row?.subject ?? '',
    fact_key: row?.fact_key ?? '',
    body: row?.body ?? '',
    format: row?.format ?? 'simple_note',
    memory_type: row?.memory_type ?? 'semantic',
    visibility: row?.visibility ?? 'PRIVATE',
    visibility_level: row?.visibility_level ?? 'private_only',
    external_allowed: row?.external_allowed ?? true,
    card: row?.card,
  }
}
const form = ref(memoryForm())
const groupThread = ref(false)
function edit(row?: MemoryRow) {
  form.value = memoryForm(row)
  groupThread.value = row?.visibility === 'GROUP_ONLY'
  drawer.value = true
}
function selectThread() {
  const draft = form.value
  const thread = threads.value.find(t => t.id === draft.thread)
  groupThread.value = thread?.kind === 'group'
  draft.subject = draft.thread === 'public' ? 'bot' : thread?.owner_id || ''
  draft.visibility = draft.thread === 'public' ? 'BOT_PUBLIC' : thread?.kind === 'group' ? 'GROUP_ONLY' : 'PRIVATE'
}
async function save(remove = false, row?: MemoryRow) {
  const draft = row ? memoryForm(row) : form.value
  busy.value = true
  try {
    const { id, thread, subject, fact_key, body, format, memory_type, visibility, visibility_level, external_allowed, card } = draft
    await post('/api/admin/memories', {
      id, thread: visibility === 'BOT_PUBLIC' ? '' : thread, subject, fact_key, body,
      format, memory_type, visibility, visibility_level, external_allowed, card, delete: remove,
    })
    if (form.value === draft) drawer.value = false
    MessagePlugin.success(remove ? '记忆已撤回' : '记忆已保存')
    await load()
  } catch (e: any) { MessagePlugin.error(e.message) }
  finally { busy.value = false }
}

let recallSequence = 0
watch([selectedThread, recallSubject, query], () => {
  ++recallSequence
  diagnosis.value = undefined
  recalling.value = false
}, { flush: 'sync' })
async function recall() {
  const t = recallThread.value
  if (!t || !query.value || (t.kind === 'group' && !recallSubject.value)) return
  const request = ++recallSequence
  const subject = t.kind === 'group' ? recallSubject.value : t.owner_id
  recalling.value = true
  diagnosis.value = undefined
  try {
    const result = await post('/api/admin/memories/recall', { thread: t.id, subject, kind: t.kind, group: t.group_id || '', query: query.value })
    if (request === recallSequence) diagnosis.value = result
  } catch (e: any) { if (request === recallSequence) MessagePlugin.error(e.message) }
  finally { if (request === recallSequence) recalling.value = false }
}
onMounted(() => {
  load()
  platforms.load()
  indexConfig.load()
  loadThreads()
})
</script>

<template>
<div class="page-heading">
  <div><h1>记忆空间</h1><p>查看对话、记忆和画像，模拟指定会话的召回过程。</p></div>
  <t-button @click="edit()"><Plus :size="16" />新增记忆</t-button>
</div>
<section class="card">
  <div class="toolbar">
    <div class="tabs">
      <button v-for="(label, key) in layers" :key="key" :class="{ active: layer === key }" :aria-pressed="layer === key" @click="layer = key; load()">{{ key }} · {{ label }}</button>
    </div>
    <select v-model="platform" aria-label="记忆来源" @change="load">
      <option value="all">全部来源</option><option value="qq">QQ</option>
      <option v-for="p in platforms.data" :key="p" :value="p">{{ p }}</option>
    </select>
    <select v-model="preset" aria-label="记忆主体" @change="load">
      <option value="">全部主体</option><option value="manual">指定好友 / 用户</option>
      <option value="bot">管理员 Bot 设定</option><option value="bot_self">星奈见闻沉淀</option>
    </select>
    <input v-if="preset === 'manual'" v-model="manualSubject" aria-label="用户 ID" placeholder="好友 QQ 或平台用户 ID" @keyup.enter="load" />
    <t-button variant="outline" @click="load"><Search :size="14" />查询</t-button>
  </div>
  <p v-if="platforms.error" class="error">来源加载失败 · {{ platforms.error }} <button class="link" @click="platforms.load">重试</button></p>
  <DataTable :rows="rows" :columns="sourceColumns" :row-key="rowKey" :loading="loading" :error="error" :empty="pendingFilter ? '按回车或点击查询' : '此范围内暂无记录'">
    <template #platform="{ row }">
      <span v-if="row.platform" class="pill">{{ row.platform === 'qq' ? 'QQ' : row.platform }}</span>
      <div v-if="layer === 'L0' && row.binding_status"><t-tag :theme="row.binding_status === 'bound' ? 'success' : 'default'">{{ bindingLabel(row) }}</t-tag></div>
    </template>
    <template v-if="layer === 'L1'" #actions="{ row }">
      <t-button size="small" variant="text" @click="edit(row)">编辑</t-button>
      <t-button v-if="row.active" size="small" variant="text" theme="danger" :disabled="busy" @click="save(true, row)">撤回</t-button>
    </template>
  </DataTable>
</section>
<section class="card">
  <h2>结构化索引</h2>
  <p v-if="indexConfig.loading" class="muted">正在读取配置…</p>
  <p v-else-if="indexConfig.error" class="error">{{ indexConfig.error }} <button class="link" @click="indexConfig.load">重试</button></p>
  <div v-else-if="indexConfig.data" class="toolbar">
    <label v-for="key in (['raptor', 'graph'] as const)" :key="key">
      {{ key === 'raptor' ? 'RAPTOR' : 'Graph' }} · 当前{{ indexConfig.data[`${key}_effective`] ? '已开启' : '已关闭' }}
      <select v-model="indexConfig.data[`${key}_enabled`]">
        <option :value="null">跟随部署配置</option><option :value="true">开启</option><option :value="false">关闭</option>
      </select>
    </label>
    <t-button :loading="savingIndex" @click="saveIndex">保存热配置</t-button>
  </div>
</section>
<section class="card">
<p v-if="threadError" class="error">会话加载失败 · {{ threadError }} <button class="link" @click="loadThreads">重试</button></p>
<div class="card-header"><h2><Brain :size="18" /> 召回沙盒</h2><span class="pill">只读诊断</span></div><p class="muted">复现当前会话的准入和检索过程，不增加访问次数、不写入向量或对话记录。</p><div class="toolbar"><select v-model="selectedThread" aria-label="召回会话"><option value="">选择会话</option><option v-for="t in threads" :key="t.id" :value="t.id">{{ t.kind === 'dm' ? '好友' : '群聊' }} {{ t.owner_id || t.group_id }}</option></select><input v-if="recallThread?.kind === 'group'" v-model="recallSubject" placeholder="发言人 QQ 号" aria-label="发言人 QQ 号" /><input v-model="query" class="grow" placeholder="试着问一句，例如：我之前提过的兴趣是什么？" @keyup.enter="recall" /><t-button :loading="recalling" :disabled="!selectedThread || !query || (recallThread?.kind === 'group' && !recallSubject)" @click="recall">模拟召回</t-button></div><template v-if="diagnosis">
 <div class="notice">{{ diagnosis.reason }} · {{ diagnosis.duration_ms.toFixed(1) }} ms</div>
 <section class="recall-layer"><h3>L3 开局导航与称呼 <t-tag>{{ diagnosis.l3?.length || 0 }} 条</t-tag></h3><p v-for="line in diagnosis.l3 || []" :key="line">{{ line }}</p><p v-if="!diagnosis.l3?.length" class="muted">{{ diagnosis.l3_note }}</p></section>
 <section class="recall-layer"><h3>L0 近期热轨迹 <t-tag>{{ diagnosis.l0_hot?.length || 0 }} 条</t-tag></h3><article v-for="(m, i) in diagnosis.l0_hot || []" :key="i" class="candidate"><t-tag>{{ m.track === 'main' ? '主对话轨' : '群聊背景' }}</t-tag> <strong>{{ m.speaker || m.role }}</strong> · {{ diagnosticTime(m.received_at) }} <small v-if="m.in_topology" class="muted">拓扑链</small><p class="memory-body">{{ m.body }}</p><small class="muted">{{ m.role }} · topic {{ m.topic_id || '未分轨' }}</small></article><p v-if="!diagnosis.l0_hot?.length" class="muted">{{ diagnosis.l0_hot_note }}</p></section>
 <section class="recall-layer"><h3>L0 跨期情景回忆 <t-tag>{{ diagnosis.l0?.length || 0 }} / {{ diagnosis.l0_total || 0 }}</t-tag></h3><article v-for="p in diagnosis.l0 || []" :key="p.id"><strong>{{ p.label }}</strong> · 综合分 {{ p.score.toFixed(3) }}<p>{{ p.summary }}</p></article><p v-if="!diagnosis.l0?.length" class="muted">{{ diagnosis.l0_note }}</p><details><summary>查看情景候选与过滤原因（{{ diagnosis.l0_candidates?.length || 0 }} 条）</summary><p v-for="p in diagnosis.l0_candidates || []" :key="p.id">{{ p.cross_group ? '跨群' : '同会话' }} · {{ p.score.toFixed(3) }} · {{ p.filter_reason || '已入选' }}<br>{{ p.summary }}</p></details></section>
 <section class="recall-layer"><h3>L2 话题摘要 / RAPTOR / Graph</h3><div class="toolbar"><t-tag>RAPTOR: {{ diagnosis.l2_status?.raptor_enabled ? '开启' : '关闭' }} ({{ diagnosis.l2_status?.raptor_node_count || 0 }} 节点)</t-tag><t-tag>Graph: {{ diagnosis.l2_status?.graph_enabled ? '开启' : '关闭' }} ({{ diagnosis.l2_status?.graph_edge_count || 0 }} 条边)</t-tag><t-tag>话题摘要: {{ diagnosis.l2_status?.topic_summary_count || 0 }} 条</t-tag></div><p v-for="line in diagnosis.l2 || []" :key="line">{{ line }}</p><p v-if="!diagnosis.l2?.length" class="muted">{{ diagnosis.l2_note }}</p></section>
 <section class="recall-layer"><h3>L1 记忆卡片检索阶段 <t-tag>最终入选 {{ diagnosis.facts?.length || 0 }} 条</t-tag></h3><t-collapse><t-collapse-panel v-for="stage in diagnosis.stages || []" :key="stage.name" :value="stage.name" :header="`${stage.name} · ${stage.candidates?.length || 0} 条 · ${stage.duration_ms.toFixed(1)} ms`"><div v-for="(fact, index) in stage.candidates || []" :key="fact.ID" class="candidate"><strong>{{ index + 1 }}. {{ fact.Key }}</strong><span class="muted"> #{{ fact.ID }}</span><p class="memory-body">{{ fact.Body }}</p><small>得分 {{ fact.Score?.toFixed(3) ?? '尚未评分' }} {{ fact.FilterReason }}</small></div><p v-if="!stage.candidates?.length" class="muted">本阶段无候选</p></t-collapse-panel></t-collapse></section>
</template></section>

<t-drawer v-model:visible="drawer" :header="form.id ? '编辑记忆' : '新增记忆'" size="560px" :footer="false">
  <form @submit.prevent="save()">
    <div class="form-grid">
      <template v-if="form.id">
        <div class="wide notice">原主体 · {{ form.subject }}<br>原会话 · {{ form.thread || '全局公开记忆' }}</div>
        <label class="wide">范围
          <select v-model="form.visibility">
            <option v-if="form.thread && !groupThread" value="PRIVATE">好友私聊</option>
            <option v-if="form.thread && groupThread" value="GROUP_ONLY">所属群聊</option>
            <option value="BOT_PUBLIC">全局公开记忆</option>
          </select>
        </label>
      </template>
      <template v-else>
        <p v-if="threadError" class="wide error">{{ threadError }} <button type="button" class="link" @click="loadThreads">重试</button></p>
        <label class="wide">会话
          <select v-model="form.thread" required @change="selectThread">
            <option value="">请选择会话</option><option value="public">全局公开记忆</option>
            <option v-for="t in threads" :key="t.id" :value="t.id">{{ t.kind === 'dm' ? '好友' : '群聊' }} · {{ t.owner_id || t.group_id }}</option>
          </select>
        </label>
        <label v-if="form.thread" class="wide">所属用户<input v-model="form.subject" :readonly="!groupThread" placeholder="好友 QQ 或 bot" /></label>
      </template>
      <p v-if="form.visibility === 'BOT_PUBLIC'" class="wide muted">公开记忆不关联会话，保存后可跨会话使用。</p>
      <label class="wide">记忆名称<input v-model="form.fact_key" maxlength="50" required /></label>
      <label class="wide">正文<textarea v-model="form.body" required></textarea></label><label>存储格式<select v-model="form.format"><option v-for="f in ['simple_note','enhanced_note','json_card','advanced_json_card']" :key="f">{{ f }}</option></select></label><label>记忆类型<select v-model="form.memory_type"><option>semantic</option><option>procedural</option><option>episodic</option></select></label><label>可见性<select v-model="form.visibility_level"><option value="private_only">仅本人私聊</option><option value="chat_shareable">本人发言时可群聊带入</option></select></label><label class="check"><input v-model="form.external_allowed" type="checkbox" />允许模型使用</label>
    </div>
    <div class="actions form-actions"><t-button type="submit" :loading="busy">保存记忆</t-button><t-button variant="outline" @click="drawer = false">取消</t-button></div>
  </form>
</t-drawer>
</template>
