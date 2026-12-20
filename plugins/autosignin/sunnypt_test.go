package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func TestSunnyPT_CheckIn_FirstAlreadyAndNoStreakBonus(t *testing.T) {
	sunnySite := pluginsdk.SiteSummary{
		ID:        501,
		Name:      "SunnyMock",
		Domain:    "tracker-sunny.example",
		Enabled:   true,
		Schema:    "SunnyPT",
		HasAPIKey: true,
	}

	step := 0
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{sunnySite},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			501: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.Method != http.MethodPost || req.Target != pluginsdk.SiteFetchTargetAPI || req.URL != "/attendance/check-in" {
					t.Errorf("SunnyPT 签到请求参数不符契约: %+v", req)
				}
				if req.Body != "" {
					t.Errorf("SunnyPT 签到请求体必须为空，实际=%q", req.Body)
				}
				for k := range req.Headers {
					kl := strings.ToLower(k)
					if kl == "x-api-key" || kl == "authorization" || kl == "cookie" {
						t.Errorf("插件严禁自行传递凭据头 %q", k)
					}
				}
				step++
				switch step {
				case 1:
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  http.StatusOK,
						ContentType: "application/json; charset=utf-8",
						Headers:     map[string]string{"Cache-Control": "private, no-store"},
						Body:        `{"code":0,"msg":"ok","data":{"checked_in":true,"already_checked_in":false,"date":"2026-12-20","points":45,"base_points":25,"streak_bonus":20,"days":20,"total_days":58}}`,
					}, nil
				case 2:
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  http.StatusOK,
						ContentType: "application/json; charset=utf-8",
						Headers:     map[string]string{"Cache-Control": "private, no-store"},
						Body:        `{"code":0,"msg":"ok","data":{"checked_in":true,"already_checked_in":true,"date":"2026-12-20","points":45,"base_points":null,"streak_bonus":null,"days":20,"total_days":58}}`,
					}, nil
				default:
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  http.StatusOK,
						ContentType: "application/json; charset=utf-8",
						Body:        `{"code":0,"msg":"ok","data":{"checked_in":true,"already_checked_in":false,"date":"2026-12-21","points":10,"base_points":10,"streak_bonus":0,"days":1,"total_days":1}}`,
					}, nil
				}
			},
		},
	}

	eng := newSignEngine(fetcher)
	eng.nowFn = func() time.Time { return time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC) }
	eng.sleepFn = func(context.Context, time.Duration) error { return nil }
	cfg := defaultConfig()

	// 1. 当日首次签到（含连签加分）
	r1 := eng.SignOne(context.Background(), sunnySite, cfg)
	if r1.Status != StatusSigned || r1.StreakDays != 20 || r1.SignedDate != "2026-12-20" ||
		!strings.Contains(r1.BonusText, "45") || !strings.Contains(r1.BonusText, "基础 25 + 连签 20") ||
		!strings.Contains(r1.Message, "累计 58 天") {
		t.Fatalf("SunnyPT 首次签到结果不符合预期: %+v", r1)
	}

	// 2. 当日重复签到（幂等 already_checked_in=true）
	r2 := eng.SignOne(context.Background(), sunnySite, cfg)
	if r2.Status != StatusAlready || r2.StreakDays != 20 || r2.SignedDate != "2026-12-20" ||
		!strings.Contains(r2.BonusText, "45") || !strings.Contains(r2.Message, "今日已签到") {
		t.Fatalf("SunnyPT 重复签到结果不符合预期: %+v", r2)
	}

	// 3. 首次签到未达连签加分档位（streak_bonus=0）
	r3 := eng.SignOne(context.Background(), sunnySite, cfg)
	if r3.Status != StatusSigned || r3.StreakDays != 1 || r3.BonusText != "获得 10 魔力" {
		t.Fatalf("SunnyPT 无连签加分档位结果不符合预期: %+v", r3)
	}
}

