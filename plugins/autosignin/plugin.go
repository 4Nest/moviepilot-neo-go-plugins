package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	pluginVersion = "1.2.3"

	kvLatestResults       = "latest_results"
	kvLatestActionResults = "latest_action_results"
	kvRunHistory          = "run_history"
	maxHistoryItems       = 100
)

type persistedActionLatest struct {
	SignIn map[string]SiteSignResult `json:"signin,omitempty"`
	Login  map[string]SiteSignResult `json:"login,omitempty"`
}

type autoSignInPlugin struct {
	mu           sync.RWMutex
	host         *pluginsdk.HostClient
	engine       *SignEngine
	cfg          AutoSignInConfig
	latest       map[int64]SiteSignResult
	latestSignIn map[int64]SiteSignResult
	latestLogin  map[int64]SiteSignResult
	history      []SignRunSummary
	running      atomic.Bool
}

func newAutoSignInPlugin() *autoSignInPlugin {
	return &autoSignInPlugin{
		cfg:          defaultConfig(),
		latest:       make(map[int64]SiteSignResult),
		latestSignIn: make(map[int64]SiteSignResult),
		latestLogin:  make(map[int64]SiteSignResult),
	}
}

func (p *autoSignInPlugin) Manifest() pluginsdk.Manifest {
	return pluginsdk.Manifest{
		APIVersion:       1,
		Runtime:          "binary",
		ID:               "AutoSignIn",
		StorageNamespace: "AutoSignIn",
		Name:             "站点自动签到",
		Version:          pluginVersion,
		MinCoreVersion:   "1.0.4",
		Description:      "PT 站点每日自动签到与模拟登录保活助手：支持每站独立勾选「签到」与「模拟登录」，通过宿主受控 SiteFetch 能力桥无缝复用主程序站点 Cookie、API Key、UA 与代理。",
		Binary:           "autosignin",
		Permissions: []string{
			pluginsdk.PermConfigRead,
			pluginsdk.PermConfigWrite,
			pluginsdk.PermKVRead,
			pluginsdk.PermKVWrite,
			pluginsdk.PermSiteRead,
			pluginsdk.PermSiteFetch,
			pluginsdk.PermNotifySend,
			pluginsdk.PermUIESM,
		},
	}
}

func (p *autoSignInPlugin) Init(ctx context.Context, host *pluginsdk.HostClient, req pluginsdk.InitRequest) (*pluginsdk.InitResponse, error) {
	p.mu.Lock()
	p.host = host
	p.engine = newSignEngine(host)
	p.mu.Unlock()

	p.loadPersistedState(ctx, req.Config)

	p.mu.RLock()
	cfg := p.cfg
	p.mu.RUnlock()

	pluginsdk.LogInfo(fmt.Sprintf("AutoSignIn v%s 初始化完成: enabled=%v cron=%q mode=%s policies=%d",
		pluginVersion, cfg.Enabled, cfg.Cron, cfg.SiteMode, len(cfg.SitePolicies)))
	return &pluginsdk.InitResponse{
		OK:         true,
		Enabled:    cfg.Enabled,
		SidebarNav: p.sidebarNav(),
		CronJobs:   p.cronJobs(cfg),
	}, nil
}

func (p *autoSignInPlugin) Stop(_ context.Context) error {
	return nil
}

func (p *autoSignInPlugin) RuntimeStatus(_ context.Context) (bool, []pluginsdk.SidebarNavItem, []pluginsdk.CronJobSpec) {
	p.mu.RLock()
	cfg := p.cfg
	p.mu.RUnlock()
	return cfg.Enabled, p.sidebarNav(), p.cronJobs(cfg)
}

func (p *autoSignInPlugin) sidebarNav() []pluginsdk.SidebarNavItem {
	return []pluginsdk.SidebarNavItem{{
		NavKey:     "main",
		Title:      "站点签到",
		Icon:       "calendar-check",
		Section:    "automation",
		Permission: "manage",
		Order:      35,
	}}
}

func (p *autoSignInPlugin) cronJobs(cfg AutoSignInConfig) []pluginsdk.CronJobSpec {
	if !cfg.Enabled {
		return nil
	}
	return []pluginsdk.CronJobSpec{{
		ID:          CronJobDailySign,
		Name:        "站点每日自动签到与模拟登录",
		Expr:        cfg.Cron,
		Description: "按每站独立策略定时执行 PT 站点签到与模拟登录保活",
	}}
}

