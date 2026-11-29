import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, post, setCSRF, APIError } from './api'
afterEach(() => { vi.unstubAllGlobals(); setCSRF('') })
describe('管理接口认证与写入', () => {
  it('JSON 写入携带 Cookie 与 CSRF Header', async () => {
    const fetch = vi.fn().mockResolvedValue(new Response('{"revision":20}', { status: 200 }))
    vi.stubGlobal('fetch', fetch); setCSRF('fixture-csrf')
    await post('/api/admin/models', { operation: 'activate', revision: 20 })
    const options = fetch.mock.calls[0]![1] as RequestInit
    expect(options.credentials).toBe('same-origin')
    expect(new Headers(options.headers).get('X-CSRF-Token')).toBe('fixture-csrf')
    expect(new Headers(options.headers).get('Content-Type')).toBe('application/json')
    expect(JSON.parse(options.body as string).revision).toBe(20)
  })
  it('上传保留浏览器 multipart boundary 并携带 CSRF', async () => {
    const fetch = vi.fn().mockResolvedValue(new Response('{}', { status: 200 }))
    vi.stubGlobal('fetch', fetch); setCSRF('upload-csrf')
    const form = new FormData(); form.append('external_allowed', 'true')
    await api('/api/admin/library/upload', { method: 'POST', body: form })
    const headers = new Headers(fetch.mock.calls[0]![1].headers)
    expect(headers.has('Content-Type')).toBe(false)
    expect(headers.get('X-CSRF-Token')).toBe('upload-csrf')
  })
  it('保留服务器错误以供页面展示', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('{"error":"CSRF 校验失败"}', { status: 403 })))
    await expect(post('/api/admin/memories', {})).rejects.toMatchObject({ message: 'CSRF 校验失败', status: 403 })
    expect(new APIError('无效输入', 400)).toBeInstanceOf(Error)
  })
})
