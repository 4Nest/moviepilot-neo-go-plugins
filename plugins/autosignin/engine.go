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
	StatusSigned          = "signed"           // 首次签到成功
	StatusAlready         = "already"          // 今日已签到
	StatusLoggedIn        = "logged_in"        // 模拟登录成功（刷新活跃度且登录态有效）
	StatusVisited         = "visited"          // 兼容旧版状态：首页访问保活成功
	StatusCookieExpired   = "cookie_expired"   // Cookie 失效或跳回登录页
	StatusCloudflare      = "cloudflare"       // 命中 Cloudflare 人机质询
	StatusCaptchaRequired = "captcha_required" // 检测到图形/人机验证码，已安全中止（严禁自动求解）
	StatusFailed          = "failed"           // 网络/服务端错误或无法识别
	StatusSkipped         = "skipped"          // 已排除或今日已完成跳过
)

// SiteSignResult 记录单个站点一次签到或模拟登录的结果快照。
type SiteSignResult struct {
	SiteID     int64  `json:"site_id"`
	SiteName   string `json:"site_name"`
	Domain     string `json:"domain"`
	Action     string `json:"action,omitempty"` // signin | login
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

// SingleSiteRunResult 为单站手动触发响应（完全兼容旧版 SiteSignResult 顶层字段，并附带多动作明细）。
type SingleSiteRunResult struct {
	SiteSignResult
	Mode    string           `json:"mode,omitempty"`
	Results []SiteSignResult `json:"results,omitempty"`
}

// SignRunSummary 记录一次批量/单站任务的汇总记录。
type SignRunSummary struct {
	RunID         string           `json:"run_id"`
	Trigger       string           `json:"trigger"`        // cron | manual | single
	Mode          string           `json:"mode,omitempty"` // auto | signin | login
	StartedAt     string           `json:"started_at"`
	FinishedAt    string           `json:"finished_at"`
	DurationMs    int64            `json:"duration_ms"`
	TotalSites    int              `json:"total_sites"`
	TotalTasks    int              `json:"total_tasks,omitempty"`
	SignedCount   int              `json:"signed_count"`
	AlreadyCount  int              `json:"already_count"`
	LoggedInCount int              `json:"logged_in_count,omitempty"`
	VisitedCount  int              `json:"visited_count"`
	CaptchaCount  int              `json:"captcha_count,omitempty"`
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

type siteTaskPlan struct {
	Site    pluginsdk.SiteSummary
	Actions []string
}

var (
	reHTMLScriptStyle = regexp.MustCompile(`(?is)<(script|style|noscript)[^>]*>.*?</(script|style|noscript)>`)
	reHTMLTag         = regexp.MustCompile(`(?s)<[^>]+>`)
	reSpaces          = regexp.MustCompile(`\s+`)

	reStreakDays   = regexp.MustCompile(`(?:连续(?:已)?签到|連續(?:已)?簽到|已连续签到|已連續簽到|第)\s*(\d+)\s*天`)
	reStreakDaysEN = regexp.MustCompile(`(?i)continuous\s+(\d+)\s+days?`)
	reBonusGain    = regexp.MustCompile(`(?:获得|獲得|奖励|獎勵|赠送|贈送|本次签到获得|本次簽到獲得|魔力值\s*\+?)\s*([0-9]+(?:\.[0-9]+)?)\s*(?:点|點|个|個)?\s*(?:魔力值|魔力|积分|積分|象草|星火|猫粮|貓糧|爆米花|上传量|上傳量|bonus|karma)`)
	reBonusGainEN  = regexp.MustCompile(`(?i)(?:get|got|earned|awarded)\s+([0-9]+(?:\.[0-9]+)?)\s*(?:bonus|points?|karma)`)
	reTTGTs        = regexp.MustCompile(`signed_timestamp\s*[:=]\s*["']?(\d+)["']?`)
	reTTGToken     = regexp.MustCompile(`signed_token\s*[:=]\s*["']([a-zA-Z0-9_-]+)["']`)

	defaultStaticSignPaths = []string{
		"/attendance.php",
		"/showup.php",
		"/signin.php",
		"/sign_in.php",
		"/signin",
		"/attendance",
	}

	defaultAlreadyKeywords = []string{
		"今日已签到", "今天已经签到", "您今天已经签到", "已经签到", "已签到",
		"今日已簽到", "今天已經簽到", "您今天已經簽到", "已經簽到", "已簽到",
		"今日已打卡", "已经打卡", "已經打卡", "已经打过卡", "请勿重复签到", "請勿重複簽到", "重复签到", "重複簽到",
		"already signed", "already checked in", "you have already signed",
		"you have already attend,", "you have already attend.", "no refresh please",
		"already checkin", "already check-in", "checked in today",
	}
	defaultSignedKeywords = []string{
		"签到成功", "簽到成功", "打卡成功", "本次签到获得", "本次簽到獲得", "签到已得", "簽到已得",
		"今天签到您获得", "今日签到您获得", "今天簽到您獲得", "今日簽到您獲得",
		"这是您的第", "這是您的第", "连续签到", "連續簽到", "已连续签到", "已連續簽到",
		"获得魔力", "獲得魔力", "签到奖励", "簽到獎勵",
		"signed in successfully", "check-in successful", "checkin success",
		"attendance successful", "this time you will get", "you have already attended",
	}
	defaultNegativeSignKeywords = []string{
		"签到失败", "簽到失敗", "签到未成功", "簽到未成功", "未签到成功", "未簽到成功",
		"没有签到成功", "沒有簽到成功", "尚未签到", "尚未簽到", "还未签到", "還未簽到",
		"今日未签到", "今日未簽到", "check-in failed", "checkin failed", "sign in failed", "not signed in yet",
	}
	defaultLoginKeywords = []string{
		"用户登录", "用戶登錄", "请先登录", "請先登錄", "请登录", "請登錄", "您还没有登录", "您還沒有登錄", "未登录", "未登錄",
		"takelogin.php", "name=\"password\"", "type=\"password\"",
		"not logged in", "please log in", "login required",
	}
	defaultLoggedInMarkers = []string{
		"logout.php", "usercp.php", "userdetails.php", "mybonus.php",
		"torrents.php", "messages.php", "/logout", "/profile",
		"退出", "登出", "退出登錄", "控制面板", "个人中心", "個人中心", "魔力值", "分享率", "做种", "做種",
	}
	defaultCFKeywords = []string{
		"just a moment...", "checking your browser", "attention required! | cloudflare",
		"cf-challenge", "cf-browser-verification", "/cdn-cgi/challenge-platform",
	}
)

// SignEngine 负责执行站点筛选、并发限流、签到/模拟登录双模式执行与结果解析。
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

// planBatchTasks 按启用状态、私站属性、每站独立策略与运行模式生成站点执行计划。
func planBatchTasks(sites []pluginsdk.SiteSummary, cfg AutoSignInConfig, mode string) []siteTaskPlan {
	plans := make([]siteTaskPlan, 0, len(sites))
	for _, s := range sites {
		if !s.Enabled || s.Public {
			continue
		}
		policy := resolveSitePolicy(s.ID, cfg)
		var actions []string
		switch mode {
		case RunModeSignIn:
			if policy.SignIn {
				actions = []string{ActionSignIn}
			}
		case RunModeLogin:
			if policy.Login {
				actions = []string{ActionLogin}
			}
		default: // RunModeAuto
			if policy.SignIn {
				actions = append(actions, ActionSignIn)
			}
			if policy.Login {
				actions = append(actions, ActionLogin)
			}
		}
		if len(actions) > 0 {
			plans = append(plans, siteTaskPlan{Site: s, Actions: actions})
		}
	}
	return plans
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

// RunBatch 并发执行多站点签到/模拟登录任务，支持按动作独立的今日已完成跳过、失败重试与随机抖动延迟。
// 同一站点同时勾选「签到」与「模拟登录」时，在同一站点工作槽内依次独立执行并分别记录结果，不互相吞错。
func (e *SignEngine) RunBatch(
	ctx context.Context,
	cfg AutoSignInConfig,
	latestSignIn map[int64]SiteSignResult,
	latestLogin map[int64]SiteSignResult,
	trigger string,
	mode string,
	force bool,
) (*SignRunSummary, error) {
	normMode, err := normalizeRunMode(mode, RunModeAuto)
	if err != nil {
		return nil, err
	}

	started := e.nowFn()

	allSites, err := e.fetcher.ListSites(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取宿主站点列表失败: %w", err)
	}
	plans := planBatchTasks(allSites, cfg, normMode)

	totalTasks := 0
	for _, pl := range plans {
		totalTasks += len(pl.Actions)
	}

	summary := &SignRunSummary{
		RunID:      fmt.Sprintf("sign-%d", started.UnixNano()),
		Trigger:    trigger,
		Mode:       normMode,
		StartedAt:  started.Format(time.RFC3339),
		TotalSites: len(plans),
		TotalTasks: totalTasks,
		Results:    make([]SiteSignResult, 0, totalTasks),
	}

	if len(plans) == 0 {
		summary.FinishedAt = e.nowFn().Format(time.RFC3339)
		return summary, nil
	}

	conc := cfg.Concurrency
	if conc <= 0 {
		conc = 1
	}
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	perPlanResults := make([][]SiteSignResult, len(plans))
	rngMu := sync.Mutex{}
	rng := rand.New(rand.NewSource(started.UnixNano()))

	for idx, plan := range plans {
		wg.Add(1)
		go func(i int, pl siteTaskPlan) {
			defer wg.Done()

			pendingActions := make([]string, 0, len(pl.Actions))
			localResults := make([]SiteSignResult, 0, len(pl.Actions))
			siteToday := siteCalendarDate(pl.Site, started)

			// 非强制模式下，按动作维度独立检查今日是否已完成，避免互相误跳过
			for _, act := range pl.Actions {
				if !force && cfg.SkipSignedToday {
					var prev SiteSignResult
					var ok bool
					if act == ActionLogin {
						prev, ok = latestLogin[pl.Site.ID]
					} else {
						prev, ok = latestSignIn[pl.Site.ID]
					}
					if ok && prev.SignedDate == siteToday && isSuccessStatus(prev.Status) {
						skipMsg := "今日已完成签到，自动跳过"
						if act == ActionLogin {
							skipMsg = "今日已完成模拟登录，自动跳过"
						}
						skippedRes := SiteSignResult{
							SiteID:     pl.Site.ID,
							SiteName:   pl.Site.Name,
							Domain:     pl.Site.Domain,
							Action:     act,
							Status:     StatusSkipped,
							Message:    skipMsg,
							Strategy:   prev.Strategy,
							BonusText:  prev.BonusText,
							StreakDays: prev.StreakDays,
							SignedDate: siteToday,
							UpdatedAt:  e.nowFn().Format(time.RFC3339),
						}
						logSiteSignResult(trigger, skippedRes)
						localResults = append(localResults, skippedRes)
						continue
					}
				}
				pendingActions = append(pendingActions, act)
			}

			if len(pendingActions) == 0 {
				perPlanResults[i] = localResults
				return
			}

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				for _, act := range pendingActions {
					localResults = append(localResults, SiteSignResult{
						SiteID:     pl.Site.ID,
						SiteName:   pl.Site.Name,
						Domain:     pl.Site.Domain,
						Action:     act,
						Status:     StatusFailed,
						Message:    "任务已取消",
						SignedDate: siteToday,
						UpdatedAt:  e.nowFn().Format(time.RFC3339),
					})
				}
				perPlanResults[i] = localResults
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
					for _, act := range pendingActions {
						localResults = append(localResults, SiteSignResult{
							SiteID:     pl.Site.ID,
							SiteName:   pl.Site.Name,
							Domain:     pl.Site.Domain,
							Action:     act,
							Status:     StatusFailed,
							Message:    "任务已取消",
							SignedDate: siteToday,
							UpdatedAt:  e.nowFn().Format(time.RFC3339),
						})
					}
					perPlanResults[i] = localResults
					return
				}
			}

			for _, act := range pendingActions {
				var r SiteSignResult
				if act == ActionLogin {
					r = e.LoginOne(ctx, pl.Site, cfg)
				} else {
					r = e.SignOne(ctx, pl.Site, cfg)
				}
				logSiteSignResult(trigger, r)
				localResults = append(localResults, r)
			}
			perPlanResults[i] = localResults
		}(idx, plan)
	}
	wg.Wait()

	for _, chunk := range perPlanResults {
		summary.Results = append(summary.Results, chunk...)
	}

	finished := e.nowFn()
	summary.FinishedAt = finished.Format(time.RFC3339)
	summary.DurationMs = finished.Sub(started).Milliseconds()

	tallySummaryCounts(summary)

	sort.SliceStable(summary.Results, func(i, j int) bool {
		if summary.Results[i].SiteID != summary.Results[j].SiteID {
			return summary.Results[i].SiteID < summary.Results[j].SiteID
		}
		return actionSortWeight(summary.Results[i].Action) < actionSortWeight(summary.Results[j].Action)
	})
	return summary, nil
}

func actionSortWeight(act string) int {
	if act == ActionLogin {
		return 1
	}
	return 0
}

func tallySummaryCounts(summary *SignRunSummary) {
	summary.SignedCount = 0
	summary.AlreadyCount = 0
	summary.LoggedInCount = 0
	summary.VisitedCount = 0
	summary.CaptchaCount = 0
	summary.FailedCount = 0
	summary.ExpiredCount = 0
	summary.SkippedCount = 0
	for _, r := range summary.Results {
		switch r.Status {
		case StatusSigned:
			summary.SignedCount++
		case StatusAlready:
			summary.AlreadyCount++
		case StatusLoggedIn:
			summary.LoggedInCount++
		case StatusVisited:
			summary.VisitedCount++
		case StatusCaptchaRequired:
			summary.CaptchaCount++
		case StatusCookieExpired:
			summary.ExpiredCount++
		case StatusSkipped:
			summary.SkippedCount++
		default:
			summary.FailedCount++
		}
	}
}

func retryDeadlineHeadroom(cfg AutoSignInConfig) time.Duration {
	sec := cfg.TimeoutSec
	if sec <= 0 {
		sec = 10
	}
	if sec > 15 {
		sec = 15
	}
	return time.Duration(sec)*time.Second + 3*time.Second
}

// SignOne 对单个站点执行多协议签到（含失败退避重试与 429 Retry-After 感知）。
func (e *SignEngine) SignOne(ctx context.Context, site pluginsdk.SiteSummary, cfg AutoSignInConfig) SiteSignResult {
	attempts := cfg.RetryCount + 1
	if attempts < 1 {
		attempts = 1
	}
	headroom := retryDeadlineHeadroom(cfg)
	var last SiteSignResult
	for attempt := 0; attempt < attempts; attempt++ {
		res, retryable, retryAfter := e.signOnce(ctx, site, cfg)
		last = res
		if !retryable || attempt == attempts-1 {
			return last
		}
		wait := time.Duration(attempt+1) * 2 * time.Second
		if retryAfter > wait {
			wait = retryAfter
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= wait+headroom {
			return last
		}
		if err := e.sleepFn(ctx, wait); err != nil {
			return last
		}
	}
	return last
}

// LoginOne 对单个站点执行模拟登录保活（网页站仅访问首页/用户页刷新活跃度，API 站执行只读连通校验，绝不触碰签到接口）。
func (e *SignEngine) LoginOne(ctx context.Context, site pluginsdk.SiteSummary, cfg AutoSignInConfig) SiteSignResult {
	attempts := cfg.RetryCount + 1
	if attempts < 1 {
		attempts = 1
	}
	headroom := retryDeadlineHeadroom(cfg)
	var last SiteSignResult
	for attempt := 0; attempt < attempts; attempt++ {
		res, retryable, retryAfter := e.loginOnce(ctx, site, cfg)
		last = res
		if !retryable || attempt == attempts-1 {
			return last
		}
		wait := time.Duration(attempt+1) * 2 * time.Second
		if retryAfter > wait {
			wait = retryAfter
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= wait+headroom {
			return last
		}
		if err := e.sleepFn(ctx, wait); err != nil {
			return last
		}
	}
	return last
}

func (e *SignEngine) loginOnce(ctx context.Context, site pluginsdk.SiteSummary, cfg AutoSignInConfig) (SiteSignResult, bool, time.Duration) {
	started := e.nowFn()
	today := siteCalendarDate(site, started)

	baseRes := SiteSignResult{
		SiteID:     site.ID,
		SiteName:   site.Name,
		Domain:     site.Domain,
		Action:     ActionLogin,
		SignedDate: today,
	}
	finish := func(res SiteSignResult) SiteSignResult {
		now := e.nowFn()
		res.DurationMs = now.Sub(started).Milliseconds()
		res.UpdatedAt = now.Format(time.RFC3339)
		return res
	}

	if isSunnyPTSite(site) {
		res, retryable, retryAfter := e.loginSunnyPT(ctx, site, cfg, baseRes)
		return finish(res), retryable, retryAfter
	}
	if isMTorrentSite(site) {
		res, retryable, retryAfter := e.loginMTorrent(ctx, site, cfg, baseRes)
		return finish(res), retryable, retryAfter
	}
	if isTNodeSite(site) {
		res, retryable, retryAfter := e.loginTNode(ctx, site, cfg, baseRes)
		return finish(res), retryable, retryAfter
	}

	probePaths := []string{"/", "/index.php", "/usercp.php"}
	if isTJUPTSite(site) {
		// TJUPT v2 改版后 / 与 /index.php 均跳转至 React SPA 空壳 /v2/，/torrents.php 仍保留完整 NexusPHP 登录态校验
		probePaths = []string{"/torrents.php", "/usercp.php", "/"}
	}
	var lastFailed *SiteSignResult

	for idx, path := range probePaths {
		resp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
			SiteID:         site.ID,
			Method:         http.MethodGet,
			URL:            path,
			Headers:        buildSiteHeaders(site, ""),
			TimeoutSeconds: cfg.TimeoutSec,
		})
		if err != nil {
			failRes := baseRes
			failRes.Status = StatusFailed
			failRes.Strategy = "login:" + path
			failRes.Message = fmt.Sprintf("模拟登录访问 %s 失败: %v", path, err)
			lastFailed = &failRes
			if idx == 0 {
				// 首页网络失败时直接交由外层退避重试
				return finish(failRes), true, 0
			}
			continue
		}

		res, conclusive := classifyLoginResponse(baseRes, "login:"+path, resp)
		refineMissingCookieResult(&res, site)
		if conclusive {
			return finish(res), res.Status == StatusFailed, 0
		}
		// 若首页 404/405 等尝试下一个常规登录校验页
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
			lastFailed = &res
			continue
		}
		return finish(res), res.Status == StatusFailed, 0
	}

	if lastFailed != nil {
		return finish(*lastFailed), lastFailed.Status == StatusFailed, 0
	}
	baseRes.Status = StatusFailed
	baseRes.Strategy = "login:/"
	baseRes.Message = "模拟登录失败：未获取到有效页面响应"
	return finish(baseRes), true, 0
}

