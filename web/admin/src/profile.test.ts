import { afterEach, expect, it, vi } from 'vitest'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import ProfileView from './views/ProfileView.vue'
vi.mock('tdesign-vue-next',()=>({MessagePlugin:{success:vi.fn(),error:vi.fn()}}))
vi.mock('vue',async original=>({...await original<typeof import('vue')>(),onMounted:vi.fn(),useSSRContext:()=>({modules:new Set()})}))
afterEach(()=>vi.unstubAllGlobals())
it('暂停模块清晰显示，头像与空间可分别恢复，测试解释实际队列行为',async()=>{
  const original=(ProfileView as any).setup
  const app=createSSRApp({...ProfileView,setup(p:any,ctx:any){const page=original(p,ctx);page.loaded.value=true;page.breakers.value=[{module:'profile',state:'closed',consecutive_failures:0},{module:'qzone',state:'open',consecutive_failures:2,reason:'napcat_risk'}];return page}})
  app.component('t-button',{setup(_:any,{slots}:any){return()=>h('button',slots.default?.())}})
  const html=await renderToString(app)
  for(const text of ['资料与头像','QQ 空间','已暂停，等待手动恢复','运行正常','每 10 分钟推进一次','一键开启'])expect(html).toContain(text)
})
it('测试只安排动作并保留JSON参数，恢复只针对所选模块',async()=>{
  const fetch=vi.fn((path:string,_options?:RequestInit)=>Promise.resolve(new Response(JSON.stringify(path==='/api/admin/profile'?{config:{},breakers:[],actions:[]}:{action_id:42}))))
  vi.stubGlobal('fetch',fetch)
  const page=(ProfileView as any).setup({},{expose:vi.fn()})
  page.testAction.value='set_self_longnick';page.params.value='{"longNick":"今天听爵士"}';await page.test()
  expect(JSON.parse(fetch.mock.calls[0]![1]!.body as string)).toEqual({action:'set_self_longnick',params:{longNick:'今天听爵士'}})
  await page.reset('qzone')
  expect(fetch.mock.calls.some(([path])=>path==='/api/admin/profile/breakers/qzone/reset')).toBe(true)
  expect(fetch.mock.calls.some(([path])=>path==='/api/admin/profile/breakers/profile/reset')).toBe(false)
})
