<script setup lang="ts">
import { onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
import { submitConfig } from '../components/pluginSchema'
import SchemaForm from '../components/SchemaForm.vue'
import { usePluginStore, runtimeLabels, capabilityLabels, httpLink, copyPluginText, type RunnerLogs } from '../components/pluginStore'
const builtin = ref<any[]>([]), external = ref<any[]>([]), error = ref(''), busy = ref(false)
const connecting=ref(false), selected=ref<any>(null), token=ref(''), configValues=ref<Record<string,any>>({})
const connection=reactive({plugin_id:'',name:'',mode:'pull',repo_url:'',endpoint_url:'',bearer_token:'',granted_capabilities:['push_forward']})
const caps=['push_forward','life_feed','profile_write','chat_tool','pull_read']
const fieldErrors=ref<Record<string,string>>({})
const activeTab = ref('installed')
const store = usePluginStore(external, load)
const { catalog, storeError, catalogLoading, keyword, runtime, filteredCatalog, platform, updateFor, installDisabled, installLabel,
  registries, registriesVisible, registryError, registryBusy, registryEditing, editingRegistryID, registryForm,
  syncing, preparing, installing, upgrading, storeBusy, githubVisible, githubRepo, githubPluginID, githubError,
  installVisible, preview, grants, installResult, installError, needsPreview, sourceLabel, installedVersion,
  loadCatalog, loadRegistries, openRegistries, syncRegistries, editRegistry, saveRegistry, toggleRegistry, deleteRegistry,
  openGitHub, prepareInstall, prepareGitHub, retryPreview, confirmInstall, closeInstall, upgrade } = store
const runnerLogs = ref<RunnerLogs | null>(null), runnerLogsError = ref(''), runnerLogsLoading = ref(false)
const deleting = ref<any>(null), purgeData = ref(false)
let logRequest = 0
function closeDetail() { selected.value = null; token.value = ''; logRequest++; runnerLogs.value = null; runnerLogsLoading.value = false }
async function loadRunnerLogs() {
  const id = selected.value?.plugin_id
  if (!id || !selected.value.managed_by_runner) return
  const request = ++logRequest
  runnerLogsLoading.value = true; runnerLogsError.value = ''; runnerLogs.value = null
  try { const result = await api<RunnerLogs>(`/api/admin/plugins/${encodeURIComponent(id)}/runner-logs`); if (request === logRequest && selected.value?.plugin_id === id) runnerLogs.value = result }
  catch (e: any) { if (request === logRequest) runnerLogsError.value = e.message }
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
  closeInstall(); activeTab.value = 'installed'; detail(p)
}
function connectCompose() {
  if (!installResult.value) return
  Object.assign(connection, { mode: 'http', plugin_id: installResult.value.plugin_id, name: preview.value?.entry.name || '', endpoint_url: installResult.value.endpoint_url || '', bearer_token: installResult.value.bearer_token || '', granted_capabilities: [...grants.value] })
  closeInstall(); connecting.value = true; token.value = ''
}
async function refreshAll() { await Promise.allSettled([load(), loadCatalog()]) }
function changeTab(value: string | number) { if (value === 'store') void loadCatalog() }
async function saveCaps(){if(!await action(`/api/admin/plugins/${selected.value.plugin_id}/capabilities`,{granted:selected.value.granted_capabilities},'PUT'))await load()}
async function connect(){try{const data=await post('/api/admin/plugins',connection);token.value=data.plugin_token;connection.plugin_id=data.plugin_id;await load();MessagePlugin.success('插件已接入，请保存一次性 Token')}catch(e:any){MessagePlugin.error(e.message)}}
function detail(p:any){logRequest++;runnerLogs.value=null;runnerLogsError.value='';runnerLogsLoading.value=false;fieldErrors.value={};selected.value=p;configValues.value=JSON.parse(JSON.stringify(p.config_values||{}));token.value=''}
async function saveConfig(){busy.value=true;fieldErrors.value={};try{await api(`/api/admin/plugins/${selected.value.plugin_id}/config`,{method:'PUT',body:JSON.stringify(submitConfig(selected.value.config_schema,configValues.value))});await load();MessagePlugin.success('配置已保存')}catch(e:any){fieldErrors.value=Object.fromEntries((e.field_errors||[]).map((f:any)=>[f.path,f.message]));MessagePlugin.error(e.message)}finally{busy.value=false}}
async function rotate(){try{token.value=(await post(`/api/admin/plugins/${selected.value.plugin_id}/token`,{})).plugin_token}catch(e:any){MessagePlugin.error(e.message)}}
async function runAction(id:string){if(await action(`/api/admin/plugins/${selected.value.plugin_id}/actions/${id}`,{}))selected.value=external.value.find(p=>p.plugin_id===selected.value.plugin_id)}
const recipient = reactive<Record<string, { kind: string; target_id: string }>>({})
const time = (value: string) => value ? new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai' }) : '尚无记录'
async function load() {
  try {
    const data = await api('/api/admin/plugins')
    builtin.value = data.builtin || []; external.value = data.external || []
    for (const p of external.value) recipient[p.plugin_id] ||= { kind: 'dm', target_id: '' }
    if(selected.value){const current=external.value.find(p=>p.plugin_id===selected.value.plugin_id);if(current)Object.assign(selected.value,current);else closeDetail()}
    error.value = ''
  } catch (e: any) { error.value = e.message }
}
async function action(path: string, input: unknown, method = 'POST') {
  busy.value = true
  try { const result = await api(path, { method, ...(method === 'DELETE' ? {} : { body: JSON.stringify(input) }) }); if(result.warning) MessagePlugin.warning(result.warning); else MessagePlugin.success('操作已完成'); await load(); return true }
  catch (e: any) { MessagePlugin.error(e.message); return false }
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
  <div class="page-heading"><div><h1>插件管理</h1><p>发现适合星奈的插件，管理配置、权限与运行状态。</p></div><div class="toolbar"><t-button @click="connecting=true;token=''">接入新插件</t-button><t-button variant="outline" @click="refreshAll">刷新</t-button></div></div>
  <p v-if="error" class="error">{{ error }}</p>
  <t-drawer v-model:visible="connecting" header="接入新插件" size="560px" :footer="false"><form @submit.prevent="connect"><label>协同模式<select v-model="connection.mode"><option value="pull">拉取模式（本地电脑 / NAT）</option><option value="http">HTTP 服务直连模式</option></select></label><label>插件 ID<input v-model="connection.plugin_id" :required="connection.mode==='pull'" placeholder="HTTP 模式可从 Manifest 自动识别" /></label><label>名称<input v-model="connection.name" :required="connection.mode==='pull'" /></label><label v-if="connection.mode==='pull'">仓库地址<input v-model="connection.repo_url" type="url" /></label><template v-else><label>服务地址<input v-model="connection.endpoint_url" type="url" required placeholder="http://plugin:8080?key=value" /></label><label>服务 Bearer Token（可选）<input v-model="connection.bearer_token" type="password" /></label></template><fieldset><legend>授权能力</legend><label v-for="cap in caps" :key="cap"><input v-model="connection.granted_capabilities" type="checkbox" :value="cap" />{{ cap }}</label></fieldset><t-button type="submit">接入插件</t-button></form><section v-if="token"><p>Token 只显示本次，请复制到插件配置中保存：</p><label>LUNARVOW_PLUGIN_TOKEN<input :value="token" readonly @focus="($event.target as HTMLInputElement).select()" /></label><pre>LUNARVOW_PLUGIN_ID={{ connection.plugin_id }}</pre></section></t-drawer>
  <t-drawer :visible="!!selected" :header="selected?.name || '插件配置'" size="680px" :footer="false" @update:visible="!$event && closeDetail()"><template v-if="selected"><h2>能力授权</h2><p>声明能力：{{ selected.capabilities?.join('、') || '无' }}</p><label v-for="cap in caps" :key="cap"><input v-model="selected.granted_capabilities" type="checkbox" :value="cap" @change="saveCaps" />{{ cap }}</label><details><summary>最近运行日志</summary><pre>{{ selected.recent_logs?.join('\n') || '暂无运行日志' }}</pre></details><details v-if="selected.managed_by_runner" @toggle="($event.target as HTMLDetailsElement).open && loadRunnerLogs()"><summary>托管进程日志（Runner）</summary><p v-if="runnerLogsLoading" class="muted">正在读取进程日志…</p><p v-if="runnerLogsError" class="error" role="alert">{{ runnerLogsError }}</p><template v-if="runnerLogs"><p>状态：{{ runnerLogs.status }} · 重启次数：{{ runnerLogs.restarts }}</p><p v-if="runnerLogs.last_error" class="error">{{ runnerLogs.last_error }}</p><pre class="runner-log">{{ runnerLogs.lines?.join('\n') || '暂无进程日志' }}</pre></template><t-button variant="text" :disabled="runnerLogsLoading" @click="loadRunnerLogs">刷新日志</t-button></details><h2>动态配置</h2><p class="muted">配置版本 {{ selected.config_version }} · {{ selected.mode }} 模式；拉取模式在下一次心跳同步。</p><template v-if="Object.keys(selected.config_schema || {}).length"><SchemaForm v-model="configValues" :schema="selected.config_schema || {}" :field-errors="fieldErrors" /><t-button :disabled="busy" @click="saveConfig">保存并热同步</t-button></template><p v-else class="muted">该插件尚未声明可配置项（config_schema），请升级外部插件接入协议 v2 后即可在此动态配置</p><h2>插件操作</h2><p v-if="!selected.actions?.length" class="muted">该插件尚未声明可执行动作（actions）</p><div class="toolbar"><t-button v-for="a in selected.actions || []" :key="a.id" :title="a.description" :disabled="busy || !selected.enabled" @click="runAction(a.id)">{{ a.label }}</t-button></div><p v-for="c in selected.recent_commands || []" :key="c.id">#{{ c.id }} · {{ c.action_id }} · {{ c.state }} · {{ c.result }}</p><h2>Token 轮换</h2><t-button variant="outline" @click="rotate">生成新 Token</t-button><label v-if="token">一次性 Token<input :value="token" readonly @focus="($event.target as HTMLInputElement).select()" /></label><h2>推送目标与历史</h2><p>管理员 QQ（必选）：{{ selected.admin_id }}</p><form class="toolbar" @submit.prevent="addRecipient(selected.plugin_id)"><select v-model="recipient[selected.plugin_id]!.kind"><option value="dm">好友 QQ</option><option value="group">QQ 群</option></select><input v-model="recipient[selected.plugin_id]!.target_id" required placeholder="QQ / 群号" /><t-button type="submit">添加</t-button></form><p v-for="r in selected.recipients || []" :key="r.id">{{ r.kind }} {{ r.target_id }} <t-button variant="text" @click="action(`/api/admin/plugins/${selected.plugin_id}/recipients/${r.id}`,{},'DELETE')">删除</t-button></p><details v-for="run in selected.recent_runs || []" :key="run.id"><summary>#{{ run.id }} {{ run.title }} · {{ run.state }}</summary><pre>{{ JSON.stringify(run.delivery_report,null,2) }}</pre><pre>{{ JSON.stringify(run.summary_json,null,2) }}</pre></details></template></t-drawer>
  <t-tabs v-model="activeTab" @change="changeTab">
  <t-tab-panel value="installed" label="已安装插件">
  <h2 class="section-title">外部插件</h2>
  <section v-if="!external.length" class="card"><p class="muted">尚无外部插件注册。容器启动并连接后会自动显示在这里。</p></section>
  <section v-for="p in external" :key="p.plugin_id" class="card">
    <div class="toolbar"><h2 class="grow">{{ p.name }} <small class="muted">{{ p.plugin_id }} · {{ p.version }}</small></h2><t-tag v-if="p.managed_by_runner" theme="primary">云端托管</t-tag><t-tag v-if="updateFor(p.plugin_id)" theme="warning">可升级至 v{{ updateFor(p.plugin_id)?.version }}</t-tag><t-tag :theme="p.online ? 'success' : 'default'">{{ p.online ? '在线' : '离线' }}</t-tag><t-tag>{{ p.enabled ? '已启用' : '已停用' }}</t-tag></div>
    <p>{{ p.description }}</p><p class="muted">最近心跳：{{ time(p.last_heartbeat_at) }} · 最近运行：{{ time(p.last_run_at) }}</p>
    <p>{{ p.last_status || '尚未运行' }} · {{ p.last_summary }}</p>
    <div class="toolbar"><t-button @click="detail(p)">配置与操作</t-button><t-button v-if="p.managed_by_runner && updateFor(p.plugin_id)" :disabled="busy || storeBusy || !catalog.runner.ok" :loading="upgrading===p.plugin_id" variant="outline" @click="upgrade(p.plugin_id)">一键升级</t-button><t-button v-else-if="updateFor(p.plugin_id)" :disabled="storeBusy" variant="outline" @click="prepareInstall({registry_id:updateFor(p.plugin_id)!.registry_id,plugin_id:p.plugin_id})">查看升级</t-button><t-button :disabled="busy" variant="outline" @click="action(`/api/admin/plugins/${p.plugin_id}`, { operation: p.enabled ? 'disable' : 'enable' })">{{ p.enabled ? '停用' : '启用' }}</t-button><t-button v-if="p.managed_by_runner" :disabled="busy || storeBusy" theme="danger" variant="text" @click="requestDelete(p)">删除</t-button><t-button v-else-if="!p.online" :disabled="busy" theme="danger" variant="text" @click="action(`/api/admin/plugins/${p.plugin_id}`, { operation: 'delete' })">删除</t-button></div>
    <details><summary>推送目标管理</summary><p><strong>管理员 QQ（必选）：{{ p.admin_id || '未配置' }}</strong></p>
      <form class="toolbar" @submit.prevent="addRecipient(p.plugin_id)"><select v-model="recipient[p.plugin_id]!.kind"><option value="dm">好友 QQ</option><option value="group">QQ 群</option></select><input v-model="recipient[p.plugin_id]!.target_id" placeholder="QQ / 群号" pattern="[0-9]+" required /><t-button type="submit" variant="outline" :disabled="busy">添加目标</t-button></form>
      <p class="muted">额外好友需已确认好友关系；负分目标与禁用群不会收到推送。</p>
      <div v-for="r in p.recipients" :key="r.id" class="toolbar"><span class="grow">{{ r.kind === 'dm' ? '好友' : '群' }} {{ r.target_id }}</span><t-switch :model-value="r.enabled" :disabled="busy" @change="action(`/api/admin/plugins/${p.plugin_id}/recipients`, { ...r, enabled: !r.enabled })" /><t-button theme="danger" variant="text" :disabled="busy" @click="action(`/api/admin/plugins/${p.plugin_id}/recipients/${r.id}`, {}, 'DELETE')">删除</t-button></div>
    </details>
    <details @toggle="($event.target as HTMLDetailsElement).open && history(p)"><summary>查看推送历史（最近 20 次）</summary>
      <p v-if="!p.recent_runs?.length" class="muted">暂无推送记录。</p>
      <details v-for="run in p.recent_runs" :key="run.id" class="run"><summary>#{{ run.id }} · {{ run.title }} · {{ time(run.created_at) }} · {{ run.state }}</summary>
        <p>{{ run.trigger_kind === 'scheduled' ? '定时' : '手动' }} · {{ run.item_count }} 条 · 完成时间：{{ time(run.finished_at) }}</p><p v-if="run.error" class="error">{{ run.error }}</p>
        <p v-for="r in run.delivery_report" :key="`${r.kind}:${r.target_id}`">{{ r.kind }} {{ r.target_id }} · {{ r.state }} · {{ r.code }} {{ r.fallback_used ? '（单节点文本兼容发送）' : '' }}</p>
        <pre>{{ JSON.stringify(run.summary_json, null, 2) }}</pre>
      </details>
    </details>
  </section>
  <section class="card"><h2>内置编译期插件</h2><div v-for="p in builtin" :key="p.ID" class="toolbar"><span class="grow"><strong>{{ p.ID }}</strong> · {{ p.Version }} · {{ p.Enabled ? '已启用' : '已停用' }}</span><t-button variant="outline" :disabled="busy" @click="action(`/api/admin/plugins/${p.ID}`, { operation: p.Enabled ? 'disable' : 'enable' })">{{ p.Enabled ? '停用' : '启用' }}</t-button><t-button variant="outline" :disabled="!p.Enabled || busy" @click="check(p.ID)">运行自检</t-button></div></section>
  </t-tab-panel>
  <t-tab-panel value="store" label="插件商店">
    <div class="store-toolbar toolbar">
      <t-input v-model="keyword" aria-label="搜索插件" placeholder="搜索名称、ID、作者或标签" clearable class="store-search" />
      <select v-model="runtime" aria-label="运行形态筛选"><option value="">全部运行形态</option><option v-for="(label,id) in runtimeLabels" :key="id" :value="id">{{ label }}</option></select>
      <t-button :loading="syncing" :disabled="syncing" @click="syncRegistries()">同步商店</t-button>
      <t-button variant="outline" :disabled="storeBusy" @click="openGitHub">从 GitHub 仓库直装</t-button>
      <t-button variant="outline" @click="openRegistries">商店源管理</t-button>
    </div>
    <div class="runtime-bar notice" role="status">
      <div class="actions"><t-tag :theme="catalog.runner.ok ? 'success' : 'default'">{{ catalog.runner.ok ? 'plugin-runner 在线' : 'plugin-runner 未连接' }}</t-tag><span v-if="catalog.runner.ok">目标平台 {{ platform }}</span><span v-if="catalogLoading" class="muted">正在刷新目录…</span></div>
      <p v-if="!catalog.runner.ok">云端插件运行时未启用，仍可浏览商店并接入本地/容器插件</p>
    </div>
    <p v-if="storeError" class="error" role="alert">{{ storeError }} <t-button variant="text" :disabled="catalogLoading" @click="loadCatalog">重试</t-button></p>
    <p class="muted">{{ filteredCatalog.length }} 个插件 · 安装前可查看权限与外部依赖</p>
    <section v-if="!filteredCatalog.length" class="card empty">{{ keyword || runtime ? '没有匹配的插件，试试其他关键词或运行形态。' : '商店暂无缓存目录，点击「同步商店」获取插件。' }}</section>
    <div class="store-grid">
      <article v-for="p in filteredCatalog" :key="`${p.registry_id}:${p.plugin_id}`" class="card store-card">
        <div class="card-header"><div class="plugin-identity"><span class="plugin-monogram" aria-hidden="true">{{ p.name.slice(0,1) }}</span><div><h2>{{ p.name }}</h2><small class="muted">{{ p.plugin_id }} · v{{ p.version }}</small></div></div><t-tag>{{ runtimeLabels[p.runtime] }}</t-tag></div>
        <p class="muted">作者 {{ p.author || '未注明' }} · 来源 {{ registries.find(r=>r.id===p.registry_id)?.name || `#${p.registry_id}` }}</p>
        <p class="plugin-description">{{ p.description || '暂无简介' }}</p>
        <div v-if="p.tags?.length" class="chip-list"><t-tag v-for="tag in p.tags" :key="tag" size="small" variant="light">{{ tag }}</t-tag></div>
        <p class="capabilities"><strong>声明能力</strong> {{ p.capabilities?.map(c=>capabilityLabels[c] || c).join('、') || '无' }}</p>
        <p class="muted">预估内存 {{ p.resources?.memory_mb ? `${p.resources.memory_mb} MiB` : '未提供' }}<br />外部依赖：{{ p.resources?.requires_external_services?.join('、') || '无' }}</p>
        <p v-if="p.source_conflict" class="error">此 ID 已由其他来源安装，请先卸载再切换来源。</p>
        <p v-else-if="!p.compatible && catalog.runner.ok" class="muted">当前平台暂无可用产物，或插件要求更高版本协议。</p>
        <div class="store-card-actions toolbar"><a v-if="httpLink(p.repo_url)" :href="httpLink(p.repo_url)" target="_blank" rel="noopener noreferrer">查看仓库 ↗</a><span class="grow" /><t-button :disabled="installDisabled(p)" :loading="preparing" @click="prepareInstall({registry_id:p.registry_id,plugin_id:p.plugin_id})">{{ installLabel(p) }}</t-button></div>
      </article>
    </div>
  </t-tab-panel>
  </t-tabs>

  <t-drawer v-model:visible="registriesVisible" header="商店源管理" size="680px" :footer="false">
    <p class="muted">使用 plugins.json 发现插件；下载加速前缀会拼接在原始下载地址之前。</p>
    <t-button variant="outline" :disabled="registryBusy" @click="editRegistry()">新增商店源</t-button>
    <p v-if="registryError" class="error" role="alert">{{ registryError }}</p>
    <section v-for="r in registries" :key="r.id" class="registry-row">
      <div class="toolbar"><strong class="grow">{{ r.name }}</strong><t-switch :model-value="r.enabled" :disabled="registryBusy" :aria-label="`${r.name} 启用状态`" @change="toggleRegistry(r)" /></div>
      <p class="source-url">{{ r.index_url }}</p><p v-if="r.download_proxy" class="muted source-url">下载加速：{{ r.download_proxy }}</p>
      <p class="muted">最近同步：{{ time(r.last_synced_at || '') }}</p><p v-if="r.last_error" class="error">{{ r.last_error }}</p>
      <div class="toolbar"><t-button variant="text" :disabled="syncing || !r.enabled" @click="syncRegistries(r.id)">同步此源</t-button><t-button variant="text" :disabled="registryBusy" @click="editRegistry(r)">编辑</t-button><t-button theme="danger" variant="text" :disabled="registryBusy" @click="deleteRegistry(r)">删除源</t-button></div>
    </section>
    <p v-if="!registries.length" class="muted">尚未配置商店源。</p>
    <form v-if="registryEditing" class="registry-form" @submit.prevent="saveRegistry">
      <h2>{{ editingRegistryID===null ? '新增商店源' : '编辑商店源' }}</h2>
      <label>源名称<input v-model="registryForm.name" required /></label>
      <label>plugins.json 地址<input v-model="registryForm.index_url" type="url" required placeholder="https://example.com/plugins.json" /></label>
      <label>下载加速前缀（可选）<input v-model="registryForm.download_proxy" type="url" placeholder="https://gh-proxy.com/" /></label>
      <label class="check"><input v-model="registryForm.enabled" type="checkbox" />启用此源</label>
      <div class="toolbar"><t-button type="submit" :loading="registryBusy" :disabled="registryBusy">保存商店源</t-button><t-button variant="text" :disabled="registryBusy" @click="registryEditing=false">取消编辑</t-button></div>
    </form>
  </t-drawer>

  <t-dialog v-model:visible="githubVisible" header="从 GitHub 仓库直装" width="560px" :dialog-style="{maxWidth:'calc(100vw - 32px)'}" :footer="false" :close-btn="!preparing" :close-on-overlay-click="false" :close-on-esc-keydown="!preparing">
    <form class="dialog-form" @submit.prevent="prepareGitHub">
      <p class="muted">读取仓库说明与最新正式 Release，下一步查看插件和授权范围。</p>
      <label>GitHub 仓库<input v-model="githubRepo" required placeholder="owner/repo 或 https://github.com/owner/repo" /></label>
      <label>插件 ID（多插件仓库选填）<input v-model="githubPluginID" placeholder="例如 cloud-briefing" /></label>
      <p v-if="githubError" class="error" role="alert">{{ githubError }}</p>
      <div class="toolbar"><t-button type="submit" :loading="preparing" :disabled="storeBusy">查看安装预览</t-button><t-button variant="text" :disabled="preparing" @click="githubVisible=false">取消</t-button></div>
    </form>
  </t-dialog>

  <t-dialog :visible="installVisible" :header="installResult ? '安装结果' : '确认插件与权限'" width="720px" :dialog-style="{maxWidth:'calc(100vw - 32px)'}" :footer="false" :close-btn="!installing" :close-on-overlay-click="false" :close-on-esc-keydown="!installing" @update:visible="!$event && closeInstall()">
    <template v-if="preview && !installResult">
      <div class="toolbar"><h2 class="grow">{{ preview.entry.name }}</h2><t-tag>{{ runtimeLabels[preview.entry.runtime] }}</t-tag></div>
      <p>{{ installedVersion ? `v${installedVersion} → v${preview.entry.version}` : `v${preview.entry.version}` }} · {{ preview.entry.plugin_id }}</p>
      <p class="muted source-url">来源：{{ sourceLabel }}</p><p>{{ preview.entry.description }}</p>
      <p>声明能力：{{ preview.entry.capabilities.join('、') || '无' }}</p>
      <p v-if="installedVersion">新增能力：{{ preview.added_capabilities?.join('、') || '无' }}<br />移除能力：{{ preview.removed_capabilities?.join('、') || '无' }}</p>
      <p>外部依赖：{{ preview.entry.resources?.requires_external_services?.join('、') || '无' }} · 预估内存 {{ preview.entry.resources?.memory_mb || '未提供' }} MiB</p>
      <fieldset class="grant-options" :disabled="installing || needsPreview"><legend>管理员实授能力</legend>
        <p class="muted">{{ installedVersion ? '升级沿用现有授权；勾选或取消将明确修改实授能力。' : '已预选推荐能力，你可以自由增减；仅提交本次勾选的能力。' }}</p>
        <label v-for="cap in preview.entry.capabilities" :key="cap" class="check"><input v-model="grants" type="checkbox" :value="cap" /><span>{{ capabilityLabels[cap] || cap }} <small class="muted">{{ cap }}</small></span><t-tag v-if="preview.recommended_grants?.includes(cap)" size="small" variant="light">推荐</t-tag></label>
        <p v-if="!preview.entry.capabilities.length" class="muted">此插件未声明额外能力。</p>
      </fieldset>
      <p v-if="installError" class="error" role="alert">{{ installError }}</p>
      <p v-if="installing" class="notice" role="status">下载安装中，请稍候…</p>
      <p v-else class="muted">安装预览有效至 {{ time(preview.expires_at) }}。</p>
      <div class="toolbar"><t-button v-if="needsPreview" :loading="preparing" :disabled="preparing" @click="retryPreview">重新预览</t-button><t-button v-else :loading="installing" :disabled="installing" @click="confirmInstall">{{ preview.entry.runtime==='docker_compose' ? '确认并生成 Compose' : '确认安装' }}</t-button><t-button variant="text" :disabled="installing" @click="closeInstall">取消</t-button></div>
    </template>
    <template v-if="installResult">
      <p class="notice" role="status">{{ installResult.runtime==='docker_compose' ? 'Compose 片段已准备好。' : `${preview?.entry.name || installResult.plugin_id} 已安装。` }}</p>
      <p v-if="installResult.warning" class="error">{{ installResult.warning }}</p>
      <template v-if="installResult.runtime==='managed_binary'"><p>插件已由云端运行时托管，可立即配置采集主题和执行参数。</p><t-button :disabled="installing" @click="configureInstalled(installResult.plugin_id)">打开插件配置</t-button></template>
      <template v-if="installResult.runtime==='local_pull'">
        <p>Token 仅本次展示，请保存后再关闭。本地插件可在 NAT 网络直接连接；升级后需更新启动配置中的 Token。</p>
        <label>LUNARVOW_PLUGIN_TOKEN<input :value="installResult.plugin_token" readonly @focus="($event.target as HTMLInputElement).select()" /></label><t-button variant="text" @click="copyPluginText(installResult.plugin_token || '')">复制 Token</t-button>
        <section v-for="(artifact,os) in installResult.downloads" :key="os" class="download-platform"><h3>{{ os }}</h3><a v-if="httpLink(artifact.url)" :href="httpLink(artifact.url)" target="_blank" rel="noopener noreferrer">下载此平台产物 ↗</a><p class="muted">解压后在插件目录执行：</p><pre>{{ installResult.commands?.[os] }}</pre><t-button v-if="installResult.commands?.[os]" variant="outline" @click="copyPluginText(installResult.commands![os]!)">复制启动命令</t-button></section>
        <p v-if="!Object.keys(installResult.downloads || {}).length" class="muted">此源尚未提供平台下载链接，请从插件仓库获取可执行文件。</p>
      </template>
      <template v-if="installResult.runtime==='docker_compose'"><p>将片段保存为 docker-compose.override.yml，启动容器后再接入 HTTP 插件。已为服务配置唯一名称及 lunarvow_qq 网络。</p><pre>{{ installResult.docker_compose_override }}</pre><div class="toolbar"><t-button @click="copyPluginText(installResult.docker_compose_override || '')">复制 Compose</t-button><t-button variant="outline" :disabled="installing" @click="connectCompose">已启动，填写接入信息</t-button></div></template>
      <div class="toolbar"><t-button variant="text" :disabled="installing" @click="closeInstall">完成</t-button></div>
    </template>
  </t-dialog>

  <t-dialog :visible="!!deleting" header="卸载托管插件" :close-btn="!busy" :close-on-overlay-click="false" :close-on-esc-keydown="!busy" :confirm-btn="{content:'确认卸载',theme:'danger',disabled:busy}" :cancel-btn="{content:'取消',disabled:busy}" :confirm-loading="busy" @confirm="deleteManaged" @cancel="deleting=null" @update:visible="!$event && (deleting=null)">
    <p>将停止并卸载「{{ deleting?.name }}」。默认保留业务数据，后续重新安装可以继续使用。</p>
    <label class="check"><input v-model="purgeData" type="checkbox" :disabled="busy" />同时清理插件业务数据目录</label>
  </t-dialog>
</template>
<style scoped>
details { margin: 14px 0; } summary { cursor: pointer; } .run { padding: 12px; border-bottom: 1px solid var(--border); } pre { white-space: pre-wrap; overflow-wrap: anywhere; } h2 small { font-size: 13px; } .toolbar { margin: 12px 0; }
.section-title { margin-top: 24px; } .store-toolbar { padding-top: 12px; } .store-search { flex: 1; min-width: 210px; max-width: 420px; } .store-grid { display: grid; grid-template-columns: repeat(auto-fill,minmax(min(100%,330px),1fr)); gap: 18px; } .store-card { display: flex; flex-direction: column; margin: 0; min-width: 0; } .store-card .card-header { align-items: flex-start; } .store-card h2 { font-size: 17px; } .plugin-identity { display: flex; gap: 12px; align-items: center; min-width: 0; } .plugin-monogram { display: grid; place-items: center; width: 42px; height: 42px; flex-shrink: 0; border-radius: 10px; background: var(--soft); color: var(--primary); font-size: 22px; } .plugin-description { flex: 1; overflow-wrap: anywhere; } .chip-list { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 16px; } .capabilities { font-size: 12px; overflow-wrap: anywhere; } .capabilities strong { display: block; color: var(--muted); font-weight: 500; margin-bottom: 4px; } .store-card-actions { margin-bottom: 0; } .runtime-bar p { margin: 8px 0 0; } .registry-row { border-bottom: 1px solid var(--border); padding: 16px 0; } .source-url { overflow-wrap: anywhere; } .registry-form, .dialog-form { display: grid; gap: 16px; } .registry-form { padding-top: 20px; } .grant-options { border: 1px solid var(--border); border-radius: 8px; padding: 16px; } .grant-options .check { margin: 12px 0; color: var(--text); } .download-platform { padding: 16px 0; border-bottom: 1px solid var(--border); } .runner-log { max-height: 320px; overflow: auto; padding: 12px; background: var(--hover); border-radius: 6px; }
</style>