func classifyLoginResponse(base SiteSignResult, strategy string, resp *pluginsdk.SiteFetchResponse) (SiteSignResult, bool) {
	res := base
	res.Action = ActionLogin
	res.Strategy = strategy
	res.HTTPStatus = resp.StatusCode

	body := decodeResponseBody(resp.Body, resp.ContentType)
	rawLower := strings.ToLower(body)

	// 1. Cloudflare 质询
	if (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusServiceUnavailable) &&
		containsAny(rawLower, defaultCFKeywords) {
		res.Status = StatusCloudflare
		res.Message = fmt.Sprintf("模拟登录命中 Cloudflare 人机质询（HTTP %d）", resp.StatusCode)
		return res, true
	}

	// 2. 重定向至登录页或 401 未授权
	if resp.StatusCode == http.StatusUnauthorized || isLoginRedirectURL(resp.FinalURL) {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（模拟登录重定向至登录页或返回未授权）"
		return res, true
	}

	// 3. 明确存在已登录标识且无可见密码登录表单（2xx）
	loggedIn := hasLoggedInMarker(body)
	hasPwdForm := hasVisiblePasswordInput(body)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && loggedIn && !hasPwdForm {
		res.Status = StatusLoggedIn
		res.Message = "模拟登录成功，登录态有效"
		return res, true
	}

	// 4. 页面明确展示可见登录表单或登录提示且无已登录标识
	if (hasPwdForm || containsAny(rawLower, defaultLoginKeywords)) && !loggedIn {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（站点返回登录页，请更新站点 Cookie）"
		return res, true
	}

	// 5. 常规 2xx 非登录页响应（兼容无传统 NexusPHP 链接的现代 SPA/自定义站点首页），视为模拟登录保活成功
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		res.Status = StatusLoggedIn
		res.Message = "模拟登录成功，已访问站点刷新活跃度"
		return res, true
	}

	res.Status = StatusFailed
	res.Message = fmt.Sprintf("模拟登录异常（HTTP %d）", resp.StatusCode)
	return res, false
}

