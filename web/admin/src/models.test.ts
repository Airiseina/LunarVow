import { expect, it, vi } from 'vitest'
import ModelsView from './views/ModelsView.vue'
vi.mock('tdesign-vue-next',()=>({MessagePlugin:{success:vi.fn(),error:vi.fn()}}))
vi.mock('vue',async original=>({...await original<typeof import('vue')>(),onMounted:vi.fn(),useSSRContext:()=>({modules:new Set()})}))
it('历史版本可删除并刷新，当前生效版本不能删除',async()=>{
  const fetch=vi.fn((path:string)=>Promise.resolve(new Response(JSON.stringify(path==='/api/admin/models'?{active:{ID:1,Bindings:{}},roles:[],revisions:[]}:path==='/api/admin/providers'?[]:{deleted:true}))))
  vi.stubGlobal('fetch',fetch)
  try {
    const page=(ModelsView as any).setup({},{expose:vi.fn()})
    page.state.value={active:{ID:1}}
    await page.removeRevision({ID:1});expect(fetch).not.toHaveBeenCalled()
    await page.removeRevision({ID:2})
    expect(fetch.mock.calls[0]?.[0]).toBe('/api/admin/models/revisions/2')
    expect((fetch.mock.calls[0] as any)[1].method).toBe('DELETE')
    expect(fetch.mock.calls.some(([path])=>path==='/api/admin/models')).toBe(true)
  } finally { vi.unstubAllGlobals() }
})

it('消息路由可独立配置、跟随摘要、单独测试', async () => {
  const page = (ModelsView as any).setup({}, { expose: vi.fn() })
  expect(page.labels.router).toBe('消息路由')
  page.bindings.router = { provider: 'custom', model: 'fast' }
  const fetch = vi.fn(async (_path: string, _options: RequestInit) => new Response(JSON.stringify({ results: [] })))
  vi.stubGlobal('fetch', fetch)
  try {
    await page.probe('router')
    expect(JSON.parse(String(fetch.mock.calls[0]?.[1].body))).toMatchObject({ role: 'router', bindings: { router: { provider: 'custom', model: 'fast' } } })
    page.bindings.router.provider = 'disabled'
    page.providerChanged('router')
    expect(page.bindings.router.model).toBe('')
  } finally { vi.unstubAllGlobals() }
})
