<script setup lang="ts">
/**
 * BenchView —— 最近发生 · 模型跑分 三视图（动态类别版）
 * 数据源：LiveBench CSV + categories JSON 通过 /api/pulse/topics/model-bench/items 拿到 items[]
 * 三视图切换：Leaderboard / Insights / Category Profile
 *
 * 每个 item 的 extra 结构：
 *   { vendor, vendor_color, model_id, display_name, snapshot_date,
 *     categories: string[]        // 官方类别顺序 e.g. ["Reasoning","Coding","Agentic Coding",...]
 *     scores: Record<string, number>  // 类别名 -> 均分，含 "global"
 *     subs: Record<string, number>    // 原始子任务分 }
 *
 * 官方每次快照可能新增/删除类别（如 2026-06-25 新增了 Agentic Coding），
 * 本组件完全从 extra.categories 动态渲染，不硬编码类别 key。
 *
 * 见 docs/design/07-pulse.html Tab 3 + docs/plans/pulse-model-bench-plan.md
 */

interface BenchExtra {
  vendor: string
  vendor_color: string
  model_id: string
  display_name: string
  snapshot_date: string
  categories: string[]
  scores: Record<string, number>
  subs: Record<string, number>
}

interface Item {
  id: number
  score: number
  extra?: BenchExtra
}

interface Props {
  items: Item[]
}
const props = defineProps<Props>()

// —————————————— 视图切换 ——————————————
const view = ref<'board' | 'insights' | 'category'>('board')

// —————————————— 官方类别（来自 items[0].extra.categories，全局共享）——————————————
const categories = computed<string[]>(() => props.items[0]?.extra?.categories ?? [])

// 类别名 → Emoji + 中文标签（未匹配时用官方名 + 通用 emoji）
const CATEGORY_META: Record<string, { emo: string; l: string }> = {
  'Reasoning':      { emo: '🧠', l: '推理' },
  'Coding':         { emo: '💻', l: '编程' },
  'Agentic Coding': { emo: '🛠️', l: 'Agentic 编程' },
  'Mathematics':    { emo: '📐', l: '数学' },
  'Data Analysis':  { emo: '📊', l: '数据' },
  'Language':       { emo: '📝', l: '语言' },
  'IF':             { emo: '🎯', l: '指令 (IF)' },
}
function catMeta(cat: string) {
  return CATEGORY_META[cat] ?? { emo: '📎', l: cat }
}
function shortLabel(cat: string) {
  const m = catMeta(cat)
  return `${m.emo} ${m.l}`
}

// —————————————— Leaderboard 状态 ——————————————
type SortKey = string  // "global" 或某个类别名
const sortKey = ref<SortKey>('global')
const vendorFilter = ref<string>('all')
const keyword = ref('')

// 每次快照类别变了要重置 sortKey，避免选中的旧 key 找不到
watch(categories, (cats) => {
  if (sortKey.value !== 'global' && !cats.includes(sortKey.value)) {
    sortKey.value = 'global'
  }
})

// 排序按钮：'综合' + 官方顺序展开的所有类别
const sortOptions = computed(() => [
  { k: 'global' as SortKey, l: '综合' },
  ...categories.value.map(c => ({ k: c as SortKey, l: shortLabel(c) })),
])

// 厂商 pill 列表（去重、按 items 出现顺序稳定）
const vendors = computed<string[]>(() => {
  const seen = new Set<string>()
  const out: string[] = ['all']
  for (const it of props.items) {
    const v = it.extra?.vendor
    if (v && !seen.has(v)) {
      seen.add(v)
      out.push(v)
    }
  }
  return out
})

// Leaderboard 显示行：过滤 + 排序
const boardRows = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return props.items
    .filter(it => {
      if (!it.extra) return false
      if (vendorFilter.value !== 'all' && it.extra.vendor !== vendorFilter.value) return false
      if (kw && !it.extra.model_id.toLowerCase().includes(kw)) return false
      return true
    })
    .sort((a, b) => (b.extra!.scores[sortKey.value] ?? 0) - (a.extra!.scores[sortKey.value] ?? 0))
})

// —————————————— Insights ——————————————
function cellClass(v: number): string {
  if (v >= 90) return 'v-top'
  if (v >= 80) return 'v-hi'
  if (v >= 70) return 'v-mid'
  if (v >= 50) return 'v-lo'
  return 'v-vlo'
}

// 各厂商在榜单里占几席
const vendorShare = computed(() => {
  const cnt = new Map<string, { n: number; color: string }>()
  for (const it of props.items) {
    if (!it.extra) continue
    const cur = cnt.get(it.extra.vendor) || { n: 0, color: it.extra.vendor_color }
    cur.n++
    cnt.set(it.extra.vendor, cur)
  }
  return Array.from(cnt.entries())
    .map(([v, x]) => ({ vendor: v, n: x.n, color: x.color, pct: x.n / props.items.length * 100 }))
    .sort((a, b) => b.n - a.n)
})

