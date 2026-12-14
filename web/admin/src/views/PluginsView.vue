<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
import { hydrateConfig, submitConfig } from '../components/pluginSchema'
import SchemaForm from '../components/SchemaForm.vue'
import {
  usePluginStore, runtimeLabels, runtimeDescriptions, capabilityLabels, capabilityDescriptions,
  httpLink, copyPluginText, type RunnerLogs,
} from '../components/pluginStore'

const builtin = ref<any[]>([]), external = ref<any[]>([]), error = ref(''), busy = ref(false)
const connecting = ref(false), selected = ref<any>(null), detailTab = ref<'config' | 'ops' | 'security' | 'delivery'>('config')
const token = ref(''), configValues = ref<Record<string, any>>({})
const connection = reactive({ plugin_id: '', name: '', mode: 'pull', repo_url: '', endpoint_url: '', bearer_token: '', granted_capabilities: ['push_forward'] })
const caps = ['pull_read', 'push_forward', 'life_feed', 'profile_write', 'chat_tool']
const fieldErrors = ref<Record<string, string>>({})
const activeTab = ref('installed')
const store = usePluginStore(external, load)
const {
  catalog, storeError, catalogLoading, keyword, runtime, filteredCatalog, platform, updateFor, installDisabled, installLabel,
  registries, registriesVisible, registryError, registryBusy, registryEditing, editingRegistryID, registryForm,
  syncing, preparing, installing, upgrading, storeBusy, githubVisible, githubRepo, githubPluginID, githubError,
  installVisible, preview, grants, installResult, installError, needsPreview, sourceLabel, installedVersion,
  loadCatalog, loadRegistries, openRegistries, syncRegistries, editRegistry, saveRegistry, toggleRegistry, deleteRegistry,
  openGitHub, prepareInstall, prepareGitHub, retryPreview, confirmInstall, closeInstall, upgrade,
} = store
const runnerLogs = ref<RunnerLogs | null>(null), runnerLogsError = ref(''), runnerLogsLoading = ref(false)
const deleting = ref<any>(null), purgeData = ref(false)
let logRequest = 0

const onlineCount = computed(() => external.value.filter(p => p.online).length)
const updatableCount = computed(() => external.value.filter(p => !!updateFor(p.plugin_id)).length)
const fieldErrorEntries = computed(() => Object.entries(fieldErrors.value))
const declaredCaps = computed<string[]>(() => selected.value?.capabilities || [])
const otherCaps = computed(() => caps.filter(cap => !declaredCaps.value.includes(cap)))
function hasCap(p: any, cap: string) {
  return !!(p?.capabilities?.includes(cap) || p?.granted_capabilities?.includes(cap))
}
function supportsPullForward(p: any) {
  return p?.mode === 'http' && hasCap(p, 'pull_read')
}
function supportsDelivery(p: any) {
  return supportsPullForward(p) || hasCap(p, 'push_forward') || (p?.recent_runs?.length > 0)
}
const showPullForward = computed(() => supportsPullForward(selected.value))
const showDelivery = computed(() => supportsDelivery(selected.value))
const pullForwardBusy = ref(false)
const pullForwardOptions = reactive({ max_items: 10, topics: '', dedup_hours: 24 })
const pullForwardReason = computed(() => !selected.value?.enabled ? '请先启用插件' : !selected.value?.granted_capabilities?.includes('pull_read') ? '请先授予「读取公开素材（pull_read）」能力' : '')

const scheduleBusy=ref(false)
const schedule=reactive({enabled:false,times:[] as string[],max_items:10,topics:'',dedup_hours:24})
function syncSchedule(p:any){
 const opts=p.schedule_options||{}
 const fallbackTopics=Array.isArray(p.config_values?.topics)?p.config_values.topics:[]
 const topics=Array.isArray(opts.topics)?opts.topics:fallbackTopics
 Object.assign(schedule,{enabled:!!p.schedule_enabled,times:[...(p.schedule_times||[])],max_items:opts.max_items||10,topics:topics.join('、'),dedup_hours:opts.dedup_hours||24})
}
function addScheduleTime(){if(schedule.times.length<6)schedule.times.push('08:30')}
async function saveSchedule(){
 const id=selected.value?.plugin_id;if(!id||scheduleBusy.value)return
 scheduleBusy.value=true
 try{
  await api(`/api/admin/plugins/${encodeURIComponent(id)}/schedule`,{method:'PUT',body:JSON.stringify({schedule_enabled:schedule.enabled,schedule_times:schedule.times,schedule_options:{max_items:Number(schedule.max_items),topics:schedule.topics.split(/[,，、\n]/).map(v=>v.trim()).filter(Boolean),dedup_hours:Number(schedule.dedup_hours)}})})
  await load();if(selected.value?.plugin_id===id)syncSchedule(selected.value)
  MessagePlugin.success('定时转发已保存并热生效')
 }catch(e:any){MessagePlugin.error(e.message)}finally{scheduleBusy.value=false}
}

async function pullForward() {
  if (!selected.value || pullForwardBusy.value || pullForwardReason.value) return
  const plugin = selected.value
  pullForwardBusy.value = true
  try {
    const topics = pullForwardOptions.topics.split(/[,，、]/).map(topic => topic.trim()).filter(Boolean)
    const { run } = await post(`/api/admin/plugins/${encodeURIComponent(plugin.plugin_id)}/pull-forward`, {
      max_items: Math.min(20, Math.max(3, Number(pullForwardOptions.max_items) || 10)),
      topics, dedup_hours: Number(pullForwardOptions.dedup_hours),
    })
    if (run.state === 'completed') MessagePlugin.success('素材已总结并推送')
    else MessagePlugin.error(run.error || `推送结果：${run.state}，请查看送达报告`)
    await history(plugin)
  } catch (e: any) { MessagePlugin.error(e.message);await history(plugin) }
  finally { pullForwardBusy.value = false }
}

