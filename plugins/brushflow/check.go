package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type deletePlan struct {
	hash    string
	reason  string
	addedOn int64
	size    int64
}

func (p *BrushFlowPlugin) settingsSnapshot() *Settings {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return nil
	}
	cp := p.state.Settings
	return &cp
}

func (p *BrushFlowPlugin) doCheck(ctx context.Context, task *TaskConfig, report *RunReport) error {
	host := p.hostSnapshot()
	if host == nil {
		report.Result = "downloader_error"
		return errors.New("宿主未连接")
	}
	snapshots, err := host.ListDownloaders(ctx)
	if err != nil {
		report.Result = "downloader_error"
		return fmt.Errorf("获取下载器状态失败: %w", err)
	}
	snap := findSnapshot(snapshots, task.Downloader)
	if snap == nil {
		report.Result = "downloader_unavailable"
		return fmt.Errorf("下载器 %s 不存在", task.Downloader)
	}

	siteName := fmt.Sprintf("站点%d", task.SiteID)
	siteNames := map[int64]string{}
	if sites, serr := host.ListSites(ctx); serr == nil {
		for i := range sites {
			if nm := strings.TrimSpace(sites[i].Name); nm != "" {
				siteNames[sites[i].ID] = nm
				if sites[i].ID == task.SiteID {
					siteName = nm
				}
			}
		}
	}
	taskTag := task.Tag
	if taskTag == "" {
		taskTag = "刷流-" + siteName
	}

	now := time.Now()
	nowUnix := now.Unix()

	live, liveTags, _ := buildLiveSnapshot(snap.Torrents)

	var plans []deletePlan
	useGlobal := false
	activeCount := 0
	managedCount := 0

	p.mu.Lock()
	if p.state == nil {
		p.mu.Unlock()
		report.Result = "downloader_error"
		return errors.New("插件状态未初始化")
	}
	st := p.state
	records := st.Torrents[task.ID]
	if records == nil {
		records = make(map[string]*TorrentRecord)
		st.Torrents[task.ID] = records
	}
	unmanaged := st.Unmanaged[task.ID]
	if unmanaged == nil {
		unmanaged = make(map[string]*TorrentRecord)
		st.Unmanaged[task.ID] = unmanaged
	}

	// 1) 按任务标签同步纳管（唯一的任务标签优先；旧版全局“刷流”标签仅延续已有记录）。
	for hash, lt := range live {
		hasTag := containsTag(lt.Tags, taskTag)
		hasGlobal := containsTag(lt.Tags, globalBrushTag)
		rec := records[hash]
		if hasTag {
			if rec == nil {
				rec = lt.toRecord(task, siteName, nowUnix)
				rec.Hash = hash
				records[hash] = rec
				delete(unmanaged, hash)
			} else if rec.Deleted {
				rec.Deleted = false
				rec.DeletedTime = 0
			}
		} else if rec != nil && hasGlobal {
			// 旧版全局标签：继续纳管已有记录，不主动扩张。
		} else if rec != nil && !task.StrictAdmission {
			unmanaged[hash] = rec
			delete(records, hash)
		}
	}

	// 2) 下载器中已不存在的记录标记为已删除。
	if !task.StrictAdmission {
		for hash, rec := range records {
			if rec == nil {
				continue
			}
			if _, ok := live[hash]; !ok && !rec.Deleted {
				rec.Deleted = true
				rec.DeletedTime = nowUnix
			}
		}
	}

	// 3) 刷新在管记录的下载器实时状态。
	for hash, rec := range records {
		lt, ok := live[hash]
		if !ok || rec == nil {
			continue
		}
		if rec.Deleted {
			rec.Deleted = false
			rec.DeletedTime = 0
		}
		rec.Hash = hash
		rec.TaskID = task.ID
		rec.TaskName = task.Name
		rec.Site = task.SiteID
		if rec.SiteName == "" {
			rec.SiteName = siteName
		}
		if rec.Title == "" {
			rec.Title = lt.Name
		}
		if rec.Size == 0 {
			rec.Size = lt.Size
		}
		if task.StrictAdmission {
			sampleUpload(rec, lt.Uploaded, nowUnix)
		} else {
			rec.SampleAt = 0
			rec.UploadSamples = nil
		}
		rec.Downloaded = lt.Downloaded
		rec.Uploaded = lt.Uploaded
		rec.Ratio = lt.Ratio
		rec.Progress = lt.Progress
		rec.ActiveSeedingTime = lt.SeedingTime
		rec.AddedOn = lt.AddedOn
		rec.CompletionOn = lt.CompletionOn
		rec.LastActivity = lt.LastActivity
		rec.State = lt.State
		rec.SeedingTime = derivedSeedingTime(lt.CompletionOn, nowUnix)
		rec.Labels = append([]string(nil), lt.Tags...)
		if task.SiteHRActive {
			hit := true
			rec.HitAndRun = &hit
			rec.SiteHRActive = true
		}
	}

	managedCount = len(records)
	if managedCount == 0 {
		report.Result = "no_managed_torrents"
		report.ActiveCount = 0
		p.saveLocked()
		p.mu.Unlock()
		p.cleanupUnusedTag(ctx, host, task, taskTag, snap.Torrents)
		return nil
	}

	if task.StrictAdmission {
		for _, rec := range records {
			if rec != nil && !rec.Deleted {
				activeCount++
			}
		}
		report.ActiveCount = activeCount
		report.Result = "completed"
		p.saveLocked()
		p.mu.Unlock()
		return nil
	}

	settings := st.Settings
	useGlobal = settings.GlobalProxyDelete && settings.GlobalDeleteSizeRange != ""
	if !useGlobal {
		if task.ProxyDelete && task.DeleteSizeRange != "" {
			plans = planProxyDeletes(task, records, live, now, nowUnix)
		} else {
			plans = planConditionDeletes(task, records, live, now, nowUnix)
		}
		plans = p.filterProtectedDeletesLocked(task, taskTag, plans, liveTags, siteNames)
	}

	// 在释放锁前保存同步结果；删除成功后会再次更新。
	p.saveLocked()
	p.mu.Unlock()

	for _, plan := range plans {
		rec := p.recordSnapshot(task.ID, plan.hash)
		if rec == nil {
			continue
		}
		addedOn := plan.addedOn
		if addedOn <= 0 {
			report.addReason("缺少 added_on，跳过删除")
			continue
		}
		ok, msg, derr := host.DeleteTorrent(ctx, pluginsdk.DeleteTorrentRequest{
			Downloader:  task.Downloader,
			Hash:        plan.hash,
			AddedOn:     &addedOn,
			DeleteFiles: true,
		})
		if derr != nil || !ok {
			log.Printf("[BrushFlow] 删除种子失败 %s: %v %s", plan.hash, derr, msg)
			report.addReason("删除失败")
			continue
		}
		report.DeletedCount++
		p.mu.Lock()
		if rows := p.state.Torrents[task.ID]; rows != nil {
			if r := rows[plan.hash]; r != nil {
				r.Deleted = true
				r.DeletedTime = nowUnix
			}
		}
		p.mu.Unlock()
		infoLog("[BrushFlow] 任务 [%s] 删除种子 %s 原因: %s", task.Name, rec.Title, plan.reason)
		p.notifyDelete(ctx, host, task, siteName, rec.Title, plan.reason)
	}

	if useGlobal {
		n, gerr := p.runGlobalDynamicDeletes(ctx, report)
		if gerr != nil {
			log.Printf("[BrushFlow] 全局动态删种失败: %v", gerr)
			report.addReason("全局动态删种失败")
		} else {
			report.GlobalDeletedCount = n
			report.DeletedCount += n
		}
	}

	p.mu.Lock()
	if rows := p.state.Torrents[task.ID]; rows != nil {
		if p.state.Archived[task.ID] == nil {
			p.state.Archived[task.ID] = make(map[string]*TorrentRecord)
		}
		p.archiveTaskLocked(task, rows, p.state.Archived[task.ID], nowUnix)
		for _, rec := range rows {
			if rec != nil && !rec.Deleted {
				activeCount++
			}
		}
	}
	report.ActiveCount = activeCount
	if report.Result == "" {
		report.Result = "completed"
	}
	p.saveLocked()
	p.mu.Unlock()

	p.cleanupUnusedTag(ctx, host, task, taskTag, snap.Torrents)
	return nil
}

