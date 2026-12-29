<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref } from 'vue'
import { MessagePlugin, Popconfirm as TPopconfirm, Alert as TAlert } from 'tdesign-vue-next'
import { gatewayAPI, type GatewayCircuit, type GatewayPlatform, type GatewayRegistration } from '../api'
import { optionLabel, optionValue } from '../components/pluginSchema'
import GatewayBindings from './GatewayBindings.vue'
import GatewayTests from './GatewayTests.vue'

const preset = ref('bilibili')
const presets = ['bilibili', 'douyin', 'tieba'].map(value => ({ value, label: value }))
presets.push({ value: 'custom', label: '自定义平台' })
const known = {
  'bilicat.v1': ['im.receive', 'dm.text', 'dm.video', 'dm.video.native', 'dm.delivery', 'dm.verify', 'video.inspect', 'video.comments', 'video.danmaku', 'relation', 'video.popular', 'video.recommend', 'admin.reset'],
  'channel.v1': ['im.receive', 'im.send_text', 'im.get_delivery', 'content.inspect', 'content.browse', 'admin.reset_circuit'],
}
const numeric = [
  ['dm_reply_max_chars', '私信单条回复字数上限', 50, 4000],
  ['browse_runs_per_day', '每日巡航次数', 1, 24],
  ['browse_interval_minutes', '固定巡航间隔（分钟）', 0, 1440],
  ['browse_items_per_run', '每次巡航抓取条数', 1, 10],
  ['window_start_hour', '活跃时段开始（北京时间）', 0, 23],
  ['window_end_hour', '活跃时段结束（北京时间）', 0, 24],
] as const
type Field = { key: string; type: string; label?: string; options?: unknown[]; default?: unknown; min?: number; max?: number }
function draft(p: GatewayPlatform) {
  const schema = p.browse_schema
  const fields: Field[] = Array.isArray(schema) && schema.every(f => f?.key && ['list', 'select', 'boolean', 'number', 'string'].includes(f.type)
    && (f.type !== 'select' || Array.isArray(f.options))) ? schema : []
  const values: Record<string, any> = { ...p.settings.browse_options }
  for (const f of fields) {
    values[f.key] ??= f.default
    if (f.type === 'list' && Array.isArray(values[f.key])) values[f.key] = values[f.key].join(', ')
  }
  return {
    p, name: p.display_name, fields, values, json: JSON.stringify(values, null, 2), settings: { ...p.settings },
    enabled: p.enabled, grants: [...p.granted_capabilities],
    choices: [...new Set([...known[p.protocol], ...(p.advertised_capabilities || []), ...p.granted_capabilities])],
  }
}
type Draft = ReturnType<typeof draft>
function options(d: Draft) {
  if (!d.fields.length) {
    let value
    try { value = JSON.parse(d.json.trim() || '{}') } catch { throw new Error('巡航选项的 JSON 格式有误') }
    if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('巡航选项须为 JSON 对象')
    return value
  }
  const result = { ...d.values }
  for (const f of d.fields) {
    if (f.type === 'list') result[f.key] = String(result[f.key] ?? '').split(/[,，\n]/).map(s => s.trim()).filter(Boolean)
  }
  return result
}
const rows = ref<Draft[]>([])
const loading = ref(false), error = ref(''), pending = ref(new Set<string>())
const registration = ref<GatewayRegistration>({ platform: 'bilibili', protocol: 'bilicat.v1', account_id: '', display_name: '' })
const creating = ref(false), token = ref(''), endpoint = ref('')
function selectPlatform(value: string) {
  registration.value.platform = value === 'custom' ? '' : value
  registration.value.protocol = value === 'bilibili' ? 'bilicat.v1' : 'channel.v1'
}
function showToken(value: string, protocol: string) {
  endpoint.value = path(protocol)
  token.value = value
}
async function copy(value: string) {
  try { await navigator.clipboard.writeText(value); MessagePlugin.success('已复制') }
  catch { MessagePlugin.error('无法访问剪贴板，请手动复制') }
}
function date(value?: string | null) { return value ? new Date(value).toLocaleString('zh-CN') : '—' }
async function load() {
  loading.value = true
  error.value = ''
  try { rows.value = (await gatewayAPI.list()).platforms.map(draft) }
  catch (e) { error.value = (e as Error).message }
  finally { loading.value = false }
}
async function run(id: string, action: () => Promise<void>) {
  if (pending.value.has(id)) return
  pending.value.add(id)
  try { await action() }
  catch (e) { MessagePlugin.error((e as Error).message) }
  finally { pending.value.delete(id) }
}
function create() {
  return run('new', async () => {
    const result = await gatewayAPI.create(registration.value)
    rows.value.unshift(draft(result.platform))
    creating.value = false
    registration.value.account_id = registration.value.display_name = ''
    showToken(result.token, result.platform.protocol)
  })
}
function refreshTests(d: Draft) {
  return run(d.p.id, () => refreshPlatform(d))
}
function updateHealth(d: Draft) {
  return update(d, () => gatewayAPI.testHealth(d.p.id), '健康探测完成')
}
async function refreshPlatform(d: Draft, grants = false) {
  const fresh = (await gatewayAPI.list()).platforms.find(p => p.id === d.p.id)
  if (fresh) {
    d.p = fresh
    if (grants) { d.grants = [...fresh.granted_capabilities]; d.enabled = fresh.enabled }
  }
}
function update(d: Draft, action: () => Promise<unknown>, message: string, grants = false) {
  return run(d.p.id, async () => {
    try { await action(); if (message) MessagePlugin.success(message) }
    finally { await refreshPlatform(d, grants) }
  })
}
function save(d: Draft) {
  return run(d.p.id, async () => {
    const saved = await gatewayAPI.settings(d.p.id, { ...d.settings, display_name: d.name, browse_options: options(d) })
    // Keep unsaved changes on the independent grants tab.
    Object.assign(d, draft(saved), { grants: d.grants, enabled: d.enabled })
    MessagePlugin.success('配置已保存')
  })
}
function browse(d: Draft) {
  return update(d, async () => {
    const result = await gatewayAPI.browse(d.p.id)
    const summary = '已抓取 ' + result.fetched + ' 条，新增见闻 ' + result.added + ' 条'
    if (result.status === 'partial') MessagePlugin.warning(summary + '，视频取证不完整（' + result.reason + '）')
    else MessagePlugin.success(summary)
  }, '')
}
function rotate(d: Draft) {
  return update(d, async () => showToken((await gatewayAPI.rotate(d.p.id)).token, d.p.protocol), '')
}
const tabs = ['基础与配置', '能力授权', '功能测试', '健康与熔断', '连接凭据与管理']
const tab = ref(0), d = ref<Draft>()
function manage(row: Draft) {
  d.value = row
  tab.value = 0
}
const stats = computed(() => ({
  已接入平台: rows.value.length,
  当前在线: rows.value.filter(({ p }) => p.online).length,
  已启用私信: rows.value.filter(({ p }) => p.enabled && p.settings.dm_enabled).length,
  已启用巡航: rows.value.filter(({ p }) => p.enabled && p.settings.browse_enabled).length,
}))
function path(protocol: string) { return protocol === 'bilicat.v1' ? '/bilicat/v1/ws' : '/gateway/v1/ws' }
function protocolLabel(protocol: string) { return (protocol === 'bilicat.v1' ? 'Sera · ' : '通用协议 · ') + protocol }
function canBrowse(p: GatewayPlatform) {
  return p.enabled && p.effective_capabilities.some(c => p.protocol === 'bilicat.v1' ? c === 'video.popular' || c === 'video.recommend' : c === 'browse_feed' || c === 'content.browse')
}
function tripped(state: string) { return state === 'open' || state === 'half_open' }
function health(p: GatewayPlatform) {
  if (!p.online) return { label: '离线', tone: '' }
  const { state, auth, circuits } = p.health_json || {}
  const trippedCircuit = circuits?.some(c => tripped(c.state))
  const healthy = ['ok', 'ready', 'healthy', 'online'].includes(state || '')
  const authIssue = auth && !['ok', 'ready', 'authenticated'].includes(auth)
  return {
    label: [state || '未上报', authIssue && '认证 ' + auth, trippedCircuit && '存在熔断'].filter(Boolean).join(' · '),
    tone: trippedCircuit || authIssue ? 'bad' : healthy ? 'good' : state ? 'warn' : '',
  }
}
const capabilities: Record<string, [string, string]> = {
  'im.receive': ['接收私信', '接收客户端转发的新消息'],
  'dm.text': ['发送私信', '向对话方发送文字回复'],
  'dm.video': ['分享视频', '发送原生视频卡片'],
  'dm.video.native': ['分享视频（旧版）', '兼容旧版客户端'],
  'dm.delivery': ['发送对账', '查询私信送达结果'],
  'dm.verify': ['回复复核', '核对会话中实际发送的回复'],
  'video.popular': ['热门视频', '读取 B 站热门榜单'],
  'video.recommend': ['推荐视频', '读取 B 站首页推荐'],
  'video.inspect': ['视频内容取证', '读取视频详情和内容摘要'],
  'video.comments': ['读取热评', '查看视频热门评论'],
  'video.danmaku': ['弹幕抽样', '抽取部分弹幕了解观众反馈'],
  relation: ['关系查询', '查看账号与对方的关注关系'],
  browse_feed: ['公开内容巡航', '获取公开推荐内容'],
  'admin.reset': ['熔断复位', '允许管理员请求恢复受限操作'],
  'content.inspect': ['内容详情', '读取公开帖子或视频信息'],
}
capabilities['im.send_text'] = capabilities['dm.text']
capabilities['im.get_delivery'] = capabilities['dm.delivery']
capabilities['content.browse'] = capabilities.browse_feed
capabilities['admin.reset_circuit'] = capabilities['admin.reset']
const buckets: Record<string, string> = {
  auth: '登录认证', 'dm.read': '私信读取', 'dm.write': '私信发送', relation: '关系查询',
  'video.view': '视频详情', 'video.recommend': '视频推荐流', 'video.popular': '热门视频', conclusion: '视频总结', subtitle: '字幕读取', comment: '评论读取',
  danmaku: '弹幕读取', 'dynamic.write': '动态发布', browse: '公开巡航', global: '全局',
}
const states: Record<string, string> = { open: '已熔断', half_open: '半开', closed: '正常' }
const clock = ref(Date.now())
let timer: ReturnType<typeof setInterval>
onMounted(() => { timer = setInterval(() => { clock.value = Date.now() }, 1000) })
onBeforeUnmount(() => clearInterval(timer))
function circuitStatus(c: GatewayCircuit) {
  if (c.state === 'open' && c.until && Date.parse(c.until) <= clock.value) return '等待下次请求探测'
  return states[c.state] || c.state
}
function browseStatus(status?: string) {
  if (status?.startsWith('partial:')) return '部分成功，视频取证不完整（' + status.slice(8) + '）'
  return status || '暂无记录'
}
function saveGrants(d: Draft) {
  return update(d, () => gatewayAPI.grants(d.p.id, d.grants, d.enabled), '授权已保存', true)
}
function reset(d: Draft, c: GatewayCircuit) {
  return update(d, () => gatewayAPI.reset(d.p.id, c), '已请求复位')
}
function disable(d: Draft) {
  return update(d, () => gatewayAPI.disable(d.p.id), '平台已解绑', true)
}
onMounted(load)
</script>

