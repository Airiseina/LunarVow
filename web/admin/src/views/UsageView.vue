<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref, computed, watch } from 'vue'
import * as echarts from 'echarts/core'
import { BarChart } from 'echarts/charts'
import { GridComponent, TooltipComponent, LegendComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import { api } from '../api'
import { dark } from '../theme'
import { useResource } from '../useResource'
import DataTable from '../components/DataTable.vue'
echarts.use([BarChart, GridComponent, TooltipComponent, LegendComponent, CanvasRenderer])
const usage = useResource(() => api<any[]>('/api/admin/usage'))
const rows = computed(() => usage.data || [])
const total = computed(() => rows.value.reduce((n, r) => n + Number(r.total_tokens), 0))
const element = ref<HTMLElement>()
let chart: echarts.ECharts | undefined
let observer: ResizeObserver | undefined

function renderChart() {
  if (!element.value || !rows.value.length) return
  if (!chart) {
    chart = echarts.init(element.value)
    observer = new ResizeObserver(() => chart?.resize())
    observer.observe(element.value)
  }
  const styles = getComputedStyle(document.documentElement)
  const color = (name: string) => styles.getPropertyValue('--' + name).trim()
  const days = [...new Set(rows.value.map(r => String(r.day).slice(0, 10)))].sort()
  const axisLabel = { color: color('muted') }
  chart.setOption({
    color: [color('primary'), color('success')],
    tooltip: { trigger: 'axis', confine: true, backgroundColor: color('card'), borderColor: color('border'), textStyle: { color: color('text') } },
    legend: { data: ['输入 Token', '输出 Token'], textStyle: { color: color('text') } },
    grid: { left: 8, right: 12, bottom: 12, containLabel: true },
    xAxis: { type: 'category', data: days, axisLabel, axisLine: { lineStyle: { color: color('border') } } },
    yAxis: { type: 'value', axisLabel, splitLine: { lineStyle: { color: color('border'), type: 'dashed' } } },
    series: ['input_tokens', 'output_tokens'].map((key, i) => ({
      name: i ? '输出 Token' : '输入 Token', type: 'bar', stack: 'total', barMaxWidth: 32,
      data: days.map(day => rows.value.filter(r => String(r.day).startsWith(day)).reduce((n, r) => n + Number(r[key]), 0)),
    })),
  })
}
onMounted(usage.load)
watch([element, dark], renderChart, { flush: 'post' })
onBeforeUnmount(() => { observer?.disconnect(); chart?.dispose() })
</script>

<template>
  <div class="page-heading">
    <div><h1>用量统计</h1><p>最近 30 天 · 北京时间 · 累计 {{ total.toLocaleString() }} Token</p></div>
  </div>
  <section class="card">
    <h2>每日模型用量</h2>
    <p v-if="usage.loading" role="status">正在加载用量…</p>
    <p v-else-if="usage.error" class="error">{{ usage.error }} <button class="link" @click="usage.load">重试</button></p>
    <div v-else-if="rows.length" ref="element" class="chart" role="img" aria-label="每日输入与输出 Token 堆叠柱状图"></div>
    <p v-else class="empty">最近 30 天暂无模型调用记录</p>
  </section>
  <section v-if="rows.length" class="card"><DataTable :rows="rows" :columns="[{ key: 'day', label: '日期' }, { key: 'role', label: '角色' }, { key: 'model', label: '模型' }, { key: 'calls', label: '调用' }, { key: 'errors', label: '错误' }, { key: 'total_tokens', label: '总 Token' }, { key: 'duration_ms', label: '平均耗时 ms' }]" /></section></template>