func (p *BrushFlowPlugin) recordSnapshot(taskID, hash string) *TorrentRecord {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return nil
	}
	rec := p.state.Torrents[taskID][hash]
	if rec == nil {
		return nil
	}
	cp := *rec
	return &cp
}

func (p *BrushFlowPlugin) notifyDelete(ctx context.Context, host *pluginsdk.HostClient, task *TaskConfig, siteName, title, reason string) {
	if !task.Notify || host == nil {
		return
	}
	text := fmt.Sprintf("任务：%s\n站点：%s\n标题：%s\n原因：%s", task.Name, siteName, title, reason)
	if _, err := host.SendMessage(ctx, pluginsdk.NotifyMessageRequest{
		Source: "BrushFlow",
		MType:  "SiteMessage",
		Title:  "【刷流任务种子删除】",
		Text:   text,
	}); err != nil {
		log.Printf("[BrushFlow] 发送删种通知失败: %v", err)
	}
}

func tagsExcluded(tags []string, excludedRaw string) bool {
	excludedRaw = strings.TrimSpace(excludedRaw)
	if excludedRaw == "" {
		return false
	}
	for _, item := range strings.Split(excludedRaw, ",") {
		item = strings.TrimSpace(item)
		if item != "" && containsTag(tags, item) {
			return true
		}
	}
	return false
}

