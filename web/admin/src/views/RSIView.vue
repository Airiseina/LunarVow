<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post, type MoodControlMode } from '../api'

type TabKey = 'overview' | 'rules' | 'voice' | 'learning'

const activeTab = ref<TabKey>('overview')
const busy = ref(false)
const state = ref<any>({
  Settings: {},
  Rules: [],
  Evaluations: [],
  Revisions: [],
  NightUsed: 0,
  NightQuota: 20,
  Mood: { label: '', valence: 0.15, energy: 0.55, snark: 0.5, reason: '', half_life_minutes: 180 },
  FewShots: [],
  Expressions: [],
  Jargons: [],
})
const enabled = ref('default')
const auto = ref('default')
const gate = ref('default')
const error = ref('')

const moodForm = reactive({
  control_mode: 'ai_auto' as MoodControlMode,
  label: '',
  reason: '',
  valence: 0.15,
  energy: 0.55,
  snark: 0.52,
  half_life_minutes: 180,
})
const ruleForm = reactive({ key: '', body: '' })
const fewShotForm = reactive({ id: 0, scope_key: 'global', scenario: '', user_text: '', bot_reply: '', score: 5 })
const exprForm = reactive({ situation: '', style_note: '', example: '' })
const jargonForm = reactive({ term: '', meaning: '', usage_hint: '' })

const defaultFewShots = [
  { scenario: '翘课调侃', user_text: '今天早八没去，在宿舍躺平了', bot_reply: '坏学生，待会点名可别哭。' },
  { scenario: '干蠢事吐槽', user_text: '刚出门忘带钥匙把自己反锁外面了', bot_reply: '蠢蛋，找开锁师傅吧，顺便长点记性。' },
  { scenario: '留有自我态度', user_text: '好烦啊啥都不想干，感觉整个人废了', bot_reply: '那先摆烂半小时，不过明天的活可不会自己消失。' },
  { scenario: '熟人日常短接', user_text: '中午吃啥好，选择困难症犯了', bot_reply: '闭眼去吃面，再纠结食堂都要收摊了。' },
]

const activeRulesCount = computed(() => (state.value.Rules || []).filter((r: any) => r.State === 'active').length)
const activeFewShotsCount = computed(() => (state.value.FewShots || []).filter((r: any) => r.state === 'active').length)
const stagedCount = computed(() => {
  const f = (state.value.FewShots || []).filter((r: any) => r.state === 'staged').length
  const e = (state.value.Expressions || []).filter((r: any) => r.state === 'staged').length
  const j = (state.value.Jargons || []).filter((r: any) => r.state === 'staged').length
  return f + e + j
})

function stateLabel(v: string) {
  if (v === 'active') return '生效中'
  if (v === 'staged') return '待审核'
  if (v === 'disabled') return '已停用'
  return v || '—'
}
function stateTheme(v: string): 'success' | 'warning' | 'default' {
  if (v === 'active') return 'success'
  if (v === 'staged') return 'warning'
  return 'default'
}
function sourceLabel(v: string) {
  if (v === 'harvested') return 'Bot 自动采集'
  if (v === 'manual') return '人工添加'
  if (v === 'seed') return '内置示范'
  return v || '—'
}
function scopeLabel(v: string) {
  if (v === 'bilibili_comments') return 'B站评论区'
  if (!v || v === 'global') return '全局'
  if (v.startsWith('group:')) return '群聊专属'
  if (v.startsWith('dm:')) return '私聊专属'
  return v
}
function evalScopeLabel(v: string) {
  if (v === 'global_style') return '全局风格'
  if (v === 'user_procedural') return '个人记忆'
  return '无需改动'
}
function evalScopeTheme(v: string): 'primary' | 'warning' | 'default' {
  if (v === 'global_style') return 'primary'
  if (v === 'user_procedural') return 'warning'
  return 'default'
}
function signalLabel(v: string) {
  if (v === 'positive') return '正向反馈'
  if (v === 'negative') return '负向反馈'
  return '中性样本'
}
function pct(v: number, min = 0, max = 1) {
  const n = Math.max(min, Math.min(max, Number(v || 0)))
  return Math.round(((n - min) / (max - min)) * 100)
}