<template>
  <div class="page-heading">
    <div><h1>多平台网关</h1><p class="muted">管理客户端连接、私信与公开内容巡航。</p></div>
    <div class="actions">
      <t-button variant="outline" :loading="loading" :disabled="!!pending.size" @click="load">刷新</t-button>
      <t-button :disabled="loading" @click="creating = true">新增接入平台</t-button>
    </div>
  </div>
  <t-alert v-if="error" theme="error" :message="error" />
  <div class="stats"><div v-for="(count, title) in stats" :key="title" class="card stat"><div><span class="muted">{{ title }}</span><strong>{{ count }}</strong></div></div></div>
  <section v-if="!error && !loading && !rows.length" class="card empty">
    <h2>还没有接入平台</h2><p class="muted">新增平台后，将一次性 Token 配置到对应客户端。</p>
  </section>

  <p v-if="loading && !rows.length" class="card empty" role="status">正在读取平台…</p>
  <div class="platforms">
    <article v-for="row in rows" :key="row.p.id" class="card platform">
      <div class="actions">
        <h2>{{ row.p.display_name || row.p.platform }}</h2>
        <span class="pill">{{ row.p.platform }}</span>
        <t-tag :theme="row.p.online ? 'success' : 'default'">{{ row.p.online ? '在线' : '离线' }}</t-tag>
        <t-tag :theme="row.p.enabled ? 'primary' : 'warning'">{{ row.p.enabled ? '已启用' : '已停用' }}</t-tag>
      </div>
      <div class="muted">{{ protocolLabel(row.p.protocol) }} · 账号 {{ row.p.account_id }}</div>
      <div class="facts">
        <span>最近在线<br>{{ date(row.p.last_seen_at) }}</span>
        <span>生效能力<br>{{ row.p.effective_capabilities.length }} 项</span>
        <span>健康状态<br><span class="pill" :class="health(row.p).tone">{{ health(row.p).label }}</span></span>
      </div>
      <div class="actions">
        <t-button :disabled="loading" @click="manage(row)">管理配置</t-button>
        <t-button v-if="canBrowse(row.p)" variant="outline" :disabled="loading || !row.p.online || pending.has(row.p.id)" @click="browse(row)">立即试刷</t-button>
      </div>
    </article>
  </div>
  <GatewayBindings v-if="rows.length" :platforms="rows.map(r => r.p)" />
  <t-drawer :visible="!!d" :header="d?.p.display_name || d?.p.platform" size="720px" :footer="false" @update:visible="!$event && (d = undefined)">
    <template v-if="d">
      <div class="tabs">
        <button v-for="(title, i) in tabs" :key="title" :class="{ active: tab === i }" @click="tab = i">{{ title }}</button>
      </div>
      <fieldset :disabled="pending.has(d.p.id)">
        <div v-if="tab === 0 || tab === 4" class="connection">
          <div v-if="tab === 0" class="facts">
            <span>平台标识<br>{{ d.p.platform }}</span><span>账号 ID<br>{{ d.p.account_id }}</span><span>接入协议<br>{{ protocolLabel(d.p.protocol) }}</span>
          </div>
          <div class="actions">反向 WebSocket 路径 <code>{{ path(d.p.protocol) }}</code>
            <t-button size="small" variant="outline" @click="copy(path(d.p.protocol))">复制路径</t-button>
          </div>
        </div>
        <form v-if="tab === 0" class="stack" @submit.prevent="save(d)">
          <div class="field">显示名称<input v-model="d.name" aria-label="显示名称" :placeholder="d.p.platform"></div>
          <div class="line">
            <div>私信自动回复<small>收到私信后，使用本平台账号回复。</small></div>
            <t-switch v-model="d.settings.dm_enabled" aria-label="私信自动回复" />
          </div>
          <div class="line">
            <div>定时公开巡航<small>在活跃时段抓取公开内容。间隔填 0 时按每日次数均分。</small></div>
            <t-switch v-model="d.settings.browse_enabled" aria-label="定时公开巡航" />
          </div>
          <div class="form-grid">
            <div v-for="[key, title, min, max] in numeric" :key="key" class="field">
              <span>{{ title }} <small>{{ min }}–{{ max }}</small></span>
              <input v-model.number="d.settings[key]" :name="key" :aria-label="title" type="number" required :min="min" :max="max">
            </div>
            <div v-for="f in d.fields" :key="f.key" class="field">
              <span>{{ f.label || f.key }}</span>
              <textarea v-if="f.type === 'list'" v-model="d.values[f.key]" :aria-label="f.label || f.key" placeholder="用逗号或换行分隔" />
              <select v-else-if="f.type === 'select'" v-model="d.values[f.key]" :aria-label="f.label || f.key">
                <option v-for="o in f.options" :key="optionValue(o)" :value="optionValue(o)">{{ optionLabel(o) }}</option>
              </select>
              <t-switch v-else-if="f.type === 'boolean'" v-model="d.values[f.key]" :aria-label="f.label || f.key" />
              <input v-else-if="f.type === 'number'" v-model.number="d.values[f.key]" :aria-label="f.label || f.key" type="number" step="any" :min="f.min" :max="f.max">
              <input v-else v-model="d.values[f.key]" :aria-label="f.label || f.key">
            </div>
          </div>
          <details v-if="!d.fields.length">
            <summary>高级巡航参数（JSON）</summary>
            <small>当前客户端未声明巡航表单项，保持 {} 即可。</small>
            <textarea v-model="d.json" aria-label="高级巡航参数" />
          </details>
          <small>最近巡航 {{ date(d.p.settings.last_browse_at) }} · {{ browseStatus(d.p.settings.last_browse_status) }} · 下次 {{ date(d.p.settings.next_browse_at) }}</small>
          <div class="actions">
            <t-button type="submit" :loading="pending.has(d.p.id)">保存配置</t-button>
            <t-button v-if="canBrowse(d.p)" type="button" variant="outline" :disabled="!d.p.online" @click="browse(d)">立即试刷</t-button>
            <small>试刷使用已保存的配置。</small>
          </div>
        </form>
        <section v-else-if="tab === 1" class="stack">
          <div class="line">启用平台<t-switch v-model="d.enabled" aria-label="启用平台" /></div>
          <div>实际生效能力 = 客户端声明 ∩ 管理员授权<small>可以提前授权。生效能力变化后，客户端需重新连接。</small></div>
          <div v-for="cap in d.choices" :key="cap" class="line">
            <input v-model="d.grants" type="checkbox" :value="cap" :aria-label="capabilities[cap]?.[0] || cap">
            <div class="grow">{{ capabilities[cap]?.[0] || cap }} <code v-if="capabilities[cap]">{{ cap }}</code>
              <small>{{ capabilities[cap]?.[1] || '客户端自定义能力' }}</small>
            </div>
            <span v-if="d.p.effective_capabilities.includes(cap)" class="pill good">生效</span>
            <small v-else>{{ d.p.advertised_capabilities?.includes(cap) ? '已声明' : '未声明' }}</small>
          </div>
          <div><t-button @click="saveGrants(d)">保存授权</t-button></div>
        </section>
        <section v-else-if="tab === 3" class="stack">
          <t-button :disabled="!d.p.online" @click="updateHealth(d)">立即探测健康</t-button>
          <div class="connection facts">
            <span v-for="(value, title) in {运行状态: d.p.health_json?.state, 登录认证: d.p.health_json?.auth, 历史基线: d.p.health_json?.baseline, 待转发事件: d.p.health_json?.pending_events, 待核实写入: d.p.health_json?.unknown_writes}" :key="title">{{ title }}<br>{{ value ?? '—' }}</span>
          </div>
          <h3>熔断状态</h3>
          <small v-if="!d.p.health_json?.circuits?.length">客户端尚未上报熔断状态。</small>
          <div v-for="c in d.p.health_json?.circuits" :key="c.bucket" class="line">
            <div class="grow">{{ buckets[c.bucket] || capabilities[c.bucket]?.[0] || c.bucket }}
              <span :class="['pill', tripped(c.state) ? 'bad' : 'good']">{{ circuitStatus(c) }}</span>
              <small>{{ c.bucket }} · {{ c.reason || '无异常说明' }} <span v-if="c.until">允许探测 {{ date(c.until) }}</span></small>
            </div>
            <t-button v-if="tripped(c.state)" variant="outline" @click="reset(d, c)">复位熔断</t-button>
          </div>
        </section>
        <section v-else-if="tab === 4" class="stack">
          <div class="line">
            <div>连接凭据<small>轮换后旧 Token 立即失效，请同步更新客户端配置。</small></div>
            <t-popconfirm content="旧 Token 将立即失效，确定轮换？" @confirm="rotate(d)"><t-button variant="outline">轮换 Token</t-button></t-popconfirm>
          </div>
          <div class="line">
            <div>停用平台<small>断开客户端连接并作废凭据，保留历史记录。</small></div>
            <t-popconfirm content="确定停用并解绑此平台？" @confirm="disable(d)"><t-button variant="outline" theme="danger">停用解绑</t-button></t-popconfirm>
          </div>
        </section>
      </fieldset>
    </template>
    <KeepAlive :max="1">
      <GatewayTests v-if="d && tab === 2" :key="d.p.id" :p="d.p" :can-browse="canBrowse(d.p)"
        :disabled="pending.has(d.p.id)" @copy="copy" @refresh="d && refreshTests(d)" />
    </KeepAlive>
  </t-drawer>
  <t-dialog v-model:visible="creating" header="新增接入平台" :confirm-loading="pending.has('new')" @confirm="create">
    <div class="stack">
      <div class="field">平台标识
        <select v-model="preset" aria-label="平台标识" @change="selectPlatform(preset)">
          <option v-for="item in presets" :key="item.value" :value="item.value">{{ item.label }}</option>
        </select>
        <input v-if="preset === 'custom'" v-model="registration.platform" placeholder="2–32 位小写字母、数字、下划线或短横线">
      </div>
      <div class="field">接入协议<select v-model="registration.protocol" aria-label="接入协议">
        <option value="bilicat.v1">Sera · bilicat.v1</option><option value="channel.v1">通用协议 · channel.v1</option>
      </select></div>
      <div class="field">平台账号<input v-model="registration.account_id" aria-label="平台账号"></div>
      <div class="field">显示名称<input v-model="registration.display_name" aria-label="显示名称" placeholder="选填"></div>
    </div>
  </t-dialog>
  <t-dialog :visible="!!token" header="接入凭据（仅显示一次）" :footer="false" @close="token = ''">
    <p>请保存 Bearer Token 并在客户端配置 WebSocket 路径 {{ endpoint }}</p>
    <textarea :value="token" readonly /><t-button @click="copy(token)">复制 Token</t-button>
  </t-dialog>
</template>

<style scoped>
.page-heading, .line, .facts { flex-wrap: wrap }
.platforms { margin-bottom: 22px; display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 400px), 1fr)); gap: 18px }
.platform, .stack, .field, .connection { display: grid; gap: 16px; min-width: 0; overflow-wrap: anywhere }
.platform, h2, h3 { margin: 0 }
.platform .facts, .line { border-bottom: 1px solid var(--border); padding-bottom: 14px }
.facts, .line { display: flex; align-items: center; justify-content: space-between; gap: 12px }
.facts, code { font-size: 13px }
.grow { flex: 1 }
.tabs { width: 100%; margin-bottom: 18px }
.tabs button { padding: 8px 10px; flex: 1 0 auto }
fieldset { padding: 0; border: 0; margin: 0; min-width: 0 }
.connection { padding: 16px; background: var(--bg); border-radius: 8px; margin-bottom: 16px }
.field { gap: 6px; align-content: start }
small, code { color: var(--muted) }
div > small, details small { display: block; margin-top: 4px }
textarea { width: 100% }
summary { cursor: pointer; color: var(--primary) }
@media (max-width: 540px) {
  .platform { padding: 14px }
}
</style>
