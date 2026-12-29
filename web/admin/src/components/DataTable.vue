<script setup lang="ts">
defineProps<{
  rows: any[]
  columns: { key: string; label: string }[]
  loading?: boolean
  error?: string
  empty?: string
  rowKey?: (row: any, index: number) => string | number
}>()

function cell(value: any) {
  if (value === null || value === undefined || value === '') return '—'
  if (typeof value === 'boolean') return value ? '是' : '否'
  if (typeof value === 'object') return JSON.stringify(value)
  return String(value)
}
</script>

<template>
  <div class="table-scroll" :aria-busy="loading" tabindex="0">
    <table>
      <thead>
        <tr><th v-for="c in columns" :key="c.key" scope="col">{{ c.label }}</th><th v-if="$slots.actions" scope="col">操作</th></tr>
      </thead>
      <tbody>
        <tr v-if="loading || error || !rows.length">
          <td :colspan="columns.length + ($slots.actions ? 1 : 0)" class="empty">
            <span v-if="loading" role="status">正在加载…</span>
            <span v-else-if="error" role="alert" class="error">{{ error }}</span>
            <span v-else>{{ empty || '暂时没有记录' }}</span>
          </td>
        </tr>
        <template v-else>
          <tr v-for="(row, i) in rows" :key="rowKey?.(row, i) ?? row.id ?? row.ID ?? i">
            <td v-for="c in columns" :key="c.key">
              <slot :name="c.key" :row="row">
                <details v-if="cell(row[c.key]).length > 26 || cell(row[c.key]).includes('\n')" class="cell-detail">
                  <summary><span>{{ cell(row[c.key]).slice(0, 26) }}…</span><span class="muted">展开</span></summary>
                  <div>{{ cell(row[c.key]) }}</div>
                </details>
                <span v-else class="cell-text">{{ cell(row[c.key]) }}</span>
              </slot>
            </td>
            <td v-if="$slots.actions"><div class="row-actions"><slot name="actions" :row="row" /></div></td>
          </tr>
        </template>
      </tbody>
    </table>
  </div>
</template>