func isRetryableGenericSignResult(res SiteSignResult) bool {
	return res.Status == StatusFailed &&
		res.Strategy != "signin:unsupported" &&
		res.Strategy != "signin:quiz_blocked"
}

func (e *SignEngine) signOnce(ctx context.Context, site pluginsdk.SiteSummary, cfg AutoSignInConfig) (SiteSignResult, bool, time.Duration) {
	started := e.nowFn()
	today := siteCalendarDate(site, started)

	baseRes := SiteSignResult{
		SiteID:     site.ID,
		SiteName:   site.Name,
		Domain:     site.Domain,
		Action:     ActionSignIn,
		SignedDate: today,
	}
	finish := func(res SiteSignResult) SiteSignResult {
		now := e.nowFn()
		res.DurationMs = now.Sub(started).Milliseconds()
		res.UpdatedAt = now.Format(time.RFC3339)
		return res
	}
	doneGeneric := func(res SiteSignResult) (SiteSignResult, bool, time.Duration) {
		refineMissingCookieResult(&res, site)
		f := finish(res)
		return f, isRetryableGenericSignResult(f), 0
	}

	// 1. Layer 0：优先命中用户自定义站点规则（支持 direct 直接请求与 form 两步表单提交）
	if rule := findCustomRule(site, cfg.CustomRules); rule != nil {
		return doneGeneric(e.runCustomRule(ctx, site, cfg, baseRes, rule))
	}

	// 1.5. Layer 0.5：内置协议化 API/SPA 站点（SunnyPT、MTorrent、TNode）
	if isSunnyPTSite(site) {
		res, retryable, retryAfter := e.signSunnyPT(ctx, site, cfg, baseRes)
		return finish(res), retryable, retryAfter
	}
	if isMTorrentSite(site) {
		res, retryable, retryAfter := e.signMTorrent(ctx, site, baseRes)
		return finish(res), retryable, retryAfter
	}
	if isTNodeSite(site) {
		res, retryable, retryAfter := e.signTNode(ctx, site, cfg, baseRes)
		return finish(res), retryable, retryAfter
	}

	// 2. Layer 1：静态高通用端点探测（覆盖标准直签、两步式表单签到与常见独立签到路径）
	visited := make(map[string]struct{}, len(defaultStaticSignPaths)+4)
	for idx, path := range defaultStaticSignPaths {
		visited[strings.ToLower(path)] = struct{}{}
		strategy := "probe:" + path
		if path == "/attendance.php" {
			strategy = "nexusphp:/attendance.php"
		} else if path == "/signin.php" || path == "/sign_in.php" {
			strategy = "fallback:" + path
		}

		resp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
			SiteID:         site.ID,
			Method:         http.MethodGet,
			URL:            path,
			Headers:        buildSiteHeaders(site, ""),
			TimeoutSeconds: cfg.TimeoutSec,
		})
		if err != nil {
			if idx == 0 {
				// 首个默认入口遇网络错误直接交由外层退避重试
				baseRes.Status = StatusFailed
				baseRes.Strategy = strategy
				baseRes.Message = fmt.Sprintf("请求 %s 失败: %v", path, err)
				return doneGeneric(baseRes)
			}
			continue
		}
		if resp == nil || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
			continue
		}

		// TJUPT v2 改版后 /attendance.php 会 302 到 React SPA /v2/attendance（看剧照选片名问答页）；
		// 先借 /torrents.php 校验真实登录态：Cookie 失效报 cookie_expired，登录态正常则明确归类为问答阻塞而非误报“无法识别”。
		if isTJUPTSite(site) && path == "/attendance.php" &&
			resp.StatusCode >= 200 && resp.StatusCode < 300 &&
			strings.Contains(strings.ToLower(resp.FinalURL), "/v2/attendance") {
			sessionCheckNote := ""
			if checkResp, checkErr := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
				SiteID:         site.ID,
				Method:         http.MethodGet,
				URL:            "/torrents.php",
				Headers:        buildSiteHeaders(site, ""),
				TimeoutSeconds: cfg.TimeoutSec,
			}); checkErr != nil {
				if ctx.Err() != nil {
					baseRes.Status = StatusFailed
					baseRes.Strategy = "login:/torrents.php"
					baseRes.Message = "任务已取消"
					return doneGeneric(baseRes)
				}
				sessionCheckNote = "（登录态校验请求失败，请同时检查站点连通性或 Cookie）"
			} else if checkResp != nil {
				loginCheck, _ := classifyLoginResponse(baseRes, "login:/torrents.php", checkResp)
				if loginCheck.Status == StatusCookieExpired || loginCheck.Status == StatusCloudflare {
					loginCheck.Action = ActionSignIn
					return doneGeneric(loginCheck)
				}
				if loginCheck.Status == StatusFailed {
					sessionCheckNote = fmt.Sprintf("（登录态辅助校验返回 HTTP %d）", checkResp.StatusCode)
				}
			}
			blocked := baseRes
			blocked.Status = StatusFailed
			blocked.Strategy = "signin:quiz_blocked"
			blocked.HTTPStatus = resp.StatusCode
			blocked.Message = "北洋园已切换至新版 /v2/attendance 剧照问答签到页，无法自动作答，建议在站点看板改用「模拟登录」保活" + sessionCheckNote
			return doneGeneric(blocked)
		}

		if res, handled := e.handleSignEndpointResponse(ctx, site, cfg, baseRes, path, resp, strategy, "", nil); handled {
			return doneGeneric(res)
		}
	}

	// 3. Layer 2：复用 GET / 首页解析（TTG 隐藏表单 / 首页导航签到链接自动发现 / CSRF 缓存 / 已登录检测）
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
		return doneGeneric(baseRes)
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
				return doneGeneric(classifySignResponse(baseRes, "ttg:/signed.php", ttgResp, nil))
			}
		}
	}

	homeRes := classifySignResponse(baseRes, "home:/", homeResp, nil)
	if homeRes.Status == StatusCookieExpired || homeRes.Status == StatusCloudflare ||
		homeRes.Status == StatusSigned || homeRes.Status == StatusAlready {
		return doneGeneric(homeRes)
	}

	// 解析首页 DOM：缓存 CSRF Token 并发现同源签到入口（最多跟进 2 个未探高/中置信入口）
	homeDoc := parseHTMLDocument(homeResp.Body)
	discovered := discoverHomeSignEntries(homeResp.FinalURL, homeDoc, visited, 2)
	for _, entryPath := range discovered {
		visited[strings.ToLower(entryPath)] = struct{}{}
		entryResp, entryErr := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
			SiteID:         site.ID,
			Method:         http.MethodGet,
			URL:            entryPath,
			Headers:        buildSiteHeaders(site, ""),
			TimeoutSeconds: cfg.TimeoutSec,
		})
		if entryErr != nil || entryResp == nil || entryResp.StatusCode == http.StatusNotFound {
			continue
		}
		if res, handled := e.handleSignEndpointResponse(
			ctx, site, cfg, baseRes, entryPath, entryResp,
			"discover:"+entryPath, homeDoc.CSRFToken, nil,
		); handled {
			return doneGeneric(res)
		}
	}

	if homeResp.StatusCode >= 200 && homeResp.StatusCode < 300 && hasLoggedInMarker(homeResp.Body) {
		homeRes.Status = StatusFailed
		homeRes.Strategy = "signin:unsupported"
		homeRes.HTTPStatus = homeResp.StatusCode
		homeRes.Message = "未检测到站点签到入口（登录态正常，不支持自动签到的站点可改用「模拟登录」或配置自定义签到规则）"
		return doneGeneric(homeRes)
	}

	homeRes.Status = StatusFailed
	homeRes.HTTPStatus = homeResp.StatusCode
	homeRes.Message = fmt.Sprintf("无法识别站点签到结果（HTTP %d），可为该站点配置自定义签到规则或改用「模拟登录」", homeResp.StatusCode)
	return doneGeneric(homeRes)
}

