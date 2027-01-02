package main

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

// OnResourceDownload 在正式提交下载器前登记无 hash 的下载待定，并执行可选订阅清理。
func (p *Plugin) OnResourceDownload(ctx context.Context, req pluginsdk.ResourceDownloadRequest) (pluginsdk.ResourceDownloadResponse, error) {
	cfg := p.config()
	if !cfg.Enabled || req.SubscribeID <= 0 {
		return pluginsdk.ResourceDownloadResponse{}, nil
	}
	sub, err := p.getSubscribe(ctx, req.SubscribeID)
	if err != nil || sub == nil || (!sub.isMovie() && !sub.isTV()) {
		return pluginsdk.ResourceDownloadResponse{}, nil
	}
	if cfg.PendingDownload {
		key := p.pendingKey(req.Title, req.Description)
		now := nowFloat()
		sid := strconvFormatInt(sub.ID)
		p.updateState(func(st *State) {
			task := st.Subscribes[sid]
			if task == nil {
				task = &SubscribeTask{}
				st.Subscribes[sid] = task
			}
			if task.DownloadPending == nil {
				task.DownloadPending = map[string]DownloadPendingItem{}
			}
			task.DownloadPending[key] = DownloadPendingItem{StartedAt: now, Episodes: append([]int(nil), req.Episodes...), Downloader: req.Downloader, Title: req.Title, Description: req.Description}
		})
		p.markPendingSource(sub, "download_pending", "下载已发起，等待下载器确认任务", true)
	}
	if cfg.cleanupEnabled() {
		p.cleanupBeforeDownload(ctx, sub, req.Episodes, req.Title)
	}
	return pluginsdk.ResourceDownloadResponse{}, nil
}

// OnResourceSubmit 在提交下载器前用 info hash 二次校验近期删除指纹。
func (p *Plugin) OnResourceSubmit(ctx context.Context, req pluginsdk.ResourceSubmitRequest) (pluginsdk.ResourceSubmitResponse, error) {
	cfg := p.config()
	if !cfg.Enabled || !cfg.SkipDeletion || req.SubscribeID <= 0 {
		return pluginsdk.ResourceSubmitResponse{}, nil
	}
	if p.isDeletedHash(req.InfoHash) {
		logInfo("取消提交近期删除资源", map[string]any{"sub_id": req.SubscribeID, "hash": req.InfoHash, "title": req.Title})
		p.clearHashlessPending(req.SubscribeID, req.Title, req.Description)
		return pluginsdk.ResourceSubmitResponse{Cancel: true, Source: guardSource, Reason: "命中近期删除资源指纹"}, nil
	}
	return pluginsdk.ResourceSubmitResponse{}, nil
}

