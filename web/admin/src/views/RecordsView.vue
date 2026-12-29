<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { Play, RefreshCw, Search } from 'lucide-vue-next'
import { api, post } from '../api'
import DataTable from '../components/DataTable.vue'
const route = useRoute(), page = String(route.name), rows = ref<any[]>([]), triggers = ref<any[]>([]), error = ref(''), filter = ref('')
const columns = page === 'tasks' ? [{ key: 'ID', label: '任务' }, { key: 'Goal', label: '目标' }, { key: 'State', label: '状态' }, { key: 'Deadline', label: '截止时间' }, { key: 'Confirmed', label: '送达条数' }] : [{ key: 'created_at', label: '时间' }, { key: 'actor_id', label: '操作者' }, { key: 'operation', label: '操作' }, { key: 'object_kind', label: '对象' }, { key: 'object_key', label: '标识' }, { key: 'reason', label: '详情' }]
const filtered = computed(() => rows.value.filter(row => JSON.stringify(row).toLowerCase().includes(filter.value.toLowerCase())))
async function load() { try { rows.value = await api(`/api/admin/${page}`) || []; if (page === 'tasks') triggers.value = await api('/api/admin/triggers'); error.value = '' } catch (e: any) { error.value = e.message } }
async function action(path: string, input: unknown) { try { await post(path, input); MessagePlugin.success('操作已提交'); await load() } catch (e: any) { MessagePlugin.error(e.message) } }
onMounted(load)
</script>
<template><div class="page-heading"><div><h1>{{ route.meta.title }}</h1><p>{{ page === 'tasks' ? '查看处理结果，也可以立即验证后台能力。' : '每一次管理变更都留有记录。' }}</p></div><t-button variant="outline" @click="load"><RefreshCw :size="14" />刷新</t-button></div><p v-if="error" class="error">{{ error }}</p>
<section v-if="page === 'tasks'" class="card"><h2>立即运行</h2><div class="toolbar"><t-button v-for="kind in ['memory', 'group', 'dm', 'rsi', 'sticker_patrol']" :key="kind" variant="outline" @click="action('/api/admin/triggers', { kind })"><Play :size="14" />{{ ({ memory: '记忆整理', group: '群聊巡检', dm: '主动私聊', rsi: '回复评判', sticker_patrol: '表情巡视' })[kind as 'memory'] }}</t-button></div><small class="muted">手动私聊跳过作息、个人冷却和概率采样；继续遵守好感度、禁主动/挂起、每日上限与两分钟间隔。其他任务保留原有预算。</small><DataTable :rows="triggers" :columns="[{ key: 'id', label: '编号' }, { key: 'kind', label: '类型' }, { key: 'state', label: '状态' }, { key: 'result', label: '结果' }]" /></section>
<section class="card"><div class="toolbar"><Search :size="16" class="muted" /><input v-model="filter" class="grow" aria-label="筛选记录" placeholder="筛选记录" /></div><DataTable :rows="filtered" :columns="columns"><template v-if="page === 'tasks'" #actions="{ row }"><t-button v-if="['queued', 'running'].includes(row.State)" size="small" theme="danger" variant="text" @click="action(`/api/admin/tasks/${row.ID}/cancel`, {})">取消</t-button></template></DataTable></section></template>
