package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

// ==================== Mock Host Client ====================

type mockCureHost struct {
	mu           sync.Mutex
	kv           map[string][]byte
	kvSetErr     error
	savedCfg     map[string]any
	tmdbMeta     map[int]*pluginsdk.TMDBMetadataResponse
	tmdbEpisodes map[int]*pluginsdk.TMDBTVEpisodesResponse
	metaCalls    atomic.Int64
	epCalls      atomic.Int64
	netFetchFn   func(ctx context.Context, req pluginsdk.NetFetchRequest) (*pluginsdk.NetFetchResponse, error)
}

func newMockCureHost() *mockCureHost {
	return &mockCureHost{
		kv:           make(map[string][]byte),
		tmdbMeta:     make(map[int]*pluginsdk.TMDBMetadataResponse),
		tmdbEpisodes: make(map[int]*pluginsdk.TMDBTVEpisodesResponse),
	}
}

func (m *mockCureHost) KVGet(_ context.Context, key string, dst any) (bool, error) {
	m.mu.Lock()
	raw, ok := m.kv[key]
	m.mu.Unlock()
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, dst)
}

func (m *mockCureHost) KVSet(_ context.Context, key string, value any) error {
	m.mu.Lock()
	err := m.kvSetErr
	m.mu.Unlock()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.kv[key] = raw
	m.mu.Unlock()
	return nil
}

func (m *mockCureHost) ConfigSave(_ context.Context, cfg map[string]any) error {
	m.mu.Lock()
	m.savedCfg = cfg
	m.mu.Unlock()
	return nil
}

func (m *mockCureHost) GetTMDBMetadata(_ context.Context, _ string, tmdbID int, _ string) (*pluginsdk.TMDBMetadataResponse, error) {
	m.metaCalls.Add(1)
	m.mu.Lock()
	res := m.tmdbMeta[tmdbID]
	m.mu.Unlock()
	return res, nil
}

func (m *mockCureHost) GetTMDBTVEpisodes(_ context.Context, tmdbID int, _ *int) (*pluginsdk.TMDBTVEpisodesResponse, error) {
	m.epCalls.Add(1)
	m.mu.Lock()
	res := m.tmdbEpisodes[tmdbID]
	m.mu.Unlock()
	return res, nil
}

func (m *mockCureHost) NetFetch(ctx context.Context, req pluginsdk.NetFetchRequest) (*pluginsdk.NetFetchResponse, error) {
	if m.netFetchFn != nil {
		return m.netFetchFn(ctx, req)
	}
	return nil, pluginsdk.ErrUnsupportedCapability
}

func intPtr(v int) *int { return &v }

// ==================== 1. 配置校验、Origin 密钥保护与脱敏 ====================

func TestConfigValidationAndSecretMasking(t *testing.T) {
	// 兼容原版旧字段（source / port / service_mode=local）与 /3 尾缀裁剪
	cfg, err := ConfigFromMap(map[string]any{
		"enabled":          true,
		"service_mode":     "local",
		"port":             9632,
		"source":           "https://example.com/tv.json?token=abc123",
		"tmdb_api_url":     "https://api.themoviedb.org/3/",
		"external_url":     "http://127.0.0.1:8632",
		"management_token": "super-secret-token",
	})
	if err != nil {
		t.Fatalf("合法配置解析失败: %v", err)
	}
	if cfg.ServiceMode != ServiceModeBuiltin || cfg.ProxyPort != 9632 || cfg.TMDBAPIURL != "https://api.themoviedb.org" {
		t.Fatalf("兼容字段或 /3 归一化异常: %+v", cfg)
	}

	masked := cfg.MaskedCopy()
	if masked.ManagementToken != secretMaskPlaceholder {
		t.Fatalf("敏感令牌未脱敏: %+v", masked)
	}
	if strings.Contains(masked.CureSourceURL, "abc123") {
		t.Fatalf("规则源 URL 查询凭据未脱敏: %q", masked.CureSourceURL)
	}

	// 同源回传掩码应保留原密钥
	sameOrigin := masked
	sameOrigin.ProxyPort = 9633
	sameOrigin.PreserveMaskedSecrets(cfg)
	if sameOrigin.ManagementToken != "super-secret-token" {
		t.Fatalf("同源回传掩码未保留旧密钥: %+v", sameOrigin)
	}

	// 切换 ExternalURL Origin 后，回传掩码不得将旧密钥泄露给新主机
	diffOrigin := masked
	diffOrigin.ExternalURL = "http://other-host.example:8632"
	diffOrigin.PreserveMaskedSecrets(cfg)
	if diffOrigin.ManagementToken != "" {
		t.Fatalf("跨 Origin 切换外部地址时应清空旧管理令牌，实际=%q", diffOrigin.ManagementToken)
	}

	// 非法配置拒绝（含自循环、云元数据、非法监听地址与规则）
	badCases := []map[string]any{
		{"proxy_port": 80},
		{"proxy_bind_host": "192.0.2.2"},
		{"external_url": "http://user:pass@127.0.0.1:8632"},
		{"external_url": "http://127.0.0.1:8632?foo=bar"},
		{"external_url": "http://169.254.169.254"},
		{"tmdb_api_url": "http://127.0.0.1:8632", "service_mode": "builtin", "proxy_port": 8632},
		{"tmdb_api_url": "http://metadata.google.internal"},
		{"cure_source_url": "http://169.254.169.254/latest/meta-data"},
		{"production_cycle_gap_days": 5},
		{"grace_episodes": 9},
		{"custom_rules_json": `{"not-an-id": {}}`},
	}
	for i, raw := range badCases {
		if _, err := ConfigFromMap(raw); err == nil {
			t.Fatalf("非法用例 #%d (%v) 应当被拒绝", i, raw)
		}
	}

	// 日志与消息敏感信息脱敏（覆盖 socks5://、独立 Bearer/Basic/Token、常见 query/JSON 键）
	rawMsg := `Authorization: Bearer tok_abc123; Basic YWRtaW46c2VjcmV0; api_key=deadbeef; session_id=sess999; socks5://admin:pw123@proxy.example:1080/a?access_token=xyz {"refresh_token":"ref_777","secret":"s_888"}`
	redacted := redactSensitive(rawMsg)
	for _, secret := range []string{"tok_abc123", "YWRtaW46c2VjcmV0", "deadbeef", "sess999", "pw123", "xyz", "ref_777", "s_888"} {
		if strings.Contains(redacted, secret) {
			t.Fatalf("脱敏失败，仍残留敏感片段 %q: %s", secret, redacted)
		}
	}
}

// ==================== 2. 规则解析（含上游 season_number=0）与双向映射计划 ====================

