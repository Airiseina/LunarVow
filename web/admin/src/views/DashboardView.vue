<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { Activity, Database, MessageCircle, Sparkles, RefreshCw } from 'lucide-vue-next'
import { api } from '../api'
import { useResource } from '../useResource'
import DataTable from '../components/DataTable.vue'

const status = useResource(() => api('/api/admin/status'))
const calls = useResource(async () => (await api('/api/admin/models')).calls || [])
const recent = useResource(() => api<any[]>('/api/admin/triggers'))
const metrics = computed(() => [
  { label: '数据库', state: status.data?.database?.state, icon: Database, source: status },
  { label: 'QQ 连接', state: status.data?.qq?.state, icon: MessageCircle, source: status },
  { label: '对话模型', state: status.data?.model?.state, icon: Sparkles, source: status },
  { label: '模型调用样本', state: calls.data ? calls.data.length + ' / 30' : '', icon: Activity, source: calls },
])
const labels: Record<string, string> = { ready: '正常', offline: '离线', configured: '已配置', mock: '模拟模式', disabled: '未启用', unavailable: '不可用', online: '在线' }
function load() { return Promise.all([status.load(), calls.load(), recent.load()]) }
onMounted(load)
</script>
<template>
  <div class="page-heading">
    <div><h1>运行概览</h1><p>服务连接、近期模型调用与后台活动。</p></div>
    <t-button variant="outline" @click="load"><RefreshCw :size="14" />全部刷新</t-button>
  </div>
  <div class="stats">
    <div v-for="item in metrics" :key="item.label" class="card stat">
      <div>
        <span class="muted">{{ item.label }}</span>
        <strong v-if="item.source.loading">读取中…</strong>
        <template v-else-if="item.source.error">
          <p class="error">{{ item.source.error }}</p>
          <button class="link" @click="item.source.load">重试</button>
        </template>
        <template v-else>
          <strong>{{ labels[item.state] || item.state || '—' }}</strong>
          <small class="muted">{{ item.source.updated }} 更新</small>
        </template>
      </div>
      <component :is="item.icon" class="stat-icon" :size="44" />
    </div>
  </div>
  <div class="split">
    <section class="card">
      <div class="card-header"><h2>最近模型调用</h2><RouterLink to="/usage">查看用量 →</RouterLink></div>
      <p class="muted">取最近 30 次调用，展示最新 8 次 <small v-if="calls.updated">· {{ calls.updated }} 更新</small></p>
      <DataTable :rows="calls.data?.slice(0, 8) || []" :loading="calls.loading" :error="calls.error"
        :columns="[{ key: 'Role', label: '角色' }, { key: 'Target', label: '模型' }, { key: 'State', label: '状态' }]">
        <template #Target="{ row }"><span class="cell-text">{{ row.Target?.provider || '—' }} / {{ row.Target?.model || '—' }}</span></template>
      </DataTable>
      <button v-if="calls.error" class="link" @click="calls.load">重新加载调用记录</button>
    </section>
    <section class="card">
      <div class="card-header"><h2>后台活动</h2><RouterLink to="/tasks">全部任务 →</RouterLink></div>
      <p class="muted">最近 6 条触发记录 <small v-if="recent.updated">· {{ recent.updated }} 更新</small></p>
      <DataTable :rows="recent.data?.slice(0, 6) || []" :loading="recent.loading" :error="recent.error"
        :columns="[{ key: 'kind', label: '任务' }, { key: 'state', label: '状态' }, { key: 'result', label: '结果' }]" />
      <button v-if="recent.error" class="link" @click="recent.load">重新加载后台活动</button>
    </section>
  </div>
</template>
