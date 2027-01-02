package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func (p *Plugin) runBackfillNow(ctx context.Context) {
	cfg := p.config()
	if !cfg.Enabled {
		return
	}
	subs, err := p.listAllSubscribes(ctx)
	if err != nil {
		return
	}
	scanned, updated, skipped := 0, 0, 0
	for i := range subs {
		sub := subFromItem(&subs[i])
		if sub == nil || !sub.BestVersion || (!sub.isMovie() && !sub.isTV()) {
			continue
		}
		if !sub.isEpisodeBestVersion() {
			continue
		}
		scanned++
		episodes := p.libraryEpisodes(ctx, sub)
		if len(episodes) == 0 {
			skipped++
			continue
		}
		host := p.hostClient()
		if host == nil {
			skipped++
			continue
		}
		if _, err := host.BackfillSubscribeEpisodes(ctx, pluginsdk.BackfillSubscribeEpisodesRequest{SubscribeID: sub.ID, Episodes: episodes, MarkBestSatisfied: true}); err != nil {
			logWarn("洗版回填失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
			skipped++
			continue
		}
		updated++
	}
	logInfo("洗版下载事实回填完成", map[string]any{"scanned": scanned, "updated": updated, "skipped": skipped})
	p.notifyMaintenance("洗版下载事实回填完成", fmt.Sprintf("扫描 %d 个分集洗版订阅，成功回填 %d 个，跳过 %d 个", scanned, updated, skipped))
}

func (p *Plugin) libraryEpisodes(ctx context.Context, sub *Sub) []int {
	res, err := p.resolveMissing(ctx, sub)
	if err != nil || res == nil {
		return nil
	}
	set := map[int]bool{}
	for _, ep := range res.LibraryEpisodes {
		if ep > 0 {
			set[ep] = true
		}
	}
	for _, ep := range res.ExistingEpisodes {
		if ep > 0 {
			set[ep] = true
		}
	}
	var out []int
	for ep := range set {
		out = append(out, ep)
	}
	sortInts(out)
	return out
}

func sortInts(v []int) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j] < v[j-1]; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}

// startBestVersion 在普通订阅完成时按配置创建洗版订阅。
func (p *Plugin) startBestVersion(ctx context.Context, sub *Sub) (int64, error) {
	cfg := p.config()
	if sub == nil || sub.BestVersion || cfg.BestVersionType == "no" {
		return 0, nil
	}
	if !cfg.bestVersionTypeMatch(sub.isMovie()) {
		return 0, nil
	}
	if sub.isMovie() && sub.CurrentPriority >= 100 {
		p.notifyStatus(sub, sub.label()+" 已达顶档，跳过洗版订阅", "", "best_version")
		return 0, nil
	}
	if cfg.BestVersionType == "tv_episode" && sub.isTV() {
		n := p.relatedDownloadCount(ctx, sub)
		if n <= 1 {
			logInfo("分集下载记录不足，跳过自动创建洗版订阅", map[string]any{"sub_id": sub.ID, "downloads": n})
			return 0, nil
		}
	}
	req := addRequestFromSub(sub)
	req.BestVersion = 1
	req.BestVersionFull = sub.isTV()
	req.ManualTotalEpisode = boolPtr(false)
	req.ExistOK = true
	req.SkipNotify = true
	if sub.isMovie() {
		req.BestVersionFull = false
		if strings.TrimSpace(cfg.BestVersionMovieSavePath) != "" {
			req.SavePath = strings.TrimSpace(cfg.BestVersionMovieSavePath)
		}
	} else if strings.TrimSpace(cfg.BestVersionTVSavePath) != "" {
		req.SavePath = strings.TrimSpace(cfg.BestVersionTVSavePath)
	}
	if strings.TrimSpace(req.Username) == "" {
		req.Username = pluginName
	}
	host := p.hostClient()
	if host == nil {
		return 0, fmt.Errorf("宿主客户端未初始化")
	}
	res, err := host.CreateSubscribe(ctx, req)
	if err != nil {
		p.notifyStatus(sub, sub.label()+" 添加洗版订阅失败", err.Error(), "best_version")
		return 0, err
	}
	if res == nil || !res.Success || res.SubscribeID <= 0 {
		msg := "宿主未返回订阅 ID"
		if res != nil && res.Message != "" {
			msg = res.Message
		}
		p.notifyStatus(sub, sub.label()+" 添加洗版订阅失败", msg, "best_version")
		return 0, fmt.Errorf("%s", msg)
	}
	logInfo("已自动创建洗版订阅", map[string]any{"source_sub_id": sub.ID, "new_sub_id": res.SubscribeID, "movie": sub.isMovie()})
	p.notifyStatus(sub, sub.label()+" 已添加洗版订阅", fmt.Sprintf("新订阅 ID：%d", res.SubscribeID), "best_version")
	return res.SubscribeID, nil
}

