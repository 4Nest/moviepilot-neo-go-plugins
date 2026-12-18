package main

import (
	"context"
	"fmt"
	"html"
	"math/rand"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	StatusSigned        = "signed"         // 首次签到成功
	StatusAlready       = "already"        // 今日已签到
	StatusVisited       = "visited"        // 无独立签到接口，首页访问保活成功
	StatusCookieExpired = "cookie_expired" // Cookie 失效或跳回登录页
	StatusCloudflare    = "cloudflare"     // 命中 Cloudflare 人机质询
	StatusFailed        = "failed"         // 网络/服务端错误或无法识别
	StatusSkipped       = "skipped"        // 已排除或今日已签跳过
)

// SiteSignResult 记录单个站点一次签到的结果快照。
type SiteSignResult struct {
	SiteID     int64  `json:"site_id"`
	SiteName   string `json:"site_name"`
	Domain     string `json:"domain"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	Strategy   string `json:"strategy,omitempty"`
	BonusText  string `json:"bonus_text,omitempty"`
	StreakDays int    `json:"streak_days,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	SignedDate string `json:"signed_date"` // YYYY-MM-DD（本地时区）
	UpdatedAt  string `json:"updated_at"`  // RFC3339
}

// SignRunSummary 记录一次批量/单站签到任务的汇总记录。
type SignRunSummary struct {
	RunID         string           `json:"run_id"`
	Trigger       string           `json:"trigger"` // cron | manual | single
	StartedAt     string           `json:"started_at"`
	FinishedAt    string           `json:"finished_at"`
	DurationMs    int64            `json:"duration_ms"`
	TotalSites    int              `json:"total_sites"`
	SignedCount   int              `json:"signed_count"`
	AlreadyCount  int              `json:"already_count"`
	VisitedCount  int              `json:"visited_count"`
	FailedCount   int              `json:"failed_count"`
	ExpiredCount  int              `json:"expired_count"`
	SkippedCount  int              `json:"skipped_count"`
	Results       []SiteSignResult `json:"results"`
}

// SiteFetcher 抽象宿主能力桥，便于单元测试注入。
type SiteFetcher interface {
	ListSites(ctx context.Context) ([]pluginsdk.SiteSummary, error)
	SiteFetch(ctx context.Context, req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error)
	SendMessage(ctx context.Context, req pluginsdk.NotifyMessageRequest) (*pluginsdk.NotifySendResponse, error)
}

var (
	reHTMLScriptStyle = regexp.MustCompile(`(?is)<(script|style|noscript)[^>]*>.*?</(script|style|noscript)>`)
	reHTMLTag         = regexp.MustCompile(`(?s)<[^>]+>`)
	reSpaces          = regexp.MustCompile(`\s+`)

	reStreakDays = regexp.MustCompile(`(?:连续(?:已)?签到|已连续签到|第)\s*(\d+)\s*天`)
	reBonusGain  = regexp.MustCompile(`(?:获得|奖励|赠送|本次签到获得|魔力值\s*\+?)\s*([0-9]+(?:\.[0-9]+)?)\s*(?:点|个)?\s*(?:魔力值|魔力|积分|象草|星火|猫粮|爆米花|上传量|bonus|karma)`)
	reTTGTs      = regexp.MustCompile(`signed_timestamp\s*[:=]\s*["']?(\d+)["']?`)
	reTTGToken   = regexp.MustCompile(`signed_token\s*[:=]\s*["']([a-zA-Z0-9_-]+)["']`)

	defaultAlreadyKeywords = []string{
		"今日已签到", "今天已经签到", "您今天已经签到", "已经签到", "已签到",
		"今日已打卡", "已经打卡", "请勿重复签到", "重复签到",
		"already signed", "already checked in", "you have already signed",
	}
	defaultSignedKeywords = []string{
		"签到成功", "打卡成功", "本次签到获得", "签到已得", "这是您的第",
		"连续签到", "已连续签到", "获得魔力", "签到奖励",
		"signed in successfully", "check-in successful", "checkin success",
	}
	defaultLoginKeywords = []string{
		"用户登录", "请先登录", "请登录", "您还没有登录", "未登录",
		"takelogin.php", "name=\"password\"", "type=\"password\"",
		"not logged in", "please log in", "login required",
	}
	defaultLoggedInMarkers = []string{
		"logout.php", "usercp.php", "userdetails.php", "mybonus.php",
		"退出", "登出", "控制面板", "魔力值", "分享率", "做种",
	}
	defaultCFKeywords = []string{
		"just a moment...", "checking your browser", "attention required! | cloudflare",
		"cf-challenge", "cf-browser-verification", "/cdn-cgi/challenge-platform",
	}
)

