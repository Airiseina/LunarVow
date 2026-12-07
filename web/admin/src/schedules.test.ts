import { expect, it, vi } from 'vitest'
import SchedulesView from './views/SchedulesView.vue'
vi.mock('tdesign-vue-next',()=>({MessagePlugin:{success:vi.fn(),error:vi.fn()}}))
vi.mock('vue',async original=>({...await original<typeof import('vue')>(),onMounted:vi.fn(),useSSRContext:()=>({modules:new Set()})}))

it('上网兴趣支持逗号和换行编辑，保留模式与排除主题',()=>{
 const page=(SchedulesView as any).setup({},{expose:vi.fn()})
 page.config.value={surf_interest_mode:'custom_only',surf_interests:[],surf_exclude_topics:[]}
 page.interests.value='游戏音乐，摄影\n料理, 散步'
 page.excluded.value='硬件榜单\n新番'
 expect(page.config.value).toMatchObject({surf_interest_mode:'custom_only',surf_interests:['游戏音乐','摄影','料理','散步'],surf_exclude_topics:['硬件榜单','新番']})
 expect(page.interests.value).toBe('游戏音乐，摄影，料理，散步')
})