// 综合分分布直方
const histBins = [
  [30, 40], [40, 50], [50, 60], [60, 65], [65, 70], [70, 75], [75, 80], [80, 85],
] as const

const histogram = computed(() => {
  const out = histBins.map(([a, b]) => ({
    a, b,
    n: props.items.filter(it => {
      const g = it.extra?.scores.global ?? 0
      return g >= a && g < b
    }).length,
  }))
  const mx = Math.max(1, ...out.map(x => x.n))
  return out.map(x => ({
    ...x,
    h: Math.max(4, Math.round(x.n / mx * 100)),
    tone: x.a >= 80 ? 'v-top' : x.a >= 75 ? 'v-hi' : x.a >= 65 ? 'v-mid' : 'v-lo',
  }))
})

function median(vals: number[]): number {
  if (vals.length === 0) return 0
  const s = [...vals].sort((a, b) => a - b)
  return s[Math.floor(s.length / 2)]
}

// 每类冠军 + 中位数（按官方类别顺序）
const champions = computed(() =>
  categories.value.map(cat => {
    const sorted = [...props.items].sort((a, b) => (b.extra?.scores[cat] ?? 0) - (a.extra?.scores[cat] ?? 0))
    const winner = sorted[0]
    const med = median(props.items.map(it => it.extra?.scores[cat] ?? 0))
    const meta = catMeta(cat)
    return {
      k: cat,
      l: meta.l,
      emo: meta.emo,
      winner_name: winner?.extra?.display_name ?? '',
      winner_color: winner?.extra?.vendor_color ?? '#94a3b8',
      winner_score: winner?.extra?.scores[cat] ?? 0,
      median: med,
      gap: (winner?.extra?.scores[cat] ?? 0) - med,
    }
  }),
)

// —————————————— Category Profile ——————————————
const activeCat = ref<string>('')
// 首次 items 到位时，默认选 Coding（若不存在则第一个类别）
watch(categories, (cats) => {
  if (!activeCat.value || !cats.includes(activeCat.value)) {
    activeCat.value = cats.includes('Coding') ? 'Coding' : (cats[0] ?? '')
  }
}, { immediate: true })

// 子任务 label 中文名（未匹配的用原文）
const SUB_LABELS: Record<string, string> = {
  zebra_puzzle: '斑马逻辑谜',
  spatial: '空间推理',
  web_of_lies_v2: '谎言之网 v2',
  logic_with_navigation: '带导航的逻辑推理',
  theory_of_mind: '心智理论',
  code_completion: '代码补全',
  code_generation: '代码生成',
  python: 'Python 修 bug',
  javascript: 'JS 修 bug',
  typescript: 'TS 修 bug',
  AMPS_Hard: 'AMPS 高中数学',
  math_comp: '数学竞赛',
  olympiad: '奥数题',
  integrals_with_game: '积分对局',
  tablejoin: '表格连接',
  tablereformat: '表格重排',
  plot_unscrambling: '情节还原',
  consecutive_events: '连续事件排序',
  story_generation: '故事生成',
  summarize: '摘要',
  paraphrase: '同义改写',
  typos: '错字纠正',
  simplify: '语言简化',
  connections: 'NYT Connections',
}
function subLabel(sub: string) {
  return SUB_LABELS[sub] ?? sub
}

// 当前类别的子任务列表：从任一 item 的 subs + 官方 categories 里推
const catSubs = computed<string[]>(() => {
  const cat = activeCat.value
  if (!cat) return []
  // 找到该类别定义的子任务：从 item.extra.scores[cat] 存在，反推 subs 里对应的子任务
  // 但官方 categories JSON 在 backend aggregate 时用掉了，前端只能间接判断——
  // 简化：把该类别的候选子任务从 SUB_LABELS 表里筛出来 + 判断 subs 里存在
  // 更稳妥：不依赖白名单，直接把当前 CSV 出现的所有子任务列出来，然后按前缀/名字关联
  // 但那样跨类别会串。
  // 最终选择：backend 已把 categories 完整暴露在 extra.categories，
  // 子任务归属需要 backend 再传一份 categories 详情。先用白名单做，未来 backend 加字段。
  const cand = CAT_SUB_MAP[cat] ?? []
  const seen = new Set<string>()
  for (const it of props.items) {
    if (!it.extra?.subs) continue
    for (const s of cand) {
      if (s in it.extra.subs) seen.add(s)
    }
  }
  return cand.filter(s => seen.has(s))
})

// 官方类别 → 子任务 的静态兜底表（跟 backend 抓的 categories JSON 对齐）
// 当官方新增子任务，加到这里即可。这只是 UI 层的展示顺序，聚合分数还是靠后端。
const CAT_SUB_MAP: Record<string, string[]> = {
  'Reasoning':      ['theory_of_mind', 'zebra_puzzle', 'spatial', 'logic_with_navigation', 'web_of_lies_v2'],
  'Coding':         ['code_generation', 'code_completion'],
  'Agentic Coding': ['javascript', 'typescript', 'python'],
  'Mathematics':    ['AMPS_Hard', 'integrals_with_game', 'math_comp', 'olympiad'],
  'Data Analysis':  ['consecutive_events', 'tablejoin', 'tablereformat'],
  'Language':       ['connections', 'plot_unscrambling', 'typos', 'story_generation', 'summarize', 'paraphrase'],
  'IF':             ['paraphrase', 'simplify', 'story_generation', 'summarize'],
}

