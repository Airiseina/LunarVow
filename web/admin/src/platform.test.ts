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
vi.mock('tdesign-vue-next', () => ({ MessagePlugin: { success: vi.fn(), error: vi.fn(), warning: vi.fn() } }))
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
 it('定时动作用于所有运行时，默认 run_now 或第一个声明动作', async () => {
  const page=(PluginsView as any).setup({}, {expose:vi.fn()})
  for(const mode of ['http','pull']) {
   page.detail({plugin_id:'demo',mode,actions:[{id:'custom'},{id:'run_now'}],config_values:{}})
   expect(page.schedule.action_id).toBe('run_now')
   page.detail({plugin_id:'demo',mode,actions:[{id:'custom'}],config_values:{}})
   expect(page.schedule.action_id).toBe('custom')
  }
  page.detail({plugin_id:'demo',actions:[{id:'custom'}],schedule_options:{action_id:'custom',payload:{value:42}}})
  expect(JSON.parse(page.schedule.payload)).toEqual({value:42})
 })
 it('定时卡片显示声明动作，push_forward 独立控制推送分区', async () => {
  const html=await render(PluginsView,{},p=>{p.selected.value={plugin_id:'demo',name:'Demo',mode:'pull',enabled:true,capabilities:['llm_digest'],granted_capabilities:['llm_digest'],config_schema:{},actions:[{id:'custom',label:'业务动作'}],recipients:[]}})
  expect(html).toContain('定时触发动作（北京时间）');expect(html).toContain('业务动作')
  expect(html).toContain('调用宿主解析模型');expect(html).not.toContain('>推送与历史<')
  expect(html).not.toContain('关注主题');expect(html).not.toContain('去重策略')
 })
 it('Token 轮换警告保留一次性 Token 并展示 Runner 更新失败', async () => {
  vi.stubGlobal('fetch',vi.fn(async()=>new Response(JSON.stringify({plugin_token:'new-scoped',warning:'Runner 回连更新失败'}))))
  const page=(PluginsView as any).setup({}, {expose:vi.fn()});page.selected.value={plugin_id:'demo',managed_by_runner:true}
  await page.rotate();expect(page.token.value).toBe('new-scoped');expect(MessagePlugin.warning).toHaveBeenCalledWith('Runner 回连更新失败')
  vi.stubGlobal('fetch',vi.fn(async()=>new Response(JSON.stringify({plugin_token:'synced-token'}))))
  await page.rotate();expect(MessagePlugin.success).toHaveBeenCalledWith(expect.stringContaining('自动同步至 plugin-runner'))
  const html=await render(PluginsView,{},p=>{const plugin={plugin_id:'managed',name:'Managed',mode:'http',managed_by_runner:true,capabilities:['pull_read'],granted_capabilities:['pull_read'],config_schema:{},actions:[],recipients:[]};p.external.value=[plugin];p.selected.value=plugin})
  expect(html).toContain('生成并自动同步新 Token');expect(html).not.toContain('支持主程序图文推送')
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

it('插件定时配置保存通用动作和 JSON 参数',async()=>{
 const plugin={plugin_id:'demo',mode:'pull',actions:[{id:'custom'}],schedule_options:{action_id:'custom',payload:{value:42}}}
 const fetch=vi.fn(async(path:string)=>new Response(JSON.stringify(path.endsWith('/schedule')?{saved:true}:{external:[plugin]})))
 vi.stubGlobal('fetch',fetch);setCSRF('schedule-csrf')
 const page=(PluginsView as any).setup({}, {expose:vi.fn()});page.detail(plugin)
 Object.assign(page.schedule,{enabled:true,times:['08:30','20:00'],action_id:'custom',payload:'{"value":42}'})
 await page.saveSchedule()
 expect((fetch.mock.calls[0] as any)[1].method).toBe('PUT')
 expect(JSON.parse((fetch.mock.calls[0] as any)[1].body)).toEqual({schedule_enabled:true,schedule_times:['08:30','20:00'],schedule_options:{action_id:'custom',payload:{value:42}}})
 expect(new Headers((fetch.mock.calls[0] as any)[1].headers).get('X-CSRF-Token')).toBe('schedule-csrf')
})

it('聊天指令展示声明与权限门槛，并隐藏未声明动作的定时与推送分区', async () => {
 const html=await render(PluginsView,{},p=>{p.selected.value={plugin_id:'birds',name:'Birds',mode:'http',capabilities:['chat_tool'],granted_capabilities:['chat_tool'],config_schema:{},actions:[],recipients:[],chat_triggers:[{id:'identify',aliases:['#这是什么鸡'],require_image:true,allow_dm:true,allow_group:true,description:'识别鸟类'}]};p.external.value=[p.selected.value];p.recipient.birds={kind:'dm',target_id:''}})
 expect(html).toContain('#这是什么鸡');expect(html).toContain('需要图片');expect(html).toContain('私聊 / 群聊');expect(html).toContain('识别鸟类');expect(html).toContain('聊天指令工具');expect(html).not.toContain('chat_tool 尚未接入主链路')
 expect(html).not.toContain('定时触发动作')
 expect(html).not.toContain('主程序拉取并推送 QQ 合并转发')
 expect(html).not.toContain('本次推送参数')
 expect(html).not.toContain('>推送与历史<')
 expect(html).not.toContain('转发推送目标')
})

it('仅声明 push_forward 的插件展示推送与历史，但隐藏无动作的定时卡片', async () => {
 const html=await render(PluginsView,{},p=>{p.selected.value={plugin_id:'pusher',name:'Pusher',mode:'http',capabilities:['push_forward'],granted_capabilities:['push_forward'],config_schema:{},actions:[],recipients:[]};p.recipient.pusher={kind:'dm',target_id:''}})
 expect(html).toContain('>推送与历史<');expect(html).toContain('转发推送目标')
 expect(html).not.toContain('定时触发动作')
 expect(html).not.toContain('主程序拉取并推送 QQ 合并转发')
})
