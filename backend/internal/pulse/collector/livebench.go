// Package collector: LiveBench 抓取实现。
// LiveBench 每 1-2 个月发布一份 table_YYYY_MM_DD.csv 静态资源到 https://livebench.ai/。
// 无鉴权、无 CORS 限制、字段结构相对稳定；缺点是没有 "latest" 别名，
// 需要按日期回溯探测。
//
// 数据流：
//  1. discoverLatestSnapshot: 从 last_snapshot（若有）或"今天"回溯 N 天，
//     对每个候选日期 HEAD /table_${date}.csv，命中即用
//  2. GET 该日期的 CSV + 同名 categories_${date}.json → 解析
//  3. aggregate: 按 categories JSON 声明的分组，对可用子任务求均值
//     （不再硬编码；每次快照类别都可能变，如 2026-06-25 新增了 Agentic Coding）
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
	Limit        int    `json:"limit"`         // Top N；0 或省略 = 全量（无上限）
	LookbackDays int    `json:"lookback_days"` // 回溯窗口，默认 90
	LastSnapshot string `json:"last_snapshot"` // 上次命中的日期（YYYY_MM_DD），加速探测
}

// liveBenchRow 是解析后的单个模型行。
type liveBenchRow struct {
	modelID string
	subs    map[string]float64 // 原始子任务分（列名 → 分数）
}

// liveBenchCategories 是 categories_${date}.json 的解码结果。
// key 是官方类别名（如 "Reasoning"、"Agentic Coding"），value 是该类的子任务列名列表。
// 顺序：JSON object 顺序在 Go 里丢失，所以额外保留一份 keys 切片以稳定渲染顺序。
type liveBenchCategories struct {
	Groups map[string][]string
	Order  []string // 官方 JSON 里出现的顺序
}

// liveBenchExtra 序列化进 pulse_items.extra (JSONB)。
// scores 的 key 是官方类别名 + "global"；类别名保持官方原文（"Agentic Coding" 带空格），
// 前端读什么就展示什么，未来官方新增类别不改代码。
type liveBenchExtra struct {
	Vendor       string             `json:"vendor"`
	VendorColor  string             `json:"vendor_color"`
	ModelID      string             `json:"model_id"`
	DisplayName  string             `json:"display_name"`
	SnapshotDate string             `json:"snapshot_date"`
	Categories   []string           `json:"categories"` // 类别渲染顺序（供前端做列头）
	Scores       map[string]float64 `json:"scores"`     // 类别名 → 均分（含 "global"）
	Subs         map[string]float64 `json:"subs"`       // CSV 原始子任务分
}

