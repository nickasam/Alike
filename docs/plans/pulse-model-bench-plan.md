# 最近发生 · 模型跑分 —— 三视图实施计划

> **状态：已通过设计评审（HTML 高保真稿 `docs/design/07-pulse.html` 完成）** ｜ 归属模块：`pulse` 新增第 3 个专题
> **定位：与「GitHub 每日 Star 榜」「AI 圈大事」并列**的一级 Tab
> **视觉原型：** `docs/design/07-pulse.html`（Tab 3 · 三视图完整走查通过）
> **前置阅读：** `docs/plans/pulse-module-design.md`（首发架构 = 抓取→存储→排序→展示四步走）

---

## 电梯陈述

打工人被"哪家模型最强"这个问题淹没：GPT / Claude / Gemini / DeepSeek / Qwen 每周都在更新，每家都自称第一。**模型跑分**把 LiveBench 官方公开跑分镜像进来，用 **Leaderboard / Insights / Category Profile 三视图** 让打工人一屏看完"谁在真榜上排第几、擅长什么、和中位数差多远"，切了 X / 公众号"通稿"，只看结构化数据。

**一句话守则：** 只搬运榜单原始分数，不做主观点评、不做加权综合分、不做"我们的推荐"。谁排第几由数据源说了算，Alike 只做视觉与聚合。

---

## 一、数据源

### 1.1 唯一数据源（首发）：LiveBench

- **URL：** `https://livebench.ai/table_YYYY_MM_DD.csv` — 静态 CSV，无鉴权、无 CORS 限制
- **发布节奏：** 每 1-2 个月出一份新快照
- **本地实测：** `2024_11_25` / `2025_04_02` / `2025_04_25` / `2025_11_25` 都返回 200
- **覆盖模型：** 60+ 主流模型（OpenAI / Anthropic / Google / DeepSeek / xAI / Alibaba / Meta / Mistral）

### 1.2 快照发现算法

LiveBench 没有稳定的 `latest` 别名，collector 需要探测：

1. 从今天回溯 `lookback_days`（默认 90）天，对每天 `HEAD` 请求 `table_YYYY_MM_DD.csv`
2. 命中即用；把命中日期存回 `pulse_topics.collector_config.last_snapshot`
3. 下次抓取先从 `last_snapshot` 之后的日期试，加速探测
4. 连续 90 天全未命中 → 返回 error，scheduler 保留上次快照（沿用 pulse 现有"抓取失败不覆写"策略）

### 1.3 CSV 字段与分组

**CSV 列（2025-11-25 快照，20 列）：**
```
model, AMPS_Hard, code_completion, code_generation, connections, javascript,
math_comp, olympiad, paraphrase, plot_unscrambling, python, simplify, spatial,
story_generation, summarize, tablejoin, tablereformat, theory_of_mind, typescript,
typos, zebra_puzzle
```

> ⚠️ 与更早的快照（如 2024-11-25）不同：2025-11-25 已移除 `web_of_lies_v2`。**collector 只对存在列做均值**，不假设固定列数。

**6 大类聚合（按 LiveBench 官方分组）：**

| 大类 | key | Emoji | 子任务 |
|------|-----|-------|-------|
| 推理 | `reasoning` | 🧠 | `zebra_puzzle`, `spatial`（+ 若存在 `web_of_lies_v2`）|
| 编程 | `coding` | 💻 | `code_completion`, `code_generation`, `python`, `javascript`, `typescript` |
| 数学 | `math` | 📐 | `AMPS_Hard`, `math_comp`, `olympiad` |
| 数据分析 | `data` | 📊 | `tablejoin`, `tablereformat`, `plot_unscrambling` |
| 语言 | `language` | 📝 | `story_generation`, `summarize`, `paraphrase`, `typos`, `simplify`, `connections` |
| 指令遵循 | `if` | 🎯 | `theory_of_mind` |

**Global** = 6 大类均值的算术平均。

### 1.4 厂商识别（前缀匹配）

| model_id 前缀 | 厂商 | 品牌色 |
|--------------|-----|-------|
| `claude*` | Anthropic | `#cc785c` |
| `gpt*` / `o1*` / `o3*` / `o4*` | OpenAI | `#10a37f` |
| `gemini*` | Google | `#4285f4` |
| `grok*` | xAI | `#1d9bf0` |
| `deepseek*` | DeepSeek | `#4a6cf7` |
| `qwen*` | Alibaba | `#ff6a00` |
| `llama*` | Meta | `#0668e1` |
| `mistral*` | Mistral | `#ff7a1a` |
| `kimi*` | Moonshot | `#7c3aed` |
| `glm*` | Zhipu | `#0891b2` |
| `nova*` / `amazon*` | Amazon | `#ff9900` |
| `command*` | Cohere | `#ff7759` |
| `phi*` | Microsoft | `#5e5df0` |
| 其他 | Other | `#94a3b8` |

