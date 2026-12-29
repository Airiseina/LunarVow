<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { MessagePlugin, Popconfirm as TPopconfirm } from 'tdesign-vue-next'
import { APIError, gatewayAPI, type GatewayDelivery, type GatewayPlatform, type GatewayRecentActivity,
  type GatewayRecentInbound, type BindingData } from '../api'

const props = defineProps<{ p: GatewayPlatform; canBrowse: boolean; disabled?: boolean }>()
const emit = defineEmits<{ copy: [text: string]; refresh: [] }>()
const bili = computed(() => props.p.protocol === 'bilicat.v1')
const sections = ['读取', '真实发送', '核验']
const section = ref('读取')
const recent = ref<GatewayRecentActivity>({ inbound: [], outbound: [] })
const loading = ref(false), busy = ref(false)
const inspect = reactive({ input: '', page: undefined as number | undefined, summarize: false })
const video = reactive({ aid: '', cid: '', cursor: '' })
const peer = ref(''), text = ref('')
const reply = reactive({ msg_key: '', seq: '', occurred_at: '' })
const delivery = reactive({ action_id: '', idempotency_key: '' })
const receipt = ref<GatewayDelivery>()
const inspected = ref<{ aid?: string; cid?: string }>()
const report = ref<{ name: string; status: string; ms: number; json: string; summary?: string; explanation?: string }>()
const explanations: Record<string, string> = {
  confirmed: '平台已确认发送成功',
  queued: '已加入发送队列',
  REPLIED: '这条私信之前已经回复过。若与对方未互关，B 站限制需等对方再发一条新消息才能继续发送（互关好友升级 Sera 后可直接发送）',
  NON_MUTUAL_LIMIT: '当前与对方未互关，B 站限制对方再发新消息前只能发送 1 条',
  SUPERSEDED: '对方在这条私信之后又发了新消息，请改选最新一条私信记录',
  RATE_LIMIT: '触发了每小时额度或冷却保护，请稍后再试（可在 Sera 后台调整风控策略）',
  PEER_DENIED: '对方已拉黑或开启了私信拒收保护',
  UNCONFIRMED: '发送结果尚未确认，请点击「查询是否发成功」查询，切勿盲目重发',
  REJECTED: '原私信已被撤回或无法作为回复对象',
  allow: '这条私信还没回',
  replied: '这条私信已经回过',
  superseded: '对方又发了新消息',
  revoked: '这条私信已撤回',
}
function available(cap: string) {
  return props.p.online && (props.p.effective_capabilities.includes(cap) ||
    (cap === 'im.get_delivery' && props.p.effective_capabilities.includes('im.send_text')))
}
const share = reactive({ channel: 'client' as 'client' | 'qq', input: '', note: '', actor: '' })
const friends = ref<BindingData['bindings']>([])
const bindingFailed = ref(false)
const eligible = computed(() => friends.value.find(b => b.score >= 60))
const peers = computed(() => {
  const rows = new Map<string, GatewayRecentInbound>()
  // 最近记录按入库时间倒序，每个会话只取第一条未撤回消息。
  for (const row of recent.value.inbound) {
    if (!row.revoked && !rows.has(row.peer_id)) rows.set(row.peer_id, row)
  }
  return Array.from(rows.values(), row => ({
    row, friend: friends.value.find(b => b.external_user_id === row.peer_id),
  }))
})
function applyInbound(row: GatewayRecentInbound) {
  peer.value = row.peer_id
  Object.assign(reply, { seq: row.seq, msg_key: row.msg_key, occurred_at: row.platform_at || '' })
}
function fillInbound(row: GatewayRecentInbound) {
  applyInbound(row)
  MessagePlugin.success('已填入私信测试参数')
}
const selectedPeer = computed({
  get: () => peers.value.some(({ row }) => row.peer_id === peer.value) ? peer.value : '',
  set(id: string) {
    const match = peers.value.find(({ row }) => row.peer_id === id)
    if (match) applyInbound(match.row)
  },
})
const selectedActor = computed({
  get: () => friends.value.some(b => b.qq_actor_id === share.actor) ? share.actor : '',
  set(id: string) { share.actor = id },
})
function autofill() {
  if (!bili.value) return
  if (share.channel === 'qq') {
    if (!share.actor && eligible.value) share.actor = eligible.value.qq_actor_id
  } else if (peers.value.length && (!peer.value || !reply.seq || !reply.msg_key)) {
    applyInbound(peers.value[0].row)
  }
}
watch(() => share.channel, autofill)
async function loadBindings() {
  try {
    const { bindings } = await gatewayAPI.bindings({ status: 'approved', platform: props.p.platform })
    friends.value = (bindings ?? []).filter(b => b.status === 'approved' && b.platform === props.p.platform &&
      (!props.p.source_id || b.gateway_source_id === props.p.source_id)).sort((a, b) => b.score - a.score)
    bindingFailed.value = false
  } catch {
    bindingFailed.value = true
    friends.value = []
  }
}
async function loadRecent() {
  loading.value = true
  try {
    await Promise.all([
      gatewayAPI.recent(props.p.id).then(data => { recent.value = data }).catch(e => MessagePlugin.error(e.message)),
      bili.value && loadBindings(),
    ])
    autofill()
  } finally { loading.value = false }
}
onMounted(loadRecent)
function fillDelivery(row: GatewayDelivery) {
  delivery.action_id = row.action_id
  delivery.idempotency_key = row.idempotency_key
}
function fillVideo() {
  video.aid = inspected.value?.aid || ''
  video.cid = inspected.value?.cid || ''
  video.cursor = ''
}
async function test(name: string, action: () => Promise<unknown>) {
  if (busy.value) return
  busy.value = true
  const start = Date.now()
  try {
    const data = await action() as { channel?: string; format?: string; msg_type?: number; duration_ms?: number; result?: { outcome?: string; code?: string; decision?: string }; summary?: string; status?: string }
    const status = ['HTTP 200', data.status, data.result?.outcome, data.result?.code].filter(Boolean).join(' · ')
    const result = data.result
    let explanation = explanations[result?.code || ''] ?? explanations[result?.outcome || result?.decision || '']
    if (data.channel === 'qq' && result?.outcome === 'queued') {
      explanation = '已加入 QQ 发送队列，优先发送 B 站小程序卡片，生成失败或明确拒收时改发链接'
    } else if (data.channel === 'client' && result?.outcome === 'confirmed') {
      if (data.format === 'video_card' || data.msg_type === 7) explanation = '已发送 B 站原生视频卡片（msg_type=7）'
      else if (data.format === 'text' || data.msg_type === 1) explanation = '已按 B 站客户端分享链接格式发送（【标题】+ 链接，msg_type=1）'
    }
    report.value = { name, status, explanation, ms: data.duration_ms ?? Date.now() - start, json: JSON.stringify(data, null, 2), summary: data.summary }
    const notify = data.result?.outcome && !['confirmed', 'queued'].includes(data.result.outcome) ? MessagePlugin.warning : MessagePlugin.success
    notify(name + ' · ' + status)
  } catch (e) {
    const status = e instanceof APIError ? 'HTTP ' + e.status : '请求失败'
    const error = (e as Error).message
    report.value = { name, status, ms: Date.now() - start, explanation: error, json: JSON.stringify({ error }, null, 2) }
    MessagePlugin.error(error)
  } finally { busy.value = false }
}
function probe(browse = false) {
  return test(browse ? '立刻刷一次视频' : '检查客户端状态', async () => {
    try { return await (browse ? gatewayAPI.browse(props.p.id) : gatewayAPI.testHealth(props.p.id)) }
    finally { emit('refresh') }
  })
}
function inspectVideo() {
  return test(inspectTitle.value, async () => {
    inspected.value = undefined
    const result = await gatewayAPI.testInspectVideo(props.p.id, { ...inspect, page: inspect.page || 0 })
    inspected.value = result.evidence.video
    return result
  })
}
const videoReceipt = ref<GatewayDelivery>()
function sendVideo() {
  return test('转发视频测试', async () => {
    videoReceipt.value = undefined
    const input = share.input.trim()
    const video = /^av[0-9]+$/i.test(input) ? { aid: input.slice(2) } :
      /^BV[a-z0-9]{10}$/i.test(input) ? { bvid: input } : { url: input }
    const target = share.channel === 'client' ? { peer_id: peer.value, reply_to: reply } : { qq_actor_id: share.actor.trim() }
    const result = await gatewayAPI.testSendVideo(props.p.id, { channel: share.channel, video, note: share.note, ...target })
    if (result.action_id && result.idempotency_key) videoReceipt.value = { action_id: result.action_id, idempotency_key: result.idempotency_key }
    return result.request_id ? { ...result, status: '绑定已审核，好感度 ≥ 60，已进入 QQ 发送队列' } : result
  })
}
function send() {
  return test('手动发送测试私信', async () => {
    receipt.value = undefined
    const result = await gatewayAPI.testSendDM(props.p.id, { peer_id: peer.value, text: text.value, reply_to: bili.value ? reply : undefined })
    receipt.value = result
    return result
  })
}
function reconcile(row?: GatewayDelivery) {
  if (row) fillDelivery(row)
  return test('查询消息是否发成功', () => gatewayAPI.testDelivery(props.p.id, delivery))
}
const inspectTitle = computed(() => bili.value ? '读取视频内容（AI 总结 + 热评）' : '读取内容摘要')
const inspectCap = computed(() => bili.value ? 'video.inspect' : 'content.inspect')
const deliveryCap = computed(() => bili.value ? 'dm.delivery' : 'im.get_delivery')
const sendCap = computed(() => bili.value ? 'dm.text' : 'im.send_text')
</script>