func TestSunnyPT_CheckIn_401NoRetry_MissingKey_And_429RetryAfter(t *testing.T) {
	sunnySite := pluginsdk.SiteSummary{
		ID:        502,
		Name:      "SunnyRetryMock",
		Domain:    "tracker-sunny.example",
		Enabled:   true,
		Schema:    "SunnyPT",
		HasAPIKey: true,
	}

	// 1. 缺失 API Key 直接短路不发请求、不重试
	noKeySite := sunnySite
	noKeySite.HasAPIKey = false
	fetcherNoKey := &fakeSiteFetcher{sites: []pluginsdk.SiteSummary{noKeySite}}
	engNoKey := newSignEngine(fetcherNoKey)
	engNoKey.sleepFn = func(context.Context, time.Duration) error { return nil }
	cfg := defaultConfig()
	cfg.RetryCount = 2

	resNoKey := engNoKey.SignOne(context.Background(), noKeySite, cfg)
	if resNoKey.Status != StatusCookieExpired || resNoKey.Strategy != "api:sunnypt:missing_key" {
		t.Fatalf("缺失 API Key 应快速失败: %+v", resNoKey)
	}
	if len(fetcherNoKey.callsForSite(noKeySite.ID)) != 0 {
		t.Fatalf("缺失 API Key 时不应发起 SiteFetch 请求，实际=%d", len(fetcherNoKey.callsForSite(noKeySite.ID)))
	}

	// 2. 401 (code 401001) 严禁盲目重试
	fetcher401 := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{sunnySite},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			502: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				return &pluginsdk.SiteFetchResponse{
					StatusCode:  http.StatusUnauthorized,
					ContentType: "application/json",
					Body:        `{"code":401001,"msg":"invalid api key","data":null}`,
				}, nil
			},
		},
	}
	eng401 := newSignEngine(fetcher401)
	eng401.sleepFn = func(context.Context, time.Duration) error { return nil }
	res401 := eng401.SignOne(context.Background(), sunnySite, cfg)
	if res401.Status != StatusCookieExpired || !strings.Contains(res401.Message, "API Key") {
		t.Fatalf("401 应判定为凭据失效并提示 API Key: %+v", res401)
	}
	if calls := len(fetcher401.callsForSite(502)); calls != 1 {
		t.Fatalf("401 不应重试，期望 1 次调用，实际=%d", calls)
	}

	// 3. 429 (Retry-After: 7) -> 503 -> 200 幂等退避重试成功
	attempt := 0
	var sleeps []time.Duration
	fetcherRetry := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{sunnySite},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			502: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				attempt++
				switch attempt {
				case 1:
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  http.StatusTooManyRequests,
						ContentType: "application/json",
						Headers:     map[string]string{"Retry-After": "7"},
						Body:        `{"code":429001,"msg":"rate limited","data":null}`,
					}, nil
				case 2:
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  http.StatusServiceUnavailable,
						ContentType: "application/json",
						Body:        `{"code":503001,"msg":"redis unavailable","data":null}`,
					}, nil
				default:
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  http.StatusOK,
						ContentType: "application/json",
						Body:        `{"code":0,"msg":"ok","data":{"checked_in":true,"already_checked_in":false,"date":"2026-12-20","points":30,"base_points":25,"streak_bonus":5,"days":5,"total_days":12}}`,
					}, nil
				}
			},
		},
	}
	engRetry := newSignEngine(fetcherRetry)
	engRetry.sleepFn = func(_ context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		return nil
	}
	resRetry := engRetry.SignOne(context.Background(), sunnySite, cfg)
	if resRetry.Status != StatusSigned || resRetry.StreakDays != 5 {
		t.Fatalf("429+503 退避重试后应签到成功: %+v", resRetry)
	}
	if len(sleeps) != 2 || sleeps[0] != 7*time.Second || sleeps[1] != 4*time.Second {
		t.Fatalf("重试退避时长应尊重 Retry-After=7s 与常规退避 4s，实际=%v", sleeps)
	}
}

