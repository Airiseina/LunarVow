<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
import DataTable from '../components/DataTable.vue'
const rows = ref<any[]>([]), file = ref<File>(), fileInput = ref<HTMLInputElement>(), external = ref(true), enhance = ref(false), uploading = ref(false), error = ref('')
const preview = ref<any>(), chunks = ref<any[]>([]), previewBusy = ref(false), previewError = ref('')
let previewRequest = 0
const columns = [{ key: 'id', label: 'ID' }, { key: 'name', label: '文件名' }, { key: 'external_allowed', label: '允许模型读取' }, { key: 'chunk_count', label: '切片数' }, { key: 'enhanced_count', label: '已增强摘要数' }, { key: 'vector_count', label: '已建向量数' }]
async function load() { try { rows.value = await api('/api/admin/library') || []; error.value = '' } catch (e: any) { error.value = e.message } }
function choose(e: Event) { file.value = (e.target as HTMLInputElement).files?.[0] }
async function upload() {
  if (!file.value) return
  if (file.value.size > 256 * 1024) { MessagePlugin.error('单文件不能超过 256 KiB'); return }
  if (!/\.(txt|md|markdown)$/i.test(file.value.name)) { MessagePlugin.error('请选择 TXT 或 Markdown 文件'); return }
  uploading.value = true
  const body = new FormData()
  body.append('file', file.value); body.append('external_allowed', String(external.value)); body.append('enhance_summary', String(enhance.value))
  try { await api('/api/admin/library/upload', { method: 'POST', body }); file.value = undefined; if (fileInput.value) fileInput.value.value = ''; MessagePlugin.success('文档已入库'); await load() } catch (e: any) { MessagePlugin.error(e.message) } finally { uploading.value = false }
}
async function update(row: any, remove = false) {
  try { await post('/api/admin/library/update', { id: row.id, external_allowed: remove ? row.external_allowed : !row.external_allowed, delete: remove }); if (remove && preview.value?.id === row.id) { preview.value = undefined; previewRequest++ }; await load(); MessagePlugin.success(remove ? '文档与切片已删除' : '读取权限已更新') } catch (e: any) { MessagePlugin.error(e.message) }
}
async function showChunks(row: any) {
  const request = ++previewRequest
  preview.value = row; chunks.value = []; previewBusy.value = true; previewError.value = ''
  try { const result = await api(`/api/admin/library/${row.id}/chunks`); if (request === previewRequest) chunks.value = result || [] } catch (e: any) { if (request === previewRequest) previewError.value = e.message } finally { if (request === previewRequest) previewBusy.value = false }
}
onMounted(load)
</script>
<template>
<div class="page-heading"><div><h1>全局知识库</h1><p>管理文档、模型读取权限和检索切片。</p></div><t-button variant="outline" @click="load">刷新列表</t-button></div>
<p v-if="error" class="error">{{ error }}</p>
<section class="card"><h2>上传全局知识库文档</h2><p class="muted">仅管理员可上传全局知识库，支持 .md / .markdown / .txt，单文件上限 256 KiB。普通用户在 QQ 发送的文档仅当轮阅读，不会进入全局库。</p>
<form @submit.prevent="upload"><label>选择文档<input ref="fileInput" type="file" accept=".txt,.md,.markdown" :disabled="uploading" required @change="choose" /></label>
<p v-if="file" class="muted">{{ file.name }} · {{ (file.size / 1024).toFixed(1) }} KiB</p>
<div class="library-options"><label class="check"><input v-model="external" type="checkbox" :disabled="uploading" />允许聊天模型读取</label><label class="check"><input v-model="enhance" type="checkbox" :disabled="uploading" />启用 LLM 切片背景摘要增强（消耗 summary 模型，适合无标题长文）</label></div>
<t-button type="submit" theme="primary" :loading="uploading" :disabled="!file">上传到知识库</t-button></form></section>
<section class="card"><div class="card-header"><h2>公开事实（BOT_PUBLIC）</h2><router-link to="/memories">前往记忆管理</router-link></div><p class="muted">简短的公开事实可在记忆管理中维护。</p></section>
<section class="card"><h2>已入库知识文档</h2><DataTable :rows="rows" :columns="columns"><template #external_allowed="{ row }"><span class="pill">{{ row.external_allowed ? '允许读取' : '禁止读取' }}</span></template><template #actions="{ row }"><t-button size="small" variant="text" @click="showChunks(row)">查看切片</t-button><t-button size="small" variant="text" @click="update(row)">{{ row.external_allowed ? '禁止模型读取' : '允许模型读取' }}</t-button><t-button size="small" variant="text" theme="danger" @click="update(row, true)">删除</t-button></template></DataTable></section>
<section v-if="preview" class="card"><div class="card-header"><h2>{{ preview.name }} · 切片预览</h2><t-button variant="text" @click="preview = undefined; previewRequest++">关闭预览</t-button></div><p v-if="previewBusy" class="muted">正在读取切片…</p><p v-else-if="previewError" role="alert" class="error">{{ previewError }} <button class="link" @click="showChunks(preview)">重试</button></p><p v-else-if="!chunks.length" class="muted">暂无切片。</p><article v-for="chunk in chunks" :key="chunk.chunk_index" class="library-chunk"><div class="toolbar"><span class="pill">切片 {{ chunk.chunk_index }}</span><span>{{ chunk.heading_path || '正文' }}</span></div><p v-if="chunk.context_summary" class="library-summary">背景摘要：{{ chunk.context_summary }}</p><pre>{{ chunk.body }}</pre></article></section>
</template>
<style scoped>
.library-options { display: grid; gap: 12px; margin: 20px 0; }
.library-chunk { padding: 20px 0; border-top: 1px solid var(--border); }
.library-chunk pre { white-space: pre-wrap; overflow-wrap: anywhere; font: inherit; line-height: 1.8; }
.library-summary { padding: 12px; background: var(--surface); border-radius: 8px; }
</style>
