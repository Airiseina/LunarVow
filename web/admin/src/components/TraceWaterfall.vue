<script setup lang="ts">
import { computed } from 'vue'
import { barSegments, duration, elapsed, statuses, timestamp, type Span, type TraceDetail } from '../traces'

const props = defineProps<{ detail: TraceDetail; now: number; selected: string }>()
defineEmits<{ jump: [id: string]; inspect: [id: string] }>()
const total = computed(() => elapsed(props.detail, props.now))
const scale = computed(() => Math.max(1, total.value, ...props.detail.spans.map(s => s.offset_ms + elapsed(s, props.now))))
const stages = computed(() => [...props.detail.related_traces, props.detail].sort((a, b) => Date.parse(a.started_at) - Date.parse(b.started_at)))
const ids = computed(() => ({
  trace_id: props.detail.trace_id, event_ids: props.detail.event_ids?.join(' · '),
  turn_id: props.detail.turn_id, thread_id: props.detail.thread_id, action_id: props.detail.action_id,
}))
function kind(span: Span) {
  if (span.name === 'llm.call') return 'LLM'
  if (span.name === 'llm.attempt') return Number(span.attributes.attempt) > 1 ? '重试' : '尝试'
  if (span.name.startsWith('retrieval.') || span.name === 'memory.recall') return '检索'
  if (span.name.includes('search')) return '搜索'
  return '阶段'
}
const lines = computed(() => props.detail.spans.map(span => {
  const a = span.attributes
  const ms = elapsed(span, props.now)
  const wait = span.name === 'llm.call' ? Number(a.slot_wait_ms || 0) : 0
  const label = span.name === 'llm.attempt' ? '#' + a.attempt + ' ' + (a.model || span.name) : String(a.operation || span.name)
  return { span, label, ms, wait, ...barSegments(span.offset_ms, ms, scale.value, wait) }
}))
</script>

<template>
  <section class="card waterfall">
    <div class="meta">
      <div class="heading"><h2>{{ detail.name }}</h2>
        <span class="pill" :class="{ good: detail.status === 'ok', bad: detail.status === 'error' || detail.status === 'degraded' }">{{ statuses[detail.status] }}</span>
        <time class="muted">{{ timestamp(detail.started_at) }}</time>
      </div>
      <div class="summary">
        <span>总耗时<strong>{{ duration(total) }}</strong></span>
        <span>模型调用<strong>{{ detail.llm_calls }} 次</strong></span>
        <span>总 Token<strong>{{ detail.total_tokens.toLocaleString() }}</strong></span>
        <span>排队时间<strong>{{ duration(detail.slot_wait_ms) }}</strong></span>
      </div>
      <dl>
        <template v-for="(value, key) in ids" :key="key"><template v-if="value"><dt>{{ key }}</dt><dd>{{ value }}</dd></template></template>
      </dl>
      <div v-if="detail.related_traces.length" class="stages">
        <span class="muted">关联阶段</span>
        <button v-for="stage in stages" :key="stage.trace_id" :title="timestamp(stage.started_at) + ' · ' + stage.trace_id"
          :aria-current="stage.trace_id === detail.trace_id" :class="[stage.status, { current: stage.trace_id === detail.trace_id }]"
          @click="stage.trace_id !== detail.trace_id && $emit('jump', stage.trace_id)">
          {{ stage.name }}
        </button>
      </div>
    </div>
    <div class="heading legend">
      <strong>执行时间轴 · {{ detail.span_count }}</strong>
      <small v-if="detail.dropped_spans" class="muted">另有 {{ detail.dropped_spans }} 个节点未保留</small>
      <small><i class="queue" />排队<i class="run" />执行<i class="fault" />失败</small>
    </div>
    <div class="axis line muted">
      <span>节点</span>
      <span class="ticks"><span>0</span><span>{{ duration(scale / 2) }}</span><span>{{ duration(scale) }}</span></span>
      <span class="tail">耗时 / Token</span>
    </div>
    <button v-for="row in lines" :key="row.span.span_id"
      class="line node" :class="[row.span.status,{ highlighted: row.span.span_id === selected }]"
      :title="row.span.name + ' · ' + statuses[row.span.status] + ' · 排队 ' + duration(row.wait) + ' · 执行 ' + duration(Math.max(0, row.ms-row.wait))"
      @click="$emit('inspect', row.span.span_id)">
      <span class="tree" :style="{ paddingLeft: Math.min(row.span.depth, 5) * 10 + 'px' }">
        <i v-if="row.span.depth" class="branch" />
        <b>{{ kind(row.span) }}</b>
        <span>{{ row.label }}
          <small v-if="row.span.attributes.model && row.span.name !== 'llm.attempt'" class="muted">{{ row.span.attributes.model }}</small>
          <small v-if="row.span.error_code" class="error">{{ row.span.error_code }}</small>
        </span>
      </span>
      <span class="track">
        <i v-if="row.queue" class="queue" :style="{ left: row.left+'%', width: row.queue+'%' }" />
        <i v-if="row.run || !row.queue" class="run" :style="{ left: (row.left + row.queue)+'%', width: row.run+'%' }" />
      </span>
      <span class="tail">{{ duration(row.ms) }}
        <small v-if="row.span.attributes.total_tokens != null" class="muted">{{ row.span.attributes.total_tokens }} tok</small>
      </span>
    </button>
  </section>
