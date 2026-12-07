import { afterEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp, h, ref } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { MessagePlugin } from 'tdesign-vue-next'
import { setCSRF } from './api'
import { usePluginStore, httpLink, copyPluginText, type CatalogItem, type Preview, type Registry } from './components/pluginStore'
import PluginsView from './views/PluginsView.vue'

vi.mock('tdesign-vue-next', () => ({ MessagePlugin: { success: vi.fn(), error: vi.fn(), warning: vi.fn() } }))
vi.mock('vue', async original => ({ ...await original<typeof import('vue')>(), onMounted: vi.fn(), onBeforeUnmount: vi.fn(), useSSRContext: () => ({ modules: new Set() }) }))

const item: CatalogItem = {
  plugin_id: 'cloud-briefing', name: '云端公开简报', version: '2.2.0', author: 'Airiseina', description: 'RSS 与公开资讯',
  runtime: 'managed_binary', tags: ['rss', 'news'], capabilities: ['pull_read', 'push_forward'], recommended_grants: ['pull_read'],
  resources: { memory_mb: 64, requires_external_services: ['newsnow'] }, repo_url: 'https://github.com/Airiseina/local-plugins',
  registry_id: 1, installed: false, update_available: false, source_conflict: false, compatible: true,
}
const registry: Registry = { id: 1, name: '官方源', index_url: 'https://example.test/plugins.json', download_proxy: '', enabled: true }
function preview(entry = item): Preview {
  return { stage_token: 'stage-test', expires_at: '2026-12-07T16:00:00Z', entry, added_capabilities: ['pull_read'], removed_capabilities: [], granted_capabilities: ['push_forward'], recommended_grants: ['pull_read'] }
}
function response(value: unknown, status = 200) { return new Response(JSON.stringify(value), { status }) }
function fixture(installed: any[] = []) {
  const entries = [item, { ...item, plugin_id: 'local-briefing', name: '本地简报', runtime: 'local_pull' }, { ...item, plugin_id: 'container', name: '容器简报', runtime: 'docker_compose' }]
  const registries = new Map<number, Registry>([[1, { ...registry }]])
  const fetch = vi.fn(async (path: string, options: RequestInit = {}): Promise<Response> => {
    const method = options.method || 'GET', body = options.body ? JSON.parse(String(options.body)) : {}
    if (path === '/api/admin/plugins') return response({ builtin: [{ ID: 'example', Version: '1', Enabled: true }], external: installed })
    if (path === '/api/admin/plugin-store/catalog') return response({ plugins: entries, runner: { ok: true, platform: 'linux/amd64' } })
    if (path === '/api/admin/plugin-store/registries') {
      if (method === 'POST') { registries.set(2, { ...body, id: 2 }); return response({ ...body, id: 2 }) }
      return response({ registries: [...registries.values()] })
    }
    if (/\/plugin-store\/registries\/\d+$/.test(path)) {
      const id = Number(path.split('/').at(-1)); if (method === 'DELETE') registries.delete(id); else registries.set(id, { ...body, id }); return response({ saved: true })
    }
    if (path === '/api/admin/plugin-store/sync') return response({ results: [{ registry_id: 1 }] })
    if (path === '/api/admin/plugin-store/prepare') return response(preview(entries.find(p => p.plugin_id === body.plugin_id) as CatalogItem || item))
    if (path === '/api/admin/plugin-store/confirm') return response({ plugin_id: item.plugin_id, runtime: item.runtime })
    if (/\/plugins\/[^/]+\/upgrade$/.test(path)) return response({ plugin_id: item.plugin_id, runtime: item.runtime })
    if (/\/plugins\/[^/]+\/runner-logs$/.test(path)) return response({ status: 'running', restarts: 2, last_error: '', lines: ['started', 'ready'] })
    return response({ saved: true })
  })
  vi.stubGlobal('fetch', fetch); setCSRF('store-csrf')
  const refresh = vi.fn(async () => {})
  return { s: usePluginStore(ref(installed), refresh), fetch, refresh, entries, registries }
}
function view() { return (PluginsView as any).setup({}, { expose: vi.fn() }) }
afterEach(() => { vi.unstubAllGlobals(); vi.clearAllMocks(); setCSRF('') })