func TestRuleStoreAndSplitPlan(t *testing.T) {
	// 真实上游 CureTMDb/tv.json 中含 season_number=0 特别篇（如 Bleach 30984）及单条畸形记录容错
	remoteJSON := `{
		"bad_id": {"name": "应被跳过", "seasons": [{"season_number": 1, "episode_count": 12}]},
		"30984": {
			"name": "死神",
			"seasons": [
				{"season_number": 0, "name": "特别篇", "episode_count": 3},
				{"season_number": 1, "name": "死神代理篇", "episode_count": 20},
				{"season_number": 2, "name": "尸魂界潜入篇", "episode_count": 21}
			]
		},
		"220542": {
			"name": "药屋少女的呢喃",
			"seasons": [
				{"season_number": 1, "name": "第一季", "episode_count": 24},
				{"season_number": 2, "name": "第二季", "episode_count": 24}
			]
		}
	}`
	customJSON := `{
		"220542": {
			"name": "药屋少女（自定义）",
			"seasons": [
				{"season_number": 1, "name": "第一季", "episode_count": 12},
				{"season_number": 2, "name": "第二季", "episode_count": 12}
			]
		}
	}`

	// strict=true 必须拒绝含非法键的自定义规则
	if _, err := ParseCureRulesJSON([]byte(remoteJSON), true); err == nil {
		t.Fatal("strict 模式应拒绝含非法 TMDB ID 键的规则")
	}

	// strict=false 应容忍单条畸形并兼容 season_number=0
	remoteRules, err := ParseCureRulesJSON([]byte(remoteJSON), false)
	if err != nil {
		t.Fatalf("远程宽容模式解析失败: %v", err)
	}
	if len(remoteRules) != 2 {
		t.Fatalf("期望解析出 2 部有效作品，实际=%d", len(remoteRules))
	}

	// 验证含 season_number=0 的作品拆分正片时不会把 S01E01 偏移进 S00
	bleachPlan := BuildSplitPlanFromRule(30984, remoteRules[30984], "curetmdb", nil)
	if bleachPlan == nil {
		t.Fatal("Bleach 拆分计划不应为 nil")
	}
	if got := bleachPlan.OrigToSplit[EpisodePoint{1, 1}]; got != (EpisodePoint{1, 1}) {
		t.Fatalf("S01E01 不应被 season_number=0 挤偏，实际=%+v", got)
	}
	if got := bleachPlan.OrigToSplit[EpisodePoint{1, 21}]; got != (EpisodePoint{2, 1}) {
		t.Fatalf("S01E21 应映射到 S02E01，实际=%+v", got)
	}
	if _, hasS0 := bleachPlan.SplitSeasonEps[0]; hasS0 {
		t.Fatal("正片 SplitSeasonEps 不应混入 season_number=0")
	}

	store := NewRuleStore()
	store.SetRemoteRules(remoteRules, "https://example.com/tv.json?token=secret999#frag", "2026-12-21 12:00:00")
	if strings.Contains(store.Summary().LastSourceURL, "secret999") {
		t.Fatalf("RuleStore 摘要应剥离 source URL 的 query/fragment: %q", store.Summary().LastSourceURL)
	}

	rule, src, ok := store.Lookup(220542)
	if !ok || src != "curetmdb" || len(rule.Seasons) != 2 || rule.Seasons[0].EpisodeCount != 24 {
		t.Fatalf("远程规则命中异常: ok=%v src=%s rule=%+v", ok, src, rule)
	}

	// 本地自定义规则优先覆盖远程规则
	if err := store.SetCustomRulesJSON(customJSON); err != nil {
		t.Fatalf("设置自定义规则失败: %v", err)
	}
	rule, src, ok = store.Lookup(220542)
	if !ok || src != "custom" || rule.Seasons[0].EpisodeCount != 12 {
		t.Fatalf("自定义规则优先级覆盖失败: ok=%v src=%s rule=%+v", ok, src, rule)
	}

	// 校验双向映射对称性（含超出规则集数顺延到末季）
	origEps := make([]int, 26)
	for i := range origEps {
		origEps[i] = i + 1
	}
	plan := BuildSplitPlanFromRule(220542, rule, "custom", map[int][]int{1: origEps})
	if plan == nil {
		t.Fatal("BuildSplitPlanFromRule 返回 nil")
	}
	if got := plan.OrigToSplit[EpisodePoint{1, 13}]; got != (EpisodePoint{2, 1}) {
		t.Fatalf("S01E13 应映射为 S02E01，实际=%+v", got)
	}
	if got := plan.SplitToOrig[EpisodePoint{2, 1}]; got != (EpisodePoint{1, 13}) {
		t.Fatalf("反向 S02E01 应映射回 S01E13，实际=%+v", got)
	}
	if got := plan.OrigToSplit[EpisodePoint{1, 26}]; got != (EpisodePoint{2, 14}) {
		t.Fatalf("连载超出集 S01E26 应顺延至 S02E14，实际=%+v", got)
	}

	// 验证 RealSplitSeasonEps 与 SplitSeasonEps 分离（上游仅播 10 集时，S02 尚未有真实集数）
	partialOrig := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	partialPlan := BuildSplitPlanFromRule(220542, rule, "custom", map[int][]int{1: partialOrig})
	if len(partialPlan.RealSplitSeasonEps[1]) != 10 || len(partialPlan.RealSplitSeasonEps[2]) != 0 {
		t.Fatalf("RealSplitSeasonEps 不应虚构未播出的 S02: %+v", partialPlan.RealSplitSeasonEps)
	}
	if len(partialPlan.SplitSeasonEps[2]) != 12 {
		t.Fatalf("SplitSeasonEps 仍应保留完整规则映射供 episode.remap 热路径使用: %+v", partialPlan.SplitSeasonEps)
	}
}

// ==================== 3. 内置纯 Go TMDB 分季代理端到端与安全回归测试 ====================

