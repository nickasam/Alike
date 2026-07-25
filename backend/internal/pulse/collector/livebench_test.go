// Package collector: LiveBench collector 单测。
// 覆盖 CSV 解析 / 6 大类聚合 / 厂商识别 / 显示名清洗 / 快照探测 / 完整 Fetch。
// 使用固定 testdata CSV（backend/internal/pulse/collector/testdata/livebench_2025_11_25.csv），
// 避免依赖真实网络。
package collector

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLiveBenchKind: 注册键必须稳定为 "livebench"，scheduler 靠它查表。
func TestLiveBenchKind(t *testing.T) {
	lb := &LiveBench{}
	if got := lb.Kind(); got != "livebench" {
		t.Errorf("Kind() = %q, want %q", got, "livebench")
	}
}

// TestParseLiveBenchCSV_HappyPath: 从真实快照解析 64 个模型（+1 表头 = 65 行）。
func TestParseLiveBenchCSV_HappyPath(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "livebench_2025_11_25.csv"))
	if err != nil {
		t.Fatalf("open testdata: %v", err)
	}
	defer f.Close()

	models, err := parseLiveBenchCSV(f)
	if err != nil {
		t.Fatalf("parseLiveBenchCSV: %v", err)
	}
	if len(models) != 65 {
		t.Errorf("got %d models, want 65", len(models))
	}

	// 找出 gpt-5.1-codex-max-xhigh 断言几个原始子任务分
	var target *liveBenchRow
	for i := range models {
		if models[i].modelID == "gpt-5.1-codex-max-xhigh" {
			target = &models[i]
			break
		}
	}
	if target == nil {
		t.Fatal("gpt-5.1-codex-max-xhigh not found in parsed rows")
	}
	// spatial = 96.0（CSV 原始值）
	if v := target.subs["spatial"]; math.Abs(v-96.0) > 0.01 {
		t.Errorf("gpt-5.1-codex-max-xhigh spatial = %v, want 96.0", v)
	}
	// theory_of_mind = 90.385（CSV 原始值）
	if v := target.subs["theory_of_mind"]; math.Abs(v-90.385) > 0.01 {
		t.Errorf("gpt-5.1-codex-max-xhigh theory_of_mind = %v, want 90.385", v)
	}
}

// TestParseLiveBenchCSV_MissingColumn: 2025_11_25 快照缺 web_of_lies_v2 列，
// 解析器不能 panic，也不能把该列当成 0 分参与均值。
func TestParseLiveBenchCSV_MissingColumn(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "livebench_2025_11_25.csv"))
	if err != nil {
		t.Fatalf("open testdata: %v", err)
	}
	defer f.Close()

	models, err := parseLiveBenchCSV(f)
	if err != nil {
		t.Fatalf("parseLiveBenchCSV: %v", err)
	}
	// 任选一行，断言 subs 里不应该出现 web_of_lies_v2 键
	if _, exists := models[0].subs["web_of_lies_v2"]; exists {
		t.Errorf("web_of_lies_v2 should not exist in subs (column missing in snapshot)")
	}
	// reasoning 只用 zebra_puzzle + spatial 两个子任务算均值
	// 断言 aggregate 得到的 reasoning 分 = round((zebra_puzzle + spatial) / 2, 1)
	agg := aggregate(models[0].subs)
	rawAvg := (models[0].subs["zebra_puzzle"] + models[0].subs["spatial"]) / 2
	wantReasoning := float64(int(rawAvg*10+0.5)) / 10 // 保留 1 位小数
	if math.Abs(agg["reasoning"]-wantReasoning) > 0.01 {
		t.Errorf("reasoning = %v, want %v (avg of 2 subs)", agg["reasoning"], wantReasoning)
	}
}

