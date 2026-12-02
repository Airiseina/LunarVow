import { createRouter, createWebHashHistory } from 'vue-router'
export const pages = [
  ['dashboard', '运行概览'], ['models', '模型配置'], ['personas', '角色人设'], ['usage', '用量统计'], ['groups', '群聊管理'], ['users', '好友关系'],
  ['memories', '记忆空间'], ['library', '全局知识库'], ['stickers', '表情收藏'], ['rsi', '回复改进'], ['briefing', '热点简报'], ['tasks', '后台任务'], ['plugins', '内置插件'], ['audit', '操作审计'], ['traces', '链路日志'],
] as const
const views = { personas: () => import('./views/PersonasView.vue'), briefing: () => import('./views/BriefingView.vue'), users: () => import('./views/UsersView.vue'), groups: () => import('./views/GroupsView.vue'), dashboard: () => import('./views/DashboardView.vue'), models: () => import('./views/ModelsView.vue'), memories: () => import('./views/MemoriesView.vue'), library: () => import('./views/LibraryView.vue'), stickers: () => import('./views/StickersView.vue'), rsi: () => import('./views/RSIView.vue'), traces: () => import('./views/TracesView.vue'), usage: () => import('./views/UsageView.vue') }
export const router = createRouter({ history: createWebHashHistory(), routes: [
  { path: '/', redirect: '/dashboard' }, { path: '/login', component: () => import('./views/LoginView.vue'), meta: { title: '登录' } },
  ...pages.map(([name, title]) => ({ path: `/${name}`, name, component: name in views ? views[name as keyof typeof views] : () => import('./views/RecordsView.vue'), meta: { title } })),
] })
