import { afterEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp, h, nextTick, onMounted } from 'vue'
import { renderToString } from 'vue/server-renderer'
import GatewayTests from './views/GatewayTests.vue'
import { gatewayAPI, setCSRF } from './api'
import GatewayView from './views/GatewayView.vue'
import LifeFeedView from './views/LifeFeedView.vue'
import { pages } from './router'

vi.mock('tdesign-vue-next', () => ({ Alert: {}, Popconfirm: { inheritAttrs: false, setup(_: unknown, { slots }: any) { return () => slots.default?.() } }, MessagePlugin: { success: vi.fn(), warning: vi.fn(), error: vi.fn() } }))
vi.mock('vue', async importOriginal => ({ ...await importOriginal<typeof import('vue')>(), onMounted: vi.fn(), onBeforeUnmount: vi.fn(), useSSRContext: () => ({ modules: new Set() }) }))
vi.mock('vue-router', () => ({ createWebHashHistory: vi.fn(), createRouter: (options: any) => options }))
afterEach(() => { vi.unstubAllGlobals(); setCSRF('') })

const platform = {
  id: 'registry', protocol: 'channel.v1', advertised_capabilities: ['custom.read'],
  granted_capabilities: ['custom.write'], settings: { browse_options: { keep: 1 } },
  browse_schema: [{ key: 'forums', type: 'list', default: ['动漫'] }, { key: 'sort', type: 'select', options: ['hot'], default: 'hot' }],
}
function view() { return (GatewayView as any).setup({}, { expose: vi.fn() }) }

