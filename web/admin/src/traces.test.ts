import { describe, expect, it } from 'vitest'
import {
  barSegments, defaultFilter, filterTraces, mergeDelta, mergeHistory, related, timestamp,
  type ErrorCall, type TraceSummary,
} from './traces'

const chat: TraceSummary = {
  trace_id: 'one', root_span_id: 'first', name: 'chat.turn', category: 'chat', status: 'degraded',
  operation: 'chat.reply', role: 'chat', model: 'm1', provider: 'proxy', llm_calls: 1,
  started_at: '2026-12-13T16:00:00Z', duration_ms: 600, slot_wait_ms: 15,
  event_ids: ['msg1', 'msg2'], thread_id: 'th17', error_summary: 'input too long',
  input_tokens: 10, output_tokens: 30, total_tokens: 40, span_count: 3,
}
const other: TraceSummary = {
  ...chat, trace_id: 'two', status: 'ok', started_at: '2026-12-13T16:00:01Z', category: 'search',
  event_ids: null, thread_id: undefined, llm_calls: 0, error_summary: undefined,
}

describe('执行线', () => {
  it('按 ID 替换增量、移除失效记录，丢失批次时要求重新拉取', () => {
    const updated = { ...chat, duration_ms: 950 }
    const next = mergeDelta([chat], { upserts: [other, updated, updated] })!
    expect(next).toEqual([other, updated])
    expect(mergeDelta(next, { removed: ['two', 'expired'] })).toEqual([updated])
    expect(mergeDelta(next, { reset: true })).toBeNull()
    expect(chat.duration_ms).toBe(600)
  })
  it('组合状态、业务、模型调用及关键字过滤', () => {
    const failed = { ...other, status: 'error' as const, trace_id: 'three' }
    const rows = [chat, other, failed]
    expect(filterTraces(rows, { ...defaultFilter(), status: 'failed' })).toEqual([chat, failed])
    expect(filterTraces(rows, { ...defaultFilter(), status: 'ok', category: 'search' })).toEqual([other])
    expect(filterTraces(rows, { ...defaultFilter(), onlyLLM: true })).toEqual([chat])
    for (const q of ['MSG2', 'th17', 'too LONG', 'chat.reply', 'm1', 'one']) {
      expect(filterTraces(rows, { ...defaultFilter(), category: 'chat', q })).toEqual([chat])
    }
    expect(related(chat, other)).toBe(false)
    expect(related(chat, { ...other, event_ids: ['msg2'] })).toBe(true)
    expect(timestamp(chat.started_at)).toContain('00:00:00')
    expect(timestamp('2026-12-31T16:00:00Z', true)).toContain('2027')
  })
  it('以整条执行线为尺度，限制排队与执行段宽度', () => {
    expect(barSegments(120, 300, 600, 30)).toEqual({ left: 20, queue: 5, run: 45 })
    expect(barSegments(0, 0, 0)).toEqual({ left: 0, queue: 0, run: 0 })
    expect(barSegments(80, 100, 100, 50)).toEqual({ left: 80, queue: 20, run: 0 })
    expect(barSegments(0, 100, 100)).toEqual({ left: 0, queue: 0, run: 100 })
  })
  it('根据游标追加历史，避免重叠或过时分页混入新筛选', () => {
    const page = (ids: number[], next: number) => ({ items: ids.map(id => ({ id }) as ErrorCall), next_before_id: next })
    const first = page([10, 9], 9), last = page([9, 5, 2], 0)
    expect(mergeHistory(first, last, 9)).toEqual(page([10, 9, 5, 2], 0))
    expect(mergeHistory(first, last, 10)).toBe(first)
    expect(mergeHistory(first, last, 0)).toBe(last)
  })
})
