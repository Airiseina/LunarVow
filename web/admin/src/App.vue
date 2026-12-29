<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ChevronLeft, LogOut, Menu } from 'lucide-vue-next'
import { useSession } from './session'
import { syncTheme } from './theme'
import AdminNav from './components/AdminNav.vue'
import ThemeButton from './components/ThemeButton.vue'

const route = useRoute(), router = useRouter(), session = useSession()
const ready = ref(false), collapsed = ref(false), mobileOpen = ref(false)
const menuButton = ref<HTMLButtonElement>()
syncTheme()
function closeOnDesktop() {
  if (window.innerWidth > 760) mobileOpen.value = false
}
watch(mobileOpen, async open => {
  await nextTick()
  if (open) document.querySelector<HTMLInputElement>('.mobile-nav .nav-filter input')?.focus()
  else menuButton.value?.focus()
})
watch(() => route.fullPath, () => {
  mobileOpen.value = false
  if (ready.value && !session.authenticated && route.path !== '/login') router.replace('/login')
})
onMounted(async () => {
  window.addEventListener('resize', closeOnDesktop)
  await session.restore()
  ready.value = true
  if (!session.authenticated) router.replace('/login')
})
onBeforeUnmount(() => window.removeEventListener('resize', closeOnDesktop))
async function logout() { await session.logout(); router.replace('/login') }
</script>

<template>
  <div v-if="!ready" class="loading-screen">正在连接 LunarVow…</div>
  <RouterView v-else-if="route.path === '/login'" />
  <div v-else class="admin-layout" :class="{ collapsed }">
    <aside class="sidebar">
      <AdminNav :collapsed="collapsed" />
      <button class="collapse-toggle" :aria-label="collapsed ? '展开侧栏' : '收起侧栏'"
        :title="collapsed ? '展开侧栏' : '收起侧栏'" @click="collapsed = !collapsed">
        <ChevronLeft :size="16" :class="{ rotated: collapsed }" /><span v-if="!collapsed">收起侧栏</span>
      </button>
    </aside>
    <t-drawer v-model:visible="mobileOpen" placement="left" header="管理导航" size="min(310px, 90vw)"
      :close-on-esc-keydown="true" :close-on-overlay-click="true" :footer="false" destroy-on-close drawer-class-name="mobile-nav">
      <AdminNav @select="mobileOpen = false" />
    </t-drawer>
    <section class="main-shell">
      <header class="topbar">
        <div class="breadcrumb">
          <button ref="menuButton" class="icon-button mobile-menu" aria-label="打开导航" :aria-expanded="mobileOpen" @click="mobileOpen = true">
            <Menu :size="19" />
          </button>
          <span>LunarVow</span><span>/</span><strong>{{ route.meta.title }}</strong>
        </div>
        <div class="top-actions">
          <span class="admin-dot"></span><span class="muted">管理员</span>
          <ThemeButton />
          <button class="icon-button" aria-label="退出登录" @click="logout"><LogOut :size="18" /></button>
        </div>
      </header>
      <main class="page"><RouterView :key="route.path" /></main>
      <footer>LunarVow · 在日常里，慢慢熟悉。</footer>
    </section>
  </div>
</template>
