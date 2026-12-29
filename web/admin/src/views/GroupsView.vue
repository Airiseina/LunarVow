<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
import { useRelationFilter } from '../useRelationFilter'
import { usePolling } from '../usePolling'
import DataTable from '../components/DataTable.vue'
const rows = ref<any[]>([]), error = ref(''), saving = ref(false), now = ref(Date.now())
const cfg = reactive({ active_at_60_sec: 120, active_at_100_sec: 600, patrol_at_60_sec: 360, patrol_at_100_sec: 120, debounce_sec: 3, adaptive_debounce_max_sec: 8, judge_mode: 'llm_mind', score_threshold: 50 })
const fields = [{ key: 'active_at_60_sec', label: '60 分活跃窗口（秒）', min: 10, max: 7200 }, { key: 'active_at_100_sec', label: '100 分活跃窗口（秒）', min: 10, max: 7200 }, { key: 'patrol_at_60_sec', label: '60 分巡检间隔（秒）', min: 10, max: 7200 }, { key: 'patrol_at_100_sec', label: '100 分巡检间隔（秒）', min: 5, max: 7200 }, { key: 'debounce_sec', label: '微防抖（秒）', min: 1, max: 30 }, { key: 'adaptive_debounce_max_sec', label: '连续消息最长等待（秒）', min: 1, max: 60 }, { key: 'score_threshold', label: '参与分门槛', min: 10, max: 100 }] as const
const duration = (score: number, a: number, b: number) => Math.round(a + (Math.max(60, Math.min(100, score)) - 60) / 40 * (b - a))
const preview = computed(() => [60, 70, 80, 90, 100].map(score => ({ score, active: duration(score, cfg.active_at_60_sec, cfg.active_at_100_sec), patrol: duration(score, cfg.patrol_at_60_sec, cfg.patrol_at_100_sec) })))
const weatherCity = reactive({ id: '', city: '' })
async function saveWeather() { try { await post('/api/admin/groups', { id: weatherCity.id, weather_city: weatherCity.city }); MessagePlugin.success('公开天气城市已保存'); await load() } catch (e: any) { MessagePlugin.error(e.message) } }
const editScore = reactive({ id: '', score: 60 })
const { target, exact, filtered, suffix, lookup } = useRelationFilter(rows, load)
const editor = ref<'weather' | 'score'>()
const loaded = ref(false)
function edit(mode: 'weather' | 'score', row?: any) {
  editor.value = mode
  const id = row?.ID || target.value
  if (mode === 'weather') Object.assign(weatherCity, { id, city: row?.weather_city || '' })
  else Object.assign(editScore, { id, score: row?.Score ?? 60 })
}
let sequence = 0
async function load() {
  const request = ++sequence
  try {
    const data = await api('/api/admin/groups' + suffix.value)
    if (request !== sequence) return
    rows.value = data.groups || []
    if (!loaded.value) Object.assign(cfg, data.rhythm)
    loaded.value = true
    error.value = ''
  } catch (e: any) { if (request === sequence) error.value = e.message }
}
async function save() { saving.value = true; try { await post('/api/admin/groups/rhythm', cfg); MessagePlugin.success('群聊节奏已立即生效'); await load() } catch (e: any) { MessagePlugin.error(e.message) } finally { saving.value = false } }
async function mute(row: any) { try { await post('/api/admin/groups', { id: row.ID, muted: !row.Muted }); await load() } catch (e: any) { MessagePlugin.error(e.message) } }
async function proactive(row: any) { try { await post('/api/admin/groups/proactive', {id:row.ID, proactive_optout:!row.proactive_optout}); await load() } catch(e:any) { MessagePlugin.error(e.message) } }
async function setScore() { try { await post('/api/admin/relations', { kind: 'group', ...editScore }); editor.value = undefined; MessagePlugin.success('群好感度已更新'); await load() } catch (e: any) { MessagePlugin.error(e.message) } }
function status(row: any) { if (row.Score < 0) return '负分封禁'; if (row.Muted) return '已静默'; if (row.Score < 60) return '低分安静（仅响应 @）'; const end = Date.parse(row.active_until); if (end > now.value) return `活跃参与中 · 剩余 ${Math.ceil((end - now.value) / 1000)}s`; return `巡检等待中 · ${row.next_check_at ? new Date(row.next_check_at).toLocaleTimeString('zh-CN') : '即将巡检'}` }