// SignEngine 负责执行站点筛选、并发限流、多协议签到与结果解析。
type SignEngine struct {
	fetcher SiteFetcher
	nowFn   func() time.Time
	sleepFn func(ctx context.Context, d time.Duration) error
}

func newSignEngine(fetcher SiteFetcher) *SignEngine {
	return &SignEngine{
		fetcher: fetcher,
		nowFn:   time.Now,
		sleepFn: sleepWithContext,
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// filterTargetSites 按启用状态、私站属性与配置筛选模式过滤待签到站点。
func filterTargetSites(sites []pluginsdk.SiteSummary, cfg AutoSignInConfig) []pluginsdk.SiteSummary {
	selected := make(map[int64]struct{}, len(cfg.SelectedSites))
	for _, id := range cfg.SelectedSites {
		selected[id] = struct{}{}
	}
	out := make([]pluginsdk.SiteSummary, 0, len(sites))
	for _, s := range sites {
		if !s.Enabled || s.Public {
			continue
		}
		switch cfg.SiteMode {
		case SiteModeInclude:
			if _, ok := selected[s.ID]; !ok {
				continue
			}
		case SiteModeExclude:
			if _, ok := selected[s.ID]; ok {
				continue
			}
		}
		out = append(out, s)
	}
	return out
}

func findCustomRule(site pluginsdk.SiteSummary, rules []CustomSiteRule) *CustomSiteRule {
	siteDomain := strings.ToLower(strings.TrimSpace(site.Domain))
	for i := range rules {
		if rules[i].SiteID > 0 && rules[i].SiteID == site.ID {
			return &rules[i]
		}
	}
	for i := range rules {
		if rules[i].Domain != "" && siteDomain != "" &&
			(siteDomain == rules[i].Domain || strings.HasSuffix(siteDomain, "."+rules[i].Domain)) {
			return &rules[i]
		}
	}
	return nil
}

// RunBatch 并发执行多站点签到，并自动处理今日已签跳过、失败重试与随机抖动延迟。
func (e *SignEngine) RunBatch(
	ctx context.Context,
	cfg AutoSignInConfig,
	latest map[int64]SiteSignResult,
	trigger string,
	force bool,
) (*SignRunSummary, error) {
	started := e.nowFn()
	today := started.Format("2006-01-02")

	allSites, err := e.fetcher.ListSites(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取宿主站点列表失败: %w", err)
	}
	targets := filterTargetSites(allSites, cfg)

	summary := &SignRunSummary{
		RunID:      fmt.Sprintf("sign-%d", started.UnixNano()),
		Trigger:    trigger,
		StartedAt:  started.Format(time.RFC3339),
		TotalSites: len(targets),
		Results:    make([]SiteSignResult, len(targets)),
	}

	if len(targets) == 0 {
		summary.FinishedAt = e.nowFn().Format(time.RFC3339)
		return summary, nil
	}

	conc := cfg.Concurrency
	if conc <= 0 {
		conc = 1
	}
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	rngMu := sync.Mutex{}
	rng := rand.New(rand.NewSource(started.UnixNano()))

	for idx, site := range targets {
		wg.Add(1)
		go func(i int, s pluginsdk.SiteSummary) {
			defer wg.Done()

			// 非强制模式下，今日已成功签到/已签/已保活的站点直接跳过，避免无意义刷站
			if !force && cfg.SkipSignedToday {
				if prev, ok := latest[s.ID]; ok && prev.SignedDate == today && isSuccessStatus(prev.Status) {
					summary.Results[i] = SiteSignResult{
						SiteID:     s.ID,
						SiteName:   s.Name,
						Domain:     s.Domain,
						Status:     StatusSkipped,
						Message:    "今日已完成签到，自动跳过",
						Strategy:   prev.Strategy,
						BonusText:  prev.BonusText,
						StreakDays: prev.StreakDays,
						SignedDate: today,
						UpdatedAt:  e.nowFn().Format(time.RFC3339),
					}
					return
				}
			}

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				summary.Results[i] = SiteSignResult{
					SiteID:     s.ID,
					SiteName:   s.Name,
					Domain:     s.Domain,
					Status:     StatusFailed,
					Message:    "任务已取消",
					SignedDate: today,
					UpdatedAt:  e.nowFn().Format(time.RFC3339),
				}
				return
			}

			// 错峰抖动延迟（非首个并发槽）
			if i > 0 && cfg.DelayMaxSec > 0 {
				delaySec := cfg.DelayMinSec
				if cfg.DelayMaxSec > cfg.DelayMinSec {
					rngMu.Lock()
					delaySec += rng.Intn(cfg.DelayMaxSec - cfg.DelayMinSec + 1)
					rngMu.Unlock()
				}
				if err := e.sleepFn(ctx, time.Duration(delaySec)*time.Second); err != nil {
					summary.Results[i] = SiteSignResult{
						SiteID:     s.ID,
						SiteName:   s.Name,
						Domain:     s.Domain,
						Status:     StatusFailed,
						Message:    "任务已取消",
						SignedDate: today,
						UpdatedAt:  e.nowFn().Format(time.RFC3339),
					}
					return
				}
			}

			res := e.SignOne(ctx, s, cfg)
			summary.Results[i] = res
		}(idx, site)
	}
	wg.Wait()

	finished := e.nowFn()
	summary.FinishedAt = finished.Format(time.RFC3339)
	summary.DurationMs = finished.Sub(started).Milliseconds()

	for _, r := range summary.Results {
		switch r.Status {
		case StatusSigned:
			summary.SignedCount++
		case StatusAlready:
			summary.AlreadyCount++
		case StatusVisited:
			summary.VisitedCount++
		case StatusCookieExpired:
			summary.ExpiredCount++
		case StatusSkipped:
			summary.SkippedCount++
		default:
			summary.FailedCount++
		}
	}

	sort.SliceStable(summary.Results, func(i, j int) bool {
		return summary.Results[i].SiteID < summary.Results[j].SiteID
	})
	return summary, nil
}

// SignOne 对单个站点执行多协议签到（含失败退避重试）。
func (e *SignEngine) SignOne(ctx context.Context, site pluginsdk.SiteSummary, cfg AutoSignInConfig) SiteSignResult {
	attempts := cfg.RetryCount + 1
	if attempts < 1 {
		attempts = 1
	}
	var last SiteSignResult
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			_ = e.sleepFn(ctx, time.Duration(attempt)*2*time.Second)
		}
		last = e.signOnce(ctx, site, cfg)
		// 成功、已签、保活、Cookie 失效、Cloudflare 质询均无需盲目重试
		if last.Status != StatusFailed {
			return last
		}
	}
	return last
}

