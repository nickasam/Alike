//go:build live

// livebench_live_test.go —— 联网真实抓取 LiveBench 官网。
// 用 -tags=live 才会运行，避免污染常规 CI。
package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestLiveBench_LivePull(t *testing.T) {
	lb := &LiveBench{}
	cfg, _ := json.Marshal(map[string]interface{}{
		"limit":         5,
		"lookback_days": 90,
		"last_snapshot": "2025_11_25",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	items, err := lb.Fetch(ctx, cfg)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 5 {
		t.Errorf("want 5 items, got %d", len(items))
	}
	for i, it := range items {
		var extra liveBenchExtra
		_ = json.Unmarshal(it.Extra, &extra)
		fmt.Printf("  #%d %-46s vendor=%-10s global=%.1f\n", i+1, it.Title, it.Author, extra.Scores["global"])
	}
}