func (e *SignEngine) runCustomRule(
	ctx context.Context,
	site pluginsdk.SiteSummary,
	cfg AutoSignInConfig,
	baseRes SiteSignResult,
	rule *CustomSiteRule,
) SiteSignResult {
	stepMode := strings.ToLower(strings.TrimSpace(rule.StepMode))
	if stepMode == "" {
		stepMode = StepModeDirect
	}

	if stepMode == StepModeForm {
		headers := buildSiteHeadersWithExtras(site, "", "", rule.Headers)
		pageResp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
			SiteID:         site.ID,
			Method:         http.MethodGet,
			URL:            rule.Path,
			Headers:        headers,
			TimeoutSeconds: cfg.TimeoutSec,
		})
		if err != nil {
			baseRes.Status = StatusFailed
			baseRes.Strategy = "custom:form:" + rule.Path
			baseRes.Message = fmt.Sprintf("自定义表单签到访问 %s 失败: %v", rule.Path, err)
			return baseRes
		}
		if res, handled := e.handleSignEndpointResponse(ctx, site, cfg, baseRes, rule.Path, pageResp, "custom:"+rule.Path, "", rule); handled {
			return res
		}
		res := classifySignResponse(baseRes, "custom:form:"+rule.Path, pageResp, rule)
		if res.Status == StatusFailed && res.Message == "未匹配到明确的签到成功或已签反馈" {
			res.Message = fmt.Sprintf("自定义表单路径 %s 未发现可安全提交的签到表单", rule.Path)
		}
		return res
	}

	headers := buildSiteHeadersWithExtras(site, rule.ContentType, "", rule.Headers)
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
		return baseRes
	}
	return classifySignResponse(baseRes, "custom:"+rule.Path, resp, rule)
}

