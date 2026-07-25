// Package collector: LiveBench collector 单测。
// 覆盖 CSV 解析 / categories 解析 / 分组聚合 / 厂商识别 / 显示名清洗 / 快照探测 / 完整 Fetch。
// 使用固定 testdata（2026_06_25 快照）避免依赖真实网络。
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

// TestLiveBenchKind: 注册键必须稳定为 "livebench"。
func TestLiveBenchKind(t *testing.T) {
	lb := &LiveBench{}
	if got := lb.Kind(); got != "livebench" {
		t.Errorf("Kind() = %q, want %q", got, "livebench")
	}
}

// TestParseLiveBenchCSV_HappyPath: 从 2026_06_25 快照解析 45 个模型。
func TestParseLiveBenchCSV_HappyPath(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "livebench_2026_06_25.csv"))
	if err != nil {
		t.Fatalf("open testdata: %v", err)
	}
	defer f.Close()

	models, err := parseLiveBenchCSV(f)
	if err != nil {
		t.Fatalf("parseLiveBenchCSV: %v", err)
	}
	if len(models) != 45 {
		t.Errorf("got %d models, want 45", len(models))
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
}

// TestParseLiveBenchCategories_HappyPath: 官方 categories JSON 解析为 7 个类别（2026-06-25）。
func TestParseLiveBenchCategories_HappyPath(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "livebench_categories_2026_06_25.json"))
	if err != nil {
		t.Fatalf("read testdata: %v", err)
	}
	cats, err := parseLiveBenchCategories(string(body))
	if err != nil {
		t.Fatalf("parseLiveBenchCategories: %v", err)
	}
	wantOrder := []string{"Reasoning", "Coding", "Agentic Coding", "Mathematics", "Data Analysis", "Language", "IF"}
	if len(cats.Order) != len(wantOrder) {
		t.Errorf("got %d categories, want %d", len(cats.Order), len(wantOrder))
	}
	for i, w := range wantOrder {
		if i >= len(cats.Order) || cats.Order[i] != w {
			t.Errorf("Order[%d] = %q, want %q", i, cats.Order[i], w)
		}
	}
	// 抽查一个类别的子任务
	agentic, ok := cats.Groups["Agentic Coding"]
	if !ok {
		t.Fatal("missing Agentic Coding")
	}
	want := map[string]bool{"javascript": true, "typescript": true, "python": true}
	for _, k := range agentic {
		if !want[k] {
			t.Errorf("unexpected sub %q in Agentic Coding", k)
		}
	}
}

// TestExtractJSONObjectKeys: 保证 JSON key 顺序被正确抽出。
func TestExtractJSONObjectKeys(t *testing.T) {
	body := `{"A": [1, 2], "B space": ["x"], "C": []}`
	keys, err := extractJSONObjectKeys(body)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"A", "B space", "C"}
	if len(keys) != len(want) {
		t.Fatalf("got %v, want %v", keys, want)
	}
	for i, k := range want {
		if keys[i] != k {
			t.Errorf("keys[%d] = %q, want %q", i, keys[i], k)
		}
	}
}

// TestAggregate_AgainstOfficialTop1: 用 2026_06_25 官方数据 + 官方 categories 算 gpt-5.6-sol-max，
// 结果必须与 https://livebench.ai/ 页面上显示的 Global Average = 82.4 一致。
func TestAggregate_AgainstOfficialTop1(t *testing.T) {
	csvF, _ := os.Open(filepath.Join("testdata", "livebench_2026_06_25.csv"))
	defer csvF.Close()
	rows, _ := parseLiveBenchCSV(csvF)

	catBody, _ := os.ReadFile(filepath.Join("testdata", "livebench_categories_2026_06_25.json"))
	cats, _ := parseLiveBenchCategories(string(catBody))

	// 找 gpt-5.6-sol-max
	var target *liveBenchRow
	for i := range rows {
		if rows[i].modelID == "gpt-5.6-sol-max" {
			target = &rows[i]
			break
		}
	}
	if target == nil {
		t.Fatal("gpt-5.6-sol-max not in CSV")
	}

	got := aggregate(target.subs, cats)
	// 官网页面显示：#1 gpt-5.6-sol-max Global = 82.4
	if math.Abs(got["global"]-82.4) > 0.15 {
		t.Errorf("global = %.2f, want ≈82.4 (official)", got["global"])
	}
	// Mathematics 应该是最高的（≈96.2）
	if math.Abs(got["Mathematics"]-96.2) > 0.15 {
		t.Errorf("Mathematics = %.2f, want ≈96.2", got["Mathematics"])
	}
	// Agentic Coding 是拉分项
	if got["Agentic Coding"] > 70 {
		t.Errorf("Agentic Coding = %.2f, expected sub-70 (weakest cat for this model)", got["Agentic Coding"])
	}
}

