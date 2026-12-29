<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api } from '../api'
defineOptions({ name: 'SchemaForm' })
import { type Field, orderedGroups, numberInput, optionValue, optionLabel, sameOptionValue, listOptions, selectedListOptions } from './pluginSchema'
const props = defineProps<{ schema: Record<string, Field>; modelValue: Record<string, any>; fieldErrors?: Record<string,string>; path?: string }>()
const groups = computed(()=>orderedGroups(props.schema))
const fieldPath=(key:string)=>props.path ? `${props.path}.${key}` : key
const hasError=(path:string)=>Object.keys(props.fieldErrors||{}).some(k=>k===path||k.startsWith(path+'.')||k.startsWith(path+'['))
const groupErrorCount=(fields:[string,Field][])=>fields.filter(([k])=>hasError(fieldPath(k))).length
const expanded=ref<Record<string,boolean>>({})
const emit = defineEmits<{ 'update:modelValue': [value: Record<string, any>] }>()
const providers = ref<any[]>([])
function set(key: string, value: any) { emit('update:modelValue', { ...props.modelValue, [key]: value }) }
function listSet(key: string, index: number, value: any) { const items = [...(props.modelValue[key] || [])]; items[index] = value; set(key, items) }
function add(key: string, field: Field) { expanded.value[`${fieldPath(key)}[${(props.modelValue[key] || []).length}]`]=true; set(key, [...(props.modelValue[key] || []), field.item_type === 'time' ? '08:00' : field.item_type === 'object' ? defaults(field.items || {}) : field.item_type === 'bool' ? false : ['int', 'float'].includes(field.item_type || '') ? 0 : '']) }
function remove(key: string, index: number) { set(key, (props.modelValue[key] || []).filter((_: any, i: number) => i !== index)) }
function optionSelected(key: string, value: any) { return Array.isArray(props.modelValue[key]) && props.modelValue[key].some((item: any) => sameOptionValue(item, value)) }
function toggleOption(key: string, field: Field, value: any, checked: boolean) {
  const values = (Array.isArray(props.modelValue[key]) ? props.modelValue[key] : []).filter((item: any) => !sameOptionValue(item, value))
  if (checked) values.push(value)
  set(key, selectedListOptions(field, values))
}
function selectAll(key: string, field: Field) { set(key, listOptions(field).map(optionValue)) }
function clearOptions(key: string) { set(key, []) }
function listErrors(key: string) { return Object.entries(props.fieldErrors || {}).filter(([path]) => path.startsWith(`${fieldPath(key)}[`)) }
function firstOption(field: Field): any { const option=field.options?.[0]; return option !== null && typeof option === 'object' ? option.value ?? '' : option ?? '' }
function defaults(schema: Record<string, Field>): Record<string, any> { return Object.fromEntries(Object.entries(schema).map(([key, f]) => [key, f.default ?? (f.type === 'bool' ? false : f.type === 'list' ? [] : f.type === 'object' ? defaults(f.items || {}) : f.type === 'select' ? firstOption(f) : f.type === 'time' ? '08:00' : f.type === 'int' || f.type === 'float' ? 0 : '')])) }
const providerError = ref('')
async function loadProviders() {
  providerError.value = ''
  try {
    const data = await api('/api/admin/providers')
    providers.value = Array.isArray(data) ? data : data.providers || []
  } catch (e) {
    providerError.value = '模型服务商加载失败：' + (e as Error).message
  }
}
onMounted(() => {
  if (Object.values(props.schema).some(f => f.special === 'select_provider')) return loadProviders()
})
</script>
<template>
  <div class="schema-form">
    <p v-if="providerError" role="alert" class="error">{{ providerError }} <button type="button" @click="loadProviders">重试</button></p>
    <component :is="group.name ? 'details' : 'div'" v-for="group in groups" :key="group.name" :open="!group.name || group.fields.some(([k])=>hasError(fieldPath(k)))" :class="{group:!!group.name, 'group-invalid': !!group.name && groupErrorCount(group.fields) > 0}">
      <summary v-if="group.name" class="group-summary">
        <span class="group-title">{{ group.name }}</span>
        <span class="group-meta">
          <span v-if="groupErrorCount(group.fields)" class="group-err-badge">{{ groupErrorCount(group.fields) }} 项有误</span>
          <span class="muted">{{ group.fields.length }} 项设置</span>
        </span>
      </summary>
      <div class="group-body">
        <div v-for="[key,field] in group.fields" :key="key" class="field" :class="{invalid:!!fieldErrors?.[fieldPath(key)], 'field-switch': field.type === 'bool'}">
          <div class="field-head">
            <label :id="`plugin-config-${fieldPath(key)}-label`" :for="`plugin-config-${fieldPath(key)}`" class="field-label">{{ field.title || key }}</label>
            <small v-if="field.hint" class="field-hint">{{ field.hint }}</small>
          </div>
          <select v-if="field.special === 'select_provider'" :id="`plugin-config-${fieldPath(key)}`" :value="modelValue[key]" @change="set(String(key), ($event.target as HTMLSelectElement).value)"><option value="">请选择模型服务商</option><option v-for="p in providers" :key="p.name || p.Name" :value="p.name || p.Name">{{ p.name || p.Name }}</option></select>
          <SchemaForm v-else-if="field.type === 'object'" :schema="field.items || {}" :model-value="modelValue[key] || {}" :field-errors="fieldErrors" :path="fieldPath(key)" @update:model-value="set(String(key), $event)" />
          <div v-else-if="field.type === 'list' && field.options?.length" :id="`plugin-config-${fieldPath(key)}`" class="list-options" :class="{invalid:hasError(fieldPath(key))}" role="group" :aria-labelledby="`plugin-config-${fieldPath(key)}-label`" :aria-invalid="hasError(fieldPath(key))">
            <div class="options-toolbar">
              <small class="muted options-count" aria-live="polite">已选 {{ selectedListOptions(field,modelValue[key]).length }} / {{ listOptions(field).length }}</small>
              <div class="options-actions">
                <t-button type="button" size="small" variant="text" @click="selectAll(String(key),field)">全选</t-button>
                <t-button type="button" size="small" variant="text" @click="clearOptions(String(key))">清空</t-button>
              </div>
            </div>
            <div class="option-chips">
              <label v-for="(option,i) in listOptions(field)" :key="i" class="option-chip" :class="{selected:optionSelected(String(key),optionValue(option))}"><input type="checkbox" :checked="optionSelected(String(key),optionValue(option))" @change="toggleOption(String(key),field,optionValue(option),($event.target as HTMLInputElement).checked)" /><span>{{ optionLabel(option) }}</span></label>
            </div>
            <small v-for="[path,message] in listErrors(String(key))" :key="path" class="error">{{ path }}：{{ message }}</small>
          </div>
          <div v-else-if="field.type === 'list'" class="list">
            <div v-for="(item, i) in modelValue[key] || []" :key="i" class="list-item" :class="{'list-item-scalar': field.item_type !== 'object'}">
              <details v-if="field.item_type === 'object'" class="list-obj" :open="expanded[`${fieldPath(key)}[${i}]`] || hasError(`${fieldPath(key)}[${i}]`)">
                <summary class="list-obj-summary">
                  <span>{{ item?.name || item?.title || `第 ${i+1} 项` }}</span>
                  <t-button size="small" variant="text" theme="danger" :aria-label="`移除${field.title || key} 第 ${i+1} 项`" @click.stop="remove(String(key), i)">移除</t-button>
                </summary>
                <div class="list-obj-body">
                  <SchemaForm :schema="field.items || {}" :model-value="item" :field-errors="fieldErrors" :path="`${fieldPath(key)}[${i}]`" @update:model-value="listSet(String(key), i, $event)" />
                </div>
              </details>
              <template v-else>
                <div class="scalar-row">
                  <input :aria-label="`${field.title || key} 第 ${i+1} 项`" :class="{invalid:!!fieldErrors?.[`${fieldPath(key)}[${i}]`]}" :type="field.item_type === 'secret' ? 'password' : field.item_type === 'time' ? 'time' : field.item_type === 'bool' ? 'checkbox' : ['int','float'].includes(field.item_type || '') ? 'number' : 'text'" :value="item" :checked="field.item_type === 'bool' && item" @input="listSet(String(key), i, field.item_type === 'bool' ? ($event.target as HTMLInputElement).checked : ['int','float'].includes(field.item_type || '') ? numberInput(($event.target as HTMLInputElement).value) : ($event.target as HTMLInputElement).value)" />
                  <t-button size="small" variant="text" theme="danger" :aria-label="`移除${field.title || key} 第 ${i+1} 项`" @click="remove(String(key), i)">移除</t-button>
                </div>
                <small v-if="fieldErrors?.[`${fieldPath(key)}[${i}]`]" class="error">{{ fieldErrors[`${fieldPath(key)}[${i}]`] }}</small>
              </template>
            </div>
            <t-button size="small" variant="outline" @click="add(String(key), field)">添加一项</t-button>
          </div>
          <t-switch :id="`plugin-config-${fieldPath(key)}`" :aria-label="field.title || key" v-else-if="field.type === 'bool'" :model-value="modelValue[key]" @change="set(String(key), $event)" />
          <select v-else-if="field.type === 'select'" :id="`plugin-config-${fieldPath(key)}`" :value="JSON.stringify(modelValue[key])" @change="set(String(key), JSON.parse(($event.target as HTMLSelectElement).value))"><option v-for="(option, i) in field.options || []" :key="i" :value="JSON.stringify(typeof option === 'object' ? option.value : option)">{{ typeof option === 'object' ? option.label || option.title || option.value : option }}</option></select>
          <textarea v-else-if="field.type === 'text'" :id="`plugin-config-${fieldPath(key)}`" :value="modelValue[key]" @input="set(key, ($event.target as HTMLTextAreaElement).value)" />
          <input v-else :id="`plugin-config-${fieldPath(key)}`" :type="field.type === 'secret' ? 'password' : field.type === 'time' ? 'time' : ['int','float'].includes(field.type) ? 'number' : 'text'" :step="field.type === 'int' ? 1 : field.type === 'float' ? 'any' : undefined" :min="field.min" :max="field.max" :value="modelValue[key]" @input="set(String(key), ['int','float'].includes(field.type) ? numberInput(($event.target as HTMLInputElement).value) : ($event.target as HTMLInputElement).value)" />
          <small v-if="fieldErrors?.[fieldPath(key)]" class="error">{{ fieldErrors[fieldPath(key)] }}</small>
        </div>
      </div>
    </component>
  </div>