describe('多平台网关', () => {
  it('区分等待探测、半开与部分成功', () => {
    const v = view()
    expect(v.circuitStatus({ state: 'open', until: '2000-01-01T00:00:00Z' })).toBe('等待下次请求探测')
    expect(v.circuitStatus({ state: 'open' })).toBe('已熔断')
    expect(v.circuitStatus({ state: 'half_open' })).toBe('半开')
    expect(v.browseStatus('partial:RISK')).toContain('部分成功')
  })
  it('支持预授权，保留未知配置并解析动态列表', () => {
    expect(pages).toContainEqual(['gateway', '多平台网关'])
    const v = view(), d = v.draft(platform)
    expect(d.choices).toEqual(expect.arrayContaining(['im.receive', 'content.browse', 'custom.read', 'custom.write']))
    expect(v.options(d).forums).toEqual(['动漫'])
    d.values.forums = '音乐，动画\n 游戏, '
    expect(v.options(d)).toEqual({ keep: 1, forums: ['音乐', '动画', '游戏'], sort: 'hot' })
    const raw = v.draft({ ...platform, browse_schema: [{ type: 'custom' }] })
    expect(v.options(raw)).toEqual({ keep: 1 })
    raw.json = '[]'
    expect(() => v.options(raw)).toThrow('JSON 对象')
  })
  it('渲染 Sera 和独立数字输入框，空表单可直接保存', async () => {
    const component = GatewayView as any
    const app = createSSRApp({ ...component, setup(props: any, ctx: any) {
      const v = component.setup(props, ctx)
      const row = v.draft({ ...platform, protocol: 'bilicat.v1', enabled: true, effective_capabilities: ['browse_feed'], browse_schema: [] })
      v.rows.value = [row]
      v.manage(row)
      return v
    } })
    const slot = { setup(_: any, { slots }: any) { return () => h('div', slots.default?.()) } }
    for (const name of ['t-drawer', 't-button', 't-switch', 't-tag', 't-dialog']) app.component(name, slot)
    const html = await renderToString(app)
    expect(html).toContain('Sera · bilicat.v1')
    expect(html).toContain('/bilicat/v1/ws')
    expect(html).toContain('高级巡航参数')
    expect(html).toContain('功能测试')
    expect(html.match(/type="number"/g)).toHaveLength(6)
    expect(html).not.toMatch(/<label\b[^>]*>[^]*?type="number"/)
  })
  it('提交改名和数值，按服务端结果回填配置且保留待授权项', async () => {
    const v = view(), d = v.draft({ ...platform, browse_schema: [] })
    const saved = { ...platform, display_name: '新账号', browse_schema: [],
      settings: { dm_reply_max_chars: 600, browse_options: { limit: 3 } } }
    const fetch = vi.fn(async (_url: string, _init: RequestInit) => Response.json(saved))
    vi.stubGlobal('fetch', fetch)
    d.name = ' 新账号 '
    d.settings.dm_reply_max_chars = 600
    d.settings.browse_runs_per_day = 8
    d.json = ''
    d.grants.push('im.receive')
    await v.save(d)
    const [url, init] = fetch.mock.calls[0]
    expect(url).toBe('/api/admin/gateway/platforms/registry/settings')
    expect(init.method).toBe('PUT')
    expect(JSON.parse(String(init.body))).toMatchObject({ display_name: ' 新账号 ', dm_reply_max_chars: 600, browse_runs_per_day: 8, browse_options: {} })
    expect(d.name).toBe('新账号')
    expect(d.settings).toEqual(saved.settings)
    expect(d.values).toEqual({ limit: 3 })
    expect(JSON.parse(d.json)).toEqual(d.values)
    expect(d.grants).toContain('im.receive')
  })
  it('授权后刷新生效能力并轮换凭据', async () => {
    const v = view(), d = v.draft(platform)
    const fresh = { ...platform, enabled: true, granted_capabilities: ['custom.read'], effective_capabilities: ['custom.read'] }
    const fetch = vi.fn(async (path: string, _init: RequestInit) => Response.json(
      path.endsWith('/token') ? { token: 'new-token' } : { platforms: [fresh] }))
    vi.stubGlobal('fetch', fetch)
    d.grants = ['custom.read']
    d.enabled = true
    await v.saveGrants(d)
    expect(JSON.parse(String(fetch.mock.calls[0][1].body))).toEqual({ granted_capabilities: ['custom.read'], enabled: true })
    expect(d.p.effective_capabilities).toEqual(['custom.read'])
    await v.rotate(d)
    expect(v.token.value).toBe('new-token')
    expect(d.p.token).toBeUndefined()
  })
  it('设置接入协议与一次性凭据的路径', async () => {
    const v = view()
    v.selectPlatform('custom')
    expect(v.registration.value.protocol).toBe('channel.v1')
    vi.stubGlobal('fetch', vi.fn(async () => Response.json({ platform, token: 'example' })))
    await v.create()
    expect(v.endpoint.value).toBe('/gateway/v1/ws')
    expect(v.rows.value[0].p.token).toBeUndefined()
    v.showToken('example', 'bilicat.v1')
    expect(v.endpoint.value).toBe('/bilicat/v1/ws')
  })
  it('复位使用注册 ID、熔断版本和 CSRF 凭据', async () => {
    setCSRF('csrf')
    const fetch = vi.fn(async (_path: string, _init: RequestInit) => Response.json({ platforms: [platform] }))
    vi.stubGlobal('fetch', fetch)
    const v = view()
    await v.reset(v.draft(platform), { bucket: 'auth', state: 'open', revision: 0 })
    const [path, init] = fetch.mock.calls[0]
    expect(path).toBe('/api/admin/gateway/platforms/registry/circuit/reset')
    expect(new Headers(init.headers).get('X-CSRF-Token')).toBe('csrf')
    expect(JSON.parse(String(init.body))).toEqual({ bucket: 'auth', expected_revision: 0 })
  })
  it('所有手动测试均使用平台 ID 和 CSRF，读取记录使用 GET', async () => {
    setCSRF('csrf')
    const fetch = vi.fn(async (_path: string, _init: RequestInit) => Response.json({}))
    vi.stubGlobal('fetch', fetch)
    const id = 'x/y', target = { peer_id: '1', seq: '2', msg_key: '3' }
    await gatewayAPI.recent(id)
    await gatewayAPI.testHealth(id)
    await gatewayAPI.testInspectVideo(id, { input: 'av1', summarize: true })
    await gatewayAPI.testVideoComments(id, { aid: '1' })
    await gatewayAPI.testVideoDanmaku(id, { aid: '1', cid: '2' })
    await gatewayAPI.testRelation(id, { peer_id: '1' })
    await gatewayAPI.testVerifyDM(id, target)
    await gatewayAPI.testDelivery(id, { action_id: 'a', idempotency_key: 'k' })
    await gatewayAPI.testSendDM(id, { peer_id: '1', text: '你好', reply_to: target })
    const paths = ['recent', ...['health', 'inspect-video', 'video-comments', 'video-danmaku', 'relation', 'verify-dm', 'delivery', 'send-dm'].map(op => 'test/' + op)]
    expect(fetch.mock.calls.map(([url]) => url)).toEqual(paths.map(path => '/api/admin/gateway/platforms/x%2Fy/' + path))
    expect(fetch.mock.calls[0][1].method || 'GET').toBe('GET')
    for (const [, init] of fetch.mock.calls.slice(1)) {
      expect(init.method).toBe('POST')
      expect(new Headers(init.headers).get('X-CSRF-Token')).toBe('csrf')
    }
  })
  it('挂载时回填最近有效会话，切换通道后选择同来源好友并允许手动覆盖', async () => {
    const p = { ...platform, protocol: 'bilicat.v1', platform: 'bilibili', source_id: 's' }
    const latest = { peer_id: '1', seq: '2', msg_key: '3', platform_at: '2026-12-17T01:02:03Z' }
    const other = { peer_id: '4', seq: '5', msg_key: '6', platform_at: null }
    const inbound = [{ ...other, revoked: true }, latest, { ...latest, seq: '1' }, other]
    const bound = { platform: p.platform, gateway_source_id: 's', status: 'approved', external_user_id: '1', qq_actor_id: '11', score: 60 }
    const bindings = [{ ...bound, gateway_source_id: 'other', score: 99 }, { ...bound, status: 'pending', score: 100 },
      { ...bound, qq_actor_id: '33', score: 59 }, bound, { ...bound, qq_actor_id: '22', score: 80 }]
    const fetch = vi.fn(async (path: string, _init: RequestInit) => Response.json(
      path.endsWith('/recent') ? { inbound, outbound: [] } : path.includes('/bindings?') ? { bindings } : { request_id: 'ok' }))
    vi.stubGlobal('fetch', fetch)
    const v = (GatewayTests as any).setup({ p }, { emit: vi.fn(), expose: vi.fn() })
    await vi.mocked(onMounted).mock.calls.at(-1)![0]()
    expect(fetch.mock.calls.map(([path]) => path)).toEqual(['/api/admin/gateway/platforms/registry/recent',
      '/api/admin/gateway/bindings?status=approved&platform=bilibili'])
    expect(v.peers.value.map((x: any) => x.row)).toEqual([latest, other])
    expect(v.peer.value).toBe('1')
    expect(v.reply).toEqual({ seq: '2', msg_key: '3', occurred_at: latest.platform_at })
    v.selectedPeer.value = '4'
    expect(v.peer.value).toBe('4')
    expect(v.reply).toEqual({ seq: '5', msg_key: '6', occurred_at: '' })
    v.fillInbound(latest)
    expect(v.selectedPeer.value).toBe('1')
    v.share.input = 'av42'
    v.share.channel = 'qq'
    await nextTick()
    expect(v.friends.value.map((b: any) => b.qq_actor_id)).toEqual(['22', '11', '33'])
    expect(v.share.actor).toBe('22')
    v.selectedActor.value = '11'
    await v.sendVideo()
    expect(fetch.mock.calls.at(-1)![0]).toContain('/test/send-video')
    expect(JSON.parse(String(fetch.mock.calls.at(-1)![1].body))).toEqual({ channel: 'qq', video: { aid: '42' }, qq_actor_id: '11', note: '' })
    v.share.actor = '999'
    await v.loadRecent()
    expect(v.selectedActor.value).toBe('')
    await v.sendVideo()
    expect(JSON.parse(String(fetch.mock.calls.at(-1)![1].body)).qq_actor_id).toBe('999')
    v.reply.seq = ''
    v.share.channel = 'client'
    await nextTick()
    expect(v.reply.seq).toBe('2')
  })
  it('绑定服务不可用时仍可使用私信锚点并手动指定 QQ', async () => {
    const p = { ...platform, protocol: 'bilicat.v1', platform: 'bilibili' }
    const v = (GatewayTests as any).setup({ p }, { emit: vi.fn(), expose: vi.fn() })
    vi.stubGlobal('fetch', vi.fn(async (path: string) => path.endsWith('/recent')
      ? Response.json({ inbound: [{ peer_id: '7', seq: '8', msg_key: '9' }], outbound: [] })
      : Response.json({}, { status: 503 })))
    await v.loadRecent()
    expect(v.peer.value).toBe('7')
    expect(v.bindingFailed.value).toBe(true)
    v.share.channel = 'qq'
    await nextTick()
    expect(v.share.actor).toBe('')
    v.share.actor = '123'
    await v.loadRecent()
    expect(v.share.actor).toBe('123')
  })
  it('从最近记录与视频信息自动填写，发送后直接查询', async () => {
    const p = { ...platform, protocol: 'bilicat.v1' }
    const v = (GatewayTests as any).setup({ p }, { emit: vi.fn(), expose: vi.fn() })
    const inbound = { peer_id: '1', seq: '2', msg_key: '3', platform_at: '2026-12-17T01:02:03Z' }
    const receipt = { action_id: 'a', idempotency_key: 'k' }
    const fetch = vi.fn(async (path: string, _init: RequestInit) => Response.json(
      path.endsWith('/recent') ? { inbound: [inbound], outbound: [] } :
      path.endsWith('inspect-video') ? { evidence: { video: { aid: '4', cid: '5' } }, summary: '摘要' } :
      { ...receipt, result: { outcome: 'not_sent', code: 'REPLIED' }, duration_ms: 10 }))
    vi.stubGlobal('fetch', fetch)
    await v.loadRecent()
    v.fillInbound(v.recent.value.inbound[0])
    expect(v.peer.value).toBe('1')
    expect(v.reply).toEqual({ seq: '2', msg_key: '3', occurred_at: inbound.platform_at })
    v.fillDelivery({ ...receipt, peer_id: 'ignored' })
    expect(v.delivery).toEqual(receipt)
    await v.inspectVideo()
    v.fillVideo()
    expect(v.video).toMatchObject({ aid: '4', cid: '5' })
    expect(v.report.value.summary).toBe('摘要')
    v.text.value = '你好'
    await v.send()
    expect(JSON.parse(String(fetch.mock.calls.at(-1)![1].body))).toEqual({ peer_id: '1', text: '你好', reply_to: v.reply })
    expect(v.report.value.status).toContain('REPLIED')
    expect(v.report.value.explanation).toContain('这条私信之前已经回复过')
    expect(v.report.value.json).toContain('REPLIED')
    await v.reconcile(v.receipt.value)
    expect(JSON.parse(String(fetch.mock.calls.at(-1)![1].body))).toEqual(receipt)
    v.share.input = 'av42'
    fetch.mockResolvedValueOnce(Response.json({ ...receipt, channel: 'client', format: 'video_card', result: { outcome: 'confirmed' } }))
    await v.sendVideo()
    expect(v.report.value.explanation).toBe('已发送 B 站原生视频卡片（msg_type=7）')
    fetch.mockResolvedValueOnce(Response.json({ ...receipt, channel: 'client', msg_type: 1, result: { outcome: 'confirmed' } }))
    await v.sendVideo()
    expect(v.report.value.explanation).toBe('已按 B 站客户端分享链接格式发送（【标题】+ 链接，msg_type=1）')
    expect(fetch.mock.calls.at(-1)![0]).toContain('/test/send-video')
    expect(JSON.parse(String(fetch.mock.calls.at(-1)![1].body))).toMatchObject({ channel: 'client', video: { aid: '42' }, peer_id: '1', reply_to: v.reply })
    await v.reconcile(v.videoReceipt.value)
    expect(JSON.parse(String(fetch.mock.calls.at(-1)![1].body))).toEqual(receipt)
    Object.assign(v.share, { channel: 'qq', actor: '88888', input: 'BV1234567890' })
    fetch.mockResolvedValueOnce(Response.json({ request_id: 'ok', channel: 'qq', result: { outcome: 'queued' } }))
    await v.sendVideo()
    expect(v.report.value.explanation).toBe('已加入 QQ 发送队列，优先发送 B 站小程序卡片，生成失败或明确拒收时改发链接')
    expect(JSON.parse(String(fetch.mock.calls.at(-1)![1].body))).toEqual({ channel: 'qq', video: { bvid: 'BV1234567890' }, qq_actor_id: '88888', note: '' })
  })
  it.each([
    ['NON_MUTUAL_LIMIT', '只能发送 1 条'], ['SUPERSEDED', '最新一条'], ['RATE_LIMIT', '冷却保护'],
    ['PEER_DENIED', '私信拒收'], ['UNCONFIRMED', '切勿盲目重发'], ['REJECTED', '已被撤回'],
    ['confirmed', '平台已确认发送成功'], ['queued', '已加入发送队列'],
  ])('解释发送结果 %s', async (key, hint) => {
    const v = (GatewayTests as any).setup({ p: platform }, { emit: vi.fn(), expose: vi.fn() })
    const result = key === key.toUpperCase() ? { outcome: 'not_sent', code: key } : { outcome: key }
    await v.test('发送', async () => ({ result }))
    expect(v.report.value.explanation).toContain(hint)
  })
  it.each(['bilicat.v1', 'channel.v1'])('功能测试按协议展示 %s', async protocol => {
    const component = GatewayView as any
    const app = createSSRApp({ ...component, setup(props: any, ctx: any) {
      const v = component.setup(props, ctx)
      v.manage(v.draft({ ...platform, protocol, enabled: true, effective_capabilities: [], browse_schema: [] }))
      v.tab.value = 2
      return v
    } })
    const slot = { setup(_: any, { slots }: any) { return () => h('div', slots.default?.()) } }
    for (const name of ['t-drawer', 't-button', 't-switch', 't-tag', 't-dialog']) app.component(name, slot)
    const html = await renderToString(app)
    for (const name of ['检查客户端状态', '立刻刷一次视频', '刷新最近记录', protocol === 'bilicat.v1' ? '读取视频内容（AI 总结 + 热评）' : '读取内容摘要', '读取内容', '查询消息是否发成功', '查询是否发成功', '防重编号 (idempotency_key)', '手动发送测试私信', '发送测试私信']) expect(html).toContain(name)
    for (const name of ['视频热评', '视频弹幕', '查看是否互关 / 拉黑', '查看关系', '检查这条私信是否已回复', '检查是否已回复', '已互关好友可直接发送', '消息编号 (msg_key)']) expect(html.includes(name)).toBe(protocol === 'bilicat.v1')
  })
  it('按来源筛选见闻并显示平台和账号', () => {
    const v = (LifeFeedView as any).setup({}, { expose: vi.fn() })
    const feed = { origin: 'gateway', meta: { platform: 'tieba', account_id: '42' } }
    v.feeds.value = [feed, { origin: 'surf' }, { origin: 'plugin' }]
    v.origin.value = 'gateway'
    expect(v.filteredFeeds.value).toEqual([feed])
    expect(v.originLabel(feed)).toBe('多平台网关 · tieba · 42')
  })
})
import GatewayBindings from './views/GatewayBindings.vue'
import MemoriesView from './views/MemoriesView.vue'