async function load() {
  try {
    state.value = await api('/api/admin/rsi')
    enabled.value = state.value.Settings.EnableOverride
    auto.value = state.value.Settings.AutoOverride
    gate.value = state.value.Settings.GateOverride
    if (state.value.Mood) {
      moodForm.control_mode = state.value.Mood.control_mode || 'ai_auto'
      moodForm.label = state.value.Mood.label || ''
      moodForm.reason = state.value.Mood.reason || ''
      moodForm.valence = Number(state.value.Mood.valence ?? 0.15)
      moodForm.energy = Number(state.value.Mood.energy ?? 0.55)
      moodForm.snark = Number(state.value.Mood.snark ?? 0.52)
      moodForm.half_life_minutes = Number(state.value.Mood.half_life_minutes ?? 180)
    }
    error.value = ''
  } catch (e: any) {
    error.value = e.message
  }
}

async function action(value: unknown, msg = '已更新回复改进设置') {
  busy.value = true
  try {
    await post('/api/admin/rsi', value)
    MessagePlugin.success(msg)
    await load()
    return true
  } catch (e: any) {
    MessagePlugin.error(e.message)
    return false
  } finally {
    busy.value = false
  }
}

function option(v: string) {
  return v === 'default' ? null : v === 'true'
}

async function triggerNow() {
  busy.value = true
  try {
    await post('/api/admin/triggers', { kind: 'rsi' })
    MessagePlugin.success('已入队：将绕过夜间配额立即评判并挖掘一批')
  } catch (e: any) {
    MessagePlugin.error(e.message)
  } finally {
    busy.value = false
  }
}

async function promoteEvalRule(ev: any) {
  const key = (ev.Card?.lesson_key || '').trim()
  const body = (ev.Card?.lesson_body || '').trim()
  if (!key || !body) {
    MessagePlugin.warning('该评判没有可采纳的改进建议')
    return
  }
  await action({ operation: 'promote_rule', key, body }, '已采纳并启用为全局风格规则')
}

async function addManualRule() {
  if (!ruleForm.key.trim() || !ruleForm.body.trim()) {
    MessagePlugin.warning('请填写改进点标识和具体建议')
    return
  }
  if (!await action({ operation: 'promote_rule', key: ruleForm.key, body: ruleForm.body }, '已添加并启用全局风格规则')) return
  ruleForm.key = ''
  ruleForm.body = ''
}

async function refreshMood() {
  await action({ operation: 'mood_ai_refresh' }, 'AI 已更新今日情绪')
}

async function saveMood() {
  await action({ operation: 'mood_set', ...moodForm }, '已更新星奈当前状态')
}

async function addFewShot() {
  if (!fewShotForm.user_text.trim() || !fewShotForm.bot_reply.trim()) {
    MessagePlugin.warning('请填写对方说的话与星奈示范回复')
    return
  }
  if (!await action({ operation: 'few_shot_upsert', ...fewShotForm }, fewShotForm.id ? '已更新对话示范' : '已添加对话示范')) return
  cancelEditFewShot()
}

function editFewShot(row: any) {
  fewShotForm.id = Number(row.id || 0)
  fewShotForm.scope_key = row.scope_key || 'global'
  fewShotForm.scenario = row.scenario || ''
  fewShotForm.user_text = row.user_text || ''
  fewShotForm.bot_reply = row.bot_reply || ''
  fewShotForm.score = Number(row.score || 5)
}

function cancelEditFewShot() {
  fewShotForm.id = 0
  fewShotForm.scope_key = 'global'
  fewShotForm.scenario = ''
  fewShotForm.user_text = ''
  fewShotForm.bot_reply = ''
  fewShotForm.score = 5
}

async function collectEvalAsFewShot(ev: any) {
  if (!ev.Question || !ev.Reply) {
    MessagePlugin.warning('该评判记录缺少原问答文本')
    return
  }
  await action({
    operation: 'few_shot_upsert',
    scope_key: ev.ScopeKey || 'global',
    source_event_id: ev.EventID || '',
    scenario: ev.Card?.lesson_key || '收藏真实回复',
    user_text: ev.Question,
    bot_reply: ev.Reply,
    score: 5,
  }, '已收藏为 Few-shot 对话示范')
}

async function addExpression() {
  if (!exprForm.situation.trim() || !exprForm.style_note.trim()) {
    MessagePlugin.warning('请填写触发语境与表达习惯')
    return
  }
  if (!await action({ operation: 'expression_upsert', ...exprForm }, '已添加表达习惯')) return
  exprForm.situation = ''
  exprForm.style_note = ''
  exprForm.example = ''
}

async function addJargon() {
  if (!jargonForm.term.trim() || !jargonForm.meaning.trim()) {
    MessagePlugin.warning('请填写黑话词条与释义')
    return
  }
  if (!await action({ operation: 'jargon_upsert', ...jargonForm }, '已添加黑话词条')) return
  jargonForm.term = ''
  jargonForm.meaning = ''
  jargonForm.usage_hint = ''
}

