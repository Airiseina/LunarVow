import { afterEach, expect, it, vi } from 'vitest'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import ProfileView from './views/ProfileView.vue'
import { defaultProfileForm, profileActions, profileParams } from './profileForm'
import { MessagePlugin } from 'tdesign-vue-next'
vi.mock('tdesign-vue-next',()=>({MessagePlugin:{success:vi.fn(),error:vi.fn()}}))
vi.mock('vue',async original=>({...await original<typeof import('vue')>(),onMounted:vi.fn(),onBeforeUnmount:vi.fn(),useSSRContext:()=>({modules:new Set()})}))
afterEach(()=>{vi.clearAllTimers();vi.useRealTimers();vi.unstubAllGlobals()})
it('频率表单拒绝空值和非有限数字，并支持放宽后的范围',async()=>{
  const fetch=vi.fn();vi.stubGlobal('fetch',fetch)
  const page=(ProfileView as any).setup({},{expose:vi.fn()})
  const valid=Object.fromEntries(page.limits.map(([key,,min]:any[])=>[key,min]))
  Object.assign(valid,{active_end_hour:24,post_daily_limit:10,like_daily_limit:50,comment_daily_limit:20,delay_max_minutes:120})
  page.config.value={...valid}
  expect(page.validateSettings()).toBe(true)
  for(const bad of ['',NaN,Infinity]){
    page.config.value={...valid,avatar_hours:bad}
    expect(await page.save()).toBe(false)
    expect(MessagePlugin.error).toHaveBeenLastCalledWith(expect.stringContaining('头像间隔'))
  }
  page.config.value={...valid,delay_min_minutes:10,delay_max_minutes:5}
  expect(page.validateSettings()).toBe(false)
  page.config.value={...valid,active_end_hour:0}
  expect(page.validateSettings()).toBe(false)
  expect(fetch).not.toHaveBeenCalled()
})
async function render(action='send_qzone_msg',enabled=false){
  const original=(ProfileView as any).setup
  const app=createSSRApp({...ProfileView,setup(p:any,ctx:any){const page=original(p,ctx);page.loaded.value=true;page.testAction.value=action;const key=profileActions.find(a=>a[0]===action)![2];page.saved.value={[key]:enabled};page.config.value={...page.saved.value};page.assets.value=[{id:7,origin:'chat'},{id:8,origin:'surf'},{id:9,origin:'admin'}];page.breakers.value=[{module:'profile',state:'closed',consecutive_failures:0},{module:'qzone',state:'open',consecutive_failures:2}];return page}})
  const slot={setup(_:any,{slots}:any){return()=>h('div',Object.values(slots).flatMap((fn:any)=>fn?.()||[]))}}
  for(const name of ['t-button','t-tag','t-switch','t-alert'])app.component(name,slot)
  return renderToString(app)
}
it('功能分组与熔断状态清晰可见，测试提示先保存，JSON只在高级折叠区',async()=>{
  const html=await render()
  for(const text of ['资料与头像','QQ 空间','已熔断暂停','运行正常','请先开启并保存','先开启并保存','立即执行测试','仅自己可见（联调推荐）','高级：预览/微调请求参数 JSON'])expect(html).toContain(text)
  expect(html).not.toContain('type="checkbox"')
  expect(html).toMatch(/<details class="advanced"[^>]*>/)
  expect(html).not.toMatch(/<details class="advanced"[^>]*\bopen\b/)
  const avatar=await render('set_qq_avatar',true)
  expect(avatar).toContain('/api/admin/profile/assets/7/image')
  expect(avatar).toContain('自动挑选')
  for(const origin of ['聊天收录','自主上网','手工上传'])expect(avatar).toContain(origin)
})
it('每种动作由结构化表单组装原生参数，无需手写JSON',()=>{
  const f=defaultProfileForm()
  f.content='爵士真好听';f.links='https://example.com/1.gif\nhttps://example.com/2.png'
  expect(profileParams('send_qzone_msg',f)).toEqual({content:'爵士真好听',ugc_right:64,target_uins:[],images:['https://example.com/1.gif','https://example.com/2.png']})
  f.avatar='profile-asset:7';expect(profileParams('set_qq_avatar',f)).toEqual({file:'profile-asset:7'})
  f.longNick='慢慢来';expect(profileParams('set_self_longnick',f)).toEqual({longNick:'慢慢来'})
  f.wording='听歌';expect(profileParams('set_diy_online_status',f)).toEqual({wording:'听歌',face_id:'14',face_type:'1'})
  f.nickname='星奈';expect(profileParams('set_qq_profile',f)).toEqual({nickname:'星奈',sex:0})
  f.spaceName='小角落';expect(profileParams('set_qzone_profile',f)).toEqual({name:'小角落'})
  expect(profileParams('get_qzone_feeds',f)).toEqual({page_num:1,count:10})
  f.uin='12345';f.tid='post';f.comment='好听'
  expect(profileParams('like_qzone',f)).toEqual({target_uin:'12345',tid:'post',abstime:0})
  expect(profileParams('comment_qzone',f)).toEqual({target_uin:'12345',tid:'post',content:'好听',images:['https://example.com/1.gif','https://example.com/2.png']})
  expect(profileParams('set_qq_avatar',defaultProfileForm())).toBeUndefined()
})
it('勾选未保存的功能不能假成功提交测试',async()=>{
  const fetch=vi.fn();vi.stubGlobal('fetch',fetch)
  const page=(ProfileView as any).setup({},{expose:vi.fn()})
  page.testAction.value='set_self_longnick';page.config.value={longnick_enabled:true};page.saved.value={longnick_enabled:false}
  await page.test();expect(fetch).not.toHaveBeenCalled()
})
it('说说正文留空仍提交管理员选中的可见范围与配图',()=>{
  const f=defaultProfileForm()
  f.content='  ';f.images=['base64://fixture'];f.links='https://example.com/a.gif'
  expect(profileParams('send_qzone_msg',f)).toEqual({ugc_right:64,target_uins:[],images:['base64://fixture','https://example.com/a.gif']})
  f.visibility=4
  expect(profileParams('send_qzone_msg',f)?.ugc_right).toBe(4)
})
it('测试立即入队，轮询终态停止，恢复只作用于所选模块',async()=>{
  vi.useFakeTimers()
  const fetch=vi.fn((path:string,_options?:RequestInit)=>Promise.resolve(new Response(JSON.stringify(path==='/api/admin/profile'?{config:{longnick_enabled:true},breakers:[],actions:[{id:42,state:'done'}]}:{action_id:42}))))
  vi.stubGlobal('fetch',fetch)
  const page=(ProfileView as any).setup({},{expose:vi.fn()})
  page.testAction.value='set_self_longnick';page.mode.value='direct';page.saved.value={longnick_enabled:true};page.form.longNick='今天听爵士';await page.test()
  expect(JSON.parse(fetch.mock.calls[0]![1]!.body as string)).toEqual({action:'set_self_longnick',mode:'direct',params:{longNick:'今天听爵士'}})
  await vi.advanceTimersByTimeAsync(2000);expect(page.polling.value).toBe(false)
  await page.reset('qzone')
  expect(fetch.mock.calls.some(([path])=>path==='/api/admin/profile/breakers/qzone/reset')).toBe(true)
  expect(fetch.mock.calls.some(([path])=>path==='/api/admin/profile/breakers/profile/reset')).toBe(false)
})

it('AI 测试不要求手填赞评，已选动态保留真实发布时间',()=>{
 const f=defaultProfileForm()
 for(const action of ['set_qq_profile','set_self_longnick','set_diy_online_status','set_qzone_profile'])expect(profileParams(action,f,'ai')).toEqual({})
 expect(profileParams('like_qzone',f,'ai')).toEqual({target_uin:'',tid:'',abstime:0})
 f.uin='60';f.tid='post';f.abstime=1800000000
 for(const action of ['like_qzone','comment_qzone','qzone_interact'])expect(profileParams(action,f,'ai')).toEqual({target_uin:'60',tid:'post',abstime:1800000000})
})
it('最近动态可一键选择并支持头像来源与清理配置',async()=>{
 const html=await render('set_qq_avatar',true)
 for(const text of ['测试模式','AI 决策并执行','直接按表单执行','最近看到的好友动态','启用头像候选定期清理','立即清理一次','手工上传'])expect(html).toContain(text)
})
