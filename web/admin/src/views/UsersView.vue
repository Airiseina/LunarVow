<script setup lang="ts">
import { onMounted, reactive, ref, computed } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
import DataTable from '../components/DataTable.vue'
const rows = ref<any[]>([]), config = ref<any>(), error = ref(''), busy = ref(false), target = ref(''), triggers = ref<any[]>([])
const score = reactive({ id: '', score: 60 }), editing = ref(false)
const fields = [
 ['active_start_hour', '北京时间开始小时', 0, 23], ['active_end_hour', '北京时间结束小时', 0, 24],
 ['min_idle_hours', '最短静默（小时）', 0, 168], ['cooldown_60_hours', '60–79 分冷却（小时）', 1, 720],
 ['cooldown_80_hours', '80–89 分冷却（小时）', 1, 720], ['cooldown_90_hours', '90–100 分冷却（小时）', 1, 720],
 ['jitter_min_minutes', '随机延迟下限（分钟）', 0, 180], ['jitter_max_minutes', '随机延迟上限（分钟）', 0, 360],
 ['daily_global_limit', '每日主动私聊上限', 1, 50],
] as const
const filtered = computed(() => rows.value.filter(r => !target.value || r.ID.includes(target.value)).map(r => ({ ...r, proactive_status: r.proactive_optout ? '已禁主动' : r.proactive_suspended ? '因连续未回自动挂起' : '正常' })))
async function load() { try { [rows.value, config.value, triggers.value] = await Promise.all([api('/api/admin/users'), api('/api/admin/dm/config'), api('/api/admin/triggers')]); error.value = '' } catch (e: any) { error.value = e.message } }
async function save() { busy.value = true; try { await post('/api/admin/dm/config', config.value); MessagePlugin.success('主动私聊节奏已生效') } catch (e: any) { MessagePlugin.error(e.message) } finally { busy.value = false } }
async function action(path: string, input: unknown) { try { await post(path, input); await load() } catch (e: any) { MessagePlugin.error(e.message) } }
async function trigger(id: string) { await action('/api/admin/triggers', { kind: 'dm', target: id }); MessagePlugin.info('评估已排队，实际触发或跳过原因请刷新查看下方记录') }
function edit(row?: any) { Object.assign(score, { id: row?.ID || '', score: row?.Score ?? 60 }); editing.value = true }
onMounted(load)
</script>
<template>
<div class="page-heading"><div><h1>好友关系</h1><p>像朋友一样自然问候，也尊重对方暂时没有回复的节奏。</p></div><t-button variant="outline" @click="load">刷新</t-button></div>
<p v-if="error" class="error">{{ error }}</p>
<section v-if="config" class="card"><h2>主动私聊节奏与护栏配置</h2><form @submit.prevent="save"><label class="check"><input v-model="config.enabled" type="checkbox" />启用主动私聊</label><div class="form-grid"><label v-for="[key, label, min, max] in fields" :key="key">{{ label }}<input v-model.number="config[key]" type="number" :min="min" :max="max" required /></label></div><p class="muted">支持跨零点作息，例如 22 → 2；开始与结束相同表示全天。还需部署开关 LUNARVOW_QQ_PROACTIVE_DM 开启。</p><t-button type="submit" :loading="busy">保存并生效</t-button></form></section>
<section v-if="editing" class="card"><form @submit.prevent="action('/api/admin/relations', { kind: 'friend', ...score }); editing = false"><div class="toolbar"><label>好友 QQ<input v-model="score.id" required /></label><label>好感度<input v-model.number="score.score" type="number" min="-100" max="100" required /></label><t-button type="submit">保存分数</t-button></div></form></section>
<section class="card"><div class="toolbar"><input v-model="target" placeholder="筛选好友 QQ" /><t-button variant="outline" @click="edit()">直接设分</t-button></div><DataTable :rows="filtered" :columns="[{ key: 'ID', label: '好友 QQ' }, { key: 'Score', label: '好感度' }, { key: 'proactive_status', label: '主动私聊状态' }, { key: 'unanswered_proactive_count', label: '连续未回复' }, { key: 'next_proactive_after', label: '下次最早评估' }]"><template #actions="{ row }"><t-button size="small" variant="text" @click="edit(row)">调整分数</t-button><t-button size="small" variant="text" @click="action('/api/admin/relations', { id: row.ID, media_optout: !row.media_optout })">{{ row.media_optout ? '开图' : '禁图' }}</t-button><t-button size="small" variant="text" @click="action('/api/admin/relations', { id: row.ID, proactive_optout: !row.proactive_optout })">{{ row.proactive_optout ? '开主动' : '禁主动' }}</t-button><t-button v-if="row.proactive_suspended" size="small" variant="text" @click="action('/api/admin/dm/reset', { id: row.ID })">重置挂起</t-button><t-button size="small" variant="outline" @click="trigger(row.ID)">立即测试主动私聊</t-button></template></DataTable></section>
<section class="card"><h2>最近触发结果</h2><p class="muted">手动测试跳过作息窗、个人冷却和概率采样；保留好感度、禁主动、挂起、每日上限与两分钟全局间隔。聊天模型仍可保持沉默。</p><DataTable :rows="triggers.filter(r => r.kind === 'dm')" :columns="[{ key: 'id', label: '编号' }, { key: 'state', label: '状态' }, { key: 'result', label: '实际结果' }]" /></section>
</template>
