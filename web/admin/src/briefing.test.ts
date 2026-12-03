import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, post, setCSRF } from './api'
import BriefingView from './views/BriefingView.vue'
import StickersView from './views/StickersView.vue'
vi.mock('tdesign-vue-next', () => ({ MessagePlugin: { success: vi.fn(), error: vi.fn() } }))
vi.mock('vue', async importOriginal => ({ ...await importOriginal<typeof import('vue')>(), onMounted: vi.fn(), onBeforeUnmount: vi.fn(), useSSRContext: () => ({ modules: new Set() }) }))

// Exercise the view's real handlers without starting its refresh timer.
function view() { return (BriefingView as any).setup({}, { expose: vi.fn() }) }
afterEach(() => { vi.unstubAllGlobals(); setCSRF('') })
describe('热点简报管理入口', () => {
  it('保存模式时同步 enabled，并兼容本地分板块和旧云端归档', async () => {
    const fetch = vi.fn().mockResolvedValue(new Response('{}', { status: 200 })); vi.stubGlobal('fetch', fetch)
    const page = view(); page.config.mode = 'cloud_fallback'; await page.save()
    expect(JSON.parse(fetch.mock.calls[0]![1].body)).toMatchObject({ mode: 'cloud_fallback', enabled: true })
    page.config.mode = 'off'; await page.save()
    expect(JSON.parse(fetch.mock.calls[1]![1].body)).toMatchObject({ mode: 'off', enabled: false })
    expect(page.archiveItems({ summary_json: { sections: [{ name: '要闻', items: [{ title: '新闻', lead: '导语', detail: '详情', urls: ['https://example.org/1', 'https://example.org/2'] }] }] } })[0]).toMatchObject({ topic: '要闻', lead: '导语', detail: '详情', urls: ['https://example.org/1', 'https://example.org/2'] })
    expect(page.archiveItems({ summary_json: { items: [{ topic: '科技', summary: '旧摘要', url: 'https://example.org' }] } })[0].summary).toBe('旧摘要')
  })
  it('表情每日与单条消息限额通过现有配置接口热调', async () => {
    const fetch = vi.fn().mockResolvedValue(new Response('{}', { status: 200 })); vi.stubGlobal('fetch', fetch); setCSRF('sticker-csrf')
    const page = (StickersView as any).setup({}, { expose: vi.fn() })
    page.state.value.config.daily_auto_limit = 30; page.state.value.config.max_per_message = 2; await page.setConfig()
    expect(fetch.mock.calls[0]![0]).toBe('/api/admin/stickers/config')
    expect(JSON.parse(fetch.mock.calls[0]![1].body)).toMatchObject({ daily_auto_limit: 30, max_per_message: 2 })
    expect(new Headers(fetch.mock.calls[0]![1].headers).get('X-CSRF-Token')).toBe('sticker-csrf')
  })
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
  it('页面删除信源和目标时不发送 body，并保留 CSRF', async () => {
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(new Response('{}', { status: 200 })))
    vi.stubGlobal('fetch', fetch); setCSRF('delete-csrf')
    const page = view()
    await page.action('/api/admin/briefing/sources/3', {}, 'DELETE')
    await page.action('/api/admin/briefing/recipients/12', {}, 'DELETE')
    const deletes = fetch.mock.calls.filter(([, options]) => options.method === 'DELETE')
    expect(deletes).toHaveLength(2)
    for (const [, options] of deletes) {
      expect(options).not.toHaveProperty('body')
      expect(new Headers(options.headers).get('X-CSRF-Token')).toBe('delete-csrf')
      expect(new Headers(options.headers).has('Content-Type')).toBe(false)
    }
  })
  it('添加目标成功后清空号码，失败时保留输入', async () => {
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(new Response('{}', { status: 200 })))
    vi.stubGlobal('fetch', fetch)
    const page = view(); page.recipient.target_id = '20002'
    await page.saveRecipient()
    expect(page.recipient.target_id).toBe('')
    expect(JSON.parse(fetch.mock.calls[0]![1].body).target_id).toBe('20002')
    page.recipient.target_id = '20003'
    fetch.mockImplementation(() => Promise.resolve(new Response('{"error":"保存失败"}', { status: 503 })))
    await page.saveRecipient()
    expect(page.recipient.target_id).toBe('20003')
  })
})
