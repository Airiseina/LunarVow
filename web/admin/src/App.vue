<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Network, CalendarClock, Activity, BookOpen, Brain, ChevronLeft, Database, FileText, LayoutDashboard, LogOut, Menu, MessageCircle, Moon, Puzzle, Settings2, Sparkles, ShieldCheck, Smile, Sun, Users, Workflow } from 'lucide-vue-next'
import { useSession } from './session'
import { pages } from './router'
const route = useRoute(), router = useRouter(), session = useSession()
const ready = ref(false), collapsed = ref(false), dark = ref(localStorage.getItem('theme') === 'dark')
const icons = [LayoutDashboard, Settings2, Sparkles, Activity, MessageCircle, Users, Brain, BookOpen, Smile, Workflow, Database, Puzzle, Network, Sparkles, CalendarClock, Smile, ShieldCheck, FileText]
function theme() { document.documentElement.dataset.theme = dark.value ? 'dark' : 'light'; document.documentElement.setAttribute('theme-mode', dark.value ? 'dark' : 'light'); localStorage.setItem('theme', dark.value ? 'dark' : 'light') }
watch(dark, theme); theme()
watch(() => route.path, () => { if (ready.value && !session.authenticated && route.path !== '/login') router.replace('/login') })
onMounted(async () => { await session.restore(); ready.value = true; if (!session.authenticated) router.replace('/login') })
async function logout() { await session.logout(); router.replace('/login') }
</script>
<template>
  <div v-if="!ready" class="loading-screen">正在连接 LunarVow…</div>
  <RouterView v-else-if="route.path === '/login'" />
  <div v-else class="admin-layout" :class="{ collapsed }">
    <aside class="sidebar"><RouterLink to="/dashboard" class="brand"><span class="brand-mark">L</span><span v-if="!collapsed">LunarVow<small>好友的日常</small></span></RouterLink>
      <div v-if="!collapsed" class="nav-label">管理空间</div><nav><RouterLink v-for="([name, title], i) in pages" :key="name" :to="`/${name}`" :title="title"><component :is="icons[i]" :size="18" /><span v-if="!collapsed">{{ title }}</span></RouterLink></nav>
      <button class="collapse-toggle" @click="collapsed = !collapsed"><ChevronLeft :size="16" :class="{ rotated: collapsed }" /><span v-if="!collapsed">收起侧栏</span></button>
    </aside>
    <section class="main-shell"><header class="topbar"><div class="breadcrumb"><button class="icon-button mobile-menu" aria-label="切换菜单" @click="collapsed = !collapsed"><Menu :size="18" /></button><span>LunarVow</span><span class="muted">/</span><strong>{{ route.meta.title }}</strong></div><div class="top-actions"><span class="admin-dot"></span><span class="muted">管理员</span><button class="icon-button" :aria-label="dark ? '切换浅色' : '切换深色'" @click="dark = !dark"><Sun v-if="dark" :size="18" /><Moon v-else :size="18" /></button><button class="icon-button" aria-label="退出登录" @click="logout"><LogOut :size="18" /></button></div></header>
      <main class="page"><RouterView :key="route.path" /></main><footer>LunarVow · 在日常里，慢慢熟悉。</footer>
    </section>
  </div>
</template>
