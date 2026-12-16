import { afterEach, describe, expect, it, vi } from 'vitest'
import { gatewayAPI, setCSRF } from './api'
import GatewayView from './views/GatewayView.vue'
import LifeFeedView from './views/LifeFeedView.vue'
import { pages } from './router'

vi.mock('tdesign-vue-next', () => ({ MessagePlugin: { success: vi.fn(), error: vi.fn() } }))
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
    const fetch = vi.fn(async (_path: string, _init: RequestInit) => Response.json({}))
    vi.stubGlobal('fetch', fetch)
    await gatewayAPI.reset('registry', { bucket: 'auth', state: 'open', revision: 0 })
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
