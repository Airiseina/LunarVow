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