---

## 二、页面设计（三视图）

**Tab 顺序：** GitHub 每日 Star 榜 → AI 圈大事 → **🧪 模型跑分**（`sort_order = 3`）

### 2.1 视图段控（Leaderboard / Insights / Category Profile）

进入 Tab 3 后，顶部立即出现一个 3 段控制条 + 快照日期标签。切段仅切"视图"，不切数据。

### 2.2 视图 A · Leaderboard

**工具栏（3 组）：**
- **排序 pill：** 综合 / 🧠推理 / 💻编程 / 📐数学 / 📊数据 / 📝语言 / 🎯IF（点选后按该键降序，Rank 重编号 + 金/银/铜色）
- **厂商 pill：** 全部 / OpenAI / Anthropic / Google / DeepSeek / xAI（多选互斥，点一个即隐藏其他厂商行）
- **搜索框：** 关键词过滤 `model_id`（如 "opus" / "codex"）

**大表格（10 列 × 20 行，桌面）：**

| # | 模型 | 厂商 | 综合 | 🧠 | 💻 | 📐 | 📊 | 📝 | 🎯 |
|---|------|-----|------|----|----|----|----|----|----|
| 1 | GPT-5.1 Codex Max · xhigh | OpenAI | **80.2** | 91.0 | 64.0 | 90.9 | 67.3 | 77.6 | 90.4 |

**每分格根据分数上色（热力图）：**
- `≥90` → `.v-top` 深绿
- `≥80` → `.v-hi` 中绿
- `≥70` → `.v-mid` 中灰
- `≥50` → `.v-lo` 浅灰
- `<50` → `.v-vlo` 极浅

前 3 名 rank 数字用**金 / 银 / 铜**（对齐 04-ranking 领奖台）。

### 2.3 视图 B · Insights

四个卡片：

1. **Top 20 厂商版图**（水平条形图）
2. **综合分分布直方**（8 个 bin，30-85 分区间，色阶渐变）
3. **六大类冠军 & 中位数**（6 格网格，每格：类别 · 冠军模型 · 冠军分 · 中位数 · 领先差距）
4. **快照解读**（5 条从数据现算的结论，如 "**数据分析类最卷** — 冠军 73.2 vs 中位 47.6 差 25.6 分"）

> ⚠️ **Insights 全部由前端从原始 20 行现场聚合**——后端只返回 raw items + 每项的 6 类分数，不预计算 insights。这样切排序/筛选后 Insights 也能动态跟随。

### 2.4 视图 C · Category Profile

**类别 pill：** 🧠推理 / 💻编程 / 📐数学 / 📊数据 / 📝语言 / 🎯IF（默认选中 💻编程，产品视角最有代入感）

**面板由三块组成：**

1. **冠军大卡（左）**
   - 52px 大号分数
   - 冠军模型名 + 品牌色点 + `model_id`
   - 子任务分解（每子任务一根渐变条 + 分数，颜色分级同 Leaderboard）
2. **该类 Top 10（右）** —— 迷你条形排行，金/银/铜 rank
3. **子任务全景表（底部横跨）** —— 每子任务：最高分 / 冠军模型 / 中位数 / 领先差距

### 2.5 响应式

- **桌面（>960px）：** 完整 10 列表格 + 双列 Insights + 双列 Category Profile
- **平板（≤960px）：** 表格隐藏 `model_id`，Insights 单列，Category Profile 单列
- **手机（≤640px）：** 表格进一步压窄字号，搜索框换行到工具栏底部

---

## 三、技术改动清单

### 3.1 数据库迁移 `008_pulse_model_bench.sql`

**不改表结构**，只加一条种子：

```sql
INSERT INTO pulse_topics (
  slug, name, emoji, description, collector_kind, collector_config,
  sort_order, refresh_interval_min
) VALUES (
  'model-bench',
  '模型跑分',
  '🧪',
  '主流大模型公开 Benchmark 最新分数',
  'livebench',
  '{"limit":20,"lookback_days":90}'::jsonb,
  3,          -- 排在 GitHub(1) / AI 大事(2) 之后
  360         -- 6 小时轮询一次
) ON CONFLICT (slug) DO NOTHING;
```