func TestBuiltinTMDBProxySplitAndSecurityHardening(t *testing.T) {
	var seenAuthHeader string
	var managementLeaked atomic.Bool
	var nonTMDBLeaked atomic.Bool
	var seenSeasonCredits atomic.Int64
	var seenEpisodeImages atomic.Int64

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(strings.ToLower(r.URL.Path), "management") {
			managementLeaked.Store(true)
			http.Error(w, "leaked", http.StatusInternalServerError)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/3/") {
			nonTMDBLeaked.Store(true)
			http.Error(w, "non-v3 leaked", http.StatusInternalServerError)
			return
		}
		if auth := r.Header.Get("Authorization"); auth != "" {
			seenAuthHeader = auth
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/3/tv/220542":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                220542,
				"name":              "药屋少女的呢喃",
				"number_of_seasons": 1,
				"seasons": []map[string]any{
					{"season_number": 0, "name": "特别篇", "episode_count": 2},
					{"season_number": 1, "name": "第 1 季", "episode_count": 26, "poster_path": "/p1.jpg"},
				},
				"last_episode_to_air": map[string]any{
					"season_number":  1,
					"episode_number": 25,
					"name":           "第25话",
				},
			})
		case "/3/tv/220542/season/1":
			eps := make([]map[string]any, 0, 26)
			for i := 1; i <= 26; i++ {
				air := "2025-01-10"
				if i == 25 {
					air = "" // 测试空播出日回填 null 而非空字符串
				}
				eps = append(eps, map[string]any{
					"id":             1000 + i,
					"season_number":  1,
					"episode_number": i,
					"name":           "话数",
					"air_date":       air,
				})
			}
			payload := map[string]any{
				"id":            55501,
				"season_number": 1,
				"poster_path":   "/s1.jpg",
				"episodes":      eps,
			}
			if r.URL.Query().Get("append_to_response") == "credits" {
				payload["credits"] = map[string]any{"cast": []any{map[string]any{"name": "声优A"}}}
			}
			_ = json.NewEncoder(w).Encode(payload)
		case "/3/tv/220542/season/1/credits":
			seenSeasonCredits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 55501, "cast": []any{map[string]any{"name": "声优B"}}})
		case "/3/tv/220542/season/1/episode/25":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":             1025,
				"season_number":  1,
				"episode_number": 25,
				"name":           "第二季首播",
			})
		case "/3/tv/220542/season/1/episode/25/images":
			seenEpisodeImages.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1025, "stills": []any{map[string]any{"file_path": "/s25.jpg"}}})
		case "/3/movie/100":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    100,
				"title": "透传电影",
			})
		case "/3/html/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><script>alert(1)</script></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	rules := NewRuleStore()
	parsed, err := ParseCureRulesJSON([]byte(`{
		"220542": {
			"name": "药屋少女的呢喃",
			"seasons": [
				{"season_number": 1, "name": "第一季", "episode_count": 24},
				{"season_number": 2, "name": "第二季", "episode_count": 24}
			]
		}
	}`), true)
	if err != nil {
		t.Fatalf("解析测试规则失败: %v", err)
	}
	rules.SetRemoteRules(parsed, "test", "2026-12-21")

	proxy := NewBuiltinTMDBProxy(rules)
	cfg := DefaultConfig()
	cfg.TMDBAPIURL = upstream.URL
	cfg.UseHostProxy = false
	proxy.cfg = cfg
	proxy.fetcher = newPublicHTTPFetcherWithOptions(nil, false, true)

	// 1. /3/tv/220542 拆分多季 + 透传 v4 Bearer Token
	reqTV := httptest.NewRequest(http.MethodGet, "/3/tv/220542?language=zh-CN", nil)
	reqTV.Header.Set("Authorization", "Bearer tmdb-v4-test-token")
	recTV := httptest.NewRecorder()
	proxy.ServeHTTP(recTV, reqTV)
	if recTV.Code != http.StatusOK {
		t.Fatalf("/3/tv/220542 返回 %d: %s", recTV.Code, recTV.Body.String())
	}
	if recTV.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("响应缺少 X-Content-Type-Options: nosniff")
	}
	if seenAuthHeader != "Bearer tmdb-v4-test-token" {
		t.Fatalf("未透传 v4 Bearer Authorization 头，实际=%q", seenAuthHeader)
	}
	var tvResp map[string]any
	_ = json.Unmarshal(recTV.Body.Bytes(), &tvResp)
	if int(tvResp["number_of_seasons"].(float64)) != 2 {
		t.Fatalf("拆分后 number_of_seasons 应为 2，实际=%v", tvResp["number_of_seasons"])
	}
	seasonsArr := tvResp["seasons"].([]any)
	if len(seasonsArr) != 3 { // S00 + S01 + S02
		t.Fatalf("应保留 S00 并拆出 S01/S02 共 3 项，实际=%d", len(seasonsArr))
	}
	lastEp := tvResp["last_episode_to_air"].(map[string]any)
	if int(lastEp["season_number"].(float64)) != 2 || int(lastEp["episode_number"].(float64)) != 1 {
		t.Fatalf("last_episode_to_air 应重写为 S02E01，实际=%v", lastEp)
	}

	// 2. /3/tv/220542/season/2?append_to_response=credits 保留附加字段且 air_date 正确回填
	recS2 := httptest.NewRecorder()
	proxy.ServeHTTP(recS2, httptest.NewRequest(http.MethodGet, "/3/tv/220542/season/2?api_key=v3key&append_to_response=credits", nil))
	if recS2.Code != http.StatusOK {
		t.Fatalf("/season/2 返回 %d: %s", recS2.Code, recS2.Body.String())
	}
	var s2Resp map[string]any
	_ = json.Unmarshal(recS2.Body.Bytes(), &s2Resp)
	s2Eps := s2Resp["episodes"].([]any)
	if len(s2Eps) != 2 {
		t.Fatalf("第 2 季应包含原 25/26 共 2 集，实际=%d", len(s2Eps))
	}
	if _, ok := s2Resp["credits"]; !ok {
		t.Fatalf("/season/2 应保留 append_to_response=credits 字段: %+v", s2Resp)
	}
	firstS2Ep := s2Eps[0].(map[string]any)
	if int(firstS2Ep["season_number"].(float64)) != 2 || int(firstS2Ep["episode_number"].(float64)) != 1 || int(firstS2Ep["id"].(float64)) != 1025 {
		t.Fatalf("第 2 季首集重写结果异常: %+v", firstS2Ep)
	}

	// 3. 单集重写：S02E01 -> 命中原 S01E25 并返回 S02E01；已拆走的原 S01E25 -> 返回 404（避免双份重集）
	recEp := httptest.NewRecorder()
	proxy.ServeHTTP(recEp, httptest.NewRequest(http.MethodGet, "/3/tv/220542/season/2/episode/1?api_key=v3key", nil))
	if recEp.Code != http.StatusOK {
		t.Fatalf("/season/2/episode/1 返回 %d", recEp.Code)
	}
	var epResp map[string]any
	_ = json.Unmarshal(recEp.Body.Bytes(), &epResp)
	if int(epResp["season_number"].(float64)) != 2 || int(epResp["episode_number"].(float64)) != 1 || int(epResp["id"].(float64)) != 1025 {
		t.Fatalf("单集重写结果异常: %+v", epResp)
	}
	recOldEp := httptest.NewRecorder()
	proxy.ServeHTTP(recOldEp, httptest.NewRequest(http.MethodGet, "/3/tv/220542/season/1/episode/25?api_key=v3key", nil))
	if recOldEp.Code != http.StatusNotFound {
		t.Fatalf("已拆出到 S02 的原 S01E25 在分季代理上应返回 404，实际=%d", recOldEp.Code)
	}

	// 4. 季/集子资源路径重写 (/season/2/credits & /season/2/episode/1/images)
	recSubSeason := httptest.NewRecorder()
	proxy.ServeHTTP(recSubSeason, httptest.NewRequest(http.MethodGet, "/3/tv/220542/season/2/credits?api_key=v3key", nil))
	if recSubSeason.Code != http.StatusOK || seenSeasonCredits.Load() != 1 {
		t.Fatalf("/season/2/credits 重写失败: code=%d hits=%d", recSubSeason.Code, seenSeasonCredits.Load())
	}
	recSubEp := httptest.NewRecorder()
	proxy.ServeHTTP(recSubEp, httptest.NewRequest(http.MethodGet, "/3/tv/220542/season/2/episode/1/images?api_key=v3key", nil))
	if recSubEp.Code != http.StatusOK || seenEpisodeImages.Load() != 1 {
		t.Fatalf("/season/2/episode/1/images 重写失败: code=%d hits=%d", recSubEp.Code, seenEpisodeImages.Load())
	}

	// 5. /cache/mapping/220542 兼容映射格式
	recMap := httptest.NewRecorder()
	proxy.ServeHTTP(recMap, httptest.NewRequest(http.MethodGet, "/cache/mapping/220542", nil))
	if recMap.Code != http.StatusOK || !strings.Contains(recMap.Body.String(), `"25":{"episode":1,"season":2}`) {
		t.Fatalf("/cache/mapping 响应异常: %d %s", recMap.Code, recMap.Body.String())
	}

	// 6. 安全边界：拒绝路径遍历/双斜杠/编码绕过/Opaque URL/非 GET/非 /3/ 透传/自循环/HTML 降级
	badPathRequests := []struct {
		name     string
		req      *http.Request
		wantCode int
	}{
		{"management未知端点", httptest.NewRequest(http.MethodGet, "/management/unknown", nil), http.StatusNotFound},
		{"大写MANAGEMENT", httptest.NewRequest(http.MethodGet, "/Management/health", nil), http.StatusNotFound},
		{"双斜杠management", httptest.NewRequest(http.MethodGet, "//management/unknown", nil), http.StatusNotFound},
		{"目录穿越", httptest.NewRequest(http.MethodGet, "/3/tv/../management/health", nil), http.StatusBadRequest},
		{"编码斜杠", httptest.NewRequest(http.MethodGet, "/3/tv/220542%2fseason/1", nil), http.StatusBadRequest},
		{"非GET方法POST", httptest.NewRequest(http.MethodPost, "/3/tv/220542", strings.NewReader("{}")), http.StatusMethodNotAllowed},
		{"非/3/路径拒绝透传", httptest.NewRequest(http.MethodGet, "/4/account/lists", nil), http.StatusNotFound},
	}
	for _, tc := range badPathRequests {
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, tc.req)
		if rec.Code != tc.wantCode {
			t.Fatalf("安全用例 %q 期望状态码 %d，实际=%d body=%s", tc.name, tc.wantCode, rec.Code, rec.Body.String())
		}
	}

	// Opaque URL 注入防御
	opaqueReq := httptest.NewRequest(http.MethodGet, "/3/movie/100", nil)
	opaqueReq.URL = &url.URL{Opaque: "//evil.example/steal"}
	recOpaque := httptest.NewRecorder()
	proxy.ServeHTTP(recOpaque, opaqueReq)
	if recOpaque.Code != http.StatusBadRequest {
		t.Fatalf("Opaque URL 应返回 400，实际=%d", recOpaque.Code)
	}

	// 自循环防呆 Header -> 508 Loop Detected
	loopReq := httptest.NewRequest(http.MethodGet, "/3/movie/100", nil)
	loopReq.Header.Set(proxySelfLoopHeader, "1")
	recLoop := httptest.NewRecorder()
	proxy.ServeHTTP(recLoop, loopReq)
	if recLoop.Code != http.StatusLoopDetected {
		t.Fatalf("自循环请求应返回 508，实际=%d", recLoop.Code)
	}

	if managementLeaked.Load() || nonTMDBLeaked.Load() {
		t.Fatalf("检测到越权透传: managementLeaked=%v nonTMDBLeaked=%v", managementLeaked.Load(), nonTMDBLeaked.Load())
	}

	// 7. HTML 响应 Content-Type 降级 + 正常电影透传
	recHTML := httptest.NewRecorder()
	proxy.ServeHTTP(recHTML, httptest.NewRequest(http.MethodGet, "/3/html/page", nil))
	if strings.Contains(strings.ToLower(recHTML.Header().Get("Content-Type")), "text/html") {
		t.Fatalf("代理透传不应原样返回 text/html: %q", recHTML.Header().Get("Content-Type"))
	}

	recMovie := httptest.NewRecorder()
	proxy.ServeHTTP(recMovie, httptest.NewRequest(http.MethodGet, "/3/movie/100?api_key=v3key", nil))
	if recMovie.Code != http.StatusOK || !strings.Contains(recMovie.Body.String(), "透传电影") {
		t.Fatalf("电影透传失败: %d %s", recMovie.Code, recMovie.Body.String())
	}
}

