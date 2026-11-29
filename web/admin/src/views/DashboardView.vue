<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { Activity, Database, MessageCircle, Sparkles, RefreshCw } from 'lucide-vue-next'
import { api } from '../api'
import DataTable from '../components/DataTable.vue'
const status = ref<any>({}), calls = ref<any[]>([]), recent = ref<any[]>([]), error = ref('')
async function load() { error.value = ''; try { status.value = await api('/api/admin/status'); const results = await Promise.allSettled([api('/api/admin/models'), api('/api/admin/triggers')]); if (results[0].status === 'fulfilled') calls.value = results[0].value.calls || []; if (results[1].status === 'fulfilled') recent.value = results[1].value || [] } catch (e: any) { error.value = e.message } }
const labels: Record<string, string> = { ready: '正常', offline: '离线', configured: '已配置', mock: '模拟模式', disabled: '未启用', unavailable: '不可用', online: '在线' }
onMounted(load)
</script>
<template><div class="page-heading"><div><h1>运行概览</h1><p>今天的连接、对话与后台活动。</p></div><t-button variant="outline" @click="load"><RefreshCw :size="14" />刷新</t-button></div><p v-if="error" class="error">{{ error }}</p>
<div class="stats"><div v-for="(item, i) in [{ label: '数据库', state: status.database?.state, icon: Database }, { label: 'QQ 连接', state: status.qq?.state, icon: MessageCircle }, { label: '对话模型', state: status.model?.state, icon: Sparkles }, { label: '近期模型调用', state: String(calls.length), icon: Activity }]" :key="i" class="card stat"><div><span class="muted">{{ item.label }}</span><strong>{{ labels[item.state] || item.state || '—' }}</strong><small class="muted">{{ i === 3 ? '最近 30 条记录' : '当前服务状态' }}</small></div><component :is="item.icon" class="stat-icon" :size="44" /></div></div>
<div class="split"><section class="card"><div class="card-header"><h2>最近模型调用</h2><RouterLink to="/usage">查看用量 →</RouterLink></div><DataTable :rows="calls.slice(0, 8)" :columns="[{ key: 'Role', label: '角色' }, { key: 'Target', label: '模型' }, { key: 'State', label: '状态' }]" /></section><section class="card"><div class="card-header"><h2>后台活动</h2><RouterLink to="/tasks">全部任务 →</RouterLink></div><DataTable :rows="recent.slice(0, 6)" :columns="[{ key: 'kind', label: '任务' }, { key: 'state', label: '状态' }, { key: 'result', label: '结果' }]" /><div class="notice" style="margin-top:20px">普通聊天直达对话；群聊巡检、主动私聊与记忆整理各按自己的节奏运行。</div></section></div></template>
