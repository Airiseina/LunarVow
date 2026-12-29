<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
import DataTable from '../components/DataTable.vue'
const state = ref<any>({}), busy = ref(false), probing = ref(false), bindings = reactive<Record<string, { provider: string; model: string; path?: string }>>({}), results = ref<any[]>([]), error = ref('')
function providerChanged(role: string) { if (!bindings[role]?.provider || bindings[role]?.provider === 'disabled') { bindings[role]!.model = ''; bindings[role]!.path = '' } }
const labels: Record<string, string> = { chat: '主对话', router: '消息路由', summary: '摘要归纳', digest: '内容解析', memory_extract: '记忆提炼', vision: '图片理解', critic: '回复评判', embedding: '记忆向量', reranker: '记忆重排' }
const providerError = ref('')
const probes = computed(() => Object.fromEntries(results.value.map(r => [r.role, r])))
const providerNames = computed(() => providers.value.length
  ? [...new Set(['mock', ...providers.value.filter(p => p.enabled).map(p => p.name)])].sort()
  : state.value.providers || [])
function targetLabel(target?: { provider: string; model: string }) {
  if (!target?.provider) return '跟随部署配置'
  return target.provider === 'disabled' ? '未启用' : [target.provider, target.model].filter(Boolean).join(' / ')
}
function activeLabel(role: string) {
  const active = state.value.active?.Bindings
  const target = active?.[role]
  if (['router', 'digest'].includes(role) && (!target?.provider || target.provider === 'disabled')) {
    return '跟随摘要 · ' + targetLabel(active?.summary)
  }
  return targetLabel(target)
}
async function loadProviders() {
  try {
    providers.value = await api('/api/admin/providers') || []
    providerError.value = ''
  } catch (e: any) { providerError.value = e.message }
}
async function load(resetDrafts = true) {
  try {
    state.value = await api('/api/admin/models')
    if (resetDrafts) {
      for (const r of state.value.roles) {
        bindings[r] = { provider: ['embedding', 'reranker'].includes(r) ? '' : 'disabled', model: '', ...state.value.active.Bindings[r] }
      }
    }
    results.value = state.value.probes || []
    error.value = ''
  } catch (e: any) { error.value = e.message }
}
async function save() { busy.value = true; try { await post('/api/admin/models', { bindings }); MessagePlugin.success('已保存并立即生效'); await load() } catch (e: any) { MessagePlugin.error(e.message) } finally { busy.value = false } }
async function probe(role = '') { probing.value = true; try { const r = await post('/api/admin/models/probe', { bindings, role }); results.value = [...results.value.filter(x => !r.results.some((v: any) => v.role === x.role)), ...r.results] } catch (e: any) { MessagePlugin.error(e.message) } finally { probing.value = false } }
const deletingRevision = ref(0)
async function removeRevision(row: any) { if (row.ID === state.value.active?.ID) return; deletingRevision.value = row.ID; try { await api('/api/admin/models/revisions/' + row.ID, { method: 'DELETE' }); MessagePlugin.success('历史版本已删除'); await load(false) } catch (e: any) { MessagePlugin.error(e.message) } finally { deletingRevision.value = 0 } }
async function activate(revision: number) { try { await post('/api/admin/models', { operation: 'activate', revision }); MessagePlugin.success('版本已切换'); await load() } catch (e: any) { MessagePlugin.error(e.message) } }
const providers = ref<any[]>([]), providerForm = reactive({ name: '', base_url: '', api_key: '', enabled: true }), editing = ref(false)
const searchProbing = ref(false), searchResults = ref<any[]>([])
const searchStates: Record<string, string> = { ok: '连通', empty: '连通但无有效结果', error: '失败', disabled: '未配置' }
async function probeSearch() { searchProbing.value = true; try { const response = await post('/api/admin/search/probe', {}); searchResults.value = response.results } catch (e: any) { MessagePlugin.error(e.message) } finally { searchProbing.value = false } }
function editProvider(row?: any) { Object.assign(providerForm, { name: row?.name || '', base_url: row?.base_url || '', api_key: '', enabled: row?.enabled ?? true }); editing.value = true }
async function saveProvider() { try { await post('/api/admin/providers', providerForm); providerForm.api_key = ''; editing.value = false; MessagePlugin.success('服务商配置已生效'); await loadProviders() } catch (e: any) { MessagePlugin.error(e.message) } }
async function removeProvider(name: string) { try { await api('/api/admin/providers?name=' + encodeURIComponent(name), { method: 'DELETE' }); await loadProviders() } catch (e: any) { MessagePlugin.error(e.message) } }
onMounted(() => Promise.all([load(), loadProviders()]))
</script>
<template><div class="page-heading"><div><h1>模型配置</h1><p>为每个角色选择模型，保存后下一次调用立即使用新版本。</p></div></div><p v-if="error" class="error">{{ error }}</p><section class="card"><div class="card-header"><h2>模型服务商（Providers）</h2><t-button variant="outline" @click="editProvider()">新增服务商</t-button></div><p v-if="providerError" class="error">{{ providerError }} <button class="link" @click="loadProviders">重试</button></p><form v-if="editing" @submit.prevent="saveProvider"><div class="form-grid"><label>名称<input v-model="providerForm.name" maxlength="48" required placeholder="服务商名称" /></label><label>Base URL<input v-model="providerForm.base_url" required placeholder="http://gateway:3000/v1" /></label><label>API Key<input v-model="providerForm.api_key" type="password" autocomplete="new-password" placeholder="留空保留已有密钥" /></label><label class="check"><input v-model="providerForm.enabled" type="checkbox" />已启用</label></div><div class="toolbar" style="margin-top:16px"><t-button type="submit">保存服务商</t-button><t-button variant="text" @click="editing = false; providerForm.api_key = ''">取消</t-button></div></form><DataTable :rows="providers" :columns="[{ key: 'name', label: '名称' }, { key: 'base_url', label: '地址' }, { key: 'masked_key', label: '密钥' }, { key: 'enabled', label: '可用' }]"><template #actions="{ row }"><t-button variant="text" size="small" @click="editProvider(row)">编辑</t-button><t-button v-if="!row.builtin" variant="text" theme="danger" size="small" @click="removeProvider(row.name)">删除</t-button></template></DataTable></section>
<section class="card"><div class="card-header"><h2>角色绑定 <span class="pill">版本 {{ state.active?.ID || '默认' }}</span></h2><t-button variant="outline" :loading="probing" @click="probe()">测试全部连接</t-button></div><div v-for="role in state.roles || []" :key="role" class="model-row"><div><span class="role-label">{{ labels[role] }}</span><small class="role-note">{{ role }}</small><small v-if="role === 'router'" class="role-note">负责联网判断及多源语义分流</small></div><select v-model="bindings[role]!.provider" @change="providerChanged(role)" :aria-label="labels[role] + '供应商'"><option v-if="['embedding', 'reranker'].includes(role)" value="">跟随部署配置</option><option v-if="['vision', 'critic', 'router', 'digest', 'embedding', 'reranker'].includes(role)" value="disabled">{{ ['router', 'digest'].includes(role) ? '跟随摘要' : '未启用' }}</option><option v-for="p in providerNames" :key="p" :value="p">{{ p }}</option></select><t-input v-model="bindings[role]!.model" :disabled="bindings[role]!.provider === 'disabled'" placeholder="模型名称" /><t-button variant="text" :disabled="probing || (role !== 'router' && bindings[role]!.provider === 'disabled')" @click="probe(role)">测试连接</t-button><div v-if="['embedding', 'reranker'].includes(role)" class="probe-state"><input v-model="bindings[role]!.path" placeholder="可选端点路径，默认 embeddings / rerank" /></div><div class="probe-state">
    <div>生效中 · {{ activeLabel(role) }}</div>
    <template v-if="probes[role]">
      <span class="pill" :class="probes[role].state === 'ok' ? 'good' : 'bad'">{{ probes[role].state === 'ok' ? '测试通过' : probes[role].state }}</span>
      {{ targetLabel(probes[role].target) }} · {{ probes[role].message }} · {{ probes[role].duration_ms }} ms · {{ new Date(probes[role].at).toLocaleString('zh-CN') }}
    </template>
    <span v-else>尚未测试</span>
  </div>
