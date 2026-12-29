<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
import DataTable from '../components/DataTable.vue'
const rows = ref<any[]>([]), config = ref<any>({ festivals: [] }), group = ref<any>({}), error = ref(''), busy = ref(false)
const interests=computed({get:()=>(config.value.surf_interests||[]).join('，'),set:(s:string)=>{config.value.surf_interests=s.split(/[,，\n]/).map(v=>v.trim()).filter(Boolean)}})
const excluded=computed({get:()=>(config.value.surf_exclude_topics||[]).join('，'),set:(s:string)=>{config.value.surf_exclude_topics=s.split(/[,，\n]/).map(v=>v.trim()).filter(Boolean)}})
const filter = reactive({ kind: '', state: '' })
const create = reactive({ kind: 'reminder', target_kind: 'dm', target_id: '', creator_actor_id: '', context_summary: '', fire_at: '' })
const kinds: Record<string, string> = { reminder: '约定提醒', festival: '节日', birthday: '生日/纪念日', self_timer: '自主微定时', external_event: '见闻分享' }
const states: Record<string, string> = { pending: '等待', firing: '正在生成/发送', fired: '已送达', cancelled: '已取消', expired: '已过期', skipped: '已跳过', failed: '失败' }
const groupFields = [
  ['active_start_hour', '作息开始（时）', 0, 23], ['active_end_hour', '作息结束（时）', 0, 24], ['daily_limit', '每日开场上限', 1, 50],
  ['min_idle_minutes', '最短静默（分钟）', 30, 10080], ['cooldown_60_hours', '60 分冷却（小时）', 1, 720], ['cooldown_80_hours', '80 分冷却（小时）', 1, 720],
  ['cooldown_90_hours', '90 分冷却（小时）', 1, 720], ['jitter_min_minutes', '随机延迟下限（分钟）', 0, 180], ['jitter_max_minutes', '随机延迟上限（分钟）', 0, 360],
] as const
const scheduleFields = [['festival_daily_limit', '节日与生日每日上限', 1, 300], ['reminder_pending_limit', '每人每会话待提醒上限', 1, 100], ['surf_runs_per_day', '每日上网次数', 1, 24], ['surf_items_per_run', '每次上网见闻条数', 1, 10], ['surf_window_start', '上网开始（时）', 0, 23], ['surf_window_end', '上网结束（时）', 0, 24]] as const
const stateTheme=(state:string):'default'|'primary'|'success'|'warning'|'danger'=>({fired:'success',firing:'primary',skipped:'warning',expired:'warning',failed:'danger'} as Record<string,'success'|'primary'|'warning'|'danger'>)[state] || 'default'
const skipReason=(code:string)=>({creator_cancelled:'发起人已取消',pending_limit:'超过待提醒数量',memory_withdrawn:'相关记忆已撤回',disabled:'功能已停用',busy:'会话忙碌，稍后再试',expired:'提醒已过期',ineligible:'关系条件不满足'} as Record<string,string>)[code] || code
const clock = (value: string) => new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai' })
async function load(settings = false) {
  try { const v = await api(`/api/admin/schedules?${new URLSearchParams(filter)}`); rows.value = v.schedules; if (settings) { config.value = v.config; group.value = v.group_config } error.value = '' }
  catch (e: any) { error.value = e.message }
}
async function perform(path: string, body: any, message = '已保存') {
  busy.value = true
  try { await post(path, body); MessagePlugin.success(message); await load() }
  catch (e: any) { MessagePlugin.error(e.message) }
  finally { busy.value = false }
}
async function add() {
  const fireAt = create.fire_at.length === 16 ? `${create.fire_at}:00` : create.fire_at
  await perform('/api/admin/schedules', { ...create, fire_at: new Date(`${fireAt}+08:00`).toISOString() }, '日程已创建')
}
onMounted(() => load(true))
</script>
<template>
  <div class="page-heading"><div><h1>定时与日程</h1><p>到期提醒、节日问候、群开场与随手上网，按北京时间安排。</p></div><t-button variant="outline" @click="load()">刷新</t-button></div>
  <t-alert v-if="error" theme="error" :message="error" class="schedule-alert" />
  <section class="card"><div class="toolbar"><select v-model="filter.kind" @change="load()"><option value="">全部类型</option><option v-for="(name,key) in kinds" :key="key" :value="key">{{ name }}</option></select><select v-model="filter.state" @change="load()"><option value="">全部状态</option><option v-for="(name,key) in states" :key="key" :value="key">{{ name }}</option></select></div>
    <DataTable :rows="rows" :columns="[{key:'id',label:'编号'},{key:'kind',label:'类型'},{key:'target',label:'会话'},{key:'fire_at',label:'触发时间'},{key:'state',label:'状态'},{key:'context_summary',label:'摘要'}]">
      <template #kind="{row}">{{ kinds[row.kind] }}</template><template #target="{row}"><t-tag :theme="row.target_kind==='group'?'primary':'default'" variant="light">{{ row.target_kind==='group'?'群聊':'私聊' }}</t-tag> <span>{{ row.target_id }}</span></template><template #fire_at="{row}">{{ clock(row.fire_at) }}</template>
      <template #state="{row}"><t-tag :theme="stateTheme(row.state)" variant="light">{{ states[row.state] }}</t-tag><small v-if="row.skip_reason" class="skip-reason">{{ skipReason(row.skip_reason) }}</small></template>
      <template #actions="{row}"><t-button v-if="row.state==='pending'" size="small" variant="text" :disabled="busy" @click="perform(`/api/admin/schedules/${row.id}/fire`,{},'已安排立即触发')">立即触发</t-button><t-button v-if="['pending','firing'].includes(row.state)" size="small" variant="text" :disabled="busy" @click="perform(`/api/admin/schedules/${row.id}/cancel`,{},'已取消')">取消</t-button><details><summary>详情</summary><p>{{ row.context_summary }}</p><p>发起人：{{ row.creator_name || row.creator_actor_id || '系统' }} · {{ row.created_by }}</p><p v-if="row.skip_reason">{{ skipReason(row.skip_reason) }}</p></details></template>
    </DataTable>
  </section>
  <details class="card"><summary>新增日程</summary><form @submit.prevent="add"><div class="form-grid">
    <label>类型<select v-model="create.kind"><option v-for="(name,key) in kinds" :key="key" :value="key">{{ name }}</option></select></label>
    <label>会话<select v-model="create.target_kind"><option value="dm">私聊</option><option value="group">群聊</option></select></label>
    <label>好友 QQ / 群号<input v-model="create.target_id" inputmode="numeric" required /></label>
    <label>群提醒发起人 QQ<input v-model="create.creator_actor_id" inputmode="numeric" :required="create.kind==='reminder' && create.target_kind==='group'" /></label>
    <label>触发时间（北京时间）<input v-model="create.fire_at" type="datetime-local" required /></label>
    <label>约定摘要<textarea v-model="create.context_summary" maxlength="300" required /></label>
  </div><t-button type="submit" :loading="busy">创建日程</t-button></form></details>
  <details class="card"><summary>群主动开场</summary><form @submit.prevent="perform('/api/admin/groups/open-config', group)">
    <div class="switch-label"><span>启用群主动开场</span><t-switch v-model="group.enabled" /></div>
    <div class="form-grid"><label v-for="[key, label, min, max] in groupFields" :key="key">{{ label }}<input v-model.number="group[key]" type="number" :min="min" :max="max" required /></label></div>
    <p class="muted">支持跨零点。群开场按正常冷却继续评估；模型可保持沉默。</p><div class="toolbar"><t-button type="submit" :loading="busy">保存群开场设置</t-button><t-button variant="outline" :disabled="busy" @click="perform('/api/admin/triggers', {kind:'group_open'}, '群开场评估已排队')">立即评估一次</t-button></div>
  </form></details>
  <details class="card"><summary>节日与自主上网</summary><form @submit.prevent="perform('/api/admin/schedules/config', config)">
    <div class="feature-strip"><div class="switch-label"><span>节日与生日问候</span><t-switch v-model="config.festival_enabled" /></div><div class="switch-label"><span>自主上网</span><t-switch v-model="config.surf_enabled" /></div><t-button variant="outline" :loading="busy" @click="perform('/api/admin/schedules/surf-now', {}, '已唤醒自主上网，结果将进入星奈见闻')">立即上网一次</t-button></div>
    <div class="form-grid"><label v-for="[key, label, min, max] in scheduleFields" :key="key">{{ label }}<input v-model.number="config[key]" type="number" :min="min" :max="max" required /></label></div>
    <div class="form-grid"><label>上网兴趣模式<select v-model="config.surf_interest_mode"><option value="mixed">优先自定义 + 结合人设</option><option value="custom_only">仅按自定义兴趣</option><option value="persona_auto">人设自主探索</option></select></label><label>自定义上网兴趣<textarea v-model="interests" placeholder="逗号或换行分隔，最多30项，每项40字" /></label><label>少搜 / 排除话题<textarea v-model="excluded" placeholder="逗号或换行分隔，最多20项" /></label></div>
    <div class="festival-list"><div v-for="f in config.festivals" :key="f.id" class="festival-card"><div class="switch-label"><strong>{{ f.name }}</strong><t-switch v-model="f.enabled" /></div><div class="switch-label muted"><small>零点至 00:30 问候</small><t-switch v-model="f.allow_midnight" size="small" /></div></div></div>
    <p class="muted">约定提醒独立发送，不占主动日上限。生日与纪念日只在本人私聊问候。</p><t-button type="submit" :loading="busy">保存日程设置</t-button>
  </form></details>

</template>
<style scoped>.feature-strip{display:flex;align-items:center;flex-wrap:wrap;gap:24px;padding:16px 0 24px}.switch-label{display:flex;align-items:center;justify-content:space-between;gap:24px;margin-bottom:16px}.feature-strip .switch-label{margin-bottom:0}.festival-list{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px;margin:24px 0}.festival-card{border:1px solid var(--border);border-radius:10px;padding:16px 18px;background:var(--bg)}.festival-card .switch-label{margin-bottom:12px}.festival-card .switch-label:last-child{margin-bottom:0}.skip-reason{display:block;color:var(--muted);margin-top:6px;max-width:180px;white-space:normal}.schedule-alert{margin-bottom:20px}details.card>summary{font-weight:600;cursor:pointer}details.card>form{margin-top:16px}details:not(.card){max-width:360px;white-space:normal}form>.t-button{margin-top:16px}@media(max-width:760px){.festival-list{grid-template-columns:1fr}.feature-strip{gap:18px}}</style>