func (p *autoSignInPlugin) UISchema(_ context.Context) (*pluginsdk.UISchema, error) {
	return &pluginsdk.UISchema{
		SchemaVersion: "1",
		PluginID:      "AutoSignIn",
		Title:         "站点自动签到",
		Subtitle:      "受控宿主 SiteFetch 零泄露代理 · 签到与模拟登录双模式分控",
		RenderMode:    "esm",
		ESMEntry:      "ui/dist/index.mjs",
	}, nil
}

func (p *autoSignInPlugin) OnCron(ctx context.Context, jobID string) error {
	if jobID != CronJobDailySign {
		return nil
	}
	p.mu.RLock()
	enabled := p.cfg.Enabled
	p.mu.RUnlock()
	if !enabled {
		return nil
	}
	pluginsdk.LogInfo("定时任务触发 [cron]: job="+jobID, map[string]any{"job_id": jobID, "trigger": "cron"})
	_, err := p.executeBatch(ctx, "cron", RunModeAuto, false)
	if err != nil {
		pluginsdk.LogWarn(fmt.Sprintf("定时任务执行失败 [cron]: %v", err), map[string]any{"job_id": jobID, "trigger": "cron"})
	}
	return err
}

func (p *autoSignInPlugin) HandleAction(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	switch req.Action {
	case "/overview":
		return p.handleOverview(ctx)
	case "/config":
		if strings.EqualFold(req.Method, "POST") {
			return p.handleSaveConfig(ctx, req)
		}
		p.mu.RLock()
		cfg := p.cfg
		p.mu.RUnlock()
		return pluginsdk.OK(cfg)
	case "/run":
		var in struct {
			Force bool   `json:"force"`
			Mode  string `json:"mode"` // auto | signin | login（默认 auto）
		}
		_ = req.DecodeJSON(&in)
		mode, err := normalizeRunMode(in.Mode, RunModeAuto)
		if err != nil {
			return pluginsdk.Fail(err.Error())
		}
		summary, err := p.executeBatch(ctx, "manual", mode, in.Force)
		if err != nil {
			return pluginsdk.Fail(err.Error())
		}
		msg := "任务已完成"
		switch mode {
		case RunModeSignIn:
			msg = "批量签到已完成"
		case RunModeLogin:
			msg = "批量模拟登录已完成"
		default:
			msg = "批量签到与模拟登录已完成"
		}
		return pluginsdk.OK(summary, msg)
	case "/site/sign", "/site/run":
		var in struct {
			SiteID int64  `json:"site_id"`
			Mode   string `json:"mode"` // signin | login | auto（默认 signin 兼容旧调用）
		}
		if err := req.DecodeJSON(&in); err != nil || in.SiteID <= 0 {
			return pluginsdk.Fail("请提供有效的 site_id")
		}
		mode, err := normalizeRunMode(in.Mode, RunModeSignIn)
		if err != nil {
			return pluginsdk.Fail(err.Error())
		}
		res, err := p.executeSingle(ctx, in.SiteID, mode)
		if err != nil {
			return pluginsdk.Fail(err.Error())
		}
		return pluginsdk.OK(res, res.Message)
	case "/history/clear":
		p.mu.Lock()
		p.history = nil
		p.latest = make(map[int64]SiteSignResult)
		p.latestSignIn = make(map[int64]SiteSignResult)
		p.latestLogin = make(map[int64]SiteSignResult)
		host := p.host
		p.mu.Unlock()
		if host != nil {
			_ = host.KVSet(ctx, kvLatestResults, map[string]SiteSignResult{})
			_ = host.KVSet(ctx, kvLatestActionResults, persistedActionLatest{})
			_ = host.KVSet(ctx, kvRunHistory, []SignRunSummary{})
		}
		return pluginsdk.OK(map[string]any{"cleared": true}, "已清空执行记录")
	default:
		return pluginsdk.Fail("未知动作路径: " + req.Action)
	}
}

