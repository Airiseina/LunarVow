import { afterEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { setCSRF } from './api'
import GatewayView from './views/GatewayView.vue'
import LifeFeedView from './views/LifeFeedView.vue'
import { pages } from './router'

vi.mock('tdesign-vue-next', () => ({ Alert: {}, Popconfirm: {}, MessagePlugin: { success: vi.fn(), error: vi.fn() } }))
vi.mock('vue', async importOriginal => ({ ...await importOriginal<typeof import('vue')>(), onMounted: vi.fn(), onBeforeUnmount: vi.fn(), useSSRContext: () => ({ modules: new Set() }) }))
vi.mock('vue-router', () => ({ createWebHashHistory: vi.fn(), createRouter: (options: any) => options }))
afterEach(() => { vi.unstubAllGlobals(); setCSRF('') })

const platform = {
  id: 'registry', protocol: 'channel.v1', advertised_capabilities: ['custom.read'],
  granted_capabilities: ['custom.write'], settings: { browse_options: { keep: 1 } },
  browse_schema: [{ key: 'forums', type: 'list', default: ['动漫'] }, { key: 'sort', type: 'select', options: ['hot'], default: 'hot' }],
}
function view() { return (GatewayView as any).setup({}, { expose: vi.fn() }) }

describe('多平台网关', () => {
  it('支持预授权，保留未知配置并解析动态列表', () => {
    expect(pages).toContainEqual(['gateway', '多平台网关'])
    const v = view(), d = v.draft(platform)
    expect(d.choices).toEqual(expect.arrayContaining(['im.receive', 'content.browse', 'custom.read', 'custom.write']))
    expect(v.options(d).forums).toEqual(['动漫'])
    d.values.forums = '音乐，动画\n 游戏, '
    expect(v.options(d)).toEqual({ keep: 1, forums: ['音乐', '动画', '游戏'], sort: 'hot' })
    const raw = v.draft({ ...platform, browse_schema: [{ type: 'custom' }] })
    expect(v.options(raw)).toEqual({ keep: 1 })
    raw.json = '[]'
    expect(() => v.options(raw)).toThrow('JSON 对象')
  })
  it('渲染 Sera 和独立数字输入框，空表单可直接保存', async () => {
    const component = GatewayView as any
    const app = createSSRApp({ ...component, setup(props: any, ctx: any) {
      const v = component.setup(props, ctx)
      const row = v.draft({ ...platform, protocol: 'bilicat.v1', enabled: true, effective_capabilities: ['browse_feed'], browse_schema: [] })
      v.rows.value = [row]
      v.manage(row)
      return v
    } })
    const slot = { setup(_: any, { slots }: any) { return () => h('div', slots.default?.()) } }
    for (const name of ['t-drawer', 't-button', 't-switch', 't-tag', 't-dialog']) app.component(name, slot)
    const html = await renderToString(app)
    expect(html).toContain('Sera · bilicat.v1')
    expect(html).toContain('/bilicat/v1/ws')
    expect(html).toContain('高级巡航参数')
    expect(html.match(/type="number"/g)).toHaveLength(6)
    expect(html).not.toMatch(/<label\b[^>]*>[^]*?type="number"/)
  })
  it('提交改名和数值，按服务端结果回填配置且保留待授权项', async () => {
    const v = view(), d = v.draft({ ...platform, browse_schema: [] })
    const saved = { ...platform, display_name: '新账号', browse_schema: [],
      settings: { dm_reply_max_chars: 600, browse_options: { limit: 3 } } }
    const fetch = vi.fn(async (_url: string, _init: RequestInit) => Response.json(saved))
    vi.stubGlobal('fetch', fetch)
    d.name = ' 新账号 '
    d.settings.dm_reply_max_chars = 600
    d.settings.browse_runs_per_day = 8
    d.json = ''
    d.grants.push('im.receive')
    await v.save(d)
    const [url, init] = fetch.mock.calls[0]
    expect(url).toBe('/api/admin/gateway/platforms/registry/settings')
    expect(init.method).toBe('PUT')
    expect(JSON.parse(String(init.body))).toMatchObject({ display_name: ' 新账号 ', dm_reply_max_chars: 600, browse_runs_per_day: 8, browse_options: {} })
    expect(d.name).toBe('新账号')
    expect(d.settings).toEqual(saved.settings)
    expect(d.values).toEqual({ limit: 3 })
    expect(JSON.parse(d.json)).toEqual(d.values)
    expect(d.grants).toContain('im.receive')
  })
  it('授权后刷新生效能力并轮换凭据', async () => {
    const v = view(), d = v.draft(platform)
    const fresh = { ...platform, enabled: true, granted_capabilities: ['custom.read'], effective_capabilities: ['custom.read'] }
    const fetch = vi.fn(async (path: string, _init: RequestInit) => Response.json(
      path.endsWith('/token') ? { token: 'new-token' } : { platforms: [fresh] }))
    vi.stubGlobal('fetch', fetch)
    d.grants = ['custom.read']
    d.enabled = true
    await v.saveGrants(d)
    expect(JSON.parse(String(fetch.mock.calls[0][1].body))).toEqual({ granted_capabilities: ['custom.read'], enabled: true })
    expect(d.p.effective_capabilities).toEqual(['custom.read'])
    await v.rotate(d)
    expect(v.token.value).toBe('new-token')
    expect(d.p.token).toBeUndefined()
  })
  it('设置接入协议与一次性凭据的路径', async () => {
    const v = view()
    v.selectPlatform('custom')
    expect(v.registration.value.protocol).toBe('channel.v1')
    vi.stubGlobal('fetch', vi.fn(async () => Response.json({ platform, token: 'example' })))
    await v.create()
    expect(v.endpoint.value).toBe('/gateway/v1/ws')
    expect(v.rows.value[0].p.token).toBeUndefined()
    v.showToken('example', 'bilicat.v1')
    expect(v.endpoint.value).toBe('/bilicat/v1/ws')
  })
  it('复位使用注册 ID、熔断版本和 CSRF 凭据', async () => {
    setCSRF('csrf')
    const fetch = vi.fn(async (_path: string, _init: RequestInit) => Response.json({ platforms: [platform] }))
    vi.stubGlobal('fetch', fetch)
    const v = view()
    await v.reset(v.draft(platform), { bucket: 'auth', state: 'open', revision: 0 })
    const [path, init] = fetch.mock.calls[0]
    expect(path).toBe('/api/admin/gateway/platforms/registry/circuit/reset')
    expect(new Headers(init.headers).get('X-CSRF-Token')).toBe('csrf')
    expect(JSON.parse(String(init.body))).toEqual({ bucket: 'auth', expected_revision: 0 })
  })
  it('按来源筛选见闻并显示平台和账号', () => {
    const v = (LifeFeedView as any).setup({}, { expose: vi.fn() })
    const feed = { origin: 'gateway', meta: { platform: 'tieba', account_id: '42' } }
    v.feeds.value = [feed, { origin: 'surf' }, { origin: 'plugin' }]
    v.origin.value = 'gateway'
    expect(v.filteredFeeds.value).toEqual([feed])
    expect(v.originLabel(feed)).toBe('多平台网关 · tieba · 42')
  })
})
