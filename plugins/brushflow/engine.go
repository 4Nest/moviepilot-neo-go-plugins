package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

var (
	errTaskBusy     = errors.New("任务已有操作正在执行")
	errTaskDisabled = errors.New("插件或任务未启用")
)

type siteRatioStatus struct {
	Enabled   bool     `json:"enabled"`
	Target    *float64 `json:"target,omitempty"`
	Current   *float64 `json:"current,omitempty"`
	Available bool     `json:"available"`
	Unlimited bool     `json:"unlimited"`
	Reached   bool     `json:"reached"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

func (p *BrushFlowPlugin) hostSnapshot() *pluginsdk.HostClient {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.host
}

func (p *BrushFlowPlugin) hostSupports(feature string) bool {
	if feature == "" {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.features[strings.ToLower(strings.TrimSpace(feature))]
}

// hasHostFeature 结合 Init 宣告与宿主能力探测接口，安全判断宿主是否支持某特性并缓存探测结果。
func (p *BrushFlowPlugin) hasHostFeature(ctx context.Context, host *pluginsdk.HostClient, feature string) bool {
	key := strings.ToLower(strings.TrimSpace(feature))
	if key == "" {
		return true
	}
	p.mu.Lock()
	if supported, known := p.features[key]; known {
		p.mu.Unlock()
		return supported
	}
	p.mu.Unlock()
	if host == nil {
		return false
	}
	supported := host.HasHostFeature(ctx, feature)
	p.mu.Lock()
	if p.features == nil {
		p.features = make(map[string]bool)
	}
	p.features[key] = supported
	p.mu.Unlock()
	return supported
}

func (p *BrushFlowPlugin) operationContext() (context.Context, context.CancelFunc) {
	p.mu.Lock()
	base := p.baseCtx
	p.mu.Unlock()
	if base == nil {
		base = context.Background()
	}
	return context.WithTimeout(base, 20*time.Minute)
}

func (p *BrushFlowPlugin) reserveTaskOperation(taskID, op string) (*sync.Mutex, error) {
	p.mu.Lock()
	lock := p.opLocks[taskID]
	if lock == nil {
		lock = &sync.Mutex{}
		p.opLocks[taskID] = lock
	}
	p.mu.Unlock()

	if !lock.TryLock() {
		return nil, errTaskBusy
	}

	p.mu.Lock()
	if p.state == nil || !p.state.Settings.Enabled {
		p.mu.Unlock()
		lock.Unlock()
		return nil, errTaskDisabled
	}
	task := findTaskLocked(p.state, taskID)
	if task == nil || !task.Enabled {
		p.mu.Unlock()
		lock.Unlock()
		return nil, errTaskDisabled
	}
	rt := p.state.Runtime[taskID]
	if rt != nil && (rt.State == "queued" || rt.State == "running") {
		p.mu.Unlock()
		lock.Unlock()
		return nil, errTaskBusy
	}
	p.state.Runtime[taskID] = &TaskRuntime{State: "queued", Operation: op}
	p.mu.Unlock()
	return lock, nil
}

func (p *BrushFlowPlugin) enqueueTaskOperation(taskID, op string) error {
	lock, err := p.reserveTaskOperation(taskID, op)
	if err != nil {
		return err
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		_, _ = p.executeTaskOperation(taskID, op, lock)
	}()
	return nil
}

func (p *BrushFlowPlugin) runTaskOperationSync(taskID, op string) (*RunReport, error) {
	lock, err := p.reserveTaskOperation(taskID, op)
	if err != nil {
		return nil, err
	}
	return p.executeTaskOperation(taskID, op, lock)
}

func (p *BrushFlowPlugin) executeTaskOperation(taskID, op string, lock *sync.Mutex) (*RunReport, error) {
	defer lock.Unlock()
	started := time.Now()
	report := newRunReport(op, started)

	p.mu.Lock()
	if p.state == nil {
		p.mu.Unlock()
		report.Result = "task_missing"
		report.finish(time.Now())
		return report, errors.New("插件状态未初始化")
	}
	task := findTaskLocked(p.state, taskID)
	if task == nil {
		delete(p.state.Runtime, taskID)
		p.mu.Unlock()
		report.Result = "task_missing"
		report.finish(time.Now())
		return report, errors.New("刷流任务不存在")
	}
	taskCopy := *task
	if !p.state.Settings.Enabled || !task.Enabled {
		p.state.Runtime[taskID] = &TaskRuntime{State: "idle"}
		p.mu.Unlock()
		report.Result = "disabled"
		report.finish(time.Now())
		return report, errTaskDisabled
	}
	p.state.Runtime[taskID] = &TaskRuntime{State: "running", Operation: op}
	if op == "brush" {
		p.state.LastBrush[taskID] = started.Unix()
	} else {
		p.state.LastCheck[taskID] = started.Unix()
	}
	p.mu.Unlock()

	ctx, cancel := p.operationContext()
	defer cancel()

	var err error
	switch op {
	case "brush":
		err = p.doBrush(ctx, &taskCopy, report)
	case "check":
		err = p.doCheck(ctx, &taskCopy, report)
	default:
		err = fmt.Errorf("未知操作: %s", op)
		report.Result = "unsupported"
	}
	if err != nil {
		report.Error = err.Error()
		if report.Result == "" {
			report.Result = "error"
		}
	}
	report.finish(time.Now())

	shouldSave := false
	p.mu.Lock()
	if findTaskLocked(p.state, taskID) != nil {
		p.appendRunLocked(taskID, report)
		p.state.Runtime[taskID] = &TaskRuntime{State: "idle", LastError: report.Error}
		shouldSave = true
	}
	p.mu.Unlock()
	if shouldSave {
		p.persistStateLogged()
	}
	return report, err
}

func (p *BrushFlowPlugin) appendRunLocked(taskID string, report *RunReport) {
	if p.state == nil || report == nil {
		return
	}
	hist := p.state.Runs[taskID]
	next := make([]RunReport, 0, len(hist)+1)
	next = append(next, *report)
	next = append(next, hist...)
	if len(next) > maxRunHistory {
		next = next[:maxRunHistory]
	}
	p.state.Runs[taskID] = next
}

// ---------- 站点分享率 ----------

func siteRatioStatusFor(task *TaskConfig, site *pluginsdk.SiteSummary, items []pluginsdk.SiteUserDataItem) siteRatioStatus {
	status := siteRatioStatus{Enabled: task.SiteRatioControl, Target: task.SiteRatioTarget}
	if !task.SiteRatioControl || task.SiteRatioTarget == nil {
		return status
	}
	var matched *pluginsdk.SiteUserDataItem
	for i := range items {
		item := &items[i]
		if item.SiteID == task.SiteID {
			matched = item
			break
		}
	}
	if matched == nil && site != nil {
		want := normalizeDomain(site.Domain)
		for i := range items {
			item := &items[i]
			if want != "" && normalizeDomain(item.Domain) == want {
				matched = item
				break
			}
		}
	}
	if matched == nil {
		return status
	}
	if matched.Ratio == 0 && matched.Upload <= 0 && matched.Download <= 0 {
		return status
	}
	status.Available = true
	status.Unlimited = matched.Ratio == 0 && matched.Upload > 0 && matched.Download <= 0
	if !status.Unlimited {
		cur := matched.Ratio
		status.Current = &cur
	}
	status.Reached = status.Unlimited || matched.Ratio >= *task.SiteRatioTarget
	if matched.UpdatedAt != "" {
		status.UpdatedAt = matched.UpdatedAt
	} else {
		status.UpdatedAt = strings.TrimSpace(strings.Join([]string{matched.UpdatedDay, matched.UpdatedTime}, " "))
	}
	return status
}

func evaluateSiteRatio(task *TaskConfig, site *pluginsdk.SiteSummary, items []pluginsdk.SiteUserDataItem, now time.Time) (bool, string, siteRatioStatus) {
	status := siteRatioStatusFor(task, site, items)
	if !status.Enabled {
		return true, "", status
	}
	if !status.Available {
		return false, "暂无站点分享率统计，等待数据更新", status
	}
	if task.StrictAdmission {
		if status.UpdatedAt == "" {
			return false, "站点分享率统计过期或时间未知", status
		}
		stamp, err := time.ParseInLocation("2006-01-02 15:04:05", status.UpdatedAt, time.Local)
		if err != nil {
			return false, "站点分享率统计过期或时间未知", status
		}
		age := now.Sub(stamp)
		if age < 0 || age > 24*time.Hour {
			return false, "站点分享率统计过期或时间未知", status
		}
	}
	if status.Reached {
		current := "无限"
		if status.Current != nil {
			current = fmt.Sprintf("%.2f", *status.Current)
		}
		return false, fmt.Sprintf("站点分享率 %s，已达到目标 %.2f", current, *task.SiteRatioTarget), status
	}
	return true, "", status
}

// ---------- 刷流 ----------

func (p *BrushFlowPlugin) doBrush(ctx context.Context, task *TaskConfig, report *RunReport) error {
	host := p.hostSnapshot()
	if host == nil {
		report.Result = "downloader_unavailable"
		return errors.New("宿主未连接")
	}
	if !p.hasHostFeature(ctx, host, pluginsdk.HostFeatureSiteBrowse) {
		report.Result = "browse_failed"
		return errors.New("宿主版本不支持站点浏览能力 site.browse.v1，请升级核心")
	}
	if !isInActiveRange(task.ActiveTimeRange, time.Now()) {
		report.Result = "outside_active_time"
		report.addReason("不在开启时间段")
		return nil
	}

	sites, err := host.ListSites(ctx)
	if err != nil {
		report.Result = "site_missing"
		return fmt.Errorf("获取站点列表失败: %w", err)
	}
	var site *pluginsdk.SiteSummary
	for i := range sites {
		if sites[i].ID == task.SiteID {
			site = &sites[i]
			break
		}
	}
	if site == nil {
		report.Result = "site_missing"
		return fmt.Errorf("站点 %d 不存在", task.SiteID)
	}
	siteName := site.Name

	if task.SiteRatioControl {
		var userData []pluginsdk.SiteUserDataItem
		if resp, uerr := host.ListSiteUserData(ctx); uerr == nil && resp != nil {
			userData = resp.Items
		} else if uerr != nil {
			log.Printf("[BrushFlow] 获取站点分享率统计失败: %v", uerr)
		}
		ok, reason, _ := evaluateSiteRatio(task, site, userData, time.Now())
		if !ok {
			report.Result = "site_ratio_blocked"
			report.addReason(reason)
			return nil
		}
	}

	taskTag := task.Tag
	if taskTag == "" {
		taskTag = "刷流-" + siteName
	}

	snapshots, err := host.ListDownloaders(ctx)
	if err != nil {
		report.Result = "downloader_unavailable"
		return fmt.Errorf("获取下载器列表失败: %w", err)
	}
	snap := findSnapshot(snapshots, task.Downloader)
	if snap == nil {
		report.Result = "downloader_unavailable"
		return fmt.Errorf("下载器 %s 不存在", task.Downloader)
	}

	knownTags := p.knownBrushTags()
	taskDownloading := countDownloading(snap, func(tags []string) bool { return containsTag(tags, taskTag) })
	globalDownloading := countGlobalDownloading(snapshots, knownTags)
	settings := p.settingsSnapshot()

	seedingSize, globalSeedingSize := p.seedingSizes(task.ID)
	if task.StrictAdmission {
		if reason, _ := p.strictInventory(ctx, host, task, "", nil); reason != "" {
			report.Result = "precondition_blocked"
			report.addReason(reason)
			return nil
		}
	}
	if ok, reason := evaluateGlobalAndTaskLimits(task, settings, snapshots, snap, taskDownloading, globalDownloading, seedingSize, globalSeedingSize, true); !ok {
		report.Result = "precondition_blocked"
		report.addReason(reason)
		return nil
	}

	var subscribeTitles []string
	if task.ExceptSubscribe {
		var serr error
		subscribeTitles, serr = p.subscribeTitles(ctx, host, task.StrictAdmission)
		if serr != nil {
			log.Printf("[BrushFlow] 读取订阅列表失败（继续刷流）: %v", serr)
			if task.StrictAdmission {
				report.Result = "admission_stopped"
				report.addReason("无法核对订阅")
				return nil
			}
		}
	}

	browseResp, err := host.BrowseSite(ctx, pluginsdk.SiteBrowseRequest{SiteID: task.SiteID, Page: 0})
	if err != nil {
		report.Result = "browse_failed"
		return fmt.Errorf("站点浏览失败: %w", err)
	}
	items := browseResp.Items
	if len(items) == 0 {
		report.Result = "no_candidates"
		return nil
	}
	report.SourceCount = len(items)

	if len(subscribeTitles) > 0 {
		filtered := items[:0]
		for _, item := range items {
			if containsAnyFold(item.Title, item.Description, subscribeTitles) {
				report.SubscriptionExcluded++
				continue
			}
			filtered = append(filtered, item)
		}
		items = filtered
		if report.SubscriptionExcluded > 0 {
			report.ReasonCounts["命中订阅内容"] += report.SubscriptionExcluded
		}
	}
	report.CandidateCount = len(items)
	if len(items) == 0 {
		report.Result = "completed"
		return nil
	}

	sort.SliceStable(items, func(i, j int) bool { return items[i].PubDate > items[j].PubDate })

	includeRe, _ := compileCaseInsensitive(task.Include)
	excludeRe, _ := compileCaseInsensitive(task.Exclude)

	// 跨任务加种临界区使用 brushMu 串行化，并在锁内重新核对最新全局并发/磁盘/带宽上限，
	// 彻底防止多任务并发加种突破 GlobalMaxDlCount / GlobalDiskSize。
	p.brushMu.Lock()
	defer p.brushMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	snapshots, err = host.ListDownloaders(ctx)
	if err != nil {
		report.Result = "downloader_unavailable"
		return fmt.Errorf("获取下载器列表失败: %w", err)
	}
	snap = findSnapshot(snapshots, task.Downloader)
	if snap == nil {
		report.Result = "downloader_unavailable"
		return fmt.Errorf("下载器 %s 不存在", task.Downloader)
	}
	knownTags = p.knownBrushTags()
	taskDownloading = countDownloading(snap, func(tags []string) bool { return containsTag(tags, taskTag) })
	globalDownloading = countGlobalDownloading(snapshots, knownTags)
	settings = p.settingsSnapshot()
	seedingSize, globalSeedingSize = p.seedingSizes(task.ID)
	if !task.StrictAdmission {
		if ok, reason := evaluateGlobalAndTaskLimits(task, settings, snapshots, snap, taskDownloading, globalDownloading, seedingSize, globalSeedingSize, true); !ok {
			report.Result = "precondition_blocked"
			report.addReason(reason)
			return nil
		}
	}

	supportsTicket := p.hasHostFeature(ctx, host, pluginsdk.HostFeatureSiteBrowseTicket)
	supportsSkipSystemTags := p.hasHostFeature(ctx, host, pluginsdk.HostFeatureDownloaderAddSkipSystemTags)

	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		// 候选循环内只复查并发限制，带宽/容量在开始前已检查。
		// 严格准入任务改为每次执行全量快照清点（与 v3 __evaluate_pre_conditions_for_brush 一致）。
		if task.StrictAdmission {
			if reason, _ := p.strictInventory(ctx, host, task, "", nil); reason != "" {
				report.Result = "precondition_blocked"
				report.addReason(reason)
				break
			}
		} else if ok, reason := evaluateConcurrencyLimits(task, settings, taskDownloading, globalDownloading); !ok {
			report.Result = "precondition_blocked"
			report.addReason(reason)
			break
		}
		if ok, reason := evaluateSizeCondition(task, settings, seedingSize, int64(item.Size), globalSeedingSize); !ok {
			report.addReason(reason)
			continue
		}

		allowed, reason := p.evaluateBrushCandidate(task, siteName, taskTag, item, includeRe, excludeRe)
		if !allowed {
			report.addReason(reason)
			continue
		}
		useTicket := item.DownloadTicket != "" && supportsTicket
		if item.TorrentID == "" && !useTicket {
			report.addReason("缺少种子下载标识")
			continue
		}

		fetchReq := pluginsdk.SiteFetchTorrentRequest{
			SiteID:         task.SiteID,
			TimeoutSeconds: 60,
		}
		if useTicket {
			fetchReq.DownloadTicket = item.DownloadTicket
		} else {
			fetchReq.TorrentID = item.TorrentID
		}
		torrentResp, ferr := host.FetchSiteTorrent(ctx, fetchReq)
		if ferr != nil {
			log.Printf("[BrushFlow] 获取种子失败 %s (ticket=%v ticket_len=%d torrent_id=%s): %v", item.Title, useTicket, len(item.DownloadTicket), item.TorrentID, ferr)
			report.addReason("获取种子失败")
			if task.StrictAdmission {
				report.Result = "admission_stopped"
				break
			}
			continue
		}
		if torrentResp == nil || len(torrentResp.Data) == 0 {
			report.addReason("获取种子失败")
			if task.StrictAdmission {
				report.Result = "admission_stopped"
				break
			}
			continue
		}

		// 严格准入加种闸门（对齐 v3 __download）：解析 .torrent 核对 info_hash / 实际体积，
		// 再用真实体积复查候选条件、全量快照清点与容量上限，任何一环失败都停止新增。
		expectedHash := ""
		if task.StrictAdmission {
			meta, merr := inspectTorrentBytes(torrentResp.Data)
			if merr != nil {
				report.addReason("下载器添加失败")
				report.Result = "admission_stopped"
				break
			}
			expectedHash = meta.InfoHash
			p.mu.Lock()
			_, exists := p.state.Torrents[task.ID][expectedHash]
			p.mu.Unlock()
			if exists {
				report.addReason("下载器添加失败")
				report.Result = "admission_stopped"
				break
			}
			item.Size = meta.TotalSize
			if ok, reason := p.evaluateBrushCandidate(task, siteName, taskTag, item, includeRe, excludeRe); !ok {
				report.addReason(reason)
				report.Result = "admission_stopped"
				break
			}
			if reason, _ := p.strictInventory(ctx, host, task, expectedHash, nil); reason != "" {
				report.addReason(reason)
				report.Result = "admission_stopped"
				break
			}
			if ok, reason := evaluateSizeCondition(task, settings, seedingSize, item.Size, globalSeedingSize); !ok {
				report.addReason(reason)
				report.Result = "admission_stopped"
				break
			}
		}

		upLimit := int64(0)
		if task.UpSpeed != nil {
			upLimit = int64(*task.UpSpeed * 1024)
		}
		dlLimit := int64(0)
		if task.DlSpeed != nil {
			dlLimit = int64(*task.DlSpeed * 1024)
		}
		addResp, aerr := host.AddTorrent(ctx, pluginsdk.AddTorrentRequest{
			Downloader:         task.Downloader,
			TorrentBase64:      base64.StdEncoding.EncodeToString(torrentResp.Data),
			SavePath:           task.SavePath,
			Tags:               []string{taskTag},
			Category:           task.QbCategory,
			UploadLimitBytes:   upLimit,
			DownloadLimitBytes: dlLimit,
			SkipSystemTags:     supportsSkipSystemTags,
		})
		if aerr != nil {
			log.Printf("[BrushFlow] 添加种子失败 %s: %v", item.Title, aerr)
			report.addReason("下载器添加失败")
			if task.StrictAdmission {
				report.Result = "admission_stopped"
				break
			}
			continue
		}
		// 严格拦截 AlreadyExists：下载器中已存在的种子（可能为人工或订阅种子）绝不覆写标签、绝不纳管、绝不删文件。
		if addResp == nil || !addResp.Success || addResp.AlreadyExists || strings.TrimSpace(addResp.Hash) == "" {
			reason := "下载器添加失败"
			if addResp != nil && addResp.AlreadyExists {
				reason = "下载器已存在该种子"
			}
			report.addReason(reason)
			if task.StrictAdmission {
				report.Result = "admission_stopped"
				break
			}
			continue
		}
		// 刷流种子只由刷流插件自己管理，不能附带宿主系统必需标签（TORRENT_TAG），
		// 否则会被自动整理（秒传/刮削/入库）、死种巡检等任务接管。
		// 宿主支持 skip_system_tags 时已在加种请求中跳过；仅对旧宿主且确认新添加的种子覆盖标签。
		if !supportsSkipSystemTags {
			tagResp, serr := host.SetTorrentTags(ctx, pluginsdk.SetTorrentTagsRequest{
				Downloader: task.Downloader,
				Hashes:     []string{addResp.Hash},
				Tags:       []string{taskTag},
				Mode:       pluginsdk.TorrentTagModeSet,
			})
			if serr != nil {
				log.Printf("[BrushFlow] 加种后覆盖标签失败 %s: %v", item.Title, serr)
			} else if tagResp != nil && !tagResp.Success {
				log.Printf("[BrushFlow] 加种后覆盖标签未成功 %s: %s", item.Title, tagResp.Message)
			}
		}

		hash := strings.ToLower(strings.TrimSpace(addResp.Hash))
		if task.StrictAdmission && !strings.EqualFold(hash, expectedHash) {
			log.Printf("[BrushFlow] 严格准入：下载器返回的 hash 与种子不匹配 %s != %s", hash, expectedHash)
			report.addReason("下载器添加失败")
			report.Result = "admission_stopped"
			break
		}
		nowUnix := time.Now().Unix()
		hit := item.HitAndRun
		if task.SiteHRActive {
			hit = true
		}
		rec := &TorrentRecord{
			Hash:                 hash,
			TaskID:               task.ID,
			TaskName:             task.Name,
			Site:                 task.SiteID,
			SiteName:             siteName,
			Title:                item.Title,
			Description:          item.Description,
			Size:                 item.Size,
			Pubdate:              item.PubDate,
			PageURL:              sanitizeHTTPURL(item.PageURL),
			Freedate:             item.FreeDate,
			TorrentID:            item.TorrentID,
			DownloadVolumeFactor: item.DownloadVolumeFactor,
			UploadVolumeFactor:   item.UploadVolumeFactor,
			HitAndRun:            &hit,
			SiteHRActive:         task.SiteHRActive,
			Labels:               append([]string(nil), item.Labels...),
			AddedOn:              nowUnix,
			LastActivity:         nowUnix,
			Time:                 nowUnix,
			StrictOwned:          task.StrictAdmission,
		}

		p.mu.Lock()
		if p.state.Torrents[task.ID] == nil {
			p.state.Torrents[task.ID] = make(map[string]*TorrentRecord)
		}
		if _, exists := p.state.Torrents[task.ID][hash]; exists {
			p.mu.Unlock()
			report.addReason("重复种子")
			continue
		}
		p.state.Torrents[task.ID][hash] = rec
		p.mu.Unlock()
		p.persistStateLogged()

		taskDownloading++
		globalDownloading++
		seedingSize += int64(item.Size)
		globalSeedingSize += int64(item.Size)
		report.AddedCount++
		report.AddedTitles = append(report.AddedTitles, item.Title)
		infoLog("[BrushFlow] 任务 [%s] 新增种子: %s (%s)", task.Name, item.Title, formatBytes(int64(item.Size)))
		p.notifyAdd(ctx, host, task, siteName, item)
	}

	report.FilteredCount = report.CandidateCount - report.AddedCount
	if report.FilteredCount < 0 {
		report.FilteredCount = 0
	}
	if report.Result == "" {
		report.Result = "completed"
	}
	return nil
}

func findSnapshot(snapshots []pluginsdk.DownloaderSnapshot, name string) *pluginsdk.DownloaderSnapshot {
	for i := range snapshots {
		if snapshots[i].Name == name {
			return &snapshots[i]
		}
	}
	for i := range snapshots {
		if strings.EqualFold(snapshots[i].Name, name) {
			return &snapshots[i]
		}
	}
	return nil
}

func countDownloading(snap *pluginsdk.DownloaderSnapshot, match func([]string) bool) int {
	if snap == nil {
		return 0
	}
	count := 0
	for _, row := range snap.Torrents {
		lt, ok := parseLiveTorrent(row)
		if !ok {
			continue
		}
		if lt.Progress < 1 && (match == nil || match(lt.Tags)) {
			count++
		}
	}
	return count
}

func countGlobalDownloading(snapshots []pluginsdk.DownloaderSnapshot, knownTags map[string]struct{}) int {
	count := 0
	for i := range snapshots {
		snap := &snapshots[i]
		for _, row := range snap.Torrents {
			lt, ok := parseLiveTorrent(row)
			if !ok || lt.Progress >= 1 {
				continue
			}
			matched := false
			for _, tag := range lt.Tags {
				if _, ok := knownTags[tag]; ok {
					matched = true
					break
				}
			}
			if matched {
				count++
			}
		}
	}
	return count
}

func (p *BrushFlowPlugin) knownBrushTags() map[string]struct{} {
	tags := map[string]struct{}{globalBrushTag: {}}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return tags
	}
	for _, t := range p.state.Tasks {
		if t == nil {
			continue
		}
		if t.Tag != "" {
			tags[t.Tag] = struct{}{}
		}
	}
	return tags
}

func (p *BrushFlowPlugin) seedingSizes(taskID string) (taskSize, globalSize int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return 0, 0
	}
	for id, rows := range p.state.Torrents {
		var sum int64
		for _, rec := range rows {
			if rec != nil && !rec.Deleted {
				sum += rec.Size
			}
		}
		globalSize += sum
		if id == taskID {
			taskSize = sum
		}
	}
	return taskSize, globalSize
}

func (p *BrushFlowPlugin) globalSeedingSize() int64 {
	_, global := p.seedingSizes("")
	return global
}

func evaluateSizeCondition(task *TaskConfig, settings *Settings, currentSize, addSize, globalCurrentSize int64) (bool, string) {
	if settings != nil && settings.GlobalDiskSize != nil {
		estimated := globalCurrentSize + addSize
		if estimated > int64(*settings.GlobalDiskSize*1024*1024*1024) {
			return false, fmt.Sprintf("预计全局做种体积 %.1f GB，超过全局保种上限 %v GB", float64(estimated)/(1024*1024*1024), *settings.GlobalDiskSize)
		}
	}
	if task.DiskSize != nil {
		estimated := currentSize + addSize
		if estimated > int64(*task.DiskSize*1024*1024*1024) {
			return false, fmt.Sprintf("预计做种体积 %.1f GB，超过任务保种上限 %v GB", float64(estimated)/(1024*1024*1024), *task.DiskSize)
		}
	}
	return true, ""
}

func evaluateConcurrencyLimits(task *TaskConfig, settings *Settings, taskDownloading, globalDownloading int) (bool, string) {
	if settings != nil && settings.GlobalMaxDlCount != nil && globalDownloading >= *settings.GlobalMaxDlCount {
		return false, fmt.Sprintf("全局同时下载任务数达到上限 %d", *settings.GlobalMaxDlCount)
	}
	if task.MaxDlCount != nil && taskDownloading >= *task.MaxDlCount {
		return false, fmt.Sprintf("同时下载任务数达到上限 %d", *task.MaxDlCount)
	}
	return true, ""
}

func evaluateGlobalAndTaskLimits(task *TaskConfig, settings *Settings, snapshots []pluginsdk.DownloaderSnapshot, taskSnap *pluginsdk.DownloaderSnapshot, taskDownloading, globalDownloading int, seedingSize, globalSeedingSize int64, includeNetwork bool) (bool, string) {
	if !task.StrictAdmission {
		if ok, reason := evaluateConcurrencyLimits(task, settings, taskDownloading, globalDownloading); !ok {
			return false, reason
		}
	}
	if !includeNetwork {
		return true, ""
	}
	if ok, reason := evaluateSizeCondition(task, settings, seedingSize, 0, globalSeedingSize); !ok {
		return false, reason
	}
	var totalUpSpeed, totalDownSpeed float64
	for i := range snapshots {
		totalUpSpeed += snapshots[i].UploadSpeed
		totalDownSpeed += snapshots[i].DownloadSpeed
	}
	if settings != nil && settings.GlobalMaxUpSpeed != nil && totalUpSpeed >= *settings.GlobalMaxUpSpeed*1024 {
		return false, fmt.Sprintf("全局总上传带宽达到上限 %v KB/s", *settings.GlobalMaxUpSpeed)
	}
	if settings != nil && settings.GlobalMaxDlSpeed != nil && totalDownSpeed >= *settings.GlobalMaxDlSpeed*1024 {
		return false, fmt.Sprintf("全局总下载带宽达到上限 %v KB/s", *settings.GlobalMaxDlSpeed)
	}
	var taskUpSpeed, taskDownSpeed float64
	if taskSnap != nil {
		taskUpSpeed = taskSnap.UploadSpeed
		taskDownSpeed = taskSnap.DownloadSpeed
	}
	if task.MaxUpSpeed != nil && taskUpSpeed >= *task.MaxUpSpeed*1024 {
		return false, fmt.Sprintf("任务下载器上传带宽达到上限 %v KB/s", *task.MaxUpSpeed)
	}
	if task.MaxDlSpeed != nil && taskDownSpeed >= *task.MaxDlSpeed*1024 {
		return false, fmt.Sprintf("任务下载器下载带宽达到上限 %v KB/s", *task.MaxDlSpeed)
	}
	return true, ""
}

func (p *BrushFlowPlugin) evaluateBrushCandidate(task *TaskConfig, siteName, taskTag string, item pluginsdk.SiteBrowseItem, includeRe, excludeRe *regexp.Regexp) (bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return false, "插件状态未就绪"
	}

	// 同任务重复（包含历史已删除记录，避免删后又被立即重新加种）。
	safeItemURL := sanitizeHTTPURL(item.PageURL)
	for _, rec := range p.state.Torrents[task.ID] {
		if rec == nil {
			continue
		}
		if rec.Title != "" && rec.Title == item.Title && (rec.SiteName == "" || rec.SiteName == siteName) {
			return false, "重复种子"
		}
		if rec.PageURL != "" && safeItemURL != "" && rec.PageURL == safeItemURL && (rec.SiteName == "" || rec.SiteName == siteName) {
			return false, "重复种子"
		}
	}
	// 其他站点存在尚未下载完成的同名种子时跳过。
	for id, rows := range p.state.Torrents {
		if id == task.ID {
			continue
		}
		for _, rec := range rows {
			if rec == nil || rec.Deleted || rec.Title != item.Title || rec.SiteName == siteName {
				continue
			}
			if !recordComplete(rec) {
				return false, "其他站点存在尚未下载完成的相同种子"
			}
		}
	}

	if task.Freeleech != "" && item.DownloadVolumeFactor != 0 {
		return false, "非免费种子"
	}
	if task.Freeleech == "2xfree" && item.UploadVolumeFactor != 2 {
		return false, "非双倍上传种子"
	}
	if task.StrictAdmission {
		if reason := strictCandidate(task, item, siteName); reason != "" {
			return false, reason
		}
	}
	if task.HR == "yes" && (task.SiteHRActive || item.HitAndRun) {
		return false, "存在 H&R"
	}
	if includeRe != nil {
		if !includeRe.MatchString(item.Title) && !includeRe.MatchString(item.Description) {
			return false, "不符合包含规则"
		}
	}
	if excludeRe != nil {
		if excludeRe.MatchString(item.Title) || excludeRe.MatchString(item.Description) {
			return false, "符合排除规则"
		}
	}
	if task.Size != "" {
		lo, hi, single, err := parseFloatRange(task.Size)
		if err == nil {
			gb := float64(item.Size) / (1024 * 1024 * 1024)
			if single {
				if gb < lo {
					return false, "种子大小低于下限"
				}
			} else if gb < lo || gb > hi {
				return false, "种子大小不在范围内"
			}
		}
	}
	if task.Seeder != "" {
		lo, hi, single, err := parseFloatRange(task.Seeder)
		if err == nil {
			seeders := float64(item.Seeders)
			if single {
				if seeders > hi {
					return false, "做种人数超过上限"
				}
			} else if seeders < lo || seeders > hi {
				return false, "做种人数不在范围内"
			}
		}
	}
	if task.Pubtime != "" {
		lo, hi, single, err := parseFloatRange(task.Pubtime)
		if err == nil {
			minutes := 0.0
			if t, ok := parseSiteTime(item.PubDate, task.TimezoneOffset); ok {
				minutes = time.Since(t).Minutes()
			}
			if single {
				if minutes > hi {
					return false, "发布时间超过上限"
				}
			} else if minutes < lo || minutes > hi {
				return false, "发布时间不在范围内"
			}
		}
	}
	return true, ""
}

func strictCandidate(task *TaskConfig, item pluginsdk.SiteBrowseItem, siteName string) string {
	if item.SiteID != task.SiteID {
		return "候选站点不匹配"
	}
	if !task.ExceptSubscribe || task.Freeleech == "" || item.DownloadVolumeFactor != 0 {
		return "严格准入要求排除订阅且仅选免费"
	}
	if task.SiteHRActive && task.HR == "yes" {
		return "全站考核与排除 H&R 冲突"
	}
	if !task.SiteHRActive {
		if task.HR != "yes" || item.HitAndRun || task.NonHRLabel == "" || !containsTag(item.Labels, task.NonHRLabel) {
			return "缺少明确的免考核标记"
		}
	}
	if task.MinFreeMinutes == nil || *task.MinFreeMinutes <= 0 || item.Size <= 0 {
		return "免费时长要求或种子大小未知"
	}
	expiry, ok := parseSiteTime(item.FreeDate, task.TimezoneOffset)
	if !ok {
		return "免费截止时间未知"
	}
	required := float64(*task.MinFreeMinutes * 60)
	if task.DlSpeed != nil && *task.DlSpeed > 0 {
		estimate := float64(item.Size) / (*task.DlSpeed * 1024)
		if estimate > required {
			required = estimate
		}
	}
	if expiry.Sub(time.Now()).Seconds() < required {
		return "免费剩余时间不足"
	}
	return ""
}

func containsAnyFold(title, desc string, needles []string) bool {
	t := strings.ToLower(title)
	d := strings.ToLower(desc)
	for _, n := range needles {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" {
			continue
		}
		if strings.Contains(t, n) || strings.Contains(d, n) {
			return true
		}
	}
	return false
}

// subscribeTitles 读取活跃订阅名称、关键词，并（带缓存与限并发）解析 TMDB 中英文标题作为别名。
// strict=true 时（严格准入）任一订阅别名解析失败都会报错，避免漏排订阅。
func (p *BrushFlowPlugin) subscribeTitles(ctx context.Context, host *pluginsdk.HostClient, strict bool) ([]string, error) {
	subs, err := host.ListSubscribes(ctx, "")
	if err != nil {
		return nil, err
	}
	set := make(map[string]struct{})
	var setMu sync.Mutex
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			setMu.Lock()
			set[s] = struct{}{}
			setMu.Unlock()
		}
	}

	type job struct {
		key       string
		mediaType string
		tmdbID    int
	}
	var jobs []job
	for _, sub := range subs {
		add(sub.Name)
		add(sub.Keyword)
		mt := "tv"
		if sub.Type == "电影" {
			mt = "movie"
		}
		if sub.TMDBID > 0 {
			jobs = append(jobs, job{key: fmt.Sprintf("tmdb:%s:%d", mt, sub.TMDBID), mediaType: mt, tmdbID: sub.TMDBID})
		}
	}

	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	var cacheMu sync.Mutex
	var failMu sync.Mutex
	aliasFailed := false
	for _, j := range jobs {
		now := time.Now()
		p.aliasMu.Lock()
		ent, ok := p.aliasCache[j.key]
		p.aliasMu.Unlock()
		if ok && now.Before(ent.expiresAt) && (!strict || ent.Resolved) {
			for _, t := range ent.titles {
				add(t)
			}
			continue
		}
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			md, derr := host.GetTMDBMetadata(callCtx, j.mediaType, j.tmdbID, "zh-CN")
			titles := []string{}
			ttl := 6 * time.Hour
			resolved := derr == nil && md != nil &&
				(strings.TrimSpace(md.Title) != "" || strings.TrimSpace(md.OriginalTitle) != "")
			if resolved {
				if md.Title != "" {
					titles = append(titles, md.Title)
				}
				if md.OriginalTitle != "" {
					titles = append(titles, md.OriginalTitle)
				}
			} else {
				ttl = time.Hour
			}
			cacheMu.Lock()
			nowTs := time.Now()
			p.aliasMu.Lock()
			if p.aliasCache == nil {
				p.aliasCache = make(map[string]aliasCacheEntry)
			}
			p.aliasCache[j.key] = aliasCacheEntry{expiresAt: nowTs.Add(ttl), titles: titles, Resolved: resolved}
			p.trimAliasCacheLocked(nowTs)
			p.aliasMu.Unlock()
			cacheMu.Unlock()
			if strict && !resolved {
				failMu.Lock()
				aliasFailed = true
				failMu.Unlock()
			}
			for _, t := range titles {
				add(t)
			}
		}(j)
	}
	wg.Wait()
	if strict && aliasFailed {
		return nil, errors.New("无法核对订阅别名")
	}

	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out, nil
}

func (p *BrushFlowPlugin) notifyAdd(ctx context.Context, host *pluginsdk.HostClient, task *TaskConfig, siteName string, item pluginsdk.SiteBrowseItem) {
	if !task.Notify || host == nil {
		return
	}
	lines := []string{
		"任务：" + task.Name,
		"站点：" + siteName,
		"标题：" + item.Title,
	}
	if item.Description != "" {
		lines = append(lines, "内容："+item.Description)
	}
	if item.Size > 0 {
		lines = append(lines, "大小："+formatBytes(int64(item.Size)))
	}
	if item.PubDate != "" {
		lines = append(lines, "发布时间："+item.PubDate)
	}
	if item.Seeders > 0 {
		lines = append(lines, fmt.Sprintf("做种数：%d", item.Seeders))
	}
	if item.FreeDate != "" || item.DownloadVolumeFactor == 0 {
		lines = append(lines, "免费截止："+firstNonEmpty(item.FreeDate, "未知"))
	}
	lines = append(lines, fmt.Sprintf("H&R：%v", item.HitAndRun || task.SiteHRActive))
	_, err := host.SendMessage(ctx, pluginsdk.NotifyMessageRequest{
		Source: "BrushFlow",
		MType:  "SiteMessage",
		Title:  "【刷流任务种子下载】",
		Text:   strings.Join(lines, "\n"),
	})
	if err != nil {
		log.Printf("[BrushFlow] 发送加种通知失败: %v", err)
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// trimAliasCacheLocked 清理过期或超出容量上限的 TMDB 别名缓存条目（需持有 p.aliasMu）。
func (p *BrushFlowPlugin) trimAliasCacheLocked(now time.Time) {
	if len(p.aliasCache) <= maxAliasCacheEntries {
		return
	}
	for k, ent := range p.aliasCache {
		if !now.Before(ent.expiresAt) {
			delete(p.aliasCache, k)
		}
	}
	if len(p.aliasCache) <= maxAliasCacheEntries {
		return
	}
	type item struct {
		key string
		exp time.Time
	}
	list := make([]item, 0, len(p.aliasCache))
	for k, ent := range p.aliasCache {
		list = append(list, item{key: k, exp: ent.expiresAt})
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].exp.Equal(list[j].exp) {
			return list[i].exp.Before(list[j].exp)
		}
		return list[i].key < list[j].key
	})
	excess := len(p.aliasCache) - maxAliasCacheEntries
	for i := 0; i < excess; i++ {
		delete(p.aliasCache, list[i].key)
	}
}
