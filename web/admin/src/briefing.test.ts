import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, post, setCSRF } from './api'
afterEach(() => { vi.unstubAllGlobals(); setCSRF('') })
describe('热点简报管理入口', () => {
  it('配置、信源测试、目标删除和立即推送都携带 CSRF', async () => {
    const fetch = vi.fn().mockResolvedValue(new Response('{}', { status: 200 })); vi.stubGlobal('fetch', fetch); setCSRF('briefing-csrf')
    await post('/api/admin/briefing/config', { enabled: true, push_time_bj: '21:30', max_items: 10, topics: ['游戏'], fetch_article_body: false })
    await post('/api/admin/briefing/sources/probe', { kind: 'rss', name: '内部源', url: 'http://feeds:8080/rss?topic=game' })
    await api('/api/admin/briefing/recipients/12', { method: 'DELETE' })
    await post('/api/admin/triggers', { kind: 'briefing' })
    for (const [, options] of fetch.mock.calls) { expect(new Headers(options.headers).get('X-CSRF-Token')).toBe('briefing-csrf'); expect(options.credentials).toBe('same-origin') }
    expect(JSON.parse(fetch.mock.calls[1]![1].body).url).toContain('?topic=game')
  })
  it('显示后端返回的配置与任务错误，避免把入队失败当成推送成功', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('{"error":"需先配置管理员 QQ"}', { status: 400 })))
    await expect(post('/api/admin/triggers', { kind: 'briefing' })).rejects.toMatchObject({ status: 400, message: '需先配置管理员 QQ' })
  })
})