let clock: ReturnType<typeof setInterval>
onMounted(() => { clock = setInterval(() => now.value = Date.now(), 1000) })
onBeforeUnmount(() => clearInterval(clock))
usePolling(load, 5000)
</script>

<template>
  <div class="page-heading">
    <div><h1>群聊管理</h1><p>筛选最近 50 个群，或输入完整群号精确查找。状态每 5 秒刷新。</p></div>
    <t-button variant="outline" @click="load()">刷新状态</t-button>
  </div>
  <section class="card">
    <form class="toolbar" @submit.prevent="lookup(target)">
      <input v-model.trim="target" placeholder="筛选最近 50 个群" aria-label="群号" @input="exact = ''" />
      <t-button type="submit" variant="outline">精确查找</t-button>
      <t-button v-if="target || exact" variant="text" @click="lookup('')">返回最近 50 个群</t-button>
      <t-button variant="outline" @click="edit('weather')">设置天气城市</t-button>
      <t-button @click="edit('score')">直接设分</t-button>
    </form>
    <form v-if="editor === 'weather'" class="toolbar" @submit.prevent="saveWeather">
      <label>群号<input v-model="weatherCity.id" required /></label>
      <label>公开天气城市<input v-model="weatherCity.city" placeholder="留空使用全局配置" /></label>
      <t-button type="submit">保存天气城市</t-button>
      <t-button variant="text" @click="editor = undefined">取消</t-button>
    </form>
    <form v-if="editor === 'score'" class="toolbar" @submit.prevent="setScore">
      <label>群号<input v-model="editScore.id" required /></label>
      <label>好感度<input v-model.number="editScore.score" type="number" min="-100" max="100" required /></label>
      <t-button type="submit">保存分数</t-button>
      <t-button variant="text" @click="editor = undefined">取消</t-button>
    </form>
    <DataTable :rows="filtered" :error="error" :loading="!loaded && !error" :empty="exact ? '没有找到该群' : '暂无匹配群聊'"
      :columns="[{ key: 'ID', label: '群号' }, { key: 'Score', label: '好感度' }, { key: 'weather_city', label: '公开天气城市' }, { key: 'state', label: '当前状态' }, { key: 'rhythm', label: '当前曲线' }]"><template #state="{ row }"><span class="pill" :class="row.Score < 0 ? 'bad' : row.Muted || row.Score < 60 ? 'warn' : Date.parse(row.active_until) > now ? 'good' : ''">{{ status(row) }}</span></template><template #rhythm="{ row }">{{ row.Score >= 60 ? `窗口 ${duration(row.Score, cfg.active_at_60_sec, cfg.active_at_100_sec)}s / 间隔 ${duration(row.Score, cfg.patrol_at_60_sec, cfg.patrol_at_100_sec)}s` : '—' }}</template><template #actions="{ row }">
        <t-button size="small" variant="text" @click="edit('score', row)">调整分数</t-button>
        <t-button size="small" variant="text" @click="edit('weather', row)">天气城市</t-button>
        <t-button size="small" variant="text" @click="proactive(row)">{{ row.proactive_optout ? '允许主动开场' : '禁主动开场' }}</t-button><t-button size="small" variant="text" @click="mute(row)">{{ row.Muted ? '解除静默' : '静默' }}</t-button></template>
    </DataTable>
  </section>
  <details v-if="loaded" class="card">
    <summary>高分群节奏设置</summary>
    <form @submit.prevent="save"><div class="form-grid"><label>接话判断<select v-model="cfg.judge_mode"><option value="llm_mind">模型综合判断</option><option value="heuristic">规则打分</option></select></label><label v-for="f in fields" :key="f.key">{{ f.label }}<input v-model.number="cfg[f.key]" type="number" :min="f.min" :max="f.max" required /></label></div><div class="toolbar" style="margin-top:18px"><t-button type="submit" :loading="saving">保存节奏设置</t-button><small class="muted">保存即时生效，可调整到秒级验证。近期发言使用软扣分。</small></div></form><DataTable :rows="preview" :columns="[{ key: 'score', label: '好感度' }, { key: 'active', label: '活跃窗口（秒）' }, { key: 'patrol', label: '巡检间隔（秒）' }]" />
  </details>
</template>