// ==================== 4. 6 级级联决策引擎与边界回归测试 ====================

func TestDecisionEngineSixTierCascadeAndRegressions(t *testing.T) {
	rule := CureRule{
		Name: "胆大党",
		Seasons: []CureSeasonRule{
			{SeasonNumber: 1, EpisodeCount: 12},
			{SeasonNumber: 2, EpisodeCount: 12},
		},
	}
	plan := BuildSplitPlanFromRule(240411, rule, "curetmdb", nil)
	ctxSplit := BuildShowContext(240411, "", RemapDirectionSplit, plan.SplitSeasonEps, nil, nil, plan.OrigToSplit, false, 70)
	engine := NewRangeDecisionEngine(2, false)

	// 4.1 显式逐集映射：S01E13 -> S02E01
	dSingle := engine.Decide(ReleaseInfo{
		Title:       "[Sub] Dandadan - 13.mkv",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{1, 13}, End: EpisodePoint{1, 13}},
	}, ctxSplit)
	if !dSingle.Changed || dSingle.Strategy != StrategyExplicitMapping || dSingle.FinalRange.Format() != "S02E01" {
		t.Fatalf("单集显式映射失败: %+v", dSingle)
	}

	// 4.2 跨季合集 S01E01-E24 -> Segments[{S1: 1..12}, {S2: 1..12}]
	dCross := engine.Decide(ReleaseInfo{
		Title:       "[Sub] Dandadan 01-24 Complete",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{1, 1}, End: EpisodePoint{1, 24}},
	}, ctxSplit)
	if !dCross.Changed || len(dCross.Segments) != 2 || len(dCross.Segments[0].Episodes) != 12 || len(dCross.Segments[1].Episodes) != 12 {
		t.Fatalf("跨季合集 Segments 拆分失败: %+v", dCross)
	}

	// 4.3 反向合并模式 (merge): S02E01 -> S01E13
	ctxMerge := BuildShowContext(240411, "", RemapDirectionMerge, plan.OrigSeasonEps, nil, nil, plan.SplitToOrig, false, 70)
	dMerge := engine.Decide(ReleaseInfo{
		Title:       "[Sub] Dandadan S02E01.mkv",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{2, 1}, End: EpisodePoint{2, 1}},
	}, ctxMerge)
	if !dMerge.Changed || dMerge.FinalRange.Format() != "S01E13" {
		t.Fatalf("反向合并映射失败: %+v", dMerge)
	}

	// 4.4 范围归一化: S02E01-E13 -> S02E01，但完整季包 S02E01-E12 绝不塌缩为单集
	ctxNoMap := BuildShowContext(240411, "", RemapDirectionSplit, plan.SplitSeasonEps, nil, nil, nil, false, 70)
	dNorm := engine.Decide(ReleaseInfo{
		Title:       "[Sub] Dandadan S02E01 (13).mkv",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{2, 1}, End: EpisodePoint{2, 13}},
	}, ctxNoMap)
	if !dNorm.Changed || dNorm.Strategy != StrategyNormalizeEpisodeRange || dNorm.FinalRange.Format() != "S02E01" {
		t.Fatalf("范围归一化失败: %+v", dNorm)
	}
	dFullSeason := engine.Decide(ReleaseInfo{
		Title:       "[Sub] Dandadan S02E01-E12 1080p",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{2, 1}, End: EpisodePoint{2, 12}},
	}, ctxNoMap)
	if dFullSeason.Changed {
		t.Fatalf("完整单季包 S02E01-E12 不应被范围归一化塌缩: %+v", dFullSeason)
	}

	// 4.5 累计集数定位：S01E15 -> S02E03，但绝不允许季号倒退（S02E13 不得倒退为 S01E13 或 S02E01），且宽限区内 S02E13 保持原样
	dAbs := engine.Decide(ReleaseInfo{
		Title:       "[Sub] Sample - 15.mkv",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{1, 15}, End: EpisodePoint{1, 15}},
	}, ctxNoMap)
	if !dAbs.Changed || dAbs.Strategy != StrategyAbsoluteEpisode || dAbs.FinalRange.Format() != "S02E03" {
		t.Fatalf("累计集数定位失败: %+v", dAbs)
	}
	dGraceS2 := engine.Decide(ReleaseInfo{
		Title:       "[Sub] Sample S02E13.mkv",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{2, 13}, End: EpisodePoint{2, 13}},
	}, ctxNoMap)
	if dGraceS2.Changed {
		t.Fatalf("S02E13 落在 S02 连载宽限区内，绝不可倒退改写为 S01 或 S02E01: %+v", dGraceS2)
	}
	// 超过宽限的 S02E20 在仅 2 季时亦不可季号倒退为 S01
	dNoBackward := engine.Decide(ReleaseInfo{
		Title:       "[Sub] Sample S02E20.mkv",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{2, 20}, End: EpisodePoint{2, 20}},
	}, ctxNoMap)
	if dNoBackward.Changed && dNoBackward.FinalRange.Begin.Season < 2 {
		t.Fatalf("累计集数策略禁止季号倒退: %+v", dNoBackward)
	}

	// 4.6 单制作周期 S02E04 绝不可被 production_cycle 倒退映射回 S01E04
	s1Date := time.Date(2025, 1, 5, 0, 0, 0, 0, time.UTC)
	ctxSingleCycle := BuildShowContext(
		99001, "", RemapDirectionSplit,
		map[int][]int{1: {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}},
		[]EpisodeAirRecord{{Season: 1, Episode: 1, AirDate: &s1Date}},
		map[int]time.Time{1: s1Date},
		nil, false, 70,
	)
	dNoCycleDown := engine.Decide(ReleaseInfo{
		Title:       "[Sub] SingleSeasonShow S02E04.mkv",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{2, 4}, End: EpisodePoint{2, 4}},
	}, ctxSingleCycle)
	if dNoCycleDown.Changed {
		t.Fatalf("单周期番剧的 S02E04 不应被制作周期策略倒退映射到 S01: %+v", dNoCycleDown)
	}

	// 4.7 播出窗口推季：即使显式映射表存在恒等条目 (S01E02 -> S01E02)，也必须允许按播出窗口推进至 S02E02
	s1Start := time.Date(2024, 10, 4, 0, 0, 0, 0, time.UTC)
	s2Start := time.Date(2025, 7, 4, 0, 0, 0, 0, time.UTC)
	s2Ep1 := time.Date(2025, 7, 4, 0, 0, 0, 0, time.UTC)
	s2Ep2 := time.Date(2025, 7, 11, 0, 0, 0, 0, time.UTC)
	s2Ep3 := time.Date(2025, 7, 18, 0, 0, 0, 0, time.UTC)
	ctxWindowWithExplicit := BuildShowContext(
		240411, "", RemapDirectionSplit,
		plan.SplitSeasonEps,
		[]EpisodeAirRecord{
			{Season: 1, Episode: 1, AirDate: &s1Start},
			{Season: 2, Episode: 1, AirDate: &s2Ep1},
			{Season: 2, Episode: 2, AirDate: &s2Ep2},
			{Season: 2, Episode: 3, AirDate: &s2Ep3},
		},
		map[int]time.Time{1: s1Start, 2: s2Start},
		plan.OrigToSplit, // 含 S01E02 -> S01E02 恒等映射
		false, 70,
	)
	winEngine := NewRangeDecisionEngine(2, true)

	pubOK := time.Date(2025, 7, 12, 0, 0, 0, 0, time.UTC)
	dWinOK := winEngine.Decide(ReleaseInfo{
		Title:       "[Sub] Dandadan - 02.mkv",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{1, 2}, End: EpisodePoint{1, 2}},
		PublishDate: &pubOK,
	}, ctxWindowWithExplicit)
	if !dWinOK.Changed || dWinOK.Strategy != StrategySeasonByWindow || dWinOK.FinalRange.Format() != "S02E02" {
		t.Fatalf("含恒等映射时播出窗口推季仍应命中 S02E02，实际=%+v", dWinOK)
	}

	// 4.8 UTC/JST 跨日时差 1 天宽容：发布日 2025-07-10（比 S02E02 07-11 早 1 天）仍允许放行
	pubTZDiff := time.Date(2025, 7, 10, 0, 0, 0, 0, time.UTC)
	dWinTZ := winEngine.Decide(ReleaseInfo{
		Title:       "[Sub] Dandadan - 02.mkv",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{1, 2}, End: EpisodePoint{1, 2}},
		PublishDate: &pubTZDiff,
	}, ctxWindowWithExplicit)
	if !dWinTZ.Changed || dWinTZ.FinalRange.Format() != "S02E02" {
		t.Fatalf("跨日时差 1 天容忍应放行 S02E02，实际=%+v", dWinTZ)
	}

	// 4.9 真正超前（发布日 07-12 对 S02E03 07-18）反证阻断
	dWinConflict := winEngine.Decide(ReleaseInfo{
		Title:       "[Sub] Dandadan - 03.mkv",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{1, 3}, End: EpisodePoint{1, 3}},
		PublishDate: &pubOK,
	}, ctxWindowWithExplicit)
	if dWinConflict.Changed || !strings.Contains(dWinConflict.Reason, "晚于资源发布时间") {
		t.Fatalf("播出日期反证应阻断改写: %+v", dWinConflict)
	}

	// 4.10 合集包（含 Complete）不触发窗口改季
	dWinBatch := winEngine.Decide(ReleaseInfo{
		Title:       "[Sub] Dandadan 01-02 Complete",
		ParsedRange: EpisodeRange{Begin: EpisodePoint{1, 1}, End: EpisodePoint{1, 2}},
		PublishDate: &pubOK,
	}, ctxWindowWithExplicit)
	if dWinBatch.Changed {
		t.Fatalf("合集包不应触发窗口推季: %+v", dWinBatch)
	}

	// 4.11 ParseEpisodeRangeFromRemapItem 严拒 S00 特别篇、E00 与超大集数跨度
	rejectItems := []pluginsdk.EpisodeRemapItem{
		{SeasonList: []int{0}, EpisodeList: []int{1}},
		{BeginSeason: intPtr(0), BeginEpisode: intPtr(1)},
		{BeginSeason: intPtr(1), EpisodeList: []int{0, 1}},
		{BeginSeason: intPtr(1), BeginEpisode: intPtr(1), EndEpisode: intPtr(5000)},
	}
	for i, it := range rejectItems {
		if rng, ok := ParseEpisodeRangeFromRemapItem(it); ok {
			t.Fatalf("非法季集条目 #%d 应被拒绝，实际解析为 %+v", i, rng)
		}
	}

	// 4.12 IsContiguousWithGrace 支持纯宽限区单集与跨季末集宽限延伸
	if !ctxNoMap.IsContiguousWithGrace(EpisodeRange{Begin: EpisodePoint{2, 13}, End: EpisodePoint{2, 13}}, 2) {
		t.Fatal("纯宽限区单集 S02E13 应被 IsContiguousWithGrace 接受")
	}
	if !ctxNoMap.IsContiguousWithGrace(EpisodeRange{Begin: EpisodePoint{1, 12}, End: EpisodePoint{2, 14}}, 2) {
		t.Fatal("跨季宽限延伸 S01E12-S02E14 应被 IsContiguousWithGrace 接受")
	}
}