func (p *Plugin) relatedDownloadCount(ctx context.Context, sub *Sub) int {
	host := p.hostClient()
	if host == nil {
		return 0
	}
	page, err := host.ListTransferHistory(ctx, pluginsdk.ListTransferHistoryRequest{SubscribeID: sub.ID, Count: 200})
	if err != nil || page == nil {
		return 0
	}
	return len(page.Items)
}

func (p *Plugin) backfillBestVersion(ctx context.Context, sub *Sub, scene string) {
	if sub == nil || !p.config().BestVersionBackfill || !sub.isEpisodeBestVersion() {
		return
	}
	key := strconvFormatInt(sub.ID)
	now := nowFloat()
	skip := false
	p.updateState(func(st *State) {
		task := st.Subscribes[key]
		if task == nil {
			task = &SubscribeTask{}
			st.Subscribes[key] = task
		}
		if task.BackfillAt > 0 && now-task.BackfillAt < 600 {
			skip = true
			return
		}
		task.BackfillAt = now
	})
	if skip {
		return
	}
	eps := p.libraryEpisodes(ctx, sub)
	if len(eps) == 0 {
		return
	}
	host := p.hostClient()
	if host == nil {
		return
	}
	if _, err := host.BackfillSubscribeEpisodes(ctx, pluginsdk.BackfillSubscribeEpisodesRequest{SubscribeID: sub.ID, Episodes: eps, MarkBestSatisfied: true}); err != nil {
		logWarn("订阅事件回填洗版失败", map[string]any{"sub_id": sub.ID, "scene": scene, "error": err.Error()})
	} else {
		logInfo("已回填洗版已下载集", map[string]any{"sub_id": sub.ID, "episodes": eps})
	}
}