function closeDetail() { selected.value = null; token.value = ''; logRequest++; runnerLogs.value = null; runnerLogsLoading.value = false }
async function loadRunnerLogs() {
  const id = selected.value?.plugin_id
  if (!id || !selected.value.managed_by_runner) return
  const request = ++logRequest
  runnerLogsLoading.value = true; runnerLogsError.value = ''; runnerLogs.value = null
  try {
    const result = await api<RunnerLogs>(`/api/admin/plugins/${encodeURIComponent(id)}/runner-logs`)
    if (request === logRequest && selected.value?.plugin_id === id) runnerLogs.value = result
  } catch (e: any) { if (request === logRequest) runnerLogsError.value = e.message }
  finally { if (request === logRequest) runnerLogsLoading.value = false }
}
function requestDelete(p: any) { deleting.value = p; purgeData.value = false }
async function deleteManaged() {
  if (!deleting.value || busy.value) return
  const id = deleting.value.plugin_id
  if (await action(`/api/admin/plugins/${encodeURIComponent(id)}`, { operation: 'delete', purge_data: purgeData.value })) {
    deleting.value = null; if (selected.value?.plugin_id === id) closeDetail(); await loadCatalog()
  }
}
function configureInstalled(id: string) {
  const p = external.value.find(p => p.plugin_id === id)
  if (!p) { MessagePlugin.error('插件列表尚未刷新，请刷新后打开配置'); return }
  closeInstall(); activeTab.value = 'installed'; detail(p, 'config')
}
function connectCompose() {
  if (!installResult.value) return
  Object.assign(connection, {
    mode: 'http', plugin_id: installResult.value.plugin_id, name: preview.value?.entry.name || '',
    endpoint_url: installResult.value.endpoint_url || '', bearer_token: installResult.value.bearer_token || '',
    granted_capabilities: [...grants.value],
  })
  closeInstall(); connecting.value = true; token.value = ''
}
async function refreshAll() { await Promise.allSettled([load(), loadCatalog()]) }
function changeTab(value: string | number) { if (value === 'store') void loadCatalog() }
async function saveCaps() {
  if (!await action(`/api/admin/plugins/${selected.value.plugin_id}/capabilities`, { granted: selected.value.granted_capabilities }, 'PUT')) await load()
}
async function connect() {
  try {
    const data = await post('/api/admin/plugins', connection)
    token.value = data.plugin_token; connection.plugin_id = data.plugin_id
    await load(); MessagePlugin.success('插件已接入，请保存一次性 Token')
  } catch (e: any) { MessagePlugin.error(e.message) }
}
function syncPullForwardOptions(p: any, resetDedup = false) {
  pullForwardOptions.max_items = Math.min(20, Math.max(3, Number(p?.config_values?.max_items) || 10))
  pullForwardOptions.topics = Array.isArray(p?.config_values?.topics) ? p.config_values.topics.join('、') : ''
  if (resetDedup) pullForwardOptions.dedup_hours = 24
}
function detail(p: any, tab: 'config' | 'ops' | 'security' | 'delivery' = 'config') {
  logRequest++; runnerLogs.value = null; runnerLogsError.value = ''; runnerLogsLoading.value = false
  fieldErrors.value = {}; selected.value = p
  detailTab.value = tab === 'delivery' && !supportsDelivery(p) ? 'config' : tab
  configValues.value = hydrateConfig(p.config_schema || {}, p.config_values || {})
  syncPullForwardOptions(p, true)
 syncSchedule(p)
  token.value = ''
  if (detailTab.value === 'delivery') void history(p)
}
function switchDetailTab(tab: 'config' | 'ops' | 'security' | 'delivery') {
  if (tab === 'delivery' && !showDelivery.value) return
  detailTab.value = tab
  if (tab === 'delivery' && selected.value) void history(selected.value)
}
function resetConfigForm() {
  if (!selected.value) return
  fieldErrors.value = {}
  configValues.value = hydrateConfig(selected.value.config_schema || {}, selected.value.config_values || {})
}
async function saveConfig() {
  busy.value = true; fieldErrors.value = {}
  try {
    await api(`/api/admin/plugins/${selected.value.plugin_id}/config`, {
      method: 'PUT',
      body: JSON.stringify(submitConfig(selected.value.config_schema || {}, configValues.value)),
    })
    await load()
    if (selected.value) {
      configValues.value = hydrateConfig(selected.value.config_schema || {}, selected.value.config_values || {})
      syncPullForwardOptions(selected.value)
    }
    MessagePlugin.success('配置已保存并热同步')
  } catch (e: any) {
    fieldErrors.value = Object.fromEntries((e.field_errors || []).map((f: any) => [f.path, f.message]))
    const first = fieldErrorEntries.value[0]
    MessagePlugin.error(first ? `${e.message}（${first[0]}：${first[1]}）` : e.message)
  } finally { busy.value = false }
}
async function rotate() {
  try { token.value = (await post(`/api/admin/plugins/${selected.value.plugin_id}/token`, {})).plugin_token }
  catch (e: any) { MessagePlugin.error(e.message) }
}
async function runAction(id: string) {
  if (await action(`/api/admin/plugins/${selected.value.plugin_id}/actions/${id}`, {})) {
    selected.value = external.value.find(p => p.plugin_id === selected.value.plugin_id)
  }
}
const recipient = reactive<Record<string, { kind: string; target_id: string }>>({})
function recipientForm(id: string) { return (recipient[id] ||= { kind: 'dm', target_id: '' }) }
const time = (value: string) => value ? new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai' }) : '尚无记录'
async function load() {
  try {
    const data = await api('/api/admin/plugins')
    builtin.value = data.builtin || []; external.value = data.external || []
    for (const p of external.value) recipient[p.plugin_id] ||= { kind: 'dm', target_id: '' }
    if (selected.value) {
      const current = external.value.find(p => p.plugin_id === selected.value.plugin_id)
      if (current) {
        Object.assign(selected.value, current)
        if (detailTab.value === 'delivery' && !supportsDelivery(selected.value)) detailTab.value = 'config'
      } else closeDetail()
    }
    error.value = ''
  } catch (e: any) { error.value = e.message }
}
async function action(path: string, input: unknown, method = 'POST') {
  busy.value = true
  try {
    const result = await api(path, { method, ...(method === 'DELETE' ? {} : { body: JSON.stringify(input) }) })
    if (result.warning) MessagePlugin.warning(result.warning)
    else MessagePlugin.success('操作已完成')
    await load(); return true
  } catch (e: any) { MessagePlugin.error(e.message); return false }
  finally { busy.value = false }
}
async function addRecipient(id: string) {
  if (await action(`/api/admin/plugins/${id}/recipients`, { ...recipient[id], enabled: true })) recipient[id]!.target_id = ''
}
async function history(p: any) {
  try { p.recent_runs = (await api(`/api/admin/plugins/${p.plugin_id}/runs`)).runs || [] }
  catch (e: any) { MessagePlugin.error(e.message) }
}
async function check(id: string) {
  try { const result = await post(`/api/admin/plugins/${id}`, { operation: 'check' }); MessagePlugin.success(`自检结果：${JSON.stringify(result)}`) }
  catch (e: any) { MessagePlugin.error(e.message) }
}
let refresh: ReturnType<typeof setInterval>
onMounted(async () => { await Promise.allSettled([load(), loadCatalog(), loadRegistries()]); refresh = setInterval(load, 15000) })
onBeforeUnmount(() => { clearInterval(refresh); logRequest++ })
</script>

