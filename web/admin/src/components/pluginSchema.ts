export type Field = { type: string; title?: string; hint?: string; default?: any; min?: number; max?: number; options?: any[]; items?: Record<string, Field>; item_type?: string; special?: string; order?: number; group?: string }
export function orderedGroups(schema: Record<string, Field>) {
 const entries = Object.entries(schema).sort(([a,x],[b,y]) => (x.order ?? Infinity) - (y.order ?? Infinity) || a.localeCompare(b))
 const groups = new Map<string, [string,Field][]>([['', []]])
 for (const entry of entries) { const group=entry[1].group || ''; if (!groups.has(group)) groups.set(group,[]); groups.get(group)!.push(entry) }
 return [...groups].map(([name,fields])=>({name,fields}))
}
export function numberInput(value: string) { return value === '' ? '' : Number(value) }
export function optionValue(option: any): any { return option !== null && typeof option === 'object' ? option.value : option }
export function optionLabel(option: any): any { return option !== null && typeof option === 'object' ? option.label || option.title || option.value : option === null ? 'null' : option }
export function sameOptionValue(a: any, b: any): boolean {
 if (a === b) return true
 if (!a || !b || typeof a !== 'object' || typeof b !== 'object' || Array.isArray(a) !== Array.isArray(b)) return false
 const keys = Object.keys(a)
 return keys.length === Object.keys(b).length && keys.every(key => Object.prototype.hasOwnProperty.call(b, key) && sameOptionValue(a[key], b[key]))
}
export function listOptions(field: Field): any[] {
 return (field.options || []).filter((option, index, options) => options.findIndex(other => sameOptionValue(optionValue(other), optionValue(option))) === index)
}
export function selectedListOptions(field: Field, values: any): any[] {
 return listOptions(field).map(optionValue).filter(value => Array.isArray(values) && values.some(item => sameOptionValue(item, value)))
}
export function hydrateConfig(schema: Record<string, Field>, values: Record<string, any> | null | undefined): Record<string, any> {
 const out: Record<string, any> = JSON.parse(JSON.stringify(values || {}))
 for (const [key, field] of Object.entries(schema || {})) {
  if (field.type === 'list') {
   if (out[key] == null) out[key] = []
   else if (field.item_type === 'object' && Array.isArray(out[key])) out[key] = out[key].map((item: any) => hydrateConfig(field.items || {}, item))
  } else if (field.type === 'object') {
   out[key] = hydrateConfig(field.items || {}, out[key])
  }
 }
 return out
}
export function submitConfig(schema: Record<string, Field>, values: Record<string,any>): Record<string,any> {
 return Object.fromEntries(Object.entries(values).map(([key,value])=>{const field=schema[key]; if (!field) return [key,value]; if (['int','float'].includes(field.type)) return [key,value===''?null:value]; if (field.type==='object' && value) return [key,submitConfig(field.items||{},value)]; if (field.type==='list' && Array.isArray(value)) return [key,value.map(item=> field.item_type==='object'?submitConfig(field.items||{},item):['int','float'].includes(field.item_type||'')&&item===''?null:item)]; return [key,value] }))
}
