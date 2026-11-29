<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref, nextTick } from 'vue'
import * as echarts from 'echarts/core'
import { BarChart } from 'echarts/charts'
import { GridComponent, TooltipComponent, LegendComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import { api } from '../api'
import DataTable from '../components/DataTable.vue'
echarts.use([BarChart, GridComponent, TooltipComponent, LegendComponent, CanvasRenderer])
const rows = ref<any[]>([]), error = ref(''), element = ref<HTMLElement>(), total = ref(0); let chart: echarts.ECharts | undefined; let observer: ResizeObserver | undefined
onMounted(async () => { try { rows.value = await api('/api/admin/usage'); total.value = rows.value.reduce((n, r) => n + Number(r.total_tokens), 0); await nextTick(); if (!element.value) return; chart = echarts.init(element.value); const days = [...new Set(rows.value.map(r => String(r.day).slice(0, 10)))].sort(); chart.setOption({ color: ['#3b6fd4', '#9fb9e9'], tooltip: { trigger: 'axis' }, legend: { data: ['输入 Token', '输出 Token'] }, grid: { left: 65, right: 20, bottom: 35 }, xAxis: { type: 'category', data: days, axisLine: { lineStyle: { color: '#9a9aa2' } } }, yAxis: { type: 'value', splitLine: { lineStyle: { color: '#e3e3e6', type: 'dashed' } } }, series: ['input_tokens', 'output_tokens'].map((key, i) => ({ name: i ? '输出 Token' : '输入 Token', type: 'bar', stack: 'total', barMaxWidth: 32, data: days.map(day => rows.value.filter(r => String(r.day).startsWith(day)).reduce((n, r) => n + Number(r[key]), 0)) })) }); observer = new ResizeObserver(() => chart?.resize()); observer.observe(element.value) } catch (e: any) { error.value = e.message } })
onBeforeUnmount(() => { observer?.disconnect(); chart?.dispose() })
</script>
<template><div class="page-heading"><div><h1>用量统计</h1><p>最近 30 天 · 北京时间 · 累计 {{ total.toLocaleString() }} Token</p></div></div><p class="error">{{ error }}</p><section class="card"><h2>每日模型用量</h2><div ref="element" class="chart"></div></section><section class="card"><DataTable :rows="rows" :columns="[{ key: 'day', label: '日期' }, { key: 'role', label: '角色' }, { key: 'model', label: '模型' }, { key: 'calls', label: '调用' }, { key: 'errors', label: '错误' }, { key: 'total_tokens', label: '总 Token' }, { key: 'duration_ms', label: '平均耗时 ms' }]" /></section></template>
