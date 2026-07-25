// Package collector: LiveBench 抓取实现。
// LiveBench 每 1-2 个月发布一份 table_YYYY_MM_DD.csv 静态资源到 https://livebench.ai/。
// 无鉴权、无 CORS 限制、字段结构相对稳定；缺点是没有 "latest" 别名，
// 需要按日期回溯探测。
//
// 数据流：
//  1. discoverLatestSnapshot: 从 last_snapshot（若有）或"今天"回溯 N 天，
//     对每个候选日期 HEAD /table_${date}.csv，命中即用
//  2. GET 该日期的 CSV → 解析 → 每行是一个模型
//  3. aggregate: 按 LiveBench 官方 6 大类分组，对可用子任务求均值
//  4. 排序取 Top N → 组装 Item（title/author/score/extra）
//
// 见 docs/plans/pulse-model-bench-plan.md。
package collector

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

// LiveBench 抓取 LiveBench 主榜。
// 主分 = 6 大类均值（×100 取整存 Item.Score），前端渲染时 /100 → 79.4。
// baseURL 允许测试注入 mock（默认 https://livebench.ai）。
type LiveBench struct {
	baseURL string
}

func (l *LiveBench) Kind() string { return "livebench" }

func (l *LiveBench) endpoint() string {
	if l.baseURL == "" {
		return "https://livebench.ai"
	}
	return l.baseURL
}

// liveBenchConfig 从 pulse_topics.collector_config 反序列化。
type liveBenchConfig struct {
	Limit        int    `json:"limit"`         // Top N，默认 20
	LookbackDays int    `json:"lookback_days"` // 回溯窗口，默认 90
	LastSnapshot string `json:"last_snapshot"` // 上次命中的日期（YYYY_MM_DD），加速探测
}

// liveBenchRow 是解析后的单个模型行。
type liveBenchRow struct {
	modelID string
	subs    map[string]float64 // 原始子任务分（列名 → 分数）
}

// liveBenchCategoryGroups 是 6 大类到子任务列名的映射。
// 与 LiveBench 官网聚合方式一致；对不存在的列宽容处理（只算存在的列的均值）。
var liveBenchCategoryGroups = []struct {
	key  string
	subs []string
}{
	{"reasoning", []string{"web_of_lies_v2", "zebra_puzzle", "spatial"}},
	{"coding", []string{"code_completion", "code_generation", "python", "javascript", "typescript"}},
	{"math", []string{"AMPS_Hard", "math_comp", "olympiad"}},
	{"data", []string{"tablejoin", "tablereformat", "plot_unscrambling"}},
	{"language", []string{"story_generation", "summarize", "paraphrase", "typos", "simplify", "connections"}},
	{"if", []string{"theory_of_mind"}},
}

// liveBenchExtra 序列化进 pulse_items.extra (JSONB)。
type liveBenchExtra struct {
	Vendor       string             `json:"vendor"`
	VendorColor  string             `json:"vendor_color"`
	ModelID      string             `json:"model_id"`
	DisplayName  string             `json:"display_name"`
	SnapshotDate string             `json:"snapshot_date"`
	Scores       map[string]float64 `json:"scores"`
	Subs         map[string]float64 `json:"subs"`
}

