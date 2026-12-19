package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

type fakeSiteFetcher struct {
	mu       sync.Mutex
	sites    []pluginsdk.SiteSummary
	handlers map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error)
	calls    []pluginsdk.SiteFetchRequest
	notifies []pluginsdk.NotifyMessageRequest
}

func (f *fakeSiteFetcher) ListSites(_ context.Context) ([]pluginsdk.SiteSummary, error) {
	return append([]pluginsdk.SiteSummary(nil), f.sites...), nil
}

func (f *fakeSiteFetcher) SiteFetch(_ context.Context, req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	h := f.handlers[req.SiteID]
	f.mu.Unlock()
	if h == nil {
		return &pluginsdk.SiteFetchResponse{StatusCode: http.StatusNotFound}, nil
	}
	return h(req)
}

func (f *fakeSiteFetcher) SendMessage(_ context.Context, req pluginsdk.NotifyMessageRequest) (*pluginsdk.NotifySendResponse, error) {
	f.mu.Lock()
	f.notifies = append(f.notifies, req)
	f.mu.Unlock()
	return &pluginsdk.NotifySendResponse{Success: true}, nil
}

func (f *fakeSiteFetcher) callsForSite(siteID int64) []pluginsdk.SiteFetchRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []pluginsdk.SiteFetchRequest
	for _, c := range f.calls {
		if c.SiteID == siteID {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeSiteFetcher) resetCalls() {
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
}

func TestAutoSignInConfigValidationAndLegacyCompat(t *testing.T) {
	if _, err := normalizeAndValidateConfig(AutoSignInConfig{Cron: "invalid"}); err == nil {
		t.Fatalf("非法 Cron 必须返回错误")
	}
	if _, err := normalizeAndValidateConfig(AutoSignInConfig{
		Cron: "0 8 * * *",
		CustomRules: []CustomSiteRule{
			{SiteID: 1, Method: "DELETE", Path: "/attendance.php"},
		},
	}); err == nil {
		t.Fatalf("非法 HTTP 方法必须返回错误")
	}
	if _, err := normalizeAndValidateConfig(AutoSignInConfig{
		Cron: "0 8 * * *",
		CustomRules: []CustomSiteRule{
			{SiteID: 1, Method: "GET", Path: "https://evil.example.com/sign"},
		},
	}); err == nil {
		t.Fatalf("非相对路径必须被拒绝")
	}

	cfg, err := normalizeAndValidateConfig(AutoSignInConfig{
		Enabled:       true,
		Cron:          "15 7 * * *",
		SiteMode:      SiteModeExclude,
		SelectedSites: []int64{3, 3, -1, 5},
		SitePolicies: map[string]SitePolicy{
			"1":    {SignIn: false, Login: true},
			"bad":  {SignIn: true, Login: true},
			"-2":   {SignIn: true, Login: false},
			" 10 ": {SignIn: true, Login: true},
		},
		RetryCount:  9,
		Concurrency: 10,
		TimeoutSec:  99,
	})
	if err != nil {
		t.Fatalf("合法配置校验失败: %v", err)
	}
	if len(cfg.SelectedSites) != 2 || cfg.RetryCount != 3 || cfg.Concurrency != 4 || cfg.TimeoutSec != 30 {
		t.Fatalf("边界裁剪不符合预期: %+v", cfg)
	}
	if len(cfg.SitePolicies) != 2 || !cfg.SitePolicies["1"].Login || cfg.SitePolicies["1"].SignIn || !cfg.SitePolicies["10"].SignIn || !cfg.SitePolicies["10"].Login {
		t.Fatalf("SitePolicies 规范化不符合预期: %+v", cfg.SitePolicies)
	}

	// 验证 v1.0.0 旧配置（不含 site_policies）无损兼容
	legacyIncludeRaw := map[string]any{
		"enabled":        true,
		"cron":           "0 8 * * *",
		"site_mode":      "include",
		"selected_sites": []int64{1, 3},
	}
	legacyInc, err := decodeRawConfig(legacyIncludeRaw)
	if err != nil {
		t.Fatalf("加载旧版 include 配置失败: %v", err)
	}
	if p := resolveSitePolicy(1, legacyInc); !p.SignIn || p.Login {
		t.Fatalf("旧版 include 站点 1 应默认启用签到: %+v", p)
	}
	if p := resolveSitePolicy(2, legacyInc); p.SignIn || p.Login {
		t.Fatalf("旧版 include 未选中站点 2 应保持关闭: %+v", p)
	}

	legacyExcludeRaw := map[string]any{
		"enabled":        true,
		"cron":           "0 8 * * *",
		"site_mode":      "exclude",
		"selected_sites": []int64{2},
	}
	legacyExc, err := decodeRawConfig(legacyExcludeRaw)
	if err != nil {
		t.Fatalf("加载旧版 exclude 配置失败: %v", err)
	}
	if p := resolveSitePolicy(1, legacyExc); !p.SignIn || p.Login {
		t.Fatalf("旧版 exclude 非排除站点 1 应启用签到: %+v", p)
	}
	if p := resolveSitePolicy(2, legacyExc); p.SignIn || p.Login {
		t.Fatalf("旧版 exclude 排除站点 2 应保持关闭: %+v", p)
	}

	legacyAllRaw := map[string]any{
		"enabled":   true,
		"cron":      "0 8 * * *",
		"site_mode": "all",
	}
	legacyAll, err := decodeRawConfig(legacyAllRaw)
	if err != nil {
		t.Fatalf("加载旧版 all 配置失败: %v", err)
	}
	if p := resolveSitePolicy(99, legacyAll); !p.SignIn || p.Login {
		t.Fatalf("旧版 all 任意启用站点应默认启用签到: %+v", p)
	}

	// 显式 site_policies 优先级高于默认策略
	legacyAll.SitePolicies["99"] = SitePolicy{SignIn: false, Login: true}
	if p := resolveSitePolicy(99, legacyAll); p.SignIn || !p.Login {
		t.Fatalf("显式 site_policies 应优先覆盖 site_mode=all: %+v", p)
	}
}

func TestSignEngineMultiProtocolAndSplitLoginMode(t *testing.T) {
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{
			{ID: 1, Name: "SiteNexus", Domain: "nexus.example.com", Enabled: true},
			{ID: 2, Name: "SiteAlready", Domain: "already.example.com", Enabled: true},
			{ID: 3, Name: "SiteExpired", Domain: "expired.example.com", Enabled: true},
			{ID: 4, Name: "SiteTTG", Domain: "ttg.example.com", Enabled: true},
			{ID: 5, Name: "SiteLoginOnly", Domain: "loginonly.example.com", Enabled: true},
			{ID: 6, Name: "SiteCustomPost", Domain: "custom.example.com", Enabled: true},
			{ID: 7, Name: "SiteDual", Domain: "dual.example.com", Enabled: true},
			{ID: 8, Name: "SitePublic", Domain: "public.example.com", Enabled: true, Public: true},
			{ID: 9, Name: "SiteDisabled", Domain: "disabled.example.com", Enabled: false},
		},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			1: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/attendance.php" {
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://nexus.example.com/attendance.php",
						Body:       `<html><body>签到成功！这是您的第 12 天连续签到，本次签到获得 50.5 点魔力值。</body></html>`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
			2: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				return &pluginsdk.SiteFetchResponse{
					StatusCode: 200,
					FinalURL:   "https://already.example.com/attendance.php",
					Body:       `<html><body>您今天已经签到过了，已连续签到 8 天。</body></html>`,
				}, nil
			},
			3: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				return &pluginsdk.SiteFetchResponse{
					StatusCode: 200,
					FinalURL:   "https://expired.example.com/login.php",
					Body:       `<html><body>请先登录</body></html>`,
				}, nil
			},
			4: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				switch req.URL {
				case "/":
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://ttg.example.com/",
						Body:       `<script>var signed_timestamp="1700000000", signed_token="tok_demo_123";</script><a href="logout.php">退出</a>`,
					}, nil
				case "/signed.php":
					if req.Method == http.MethodPost && strings.Contains(req.Body, "signed_token=tok_demo_123") {
						return &pluginsdk.SiteFetchResponse{
							StatusCode: 200,
							FinalURL:   "https://ttg.example.com/signed.php",
							Body:       `您已连续签到 5 天，获得 30 点积分！签到成功`,
						}, nil
					}
					return &pluginsdk.SiteFetchResponse{StatusCode: 400}, nil
				default:
					return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
				}
			},
			5: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/" {
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://loginonly.example.com/",
						Body:       `<html><body>欢迎回来 <a href="usercp.php">控制面板</a> <a href="logout.php">退出</a></body></html>`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
			6: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.Method == http.MethodPost && req.URL == "/api/v1/checkin" && req.Body == `{"action":"sign"}` {
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://custom.example.com/api/v1/checkin",
						Body:       `{"code":0,"msg":"DAILY_OK"}`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
			7: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				// 站点 7 同时开启签到与模拟登录：签到接口返回 500 模拟失败，首页模拟登录正常，验证不互相吞错
				if req.URL == "/" {
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://dual.example.com/",
						Body:       `<html><body>欢迎回来 <a href="torrents.php">种子</a> <a href="logout.php">退出</a></body></html>`,
					}, nil
				}
				if req.URL == "/attendance.php" {
					return &pluginsdk.SiteFetchResponse{StatusCode: 500, Body: "internal error"}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
		},
	}

	engine := newSignEngine(fetcher)
	engine.nowFn = func() time.Time { return time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC) }
	engine.sleepFn = func(context.Context, time.Duration) error { return nil }

	cfg := defaultConfig()
	cfg.DelayMinSec = 0
	cfg.DelayMaxSec = 0
	cfg.RetryCount = 0
	cfg.SitePolicies = map[string]SitePolicy{
		"5": {SignIn: false, Login: true}, // 仅模拟登录
		"7": {SignIn: true, Login: true},  // 签到 + 模拟登录双勾
	}
	cfg.CustomRules = []CustomSiteRule{
		{
			SiteID:          6,
			Method:          "POST",
			Path:            "/api/v1/checkin",
			Body:            `{"action":"sign"}`,
			ContentType:     "application/json",
			SuccessKeywords: []string{"DAILY_OK"},
		},
	}

	summary, err := engine.RunBatch(context.Background(), cfg, map[int64]SiteSignResult{}, map[int64]SiteSignResult{}, "manual", RunModeAuto, false)
	if err != nil {
		t.Fatalf("RunBatch(auto) 失败: %v", err)
	}
	// 站点 1..7 均启用且非公开，共 7 站；站点 7 双勾 => 总动作 8 项
	if summary.TotalSites != 7 || summary.TotalTasks != 8 || len(summary.Results) != 8 {
		t.Fatalf("站点数/任务数不符合预期: sites=%d tasks=%d results=%d", summary.TotalSites, summary.TotalTasks, len(summary.Results))
	}
	if summary.SignedCount != 3 || summary.AlreadyCount != 1 || summary.LoggedInCount != 2 || summary.ExpiredCount != 1 || summary.FailedCount != 1 {
		t.Fatalf("汇总统计不符合预期: %+v", summary)
	}

	// 验证仅模拟登录站（站点 5）绝不请求任何签到接口
	for _, c := range fetcher.callsForSite(5) {
		if strings.Contains(c.URL, "attendance") || strings.Contains(c.URL, "sign") {
			t.Fatalf("模拟登录模式绝不能请求签到接口，实际请求: %+v", c)
		}
	}

	// 验证站点 7 的双动作结果均保留且不互相吞错
	var dualSignIn, dualLogin *SiteSignResult
	latestSignIn := make(map[int64]SiteSignResult)
	latestLogin := make(map[int64]SiteSignResult)
	for i := range summary.Results {
		r := summary.Results[i]
		if r.Action == ActionLogin {
			latestLogin[r.SiteID] = r
		} else {
			latestSignIn[r.SiteID] = r
		}
		if r.SiteID == 7 && r.Action == ActionSignIn {
			cp := r
			dualSignIn = &cp
		}
		if r.SiteID == 7 && r.Action == ActionLogin {
			cp := r
			dualLogin = &cp
		}
	}
	if dualSignIn == nil || dualLogin == nil {
		t.Fatalf("双勾站点必须同时记录签到与模拟登录两条结果: signIn=%v login=%v", dualSignIn, dualLogin)
	}
	if dualSignIn.Status != StatusFailed || dualLogin.Status != StatusLoggedIn {
		t.Fatalf("双勾站点结果不应互相吞错: signIn=%+v login=%+v", dualSignIn, dualLogin)
	}

	// 验证仅运行模拟登录模式（RunModeLogin）仅针对已勾模拟登录的站点 5 和 7
	fetcher.resetCalls()
	loginOnlySum, err := engine.RunBatch(context.Background(), cfg, map[int64]SiteSignResult{}, map[int64]SiteSignResult{}, "manual", RunModeLogin, false)
	if err != nil {
		t.Fatalf("RunBatch(login) 失败: %v", err)
	}
	if loginOnlySum.TotalSites != 2 || loginOnlySum.LoggedInCount != 2 {
		t.Fatalf("仅模拟登录批量应执行 2 站并全部成功: %+v", loginOnlySum)
	}
	for _, r := range loginOnlySum.Results {
		if r.Action != ActionLogin {
			t.Fatalf("RunModeLogin 结果动作必须为 login: %+v", r)
		}
	}

	// 验证仅运行签到模式（RunModeSignIn）不会因今日已模拟登录过而误跳过签到，且不包含仅模拟登录站 5
	signOnlySum, err := engine.RunBatch(context.Background(), cfg, map[int64]SiteSignResult{}, latestLogin, "manual", RunModeSignIn, false)
	if err != nil {
		t.Fatalf("RunBatch(signin) 失败: %v", err)
	}
	if signOnlySum.TotalSites != 6 {
		t.Fatalf("RunModeSignIn 应覆盖 6 个已启用签到站点（排除仅模拟登录站 5），实际=%d", signOnlySum.TotalSites)
	}
	for _, r := range signOnlySum.Results {
		if r.SiteID == 5 {
			t.Fatalf("仅模拟登录站 5 不应进入 RunModeSignIn")
		}
		if r.Status == StatusSkipped {
			t.Fatalf("今日仅模拟登录成功不应导致签到被跳过: %+v", r)
		}
	}

	// 非强制二次 auto 执行：今日已成功的 4 项签到 + 2 项模拟登录 = 6 项跳过，仅重试 1 个 Cookie 失效 + 1 个签到失败
	summary2, err := engine.RunBatch(context.Background(), cfg, latestSignIn, latestLogin, "manual", RunModeAuto, false)
	if err != nil {
		t.Fatalf("二次 RunBatch(auto) 失败: %v", err)
	}
	if summary2.SkippedCount != 6 || summary2.ExpiredCount != 1 || summary2.FailedCount != 1 {
		t.Fatalf("非强制二次执行跳过计数不符合预期: %+v", summary2)
	}

	// 校验汇总通知文案区分 [签到] 与 [模拟登录]
	title, body := buildNotifyText(summary)
	if !strings.Contains(title, "异常 2") || !strings.Contains(body, "[签到]") || !strings.Contains(body, "[模拟登录]") {
		t.Fatalf("通知汇总文案不符合预期: title=%q body=%q", title, body)
	}
}