const catChampion = computed(() => {
  const key = activeCat.value
  if (!key) return null
  const sorted = [...props.items].sort((a, b) => (b.extra?.scores[key] ?? 0) - (a.extra?.scores[key] ?? 0))
  return sorted[0]
})

const catTop10 = computed(() => {
  const key = activeCat.value
  if (!key) return []
  return [...props.items]
    .sort((a, b) => (b.extra?.scores[key] ?? 0) - (a.extra?.scores[key] ?? 0))
    .slice(0, 10)
})

const catSubsRows = computed(() => {
  const subs = catSubs.value
  return subs
    .map(sub => {
      const vals = props.items.map(it => it.extra?.subs?.[sub] ?? null).filter(v => v !== null) as number[]
      if (vals.length === 0) return null
      const best = props.items.reduce((max, it) => {
        const v = it.extra?.subs?.[sub] ?? 0
        return v > (max.extra?.subs?.[sub] ?? 0) ? it : max
      })
      const med = median(vals)
      const bv = best.extra?.subs?.[sub] ?? 0
      return {
        sub,
        label: subLabel(sub),
        best_v: bv,
        best_name: best.extra?.display_name ?? '',
        median: med,
        gap: bv - med,
      }
    })
    .filter(x => x !== null)
})
</script>

<template>
  <div class="bench-tab">
    <!-- 视图段控 -->
    <div class="bench-viewbar glass-card" role="tablist" aria-label="视图切换">
      <button
        class="bv-tab"
        :class="{ active: view === 'board' }"
        type="button"
        role="tab"
        :aria-selected="view === 'board'"
        @click="view = 'board'"
      >
        <AppIcon name="list" :size="14" />
        Leaderboard
        <span class="bv-cnt">{{ items.length }}</span>
      </button>
      <button
        class="bv-tab"
        :class="{ active: view === 'insights' }"
        type="button"
        role="tab"
        :aria-selected="view === 'insights'"
        @click="view = 'insights'"
      >
        <AppIcon name="bar-chart" :size="14" />
        Insights
      </button>
      <button
        class="bv-tab"
        :class="{ active: view === 'category' }"
        type="button"
        role="tab"
        :aria-selected="view === 'category'"
        @click="view = 'category'"
      >
        <AppIcon name="star" :size="14" />
        Category Profile
      </button>
      <span v-if="items[0]?.extra?.snapshot_date" class="bv-meta">
        LiveBench · 快照 {{ items[0].extra.snapshot_date }}
      </span>
    </div>

    <!-- ============ VIEW A: LEADERBOARD ============ -->
    <div v-show="view === 'board'" class="bench-view">
      <!-- 工具栏 -->
      <div class="bench-toolbar glass-card">
        <div class="tb-group">
          <span class="tb-lbl">排序</span>
          <button
            v-for="s in sortOptions"
            :key="s.k"
            class="tb-pill"
            :class="{ active: sortKey === s.k }"
            type="button"
            role="tab"
            :aria-selected="sortKey === s.k"
            @click="sortKey = s.k"
          >
            {{ s.l }}
          </button>
        </div>
        <div class="tb-group">
          <span class="tb-lbl">厂商</span>
          <button
            v-for="v in vendors"
            :key="v"
            class="tb-pill vendor"
            :class="{ active: vendorFilter === v }"
            type="button"
            :aria-pressed="vendorFilter === v"
            @click="vendorFilter = v"
          >
            {{ v === 'all' ? '全部' : v }}
          </button>
        </div>
        <div class="tb-group tb-search">
          <AppIcon name="search" :size="14" />
          <input
            v-model="keyword"
            type="text"
            placeholder="搜索模型 (如 opus / gemini / codex)"
            aria-label="搜索模型"
          >
        </div>
      </div>

      <!-- 大表格 —— 横向滚动兜底更多类别 -->
      <div class="bench-table-wrap">
        <div
          class="bench-table"
          role="table"
          aria-label="模型跑分排行"
          :style="{ '--cat-count': categories.length }"
        >
          <div class="bt-head" role="row">
            <span class="c-rank">#</span>
            <span class="c-model">模型</span>
            <span class="c-vendor">厂商</span>
            <span class="c-num c-global">综合</span>
            <span v-for="c in categories" :key="c" class="c-num" :title="c">
              {{ catMeta(c).emo }}
            </span>
          </div>
          <a
            v-for="(it, i) in boardRows"
            :key="it.id"
            class="bt-row"
            :class="{ 'rank-1': i === 0, 'rank-2': i === 1, 'rank-3': i === 2 }"
            role="row"
            href="https://livebench.ai/"
            target="_blank"
            rel="noopener"
          >
            <span class="c-rank">{{ i + 1 }}</span>
            <span class="c-model">
              <span class="m-name">{{ it.extra?.display_name || it.extra?.model_id }}</span>
              <span class="m-id">{{ it.extra?.model_id }}</span>
            </span>
            <span class="c-vendor">
              <span class="vd-dot" :style="{ background: it.extra?.vendor_color }" />
              {{ it.extra?.vendor }}
            </span>
            <span class="c-num c-global"><b>{{ (it.extra?.scores.global ?? 0).toFixed(1) }}</b></span>
            <span
              v-for="c in categories"
              :key="c"
              class="c-num"
              :class="cellClass(it.extra?.scores[c] ?? 0)"
              :title="c"
            >{{ (it.extra?.scores[c] ?? 0).toFixed(1) }}</span>
          </a>
        </div>
      </div>
      <p class="bench-hint">
        分组按 LiveBench 官方 <code>categories_YYYY_MM_DD.json</code> 权威定义（可能随快照增减）。综合 = 所有类别均值的算术平均，与 livebench.ai 一致。
      </p>
    </div>

    <!-- ============ VIEW B: INSIGHTS ============ -->
    <div v-show="view === 'insights'" class="bench-view">
      <div class="insight-grid">
        <section class="insight-card glass-card">
          <h3 class="insight-h">
            <AppIcon name="pie-chart" :size="16" /> 榜单厂商版图（{{ items.length }} 个模型）
          </h3>
          <p class="insight-sub">每家在榜上占几席，一眼看清"谁在真榜上"</p>
          <ul class="hbar-list">
            <li v-for="v in vendorShare" :key="v.vendor" class="hbar">
              <span class="hb-lbl">
                <span class="vd-dot" :style="{ background: v.color }" />
                {{ v.vendor }}
              </span>
              <span class="hb-track">
                <span
                  class="hb-fill"
                  :style="{ width: v.pct + '%', background: `linear-gradient(90deg, ${v.color}, ${v.color}cc)` }"
                />
              </span>
              <span class="hb-val"><b>{{ v.n }}</b>/{{ items.length }}</span>
            </li>
          </ul>
        </section>

        <section class="insight-card glass-card">
          <h3 class="insight-h">
            <AppIcon name="bar-chart" :size="16" /> 综合分分布
          </h3>
          <p class="insight-sub">
            共 <b>{{ items.length }}</b> 个模型 · 分数越集中越难分出高下
          </p>
          <ul class="hist-list">
            <li v-for="h in histogram" :key="h.a" class="hist-bar" :title="`${h.a}-${h.b} 分：${h.n} 个模型`">
              <span class="hb2-col" :class="h.tone" :style="{ height: h.h + '%' }">
                <span class="hb2-num">{{ h.n }}</span>
              </span>
              <span class="hb2-lbl">{{ h.a }}–{{ h.b }}</span>
            </li>
          </ul>
        </section>

        <section class="insight-card glass-card insight-wide">
          <h3 class="insight-h">
            <AppIcon name="star" :size="16" /> 类别冠军 & 中位数（{{ categories.length }} 类）
          </h3>
          <p class="insight-sub">"谁擅长什么"一目了然——差距最大的类别就是当前竞争最激烈的战场</p>
          <div class="champ-grid">
            <div v-for="c in champions" :key="c.k" class="champ-cell">
              <div class="ch-lbl"><span class="ch-emo">{{ c.emo }}</span>{{ c.l }}</div>
              <div class="ch-model">
                <span class="vd-dot" :style="{ background: c.winner_color }" />
                {{ c.winner_name }}
              </div>
              <div class="ch-scores">
                <span class="ch-best">冠军 <b>{{ c.winner_score.toFixed(1) }}</b></span>
                <span class="ch-med">中位 {{ c.median.toFixed(1) }}</span>
                <span class="ch-gap">领先 <b>+{{ c.gap.toFixed(1) }}</b></span>
              </div>
            </div>
          </div>
        </section>
      </div>
      <p class="bench-hint">Insights 由 Alike 从当前数据现场聚合——切换排序或筛选后数字会跟随更新。</p>
    </div>

    <!-- ============ VIEW C: CATEGORY PROFILE ============ -->
    <div v-show="view === 'category'" class="bench-view">
      <div class="bench-toolbar glass-card cat-toolbar">
        <span class="tb-lbl">深挖类别</span>
        <button
          v-for="c in categories"
          :key="c"
          class="tb-pill cat-pill"
          :class="{ active: activeCat === c }"
          type="button"
          role="tab"
          :aria-selected="activeCat === c"
          @click="activeCat = c"
        >
          {{ shortLabel(c) }}
        </button>
      </div>

      <div class="cat-panel">
        <section v-if="catChampion" class="glass-card cat-hero">
          <div class="ch-badge">
            {{ shortLabel(activeCat) }} · 冠军
          </div>
          <h3 class="ch-title">
            <span class="vd-dot" :style="{ background: catChampion.extra?.vendor_color }" />
            {{ catChampion.extra?.display_name }}
          </h3>
          <div class="ch-id">{{ catChampion.extra?.model_id }}</div>
          <div class="ch-big">
            <span class="ch-big-num">{{ (catChampion.extra?.scores[activeCat] ?? 0).toFixed(1) }}</span>
            <span class="ch-big-lbl">类别均分 · 满分 100</span>
          </div>
          <div v-if="catSubs.length" class="ch-sub">
            <div class="ch-sub-h">子任务分解</div>
            <div
              v-for="sub in catSubs"
              :key="sub"
              class="ch-sub-row"
            >
              <span class="csr-lbl">{{ subLabel(sub) }}</span>
              <span class="csr-bar">
                <span
                  class="csr-fill"
                  :class="cellClass(catChampion.extra?.subs?.[sub] ?? 0)"
                  :style="{ width: (catChampion.extra?.subs?.[sub] ?? 0) + '%' }"
                />
              </span>
              <span class="csr-val" :class="cellClass(catChampion.extra?.subs?.[sub] ?? 0)">
                {{ (catChampion.extra?.subs?.[sub] ?? 0).toFixed(1) }}
              </span>
            </div>
          </div>
        </section>

        <section class="glass-card cat-top">
          <div class="ct-h">
            {{ shortLabel(activeCat) }} · Top 10
          </div>
          <ul class="ct-list">
            <li v-for="(r, i) in catTop10" :key="r.id" class="ct-row">
              <span class="ct-rank">{{ i + 1 }}</span>
              <span class="ct-model">
                <span class="vd-dot" :style="{ background: r.extra?.vendor_color }" />
                {{ r.extra?.display_name }}
              </span>
              <span class="ct-bar-wrap">
                <span
                  class="ct-bar"
                  :class="cellClass(r.extra?.scores[activeCat] ?? 0)"
                  :style="{ width: (r.extra?.scores[activeCat] ?? 0) + '%' }"
                />
              </span>
              <span class="ct-val" :class="cellClass(r.extra?.scores[activeCat] ?? 0)">
                {{ (r.extra?.scores[activeCat] ?? 0).toFixed(1) }}
              </span>
            </li>
          </ul>
        </section>

        <section v-if="catSubsRows.length" class="glass-card cat-subs">
          <div class="ct-h">
            {{ shortLabel(activeCat) }} · 子任务全景
          </div>
          <div class="ct-subs-h">
            <span>子任务</span><span>最高分</span><span>中位数</span><span>差距</span>
          </div>
          <div v-for="row in catSubsRows" :key="row!.sub" class="ct-subs-row">
            <span class="csb-lbl">
              <span class="csb-name">{{ row!.label }}</span>
              <span class="csb-code">{{ row!.sub }}</span>
            </span>
            <span class="csb-best">
              <b>{{ row!.best_v.toFixed(1) }}</b>
              <span class="csb-model">{{ row!.best_name }}</span>
            </span>
            <span class="csb-med">{{ row!.median.toFixed(1) }}</span>
            <span class="csb-gap">+{{ row!.gap.toFixed(1) }}</span>
          </div>
        </section>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 视图段控 */