// Fetch 拉一次 LiveBench 快照。
// 失败时返回 error（scheduler 不覆写数据库，前端仍看上次成功的快照）。
func (l *LiveBench) Fetch(ctx context.Context, rawCfg json.RawMessage) ([]Item, error) {
	cfg := liveBenchConfig{Limit: 20, LookbackDays: 90}
	if len(rawCfg) > 0 {
		_ = json.Unmarshal(rawCfg, &cfg)
	}
	if cfg.Limit <= 0 || cfg.Limit > 100 {
		cfg.Limit = 20
	}
	if cfg.LookbackDays <= 0 || cfg.LookbackDays > 365 {
		cfg.LookbackDays = 90
	}

	// 1. 探测最新可用快照
	snapshotDate, csvBody, err := l.discoverLatestSnapshot(ctx, cfg.LastSnapshot, cfg.LookbackDays)
	if err != nil {
		return nil, fmt.Errorf("livebench: discover snapshot: %w", err)
	}

	// 2. 解析
	rows, err := parseLiveBenchCSV(strings.NewReader(csvBody))
	if err != nil {
		return nil, fmt.Errorf("livebench: parse csv: %w", err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("livebench: empty csv")
	}

	// 3. 聚合 + 排序
	type scoredRow struct {
		row    liveBenchRow
		scores map[string]float64
	}
	scored := make([]scoredRow, 0, len(rows))
	for _, r := range rows {
		scored = append(scored, scoredRow{row: r, scores: aggregate(r.subs)})
	}
	sort.Slice(scored, func(i, j int) bool {
		return scored[i].scores["global"] > scored[j].scores["global"]
	})
	if len(scored) > cfg.Limit {
		scored = scored[:cfg.Limit]
	}

	// 4. 组装 Item
	// snapshotDate 是 YYYY_MM_DD，转成 YYYY-MM-DD 存
	displayDate := strings.ReplaceAll(snapshotDate, "_", "-")
	items := make([]Item, 0, len(scored))
	for _, s := range scored {
		vendor, color := inferVendor(s.row.modelID)
		display := prettifyModelName(s.row.modelID)
		extra := liveBenchExtra{
			Vendor:       vendor,
			VendorColor:  color,
			ModelID:      s.row.modelID,
			DisplayName:  display,
			SnapshotDate: displayDate,
			Scores:       s.scores,
			Subs:         s.row.subs,
		}
		extraJSON, _ := json.Marshal(extra)

		items = append(items, Item{
			Source:   "livebench",
			SourceID: s.row.modelID + "@" + displayDate,
			Title:    display,
			Summary:  "", // 前端从 extra 拿字段渲染，不用 summary
			URL:      "https://livebench.ai/",
			Author:   vendor,
			Score:    int(s.scores["global"]*100 + 0.5), // 四舍五入取整
			Extra:    extraJSON,
		})
	}
	return items, nil
}

// discoverLatestSnapshot 探测最新可用快照。
// 返回 (命中日期 YYYY_MM_DD, CSV 内容, error)。
func (l *LiveBench) discoverLatestSnapshot(ctx context.Context, lastSnapshot string, lookbackDays int) (string, string, error) {
	dates := candidateDates(lastSnapshot, lookbackDays)
	var lastErr error
	for _, d := range dates {
		url := l.endpoint() + "/table_" + d + ".csv"
		body, err := httpGET(ctx, url, 10*time.Second)
		if err != nil {
			lastErr = err
			continue
		}
		return d, string(body), nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no candidate matched")
	}
	return "", "", lastErr
}

// candidateDates 生成候选快照日期列表（YYYY_MM_DD 格式）。
// - lastSnapshot 非空时放首位（大概率命中，减少探测轮次）
// - 从今天回溯 lookbackDays 天
// 注意：LiveBench 只在部分日期发快照，多数请求会 404，
// 但每次 HEAD 请求成本很低（~100ms），90 天回溯最多 90 次
// 且成功命中即立即返回，实际很快。
func candidateDates(lastSnapshot string, lookbackDays int) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, lookbackDays+1)
	if lastSnapshot != "" {
		out = append(out, lastSnapshot)
		seen[lastSnapshot] = true
	}
	now := time.Now().UTC()
	for i := 0; i <= lookbackDays; i++ {
		d := now.Add(-time.Duration(i) * 24 * time.Hour).Format("2006_01_02")
		if !seen[d] {
			out = append(out, d)
			seen[d] = true
		}
	}
	return out
}

