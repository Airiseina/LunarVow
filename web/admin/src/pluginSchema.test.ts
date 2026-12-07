import { describe, expect, it, vi } from 'vitest'
import { createSSRApp, reactive } from 'vue'
import { renderToString } from 'vue/server-renderer'
import SchemaForm from './components/SchemaForm.vue'
import { orderedGroups, numberInput, hydrateConfig, submitConfig, type Field } from './components/pluginSchema'
vi.mock('vue', async original=>({...await original<typeof import('vue')>(),onMounted:vi.fn(),useSSRContext:()=>({modules:new Set()})}))

// Exercise SchemaForm's checkbox/toolbar handlers with a parent v-model, then
// render the updated component. This needs no additional DOM testing package.
function formHarness(field: Field, values: any[], fieldErrors: Record<string,string> = {}, path?: string) {
 const props = reactive({ schema: { choices: field }, modelValue: { choices: values, untouched: 'keep' }, fieldErrors, path })
 const updates: Record<string,any>[] = []
 const form = (SchemaForm as any).setup(props, { expose: vi.fn(), emit: (event: string, value: typeof props.modelValue) => { expect(event).toBe('update:modelValue'); updates.push(value); props.modelValue = value } })
 const render = async () => {
  const app = createSSRApp(SchemaForm,props)
  app.component('t-button',{template:'<button type="button"><slot /></button>'})
  app.component('t-switch',{template:'<input type="checkbox" />'})
  return renderToString(app)
 }
 return { props, form, updates, render }
}
describe('插件 v2.1 表单',()=>{
 it('分组内按 order 排序，无组在前，缺省按键排序',()=>{const got=orderedGroups({z:{type:'text'},b:{type:'int',order:1,group:'基础'},a:{type:'text',order:1,group:'基础'},y:{type:'string',order:0}});expect(got.map(g=>g.name)).toEqual(['','基础']);expect(got[0]?.fields.map(([k])=>k)).toEqual(['y','z']);expect(got[1]?.fields.map(([k])=>k)).toEqual(['a','b'])})
 it('编辑保持空串，递归提交 null 且保留零值；hydrateConfig 自动修复遗留 null 列表与对象',()=>{expect(numberInput('')).toBe('');expect(numberInput('0')).toBe(0);expect(submitConfig({n:{type:'int'},sources:{type:'list',item_type:'object',items:{n:{type:'float'}}}},{n:'',sources:[{n:''}]})).toEqual({n:null,sources:[{n:null}]});expect(hydrateConfig({custom_sources:{type:'list',item_type:'object',items:{url:{type:'string'}}},meta:{type:'object',items:{a:{type:'string'}}}},{custom_sources:null,meta:null})).toEqual({custom_sources:[],meta:{}})})
 it('嵌套字段错误标红，报错项与分组自动展开，多行文本渲染',async()=>{const app=createSSRApp(SchemaForm,{schema:{sources:{type:'list',item_type:'object',group:'信源',items:{url:{type:'text'}}}},modelValue:{sources:[{name:'公开新闻',url:3}]},fieldErrors:{'sources[0].url':'无效'}});app.component('t-button',{template:'<button><slot /></button>'});app.component('t-switch',{template:'<input type="checkbox" />'});const html=await renderToString(app);expect(html).toContain('公开新闻');expect(html).toContain('<textarea');expect(html).toContain('invalid');expect(html).toContain('无效');expect(html.match(/ open/g)?.length).toBeGreaterThanOrEqual(2)})
 it('list + options 渲染多选芯片、标签、计数与选中高亮',async()=>{
  const h=formHarness({type:'list',item_type:'string',title:'信源',options:['rss',{value:'hot',label:'热榜'},{value:'anime',title:'番剧'}]},['hot'])
  const html=await h.render()
  expect(html.match(/type="checkbox"/g)).toHaveLength(3)
  expect(html).toContain('热榜'); expect(html).toContain('番剧'); expect(html).toContain('option-chip selected')
  expect(html).toMatch(/已选\s+1\s*\/\s*3/); expect(html).toContain('全选'); expect(html).toContain('清空')
  expect(html).not.toContain('添加一项'); expect(html).not.toContain('移除')
 })
 it('勾选和取消勾选按 options 顺序输出并去重，不改写其他配置',async()=>{
  const field:Field={type:'list',item_type:'string',options:['rss',{value:'hot',label:'热榜'},'anime']}
  const original=['anime','anime'],h=formHarness(field,original)
  h.form.toggleOption('choices',field,'hot',true)
  expect(h.props.modelValue.choices).toEqual(['hot','anime'])
  h.form.toggleOption('choices',field,'rss',true)
  expect(h.props.modelValue.choices).toEqual(['rss','hot','anime'])
  h.form.toggleOption('choices',field,'hot',false)
  expect(h.props.modelValue.choices).toEqual(['rss','anime']); expect(h.props.modelValue.untouched).toBe('keep')
  expect(original).toEqual(['anime','anime']); expect(h.updates).toHaveLength(3)
  const html=await h.render();expect(html.match(/ checked/g)).toHaveLength(2);expect(html).toMatch(/已选\s+2\s*\/\s*3/)
 })
 it('全选/清空保留标量类型，重复选项只提交一次',async()=>{
  const field:Field={type:'list',item_type:'int',options:[0,{value:2,label:'两个'},{value:0,title:'重复零'}]}
  const h=formHarness(field,[]);h.form.selectAll('choices',field)
  expect(h.props.modelValue.choices).toEqual([0,2]);expect(await h.render()).toMatch(/已选\s+2\s*\/\s*2/)
  h.form.clearOptions('choices');expect(h.props.modelValue.choices).toEqual([])
  const html=await h.render();expect(html).not.toMatch(/ checked/g);expect(html).toMatch(/已选\s+0\s*\/\s*2/)
  const boolField:Field={type:'list',item_type:'bool',options:[false,{value:true,label:'开启'}]},booleans=formHarness(boolField,[])
  booleans.form.toggleOption('choices',boolField,false,true);expect(booleans.props.modelValue.choices).toEqual([false])
  booleans.form.selectAll('choices',boolField);expect(booleans.props.modelValue.choices).toEqual([false,true])
 })
 it('芯片组保留整体及单项错误，包括嵌套字段路径',async()=>{
  const h=formHarness({type:'list',item_type:'string',options:['rss','hot']},['rss','unknown'],{'profile.choices':'信源无效','profile.choices[1]':'选项不在范围内'},'profile')
  const html=await h.render();expect(html).toContain('信源无效');expect(html).toContain('profile.choices[1]');expect(html).toContain('选项不在范围内');expect(html).toContain('aria-invalid="true"')
 })
 it('无 options 或空 options 列表继续使用原来的动态增删 UI',async()=>{
  for(const options of [undefined,[]]){
   const field:Field={type:'list',item_type:'time',options},h=formHarness(field,['08:30'])
   const html=await h.render();expect(html).toContain('添加一项');expect(html).toContain('移除');expect(html).toContain('type="time"');expect(html).not.toContain('option-chips')
   h.form.add('choices',field);expect(h.props.modelValue.choices).toEqual(['08:30','08:00'])
   h.form.remove('choices',0);expect(h.props.modelValue.choices).toEqual(['08:00'])
  }
 })
})
