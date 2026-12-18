package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	kvLatestResults = "latest_results"
	kvRunHistory    = "run_history"
	maxHistoryItems = 100
)

type autoSignInPlugin struct {
	mu      sync.RWMutex
	host    *pluginsdk.HostClient
	engine  *SignEngine
	cfg     AutoSignInConfig
	latest  map[int64]SiteSignResult
	history []SignRunSummary
	running atomic.Bool
}

func newAutoSignInPlugin() *autoSignInPlugin {
	return &autoSignInPlugin{
		cfg:    defaultConfig(),
		latest: make(map[int64]SiteSignResult),
	}
}

func (p *autoSignInPlugin) Manifest() pluginsdk.Manifest {
	return pluginsdk.Manifest{
		APIVersion:       1,
		Runtime:          "binary",
		ID:               "AutoSignIn",
		StorageNamespace: "AutoSignIn",
		Name:             "站点自动签到",
		Version:          "1.0.0",
		MinCoreVersion:   "1.0.4",
		Description:      "PT 站点每日自动签到与登录保活助手：通过宿主受控 SiteFetch 能力桥无缝复用主程序站点 Cookie、UA 与代理。",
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

func (p *autoSignInPlugin) Init(ctx context.Context, host *pluginsdk.HostClient, _ pluginsdk.InitRequest) (*pluginsdk.InitResponse, error) {
	p.mu.Lock()
	p.host = host
	p.engine = newSignEngine(host)
	p.mu.Unlock()

	p.loadPersistedState(ctx)

	p.mu.RLock()
	cfg := p.cfg
	p.mu.RUnlock()

	pluginsdk.LogInfo(fmt.Sprintf("AutoSignIn 初始化完成: enabled=%v cron=%q mode=%s", cfg.Enabled, cfg.Cron, cfg.SiteMode))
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
		Name:        "站点每日自动签到",
		Expr:        cfg.Cron,
		Description: "定时按配置策略执行 PT 站点签到与登录保活",
	}}
}

func (p *autoSignInPlugin) UISchema(_ context.Context) (*pluginsdk.UISchema, error) {
	return &pluginsdk.UISchema{
		SchemaVersion: "1",
		PluginID:      "AutoSignIn",
		Title:         "站点自动签到",
		Subtitle:      "受控宿主 SiteFetch 零泄露代理签到 · 自动识别 NexusPHP / TTG / 自定义规则",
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
	_, err := p.executeBatch(ctx, "cron", false)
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
			Force bool `json:"force"`
		}
		_ = req.DecodeJSON(&in)
		summary, err := p.executeBatch(ctx, "manual", in.Force)
		if err != nil {
			return pluginsdk.Fail(err.Error())
		}
		return pluginsdk.OK(summary, "签到任务已完成")
	case "/site/sign":
		var in struct {
			SiteID int64 `json:"site_id"`
		}
		if err := req.DecodeJSON(&in); err != nil || in.SiteID <= 0 {
			return pluginsdk.Fail("请提供有效的 site_id")
		}
		res, err := p.executeSingle(ctx, in.SiteID)
		if err != nil {
			return pluginsdk.Fail(err.Error())
		}
		return pluginsdk.OK(res, res.Message)
	case "/history/clear":
		p.mu.Lock()
		p.history = nil
		p.latest = make(map[int64]SiteSignResult)
		host := p.host
		p.mu.Unlock()
		if host != nil {
			_ = host.KVSet(ctx, kvLatestResults, map[string]SiteSignResult{})
			_ = host.KVSet(ctx, kvRunHistory, []SignRunSummary{})
		}
		return pluginsdk.OK(map[string]any{"cleared": true}, "已清空签到记录")
	default:
		return pluginsdk.Fail("未知动作路径: " + req.Action)
	}
}