func TestSunnyPT_UTCContainerTimezone_AsiaShanghaiDeduplicationAndOverview(t *testing.T) {
	sunnySite := pluginsdk.SiteSummary{
		ID:        503,
		Name:      "SunnyTZMock",
		Domain:    "tracker-sunny.example",
		Enabled:   true,
		Schema:    "SunnyPT",
		HasAPIKey: true,
	}

	curNow := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC) // 2026-12-20 16:00 Asia/Shanghai
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{sunnySite},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			503: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				apiDate := curNow.In(shanghaiLocation).Format("2006-01-02")
				return &pluginsdk.SiteFetchResponse{
					StatusCode:  http.StatusOK,
					ContentType: "application/json",
					Body:        `{"code":0,"msg":"ok","data":{"checked_in":true,"already_checked_in":false,"date":"` + apiDate + `","points":25,"base_points":25,"streak_bonus":0,"days":3,"total_days":10}}`,
				}, nil
			},
		},
	}

	p := newAutoSignInPlugin()
	p.engine = newSignEngine(fetcher)
	p.engine.nowFn = func() time.Time { return curNow }
	p.engine.sleepFn = func(context.Context, time.Duration) error { return nil }
	p.cfg = defaultConfig()
	p.cfg.DelayMinSec = 0
	p.cfg.DelayMaxSec = 0
	p.cfg.SkipSignedToday = true

	// 1. 2026-12-20 08:00 UTC (东八区 12-20 16:00) 执行签到
	sum1, err := p.executeBatch(context.Background(), "cron", RunModeSignIn, false)
	if err != nil || sum1.SignedCount != 1 || sum1.Results[0].SignedDate != "2026-12-20" {
		t.Fatalf("首日签到不符合预期: sum=%+v err=%v", sum1, err)
	}

	// 2. 2026-12-20 16:30 UTC (容器 UTC 仍是 12-20，但东八区已跨日到 12-21 00:30) —— 不可误跳过！
	curNow = time.Date(2026, 12, 20, 16, 30, 0, 0, time.UTC)
	sum2, err := p.executeBatch(context.Background(), "cron", RunModeSignIn, false)
	if err != nil || sum2.SignedCount != 1 || sum2.SkippedCount != 0 || sum2.Results[0].SignedDate != "2026-12-21" {
		t.Fatalf("东八区跨日后不应被 UTC 本地日期误跳过: sum=%+v err=%v", sum2, err)
	}

	// 3. 2026-12-20 20:00 UTC (东八区仍为 12-21 04:00) —— 应当正常按日去重跳过
	curNow = time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)
	sum3, err := p.executeBatch(context.Background(), "cron", RunModeSignIn, false)
	if err != nil || sum3.SkippedCount != 1 || sum3.SignedCount != 0 || sum3.Results[0].SignedDate != "2026-12-21" {
		t.Fatalf("东八区同日重复执行应按日去重跳过: sum=%+v err=%v", sum3, err)
	}

	// 4. Overview 看板在 UTC 2026-12-20 20:00 时应正确将 SunnyPT 归类为今日已签并透传 site_today
	ov := p.handleOverview(context.Background())
	if ov == nil || ov.StatusCode != http.StatusOK {
		t.Fatalf("handleOverview failed: %+v", ov)
	}
	var env struct {
		Success bool `json:"success"`
		Data    struct {
			Today string `json:"today"`
			Sites []struct {
				ID        int64  `json:"id"`
				SiteToday string `json:"site_today"`
			} `json:"sites"`
			KPI struct {
				TodayOK       int `json:"today_ok"`
				TodaySignInOK int `json:"today_signin_ok"`
			} `json:"kpi"`
		} `json:"data"`
	}
	if err := json.Unmarshal(ov.Body, &env); err != nil || !env.Success {
		t.Fatalf("解析 handleOverview 响应失败: err=%v body=%s", err, string(ov.Body))
	}
	if env.Data.Today != "2026-12-20" || len(env.Data.Sites) != 1 || env.Data.Sites[0].SiteToday != "2026-12-21" {
		t.Fatalf("UTC 容器下 Overview site_today 不符合预期: %+v", env.Data)
	}
	if env.Data.KPI.TodaySignInOK != 1 || env.Data.KPI.TodayOK != 1 {
		t.Fatalf("UTC 容器下 Overview 应按站点时区正确统计今日已签: kpi=%+v", env.Data.KPI)
	}
}

