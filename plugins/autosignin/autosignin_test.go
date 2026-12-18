package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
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

func TestAutoSignInConfigValidation(t *testing.T) {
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
		RetryCount:    9,
		Concurrency:   10,
		TimeoutSec:    99,
	})
	if err != nil {
		t.Fatalf("合法配置校验失败: %v", err)
	}
	if len(cfg.SelectedSites) != 2 || cfg.RetryCount != 3 || cfg.Concurrency != 4 || cfg.TimeoutSec != 30 {
		t.Fatalf("边界裁剪不符合预期: %+v", cfg)
	}
}

func TestSignEngineMultiProtocolAndFilters(t *testing.T) {
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{
			{ID: 1, Name: "TestNexus", Domain: "nexus.example.com", Enabled: true},
			{ID: 2, Name: "TestAlready", Domain: "already.example.com", Enabled: true},
			{ID: 3, Name: "TestExpired", Domain: "expired.example.com", Enabled: true},
			{ID: 4, Name: "TestTTG", Domain: "ttg.example.com", Enabled: true},
			{ID: 5, Name: "TestVisitOnly", Domain: "visit.example.com", Enabled: true},
			{ID: 6, Name: "TestCustomPost", Domain: "custom.example.com", Enabled: true},
			{ID: 7, Name: "TestPublic", Domain: "public.example.com", Enabled: true, Public: true},
			{ID: 8, Name: "TestDisabled", Domain: "disabled.example.com", Enabled: false},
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
						FinalURL:   "https://visit.example.com/",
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
		},
	}

	engine := newSignEngine(fetcher)
	engine.nowFn = func() time.Time { return time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC) }
	engine.sleepFn = func(context.Context, time.Duration) error { return nil }

	cfg := defaultConfig()
	cfg.DelayMinSec = 0
	cfg.DelayMaxSec = 0
	cfg.RetryCount = 0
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

	summary, err := engine.RunBatch(context.Background(), cfg, map[int64]SiteSignResult{}, "manual", false)
	if err != nil {
		t.Fatalf("RunBatch 失败: %v", err)
	}
	if summary.TotalSites != 6 {
		t.Fatalf("应过滤掉公开站与禁用站仅保留 6 站，实际=%d", summary.TotalSites)
	}
	if summary.SignedCount != 3 || summary.AlreadyCount != 1 || summary.VisitedCount != 1 || summary.ExpiredCount != 1 {
		t.Fatalf("签到汇总统计不符合预期: %+v", summary)
	}

	byID := make(map[int64]SiteSignResult)
	for _, r := range summary.Results {
		byID[r.SiteID] = r
	}
	if byID[1].Status != StatusSigned || byID[1].StreakDays != 12 || !strings.Contains(byID[1].BonusText, "50.5") {
		t.Fatalf("NexusPHP 首次签到提取异常: %+v", byID[1])
	}
	if byID[2].Status != StatusAlready || byID[2].StreakDays != 8 {
		t.Fatalf("已签到识别异常: %+v", byID[2])
	}
	if byID[3].Status != StatusCookieExpired {
		t.Fatalf("登录页重定向未识别为 cookie_expired: %+v", byID[3])
	}
	if byID[4].Status != StatusSigned || byID[4].Strategy != "ttg:/signed.php" || byID[4].StreakDays != 5 {
		t.Fatalf("TTG 自动提取表单并 POST 签到异常: %+v", byID[4])
	}
	if byID[5].Status != StatusVisited {
		t.Fatalf("无独立签到入口站点未回退首页保活: %+v", byID[5])
	}
	if byID[6].Status != StatusSigned || byID[6].Strategy != "custom:/api/v1/checkin" {
		t.Fatalf("自定义 POST 签到规则异常: %+v", byID[6])
	}

	// 二次非强制执行应跳过今日已完成签到的 5 站，仅重试 Cookie 失效站
	summary2, err := engine.RunBatch(context.Background(), cfg, byID, "manual", false)
	if err != nil {
		t.Fatalf("二次 RunBatch 失败: %v", err)
	}
	if summary2.SkippedCount != 5 || summary2.ExpiredCount != 1 {
		t.Fatalf("非强制二次签到应跳过今日已签 5 站，实际: %+v", summary2)
	}

	// 校验汇总通知文案包含异常与成功信息
	title, body := buildNotifyText(summary)
	if !strings.Contains(title, "异常 1") || !strings.Contains(body, "TestExpired") || !strings.Contains(body, "TestNexus") {
		t.Fatalf("通知汇总文案不符合预期: title=%q body=%q", title, body)
	}
}
