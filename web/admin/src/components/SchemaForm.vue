<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '../api'
defineOptions({ name: 'SchemaForm' })
type Field = { type: string; title?: string; hint?: string; default?: any; min?: number; max?: number; options?: any[]; items?: Record<string, Field>; item_type?: string; special?: string }
const props = defineProps<{ schema: Record<string, Field>; modelValue: Record<string, any> }>()
const emit = defineEmits<{ 'update:modelValue': [value: Record<string, any>] }>()
const providers = ref<any[]>([])
function set(key: string, value: any) { emit('update:modelValue', { ...props.modelValue, [key]: value }) }
function listSet(key: string, index: number, value: any) { const items = [...(props.modelValue[key] || [])]; items[index] = value; set(key, items) }
function add(key: string, field: Field) { set(key, [...(props.modelValue[key] || []), field.item_type === 'time' ? '08:00' : field.item_type === 'object' ? defaults(field.items || {}) : field.item_type === 'bool' ? false : ['int', 'float'].includes(field.item_type || '') ? 0 : '']) }
function remove(key: string, index: number) { set(key, (props.modelValue[key] || []).filter((_: any, i: number) => i !== index)) }
function defaults(schema: Record<string, Field>): Record<string, any> { return Object.fromEntries(Object.entries(schema).map(([key, f]) => [key, f.default ?? (f.type === 'bool' ? false : f.type === 'list' ? [] : f.type === 'object' ? defaults(f.items || {}) : f.type === 'time' ? '08:00' : f.type === 'int' || f.type === 'float' ? 0 : '')])) }
onMounted(async () => { if (Object.values(props.schema).some(f => f.special === 'select_provider')) { const data = await api('/api/admin/providers'); providers.value = Array.isArray(data) ? data : data.providers || [] } })
</script>
<template>
  <div class="schema-form">
    <div v-for="(field, key) in schema" :key="key" class="field">
      <label :for="`plugin-config-${String(key)}`">{{ field.title || key }}</label>
      <small v-if="field.hint" class="muted">{{ field.hint }}</small>
      <select v-if="field.special === 'select_provider'" :id="`plugin-config-${String(key)}`" :value="modelValue[key]" @change="set(String(key), ($event.target as HTMLSelectElement).value)"><option value="">请选择模型服务商</option><option v-for="p in providers" :key="p.name || p.Name" :value="p.name || p.Name">{{ p.name || p.Name }}</option></select>
      <SchemaForm v-else-if="field.type === 'object'" :schema="field.items || {}" :model-value="modelValue[key] || {}" @update:model-value="set(String(key), $event)" />
      <div v-else-if="field.type === 'list'" class="list">
        <div v-for="(item, i) in modelValue[key] || []" :key="i" class="list-item">
          <SchemaForm v-if="field.item_type === 'object'" :schema="field.items || {}" :model-value="item" @update:model-value="listSet(String(key), i, $event)" />
          <input v-else :type="field.item_type === 'time' ? 'time' : field.item_type === 'bool' ? 'checkbox' : ['int','float'].includes(field.item_type || '') ? 'number' : 'text'" :value="item" :checked="field.item_type === 'bool' && item" @input="listSet(String(key), i, field.item_type === 'bool' ? ($event.target as HTMLInputElement).checked : ['int','float'].includes(field.item_type || '') ? Number(($event.target as HTMLInputElement).value) : ($event.target as HTMLInputElement).value)" />
          <t-button size="small" variant="text" theme="danger" @click="remove(String(key), i)">移除</t-button>
        </div><t-button size="small" variant="outline" @click="add(String(key), field)">添加一项</t-button>
      </div>
      <t-switch v-else-if="field.type === 'bool'" :model-value="modelValue[key]" @change="set(String(key), $event)" />
      <select v-else-if="field.type === 'select'" :id="`plugin-config-${String(key)}`" :value="JSON.stringify(modelValue[key])" @change="set(String(key), JSON.parse(($event.target as HTMLSelectElement).value))"><option v-for="(option, i) in field.options || []" :key="i" :value="JSON.stringify(typeof option === 'object' ? option.value : option)">{{ typeof option === 'object' ? option.label || option.title || option.value : option }}</option></select>
      <input v-else :id="`plugin-config-${String(key)}`" :type="field.type === 'secret' ? 'password' : field.type === 'time' ? 'time' : ['int','float'].includes(field.type) ? 'number' : 'text'" :step="field.type === 'int' ? 1 : field.type === 'float' ? 'any' : undefined" :min="field.min" :max="field.max" :value="modelValue[key]" @input="set(String(key), ['int','float'].includes(field.type) ? Number(($event.target as HTMLInputElement).value) : ($event.target as HTMLInputElement).value)" />
    </div>
  </div>
</template>
<style scoped>
.field { display: flex; flex-direction: column; gap: 7px; margin: 16px 0; } .list-item { border-left: 2px solid var(--border); padding: 8px 12px; margin-bottom: 8px; } .schema-form .schema-form { padding-left: 14px; }
</style>
