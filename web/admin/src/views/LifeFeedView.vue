<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'

const feeds = ref<any[]>([])
const origin = ref('all')
const origins: Record<string, string> = { all: '全部来源', plugin: '外部插件', surf: '自主上网', gateway: '多平台网关' }
const filteredFeeds = computed(() => feeds.value.filter(f => origin.value === 'all' || (f.origin || 'plugin') === origin.value))
function originLabel(f: any) {
  const meta = f.raw_meta || f.meta
  if (f.origin === 'gateway') return [origins.gateway, meta?.platform, meta?.account_id].filter(Boolean).join(' · ')
  return f.plugin_id || origins[f.origin] || origins.plugin
}
const config = ref<any>({})
const error = ref('')
const saving = ref(false), summarizing = ref(false)
const initialized = ref(false), loading = ref(false)
const rowActions = reactive<Record<number, string>>({})
const harvesting = reactive(new Set<number>())
const harvestReports = reactive<Record<number, any>>({})
const testURL = ref('')
const testingURL = ref(false)
const urlReport = ref<any>(null)

const states: Record<string, { label: string; theme: 'default' | 'primary' | 'success' | 'warning' | 'danger' }> = {
  pending: { label: '待总结', theme: 'default' },
  summarizing: { label: '总结中', theme: 'primary' },
  ready: { label: '已就绪', theme: 'success' },
  discarded: { label: '已丢弃', theme: 'warning' },
  failed: { label: '失败', theme: 'danger' },
}

const outcomeMeta: Record<string, { label: string; theme: 'success' | 'primary' | 'warning' | 'danger' | 'default' }> = {
  sticker_saved: { label: '已入表情库', theme: 'success' },
  avatar_saved: { label: '已入头像池', theme: 'primary' },
  duplicate: { label: '已存在/跳过', theme: 'default' },
  rejected: { label: '审图未通过', theme: 'warning' },
  download_failed: { label: '下载失败', theme: 'danger' },
  vision_failed: { label: '视觉失败', theme: 'danger' },
  skipped: { label: '已跳过', theme: 'default' },
}

let timer: ReturnType<typeof setTimeout> | undefined
let disposed = false

let sequence = 0
async function load() {
  const request = ++sequence
  loading.value = true
  try {
    const v = await api('/api/admin/life-feeds')
    if (disposed || request !== sequence) return
    feeds.value = v.feeds || []
    if (!initialized.value) config.value = v.config || {}
    initialized.value = true
    error.value = ''
  } catch (e: any) {
    if (request === sequence) error.value = e.message
  } finally {
    if (request === sequence) loading.value = false
  }
}

async function save() {
  saving.value = true
  try {
    await api('/api/admin/life-feeds/config', { method: 'PUT', body: JSON.stringify(config.value) })
    MessagePlugin.success('配置已保存')
  } catch (e: any) {
    MessagePlugin.error(e.message)
  } finally {
    saving.value = false
  }
}

function follow(left = 5) {
  if (disposed) return
  if (timer) clearTimeout(timer)
  timer = setTimeout(async () => {
    if (disposed) return
    await load()
    if (left > 1) follow(left - 1)
  }, 2000)
}

async function summarize() {
  summarizing.value = true
  try {
    await post('/api/admin/life-feeds/summarize-now', {})
    MessagePlugin.success('已唤醒见闻总结')
    await load()
    follow()
  } catch (e: any) {
    MessagePlugin.error(e.message)
  } finally {
    summarizing.value = false
  }
}

async function action(id: number, kind: string) {
  rowActions[id] = kind
  try {
    await post('/api/admin/life-feeds/' + id + '/' + kind, {})
    await load()
    if (kind === 'retry') follow()
    MessagePlugin.success(kind === 'retry' ? '已唤醒重新总结' : '操作已完成')
  } catch (e: any) {
    MessagePlugin.error(e.message)
  } finally {
    delete rowActions[id]
  }
}

async function harvestFeed(id: number) {
  harvesting.add(id)
  try {
    const rep = await post('/api/admin/life-feeds/' + id + '/harvest-images', {})
    harvestReports[id] = rep
    await load()
    MessagePlugin.success(`抓图完成：发现 ${rep.found} 张，入表情库 ${rep.saved_stickers} 张，入头像池 ${rep.saved_avatars} 张`)
  } catch (e: any) {
    MessagePlugin.error(e.message)
  } finally {
    harvesting.delete(id)
  }
}