// TestAggregate_PartialSubs: 一整个类别的所有子任务都不存在时，该类应为 0，不 NaN。
func TestAggregate_PartialSubs(t *testing.T) {
	cats := &liveBenchCategories{
		Groups: map[string][]string{
			"Reasoning": {"zebra_puzzle", "spatial"},
			"Coding":    {"code_generation", "code_completion"},
		},
		Order: []string{"Reasoning", "Coding"},
	}
	subs := map[string]float64{
		"zebra_puzzle": 80, "spatial": 90,
		// coding 类完全缺
	}
	got := aggregate(subs, cats)
	if got["Reasoning"] != 85.0 {
		t.Errorf("Reasoning = %v, want 85.0", got["Reasoning"])
	}
	if got["Coding"] != 0 {
		t.Errorf("Coding = %v, want 0 (all subs missing)", got["Coding"])
	}
	if math.IsNaN(got["global"]) {
		t.Error("global should not be NaN")
	}
	// global 只算有效类别（cntCats=1），应该 = 85.0（不受空类别拉低）
	// 但当前实现里 sumCats 和 cntCats 都在有值时才累积，所以 global = 85.0 / 1 = 85.0
	// 不对：out[cat]=0 但不 continue 累加，看代码——是的 continue 了
	// wait 让我重读：cnt==0 时 continue，所以 sumCats/cntCats 只算有值的类别
	if math.Abs(got["global"]-85.0) > 0.1 {
		t.Errorf("global = %v, want 85.0 (avg over valid cats only)", got["global"])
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
		{"claude-fable-5-max-effort", "Anthropic"}, // 2026-06-25 快照的新模型
		{"gpt-5.1-codex-max-xhigh", "OpenAI"},
		{"gpt-5.6-sol-max", "OpenAI"}, // 2026-06-25 快照的新模型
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

// TestFetch_Integration: 用 httptest 模拟 CSV + categories JSON 端点，走完整 Fetch 流程。
// 断言：返回 Top 20 + Extra 结构完整、类别与官方一致。
func TestFetch_Integration(t *testing.T) {
	csvBytes, err := os.ReadFile(filepath.Join("testdata", "livebench_2026_06_25.csv"))
	if err != nil {
		t.Fatalf("read csv: %v", err)
	}
	catBytes, err := os.ReadFile(filepath.Join("testdata", "livebench_categories_2026_06_25.json"))
	if err != nil {
		t.Fatalf("read categories: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/table_2026_06_25.csv", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		w.Write(csvBytes)
	})
	mux.HandleFunc("/categories_2026_06_25.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(catBytes)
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
		"last_snapshot": "2026_06_25",
	})

	items, err := lb.Fetch(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 20 {
		t.Errorf("got %d items, want 20", len(items))
	}
	top := items[0]
	if top.Source != "livebench" {
		t.Errorf("Source = %q, want %q", top.Source, "livebench")
	}
	if !strings.Contains(top.SourceID, "@2026-06-25") {
		t.Errorf("SourceID = %q, want to contain @2026-06-25", top.SourceID)
	}

	// Top 1 应该是 gpt-5.6-sol-max（跟 livebench.ai 官网一致）
	var extra liveBenchExtra
	if err := json.Unmarshal(top.Extra, &extra); err != nil {
		t.Fatalf("unmarshal extra: %v", err)
	}
	if extra.ModelID != "gpt-5.6-sol-max" {
		t.Errorf("top model = %q, want gpt-5.6-sol-max", extra.ModelID)
	}
	// 官网页面显示 Global Average = 82.4，允许 0.15 误差
	if math.Abs(extra.Scores["global"]-82.4) > 0.15 {
		t.Errorf("top global = %.2f, want ≈82.4", extra.Scores["global"])
	}
	// Score 是 global × 100 取整
	if top.Score < 8200 || top.Score > 8280 {
		t.Errorf("top Score = %d, want ~8240", top.Score)
	}
	// Extra 的 Categories 顺序符合官方
	wantOrder := []string{"Reasoning", "Coding", "Agentic Coding", "Mathematics", "Data Analysis", "Language", "IF"}
	if len(extra.Categories) != len(wantOrder) {
		t.Errorf("Categories len = %d, want %d", len(extra.Categories), len(wantOrder))
	}
	for i, w := range wantOrder {
		if i < len(extra.Categories) && extra.Categories[i] != w {
			t.Errorf("Categories[%d] = %q, want %q", i, extra.Categories[i], w)
		}
	}
	// 每个类别在 Scores 里都有值
	for _, cat := range wantOrder {
		if _, ok := extra.Scores[cat]; !ok {
			t.Errorf("Scores[%q] missing", cat)
		}
	}
	if _, ok := extra.Scores["global"]; !ok {
		t.Error("Scores[global] missing")
	}
}

// TestFetch_UnlimitedReturnsAll: limit=0 时应返回快照里的全部模型（45 个）。
func TestFetch_UnlimitedReturnsAll(t *testing.T) {
	csvBytes, _ := os.ReadFile(filepath.Join("testdata", "livebench_2026_06_25.csv"))
	catBytes, _ := os.ReadFile(filepath.Join("testdata", "livebench_categories_2026_06_25.json"))

	mux := http.NewServeMux()
	mux.HandleFunc("/table_2026_06_25.csv", func(w http.ResponseWriter, r *http.Request) { w.Write(csvBytes) })
	mux.HandleFunc("/categories_2026_06_25.json", func(w http.ResponseWriter, r *http.Request) { w.Write(catBytes) })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	lb := &LiveBench{baseURL: srv.URL}
	// limit 省略 = 0 = 全量
	cfg, _ := json.Marshal(map[string]interface{}{
		"lookback_days": 90,
		"last_snapshot": "2026_06_25",
	})
	items, err := lb.Fetch(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 45 {
		t.Errorf("limit=0 should return all 45 models, got %d", len(items))
	}
}

// TestDiscoverSnapshot_UseLastFirst: cfg 里带 last_snapshot 时，
// 该日期应该在候选列表首位（省探测轮次）。
func TestDiscoverSnapshot_UseLastFirst(t *testing.T) {
	dates := candidateDates("2026_06_25", 30)
	if len(dates) == 0 || dates[0] != "2026_06_25" {
		t.Errorf("first candidate = %q, want %q", firstOrEmpty(dates), "2026_06_25")
	}
}

// TestDiscoverSnapshot_NoLast: 未指定 last_snapshot 时，回溯 N 天生成候选。
func TestDiscoverSnapshot_NoLast(t *testing.T) {
	dates := candidateDates("", 30)
	if len(dates) == 0 {
		t.Fatal("empty candidate list")
	}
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
