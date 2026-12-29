<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
import { useRelationFilter } from '../useRelationFilter'
import { useResource } from '../useResource'
import DataTable from '../components/DataTable.vue'
const rows = ref<any[]>([]), config = ref<any>(), error = ref(''), busy = ref(false)
const score = reactive({ id: '', score: 60 }), editing = ref(false)
const fields = [
 ['active_start_hour', '北京时间开始小时', 0, 23], ['active_end_hour', '北京时间结束小时', 0, 24],
 ['min_idle_hours', '最短静默（小时）', 0, 168], ['cooldown_60_hours', '60–79 分冷却（小时）', 1, 720],
 ['cooldown_80_hours', '80–89 分冷却（小时）', 1, 720], ['cooldown_90_hours', '90–100 分冷却（小时）', 1, 720],
 ['jitter_min_minutes', '随机延迟下限（分钟）', 0, 180], ['jitter_max_minutes', '随机延迟上限（分钟）', 0, 360],
 ['daily_global_limit', '每日主动私聊上限', 1, 50],
] as const
const { target, exact, filtered, suffix, lookup } = useRelationFilter(rows, loadRows)
const triggers = useResource(() => api<any[]>('/api/admin/triggers'))
const loading = ref(false), savingScore = ref(false), configError = ref('')
let sequence = 0

function status(row: any) {
  if (row.Score < 0) return '负分封禁'
  if (row.proactive_suspended) return '连续未回 · 已挂起'
  if (row.proactive_optout) return '已禁主动'
  if (row.Score < 60) return '低于 60 分 · 不主动'
  return '正常'
}
async function loadRows() {
  const request = ++sequence
  loading.value = true
  error.value = ''
  try {
    const data = await api('/api/admin/users' + suffix.value)
    if (request === sequence) rows.value = data || []
  } catch (e: any) { if (request === sequence) error.value = e.message }
  finally { if (request === sequence) loading.value = false }
}
async function loadConfig() {
  try {
    config.value = await api('/api/admin/dm/config')
    configError.value = ''
  } catch (e: any) { configError.value = e.message }
}
async function load() { await Promise.all([loadRows(), triggers.load()]) }
async function save() { busy.value = true; try { await post('/api/admin/dm/config', config.value); MessagePlugin.success('主动私聊节奏已生效') } catch (e: any) { MessagePlugin.error(e.message) } finally { busy.value = false } }
async function action(path: string, input: unknown) {
  try {
    await post(path, input)
    await loadRows()
    return true
  } catch (e: any) {
    MessagePlugin.error(e.message)
    return false
  }
}
async function saveScore() {
  savingScore.value = true
  if (await action('/api/admin/relations', { kind: 'friend', ...score })) {
    editing.value = false
    MessagePlugin.success('好友好感度已更新')
  }
  savingScore.value = false
}
async function trigger(id: string) {
  try {
    const result = await post('/api/admin/triggers', { kind: 'dm', target: id })
    MessagePlugin.info(`评估已排队 #${result.id}，请在触发记录中查看实际结果`)
    await triggers.load()
  } catch (e: any) { MessagePlugin.error(e.message) }
}
function edit(row?: any) {
  Object.assign(score, { id: row?.ID || target.value, score: row?.Score ?? 60 })
  editing.value = true
}
onMounted(() => Promise.all([load(), loadConfig()]))
</script>

<template>
  <div class="page-heading">
    <div><h1>好友关系</h1><p>筛选最近 50 位好友，或输入完整 QQ 号精确查找。</p></div>
    <t-button variant="outline" @click="load">刷新列表</t-button>
  </div>
  <section class="card">
    <form class="toolbar" @submit.prevent="lookup(target)">
      <input v-model.trim="target" aria-label="好友 QQ" placeholder="筛选最近 50 位好友" @input="exact = ''" />
      <t-button type="submit" variant="outline">精确查找</t-button>
      <t-button v-if="target || exact" variant="text" @click="lookup('')">返回最近 50 位</t-button>
      <t-button @click="edit()">直接设分</t-button>
    </form>
    <form v-if="editing" class="toolbar" @submit.prevent="saveScore">
      <label>好友 QQ<input v-model="score.id" required /></label>
      <label>好感度<input v-model.number="score.score" type="number" min="-100" max="100" required /></label>
      <t-button type="submit" :loading="savingScore">保存分数</t-button>
      <t-button variant="text" @click="editing = false">取消</t-button>
    </form>
    <DataTable :loading="loading" :error="error" :empty="exact ? '没有找到该好友' : '暂无匹配好友'" :rows="filtered" :columns="[{ key: 'ID', label: '好友 QQ' }, { key: 'Score', label: '好感度' }, { key: 'proactive_status', label: '主动私聊状态' }, { key: 'unanswered_proactive_count', label: '连续未回复' }, { key: 'next_proactive_after', label: '下次最早评估' }]">
      <template #proactive_status="{ row }">
        <span class="pill" :class="row.Score < 0 ? 'bad' : row.Score < 60 || row.proactive_suspended || row.proactive_optout ? 'warn' : 'good'">{{ status(row) }}</span>
      </template>
      <template #actions="{ row }"><t-button size="small" variant="text" @click="edit(row)">调整分数</t-button>
        <t-button size="small" variant="text" @click="action('/api/admin/relations', { id: row.ID, media_optout: !row.media_optout })">{{ row.media_optout ? '开图' : '禁图' }}</t-button>
        <t-button size="small" variant="text" @click="action('/api/admin/relations', { id: row.ID, proactive_optout: !row.proactive_optout })">{{ row.proactive_optout ? '开主动' : '禁主动' }}</t-button>
        <t-button v-if="row.proactive_suspended" size="small" variant="text" @click="action('/api/admin/dm/reset', { id: row.ID })">重置挂起</t-button>
        <t-button size="small" variant="outline" @click="trigger(row.ID)">立即测试主动私聊</t-button></template>
    </DataTable>
  </section>
  <details class="card">
    <summary>主动私聊节奏设置</summary>
    <p v-if="configError" class="error">{{ configError }} <button class="link" @click="loadConfig">重试</button></p>
    <form v-if="config" @submit.prevent="save"><label class="check"><input v-model="config.enabled" type="checkbox" />启用主动私聊</label><div class="form-grid"><label v-for="[key, label, min, max] in fields" :key="key">{{ label }}<input v-model.number="config[key]" type="number" :min="min" :max="max" required /></label></div><p class="muted">支持跨零点作息，例如 22 → 2；开始与结束相同表示全天。还需部署开关 LUNARVOW_QQ_PROACTIVE_DM 开启。</p><t-button type="submit" :loading="busy">保存并生效</t-button></form>
  </details>
  <section class="card"><h2>最近触发结果</h2><p class="muted">手动测试跳过作息窗、个人冷却和概率采样；保留好感度、禁主动、挂起、每日上限与两分钟全局间隔。聊天模型仍可保持沉默。</p><DataTable :error="triggers.error" :loading="triggers.loading" :rows="(triggers.data || []).filter(r => r.kind === 'dm')" :columns="[{ key: 'id', label: '编号' }, { key: 'state', label: '状态' }, { key: 'result', label: '实际结果' }]" /></section>
</template>