async function runURLTest() {
  if (!testURL.value.trim()) {
    MessagePlugin.warning('请输入一个公开网页 URL')
    return
  }
  testingURL.value = true
  urlReport.value = null
  try {
    const rep = await post('/api/admin/life-feeds/test-url', { url: testURL.value.trim() })
    urlReport.value = rep
    const h = rep.harvest || {}
    MessagePlugin.success(`抓取完成：提取图片 ${rep.images?.length || 0} 张，入表情库 ${h.saved_stickers || 0} 张`)
  } catch (e: any) {
    MessagePlugin.error(e.message)
  } finally {
    testingURL.value = false
  }
}

onMounted(() => load())
onBeforeUnmount(() => {
  disposed = true
  if (timer) clearTimeout(timer)
})
</script>

<template>
  <div class="page-heading">
    <div>
      <p class="kicker">把见闻变成自己的感受</p>
      <h1>星奈见闻</h1>
      <p>插件采集和自主上网带回的片段与图片，在这里消化并可测试收入表情包候选库。</p>
    </div>
    <div class="toolbar">
      <t-button variant="outline" :loading="loading" @click="load()">刷新</t-button>
      <t-button :loading="summarizing" @click="summarize">立即总结一次</t-button>
    </div>
  </div>
  <t-alert v-if="error" theme="error" :message="error" class="notice-alert" />

  <div class="toolbar">
    <t-select v-model="origin" aria-label="见闻来源" style="width: 180px" :options="Object.entries(origins).map(([value, label]) => ({ value, label }))" />
    <span class="muted">{{ filteredFeeds.length }} 条见闻</span>
  </div>
  <p v-if="loading && !initialized" class="card empty" role="status">正在加载见闻…</p>
  <section v-else-if="!error && !filteredFeeds.length && origin !== 'all'" class="card empty">
    <p>当前来源暂无见闻</p>
    <t-button variant="outline" @click="origin = 'all'">查看全部来源</t-button>
  </section>
  <section v-else-if="!error && !filteredFeeds.length" class="card empty">
    <span>✦</span>
    <h2>还没有带回来的见闻</h2>
    <p class="muted">可在「多平台网关」试刷、授权插件上报素材，或到「定时与日程」立即上网。</p>
  </section>

  <section v-for="f in filteredFeeds" :key="f.id" class="card feed-card">
    <div class="feed-heading">
      <div>
        <div class="feed-meta">
          <t-tag :theme="states[f.state]?.theme || 'default'" variant="light">{{ states[f.state]?.label || f.state }}</t-tag>
          <t-tag variant="outline">{{ originLabel(f) }}</t-tag>
          <t-tag :theme="(f.images?.length || 0) > 0 ? 'primary' : 'default'" variant="light">
            {{ (f.images?.length || 0) > 0 ? `含 ${f.images.length} 张图片` : '未提取到图片' }}
          </t-tag>
          <small class="muted">#{{ f.id }}</small>
        </div>
        <h2>{{ f.title || '一条新的见闻' }}</h2>
      </div>
      <div class="interest">
        <strong>{{ f.interest_score ?? '—' }}</strong>
        <small>兴趣分</small>
      </div>
    </div>

    <div v-if="f.tags?.length" class="tags">
      <span v-for="tag in f.tags" :key="tag" class="pill">{{ tag }}</span>
    </div>

    <div v-if="f.summary || f.impression" class="reading-grid">
      <div>
        <p class="section-label">看到了什么</p>
        <p>{{ f.summary || '等待总结' }}</p>
      </div>
      <div class="impression">
        <p class="section-label">星奈的感受</p>
        <p>{{ f.impression || '还没来得及想一想' }}</p>
      </div>
    </div>
    <p v-else class="muted">等待后台结合人设消化这份素材。</p>

    <div v-if="harvestReports[f.id]" class="harvest-box">
      <p class="muted small">
        <strong>抓图诊断结果：</strong>
        发现 {{ harvestReports[f.id].found }} 张 · 下载 {{ harvestReports[f.id].downloaded }} 张 ·
        入表情库 <strong>{{ harvestReports[f.id].saved_stickers }}</strong> 张 ·
        入头像池 <strong>{{ harvestReports[f.id].saved_avatars }}</strong> 张 ·
        重复 {{ harvestReports[f.id].duplicates }} 张 ·
        拒收 {{ harvestReports[f.id].rejected_stickers }} 张 ·
        下载失败 {{ harvestReports[f.id].failed_downloads }} 张
      </p>
      <ul v-if="harvestReports[f.id].items?.length" class="item-report-list">
        <li v-for="(it, idx) in harvestReports[f.id].items" :key="idx">
          <t-tag size="small" :theme="outcomeMeta[it.outcome]?.theme || 'default'" variant="light">{{ outcomeMeta[it.outcome]?.label || it.outcome }}</t-tag>
          <span class="report-reason">{{ it.reason }}<template v-if="it.label"> · 标签：{{ it.label }}</template><template v-if="it.media_id"> · 表情 #{{ it.media_id }}</template></span>
          <a :href="it.url" target="_blank" rel="noopener" class="report-link">{{ it.url }}</a>
        </li>
      </ul>
    </div>

    <div class="feed-footer">
      <details>
        <summary>素材与图片详情（{{ f.images?.length || 0 }} 张图）</summary>
        <p v-if="f.url"><a :href="f.url" target="_blank" rel="noopener">打开原网页</a></p>
        <ul v-if="f.images?.length" class="img-url-list">
          <li v-for="(img, idx) in f.images" :key="idx"><a :href="img" target="_blank" rel="noopener">{{ img }}</a></li>
        </ul>
        <pre>{{ f.text }}</pre>
        <pre>{{ JSON.stringify(f.meta, null, 2) }}</pre>
        <p class="muted">尝试 {{ f.attempts }} 次 · {{ f.promoted_memory_id ? '已沉淀为记忆 #' + f.promoted_memory_id : '尚未晋升长期记忆' }}</p>
      </details>
      <div class="toolbar">
        <t-button
          size="small"
          variant="outline"
          :loading="harvesting.has(f.id)"
          :disabled="(f.images?.length || 0) === 0 && !f.url"
          @click="harvestFeed(f.id)"
        >测试抓图入表情库</t-button>
        <t-button size="small" variant="text" :loading="rowActions[f.id] === 'retry'" :disabled="!!rowActions[f.id] || f.state === 'summarizing'" @click="action(f.id, 'retry')">重新总结</t-button>
        <t-button size="small" variant="text" theme="danger" :loading="rowActions[f.id] === 'discard'" :disabled="!!rowActions[f.id] || f.state === 'summarizing'" @click="action(f.id, 'discard')">丢弃</t-button>
        <t-button size="small" variant="outline" :loading="rowActions[f.id] === 'promote'" :disabled="!!rowActions[f.id] || !f.summary || !!f.promoted_library_at" @click="action(f.id, 'promote')">{{ f.promoted_library_at ? '已加入知识库' : '精选到知识库' }}</t-button>
      </div>
    </div>
  </section>

  <details v-if="initialized" class="card">
    <summary>见闻配置</summary>
    <div class="section-head">
      <div>
        <p class="muted">有长期价值的感受会进入星奈自身记忆；自主上网与插件见闻带回的图片会自动过视觉模型筛选入表情库或头像池。</p>
      </div>
      <t-switch v-model="config.enabled" aria-label="收集见闻" :label="['收集中', '已暂停']" />
    </div>
    <form @submit.prevent="save">
      <div class="form-grid">
        <label>记忆晋升分数<input v-model.number="config.promote_threshold" type="number" min="1" max="10" required /></label>
        <label>每小时总结上限<input v-model.number="config.hourly_summary_limit" type="number" min="1" required /></label>
        <label>原文保留天数<input v-model.number="config.raw_retention_days" type="number" min="1" required /></label>
        <label>主动发言参考条数<input v-model.number="config.chat_context_limit" type="number" min="0" max="20" required /></label>
        <label>形象空间参考条数<input v-model.number="config.profile_context_limit" type="number" min="0" max="20" required /></label>
        <label>每日外部见闻分享上限<input v-model.number="config.external_event_daily_limit" type="number" min="0" max="50" required /></label>
      </div>
      <div class="toolbar form-actions">
        <t-button type="submit" :loading="saving">保存配置</t-button>
        <small class="muted">参考条数或分享上限填 0 可暂停对应引用/触发，修改后保存即可生效</small>
      </div>
    </form>
  </details>

  <details class="card">
    <summary>手动抓图与审图</summary>
    <div class="section-head">
      <div>
        <p class="muted">输入任意公开网页链接，直接测试「网页提图 → 下载校验 → 视觉判表情 → 存入表情库/头像池」全链路并查看逐张诊断结果。</p>
      </div>
    </div>
    <div class="url-test-bar">
      <input v-model="testURL" placeholder="输入公开网页 URL，如 https://..." @keyup.enter="runURLTest" />
      <t-button :loading="testingURL" @click="runURLTest">测试抓取并审图入表情库</t-button>
    </div>
    <div v-if="urlReport" class="harvest-box">
      <p class="muted small">
        <strong>抓取摘要：</strong>
        提取图片 {{ urlReport.images?.length || 0 }} 张 · 下载成功 {{ urlReport.harvest?.downloaded || 0 }} 张 ·
        入表情库 <strong>{{ urlReport.harvest?.saved_stickers || 0 }}</strong> 张 ·
        入头像池 <strong>{{ urlReport.harvest?.saved_avatars || 0 }}</strong> 张 ·
        拒收 {{ urlReport.harvest?.rejected_stickers || 0 }} 张 ·
        失败 {{ urlReport.harvest?.failed_downloads || 0 }} 张
      </p>
      <p v-if="urlReport.text_preview" class="text-preview">{{ urlReport.text_preview }}</p>
      <ul v-if="urlReport.harvest?.items?.length" class="item-report-list">
        <li v-for="(it, idx) in urlReport.harvest.items" :key="idx">
          <t-tag size="small" :theme="outcomeMeta[it.outcome]?.theme || 'default'" variant="light">{{ outcomeMeta[it.outcome]?.label || it.outcome }}</t-tag>
          <span class="report-reason">{{ it.reason }}<template v-if="it.label"> · 标签：{{ it.label }}</template><template v-if="it.media_id"> · 表情 #{{ it.media_id }}</template></span>
          <a :href="it.url" target="_blank" rel="noopener" class="report-link">{{ it.url }}</a>
        </li>
      </ul>
      <p v-else class="muted small">该页面未提取到可用的公开图片 URL。</p>
    </div>
  </details>