describe('插件商店目录与源管理', () => {
  it('搜索名称/标签/作者与运行形态，并允许离线浏览本地和容器插件', async () => {
    const { s } = fixture(); await s.loadCatalog()
    expect(s.filteredCatalog.value).toHaveLength(3); expect(s.platform.value).toBe('linux/amd64')
    s.keyword.value = 'AIRISEINA'; s.runtime.value = 'local_pull'; expect(s.filteredCatalog.value[0]?.plugin_id).toBe('local-briefing')
    s.keyword.value = 'missing'; expect(s.filteredCatalog.value).toHaveLength(0)
    s.keyword.value = 'RSS'; s.runtime.value = ''; expect(s.filteredCatalog.value).toHaveLength(3)
    s.catalog.value.runner.ok = false
    expect(s.installDisabled(s.catalog.value.plugins[0]!)).toBe(true)
    expect(s.installDisabled(s.catalog.value.plugins[1]!)).toBe(false)
    expect(s.installLabel(s.catalog.value.plugins[1]!)).toBe('接入本地插件')
    expect(s.installLabel(s.catalog.value.plugins[2]!)).toBe('生成 Compose')
    expect(s.installDisabled({ ...item, source_conflict: true })).toBe(true)
  })
  it('源 CRUD、开关和单源同步使用现有 CSRF 封装', async () => {
    const { s, fetch, registries } = fixture(); await s.openRegistries(); expect(s.registriesVisible.value).toBe(true)
    s.editRegistry(); Object.assign(s.registryForm, { name: '内网源', index_url: 'http://registry:8090/index?channel=beta', download_proxy: 'https://gh-proxy.com/' }); await s.saveRegistry()
    expect(registries.get(2)?.enabled).toBe(true); expect(s.registryEditing.value).toBe(false)
    s.editRegistry(registries.get(2)); s.registryForm.name = '更新后的源'; await s.saveRegistry(); await s.toggleRegistry(registries.get(2)!)
    expect(registries.get(2)?.enabled).toBe(false)
    await s.syncRegistries(1); expect(fetch.mock.calls.find(([p]) => p.endsWith('/sync'))?.[1]?.body).toBe('{"registry_id":1}')
    await s.deleteRegistry(registries.get(2)!); expect(registries.has(2)).toBe(false)
    for (const [, options] of fetch.mock.calls.filter(([, o]) => o?.method)) expect(new Headers(options?.headers).get('X-CSRF-Token')).toBe('store-csrf')
    expect(fetch.mock.calls.find(([, o]) => o?.method === 'DELETE')?.[1]).not.toHaveProperty('body')
  })
  it('保存失败保留源表单，同步部分失败不报成功', async () => {
    const { s, fetch } = fixture(); const original = fetch.getMockImplementation()!
    fetch.mockImplementation(async (path, options) => options?.method === 'POST' && path.endsWith('/registries') ? response({ error: '地址重复' }, 400) : path.endsWith('/sync') ? response({ results: [{ registry_id: 1, error: '源暂时离线' }] }) : original(path, options))
    s.editRegistry(); s.registryForm.name = '保留输入'; await s.saveRegistry()
    expect(s.registryEditing.value).toBe(true); expect(s.registryForm.name).toBe('保留输入'); expect(s.registryError.value).toBe('地址重复')
    await s.syncRegistries(); expect(MessagePlugin.error).toHaveBeenCalledWith(expect.stringContaining('源暂时离线'))
    expect(MessagePlugin.success).not.toHaveBeenCalledWith('商店目录已同步')
  })
  it('渲染双 Tab、目录元数据与离线提示，仓库仅使用 HTTP(S) 链接', async () => {
    fixture()
    const component = { ...(PluginsView as any), setup(props: any, context: any) {
      const state = (PluginsView as any).setup(props, context); state.activeTab.value = 'store'; state.catalog.value = { plugins: [item], runner: { ok: false } }; return state
    } }
    const app = createSSRApp(component)
    const stub = { props: ['label', 'header'], setup(props: any, { slots }: any) { return () => h('section', [props.label || props.header, slots.default?.()]) } }
    for (const name of ['t-tabs', 't-tab-panel', 't-button', 't-tag', 't-input', 't-switch', 't-drawer', 't-dialog']) app.component(name, stub)
    const html = await renderToString(app)
    for (const text of ['已安装插件', '插件商店', '云端公开简报', 'Airiseina', '64 MiB', 'newsnow', '云端插件运行时未启用']) expect(html).toContain(text)
    expect(html).not.toMatch(/<img\b/i); expect(html).toContain('rel="noopener noreferrer"')
    expect(httpLink('javascript:alert(1)')).toBe(''); expect(httpLink('data:text/html,hello')).toBe('')
    expect(httpLink('http://registry.local/path?channel=beta')).toBe('http://registry.local/path?channel=beta')
  })
})

