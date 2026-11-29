<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { Upload } from 'lucide-vue-next'
import { api, post } from '../api'
import DataTable from '../components/DataTable.vue'
const rows = ref<any[]>([]), friend = ref(''), external = ref(true), file = ref<File>(), busy = ref(false), error = ref('')
async function load() { try { rows.value = await api('/api/admin/library') } catch (e: any) { error.value = e.message } }
function choose(e: Event) { file.value = (e.target as HTMLInputElement).files?.[0] }
async function upload() { if (!file.value) return; busy.value = true; const form = new FormData(); form.append('file', file.value); form.append('friend', friend.value); form.append('external_allowed', String(external.value)); try { await api('/api/admin/library/upload', { method: 'POST', body: form }); MessagePlugin.success('资料已上传'); await load() } catch (e: any) { MessagePlugin.error(e.message) } finally { busy.value = false } }
async function update(row: any, remove = false) { try { await post('/api/admin/library/update', { id: row.id, external_allowed: !row.external_allowed, delete: remove }); await load() } catch (e: any) { MessagePlugin.error(e.message) } }
onMounted(load)
</script>
<template><div class="page-heading"><div><h1>资料库</h1><p>给聊天添加公开资料，或只与某一位好友分享。</p></div></div><p class="error">{{ error }}</p><section class="card"><h2>上传资料</h2><form @submit.prevent="upload"><div class="toolbar"><input type="file" accept=".txt,.md,.markdown" required @change="choose" /><input v-model="friend" placeholder="好友 QQ，留空为全局公开" /><label class="check"><input v-model="external" type="checkbox" />允许聊天模型读取</label><t-button type="submit" :loading="busy"><Upload :size="15" />上传</t-button></div><small class="muted">TXT / Markdown，最大 16 KiB。好友临时资料保留 3 天，仅在该好友私聊中按相关性使用。</small></form></section><section class="card"><DataTable :rows="rows" :columns="[{ key: 'name', label: '文件' }, { key: 'scope', label: '范围' }, { key: 'owner_id', label: '所属好友' }, { key: 'external_allowed', label: '模型读取' }, { key: 'expires_at', label: '到期时间' }]"><template #actions="{ row }"><t-button size="small" variant="text" @click="update(row)">{{ row.external_allowed ? '暂停读取' : '允许读取' }}</t-button><t-button size="small" theme="danger" variant="text" @click="update(row, true)">删除</t-button></template></DataTable></section></template>
