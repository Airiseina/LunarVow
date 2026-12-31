export let csrfToken = ''
export function setCSRF(token: string) { csrfToken = token }
export class APIError extends Error { constructor(message: string, public status: number, public field_errors: {path:string;message:string}[] = []) { super(message) } }
function requireLogin() {
  setCSRF('')
  if (typeof window !== 'undefined') window.location.hash = '#/login'
}
export async function api<T = any>(path: string, options: RequestInit = {}): Promise<T> {
  const writing = (options.method || 'GET').toUpperCase() !== 'GET'
  const send = () => {
    const headers = new Headers(options.headers)
    if (options.body && !(options.body instanceof FormData)) headers.set('Content-Type', 'application/json')
    if (writing) headers.set('X-CSRF-Token', csrfToken)
    return fetch(path, { ...options, headers, credentials: 'same-origin' })
  }
  let response = await send()
  if (response.status === 403 && writing && path !== '/api/auth/login') {
    const session = await fetch('/api/auth/session', { credentials: 'same-origin' })
    if (session.status === 401) {
      requireLogin()
      throw new APIError('请先登录', 401)
    }
    const state = await session.json().catch(() => ({}))
    if (session.status === 200 && typeof state.csrf_token === 'string' && state.csrf_token.trim()) {
      setCSRF(state.csrf_token)
      response = await send()
    }
  }
  const body = await response.json().catch(() => ({}))
  if (!response.ok) {
    if (response.status === 401 && path.startsWith('/api/admin/')) requireLogin()
    throw new APIError(body.error || `请求失败（${response.status}）`, response.status, body.field_errors || [])
  }
  return body as T
}
export const post = <T = any>(path: string, value: unknown) => api<T>(path, { method: 'POST', body: JSON.stringify(value) })