onMounted(load)
</script>

<template>
  <div class="page-heading">
    <div>
      <p class="kicker">SELF-IMPROVEMENT &amp; PERSONA VOICE</p>
      <h1>回复改进与拟人化学习</h1>
      <p>统一管理 RSI 评判、全局风格规则、动态心情、Few-shot 对话示范、表达习惯与群黑话词典。</p>
    </div>
    <div class="toolbar">
      <span class="pill">{{ state.Settings.Enabled ? 'RSI 已启用' : 'RSI 未启用' }}</span>
      <t-button variant="outline" :loading="busy" @click="load">刷新</t-button>
      <t-button :loading="busy" @click="triggerNow">立即评判并挖掘一批</t-button>
    </div>
  </div>

  <t-alert v-if="error" theme="error" :message="error" class="mb-16" />
  <t-alert v-if="state.LastError" theme="warning" :message="'最近一次 Critic 报错：' + state.LastError + '（若使用长思考模型建议调大 RSI 超时或切换更快模型）'" class="mb-16" />

  <section class="stats-grid">
    <div class="stat-card">
      <span class="stat-label">Critic 评判模型</span>
      <strong class="stat-value mono">{{ state.CriticModel || '未绑定' }}</strong>
      <small class="muted">批内 3 路并发 · 与聊天槽隔离</small>
    </div>
    <div class="stat-card">
      <span class="stat-label">待评判队列</span>
      <strong class="stat-value">{{ state.Pending || 0 }} 条</strong>
      <small class="muted">今日夜间额度 {{ state.NightUsed || 0 }}/{{ state.NightQuota || 20 }}（手动触发不受限）</small>
    </div>
    <div class="stat-card">
      <span class="stat-label">生效规则 / 对话示范</span>
      <strong class="stat-value">{{ activeRulesCount }} / {{ activeFewShotsCount || '4(内置)' }}</strong>
      <small class="muted">待审核学习项：{{ stagedCount }} 条</small>
    </div>
    <div class="stat-card">
      <span class="stat-label">此刻星奈心情</span>
      <strong class="stat-value">{{ state.Mood?.label || '松弛带点吐槽欲' }}</strong>
      <small class="muted">吐槽欲 {{ pct(state.Mood?.snark) }}% · 活力 {{ pct(state.Mood?.energy) }}%</small>
    </div>
  </section>

  <nav class="tab-bar">
    <button :class="['tab-btn', { active: activeTab === 'overview' }]" @click="activeTab = 'overview'">
      总览与近期评判 <span class="tab-count">{{ (state.Evaluations || []).length }}</span>
    </button>
    <button :class="['tab-btn', { active: activeTab === 'rules' }]" @click="activeTab = 'rules'">
      全局风格规则与版本 <span class="tab-count">{{ (state.Rules || []).length }}</span>
    </button>
    <button :class="['tab-btn', { active: activeTab === 'voice' }]" @click="activeTab = 'voice'">
      心情与 Few-shot 示范 <span class="tab-count">{{ (state.FewShots || []).length }}</span>
    </button>
    <button :class="['tab-btn', { active: activeTab === 'learning' }]" @click="activeTab = 'learning'">
      表达习惯与群黑话 <span class="tab-count">{{ (state.Expressions || []).length + (state.Jargons || []).length }}</span>
    </button>
  </nav>

  <!-- TAB 1: 总览与近期评判 -->
  <template v-if="activeTab === 'overview'">
    <section class="card">
      <h2>运行设置</h2>
      <div class="form-row">
        <label class="field">
          <span>RSI 总开关</span>
          <select v-model="enabled">
            <option value="default">跟随部署配置</option>
            <option value="true">开启</option>
            <option value="false">关闭</option>
          </select>
        </label>
        <label class="field">
          <span>全局规则自动应用</span>
          <select v-model="auto">
            <option value="default">跟随部署配置</option>
            <option value="true">开启</option>
            <option value="false">关闭</option>
          </select>
        </label>
        <label class="field">
          <span>主动回复在线快评</span>
          <select v-model="gate">
            <option value="default">跟随部署配置</option>
            <option value="true">开启</option>
            <option value="false">关闭</option>
          </select>
        </label>
        <div class="field-action">
          <t-button :loading="busy" @click="action({ operation: 'settings', enabled: option(enabled), auto: option(auto), gate: option(gate) })">保存设置</t-button>
        </div>
      </div>
    </section>

    <section class="card">
      <div class="section-head">
        <div>
          <h2>近期评判记录</h2>
          <p class="muted">标有「个人记忆」的改进点仅写入该好友记忆；若你认为某条建议适合所有聊天，可直接点「采纳为全局规则」。</p>
        </div>
      </div>
      <p v-if="!(state.Evaluations || []).length" class="empty-tip">暂无评判记录，点击右上角「立即评判并挖掘一批」即可触发。</p>
      <div v-else class="eval-list">
        <article v-for="ev in state.Evaluations" :key="ev.ID" class="eval-item">
          <div class="eval-top">
            <div class="eval-meta">
              <strong>#{{ ev.ID }}</strong>
              <t-tag size="small" variant="outline">{{ signalLabel(ev.Signal) }}</t-tag>
              <t-tag v-if="ev.Card?.verdict" size="small" :theme="ev.Card.verdict === 'needs_improvement' ? 'warning' : 'success'" variant="light">
                {{ ev.Card.verdict === 'needs_improvement' ? '待改进' : '表现良好' }}
              </t-tag>
              <t-tag v-if="ev.Card?.scope" size="small" :theme="evalScopeTheme(ev.Card.scope)" variant="light">
                {{ evalScopeLabel(ev.Card.scope) }}
              </t-tag>
              <span class="muted small">{{ ev.Created }}</span>
            </div>
            <div v-if="ev.Card?.verdict" class="score-pills">
              <span>自然 {{ ev.Card.naturalness }}/5</span>
              <span>时机 {{ ev.Card.social_timing }}/5</span>
              <span>依据 {{ ev.Card.grounding }}/5</span>
              <span>节奏 {{ ev.Card.rhythm }}/5</span>
            </div>
          </div>

          <div v-if="ev.Card?.lesson_key || ev.Card?.lesson_body" class="eval-lesson">
            <strong v-if="ev.Card?.lesson_key">{{ ev.Card.lesson_key }}：</strong>{{ ev.Card.lesson_body }}
          </div>
          <div v-if="ev.Question || ev.Reply" class="eval-dialog">
            <div><span class="dialog-role">对方</span>{{ ev.Question || '（无正文）' }}</div>
            <div><span class="dialog-role bot">星奈</span>{{ ev.Reply || '（无正文）' }}</div>
          </div>
          <p v-if="ev.Error" class="error small">失败原因：{{ ev.Error }}</p>

          <div class="eval-actions">
            <t-button
              v-if="ev.Card?.verdict === 'needs_improvement' && ev.Card?.lesson_key && ev.Card?.lesson_body"
              size="small"
              theme="primary"
              variant="outline"
              :disabled="busy"
              @click="promoteEvalRule(ev)"
            >采纳为全局规则</t-button>
            <t-button
              v-if="ev.Question && ev.Reply"
              size="small"
              variant="text"
              :disabled="busy"
              @click="collectEvalAsFewShot(ev)"
            >收藏为 Few-shot 示范</t-button>
          </div>
        </article>
      </div>
    </section>
  </template>

  <!-- TAB 2: 全局风格规则与版本 -->
  <template v-if="activeTab === 'rules'">
    <section class="card">
      <div class="section-head">
        <div>
          <h2>全局风格规则</h2>
          <p class="muted">Bot 攒够 ≥2 条同类全局证据会自动生成规则；你也可以手动新增一条规则，或在「近期评判」里一键采纳。</p>
        </div>
      </div>
      <div class="inline-form">
        <input v-model="ruleForm.key" placeholder="改进点标识，如：time_confusion" />
        <input v-model="ruleForm.body" class="grow" placeholder="具体全局风格建议（<=120字，不含个人隐私或链接）" />
        <t-button :loading="busy" @click="addManualRule">新增并启用规则</t-button>
      </div>
      <div class="table-wrap">
        <table class="clean-table">
          <thead>
            <tr>
              <th style="width: 170px">改进点</th>
              <th>具体建议</th>
              <th style="width: 90px">证据数</th>
              <th style="width: 90px">状态</th>
              <th style="width: 90px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!(state.Rules || []).length">
              <td colspan="5" class="empty-cell">暂无全局风格规则（可在上方手动新增，或在「近期评判」中点「采纳为全局规则」）</td>
            </tr>
            <tr v-for="row in state.Rules || []" :key="row.Key">
              <td class="mono">{{ row.Key }}</td>
              <td>{{ row.Body || '（证据不足 2 条，尚未归纳文案）' }}</td>
              <td>{{ row.Support }}</td>
              <td><t-tag size="small" :theme="stateTheme(row.State)" variant="light">{{ stateLabel(row.State) }}</t-tag></td>
              <td>
                <t-button size="small" variant="text" :disabled="busy" @click="action({ operation: row.State === 'active' ? 'disabled' : 'active', key: row.Key })">
                  {{ row.State === 'active' ? '停用' : '启用' }}
                </t-button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <section class="card">
      <h2>风格版本回滚</h2>
      <p class="muted">每次启用、停用或采纳全局规则都会生成新版本，可随时一键回滚。</p>
      <div class="toolbar">
        <t-button v-for="id in state.Revisions || []" :key="id" size="small" variant="outline" :disabled="busy" @click="action({ operation: 'rollback', revision: id }, '已回滚风格版本')">回滚至版本 #{{ id }}</t-button>
        <t-button size="small" variant="text" :disabled="busy" @click="action({ operation: 'rollback', revision: 0 }, '已恢复基础风格')">恢复基础风格</t-button>
      </div>
    </section>
  </template>

  <!-- TAB 3: 心情与 Few-shot 示范 -->
  <template v-if="activeTab === 'voice'">
    <section class="card">
      <div class="section-head">
        <div>
          <h2>星奈此刻的心情 · {{ state.Mood?.label }}</h2>
          <p v-if="state.Mood?.reason">{{ state.Mood.reason }}</p>
          <p class="muted">上次 AI 调节：{{ state.Mood?.last_ai_updated_date || '暂无记录' }}</p>
        </div>
        <t-tag theme="primary" variant="light">{{ state.Mood?.control_mode === 'manual' ? '管理员手动调节' : 'AI 每日自主调节' }}</t-tag>
      </div>
      <div class="mood-meters">
        <div class="meter">
          <div class="meter-head"><span>情绪倾向 (Valence)</span><strong>{{ Number(state.Mood?.valence ?? 0).toFixed(2) }}</strong></div>
          <div class="meter-track"><div class="meter-fill" :style="{ width: pct(state.Mood?.valence, -1, 1) + '%' }" /></div>
        </div>
        <div class="meter">
          <div class="meter-head"><span>活力精力 (Energy)</span><strong>{{ Number(state.Mood?.energy ?? 0).toFixed(2) }}</strong></div>
          <div class="meter-track"><div class="meter-fill" :style="{ width: pct(state.Mood?.energy) + '%' }" /></div>
        </div>
        <div class="meter">
          <div class="meter-head"><span>吐槽欲 / 毒舌度 (Snark)</span><strong>{{ Number(state.Mood?.snark ?? 0).toFixed(2) }}</strong></div>
          <div class="meter-track"><div class="meter-fill warm" :style="{ width: pct(state.Mood?.snark) + '%' }" /></div>
        </div>
      </div>
      <div class="toolbar mt-12" role="group" aria-label="情绪调节方式">
        <button type="button" class="tab-btn" :class="{ active: moodForm.control_mode === 'ai_auto' }" :aria-pressed="moodForm.control_mode === 'ai_auto'" :disabled="busy" @click="moodForm.control_mode = 'ai_auto'">AI 每日自主调节</button>
        <button type="button" class="tab-btn" :class="{ active: moodForm.control_mode === 'manual' }" :aria-pressed="moodForm.control_mode === 'manual'" :disabled="busy" @click="moodForm.control_mode = 'manual'">管理员手动调节</button>
      </div>
      <p class="muted" v-if="moodForm.control_mode === 'ai_auto'">每天北京时间 07:00 至 23:00 自动更新一次，随后随互动和时间自然变化。切换到手动模式并保存可锁定心情。</p>
      <p class="muted" v-else>手动模式下情绪保持管理员设定，不会被自动衰减或 AI 覆盖</p>
      <div v-if="moodForm.control_mode === 'manual'" class="form-grid-6">
        <label class="field"><span>状态标签</span><input v-model="moodForm.label" placeholder="如：精神不错、带点吐槽欲" /></label>
        <label class="field"><span>心情由头（可选）</span><input v-model="moodForm.reason" placeholder="如：刚看完喜欢的新番" /></label>
        <label class="field"><span>情绪 (-1~1)</span><input v-model.number="moodForm.valence" type="number" step="0.05" min="-1" max="1" /></label>
        <label class="field"><span>活力 (0~1)</span><input v-model.number="moodForm.energy" type="number" step="0.05" min="0" max="1" /></label>
        <label class="field"><span>吐槽欲 (0~1)</span><input v-model.number="moodForm.snark" type="number" step="0.05" min="0" max="1" /></label>
      </div>
      <div class="toolbar mt-12">
        <t-button v-if="moodForm.control_mode === 'ai_auto' && state.Mood?.control_mode === 'ai_auto'" :loading="busy" @click="refreshMood">立即由 AI 更新今日情绪</t-button>
        <t-button v-else :loading="busy" @click="saveMood">保存心情设定</t-button>
      </div>
    </section>

    <section class="card">
      <div class="section-head">
        <div>
          <h2>Few-shot 真实对话示范</h2>
          <p class="muted"><strong>双来源机制：</strong>Bot 会在 RSI 评判后自动把高分自然回复暂存为「待审核」样本；你也可以随时手动添加、编辑或从「近期评判」一键收藏。未启用自定义样本时，自动生效内置 4 组默认示范。</p>
        </div>
      </div>
      <div class="inline-form">
        <input v-model="fewShotForm.scenario" placeholder="语境标签，如：翘课调侃" />
        <input v-model="fewShotForm.user_text" class="grow" placeholder="对方说的话" />
        <input v-model="fewShotForm.bot_reply" class="grow" placeholder="星奈的示范回复" />
        <t-button :loading="busy" @click="addFewShot">{{ fewShotForm.id ? '保存修改' : '添加示范' }}</t-button>
        <t-button v-if="fewShotForm.id" variant="outline" @click="cancelEditFewShot">取消</t-button>
      </div>

      <div class="table-wrap">
        <table class="clean-table">
          <thead>
            <tr>
              <th style="width: 88px">作用域</th>
              <th style="width: 110px">语境</th>
              <th>对方说</th>
              <th>星奈回</th>
              <th style="width: 105px">来源</th>
              <th style="width: 78px">状态</th>
              <th style="width: 145px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!(state.FewShots || []).length">
              <td colspan="7" class="empty-cell">暂无自定义或自动采集的样本，当前正使用下方 4 组内置示范。</td>
            </tr>
            <tr v-for="row in state.FewShots || []" :key="row.id">
              <td><t-tag size="small" variant="outline">{{ scopeLabel(row.scope_key) }}</t-tag></td>
              <td>{{ row.scenario || '—' }}</td>
              <td>{{ row.user_text }}</td>
              <td>{{ row.bot_reply }}</td>
              <td><span class="muted small">{{ sourceLabel(row.source_kind) }}</span></td>
              <td><t-tag size="small" :theme="stateTheme(row.state)" variant="light">{{ stateLabel(row.state) }}</t-tag></td>
              <td class="ops">
                <t-button size="small" variant="text" @click="editFewShot(row)">编辑</t-button>
                <t-button size="small" variant="text" :disabled="busy" @click="action({ operation: 'few_shot_state', id: row.id, state: row.state === 'active' ? 'disabled' : 'active' }, '已更新样本状态')">{{ row.state === 'active' ? '停用' : '启用' }}</t-button>
                <t-button size="small" variant="text" theme="danger" :disabled="busy" @click="action({ operation: 'few_shot_state', id: row.id, state: 'delete' }, '已删除样本')">删除</t-button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <details v-if="activeFewShotsCount === 0" class="builtin-box" open>
        <summary>当前正在生效的内置默认示范（4 组，添加并启用自定义样本后将自动接管）</summary>
        <div class="builtin-grid">
          <div v-for="item in defaultFewShots" :key="item.scenario" class="builtin-card">
            <span class="builtin-tag">{{ item.scenario }}</span>
            <p><strong>对方：</strong>{{ item.user_text }}</p>
            <p><strong>星奈：</strong>{{ item.bot_reply }}</p>
          </div>
        </div>
      </details>
    </section>
  </template>

  <!-- TAB 4: 表达习惯与群黑话 -->
  <template v-if="activeTab === 'learning'">
    <section class="card">
      <div class="section-head">
        <div>
          <h2>表达模式 / 口癖学习</h2>
          <p class="muted"><strong>双来源机制：</strong>Bot 夜间或点击「立即评判并挖掘一批」时，会自动从高分好友/群聊的近期消息里提炼地道接话习惯（默认进入「待审核」）；你也可以手动添加常用口癖。</p>
        </div>
      </div>
      <div class="inline-form">
        <input v-model="exprForm.situation" placeholder="触发语境，如：对方干蠢事翻车时" />
        <input v-model="exprForm.style_note" class="grow" placeholder="地道口语习惯" />
        <input v-model="exprForm.example" placeholder="短例句（可选）" />
        <t-button :loading="busy" @click="addExpression">添加习惯</t-button>
      </div>
      <div class="table-wrap">
        <table class="clean-table">
          <thead>
            <tr>
              <th style="width: 88px">作用域</th>
              <th style="width: 170px">触发语境</th>
              <th>表达习惯</th>
              <th style="width: 170px">例句</th>
              <th style="width: 64px">次数</th>
              <th style="width: 78px">状态</th>
              <th style="width: 110px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!(state.Expressions || []).length">
              <td colspan="7" class="empty-cell">暂无表达习惯记录（高分会话积累满 6 条有效消息后，由 Bot 自动挖掘或在此手动添加）</td>
            </tr>
            <tr v-for="row in state.Expressions || []" :key="row.id">
              <td><t-tag size="small" variant="outline">{{ scopeLabel(row.scope_key) }}</t-tag></td>
              <td>{{ row.situation }}</td>
              <td>{{ row.style_note }}</td>
              <td class="muted">{{ row.example || '—' }}</td>
              <td>{{ row.support }}</td>
              <td><t-tag size="small" :theme="stateTheme(row.state)" variant="light">{{ stateLabel(row.state) }}</t-tag></td>
              <td class="ops">
                <t-button size="small" variant="text" :disabled="busy" @click="action({ operation: 'expression_state', id: row.id, state: row.state === 'active' ? 'disabled' : 'active' }, '已更新表达习惯')">{{ row.state === 'active' ? '停用' : '启用' }}</t-button>
                <t-button size="small" variant="text" theme="danger" :disabled="busy" @click="action({ operation: 'expression_state', id: row.id, state: 'delete' }, '已删除表达习惯')">删除</t-button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <section class="card">
      <div class="section-head">
        <div>
          <h2>群组黑话 / 内部梗词典</h2>
          <p class="muted"><strong>双来源机制：</strong>Bot 自动从高分群/好友对话中挖掘反复出现的黑话与内部梗（按原会话严格隔离，不跨群泄露）；手动添加的词条默认全熟人可用，命中对话时零延迟注入释义。</p>
        </div>
      </div>
      <div class="inline-form">
        <input v-model="jargonForm.term" placeholder="黑话 / 梗词" />
        <input v-model="jargonForm.meaning" class="grow" placeholder="简短释义" />
        <input v-model="jargonForm.usage_hint" placeholder="常见用法（可选）" />
        <t-button :loading="busy" @click="addJargon">添加词条</t-button>
      </div>
      <div class="table-wrap">
        <table class="clean-table">
          <thead>
            <tr>
              <th style="width: 90px">范围</th>
              <th style="width: 130px">词条</th>
              <th>释义</th>
              <th style="width: 170px">常见用法</th>
              <th style="width: 64px">次数</th>
              <th style="width: 78px">状态</th>
              <th style="width: 110px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!(state.Jargons || []).length">
              <td colspan="7" class="empty-cell">暂无黑话词条（Bot 挖掘后进入待审，也可在上方手动录入群内常用梗）</td>
            </tr>
            <tr v-for="row in state.Jargons || []" :key="row.id">
              <td><t-tag size="small" variant="outline">{{ row.thread_id ? '会话专属' : '全局通用' }}</t-tag></td>
              <td><strong>{{ row.term }}</strong></td>
              <td>{{ row.meaning }}</td>
              <td class="muted">{{ row.usage_hint || '—' }}</td>
              <td>{{ row.occurrences }}</td>
              <td><t-tag size="small" :theme="stateTheme(row.state)" variant="light">{{ stateLabel(row.state) }}</t-tag></td>
              <td class="ops">
                <t-button size="small" variant="text" :disabled="busy" @click="action({ operation: 'jargon_state', id: row.id, state: row.state === 'active' ? 'disabled' : 'active' }, '已更新黑话状态')">{{ row.state === 'active' ? '停用' : '启用' }}</t-button>
                <t-button size="small" variant="text" theme="danger" :disabled="busy" @click="action({ operation: 'jargon_state', id: row.id, state: 'delete' }, '已删除词条')">删除</t-button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  </template>