<template>
  <div class="page-heading">
    <div>
      <h1>插件管理</h1>
      <p>统一管理星奈的外部扩展与内置模块：从商店一键安装云端托管插件，或接入本地/容器插件，按需授权并动态调参。</p>
    </div>
    <div class="toolbar head-actions">
      <t-button variant="outline" @click="connecting=true;token=''">手动接入插件</t-button>
      <t-button variant="outline" @click="refreshAll">刷新</t-button>
    </div>
  </div>
  <p v-if="error" class="error">{{ error }}</p>

  <t-tabs v-model="activeTab" @change="changeTab">
    <!-- ==================== Tab 1: 已安装插件 ==================== -->
    <t-tab-panel value="installed" label="已安装插件">
      <div class="overview-strip">
        <div class="overview-item">
          <span class="muted">云端插件运行时</span>
          <div class="overview-value">
            <t-tag :theme="catalog.runner.ok ? 'success' : 'default'" size="small">{{ catalog.runner.ok ? 'plugin-runner 在线' : '未连接' }}</t-tag>
            <small v-if="catalog.runner.ok" class="muted">{{ platform }}</small>
          </div>
        </div>
        <div class="overview-item">
          <span class="muted">外部插件</span>
          <div class="overview-value"><strong>{{ external.length }}</strong><small class="muted">已装 · {{ onlineCount }} 在线</small></div>
        </div>
        <div class="overview-item">
          <span class="muted">可用更新</span>
          <div class="overview-value"><strong>{{ updatableCount }}</strong><small class="muted">个插件可升级</small></div>
        </div>
        <div class="overview-guide">
          <small class="muted">使用指南：云端托管插件由 <code>plugin-runner</code> 自动运行无需额外容器；点击卡片「配置与管理」即可分区设置信源、动作、权限与推送目标。</small>
        </div>
      </div>

      <div class="section-head">
        <div>
          <h2>外部扩展插件</h2>
          <p class="muted">以独立进程或外部服务运行，与主程序通过协议隔离；只有管理员明确授予的能力才会生效。</p>
        </div>
        <t-button v-if="!external.length" @click="activeTab='store';loadCatalog()">前往插件商店安装</t-button>
      </div>

      <section v-if="!external.length" class="card empty">
        <p>尚未安装外部插件。</p>
        <p class="muted">推荐切换到「插件商店」一键安装云端托管插件，或点击右上角「手动接入插件」连接本地/容器服务。</p>
      </section>

      <div v-else class="installed-grid">
        <article v-for="p in external" :key="p.plugin_id" class="card plugin-card">
          <div class="plugin-card-top">
            <div class="plugin-identity">
              <span class="plugin-monogram" aria-hidden="true">{{ (p.name || p.plugin_id).slice(0, 1) }}</span>
              <div class="identity-text">
                <h3>{{ p.name }}</h3>
                <small class="muted">{{ p.plugin_id }} · v{{ p.version }} · {{ p.mode === 'http' ? 'HTTP 直连' : '拉取心跳' }}</small>
              </div>
            </div>
            <div class="tag-row">
              <t-tag v-if="p.managed_by_runner" theme="primary" size="small" variant="light">云端托管</t-tag>
              <t-tag :theme="p.online ? 'success' : 'default'" size="small">{{ p.online ? '在线' : '离线' }}</t-tag>
              <t-tag :theme="p.enabled ? 'default' : 'warning'" size="small" variant="outline">{{ p.enabled ? '已启用' : '已停用' }}</t-tag>
              <t-tag v-if="updateFor(p.plugin_id)" theme="warning" size="small">可升级 v{{ updateFor(p.plugin_id)?.version }}</t-tag>
            </div>
          </div>

          <p class="plugin-desc">{{ p.description || '暂无插件简介' }}</p>

          <div class="meta-grid">
            <div class="meta-cell">
              <span class="meta-label">已授能力</span>
              <div v-if="p.granted_capabilities?.length" class="chip-list compact">
                <t-tag v-for="cap in p.granted_capabilities" :key="cap" size="small" variant="light">{{ capabilityLabels[cap] || cap }}</t-tag>
                <t-tag v-if="p.mode === 'http' && p.granted_capabilities.includes('pull_read')" size="small" theme="success" variant="light">支持主程序图文推送</t-tag>
              </div>
              <span v-else class="muted">未授予任何能力（点击「配置与管理」授权）</span>
            </div>
            <div class="meta-cell">
              <span class="meta-label">最近状态</span>
              <span>{{ p.last_status || '尚未运行' }}<template v-if="p.last_summary"> · {{ p.last_summary }}</template></span>
            </div>
            <div class="meta-cell">
              <span class="meta-label">最近心跳 / 运行</span>
              <span class="muted">{{ time(p.last_heartbeat_at) }} / {{ time(p.last_run_at) }}</span>
            </div>
          </div>

          <div class="plugin-card-footer">
            <div class="actions">
              <t-button @click="detail(p, 'config')">配置与管理</t-button>
              <t-button variant="outline" @click="detail(p, 'ops')">运行与日志</t-button>
              <t-button v-if="supportsDelivery(p)" variant="outline" @click="detail(p, 'delivery')">推送与历史</t-button>
            </div>
            <div class="actions">
              <t-button v-if="p.managed_by_runner && updateFor(p.plugin_id)" :disabled="busy || storeBusy || !catalog.runner.ok" :loading="upgrading===p.plugin_id" variant="outline" @click="upgrade(p.plugin_id)">一键升级</t-button>
              <t-button v-else-if="updateFor(p.plugin_id)" :disabled="storeBusy" variant="outline" @click="prepareInstall({registry_id:updateFor(p.plugin_id)!.registry_id,plugin_id:p.plugin_id})">查看升级</t-button>
              <t-button :disabled="busy" variant="text" @click="action(`/api/admin/plugins/${p.plugin_id}`, { operation: p.enabled ? 'disable' : 'enable' })">{{ p.enabled ? '停用' : '启用' }}</t-button>
              <t-button v-if="p.managed_by_runner" :disabled="busy || storeBusy" theme="danger" variant="text" @click="requestDelete(p)">卸载</t-button>
              <t-button v-else-if="!p.online" :disabled="busy" theme="danger" variant="text" @click="action(`/api/admin/plugins/${p.plugin_id}`, { operation: 'delete' })">删除</t-button>
            </div>
          </div>
        </article>
      </div>

      <div class="section-head">
        <div>
          <h2>内置编译期插件</h2>
          <p class="muted">随主程序一起编译的受控内置模块，用于系统基础扩展与自检，无需外部进程。</p>
        </div>
      </div>
      <section class="card builtin-card">
        <p v-if="!builtin.length" class="muted">当前未注册内置编译期插件。</p>
        <div v-for="p in builtin" :key="p.ID" class="builtin-row">
          <div class="builtin-info">
            <strong>{{ p.ID }}</strong>
            <small class="muted">v{{ p.Version }}</small>
            <t-tag :theme="p.Enabled ? 'success' : 'default'" size="small" variant="light">{{ p.Enabled ? '已启用' : '已停用' }}</t-tag>
          </div>
          <div class="actions">
            <t-button size="small" variant="outline" :disabled="!p.Enabled || busy" @click="check(p.ID)">运行自检</t-button>
            <t-button size="small" variant="outline" :disabled="busy" @click="action(`/api/admin/plugins/${p.ID}`, { operation: p.Enabled ? 'disable' : 'enable' })">{{ p.Enabled ? '停用' : '启用' }}</t-button>
          </div>
        </div>
      </section>
    </t-tab-panel>

    <!-- ==================== Tab 2: 插件商店 ==================== -->
    <t-tab-panel value="store" label="插件商店">
      <div class="store-guide notice" role="status">
        <div class="store-guide-row">
          <div class="actions">
            <t-tag :theme="catalog.runner.ok ? 'success' : 'default'">{{ catalog.runner.ok ? 'plugin-runner 在线' : 'plugin-runner 未连接' }}</t-tag>
            <span v-if="catalog.runner.ok">当前目标平台：<strong>{{ platform }}</strong></span>
            <span v-if="catalogLoading" class="muted">正在刷新目录…</span>
          </div>
          <small class="muted">安装前会展示插件声明能力、资源占用与外部依赖，由管理员手动确认授权，绝不自动越权。</small>
        </div>
        <p v-if="!catalog.runner.ok" class="guide-warn">云端插件运行时未启用，仍可浏览商店并接入本地/容器插件</p>
      </div>

      <div class="store-toolbar toolbar">
        <t-input v-model="keyword" aria-label="搜索插件" placeholder="搜索插件名称、ID、作者或标签" clearable class="store-search" />
        <select v-model="runtime" aria-label="运行形态筛选">
          <option value="">全部运行形态</option>
          <option v-for="(label, id) in runtimeLabels" :key="id" :value="id">{{ label }}</option>
        </select>
        <t-button :loading="syncing" :disabled="syncing" @click="syncRegistries()">同步商店</t-button>
        <t-button variant="outline" :disabled="storeBusy" @click="openGitHub">从 GitHub 仓库直装</t-button>
        <t-button variant="outline" @click="openRegistries">商店源管理</t-button>
      </div>

      <p v-if="storeError" class="error" role="alert">{{ storeError }} <t-button variant="text" :disabled="catalogLoading" @click="loadCatalog">重试</t-button></p>
      <p class="muted catalog-summary">共 {{ filteredCatalog.length }} 个插件 · 支持「云端托管」「本地电脑」「容器插件」三种形态</p>

      <section v-if="!filteredCatalog.length" class="card empty">
        {{ keyword || runtime ? '没有匹配的插件，试试其他关键词或切换运行形态筛选。' : '商店暂无缓存目录，点击上方「同步商店」从已启用的 plugins.json 源拉取。' }}
      </section>

      <div class="store-grid">
        <article v-for="p in filteredCatalog" :key="`${p.registry_id}:${p.plugin_id}`" class="card store-card">
          <div class="card-header">
            <div class="plugin-identity">
              <span class="plugin-monogram" aria-hidden="true">{{ p.name.slice(0, 1) }}</span>
              <div class="identity-text">
                <h2>{{ p.name }}</h2>
                <small class="muted">{{ p.plugin_id }} · v{{ p.version }}</small>
              </div>
            </div>
            <t-tag size="small" variant="light">{{ runtimeLabels[p.runtime] }}</t-tag>
          </div>
          <p class="muted store-source-meta">作者：{{ p.author || '未注明' }} · 来源：{{ registries.find(r=>r.id===p.registry_id)?.name || `#${p.registry_id}` }}</p>
          <p class="plugin-description">{{ p.description || '暂无简介' }}</p>
          <div v-if="p.tags?.length" class="chip-list">
            <t-tag v-for="tag in p.tags" :key="tag" size="small" variant="light">{{ tag }}</t-tag>
          </div>
          <div class="store-meta-box">
            <p class="capabilities"><strong>声明能力</strong>{{ p.capabilities?.map(c => capabilityLabels[c] || c).join('、') || '无' }}</p>
            <p class="muted resource-line">预估内存：{{ p.resources?.memory_mb ? `${p.resources.memory_mb} MiB` : '未提供' }} · 外部依赖：{{ p.resources?.requires_external_services?.join('、') || '无' }}</p>
          </div>
          <p v-if="p.source_conflict" class="error">此 ID 已由其他来源安装，请先卸载再切换来源。</p>
          <p v-else-if="!p.compatible && catalog.runner.ok" class="muted">当前平台暂无可用产物，或插件要求更高版本协议。</p>
          <div class="store-card-actions toolbar">
            <a v-if="httpLink(p.repo_url)" :href="httpLink(p.repo_url)" target="_blank" rel="noopener noreferrer">查看仓库 ↗</a>
            <span class="grow" />
            <t-button :disabled="installDisabled(p)" :loading="preparing" @click="prepareInstall({registry_id:p.registry_id,plugin_id:p.plugin_id})">{{ installLabel(p) }}</t-button>
          </div>
        </article>
      </div>
    </t-tab-panel>
  </t-tabs>

  <!-- ==================== 抽屉 1: 插件详情（4 分区 Tab） ==================== -->
  <t-drawer :visible="!!selected" :header="selected?.name || '插件管理'" size="760px" :footer="false" @update:visible="!$event && closeDetail()">
    <template v-if="selected">
      <div class="drawer-header-card">
        <div class="drawer-header-meta">
          <strong>{{ selected.plugin_id }}</strong>
          <span class="muted">v{{ selected.version }}</span>
          <t-tag v-if="selected.managed_by_runner" theme="primary" size="small" variant="light">云端托管</t-tag>
          <t-tag :theme="selected.online ? 'success' : 'default'" size="small">{{ selected.online ? '在线' : '离线' }}</t-tag>
          <t-tag :theme="selected.enabled ? 'default' : 'warning'" size="small" variant="outline">{{ selected.enabled ? '已启用' : '已停用' }}</t-tag>
        </div>
        <p v-if="selected.description" class="muted drawer-desc">{{ selected.description }}</p>
      </div>

      <div class="tabs drawer-tabs" role="tablist">
        <button type="button" :class="{active: detailTab==='config'}" @click="switchDetailTab('config')">动态配置</button>
        <button type="button" :class="{active: detailTab==='ops'}" @click="switchDetailTab('ops')">运行与操作</button>
        <button type="button" :class="{active: detailTab==='security'}" @click="switchDetailTab('security')">能力与安全</button>
        <button v-if="showDelivery" type="button" :class="{active: detailTab==='delivery'}" @click="switchDetailTab('delivery')">推送与历史</button>
      </div>

      <!-- 分区 1: 动态配置 -->
      <section v-show="detailTab==='config'" class="drawer-section">
        <div class="section-intro">
          <h3>动态参数配置</h3>
          <p class="muted">配置版本 v{{ selected.config_version }} · {{ selected.mode === 'http' ? 'HTTP 直连模式保存后立即热同步至插件' : '拉取模式将在下一次心跳自动拉取最新配置' }}。点击分组标题可展开或收起对应选项。</p>
        </div>
        <div v-if="fieldErrorEntries.length" class="error-summary" role="alert">
          <strong>有 {{ fieldErrorEntries.length }} 项配置未通过校验，请修正后重试：</strong>
          <ul>
            <li v-for="[path, msg] in fieldErrorEntries" :key="path"><code>{{ path }}</code>：{{ msg }}</li>
          </ul>
        </div>
        <template v-if="Object.keys(selected.config_schema || {}).length">
          <SchemaForm v-model="configValues" :schema="selected.config_schema || {}" :field-errors="fieldErrors" />
          <div class="sticky-save-bar">
            <t-button :disabled="busy" :loading="busy" @click="saveConfig">保存并热同步</t-button>
            <t-button variant="outline" :disabled="busy" @click="resetConfigForm">还原已保存值</t-button>
          </div>
        </template>
        <p v-else class="muted empty-box">该插件尚未声明可配置项（config_schema），升级接入协议 v2 后即可在此动态配置。</p>
      </section>

      <section v-if="showPullForward" v-show="detailTab==='ops'||detailTab==='delivery'" class="drawer-section plugin-schedule-card">
        <h3>定时自动拉取并转发（北京时间）</h3>
        <p class="muted">到点由主程序总结并转发，使用已启用的推送目标；需要插件启用且已授 pull_read。</p>
        <form @submit.prevent="saveSchedule"><fieldset class="pull-forward-options" :disabled="scheduleBusy">
          <label>启用定时<t-switch v-model="schedule.enabled" /></label>
          <label>每日时间点（最多6项）<div v-for="(_,i) in schedule.times" :key="i" class="toolbar"><input v-model="schedule.times[i]" type="time" required /><t-button type="button" size="small" variant="text" @click="schedule.times.splice(i,1)">删除</t-button></div><t-button type="button" size="small" variant="outline" :disabled="schedule.times.length>=6" @click="addScheduleTime">添加时间</t-button></label>
          <label>默认条数<input v-model.number="schedule.max_items" type="number" min="3" max="20" required /></label>
          <label class="pull-forward-topics">关注主题<input v-model="schedule.topics" placeholder="动漫, 游戏" /></label>
          <label>去重策略<select v-model.number="schedule.dedup_hours"><option :value="24">跳过近24小时已推</option><option :value="6">跳过近6小时已推</option><option :value="72">跳过近72小时已推</option><option :value="-1">不去重</option></select></label>
        </fieldset><p v-if="schedule.enabled && !schedule.times.length" class="muted">已开启定时，请至少添加一个时间点后保存才会自动触发。</p><p class="muted">上次定时执行槽位：{{selected.last_scheduled_slot||'尚无记录'}}</p><t-button type="submit" :loading="scheduleBusy">保存定时设置</t-button></form>
      </section>

      <!-- 分区 2: 运行与操作 -->
      <section v-show="detailTab==='ops'" class="drawer-section">
        <div v-if="showPullForward" class="section-intro">
          <fieldset class="pull-forward-options" :disabled="busy || pullForwardBusy">
            <legend>本次推送参数</legend>
            <label>本次条数<input v-model.number="pullForwardOptions.max_items" type="number" min="3" max="20" /></label>
            <label class="pull-forward-topics">关注主题<input v-model="pullForwardOptions.topics" placeholder="动漫, 游戏" /><small class="muted">留空则按所选热榜综合精选；填写后优先召回并按语义归类置顶</small></label>
            <label>去重策略<select v-model.number="pullForwardOptions.dedup_hours">
              <option :value="24">跳过近 24 小时已推（推荐）</option>
              <option :value="6">跳过近 6 小时已推</option>
              <option :value="72">跳过近 72 小时已推</option>
              <option :value="-1">不去重（强制重推当前热榜）</option>
            </select></label>
          </fieldset>
          <t-button :disabled="busy || pullForwardBusy || !!pullForwardReason" :loading="pullForwardBusy" @click="pullForward">主程序拉取并推送 QQ 合并转发</t-button>
          <p class="muted">由 LunarVow 拉取公开素材并使用面板已配模型总结后直接推送给管理员及已启用目标，无需插件 Token 或插件模型密钥；需先授予「读取公开素材（pull_read）」能力。</p>
          <p v-if="pullForwardReason" class="muted">{{ pullForwardReason }}</p>
        </div>
        <div class="section-intro">
          <h3>快捷动作</h3>
          <p v-if="selected.mode==='http'&&selected.granted_capabilities?.includes('pull_read')&&!selected.granted_capabilities?.includes('push_forward')" class="muted">被动采集插件请使用上方「主程序拉取并推送 QQ 合并转发」，插件自身旧式回推动作可能需要额外 Token 或权限。</p>
          <p class="muted">手动触发插件声明的操作（如检测信源连通性、立即执行任务、核对送达状态）。插件需处于「已启用」状态。</p>
        </div>
        <div v-if="selected.chat_triggers?.length" class="action-card">
          <h4>聊天指令工具</h4>
          <div v-for="trigger in selected.chat_triggers" :key="trigger.id">
            <strong>{{ trigger.aliases.join(' / ') }}</strong>
            <small class="muted block">{{ trigger.require_image ? '需要图片' : '无需图片' }} · {{ [trigger.allow_dm ? '私聊' : '', trigger.allow_group ? '群聊' : ''].filter(Boolean).join(' / ') || '未开放场景' }}</small>
            <p v-if="trigger.description" class="muted">{{ trigger.description }}</p>
          </div>
        </div>
        <p v-if="!selected.actions?.length" class="muted empty-box">该插件尚未声明可执行动作（actions）。</p>
        <div v-else class="action-cards">
          <div v-for="a in selected.actions || []" :key="a.id" class="action-card">
            <div>
              <strong>{{ a.label }}</strong>
              <small class="muted block">{{ a.description || `动作 ID：${a.id}` }}</small>
            </div>
            <t-button size="small" :disabled="busy || !selected.enabled" @click="runAction(a.id)">立即执行</t-button>
          </div>
        </div>

        <div v-if="selected.recent_commands?.length" class="sub-block">
          <h3>最近命令回执</h3>
          <div class="cmd-list">
            <div v-for="c in selected.recent_commands" :key="c.id" class="cmd-row">
              <div class="cmd-head">
                <strong>#{{ c.id }} · {{ c.action_id }}</strong>
                <t-tag size="small" :theme="c.state === 'succeeded' || c.state === 'done' ? 'success' : c.state === 'failed' ? 'danger' : 'default'" variant="light">{{ c.state }}</t-tag>
              </div>
              <p v-if="c.result" class="cmd-result">{{ c.result }}</p>
            </div>
          </div>
        </div>

        <div class="sub-block">
          <h3>运行日志</h3>
          <details class="log-box" open>
            <summary>插件最近上报日志（{{ selected.recent_logs?.length || 0 }} 条）</summary>
            <pre class="runner-log">{{ selected.recent_logs?.join('\n') || '暂无运行日志' }}</pre>
          </details>
          <details v-if="selected.managed_by_runner" class="log-box" @toggle="($event.target as HTMLDetailsElement).open && loadRunnerLogs()">
            <summary>托管进程日志（plugin-runner 标准输出）</summary>
            <div class="log-body">
              <p v-if="runnerLogsLoading" class="muted">正在读取进程日志…</p>
              <p v-if="runnerLogsError" class="error" role="alert">{{ runnerLogsError }}</p>
              <template v-if="runnerLogs">
                <p class="muted">进程状态：<strong>{{ runnerLogs.status }}</strong> · 累计重启次数：{{ runnerLogs.restarts }}</p>
                <p v-if="runnerLogs.last_error" class="error">{{ runnerLogs.last_error }}</p>
                <pre class="runner-log">{{ runnerLogs.lines?.join('\n') || '暂无进程日志' }}</pre>
              </template>
              <t-button size="small" variant="outline" :disabled="runnerLogsLoading" @click="loadRunnerLogs">刷新进程日志</t-button>
            </div>
          </details>
        </div>
      </section>

      <!-- 分区 3: 能力与安全 -->
      <section v-show="detailTab==='security'" class="drawer-section">
        <div class="section-intro">
          <h3>能力授权控制</h3>
          <p class="muted">声明能力仅表示插件“想用什么”，只有管理员在下方明确勾选的能力才会被主程序放行；勾选变更会立即生效。</p>
        </div>
        <div class="cap-grid">
          <label v-for="cap in declaredCaps" :key="cap" class="cap-card" :class="{checked: selected.granted_capabilities?.includes(cap)}">
            <input v-model="selected.granted_capabilities" type="checkbox" :value="cap" @change="saveCaps" />
            <div class="cap-body">
              <div class="cap-title">
                <strong>{{ capabilityLabels[cap] || cap }}</strong>
                <code class="cap-code">{{ cap }}</code>
                <t-tag v-if="selected.capabilities?.includes(cap)" size="small" theme="primary" variant="light">插件已声明</t-tag>
              </div>
              <small class="muted">{{ capabilityDescriptions[cap] || '' }}</small>
            </div>
          </label>
        </div>

        <details class="sub-block">
          <summary>其他平台能力（该插件未声明）</summary>
          <p class="muted">该插件未实现以下能力，勾选不会生效；注：「推送图文卡片」仅用于外部插件自行推回 Bot，云端托管插件只需在上方勾选「读取公开素材」，即可由主程序直接总结并推送 QQ 图文卡片；聊天指令工具仅向好感度 ≥60 的好友开放，低分群须真实 @机器人。</p>
          <div class="cap-grid">
            <label v-for="cap in otherCaps" :key="cap" class="cap-card" :class="{checked: selected.granted_capabilities?.includes(cap)}">
              <input v-model="selected.granted_capabilities" type="checkbox" :value="cap" @change="saveCaps" />
              <div class="cap-body"><strong>{{ capabilityLabels[cap] || cap }}</strong> <code class="cap-code">{{ cap }}</code><small class="muted block">{{ capabilityDescriptions[cap] || '' }}</small></div>
            </label>
          </div>
        </details>

        <div class="sub-block token-card">
          <h3>插件接入 Token 轮换</h3>
          <p class="muted">用于本地电脑（拉取模式）或外部推送认证。轮换后旧 Token 立即失效，请同步更新外部插件配置；云端托管插件仅被动提供 HTTP 素材时通常无需手动轮换。</p>
          <div class="toolbar">
            <t-button variant="outline" @click="rotate">生成新 Token</t-button>
            <t-button v-if="token" variant="text" @click="copyPluginText(token)">复制 Token</t-button>
          </div>
          <label v-if="token" class="token-field">
            一次性 Token（关闭抽屉后不再展示）
            <input :value="token" readonly @focus="($event.target as HTMLInputElement).select()" />
          </label>
        </div>
      </section>

      <!-- 分区 4: 推送与历史 -->
      <section v-if="showDelivery" v-show="detailTab==='delivery'" class="drawer-section">
        <div v-if="showPullForward" class="section-intro">
          <fieldset class="pull-forward-options" :disabled="busy || pullForwardBusy">
            <legend>本次推送参数</legend>
            <label>本次条数<input v-model.number="pullForwardOptions.max_items" type="number" min="3" max="20" /></label>
            <label class="pull-forward-topics">关注主题<input v-model="pullForwardOptions.topics" placeholder="动漫, 游戏" /><small class="muted">留空则按所选热榜综合精选；填写后优先召回并按语义归类置顶</small></label>
            <label>去重策略<select v-model.number="pullForwardOptions.dedup_hours">
              <option :value="24">跳过近 24 小时已推（推荐）</option>
              <option :value="6">跳过近 6 小时已推</option>
              <option :value="72">跳过近 72 小时已推</option>
              <option :value="-1">不去重（强制重推当前热榜）</option>
            </select></label>
          </fieldset>
          <t-button :disabled="busy || pullForwardBusy || !!pullForwardReason" :loading="pullForwardBusy" @click="pullForward">主程序拉取并推送 QQ 合并转发</t-button>
          <p class="muted">由 LunarVow 拉取公开素材并使用面板已配模型总结后直接推送给管理员及已启用目标，无需插件 Token 或插件模型密钥；需先授予「读取公开素材（pull_read）」能力。</p>
          <p v-if="pullForwardReason" class="muted">{{ pullForwardReason }}</p>
        </div>
        <div class="section-intro">
          <h3>转发推送目标</h3>
          <p class="muted">主程序拉取推送仅需「读取公开素材」能力；插件自行主动推送需「推送图文卡片」能力。两者均转发给管理员 QQ 及下方启用的目标。好友需已确认好友关系，负分用户与静默群不会收到推送。</p>
        </div>
        <div class="admin-recipient-bar">
          <span>管理员 QQ（默认必选）</span>
          <strong>{{ selected.admin_id || '未配置' }}</strong>
        </div>
        <form class="toolbar recipient-form" @submit.prevent="addRecipient(selected.plugin_id)">
          <select v-model="recipientForm(selected.plugin_id).kind">
            <option value="dm">好友 QQ</option>
            <option value="group">QQ 群</option>
          </select>
          <input v-model="recipientForm(selected.plugin_id).target_id" required pattern="[0-9]+" placeholder="输入 QQ 号或群号" class="grow" />
          <t-button type="submit" :disabled="busy">添加目标</t-button>
        </form>
        <div v-if="selected.recipients?.length" class="recipient-list">
          <div v-for="r in selected.recipients" :key="r.id" class="recipient-row">
            <div class="actions">
              <t-tag size="small" variant="light">{{ r.kind === 'dm' ? '好友' : 'QQ 群' }}</t-tag>
              <strong>{{ r.target_id }}</strong>
            </div>
            <div class="actions">
              <t-switch :model-value="r.enabled" :disabled="busy" @change="action(`/api/admin/plugins/${selected.plugin_id}/recipients`, { ...r, enabled: !r.enabled })" />
              <t-button size="small" theme="danger" variant="text" :disabled="busy" @click="action(`/api/admin/plugins/${selected.plugin_id}/recipients/${r.id}`, {}, 'DELETE')">删除</t-button>
            </div>
          </div>
        </div>
        <p v-else class="muted">尚未添加额外推送目标，当前仅推送给管理员 QQ。</p>

        <div class="sub-block">
          <div class="toolbar">
            <h3 class="grow">最近推送历史（最多 20 次）</h3>
            <t-button size="small" variant="outline" @click="history(selected)">刷新历史</t-button>
          </div>
          <p v-if="!selected.recent_runs?.length" class="muted empty-box">暂无推送记录。</p>
          <details v-for="run in selected.recent_runs || []" :key="run.id" class="run-box">
            <summary>
              <span>#{{ run.id }} · {{ run.title || '未命名推送' }}</span>
              <span class="muted">{{ time(run.created_at) }} · {{ run.state }}</span>
            </summary>
            <div class="run-body">
              <p class="muted">{{ run.trigger_kind === 'scheduled' ? '定时触发' : '手动触发' }} · {{ run.item_count }} 条内容 · 完成时间：{{ time(run.finished_at) }}</p>
              <p v-if="run.error" class="error">{{ run.error }}</p>
              <div v-for="r in run.delivery_report || []" :key="`${r.kind}:${r.target_id}`" class="delivery-line">
                <span>{{ r.kind === 'dm' ? '好友' : '群' }} {{ r.target_id }}</span>
                <t-tag size="small" variant="light">{{ r.state }}</t-tag>
                <small class="muted">{{ r.code }} {{ r.fallback_used ? '（纯文本降级发送）' : '' }}</small>
              </div>
              <pre class="runner-log">{{ JSON.stringify(run.summary_json, null, 2) }}</pre>
            </div>
          </details>
        </div>
      </section>
    </template>
  </t-drawer>

  <!-- ==================== 抽屉 2: 手动接入新插件 ==================== -->
  <t-drawer v-model:visible="connecting" header="手动接入新插件" size="600px" :footer="false">
    <p class="muted">用于手动接入尚未收录到插件商店的自定义外部插件。云端官方插件建议直接在「插件商店」一键安装。</p>
    <form class="connect-form" @submit.prevent="connect">
      <label>
        协同模式
        <select v-model="connection.mode">
          <option value="pull">拉取模式（本地电脑 / 家庭 NAT，通过反向心跳接入）</option>
          <option value="http">HTTP 服务直连模式（同机 / 同网络容器服务）</option>
        </select>
        <small class="muted">{{ connection.mode === 'pull' ? runtimeDescriptions.local_pull : runtimeDescriptions.docker_compose }}</small>
      </label>
      <label>插件 ID<input v-model="connection.plugin_id" :required="connection.mode==='pull'" placeholder="HTTP 模式留空可从 Manifest 自动识别" /></label>
      <label>显示名称<input v-model="connection.name" :required="connection.mode==='pull'" placeholder="例如：B 站追番观察员" /></label>
      <label v-if="connection.mode==='pull'">仓库地址（选填）<input v-model="connection.repo_url" type="url" placeholder="https://github.com/..." /></label>
      <template v-else>
        <label>HTTP 服务地址<input v-model="connection.endpoint_url" type="url" required placeholder="http://plugin:8080" /></label>
        <label>服务 Bearer Token（可选）<input v-model="connection.bearer_token" type="password" placeholder="若插件开启了控制面鉴权请填写" /></label>
      </template>
      <fieldset class="grant-options">
        <legend>初始授予能力</legend>
        <label v-for="cap in caps" :key="cap" class="check cap-inline">
          <input v-model="connection.granted_capabilities" type="checkbox" :value="cap" />
          <span><strong>{{ capabilityLabels[cap] || cap }}</strong> <small class="muted">{{ cap }} — {{ capabilityDescriptions[cap] }}</small></span>
        </label>
      </fieldset>
      <div class="toolbar"><t-button type="submit">确认接入</t-button></div>
    </form>
    <section v-if="token" class="token-card sub-block">
      <p><strong>接入成功！Token 仅显示本次，请立即复制到插件环境变量中：</strong></p>
      <label>LUNARVOW_PLUGIN_TOKEN<input :value="token" readonly @focus="($event.target as HTMLInputElement).select()" /></label>
      <pre>LUNARVOW_PLUGIN_ID={{ connection.plugin_id }}</pre>
      <t-button size="small" variant="outline" @click="copyPluginText(token)">复制 Token</t-button>
    </section>
  </t-drawer>

  <!-- ==================== 抽屉 3: 商店源管理 ==================== -->
  <t-drawer v-model:visible="registriesVisible" header="商店源管理" size="680px" :footer="false">
    <p class="muted">商店源是指向 <code>plugins.json</code> 索引文件的地址。若国内直连 GitHub 较慢，可填写下载加速前缀（会拼接在原始下载地址之前）。</p>
    <div class="toolbar"><t-button variant="outline" :disabled="registryBusy" @click="editRegistry()">新增商店源</t-button></div>
    <p v-if="registryError" class="error" role="alert">{{ registryError }}</p>
    <section v-for="r in registries" :key="r.id" class="registry-row">
      <div class="toolbar"><strong class="grow">{{ r.name }}</strong><t-switch :model-value="r.enabled" :disabled="registryBusy" :aria-label="`${r.name} 启用状态`" @change="toggleRegistry(r)" /></div>
      <p class="source-url">{{ r.index_url }}</p>
      <p v-if="r.download_proxy" class="muted source-url">下载加速：{{ r.download_proxy }}</p>
      <p class="muted">最近同步：{{ time(r.last_synced_at || '') }}</p>
      <p v-if="r.last_error" class="error">{{ r.last_error }}</p>
      <div class="toolbar">
        <t-button size="small" variant="text" :disabled="syncing || !r.enabled" @click="syncRegistries(r.id)">同步此源</t-button>
        <t-button size="small" variant="text" :disabled="registryBusy" @click="editRegistry(r)">编辑</t-button>
        <t-button size="small" theme="danger" variant="text" :disabled="registryBusy" @click="deleteRegistry(r)">删除源</t-button>
      </div>
    </section>
    <p v-if="!registries.length" class="muted">尚未配置商店源。</p>
    <form v-if="registryEditing" class="registry-form" @submit.prevent="saveRegistry">
      <h2>{{ editingRegistryID===null ? '新增商店源' : '编辑商店源' }}</h2>
      <label>源名称<input v-model="registryForm.name" required placeholder="例如：LunarVow 官方插件商店" /></label>
      <label>plugins.json 地址<input v-model="registryForm.index_url" type="url" required placeholder="https://github.com/Airiseina/LunarVow-Plugins/releases/latest/download/plugins.json" /></label>
      <label>下载加速前缀（可选）<input v-model="registryForm.download_proxy" type="url" placeholder="https://gh-proxy.com/" /></label>
      <label class="check"><input v-model="registryForm.enabled" type="checkbox" />启用此源</label>
      <div class="toolbar"><t-button type="submit" :loading="registryBusy" :disabled="registryBusy">保存商店源</t-button><t-button variant="text" :disabled="registryBusy" @click="registryEditing=false">取消编辑</t-button></div>
    </form>
  </t-drawer>

  <!-- ==================== 弹窗 1: GitHub 直装 ==================== -->
  <t-dialog v-model:visible="githubVisible" header="从 GitHub 仓库直装" width="560px" :dialog-style="{maxWidth:'calc(100vw - 32px)'}" :footer="false" :close-btn="!preparing" :close-on-overlay-click="false" :close-on-esc-keydown="!preparing">
    <form class="dialog-form" @submit.prevent="prepareGitHub">
      <p class="muted">输入任意兼容 LunarVow 插件规范的 GitHub 仓库，系统将读取最新正式 Release 并在下一步预览权限，不会直接执行未知代码。</p>
      <label>GitHub 仓库<input v-model="githubRepo" required placeholder="owner/repo 或 https://github.com/owner/repo" /></label>
      <label>插件 ID（多插件仓库选填）<input v-model="githubPluginID" placeholder="例如 daily-briefing" /></label>
      <p v-if="githubError" class="error" role="alert">{{ githubError }}</p>
      <div class="toolbar"><t-button type="submit" :loading="preparing" :disabled="storeBusy">查看安装预览</t-button><t-button variant="text" :disabled="preparing" @click="githubVisible=false">取消</t-button></div>
    </form>
  </t-dialog>

  <!-- ==================== 弹窗 2: 两步确认安装 ==================== -->
  <t-dialog :visible="installVisible" :header="installResult ? '安装结果' : '确认插件与权限'" width="720px" :dialog-style="{maxWidth:'calc(100vw - 32px)'}" :footer="false" :close-btn="!installing" :close-on-overlay-click="false" :close-on-esc-keydown="!installing" @update:visible="!$event && closeInstall()">
    <template v-if="preview && !installResult">
      <div class="toolbar"><h2 class="grow">{{ preview.entry.name }}</h2><t-tag>{{ runtimeLabels[preview.entry.runtime] }}</t-tag></div>
      <p>{{ installedVersion ? `v${installedVersion} → v${preview.entry.version}` : `v${preview.entry.version}` }} · {{ preview.entry.plugin_id }}</p>
      <p class="muted source-url">来源：{{ sourceLabel }} · {{ runtimeDescriptions[preview.entry.runtime] }}</p>
      <p>{{ preview.entry.description }}</p>
      <p>声明能力：{{ preview.entry.capabilities.map(c => capabilityLabels[c] || c).join('、') || '无' }}</p>
      <p v-if="installedVersion">新增能力：{{ preview.added_capabilities?.join('、') || '无' }}<br />移除能力：{{ preview.removed_capabilities?.join('、') || '无' }}</p>
      <p>外部依赖：{{ preview.entry.resources?.requires_external_services?.join('、') || '无' }} · 预估内存 {{ preview.entry.resources?.memory_mb || '未提供' }} MiB</p>
      <fieldset class="grant-options" :disabled="installing || needsPreview">
        <legend>管理员实授能力</legend>
        <p class="muted">{{ installedVersion ? '升级沿用现有授权；勾选或取消将明确修改实授能力。' : '已预选推荐能力，你可以自由增减；仅提交本次勾选的能力。' }}</p>
        <label v-for="cap in preview.entry.capabilities" :key="cap" class="check cap-inline">
          <input v-model="grants" type="checkbox" :value="cap" />
          <span><strong>{{ capabilityLabels[cap] || cap }}</strong> <small class="muted">{{ cap }} — {{ capabilityDescriptions[cap] }}</small></span>
          <t-tag v-if="preview.recommended_grants?.includes(cap)" size="small" variant="light">推荐</t-tag>
        </label>
        <p v-if="!preview.entry.capabilities.length" class="muted">此插件未声明额外能力。</p>
      </fieldset>
      <p v-if="installError" class="error" role="alert">{{ installError }}</p>
      <p v-if="installing" class="notice" role="status">下载安装中，请稍候…</p>
      <p v-else class="muted">安装预览有效至 {{ time(preview.expires_at) }}。</p>
      <div class="toolbar">
        <t-button v-if="needsPreview" :loading="preparing" :disabled="preparing" @click="retryPreview">重新预览</t-button>
        <t-button v-else :loading="installing" :disabled="installing" @click="confirmInstall">{{ preview.entry.runtime==='docker_compose' ? '确认并生成 Compose' : '确认安装' }}</t-button>
        <t-button variant="text" :disabled="installing" @click="closeInstall">取消</t-button>
      </div>
    </template>
    <template v-if="installResult">
      <p class="notice" role="status">{{ installResult.runtime==='docker_compose' ? 'Compose 片段已准备好。' : `${preview?.entry.name || installResult.plugin_id} 已安装。` }}</p>
      <p v-if="installResult.warning" class="error">{{ installResult.warning }}</p>
      <template v-if="installResult.runtime==='managed_binary'">
        <p>插件已由云端运行时托管，可立即进入动态配置勾选信源或调整参数。</p>
        <t-button :disabled="installing" @click="configureInstalled(installResult.plugin_id)">打开插件配置</t-button>
      </template>
      <template v-if="installResult.runtime==='local_pull'">
        <p>Token 仅本次展示，请保存后再关闭。本地插件可在 NAT 网络直接连接；升级后需更新启动配置中的 Token。</p>
        <label>LUNARVOW_PLUGIN_TOKEN<input :value="installResult.plugin_token" readonly @focus="($event.target as HTMLInputElement).select()" /></label>
        <t-button variant="text" @click="copyPluginText(installResult.plugin_token || '')">复制 Token</t-button>
        <section v-for="(artifact, os) in installResult.downloads" :key="os" class="download-platform">
          <h3>{{ os }}</h3>
          <a v-if="httpLink(artifact.url)" :href="httpLink(artifact.url)" target="_blank" rel="noopener noreferrer">下载此平台产物 ↗</a>
          <p class="muted">解压后在插件目录执行：</p>
          <pre>{{ installResult.commands?.[os] }}</pre>
          <t-button v-if="installResult.commands?.[os]" variant="outline" @click="copyPluginText(installResult.commands![os]!)">复制启动命令</t-button>
        </section>
        <p v-if="!Object.keys(installResult.downloads || {}).length" class="muted">此源尚未提供平台下载链接，请从插件仓库获取可执行文件。</p>
      </template>
      <template v-if="installResult.runtime==='docker_compose'">
        <p>将片段保存为 docker-compose.override.yml，启动容器后再接入 HTTP 插件。已为服务配置唯一名称及 lunarvow_qq 网络。</p>
        <pre>{{ installResult.docker_compose_override }}</pre>
        <div class="toolbar">
          <t-button @click="copyPluginText(installResult.docker_compose_override || '')">复制 Compose</t-button>
          <t-button variant="outline" :disabled="installing" @click="connectCompose">已启动，填写接入信息</t-button>
        </div>
      </template>
      <div class="toolbar"><t-button variant="text" :disabled="installing" @click="closeInstall">完成</t-button></div>
    </template>
  </t-dialog>

  <!-- ==================== 弹窗 3: 卸载确认 ==================== -->
  <t-dialog :visible="!!deleting" header="卸载托管插件" :close-btn="!busy" :close-on-overlay-click="false" :close-on-esc-keydown="!busy" :confirm-btn="{content:'确认卸载',theme:'danger',disabled:busy}" :cancel-btn="{content:'取消',disabled:busy}" :confirm-loading="busy" @confirm="deleteManaged" @cancel="deleting=null" @update:visible="!$event && (deleting=null)">
    <p>将停止并卸载「{{ deleting?.name }}」。默认保留业务数据，后续重新安装可以继续使用。</p>
    <label class="check"><input v-model="purgeData" type="checkbox" :disabled="busy" />同时清理插件业务数据目录</label>
  </t-dialog>
