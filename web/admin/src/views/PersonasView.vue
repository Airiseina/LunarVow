<script setup lang="ts">
import { nextTick, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { Plus, RotateCcw, Sparkles } from 'lucide-vue-next'
import { api, post } from '../api'

type Persona = {
  id: string; name: string; version: string; core_prompt: string;
  affinity_low_prompt: string; affinity_mid_prompt: string; affinity_high_prompt: string;
  vision_taste_prompt: string; rsi_anchor_prompt: string; is_active?: boolean; updated_at?: string;
}
const blank = (): Persona => ({ id: '', name: '', version: '', core_prompt: '', affinity_low_prompt: '', affinity_mid_prompt: '', affinity_high_prompt: '', vision_taste_prompt: '', rsi_anchor_prompt: '' })
const personas = ref<Persona[]>([]), defaults = ref<Persona>(blank()), form = reactive<Persona>(blank())
const editing = ref(false), existing = ref(false), activate = ref(false), busy = ref(false), error = ref('')
const sections = [
  { key: 'core_prompt', title: '核心人设', note: '性格、兴趣与表达节奏', max: 4000 },
  { key: 'affinity_low_prompt', title: '初识 · 好感度 <60', note: '陌生群友也使用这一档', max: 1200 },
  { key: 'affinity_mid_prompt', title: '熟络好友 · 好感度 60–79', note: '自然的玩笑与相处习惯', max: 1200 },
  { key: 'affinity_high_prompt', title: '亲友 · 好感度 ≥80', note: '群内仍按发言者关系保守取档', max: 1200 },
  { key: 'vision_taste_prompt', title: '表情包审美偏好', note: '用于图片打标与收藏评分', max: 1200 },
  { key: 'rsi_anchor_prompt', title: 'RSI 裁判锚点', note: '帮助裁判理解符合人设的正常互动', max: 1200 },
] as const
const count = (s: string) => Array.from(s).length
async function load() {
  try { const data = await api('/api/admin/personas'); personas.value = data.personas; defaults.value = data.default; error.value = '' }
  catch (e: any) { error.value = e.message }
}
const nameInput = ref<HTMLInputElement>()
function edit(p?: Persona) {
  Object.assign(form, blank(), p || { ...defaults.value, id: '', name: '', version: '', is_active: false })
  existing.value = !!p; activate.value = !!p?.is_active; editing.value = true
  nextTick(() => nameInput.value?.focus())
}
function restore() { for (const { key } of sections) form[key] = defaults.value[key] }
async function save() {
  busy.value = true
  try { await post('/api/admin/personas', { ...form, is_active: activate.value }); editing.value = false; MessagePlugin.success('人设已保存，生效项将在下次调用使用'); await load() }
  catch (e: any) { MessagePlugin.error(e.message) } finally { busy.value = false }
}
async function run(p: Persona, remove = false) {
  busy.value = true
  try {
    const path = '/api/admin/personas/' + encodeURIComponent(p.id)
    if (remove) await api(path, { method: 'DELETE' }); else await post(path + '/activate', {})
    MessagePlugin.success(remove ? '人设已删除' : '已切换生效人设'); await load()
  } catch (e: any) { MessagePlugin.error(e.message) } finally { busy.value = false }
}
onMounted(load)
</script>

<template>
  <div class="page-heading"><div><h1>角色人设</h1><p>让性格、相处语气和表情包品味保持一致。切换后即时生效，在途回复会自然完成。</p></div><t-button :disabled="busy || !!error" @click="edit()"><Plus :size="16" />新建人设</t-button></div>
  <p v-if="error" class="error">{{ error }} <t-button variant="text" @click="load">重试</t-button></p>
  <div class="persona-grid">
    <section v-for="p in personas" :key="p.id" class="card persona-card" :class="{ active: p.is_active }">
      <div class="card-header"><h2><Sparkles :size="18" /> {{ p.name }}</h2><span v-if="p.is_active" class="pill">生效中</span></div>
      <p class="muted">{{ p.id }} · {{ p.version }}</p><p class="preview">{{ p.core_prompt }}</p>
      <small class="muted">更新于 {{ p.updated_at ? new Date(p.updated_at).toLocaleString('zh-CN') : '—' }}</small>
      <div class="toolbar"><t-button variant="outline" :disabled="busy" @click="edit(p)">编辑</t-button><t-button :disabled="busy || p.is_active" @click="run(p)">设为生效</t-button><t-button theme="danger" variant="text" :disabled="busy || p.is_active" @click="run(p, true)">删除</t-button></div>
    </section>
  </div>
  <section v-if="editing" class="card editor">
    <div class="card-header"><h2>{{ existing ? '编辑人设' : '新建人设' }}</h2><t-button variant="text" @click="restore"><RotateCcw :size="16" />恢复默认星奈文案</t-button></div>
    <form @submit.prevent="save">
      <div class="form-grid">
        <label>ID<input v-model="form.id" :disabled="existing" required maxlength="48" pattern="[a-z0-9][a-z0-9_-]{0,47}" placeholder="例如 sena" /></label>
        <label>名称<input ref="nameInput" v-model="form.name" required maxlength="32" placeholder="展示名称" /></label>
        <label>版本<input v-model="form.version" maxlength="120" placeholder="留空自动生成；修改正文自动更新" /></label>
      </div>
      <label v-for="section in sections" :key="section.key" class="prompt-field">
        <span><strong>{{ section.title }}</strong><small class="muted">{{ count(form[section.key]) }} / {{ section.max }} 字</small></span>
        <small class="muted">{{ section.note }}</small>
        <textarea v-model="form[section.key]" :rows="section.key === 'core_prompt' ? 14 : 4" :required="section.key === 'core_prompt'" :aria-label="section.title" />
      </label>
      <div class="toolbar"><label class="check"><input v-model="activate" type="checkbox" :disabled="!!form.is_active" />保存后立即生效</label><t-button type="submit" :loading="busy" :disabled="sections.some(s => count(form[s.key]) > s.max)">保存人设</t-button><t-button variant="text" @click="editing = false">取消</t-button></div>
    </form>
  </section>
</template>

<style scoped>
.persona-card { min-width: 0; overflow-wrap: anywhere; }
.persona-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 280px), 1fr)); gap: 18px; }
.persona-card.active { border-color: var(--td-brand-color); }
.persona-card h2 { display: flex; align-items: center; gap: 8px; }
.preview { white-space: pre-line; display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; min-height: 4.5em; }
.persona-card .toolbar { margin-top: 16px; }
.editor { margin-top: 24px; }
.prompt-field { display: flex; flex-direction: column; gap: 8px; margin: 20px 0; }
.prompt-field > span { display: flex; justify-content: space-between; gap: 16px; }
textarea { width: 100%; resize: vertical; line-height: 1.65; }
</style>
