package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func (p *DoubanSyncPlugin) handleAction(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	if req == nil {
		return pluginsdk.Fail("无效请求")
	}
	path := req.Action
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	switch {
	case path == "/status":
		if method != http.MethodGet {
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
		return p.handleStatus()
	case path == "/settings":
		if method == http.MethodGet {
			cfg, _ := p.snapshotState()
			return pluginsdk.OK(cfg)
		}
		if method == http.MethodPost || method == http.MethodPut {
			return p.handleUpdateSettings(ctx, req)
		}
		return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
	case path == "/run":
		if method != http.MethodPost {
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
		return p.handleRun(ctx, req)
	case path == "/history":
		switch method {
		case http.MethodGet:
			return p.handleHistory()
		case http.MethodDelete:
			return p.handleClearHistory()
		default:
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
	case path == "/history/delete":
		if method != http.MethodPost {
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
		return p.handleDeleteHistory(req)
	case path == "/debug/feed":
		if method != http.MethodGet {
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
		return p.handleDebugFeed(ctx, req)
	default:
		return pluginsdk.JSON(http.StatusNotFound, pluginsdk.APIResponse{Success: false, Message: "未知插件动作: " + path})
	}
}

func sortedHistory(history []HistoryRecord) []HistoryRecord {
	out := make([]HistoryRecord, len(history))
	copy(out, history)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].TimeUnix != out[j].TimeUnix {
			return out[i].TimeUnix > out[j].TimeUnix
		}
		return out[i].Time > out[j].Time
	})
	return out
}

func computeStats(history []HistoryRecord) map[string]any {
	subscribed, exists, subExists := 0, 0, 0
	for _, h := range history {
		switch h.Action {
		case "subscribe":
			subscribed++
		case "exist":
			exists++
		case "sub_exists":
			subExists++
		}
	}
	return map[string]any{
		"history_total": len(history),
		"subscribed":    subscribed,
		"exists":        exists,
		"sub_exists":    subExists,
	}
}

func (p *DoubanSyncPlugin) handleStatus() *pluginsdk.ActionResponse {
	cfg, history := p.snapshotState()
	p.mu.Lock()
	var lastRun *RunReport
	if p.state != nil {
		lastRun = p.state.LastRun
	}
	running := p.running
	p.mu.Unlock()
	history = sortedHistory(history)
	var last *RunReport
	if lastRun != nil {
		cp := *lastRun
		last = &cp
	}
	return pluginsdk.OK(map[string]any{
		"settings": cfg,
		"history":  history,
		"stats":    computeStats(history),
		"last_run": last,
		"running":  running,
		"version":  pluginVersion,
		"time":     time.Now().Format("2006-01-02 15:04:05"),
	})
}

func (p *DoubanSyncPlugin) handleHistory() *pluginsdk.ActionResponse {
	_, history := p.snapshotState()
	history = sortedHistory(history)
	return pluginsdk.OK(map[string]any{"items": history, "stats": computeStats(history)})
}

func (p *DoubanSyncPlugin) handleUpdateSettings(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var raw map[string]any
	if len(req.Body) > 0 {
		if err := req.DecodeJSON(&raw); err != nil {
			return pluginsdk.Fail("请求体解析失败: " + err.Error())
		}
	}
	cfg, _ := p.snapshotState()
	next := mergeConfigFromMap(cfg, raw)
	if err := ValidateCronExpr(next.Cron); err != nil {
		return pluginsdk.Fail("Cron 表达式无效: " + err.Error())
	}
	if _, err := ValidateDoubanUsers(next.Users); err != nil {
		return pluginsdk.Fail("豆瓣用户 ID 无效: " + err.Error())
	}
	clearHistory := next.Clear
	onlyOnce := next.OnlyOnce
	next.Clear = false
	next.OnlyOnce = false

	hostSynced := false
	if host := p.getHost(); host != nil {
		saveCtx := ctx
		if saveCtx == nil {
			saveCtx = context.Background()
		}
		if err := host.ConfigSave(saveCtx, configToMap(next)); err != nil {
			pluginsdk.LogWarn("同步豆瓣想看配置到宿主失败，仅保存本地状态", map[string]any{"error": err.Error()})
		} else {
			hostSynced = true
		}
	}

	p.mu.Lock()
	if p.state == nil {
		p.state = newState()
	}
	p.state.Settings = next
	p.state.HostConfigSynced = hostSynced
	if clearHistory {
		p.state.History = []HistoryRecord{}
	}
	err := saveState(p.dataDir, p.state)
	p.mu.Unlock()
	if err != nil {
		return pluginsdk.Fail("保存配置失败: " + err.Error())
	}
	triggered := false
	if onlyOnce {
		_, triggered = p.launchRun()
	}
	msg := "配置已保存"
	if triggered {
		msg = "配置已保存，已触发一次同步"
	} else if onlyOnce {
		msg = "配置已保存；已有同步任务运行中，未重复触发"
	}
	return pluginsdk.OK(map[string]any{
		"settings":  next,
		"triggered": triggered,
		"running":   p.isRunning(),
		"cleared":   clearHistory,
	}, msg)
}

func (p *DoubanSyncPlugin) handleRun(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	wait := strings.EqualFold(strings.TrimSpace(req.Query["wait"]), "1") || strings.EqualFold(strings.TrimSpace(req.Query["wait"]), "true")
	if !wait && len(req.Body) > 0 {
		var body struct {
			Wait bool `json:"wait"`
		}
		if err := req.DecodeJSON(&body); err == nil && body.Wait {
			wait = true
		}
	}
	done, started := p.launchRun()
	if !started {
		return pluginsdk.OK(map[string]any{"started": false, "running": true, "message": "已有同步任务运行中"})
	}
	if !wait {
		return pluginsdk.OK(map[string]any{"started": true, "running": true, "message": "已开始同步"})
	}
	select {
	case report := <-done:
		return pluginsdk.OK(map[string]any{"started": true, "running": false, "report": report})
	case <-ctx.Done():
		return pluginsdk.OK(map[string]any{"started": true, "running": true, "message": "同步仍在后台运行"})
	}
}

func (p *DoubanSyncPlugin) handleDeleteHistory(req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		MediaSource string `json:"media_source"`
		MediaID     string `json:"media_id"`
	}
	if err := req.DecodeJSON(&body); err != nil {
		return pluginsdk.Fail("请求体解析失败: " + err.Error())
	}
	mediaID := strings.TrimSpace(body.MediaID)
	if mediaID == "" {
		return pluginsdk.Fail("缺少 media_id")
	}
	source := strings.ToLower(strings.TrimSpace(body.MediaSource))
	p.mu.Lock()
	if p.state == nil {
		p.mu.Unlock()
		return pluginsdk.Fail("插件状态未初始化")
	}
	old := p.state.History
	kept := make([]HistoryRecord, 0, len(old))
	deleted := 0
	for _, h := range old {
		match := strings.TrimSpace(h.MediaID) == mediaID &&
			(source == "" || strings.ToLower(strings.TrimSpace(h.MediaSource)) == source)
		if match {
			deleted++
			continue
		}
		kept = append(kept, h)
	}
	p.state.History = kept
	err := saveState(p.dataDir, p.state)
	p.mu.Unlock()
	if err != nil {
		return pluginsdk.Fail("保存历史失败: " + err.Error())
	}
	kept = sortedHistory(kept)
	return pluginsdk.OK(map[string]any{"deleted": deleted, "items": kept, "stats": computeStats(kept)}, "已删除历史记录")
}

func (p *DoubanSyncPlugin) handleClearHistory() *pluginsdk.ActionResponse {
	p.mu.Lock()
	if p.state == nil {
		p.mu.Unlock()
		return pluginsdk.Fail("插件状态未初始化")
	}
	oldCount := len(p.state.History)
	p.state.History = []HistoryRecord{}
	err := saveState(p.dataDir, p.state)
	p.mu.Unlock()
	if err != nil {
		return pluginsdk.Fail("保存历史失败: " + err.Error())
	}
	return pluginsdk.OK(map[string]any{"cleared": oldCount, "items": []HistoryRecord{}, "stats": computeStats(nil)}, "已清空历史记录")
}

func (p *DoubanSyncPlugin) handleDebugFeed(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	uid := strings.TrimSpace(req.Query["user_id"])
	if uid == "" {
		return pluginsdk.Fail("缺少 user_id")
	}
	if err := ValidateDoubanUserID(uid); err != nil {
		return pluginsdk.Fail("豆瓣用户 ID 无效: " + err.Error())
	}
	host := p.getHost()
	if host == nil {
		return pluginsdk.Fail("宿主未连接")
	}
	cfg, _ := p.snapshotState()
	useProxy := cfg.UseProxy
	if v := strings.TrimSpace(req.Query["proxy"]); v != "" {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			useProxy = true
		case "0", "false", "no", "off":
			useProxy = false
		}
	}
	feedURL := fmt.Sprintf("https://www.douban.com/feed/people/%s/interests", url.PathEscape(uid))
	resp, err := host.FetchRSSFeed(ctx, pluginsdk.RSSFetchRequest{URL: feedURL, UseProxy: useProxy, TimeoutSec: 30})
	if err != nil {
		return pluginsdk.Fail("抓取 RSS 失败: " + err.Error())
	}
	if resp == nil {
		return pluginsdk.Fail("宿主返回空响应")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return pluginsdk.Fail(fmt.Sprintf("豆瓣 RSS 返回 HTTP %d", resp.StatusCode))
	}
	items, perr := parseDoubanFeed([]byte(resp.Body))
	if perr != nil {
		return pluginsdk.Fail("解析 RSS 失败: " + perr.Error())
	}
	preview := make([]map[string]any, 0, len(items))
	for i, it := range items {
		if i >= 30 {
			break
		}
		row := map[string]any{
			"title":     it.Title,
			"douban_id": it.DoubanID,
			"link":      it.Link,
			"nickname":  it.Nickname,
			"poster":    it.Poster,
		}
		if it.PubDate != nil {
			row["pub_date"] = it.PubDate.Format(time.RFC3339)
		}
		preview = append(preview, row)
	}
	return pluginsdk.OK(map[string]any{"user_id": uid, "total": len(items), "items": preview})
}
