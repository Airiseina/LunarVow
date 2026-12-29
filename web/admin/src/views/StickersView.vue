<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { ImagePlus } from 'lucide-vue-next'
import { api, post } from '../api'

const state = ref<any>({
  rows: [],
  scopes: [],
  send_media_env: false,
  effective_send: false,
  ready_count: 0,
  config: {
    auto_collect: true,
    auto_send: true,
    min_taste_score: 7,
    max_items: 300,
    daily_auto_limit: 20,
    max_per_message: 3,
    patrol_enabled: true,
    patrol_interval_days: 14,
    patrol_batch_size: 15,
    last_patrol_at: null,
  },
})
const filter = ref('')
const drafts = reactive<Record<string, { Tag: string; Description: string }>>({})
const visibleRows = computed(() => {
  const query = filter.value.trim().toLowerCase()
  return (state.value.rows || []).filter((row: any) =>
    [row.ID, row.Tag, row.Description, row.Scope, row.State].join(' ').toLowerCase().includes(query))
})
const expanded = reactive(new Set<string>())
function toggleEditor(row: any) {
  if (expanded.delete(row.ID)) return
  drafts[row.ID] ??= { Tag: row.Tag, Description: row.Description }
  expanded.add(row.ID)
}
const tag = ref('')
const description = ref('')
const file = ref<File>()
const error = ref('')
const busy = ref(false)
const scope = reactive({ Kind: 'group', Target: '', Send: false })

const sendStatus = computed(() => {
  if (!state.value.send_media_env) {
    return {
      theme: 'error' as const,
      title: '当前未开启表情发送（部署总开关关闭）',
      detail: '请在服务器 .env 中设置 LUNARVOW_QQ_SEND_MEDIA=true 并重启 bot，否则即使勾选下方「聊天自动配图」也不会发送表情。',
    }
  }
  if (!state.value.config?.auto_send) {
    return {
      theme: 'warning' as const,
      title: '当前已暂停表情发送（全局开关关闭）',
      detail: '部署开关已开启，但下方「聊天自动配图」未勾选；勾选后即可生效。',
    }
  }
  if (!state.value.ready_count) {
    return {
      theme: 'warning' as const,
      title: '发送开关已开，但暂无可用表情素材',
      detail: '请手工上传表情，或在「星奈见闻」抓取/聊天自动收录至少 1 张就绪（ready）表情。',
    }
  }
  return {
    theme: 'success' as const,
    title: `表情发送已生效（当前可用 ${state.value.ready_count} 张）`,
    detail: '满足部署开关 + 全局自动配图 + 可用素材；同会话默认冷却 2 分钟（对方明确要图或纯表情回应时不受限）。',
  }
})

async function patrol() {
  try {
    await post('/api/admin/triggers', { kind: 'sticker_patrol' })
    MessagePlugin.success('已排队巡视，请在后台任务查看结果')
  } catch (e: any) {
    MessagePlugin.error(e.message)
  }
}

async function load() {
  try {
    state.value = await api('/api/admin/stickers')
    for (const row of state.value.rows || []) row.Tag = (row.Tags || []).join(' ')
    error.value = ''
  } catch (e: any) {
    error.value = e.message
  }
}

async function upload() {
  if (!file.value) return
  busy.value = true
  const data = new FormData()
  data.append('file', file.value)
  data.append('kind', 'public')
  data.append('tag', tag.value)
  data.append('description', description.value)
  try {
    await api('/api/admin/stickers/upload', { method: 'POST', body: data })
    MessagePlugin.success('手工图片已入库，可直接使用')
    await load()
  } catch (e: any) {
    MessagePlugin.error(e.message)
  } finally {
    busy.value = false
  }
}

async function update(row: any, revoke = false) {
  try {
    await post('/api/admin/stickers/update', { ID: row.ID, ...(drafts[row.ID] || { Tag: row.Tag, Description: row.Description }), Revoke: revoke })
    expanded.delete(row.ID)
    delete drafts[row.ID]
    await load()
  } catch (e: any) {
    MessagePlugin.error(e.message)
  }
}

async function setScope() {
  if (!scope.Target.trim()) {
    MessagePlugin.warning('请填写群号或好友 QQ')
    return
  }
  try {
    await post('/api/admin/stickers/scope', scope)
    MessagePlugin.success('会话例外已保存')
    scope.Target = ''
    await load()
  } catch (e: any) {
    MessagePlugin.error(e.message)
  }
}

