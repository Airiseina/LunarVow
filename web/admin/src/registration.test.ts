import { expect, it, vi } from 'vitest'
import { createApp } from 'vue'
import { Alert, Select } from 'tdesign-vue-next'

vi.mock('vue-router', () => ({ createWebHashHistory: vi.fn(), createRouter: () => ({ install() {} }) }))

it('入口注册实际使用的 TDesign 提示和选择器', async () => {
  const app = createApp({})
  vi.spyOn(app, 'mount').mockImplementation(vi.fn())
  vi.doMock('vue', async original => ({ ...await original<typeof import('vue')>(), createApp: () => app }))
  await import('./main')
  expect(app.component('t-alert')).toBe(Alert)
  expect(app.component('t-select')).toBe(Select)
})