// parseLiveBenchCSV 解析 LiveBench CSV。
// 第一行是表头：model, sub1, sub2, ...
// 每行一个模型；对不能 parse 为浮点的单元跳过（不入 subs）。
func parseLiveBenchCSV(r io.Reader) ([]liveBenchRow, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1 // 允许行长不一致（虽然 LiveBench 不会）
	records, err := cr.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(records) < 2 {
		return nil, fmt.Errorf("csv too short: %d rows", len(records))
	}
	header := records[0]
	if header[0] != "model" {
		return nil, fmt.Errorf("first column should be 'model', got %q", header[0])
	}

	rows := make([]liveBenchRow, 0, len(records)-1)
	for _, rec := range records[1:] {
		if len(rec) < 1 || rec[0] == "" {
			continue
		}
		row := liveBenchRow{
			modelID: rec[0],
			subs:    make(map[string]float64, len(header)-1),
		}
		for i := 1; i < len(header) && i < len(rec); i++ {
			col := header[i]
			v := strings.TrimSpace(rec[i])
			if v == "" {
				continue
			}
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				continue
			}
			row.subs[col] = f
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// aggregate 按 LiveBench 官方 6 大类分组，对每类的可用子任务求均值。
// 缺列时该类只用存在的列算（不 panic、不当成 0）；一整类都缺时该类分 = 0。
// global = 6 类均值的算术平均。
func aggregate(subs map[string]float64) map[string]float64 {
	out := make(map[string]float64, 7)
	var sumCats, cntCats float64
	for _, g := range liveBenchCategoryGroups {
		var sum, cnt float64
		for _, key := range g.subs {
			if v, ok := subs[key]; ok {
				sum += v
				cnt++
			}
		}
		if cnt == 0 {
			out[g.key] = 0
			continue
		}
		avg := sum / cnt
		// 保留一位小数
		out[g.key] = float64(int(avg*10+0.5)) / 10
		sumCats += out[g.key]
		cntCats++
	}
	if cntCats == 0 {
		out["global"] = 0
	} else {
		g := sumCats / cntCats
		out["global"] = float64(int(g*10+0.5)) / 10
	}
	return out
}

// vendorEntry 是厂商前缀 → 厂商名 + 品牌色的一条映射。
// 顺序敏感：更长的前缀应该在前（如 gpt vs g）；本表已按字符串前缀无歧义排序。
type vendorEntry struct {
	prefix string
	vendor string
	color  string
}

var vendorTable = []vendorEntry{
	// Anthropic
	{"claude", "Anthropic", "#cc785c"},
	// OpenAI（多前缀）
	{"gpt", "OpenAI", "#10a37f"},
	{"o1-", "OpenAI", "#10a37f"},
	{"o3-", "OpenAI", "#10a37f"},
	{"o4-", "OpenAI", "#10a37f"},
	// Google
	{"gemini", "Google", "#4285f4"},
	// xAI
	{"grok", "xAI", "#1d9bf0"},
	// DeepSeek
	{"deepseek", "DeepSeek", "#4a6cf7"},
	// Alibaba Qwen
	{"qwen", "Alibaba", "#ff6a00"},
	// Meta Llama
	{"llama", "Meta", "#0668e1"},
	// Mistral
	{"mistral", "Mistral", "#ff7a1a"},
	// Moonshot Kimi
	{"kimi", "Moonshot", "#7c3aed"},
	// Zhipu GLM
	{"glm", "Zhipu", "#0891b2"},
	// Amazon（两种前缀：nova 单独 / amazon.xxx 完整包名）
	{"nova", "Amazon", "#ff9900"},
	{"amazon", "Amazon", "#ff9900"},
	// Cohere
	{"command", "Cohere", "#ff7759"},
	// Microsoft Phi
	{"phi", "Microsoft", "#5e5df0"},
}

// inferVendor 从 model_id 前缀识别厂商。未匹配返回 ("Other", "#94a3b8")。
func inferVendor(modelID string) (string, string) {
	m := strings.ToLower(modelID)
	for _, e := range vendorTable {
		if strings.HasPrefix(m, e.prefix) {
			return e.vendor, e.color
		}
	}
	return "Other", "#94a3b8"
}

// prettifyModelName 把技术 model_id 转成人类可读的显示名。
// 优先命中显式映射表；未命中时按启发式规则处理常见 pattern。
// 未知模型返回原字符串（不 panic）。
func prettifyModelName(modelID string) string {
	if v, ok := modelDisplayNames[modelID]; ok {
		return v
	}
	// 启发式：无映射时直接返回原 ID
	// 未来可以在这里加通用清洗规则；先保守。
	return modelID
}

// modelDisplayNames 是"技术 id → 人类可读名"的显式映射。
// 添加新模型时在这里加一行；未映射的会原样显示。
var modelDisplayNames = map[string]string{
	// OpenAI - GPT-5.1 Codex 系列
	"gpt-5.1-codex-max-xhigh":  "GPT-5.1 Codex Max · xhigh",
	"gpt-5.1-codex-max":        "GPT-5.1 Codex Max",
	"gpt-5.1-codex-max-high":   "GPT-5.1 Codex Max · high",
	"gpt-5.1-codex-max-medium": "GPT-5.1 Codex Max · med",
	"gpt-5.1-codex-max-low":    "GPT-5.1 Codex Max · low",
	"gpt-5.1-codex":            "GPT-5.1 Codex",
	// OpenAI - GPT-5.x 系列
	"gpt-5-pro-2025-10-06":      "GPT-5 Pro",
	"gpt-5-mini-high":           "GPT-5 Mini · high",
	"gpt-5-mini":                "GPT-5 Mini",
	"gpt-5.2-2025-12-11-high":   "GPT-5.2 · high",
	"gpt-5.2-2025-12-11-medium": "GPT-5.2 · med",
	"gpt-5.2-2025-12-11-low":    "GPT-5.2 · low",
	"gpt-5.1-2025-11-13-high":   "GPT-5.1 · high",
	"gpt-5.1-2025-11-13-medium": "GPT-5.1 · med",
	"gpt-5.1-2025-11-13-low":    "GPT-5.1 · low",
	// Anthropic - Claude 4.5
	"claude-opus-4-5-20251101-thinking-64k-high-effort":   "Claude Opus 4.5 · thinking-64k / high",
	"claude-opus-4-5-20251101-thinking-64k-medium-effort": "Claude Opus 4.5 · thinking-64k / med",
	"claude-opus-4-5-20251101-thinking-64k-low-effort":    "Claude Opus 4.5 · thinking-64k / low",
	"claude-opus-4-5-20251101-thinking-32k":               "Claude Opus 4.5 · thinking-32k",
	"claude-opus-4-5-20251101-high-effort":                "Claude Opus 4.5 · high",
	"claude-opus-4-5-20251101-medium-effort":              "Claude Opus 4.5 · med",
	"claude-sonnet-4-5-20250929-thinking-64k":             "Claude Sonnet 4.5 · thinking-64k",
	"claude-sonnet-4-5-20250929":                          "Claude Sonnet 4.5",
	// Anthropic - Claude 4.1 / 4.0
	"claude-4-1-opus-20250805-thinking-32k": "Claude Opus 4.1 · thinking-32k",
	"claude-4-1-opus-20250805-base":         "Claude Opus 4.1 · base",
	"claude-4-sonnet-20250514-base":         "Claude Sonnet 4 · base",
	// Google - Gemini 3
	"gemini-3-pro-preview-11-2025-high":   "Gemini 3 Pro · preview / high",
	"gemini-3-pro-preview-11-2025-medium": "Gemini 3 Pro · preview / med",
	"gemini-3-pro-preview-11-2025-low":    "Gemini 3 Pro · preview / low",
	"gemini-3-flash-preview-high":         "Gemini 3 Flash · preview / high",
	"gemini-3-flash-preview-medium":       "Gemini 3 Flash · preview / med",
	// DeepSeek
	"deepseek-v3.2-thinking":     "DeepSeek V3.2 · thinking",
	"deepseek-v3.2-speciale":     "DeepSeek V3.2 · speciale",
	"deepseek-v3.2-exp-thinking": "DeepSeek V3.2 exp · thinking",
	// xAI
	"grok-4-1-fast-reasoning": "Grok 4.1 Fast · reasoning",
}