func evaluateDeleteCondition(task *TaskConfig, rec *TorrentRecord, lt liveTorrent, now time.Time, nowUnix int64) (bool, string) {
	complete := lt.Progress >= 1
	ordinary := recordOrdinary(task, rec)
	if !ordinary {
		if task.SiteHRActive || rec.SiteHRActive || rec.HitAndRun == nil || !*rec.HitAndRun {
			return false, "全站考核或 H&R 状态未知"
		}
		if !complete {
			return false, "H&R 种子未确认完成"
		}
		if task.HRSeedTime != nil && lt.SeedingTime >= int64(*task.HRSeedTime*3600) {
			return true, fmt.Sprintf("H&R 做种时间达到 %v 小时", *task.HRSeedTime)
		}
		if task.SeedRatio != nil && lt.Downloaded > 0 && lt.Ratio >= *task.SeedRatio {
			return true, fmt.Sprintf("H&R 分享率达到 %v", *task.SeedRatio)
		}
		return false, "H&R 种子尚未满足删除条件"
	}

	if task.DelNoFree && !complete && rec.Freedate != "" {
		if exp, ok := parseSiteTime(rec.Freedate, task.TimezoneOffset); ok && !now.Before(exp) {
			return true, "促销已过期"
		}
	}
	derivedSeeding := derivedSeedingTime(lt.CompletionOn, nowUnix)
	if task.SeedTime != nil && derivedSeeding >= int64(*task.SeedTime*3600) {
		return true, fmt.Sprintf("做种时间达到 %v 小时", *task.SeedTime)
	}
	if task.SeedRatio != nil && complete && lt.Ratio >= *task.SeedRatio {
		return true, fmt.Sprintf("分享率达到 %v", *task.SeedRatio)
	}
	if task.SeedSize != nil && float64(lt.Uploaded) >= *task.SeedSize*1024*1024*1024 {
		return true, fmt.Sprintf("上传量达到 %v GB", *task.SeedSize)
	}
	dltime := int64(0)
	if lt.AddedOn > 0 && nowUnix > lt.AddedOn {
		dltime = nowUnix - lt.AddedOn
	}
	if task.DownloadTime != nil && !complete && dltime >= int64(*task.DownloadTime*3600) {
		return true, fmt.Sprintf("下载耗时达到 %v 小时", *task.DownloadTime)
	}
	if task.SeedAvgSpeed != nil && derivedSeeding >= 30*60 {
		avg := lt.Uploaded
		if dltime > 0 {
			avg = lt.Uploaded / dltime
		}
		if float64(avg) <= *task.SeedAvgSpeed*1024 {
			return true, fmt.Sprintf("平均上传速度低于 %v KB/s", *task.SeedAvgSpeed)
		}
	}
	if task.SeedInactiveTime != nil && lt.LastActivity > 0 {
		inactive := nowUnix - lt.LastActivity
		if float64(inactive) >= *task.SeedInactiveTime*60 {
			return true, fmt.Sprintf("未活动时间达到 %v 分钟", *task.SeedInactiveTime)
		}
	}
	return false, "尚未满足删除条件"
}

