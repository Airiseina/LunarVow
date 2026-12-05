export type Field = { type: string; title?: string; hint?: string; default?: any; min?: number; max?: number; options?: any[]; items?: Record<string, Field>; item_type?: string; special?: string; order?: number; group?: string }
export function orderedGroups(schema: Record<string, Field>) {
 const entries = Object.entries(schema).sort(([a,x],[b,y]) => (x.order ?? Infinity) - (y.order ?? Infinity) || a.localeCompare(b))
 const groups = new Map<string, [string,Field][]>([['', []]])
 for (const entry of entries) { const group=entry[1].group || ''; if (!groups.has(group)) groups.set(group,[]); groups.get(group)!.push(entry) }
 return [...groups].map(([name,fields])=>({name,fields}))
}
export function numberInput(value: string) { return value === '' ? '' : Number(value) }
export function submitConfig(schema: Record<string, Field>, values: Record<string,any>): Record<string,any> {
 return Object.fromEntries(Object.entries(values).map(([key,value])=>{const field=schema[key]; if (!field) return [key,value]; if (['int','float'].includes(field.type)) return [key,value===''?null:value]; if (field.type==='object' && value) return [key,submitConfig(field.items||{},value)]; if (field.type==='list' && Array.isArray(value)) return [key,value.map(item=> field.item_type==='object'?submitConfig(field.items||{},item):['int','float'].includes(field.item_type||'')&&item===''?null:item)]; return [key,value] }))
}