// ==================== 5. 插件主控、并发安全、episode.remap 与热重载回归 ====================

func TestPluginEpisodeRemapHookAndActions(t *testing.T) {
	mockHost := newMockCureHost()
	mockHost.tmdbMeta[10001] = &pluginsdk.TMDBMetadataResponse{
		MediaType: "tv",
		TMDBID:    10001,
		Title:     "非动画美剧",
		GenreIDs:  []int{18}, // Drama
	}
	mockHost.netFetchFn = func(_ context.Context, req pluginsdk.NetFetchRequest) (*pluginsdk.NetFetchResponse, error) {
		if strings.Contains(req.URL, "tv.json") {
			return &pluginsdk.NetFetchResponse{
				StatusCode: http.StatusOK,
				Body: `{
					"220542": {
						"name": "药屋少女的呢喃",
						"seasons": [
							{"season_number": 1, "name": "第一季", "episode_count": 24},
							{"season_number": 2, "name": "第二季", "episode_count": 24}
						]
					}
				}`,
			}, nil
		}
		return &pluginsdk.NetFetchResponse{StatusCode: http.StatusOK, Body: `{}`}, nil
	}

	p := NewPlugin()
	p.persistDebounce = 20 * time.Millisecond
	p.host = mockHost
	p.hostCaps = HostCapabilitiesView{
		CoreVersion:    "1.0.10",
		EpisodeRemap:   true,
		TMDBTVEpisodes: true,
		NetFetch:       true,
	}
	p.fetcher = newPublicHTTPFetcherWithOptions(mockHost, true, true)
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.ServiceMode = ServiceModeRemapOnly
	p.cfg = cfg

	// 1. 刷新远程规则源
	respRefresh := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/rules/refresh",
	})
	if respRefresh.StatusCode != http.StatusOK {
		t.Fatalf("刷新规则失败: %+v", respRefresh)
	}
	if p.rules.Summary().RemoteCount != 1 {
		t.Fatalf("期望远程规则数=1，实际=%+v", p.rules.Summary())
	}

	// 2. 触发 OnEpisodeRemap（混合：规则命中零网络快路径、剧集组保护、电影跳过、非动画跳过）
	beforeMetaCalls := mockHost.metaCalls.Load()
	remapResp, err := p.OnEpisodeRemap(context.Background(), pluginsdk.EpisodeRemapRequest{
		Scene: "search",
		Items: []pluginsdk.EpisodeRemapItem{
			{
				Index:        0,
				Title:        "[Sub] 药屋少女 - 25.mkv",
				MediaType:    "电视剧",
				TMDBID:       220542,
				MediaTitle:   "药屋少女的呢喃",
				BeginSeason:  intPtr(1),
				BeginEpisode: intPtr(25),
			},
			{
				Index:        1,
				Title:        "[Sub] 药屋少女 - 25 (带剧集组).mkv",
				MediaType:    "电视剧",
				TMDBID:       220542,
				EpisodeGroup: "grp_custom_1",
				BeginSeason:  intPtr(1),
				BeginEpisode: intPtr(25),
			},
			{
				Index:        2,
				Title:        "Sample Movie.mkv",
				MediaType:    "电影",
				TMDBID:       220542,
				BeginSeason:  intPtr(1),
				BeginEpisode: intPtr(25),
			},
			{
				Index:        3,
				Title:        "Drama Show S01E13.mkv",
				MediaType:    "电视剧",
				TMDBID:       10001,
				BeginSeason:  intPtr(1),
				BeginEpisode: intPtr(13),
			},
		},
	})
	if err != nil {
		t.Fatalf("OnEpisodeRemap 返回错误: %v", err)
	}
	if len(remapResp.Results) != 1 {
		t.Fatalf("期望仅第 0 条触发改写，实际=%+v", remapResp.Results)
	}
	r0 := remapResp.Results[0]
	if r0.Index != 0 || !r0.Updated || *r0.BeginSeason != 2 || *r0.BeginEpisode != 1 {
		t.Fatalf("第 0 条改写结果不符: %+v", r0)
	}
	// 220542 走零网络快路径，仅非动画 10001 查询了一次宿主 GetTMDBMetadata
	if got := mockHost.metaCalls.Load() - beforeMetaCalls; got != 1 {
		t.Fatalf("命中规则且未开启窗口推季时应走零网络快路径（仅查 10001），实际元数据调用次数=%d", got)
	}

	// 3. 验证历史查询与确认式清理（未确认返回 HTTP 200 + success=false）
	histResp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodGet,
		Action: "/history",
		Query:  map[string]string{"result": "changed"},
	})
	if histResp.StatusCode != http.StatusOK {
		t.Fatalf("查询历史失败: %+v", histResp)
	}
	rejClean := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/history/cleanup",
		Body:   []byte(`{"scope":"all","confirmed":false}`),
	})
	if rejClean.StatusCode != http.StatusOK {
		t.Fatalf("业务校验失败应返回 HTTP 200 + success:false，实际=%d", rejClean.StatusCode)
	}
	var rejPayload pluginsdk.APIResponse
	_ = json.Unmarshal(rejClean.Body, &rejPayload)
	if rejPayload.Success {
		t.Fatal("未确认的历史清理不应成功")
	}

	// 4. 验证沙盒推演（含自定义 mock_rule_seasons 与跨季 EndEpisode 保留，不污染真实历史计数）
	beforeCalls := p.history.Stats().TotalCalls
	sbResp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/sandbox/test",
		Body:   []byte(`{"tmdb_id":999999,"begin_season":1,"end_season":1,"begin_episode":13,"end_episode":13,"direction":"split","mock_rule_seasons":"1:12,2:12"}`),
	})
	if sbResp.StatusCode != http.StatusOK || !strings.Contains(string(sbResp.Body), `"S02E01"`) {
		t.Fatalf("沙盒 mock_rule_seasons 推演失败: %d %s", sbResp.StatusCode, string(sbResp.Body))
	}
	if p.history.Stats().TotalCalls != beforeCalls {
		t.Fatalf("沙盒推演不应污染真实修正历史计数")
	}

	// 5. OnCron 未知 Job 返回错误
	if err := p.OnCron(context.Background(), "unknown_job"); err == nil {
		t.Fatal("未知定时任务 ID 应返回错误")
	}

	// 6. Stop 强制刷盘到 KV
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("Stop 异常: %v", err)
	}
	var savedHist persistedHistoryState
	found, _ := mockHost.KVGet(context.Background(), kvHistoryStateKey, &savedHist)
	if !found || savedHist.Stats.ChangedCount != 1 {
		t.Fatalf("停机最终刷盘未保存修正历史: found=%v stats=%+v", found, savedHist.Stats)
	}
}