func planConditionDeletes(task *TaskConfig, records map[string]*TorrentRecord, live map[string]liveTorrent, now time.Time, nowUnix int64) []deletePlan {
	var plans []deletePlan
	hashes := make([]string, 0, len(records))
	for hash := range records {
		hashes = append(hashes, hash)
	}
	sort.Strings(hashes)
	for _, hash := range hashes {
		rec := records[hash]
		if rec == nil || rec.Deleted {
			continue
		}
		lt, ok := live[hash]
		if !ok {
			continue
		}
		if tagsExcluded(lt.Tags, task.DeleteExceptTags) {
			continue
		}
		if should, reason := evaluateDeleteCondition(task, rec, lt, now, nowUnix); should {
			plans = append(plans, deletePlan{hash: hash, reason: reason, addedOn: lt.AddedOn, size: rec.Size})
		}
	}
	return plans
}

func planProxyDeletes(task *TaskConfig, records map[string]*TorrentRecord, live map[string]liveTorrent, now time.Time, nowUnix int64) []deletePlan {
	minGB, maxGB, err := parseDeleteRange(task.DeleteSizeRange)
	if err != nil {
		return nil
	}
	minSize := int64(minGB * 1024 * 1024 * 1024)
	maxSize := int64(maxGB * 1024 * 1024 * 1024)

	totalSize := int64(0)
	for _, rec := range records {
		if rec != nil && !rec.Deleted {
			totalSize += rec.Size
		}
	}

	var plans []deletePlan
	planned := make(map[string]bool)
	hashes := make([]string, 0, len(records))
	for hash := range records {
		hashes = append(hashes, hash)
	}
	sort.Strings(hashes)

	// 1) 动态阈值前置：促销过期或下载超时的普通种子直接清理。
	for _, hash := range hashes {
		rec := records[hash]
		if rec == nil || rec.Deleted || !recordOrdinary(task, rec) {
			continue
		}
		lt, ok := live[hash]
		if !ok || tagsExcluded(lt.Tags, task.DeleteExceptTags) {
			continue
		}
		complete := lt.Progress >= 1
		reason := ""
		if task.DelNoFree && !complete && rec.Freedate != "" {
			if exp, ok := parseSiteTime(rec.Freedate, task.TimezoneOffset); ok && !now.Before(exp) {
				reason = "促销已过期"
			}
		}
		if reason == "" && task.DownloadTime != nil && !complete && lt.AddedOn > 0 {
			if float64(nowUnix-lt.AddedOn) >= *task.DownloadTime*3600 {
				reason = fmt.Sprintf("下载耗时达到 %v 小时", *task.DownloadTime)
			}
		}
		if reason == "" {
			continue
		}
		plans = append(plans, deletePlan{hash: hash, reason: reason, addedOn: lt.AddedOn, size: rec.Size})
		planned[hash] = true
		totalSize -= rec.Size
		if totalSize < 0 {
			totalSize = 0
		}
	}
	if totalSize < maxSize {
		return plans
	}

	// 2) 达到上限后，先删除满足常规删除条件的种子，直到降到下限以内。
	for _, hash := range hashes {
		if totalSize <= minSize {
			break
		}
		if planned[hash] {
			continue
		}
		rec := records[hash]
		if rec == nil || rec.Deleted {
			continue
		}
		lt, ok := live[hash]
		if !ok || tagsExcluded(lt.Tags, task.DeleteExceptTags) {
			continue
		}
		if should, reason := evaluateDeleteCondition(task, rec, lt, now, nowUnix); should {
			plans = append(plans, deletePlan{
				hash: hash, reason: "触发动态删除阈值，" + reason, addedOn: lt.AddedOn, size: rec.Size,
			})
			planned[hash] = true
			totalSize -= rec.Size
			if totalSize < 0 {
				totalSize = 0
			}
		}
	}

	// 3) 仍超过下限时，按做种时间从长到短兜底删除已完成的普通种子。
	if totalSize > minSize {
		type candidate struct {
			hash string
			size int64
			seed int64
		}
		var fallback []candidate
		for _, hash := range hashes {
			if planned[hash] {
				continue
			}
			rec := records[hash]
			lt, ok := live[hash]
			if !ok || rec == nil || rec.Deleted || !recordOrdinary(task, rec) {
				continue
			}
			if lt.Progress < 1 || tagsExcluded(lt.Tags, task.DeleteExceptTags) {
				continue
			}
			fallback = append(fallback, candidate{hash: hash, size: rec.Size, seed: derivedSeedingTime(lt.CompletionOn, nowUnix)})
		}
		sort.SliceStable(fallback, func(i, j int) bool { return fallback[i].seed > fallback[j].seed })
		for _, cand := range fallback {
			if totalSize <= minSize {
				break
			}
			lt := live[cand.hash]
			plans = append(plans, deletePlan{
				hash: cand.hash, reason: "触发动态删除阈值，系统按做种时间清理", addedOn: lt.AddedOn, size: cand.size,
			})
			totalSize -= cand.size
		}
	}
	return plans
}

