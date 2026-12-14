<script setup lang="ts">
import { computed } from 'vue'
import { duration, elapsed, fieldText, statuses, timestamp, type Span, type TraceDetail } from '../traces'

const props = defineProps<{ detail: TraceDetail; span: Span; now: number }>()
defineEmits<{ close: [] }>()
// A logical call owns the prompt sizes and queue wait, each attempt owns its own diagnostics and usage.
const attempts = computed(() => props.detail.spans.filter(s => s.parent_span_id === props.span.span_id && s.name === 'llm.attempt'))
const fields = computed(() => {
  const parent = props.span.name === 'llm.attempt' ? props.detail.spans.find(s => s.span_id === props.span.parent_span_id) : undefined
  return { ...parent?.attributes, ...attempts.value.at(-1)?.attributes, ...props.span.attributes }
})
const diagnostics = computed(() => {
  const a = fields.value
  return Object.entries({
    '操作': a.operation, '供应商 / 模型': [a.provider, a.model].filter(Boolean).join(' / '),
    'HTTP 状态': a['http.status_code'], '错误码': props.span.error_code || a['error.code'],
    '上游错误类型': a['upstream.error_type'], '上游消息': a['upstream.error_message'],
    '结束原因': a.finish_reason, '思考字符': a.reasoning_chars,
    '解析失败原因': a['parse.error_reason'], '调用记录 ID': a.model_call_id,
  }).filter(([, value]) => value != null && value !== '')
})
const metrics = computed(() => {
  const a = fields.value
  const wait = Number(props.span.attributes.slot_wait_ms || 0)
  const total = elapsed(props.span, props.now)
  const tokens = (key: string) => attempts.value.length
    ? attempts.value.reduce((sum, s) => sum + Number(s.attributes[key] || 0), 0) : a[key]
  return Object.entries({
    '总耗时': duration(total), '排队': duration(wait), '执行': duration(Math.max(total - wait, 0)),
    '超时预算': a.timeout_ms != null ? duration(Number(a.timeout_ms)) : undefined, '第几次尝试': a.attempt,
    '输入 Token': tokens('input_tokens'), '输出 Token': tokens('output_tokens'), '总 Token': tokens('total_tokens'),
    '提示字符': a.prompt_chars, '输出字符': a.output_chars, '图片数': a.image_count,
  }).filter(([, value]) => value != null)
})
</script>

<template>
  <t-drawer :visible="true" header="节点详情" size="min(600px, 100vw)" :footer="false" :close-btn="true" @close="$emit('close')">
    <div class="span-info">
      <h2>{{ span.name }} <span class="pill" :class="{ bad: span.status === 'error' }">{{ statuses[span.status] }}</span></h2>
      <p class="muted">{{ timestamp(span.started_at) }} · +{{ duration(span.offset_ms) }} · {{ span.span_id }}</p>
      <section v-if="span.status === 'error'" class="diagnosis">
        <h3>错误诊断</h3>
        <p v-if="span.error_summary">{{ span.error_summary }}</p>
        <dl><template v-for="[label, value] in diagnostics" :key="label"><dt>{{ label }}</dt><dd>{{ value }}</dd></template></dl>
      </section>
      <h3>耗时与用量</h3>
      <p v-if="attempts.length" class="muted">共 {{ attempts.length }} 次尝试，Token 为累计用量，其余响应数据取自最后一次尝试。</p>
      <div class="metrics"><div v-for="[label, value] in metrics" :key="label"><small class="muted">{{ label }}</small><strong>{{ value }}</strong></div></div>
      <h3>脱敏属性</h3>
      <dl><template v-for="(value, key) in span.attributes" :key="key"><dt>{{ key }}</dt><dd>{{ fieldText(value) }}</dd></template></dl>
      <p v-if="!Object.keys(span.attributes).length" class="muted">无附加属性</p>
      <h3>节点事件 · {{ span.events?.length ?? 0 }}</h3>
      <article v-for="(event, i) in span.events" :key="i">
        <strong>{{ event.name }}</strong> <small class="muted">{{ timestamp(event.time) }}</small>
        <pre>{{ fieldText(event.attributes) }}</pre>
      </article>
      <h3>关联日志 · {{ span.logs?.length ?? 0 }}</h3>
      <article v-for="log in span.logs" :key="log.id">
        <small class="muted">{{ log.time }} · {{ log.level }}</small>
        <div>{{ log.message }}</div><pre>{{ fieldText(log.fields) }}</pre>
      </article>
    </div>
  </t-drawer>
</template>

<style scoped>
.span-info { color: var(--text); overflow-wrap: anywhere; font-size: 13px }
h2 { margin-bottom: 4px }
h3 { margin: 22px 0 10px }
.diagnosis { border: 1px solid color-mix(in srgb,var(--danger) 35%,transparent); border-radius: 8px; background: color-mix(in srgb,var(--danger) 7%,transparent); padding: 14px }
.diagnosis h3 { color: var(--danger); margin-top: 0 }
.metrics { display: grid; grid-template-columns: repeat(3,minmax(0,1fr)); gap: 8px }
.metrics div,article { padding: 9px 12px; border-radius: 6px; background: var(--bg) }
article + article { margin-top: 8px }
.metrics strong { display: block; font-size: 14px }
dl { display: grid; grid-template-columns: minmax(0,36%) minmax(0,1fr); margin: 0 }
dt,dd { padding: 7px 0; border-bottom: 1px solid var(--border); white-space: pre-wrap }
dt { color: var(--muted); padding-right: 10px }
dd { margin: 0 }
@media(max-width:760px) { .metrics { grid-template-columns: repeat(2,minmax(0,1fr)) } }
</style>