.bench-viewbar {
  display: flex; align-items: center; gap: 6px;
  padding: 6px; margin-bottom: 14px;
  flex-wrap: wrap;
}
.bv-tab {
  display: inline-flex; align-items: center; gap: 6px;
  padding: 8px 14px; border-radius: 12px;
  font-size: 13px; font-weight: 600; color: var(--text-dim);
  transition: all .2s ease; border: 1px solid transparent;
  background: transparent; cursor: pointer;
}
.bv-tab:hover { color: var(--text); background: var(--surface-hover); }
.bv-tab.active {
  background: var(--grad-empathy); color: #fff;
  box-shadow: var(--glow-empathy);
}
.bv-cnt {
  display: inline-flex; align-items: center; justify-content: center;
  min-width: 22px; height: 18px; padding: 0 6px; border-radius: 9px;
  font-size: 10px; font-weight: 800; background: rgba(255,255,255,.2);
}
.bv-tab:not(.active) .bv-cnt { background: var(--surface-hover); color: var(--text-mute); }
.bv-meta {
  margin-left: auto; padding: 6px 12px; font-size: 11px; color: var(--text-mute);
  font-weight: 600; letter-spacing: .02em;
}

/* 工具栏 */
.bench-toolbar {
  display: flex; align-items: center; gap: 14px; flex-wrap: wrap;
  padding: 12px 14px; margin-bottom: 12px;
}
.tb-group { display: inline-flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.tb-lbl {
  font-size: 11px; color: var(--text-mute); font-weight: 700; letter-spacing: .06em;
  text-transform: uppercase; margin-right: 2px;
}
.tb-pill {
  display: inline-flex; align-items: center; gap: 5px;
  padding: 5px 12px; border-radius: 9999px;
  font-size: 12px; font-weight: 600; color: var(--text-dim);
  border: 1px solid var(--border); background: var(--surface-solid);
  transition: all .18s ease; cursor: pointer;
}
.tb-pill:hover { border-color: var(--border-strong); color: var(--text); }
.tb-pill.active {
  background: rgba(52,211,153,.14); color: var(--empathy);
  border-color: rgba(52,211,153,.4);
}
.tb-search {
  margin-left: auto; position: relative;
  border: 1px solid var(--border); border-radius: 12px;
  background: var(--surface-solid); padding: 0 10px; min-width: 240px;
}
.tb-search input {
  padding: 7px 8px; font-size: 12px; width: 100%;
  background: transparent; border: 0; outline: 0; color: inherit;
}
.tb-search:focus-within { border-color: var(--empathy); box-shadow: 0 0 0 3px rgba(52,211,153,.15); }

/* ==================== Leaderboard 大表 ==================== */
.bench-table-wrap { overflow-x: auto; -webkit-overflow-scrolling: touch; }
.bench-table {
  background: var(--surface); border: 1px solid var(--border);
  border-radius: 16px; overflow: hidden;
  backdrop-filter: blur(20px);
  min-width: calc(42px + 250px + 128px + 74px + 60px * var(--cat-count));
}
.bt-head, .bt-row {
  display: grid;
  grid-template-columns: 42px minmax(240px, 1fr) 128px 74px repeat(var(--cat-count), 60px);
  gap: 8px; padding: 10px 14px; align-items: center;
  font-size: 12px; font-variant-numeric: tabular-nums;
  text-decoration: none; color: inherit;
}
.bt-head {
  background: rgba(148,163,184,.06);
  border-bottom: 1px solid var(--border);
  font-size: 10px; color: var(--text-mute); font-weight: 800; letter-spacing: .08em;
  text-transform: uppercase;
}
.bt-head .c-num { text-align: center; }
.bt-head .c-global { color: var(--empathy); }
.bt-row {
  border-top: 1px solid rgba(148,163,184,.04);
  transition: background .15s ease;
}
.bt-row:hover { background: var(--surface-hover); }
.bt-row .c-rank {
  font-size: 13px; font-weight: 800; color: var(--text-mute); text-align: center;
}
.bt-row.rank-1 .c-rank { color: var(--gold); }
.bt-row.rank-2 .c-rank { color: #cbd5e1; }
.bt-row.rank-3 .c-rank { color: var(--warm); }
.c-model { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.m-name {
  font-size: 13px; font-weight: 600; color: var(--text);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.m-id {
  font-size: 10px; color: var(--text-mute);
  font-family: "JetBrains Mono","Fira Code",Menlo,monospace;
  opacity: .7; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.c-vendor {
  display: inline-flex; align-items: center; gap: 5px;
  font-size: 11px; font-weight: 600; color: var(--text-dim);
}
.vd-dot { width: 8px; height: 8px; border-radius: 50%; flex-shrink: 0; display: inline-block; }
.c-num {
  display: flex; align-items: center; justify-content: center;
  padding: 4px 0; border-radius: 6px; font-weight: 700; font-size: 12px;
  color: var(--text);
}
.c-global { font-size: 14px; font-weight: 800; color: var(--empathy); }

/* 热力图分级色 */
.v-top { background: rgba(52,211,153,.22); color: var(--empathy); }
.v-hi  { background: rgba(52,211,153,.14); color: var(--empathy); }
.v-mid { background: rgba(148,163,184,.10); color: var(--text); }
.v-lo  { background: rgba(148,163,184,.06); color: var(--text-dim); }
.v-vlo { background: transparent; color: var(--text-mute); opacity: .7; }

.bench-hint {
  margin-top: 12px; padding: 10px 14px; font-size: 11px; color: var(--text-mute);
  background: rgba(52,211,153,.04); border: 1px solid rgba(52,211,153,.12);
  border-radius: 12px; line-height: 1.5;
}
.bench-hint code {
  font-family: "JetBrains Mono","Fira Code",Menlo,monospace; font-size: 10px;
  padding: 1px 5px; background: var(--surface-hover); border-radius: 4px; color: var(--empathy);
}

/* ==================== Insights ==================== */
.insight-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; }
.insight-card { padding: 18px 20px; }
.insight-wide { grid-column: 1 / -1; }
.insight-h {
  display: flex; align-items: center; gap: 8px;
  font-size: 14px; font-weight: 700; color: var(--text); margin-bottom: 4px;
}
.insight-sub { font-size: 11px; color: var(--text-mute); margin-bottom: 14px; line-height: 1.5; }

.hbar-list { display: flex; flex-direction: column; gap: 8px; }
.hbar { display: grid; grid-template-columns: 110px 1fr 50px; align-items: center; gap: 10px; font-size: 12px; }
.hb-lbl { display: inline-flex; align-items: center; gap: 6px; font-weight: 600; color: var(--text); }
.hb-lbl .vd-dot { width: 9px; height: 9px; }
.hb-track { height: 8px; background: rgba(148,163,184,.12); border-radius: 4px; overflow: hidden; }
.hb-fill { display: block; height: 100%; border-radius: 4px; transition: width .4s ease; }
.hb-val { text-align: right; font-size: 11px; color: var(--text-mute); font-variant-numeric: tabular-nums; }
.hb-val b { color: var(--text); font-weight: 800; }

.hist-list {
  display: grid; grid-template-columns: repeat(8, 1fr); gap: 6px; align-items: end;
  height: 150px; padding: 0 4px 22px; position: relative;
}
.hist-bar { position: relative; display: flex; flex-direction: column; align-items: center; height: 100%; justify-content: flex-end; gap: 4px; }
.hb2-col {
  display: flex; align-items: flex-start; justify-content: center;
  width: 100%; border-radius: 4px 4px 0 0;
  transition: all .3s ease; position: relative;
}
.hb2-col.v-top { background: linear-gradient(180deg, var(--empathy), rgba(52,211,153,.5)); }
.hb2-col.v-hi  { background: linear-gradient(180deg, var(--ai-2), rgba(34,211,238,.5)); }
.hb2-col.v-mid { background: rgba(148,163,184,.35); }
.hb2-col.v-lo  { background: rgba(148,163,184,.2); }
.hb2-num { position: absolute; top: -16px; left: 0; right: 0; text-align: center; font-size: 10px; font-weight: 800; color: var(--text); }
.hb2-lbl { position: absolute; bottom: -18px; left: 0; right: 0; text-align: center; font-size: 9px; color: var(--text-mute); font-variant-numeric: tabular-nums; }

.champ-grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: 10px; }
.champ-cell {
  padding: 12px 14px; border-radius: 12px;
  background: var(--surface-solid); border: 1px solid var(--border);
  display: flex; flex-direction: column; gap: 6px;
}
.ch-lbl {
  font-size: 11px; color: var(--text-mute); font-weight: 700; letter-spacing: .05em;
  display: flex; align-items: center; gap: 5px;
}
.ch-emo { font-size: 13px; }
.ch-model {
  font-size: 12px; font-weight: 600; color: var(--text);
  display: flex; align-items: center; gap: 6px; line-height: 1.35;
}
.ch-scores {
  display: flex; gap: 12px; font-size: 10px; color: var(--text-mute);
  padding-top: 4px; border-top: 1px dashed var(--border);
  font-variant-numeric: tabular-nums; flex-wrap: wrap;
}
.ch-best b { color: var(--empathy); font-size: 12px; font-weight: 800; margin-left: 2px; }
.ch-gap b { color: var(--warm); font-size: 12px; font-weight: 800; margin-left: 2px; }

/* ==================== Category Profile ==================== */
.cat-toolbar { gap: 8px; }
.cat-pill { font-size: 13px; padding: 6px 14px; }
.cat-panel { display: grid; grid-template-columns: minmax(0, 1.1fr) minmax(0, 1fr); gap: 14px; }
.cat-panel > .cat-subs { grid-column: 1 / -1; }

.cat-hero { padding: 20px 22px; position: relative; overflow: hidden; }
.cat-hero::before {
  content: ''; position: absolute; top: -40px; right: -40px; width: 180px; height: 180px;
  background: radial-gradient(circle, rgba(52,211,153,.16), transparent 65%); pointer-events: none;
}
.ch-badge {
  display: inline-flex; align-items: center; gap: 5px;
  padding: 4px 12px; font-size: 11px; font-weight: 700; letter-spacing: .06em;
  background: rgba(52,211,153,.14); color: var(--empathy); border-radius: 9999px;
  text-transform: uppercase;
}
.ch-title {
  display: flex; align-items: center; gap: 8px;
  font-size: 18px; font-weight: 700; color: var(--text); margin-top: 10px;
}
.ch-title .vd-dot { width: 12px; height: 12px; }
.ch-id {
  font-size: 11px; color: var(--text-mute);
  font-family: "JetBrains Mono","Fira Code",Menlo,monospace; margin-top: 2px;
}
.ch-big { margin: 14px 0 4px; display: flex; align-items: baseline; gap: 10px; }
.ch-big-num {
  font-size: 52px; font-weight: 900; line-height: 1; color: var(--empathy);
  font-variant-numeric: tabular-nums; letter-spacing: -.02em;
}
.ch-big-lbl { font-size: 11px; color: var(--text-mute); font-weight: 600; }
.ch-sub {
  margin-top: 16px; padding-top: 14px; border-top: 1px dashed var(--border);
}
.ch-sub-h {
  font-size: 10px; color: var(--text-mute); font-weight: 800; letter-spacing: .08em;
  text-transform: uppercase; margin-bottom: 8px;
}
.ch-sub-row {
  display: grid; grid-template-columns: 120px 1fr 46px;
  align-items: center; gap: 10px; padding: 5px 0; font-size: 12px;
}
.csr-lbl { color: var(--text-dim); font-weight: 500; }
.csr-bar { height: 6px; background: rgba(148,163,184,.14); border-radius: 3px; overflow: hidden; }
.csr-fill {
  display: block; height: 100%; border-radius: 3px;
  background: linear-gradient(90deg, var(--empathy), var(--ai-2));
  transition: width .5s ease;
}
.csr-fill.v-top { background: linear-gradient(90deg, var(--empathy), #22d3ee); }
.csr-fill.v-hi  { background: linear-gradient(90deg, #22d3ee, var(--empathy)); opacity: .85; }
.csr-fill.v-mid { background: rgba(148,163,184,.5); }
.csr-fill.v-lo  { background: rgba(148,163,184,.35); }
.csr-val {
  text-align: right; font-size: 12px; font-weight: 800; color: var(--text);
  font-variant-numeric: tabular-nums;
}
.csr-val.v-top, .csr-val.v-hi { color: var(--empathy); }

.cat-top { padding: 18px 20px; }
.ct-h {
  font-size: 13px; font-weight: 800; color: var(--text); margin-bottom: 14px;
  letter-spacing: -.02em;
}
.ct-list { display: flex; flex-direction: column; gap: 6px; }
.ct-row {
  display: grid; grid-template-columns: 24px 1fr 100px 42px; align-items: center; gap: 10px;
  padding: 6px 4px; font-size: 12px;
  border-radius: 8px; transition: background .15s ease;
}
.ct-row:hover { background: var(--surface-hover); }
.ct-rank { font-size: 11px; font-weight: 800; color: var(--text-mute); text-align: center; font-variant-numeric: tabular-nums; }
.ct-list .ct-row:nth-child(1) .ct-rank { color: var(--gold); }
.ct-list .ct-row:nth-child(2) .ct-rank { color: #cbd5e1; }
.ct-list .ct-row:nth-child(3) .ct-rank { color: var(--warm); }
.ct-model {
  display: flex; align-items: center; gap: 6px;
  font-size: 12px; color: var(--text); font-weight: 500;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0;
}
.ct-bar-wrap { height: 6px; background: rgba(148,163,184,.12); border-radius: 3px; overflow: hidden; }
.ct-bar {
  display: block; height: 100%; border-radius: 3px;
  background: linear-gradient(90deg, var(--empathy), var(--ai-2));
  transition: width .5s ease;
}
.ct-bar.v-mid { background: rgba(148,163,184,.4); }
.ct-bar.v-lo  { background: rgba(148,163,184,.28); }
.ct-val { text-align: right; font-size: 12px; font-weight: 800; color: var(--text); font-variant-numeric: tabular-nums; }
.ct-val.v-top, .ct-val.v-hi { color: var(--empathy); }

.cat-subs { padding: 18px 20px; }
.ct-subs-h {
  display: grid; grid-template-columns: 1.3fr 1.6fr 80px 80px; gap: 12px;
  padding: 8px 4px; font-size: 10px; color: var(--text-mute); font-weight: 800;
  letter-spacing: .08em; text-transform: uppercase;
  border-bottom: 1px solid var(--border);
}
.ct-subs-h span:nth-child(3),
.ct-subs-h span:nth-child(4) { text-align: right; }
.ct-subs-row {
  display: grid; grid-template-columns: 1.3fr 1.6fr 80px 80px; gap: 12px;
  align-items: center; padding: 10px 4px; font-size: 12px;
  border-top: 1px solid rgba(148,163,184,.05);
}
.csb-lbl { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.csb-name { font-weight: 600; color: var(--text); }
.csb-code {
  font-family: "JetBrains Mono","Fira Code",Menlo,monospace; font-size: 10px;
  color: var(--text-mute); opacity: .75;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.csb-best { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.csb-best b {
  color: var(--empathy); font-weight: 800; font-size: 14px;
  font-variant-numeric: tabular-nums; line-height: 1;
}
.csb-model {
  font-size: 11px; color: var(--text-dim);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.csb-med { text-align: right; font-size: 12px; color: var(--text-dim); font-variant-numeric: tabular-nums; }
.csb-gap { text-align: right; font-size: 12px; color: var(--warm); font-weight: 700; font-variant-numeric: tabular-nums; }

@media (max-width: 960px) {
  .insight-grid { grid-template-columns: 1fr; }
  .champ-grid { grid-template-columns: repeat(2, 1fr); }
  .cat-panel { grid-template-columns: 1fr; }
}
@media (max-width: 640px) {
  .tb-search { min-width: 100%; order: 99; }
  .ch-big-num { font-size: 42px; }
  .champ-grid { grid-template-columns: 1fr; }
  .ct-subs-h, .ct-subs-row { grid-template-columns: 1.3fr 1.6fr 60px 60px; gap: 6px; }
}
</style>
