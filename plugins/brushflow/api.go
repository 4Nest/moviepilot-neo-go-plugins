package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func (p *BrushFlowPlugin) handleAction(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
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
		return p.handleStatus(ctx)
	case path == "/settings":
		if method == http.MethodGet {
			return p.handleGetSettings()
		}
		if method == http.MethodPost || method == http.MethodPut {
			return p.handleUpdateSettings(req)
		}
		return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
	case path == "/tasks":
		switch method {
		case http.MethodPost:
			return p.handleCreateTask(ctx, req)
		case http.MethodGet:
			return p.handleStatus(ctx) // 兼容读取全部任务摘要
		default:
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
	case path == "/debug/browse":
		if method != http.MethodGet {
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
		return p.handleDebugBrowse(ctx, req)
	case strings.HasPrefix(path, "/tasks/"):
		return p.handleTaskRoute(ctx, req, method)
	default:
		return pluginsdk.JSON(http.StatusNotFound, pluginsdk.APIResponse{Success: false, Message: "未知插件动作: " + path})
	}
}

func (p *BrushFlowPlugin) handleDebugBrowse(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	host := p.hostSnapshot()
	if host == nil {
		return pluginsdk.Fail("宿主未连接")
	}
	siteID := int64(parseIntDefault(req.Query["site_id"], 0))
	if siteID <= 0 {
		return pluginsdk.Fail("缺少 site_id")
	}
	resp, err := host.BrowseSite(ctx, pluginsdk.SiteBrowseRequest{SiteID: siteID, Page: 0})
	if err != nil {
		return pluginsdk.Fail("站点浏览失败: " + err.Error())
	}
	p.mu.Lock()
	features := make([]string, 0, len(p.features))
	for k, v := range p.features {
		if v {
			features = append(features, k)
		}
	}
	p.mu.Unlock()
	sort.Strings(features)
	limit := 5
	items := make([]map[string]any, 0, limit)
	for i, it := range resp.Items {
		if i >= limit {
			break
		}
		items = append(items, map[string]any{
			"title":                it.Title,
			"size":                 it.Size,
			"seeders":              it.Seeders,
			"pubdate":              it.PubDate,
			"freedate":             it.FreeDate,
			"downloadvolumefactor": it.DownloadVolumeFactor,
			"uploadvolumefactor":   it.UploadVolumeFactor,
			"hit_and_run":          it.HitAndRun,
			"page_url":             it.PageURL,
			"torrent_id":           it.TorrentID,
			"has_download_ticket":  it.DownloadTicket != "",
			"download_ticket_len":  len(it.DownloadTicket),
		})
	}
	return pluginsdk.OK(map[string]any{
		"site_id":  siteID,
		"count":    len(resp.Items),
		"features": features,
		"items":    items,
	})
}

func (p *BrushFlowPlugin) handleTaskRoute(ctx context.Context, req *pluginsdk.ActionRequest, method string) *pluginsdk.ActionResponse {
	rest := strings.TrimPrefix(req.Action, "/tasks/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		return pluginsdk.Fail("缺少任务 ID")
	}
	id := parts[0]
	sub := ""
	if len(parts) > 1 {
		sub = parts[1]
	}
	switch sub {
	case "":
		switch method {
		case http.MethodGet:
			return p.handleTaskDetail(ctx, id, req.Query)
		case http.MethodPut:
			return p.handleUpdateTask(ctx, id, req)
		case http.MethodDelete:
			return p.handleDeleteTask(id)
		default:
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
	case "state":
		if method != http.MethodPost {
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
		return p.handleTaskState(id, req)
	case "run", "check":
		if method != http.MethodPost {
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
		op := "brush"
		if sub == "check" {
			op = "check"
		}
		return p.handleTaskRun(ctx, id, op, req)
	case "preview":
		if method != http.MethodPost {
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
		return p.handleTaskPreview(ctx, id, req)
	case "clear":
		if method != http.MethodPost {
			return pluginsdk.JSON(http.StatusMethodNotAllowed, pluginsdk.APIResponse{Success: false, Message: "method not allowed"})
		}
		return p.handleTaskClear(id)
	default:
		return pluginsdk.JSON(http.StatusNotFound, pluginsdk.APIResponse{Success: false, Message: "未知任务操作: " + sub})
	}
}

func (p *BrushFlowPlugin) handleStatus(ctx context.Context) *pluginsdk.ActionResponse {
	host := p.hostSnapshot()
	var (
		sites    []pluginsdk.SiteSummary
		userData []pluginsdk.SiteUserDataItem
		snaps    []pluginsdk.DownloaderSnapshot
	)
	if host != nil {
		if s, err := host.ListSites(ctx); err == nil {
			sites = s
		}
		if d, err := host.ListDownloaders(ctx); err == nil {
			snaps = d
		}
		needRatio := false
		p.mu.Lock()
		if p.state != nil {
			for _, t := range p.state.Tasks {
				if t != nil && t.SiteRatioControl {
					needRatio = true
					break
				}
			}
		}
		p.mu.Unlock()
		if needRatio {
			if ud, err := host.ListSiteUserData(ctx); err == nil && ud != nil {
				userData = ud.Items
			}
		}
	}
	siteMap := make(map[int64]*pluginsdk.SiteSummary, len(sites))
	for i := range sites {
		siteMap[sites[i].ID] = &sites[i]
	}

	optionsSites := make([]map[string]any, 0, len(sites))
	for i := range sites {
		if sites[i].Public {
			continue
		}
		optionsSites = append(optionsSites, map[string]any{
			"title":  sites[i].Name,
			"value":  sites[i].ID,
			"id":     sites[i].ID,
			"name":   sites[i].Name,
			"domain": sites[i].Domain,
		})
	}
	sort.SliceStable(optionsSites, func(i, j int) bool {
		ti, _ := optionsSites[i]["title"].(string)
		tj, _ := optionsSites[j]["title"].(string)
		return ti < tj
	})
	optionsDL := make([]map[string]any, 0, len(snaps))
	for i := range snaps {
		optionsDL = append(optionsDL, map[string]any{
			"title": snaps[i].Name,
			"value": snaps[i].Name,
			"name":  snaps[i].Name,
			"type":  snaps[i].Type,
		})
	}

	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return pluginsdk.Fail("插件状态未初始化")
	}
	st := p.state
	taskRows := make([]map[string]any, 0, len(st.Tasks))
	summary := map[string]any{
		"task_count": len(st.Tasks),
	}
	var enabledCount, runningCount int
	var totalActive, totalSeeding int64
	var totalUploaded, totalDownloaded int64
	for _, task := range st.Tasks {
		if task == nil {
			continue
		}
		if task.Enabled {
			enabledCount++
		}
		row := p.buildTaskSummaryLocked(task, siteMap[task.SiteID], userData, now)
		taskRows = append(taskRows, row)
		if stt, ok := row["state"].(string); ok && (stt == "running" || stt == "brush" || stt == "check") {
			runningCount++
		}
		stats := p.taskStatisticsLocked(task.ID)
		totalActive += stats["active"]
		totalUploaded += stats["uploaded"]
		totalDownloaded += stats["downloaded"]
		if seed, ok := row["seeding_size"].(int64); ok {
			totalSeeding += seed
		}
	}
	summary["enabled_count"] = enabledCount
	summary["running_count"] = runningCount
	summary["active_count"] = totalActive
	summary["uploaded"] = totalUploaded
	summary["downloaded"] = totalDownloaded
	summary["seeding_size"] = totalSeeding

	return pluginsdk.OK(map[string]any{
		"enabled":                  st.Settings.Enabled,
		"show_sidebar_nav":         st.Settings.ShowSidebarNav,
		"global_disksize":          st.Settings.GlobalDiskSize,
		"global_maxdlcount":        st.Settings.GlobalMaxDlCount,
		"global_maxupspeed":        st.Settings.GlobalMaxUpSpeed,
		"global_maxdlspeed":        st.Settings.GlobalMaxDlSpeed,
		"global_proxy_delete":      st.Settings.GlobalProxyDelete,
		"global_delete_size_range": st.Settings.GlobalDeleteSizeRange,
		"summary":                  summary,
		"tasks":                    taskRows,
		"options": map[string]any{
			"sites":       optionsSites,
			"downloaders": optionsDL,
		},
	})
}

func (p *BrushFlowPlugin) buildTaskSummaryLocked(task *TaskConfig, site *pluginsdk.SiteSummary, userData []pluginsdk.SiteUserDataItem, now time.Time) map[string]any {
	st := p.state
	stats := p.taskStatisticsLocked(task.ID)
	seedingSize := int64(0)
	if rows := st.Torrents[task.ID]; rows != nil {
		for _, rec := range rows {
			if rec != nil && !rec.Deleted {
				seedingSize += rec.Size
			}
		}
	}
	siteName := fmt.Sprintf("站点%d", task.SiteID)
	if site != nil && strings.TrimSpace(site.Name) != "" {
		siteName = site.Name
	}
	ratio := siteRatioStatusFor(task, site, userData)
	runtime := st.Runtime[task.ID]
	if runtime == nil {
		runtime = &TaskRuntime{State: "idle"}
	}
	state := "running"
	switch {
	case !st.Settings.Enabled:
		state = "disabled"
	case !task.Enabled:
		state = "paused"
	case runtime.State == "queued" || runtime.State == "running":
		state = runtime.Operation
		if state == "" {
			state = "running"
		}
	case ratio.Enabled && !ratio.Available:
		state = "ratio_unavailable"
	case ratio.Reached:
		state = "waiting_ratio"
	case !isInActiveRange(task.ActiveTimeRange, now):
		state = "waiting"
	case runtime.LastError != "":
		state = "error"
	}
	var lastRun any
	if runs := st.Runs[task.ID]; len(runs) > 0 {
		lastRun = runs[0]
	}
	nextRun := p.nextRunAtLocked(task, now)
	return map[string]any{
		"id":                task.ID,
		"name":              task.Name,
		"enabled":           task.Enabled,
		"notify":            task.Notify,
		"site_id":           task.SiteID,
		"site_name":         siteName,
		"downloader":        task.Downloader,
		"brush_interval":    task.BrushInterval,
		"check_interval":    task.CheckInterval,
		"cron":              task.Cron,
		"active_time_range": task.ActiveTimeRange,
		"state":             state,
		"operation":         runtime.Operation,
		"last_error":        runtime.LastError,
		"next_run_at":       nextRun,
		"last_run":          lastRun,
		"statistic":         stats,
		"seeding_size":      seedingSize,
		"site_ratio":        ratio,
		"tag":               task.Tag,
		"save_path":         task.SavePath,
		"freeleech":         task.Freeleech,
		"hr":                task.HR,
		"proxy_delete":      task.ProxyDelete,
		"delete_size_range": task.DeleteSizeRange,
		"strict_admission":  task.StrictAdmission,
	}
}

func (p *BrushFlowPlugin) nextRunAtLocked(task *TaskConfig, now time.Time) string {
	if task.Cron != "" {
		if next, ok := nextCronTime(task.Cron, now); ok {
			return next.Format(time.RFC3339)
		}
	}
	last := p.state.LastBrush[task.ID]
	var next time.Time
	if last > 0 {
		next = time.Unix(last, 0).Add(time.Duration(task.BrushInterval) * time.Minute)
	} else {
		next = now.Add(time.Duration(task.BrushInterval) * time.Minute)
	}
	if next.Before(now) {
		next = now
	}
	return next.Format(time.RFC3339)
}

func (p *BrushFlowPlugin) taskStatisticsLocked(taskID string) map[string]int64 {
	out := map[string]int64{
		"count": 0, "deleted": 0, "uploaded": 0, "downloaded": 0,
		"unarchived": 0, "active": 0, "active_uploaded": 0, "active_downloaded": 0,
	}
	if p.state == nil {
		return out
	}
	combined := make(map[string]*TorrentRecord)
	for hash, rec := range p.state.Archived[taskID] {
		if rec != nil {
			combined[hash] = rec
		}
	}
	for hash, rec := range p.state.Torrents[taskID] {
		if rec != nil {
			combined[hash] = rec
		}
	}
	out["count"] = int64(len(combined))
	for _, rec := range combined {
		out["uploaded"] += rec.Uploaded
		out["downloaded"] += rec.Downloaded
		if rec.Deleted {
			out["deleted"]++
		}
	}
	for _, rec := range p.state.Torrents[taskID] {
		if rec == nil {
			continue
		}
		if rec.Deleted {
			out["unarchived"]++
		} else {
			out["active"]++
			out["active_uploaded"] += rec.Uploaded
			out["active_downloaded"] += rec.Downloaded
		}
	}
	return out
}

func (p *BrushFlowPlugin) handleTaskDetail(ctx context.Context, id string, query map[string]string) *pluginsdk.ActionResponse {
	host := p.hostSnapshot()
	task, ok := p.taskSnapshot(id)
	if !ok {
		return pluginsdk.Fail("刷流任务不存在")
	}
	var sites []pluginsdk.SiteSummary
	var userData []pluginsdk.SiteUserDataItem
	if host != nil {
		if s, err := host.ListSites(ctx); err == nil {
			sites = s
		}
		if task.SiteRatioControl {
			if ud, err := host.ListSiteUserData(ctx); err == nil && ud != nil {
				userData = ud.Items
			}
		}
	}
	var site *pluginsdk.SiteSummary
	for i := range sites {
		if sites[i].ID == task.SiteID {
			site = &sites[i]
			break
		}
	}
	stateFilter := strings.ToLower(strings.TrimSpace(query["state"]))
	if stateFilter == "" {
		stateFilter = "active"
	}
	page := parseIntDefault(query["page"], 1)
	if page < 1 {
		page = 1
	}
	pageSize := parseIntDefault(query["page_size"], 50)
	if pageSize < 1 {
		pageSize = 50
	}
	if pageSize > 200 {
		pageSize = 200
	}

	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	summary := p.buildTaskSummaryLocked(task, site, userData, now)
	var rows []*TorrentRecord
	cur := p.state.Torrents[id]
	arch := p.state.Archived[id]
	switch stateFilter {
	case "active":
		for _, rec := range cur {
			if rec != nil && !rec.Deleted {
				rows = append(rows, copyRecord(rec))
			}
		}
	case "deleted":
		for _, rec := range cur {
			if rec != nil && rec.Deleted {
				rows = append(rows, copyRecord(rec))
			}
		}
		for _, rec := range arch {
			if rec != nil {
				rows = append(rows, copyRecord(rec))
			}
		}
	default:
		for _, rec := range cur {
			if rec != nil {
				rows = append(rows, copyRecord(rec))
			}
		}
		for _, rec := range arch {
			if rec != nil {
				rows = append(rows, copyRecord(rec))
			}
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Time > rows[j].Time })
	total := len(rows)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	selected := rows[start:end]
	if selected == nil {
		selected = []*TorrentRecord{}
	}
	runs := append([]RunReport(nil), p.state.Runs[id]...)
	if len(runs) > 20 {
		runs = runs[:20]
	}
	if runs == nil {
		runs = []RunReport{}
	}
	taskCopy := *task
	return pluginsdk.OK(map[string]any{
		"task":    taskCopy,
		"summary": summary,
		"runs":    runs,
		"torrents": map[string]any{
			"items":     selected,
			"total":     total,
			"page":      page,
			"page_size": pageSize,
			"state":     stateFilter,
		},
	})
}

func copyRecord(rec *TorrentRecord) *TorrentRecord {
	if rec == nil {
		return nil
	}
	cp := *rec
	if rec.HitAndRun != nil {
		v := *rec.HitAndRun
		cp.HitAndRun = &v
	}
	cp.Labels = append([]string(nil), rec.Labels...)
	return &cp
}

func (p *BrushFlowPlugin) handleGetSettings() *pluginsdk.ActionResponse {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return pluginsdk.Fail("插件状态未初始化")
	}
	return pluginsdk.OK(p.state.Settings)
}

func (p *BrushFlowPlugin) handleUpdateSettings(req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	p.mu.Lock()
	if p.state == nil {
		p.mu.Unlock()
		return pluginsdk.Fail("插件状态未初始化")
	}
	old := p.state.Settings
	next, err := normalizeSettings(req.Body, old)
	if err != nil {
		p.mu.Unlock()
		return pluginsdk.Fail(err.Error())
	}
	p.state.Settings = next
	if !old.Enabled && next.Enabled {
		now := time.Now().Unix()
		for _, t := range p.state.Tasks {
			if t != nil {
				p.state.LastBrush[t.ID] = now
				p.state.LastCheck[t.ID] = now
			}
		}
	}
	p.saveLocked()
	p.mu.Unlock()
	return pluginsdk.OK(next, "全局设置已保存")
}

func (p *BrushFlowPlugin) handleCreateTask(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	host := p.hostSnapshot()
	if host == nil {
		return pluginsdk.Fail("宿主未连接")
	}
	sites, err := host.ListSites(ctx)
	if err != nil {
		return pluginsdk.Fail("获取站点列表失败: " + err.Error())
	}
	var siteID int64
	// 先从请求体粗读 site_id，用于取得站点名称；完整校验在 normalizeTaskPayload 中。
	var probe struct {
		SiteID int64 `json:"site_id"`
	}
	_ = json.Unmarshal(req.Body, &probe)
	siteID = probe.SiteID
	var siteName string
	for i := range sites {
		if sites[i].ID == siteID {
			siteName = sites[i].Name
			break
		}
	}
	if siteName == "" {
		return pluginsdk.Fail("所选站点不存在")
	}
	now := time.Now().Unix()
	task, err := normalizeTaskPayload(req.Body, nil, siteName, now)
	if err != nil {
		return pluginsdk.Fail(err.Error())
	}
	if err := p.validateTaskReferences(ctx, host, task, ""); err != nil {
		return pluginsdk.Fail(err.Error())
	}
	p.mu.Lock()
	if p.state == nil {
		p.mu.Unlock()
		return pluginsdk.Fail("插件状态未初始化")
	}
	if other := p.tagOwnerLocked(task.Tag, ""); other != nil {
		p.mu.Unlock()
		return pluginsdk.Fail(fmt.Sprintf("下载器标签 %q 已被任务「%s」使用，请为任务设置不同标签", task.Tag, other.Name))
	}
	p.state.Tasks = append(p.state.Tasks, task)
	if p.state.Torrents[task.ID] == nil {
		p.state.Torrents[task.ID] = make(map[string]*TorrentRecord)
	}
	if p.state.Unmanaged[task.ID] == nil {
		p.state.Unmanaged[task.ID] = make(map[string]*TorrentRecord)
	}
	if p.state.Archived[task.ID] == nil {
		p.state.Archived[task.ID] = make(map[string]*TorrentRecord)
	}
	p.state.LastBrush[task.ID] = now
	p.state.LastCheck[task.ID] = now
	p.state.Runtime[task.ID] = &TaskRuntime{State: "idle"}
	p.saveLocked()
	p.mu.Unlock()
	return pluginsdk.OK(map[string]any{"id": task.ID, "task": task}, "刷流任务已创建")
}

func (p *BrushFlowPlugin) handleUpdateTask(ctx context.Context, id string, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	host := p.hostSnapshot()
	if host == nil {
		return pluginsdk.Fail("宿主未连接")
	}
	existing, ok := p.taskSnapshot(id)
	if !ok {
		return pluginsdk.Fail("刷流任务不存在")
	}
	p.mu.Lock()
	if rt := p.state.Runtime[id]; rt != nil && (rt.State == "queued" || rt.State == "running") {
		p.mu.Unlock()
		return pluginsdk.Fail("任务正在执行，稍后再修改")
	}
	p.mu.Unlock()
	sites, err := host.ListSites(ctx)
	if err != nil {
		return pluginsdk.Fail("获取站点列表失败: " + err.Error())
	}
	var probe struct {
		SiteID int64 `json:"site_id"`
	}
	_ = json.Unmarshal(req.Body, &probe)
	var siteName string
	for i := range sites {
		if sites[i].ID == probe.SiteID {
			siteName = sites[i].Name
			break
		}
	}
	if siteName == "" {
		return pluginsdk.Fail("所选站点不存在")
	}
	now := time.Now().Unix()
	task, err := normalizeTaskPayload(req.Body, existing, siteName, now)
	if err != nil {
		return pluginsdk.Fail(err.Error())
	}
	if err := p.validateTaskReferences(ctx, host, task, id); err != nil {
		return pluginsdk.Fail(err.Error())
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tagOwnerLocked(task.Tag, id) != nil {
		other := p.tagOwnerLocked(task.Tag, id)
		return pluginsdk.Fail(fmt.Sprintf("下载器标签 %q 已被任务「%s」使用，请为任务设置不同标签", task.Tag, other.Name))
	}
	replaced := false
	for i, item := range p.state.Tasks {
		if item != nil && item.ID == id {
			p.state.Tasks[i] = task
			replaced = true
			break
		}
	}
	if !replaced {
		return pluginsdk.Fail("刷流任务不存在")
	}
	if rows := p.state.Torrents[id]; rows != nil {
		for _, rec := range rows {
			if rec != nil {
				rec.TaskName = task.Name
			}
		}
	}
	p.saveLocked()
	return pluginsdk.OK(map[string]any{"id": id, "task": task}, "刷流任务已保存")
}

func (p *BrushFlowPlugin) validateTaskReferences(ctx context.Context, host *pluginsdk.HostClient, task *TaskConfig, exceptID string) error {
	snaps, err := host.ListDownloaders(ctx)
	if err != nil {
		return fmt.Errorf("获取下载器列表失败: %w", err)
	}
	found := false
	for i := range snaps {
		if snaps[i].Name == task.Downloader || strings.EqualFold(snaps[i].Name, task.Downloader) {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("下载器 %s 不存在", task.Downloader)
	}
	return nil
}

func (p *BrushFlowPlugin) tagOwnerLocked(tag, exceptID string) *TaskConfig {
	for _, t := range p.state.Tasks {
		if t == nil || t.ID == exceptID {
			continue
		}
		if t.Tag == tag {
			return t
		}
	}
	return nil
}

func (p *BrushFlowPlugin) handleDeleteTask(id string) *pluginsdk.ActionResponse {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return pluginsdk.Fail("插件状态未初始化")
	}
	if rt := p.state.Runtime[id]; rt != nil && (rt.State == "queued" || rt.State == "running") {
		return pluginsdk.Fail("任务正在执行，无法删除")
	}
	idx := -1
	for i, t := range p.state.Tasks {
		if t != nil && t.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return pluginsdk.Fail("刷流任务不存在")
	}
	p.state.Tasks = append(p.state.Tasks[:idx], p.state.Tasks[idx+1:]...)
	delete(p.state.Torrents, id)
	delete(p.state.Unmanaged, id)
	delete(p.state.Archived, id)
	delete(p.state.Runs, id)
	delete(p.state.Runtime, id)
	delete(p.state.LastBrush, id)
	delete(p.state.LastCheck, id)
	delete(p.opLocks, id)
	delete(p.lastCronFired, id)
	p.saveLocked()
	return pluginsdk.OK(map[string]any{"id": id}, "刷流任务已删除")
}

func (p *BrushFlowPlugin) handleTaskState(id string, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var payload struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(req.Body, &payload); err != nil || payload.Enabled == nil {
		return pluginsdk.Fail("缺少 enabled 参数")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	task := findTaskLocked(p.state, id)
	if task == nil {
		return pluginsdk.Fail("刷流任务不存在")
	}
	was := task.Enabled
	task.Enabled = *payload.Enabled
	task.UpdatedAt = time.Now().Unix()
	if !was && task.Enabled {
		now := time.Now().Unix()
		p.state.LastBrush[id] = now
		p.state.LastCheck[id] = now
	}
	p.saveLocked()
	return pluginsdk.OK(map[string]any{"id": id, "enabled": task.Enabled}, "任务状态已更新")
}

func (p *BrushFlowPlugin) handleTaskRun(ctx context.Context, id, op string, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	wait := false
	if req != nil && req.Query != nil {
		v := strings.ToLower(strings.TrimSpace(req.Query["wait"]))
		wait = v == "1" || v == "true" || v == "yes"
	}
	if wait {
		report, err := p.runTaskOperationSync(id, op)
		if report == nil {
			return pluginsdk.Fail(err.Error())
		}
		msg := "执行完成"
		if err != nil {
			msg = "执行结束（有错误）"
		}
		return pluginsdk.OK(report, msg)
	}
	if err := p.enqueueTaskOperation(id, op); err != nil {
		return pluginsdk.Fail(err.Error())
	}
	return pluginsdk.OK(map[string]any{"queued": true, "operation": op}, "任务已提交")
}

func (p *BrushFlowPlugin) handleTaskClear(id string) *pluginsdk.ActionResponse {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return pluginsdk.Fail("插件状态未初始化")
	}
	if findTaskLocked(p.state, id) == nil {
		return pluginsdk.Fail("刷流任务不存在")
	}
	if rt := p.state.Runtime[id]; rt != nil && (rt.State == "queued" || rt.State == "running") {
		return pluginsdk.Fail("任务正在执行，无法清除数据")
	}
	p.state.Torrents[id] = make(map[string]*TorrentRecord)
	p.state.Unmanaged[id] = make(map[string]*TorrentRecord)
	p.state.Archived[id] = make(map[string]*TorrentRecord)
	p.state.Runs[id] = nil
	p.saveLocked()
	return pluginsdk.OK(map[string]any{"id": id}, "任务数据已清除")
}

func parseIntDefault(raw string, def int) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}