// Fetch 拉一次 LiveBench 快照。
// 失败时返回 error（scheduler 不覆写数据库，前端仍看上次成功的快照）。
func (l *LiveBench) Fetch(ctx context.Context, rawCfg json.RawMessage) ([]Item, error) {
	cfg := liveBenchConfig{Limit: 0, LookbackDays: 90}
	if len(rawCfg) > 0 {
		_ = json.Unmarshal(rawCfg, &cfg)
	}
	// Limit: 0 或负数 → 全量；正数 → Top N；> 500 视为异常配置，卡到 500 兜底防炸
	if cfg.Limit < 0 {
		cfg.Limit = 0
	}
	if cfg.Limit > 500 {
		cfg.Limit = 500
	}
	if cfg.LookbackDays <= 0 || cfg.LookbackDays > 365 {
		cfg.LookbackDays = 90
	}

	// 1. 探测最新可用快照（要求 CSV 和 categories JSON 都存在才算命中）
	snapshotDate, csvBody, catsBody, err := l.discoverLatestSnapshot(ctx, cfg.LastSnapshot, cfg.LookbackDays)
	if err != nil {
		return nil, fmt.Errorf("livebench: discover snapshot: %w", err)
	}

	// 2. 解析 categories JSON（权威分组定义）
	cats, err := parseLiveBenchCategories(catsBody)
	if err != nil {
		return nil, fmt.Errorf("livebench: parse categories: %w", err)
	}
	if len(cats.Order) == 0 {
		return nil, fmt.Errorf("livebench: categories json has no groups")
	}

	// 3. 解析 CSV
	rows, err := parseLiveBenchCSV(strings.NewReader(csvBody))
	if err != nil {
		return nil, fmt.Errorf("livebench: parse csv: %w", err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("livebench: empty csv")
	}

	// 4. 聚合 + 排序
	type scoredRow struct {
		row    liveBenchRow
		scores map[string]float64
	}
	scored := make([]scoredRow, 0, len(rows))
	for _, r := range rows {
		scored = append(scored, scoredRow{row: r, scores: aggregate(r.subs, cats)})
	}
	sort.Slice(scored, func(i, j int) bool {
		return scored[i].scores["global"] > scored[j].scores["global"]
	})
	// Limit = 0 意为全量；> 0 截断到 Top N
	if cfg.Limit > 0 && len(scored) > cfg.Limit {
		scored = scored[:cfg.Limit]
	}

	// 5. 组装 Item（snapshotDate 是 YYYY_MM_DD，转成 YYYY-MM-DD 存）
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
			Categories:   cats.Order,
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
// 要求 table CSV 和 categories JSON 都能拿到才算命中；返回 (日期 YYYY_MM_DD, CSV 内容, JSON 内容, error)。
func (l *LiveBench) discoverLatestSnapshot(ctx context.Context, lastSnapshot string, lookbackDays int) (string, string, string, error) {
	dates := candidateDates(lastSnapshot, lookbackDays)
	var lastErr error
	for _, d := range dates {
		csvURL := l.endpoint() + "/table_" + d + ".csv"
		csvBody, err := httpGET(ctx, csvURL, 10*time.Second)
		if err != nil {
			lastErr = err
			continue
		}
		catsURL := l.endpoint() + "/categories_" + d + ".json"
		catsBody, err := httpGET(ctx, catsURL, 10*time.Second)
		if err != nil {
			// CSV 有 categories 没有 → 视为不完整，继续找下一天
			lastErr = fmt.Errorf("csv=%s ok but categories missing: %w", d, err)
			continue
		}
		return d, string(csvBody), string(catsBody), nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no candidate matched")
	}
	return "", "", "", lastErr
}

// parseLiveBenchCategories 解析 categories JSON 到内部结构。
// JSON object 顺序在 Go map 里丢失，我们二次扫描原始字节保留顺序。
func parseLiveBenchCategories(body string) (*liveBenchCategories, error) {
	// 顺序（Go 的 json 不保证 map 顺序，需要手动扫描 key 出现顺序）
	order, err := extractJSONObjectKeys(body)
	if err != nil {
		return nil, err
	}
	var groups map[string][]string
	if err := json.Unmarshal([]byte(body), &groups); err != nil {
		return nil, err
	}
	// 过滤掉 order 里 groups 没有的（防御性）
	keep := make([]string, 0, len(order))
	for _, k := range order {
		if _, ok := groups[k]; ok {
			keep = append(keep, k)
		}
	}
	return &liveBenchCategories{Groups: groups, Order: keep}, nil
}

// extractJSONObjectKeys 扫描 JSON object 的 top-level key 顺序。
// 不用 encoding/json.Decoder.Token() 是因为它对顺序也可靠，但那种写法冗长；
// 这里 categories JSON 结构简单（top level 全是 "key": [...]），简单正则足够。
func extractJSONObjectKeys(body string) ([]string, error) {
	// 找第一层 { ... } 里的 "key" 出现顺序
	// 简化：只识别形如 "key": （引号 + key + 引号 + 冒号）
	// 深层嵌套里的 key 也会被匹配到，但 categories.json 里 value 都是数组 of string，
	// 数组内不会有 `"key":` 的模式，因此这里正则够用。
	var keys []string
	i := 0
	// 先跳到第一个 {
	for i < len(body) && body[i] != '{' {
		i++
	}
	if i >= len(body) {
		return nil, fmt.Errorf("json: no object found")
	}
	i++ // 越过 {
	depth := 1
	for i < len(body) && depth > 0 {
		c := body[i]
		switch c {
		case '{':
			depth++
			i++
		case '}':
			depth--
			i++
		case '[':
			// 跳过整个数组（内部不会有 top-level key）
			bdepth := 1
			i++
			for i < len(body) && bdepth > 0 {
				if body[i] == '[' {
					bdepth++
				} else if body[i] == ']' {
					bdepth--
				} else if body[i] == '"' {
					// 跳过字符串
					i++
					for i < len(body) && body[i] != '"' {
						if body[i] == '\\' {
							i++
						}
						i++
					}
				}
				i++
			}
		case '"':
			// 潜在的 key
			if depth == 1 {
				start := i + 1
				j := start
				for j < len(body) && body[j] != '"' {
					if body[j] == '\\' {
						j++
					}
					j++
				}
				key := body[start:j]
				// 校验后面是 :（可能有空格）
				k := j + 1
				for k < len(body) && (body[k] == ' ' || body[k] == '\t' || body[k] == '\n') {
					k++
				}
				if k < len(body) && body[k] == ':' {
					keys = append(keys, key)
				}
				i = j + 1
			} else {
				// 深层字符串，跳过
				i++
				for i < len(body) && body[i] != '"' {
					if body[i] == '\\' {
						i++
					}
					i++
				}
				i++
			}
		default:
			i++
		}
	}
	return keys, nil
}

// aggregate 按 categories 声明的分组，对每类的可用子任务求均值。
// 缺列时该类只用存在的列算（不 panic、不当成 0）；一整类都缺时该类分 = 0。
// global = 各类均值的算术平均。
// 返回的 map key 是官方类别名（原文，含空格如 "Agentic Coding"）+ "global"。
func aggregate(subs map[string]float64, cats *liveBenchCategories) map[string]float64 {
	out := make(map[string]float64, len(cats.Order)+1)
	var sumCats, cntCats float64
	for _, cat := range cats.Order {
		sublist := cats.Groups[cat]
		var sum, cnt float64
		for _, key := range sublist {
			if v, ok := subs[key]; ok {
				sum += v
				cnt++
			}
		}
		if cnt == 0 {
			out[cat] = 0
			continue
		}
		avg := sum / cnt
		out[cat] = float64(int(avg*10+0.5)) / 10
		sumCats += out[cat]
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
	// MiniMax（M 系列）
	{"minimax", "MiniMax", "#8b5cf6"},
	// muse-spark（多模态代号，暂归其他）
	{"muse-spark", "Muse", "#ec4899"},
	// inkling（未知厂商，先给一个专属色便于日后识别）
	{"inkling", "Inkling", "#f59e0b"},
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
