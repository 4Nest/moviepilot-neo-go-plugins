package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

// ---------- 全局动态删种（对齐 v3 _collect/_select/_run_global_dynamic_delete） ----------

type globalAssoc struct {
	taskID string
	rec    *TorrentRecord
}

type globalRow struct {
	task         *TaskConfig
	rec          *TorrentRecord
	hash         string
	downloader   string
	size         int64
	addedOn      int64
	preReason    string
	condReason   string
	proxyDelete  bool
	completed    bool
	hitAndRun    bool
	seedingTime  int64
	associations []globalAssoc
	deleteReason string
}

func retiredOrdinaryRecord(owner *TaskConfig, rec *TorrentRecord, current *TaskConfig, currentTag string, tags []string, siteNames map[int64]string) bool {
	if rec == nil || !rec.Deleted || !recordOrdinary(owner, rec) {
		return false
	}
	if len(tags) != 1 || tags[0] != currentTag {
		return false
	}
	ownerTag := taskTagOf(owner, siteNames[owner.SiteID])
	return ownerTag != currentTag && !containsTag(tags, ownerTag) && !containsTag(tags, globalBrushTag)
}

// selectGlobalDeletePlan 按 V4 优先级从跨任务候选中生成全局动态删种计划。
func selectGlobalDeletePlan(candidates []*globalRow, totalSize, minSize, maxSize int64) ([]*globalRow, int64, bool) {
	selected := make([]*globalRow, 0, len(candidates))
	selectedKeys := map[string]bool{}
	remaining := totalSize
	selectRow := func(c *globalRow, reason string, dynamic bool) {
		if c == nil || selectedKeys[c.downloader+"\x00"+c.hash] {
			return
		}
		selectedKeys[c.downloader+"\x00"+c.hash] = true
		c.deleteReason = reason
		if dynamic {
			c.deleteReason = "触发全局动态删除阈值，" + reason
		}
		selected = append(selected, c)
		remaining -= c.size
		if remaining < 0 {
			remaining = 0
		}
	}
	for _, c := range candidates {
		if c.preReason != "" {
			selectRow(c, c.preReason, false)
		}
	}
	if remaining < maxSize {
		return selected, remaining, false
	}
	for _, c := range candidates {
		if remaining <= minSize {
			break
		}
		if !c.proxyDelete && c.condReason != "" {
			selectRow(c, c.condReason, false)
		}
	}
	if remaining > minSize {
		for _, c := range candidates {
			if remaining <= minSize {
				break
			}
			if c.proxyDelete && c.condReason != "" {
				selectRow(c, c.condReason, true)
			}
		}
	}
	if remaining > minSize {
		fallback := make([]*globalRow, 0, len(candidates))
		for _, c := range candidates {
			if c.proxyDelete && c.completed && !c.hitAndRun {
				fallback = append(fallback, c)
			}
		}
		sort.SliceStable(fallback, func(i, j int) bool { return fallback[i].seedingTime > fallback[j].seedingTime })
		for _, c := range fallback {
			if remaining <= minSize {
				break
			}
			selectRow(c, "触发全局动态删除阈值，系统按做种时间清理", false)
		}
	}
	return selected, remaining, true
}

