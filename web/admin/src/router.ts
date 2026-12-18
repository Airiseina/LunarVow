import { createRouter, createWebHashHistory } from 'vue-router'
export const pages = [
  ['dashboard', '运行概览'], ['models', '模型配置'], ['personas', '角色人设'], ['usage', '用量统计'], ['groups', '群聊管理'], ['users', '好友关系'],
  ['memories', '记忆空间'], ['library', '全局知识库'], ['stickers', '表情收藏'], ['rsi', '回复改进'], ['tasks', '后台任务'], ['plugins', '插件管理'], ['gateway', '多平台网关'], ['life-feeds', '星奈见闻'], ['schedules','定时与日程'], ['profile','形象与空间'], ['audit', '操作审计'], ['traces', '链路日志'],
] as const
const views = { gateway: () => import('./views/GatewayView.vue'), profile: () => import('./views/ProfileView.vue'), schedules: () => import('./views/SchedulesView.vue'), 'life-feeds': () => import('./views/LifeFeedView.vue'), plugins: () => import('./views/PluginsView.vue'), personas: () => import('./views/PersonasView.vue'), users: () => import('./views/UsersView.vue'), groups: () => import('./views/GroupsView.vue'), dashboard: () => import('./views/DashboardView.vue'), models: () => import('./views/ModelsView.vue'), memories: () => import('./views/MemoriesView.vue'), library: () => import('./views/LibraryView.vue'), stickers: () => import('./views/StickersView.vue'), rsi: () => import('./views/RSIView.vue'), traces: () => import('./views/TracesView.vue'), usage: () => import('./views/UsageView.vue') }
export const router = createRouter({ history: createWebHashHistory(), routes: [
  { path: '/', redirect: '/dashboard' }, { path: '/login', component: () => import('./views/LoginView.vue'), meta: { title: '登录' } },
  ...pages.map(([name, title]) => ({ path: `/${name}`, name, component: name in views ? views[name as keyof typeof views] : () => import('./views/RecordsView.vue'), meta: { title } })),
] })
