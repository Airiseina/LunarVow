import { afterEach, describe, expect, it, vi } from 'vitest'
import SchemaForm from './components/SchemaForm.vue'
import PluginsView from './views/PluginsView.vue'
import MemoriesView from './views/MemoriesView.vue'
import RecordsView from './views/RecordsView.vue'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { MessagePlugin } from 'tdesign-vue-next'
import { setCSRF } from './api'
vi.mock('vue-router', () => ({ useRoute: () => ({ name: 'tasks', meta: { title: '后台任务' } }) }))
vi.mock('tdesign-vue-next', () => ({ MessagePlugin: { success: vi.fn(), error: vi.fn() } }))
vi.mock('vue', async original => ({ ...await original<typeof import('vue')>(), onMounted: vi.fn(), onBeforeUnmount: vi.fn(), useSSRContext: () => ({ modules: new Set() }) }))
afterEach(() => vi.unstubAllGlobals())
async function render(component: any, props = {}, prepare?: (page: any) => void) {
 const original = component.setup
 const app = createSSRApp({ ...component, setup(p: any, ctx: any) { const page = original(p, ctx); prepare?.(page); return page } }, props)
 const slot = { setup(_: any, { slots }: any) { return () => h('div', slots.default?.()) } }
 for (const name of ['t-drawer','t-button','t-tag','t-switch','t-collapse','t-collapse-panel']) app.component(name, slot)
 app.config.warnHandler = () => {}
 return renderToString(app)
}
describe('通用插件动态配置', () => {
 it('推送参数随详情同步，自定义条数、主题与强制重推传入接口', async () => {
  const fetch=vi.fn(async(path:string)=>new Response(JSON.stringify(path.endsWith('/pull-forward')?{run:{id:10,state:'completed'}}:{runs:[]})))
  vi.stubGlobal('fetch',fetch)
  const page=(PluginsView as any).setup({}, {expose:vi.fn()})
  page.detail({plugin_id:'news',mode:'http',enabled:true,granted_capabilities:['pull_read'],config_values:{max_items:7,topics:['动漫','游戏']}})
  expect(page.pullForwardOptions).toEqual({max_items:7,topics:'动漫、游戏',dedup_hours:24})
  page.pullForwardOptions.max_items=16;page.pullForwardOptions.topics='动漫、 游戏, 科技， ';page.pullForwardOptions.dedup_hours=-1
  await page.pullForward()
  expect(JSON.parse((fetch.mock.calls[0] as any)[1].body)).toEqual({max_items:16,topics:['动漫','游戏','科技'],dedup_hours:-1})
  page.pullForwardOptions.topics='';await page.pullForward()
  expect(JSON.parse((fetch.mock.calls[2] as any)[1].body).topics).toEqual([])
  page.detail({plugin_id:'other',config_values:{}})
  expect(page.pullForwardOptions).toEqual({max_items:10,topics:'',dedup_hours:24})
 })
 it('HTTP 插件可由主程序拉取转发，仅需启用与 pull_read，返回后刷新历史', async () => {
  setCSRF('forward-csrf')
  const fetch = vi.fn(async (path: string) => new Response(JSON.stringify(path.endsWith('/pull-forward') ? {run:{id:9,state:'completed'}} : {runs:[{id:9,state:'completed'}]})))
  vi.stubGlobal('fetch', fetch)
  const page=(PluginsView as any).setup({}, {expose:vi.fn()})
  page.selected.value={plugin_id:'news',mode:'http',enabled:false,capabilities:['pull_read','chat_tool'],granted_capabilities:[]}
  expect(page.declaredCaps.value).toEqual(['pull_read','chat_tool']);expect(page.otherCaps.value).not.toContain('chat_tool');expect(page.otherCaps.value).not.toContain('pull_read')
  expect(page.pullForwardReason.value).toContain('启用');await page.pullForward();expect(fetch).not.toHaveBeenCalled()
  page.selected.value.enabled=true;expect(page.pullForwardReason.value).toContain('pull_read');await page.pullForward();expect(fetch).not.toHaveBeenCalled()
  page.selected.value.granted_capabilities=['pull_read'];await page.pullForward()
  expect(fetch.mock.calls.map(([path])=>path)).toEqual(['/api/admin/plugins/news/pull-forward','/api/admin/plugins/news/runs'])
  expect(new Headers((fetch.mock.calls[0] as any)[1].headers).get('X-CSRF-Token')).toBe('forward-csrf')
  expect(page.selected.value.recent_runs[0].id).toBe(9);expect(page.pullForwardBusy.value).toBe(false)
 })
 it('模型失败明确提示且不显示推送成功', async () => {
  const fetch=vi.fn(async(path:string)=>path.endsWith('/runs')?new Response(JSON.stringify({runs:[{id:1,state:'failed'}]})):new Response(JSON.stringify({error:'主程序素材总结失败：模型需返回合法 JSON'}),{status:400}))
  vi.stubGlobal('fetch',fetch)
  const page=(PluginsView as any).setup({}, {expose:vi.fn()});page.selected.value={plugin_id:'news',mode:'http',enabled:true,granted_capabilities:['pull_read']}
  await page.pullForward();expect(MessagePlugin.error).toHaveBeenCalledWith(expect.stringContaining('模型需返回合法 JSON'));expect(fetch).toHaveBeenCalledTimes(2);expect(page.selected.value.recent_runs[0].state).toBe('failed');expect(page.pullForwardBusy.value).toBe(false)
 })
 it('两处分区展示主程序按钮，未声明和预留能力折叠，通用文案不含业务名', async () => {
  const html=await render(PluginsView,{},p=>{p.selected.value={plugin_id:'news',name:'News',mode:'http',enabled:true,capabilities:['pull_read'],granted_capabilities:['pull_read'],config_schema:{},actions:[],recipients:[]};p.recipient.news={kind:'dm',target_id:''}})
  expect(html.match(/主程序拉取并推送 QQ 合并转发/g)).toHaveLength(3)
  expect(html.match(/本次推送参数/g)).toHaveLength(2)
  for(const label of ['本次条数','关注主题','去重策略','跳过近 24 小时已推（推荐）','跳过近 6 小时已推','跳过近 72 小时已推','不去重（强制重推当前热榜）','留空则按所选热榜综合精选；填写后优先召回并按语义归类置顶']) expect(html).toContain(label)
  expect(html).toMatch(/type="number" min="3" max="20"/)
  expect(html).toContain('无需插件 Token 或插件模型密钥');expect(html).toMatch(/<summary[^>]*>其他平台能力（该插件未声明）<\/summary>/);expect(html).toContain('该插件未实现以下能力，勾选不会生效')
  expect(html.indexOf('>pull_read</code>')).toBeLessThan(html.indexOf('其他平台能力（该插件未声明）'));expect(html.indexOf('>push_forward</code>')).toBeGreaterThan(html.indexOf('其他平台能力（该插件未声明）'));expect(html).not.toContain('简报')
 })
 it('对象数组增删发出新值，保留原始配置', () => {
  const emit=vi.fn(), values={ sources:[{name:'原信源',enabled:false}] }
  const form=(SchemaForm as any).setup({schema:{},modelValue:values},{emit,expose:vi.fn()})
  form.add('sources',{type:'list',item_type:'object',items:{name:{type:'string',default:'新信源'},enabled:{type:'bool',default:true}}})
  expect(emit.mock.calls[0][1].sources).toEqual([{name:'原信源',enabled:false},{name:'新信源',enabled:true}])
  expect(values.sources).toHaveLength(1)
  form.listSet('sources',0,{name:'编辑后',enabled:false})
  expect(emit.mock.calls[1][1].sources[0].enabled).toBe(false)
 })
 it('时间数组渲染时间框，新增与嵌套默认值均合法', async () => {
  const emit=vi.fn(), form=(SchemaForm as any).setup({schema:{},modelValue:{times:[]}},{emit,expose:vi.fn()})
  form.add('times',{type:'list',item_type:'time'});expect(emit.mock.calls[0][1].times).toEqual(['08:00'])
  form.add('rules',{type:'list',item_type:'object',items:{clock:{type:'time'},other:{type:'time',default:'21:30'}}})
  expect(emit.mock.calls[1][1].rules).toEqual([{clock:'08:00',other:'21:30'}])
  const html=await render(SchemaForm,{schema:{times:{type:'list',item_type:'time'}},modelValue:{times:['08:00']}})
  expect(html).toContain('type="time"');expect(html).toContain('value="08:00"')
 })
 it('空配置与动作给出提示并隐藏保存按钮，主程序仅展示通用任务', async () => {
  const html=await render(PluginsView,{},p=>{p.selected.value={plugin_id:'demo',name:'Demo',config_schema:{},actions:[],recipients:[]};p.recipient.demo={kind:'dm',target_id:''}})
  expect(html).toContain('该插件尚未声明可配置项（config_schema）')
  expect(html).toContain('该插件尚未声明可执行动作（actions）')
  expect(html).not.toContain('保存并热同步');expect(html).not.toContain('简报')
  const tasks=await render(RecordsView)
  expect(tasks).not.toContain('简报');for(const name of ['记忆整理','群聊巡检','主动私聊','回复评判','表情巡视'])expect(tasks).toContain(name)
 })
 it('五层空态始终可见，切换会话清空旧诊断', async () => {
  const html=await render(MemoriesView,{},p=>{p.diagnosis.value={reason:'准入通过',duration_ms:0,l3:[],l3_note:'尚未压缩',l0_hot:[],l0_hot_note:'没有近期记录',l0:[],l0_note:'等待打包',l2:[],l2_note:'索引未命中',stages:[],facts:[]}})
  for(const label of ['L3 开局导航与称呼','L0 近期热轨迹','L0 跨期情景回忆','L2 话题摘要','L1 记忆卡片检索阶段','尚未压缩','没有近期记录','等待打包','索引未命中'])expect(html).toContain(label)
  const page=(MemoriesView as any).setup({}, {expose:vi.fn()});page.diagnosis.value={old:true};page.selectedThread.value='another';expect(page.diagnosis.value).toBeUndefined()
 })
 it('旧会话的在途响应不会重新填回当前诊断', async () => {
  let finish: (value: Response)=>void=()=>{}
  vi.stubGlobal('fetch',vi.fn(()=>new Promise<Response>(resolve=>{finish=resolve})))
  const page=(MemoriesView as any).setup({}, {expose:vi.fn()});page.threads.value=[{id:'a',kind:'dm',owner_id:'1'},{id:'b',kind:'dm',owner_id:'2'}];page.selectedThread.value='a';page.query.value='test'
  const pending=page.recall();page.selectedThread.value='b';finish(new Response('{"reason":"old"}'));await pending;expect(page.diagnosis.value).toBeUndefined()
 })
 it('接入后保留一次性 Token 并显示探测到的插件 ID', async () => {
  vi.stubGlobal('fetch',vi.fn().mockImplementation((path:string) => Promise.resolve(new Response(JSON.stringify(path==='/api/admin/plugins' ? {plugin_id:'new-plugin',plugin_token:'fixture-once',external:[],builtin:[]} : {})))))
  const page=(PluginsView as any).setup({}, {expose:vi.fn()});page.connection.mode='http';await page.connect()
  expect(page.token.value).toBe('fixture-once');expect(page.connection.plugin_id).toBe('new-plugin')
 })
})