</template>
<style scoped>
.group { border: 1px solid var(--border); border-radius: 10px; margin: 14px 0; background: var(--card); overflow: hidden; }
.group-invalid { border-color: var(--danger); }
.group-summary { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 12px 16px; background: var(--hover); cursor: pointer; font-weight: 600; color: var(--text); list-style: none; }
.group-summary::-webkit-details-marker { display: none; }
.group-summary::before { content: '▸'; display: inline-block; margin-right: 6px; color: var(--muted); transition: transform .15s; }
details[open] > .group-summary::before { transform: rotate(90deg); }
.group-title { flex: 1; }
.group-meta { display: inline-flex; align-items: center; gap: 8px; font-size: 12px; font-weight: 400; }
.group-err-badge { padding: 2px 8px; border-radius: 999px; background: color-mix(in srgb, var(--danger) 14%, transparent); color: var(--danger); font-weight: 500; }
.group > .group-body { padding: 4px 16px 14px; }
.field { display: flex; flex-direction: column; gap: 6px; padding: 11px 0; border-bottom: 1px solid color-mix(in srgb, var(--border) 60%, transparent); }
.field:last-child { border-bottom: 0; padding-bottom: 4px; }
.field-switch { flex-direction: row; align-items: center; justify-content: space-between; gap: 16px; }
.field-head { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
.field-label { color: var(--text); font-weight: 550; font-size: 13px; flex-direction: row; }
.field-hint { color: var(--muted); font-size: 12px; line-height: 1.45; }
input.invalid, .invalid > input, .invalid > select, .invalid > textarea { border-color: var(--danger); outline: 1px solid var(--danger); }
.list { display: flex; flex-direction: column; gap: 8px; align-items: flex-start; }
.list-item { width: 100%; }
.list-item-scalar { display: flex; flex-direction: column; gap: 4px; }
.scalar-row { display: flex; align-items: center; gap: 8px; width: 100%; }
.scalar-row input:not([type=checkbox]) { flex: 1; }
.list-obj { border: 1px solid var(--border); border-radius: 8px; background: var(--bg); }
.list-obj-summary { display: flex; align-items: center; justify-content: space-between; padding: 8px 12px; cursor: pointer; font-weight: 500; font-size: 13px; }
.list-obj-body { padding: 4px 12px 12px; border-top: 1px solid var(--border); }
.list-options { border: 1px solid var(--border); border-radius: 8px; padding: 10px 12px; background: var(--bg); }
.options-toolbar { display: flex; align-items: center; justify-content: space-between; gap: 8px; margin-bottom: 10px; }
.options-count { font-weight: 500; }
.options-actions { display: inline-flex; align-items: center; gap: 4px; }
.option-chips { display: flex; flex-wrap: wrap; gap: 8px; }
.option-chip { display: inline-flex; flex-direction: row; align-items: center; gap: 6px; padding: 5px 11px; border: 1px solid var(--border); border-radius: 999px; color: var(--text); background: var(--card); cursor: pointer; font-size: 12px; transition: border-color .15s, background-color .15s, color .15s; }
.option-chip:hover { border-color: var(--primary); }
.option-chip.selected { border-color: var(--primary); background: var(--soft); color: var(--primary); font-weight: 500; }
.option-chip:focus-within { outline: 2px solid var(--primary); outline-offset: 2px; }
.option-chip input { margin: 0; accent-color: var(--primary); }
.list-options > .error { display: block; margin-top: 8px; }
.list-options.invalid { border-color: var(--danger); }
</style>