func (p *BrushFlowPlugin) filterProtectedDeletesLocked(task *TaskConfig, taskTag string, plans []deletePlan, liveTags map[string][]string, siteNames map[int64]string) []deletePlan {
	if len(plans) == 0 {
		return plans
	}
	out := make([]deletePlan, 0, len(plans))
	for _, plan := range plans {
		protected := false
		tags := liveTags[plan.hash]
		for _, other := range p.state.Tasks {
			if other == nil || other.ID == task.ID || other.Downloader != task.Downloader {
				continue
			}
			rows := p.state.Torrents[other.ID]
			rec := rows[plan.hash]
			if rec == nil {
				continue
			}
			otherTag := taskTagOf(other, siteNames[other.SiteID])
			// 对齐 v3 _retired_ordinary_record：其他任务的记录已删除、属于普通种，
			// 且实时标签恰好只剩当前任务标签（不含旧任务标签或全局标签）时才视为已退出保护。
			if rec.Deleted && recordOrdinary(other, rec) && len(tags) == 1 && tags[0] == taskTag &&
				otherTag != taskTag && !containsTag(tags, otherTag) && !containsTag(tags, globalBrushTag) {
				continue
			}
			protected = true
			break
		}
		if !protected {
			out = append(out, plan)
		}
	}
	return out
}

func (p *BrushFlowPlugin) archiveTaskLocked(task *TaskConfig, records, archived map[string]*TorrentRecord, nowUnix int64) {
	if task == nil || task.AutoArchiveDays == nil || *task.AutoArchiveDays <= 0 || records == nil || archived == nil {
		return
	}
	threshold := int64(*task.AutoArchiveDays * 86400)
	for hash, rec := range records {
		if rec == nil || !rec.Deleted {
			continue
		}
		if rec.DeletedTime == 0 || nowUnix-rec.DeletedTime > threshold {
			archived[hash] = rec
			delete(records, hash)
		}
	}
}

func (p *BrushFlowPlugin) cleanupUnusedTag(ctx context.Context, host *pluginsdk.HostClient, task *TaskConfig, taskTag string, rows []map[string]any) {
	if host == nil || taskTag == "" {
		return
	}
	for _, row := range rows {
		if lt, ok := parseLiveTorrent(row); ok && containsTag(lt.Tags, taskTag) {
			return
		}
	}
	resp, err := host.ListDownloaderTags(ctx, task.Downloader)
	if err != nil || resp == nil {
		return
	}
	for _, tag := range resp.Tags {
		if tag != taskTag {
			continue
		}
		if _, err := host.DeleteDownloaderTags(ctx, pluginsdk.DeleteDownloaderTagsRequest{
			Downloader: task.Downloader,
			Tags:       []string{taskTag},
			UnusedOnly: true,
		}); err != nil {
			log.Printf("[BrushFlow] 清理未使用标签 %s 失败: %v", taskTag, err)
		}
		return
	}
}