func TestConcurrencyMetaCacheDeepCopyAndTTLExpiry(t *testing.T) {
	mockHost := newMockCureHost()
	mockHost.tmdbMeta[50001] = &pluginsdk.TMDBMetadataResponse{
		MediaType: "tv",
		TMDBID:    50001,
		Title:     "并发测试番剧",
		GenreIDs:  []int{16},
		Seasons: []map[string]any{
			{"season_number": 1, "episode_count": 12, "air_date": "2025-01-01"},
		},
	}
	mockHost.tmdbEpisodes[50001] = &pluginsdk.TMDBTVEpisodesResponse{
		TMDBID: 50001,
		Episodes: []pluginsdk.TMDBEpisodeItem{
			{SeasonNumber: 1, EpisodeNumber: 1, AirDate: "2025-01-01"},
			{SeasonNumber: 1, EpisodeNumber: 2, AirDate: "2025-01-08"},
		},
	}

	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	p := NewPlugin()
	p.host = mockHost
	p.hostCaps.TMDBTVEpisodes = true
	p.nowFunc = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	// 20 个并发协程同时拉取同一部番剧并篡改返回的 map/slice，验证 singleflight + 深拷贝无 race
	deadline := time.Now().Add(5 * time.Second)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			meta := p.getOrFetchHostShowMeta(context.Background(), 50001, deadline, true)
			if meta == nil || !meta.isAnime {
				t.Errorf("并发获取元数据失败: %+v", meta)
				return
			}
			// 刻意修改调用方副本，若未深拷贝会触发 fatal concurrent map writes 或数据污染
			meta.seasons[99] = []int{idx}
			meta.seasonDates[99] = now
		}(i)
	}
	wg.Wait()

	if calls := mockHost.metaCalls.Load(); calls != 1 {
		t.Fatalf("singleflight 应将并发请求合并为 1 次回源，实际=%d", calls)
	}
	// 验证缓存内副本未被污染
	clean := p.getOrFetchHostShowMeta(context.Background(), 50001, deadline, true)
	if _, polluted := clean.seasons[99]; polluted {
		t.Fatal("metaCache 内部数据被调用方写入污染，clone 深拷贝失效")
	}

	// 推进时间超过 TTL，必须触发重新拉取（修复旧版 fresh 变量恒真 bug）
	nowMu.Lock()
	now = now.Add(metaCacheTTL + time.Minute)
	nowMu.Unlock()
	_ = p.getOrFetchHostShowMeta(context.Background(), 50001, time.Now().Add(5*time.Second), true)
	if calls := mockHost.metaCalls.Load(); calls != 2 {
		t.Fatalf("TTL 过期后应重新回源（总次数=2），实际=%d", calls)
	}
}