func TestSunnyPT_LoginMode_ProfileCheck_And_ProtectedHeaders(t *testing.T) {
	if !isProtectedHeaderKey("X-API-Key") || !isProtectedHeaderKey("x-api-key") {
		t.Fatal("X-API-Key 必须纳入自定义规则受保护请求头拦截列表")
	}

	sunnySite := pluginsdk.SiteSummary{
		ID:        504,
		Name:      "SunnyProfileMock",
		Domain:    "tracker-sunny.example",
		Enabled:   true,
		Schema:    "SunnyPT",
		HasAPIKey: true,
	}

	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{sunnySite},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			504: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.Method != http.MethodGet || req.Target != pluginsdk.SiteFetchTargetAPI || req.URL != "/profile" {
					t.Errorf("SunnyPT 模拟登录应调用只读 GET /profile (api 通道)，实际=%+v", req)
				}
				return &pluginsdk.SiteFetchResponse{
					StatusCode:  http.StatusOK,
					ContentType: "application/json",
					Body:        `{"code":0,"msg":"ok","data":{"id":1001,"username":"sunnyuser","level":"Power User","download_allowed":true}}`,
				}, nil
			},
		},
	}

	eng := newSignEngine(fetcher)
	eng.sleepFn = func(context.Context, time.Duration) error { return nil }
	res := eng.LoginOne(context.Background(), sunnySite, defaultConfig())
	if res.Status != StatusLoggedIn || res.Strategy != "api:sunnypt:/profile" ||
		!strings.Contains(res.Message, "Power User") || strings.Contains(res.Message, "sunnyuser") {
		t.Fatalf("SunnyPT 模拟登录校验结果不符合预期（应含等级且不泄露用户名）: %+v", res)
	}

	// 验证通用 JSON 解析器兼容 already_checked_in、拒绝 checked_in=false 假阳性、且不篡改非 SunnyPT 的 SignedDate
	genRes, ok := classifyJSONSignResponse(SiteSignResult{SiteID: 505, SiteName: "GenericJSON", Domain: "api.example.test", SignedDate: "2026-12-20"}, "custom:/api/checkin", &pluginsdk.SiteFetchResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        `{"code":0,"msg":"ok","data":{"already_checked_in":true,"date":"2026-12-21","days":7,"points":15}}`,
	}, nil)
	if !ok || genRes.Status != StatusAlready || genRes.SignedDate != "2026-12-20" || genRes.StreakDays != 7 {
		t.Fatalf("通用 JSON 解析器应兼容 already_checked_in 且保持本地 SignedDate: ok=%v res=%+v", ok, genRes)
	}
	notCheckedRes, ok := classifyJSONSignResponse(SiteSignResult{SiteID: 506, SiteName: "GenericStatus", Domain: "api.example.test"}, "custom:/api/status", &pluginsdk.SiteFetchResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        `{"code":0,"msg":"ok","data":{"checked_in":false}}`,
	}, nil)
	if !ok || notCheckedRes.Status != StatusFailed {
		t.Fatalf("checked_in=false 严禁被通用 JSON 解析器误判为签到成功: ok=%v res=%+v", ok, notCheckedRes)
	}
}