</template>

<style scoped>
.waterfall { padding: 0; overflow: hidden; overflow-wrap: anywhere; font-size: 12px; --wait: #bcc3cf; --gap: 18px }
:root[data-theme=dark] .waterfall { --wait: #717784 }
.meta { padding: var(--gap); border-bottom: 1px solid var(--border) }
.heading,.stages { display: flex; flex-wrap: wrap; gap: 6px 10px; align-items: center }
.heading h2 { margin: 0; font-size: 17px }
.heading time,.legend small:last-child { margin-left: auto; color: var(--muted) }
.summary { display: grid; grid-template-columns: repeat(4,minmax(0,1fr)); gap: 8px; color: var(--muted); margin: 15px 0 }
.summary strong { display: block; color: var(--text); font-size: 17px; font-variant-numeric: tabular-nums }
dl { display: grid; grid-template-columns: auto 1fr; gap: 3px 12px; margin: 0; font: 12px/1.5 ui-monospace,Consolas,monospace; user-select: text }
dt { color: var(--muted) }
dd { margin: 0 }
.stages { margin-top: 14px; gap: 6px; max-height: 108px; overflow: auto }
.stages button { border-radius: 14px; background: var(--sidebar); color: var(--text); border: 1px solid var(--border); padding: 3px 9px; font-size: 12px }
.stages button.error,.stages button.degraded { color: var(--danger) }
.stages button.current,.stages button:hover { background: var(--soft); color: var(--primary); border-color: var(--primary) }
.legend { padding: 14px var(--gap) }
.legend strong { font-size: 14px }
.legend i { display: inline-block; margin: 0 5px 0 10px; width: 11px; height: 8px; border-radius: 2px }
.queue { background: var(--wait) }
.run { background: var(--primary) }
.fault,.error .run { background: var(--danger) }
.line { display: grid; grid-template-columns: minmax(0,40%) minmax(0,1fr) 74px; align-items: center; gap: 10px; padding: 0 var(--gap) }
.axis { font-size: 11px; padding-block: 5px; background: var(--sidebar); border-block: 1px solid var(--border) }
.ticks { display: flex; justify-content: space-between; white-space: nowrap; gap: 4px }
.node { background: transparent; border: none; border-bottom: 1px solid var(--border); color: var(--text); text-align: left; width: 100%; min-height: 45px; font-size: 12px }
.node:last-child { border-bottom: none }
.node:hover,.node.highlighted { background: var(--soft) }
.node.error { background: color-mix(in srgb,var(--danger) 9%,transparent) }
.node.error:hover,.node.error.highlighted { background: color-mix(in srgb,var(--danger) 16%,transparent) }
.tree { display: flex; align-items: center; gap: 6px; padding-block: 9px; position: relative }
.tree b { background: var(--soft); color: var(--primary); padding: 1px 5px; border-radius: 4px; font-size: 11px; font-weight: 500; flex: none }
.error .tree b { background: var(--danger); color: var(--card) }
.node small { display: block; font-size: 11px }
.branch { flex: none; margin: -10px -4px 0 -9px; width: 7px; height: 12px; border: solid var(--border); border-width: 0 0 1px 1px; border-bottom-left-radius: 3px }
.track { position: relative; align-self: stretch; background: linear-gradient(to right,var(--border) 1px,transparent 1px) 0 0/25% 100%; border-right: 1px solid var(--border) }
.track i { position: absolute; top: calc(50% - 5px); height: 10px; min-width: 2px; border-radius: 2px }
.tail { text-align: right; font-variant-numeric: tabular-nums }
@media(max-width:760px) {
  .waterfall { --gap: 12px }
  .summary { grid-template-columns: repeat(2,minmax(0,1fr)) }
  .summary strong { font-size: 15px }
  .line { grid-template-columns: minmax(0,1fr) 68px; gap: 0 6px }
  .track, .ticks { grid-area: 2 / 1 / 3 / -1; height: 22px }
  .node { padding-block: 5px }
  .tree { padding-block: 2px }
  .legend small:last-child { margin-left: 0 }
  dl { grid-template-columns: minmax(0,1fr); gap: 0 }
  dd + dt { margin-top: 4px }
}
</style>
