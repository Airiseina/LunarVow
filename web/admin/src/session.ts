import { defineStore } from 'pinia'
import { ref } from 'vue'
import { api, post, setCSRF } from './api'
export const useSession = defineStore('session', () => {
  const authenticated = ref(false)
  async function restore() { try { const r = await api('/api/auth/session'); authenticated.value = r.authenticated; setCSRF(r.csrf_token) } catch { authenticated.value = false; setCSRF('') } }
  async function login(username: string, password: string) { const r = await post('/api/auth/login', { username, password }); authenticated.value = true; setCSRF(r.csrf_token) }
  async function logout() { await post('/api/auth/logout', {}); authenticated.value = false; setCSRF('') }
  return { authenticated, restore, login, logout }
})