it('插件定时设置独立保存，保留时间点、关注主题及去重选项',async()=>{
 const fetch=vi.fn(async(path:string)=>new Response(JSON.stringify(path.endsWith('/schedule')?{saved:true}:{external:[{plugin_id:'news',mode:'http',enabled:true,schedule_enabled:true,schedule_times:['08:30','20:00'],schedule_options:{max_items:12,topics:['游戏','动漫'],dedup_hours:6}}]})))
 vi.stubGlobal('fetch',fetch)
 const page=(PluginsView as any).setup({}, {expose:vi.fn()})
 page.detail({plugin_id:'news',mode:'http',enabled:true,config_values:{}})
 Object.assign(page.schedule,{enabled:true,times:['08:30','20:00'],max_items:12,topics:'游戏、动漫',dedup_hours:6})
 await page.saveSchedule()
 expect((fetch.mock.calls[0] as any)[1].method).toBe('PUT')
 expect(JSON.parse((fetch.mock.calls[0] as any)[1].body)).toEqual({schedule_enabled:true,schedule_times:['08:30','20:00'],schedule_options:{max_items:12,topics:['游戏','动漫'],dedup_hours:6}})
})

it('聊天指令展示声明与权限门槛，并隐藏非声明的定时拉取与推送分区', async () => {
 const html=await render(PluginsView,{},p=>{p.selected.value={plugin_id:'birds',name:'Birds',mode:'http',capabilities:['chat_tool'],granted_capabilities:['chat_tool'],config_schema:{},actions:[],recipients:[],chat_triggers:[{id:'identify',aliases:['#这是什么鸡'],require_image:true,allow_dm:true,allow_group:true,description:'识别鸟类'}]};p.external.value=[p.selected.value];p.recipient.birds={kind:'dm',target_id:''}})
 expect(html).toContain('#这是什么鸡');expect(html).toContain('需要图片');expect(html).toContain('私聊 / 群聊');expect(html).toContain('识别鸟类');expect(html).toContain('聊天指令工具');expect(html).not.toContain('chat_tool 尚未接入主链路')
 expect(html).not.toContain('定时自动拉取并转发')
 expect(html).not.toContain('主程序拉取并推送 QQ 合并转发')
 expect(html).not.toContain('本次推送参数')
 expect(html).not.toContain('>推送与历史<')
 expect(html).not.toContain('转发推送目标')
})

it('仅声明 push_forward 的插件展示推送与历史，但隐藏定时拉取转发', async () => {
 const html=await render(PluginsView,{},p=>{p.selected.value={plugin_id:'pusher',name:'Pusher',mode:'http',capabilities:['push_forward'],granted_capabilities:['push_forward'],config_schema:{},actions:[],recipients:[]};p.recipient.pusher={kind:'dm',target_id:''}})
 expect(html).toContain('>推送与历史<');expect(html).toContain('转发推送目标')
 expect(html).not.toContain('定时自动拉取并转发')
 expect(html).not.toContain('主程序拉取并推送 QQ 合并转发')
})