func (p *BrushFlowPlugin) runGlobalDynamicDeletes(ctx context.Context, report *RunReport) (int, error) {
	settings := p.settingsSnapshot()
	if settings == nil || !settings.GlobalProxyDelete || strings.TrimSpace(settings.GlobalDeleteSizeRange) == "" {
		return 0, nil
	}
	host := p.hostSnapshot()
	if host == nil {
		return 0, fmt.Errorf("宿主未连接")
	}
	if !p.globalMu.TryLock() {
		return 0, nil
	}
	defer p.globalMu.Unlock()

	minGB, maxGB, derr := parseDeleteRange(settings.GlobalDeleteSizeRange)
	if derr != nil {
		return 0, derr
	}
	minSize := int64(minGB * 1024 * 1024 * 1024)
	maxSize := int64(maxGB * 1024 * 1024 * 1024)

	snaps, serr := host.ListDownloaders(ctx)
	if serr != nil {
		return 0, fmt.Errorf("全局动态删种获取下载器失败: %w", serr)
	}
	snapByName := make(map[string]*pluginsdk.DownloaderSnapshot, len(snaps))
	for i := range snaps {
		snapByName[snaps[i].Name] = &snaps[i]
	}
	siteNames := map[int64]string{}
	if sites, lerr := host.ListSites(ctx); lerr == nil {
		for i := range sites {
			if nm := strings.TrimSpace(sites[i].Name); nm != "" {
				siteNames[sites[i].ID] = nm
			}
		}
	}

	now := time.Now()
	nowUnix := now.Unix()

	var selected []*globalRow

	p.mu.Lock()
	if p.state == nil || len(p.state.Tasks) == 0 {
		p.mu.Unlock()
		return 0, nil
	}
	tasks := append([]*TaskConfig(nil), p.state.Tasks...)

	// 第一步：刷新所有启用任务的托管记录实时状态（与 check.go 统一刷新口径），并缓存下载器快照。
	type dlSnapParsed struct {
		live     map[string]liveTorrent
		liveTags map[string][]string
	}
	parsedSnaps := make(map[string]dlSnapParsed, len(snaps))
	for _, t := range tasks {
		if t == nil || !t.Enabled {
			continue
		}
		snap := snapByName[t.Downloader]
		if snap == nil || strings.TrimSpace(snap.Error) != "" {
			p.mu.Unlock()
			return 0, fmt.Errorf("全局动态删种获取下载器 [%s] 种子失败，本轮已中止", t.Downloader)
		}
		parsed, ok := parsedSnaps[t.Downloader]
		if !ok {
			live, liveTags, _ := buildLiveSnapshot(snap.Torrents)
			parsed = dlSnapParsed{live: live, liveTags: liveTags}
			parsedSnaps[t.Downloader] = parsed
		}
		records := p.state.Torrents[t.ID]
		if records == nil {
			continue
		}
		for hash, rec := range records {
			if rec == nil {
				continue
			}
			lt, exists := parsed.live[hash]
			if !exists {
				if !t.StrictAdmission && !rec.Deleted {
					rec.Deleted = true
					rec.DeletedTime = nowUnix
				}
				continue
			}
			if rec.Deleted {
				if rec.AddedOn > 0 && lt.AddedOn > 0 && rec.AddedOn != lt.AddedOn {
					continue
				}
				rec.Deleted = false
				rec.DeletedTime = 0
			}
			refreshRecordFromLive(t, siteNames[t.SiteID], rec, lt, nowUnix)
		}
	}

	// 第二步：构建只读、不可变的跨任务关联快照，彻底消除遍历顺序依赖。
	rawAssociations := map[string][]globalAssoc{}
	for _, t := range tasks {
		if t == nil {
			continue
		}
		for hash, rec := range p.state.Torrents[t.ID] {
			if rec == nil {
				continue
			}
			key := t.Downloader + "\x00" + hash
			rawAssociations[key] = append(rawAssociations[key], globalAssoc{taskID: t.ID, rec: rec})
		}
	}

	candidateRows := map[string][]*globalRow{}
	var totalSize int64
	counted := map[string]bool{}

	for _, t := range tasks {
		if t == nil || !t.Enabled {
			continue
		}
		parsed := parsedSnaps[t.Downloader]
		records := p.state.Torrents[t.ID]
		if records == nil {
			continue
		}

		hashes := make([]string, 0, len(records))
		for h := range records {
			hashes = append(hashes, h)
		}
		sort.Strings(hashes)
		for _, hash := range hashes {
			rec := records[hash]
			if rec == nil || rec.Deleted {
				continue
			}
			lt, ok := parsed.live[hash]
			if !ok {
				continue
			}
			key := t.Downloader + "\x00" + hash
			if !counted[key] {
				sz := lt.TotalSize
				if sz <= 0 {
					sz = rec.Size
				}
				totalSize += sz
				counted[key] = true
			}
		}

		tag := taskTagOf(t, siteNames[t.SiteID])
		for _, hash := range hashes {
			rec := records[hash]
			if rec == nil || rec.Deleted {
				continue
			}
			lt, ok := parsed.live[hash]
			if !ok || tagsExcluded(lt.Tags, t.DeleteExceptTags) {
				continue
			}
			key := t.Downloader + "\x00" + hash

			// 基于不可变 rawAssociations[key] 计算当前任务视角下的有效关联，绝不原地修改共享切片。
			rawAssoc := rawAssociations[key]
			activeAssocs := make([]globalAssoc, 0, len(rawAssoc))
			for _, a := range rawAssoc {
				owner := taskByID(tasks, a.taskID)
				if owner == nil {
					continue
				}
				if owner.ID != t.ID && retiredOrdinaryRecord(owner, a.rec, t, tag, parsed.liveTags[hash], siteNames) {
					continue
				}
				activeAssocs = append(activeAssocs, a)
			}

			preReason := ""
			if recordOrdinary(t, rec) {
				if t.DelNoFree && lt.Progress < 1 && strings.TrimSpace(rec.Freedate) != "" {
					if exp, ok := parseSiteTime(rec.Freedate, t.TimezoneOffset); ok && !now.Before(exp) {
						preReason = "促销已过期"
					}
				}
				if preReason == "" && t.DownloadTime != nil && lt.Progress < 1 && lt.AddedOn > 0 {
					if float64(nowUnix-lt.AddedOn) >= *t.DownloadTime*3600 {
						preReason = fmt.Sprintf("下载耗时达到 %v 小时", *t.DownloadTime)
					}
				}
			}
			condReason := ""
			if !t.StrictAdmission {
				if should, reason := evaluateDeleteCondition(t, rec, lt, now, nowUnix); should {
					condReason = reason
				}
			}
			size := lt.TotalSize
			if size <= 0 {
				size = rec.Size
			}
			row := &globalRow{
				task:         t,
				rec:          rec,
				hash:         hash,
				downloader:   t.Downloader,
				size:         size,
				addedOn:      lt.AddedOn,
				preReason:    preReason,
				condReason:   condReason,
				proxyDelete:  t.ProxyDelete,
				completed:    lt.Progress >= 1,
				hitAndRun:    !recordOrdinary(t, rec),
				seedingTime:  derivedSeedingTime(lt.CompletionOn, nowUnix),
				associations: activeAssocs,
			}
			candidateRows[key] = append(candidateRows[key], row)
		}
	}

	keys := make([]string, 0, len(candidateRows))
	for k := range candidateRows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	candidates := make([]*globalRow, 0, len(keys))
	for _, key := range keys {
		rows := candidateRows[key]
		if len(rows) != 1 || len(rows[0].associations) != 1 {
			continue
		}
		candidates = append(candidates, rows[0])
	}

	selected, _, _ = selectGlobalDeletePlan(candidates, totalSize, minSize, maxSize)
	// 使用 TaskConfig 值拷贝，避免将 p.state.Tasks 原始指针带出锁外导致并发 Data Race。
	type notifyItem struct {
		task     TaskConfig
		siteName string
		title    string
		reason   string
	}
	notify := make([]notifyItem, 0, len(selected))
	p.mu.Unlock()

	if len(selected) == 0 {
		p.persistStateLogged()
		return 0, nil
	}

	deleted := 0
	for _, entry := range selected {
		addedOn := entry.addedOn
		if addedOn <= 0 {
			if report != nil {
				report.addReason("缺少 added_on，跳过删除")
			}
			continue
		}
		ok, msg, derr := host.DeleteTorrent(ctx, pluginsdk.DeleteTorrentRequest{
			Downloader:  entry.downloader,
			Hash:        entry.hash,
			AddedOn:     &addedOn,
			DeleteFiles: true,
		})
		if derr != nil || !ok {
			log.Printf("[BrushFlow] 全局动态删种删除种子失败 %s: %v %s", entry.hash, derr, msg)
			if report != nil {
				report.addReason("全局动态删种删除失败")
			}
			continue
		}
		p.mu.Lock()
		entryRecorded := false
		for _, a := range entry.associations {
			rows := p.state.Torrents[a.taskID]
			if rows == nil {
				continue
			}
			title := ""
			if a.rec != nil {
				title = a.rec.Title
			}
			if rec := rows[entry.hash]; rec != nil {
				rec.Deleted = true
				rec.DeletedTime = nowUnix
				if rec.Title != "" {
					title = rec.Title
				}
			}
			owner := taskByID(p.state.Tasks, a.taskID)
			if owner == nil {
				continue
			}
			notify = append(notify, notifyItem{
				task:     *owner,
				siteName: siteNames[owner.SiteID],
				title:    title,
				reason:   entry.deleteReason,
			})
			entryRecorded = true
		}
		if entryRecorded {
			deleted++
		}
		p.mu.Unlock()
	}

	p.persistStateLogged()

	for i := range notify {
		n := &notify[i]
		p.notifyDelete(ctx, host, &n.task, n.siteName, n.title, n.reason)
	}
	return deleted, nil
}

func taskByID(tasks []*TaskConfig, id string) *TaskConfig {
	for _, t := range tasks {
		if t != nil && t.ID == id {
			return t
		}
	}
	return nil
}