</template>

<style scoped>
.head-actions { margin-bottom: 0; }
.overview-strip { display: grid; grid-template-columns: repeat(3, minmax(150px, auto)) minmax(220px, 1fr); gap: 16px; align-items: center; padding: 16px 20px; margin: 16px 0 22px; background: var(--card); border: 1px solid var(--border); border-radius: 10px; box-shadow: var(--shadow); }
.overview-item { display: flex; flex-direction: column; gap: 4px; font-size: 12px; }
.overview-value { display: flex; align-items: baseline; gap: 8px; }
.overview-value strong { font-size: 20px; font-weight: 650; color: var(--text); }
.overview-guide { border-left: 1px solid var(--border); padding-left: 16px; line-height: 1.5; }
.section-head { display: flex; align-items: flex-end; justify-content: space-between; gap: 16px; margin: 22px 0 12px; }
.section-head h2 { margin: 0 0 3px; font-size: 17px; }
.section-head p { margin: 0; font-size: 13px; }
.installed-grid { display: grid; gap: 16px; }
.plugin-card { margin: 0; display: flex; flex-direction: column; gap: 14px; }
.plugin-card-top { display: flex; align-items: flex-start; justify-content: space-between; gap: 14px; flex-wrap: wrap; }
.tag-row { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; }
.identity-text { min-width: 0; }
.identity-text h2, .identity-text h3 { margin: 0 0 2px; font-size: 16px; }
.plugin-desc { margin: 0; color: var(--text); line-height: 1.55; }
.meta-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px; padding: 12px 14px; background: var(--bg); border: 1px solid var(--border); border-radius: 8px; font-size: 13px; }
.meta-cell { display: flex; flex-direction: column; gap: 6px; min-width: 0; }
.meta-label { font-size: 11px; color: var(--muted); font-weight: 500; }
.plugin-card-footer { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; padding-top: 10px; border-top: 1px solid var(--border); }
.builtin-card { padding: 8px 20px; }
.builtin-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 12px 0; border-bottom: 1px solid var(--border); flex-wrap: wrap; }
.builtin-row:last-child { border-bottom: 0; }
.builtin-info { display: flex; align-items: center; gap: 10px; }

