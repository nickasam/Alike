package collector

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestParseIntLoose(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"5,297", 5297},
		{"3,252 stars today", 3252},
		{"128 stars this week", 128},
		{"12.7k", 12700},
		{"5.2k", 5200},
		{"1.5M", 1500000},
		{"没有数字", 0},
		{"  3,252 stars today  ", 3252},
	}
	for _, tc := range cases {
		if got := parseIntLoose(tc.in); got != tc.want {
			t.Errorf("parseIntLoose(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestExtractHexColor(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"background-color: #dea584", "#dea584"},
		{"background-color: #f1e05a;", "#f1e05a"},
		{"background-color:#00add8;", "#00add8"},
		{"color: red", ""},
		{"", ""},
		{"background-color: #ab", ""}, // 太短
	}
	for _, tc := range cases {
		if got := extractHexColor(tc.in); got != tc.want {
			t.Errorf("extractHexColor(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSplitOwnerRepo(t *testing.T) {
	cases := []struct {
		in, wantOwner, wantRepo string
	}{
		{"microsoft/vscode", "microsoft", "vscode"},
		{"anthropics/claude-code", "anthropics", "claude-code"},
		{"single", "", ""},
		{"a/b/c", "a", "b"}, // 多余段丢弃
	}
	for _, tc := range cases {
		o, r := splitOwnerRepo(tc.in)
		if o != tc.wantOwner || r != tc.wantRepo {
			t.Errorf("splitOwnerRepo(%q) = (%q,%q), want (%q,%q)", tc.in, o, r, tc.wantOwner, tc.wantRepo)
		}
	}
}

// 确认 init 注册成功。
func TestGitHubTrendingRegistered(t *testing.T) {
	c, ok := Get("github_trending")
	if !ok {
		t.Fatal("github_trending not registered by init()")
	}
	if c.Kind() != "github_trending" {
		t.Fatalf("Kind() = %q", c.Kind())
	}
}

// 只允许 https://github.com/trending?since=daily 作为数据源。
// HTML 抓取/解析失败时必须返回错误，不能 fallback 到 api.github.com/search/repositories，
// 否则 score 会退化成总 star 数，页面误以为是"今日新增 star"。
func TestGitHubTrendingDoesNotFallbackToSearchAPI(t *testing.T) {
	oldHTTP := httpGETFunc
	oldDelay := githubTrendingRetryDelay
	defer func() { httpGETFunc = oldHTTP; githubTrendingRetryDelay = oldDelay }()

	calledAPI := false
	httpGETFunc = func(ctx context.Context, url string, timeout time.Duration) ([]byte, error) {
		if strings.Contains(url, "api.github.com") {
			calledAPI = true
			return []byte(`{"items":[{"full_name":"xai-org/grok-build","html_url":"https://github.com/xai-org/grok-build","description":"fallback","stargazers_count":24350,"forks_count":4626,"owner":{"login":"xai-org"}}]}`), nil
		}
		if strings.Contains(url, "github.com/trending") {
			// 有效页面但结构无 article.Box-row，模拟 GitHub HTML 结构变化。
			return []byte(`<html><body><main>No rows today</main></body></html>`), nil
		}
		return nil, nil
	}
	githubTrendingRetryDelay = func(attempt int) time.Duration { return 0 }

	_, err := (&GitHubTrending{}).Fetch(context.Background(), json.RawMessage(`{"since":"daily","limit":25}`))
	if err == nil {
		t.Fatal("Fetch succeeded via fallback API; want error when trending HTML has no rows")
	}
	if calledAPI {
		t.Fatal("Fetch called api.github.com fallback; only github.com/trending is allowed")
	}
}

func TestGitHubTrendingRetriesAtLeast20Times(t *testing.T) {
	oldHTTP := httpGETFunc
	oldDelay := githubTrendingRetryDelay
	defer func() { httpGETFunc = oldHTTP; githubTrendingRetryDelay = oldDelay }()

	attempts := 0
	httpGETFunc = func(ctx context.Context, url string, timeout time.Duration) ([]byte, error) {
		attempts++
		if attempts < 20 {
			return nil, context.DeadlineExceeded
		}
		return []byte(`<html><body>
<article class="Box-row">
  <h2><a href="/owner/repo">owner / repo</a></h2>
  <p class="color-fg-muted">desc</p>
  <span itemprop="programmingLanguage">Go</span>
  <span class="repo-language-color" style="background-color: #00ADD8"></span>
  <a href="/owner/repo/stargazers">1,234</a>
  <a href="/owner/repo/forks">56</a>
  <span class="d-inline-block float-sm-right">42 stars today</span>
</article>
</body></html>`), nil
	}
	githubTrendingRetryDelay = func(attempt int) time.Duration { return 0 }

	items, err := (&GitHubTrending{}).Fetch(context.Background(), json.RawMessage(`{"since":"daily","limit":25}`))
	if err != nil {
		t.Fatalf("Fetch returned error on 20th successful attempt: %v", err)
	}
	if attempts != 20 {
		t.Fatalf("attempts = %d, want 20", attempts)
	}
	if len(items) != 1 || items[0].SourceID != "owner/repo" || items[0].Score != 42 {
		t.Fatalf("unexpected items: %+v", items)
	}
}