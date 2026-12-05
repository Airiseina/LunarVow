import { describe, expect, it, vi } from 'vitest'
import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import SchemaForm from './components/SchemaForm.vue'
import { orderedGroups, numberInput, submitConfig } from './components/pluginSchema'
vi.mock('vue', async original=>({...await original<typeof import('vue')>(),onMounted:vi.fn()}))
describe('插件 v2.1 表单',()=>{
 it('分组内按 order 排序，无组在前，缺省按键排序',()=>{const got=orderedGroups({z:{type:'text'},b:{type:'int',order:1,group:'基础'},a:{type:'text',order:1,group:'基础'},y:{type:'string',order:0}});expect(got.map(g=>g.name)).toEqual(['','基础']);expect(got[0]?.fields.map(([k])=>k)).toEqual(['y','z']);expect(got[1]?.fields.map(([k])=>k)).toEqual(['a','b'])})
 it('编辑保持空串，递归提交 null 且保留零值',()=>{expect(numberInput('')).toBe('');expect(numberInput('0')).toBe(0);expect(submitConfig({n:{type:'int'},sources:{type:'list',item_type:'object',items:{n:{type:'float'}}}},{n:'',sources:[{n:''}]})).toEqual({n:null,sources:[{n:null}]})})
 it('嵌套字段错误标红，报错项与分组自动展开，多行文本渲染',async()=>{const app=createSSRApp(SchemaForm,{schema:{sources:{type:'list',item_type:'object',group:'信源',items:{url:{type:'text'}}}},modelValue:{sources:[{name:'公开新闻',url:3}]},fieldErrors:{'sources[0].url':'无效'}});app.component('t-button',{template:'<button><slot /></button>'});app.component('t-switch',{template:'<input type="checkbox" />'});const html=await renderToString(app);expect(html).toContain('公开新闻');expect(html).toContain('<textarea');expect(html).toContain('invalid');expect(html).toContain('无效');expect(html.match(/ open/g)?.length).toBeGreaterThanOrEqual(2)})
})