.store-guide { margin-top: 16px; }
.store-guide-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.guide-warn { margin: 8px 0 0; }
.store-toolbar { margin: 14px 0 10px; }
.store-search { flex: 1; min-width: 210px; max-width: 420px; }
.catalog-summary { margin: 0 0 14px; font-size: 13px; }
.store-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 340px), 1fr)); gap: 18px; }
.store-card { display: flex; flex-direction: column; margin: 0; min-width: 0; gap: 10px; }
.store-card .card-header { align-items: flex-start; margin-bottom: 0; }
.store-source-meta { margin: 0; font-size: 12px; }
.plugin-identity { display: flex; gap: 12px; align-items: center; min-width: 0; }
.plugin-monogram { display: grid; place-items: center; width: 40px; height: 40px; flex-shrink: 0; border-radius: 10px; background: var(--soft); color: var(--primary); font-size: 20px; font-weight: 600; }
.plugin-description { flex: 1; margin: 0; overflow-wrap: anywhere; line-height: 1.55; }
.chip-list { display: flex; flex-wrap: wrap; gap: 6px; }
.chip-list.compact { margin: 0; }
.store-meta-box { padding: 10px 12px; border-radius: 8px; background: var(--bg); border: 1px solid var(--border); display: flex; flex-direction: column; gap: 6px; }
.capabilities { margin: 0; font-size: 12px; overflow-wrap: anywhere; }
.capabilities strong { display: block; color: var(--muted); font-weight: 500; margin-bottom: 2px; }
.resource-line { margin: 0; font-size: 12px; }
.store-card-actions { margin: 4px 0 0; padding-top: 10px; border-top: 1px solid var(--border); }