</template>

<style scoped>
.kicker { font-size: 11px; color: var(--muted); letter-spacing: 2px; margin-bottom: 8px; }
.section-head, .feed-heading, .feed-footer { display: flex; justify-content: space-between; align-items: flex-start; gap: 20px; }
.section-head h2 { margin-bottom: 6px; }
.form-actions { margin-top: 20px; }
.notice-alert { margin-bottom: 20px; }
.feed-meta { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin-bottom: 14px; }
.feed-heading h2 { font-size: 20px; line-height: 1.5; }
.interest { display: flex; flex-direction: column; align-items: center; min-width: 60px; color: var(--muted); background: var(--soft); padding: 8px 14px; border-radius: 12px; }
.interest strong { font-size: 25px; color: var(--primary); line-height: 1.3; }
.tags { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 20px; }
.reading-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 28px; margin: 18px 0 24px; }
.section-label { font-size: 11px; color: var(--muted); letter-spacing: 1px; margin-bottom: 8px; }
.reading-grid p:last-child { margin-bottom: 0; line-height: 1.9; }
.impression { border-left: 2px solid var(--border); padding-left: 24px; }
.feed-footer { border-top: 1px solid var(--border); padding-top: 18px; align-items: center; }
.feed-footer details { min-width: 0; flex: 1; }
.feed-footer .toolbar { max-width: 100%; flex-wrap: wrap; }
.empty { text-align: center; padding: 48px; }
.empty > span { font-size: 32px; color: var(--primary); }
summary { cursor: pointer; color: var(--muted); }
pre { max-width: 650px; overflow-x: auto; }
.url-test-bar { display: flex; gap: 10px; flex-wrap: wrap; margin-top: 12px; }
.url-test-bar input { flex: 1 1 320px; padding: 8px 12px; border: 1px solid var(--border); border-radius: 8px; background: var(--card, #fff); color: inherit; }
.harvest-box { margin: 14px 0; padding: 12px 14px; background: var(--soft); border: 1px solid var(--border); border-radius: 10px; }
.small { font-size: 12px; }
.text-preview { font-size: 13px; line-height: 1.6; margin: 8px 0; color: var(--muted); }
.item-report-list, .img-url-list { list-style: none; padding: 0; margin: 8px 0 0; display: flex; flex-direction: column; gap: 8px; }
.item-report-list li { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; font-size: 13px; }
.report-reason { flex: 1 1 220px; }
.report-link, .img-url-list a { font-size: 12px; color: var(--primary); word-break: break-all; }
@media (max-width: 760px) {
  .reading-grid { grid-template-columns: 1fr; gap: 20px; }
  .impression { padding-left: 16px; }
  .feed-footer { align-items: flex-start; flex-direction: column; }
  .page-heading, .section-head, .feed-meta { flex-wrap: wrap; }
  .feed-heading > div { min-width: 0; }
  .feed-meta :deep(.t-tag) { max-width: 100%; height: auto; white-space: normal; }
}
</style>