</div>
<div class="actions form-actions">
<t-button :loading="busy" :disabled="!state.roles?.length" @click="save">保存角色绑定并生效</t-button>
<small class="muted">连通性测试仅供诊断，不影响保存和切换。相同协议、供应商与模型合并测试。</small></div></section>
<section class="card"><div class="card-header"><h2>联网搜索源</h2><t-button variant="outline" :loading="searchProbing" @click="probeSearch">测试搜索源连通性</t-button></div><p class="muted">分别以 golang 实际查询 Brave 和 OpenSERP，最长约 8 秒。Brave 优先，失败或无结果时使用 OpenSERP。</p><DataTable empty="点击测试查看各搜索源状态" :loading="searchProbing" :rows="searchResults" :columns="[{ key: 'source', label: '搜索源' }, { key: 'state', label: '状态' }, { key: 'hits', label: '命中数' }, { key: 'duration_ms', label: '耗时（ms）' }, { key: 'error', label: '原因' }]"><template #state="{ row }">{{ searchStates[row.state] || row.state }}</template></DataTable></section>
<section class="card"><div class="card-header"><h2>历史版本</h2><t-button variant="text" @click="activate(0)">使用部署默认配置</t-button></div><DataTable :rows="state.revisions || []" :columns="[{ key: 'ID', label: '版本' }, { key: 'Bindings', label: '角色配置' }]"><template #actions="{ row }"><t-button size="small" variant="outline" :disabled="row.ID === state.active?.ID" @click="activate(row.ID)">切换此版本</t-button><t-button size="small" variant="text" theme="danger" :loading="deletingRevision === row.ID" :disabled="row.ID === state.active?.ID || deletingRevision !== 0" @click="removeRevision(row)">删除</t-button></template></DataTable></section></template>
