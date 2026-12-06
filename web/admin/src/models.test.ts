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