### 3.2 pulse_items 的字段映射

| pulse_items 列 | 存什么 | 举例 |
|---------------|-------|------|
| `source` | `"livebench"` | 前端 `v-if` 分支 key |
| `source_id` | `model_id + "@" + snapshot_date` | `"gpt-5.1-codex-max-xhigh@2025-11-25"` |
| `title` | `display_name` | `"GPT-5.1 Codex Max · xhigh"` |
| `author` | 厂商 | `"OpenAI"` |
| `url` | `"https://livebench.ai/"` | 统一跳官网 |
| `score` | 综合均值 × 100（整数） | `8020` → 前端 `/100 → 80.2` |
| `extra` | JSONB，见下 | |

**Extra JSONB：**
```json
{
  "vendor": "OpenAI",
  "vendor_color": "#10a37f",
  "model_id": "gpt-5.1-codex-max-xhigh",
  "display_name": "GPT-5.1 Codex Max · xhigh",
  "snapshot_date": "2025-11-25",
  "scores": {
    "reasoning": 91.0,
    "coding": 64.0,
    "math": 90.9,
    "data": 67.3,
    "language": 77.6,
    "if": 90.4
  },
  "subs": {
    "zebra_puzzle": 82.0,
    "spatial": 100.0,
    "code_completion": 65.2,
    "...": 0
  }
}
```

`subs` 保留 CSV 原始子任务分，供**前端 Category Profile 视图**渲染子任务分解。这样前端拿一份数据可以驱动所有三个视图。

### 3.3 后端新增文件

- **`backend/internal/pulse/collector/livebench.go`** —— Collector 实现
- **`backend/internal/pulse/collector/livebench_test.go`** —— 单测（TDD）
- **`backend/internal/pulse/collector/testdata/livebench_2025_11_25.csv`** —— 固定测试样本（复制自 `/tmp/lb.csv`）

### 3.4 后端修改文件

- **`backend/internal/pulse/collector/init.go`** —— `Register(&LiveBench{})`
- **`backend/migrations/008_pulse_model_bench.sql`** —— 新增

### 3.5 前端修改文件

- **`frontend/pages/pulse/index.vue`** —— 在 `<template>` 中加 `v-else-if="activeSlug === 'model-bench'"` 分支，渲染三视图；`<script>` 中加交互 state / 类别 pill / 视图段控切换

---

## 四、TDD 步骤（后端）

按 red-green-refactor 顺序：

### 4.1 单测清单（先写，全 fail）

`livebench_test.go` 覆盖：

1. **`TestKind`** — `Kind()` 返回 `"livebench"`
2. **`TestParseCSV_HappyPath`** — 从固定样本 CSV 解析，返回 65 行
3. **`TestParseCSV_MissingColumn`** — 缺 `web_of_lies_v2` 列时，reasoning 类别只用可用子任务算均值，不 panic
4. **`TestAggregateCategories`** — 对已知模型（如 `gpt-5.1-codex-max-xhigh`）断言 6 大类分 = 手算值
5. **`TestVendor_Prefix`** — 表驱动，14 家厂商前缀 → 正确厂商 + 色
6. **`TestPrettify_ModelName`** — 表驱动，`claude-opus-4-5-20251101-thinking-64k-high-effort` → `Claude Opus 4.5 · thinking-64k / high`
7. **`TestFetch_Integration`** — 用 `httptest.NewServer` mock CSV endpoint，走完整 Fetch 流程，断言返回 Top 20 + Extra 结构完整
8. **`TestDiscoverSnapshot_UseLastFirst`** — cfg 里带 `last_snapshot` 时，先试 `>=` 该日期

### 4.2 实现顺序

1. `Kind()` → `TestKind` 绿
2. `parseLiveBenchCSV(reader)` → `TestParseCSV_*` 绿
3. `aggregate(scores) map[string]float64` → `TestAggregateCategories` 绿
4. `inferVendor(modelID)` → `TestVendor_Prefix` 绿
5. `prettifyModelName(modelID)` → `TestPrettify_ModelName` 绿
6. `discoverLatestSnapshot(ctx, cfg)` → `TestDiscoverSnapshot_UseLastFirst` 绿
7. `Fetch()` 组合全部 → `TestFetch_Integration` 绿

