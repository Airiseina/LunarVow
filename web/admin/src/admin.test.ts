import { afterEach, expect, it, vi } from 'vitest'
import { nextTick, onBeforeUnmount, onMounted, reactive } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from './api'
import { navigation } from './navigation'
import { pages } from './router'
import App from './App.vue'
import Memories from './views/MemoriesView.vue'
import Stickers from './views/StickersView.vue'
import Users from './views/UsersView.vue'
import RSI from './views/RSIView.vue'
import Groups from './views/GroupsView.vue'
import Plugins from './views/PluginsView.vue'
import TraceLogs from './components/TraceLogs.vue'
import SchemaForm from './components/SchemaForm.vue'

const route = reactive({ fullPath: '/groups' })
vi.mock('vue-router', () => ({
  createWebHashHistory: vi.fn(), createRouter: vi.fn(), useRouter: vi.fn(), useRoute: () => route,
}))
vi.mock('./session', () => ({ useSession: () => ({ authenticated: true }) }))
vi.mock('./theme', () => ({ syncTheme: vi.fn() }))
vi.mock('./api', () => ({ api: vi.fn(), post: vi.fn(), gatewayAPI: {} }))
vi.mock('tdesign-vue-next', () => ({ MessagePlugin: { info: vi.fn(), success: vi.fn(), error: vi.fn() } }))
vi.mock('vue', async original => ({
  ...await original<typeof import('vue')>(), onMounted: vi.fn(), onBeforeUnmount: vi.fn(),
  useSSRContext: () => ({ modules: new Set() }),
}))
function setup(component: any, props = {}) {
  return component.setup(props, { expose: vi.fn(), emit: vi.fn() })
}
function pending() {
  let resolve!: (value: any) => void
  const promise = new Promise<any>(done => { resolve = done })
  return { promise, resolve }
}
afterEach(() => {
  vi.resetAllMocks()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

it('五组导航覆盖全部路由，图标独立，支持路径与中文搜索', () => {
  expect(navigation().map(g => g.label)).toEqual(['运行诊断','对话设定','关系与记忆','日常生活','接入扩展'])
  const links = navigation().flatMap(g => g.links)
  expect(links.map(l => l.name).sort()).toEqual(pages.map(([id]) => id).sort())
  expect(new Set(links.map(l => l.icon)).size).toBe(18)
  expect(navigation('/GROUPS')[0].links[0].name).toBe('groups')
  expect(navigation('形象')[0].links[0].name).toBe('profile')
})

it('路由和桌面宽度关闭移动抽屉并归还焦点，保留桌面折叠状态', async () => {
  vi.stubGlobal('document', { querySelector: () => null })
  vi.stubGlobal('window', { innerWidth: 760 })
  const page = setup(App)
  const focus = vi.fn()
  page.menuButton.value = { focus }
  page.collapsed.value = page.mobileOpen.value = true
  page.closeOnDesktop()
  expect(page.mobileOpen.value).toBe(true)
  route.fullPath = '/users'
  await nextTick()
  await nextTick()
  expect(page.mobileOpen.value).toBe(false)
  expect(focus).toHaveBeenCalled()
  page.mobileOpen.value = true
  window.innerWidth = 761
  page.closeOnDesktop()
  expect(page.mobileOpen.value).toBe(false)
  expect(page.collapsed.value).toBe(true)
})

it.each(['public', 'dm:2'])('关闭编辑后新建记忆只提交所选会话 %s', async thread => {
  const p = setup(Memories)
  p.edit({ id: 9, thread_id: 'dm:1', subject: '1', card: { old: true }, body: 'old', active: true })
  const old = p.form.value
  p.drawer.value = false
  p.edit()
  expect(p.form.value).not.toBe(old)
  expect(p.form.value).toMatchObject({ id: 0, body: '', subject: '', thread: '', card: undefined })
  p.threads.value = [{ id: 'dm:2', owner_id: '2' }]
  p.form.value.thread = thread
  p.selectThread()
  await p.save()
  expect(JSON.parse(JSON.stringify(vi.mocked(post).mock.calls[0][1]))).toEqual({
    id: 0, thread: thread === 'public' ? '' : thread, subject: thread === 'public' ? 'bot' : '2',
    visibility: thread === 'public' ? 'BOT_PUBLIC' : 'PRIVATE', visibility_level: 'private_only',
    format: 'simple_note', memory_type: 'semantic', external_allowed: true, fact_key: '', body: '', delete: false,
  })
})

it('慢 L0 不覆盖 L1，筛选失败不留下旧行', async () => {
  const p = setup(Memories), slow = pending()
  vi.mocked(api).mockReturnValueOnce(slow.promise).mockResolvedValueOnce([{ id: 2 }])
  p.layer.value = 'L0'
  const first = p.load()
  p.layer.value = 'L1'
  await p.load()
  slow.resolve([{ id: 1 }])
  await first
  expect(p.rows.value).toEqual([{ id: 2 }])
  p.platform.value = 'qq'
  expect(p.rows.value).toEqual([])
  vi.mocked(api).mockRejectedValueOnce(new Error('失败'))
  await p.load()
  expect(p.error.value).toBe('失败')
  expect(p.rows.value).toEqual([])
})

it('私聊评估与调分失败不报成功，刷新保留草稿，成功返回任务号', async () => {
  const p = setup(Users)
  p.config.value = { min_idle_hours: 7 }
  vi.mocked(post).mockRejectedValue(new Error('保存失败'))
  await p.trigger('1')
  p.edit({ ID: '1', Score: 12 })
  await p.saveScore()
  expect(p.editing.value).toBe(true)
  expect(MessagePlugin.error).toHaveBeenCalledTimes(2)
  expect(MessagePlugin.info).not.toHaveBeenCalled()
  expect(MessagePlugin.success).not.toHaveBeenCalled()
  await p.load()
  expect(p.config.value.min_idle_hours).toBe(7)
  vi.mocked(post).mockResolvedValueOnce({ id: 42 })
  await p.trigger('1')
  expect(MessagePlugin.info).toHaveBeenCalledWith(expect.stringContaining('#42'))
})

it('RSI 规则与示范保存失败均保留输入', async () => {
  const p = setup(RSI)
  vi.mocked(post).mockRejectedValue(new Error('失败'))
  Object.assign(p.ruleForm, { key: 'test', body: '建议' })
  Object.assign(p.fewShotForm, { user_text: '你好', bot_reply: '早' })
  await p.addManualRule()
  await p.addFewShot()
  expect(p.ruleForm.body).toBe('建议')
  expect(p.fewShotForm.bot_reply).toBe('早')
  expect(MessagePlugin.error).toHaveBeenCalledTimes(2)
  expect(MessagePlugin.success).not.toHaveBeenCalled()
})

for (const [name, component, delay] of [['群', Groups, 5000], ['插件', Plugins, 15000]] as const) {
  it.each([true, false])(name + '轮询无重叠，卸载后无请求，首轮未完成 %s', async early => {
    vi.useFakeTimers()
    const slow = pending()
    vi.mocked(api).mockResolvedValue({}).mockReturnValueOnce(slow.promise)
    setup(component)
    const ready = Promise.all(vi.mocked(onMounted).mock.calls.map(([run]) => run()))
    const initial = vi.mocked(api).mock.calls.length
    expect(initial).toBeGreaterThan(0)
    await vi.advanceTimersByTimeAsync(60000)
    expect(api).toHaveBeenCalledTimes(initial)
    const stop = () => vi.mocked(onBeforeUnmount).mock.calls.forEach(([run]) => run())
    if (early) stop()
    slow.resolve({})
    await ready
    if (!early) {
      await vi.advanceTimersByTimeAsync(delay)
      expect(api).toHaveBeenCalledTimes(initial + 1)
      stop()
    }
    await vi.advanceTimersByTimeAsync(60000)
    expect(api).toHaveBeenCalledTimes(initial + (early ? 0 : 1))
    expect(vi.getTimerCount()).toBe(0)
  })
}

it('初始日志失败可以重试，只有已打开的流断线才显示重连', async () => {
  let stream: any
  vi.stubGlobal('EventSource', class {
    constructor() { stream = this }
    addEventListener() {}
    close() {}
  })
  const p = setup(TraceLogs)
  vi.mocked(api).mockRejectedValueOnce(new Error('失败')).mockResolvedValueOnce([])
  await p.connect()
  expect(p.status.value).toBe('初始日志加载失败')
  expect(stream).toBeUndefined()
  await p.connect()
  expect(p.status.value).toBe('正在连接')
  stream.onopen()
  stream.onerror()
  expect(p.status.value).toBe('正在重连')
})

it('服务商列表失败可重试', async () => {
  const p = setup(SchemaForm, { schema: { model: { special: 'select_provider' } } })
  vi.mocked(api).mockRejectedValueOnce(new Error('离线')).mockResolvedValueOnce([{ name: 'test' }])
  await vi.mocked(onMounted).mock.calls[0][0]()
  expect(p.providerError.value).toContain('离线')
  await p.loadProviders()
  expect(p.providerError.value).toBe('')
  expect(p.providers.value).toHaveLength(1)
})

it('筛选并保存另一张表情不会丢失原卡片草稿', async () => {
  const p = setup(Stickers)
  const a = { ID: 'a', Tags: ['猫'] }, b = { ID: 'b', Tags: ['狗'] }
  vi.mocked(api).mockResolvedValue({ rows: [a, b] })
  await p.load()
  p.toggleEditor(a)
  p.drafts.a.Tag = '草稿'
  p.filter.value = '狗'
  expect(p.visibleRows.value).toEqual([b])
  p.toggleEditor(b)
  await p.update(b)
  expect(p.expanded.has('b')).toBe(false)
  expect(p.drafts.a.Tag).toBe('草稿')
})

it('RSI 切换手动情绪、刷新 AI 并识别 B 站热评', async () => {
  const p = setup(RSI)
  vi.mocked(api).mockResolvedValue({ Settings: {}, Mood: { control_mode: 'manual', label: '很开心', energy: 0 } })
  await p.load()
  expect(p.moodForm.control_mode).toBe('manual')
  await p.saveMood()
  expect(post).toHaveBeenCalledWith('/api/admin/rsi', expect.objectContaining({ operation: 'mood_set', control_mode: 'manual', label: '很开心', energy: 0 }))
  p.moodForm.control_mode = 'ai_auto'
  vi.mocked(api).mockResolvedValue({ Settings: {}, Mood: { control_mode: 'ai_auto', label: '想散步' } })
  await p.saveMood()
  await p.refreshMood()
  expect(post).toHaveBeenLastCalledWith('/api/admin/rsi', { operation: 'mood_ai_refresh' })
  expect(p.moodForm.label).toBe('想散步')
  expect(p.scopeLabel('bilibili_comments')).toBe('B站评论区')
})