func TestSunnyPT_EnvelopeGuard_RetryAfterEdges_And_SingleBudget(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	// 1. /profile 缺失 code、data: null 或空对象必须拒绝，严禁假阳性 StatusLoggedIn
	for _, body := range []string{`{}`, `{"error":"upstream failed"}`, `{"code":null,"data":{"id":1}}`, `{"code":0,"msg":"ok","data":null}`} {
		res, retryable, _ := classifySunnyPTProfileResponse(SiteSignResult{SiteID: 510, SiteName: "S", Domain: "tracker-sunny.example"}, &pluginsdk.SiteFetchResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        body,
		}, now)
		if res.Status != StatusFailed || retryable {
			t.Fatalf("非法 /profile 响应 %s 不应判成功或重试: res=%+v retryable=%v", body, res, retryable)
		}
	}

	// 2. /profile download_allowed=false 给出权限受限提示
	restrictedRes, _, _ := classifySunnyPTProfileResponse(SiteSignResult{SiteID: 510, SiteName: "S", Domain: "tracker-sunny.example"}, &pluginsdk.SiteFetchResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        `{"code":0,"msg":"ok","data":{"id":1001,"username":"secret_u","level":"User","download_allowed":false}}`,
	}, now)
	if restrictedRes.Status != StatusLoggedIn || !strings.Contains(restrictedRes.Message, "下载权限受限") || strings.Contains(restrictedRes.Message, "secret_u") {
		t.Fatalf("download_allowed=false 解析不符合预期: %+v", restrictedRes)
	}

	// 3. Retry-After 超大整数不溢出且停止重试（不提前打站点）、超长 300s 停止重试、亚秒 HTTP-Date 向上取整为 1s
	for _, huge := range []string{"10000000000", "99999999999999999999999", "300"} {
		wait, tooLong, _ := parseRetryAfterHeader(map[string]string{"Retry-After": huge}, now)
		if !tooLong || wait != 0 {
			t.Fatalf("Retry-After=%q 应判定超上限且不截断重试: wait=%v tooLong=%v", huge, wait, tooLong)
		}
	}
	subNow := time.Date(2026, 12, 20, 10, 0, 0, 600_000_000, time.UTC) // 10:00:00.600
	subWait, subTooLong, subDisp := parseRetryAfterHeader(map[string]string{"Retry-After": "Sun, 20 Dec 2026 10:00:01 GMT"}, subNow)
	if subTooLong || subWait != 400*time.Millisecond || subDisp != 1 {
		t.Fatalf("亚秒级 HTTP-Date Retry-After 应向上取整展示 1s: wait=%v tooLong=%v disp=%d", subWait, subTooLong, subDisp)
	}

	// 4. 单站 executeSingle 拥有 45s 预算，遇到 Retry-After: 60 时不阻塞至 60s 宿主超时而是立即返回 429
	sunnySite := pluginsdk.SiteSummary{ID: 511, Name: "SunnyRate", Domain: "tracker-sunny.example", Enabled: true, Schema: "SunnyPT", HasAPIKey: true}
	var sleepCalled bool
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{sunnySite},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			511: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				return &pluginsdk.SiteFetchResponse{
					StatusCode:  http.StatusTooManyRequests,
					ContentType: "application/json",
					Headers:     map[string]string{"Retry-After": "60"},
					Body:        `{"code":429001,"msg":"rate limited","data":null}`,
				}, nil
			},
		},
	}
	p := newAutoSignInPlugin()
	p.engine = newSignEngine(fetcher)
	p.engine.sleepFn = func(context.Context, time.Duration) error {
		sleepCalled = true
		return nil
	}
	p.cfg = defaultConfig()
	p.cfg.RetryCount = 2
	singleRes, err := p.executeSingle(context.Background(), 511, RunModeSignIn)
	if err != nil {
		t.Fatalf("executeSingle returned unexpected error: %v", err)
	}
	if singleRes.Status != StatusFailed || singleRes.HTTPStatus != http.StatusTooManyRequests || sleepCalled {
		t.Fatalf("单站 45s 预算下遇 Retry-After=60 不应睡满导致 60s 超时: res=%+v sleepCalled=%v", singleRes, sleepCalled)
	}
}