func (p *autoSignInPlugin) handleOverview(ctx context.Context) *pluginsdk.ActionResponse {
	p.mu.RLock()
	cfg := p.cfg
	engine := p.engine
	latestCopy := cloneResultMap(p.latest)
	latestSignInCopy := cloneResultMap(p.latestSignIn)
	latestLoginCopy := cloneResultMap(p.latestLogin)
	historyCopy := append([]SignRunSummary(nil), p.history...)
	p.mu.RUnlock()

	var sites []pluginsdk.SiteSummary
	var sitesErr string
	if engine != nil && engine.fetcher != nil {
		list, err := engine.fetcher.ListSites(ctx)
		if err != nil {
			sitesErr = err.Error()
		} else {
			sites = list
		}
	}

	now := time.Now()
	if engine != nil && engine.nowFn != nil {
		now = engine.nowFn()
	}
	today := now.Format("2006-01-02")

	todayOK, todaySignInOK, todayLoginOK, todayFail, todayCaptcha := 0, 0, 0, 0, 0
	targetedCount, signInEnabledCount, loginEnabledCount := 0, 0, 0

	type siteRowView struct {
		pluginsdk.SiteSummary
		SiteToday    string          `json:"site_today,omitempty"`
		Policy       SitePolicy      `json:"policy"`
		Targeted     bool            `json:"targeted"`
		Latest       *SiteSignResult `json:"latest,omitempty"`
		LatestSignIn *SiteSignResult `json:"latest_signin,omitempty"`
		LatestLogin  *SiteSignResult `json:"latest_login,omitempty"`
	}
	rows := make([]siteRowView, 0, len(sites))
	for _, s := range sites {
		if s.Public {
			continue
		}
		siteToday := siteCalendarDate(s, now)
		policy := resolveSitePolicy(s.ID, cfg)
		targeted := s.Enabled && (policy.SignIn || policy.Login)
		if s.Enabled {
			if targeted {
				targetedCount++
			}
			if policy.SignIn {
				signInEnabledCount++
			}
			if policy.Login {
				loginEnabledCount++
			}
		}

		var latestPtr, signInPtr, loginPtr *SiteSignResult
		if rec, ok := latestCopy[s.ID]; ok {
			cp := rec
			latestPtr = &cp
		}
		if rec, ok := latestSignInCopy[s.ID]; ok {
			cp := rec
			signInPtr = &cp
		}
		if rec, ok := latestLoginCopy[s.ID]; ok {
			cp := rec
			loginPtr = &cp
		}

		// 今日统计：按站点归属时区自然日计算今日正常与今日异常，同时统计分动作成功与需验证码数量
		siteHasTodayOK := false
		siteHasTodayFail := false
		siteHasTodayCaptcha := false
		if signInPtr != nil && signInPtr.SignedDate == siteToday {
			if isSuccessStatus(signInPtr.Status) {
				todaySignInOK++
				siteHasTodayOK = true
			} else if isFailureStatus(signInPtr.Status) {
				siteHasTodayFail = true
				if signInPtr.Status == StatusCaptchaRequired {
					siteHasTodayCaptcha = true
				}
			}
		}
		if loginPtr != nil && loginPtr.SignedDate == siteToday {
			if isSuccessStatus(loginPtr.Status) {
				todayLoginOK++
				siteHasTodayOK = true
			} else if isFailureStatus(loginPtr.Status) {
				siteHasTodayFail = true
				if loginPtr.Status == StatusCaptchaRequired {
					siteHasTodayCaptcha = true
				}
			}
		}
		// 兼容仅有旧版 latest 的记录
		if signInPtr == nil && loginPtr == nil && latestPtr != nil && latestPtr.SignedDate == siteToday {
			if isSuccessStatus(latestPtr.Status) {
				siteHasTodayOK = true
			} else if isFailureStatus(latestPtr.Status) {
				siteHasTodayFail = true
				if latestPtr.Status == StatusCaptchaRequired {
					siteHasTodayCaptcha = true
				}
			}
		}
		if siteHasTodayCaptcha {
			todayCaptcha++
		}
		if siteHasTodayFail {
			todayFail++
		} else if siteHasTodayOK {
			todayOK++
		}

		rows = append(rows, siteRowView{
			SiteSummary:  s,
			SiteToday:    siteToday,
			Policy:       policy,
			Targeted:     targeted,
			Latest:       latestPtr,
			LatestSignIn: signInPtr,
			LatestLogin:  loginPtr,
		})
	}

	return pluginsdk.OK(map[string]any{
		"config":      cfg,
		"running":     p.running.Load(),
		"today":       today,
		"sites":       rows,
		"sites_error": sitesErr,
		"history":     historyCopy,
		"kpi": map[string]any{
			"total_private_sites":  len(rows),
			"targeted_sites":       targetedCount,
			"signin_enabled_sites": signInEnabledCount,
			"login_enabled_sites":  loginEnabledCount,
			"today_ok":             todayOK,
			"today_signin_ok":      todaySignInOK,
			"today_login_ok":       todayLoginOK,
			"today_fail":           todayFail,
			"today_captcha":        todayCaptcha,
		},
	})
}

