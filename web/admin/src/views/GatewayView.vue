<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { gatewayAPI, type GatewayPlatform, type GatewayRegistration } from '../api'
import { optionLabel, optionValue } from '../components/pluginSchema'

const preset = ref('bilibili')
const presets = ['bilibili', 'douyin', 'tieba'].map(value => ({ value, label: value }))
presets.push({ value: 'custom', label: '自定义平台' })
const known = {
  'bilicat.v1': ['im.receive', 'dm.text', 'dm.video.native', 'dm.delivery', 'dm.verify', 'video.inspect', 'video.comments', 'video.danmaku', 'relation', 'browse_feed', 'admin.reset'],
  'channel.v1': ['im.receive', 'im.send_text', 'im.get_delivery', 'content.inspect', 'content.browse', 'admin.reset_circuit'],
}
const numeric = [
  ['dm_reply_max_chars', '私信回复上限（字）', 50, 4000],
  ['browse_runs_per_day', '每日巡航次数', 1, 24],
  ['browse_interval_minutes', '固定间隔（分钟，0 按次数）', 0, 1440],
  ['browse_items_per_run', '每次条数', 1, 10],
  ['window_start_hour', '开始时间（时）', 0, 23],
  ['window_end_hour', '结束时间（时）', 0, 24],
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
    p, fields, values, json: JSON.stringify(values, null, 2), settings: { ...p.settings },
    enabled: p.enabled, grants: [...p.granted_capabilities],
    choices: [...new Set([...known[p.protocol], ...(p.advertised_capabilities || []), ...p.granted_capabilities])],
  }
}
type Draft = ReturnType<typeof draft>
function options(d: Draft) {
  if (!d.fields.length) {
    let value
    try { value = JSON.parse(d.json) } catch { throw new Error('巡航选项的 JSON 格式有误') }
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
  endpoint.value = protocol === 'bilicat.v1' ? '/bilicat/v1/ws' : '/gateway/v1/ws'
  token.value = value
}
async function copyToken() {
  try { await navigator.clipboard.writeText(token.value); MessagePlugin.success('已复制 Token') }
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
function update(d: Draft, action: () => Promise<unknown>, message: string, grants = false) {
  return run(d.p.id, async () => {
    try { await action(); if (message) MessagePlugin.success(message) }
    finally {
      const fresh = (await gatewayAPI.list()).platforms.find(p => p.id === d.p.id)
      if (fresh) {
        d.p = fresh
        if (grants) { d.grants = [...fresh.granted_capabilities]; d.enabled = fresh.enabled }
      }
    }
  })
}
function save(d: Draft) {
  return run(d.p.id, async () => {
    d.p = await gatewayAPI.settings(d.p.id, { ...d.settings, browse_options: options(d) })
    MessagePlugin.success('配置已保存')
  })
}
function browse(d: Draft) {
  return update(d, async () => {
    const result = await gatewayAPI.browse(d.p.id)
    MessagePlugin.success('已抓取 ' + result.fetched + ' 条，新增见闻 ' + result.added + ' 条')
  }, '')
}
function rotate(d: Draft) {
  return update(d, async () => showToken((await gatewayAPI.rotate(d.p.id)).token, d.p.protocol), '')
}
onMounted(load)
</script>

<template>
  <div class="page-heading">
    <div><h1>多平台网关</h1><p class="muted">管理客户端连接、私信与公开内容巡航。</p></div>
    <div class="toolbar">
      <t-button variant="outline" :loading="loading" :disabled="!!pending.size" @click="load">刷新</t-button>
      <t-button :disabled="loading" @click="creating = true">新增接入平台</t-button>
    </div>
  </div>
  <t-alert v-if="error" theme="error" :message="error" />
  <section v-else-if="!loading && !rows.length" class="card empty">
    <h2>还没有接入平台</h2><p class="muted">新增平台后，将一次性 Token 配置到对应客户端。</p>
  </section>
  <section v-for="d in rows" :key="d.p.id" class="card platform">
    <div class="line">
      <h2>{{ d.p.display_name || d.p.platform }}</h2>
      <t-tag :theme="d.p.online ? 'success' : 'default'">{{ d.p.online ? '在线' : '离线' }}</t-tag>
      <t-tag :theme="d.p.enabled ? 'primary' : 'warning'">{{ d.p.enabled ? '已启用' : '已停用' }}</t-tag>
    </div>
    <p class="muted">{{ d.p.platform }} · {{ d.p.protocol }} · 账号 {{ d.p.account_id }} · 最近在线 {{ date(d.p.last_seen_at) }}</p>
    <fieldset :disabled="pending.has(d.p.id) || loading">
      <h3>能力授权</h3>
      <p>客户端声明　{{ d.p.advertised_capabilities?.join('、') || '暂无声明，可预先授权' }}</p>
      <div class="line">当前生效 <t-tag v-for="cap in d.p.effective_capabilities" :key="cap" theme="success" variant="light">{{ cap }}</t-tag>
        <span v-if="!d.p.effective_capabilities.length" class="muted">暂无</span>
      </div>
      <t-checkbox-group v-model="d.grants" class="line">
        <t-checkbox v-for="cap in d.choices" :key="cap" :value="cap">{{ cap }}</t-checkbox>
      </t-checkbox-group>
      <div class="line">启用平台 <t-switch v-model="d.enabled" />
        <t-button variant="outline" @click="update(d, () => gatewayAPI.grants(d.p.id, d.grants, d.enabled), '授权已保存', true)">保存授权</t-button>
        <small class="muted">生效能力变化后，客户端需重新连接。</small>
      </div>
      <h3>平台配置</h3>
      <div class="line">私信回复 <t-switch v-model="d.settings.dm_enabled" /> 自动巡航 <t-switch v-model="d.settings.browse_enabled" /></div>
      <div class="fields">
        <label v-for="[key, label, min, max] in numeric" :key="key">{{ label }}
          <t-input-number v-model="d.settings[key]" :min="min" :max="max" :decimal-places="0" />
        </label>
        <label v-for="f in d.fields" :key="f.key">{{ f.label || f.key }}
          <t-textarea v-if="f.type === 'list'" v-model="d.values[f.key]" placeholder="用逗号或换行分隔" />
          <t-select v-else-if="f.type === 'select'" v-model="d.values[f.key]" :options="f.options?.map(o => ({ value: optionValue(o), label: optionLabel(o) }))" />
          <t-switch v-else-if="f.type === 'boolean'" v-model="d.values[f.key]" />
          <t-input-number v-else-if="f.type === 'number'" v-model="d.values[f.key]" :min="f.min" :max="f.max" />
          <t-input v-else v-model="d.values[f.key]" />
        </label>
      </div>
      <label v-if="!d.fields.length">巡航选项（JSON 对象）<t-textarea v-model="d.json" autosize /></label>
      <div class="line">
        <t-button @click="save(d)">保存配置</t-button>
        <t-button variant="outline" @click="browse(d)">立即试刷</t-button>
        <small class="muted">试刷使用已保存配置。最近巡航 {{ date(d.p.settings.last_browse_at) }} · {{ d.p.settings.last_browse_status || '暂无记录' }} · 下次 {{ date(d.p.settings.next_browse_at) }}</small>
      </div>
      <h3>健康与熔断</h3>
      <p>状态 {{ d.p.health_json?.state || '—' }} · 认证 {{ d.p.health_json?.auth || '—' }} · 基线 {{ d.p.health_json?.baseline || '—' }} · 待处理事件 {{ d.p.health_json?.pending_events ?? '—' }} · 写入结果未知 {{ d.p.health_json?.unknown_writes ?? '—' }}</p>
      <div v-for="c in d.p.health_json?.circuits" :key="c.bucket" class="line">
        {{ c.bucket }} · {{ c.state }} <span v-if="c.until">至 {{ date(c.until) }}</span>
        <t-button v-if="['open', 'half_open'].includes(c.state)" size="small" variant="outline" @click="update(d, () => gatewayAPI.reset(d.p.id, c), '已请求复位')">复位熔断</t-button>
      </div>
      <div class="line credentials">
        <t-popconfirm content="旧 Token 将立即失效，确定轮换？" @confirm="rotate(d)"><t-button variant="outline">轮换 Token</t-button></t-popconfirm>
        <t-popconfirm content="将断开连接并作废凭据，保留历史记录。确定解绑？" @confirm="update(d, () => gatewayAPI.disable(d.p.id), '平台已解绑', true)">
          <t-button variant="outline" theme="danger">停用解绑</t-button>
        </t-popconfirm>
      </div>
    </fieldset>
  </section>
  <t-dialog v-model:visible="creating" header="新增接入平台" :confirm-loading="pending.has('new')" @confirm="create">
    <div class="form">
      <label>平台标识（2–32 位小写字母、数字、下划线或短横线）
        <t-select v-model="preset" :options="presets" @change="selectPlatform" />
        <t-input v-if="preset === 'custom'" v-model="registration.platform" placeholder="输入自定义平台标识" />
      </label>
      <label>接入协议<t-select v-model="registration.protocol" :options="[{ value: 'bilicat.v1', label: 'bilicat.v1 · Sera' }, { value: 'channel.v1', label: 'channel.v1 · 通用客户端' }]" /></label>
      <label>平台账号<t-input v-model="registration.account_id" /></label>
      <label>显示名称<t-input v-model="registration.display_name" placeholder="选填" /></label>
    </div>
  </t-dialog>
  <t-dialog :visible="!!token" header="接入凭据（仅显示一次）" :footer="false" @close="token = ''">
    <p>请保存 Bearer Token 并在客户端配置 WebSocket 路径 {{ endpoint }}</p>
    <t-textarea :value="token" readonly /><t-button @click="copyToken">复制 Token</t-button>
  </t-dialog>
</template>

<style scoped>
.platform { overflow-wrap: anywhere; margin-bottom: 20px }
fieldset { padding: 0; border: 0; margin: 0; min-width: 0 }
h2 { margin: 0 }
h3, .credentials { border-top: 1px solid var(--td-component-border); margin-top: 20px; padding-top: 18px }
.line { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; margin: 14px 0 }
.fields, .form { display: grid; gap: 16px; margin: 16px 0 }
.fields { grid-template-columns: repeat(auto-fit, minmax(min(210px, 100%), 1fr)) }
label { display: grid; gap: 8px; justify-items: start; align-content: start; min-width: 0 }
.fields :deep(.t-input-number) { width: 100% }
</style>