func TestHistoryStoreFlushRetryAndHotReloadReject(t *testing.T) {
	// 1. 验证 KVSet 失败时不丢脏状态，后续重试成功落盘
	mockHost := newMockCureHost()
	mockHost.kvSetErr = errors.New("simulated kv timeout")

	p := NewPlugin()
	p.host = mockHost
	p.history.Record(CorrectionRecord{
		TMDBID:        220542,
		MediaTitle:    "药屋少女",
		ResourceTitle: "Ep25.mkv",
		Scene:         "search",
		Result:        ResultChanged,
	})
	p.flushHistoryNow(context.Background())

	// 失败后快照仍保持脏状态
	if _, _, dirty := p.history.SnapshotForFlush(); !dirty {
		t.Fatal("KVSet 失败后 HistoryStore 应继续保持 dirty 以便重试")
	}

	mockHost.mu.Lock()
	mockHost.kvSetErr = nil
	mockHost.mu.Unlock()
	p.flushHistoryNow(context.Background())
	if _, _, dirty := p.history.SnapshotForFlush(); dirty {
		t.Fatal("KVSet 重试成功后应清除 dirty 标记")
	}

	// 2. 验证已初始化后热重载传入非法配置返回 OK=false 且保留旧有效配置
	p.initialized = true
	p.cfg = DefaultConfig()
	p.cfg.Enabled = true
	p.cfg.ServiceMode = ServiceModeRemapOnly
	p.cfg.ManagementToken = "keep-me-token"

	badReload, badErr := p.Init(context.Background(), nil, pluginsdk.InitRequest{
		Config: map[string]any{"enabled": true, "proxy_port": 80},
	})
	if badErr != nil || badReload == nil || badReload.OK {
		t.Fatalf("热重载非法配置应返回 OK=false，实际 resp=%+v err=%v", badReload, badErr)
	}
	if !p.cfg.Enabled || p.cfg.ManagementToken != "keep-me-token" {
		t.Fatalf("热重载失败后应保持旧配置完整，实际=%+v", p.cfg)
	}

	// 3. 验证禁用时 cronJobs 返回非 nil 空切片
	disabledCfg := DefaultConfig()
	disabledCfg.Enabled = false
	if jobs := p.cronJobs(disabledCfg); jobs == nil || len(jobs) != 0 {
		t.Fatalf("禁用态 cronJobs 应返回非 nil 空切片，实际=%#v", jobs)
	}
}

