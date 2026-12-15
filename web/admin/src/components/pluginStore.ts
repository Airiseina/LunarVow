import { computed, reactive, ref, type Ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'

export type Runtime = 'managed_binary' | 'docker_compose' | 'local_pull'
export interface Registry {
  id: number; name: string; index_url: string; download_proxy: string; enabled: boolean
  last_synced_at?: string; last_error?: string
}
export interface StoreEntry {
  plugin_id: string; name: string; version: string; author?: string; description?: string; tags?: string[]
  repo_url?: string; runtime: Runtime; capabilities: string[]; recommended_grants?: string[]
  resources?: { memory_mb?: number; requires_external_services?: string[] }
}
export interface CatalogItem extends StoreEntry {
  registry_id: number; installed: boolean; update_available: boolean; source_conflict: boolean; compatible: boolean
}
export interface Catalog {
  plugins: CatalogItem[]
  runner: { ok: boolean; platform?: string; os?: string; arch?: string; plugins?: { plugin_id: string; status: string }[] }
  runner_error?: string
}
export interface Preview {
  stage_token: string; expires_at: string; entry: StoreEntry
  added_capabilities: string[]; removed_capabilities: string[]; granted_capabilities: string[]; recommended_grants: string[]
}
export interface InstallResult {
  plugin_id: string; runtime: Runtime; endpoint_url?: string; plugin_token?: string; bearer_token?: string; warning?: string
  downloads?: Record<string, { url: string; sha256: string; size: number }>
  commands?: Record<string, string>; docker_compose_override?: string
}
export interface RunnerLogs { status: string; restarts: number; last_error: string; lines: string[] }
interface Installed { plugin_id: string; version: string; granted_capabilities?: string[]; managed_by_runner?: boolean; registry_id?: number }
interface Prepare { registry_id?: number; plugin_id?: string; repo_url?: string }

export const runtimeLabels: Record<Runtime, string> = { managed_binary: '云端托管', docker_compose: '容器插件', local_pull: '本地电脑' }
export const runtimeDescriptions: Record<Runtime, string> = {
  managed_binary: '由云端 plugin-runner 自动下载、校验并托管运行，无需额外启动容器',
  docker_compose: '以独立容器运行，生成 Compose 片段启动后通过 HTTP 直连',
  local_pull: '运行在本地电脑或家庭内网，通过反向心跳接入，无需公网 IP 或 FRP',
}
export const capabilityLabels: Record<string, string> = {
  llm_digest: '调用宿主解析模型', push_forward: '推送图文卡片', pull_read: '读取公开素材', life_feed: '上报公开见闻', profile_write: '个人形象与空间', chat_tool: '聊天指令工具',
}
export const capabilityDescriptions: Record<string, string> = {
  llm_digest: '允许插件复用面板 digest 模型处理公开素材，不访问个人聊天记忆，插件无需自带模型密钥',
  pull_read: '允许自主上网与见闻流拉取插件公开素材',
  push_forward: '允许插件主动推送 QQ 图文转发卡片，适用于所有运行时',
  life_feed: '允许插件主动上报公开见闻动态，进入「见闻流」供星奈在闲聊中自然提及',
  profile_write: '允许插件更新星奈头像、个性签名、在线状态或 QQ 空间动态（受风控熔断保护）',
  chat_tool: 'HTTP 聊天指令工具，默认不自动授权，须管理员手动授予；仅向好感度 ≥60 的好友开放',
}
export function httpLink(value?: string) {
  try { const url = new URL(value || ''); return ['http:', 'https:'].includes(url.protocol) ? url.href : '' } catch { return '' }
}
export async function copyPluginText(value: string) {
  try {
    if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(value)
    else {
      const input = document.createElement('textarea'); input.value = value
      input.style.position = 'fixed'; input.style.opacity = '0'; document.body.appendChild(input)
      try { input.select(); if (!document.execCommand('copy')) throw new Error('copy failed') } finally { input.remove() }
    }
    MessagePlugin.success('已复制')
  } catch { MessagePlugin.error('无法自动复制，请选中文本后复制') }
}

export function usePluginStore(installed: Ref<Installed[]>, refreshInstalled: () => Promise<void>) {
  const catalog = ref<Catalog>({ plugins: [], runner: { ok: false } })
  const storeError = ref(''), catalogLoading = ref(false), keyword = ref(''), runtime = ref('')
  const registries = ref<Registry[]>([]), registriesVisible = ref(false), registryError = ref(''), registryBusy = ref(false)
  const registryEditing = ref(false), editingRegistryID = ref<number | null>(null)
  const registryForm = reactive({ name: '', index_url: '', download_proxy: '', enabled: true })
  const syncing = ref(false), preparing = ref(false), installing = ref(false), upgrading = ref('')
  const githubVisible = ref(false), githubRepo = ref(''), githubPluginID = ref(''), githubError = ref('')
  const installVisible = ref(false), preview = ref<Preview | null>(null), grants = ref<string[]>([])
  const installResult = ref<InstallResult | null>(null), installError = ref(''), needsPreview = ref(false)
  const prepareInput = ref<Prepare | null>(null), sourceLabel = ref('')
  const storeBusy = computed(() => preparing.value || installing.value || !!upgrading.value)
  const filteredCatalog = computed(() => {
    const search = keyword.value.trim().toLocaleLowerCase()
    return catalog.value.plugins.filter(p => (!runtime.value || p.runtime === runtime.value) && (!search ||
      [p.name, p.plugin_id, p.description, p.author, ...(p.tags || [])].join(' ').toLocaleLowerCase().includes(search)))
  })
  const platform = computed(() => catalog.value.runner.platform || '平台未知')
  const installedVersion = computed(() => installed.value.find(p => p.plugin_id === preview.value?.entry.plugin_id)?.version)
  function updateFor(id: string) {
    const old = installed.value.find(p => p.plugin_id === id)
    return catalog.value.plugins.find(p => p.plugin_id === id && p.installed && p.update_available && !p.source_conflict && (!old?.registry_id || old.registry_id === p.registry_id))
  }
  function installDisabled(p: CatalogItem) { return storeBusy.value || p.source_conflict || !p.compatible || (p.installed && !p.update_available) || (p.runtime === 'managed_binary' && !catalog.value.runner.ok) }
  function installLabel(p: CatalogItem) {
    if (p.source_conflict) return '来源冲突'
    if (p.installed) return p.update_available ? `升级到 v${p.version}` : '已安装'
    return { managed_binary: '一键安装', local_pull: '接入本地插件', docker_compose: '生成 Compose' }[p.runtime]
  }
  async function loadCatalog() {
    catalogLoading.value = true
    try { const data = await api<Catalog>('/api/admin/plugin-store/catalog'); catalog.value = { ...data, plugins: data.plugins || [], runner: data.runner || { ok: false } }; storeError.value = '' }
    catch (e: any) { storeError.value = e.message }
    finally { catalogLoading.value = false }
  }
  async function loadRegistries() {
    try { registries.value = (await api<{ registries: Registry[] }>('/api/admin/plugin-store/registries')).registries || []; registryError.value = '' }
    catch (e: any) { registryError.value = e.message }
  }
  async function openRegistries() { registriesVisible.value = true; await loadRegistries() }
  async function syncRegistries(registryID?: number) {
    if (syncing.value) return
    syncing.value = true
    try {
      const data = await post<{ results: { registry_id: number; error?: string }[] }>('/api/admin/plugin-store/sync', registryID ? { registry_id: registryID } : {})
      const failures = (data.results || []).filter(r => r.error)
      if (failures.length) MessagePlugin.error(`部分商店源同步失败：${failures.map(r => r.error).join('；')}`)
      else MessagePlugin.success('商店目录已同步')
    } catch (e: any) { MessagePlugin.error(e.message) }
    finally { await Promise.allSettled([loadCatalog(), loadRegistries()]); syncing.value = false }
  }
  function editRegistry(value?: Registry) {
    editingRegistryID.value = value?.id ?? null; registryEditing.value = true
    Object.assign(registryForm, value ? { name: value.name, index_url: value.index_url, download_proxy: value.download_proxy, enabled: value.enabled } : { name: '', index_url: '', download_proxy: '', enabled: true })
  }
  async function registryMutation(path: string, method: string, body?: unknown) {
    if (registryBusy.value) return false
    registryBusy.value = true; registryError.value = ''
    try {
      await api(path, { method, ...(body === undefined ? {} : { body: JSON.stringify(body) }) })
      await Promise.allSettled([loadRegistries(), loadCatalog()]); MessagePlugin.success('商店源已更新'); return true
    } catch (e: any) { registryError.value = e.message; return false }
    finally { registryBusy.value = false }
  }
  async function saveRegistry() {
    const id = editingRegistryID.value
    if (await registryMutation(`/api/admin/plugin-store/registries${id === null ? '' : `/${id}`}`, id === null ? 'POST' : 'PUT', { ...registryForm })) registryEditing.value = false
  }
  async function toggleRegistry(r: Registry) { await registryMutation(`/api/admin/plugin-store/registries/${r.id}`, 'PUT', { name: r.name, index_url: r.index_url, download_proxy: r.download_proxy, enabled: !r.enabled }) }
  async function deleteRegistry(r: Registry) {
    if (await registryMutation(`/api/admin/plugin-store/registries/${r.id}`, 'DELETE')) { if (editingRegistryID.value === r.id) registryEditing.value = false }
  }
  function openGitHub() { githubRepo.value = ''; githubPluginID.value = ''; githubError.value = ''; githubVisible.value = true }
  async function prepareInstall(input: Prepare) {
    if (storeBusy.value) return
    preparing.value = true; githubError.value = ''; installError.value = ''
    try {
      const result = await post<Preview>('/api/admin/plugin-store/prepare', input)
      preview.value = result; prepareInput.value = { ...input }; installResult.value = null; needsPreview.value = false
      // Recommendations seed new installs only; upgrades begin with the administrator's current grants.
      const old = installed.value.find(p => p.plugin_id === result.entry.plugin_id)
      grants.value = [...new Set(old ? (result.granted_capabilities || []) : (result.recommended_grants || []))].filter(c => result.entry.capabilities.includes(c))
      sourceLabel.value = input.repo_url || registries.value.find(r => r.id === input.registry_id)?.name || `商店源 #${input.registry_id}`
      githubVisible.value = false; installVisible.value = true
    } catch (e: any) { if (githubVisible.value) githubError.value = e.message; else { installError.value = e.message; MessagePlugin.error(e.message) } }
    finally { preparing.value = false }
  }
  async function prepareGitHub() {
    if (!githubRepo.value.trim()) { githubError.value = '请填写 GitHub 仓库'; return }
    await prepareInstall({ repo_url: githubRepo.value.trim(), ...(githubPluginID.value.trim() ? { plugin_id: githubPluginID.value.trim() } : {}) })
  }
  async function retryPreview() { if (prepareInput.value) await prepareInstall(prepareInput.value) }
  async function confirmInstall() {
    if (!preview.value || installing.value || installResult.value || needsPreview.value) return
    installing.value = true; installError.value = ''
    const stage = preview.value, explicitGrants = [...grants.value]
    try {
      const result = await post<InstallResult>('/api/admin/plugin-store/confirm', { stage_token: stage.stage_token, granted_capabilities: explicitGrants })
      installResult.value = result
      MessagePlugin.success(result.runtime === 'docker_compose' ? 'Compose 已生成' : '插件已安装')
    } catch (e: any) { installError.value = e.message; needsPreview.value = true }
    finally { await Promise.allSettled([refreshInstalled(), loadCatalog()]); installing.value = false }
  }
  function closeInstall() { if (!installing.value) { installVisible.value = false; preview.value = null; installResult.value = null; grants.value = [] } }
  async function upgrade(id: string) {
    if (storeBusy.value) return
    upgrading.value = id
    try { const result = await post<InstallResult>(`/api/admin/plugins/${encodeURIComponent(id)}/upgrade`, {}); MessagePlugin.success(result.warning || '插件已升级，原配置与授权已保留') }
    catch (e: any) { MessagePlugin.error(e.message) }
    finally { await Promise.allSettled([refreshInstalled(), loadCatalog()]); upgrading.value = '' }
  }
  return { catalog, storeError, catalogLoading, keyword, runtime, filteredCatalog, platform, updateFor, installDisabled, installLabel,
    registries, registriesVisible, registryError, registryBusy, registryEditing, editingRegistryID, registryForm,
    syncing, preparing, installing, upgrading, storeBusy, githubVisible, githubRepo, githubPluginID, githubError,
    installVisible, preview, grants, installResult, installError, needsPreview, sourceLabel, installedVersion,
    loadCatalog, loadRegistries, openRegistries, syncRegistries, editRegistry, saveRegistry, toggleRegistry, deleteRegistry,
    openGitHub, prepareInstall, prepareGitHub, retryPreview, confirmInstall, closeInstall, upgrade }
}