// handleSignEndpointResponse 统一处理单个签到端点响应：
// 1) 直判终态（含 JSON、CF、Cookie 失效、已签、首次签、验证码）；
// 2) 若为 2xx HTML 且未判终态，解析 DOM 执行验证码前置闸门与两步式安全表单提交。
func (e *SignEngine) handleSignEndpointResponse(
	ctx context.Context,
	site pluginsdk.SiteSummary,
	cfg AutoSignInConfig,
	baseRes SiteSignResult,
	pagePath string,
	resp *pluginsdk.SiteFetchResponse,
	strategy string,
	fallbackCSRF string,
	customRule *CustomSiteRule,
) (SiteSignResult, bool) {
	if resp == nil {
		return baseRes, false
	}

	r := classifySignResponse(baseRes, strategy, resp, customRule)
	if isTerminalSignStatus(r.Status) {
		return r, true
	}

	// 仅在 2xx 非 JSON 响应上尝试 HTML 表单解析与验证码深度检测
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || isLikelyJSONResponse(resp) {
		return r, false
	}

	body := decodeResponseBody(resp.Body, resp.ContentType)
	doc := parseHTMLDocument(body)
	plainText := extractVisibleHTMLText(body)
	targetForm := selectSignForm(doc.Forms, pagePath)

	// 强制验证码前置闸门（严禁提交任何含图形/人机验证码的表单）
	if isCaptcha, _ := detectCaptchaChallenge(resp, doc, targetForm, plainText); isCaptcha {
		capRes := baseRes
		capRes.Action = ActionSignIn
		capRes.Status = StatusCaptchaRequired
		capRes.Strategy = "captcha:" + pagePath
		capRes.HTTPStatus = resp.StatusCode
		capRes.Message = captchaRequiredMessage()
		return capRes, true
	}

	if targetForm == nil {
		return r, false
	}

	formValues, blockReason, ok := buildSafeFormSubmission(targetForm, plainText)
	if !ok {
		blocked := baseRes
		blocked.Action = ActionSignIn
		blocked.Status = StatusFailed
		blocked.Strategy = "signin:quiz_blocked"
		blocked.HTTPStatus = resp.StatusCode
		blocked.Message = blockReason
		return blocked, true
	}

	submitPath, sameOrigin := resolveSameOriginFormAction(resp.FinalURL, pagePath, targetForm.Action)
	if !sameOrigin {
		return r, false
	}

	csrfToken := doc.CSRFToken
	if csrfToken == "" {
		csrfToken = fallbackCSRF
	}

	var extraHeaders map[string]string
	if customRule != nil && len(customRule.Headers) > 0 {
		extraHeaders = make(map[string]string, len(customRule.Headers)+1)
		for k, v := range customRule.Headers {
			extraHeaders[k] = v
		}
	}
	if csrfToken != "" {
		if extraHeaders == nil {
			extraHeaders = map[string]string{}
		}
		if _, exists := extraHeaders["X-CSRF-TOKEN"]; !exists {
			extraHeaders["X-CSRF-TOKEN"] = csrfToken
		}
	}

	method := targetForm.Method
	reqURL := submitPath
	reqBody := ""
	contentType := ""
	if method == http.MethodPost {
		contentType = "application/x-www-form-urlencoded"
		reqBody = formValues.Encode()
	} else {
		method = http.MethodGet
		if encoded := formValues.Encode(); encoded != "" {
			if strings.Contains(reqURL, "?") {
				reqURL += "&" + encoded
			} else {
				reqURL += "?" + encoded
			}
		}
	}

	submitHeaders := buildSiteHeadersWithExtras(site, contentType, pagePath, extraHeaders)
	submitResp, submitErr := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
		SiteID:         site.ID,
		Method:         method,
		URL:            reqURL,
		Headers:        submitHeaders,
		Body:           reqBody,
		TimeoutSeconds: cfg.TimeoutSec,
	})
	if submitErr != nil {
		failRes := baseRes
		failRes.Status = StatusFailed
		failRes.Strategy = "form:" + submitPath
		failRes.Message = fmt.Sprintf("提交签到表单 %s 失败: %v", submitPath, submitErr)
		return failRes, true
	}
	return classifySignResponse(baseRes, "form:"+submitPath, submitResp, customRule), true
}