describe('插件商店两步安装', () => {
  it('prepare 推荐预选可修改，confirm 仅提交明确勾选项', async () => {
    const { s, fetch, refresh } = fixture(); await s.loadRegistries(); await s.prepareInstall({ registry_id: 1, plugin_id: item.plugin_id })
    expect(s.grants.value).toEqual(['pull_read']); expect(s.sourceLabel.value).toBe('官方源')
    s.grants.value = ['push_forward']; await s.confirmInstall()
    const call = fetch.mock.calls.find(([p]) => p.endsWith('/confirm'))!
    expect(JSON.parse(String(call[1]?.body))).toEqual({ stage_token: 'stage-test', granted_capabilities: ['push_forward'] })
    expect(s.installResult.value?.runtime).toBe('managed_binary'); expect(refresh).toHaveBeenCalledOnce()
  })
  it('空授权不回退默认能力，安装中阻止重复提交与关闭', async () => {
    const { s, fetch } = fixture(); await s.prepareInstall({ registry_id: 1, plugin_id: item.plugin_id }); s.grants.value = []
    const original = fetch.getMockImplementation()!; let complete!: (r: Response) => void
    fetch.mockImplementation((p, o) => p.endsWith('/confirm') ? new Promise(resolve => { complete = resolve }) : original(p, o))
    const pending = s.confirmInstall(); await s.confirmInstall(); s.closeInstall()
    expect(s.installing.value).toBe(true); expect(s.installVisible.value).toBe(true)
    expect(fetch.mock.calls.filter(([p]) => p.endsWith('/confirm'))).toHaveLength(1)
    expect(JSON.parse(String(fetch.mock.calls.find(([p]) => p.endsWith('/confirm'))?.[1]?.body)).granted_capabilities).toEqual([])
    complete(response({ plugin_id: item.plugin_id, runtime: 'managed_binary' })); await pending; s.closeInstall(); expect(s.installResult.value).toBeNull()
  })
  it('GitHub 仓库与可选插件 ID 无缝进入确认，失败保留输入', async () => {
    const { s, fetch } = fixture(); s.openGitHub(); s.githubRepo.value = 'Airiseina/local-plugins'; s.githubPluginID.value = 'cloud-briefing'; await s.prepareGitHub()
    expect(s.githubVisible.value).toBe(false); expect(s.installVisible.value).toBe(true)
    expect(JSON.parse(String(fetch.mock.calls.find(([p]) => p.endsWith('/prepare'))?.[1]?.body))).toEqual({ repo_url: 'Airiseina/local-plugins', plugin_id: 'cloud-briefing' })
    s.closeInstall(); s.openGitHub(); s.githubRepo.value = 'owner/repo'; fetch.mockResolvedValue(response({ error: 'Release 暂不可用' }, 503)); await s.prepareGitHub()
    expect(s.githubVisible.value).toBe(true); expect(s.githubRepo.value).toBe('owner/repo'); expect(s.githubError.value).toBe('Release 暂不可用')
  })
  it('失败确认必须重新预览后重试；本地 Token 与命令只保留在结果弹窗', async () => {
    const { s, fetch } = fixture(); const original = fetch.getMockImplementation()!; let fail = true
    fetch.mockImplementation(async (path, options) => path.endsWith('/confirm') ? fail ? response({ error: 'Runner 离线' }, 503) : response({ plugin_id: item.plugin_id, runtime: 'local_pull', plugin_token: 'one-time-token', downloads: { 'windows/amd64': { url: 'https://example.test/plugin.tar.gz' } }, commands: { 'windows/amd64': 'start-plugin' } }) : original(path, options))
    await s.prepareInstall({ registry_id: 1, plugin_id: item.plugin_id }); await s.confirmInstall(); expect(s.needsPreview.value).toBe(true); await s.confirmInstall()
    expect(fetch.mock.calls.filter(([p]) => p.endsWith('/confirm'))).toHaveLength(1)
    fail = false; await s.retryPreview(); await s.confirmInstall(); expect(s.installResult.value?.plugin_token).toBe('one-time-token')
    vi.stubGlobal('navigator', { clipboard: { writeText: vi.fn().mockResolvedValue(undefined) } }); await copyPluginText(s.installResult.value!.commands!['windows/amd64']!); expect(navigator.clipboard.writeText).toHaveBeenCalledWith('start-plugin')
    s.closeInstall(); expect(s.installResult.value).toBeNull(); expect(s.preview.value).toBeNull()
  })
  it('升级预览保留原授权，通过单次 confirm 提交管理员明确改动', async () => {
    const { s, fetch } = fixture([{ plugin_id: item.plugin_id, version: '2.1.0', granted_capabilities: ['push_forward'], registry_id: 1 }])
    await s.prepareInstall({ registry_id: 1, plugin_id: item.plugin_id }); expect(s.grants.value).toEqual(['push_forward'])
    s.grants.value = ['pull_read']; await s.confirmInstall()
    const confirmCall = fetch.mock.calls.find(([p]) => p.endsWith('/confirm'))!
    expect(JSON.parse(String(confirmCall[1]?.body))).toEqual({ stage_token: 'stage-test', granted_capabilities: ['pull_read'] })
    expect(fetch.mock.calls.some(([p]) => p.endsWith('/capabilities'))).toBe(false)
  })
  it('一键升级保持原授权，不发额外授权请求；Compose 可预填接入', async () => {
    const { s, fetch, refresh } = fixture([{ plugin_id: item.plugin_id, version: '2.1.0', granted_capabilities: ['push_forward'], registry_id: 1 }]); await s.upgrade(item.plugin_id)
    expect(fetch.mock.calls.some(([p]) => p.endsWith('/upgrade'))).toBe(true); expect(fetch.mock.calls.some(([p]) => p.endsWith('/capabilities'))).toBe(false); expect(refresh).toHaveBeenCalledOnce()
    const p = view(); p.preview.value = preview({ ...item, runtime: 'docker_compose' }); p.installResult.value = { plugin_id: 'container', runtime: 'docker_compose', endpoint_url: 'http://plugin-container:8080', bearer_token: 'outbound-only', docker_compose_override: 'services:\n  plugin-container: {}' }; p.grants.value = ['pull_read']; p.connectCompose()
    expect(p.connection.mode).toBe('http'); expect(p.connection.bearer_token).toBe('outbound-only'); expect(p.connection.granted_capabilities).toEqual(['pull_read']); expect(p.connecting.value).toBe(true)
  })
})