export interface GatewayRegistration {
  platform: string
  protocol: 'bilicat.v1' | 'channel.v1'
  account_id: string
  display_name: string
}
export interface GatewaySettings {
  dm_enabled: boolean
  dm_reply_max_chars: number
  browse_enabled: boolean
  browse_runs_per_day: number
  browse_interval_minutes: number
  browse_items_per_run: number
  window_start_hour: number
  window_end_hour: number
  browse_options: Record<string, unknown>
  next_browse_at?: string | null
  last_browse_at?: string | null
  last_browse_status?: string
}
export interface GatewayCircuit { bucket: string; state: string; revision: number; until?: string; reason?: string }
export interface GatewayPlatform extends GatewayRegistration {
  id: string
  source_id: string
  enabled: boolean
  online: boolean
  last_seen_at: string | null
  advertised_capabilities: string[]
  granted_capabilities: string[]
  effective_capabilities: string[]
  settings: GatewaySettings
  browse_schema: unknown
  health_json: {
    state?: string; auth?: string; baseline?: string; pending_events?: number
    unknown_writes?: number; circuits?: GatewayCircuit[]
  }
}
const platforms = '/api/admin/gateway/platforms'
const platformPath = (id: string) => platforms + '/' + encodeURIComponent(id)
export interface GatewayReply { seq: string; msg_key: string; occurred_at?: string }
export interface GatewayDelivery { action_id: string; idempotency_key: string }
export interface GatewayRecentInbound {
  event_id: string; peer_id: string; sender_name: string; msg_key: string; seq: string; msg_type: string
  text_preview: string; platform_at: string | null; revoked: boolean; created_at: string
}
export interface GatewayRecentOutbound extends GatewayDelivery {
  peer_id: string; operation: string; status: string; outcome_code: string; platform_message_id: string; created_at: string
}
export interface GatewayRecentActivity { inbound: GatewayRecentInbound[]; outbound: GatewayRecentOutbound[] }
export interface GatewayTestResult { duration_ms: number; result?: unknown }
export interface GatewayHealthResult extends GatewayTestResult {
  online: boolean; platform: string; protocol: string; effective_capabilities: string[]
  health?: GatewayPlatform['health_json']; self_info?: unknown
}
export interface GatewayInspectResult extends GatewayTestResult {
  ref: Record<string, unknown>; evidence: { video: { aid?: string; cid?: string } }
  summary: string; summary_fallback: boolean; summary_error: string
}
export interface GatewayDeliveryResult extends GatewayTestResult {
  result: { action_id: string; outcome: string; code: string; retryable: boolean; retry_after_ms: number; platform_message_id: string }
}
export interface BindingData {
  peers: {source_id:string; peer_id:string; sender_name:string}[]
  friends: {actor_id:string; qq_display_name:string; score:number}[]
  bindings: { id:string; platform:string; gateway_source_id:string; external_display_name:string; external_user_id:string; qq_actor_id:string; qq_display_name:string; score:number; reviewed_by:string; reviewed_at:string; video_forward_target:string; status:'approved'|'pending'|'rejected'|'revoked' }[]
}
const bindings = '/api/admin/gateway/bindings'
export const gatewayAPI = {
  bindings: (filters?: { status: string; platform: string }) =>
    api<BindingData>(bindings + (filters ? '?' + new URLSearchParams(filters) : '')),
  changeBinding: (op:string, id:string, body:unknown) => api(bindings + (id ? '/' + encodeURIComponent(id) + '/' + op : ''), {method:op==='settings'?'PUT':'POST',body:JSON.stringify(body)}),
  recent: (id: string) => api<GatewayRecentActivity>(platformPath(id) + '/recent'),
  testHealth: (id: string) => post<GatewayHealthResult>(platformPath(id) + '/test/health', {}),
  testInspectVideo: (id: string, input: { input?: string; bvid?: string; aid?: string; url?: string; page?: number; summarize?: boolean }) =>
    post<GatewayInspectResult>(platformPath(id) + '/test/inspect-video', input),
  testVideoComments: (id: string, input: { aid: string; cursor?: string }) =>
    post<GatewayTestResult>(platformPath(id) + '/test/video-comments', input),
  testVideoDanmaku: (id: string, input: { aid: string; cid: string }) =>
    post<GatewayTestResult>(platformPath(id) + '/test/video-danmaku', input),
  testRelation: (id: string, input: { peer_id: string }) => post<GatewayTestResult>(platformPath(id) + '/test/relation', input),
  testVerifyDM: (id: string, input: GatewayReply & { peer_id: string }) =>
    post<GatewayTestResult>(platformPath(id) + '/test/verify-dm', input),
  testDelivery: (id: string, input: GatewayDelivery) => post<GatewayDeliveryResult>(platformPath(id) + '/test/delivery', input),
  testSendVideo: (id: string, input: { channel: 'client' | 'qq'; video: { bvid?: string; aid?: string; url?: string }; note?: string; peer_id?: string; reply_to?: GatewayReply; qq_actor_id?: string }) =>
    post<GatewayTestResult & { action_id?: string; idempotency_key?: string; request_id?: string; msg_key?: string; msg_type?: number; format?: string }>(platformPath(id) + '/test/send-video', input),
  testSendDM: (id: string, input: { peer_id: string; text: string; reply_to?: GatewayReply }) =>
    post<GatewayDeliveryResult & GatewayDelivery>(platformPath(id) + '/test/send-dm', input),
  list: () => api<{ platforms: GatewayPlatform[] }>(platforms),
  create: (input: GatewayRegistration) => post<{ platform: GatewayPlatform; token: string }>(platforms, input),
  rotate: (id: string) => post<{ id: string; token: string }>(platformPath(id) + '/token', {}),
  grants: (id: string, granted_capabilities: string[], enabled: boolean) =>
    api<{ id: string }>(platformPath(id) + '/grants', { method: 'PUT', body: JSON.stringify({ granted_capabilities, enabled }) }),
  settings: (id: string, settings: GatewaySettings & { display_name?: string }) =>
    api<GatewayPlatform>(platformPath(id) + '/settings', { method: 'PUT', body: JSON.stringify(settings) }),
  browse: (id: string) => post<{ status: string; fetched: number; added: number; reason?: string }>(platformPath(id) + '/browse-now', {}),
  reset: (id: string, circuit: GatewayCircuit) =>
    post<{ id: string }>(platformPath(id) + '/circuit/reset', { bucket: circuit.bucket, expected_revision: circuit.revision }),
  disable: (id: string) => api<{ id: string }>(platformPath(id), { method: 'DELETE' }),
}

export type MoodControlMode = 'ai_auto' | 'manual'