func (e *SignEngine) signOnce(ctx context.Context, site pluginsdk.SiteSummary, cfg AutoSignInConfig) SiteSignResult {
	started := e.nowFn()
	today := started.Format("2006-01-02")

	baseRes := SiteSignResult{
		SiteID:     site.ID,
		SiteName:   site.Name,
		Domain:     site.Domain,
		SignedDate: today,
	}
	finish := func(res SiteSignResult) SiteSignResult {
		now := e.nowFn()
		res.DurationMs = now.Sub(started).Milliseconds()
		res.UpdatedAt = now.Format(time.RFC3339)
		return res
	}

	// 1. 优先命中用户自定义站点规则
	if rule := findCustomRule(site, cfg.CustomRules); rule != nil {
		headers := buildSiteHeaders(site, rule.ContentType)
		resp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
			SiteID:         site.ID,
			Method:         rule.Method,
			URL:            rule.Path,
			Headers:        headers,
			Body:           rule.Body,
			TimeoutSeconds: cfg.TimeoutSec,
		})
		if err != nil {
			baseRes.Status = StatusFailed
			baseRes.Strategy = "custom:" + rule.Path
			baseRes.Message = fmt.Sprintf("自定义签到请求失败: %v", err)
			return finish(baseRes)
		}
		return finish(classifySignResponse(baseRes, "custom:"+rule.Path, resp, rule))
	}

	// 2. 尝试标准 NexusPHP 签到入口 /attendance.php
	resp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
		SiteID:         site.ID,
		Method:         http.MethodGet,
		URL:            "/attendance.php",
		Headers:        buildSiteHeaders(site, ""),
		TimeoutSeconds: cfg.TimeoutSec,
	})
	if err != nil {
		baseRes.Status = StatusFailed
		baseRes.Strategy = "nexusphp:/attendance.php"
		baseRes.Message = fmt.Sprintf("请求 /attendance.php 失败: %v", err)
		return finish(baseRes)
	}
	if resp.StatusCode != http.StatusNotFound {
		r := classifySignResponse(baseRes, "nexusphp:/attendance.php", resp, nil)
		// 若 /attendance.php 200 但未命中明确签到文案，尝试 TTG/首页检测
		if r.Status != StatusFailed {
			return finish(r)
		}
	}

	// 3. 回退常见独立签到路径 /signin.php -> /sign_in.php
	for _, fallbackPath := range []string{"/signin.php", "/sign_in.php"} {
		fbResp, fbErr := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
			SiteID:         site.ID,
			Method:         http.MethodGet,
			URL:            fallbackPath,
			Headers:        buildSiteHeaders(site, ""),
			TimeoutSeconds: cfg.TimeoutSec,
		})
		if fbErr != nil || fbResp == nil || fbResp.StatusCode == http.StatusNotFound {
			continue
		}
		r := classifySignResponse(baseRes, "fallback:"+fallbackPath, fbResp, nil)
		if r.Status != StatusFailed {
			return finish(r)
		}
	}

	// 4. 探测首页：支持 TTG signed_timestamp/signed_token 自动 POST，或已登录站点保活访问
	homeResp, homeErr := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
		SiteID:         site.ID,
		Method:         http.MethodGet,
		URL:            "/",
		Headers:        buildSiteHeaders(site, ""),
		TimeoutSeconds: cfg.TimeoutSec,
	})
	if homeErr != nil {
		baseRes.Status = StatusFailed
		baseRes.Strategy = "home:/"
		baseRes.Message = fmt.Sprintf("访问站点首页失败: %v", homeErr)
		return finish(baseRes)
	}

	// 检测 TTG 隐藏签到表单并自动提交 POST /signed.php
	if tsMatch := reTTGTs.FindStringSubmatch(homeResp.Body); len(tsMatch) == 2 {
		if tokMatch := reTTGToken.FindStringSubmatch(homeResp.Body); len(tokMatch) == 2 {
			form := url.Values{}
			form.Set("signed_timestamp", tsMatch[1])
			form.Set("signed_token", tokMatch[1])
			ttgResp, ttgErr := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
				SiteID:         site.ID,
				Method:         http.MethodPost,
				URL:            "/signed.php",
				Headers:        buildSiteHeaders(site, "application/x-www-form-urlencoded"),
				Body:           form.Encode(),
				TimeoutSeconds: cfg.TimeoutSec,
			})
			if ttgErr == nil && ttgResp != nil {
				return finish(classifySignResponse(baseRes, "ttg:/signed.php", ttgResp, nil))
			}
		}
	}

	homeRes := classifySignResponse(baseRes, "home:/", homeResp, nil)
	if homeRes.Status == StatusCookieExpired || homeRes.Status == StatusCloudflare ||
		homeRes.Status == StatusSigned || homeRes.Status == StatusAlready {
		return finish(homeRes)
	}
	if homeResp.StatusCode >= 200 && homeResp.StatusCode < 300 && hasLoggedInMarker(homeResp.Body) {
		homeRes.Status = StatusVisited
		homeRes.HTTPStatus = homeResp.StatusCode
		homeRes.Message = "未检测到独立签到入口，已访问首页完成登录态保活"
		return finish(homeRes)
	}

	homeRes.Status = StatusFailed
	homeRes.HTTPStatus = homeResp.StatusCode
	homeRes.Message = fmt.Sprintf("无法识别站点签到结果（HTTP %d），可在下方为该站点配置自定义签到规则", homeResp.StatusCode)
	return finish(homeRes)
}