func (p *Plugin) runBestVersionCheck(ctx context.Context) {
	cfg := p.config()
	if !cfg.Enabled || cfg.BestVersionType == "no" {
		return
	}
	subs, err := p.listAllSubscribes(ctx)
	if err != nil {
		return
	}
	for i := range subs {
		sub := subFromItem(&subs[i])
		if sub == nil || !sub.BestVersion || (!sub.isMovie() && !sub.isTV()) {
			continue
		}
		if sub.State == "S" || sub.State == "H" {
			continue
		}
		meta, _ := p.tmdbMetadata(ctx, sub.mediaType(), sub.tmdbID())
		episodes, _ := p.tmdbEpisodes(ctx, sub.tmdbID(), sub.Season, sub.EpisodeGroup)
		if sub.isEpisodeBestVersion() {
			res, _ := p.resolveMissing(ctx, sub)
			satisfied := res != nil && (res.BestVersionSatisfied || res.Complete)
			if cfg.BestVersionEpisodeToFull && satisfied && !p.hasActiveDownloads(sub.ID) {
				if ok := p.convertEpisodeBestVersionToFull(ctx, sub, meta, episodes); ok {
					continue
				}
			}
			if p.episodeBestVersionOverdue(ctx, sub, satisfied) {
				target := sub.targetEpisodes()
				if len(target) > 0 {
					if host := p.hostClient(); host != nil {
						if _, err := host.MutateSubscribeBestVersion(ctx, pluginsdk.MutateSubscribeBestVersionRequest{SubscribeID: sub.ID, Action: "mark_satisfied", Episodes: target}); err != nil {
							logWarn("标记分集洗版完成失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
						} else {
							p.notifyStatus(sub, sub.label()+" 分集洗版超过时限，已标记洗版优先级为完成", fmt.Sprintf("时限 %d 天", cfg.BestVersionEpisodeDays), "best_version")
						}
					}
				}
			}
			continue
		}
		if p.fullBestVersionOverdue(sub) {
			if host := p.hostClient(); host != nil {
				if _, err := host.MutateSubscribeBestVersion(ctx, pluginsdk.MutateSubscribeBestVersionRequest{SubscribeID: sub.ID, Action: "mark_satisfied", Episodes: []int{0}}); err != nil {
					logWarn("标记洗版完成失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
				} else {
					days := cfg.BestVersionTVRemainingDays
					if sub.isMovie() {
						days = cfg.BestVersionMovieDays
					}
					p.notifyStatus(sub, fmt.Sprintf("%s 洗版超过时限（%d天），已标记洗版优先级为完成", sub.label(), days), "", "best_version")
				}
			}
		}
	}
}

func (p *Plugin) episodeBestVersionOverdue(ctx context.Context, sub *Sub, satisfied bool) bool {
	days := p.config().BestVersionEpisodeDays
	if days <= 0 || !satisfied || p.hasActiveDownloads(sub.ID) {
		return false
	}
	d, ok := parseDateStr(sub.LastUpdate)
	if !ok {
		d, ok = parseDateStr(sub.Date)
	}
	if !ok {
		return false
	}
	return time.Since(d) >= time.Duration(days)*24*time.Hour
}

func (p *Plugin) fullBestVersionOverdue(sub *Sub) bool {
	cfg := p.config()
	days := cfg.BestVersionTVRemainingDays
	if sub.isMovie() {
		days = cfg.BestVersionMovieDays
	}
	if days <= 0 {
		return false
	}
	now := nowFloat()
	var last float64
	p.readState(func(st *State) {
		for _, t := range st.Torrents {
			if t != nil && t.SubscribeID == sub.ID && t.Time > last {
				last = t.Time
			}
		}
	})
	anchor := 0.0
	p.updateState(func(st *State) {
		task := st.Subscribes[strconvFormatInt(sub.ID)]
		if task == nil {
			task = &SubscribeTask{}
			st.Subscribes[strconvFormatInt(sub.ID)] = task
		}
		if task.BestVersionAnchor == 0 {
			task.BestVersionAnchor = now
		}
		anchor = task.BestVersionAnchor
	})
	if last < anchor {
		last = anchor
	}
	return now-last > float64(days)*86400
}

func (p *Plugin) convertEpisodeBestVersionToFull(ctx context.Context, sub *Sub, meta *pluginsdk.TMDBMetadataResponse, episodes []pluginsdk.TMDBEpisodeItem) bool {
	cfg := p.config()
	req := pluginsdk.UpdateSubscribeRequest{ID: sub.ID, BestVersion: boolPtr(true), BestVersionFull: boolPtr(true), State: stringPtr("N"), ManualTotalEpisode: boolPtr(false)}
	if strings.TrimSpace(cfg.BestVersionTVSavePath) != "" {
		req.SavePath = stringPtr(strings.TrimSpace(cfg.BestVersionTVSavePath))
	}
	host := p.hostClient()
	if host == nil {
		return false
	}
	if _, err := host.UpdateSubscribe(ctx, req); err != nil {
		logWarn("分集洗版转全集失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
		return false
	}
	p.notifyStatus(sub, sub.label()+" 分集洗版集数已符合目标集数，已转为全集洗版订阅", "", "best_version")
	return true
}

func stringPtr(s string) *string { return &s }