describe('跨平台记忆', () => {
  it('按平台展示待审与绑定记录，修改视频转发渠道', async () => {
    const v = (GatewayBindings as any).setup({ platforms: [] }, { expose: vi.fn() })
    v.data.value = { peers: [{source_id:'s',peer_id:'42'}], friends:[], bindings:[{status:'pending'}, {status:'approved',platform:'bilibili'}, {status:'revoked',platform:'douyin'}] }
    v.form.gateway_source_id = 's'
    v.platform.value = 'bilibili'
    expect(v.peers.value[0].peer_id).toBe('42')
    expect(v.pending.value).toHaveLength(1)
    expect(v.history.value).toEqual([{status:'approved',platform:'bilibili'}])
    const fetch = vi.fn().mockResolvedValue({ok:true,json:async()=>({})})
    vi.stubGlobal('fetch', fetch)
    await v.change('settings','binding','qq')
    expect(fetch).toHaveBeenCalledWith('/api/admin/gateway/bindings/binding/settings',expect.objectContaining({method:'PUT',body:'{"video_forward_target":"qq"}'}))
  })
  it('L0 查询携带来源并区分已绑定和瞬时记忆', async () => {
    const v = (MemoriesView as any).setup({}, {expose:vi.fn()})
    v.layer.value='L0'
    v.platform.value='bilibili'
    expect(v.sourceColumns.value[0].key).toBe('platform')
    expect(v.bindingLabel({binding_status:'unbound'})).toBe('未绑定（仅 L0 瞬时）')
    expect(v.bindingLabel({binding_status:'bound',bound_qq_actor_id:'77777'})).toBe('已绑定 QQ 77777')
    const fetch=vi.fn().mockResolvedValue({ok:true,json:async()=>[]})
    vi.stubGlobal('fetch',fetch)
    await v.load()
    expect(fetch.mock.calls[0][0]).toContain('layer=L0&platform=bilibili')
  })
})
