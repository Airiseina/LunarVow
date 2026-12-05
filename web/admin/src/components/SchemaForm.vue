<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api } from '../api'
defineOptions({ name: 'SchemaForm' })
import { type Field, orderedGroups, numberInput } from './pluginSchema'
const props = defineProps<{ schema: Record<string, Field>; modelValue: Record<string, any>; fieldErrors?: Record<string,string>; path?: string }>()
const groups = computed(()=>orderedGroups(props.schema))
const fieldPath=(key:string)=>props.path ? `${props.path}.${key}` : key
const hasError=(path:string)=>Object.keys(props.fieldErrors||{}).some(k=>k===path||k.startsWith(path+'.')||k.startsWith(path+'['))
const expanded=ref<Record<string,boolean>>({})
const emit = defineEmits<{ 'update:modelValue': [value: Record<string, any>] }>()
const providers = ref<any[]>([])
function set(key: string, value: any) { emit('update:modelValue', { ...props.modelValue, [key]: value }) }
function listSet(key: string, index: number, value: any) { const items = [...(props.modelValue[key] || [])]; items[index] = value; set(key, items) }
function add(key: string, field: Field) { expanded.value[`${fieldPath(key)}[${(props.modelValue[key] || []).length}]`]=true; set(key, [...(props.modelValue[key] || []), field.item_type === 'time' ? '08:00' : field.item_type === 'object' ? defaults(field.items || {}) : field.item_type === 'bool' ? false : ['int', 'float'].includes(field.item_type || '') ? 0 : '']) }
function remove(key: string, index: number) { set(key, (props.modelValue[key] || []).filter((_: any, i: number) => i !== index)) }
function firstOption(field: Field): any { const option=field.options?.[0]; return option !== null && typeof option === 'object' ? option.value ?? '' : option ?? '' }
function defaults(schema: Record<string, Field>): Record<string, any> { return Object.fromEntries(Object.entries(schema).map(([key, f]) => [key, f.default ?? (f.type === 'bool' ? false : f.type === 'list' ? [] : f.type === 'object' ? defaults(f.items || {}) : f.type === 'select' ? firstOption(f) : f.type === 'time' ? '08:00' : f.type === 'int' || f.type === 'float' ? 0 : '')])) }
onMounted(async () => { if (Object.values(props.schema).some(f => f.special === 'select_provider')) { const data = await api('/api/admin/providers'); providers.value = Array.isArray(data) ? data : data.providers || [] } })
</script>
<template>
  <div class="schema-form">
    <component :is="group.name ? 'details' : 'div'" v-for="group in groups" :key="group.name" :open="!group.name || group.fields.some(([k])=>hasError(fieldPath(k)))" :class="{group:!!group.name}">
    <summary v-if="group.name">{{ group.name }}</summary>
    <div v-for="[key,field] in group.fields" :key="key" class="field" :class="{invalid:!!fieldErrors?.[fieldPath(key)]}">
      <label :for="`plugin-config-${fieldPath(key)}`">{{ field.title || key }}</label>
      <small v-if="field.hint" class="muted">{{ field.hint }}</small>
      <select v-if="field.special === 'select_provider'" :id="`plugin-config-${fieldPath(key)}`" :value="modelValue[key]" @change="set(String(key), ($event.target as HTMLSelectElement).value)"><option value="">请选择模型服务商</option><option v-for="p in providers" :key="p.name || p.Name" :value="p.name || p.Name">{{ p.name || p.Name }}</option></select>
      <SchemaForm v-else-if="field.type === 'object'" :schema="field.items || {}" :model-value="modelValue[key] || {}" :field-errors="fieldErrors" :path="fieldPath(key)" @update:model-value="set(String(key), $event)" />
      <div v-else-if="field.type === 'list'" class="list">
        <div v-for="(item, i) in modelValue[key] || []" :key="i" class="list-item">
          <details v-if="field.item_type === 'object'" :open="expanded[`${fieldPath(key)}[${i}]`] || hasError(`${fieldPath(key)}[${i}]`)"><summary>{{ item?.name || item?.title || `第 ${i+1} 项` }}</summary><SchemaForm :schema="field.items || {}" :model-value="item" :field-errors="fieldErrors" :path="`${fieldPath(key)}[${i}]`" @update:model-value="listSet(String(key), i, $event)" /></details>
          <input v-else :class="{invalid:!!fieldErrors?.[`${fieldPath(key)}[${i}]`]}" :type="field.item_type === 'secret' ? 'password' : field.item_type === 'time' ? 'time' : field.item_type === 'bool' ? 'checkbox' : ['int','float'].includes(field.item_type || '') ? 'number' : 'text'" :value="item" :checked="field.item_type === 'bool' && item" @input="listSet(String(key), i, field.item_type === 'bool' ? ($event.target as HTMLInputElement).checked : ['int','float'].includes(field.item_type || '') ? numberInput(($event.target as HTMLInputElement).value) : ($event.target as HTMLInputElement).value)" />
          <small v-if="fieldErrors?.[`${fieldPath(key)}[${i}]`]" class="error">{{ fieldErrors[`${fieldPath(key)}[${i}]`] }}</small><t-button size="small" variant="text" theme="danger" @click="remove(String(key), i)">移除</t-button>
        </div><t-button size="small" variant="outline" @click="add(String(key), field)">添加一项</t-button>
      </div>
      <t-switch v-else-if="field.type === 'bool'" :model-value="modelValue[key]" @change="set(String(key), $event)" />
      <select v-else-if="field.type === 'select'" :id="`plugin-config-${fieldPath(key)}`" :value="JSON.stringify(modelValue[key])" @change="set(String(key), JSON.parse(($event.target as HTMLSelectElement).value))"><option v-for="(option, i) in field.options || []" :key="i" :value="JSON.stringify(typeof option === 'object' ? option.value : option)">{{ typeof option === 'object' ? option.label || option.title || option.value : option }}</option></select>
      <textarea v-else-if="field.type === 'text'" :id="`plugin-config-${fieldPath(key)}`" :value="modelValue[key]" @input="set(key, ($event.target as HTMLTextAreaElement).value)" />
      <input v-else :id="`plugin-config-${fieldPath(key)}`" :type="field.type === 'secret' ? 'password' : field.type === 'time' ? 'time' : ['int','float'].includes(field.type) ? 'number' : 'text'" :step="field.type === 'int' ? 1 : field.type === 'float' ? 'any' : undefined" :min="field.min" :max="field.max" :value="modelValue[key]" @input="set(String(key), ['int','float'].includes(field.type) ? numberInput(($event.target as HTMLInputElement).value) : ($event.target as HTMLInputElement).value)" />
      <small v-if="fieldErrors?.[fieldPath(key)]" class="error">{{ fieldErrors[fieldPath(key)] }}</small>
    </div></component>
  </div>
</template>
<style scoped>
.group { border:1px solid var(--border); padding:12px; margin:12px 0; } summary { cursor:pointer; } input.invalid,.invalid > input,.invalid > select,.invalid > textarea { border-color:#d54941; outline:1px solid #d54941; } .field { display: flex; flex-direction: column; gap: 7px; margin: 16px 0; } .list-item { border-left: 2px solid var(--border); padding: 8px 12px; margin-bottom: 8px; } .schema-form .schema-form { padding-left: 14px; }
</style>