async function removeScope(item: { kind: string; target: string }) {
  try {
    await post('/api/admin/stickers/scope', { Kind: item.kind, Target: item.target, Delete: true })
    MessagePlugin.success('已恢复该会话默认设置')
    await load()
  } catch (e: any) {
    MessagePlugin.error(e.message)
  }
}

async function setConfig() {
  try {
    await post('/api/admin/stickers/config', state.value.config)
    MessagePlugin.success('全局设置已生效')
    await load()
  } catch (e: any) {
    MessagePlugin.error(e.message)
    await load()
  }
}

function choose(e: Event) {
  file.value = (e.target as HTMLInputElement).files?.[0]
}

onMounted(load)
</script>

<template>
  <div class="page-heading">
    <div>
      <h1>表情收藏</h1>
      <p>高分群、好友私聊与自主上网见闻自动收录表情，视觉识别后的通用表情在所有会话共享。</p>
    </div>
    <span class="pill">{{ state.effective_send ? '表情发送已生效' : '表情发送未生效' }}</span>
  </div>
  <p class="error">{{ error }}</p>

  <div class="toolbar">
    <input v-model="filter" type="search" aria-label="筛选表情" placeholder="按标签、描述、状态或 ID 筛选" />
    <span class="muted">{{ visibleRows.length }} 张</span>
  </div>
  <div class="sticker-grid">
    <article v-for="row in visibleRows" :key="row.ID" class="card sticker-item">
      <div class="sticker-image">
        <img v-if="row.HasImage" :src="`/api/admin/stickers/${row.ID}/image`" :alt="row.Description || row.Tag" loading="lazy" />
        <span v-else class="muted">等待采集</span>
      </div>
      <div class="sticker-meta">
        <div class="toolbar">
          <span class="pill">{{ row.Scope }}</span>
          <small class="muted">#{{ row.ID }} · {{ row.StorageBackend }}</small>
        </div>
        <p :title="row.TasteReason"><span class="pill">{{ row.IsManual ? '手工收藏' : '品味分 ' + row.TasteScore + '/10' }}</span> · 使用 {{ row.UseCount }} 次</p>
        <p v-if="row.TasteReason" class="muted">{{ row.TasteReason }}</p>
        <p>{{ row.State }} <small class="muted">{{ row.VisionState }}</small></p>
        <p>{{ row.Tag }}</p>
        <button class="editor-toggle" :aria-expanded="expanded.has(row.ID)" @click="toggleEditor(row)">
          {{ expanded.has(row.ID) ? '收起编辑' : '编辑标签与描述' }}
        </button>
        <template v-if="expanded.has(row.ID)">
          <label>自由标签<input v-model="drafts[row.ID]!.Tag" placeholder="空格或逗号分隔" /></label>
          <label>画面描述<input v-model="drafts[row.ID]!.Description" maxlength="500" /></label>
          <div class="actions" style="margin-top: 10px">
            <t-button size="small" variant="text" @click="update(row)">保存标签与描述</t-button>
            <t-button size="small" theme="danger" variant="text" @click="update(row, true)">删除</t-button>
          </div>
        </template>
      </div>
    </article>
  </div>
  <div v-if="!error && !visibleRows.length" class="card empty">{{ filter ? "没有匹配的表情" : "还没有收藏的表情" }}</div>

  <section class="card status-card">
    <t-alert :theme="sendStatus.theme" :title="sendStatus.title" :message="sendStatus.detail" />
    <div class="check-pills">
      <t-tag :theme="state.send_media_env ? 'success' : 'danger'" variant="light">
        部署开关 LUNARVOW_QQ_SEND_MEDIA：{{ state.send_media_env ? '已开启' : '未开启' }}
      </t-tag>
      <t-tag :theme="state.config?.auto_send ? 'success' : 'warning'" variant="light">
        面板「聊天自动配图」：{{ state.config?.auto_send ? '已开启' : '已关闭' }}
      </t-tag>
      <t-tag :theme="state.ready_count > 0 ? 'primary' : 'default'" variant="light">
        就绪可用素材：{{ state.ready_count || 0 }} 张
      </t-tag>
    </div>
  </section>

  <section class="card">
    <h2>全局表情设置</h2>
    <div class="toolbar">
      <label class="check"><input v-model="state.config.auto_collect" type="checkbox" @change="setConfig" />自动收录候选</label>
      <label class="check"><input v-model="state.config.auto_send" type="checkbox" @change="setConfig" />聊天自动配图</label>
      <label>收录品味门槛（1–10 分）<input v-model.number="state.config.min_taste_score" type="number" min="1" max="10" step="1" @change="setConfig" /></label>
      <label>自动收录容量上限（张）<input v-model.number="state.config.max_items" type="number" min="20" max="5000" step="1" @change="setConfig" /></label>
      <label>每日自动入池上限（1–200）<input v-model.number="state.config.daily_auto_limit" type="number" min="1" max="200" step="1" @change="setConfig" /></label>
      <label>单条消息最多采集（1–10）<input v-model.number="state.config.max_per_message" type="number" min="1" max="10" step="1" @change="setConfig" /></label>
    </div>
    <div class="toolbar" style="margin-top: 16px">
      <label class="check"><input v-model="state.config.patrol_enabled" type="checkbox" @change="setConfig" />启用定期低频巡视</label>
      <label>巡视周期（天，1–90）<input v-model.number="state.config.patrol_interval_days" type="number" min="1" max="90" step="1" @change="setConfig" /></label>
      <label>单次巡视张数（5–50）<input v-model.number="state.config.patrol_batch_size" type="number" min="5" max="50" step="1" @change="setConfig" /></label>
      <t-button variant="outline" @click="patrol">立即巡视一次</t-button>
    </div>
    <p class="muted">上次巡视：{{ state.config.last_patrol_at ? new Date(state.config.last_patrol_at).toLocaleString('zh-CN') : '尚未巡视' }}</p>
    <p class="muted">自动候选在内存鉴图通过后才入库，保留 GIF 动画；手工收藏可直接使用，不受自动筛选和巡视淘汰。</p>
  </section>

  <section class="card">
    <h2>会话发送例外</h2>
    <p class="muted">全局「聊天自动配图」开启后，所有已对话过的群和好友<strong>默认都会按需发表情</strong>；这里仅用于对某个特定群或好友设置例外（例如单独禁止某个严肃工作群发表情）。</p>
    <div class="toolbar">
      <select v-model="scope.Kind">
        <option value="group">群聊</option>
        <option value="dm">私聊</option>
      </select>
      <input v-model="scope.Target" placeholder="群号或好友 QQ" />
      <label class="check"><input v-model="scope.Send" type="checkbox" />允许发送表情</label>
      <t-button variant="outline" @click="setScope">保存例外</t-button>
    </div>
    <div v-if="(state.scopes || []).length" class="scope-list">
      <div v-for="item in state.scopes" :key="item.kind + ':' + item.target" class="scope-item">
        <span>
          <t-tag size="small" variant="outline">{{ item.kind === 'group' ? '群聊' : '私聊' }}</t-tag>
          <strong>{{ item.target }}</strong>
          <t-tag size="small" :theme="item.send ? 'success' : 'danger'" variant="light">{{ item.send ? '允许发送' : '禁止发送' }}</t-tag>
        </span>
        <t-button size="small" variant="text" @click="removeScope(item)">恢复默认</t-button>
      </div>
    </div>
    <p v-else class="muted" style="margin-top: 10px">当前无任何会话例外，所有会话均跟随全局设置。</p>
  </section>

  <section class="card">
    <form @submit.prevent="upload">
      <div class="form-grid">
        <label>图片<input type="file" accept="image/png,image/jpeg,image/gif" required @change="choose" /></label>
        <label>自由标签<input v-model="tag" required placeholder="庆祝 撒花 开心（空格或逗号分隔）" /></label>
        <label>画面描述<input v-model="description" maxlength="500" placeholder="小猫举着礼花筒开心庆祝" /></label>
      </div>
      <t-button type="submit" :loading="busy"><ImagePlus :size="16" />上传公共素材</t-button>
    </form>
  </section>

</template>

<style scoped>
.sticker-item { padding: 0; overflow-wrap: anywhere; }
.sticker-grid { margin-bottom: 20px; }
.sticker-meta input { width: 100%; margin-top: 8px; }
.editor-toggle { background: transparent; border: 0; padding: 6px 0; cursor: pointer; color: var(--primary); }
.check-pills { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 12px; }
.scope-list { display: flex; flex-direction: column; gap: 8px; margin-top: 12px; }
.scope-item { display: flex; justify-content: space-between; align-items: center; gap: 12px; padding: 8px 12px; border: 1px solid var(--border); border-radius: 8px; background: var(--soft); }
.scope-item span { display: inline-flex; align-items: center; gap: 8px; }
</style>