func (p *autoSignInPlugin) handleSaveConfig(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var incoming AutoSignInConfig
	if err := req.DecodeJSON(&incoming); err != nil {
		return pluginsdk.Fail("配置格式错误: " + err.Error())
	}
	normalized, err := normalizeAndValidateConfig(incoming)
	if err != nil {
		return pluginsdk.Fail(err.Error())
	}

	p.mu.Lock()
	p.cfg = normalized
	host := p.host
	p.mu.Unlock()

	if host != nil {
		rawMap := structToMap(normalized)
		if err := host.ConfigSave(ctx, rawMap); err != nil {
			return pluginsdk.Fail("保存配置失败: " + err.Error())
		}
	}
	pluginsdk.LogInfo(fmt.Sprintf("AutoSignIn 配置已更新: enabled=%v cron=%q mode=%s policies=%d custom_rules=%d",
		normalized.Enabled, normalized.Cron, normalized.SiteMode, len(normalized.SitePolicies), len(normalized.CustomRules)))
	return pluginsdk.OK(normalized, "配置已保存")
}

func withBudgetIfAbsent(ctx context.Context, budget time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline || budget <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, budget)
}

func (p *autoSignInPlugin) executeBatch(ctx context.Context, trigger string, mode string, force bool) (*SignRunSummary, error) {
	if !p.running.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("已有签到/模拟登录任务正在运行中，请稍后再试")
	}
	defer p.running.Store(false)

	p.mu.RLock()
	cfg := p.cfg
	engine := p.engine
	host := p.host
	latestSignInCopy := cloneResultMap(p.latestSignIn)
	latestLoginCopy := cloneResultMap(p.latestLogin)
	p.mu.RUnlock()

	if engine == nil {
		return nil, fmt.Errorf("签到引擎尚未初始化")
	}
	pluginsdk.LogInfo(fmt.Sprintf("开始批量执行 [%s/%s]: force=%v", trigger, mode, force), map[string]any{
		"trigger": trigger,
		"mode":    mode,
		"force":   force,
	})
	runCtx, cancel := withBudgetIfAbsent(ctx, 9*time.Minute)
	defer cancel()
	summary, err := engine.RunBatch(runCtx, cfg, latestSignInCopy, latestLoginCopy, trigger, mode, force)
	if err != nil {
		pluginsdk.LogWarn(fmt.Sprintf("批量任务中止 [%s/%s]: %v", trigger, mode, err), map[string]any{
			"trigger": trigger,
			"mode":    mode,
		})
		return nil, err
	}

	p.recordSummary(ctx, summary, cfg.CleanDays)

	if cfg.Notify && host != nil && len(summary.Results) > 0 {
		failTotal := summary.FailedCount + summary.ExpiredCount + summary.CaptchaCount
		if !cfg.NotifyOnFailureOnly || failTotal > 0 {
			title, text := buildNotifyText(summary)
			if _, nerr := host.SendMessage(ctx, pluginsdk.NotifyMessageRequest{
				Title: title,
				Text:  text,
			}); nerr != nil {
				pluginsdk.LogWarn(fmt.Sprintf("发送签到汇总通知失败: %v", nerr))
			}
		}
	}
	pluginsdk.LogInfo(fmt.Sprintf("站点任务完成 [%s/%s]: sites=%d tasks=%d signed=%d already=%d logged_in=%d captcha=%d expired=%d failed=%d skipped=%d",
		trigger, summary.Mode, summary.TotalSites, len(summary.Results), summary.SignedCount, summary.AlreadyCount,
		summary.LoggedInCount, summary.CaptchaCount, summary.ExpiredCount, summary.FailedCount, summary.SkippedCount))
	return summary, nil
}