</template>

<style scoped>
.kicker { font-size: 11px; color: var(--muted); letter-spacing: 2px; margin-bottom: 6px; }
.mb-16 { margin-bottom: 16px; }
.mt-12 { margin-top: 12px; }
.small { font-size: 12px; }
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 13px; }
.stats-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 14px; margin-bottom: 18px; }
.stat-card { background: var(--card, #fff); border: 1px solid var(--border); border-radius: 12px; padding: 14px 16px; display: flex; flex-direction: column; gap: 4px; }
.stat-label { font-size: 12px; color: var(--muted); }
.stat-value { font-size: 17px; line-height: 1.35; word-break: break-all; }
.tab-bar { display: flex; flex-wrap: wrap; gap: 8px; margin-bottom: 18px; }
.tab-btn { border: 1px solid var(--border); background: var(--card, #fff); color: inherit; border-radius: 10px; padding: 8px 14px; cursor: pointer; font-size: 14px; display: inline-flex; align-items: center; gap: 8px; transition: all 0.15s; }
.tab-btn:hover { border-color: var(--primary); }
.tab-btn.active { background: var(--primary); color: #fff; border-color: var(--primary); }
.tab-count { font-size: 12px; opacity: 0.85; background: rgba(0, 0, 0, 0.08); padding: 1px 7px; border-radius: 999px; }
.tab-btn.active .tab-count { background: rgba(255, 255, 255, 0.22); }
.section-head { display: flex; justify-content: space-between; align-items: flex-start; gap: 16px; margin-bottom: 14px; }
.section-head h2 { margin-bottom: 4px; }
.form-row { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)) auto; gap: 14px; align-items: end; }
.form-grid-6 { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px; margin-top: 14px; }
.field { display: flex; flex-direction: column; gap: 6px; font-size: 13px; }
.field input, .field select, .inline-form input { width: 100%; box-sizing: border-box; padding: 8px 10px; border: 1px solid var(--border); border-radius: 8px; background: var(--card, #fff); color: inherit; font-size: 13px; }
.inline-form { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; margin-bottom: 14px; }
.inline-form input { flex: 1 1 170px; }
.inline-form input.grow { flex: 2 1 240px; }
.table-wrap { width: 100%; overflow-x: auto; border: 1px solid var(--border); border-radius: 10px; }
.clean-table { width: 100%; border-collapse: collapse; font-size: 13px; table-layout: auto; }
.clean-table th, .clean-table td { padding: 10px 12px; text-align: left; border-bottom: 1px solid var(--border); vertical-align: top; word-break: break-word; }
.clean-table thead th { background: var(--soft); color: var(--muted); font-weight: 600; white-space: nowrap; }
.clean-table tbody tr:last-child td { border-bottom: none; }
.empty-cell, .empty-tip { text-align: center; color: var(--muted); padding: 24px 12px; }
.ops { white-space: nowrap; }
.eval-list { display: flex; flex-direction: column; gap: 12px; }
.eval-item { border: 1px solid var(--border); border-radius: 10px; padding: 14px 16px; display: flex; flex-direction: column; gap: 8px; }
.eval-top { display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 8px; }
.eval-meta { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.score-pills { display: flex; flex-wrap: wrap; gap: 6px; font-size: 12px; }
.score-pills span { background: var(--soft); padding: 2px 8px; border-radius: 6px; }
.eval-lesson { font-size: 14px; line-height: 1.6; }
.eval-dialog { background: var(--soft); border-radius: 8px; padding: 10px 12px; display: flex; flex-direction: column; gap: 6px; font-size: 13px; }
.dialog-role { display: inline-block; font-size: 11px; padding: 1px 6px; border-radius: 4px; background: rgba(0,0,0,0.08); margin-right: 8px; }
.dialog-role.bot { background: var(--primary); color: #fff; }
.eval-actions { display: flex; gap: 8px; flex-wrap: wrap; }
.mood-meters { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 14px; margin-bottom: 8px; }
.meter-head { display: flex; justify-content: space-between; font-size: 12px; margin-bottom: 6px; }
.meter-track { height: 8px; background: var(--soft); border-radius: 999px; overflow: hidden; }
.meter-fill { height: 100%; background: var(--primary); border-radius: 999px; transition: width 0.25s; }
.meter-fill.warm { background: #e37318; }
.builtin-box { margin-top: 14px; border: 1px dashed var(--border); border-radius: 10px; padding: 12px 14px; background: var(--soft); }
.builtin-box summary { cursor: pointer; font-size: 13px; font-weight: 600; }
.builtin-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 10px; margin-top: 10px; }
.builtin-card { background: var(--card, #fff); border: 1px solid var(--border); border-radius: 8px; padding: 10px 12px; font-size: 13px; }
.builtin-card p { margin: 4px 0; }
.builtin-tag { display: inline-block; font-size: 11px; color: var(--primary); font-weight: 600; margin-bottom: 4px; }
@media (max-width: 960px) {
  .stats-grid, .form-row, .form-grid-6, .mood-meters, .builtin-grid { grid-template-columns: 1fr; }
}
</style>