func TestPluginActionsSingleModeHistoryAndRace(t *testing.T) {
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{
			{ID: 10, Name: "SiteA", Domain: "sitea.example.com", Enabled: true},
			{ID: 20, Name: "SiteB", Domain: "siteb.example.com", Enabled: true},
		},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			10: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				switch req.URL {
				case "/attendance.php":
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://sitea.example.com/attendance.php",
						Body:       `签到成功，连续签到 3 天`,
					}, nil
				case "/":
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://sitea.example.com/",
						Body:       `<a href="logout.php">退出</a> 魔力值`,
					}, nil
				default:
					return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
				}
			},
			20: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/" {
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://siteb.example.com/",
						Body:       `<html><body><a href="usercp.php">控制面板</a></body></html>`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
		},
	}

	p := newAutoSignInPlugin()
	eng := newSignEngine(fetcher)
	eng.nowFn = func() time.Time { return time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC) }
	eng.sleepFn = func(context.Context, time.Duration) error { return nil }
	p.engine = eng

	// 1. 验证旧版 KV 状态无损恢复
	p.mu.Lock()
	p.restoreLegacyLatestLocked(map[string]SiteSignResult{
		"10": {SiteID: 10, SiteName: "SiteA", Status: StatusSigned, SignedDate: "2026-12-18"},
		"20": {SiteID: 20, SiteName: "SiteB", Status: StatusVisited, SignedDate: "2026-12-18"},
	})
	p.mu.Unlock()
	if p.latestSignIn[10].Action != ActionSignIn || p.latestLogin[20].Action != ActionLogin {
		t.Fatalf("旧版 latest_results 恢复动作归类错误: signIn=%+v login=%+v", p.latestSignIn[10], p.latestLogin[20])
	}

	type actionEnvelope struct {
		Success bool            `json:"success"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	decodeResp := func(t *testing.T, resp *pluginsdk.ActionResponse) actionEnvelope {
		t.Helper()
		var env actionEnvelope
		if err := json.Unmarshal(resp.Body, &env); err != nil {
			t.Fatalf("解析响应 JSON 失败: %v body=%s", err, string(resp.Body))
		}
		return env
	}

	// 2. 通过 POST /config 保存每站独立策略：SiteA 双勾，SiteB 仅模拟登录
	cfgBody, _ := json.Marshal(AutoSignInConfig{
		Enabled:         true,
		Cron:            "0 8 * * *",
		SkipSignedToday: true,
		SiteMode:        SiteModeAll,
		SitePolicies: map[string]SitePolicy{
			"10": {SignIn: true, Login: true},
			"20": {SignIn: false, Login: true},
		},
		DelayMinSec: 0,
		DelayMaxSec: 0,
		RetryCount:  0,
		Concurrency: 2,
		TimeoutSec:  10,
		CleanDays:   30,
	})
	saveEnv := decodeResp(t, p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Action: "/config",
		Method: "POST",
		Body:   cfgBody,
	}))
	if !saveEnv.Success {
		t.Fatalf("保存配置失败: %s", saveEnv.Message)
	}

	// 3. 单站手动执行 mode=login（SiteB，绝不请求签到接口）
	fetcher.resetCalls()
	loginEnv := decodeResp(t, p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Action: "/site/sign",
		Method: "POST",
		Body:   []byte(`{"site_id":20,"mode":"login"}`),
	}))
	if !loginEnv.Success {
		t.Fatalf("单站模拟登录失败: %s", loginEnv.Message)
	}
	for _, c := range fetcher.callsForSite(20) {
		if strings.Contains(c.URL, "attendance") || strings.Contains(c.URL, "sign") {
			t.Fatalf("单站 mode=login 不应请求签到路径: %+v", c)
		}
	}

	// 4. 单站手动执行 mode=signin（SiteB 无签到接口 -> 返回明确失败且提示可改用模拟登录）
	signUnsupEnv := decodeResp(t, p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Action: "/site/sign",
		Method: "POST",
		Body:   []byte(`{"site_id":20,"mode":"signin"}`),
	}))
	if !signUnsupEnv.Success {
		t.Fatalf("动作调用应正常返回结果对象: %s", signUnsupEnv.Message)
	}
	var unsupRes SingleSiteRunResult
	if err := json.Unmarshal(signUnsupEnv.Data, &unsupRes); err != nil {
		t.Fatalf("解析单站签到响应失败: %v", err)
	}
	if unsupRes.Status != StatusFailed || unsupRes.Action != ActionSignIn {
		t.Fatalf("无签到接口站点手动 signin 应返回 failed 且 action=signin: %+v", unsupRes)
	}

	// 5. 单站手动执行 mode=auto（SiteA 双勾 -> 返回两条结果并写入历史）
	autoEnv := decodeResp(t, p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Action: "/site/sign",
		Method: "POST",
		Body:   []byte(`{"site_id":10,"mode":"auto"}`),
	}))
	if !autoEnv.Success {
		t.Fatalf("单站 mode=auto 失败: %s", autoEnv.Message)
	}
	var autoRes SingleSiteRunResult
	if err := json.Unmarshal(autoEnv.Data, &autoRes); err != nil {
		t.Fatalf("解析单站 auto 响应失败: %v", err)
	}
	if len(autoRes.Results) != 2 {
		t.Fatalf("双勾站点 mode=auto 应返回 2 条子结果: %+v", autoRes)
	}

	// 6. 检查 /overview 概览返回分动作最新记录与 KPI
	ovEnv := decodeResp(t, p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Action: "/overview",
		Method: "GET",
	}))
	if !ovEnv.Success {
		t.Fatalf("/overview 失败: %s", ovEnv.Message)
	}
	var ov struct {
		History []SignRunSummary `json:"history"`
		KPI     struct {
			SignInEnabled int `json:"signin_enabled_sites"`
			LoginEnabled  int `json:"login_enabled_sites"`
		} `json:"kpi"`
	}
	if err := json.Unmarshal(ovEnv.Data, &ov); err != nil {
		t.Fatalf("反序列化 overview 失败: %v", err)
	}
	if ov.KPI.SignInEnabled != 1 || ov.KPI.LoginEnabled != 2 {
		t.Fatalf("overview KPI 统计不符合预期: %+v", ov.KPI)
	}
	if len(ov.History) < 3 || ov.History[0].Mode != RunModeAuto || len(ov.History[0].Results) != 2 {
		t.Fatalf("历史记录动作与模式落盘不符合预期: %+v", ov.History)
	}

	// 7. 并发竞态验证（/overview + /site/sign + /run 并发）
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			switch idx % 3 {
			case 0:
				_ = p.HandleAction(context.Background(), &pluginsdk.ActionRequest{Action: "/overview", Method: "GET"})
			case 1:
				_ = p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
					Action: "/site/sign",
					Method: "POST",
					Body:   []byte(`{"site_id":10,"mode":"login"}`),
				})
			default:
				_ = p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
					Action: "/run",
					Method: "POST",
					Body:   []byte(`{"mode":"login","force":true}`),
				})
			}
		}(i)
	}
	wg.Wait()

	// 8. 验证清空历史同步清理分动作状态
	clearEnv := decodeResp(t, p.HandleAction(context.Background(), &pluginsdk.ActionRequest{Action: "/history/clear", Method: "POST"}))
	if !clearEnv.Success {
		t.Fatalf("清空历史失败: %s", clearEnv.Message)
	}
	p.mu.RLock()
	empty := len(p.history) == 0 && len(p.latestSignIn) == 0 && len(p.latestLogin) == 0 && len(p.latest) == 0
	p.mu.RUnlock()
	if !empty {
		t.Fatalf("清空历史后内存快照未清空")
	}
}

func TestV120TwoStepFormAndQuizGuard(t *testing.T) {
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{
			{ID: 101, Name: "TestSiteFormOK", Domain: "form-ok.example.com", Enabled: true},
			{ID: 102, Name: "TestSiteFormAlready", Domain: "form-already.example.com", Enabled: true},
			{ID: 103, Name: "TestSiteQuizGuard", Domain: "quiz-guard.example.com", Enabled: true},
		},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			101: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				switch req.URL {
				case "/showup.php":
					if req.Method == http.MethodGet {
						return &pluginsdk.SiteFetchResponse{
							StatusCode: 200,
							FinalURL:   "https://form-ok.example.com/showup.php",
							Body: `<html><body>
								<form action="/torrents.php" method="get"><input name="search" value=""/></form>
								<form action="showup.php?action=show" method="post">
									<input type="hidden" name="req" value="abc_123"/>
									<input type="hidden" name="hash" value="h_999&amp;x"/>
									<input type="radio" name="mood" value="happy"/>
									<input type="radio" name="mood" value="calm" checked/>
									<input type="text" name="message" value=""/>
									<input type="submit" name="submit" value="立即签到"/>
								</form>
							</body></html>`,
						}, nil
					}
				case "/showup.php?action=show":
					if req.Method == http.MethodPost &&
						strings.Contains(req.Body, "req=abc_123") &&
						strings.Contains(req.Body, "hash=h_999%26x") &&
						strings.Contains(req.Body, "mood=calm") &&
						strings.Contains(req.Body, "submit=") &&
						strings.HasSuffix(req.Headers["Referer"], "/showup.php") {
						return &pluginsdk.SiteFetchResponse{
							StatusCode: 200,
							FinalURL:   "https://form-ok.example.com/showup.php?action=show",
							Body:       `<html><body>签到成功！已连续签到 15 天，本次签到获得 88 点魔力值。</body></html>`,
						}, nil
					}
					return &pluginsdk.SiteFetchResponse{StatusCode: 400, Body: "bad form: " + req.Body}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
			102: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/showup.php" && req.Method == http.MethodGet {
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://form-already.example.com/showup.php",
						Body:       `<html><body>您今天已经打过卡了，连续签到 9 天。</body></html>`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
			103: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/showup.php" && req.Method == http.MethodGet {
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://quiz-guard.example.com/showup.php",
						Body: `<html><body>
							<form action="/showup.php?action=submit" method="post">
								<p>请回答以下问题（答错扣除 500 魔力值）：</p>
								<input type="hidden" name="req" value="quiz_1"/>
								<input type="radio" name="choice" value="A"/> A
								<input type="radio" name="choice" value="B"/> B
								<button type="submit">签到提交</button>
							</form>
						</body></html>`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
		},
	}

	engine := newSignEngine(fetcher)
	engine.nowFn = func() time.Time { return time.Date(2026, 12, 19, 8, 30, 0, 0, time.UTC) }
	engine.sleepFn = func(context.Context, time.Duration) error { return nil }
	cfg := defaultConfig()
	cfg.RetryCount = 2 // 验证 quiz_blocked 绝不重试

	resOK := engine.SignOne(context.Background(), fetcher.sites[0], cfg)
	if resOK.Status != StatusSigned || resOK.StreakDays != 15 || !strings.Contains(resOK.BonusText, "88") {
		t.Fatalf("两步式表单签到结果不符合预期: %+v", resOK)
	}

	resAlready := engine.SignOne(context.Background(), fetcher.sites[1], cfg)
	if resAlready.Status != StatusAlready || resAlready.StreakDays != 9 {
		t.Fatalf("两步式表单今日已签判定不符合预期: %+v", resAlready)
	}
	for _, c := range fetcher.callsForSite(102) {
		if c.Method == http.MethodPost {
			t.Fatalf("今日已签不应发起 POST 提交: %+v", c)
		}
	}

	fetcher.resetCalls()
	resQuiz := engine.SignOne(context.Background(), fetcher.sites[2], cfg)
	if resQuiz.Status != StatusFailed || resQuiz.Strategy != "signin:quiz_blocked" {
		t.Fatalf("高风险扣分测验表单必须被护栏拦截: %+v", resQuiz)
	}
	showupGets := 0
	for _, c := range fetcher.callsForSite(103) {
		if c.Method == http.MethodPost {
			t.Fatalf("高风险测验表单严禁自动 POST 提交: %+v", c)
		}
		if c.URL == "/showup.php" {
			showupGets++
		}
	}
	if showupGets != 1 {
		t.Fatalf("高风险测验拦截后不应触发重试，实际请求 /showup.php 次数=%d", showupGets)
	}
}

func TestV120CaptchaDetectionNoRetryAndAlreadyGuard(t *testing.T) {
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{
			{ID: 201, Name: "TestSiteImageHash", Domain: "captcha-img.example.com", Enabled: true},
			{ID: 202, Name: "TestSiteTurnstile", Domain: "captcha-turnstile.example.com", Enabled: true},
			{ID: 203, Name: "TestSiteAlreadyNoFalsePos", Domain: "captcha-already.example.com", Enabled: true},
		},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			201: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				switch req.URL {
				case "/":
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://captcha-img.example.com/",
						Body:       `<html><body><a href="/plugin_sign-in.php">每日签到</a><a href="logout.php">退出</a></body></html>`,
					}, nil
				case "/plugin_sign-in.php":
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://captcha-img.example.com/plugin_sign-in.php",
						Body: `<html><body>
							<form action="/plugin_sign-in.php?cmd=signin" method="post">
								<input type="hidden" name="imagehash" value="hash_demo_1"/>
								<img src="/image.php?action=regimage&amp;imagehash=hash_demo_1" alt="验证码"/>
								<input type="text" name="imagestring" placeholder="请输入验证码"/>
								<input type="submit" value="签到"/>
							</form>
						</body></html>`,
					}, nil
				default:
					return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
				}
			},
			202: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/attendance.php" {
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://captcha-turnstile.example.com/attendance.php",
						Body: `<html><body>
							<script src="https://challenges.cloudflare.com/turnstile/v0/api.js"></script>
							<form action="/attendance.php" method="post">
								<div class="cf-turnstile" data-sitekey="demo"></div>
								<button type="submit">签到</button>
							</form>
						</body></html>`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
			203: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/attendance.php" {
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://captcha-already.example.com/attendance.php",
						Body:       `<html><body><p>今日已签到，连续签到 21 天！下次签到如出现验证码请手动输入。</p></body></html>`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
		},
	}

	engine := newSignEngine(fetcher)
	engine.nowFn = func() time.Time { return time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC) }
	engine.sleepFn = func(context.Context, time.Duration) error { return nil }
	cfg := defaultConfig()
	cfg.RetryCount = 2 // 确认命中 captcha_required 严禁重试

	resImg := engine.SignOne(context.Background(), fetcher.sites[0], cfg)
	if resImg.Status != StatusCaptchaRequired {
		t.Fatalf("含 imagehash 验证码页必须返回 captcha_required，实际=%+v", resImg)
	}
	if !strings.Contains(resImg.Message, "模拟登录") {
		t.Fatalf("验证码提示文案应引导改用模拟登录，实际=%q", resImg.Message)
	}
	pluginSignCalls := 0
	for _, c := range fetcher.callsForSite(201) {
		if c.Method == http.MethodPost {
			t.Fatalf("检测到图形验证码后严禁 POST 提交: %+v", c)
		}
		if strings.Contains(c.URL, "image.php") {
			t.Fatalf("严禁下载验证码图片: %+v", c)
		}
		if c.URL == "/plugin_sign-in.php" {
			pluginSignCalls++
		}
	}
	if pluginSignCalls != 1 {
		t.Fatalf("captcha_required 绝不应重试，实际访问次数=%d", pluginSignCalls)
	}

	// 验证同类站点切换「模拟登录」访问首页保活可正常成功
	loginRes := engine.LoginOne(context.Background(), fetcher.sites[0], cfg)
	if loginRes.Status != StatusLoggedIn {
		t.Fatalf("验证码站改用模拟登录保活应成功: %+v", loginRes)
	}

	resTurnstile := engine.SignOne(context.Background(), fetcher.sites[1], cfg)
	if resTurnstile.Status != StatusCaptchaRequired {
		t.Fatalf("Turnstile 验证页必须返回 captcha_required，实际=%+v", resTurnstile)
	}

	resAlready := engine.SignOne(context.Background(), fetcher.sites[2], cfg)
	if resAlready.Status != StatusAlready || resAlready.StreakDays != 21 {
		t.Fatalf("已签页面含验证码说明文字不应误报 captcha_required: %+v", resAlready)
	}
}

func TestV120HomeDiscoveryCSRFJSONAndCustomFormRule(t *testing.T) {
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{
			{ID: 301, Name: "TestSiteDiscoverCSRF", Domain: "discover.example.com", Enabled: true},
			{ID: 302, Name: "TestSiteJSONOK", Domain: "json-ok.example.com", Enabled: true},
			{ID: 303, Name: "TestSiteJSONAlready", Domain: "json-already.example.com", Enabled: true},
			{ID: 304, Name: "TestSiteJSONCaptcha", Domain: "json-captcha.example.com", Enabled: true},
			{ID: 305, Name: "TestSiteJSONExpired", Domain: "json-expired.example.com", Enabled: true},
			{ID: 306, Name: "TestSiteCustomForm", Domain: "custom-form.example.com", Enabled: true},
		},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			301: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				switch req.URL {
				case "/":
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://discover.example.com/",
						Body: `<html><head><meta name="csrf-token" content="csrf_meta_xyz"/></head>
							<body><a href="/daily/check_in">每日签到</a><a href="/logout">退出</a></body></html>`,
					}, nil
				case "/daily/check_in":
					if req.Method == http.MethodGet {
						return &pluginsdk.SiteFetchResponse{
							StatusCode: 200,
							FinalURL:   "https://discover.example.com/daily/check_in",
							Body: `<html><body><form action="/daily/check_in" method="post">
								<input type="hidden" name="_token" value="tok_1"/>
								<button type="submit">签到</button>
							</form></body></html>`,
						}, nil
					}
					if req.Method == http.MethodPost && req.Headers["X-CSRF-TOKEN"] == "csrf_meta_xyz" && strings.Contains(req.Body, "_token=tok_1") {
						return &pluginsdk.SiteFetchResponse{
							StatusCode:  200,
							FinalURL:    "https://discover.example.com/daily/check_in",
							ContentType: "application/json",
							Body:        `{"success":true,"message":"签到成功","data":{"streak":7,"bonus":25}}`,
						}, nil
					}
					return &pluginsdk.SiteFetchResponse{StatusCode: 403, Body: "missing csrf"}, nil
				default:
					return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
				}
			},
			302: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/signin" {
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  200,
						FinalURL:    "https://json-ok.example.com/signin",
						ContentType: "application/json",
						Body:        `{"code":0,"msg":"checkin ok","data":{"days":12,"points":40}}`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
			303: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/signin" {
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  200,
						FinalURL:    "https://json-already.example.com/signin",
						ContentType: "application/json",
						Body:        `{"code":1,"message":"You have already signed in today","data":{"streak_days":6}}`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
			304: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/signin" {
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  200,
						FinalURL:    "https://json-captcha.example.com/signin",
						ContentType: "application/json",
						Body:        `{"success":false,"message":"captcha required"}`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
			305: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/signin" {
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  200,
						FinalURL:    "https://json-expired.example.com/signin",
						ContentType: "application/json",
						Body:        `{"code":401,"error":"unauthenticated"}`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
			},
			306: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				switch req.URL {
				case "/portal/bonus-checkin":
					if req.Headers["X-Requested-With"] != "XMLHttpRequest" {
						return &pluginsdk.SiteFetchResponse{StatusCode: 400, Body: "missing custom header"}, nil
					}
					if _, leaked := req.Headers["Cookie"]; leaked {
						return &pluginsdk.SiteFetchResponse{StatusCode: 500, Body: "protected header must be filtered"}, nil
					}
					return &pluginsdk.SiteFetchResponse{
						StatusCode: 200,
						FinalURL:   "https://custom-form.example.com/portal/bonus-checkin",
						Body: `<html><body><form action="/portal/do-checkin" method="post">
							<input type="hidden" name="formhash" value="fh_777"/>
							<input type="submit" name="btn" value="打卡"/>
						</form></body></html>`,
					}, nil
				case "/portal/do-checkin":
					if req.Method == http.MethodPost && strings.Contains(req.Body, "formhash=fh_777") && req.Headers["X-Requested-With"] == "XMLHttpRequest" {
						return &pluginsdk.SiteFetchResponse{
							StatusCode: 200,
							FinalURL:   "https://custom-form.example.com/portal/do-checkin",
							Body:       `<html><body>打卡成功！连续签到 3 天</body></html>`,
						}, nil
					}
					return &pluginsdk.SiteFetchResponse{StatusCode: 400}, nil
				default:
					return &pluginsdk.SiteFetchResponse{StatusCode: 404}, nil
				}
			},
		},
	}

	rawCfg := defaultConfig()
	rawCfg.RetryCount = 0
	rawCfg.CustomRules = []CustomSiteRule{
		{
			SiteID:   306,
			Method:   "POST",
			Path:     "/portal/bonus-checkin",
			StepMode: StepModeForm,
			Headers: map[string]string{
				"X-Requested-With": "XMLHttpRequest",
				"Cookie":           "evil=1",
				"User-Agent":       "SpoofUA",
				"Host":             "evil.example.com",
			},
		},
	}
	cfg, err := normalizeAndValidateConfig(rawCfg)
	if err != nil {
		t.Fatalf("规范化含 step_mode/headers 的配置失败: %v", err)
	}
	if len(cfg.CustomRules[0].Headers) != 1 || cfg.CustomRules[0].Headers["X-Requested-With"] != "XMLHttpRequest" {
		t.Fatalf("受保护请求头未正确过滤: %+v", cfg.CustomRules[0].Headers)
	}

	engine := newSignEngine(fetcher)
	engine.nowFn = func() time.Time { return time.Date(2026, 12, 19, 9, 30, 0, 0, time.UTC) }
	engine.sleepFn = func(context.Context, time.Duration) error { return nil }

	r301 := engine.SignOne(context.Background(), fetcher.sites[0], cfg)
	if r301.Status != StatusSigned || r301.StreakDays != 7 || !strings.Contains(r301.BonusText, "25") {
		t.Fatalf("首页发现 + CSRF + JSON 返回解析失败: %+v", r301)
	}

	r302 := engine.SignOne(context.Background(), fetcher.sites[1], cfg)
	if r302.Status != StatusSigned || r302.StreakDays != 12 || !strings.Contains(r302.BonusText, "40") {
		t.Fatalf("JSON 签到成功解析失败: %+v", r302)
	}

	r303 := engine.SignOne(context.Background(), fetcher.sites[2], cfg)
	if r303.Status != StatusAlready || r303.StreakDays != 6 {
		t.Fatalf("JSON 今日已签解析失败: %+v", r303)
	}

	r304 := engine.SignOne(context.Background(), fetcher.sites[3], cfg)
	if r304.Status != StatusCaptchaRequired {
		t.Fatalf("JSON 验证码拦截解析失败: %+v", r304)
	}

	r305 := engine.SignOne(context.Background(), fetcher.sites[4], cfg)
	if r305.Status != StatusCookieExpired {
		t.Fatalf("JSON 登录过期解析失败: %+v", r305)
	}

	r306 := engine.SignOne(context.Background(), fetcher.sites[5], cfg)
	if r306.Status != StatusSigned || r306.StreakDays != 3 {
		t.Fatalf("自定义规则 form 两步提交 + 自定义非敏感 Header 失败: %+v", r306)
	}

	// 验证批量汇总统计 CaptchaCount 与通知分组
	sum, err := engine.RunBatch(context.Background(), cfg, map[int64]SiteSignResult{}, map[int64]SiteSignResult{}, "manual", RunModeSignIn, true)
	if err != nil {
		t.Fatalf("RunBatch 失败: %v", err)
	}
	if sum.CaptchaCount != 1 || sum.SignedCount != 3 || sum.AlreadyCount != 1 || sum.ExpiredCount != 1 {
		t.Fatalf("批量汇总计数不符合预期: %+v", sum)
	}
	_, notifyBody := buildNotifyText(sum)
	if !strings.Contains(notifyBody, "需验证码 1") || !strings.Contains(notifyBody, "[需验证码]") {
		t.Fatalf("汇总通知未包含需验证码统计与分组: %q", notifyBody)
	}
}

func TestVisibleHTMLSanitizationMultilingualAndGBKDecode(t *testing.T) {
	// 1. 隐藏模板 / display:none / 注释中的成功文案严禁造成假阳性签到成功
	hiddenSuccessHTML := `<html><head><title>签到成功</title></head><body>
		<!-- 今日已签到 -->
		<template><div>签到成功，连续签到 99 天</div></template>
		<div style="display:none">本次签到获得 50 魔力值</div>
		<div aria-hidden="true">打卡成功</div>
		<p>欢迎访问站点，暂未执行签到</p>
	</body></html>`
	resHidden := classifySignResponse(SiteSignResult{SiteID: 401, SiteName: "HiddenMock", Domain: "hidden.example.com"}, "probe:/attendance.php", &pluginsdk.SiteFetchResponse{
		StatusCode: http.StatusOK,
		Body:       hiddenSuccessHTML,
	}, nil)
	if resHidden.Status != StatusFailed {
		t.Fatalf("隐藏模板/注释中的成功文案不应被误判为成功: %+v", resHidden)
	}

	// 2. 显式否定提示拦截：避免“签到失败，未获得签到奖励”误命中“签到奖励”
	negHTML := `<html><body><div class="alert">签到失败，今日未获得签到奖励</div></body></html>`
	resNeg := classifySignResponse(SiteSignResult{SiteID: 402, SiteName: "NegMock", Domain: "neg.example.com"}, "probe:/attendance.php", &pluginsdk.SiteFetchResponse{
		StatusCode: http.StatusOK,
		Body:       negHTML,
	}, nil)
	if resNeg.Status != StatusFailed {
		t.Fatalf("显式否定提示必须判为失败而非误判成功: %+v", resNeg)
	}

	// 3. 英文 NexusPHP 首次签到与已签区分 + 连续天数/魔力提取
	enFirst := classifySignResponse(SiteSignResult{SiteID: 403, SiteName: "EnFirst", Domain: "en1.example.com"}, "probe:/attendance.php", &pluginsdk.SiteFetchResponse{
		StatusCode: http.StatusOK,
		Body:       `<html><body><p>You have already attended 12 days, Continuous 5 days, this time you will get 50 bonus.</p></body></html>`,
	}, nil)
	if enFirst.Status != StatusSigned || enFirst.StreakDays != 5 || !strings.Contains(enFirst.BonusText, "50") {
		t.Fatalf("英文首次签到及奖励提取失败: %+v", enFirst)
	}

	enAlready := classifySignResponse(SiteSignResult{SiteID: 404, SiteName: "EnAlready", Domain: "en2.example.com"}, "probe:/attendance.php", &pluginsdk.SiteFetchResponse{
		StatusCode: http.StatusOK,
		Body:       `<html><body><p>You have already attend, no refresh please.</p></body></html>`,
	}, nil)
	if enAlready.Status != StatusAlready {
		t.Fatalf("英文今日已签识别失败: %+v", enAlready)
	}

	// 4. 繁体中文签到成功与连续天数/魔力提取
	tcSigned := classifySignResponse(SiteSignResult{SiteID: 405, SiteName: "TcMock", Domain: "tc.example.com"}, "probe:/attendance.php", &pluginsdk.SiteFetchResponse{
		StatusCode: http.StatusOK,
		Body:       `<html><body><div>簽到成功！連續簽到 18 天，本次簽到獲得 30 點魔力值</div></body></html>`,
	}, nil)
	if tcSigned.Status != StatusSigned || tcSigned.StreakDays != 18 || !strings.Contains(tcSigned.BonusText, "30") {
		t.Fatalf("繁体签到及奖励提取失败: %+v", tcSigned)
	}

	// 5. GBK 编码响应自动转码解码
	gbkRaw, err := io.ReadAll(transform.NewReader(
		bytes.NewReader([]byte(`<html><head><meta charset="gbk"></head><body><div>签到成功，连续签到 9 天，获得 20 魔力值</div></body></html>`)),
		simplifiedchinese.GBK.NewEncoder(),
	))
	if err != nil {
		t.Fatalf("构造 GBK 样本失败: %v", err)
	}
	resGBK := classifySignResponse(SiteSignResult{SiteID: 406, SiteName: "GBKMock", Domain: "gbk.example.com"}, "probe:/attendance.php", &pluginsdk.SiteFetchResponse{
		StatusCode:  http.StatusOK,
		ContentType: "text/html; charset=gbk",
		Body:        string(gbkRaw),
	}, nil)
	if resGBK.Status != StatusSigned || resGBK.StreakDays != 9 || !strings.Contains(resGBK.BonusText, "20") {
		t.Fatalf("GBK 编码响应自动解码并识别失败: %+v", resGBK)
	}

	// 6. 模拟登录可见退出控件识别 & 隐藏密码框防误判
	loginWithHiddenPwd, _ := classifyLoginResponse(SiteSignResult{SiteID: 407, SiteName: "SpaMock", Domain: "spa.example.com"}, "login:/", &pluginsdk.SiteFetchResponse{
		StatusCode: http.StatusOK,
		Body: `<html><body>
			<nav><button type="button" onclick="doSignout()">退出登錄</button></nav>
			<template><form><input type="password" name="pwd"/></form></template>
		</body></html>`,
	})
	if loginWithHiddenPwd.Status != StatusLoggedIn {
		t.Fatalf("含可见退出按钮且密码框在隐藏 template 内应判为已登录: %+v", loginWithHiddenPwd)
	}
}