func (p *Plugin) pendingKey(title, description string) string {
	raw := strings.TrimSpace(title)
	if raw == "" {
		raw = strings.TrimSpace(description)
	}
	if raw == "" {
		raw = fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return "pending:" + hashText(raw)
}

func hashText(s string) string {
	var h uint64 = 1469598103934665603
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return fmt.Sprintf("%016x", h)
}

func (p *Plugin) downloadPendingAdd(subID int64, hash string, item DownloadPendingItem, now float64) {
	if subID <= 0 || hash == "" {
		return
	}
	sid := strconvFormatInt(subID)
	p.updateState(func(st *State) {
		task := st.Subscribes[sid]
		if task == nil {
			task = &SubscribeTask{}
			st.Subscribes[sid] = task
		}
		if task.DownloadPending == nil {
			task.DownloadPending = map[string]DownloadPendingItem{}
		}
		// 复用同一题目/标题的无 hash 待定记录。
		for k, v := range task.DownloadPending {
			if v.Hash == "" && item.Title != "" && v.Title == item.Title {
				delete(task.DownloadPending, k)
				if item.StartedAt == 0 {
					item.StartedAt = v.StartedAt
				}
				break
			}
		}
		if item.StartedAt == 0 {
			item.StartedAt = now
		}
		item.Hash = hash
		task.DownloadPending[hash] = item
	})
}

func (p *Plugin) clearHashlessPending(subID int64, title, description string) {
	if subID <= 0 {
		return
	}
	sid := strconvFormatInt(subID)
	had, empty := false, false
	p.updateState(func(st *State) {
		task := st.Subscribes[sid]
		if task == nil || len(task.DownloadPending) == 0 {
			return
		}
		for k, v := range task.DownloadPending {
			if v.Hash == "" && ((title != "" && v.Title == title) || (description != "" && v.Description == description)) {
				delete(task.DownloadPending, k)
				had = true
			}
		}
		if len(task.DownloadPending) == 0 {
			task.DownloadPending = nil
			empty = true
		}
	})
	if had && empty {
		if sub, err := p.getSubscribe(context.Background(), subID); err == nil && sub != nil {
			p.clearPendingSource(context.Background(), sub, "download_pending", "下载提交已取消", true)
		}
	}
}

func (p *Plugin) clearDownloadPending(ctx context.Context, subID int64, hash string) {
	if subID <= 0 || hash == "" {
		return
	}
	sid := strconvFormatInt(subID)
	had, active := false, false
	p.updateState(func(st *State) {
		task := st.Subscribes[sid]
		if task == nil {
			return
		}
		if _, ok := task.DownloadPending[hash]; ok {
			had = true
			delete(task.DownloadPending, hash)
		}
		if len(task.DownloadPending) > 0 {
			active = true
		} else {
			task.DownloadPending = nil
		}
	})
	if had && !active {
		if sub, err := p.getSubscribe(ctx, subID); err == nil && sub != nil {
			p.clearPendingSource(ctx, sub, "download_pending", "下载待定已清除", true)
		}
	}
}

func (p *Plugin) recordDownloadAdded(ctx context.Context, sub *Sub, dto pluginsdk.DownloadAddedEventData) {
	if sub == nil || !p.config().Enabled {
		return
	}
	hash := strings.ToLower(strings.TrimSpace(dto.DownloadHash))
	if hash == "" {
		return
	}
	now := nowFloat()
	episodes := parseEpisodesFromString(dto.DownloadEpisodes)
	if len(episodes) == 0 {
		episodes = parseEpisodesFromString(dto.TorrentTitle)
	}
	if len(episodes) == 0 && dto.SeasonEpisode != "" {
		episodes = parseEpisodesFromString(dto.SeasonEpisode)
	}
	item := DownloadPendingItem{Hash: hash, StartedAt: now, Episodes: episodes, Downloader: dto.Downloader, Title: dto.TorrentTitle, Description: dto.Title}
	if item.Title == "" {
		item.Title = dto.Title
	}
	p.updateState(func(st *State) {
		st.Torrents[hash] = &TorrentTask{Hash: hash, SubscribeID: sub.ID, Episodes: episodes, Downloader: dto.Downloader, Title: dto.Title, Description: dto.TorrentTitle, SiteName: dto.SiteName, BaselineProgress: 0, BaselineAt: now, LastTimeoutCheck: now, Time: now}
	})
	// 暂停订阅命中下载任务时先恢复，再登记下载待定，避免待定状态覆盖暂停归属导致恢复失败。
	p.handlePausedDownloadResume(ctx, sub)
	if p.config().PendingDownload {
		p.downloadPendingAdd(sub.ID, hash, item, now)
		p.markPendingSource(sub, "download_pending", "下载器已创建任务，等待整理入库", true)
	}
}

func (p *Plugin) runDownloadCheck(ctx context.Context) {
	cfg := p.config()
	if !cfg.Enabled || (!cfg.PendingDownload && !cfg.DownloadMonitor) {
		return
	}
	host := p.hostClient()
	if host == nil {
		return
	}
	snaps, err := host.ListDownloaders(ctx)
	if err != nil {
		logWarn("读取下载器快照失败", map[string]any{"error": err.Error()})
		return
	}
	rows := map[string]map[string]any{}
	availableDownloaders := map[string]bool{}
	for _, snap := range snaps {
		if strings.TrimSpace(snap.Error) == "" {
			availableDownloaders[strings.ToLower(strings.TrimSpace(snap.Name))] = true
		}
		for _, row := range snap.Torrents {
			h := strings.ToLower(strings.TrimSpace(rowString(row, "hash")))
			if h == "" {
				continue
			}
			cp := make(map[string]any, len(row))
			for k, v := range row {
				cp[k] = v
			}
			cp["_downloader"] = snap.Name
			rows[h] = cp
		}
	}
	type taskSnap struct {
		hash string
		task TorrentTask
	}
	var tasks []taskSnap
	p.readState(func(st *State) {
		for h, t := range st.Torrents {
			if t != nil {
				tasks = append(tasks, taskSnap{hash: h, task: *t})
			}
		}
	})
	now := nowFloat()
	for _, ts := range tasks {
		task := ts.task
		row, exists := rows[strings.ToLower(task.Hash)]
		if !exists {
			dlKey := strings.ToLower(strings.TrimSpace(task.Downloader))
			if dlKey == "" || !availableDownloaders[dlKey] {
				// 下载器不可达或归属无法确认时不做手动删除判定，避免瞬时断线被误判。
				continue
			}
			if cfg.DownloadMonitor && cfg.ManualDeleteListen {
				count := p.bumpMissing(ts.hash)
				if count < 2 {
					continue
				}
				p.handleTorrentDeleted(ctx, task.SubscribeID, ts.hash, "manual", "", task.Downloader, false, true)
			} else {
				p.cleanLocalTorrentTask(ctx, task.SubscribeID, ts.hash)
			}
			continue
		}
		p.resetMissing(ts.hash)
		progress := rowFloat(row, "progress")
		completed := rowBool(row, "completed") || progress >= 0.999
		if completed {
			logInfo("下载任务已完成，移出监控", map[string]any{"hash": ts.hash})
			p.cleanLocalTorrentTask(ctx, task.SubscribeID, ts.hash)
			continue
		}
		if !cfg.DownloadMonitor {
			continue
		}
		if cfg.ExcludeTagsMatch(rowString(row, "tags")) {
			continue
		}
		trackerMsg := rowString(row, "tracker_msg")
		if trackerMsg == "" {
			trackerMsg = rowString(row, "error_string")
		}
		if cfg.TrackerListen && p.matchesTrackerKeyword(trackerMsg) {
			p.handleTorrentDeleted(ctx, task.SubscribeID, ts.hash, "delete_tracker", trackerMsg, task.Downloader, true, true)
			continue
		}
		if progress-task.BaselineProgress >= float64(cfg.ProgressThreshold)/100.0 {
			p.updateState(func(st *State) {
				if t := st.Torrents[ts.hash]; t != nil {
					t.BaselineProgress = progress
					t.BaselineAt = now
					t.QueueGrace = 0
					t.LastTimeoutCheck = now
				}
			})
			p.clearTimeoutState(task.SubscribeID, task, subFromTorrentScope(ctx, p, task))
			continue
		}
		// 排队宽限累计。
		grace := task.QueueGrace
		if grace < 0 {
			grace = 0
		}
		maxGrace := float64(cfg.DownloadTimeoutMin*60) * float64(maxInt(cfg.QueueGraceMulti, 0))
		if grace > maxGrace {
			grace = maxGrace
		}
		if rowBool(row, "queue_waiting") {
			last := task.LastTimeoutCheck
			if last <= 0 {
				last = task.BaselineAt
			}
			if last > 0 && now > last {
				grace += now - last
			}
			if grace > maxGrace {
				grace = maxGrace
			}
		}
		p.updateState(func(st *State) {
			if t := st.Torrents[ts.hash]; t != nil {
				t.QueueGrace = grace
				t.LastTimeoutCheck = now
			}
		})
		elapsed := now - task.BaselineAt - grace
		if elapsed < float64(cfg.DownloadTimeoutMin*60) {
			continue
		}
		sub := subFromTorrentScope(ctx, p, task)
		scope := timeoutScopeKey(task.SubscribeID, task.Episodes, sub)
		ignore := false
		p.readState(func(st *State) {
			subTask := st.Subscribes[strconvFormatInt(task.SubscribeID)]
			if subTask != nil {
				if ss := subTask.TimeoutStates[scope]; ss.IgnoreUntil > now {
					ignore = true
				}
			}
		})
		if ignore {
			continue
		}
		failCount := p.recordTimeoutFailure(task.SubscribeID, scope, ts.hash, now)
		limit := maxInt(cfg.DownloadRetryLimit, 1)
		if failCount >= limit {
			p.markTimeoutManualReview(task.SubscribeID, scope, now)
			p.notifyStatusByID(task.SubscribeID, "下载连续超时，已保留当前种子等待人工复核", p.timeoutReason(task, progress, grace, failCount), "download")
			continue
		}
		p.handleTorrentDeleted(ctx, task.SubscribeID, ts.hash, "timeout", p.timeoutReason(task, progress, grace, failCount), task.Downloader, true, true)
	}
}

func subFromTorrentScope(ctx context.Context, p *Plugin, task TorrentTask) *Sub {
	if task.SubscribeID <= 0 {
		return nil
	}
	sub, _ := p.getSubscribe(ctx, task.SubscribeID)
	return sub
}

func timeoutScopeKey(subID int64, episodes []int, sub *Sub) string {
	if sub != nil && sub.isMovie() {
		return "movie"
	}
	if sub != nil && sub.isTV() {
		eps := append([]int(nil), episodes...)
		sort.Ints(eps)
		parts := make([]string, 0, len(eps))
		for _, ep := range eps {
			parts = append(parts, strconv.Itoa(ep))
		}
		if len(parts) == 0 {
			parts = []string{"unknown"}
		}
		season := sub.Season
		return fmt.Sprintf("tv:%d:%s", season, strings.Join(parts, ","))
	}
	return "movie"
}

func (p *Plugin) recordTimeoutFailure(subID int64, scope, hash string, now float64) int {
	count := 0
	key := strconvFormatInt(subID)
	p.updateState(func(st *State) {
		task := st.Subscribes[key]
		if task == nil {
			task = &SubscribeTask{}
			st.Subscribes[key] = task
		}
		if task.TimeoutStates == nil {
			task.TimeoutStates = map[string]TimeoutScopeState{}
		}
		ss := task.TimeoutStates[scope]
		if ss.WindowStart == 0 {
			ss.WindowStart = now
		}
		window := float64(maxInt(p.config().DownloadTimeoutMin*60*maxInt(p.config().DownloadRetryLimit, 1), 24*3600))
		if now-ss.WindowStart > window {
			ss = TimeoutScopeState{WindowStart: now}
		}
		ss.FailCount++
		ss.LastFailTime = now
		ss.LastTorrentHash = hash
		task.TimeoutStates[scope] = ss
		count = ss.FailCount
	})
	return count
}

func (p *Plugin) markTimeoutManualReview(subID int64, scope string, now float64) {
	key := strconvFormatInt(subID)
	p.updateState(func(st *State) {
		task := st.Subscribes[key]
		if task == nil {
			task = &SubscribeTask{}
			st.Subscribes[key] = task
		}
		if task.TimeoutStates == nil {
			task.TimeoutStates = map[string]TimeoutScopeState{}
		}
		ss := task.TimeoutStates[scope]
		ss.IgnoreUntil = now + 24*3600
		task.TimeoutStates[scope] = ss
	})
}

func (p *Plugin) clearTimeoutState(subID int64, task TorrentTask, sub *Sub) {
	if subID <= 0 {
		return
	}
	key := strconvFormatInt(subID)
	scope := timeoutScopeKey(subID, task.Episodes, sub)
	p.updateState(func(st *State) {
		if t := st.Subscribes[key]; t != nil && t.TimeoutStates != nil {
			delete(t.TimeoutStates, scope)
		}
	})
}

func (p *Plugin) timeoutReason(task TorrentTask, progress, grace float64, failCount int) string {
	cfg := p.config()
	hours := maxFloat(nowFloat()-task.Time, 0) / 3600
	delta := (progress - task.BaselineProgress) * 100
	return fmt.Sprintf("订阅种子，下载时长 %.2f 小时，排队宽限 %.2f 小时，超时窗口 %d 分钟内进度增长 %.2f%%，低于 %d%%（低进度删除 %d/%d 次）", hours, grace/3600, cfg.DownloadTimeoutMin, delta, cfg.ProgressThreshold, failCount, maxInt(cfg.DownloadRetryLimit, 1))
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func (p *Plugin) handleTorrentDeleted(ctx context.Context, subID int64, hash, reason, reasonDetail, downloader string, deleteFromDownloader, searchEnabled bool) {
	hash = strings.ToLower(strings.TrimSpace(hash))
	var task *TorrentTask
	p.readState(func(st *State) {
		if t := st.Torrents[hash]; t != nil {
			cp := *t
			cp.Episodes = append([]int(nil), t.Episodes...)
			task = &cp
		}
	})
	if task == nil {
		task = &TorrentTask{Hash: hash, SubscribeID: subID, Downloader: downloader}
	}
	if p.config().SkipDeletion {
		p.saveDeletedResource(task, reason)
	}
	host := p.hostClient()
	if task.SubscribeID > 0 && host != nil {
		if len(task.Episodes) > 0 {
			if _, err := host.RollbackSubscribeEpisodes(ctx, pluginsdk.RollbackSubscribeEpisodesRequest{SubscribeID: task.SubscribeID, Episodes: task.Episodes}); err != nil {
				logWarn("删种后回退订阅集数失败", map[string]any{"sub_id": task.SubscribeID, "error": err.Error()})
			} else {
				_, _ = host.RefreshSubscribeProgress(ctx, task.SubscribeID)
			}
		}
		if sub, err := p.getSubscribe(ctx, task.SubscribeID); err == nil && sub != nil && sub.BestVersion {
			if _, err := host.MutateSubscribeBestVersion(ctx, pluginsdk.MutateSubscribeBestVersionRequest{SubscribeID: task.SubscribeID, Action: "rollback", Episodes: task.Episodes}); err != nil {
				logWarn("删种后回滚洗版优先级失败", map[string]any{"sub_id": task.SubscribeID, "error": err.Error()})
			}
		}
	}
	if deleteFromDownloader && host != nil {
		dl := strings.TrimSpace(downloader)
		if dl == "" {
			dl = task.Downloader
		}
		if dl != "" {
			var added *int64
			if task.AddedOn > 0 {
				v := task.AddedOn
				added = &v
			}
			if _, _, err := host.DeleteTorrent(ctx, pluginsdk.DeleteTorrentRequest{Downloader: dl, Hash: hash, AddedOn: added, DeleteFiles: true}); err != nil {
				logWarn("删除下载器种子失败", map[string]any{"hash": hash, "downloader": dl, "error": err.Error()})
			}
		}
	}
	p.updateState(func(st *State) {
		delete(st.Torrents, hash)
	})
	if task.SubscribeID > 0 {
		// 删除本地下载任务后同步清理下载待定来源，避免订阅永久停留在 P。
		p.clearDownloadPending(ctx, task.SubscribeID, hash)
		sub, _ := p.getSubscribe(ctx, task.SubscribeID)
		if sub != nil {
			reasonText := map[string]string{"timeout": "超时无进度", "delete_tracker": "Tracker 返回内容包含删除关键字", "manual": "订阅种子手动删除"}[reason]
			if reasonText == "" {
				reasonText = reason
			}
			p.notifyStatus(sub, sub.label()+" "+reasonText+"，已删除", reasonDetail, "download")
			if searchEnabled && p.config().AutoSearchOnDelete {
				subID := sub.ID
				p.startBackground(func(bgCtx context.Context) {
					p.scheduleForceSearch(bgCtx, subID, 10*time.Second)
				})
			}
		}
	}
}

func (p *Plugin) scheduleForceSearch(ctx context.Context, id int64, delay time.Duration) {
	if !sleepWithContext(ctx, delay) {
		return
	}
	host := p.hostClient()
	if host == nil {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if _, err := host.ForceSearchSubscribe(reqCtx, id); err != nil {
		logWarn("删种后补搜失败", map[string]any{"sub_id": id, "error": err.Error()})
	}
}

func (p *Plugin) cleanLocalTorrentTask(ctx context.Context, subID int64, hash string) {
	p.updateState(func(st *State) {
		delete(st.Torrents, hash)
	})
	if subID > 0 {
		p.clearDownloadPending(ctx, subID, hash)
	}
}

func (p *Plugin) bumpMissing(hash string) int {
	count := 0
	p.updateState(func(st *State) {
		if t := st.Torrents[hash]; t != nil {
			t.MissingCount++
			count = t.MissingCount
		}
	})
	return count
}

func (p *Plugin) resetMissing(hash string) {
	p.updateState(func(st *State) {
		if t := st.Torrents[hash]; t != nil {
			t.MissingCount = 0
		}
	})
}

func (p *Plugin) matchesTrackerKeyword(msg string) bool {
	if strings.TrimSpace(msg) == "" {
		return false
	}
	for _, kw := range p.config().trackerKeywords() {
		re, err := regexp.Compile("(?i)" + kw)
		if err == nil {
			if re.MatchString(msg) {
				return true
			}
		} else if strings.Contains(strings.ToLower(msg), strings.ToLower(kw)) {
			return true
		}
	}
	return false
}

func (c Config) ExcludeTagsMatch(tags string) bool {
	if strings.TrimSpace(tags) == "" {
		return false
	}
	parts := strings.FieldsFunc(tags, func(r rune) bool { return r == ',' || r == ';' || r == ' ' })
	for _, ex := range c.excludeTags() {
		for _, tag := range parts {
			if strings.EqualFold(strings.TrimSpace(tag), strings.TrimSpace(ex)) {
				return true
			}
		}
	}
	return strings.Contains(tags, "H&R") && strings.EqualFold(c.DeleteExcludeTags, "H&R")
}

// -------------------- 删除指纹 --------------------

func (p *Plugin) saveDeletedResource(task *TorrentTask, reason string) {
	if task == nil || task.Hash == "" {
		return
	}
	hash := strings.ToLower(strings.TrimSpace(task.Hash))
	p.updateState(func(st *State) {
		entry := st.Deletes[hash]
		if entry == nil {
			entry = &DeletedResource{Hash: hash}
		}
		entry.Hash = hash
		entry.SubscribeID = task.SubscribeID
		if len(task.Episodes) > 0 {
			entry.Episodes = append([]int(nil), task.Episodes...)
		}
		entry.Downloader = task.Downloader
		if task.Title != "" {
			entry.Title = task.Title
		}
		if task.Description != "" {
			entry.Description = task.Description
		}
		if task.SiteName != "" {
			entry.SiteName = task.SiteName
		}
		if task.Enclosure != "" {
			entry.Enclosure = task.Enclosure
			entry.Enclosures = appendUnique(entry.Enclosures, task.Enclosure)
		}
		if task.PageURL != "" {
			entry.PageURL = task.PageURL
			entry.PageURLs = appendUnique(entry.PageURLs, task.PageURL)
		}
		entry.DeleteTime = nowFloat()
		entry.DeleteType = reason
		st.Deletes[hash] = entry
	})
}

func appendUnique(list []string, v string) []string {
	v = strings.TrimSpace(v)
	if v == "" {
		return list
	}
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func (p *Plugin) isDeletedHash(hash string) bool {
	hash = strings.ToLower(strings.TrimSpace(hash))
	if hash == "" {
		return false
	}
	found := false
	p.readState(func(st *State) {
		if e := st.Deletes[hash]; e != nil {
			found = true
			return
		}
		for _, e := range st.Deletes {
			if e != nil && strings.EqualFold(e.Hash, hash) {
				found = true
				return
			}
		}
	})
	return found
}

func (p *Plugin) isDeletedCandidate(hash, title, site string) bool {
	if p.isDeletedHash(hash) {
		return true
	}
	title = strings.ToLower(strings.TrimSpace(title))
	if title == "" {
		return false
	}
	found := false
	p.readState(func(st *State) {
		for _, e := range st.Deletes {
			if e == nil {
				continue
			}
			if e.Title != "" && strings.EqualFold(strings.TrimSpace(e.Title), title) {
				if site == "" || e.SiteName == "" || strings.EqualFold(e.SiteName, site) {
					found = true
					return
				}
			}
		}
	})
	return found
}

func (p *Plugin) cleanupExpiredDeletes(now float64) int {
	hours := p.config().DeleteRetentionHrs
	if hours <= 0 {
		return 0
	}
	cutoff := now - float64(hours)*3600
	removed := 0
	p.updateState(func(st *State) {
		for k, e := range st.Deletes {
			if e != nil && e.DeleteTime > 0 && e.DeleteTime < cutoff {
				delete(st.Deletes, k)
				removed++
			}
		}
	})
	return removed
}

// OnResourceSelection 处理近期删除资源过滤与识别增强。
func (p *Plugin) OnResourceSelection(ctx context.Context, req pluginsdk.ResourceSelectionRequest) (pluginsdk.ResourceSelectionResponse, error) {
	cfg := p.config()
	resp := pluginsdk.ResourceSelectionResponse{Source: guardSource}
	if !cfg.Enabled || len(req.Candidates) == 0 {
		return resp, nil
	}
	var sub *Sub
	if req.Subscribe != nil && req.Subscribe.SubscribeID > 0 {
		sub = subFromLifecycle(*req.Subscribe)
	}
	// 识别增强优先，使用订阅目标信息。
	if sub != nil && (cfg.RecognitionMode != "off" || cfg.SkipDeletion || sub.BestVersion) {
		reject := map[string]string{}
		decisionsByID := map[string]RecognitionDecision{}
		var decisions []RecognitionDecision
		budget := 2
		serialReject := p.serialRejectedCandidates(sub, req.Candidates, cfg)
		for _, c := range req.Candidates {
			if reason := serialReject[c.CandidateID]; reason != "" {
				reject[c.CandidateID] = reason
				continue
			}
			if cfg.SkipDeletion && p.isDeletedCandidate(c.InfoHash, c.Title, c.SiteName) {
				reject[c.CandidateID] = "命中近期删除资源指纹"
				continue
			}
			if cfg.RecognitionMode != "off" {
				dec := p.evaluateRecognition(ctx, sub, c, cfg, &budget)
				decisions = append(decisions, dec)
				decisionsByID[c.CandidateID] = dec
				if dec.FinalAction == "block" || dec.FinalAction == "soft_block" {
					reject[c.CandidateID] = dec.Code + "：" + dec.Reason
				}
			}
		}
		if len(decisions) > 0 {
			p.recordRecognitionAudit(sub, decisions)
		}
		if len(reject) == 0 {
			return resp, nil
		}
		if len(reject) < len(req.Candidates) {
			resp.RejectIDs = reject
			resp.Reason = "订阅助手增强筛选"
			return resp, nil
		}
		// 集合级保护：仅当空候选策略允许时，恢复可恢复的 soft_block；强拦截与删除指纹不恢复。
		strategy := parseRecognitionStrategy(cfg.RecognitionMode, cfg.RecognitionCustomConfig)
		recovered := 0
		for id, dec := range decisionsByID {
			if dec.FinalAction == "soft_block" && strategy.isRecoverable(dec.Code) {
				delete(reject, id)
				recovered++
			}
		}
		if len(reject) == 0 {
			return resp, nil
		}
		resp.RejectIDs = reject
		if recovered > 0 {
			resp.Reason = "识别增强集合级保护"
		} else {
			resp.Reason = "识别增强拦截全部候选"
		}
		return resp, nil
	}
	return resp, nil
}

func rowString(row map[string]any, key string) string {
	if row == nil {
		return ""
	}
	v, ok := row[key]
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func rowFloat(row map[string]any, key string) float64 {
	if row == nil {
		return 0
	}
	v, ok := row[key]
	if !ok || v == nil {
		return 0
	}
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	}
	return 0
}

func rowBool(row map[string]any, key string) bool {
	if row == nil {
		return false
	}
	v, ok := row[key]
	if !ok || v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.EqualFold(strings.TrimSpace(x), "true") || strings.TrimSpace(x) == "1"
	case float64:
		return x != 0
	}
	return false
}

// serialRejectedCandidates 实现洗版订阅的下载串行控制：有下载待定时不再选择同集或整季候选。
func (p *Plugin) serialRejectedCandidates(sub *Sub, candidates []pluginsdk.ResourceSelectionCandidate, cfg Config) map[string]string {
	out := map[string]string{}
	if sub == nil || !sub.BestVersion || !cfg.PendingDownload {
		return out
	}
	key := strconvFormatInt(sub.ID)
	pendingHashes := map[string]bool{}
	p.readState(func(st *State) {
		if task := st.Subscribes[key]; task != nil {
			for h := range task.DownloadPending {
				pendingHashes[h] = true
			}
		}
	})
	if len(pendingHashes) == 0 {
		return out
	}
	all := func(reason string) map[string]string {
		m := map[string]string{}
		for _, c := range candidates {
			m[c.CandidateID] = reason
		}
		return m
	}
	if sub.isFullBestVersion() {
		return all("洗版下载串行：存在进行中下载，暂不选择其他资源")
	}
	pendingEps := map[int]bool{}
	unknown := false
	p.readState(func(st *State) {
		for h := range pendingHashes {
			t := st.Torrents[h]
			if t == nil || len(t.Episodes) == 0 {
				unknown = true
				continue
			}
			for _, ep := range t.Episodes {
				pendingEps[ep] = true
			}
		}
	})
	if unknown {
		return all("洗版下载串行：待定集数未知，暂不选择其他资源")
	}
	for _, c := range candidates {
		eps := c.Episodes
		if len(eps) == 0 {
			eps = parseEpisodesFromString(c.Title)
		}
		for _, ep := range eps {
			if pendingEps[ep] {
				out[c.CandidateID] = "洗版下载串行：该候选覆盖进行中的待定集"
				break
			}
		}
	}
	return out
}
