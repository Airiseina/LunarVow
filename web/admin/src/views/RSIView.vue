<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { api, post } from '../api'
import DataTable from '../components/DataTable.vue'

const state = ref<any>({
  Settings: {},
  Rules: [],
  Evaluations: [],
  Revisions: [],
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
  label: '',
  reason: '',
  valence: 0.15,
  energy: 0.55,
  snark: 0.52,
  half_life_minutes: 180,
})
const fewShotForm = reactive({ id: 0, scope_key: 'global', scenario: '', user_text: '', bot_reply: '', score: 5 })
const exprForm = reactive({ situation: '', style_note: '', example: '' })
const jargonForm = reactive({ term: '', meaning: '', usage_hint: '' })

async function load() {
  try {
    state.value = await api('/api/admin/rsi')
    enabled.value = state.value.Settings.EnableOverride
    auto.value = state.value.Settings.AutoOverride
    gate.value = state.value.Settings.GateOverride
    if (state.value.Mood) {
      moodForm.label = state.value.Mood.label || ''
      moodForm.reason = state.value.Mood.reason || ''
      moodForm.valence = Number(state.value.Mood.valence ?? 0.15)
      moodForm.energy = Number(state.value.Mood.energy ?? 0.55)
      moodForm.snark = Number(state.value.Mood.snark ?? 0.52)
      moodForm.half_life_minutes = Number(state.value.Mood.half_life_minutes ?? 180)
    }
  } catch (e: any) {
    error.value = e.message
  }
}

async function action(value: unknown, msg = '已更新回复改进设置') {
  try {
    await post('/api/admin/rsi', value)
    MessagePlugin.success(msg)
    await load()
  } catch (e: any) {
    MessagePlugin.error(e.message)
  }
}

function option(v: string) {
  return v === 'default' ? null : v === 'true'
}

async function saveMood() {
  await action({ operation: 'mood_set', ...moodForm }, '已更新星奈当前状态')
}

async function addFewShot() {
  if (!fewShotForm.user_text.trim() || !fewShotForm.bot_reply.trim()) {
    MessagePlugin.warning('请填写对方说的话与星奈示范回复')
    return
  }
  await action({ operation: 'few_shot_upsert', ...fewShotForm }, fewShotForm.id ? '已更新对话示范' : '已添加对话示范')
  fewShotForm.id = 0
  fewShotForm.scope_key = 'global'
  fewShotForm.scenario = ''
  fewShotForm.user_text = ''
  fewShotForm.bot_reply = ''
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
  await action({ operation: 'expression_upsert', ...exprForm }, '已添加表达习惯')
  exprForm.situation = ''
  exprForm.style_note = ''
  exprForm.example = ''
}

async function addJargon() {
  if (!jargonForm.term.trim() || !jargonForm.meaning.trim()) {
    MessagePlugin.warning('请填写黑话词条与释义')
    return
  }
  await action({ operation: 'jargon_upsert', ...jargonForm }, '已添加黑话词条')
  jargonForm.term = ''
  jargonForm.meaning = ''
  jargonForm.usage_hint = ''
}

onMounted(load)
</script>