describe('托管进程与卸载', () => {
  it('日志按需读取，切换插件时不显示迟到的上一份日志', async () => {
    const { fetch } = fixture(); const p = view(); p.detail({ plugin_id: 'first', name: 'First', managed_by_runner: true })
    expect(fetch).not.toHaveBeenCalled(); await p.loadRunnerLogs(); expect(p.runnerLogs.value.restarts).toBe(2)
    let finish!: (r: Response) => void; fetch.mockImplementation(() => new Promise(resolve => { finish = resolve }))
    const request = p.loadRunnerLogs(); p.detail({ plugin_id: 'second', name: 'Second', managed_by_runner: true }); finish(response({ status: 'crashed', lines: ['first-only'] })); await request
    expect(p.runnerLogs.value).toBeNull(); expect(p.runnerLogsLoading.value).toBe(false)
  })
  it('托管删除默认保留业务数据，明确勾选才发送 purge_data', async () => {
    const { fetch } = fixture(); const p = view(); p.requestDelete({ plugin_id: item.plugin_id, name: item.name }); expect(p.purgeData.value).toBe(false); await p.deleteManaged()
    let deletes = fetch.mock.calls.filter(([path, o]) => path === `/api/admin/plugins/${item.plugin_id}` && o?.method === 'POST')
    expect(JSON.parse(String(deletes[0]?.[1]?.body))).toEqual({ operation: 'delete', purge_data: false })
    p.requestDelete({ plugin_id: item.plugin_id, name: item.name }); p.purgeData.value = true; await p.deleteManaged()
    deletes = fetch.mock.calls.filter(([path, o]) => path === `/api/admin/plugins/${item.plugin_id}` && o?.method === 'POST')
    expect(JSON.parse(String(deletes[1]?.[1]?.body)).purge_data).toBe(true)
    p.requestDelete({ plugin_id: item.plugin_id }); expect(p.purgeData.value).toBe(false)
  })
})