<template>
  <fieldset :disabled="busy || disabled" class="tests">
    <div class="bar">
      <span class="pill" :class="p.online ? 'good' : 'bad'">{{ p.online ? '在线' : '离线' }} · {{ p.effective_capabilities.length }} 项功能可用</span>
      <t-button :disabled="!p.online" @click="probe()">检查客户端状态</t-button>
      <t-button variant="outline" :disabled="!p.online || !canBrowse" @click="probe(true)">立刻刷一次视频</t-button>
      <t-button variant="outline" :loading="loading" @click="loadRecent">刷新最近记录</t-button>
    </div>
    <details>
      <summary>最近收发记录（点击记录下方的按钮自动填写）</summary>
      <h4>收到的私信</h4>
      <small v-if="!recent.inbound.length">暂无记录</small>
      <article v-for="r in recent.inbound" :key="r.event_id">
        <div>{{ r.sender_name }} · {{ r.peer_id }} · {{ r.platform_at || '时间未知' }}</div>
        <small>消息序号 {{ r.seq }} · 消息编号 {{ r.msg_key }}</small>
        <div>{{ r.revoked ? '已撤回' : r.text_preview }}</div>
        <t-button size="small" variant="outline" @click="fillInbound(r)">填入私信信息</t-button>
      </article>
      <h4>发出的消息</h4>
      <small v-if="!recent.outbound.length">暂无记录</small>
      <article v-for="r in recent.outbound" :key="r.action_id">
        <div>{{ r.peer_id }} · {{ r.operation }} · {{ r.status }} {{ r.outcome_code }}</div>
        <small>{{ r.action_id }}</small>
        <t-button size="small" variant="outline" @click="fillDelivery(r); section = '核验'">填入查询</t-button>
      </article>
    </details>
    <div class="tabs test-tabs" aria-label="测试类型">
      <button v-for="title in sections" :key="title" type="button" :class="{ active: section === title }"
        :aria-pressed="section === title" @click="section = title">{{ title }}</button>
    </div>
    <div v-show="section === '读取'">
    <section>
      <h4>{{ inspectTitle }}</h4>
      <div class="bar">
        <input v-model="inspect.input" :placeholder="bili ? 'BV 号、av 号或视频链接' : '内容链接'">
        <input v-if="bili" v-model.number="inspect.page" type="number" min="0" placeholder="分集序号（可选）">
        用 AI 生成摘要 <t-switch v-model="inspect.summarize" />
        <t-button :disabled="!available(inspectCap)" @click="inspectVideo">读取内容</t-button>
        <t-button v-if="bili && (inspected?.aid || inspected?.cid)" variant="outline" @click="fillVideo">填入热评/弹幕</t-button>
      </div>
    </section>
    <template v-if="bili">
      <section>
        <h4>视频热评</h4>
        <div class="bar">
          <input v-model="video.aid" placeholder="视频编号 (aid)"><input v-model="video.cursor" placeholder="下一页位置，可选 (cursor)">
          <t-button :disabled="!available('video.comments')" @click="test('视频热评', () => gatewayAPI.testVideoComments(p.id, { aid: video.aid, cursor: video.cursor }))">读取热评</t-button>
        </div>
      </section>
      <section>
        <h4>视频弹幕</h4>
        <div class="bar">
          <input v-model="video.aid" placeholder="视频编号 (aid)"><input v-model="video.cid" placeholder="分集编号 (cid)">
          <t-button :disabled="!available('video.danmaku')" @click="test('视频弹幕', () => gatewayAPI.testVideoDanmaku(p.id, { aid: video.aid, cid: video.cid }))">读取弹幕</t-button>
        </div>
      </section>
      <section>
        <h4>查看是否互关 / 拉黑</h4>
        <div class="bar">
          <input v-model="peer" placeholder="对方 B 站 UID (peer_id)">
          <t-button :disabled="!available('relation')" @click="test('查看是否互关 / 拉黑', () => gatewayAPI.testRelation(p.id, { peer_id: peer }))">查看关系</t-button>
        </div>
      </section>
    </template>
    </div>
    <div v-show="section === '真实发送'">
      <template v-if="bili">
      <section>
        <h4>转发视频测试</h4>
        <small>B 站私信按客户端能力发送卡片或链接。QQ 私聊优先向已绑定好友发送原生小程序卡片，生成失败或明确拒收时改发链接。两种方式都会真实发送。</small>
        <div class="bar">
          <select v-model="share.channel" aria-label="转发通道">
            <option value="client">B 站私信分享视频</option>
            <option value="qq">QQ 绑定好友转发</option>
          </select>
          <input v-model="share.input" placeholder="BV 号 / av 号 / 视频链接">
          <input v-model="share.note" placeholder="推荐语（可选）">
        </div>
        <div v-if="share.channel === 'client'" class="bar">
          <label>选择好友 / 会话
            <select v-model="selectedPeer">
              <option value="" disabled>{{ peers.length ? '手动输入' : '暂无可选私信，可手动输入' }}</option>
              <option v-for="{ row, friend } in peers" :key="row.peer_id" :value="row.peer_id">
                {{ row.sender_name || friend?.external_display_name || 'B 站用户' }} (UID {{ row.peer_id }})
                {{ friend ? ' · 已绑定 QQ ' + (friend.qq_display_name || friend.qq_actor_id) + ' (' + friend.score + '分)' : '' }}
                · {{ row.platform_at || row.created_at || '时间未知' }}
              </option>
            </select>
          </label>
          <input v-model="peer" placeholder="对方 B 站 UID (peer_id)">
          <input v-model="reply.seq" placeholder="消息序号 (seq)"><input v-model="reply.msg_key" placeholder="消息编号 (msg_key)">
          <input v-model="reply.occurred_at" placeholder="发送时间 (occurred_at)">
        </div>
        <div v-else class="bar">
          <label>选择已绑定 QQ 好友
            <select v-model="selectedActor">
              <option value="" disabled>手动输入 QQ 号</option>
              <option v-for="b in friends" :key="b.id" :value="b.qq_actor_id">
                {{ b.qq_display_name || 'QQ 好友' }} ({{ b.qq_actor_id }}) · 好感度 {{ b.score }} 分
                {{ b.score < 60 ? '（低于 60 分）' : '' }} · B站 {{ b.external_display_name || '用户' }} ({{ b.external_user_id }})
              </option>
            </select>
          </label>
          <input v-model="share.actor" placeholder="QQ 号">仅限已审核绑定且好感度 ≥ 60 的 QQ 好友
          <small v-if="bindingFailed">绑定列表加载失败，可刷新最近记录重试或手动输入 QQ 号。</small>
          <small v-else-if="!loading && !eligible">暂无符合条件的好友，可前往「账号绑定」绑定好感度 ≥ 60 的 QQ 好友。</small>
        </div>
        <div class="bar">
          <t-button :disabled="busy || !share.input.trim() || (share.channel === 'client' && !['dm.video','dm.video.native','dm.text'].some(available))" @click="sendVideo">确认发送视频</t-button>
          <t-button v-if="videoReceipt && share.channel === 'client'" variant="outline" :disabled="!available(deliveryCap)" @click="reconcile(videoReceipt)">核对视频是否发成功</t-button>
        </div>
      </section>
      </template>
    <section>
      <h4>手动发送测试私信</h4>
      <small v-if="bili">请先从最近记录选一条私信。已互关好友可直接发送，未互关时需选择对方最新一条还没回复过的私信。</small>
      <div class="bar">
        <input v-model="peer" :placeholder="bili ? '对方 B 站 UID (peer_id)' : '对方账号 (peer_id)'">
        <template v-if="bili">
          <input v-model="reply.msg_key" placeholder="消息编号 (msg_key)"><input v-model="reply.seq" placeholder="消息序号 (seq)">
          <input v-model="reply.occurred_at" placeholder="发送时间 (occurred_at)">
        </template>
        <textarea v-model="text" :placeholder="'私信正文，最多 ' + p.settings.dm_reply_max_chars + ' 字'" />
        <t-popconfirm :content="'确定向 ' + peer + ' 发送真实私信？'" @confirm="send">
          <t-button theme="danger" :disabled="!available(sendCap) || busy">发送测试私信</t-button>
        </t-popconfirm>
        <t-button v-if="receipt" variant="outline" :disabled="!available(deliveryCap)" @click="reconcile(receipt)">核对这次是否发成功</t-button>
      </div>
    </section>
    </div>
    <div v-show="section === '核验'">
      <template v-if="bili">
      <section>
        <h4>检查这条私信是否已回复</h4>
        <small>选择对方发来的私信，看看是还没回、已经回过、对方又发了新消息，还是已撤回。自动回复前也会检查，避免重复回复。</small>
        <div class="bar">
          <input v-model="peer" placeholder="对方 B 站 UID (peer_id)"><input v-model="reply.seq" placeholder="消息序号 (seq)">
          <input v-model="reply.msg_key" placeholder="消息编号 (msg_key)"><input v-model="reply.occurred_at" placeholder="发送时间 (occurred_at)">
          <t-button :disabled="!available('dm.verify')" @click="test('检查这条私信是否已回复', () => gatewayAPI.testVerifyDM(p.id, { peer_id: peer, ...reply }))">检查是否已回复</t-button>
        </div>
      </section>
    </template>
    <section>
      <h4>查询消息是否发成功</h4>
      <small>填入刚才发送消息后返回的两个编号，向平台核对是否已发出。结果不确定时，请先查询，避免重复发送。</small>
      <div class="bar">
        <input v-model="delivery.action_id" placeholder="操作编号 (action_id)"><input v-model="delivery.idempotency_key" placeholder="防重编号 (idempotency_key)">
        <t-button :disabled="!available(deliveryCap)" @click="reconcile()">查询是否发成功</t-button>
      </div>
    </section>
    </div>
    <p v-if="busy" role="status" class="notice">测试中…</p>
    <section v-else-if="report" class="test-result" aria-live="polite">
      <h4>测试结果 · {{ report.name }}</h4>
      <div class="bar">{{ report.status }} · {{ report.ms }} ms
        <t-button size="small" variant="outline" @click="emit('copy', report.json)">复制 JSON</t-button>
      </div>
      <p v-if="report.explanation">{{ report.explanation }}</p>
      <p v-if="report.summary">{{ report.summary }}</p>
      <details :key="report.json">
        <summary>原始 JSON</summary>
        <pre>{{ report.json }}</pre>
      </details>
    </section>
  </fieldset>
</template>

<style scoped>
.test-tabs { margin-top: 16px; }
.test-result { margin-top: 14px; padding: 14px; border: 1px solid var(--border); border-radius: 10px; background: var(--surface); }
.test-result p { margin: 8px 0; white-space: pre-wrap; }
.test-result details { padding-bottom: 0; border: none; }
.tests { min-width: 0; margin: 0; border: 0; padding: 0; overflow-wrap: anywhere }
section, article, details { padding: 14px 0; border-bottom: 1px solid var(--border) }
details h4 { margin-top: 16px }
h4 { margin: 0 0 10px }
small { display: block; color: var(--muted); margin: 6px 0 }
summary { cursor: pointer; color: var(--primary) }
.bar > * { min-width: 0; max-width: 100%; }
.bar { display: flex; gap: 10px; align-items: center; flex-wrap: wrap }
input { flex: 1 1 185px; min-width: 0 }
label { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; width: 100% }
label select { max-width: 100%; min-width: 0 }
textarea { width: 100% }
pre { white-space: pre-wrap; max-height: 400px; overflow: auto; background: var(--bg); padding: 12px; border-radius: 8px }
</style>