.drawer-header-card { padding: 12px 14px; border-radius: 8px; background: var(--bg); border: 1px solid var(--border); margin-bottom: 14px; }
.drawer-header-meta { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.drawer-desc { margin: 6px 0 0; font-size: 13px; }
.drawer-tabs { margin-bottom: 16px; width: 100%; max-width: none; }
.drawer-tabs button { flex: 1; text-align: center; font-weight: 500; }
.drawer-section { display: flex; flex-direction: column; gap: 14px; }
.section-intro h3 { margin: 0 0 4px; font-size: 15px; }
.section-intro p { margin: 0; font-size: 13px; line-height: 1.5; }
.error-summary { padding: 12px 14px; border-radius: 8px; border: 1px solid var(--danger); background: color-mix(in srgb, var(--danger) 8%, transparent); color: var(--danger); font-size: 13px; }
.error-summary ul { margin: 6px 0 0; padding-left: 18px; }
.sticky-save-bar { position: sticky; bottom: 0; display: flex; gap: 10px; align-items: center; padding: 12px 0 4px; background: var(--card); border-top: 1px solid var(--border); z-index: 2; }
.empty-box { padding: 16px; border-radius: 8px; background: var(--bg); border: 1px dashed var(--border); text-align: center; }
.sub-block { margin-top: 8px; padding-top: 14px; border-top: 1px solid var(--border); display: flex; flex-direction: column; gap: 10px; }
.sub-block h3 { margin: 0; font-size: 14px; }
.action-cards { display: grid; gap: 10px; }
.action-card { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 12px 14px; border: 1px solid var(--border); border-radius: 8px; background: var(--bg); }
.block { display: block; margin-top: 2px; }
.cmd-list { display: flex; flex-direction: column; gap: 8px; }
.cmd-row { padding: 10px 12px; border: 1px solid var(--border); border-radius: 8px; background: var(--bg); }
.cmd-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.cmd-result { margin: 6px 0 0; font-size: 12px; color: var(--text); white-space: pre-wrap; overflow-wrap: anywhere; }
.log-box { border: 1px solid var(--border); border-radius: 8px; overflow: hidden; }
.log-box summary { padding: 10px 14px; background: var(--hover); cursor: pointer; font-weight: 500; font-size: 13px; }
.log-body { padding: 12px 14px; display: flex; flex-direction: column; gap: 10px; }
.runner-log { max-height: 300px; overflow: auto; margin: 0; padding: 12px; background: var(--bg); border-radius: 6px; }
.cap-grid { display: flex; flex-direction: column; gap: 10px; }
.cap-card { flex-direction: row; align-items: flex-start; gap: 10px; padding: 12px 14px; border: 1px solid var(--border); border-radius: 8px; background: var(--bg); cursor: pointer; color: var(--text); }
.cap-card.checked { border-color: var(--primary); background: var(--soft); }
.cap-card input { margin-top: 3px; accent-color: var(--primary); }
.cap-body { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
.cap-title { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.cap-code { font-size: 11px; padding: 1px 6px; border-radius: 4px; background: var(--hover); color: var(--muted); }
.token-card { padding: 14px; border: 1px solid var(--border); border-radius: 8px; background: var(--bg); }
.token-field { margin-top: 6px; }
.admin-recipient-bar { display: flex; align-items: center; justify-content: space-between; padding: 10px 14px; border-radius: 8px; background: var(--soft); border: 1px solid var(--border); font-size: 13px; }
.recipient-form { margin: 0; }
.recipient-list { display: flex; flex-direction: column; gap: 8px; }
.recipient-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 10px 12px; border: 1px solid var(--border); border-radius: 8px; background: var(--bg); }
.run-box { border: 1px solid var(--border); border-radius: 8px; overflow: hidden; }
.run-box summary { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 10px 14px; background: var(--hover); cursor: pointer; font-size: 13px; }
.run-body { padding: 12px 14px; display: flex; flex-direction: column; gap: 8px; }
.delivery-line { display: flex; align-items: center; gap: 8px; font-size: 12px; }

.connect-form { display: grid; gap: 14px; margin-top: 12px; }
.cap-inline { align-items: flex-start; gap: 8px; color: var(--text); }
.cap-inline input { margin-top: 3px; }
.registry-row { border-bottom: 1px solid var(--border); padding: 14px 0; }
.source-url { overflow-wrap: anywhere; margin: 4px 0; }
.registry-form, .dialog-form { display: grid; gap: 14px; }
.registry-form { padding-top: 18px; }
.grant-options { border: 1px solid var(--border); border-radius: 8px; padding: 14px; display: flex; flex-direction: column; gap: 10px; }
.download-platform { padding: 14px 0; border-bottom: 1px solid var(--border); }

@media (max-width: 900px) {
  .overview-strip { grid-template-columns: 1fr 1fr; }
  .overview-guide { grid-column: 1 / -1; border-left: 0; border-top: 1px solid var(--border); padding: 10px 0 0; }
  .meta-grid { grid-template-columns: 1fr; }
}

.plugin-schedule-card { padding: 14px; margin-bottom: 14px; border: 1px solid var(--border); border-radius: 8px; background: var(--bg); }
.plugin-schedule-card h3 { margin: 0; font-size: 15px; }
.plugin-schedule-card p { margin: 0; font-size: 13px; }
.pull-forward-options { display: flex; flex-wrap: wrap; gap: 12px; padding: 12px; margin: 0 0 12px; border: 1px solid var(--border); border-radius: 8px; }
.pull-forward-options label { display: flex; flex-direction: column; gap: 6px; min-width: 120px; }
.pull-forward-options .pull-forward-topics { flex: 1 1 240px; }
.pull-forward-options input, .pull-forward-options select { width: 100%; box-sizing: border-box; }
</style>
