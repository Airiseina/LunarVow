<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { ImagePlus } from 'lucide-vue-next'
import { api, post } from '../api'
const state = ref<any>({ rows: [], config: { auto_collect: true, auto_send: true } }), tag = ref(''), description = ref(''), file = ref<File>(), error = ref(''), busy = ref(false)
const scope = reactive({ Kind: 'group', Target: '', Send: false })
async function load() { try { state.value = await api('/api/admin/stickers'); for (const row of state.value.rows || []) row.Tag = (row.Tags || []).join(' ') } catch (e: any) { error.value = e.message } }
async function upload() { if (!file.value) return; busy.value = true; const data = new FormData(); data.append('file', file.value); data.append('kind', 'public'); data.append('tag', tag.value); data.append('description', description.value); try { await api('/api/admin/stickers/upload', { method: 'POST', body: data }); MessagePlugin.success('图片已收录，等待视觉识别'); await load() } catch (e: any) { MessagePlugin.error(e.message) } finally { busy.value = false } }
async function update(row: any, revoke = false) { try { await post('/api/admin/stickers/update', { ID: row.ID, Tag: row.Tag, Description: row.Description, Revoke: revoke }); await load() } catch (e: any) { MessagePlugin.error(e.message) } }
async function setScope() { try { await post('/api/admin/stickers/scope', scope); MessagePlugin.success('会话例外已保存') } catch (e: any) { MessagePlugin.error(e.message) } }
async function setConfig() { try { await post('/api/admin/stickers/config', state.value.config); MessagePlugin.success('全局设置已生效') } catch (e: any) { MessagePlugin.error(e.message); await load() } }
function choose(e: Event) { file.value = (e.target as HTMLInputElement).files?.[0] }
onMounted(load)
</script>
<template>
<div class="page-heading"><div><h1>表情收藏</h1><p>高分群和好友私聊自动收录候选，视觉识别后的通用表情在所有会话共享。</p></div></div>
<p class="error">{{ error }}</p>
<section class="card"><h2>全局表情池</h2><div class="toolbar"><label class="check"><input v-model="state.config.auto_collect" type="checkbox" @change="setConfig" />自动收录候选</label><label class="check"><input v-model="state.config.auto_send" type="checkbox" @change="setConfig" />聊天自动配图</label></div><p class="muted">真人生活照、隐私截图和非表情图会自动排除。保留 GIF 动画。</p></section>
<section class="card"><h2>会话发送例外</h2><div class="toolbar"><select v-model="scope.Kind"><option value="group">群聊</option><option value="dm">私聊</option></select><input v-model="scope.Target" placeholder="群号或好友 QQ" /><label class="check"><input v-model="scope.Send" type="checkbox" />允许发送表情</label><t-button variant="outline" @click="setScope">保存例外</t-button></div></section>
<section class="card"><form @submit.prevent="upload"><div class="form-grid"><label>图片<input type="file" accept="image/png,image/jpeg,image/gif" required @change="choose" /></label><label>自由标签<input v-model="tag" required placeholder="庆祝 撒花 开心（空格或逗号分隔）" /></label><label>画面描述<input v-model="description" maxlength="500" placeholder="小猫举着礼花筒开心庆祝" /></label></div><t-button type="submit" :loading="busy"><ImagePlus :size="16" />上传公共素材</t-button></form></section>
<div class="sticker-grid"><article v-for="row in state.rows" :key="row.ID" class="card sticker-item"><div class="sticker-image"><img v-if="row.HasImage" :src="`/api/admin/stickers/${row.ID}/image`" :alt="row.Description || row.Tag" loading="lazy" /><span v-else class="muted">{{ row.State === 'revoked' ? '已撤回' : '等待采集' }}</span></div><div class="sticker-meta"><div class="toolbar"><span class="pill">{{ row.Scope }}</span><small class="muted">#{{ row.ID }} · {{ row.StorageBackend }}</small></div><p>{{ row.State }} <small class="muted">{{ row.VisionState }}</small></p><input v-model="row.Tag" :disabled="row.State === 'revoked'" placeholder="自由标签，空格或逗号分隔" /><input v-model="row.Description" :disabled="row.State === 'revoked'" maxlength="500" placeholder="画面描述" /><div class="actions" style="margin-top:10px"><t-button size="small" variant="text" :disabled="row.State === 'revoked'" @click="update(row)">保存标签与描述</t-button><t-button size="small" theme="danger" variant="text" :disabled="row.State === 'revoked'" @click="update(row, true)">撤回</t-button></div></div></article></div><div v-if="!state.rows.length" class="card empty">还没有收藏的表情</div>
</template>