<template>
  <div class="page-heading">
    <div>
      <h1>回复改进与拟人化学习</h1>
      <p>管理 RSI 评判规则、Few-shot 真实对话示范、动态心情、表达习惯与群黑话词典。</p>
    </div>
    <span class="pill">{{ state.Settings.Enabled ? 'RSI 已启用' : 'RSI 未启用' }}</span>
  </div>
  <p class="error">{{ error }}</p>

  <section class="card">
    <h2>状态诊断</h2>
    <p>Critic：{{ state.CriticModel || '未绑定' }} · 待评判 {{ state.Pending || 0 }} 条（批内 3 路并发）</p>
    <p v-if="state.LastError" class="error">最近错误：{{ state.LastError }}</p>
    <t-button @click="post('/api/admin/triggers', { kind: 'rsi' }).then(() => MessagePlugin.success('评判与风格挖掘已入队')).catch((e) => MessagePlugin.error(e.message))">立即评判并挖掘一批</t-button>
  </section>

  <section class="card">
    <h2>星奈此刻动态心情（半衰期自动衰减）</h2>
    <p>当前生效状态：<strong>{{ state.Mood?.label || '松弛带点吐槽欲' }}</strong> · 情绪 {{ Number(state.Mood?.valence ?? 0).toFixed(2) }} · 活力 {{ Number(state.Mood?.energy ?? 0).toFixed(2) }} · 吐槽欲 {{ Number(state.Mood?.snark ?? 0).toFixed(2) }}</p>
    <div class="toolbar">
      <label>状态标签<input v-model="moodForm.label" placeholder="如：精神不错、带点吐槽欲" /></label>
      <label>由头（可选）<input v-model="moodForm.reason" placeholder="如：刚摸鱼刷完新番" /></label>
      <label>情绪(-1~1)<input v-model.number="moodForm.valence" type="number" step="0.05" min="-1" max="1" /></label>
      <label>活力(0~1)<input v-model.number="moodForm.energy" type="number" step="0.05" min="0" max="1" /></label>
      <label>吐槽欲(0~1)<input v-model.number="moodForm.snark" type="number" step="0.05" min="0" max="1" /></label>
      <label>半衰期(分)<input v-model.number="moodForm.half_life_minutes" type="number" min="30" max="1440" /></label>
      <t-button @click="saveMood">更新心情</t-button>
    </div>
  </section>

  <section class="card">
    <h2>Few-shot 真实对话示范</h2>
    <p>直接指导星奈的简短节奏与毒舌分寸；未配置活跃样本时自动使用内置默认示范，高分真实回复也会自动暂存待审。</p>
    <div class="toolbar">
      <input v-model="fewShotForm.scenario" placeholder="语境标签，如：翘课调侃" />
      <input v-model="fewShotForm.user_text" placeholder="对方说的话" />
      <input v-model="fewShotForm.bot_reply" placeholder="星奈的示范回复" />
      <t-button @click="addFewShot">{{ fewShotForm.id ? '保存修改' : '添加示范' }}</t-button>
      <t-button v-if="fewShotForm.id" variant="outline" @click="cancelEditFewShot">取消编辑</t-button>
    </div>
    <DataTable
      :rows="state.FewShots || []"
      :columns="[
        { key: 'scope_key', label: '作用域' },
        { key: 'scenario', label: '语境' },
        { key: 'user_text', label: '对方说' },
        { key: 'bot_reply', label: '星奈回' },
        { key: 'source_kind', label: '来源' },
        { key: 'state', label: '状态' },
      ]"
    >
      <template #actions="{ row }">
        <t-button size="small" variant="text" @click="editFewShot(row)">编辑</t-button>
        <t-button size="small" variant="text" @click="action({ operation: 'few_shot_state', id: row.id, state: row.state === 'active' ? 'disabled' : 'active' }, '已更新样本状态')">{{ row.state === 'active' ? '停用' : '启用' }}</t-button>
        <t-button size="small" variant="text" theme="danger" @click="action({ operation: 'few_shot_state', id: row.id, state: 'delete' }, '已删除样本')">删除</t-button>
      </template>
    </DataTable>
  </section>

  <section class="card">
    <h2>表达模式 / 口癖学习</h2>
    <p>从高分好友与群聊的真实对话里提炼地道接话习惯，审核启用后自动融入回复风格。</p>
    <div class="toolbar">
      <input v-model="exprForm.situation" placeholder="触发语境，如：对方干蠢事吐槽时" />
      <input v-model="exprForm.style_note" placeholder="地道口语习惯" />
      <input v-model="exprForm.example" placeholder="短例句（可选）" />
      <t-button @click="addExpression">添加习惯</t-button>
    </div>
    <DataTable
      :rows="state.Expressions || []"
      :columns="[
        { key: 'situation', label: '触发语境' },
        { key: 'style_note', label: '表达习惯' },
        { key: 'example', label: '例句' },
        { key: 'support', label: '次数' },
        { key: 'state', label: '状态' },
      ]"
    >
      <template #actions="{ row }">
        <t-button size="small" variant="text" @click="action({ operation: 'expression_state', id: row.id, state: row.state === 'active' ? 'disabled' : 'active' }, '已更新表达习惯')">{{ row.state === 'active' ? '停用' : '启用' }}</t-button>
        <t-button size="small" variant="text" theme="danger" @click="action({ operation: 'expression_state', id: row.id, state: 'delete' }, '已删除表达习惯')">删除</t-button>
      </template>
    </DataTable>
  </section>

  <section class="card">
    <h2>群组黑话 / 内部梗词典</h2>
    <p>启用后的黑话词条在对话命中时零延迟注入释义，未命中时不占上下文。</p>
    <div class="toolbar">
      <input v-model="jargonForm.term" placeholder="黑话/梗词" />
      <input v-model="jargonForm.meaning" placeholder="简短释义" />
      <input v-model="jargonForm.usage_hint" placeholder="常见用法（可选）" />
      <t-button @click="addJargon">添加词条</t-button>
    </div>
    <DataTable
      :rows="state.Jargons || []"
      :columns="[
        { key: 'term', label: '词条' },
        { key: 'meaning', label: '释义' },
        { key: 'usage_hint', label: '用法' },
        { key: 'occurrences', label: '出现次数' },
        { key: 'state', label: '状态' },
      ]"
    >
      <template #actions="{ row }">
        <t-button size="small" variant="text" @click="action({ operation: 'jargon_state', id: row.id, state: row.state === 'active' ? 'disabled' : 'active' }, '已更新黑话状态')">{{ row.state === 'active' ? '停用' : '启用' }}</t-button>
        <t-button size="small" variant="text" theme="danger" @click="action({ operation: 'jargon_state', id: row.id, state: 'delete' }, '已删除词条')">删除</t-button>
      </template>
    </DataTable>
  </section>

  <section class="card">
    <h2>运行设置</h2>
    <div class="toolbar">
      <label>RSI 总开关<select v-model="enabled"><option value="default">跟随部署配置</option><option value="true">开启</option><option value="false">关闭</option></select></label>
      <label>全局规则自动应用<select v-model="auto"><option value="default">跟随部署配置</option><option value="true">开启</option><option value="false">关闭</option></select></label>
      <label>主动回复在线快评<select v-model="gate"><option value="default">跟随部署配置</option><option value="true">开启</option><option value="false">关闭</option></select></label>
      <t-button @click="action({ operation: 'settings', enabled: option(enabled), auto: option(auto), gate: option(gate) })">保存设置</t-button>
    </div>
  </section>

  <section class="card">
    <h2>全局风格规则</h2>
    <DataTable :rows="state.Rules || []" :columns="[{ key: 'Key', label: '改进点' }, { key: 'Body', label: '具体建议' }, { key: 'Support', label: '独立证据' }, { key: 'State', label: '状态' }]">
      <template #actions="{ row }">
        <t-button size="small" variant="text" @click="action({ operation: row.State === 'active' ? 'disabled' : 'active', key: row.Key })">{{ row.State === 'active' ? '停用' : '启用' }}</t-button>
      </template>
    </DataTable>
  </section>

  <section class="card">
    <h2>近期评判</h2>
    <article v-for="evaluation in state.Evaluations || []" :key="evaluation.ID">
      <p>#{{ evaluation.ID }} · {{ evaluation.Signal }} · {{ evaluation.Created }}</p>
      <div v-if="evaluation.Card?.verdict" class="toolbar">
        <t-tag>自然度 {{ evaluation.Card.naturalness }}/5</t-tag>
        <t-tag>时机 {{ evaluation.Card.social_timing }}/5</t-tag>
        <t-tag>依据 {{ evaluation.Card.grounding }}/5</t-tag>
        <t-tag>节奏 {{ evaluation.Card.rhythm }}/5</t-tag>
      </div>
      <p>{{ evaluation.Card?.verdict }} · {{ evaluation.Card?.lesson_key }}</p>
      <p>{{ evaluation.Card?.lesson_body }}</p>
      <p v-if="evaluation.Question && evaluation.Reply">对话：对方「{{ evaluation.Question }}」 → 星奈「{{ evaluation.Reply }}」 <t-button size="small" variant="text" @click="collectEvalAsFewShot(evaluation)">收藏为示范</t-button></p>
      <p v-if="evaluation.Error" class="error">{{ evaluation.Error }}</p>
    </article>
  </section>

  <section class="card">
    <h2>风格版本</h2>
    <div class="toolbar">
      <t-button v-for="id in state.Revisions || []" :key="id" size="small" variant="outline" @click="action({ operation: 'rollback', revision: id })">回滚至 {{ id }}</t-button>
      <t-button size="small" variant="text" @click="action({ operation: 'rollback', revision: 0 })">恢复基础风格</t-button>
    </div>
  </section>
</template>
