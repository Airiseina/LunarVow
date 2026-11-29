<script setup lang="ts">
defineProps<{ rows: any[]; columns: { key: string; label: string }[] }>()
function cell(value: any) { if (value === null || value === undefined || value === '') return '—'; if (typeof value === 'boolean') return value ? '是' : '否'; if (typeof value === 'object') return JSON.stringify(value); return String(value) }
</script>
<template><div class="table-scroll"><table><thead><tr><th v-for="c in columns" :key="c.key">{{ c.label }}</th><th v-if="$slots.actions">操作</th></tr></thead><tbody><tr v-for="(row, i) in rows" :key="row.id ?? row.ID ?? i"><td v-for="c in columns" :key="c.key"><slot :name="c.key" :row="row"><span :title="cell(row[c.key])" class="cell-text">{{ cell(row[c.key]) }}</span></slot></td><td v-if="$slots.actions"><div class="row-actions"><slot name="actions" :row="row" /></div></td></tr><tr v-if="!rows.length"><td :colspan="columns.length + 1" class="empty">暂时没有记录</td></tr></tbody></table></div></template>