// TestAggregate: 给一份手算的子任务分，验证 6 大类聚合正确。
func TestAggregate(t *testing.T) {
	subs := map[string]float64{
		"zebra_puzzle": 80, "spatial": 90, // reasoning avg = 85
		"code_completion": 60, "code_generation": 70, "python": 80, "javascript": 40, "typescript": 30, // coding avg = 56
		"AMPS_Hard": 90, "math_comp": 85, "olympiad": 80, // math avg = 85
		"tablejoin": 50, "tablereformat": 60, "plot_unscrambling": 40, // data avg = 50
		"story_generation": 70, "summarize": 75, "paraphrase": 65, "typos": 80, "simplify": 60, "connections": 50, // language avg = 66.666...
		"theory_of_mind": 90, // if avg = 90
	}
	got := aggregate(subs)
	cases := map[string]float64{
		"reasoning": 85.0,
		"coding":    56.0,
		"math":      85.0,
		"data":      50.0,
		"language":  66.7,
		"if":        90.0,
	}
	for k, want := range cases {
		if math.Abs(got[k]-want) > 0.1 {
			t.Errorf("aggregate[%s] = %v, want %v", k, got[k], want)
		}
	}
	// global = 平均 6 类
	wantGlobal := (85.0 + 56.0 + 85.0 + 50.0 + 66.7 + 90.0) / 6
	if math.Abs(got["global"]-wantGlobal) > 0.1 {
		t.Errorf("aggregate[global] = %v, want %v", got["global"], wantGlobal)
	}
}

// TestAggregate_PartialSubs: 缺少某类的所有子任务时该类应为 0，不 NaN。
func TestAggregate_PartialSubs(t *testing.T) {
	subs := map[string]float64{
		"zebra_puzzle": 80, "spatial": 90,
		// 其他类别全空
	}
	got := aggregate(subs)
	if got["reasoning"] != 85.0 {
		t.Errorf("reasoning = %v, want 85.0", got["reasoning"])
	}
	if got["coding"] != 0 {
		t.Errorf("coding = %v, want 0 (all subs missing)", got["coding"])
	}
	if math.IsNaN(got["global"]) {
		t.Error("global should not be NaN")
	}
}

// TestInferVendor: 表驱动，覆盖所有前缀。
func TestInferVendor(t *testing.T) {
	cases := []struct {
		modelID    string
		wantVendor string
	}{
		{"claude-opus-4-5-20251101", "Anthropic"},
		{"claude-sonnet-4-5-20250929", "Anthropic"},
		{"gpt-5.1-codex-max-xhigh", "OpenAI"},
		{"gpt-5-pro-2025-10-06", "OpenAI"},
		{"o1-preview-2024-09-12", "OpenAI"},
		{"o3-mini", "OpenAI"},
		{"gemini-3-pro-preview", "Google"},
		{"grok-4-1-fast-reasoning", "xAI"},
		{"deepseek-v3.2-thinking", "DeepSeek"},
		{"qwen3-32b", "Alibaba"},
		{"llama-4-scout-17b", "Meta"},
		{"mistral-large-latest", "Mistral"},
		{"kimi-k2-instruct", "Moonshot"},
		{"glm-4.6", "Zhipu"},
		{"nova-pro-v1", "Amazon"},
		{"amazon.nova-lite-v1:0", "Amazon"},
		{"command-r-plus", "Cohere"},
		{"phi-4-14b", "Microsoft"},
		{"unknown-random-model", "Other"},
	}
	for _, tc := range cases {
		v, c := inferVendor(tc.modelID)
		if v != tc.wantVendor {
			t.Errorf("inferVendor(%q) vendor = %q, want %q", tc.modelID, v, tc.wantVendor)
		}
		if c == "" {
			t.Errorf("inferVendor(%q) color empty", tc.modelID)
		}
	}
}