每步 `go test ./internal/pulse/collector/... -run TestXxx -v` 单跑一个 test，绿了再写下一个。

### 4.3 无第三方依赖

只用 `encoding/csv` / `net/http` / `encoding/json`—— 与既有 collector 保持依赖一致。

---

## 五、分期实施与验收

| 步骤 | 内容 | 完成判据 |
|-----|------|---------|
| **S1** | 写计划文档 | 你正在读的这份 |
| **S2** | 后端 TDD | `go test ./backend/internal/pulse/collector/...` 全绿 |
| **S3** | 数据库迁移 008 | `psql` 里 `SELECT slug FROM pulse_topics` 见到 `model-bench` |
| **S4** | 前端三视图 | `npm run build` 无 TS 报错 |
| **S5** | 本地端到端 | 本地起 dev，`/pulse` 切"模型跑分"Tab，三视图交互全 OK |
| **S6** | 提交 PR | `feat/pulse-model-bench` 推 origin |

### 5.1 生产环境验证清单（部署后必做）

- [ ] 生产 `curl -I https://livebench.ai/table_2025_11_25.csv` 返回 200
- [ ] 生产 `SELECT count(*) FROM pulse_items WHERE topic_id = (SELECT id FROM pulse_topics WHERE slug='model-bench')` ≥ 20
- [ ] 生产 `/api/pulse/topics/model-bench/items` 返回正常
- [ ] 生产 `/pulse` 页面 Tab 切换正常，三视图渲染 + 交互全 OK

### 5.2 国内网络墙备用方案

若生产环境（39.107.58.169，北京云）拉不到 `livebench.ai`：

1. **首选：** 用 `HTTPS_PROXY` 走一个海外出口代理
2. **备选：** 自建 GitHub Actions 每天从海外拉 CSV → 推到 Gitee 镜像，collector 改抓这个 raw URL
3. **兜底：** 手动 3 个月一次把 CSV commit 到 `testdata/livebench_snapshot.csv`，collector 优先抓远程，失败时读嵌入的 `embed.FS` 静态 CSV

---

## 六、开放问题（不阻塞首发）

1. **分数存储精度：** 均值 × 100 取整（79.4 → 存 7940），前端 `/100` 渲染保留 1 位小数 —— 已定
2. **快照过期显示：** LiveBench 1-2 月一次快照，若 90 天没新快照要不要在 hero 显示"⚠️ 最新快照已 XX 天未更新"？→ 建议做，M+2 加
3. **国产模型强化：** LiveBench 收录 DeepSeek 但不全，Qwen / GLM / Kimi 少 → M+2 补 SuperCLUE
4. **对比功能：** LiveBench 官网支持选 2-3 个模型对比雷达图 → M+2 评估

---

## 附录 A：Extra JSONB 完整样例

```json
{
  "vendor": "OpenAI",
  "vendor_color": "#10a37f",
  "model_id": "gpt-5.1-codex-max-xhigh",
  "display_name": "GPT-5.1 Codex Max · xhigh",
  "snapshot_date": "2025-11-25",
  "scores": {
    "reasoning": 91.0,
    "coding":    64.0,
    "math":      90.9,
    "data":      67.3,
    "language":  77.6,
    "if":        90.4,
    "global":    80.2
  },
  "subs": {
    "zebra_puzzle":       82.0,
    "spatial":           100.0,
    "code_completion":    65.2,
    "code_generation":    68.1,
    "python":             75.0,
    "javascript":         45.0,
    "typescript":         30.0,
    "AMPS_Hard":          89.0,
    "math_comp":          94.1,
    "olympiad":           89.5,
    "tablejoin":          46.8,
    "tablereformat":     100.0,
    "plot_unscrambling":  55.0,
    "story_generation":   76.5,
    "summarize":          82.3,
    "paraphrase":         71.8,
    "typos":              88.0,
    "simplify":           71.8,
    "connections":        75.0,
    "theory_of_mind":     90.4
  }
}
```

## 附录 B：为什么后端只返 raw、Insights 前端算

- **一份数据驱动三视图**——排序、筛选、类别切换后 Insights 自动跟随，无需二次请求
- **后端保持最小化**——只做 CSV 解析 + 聚合，不做业务规则（如"什么算冠军"）
- **前端换排序即可换视角**——比如切到"按编程排序"，Insights 里的"冠军 & 中位数"就自动更新为编程视角（未来迭代方向，首发先做"数据固定为综合"版）