func buildSiteHeaders(site pluginsdk.SiteSummary, contentType string) map[string]string {
	h := map[string]string{
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,application/json;q=0.8,*/*;q=0.7",
		"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
	}
	if d := strings.TrimSpace(site.Domain); d != "" {
		if strings.Contains(d, "://") {
			h["Referer"] = strings.TrimRight(d, "/") + "/"
		} else {
			h["Referer"] = "https://" + strings.TrimRight(d, "/") + "/"
		}
	}
	if contentType != "" {
		h["Content-Type"] = contentType
	}
	return h
}

func classifySignResponse(base SiteSignResult, strategy string, resp *pluginsdk.SiteFetchResponse, custom *CustomSiteRule) SiteSignResult {
	res := base
	res.Strategy = strategy
	res.HTTPStatus = resp.StatusCode

	rawLower := strings.ToLower(resp.Body)
	plainText := stripHTMLToText(resp.Body)
	plainLower := strings.ToLower(plainText)
	finalLower := strings.ToLower(strings.TrimSpace(resp.FinalURL))

	// 1. 检测 Cloudflare 质询
	if (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusServiceUnavailable) &&
		containsAny(rawLower, defaultCFKeywords) {
		res.Status = StatusCloudflare
		res.Message = fmt.Sprintf("命中 Cloudflare 人机质询（HTTP %d）", resp.StatusCode)
		return res
	}

	// 2. 检测重定向至登录页或 401/403 未登录
	if resp.StatusCode == http.StatusUnauthorized ||
		strings.Contains(finalLower, "/login") ||
		strings.Contains(finalLower, "login.php") ||
		strings.Contains(finalLower, "takelogin") {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（站点重定向至登录页或返回未授权）"
		return res
	}

	// 3. 自定义失败关键词优先判定
	if custom != nil && len(custom.FailKeywords) > 0 && containsAnyCaseInsensitive(plainText, resp.Body, custom.FailKeywords) {
		res.Status = StatusFailed
		res.Message = "响应命中自定义失败关键字"
		return res
	}

	// 4. 判定今日已签到（先于首次签到判断，避免重复签到页面含“签到”二字误判）
	if custom != nil && len(custom.AlreadyKeywords) > 0 && containsAnyCaseInsensitive(plainText, resp.Body, custom.AlreadyKeywords) {
		res.Status = StatusAlready
		res.StreakDays, res.BonusText = extractSignRewards(plainText)
		res.Message = formatSignDetail("今日已签到", res.StreakDays, res.BonusText)
		return res
	}
	if containsAny(plainLower, defaultAlreadyKeywords) {
		res.Status = StatusAlready
		res.StreakDays, res.BonusText = extractSignRewards(plainText)
		res.Message = formatSignDetail("今日已签到", res.StreakDays, res.BonusText)
		return res
	}

	// 5. 判定首次签到成功
	if custom != nil && len(custom.SuccessKeywords) > 0 && containsAnyCaseInsensitive(plainText, resp.Body, custom.SuccessKeywords) {
		res.Status = StatusSigned
		res.StreakDays, res.BonusText = extractSignRewards(plainText)
		res.Message = formatSignDetail("签到成功", res.StreakDays, res.BonusText)
		return res
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && containsAny(plainLower, defaultSignedKeywords) {
		res.Status = StatusSigned
		res.StreakDays, res.BonusText = extractSignRewards(plainText)
		res.Message = formatSignDetail("签到成功", res.StreakDays, res.BonusText)
		return res
	}

	// 6. 页面明确展示登录表单且不含已登录标识 -> 判定 Cookie 失效
	if containsAny(rawLower, defaultLoginKeywords) && !hasLoggedInMarker(resp.Body) {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（站点返回登录页，请更新站点 Cookie）"
		return res
	}

	if resp.StatusCode >= 400 {
		res.Status = StatusFailed
		res.Message = fmt.Sprintf("站点返回 HTTP %d", resp.StatusCode)
		return res
	}

	res.Status = StatusFailed
	res.Message = "未匹配到明确的签到成功或已签反馈"
	return res
}

func stripHTMLToText(raw string) string {
	s := reHTMLScriptStyle.ReplaceAllString(raw, " ")
	s = reHTMLTag.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = reSpaces.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func extractSignRewards(plain string) (streak int, bonus string) {
	if m := reStreakDays.FindStringSubmatch(plain); len(m) == 2 {
		if v, err := strconv.Atoi(m[1]); err == nil && v > 0 && v < 100000 {
			streak = v
		}
	}
	if m := reBonusGain.FindStringSubmatch(plain); len(m) >= 2 {
		bonus = strings.TrimSpace(m[0])
		if len(bonus) > 48 {
			bonus = "+" + m[1]
		}
	}
	return streak, bonus
}

func formatSignDetail(prefix string, streak int, bonus string) string {
	parts := []string{prefix}
	if streak > 0 {
		parts = append(parts, fmt.Sprintf("连续 %d 天", streak))
	}
	if bonus != "" {
		parts = append(parts, bonus)
	}
	return strings.Join(parts, " · ")
}

func hasLoggedInMarker(raw string) bool {
	lower := strings.ToLower(raw)
	return containsAny(lower, defaultLoggedInMarkers)
}

func containsAny(haystackLower string, needles []string) bool {
	for _, n := range needles {
		if n != "" && strings.Contains(haystackLower, strings.ToLower(n)) {
			return true
		}
	}
	return false
}

func containsAnyCaseInsensitive(plainText, rawBody string, needles []string) bool {
	pl := strings.ToLower(plainText)
	rl := strings.ToLower(rawBody)
	for _, n := range needles {
		nl := strings.ToLower(strings.TrimSpace(n))
		if nl != "" && (strings.Contains(pl, nl) || strings.Contains(rl, nl)) {
			return true
		}
	}
	return false
}

func isSuccessStatus(st string) bool {
	return st == StatusSigned || st == StatusAlready || st == StatusVisited
}

func buildNotifyText(summary *SignRunSummary) (string, string) {
	okTotal := summary.SignedCount + summary.AlreadyCount + summary.VisitedCount
	failTotal := summary.FailedCount + summary.ExpiredCount
	title := fmt.Sprintf("站点自动签到汇总（成功 %d / 异常 %d）", okTotal, failTotal)
	if failTotal == 0 {
		title = fmt.Sprintf("站点自动签到完成（%d 个站点正常）", okTotal)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "总计 %d 站：首次签到 %d · 今日已签 %d · 保活 %d · 跳过 %d · Cookie 失效 %d · 失败 %d\n",
		summary.TotalSites,
		summary.SignedCount,
		summary.AlreadyCount,
		summary.VisitedCount,
		summary.SkippedCount,
		summary.ExpiredCount,
		summary.FailedCount,
	)

	// 优先列出异常站点，再列出今日新签成功站点
	for _, r := range summary.Results {
		if r.Status == StatusCookieExpired || r.Status == StatusCloudflare || r.Status == StatusFailed {
			fmt.Fprintf(&b, "\n❌ %s：%s", r.SiteName, r.Message)
		}
	}
	for _, r := range summary.Results {
		if r.Status == StatusSigned {
			fmt.Fprintf(&b, "\n✅ %s：%s", r.SiteName, r.Message)
		}
	}
	return title, strings.TrimSpace(b.String())
}