func (p *autoSignInPlugin) handleOverview(ctx context.Context) *pluginsdk.ActionResponse {
	p.mu.RLock()
	cfg := p.cfg
	host := p.host
	latestCopy := make(map[int64]SiteSignResult, len(p.latest))
	for k, v := range p.latest {
		latestCopy[k] = v
	}
	historyCopy := append([]SignRunSummary(nil), p.history...)
	p.mu.RUnlock()

	var sites []pluginsdk.SiteSummary
	var sitesErr string
	if host != nil {
		list, err := host.ListSites(ctx)
		if err != nil {
			sitesErr = err.Error()
		} else {
			sites = list
		}
	}

	today := time.Now().Format("2006-01-02")
	targets := filterTargetSites(sites, cfg)
	targetSet := make(map[int64]struct{}, len(targets))
	for _, s := range targets {
		targetSet[s.ID] = struct{}{}
	}

	todayOK, todayFail := 0, 0
	type siteRowView struct {
		pluginsdk.SiteSummary
		Targeted bool            `json:"targeted"`
		Latest   *SiteSignResult `json:"latest,omitempty"`
	}
	rows := make([]siteRowView, 0, len(sites))
	for _, s := range sites {
		if s.Public {
			continue
		}
		_, targeted := targetSet[s.ID]
		var latestPtr *SiteSignResult
		if rec, ok := latestCopy[s.ID]; ok {
			cp := rec
			latestPtr = &cp
			if rec.SignedDate == today {
				if isSuccessStatus(rec.Status) {
					todayOK++
				} else if rec.Status == StatusCookieExpired || rec.Status == StatusCloudflare || rec.Status == StatusFailed {
					todayFail++
				}
			}
		}
		rows = append(rows, siteRowView{
			SiteSummary: s,
			Targeted:    targeted,
			Latest:      latestPtr,
		})
	}

	return pluginsdk.OK(map[string]any{
		"config":        cfg,
		"running":       p.running.Load(),
		"today":         today,
		"sites":         rows,
		"sites_error":   sitesErr,
		"history":       historyCopy,
		"kpi": map[string]any{
			"total_private_sites": len(rows),
			"targeted_sites":      len(targets),
			"today_ok":            todayOK,
			"today_fail":          todayFail,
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
	pluginsdk.LogInfo(fmt.Sprintf("AutoSignIn 配置已更新: enabled=%v cron=%q mode=%s custom_rules=%d",
		normalized.Enabled, normalized.Cron, normalized.SiteMode, len(normalized.CustomRules)))
	return pluginsdk.OK(normalized, "配置已保存")
}

func (p *autoSignInPlugin) executeBatch(ctx context.Context, trigger string, force bool) (*SignRunSummary, error) {
	if !p.running.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("已有签到任务正在运行中，请稍后再试")
	}
	defer p.running.Store(false)

	p.mu.RLock()
	cfg := p.cfg
	engine := p.engine
	host := p.host
	latestCopy := make(map[int64]SiteSignResult, len(p.latest))
	for k, v := range p.latest {
		latestCopy[k] = v
	}
	p.mu.RUnlock()

	if engine == nil {
		return nil, fmt.Errorf("签到引擎尚未初始化")
	}
	summary, err := engine.RunBatch(ctx, cfg, latestCopy, trigger, force)
	if err != nil {
		return nil, err
	}

	p.recordSummary(ctx, summary, cfg.CleanDays)

	if cfg.Notify && host != nil && summary.TotalSites > 0 {
		failTotal := summary.FailedCount + summary.ExpiredCount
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
	pluginsdk.LogInfo(fmt.Sprintf("站点签到完成 [%s]: total=%d signed=%d already=%d visited=%d expired=%d failed=%d skipped=%d",
		trigger, summary.TotalSites, summary.SignedCount, summary.AlreadyCount, summary.VisitedCount, summary.ExpiredCount, summary.FailedCount, summary.SkippedCount))
	return summary, nil
}

func (p *autoSignInPlugin) executeSingle(ctx context.Context, siteID int64) (*SiteSignResult, error) {
	p.mu.RLock()
	cfg := p.cfg
	engine := p.engine
	host := p.host
	p.mu.RUnlock()

	if engine == nil || host == nil {
		return nil, fmt.Errorf("签到引擎尚未初始化")
	}
	sites, err := host.ListSites(ctx)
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

	res := engine.SignOne(ctx, *target, cfg)
	now := time.Now().Format(time.RFC3339)
	summary := &SignRunSummary{
		RunID:      fmt.Sprintf("single-%d", time.Now().UnixNano()),
		Trigger:    "single",
		StartedAt:  now,
		FinishedAt: now,
		DurationMs: res.DurationMs,
		TotalSites: 1,
		Results:    []SiteSignResult{res},
	}
	switch res.Status {
	case StatusSigned:
		summary.SignedCount = 1
	case StatusAlready:
		summary.AlreadyCount = 1
	case StatusVisited:
		summary.VisitedCount = 1
	case StatusCookieExpired:
		summary.ExpiredCount = 1
	default:
		summary.FailedCount = 1
	}
	p.recordSummary(ctx, summary, cfg.CleanDays)
	return &res, nil
}

func (p *autoSignInPlugin) recordSummary(ctx context.Context, summary *SignRunSummary, cleanDays int) {
	p.mu.Lock()
	for _, r := range summary.Results {
		if r.Status == StatusSkipped {
			continue
		}
		p.latest[r.SiteID] = r
	}
	p.history = append([]SignRunSummary{*summary}, p.history...)
	cutoff := time.Now().AddDate(0, 0, -cleanDays)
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
		latestToSave[fmt.Sprintf("%d", id)] = rec
	}
	historyToSave := append([]SignRunSummary(nil), p.history...)
	host := p.host
	p.mu.Unlock()

	if host != nil {
		_ = host.KVSet(ctx, kvLatestResults, latestToSave)
		_ = host.KVSet(ctx, kvRunHistory, historyToSave)
	}
}

func (p *autoSignInPlugin) loadPersistedState(ctx context.Context) {
	p.mu.RLock()
	host := p.host
	p.mu.RUnlock()
	if host == nil {
		return
	}

	if rawCfg, err := host.ConfigGet(ctx); err == nil && len(rawCfg) > 0 {
		if b, merr := json.Marshal(rawCfg); merr == nil {
			cfg := defaultConfig()
			if uerr := json.Unmarshal(b, &cfg); uerr == nil {
				if norm, verr := normalizeAndValidateConfig(cfg); verr == nil {
					p.mu.Lock()
					p.cfg = norm
					p.mu.Unlock()
				}
			}
		}
	}

	var savedLatest map[string]SiteSignResult
	if ok, err := host.KVGet(ctx, kvLatestResults, &savedLatest); err == nil && ok {
		p.mu.Lock()
		for _, rec := range savedLatest {
			if rec.SiteID > 0 {
				p.latest[rec.SiteID] = rec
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

func structToMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}
