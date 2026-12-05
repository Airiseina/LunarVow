import { afterEach, describe, expect, it, vi } from 'vitest'
import SchemaForm from './components/SchemaForm.vue'
import PluginsView from './views/PluginsView.vue'
import MemoriesView from './views/MemoriesView.vue'
import RecordsView from './views/RecordsView.vue'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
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