func (p *autoSignInPlugin) executeSingle(ctx context.Context, siteID int64, mode string) (*SingleSiteRunResult, error) {
	normMode, err := normalizeRunMode(mode, RunModeSignIn)
	if err != nil {
		return nil, err
	}

	p.mu.RLock()
	cfg := p.cfg
	engine := p.engine
	p.mu.RUnlock()

	if engine == nil || engine.fetcher == nil {
		return nil, fmt.Errorf("签到引擎尚未初始化")
	}
	sites, err := engine.fetcher.ListSites(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取站点列表失败: %w", err)
	}
	var target *pluginsdk.SiteSummary
	for i := range sites {
		if sites[i].ID == siteID {
			target = &sites[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("站点 ID=%d 不存在", siteID)
	}

	var actions []string
	switch normMode {
	case RunModeSignIn:
		actions = []string{ActionSignIn}
	case RunModeLogin:
		actions = []string{ActionLogin}
	case RunModeAuto:
		policy := resolveSitePolicy(target.ID, cfg)
		if policy.SignIn {
			actions = append(actions, ActionSignIn)
		}
		if policy.Login {
			actions = append(actions, ActionLogin)
		}
		if len(actions) == 0 {
			return nil, fmt.Errorf("站点「%s」未启用签到或模拟登录策略，请先勾选或直接点单动作按钮", target.Name)
		}
	}

	started := engine.nowFn()
	runCtx, cancel := withBudgetIfAbsent(ctx, 45*time.Second)
	defer cancel()
	results := make([]SiteSignResult, 0, len(actions))
	var totalDuration int64
	for _, act := range actions {
		var r SiteSignResult
		if act == ActionLogin {
			r = engine.LoginOne(runCtx, *target, cfg)
		} else {
			r = engine.SignOne(runCtx, *target, cfg)
		}
		logSiteSignResult("single", r)
		totalDuration += r.DurationMs
		results = append(results, r)
	}
	finished := engine.nowFn()

	summary := &SignRunSummary{
		RunID:      fmt.Sprintf("single-%d", finished.UnixNano()),
		Trigger:    "single",
		Mode:       normMode,
		StartedAt:  started.Format(time.RFC3339),
		FinishedAt: finished.Format(time.RFC3339),
		DurationMs: totalDuration,
		TotalSites: 1,
		TotalTasks: len(results),
		Results:    results,
	}
	tallySummaryCounts(summary)
	p.recordSummary(ctx, summary, cfg.CleanDays)

	if len(results) == 1 {
		return &SingleSiteRunResult{
			SiteSignResult: results[0],
			Mode:           normMode,
			Results:        results,
		}, nil
	}

	// 双动作（auto）组合响应：绝不互相吞错，汇总两条结果并在 Results 完整返回
	combined := results[0]
	combined.DurationMs = totalDuration
	combined.UpdatedAt = finished.Format(time.RFC3339)
	parts := make([]string, 0, len(results))
	var firstFailure *SiteSignResult
	for i := range results {
		r := results[i]
		parts = append(parts, fmt.Sprintf("[%s] %s", actionDisplayName(r.Action), r.Message))
		if isFailureStatus(r.Status) && firstFailure == nil {
			cp := r
			firstFailure = &cp
		}
	}
	if firstFailure != nil {
		combined.Status = firstFailure.Status
	}
	combined.Message = strings.Join(parts, "；")
	return &SingleSiteRunResult{
		SiteSignResult: combined,
		Mode:           normMode,
		Results:        results,
	}, nil
}

func (p *autoSignInPlugin) recordSummary(ctx context.Context, summary *SignRunSummary, cleanDays int) {
	p.mu.Lock()
	for _, r := range summary.Results {
		if r.Status == StatusSkipped {
			continue
		}
		act := inferResultAction(r)
		r.Action = act
		p.latest[r.SiteID] = r
		if act == ActionLogin {
			p.latestLogin[r.SiteID] = r
		} else {
			p.latestSignIn[r.SiteID] = r
		}
	}
	p.history = append([]SignRunSummary{*summary}, p.history...)
	cutoff := time.Now().AddDate(0, 0, -cleanDays)
	if p.engine != nil && p.engine.nowFn != nil {
		cutoff = p.engine.nowFn().AddDate(0, 0, -cleanDays)
	}
	kept := make([]SignRunSummary, 0, len(p.history))
	for _, h := range p.history {
		if len(kept) >= maxHistoryItems {
			break
		}
		if ts, err := time.Parse(time.RFC3339, h.StartedAt); err == nil && ts.Before(cutoff) {
			continue
		}
		kept = append(kept, h)
	}
	p.history = kept

	latestToSave := make(map[string]SiteSignResult, len(p.latest))
	for id, rec := range p.latest {
		latestToSave[sitePolicyKey(id)] = rec
	}
	actionLatestToSave := persistedActionLatest{
		SignIn: make(map[string]SiteSignResult, len(p.latestSignIn)),
		Login:  make(map[string]SiteSignResult, len(p.latestLogin)),
	}
	for id, rec := range p.latestSignIn {
		actionLatestToSave.SignIn[sitePolicyKey(id)] = rec
	}
	for id, rec := range p.latestLogin {
		actionLatestToSave.Login[sitePolicyKey(id)] = rec
	}
	historyToSave := append([]SignRunSummary(nil), p.history...)
	host := p.host
	p.mu.Unlock()

	if host != nil {
		kvCtx, kvCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer kvCancel()
		_ = host.KVSet(kvCtx, kvLatestResults, latestToSave)
		_ = host.KVSet(kvCtx, kvLatestActionResults, actionLatestToSave)
		_ = host.KVSet(kvCtx, kvRunHistory, historyToSave)
	}
}

func (p *autoSignInPlugin) loadPersistedState(ctx context.Context, initCfg map[string]any) {
	p.mu.RLock()
	host := p.host
	p.mu.RUnlock()

	var rawCfg map[string]any
	if host != nil {
		cfgFromHost, err := host.ConfigGet(ctx)
		if err != nil {
			pluginsdk.LogWarn(fmt.Sprintf("读取持久化配置失败，将尝试使用初始化配置: %v", err))
		} else if len(cfgFromHost) > 0 {
			rawCfg = cfgFromHost
		}
	}
	if len(rawCfg) == 0 && len(initCfg) > 0 {
		rawCfg = initCfg
	}
	if len(rawCfg) > 0 {
		if norm, err := decodeRawConfig(rawCfg); err != nil {
			pluginsdk.LogWarn(fmt.Sprintf("解析持久化配置失败，已回退默认配置: %v", err))
		} else {
			p.mu.Lock()
			p.cfg = norm
			p.mu.Unlock()
		}
	}
	if host == nil {
		return
	}

	var savedLatest map[string]SiteSignResult
	if ok, err := host.KVGet(ctx, kvLatestResults, &savedLatest); err == nil && ok {
		p.mu.Lock()
		p.restoreLegacyLatestLocked(savedLatest)
		p.mu.Unlock()
	}

	var savedActionLatest persistedActionLatest
	if ok, err := host.KVGet(ctx, kvLatestActionResults, &savedActionLatest); err == nil && ok {
		p.mu.Lock()
		for _, rec := range savedActionLatest.SignIn {
			if rec.SiteID > 0 {
				rec.Action = ActionSignIn
				p.latestSignIn[rec.SiteID] = rec
				if _, exists := p.latest[rec.SiteID]; !exists {
					p.latest[rec.SiteID] = rec
				}
			}
		}
		for _, rec := range savedActionLatest.Login {
			if rec.SiteID > 0 {
				rec.Action = ActionLogin
				p.latestLogin[rec.SiteID] = rec
				if _, exists := p.latest[rec.SiteID]; !exists {
					p.latest[rec.SiteID] = rec
				}
			}
		}
		p.mu.Unlock()
	}

	var savedHistory []SignRunSummary
	if ok, err := host.KVGet(ctx, kvRunHistory, &savedHistory); err == nil && ok {
		p.mu.Lock()
		p.history = savedHistory
		p.mu.Unlock()
	}
}

// restoreLegacyLatestLocked 从 v1.0.0 的 latest_results 映射无损恢复分动作状态。
func (p *autoSignInPlugin) restoreLegacyLatestLocked(saved map[string]SiteSignResult) {
	for _, rec := range saved {
		if rec.SiteID <= 0 {
			continue
		}
		act := inferResultAction(rec)
		rec.Action = act
		p.latest[rec.SiteID] = rec
		if act == ActionLogin {
			p.latestLogin[rec.SiteID] = rec
		} else {
			p.latestSignIn[rec.SiteID] = rec
		}
	}
}

func decodeRawConfig(rawCfg map[string]any) (AutoSignInConfig, error) {
	b, err := json.Marshal(rawCfg)
	if err != nil {
		return defaultConfig(), err
	}
	var rawMap map[string]any
	_ = json.Unmarshal(b, &rawMap)

	cfg := defaultConfig()
	if err := json.Unmarshal(b, &cfg); err != nil {
		// 兼容旧版 Python 配置中存在非标准字段类型时尽力保留迁移结果
		if !hasLegacyPythonSiteKeys(rawMap) {
			return defaultConfig(), err
		}
		pluginsdk.LogWarn(fmt.Sprintf("旧版配置存在非标准字段类型，将按兼容模式迁移站点策略: %v", err))
	}
	migrated := migrateLegacyPythonSiteConfig(rawMap, &cfg)
	if migrated && strings.TrimSpace(cfg.Cron) != "" && validateFiveFieldCron(cfg.Cron) != nil {
		pluginsdk.LogWarn(fmt.Sprintf("旧版配置 Cron 表达式 %q 非标准 5 段格式，已重置为默认 \"0 8 * * *\" 以保留站点策略", cfg.Cron))
		cfg.Cron = "0 8 * * *"
	}
	return normalizeAndValidateConfig(cfg)
}

func hasLegacyPythonSiteKeys(rawCfg map[string]any) bool {
	if len(rawCfg) == 0 {
		return false
	}
	_, hasSign := rawCfg["sign_sites"]
	_, hasLogin := rawCfg["login_sites"]
	return hasSign || hasLogin
}

// migrateLegacyPythonSiteConfig 兼容从旧版 Python MoviePilot 迁移过来的 sign_sites / login_sites 字段：
// 仅当持久化配置中尚未出现非空新版 site_policies / selected_sites / site_mode 时生效，防止全量私站被按 site_mode=all 误执行。
func migrateLegacyPythonSiteConfig(rawCfg map[string]any, cfg *AutoSignInConfig) bool {
	if len(rawCfg) == 0 || cfg == nil {
		return false
	}
	valPolicies, okPolicies := rawCfg["site_policies"]
	hasPolicies := okPolicies && valPolicies != nil
	valSelected, okSelected := rawCfg["selected_sites"]
	hasSelected := okSelected && valSelected != nil
	rawMode, hasMode := rawCfg["site_mode"]
	modeSet := hasMode && rawMode != nil && strings.TrimSpace(fmt.Sprint(rawMode)) != ""
	if hasPolicies || hasSelected || modeSet {
		return false
	}
	rawSign, hasSign := rawCfg["sign_sites"]
	rawLogin, hasLogin := rawCfg["login_sites"]
	if (!hasSign || rawSign == nil) && (!hasLogin || rawLogin == nil) {
		return false
	}

	if cfg.SitePolicies == nil {
		cfg.SitePolicies = map[string]SitePolicy{}
	}
	for _, id := range parseLegacySiteIDList(rawSign) {
		k := sitePolicyKey(id)
		pol := cfg.SitePolicies[k]
		pol.SignIn = true
		cfg.SitePolicies[k] = pol
	}
	for _, id := range parseLegacySiteIDList(rawLogin) {
		k := sitePolicyKey(id)
		pol := cfg.SitePolicies[k]
		pol.Login = true
		cfg.SitePolicies[k] = pol
	}
	cfg.SiteMode = SiteModeInclude
	return true
}

func parseLegacySiteIDList(raw any) []int64 {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	out := make([]int64, 0, len(items))
	for _, item := range items {
		switch tv := item.(type) {
		case float64:
			if tv > 0 && tv == float64(int64(tv)) {
				out = append(out, int64(tv))
			}
		case int:
			if tv > 0 {
				out = append(out, int64(tv))
			}
		case int64:
			if tv > 0 {
				out = append(out, tv)
			}
		case json.Number:
			if n, err := tv.Int64(); err == nil && n > 0 {
				out = append(out, n)
			}
		case string:
			if n, err := strconv.ParseInt(strings.TrimSpace(tv), 10, 64); err == nil && n > 0 {
				out = append(out, n)
			}
		}
	}
	return out
}

func cloneResultMap(in map[int64]SiteSignResult) map[int64]SiteSignResult {
	out := make(map[int64]SiteSignResult, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func structToMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}
