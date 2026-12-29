import {
  Activity, BookOpen, Brain, CalendarClock, FileText, LayoutDashboard, ListChecks, MessagesSquare,
  Network, Puzzle, Settings2, ShieldCheck, Smile, Sparkles, Sticker, Telescope, Users, Workflow,
} from 'lucide-vue-next'
import { pages } from './router'

type Page = typeof pages[number][0]
const icons = {
  dashboard: LayoutDashboard, usage: Activity, tasks: ListChecks, traces: FileText, audit: ShieldCheck,
  models: Settings2, personas: Sparkles, rsi: Workflow,
  groups: MessagesSquare, users: Users, memories: Brain, library: BookOpen,
  'life-feeds': Telescope, schedules: CalendarClock, stickers: Sticker, profile: Smile,
  gateway: Network, plugins: Puzzle,
} satisfies Record<Page, typeof Activity>

const groups: [string, Page[]][] = [
  ['运行诊断', ['dashboard', 'usage', 'tasks', 'traces', 'audit']],
  ['对话设定', ['models', 'personas', 'rsi']],
  ['关系与记忆', ['groups', 'users', 'memories', 'library']],
  ['日常生活', ['life-feeds', 'schedules', 'stickers', 'profile']],
  ['接入扩展', ['gateway', 'plugins']],
]
const titles = Object.fromEntries(pages)

export function navigation(query = '') {
  const term = query.trim().toLowerCase()
  return groups.map(([label, names]) => ({
    label,
    links: names.map(name => ({ name, title: titles[name], path: '/' + name, icon: icons[name] }))
      .filter(link => link.title.includes(term) || link.path.includes(term)),
  })).filter(group => group.links.length)
}
