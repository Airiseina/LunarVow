<script setup lang="ts">
import { onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
import { submitConfig } from '../components/pluginSchema'
import SchemaForm from '../components/SchemaForm.vue'
const builtin = ref<any[]>([]), external = ref<any[]>([]), error = ref(''), busy = ref(false)
const connecting=ref(false), selected=ref<any>(null), token=ref(''), configValues=ref<Record<string,any>>({})
const connection=reactive({plugin_id:'',name:'',mode:'pull',repo_url:'',endpoint_url:'',bearer_token:'',granted_capabilities:['push_forward']})
const caps=['push_forward','life_feed','profile_write','chat_tool','pull_read']
const fieldErrors=ref<Record<string,string>>({})
async function saveCaps(){if(!await action(`/api/admin/plugins/${selected.value.plugin_id}/capabilities`,{granted:selected.value.granted_capabilities},'PUT'))await load()}
async function connect(){try{const data=await post('/api/admin/plugins',connection);token.value=data.plugin_token;connection.plugin_id=data.plugin_id;await load();MessagePlugin.success('插件已接入，请保存一次性 Token')}catch(e:any){MessagePlugin.error(e.message)}}
function detail(p:any){fieldErrors.value={};selected.value=p;configValues.value=JSON.parse(JSON.stringify(p.config_values||{}));token.value=''}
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
    if(selected.value){const current=external.value.find(p=>p.plugin_id===selected.value.plugin_id);if(current)Object.assign(selected.value,current)}
    error.value = ''
  } catch (e: any) { error.value = e.message }
}
async function action(path: string, input: unknown, method = 'POST') {
  busy.value = true
  try { await api(path, { method, ...(method === 'DELETE' ? {} : { body: JSON.stringify(input) }) }); MessagePlugin.success('操作已完成'); await load(); return true }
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
onMounted(async () => { await load(); refresh = setInterval(load, 15000) })
onBeforeUnmount(() => clearInterval(refresh))
</script>

<template>
  <div class="page-heading"><div><h1>插件管理</h1><p>统一管理独立容器与内置插件，查看心跳、推送目标和送达记录。</p></div><div class="toolbar"><t-button @click="connecting=true;token=''">接入新插件</t-button><t-button variant="outline" @click="load">刷新</t-button></div></div>
  <p v-if="error" class="error">{{ error }}</p>
  <t-drawer v-model:visible="connecting" header="接入新插件" size="560px" :footer="false"><form @submit.prevent="connect"><label>协同模式<select v-model="connection.mode"><option value="pull">拉取模式（本地电脑 / NAT）</option><option value="http">HTTP 服务直连模式</option></select></label><label>插件 ID<input v-model="connection.plugin_id" :required="connection.mode==='pull'" placeholder="HTTP 模式可从 Manifest 自动识别" /></label><label>名称<input v-model="connection.name" :required="connection.mode==='pull'" /></label><label v-if="connection.mode==='pull'">仓库地址<input v-model="connection.repo_url" type="url" /></label><template v-else><label>服务地址<input v-model="connection.endpoint_url" type="url" required placeholder="http://plugin:8080?key=value" /></label><label>服务 Bearer Token（可选）<input v-model="connection.bearer_token" type="password" /></label></template><fieldset><legend>授权能力</legend><label v-for="cap in caps" :key="cap"><input v-model="connection.granted_capabilities" type="checkbox" :value="cap" />{{ cap }}</label></fieldset><t-button type="submit">接入插件</t-button></form><section v-if="token"><p>Token 只显示本次，请复制到插件配置中保存：</p><label>LUNARVOW_PLUGIN_TOKEN<input :value="token" readonly @focus="($event.target as HTMLInputElement).select()" /></label><pre>LUNARVOW_PLUGIN_ID={{ connection.plugin_id }}</pre></section></t-drawer>
  <t-drawer :visible="!!selected" :header="selected?.name || '插件配置'" size="680px" :footer="false" @update:visible="!$event && (selected=null)"><template v-if="selected"><h2>能力授权</h2><p>声明能力：{{ selected.capabilities?.join('、') || '无' }}</p><label v-for="cap in caps" :key="cap"><input v-model="selected.granted_capabilities" type="checkbox" :value="cap" @change="saveCaps" />{{ cap }}</label><details><summary>最近运行日志</summary><pre>{{ selected.recent_logs?.join('\n') || '暂无运行日志' }}</pre></details><h2>动态配置</h2><p class="muted">配置版本 {{ selected.config_version }} · {{ selected.mode }} 模式；拉取模式在下一次心跳同步。</p><template v-if="Object.keys(selected.config_schema || {}).length"><SchemaForm v-model="configValues" :schema="selected.config_schema || {}" :field-errors="fieldErrors" /><t-button :disabled="busy" @click="saveConfig">保存并热同步</t-button></template><p v-else class="muted">该插件尚未声明可配置项（config_schema），请升级外部插件接入协议 v2 后即可在此动态配置</p><h2>插件操作</h2><p v-if="!selected.actions?.length" class="muted">该插件尚未声明可执行动作（actions）</p><div class="toolbar"><t-button v-for="a in selected.actions || []" :key="a.id" :title="a.description" :disabled="busy || !selected.enabled" @click="runAction(a.id)">{{ a.label }}</t-button></div><p v-for="c in selected.recent_commands || []" :key="c.id">#{{ c.id }} · {{ c.action_id }} · {{ c.state }} · {{ c.result }}</p><h2>Token 轮换</h2><t-button variant="outline" @click="rotate">生成新 Token</t-button><label v-if="token">一次性 Token<input :value="token" readonly @focus="($event.target as HTMLInputElement).select()" /></label><h2>推送目标与历史</h2><p>管理员 QQ（必选）：{{ selected.admin_id }}</p><form class="toolbar" @submit.prevent="addRecipient(selected.plugin_id)"><select v-model="recipient[selected.plugin_id]!.kind"><option value="dm">好友 QQ</option><option value="group">QQ 群</option></select><input v-model="recipient[selected.plugin_id]!.target_id" required placeholder="QQ / 群号" /><t-button type="submit">添加</t-button></form><p v-for="r in selected.recipients || []" :key="r.id">{{ r.kind }} {{ r.target_id }} <t-button variant="text" @click="action(`/api/admin/plugins/${selected.plugin_id}/recipients/${r.id}`,{},'DELETE')">删除</t-button></p><details v-for="run in selected.recent_runs || []" :key="run.id"><summary>#{{ run.id }} {{ run.title }} · {{ run.state }}</summary><pre>{{ JSON.stringify(run.delivery_report,null,2) }}</pre><pre>{{ JSON.stringify(run.summary_json,null,2) }}</pre></details></template></t-drawer>
  <h2>外部容器插件</h2>
  <section v-if="!external.length" class="card"><p class="muted">尚无外部插件注册。容器启动并连接后会自动显示在这里。</p></section>
  <section v-for="p in external" :key="p.plugin_id" class="card">
    <div class="toolbar"><h2 class="grow">{{ p.name }} <small class="muted">{{ p.plugin_id }} · {{ p.version }}</small></h2><t-tag :theme="p.online ? 'success' : 'default'">{{ p.online ? '在线' : '离线' }}</t-tag><t-tag>{{ p.enabled ? '已启用' : '已停用' }}</t-tag></div>
    <p>{{ p.description }}</p><p class="muted">最近心跳：{{ time(p.last_heartbeat_at) }} · 最近运行：{{ time(p.last_run_at) }}</p>
    <p>{{ p.last_status || '尚未运行' }} · {{ p.last_summary }}</p>
    <div class="toolbar"><t-button @click="detail(p)">配置与操作</t-button><t-button :disabled="busy" variant="outline" @click="action(`/api/admin/plugins/${p.plugin_id}`, { operation: p.enabled ? 'disable' : 'enable' })">{{ p.enabled ? '停用' : '启用' }}</t-button><t-button v-if="!p.online" :disabled="busy" theme="danger" variant="text" @click="action(`/api/admin/plugins/${p.plugin_id}`, { operation: 'delete' })">删除</t-button></div>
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
</template>
<style scoped>
details { margin: 14px 0; } summary { cursor: pointer; } .run { padding: 12px; border-bottom: 1px solid var(--border); } pre { white-space: pre-wrap; overflow-wrap: anywhere; } h2 small { font-size: 13px; } .toolbar { margin: 12px 0; }
</style>
