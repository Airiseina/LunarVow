import { afterEach, describe, expect, it, vi } from 'vitest'
import { setCSRF } from './api'
import PluginsView from './views/PluginsView.vue'
import { pages, router } from './router'
vi.mock('tdesign-vue-next', () => ({ MessagePlugin: { success: vi.fn(), error: vi.fn() } }))
vi.mock('vue', async importOriginal => ({ ...await importOriginal<typeof import('vue')>(), onMounted: vi.fn(), onBeforeUnmount: vi.fn(), useSSRContext: () => ({ modules: new Set() }) }))
// Hash history needs a browser; route construction is sufficient for these checks.
vi.mock('vue-router', () => ({ createWebHashHistory: vi.fn(), createRouter: (options: any) => options }))
function view() { return (PluginsView as any).setup({}, { expose: vi.fn() }) }
afterEach(() => { vi.unstubAllGlobals(); setCSRF('') })
describe('插件管理', () => {
  it('统一展示容器与内置插件，仅保留声明的通用页面', async () => {
    vi.stubGlobal('fetch', vi.fn().mockImplementation(() => Promise.resolve(new Response(JSON.stringify({ builtin: [{ ID: 'example' }], external: [{ plugin_id: 'bili-cli', online: true, recent_runs: [] }] })))))
    const p = view(); await p.load()
    expect(p.builtin.value[0].ID).toBe('example'); expect(p.external.value[0].plugin_id).toBe('bili-cli')
    expect(pages).toHaveLength(17)
    expect(pages.find(([id]) => id === 'profile')?.[1]).toBe('形象与空间')
    expect(pages.find(([id]) => id === 'schedules')?.[1]).toBe('定时与日程')
    expect(pages.find(([id]) => id === 'plugins')?.[1]).toBe('插件管理')
    expect((router as any).routes.map((r: any) => r.path)).toEqual(['/', '/login', ...pages.map(([id]) => `/${id}`)])
  })
  it('停用与目标删除携带 CSRF，删除不发送 body', async () => {
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(new Response('{}'))); vi.stubGlobal('fetch', fetch); setCSRF('plugin-csrf')
    const p = view(); await p.action('/api/admin/plugins/daily-report', { operation: 'disable' }); await p.action('/api/admin/plugins/daily-report/recipients/2', {}, 'DELETE')
    const mutations = fetch.mock.calls.filter(([, o]) => o.method)
    expect(JSON.parse(mutations[0]![1].body).operation).toBe('disable')
    for (const [, o] of mutations) expect(new Headers(o.headers).get('X-CSRF-Token')).toBe('plugin-csrf')
    expect(mutations[1]![1]).not.toHaveProperty('body')
  })
  it('按插件查看送达历史，目标保存失败时保留输入', async () => {
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(new Response('{"runs":[{"id":1,"state":"partial"}]}'))); vi.stubGlobal('fetch', fetch)
    const p = view(), plugin = { plugin_id: 'bili-cli', recent_runs: [] }; await p.history(plugin)
    expect(fetch.mock.calls[0]![0]).toBe('/api/admin/plugins/bili-cli/runs'); expect(plugin.recent_runs).toEqual([{ id: 1, state: 'partial' }])
    p.recipient['bili-cli'] = { kind: 'group', target_id: '20001' }
    fetch.mockImplementation(() => Promise.resolve(new Response('{"error":"保存失败"}', { status: 503 }))); await p.addRecipient('bili-cli')
    expect(p.recipient['bili-cli'].target_id).toBe('20001')
  })
})