func TestExternalServiceModeAndUpstreamMonitor(t *testing.T) {
	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/management/health":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"service":      "curetmdbanime",
				"api_version":  1,
				"status":       "ok",
				"version":      "1.5.2",
				"capabilities": map[string]bool{"upstreams": true},
			})
		case "/management/upstreams":
			if r.Header.Get("Authorization") != "Bearer ext-token-123" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			tVal := true
			code200 := 200
			lat := 42.5
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []UpstreamProbeItem{
					{Name: "tmdb", State: "available", Reachable: &tVal, Available: &tVal, StatusCode: &code200, LatencyMS: &lat, Message: "ok"},
				},
			})
		case "/cache/mapping/33333":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"1": map[string]any{
					"13": map[string]int{"season": 2, "episode": 1},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer extSrv.Close()

	ext := NewExternalServiceClient()
	h := ext.ProbeHealth(context.Background(), extSrv.URL, "ext-token-123")
	if !h.Connected || h.Version != "1.5.2" {
		t.Fatalf("外部健康探测失败: %+v", h)
	}
	mapping, err := ext.FetchMapping(context.Background(), extSrv.URL, 33333, 2*time.Second)
	if err != nil || mapping[EpisodePoint{1, 13}] != (EpisodePoint{2, 1}) {
		t.Fatalf("外部映射拉取失败: err=%v map=%+v", err, mapping)
	}

	// 验证 UpstreamMonitor 48 槽滚动统计与同时段去重
	mon := NewUpstreamMonitor()
	baseNow := time.Date(2026, 12, 21, 12, 10, 0, 0, time.UTC)
	mon.nowFunc = func() time.Time { return baseNow }

	tVal := true
	code200 := 200
	lat1 := 50.0
	lat2 := 120.0
	if !mon.RecordAutoSample([]UpstreamProbeItem{
		{Name: "tmdb", State: "available", Reachable: &tVal, Available: &tVal, StatusCode: &code200, LatencyMS: &lat1, Message: "HTTP 200"},
	}) {
		t.Fatal("首次半小时槽采样应写入成功")
	}
	if mon.RecordAutoSample([]UpstreamProbeItem{
		{Name: "tmdb", State: "available", Reachable: &tVal, Available: &tVal, StatusCode: &code200, LatencyMS: &lat2, Message: "HTTP 200"},
	}) {
		t.Fatal("同一半小时时段重复采样应幂等忽略")
	}
	baseNow = baseNow.Add(30 * time.Minute)
	if !mon.RecordAutoSample([]UpstreamProbeItem{
		{Name: "tmdb", State: "available", Reachable: &tVal, Available: &tVal, StatusCode: &code200, LatencyMS: &lat2, Message: "HTTP 200"},
	}) {
		t.Fatal("下一半小时槽采样应写入成功")
	}

	snap := mon.Snapshot()
	if len(snap.Items) != 4 || len(snap.Items[0].Samples) != 48 {
		t.Fatalf("快照维度异常: items=%d slots=%d", len(snap.Items), len(snap.Items[0].Samples))
	}
	tmdbStats := snap.Items[0].Stats
	if tmdbStats.SampleCount != 2 || tmdbStats.ReachableCount != 2 || *tmdbStats.ReachabilityPct != 100 || *tmdbStats.AvgLatencyMS != 85 || *tmdbStats.P90LatencyMS != 120 {
		t.Fatalf("上游统计指标异常: %+v", tmdbStats)
	}
}

func TestBuiltinProxyLifecycleStartStop(t *testing.T) {
	rules := NewRuleStore()
	proxy := NewBuiltinTMDBProxy(rules)
	cfg := DefaultConfig()
	cfg.ProxyBindHost = "127.0.0.1"
	cfg.ProxyPort = 18632
	if err := proxy.Start(cfg, newPublicHTTPFetcherWithOptions(nil, false, true)); err != nil {
		t.Fatalf("内置代理启动失败: %v", err)
	}
	defer proxy.Stop(context.Background())

	resp, err := http.Get("http://127.0.0.1:18632/management/health")
	if err != nil {
		t.Fatalf("访问内置代理健康检查失败: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"curetmdbanime"`)) {
		t.Fatalf("内置代理健康响应异常: %d %s", resp.StatusCode, string(body))
	}
	proxy.Stop(context.Background())
	if proxy.Status().Running {
		t.Fatal("Stop 后代理状态应为未运行")
	}
}

func TestManifestYAMLConsistency(t *testing.T) {
	m, err := pluginsdk.LoadManifestFile("manifest.yaml")
	if err != nil {
		t.Fatalf("LoadManifestFile(manifest.yaml) 失败: %v", err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest.yaml Validate 失败: %v", err)
	}
	codeM := NewPlugin().Manifest()
	if m.ID != codeM.ID || m.Version != codeM.Version || m.Binary != codeM.Binary {
		t.Fatalf("manifest.yaml 与代码声明不一致: yaml=(%s,%s,%s) code=(%s,%s,%s)", m.ID, m.Version, m.Binary, codeM.ID, codeM.Version, codeM.Binary)
	}
	if m.Description != codeM.Description {
		t.Fatalf("manifest.yaml 与代码 Description 不一致")
	}
	if !reflect.DeepEqual(m.Permissions, codeM.Permissions) {
		t.Fatalf("manifest.yaml 与代码 Permissions 不一致: yaml=%v code=%v", m.Permissions, codeM.Permissions)
	}
	if !reflect.DeepEqual(m.Hooks, codeM.Hooks) || !m.HasHook(pluginsdk.HookEpisodeRemap) {
		t.Fatalf("manifest.yaml 与代码 Hooks 不一致: yaml=%v code=%v", m.Hooks, codeM.Hooks)
	}
	if m.Resources.MaxMemoryMB != codeM.Resources.MaxMemoryMB {
		t.Fatalf("manifest.yaml 与代码 Resources 不一致: yaml=%+v code=%+v", m.Resources, codeM.Resources)
	}
}