func isTerminalSignStatus(st string) bool {
	return st == StatusSigned || st == StatusAlready ||
		st == StatusCookieExpired || st == StatusCloudflare ||
		st == StatusCaptchaRequired
}

func isLikelyJSONResponse(resp *pluginsdk.SiteFetchResponse) bool {
	if resp == nil {
		return false
	}
	if strings.Contains(strings.ToLower(resp.ContentType), "application/json") {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(resp.Body), "{")
}

func buildSiteHeaders(site pluginsdk.SiteSummary, contentType string) map[string]string {
	return buildSiteHeadersWithExtras(site, contentType, "", nil)
}

func buildSiteHeadersWithExtras(site pluginsdk.SiteSummary, contentType string, refererPath string, extras map[string]string) map[string]string {
	h := map[string]string{
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,application/json;q=0.8,*/*;q=0.7",
		"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
	}
	if d := strings.TrimSpace(site.Domain); d != "" {
		base := d
		if !strings.Contains(base, "://") {
			base = "https://" + base
		}
		base = strings.TrimRight(base, "/")
		if strings.HasPrefix(refererPath, "/") {
			h["Referer"] = base + refererPath
		} else {
			h["Referer"] = base + "/"
		}
	}
	for k, v := range sanitizeCustomRuleHeaders(extras) {
		h[k] = v
	}
	if contentType != "" {
		h["Content-Type"] = contentType
	}
	return h
}

func classifySignResponse(base SiteSignResult, strategy string, resp *pluginsdk.SiteFetchResponse, custom *CustomSiteRule) SiteSignResult {
	res := base
	res.Action = ActionSignIn
	res.Strategy = strategy
	res.HTTPStatus = resp.StatusCode

	body := decodeResponseBody(resp.Body, resp.ContentType)
	decodedResp := resp
	if body != resp.Body {
		cp := *resp
		cp.Body = body
		decodedResp = &cp
	}

	rawLower := strings.ToLower(body)
	plainText := extractVisibleHTMLText(body)
	plainLower := strings.ToLower(plainText)

	// 1. 检测 Cloudflare 质询
	if (decodedResp.StatusCode == http.StatusForbidden || decodedResp.StatusCode == http.StatusServiceUnavailable) &&
		containsAny(rawLower, defaultCFKeywords) {
		res.Status = StatusCloudflare
		res.Message = fmt.Sprintf("命中 Cloudflare 人机质询（HTTP %d）", decodedResp.StatusCode)
		return res
	}

	// 2. 检测重定向至登录页或 401 未授权
	if decodedResp.StatusCode == http.StatusUnauthorized || isLoginRedirectURL(decodedResp.FinalURL) {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（站点重定向至登录页或返回未授权）"
		return res
	}

	// 3. 优先识别现代/API 站点的 JSON 语义响应
	if jsonRes, ok := classifyJSONSignResponse(base, strategy, decodedResp, custom); ok {
		return jsonRes
	}

	// 4. 自定义失败关键词优先判定
	if custom != nil && len(custom.FailKeywords) > 0 && containsAnyCaseInsensitive(plainText, body, custom.FailKeywords) {
		res.Status = StatusFailed
		res.Message = "响应命中自定义失败关键字"
		return res
	}

	// 5. 判定今日已签到（先于首次签到判断，避免重复签到页面含“签到”二字误判）
	if custom != nil && len(custom.AlreadyKeywords) > 0 && containsAnyCaseInsensitive(plainText, body, custom.AlreadyKeywords) {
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

	// 6. 检测图形/人机验证码（严禁自动求解，命中即安全中止）
	if decodedResp.StatusCode >= 200 && decodedResp.StatusCode < 500 {
		doc := parseHTMLDocument(body)
		if isCaptcha, _ := detectCaptchaChallenge(decodedResp, doc, nil, plainText); isCaptcha {
			res.Status = StatusCaptchaRequired
			res.Message = captchaRequiredMessage()
			return res
		}
	}

	// 7. 判定首次签到成功（自定义关键字优先；默认关键字前先拦截可见明确否定文案防止假阳性）
	if custom != nil && len(custom.SuccessKeywords) > 0 && containsAnyCaseInsensitive(plainText, body, custom.SuccessKeywords) {
		res.Status = StatusSigned
		res.StreakDays, res.BonusText = extractSignRewards(plainText)
		res.Message = formatSignDetail("签到成功", res.StreakDays, res.BonusText)
		return res
	}
	if containsAny(plainLower, defaultNegativeSignKeywords) {
		res.Status = StatusFailed
		res.Message = "站点页面提示签到失败或尚未完成签到"
		return res
	}
	if decodedResp.StatusCode >= 200 && decodedResp.StatusCode < 300 && containsAny(plainLower, defaultSignedKeywords) {
		res.Status = StatusSigned
		res.StreakDays, res.BonusText = extractSignRewards(plainText)
		res.Message = formatSignDetail("签到成功", res.StreakDays, res.BonusText)
		return res
	}

	// 8. 页面明确展示登录表单且不含已登录标识 -> 判定 Cookie 失效
	if (hasVisiblePasswordInput(body) || containsAny(rawLower, defaultLoginKeywords)) && !hasLoggedInMarker(body) {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（站点返回登录页，请更新站点 Cookie）"
		return res
	}

	if decodedResp.StatusCode >= 400 {
		res.Status = StatusFailed
		res.Message = fmt.Sprintf("站点返回 HTTP %d", decodedResp.StatusCode)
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
	} else if m := reStreakDaysEN.FindStringSubmatch(plain); len(m) == 2 {
		if v, err := strconv.Atoi(m[1]); err == nil && v > 0 && v < 100000 {
			streak = v
		}
	}
	if m := reBonusGain.FindStringSubmatch(plain); len(m) >= 2 {
		bonus = strings.TrimSpace(m[0])
		if len(bonus) > 48 {
			bonus = "+" + m[1]
		}
	} else if m := reBonusGainEN.FindStringSubmatch(plain); len(m) >= 2 {
		bonus = fmt.Sprintf("+%s bonus", m[1])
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

func logSiteSignResult(trigger string, r SiteSignResult) {
	actLabel := actionDisplayName(r.Action)
	msg := fmt.Sprintf("[%s/%s] %s (%s): %s", trigger, actLabel, r.SiteName, r.Status, r.Message)
	fields := map[string]any{
		"trigger": trigger,
		"site_id": r.SiteID,
		"site":    r.SiteName,
		"domain":  r.Domain,
		"action":  r.Action,
		"status":  r.Status,
	}
	if r.Strategy != "" {
		fields["strategy"] = r.Strategy
	}
	if r.HTTPStatus > 0 {
		fields["http_status"] = r.HTTPStatus
	}
	if r.DurationMs > 0 {
		fields["duration_ms"] = r.DurationMs
	}
	if isFailureStatus(r.Status) {
		pluginsdk.LogWarn(msg, fields)
	} else {
		pluginsdk.LogInfo(msg, fields)
	}
}

func sanitizeUpstreamMessage(raw string, maxRunes int) string {
	clean := strings.TrimSpace(reSpaces.ReplaceAllString(raw, " "))
	if clean == "" || maxRunes <= 0 {
		return clean
	}
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	return string(runes[:maxRunes]) + "…"
}

func normalizeSiteHost(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			s = u.Hostname()
		}
	} else {
		if idx := strings.IndexByte(s, '/'); idx >= 0 {
			s = s[:idx]
		}
		if idx := strings.IndexByte(s, ':'); idx >= 0 {
			s = s[:idx]
		}
	}
	return strings.TrimSuffix(strings.TrimSpace(s), ".")
}

func isTJUPTSite(site pluginsdk.SiteSummary) bool {
	dom := normalizeSiteHost(site.Domain)
	return dom == "tjupt.org" || strings.HasSuffix(dom, ".tjupt.org") ||
		dom == "pt.tju.edu.cn" || strings.HasSuffix(dom, ".pt.tju.edu.cn")
}

// refineMissingCookieResult 在新版宿主明确回报「仅配置 API Key、未配置 Cookie」且网页请求返回 cookie_expired 时，
// 将提示精准细化为缺少 Cookie，同时兼容旧版宿主（HasCookie/HasAPIKey 均为零值 false）不产生误判。
func refineMissingCookieResult(res *SiteSignResult, site pluginsdk.SiteSummary) {
	if res == nil || res.Status != StatusCookieExpired {
		return
	}
	if strings.HasPrefix(res.Strategy, "api:") {
		return
	}
	if !site.HasCookie && site.HasAPIKey {
		res.Strategy = "web:missing_cookie"
		if res.Action == ActionLogin {
			res.Message = "未配置站点 Cookie（当前仅配置了 API Key），网页模拟登录需要 Cookie，请在站点管理中补充 Cookie"
		} else {
			res.Message = "未配置站点 Cookie（当前仅配置了 API Key），网页签到需要 Cookie，请在站点管理中补充 Cookie"
		}
	}
}

func isLoginRedirectURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	pathLower := strings.ToLower(trimmed)
	if u, err := url.Parse(trimmed); err == nil && u.Scheme != "" {
		pathLower = strings.ToLower(u.Path)
	}
	return strings.Contains(pathLower, "/login") ||
		strings.Contains(pathLower, "login.php") ||
		strings.Contains(pathLower, "takelogin")
}

func hasLoggedInMarker(raw string) bool {
	lower := strings.ToLower(raw)
	if containsAny(lower, defaultLoggedInMarkers) {
		return true
	}
	return hasVisibleLogoutControl(raw)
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
	return st == StatusSigned || st == StatusAlready || st == StatusLoggedIn || st == StatusVisited
}

func isFailureStatus(st string) bool {
	return st == StatusCookieExpired || st == StatusCloudflare || st == StatusCaptchaRequired || st == StatusFailed
}

func actionDisplayName(act string) string {
	if act == ActionLogin {
		return "模拟登录"
	}
	return "签到"
}

func inferResultAction(r SiteSignResult) string {
	if r.Action == ActionSignIn || r.Action == ActionLogin {
		return r.Action
	}
	if r.Status == StatusLoggedIn || r.Status == StatusVisited {
		return ActionLogin
	}
	return ActionSignIn
}

func buildNotifyText(summary *SignRunSummary) (string, string) {
	okTotal := summary.SignedCount + summary.AlreadyCount + summary.LoggedInCount + summary.VisitedCount
	failTotal := summary.FailedCount + summary.ExpiredCount + summary.CaptchaCount
	title := fmt.Sprintf("站点签到 / 保活汇总（正常 %d / 异常 %d）", okTotal, failTotal)
	if failTotal == 0 {
		title = fmt.Sprintf("站点签到 / 保活完成（%d 项正常）", okTotal)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "覆盖 %d 站（%d 项）：首次签到 %d · 今日已签 %d · 模拟登录 %d · 跳过 %d · 需验证码 %d · 凭据失效 %d · 失败 %d\n",
		summary.TotalSites,
		len(summary.Results),
		summary.SignedCount,
		summary.AlreadyCount,
		summary.LoggedInCount+summary.VisitedCount,
		summary.SkippedCount,
		summary.CaptchaCount,
		summary.ExpiredCount,
		summary.FailedCount,
	)

	// 优先列出需验证码与异常条目，再列出今日新签成功与模拟登录成功条目
	for _, r := range summary.Results {
		if r.Status == StatusCaptchaRequired {
			fmt.Fprintf(&b, "\n🔒 [需验证码] %s：%s", r.SiteName, r.Message)
		}
	}
	for _, r := range summary.Results {
		if isFailureStatus(r.Status) && r.Status != StatusCaptchaRequired {
			fmt.Fprintf(&b, "\n❌ [%s] %s：%s", actionDisplayName(inferResultAction(r)), r.SiteName, r.Message)
		}
	}
	for _, r := range summary.Results {
		if r.Status == StatusSigned || r.Status == StatusLoggedIn {
			fmt.Fprintf(&b, "\n✅ [%s] %s：%s", actionDisplayName(inferResultAction(r)), r.SiteName, r.Message)
		}
	}
	return title, strings.TrimSpace(b.String())
}