// TestPrettifyModelName: 表驱动，覆盖常见 pattern。
func TestPrettifyModelName(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"gpt-5.1-codex-max-xhigh", "GPT-5.1 Codex Max · xhigh"},
		{"gpt-5.1-codex-max", "GPT-5.1 Codex Max"},
		{"claude-opus-4-5-20251101-thinking-64k-high-effort", "Claude Opus 4.5 · thinking-64k / high"},
		{"claude-sonnet-4-5-20250929-thinking-64k", "Claude Sonnet 4.5 · thinking-64k"},
		{"gemini-3-pro-preview-11-2025-high", "Gemini 3 Pro · preview / high"},
		{"gpt-5-pro-2025-10-06", "GPT-5 Pro"},
		{"deepseek-v3.2-thinking", "DeepSeek V3.2 · thinking"},
	}
	for _, tc := range cases {
		if got := prettifyModelName(tc.in); got != tc.want {
			t.Errorf("prettifyModelName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestPrettifyModelName_Fallback: 未知模型 ID 应该返回原字符串，不 panic。
func TestPrettifyModelName_Fallback(t *testing.T) {
	if got := prettifyModelName("some-unknown-model-123"); got != "some-unknown-model-123" {
		t.Errorf("fallback = %q, want original", got)
	}
	if got := prettifyModelName(""); got != "" {
		t.Errorf("empty string should stay empty, got %q", got)
	}
}

// TestFetch_Integration: 用 httptest 模拟 CSV 端点，走完整 Fetch 流程。
// 断言：返回 Top 20 + 每个 Item 的 Extra 结构完整。
func TestFetch_Integration(t *testing.T) {
	csvBytes, err := os.ReadFile(filepath.Join("testdata", "livebench_2025_11_25.csv"))
	if err != nil {
		t.Fatalf("read csv: %v", err)
	}

	// mock server 只返回 2025_11_25.csv（其他日期 404）
	mux := http.NewServeMux()
	mux.HandleFunc("/table_2025_11_25.csv", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		w.Write(csvBytes)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	lb := &LiveBench{baseURL: srv.URL}
	cfg, _ := json.Marshal(map[string]interface{}{
		"limit":         20,
		"lookback_days": 90,
		"last_snapshot": "2025_11_25", // 指定日期，避免探测浪费
	})

	items, err := lb.Fetch(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 20 {
		t.Errorf("got %d items, want 20", len(items))
	}

	// 第一名应该是综合分最高的
	top := items[0]
	if top.Source != "livebench" {
		t.Errorf("Source = %q, want %q", top.Source, "livebench")
	}
	if top.URL != "https://livebench.ai/" {
		t.Errorf("URL = %q, want %q", top.URL, "https://livebench.ai/")
	}
	if !strings.Contains(top.SourceID, "@2025-11-25") {
		t.Errorf("SourceID = %q, want to contain @2025-11-25", top.SourceID)
	}
	// Score 应该 = global × 100 取整
	if top.Score < 7500 || top.Score > 8100 {
		t.Errorf("top score = %d, want in [7500, 8100]", top.Score)
	}

	// Extra 结构完整
	var extra struct {
		Vendor       string             `json:"vendor"`
		VendorColor  string             `json:"vendor_color"`
		ModelID      string             `json:"model_id"`
		DisplayName  string             `json:"display_name"`
		SnapshotDate string             `json:"snapshot_date"`
		Scores       map[string]float64 `json:"scores"`
		Subs         map[string]float64 `json:"subs"`
	}
	if err := json.Unmarshal(top.Extra, &extra); err != nil {
		t.Fatalf("unmarshal extra: %v", err)
	}
	if extra.Vendor == "" || extra.VendorColor == "" {
		t.Errorf("vendor info incomplete: %+v", extra)
	}
	if extra.SnapshotDate != "2025-11-25" {
		t.Errorf("snapshot_date = %q, want %q", extra.SnapshotDate, "2025-11-25")
	}
	// 6 大类都要存在
	for _, k := range []string{"reasoning", "coding", "math", "data", "language", "if", "global"} {
		if _, ok := extra.Scores[k]; !ok {
			t.Errorf("scores[%s] missing", k)
		}
	}
	// subs 至少要有 CSV 里的所有列
	if len(extra.Subs) < 15 {
		t.Errorf("subs count = %d, want at least 15", len(extra.Subs))
	}
}

// TestDiscoverSnapshot_UseLastFirst: cfg 里带 last_snapshot 时，
// 该日期应该在候选列表首位（省探测轮次）。
func TestDiscoverSnapshot_UseLastFirst(t *testing.T) {
	dates := candidateDates("2025_11_25", 30)
	if len(dates) == 0 || dates[0] != "2025_11_25" {
		t.Errorf("first candidate = %q, want %q", firstOrEmpty(dates), "2025_11_25")
	}
}

// TestDiscoverSnapshot_NoLast: 未指定 last_snapshot 时，回溯 N 天生成候选。
func TestDiscoverSnapshot_NoLast(t *testing.T) {
	dates := candidateDates("", 30)
	if len(dates) == 0 {
		t.Fatal("empty candidate list")
	}
	// 每个日期都应该是 YYYY_MM_DD 格式（10 字符）
	for _, d := range dates {
		if len(d) != 10 {
			t.Errorf("bad date format: %q", d)
			break
		}
	}
}

func firstOrEmpty(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}
