package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func (p *Plugin) saveCompletionSnapshotFromSub(ctx context.Context, sub *Sub, seriesStatus string) {
	if sub == nil || sub.tmdbID() <= 0 || !sub.isTV() || sub.TotalEpisode <= 0 {
		return
	}
	cfg := snapshotSubscribeConfig(sub)
	p.updateState(func(st *State) {
		out := st.Snapshots[:0]
		for _, s := range st.Snapshots {
			if s != nil && s.MediaSource == sub.MediaSource && s.MediaID == sub.MediaID && s.Season == sub.Season && s.EpisodeGroupID == sub.EpisodeGroup {
				continue
			}
			out = append(out, s)
		}
		st.Snapshots = append(out, &CompletionSnapshot{MediaSource: sub.MediaSource, MediaID: sub.MediaID, Season: sub.Season, EpisodeGroupID: sub.EpisodeGroup, ScopeSource: "main_season", TotalAtCompletion: sub.TotalEpisode, CompletedAt: nowFloat(), SubscribeConfig: cfg, SubscribeImage: firstNonEmpty(sub.Backdrop, sub.Poster)})
	})
	logInfo("已登记订阅完成快照", map[string]any{"sub_id": sub.ID, "name": sub.label(), "total": sub.TotalEpisode})
}

func (p *Plugin) saveCompletionSnapshotFromEvent(d pluginsdk.SubscribeLifecycleEventData) {
	if !p.isEnabled() || d.SubscribeID <= 0 {
		return
	}
	sub := subFromLifecycle(d)
	if sub == nil || sub.tmdbID() <= 0 || !sub.isTV() || sub.TotalEpisode <= 0 {
		logWarn("完成事件缺少有效总集数，跳过保存完成快照", map[string]any{"sub_id": sub.ID})
		return
	}
	cfg := snapshotSubscribeConfig(sub)
	p.updateState(func(st *State) {
		out := st.Snapshots[:0]
		for _, s := range st.Snapshots {
			if s != nil && s.MediaSource == sub.MediaSource && s.MediaID == sub.MediaID && s.Season == sub.Season && s.EpisodeGroupID == sub.EpisodeGroup {
				continue
			}
			out = append(out, s)
		}
		st.Snapshots = append(out, &CompletionSnapshot{MediaSource: sub.MediaSource, MediaID: sub.MediaID, Season: sub.Season, EpisodeGroupID: sub.EpisodeGroup, ScopeSource: "main_season", TotalAtCompletion: sub.TotalEpisode, CompletedAt: nowFloat(), SubscribeConfig: cfg, SubscribeImage: firstNonEmpty(sub.Backdrop, sub.Poster)})
	})
	logInfo("已完成事件登记订阅完成快照", map[string]any{"sub_id": sub.ID, "name": sub.label(), "total": sub.TotalEpisode})
}

func snapshotSubscribeConfig(sub *Sub) map[string]any {
	m := map[string]any{
		"name": sub.Name, "year": sub.Year, "media_source": sub.MediaSource, "media_id": sub.MediaID,
		"season": sub.Season, "episode_group": sub.EpisodeGroup, "type": sub.Type,
		"keyword": sub.Keyword, "save_path": sub.SavePath, "sites": sub.Sites, "downloader": sub.Downloader,
		"filter": sub.Filter, "filter_groups": sub.FilterGroups, "include": sub.Include, "exclude": sub.Exclude,
		"quality": sub.Quality, "resolution": sub.Resolution, "effect": sub.Effect,
		"search_imdbid": sub.SearchIMDBID, "custom_words": sub.CustomWords, "media_category": sub.MediaCategory,
		"username": sub.Username,
	}
	if sub.BestVersion {
		m["best_version"] = 1
	} else {
		m["best_version"] = 0
	}
	if sub.BestVersionFull {
		m["best_version_full"] = 1
	} else {
		m["best_version_full"] = 0
	}
	return m
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (p *Plugin) runCompletionVerify(ctx context.Context) {
	if !p.isEnabled() {
		return
	}
	p.cleanupExpiredSnapshots()
	var snaps []*CompletionSnapshot
	p.readState(func(st *State) {
		for _, s := range st.Snapshots {
			if s != nil {
				cp := *s
				cp.SubscribeConfig = cloneMap(s.SubscribeConfig)
				snaps = append(snaps, &cp)
			}
		}
	})
	for _, snap := range snaps {
		if snap.TotalAtCompletion <= 0 {
			continue
		}
		if snap.MediaSource != "" && !strings.EqualFold(snap.MediaSource, "themoviedb") {
			continue
		}
		if snap.MediaID == "" {
			continue
		}
		tmdbID, err := parseInt64Strict(snap.MediaID)
		if err != nil || tmdbID <= 0 {
			continue
		}
		eps, err := p.tmdbEpisodes(ctx, int(tmdbID), snap.Season, snap.EpisodeGroupID)
		if err != nil || len(eps) <= snap.TotalAtCompletion {
			continue
		}
		current := len(eps)
		ok, err := p.rebuildFromSnapshot(ctx, snap, current)
		if err != nil {
			logWarn("自动纠错重建订阅失败", map[string]any{"snapshot": snap.MediaSource + ":" + snap.MediaID, "error": err.Error()})
			continue
		}
		if ok {
			p.removeSnapshot(snap)
			oldTotal := snap.TotalAtCompletion
			name := snapshotName(snap)
			p.notifyMaintenance(name+" 检测到新增集数，已自动纠错", fmt.Sprintf("集数变化：%d → %d", oldTotal, current))
			logInfo("自动纠错已重建订阅", map[string]any{"name": name, "old": oldTotal, "current": current})
		}
	}
}

func parseInt64Strict(s string) (int64, error) {
	var n int64
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
	if err != nil {
		return 0, err
	}
	return n, nil
}

func snapshotName(snap *CompletionSnapshot) string {
	if snap == nil {
		return "未知订阅"
	}
	if snap.SubscribeConfig != nil {
		if name, ok := snap.SubscribeConfig["name"].(string); ok && strings.TrimSpace(name) != "" {
			if snap.Season > 0 {
				return fmt.Sprintf("%s S%d", strings.TrimSpace(name), snap.Season)
			}
			return strings.TrimSpace(name)
		}
	}
	return fmt.Sprintf("%s:%s S%d", snap.MediaSource, snap.MediaID, snap.Season)
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (p *Plugin) rebuildFromSnapshot(ctx context.Context, snap *CompletionSnapshot, currentTotal int) (bool, error) {
	subs, err := p.listAllSubscribes(ctx)
	if err != nil {
		return false, err
	}
	var matched, fullBV []*Sub
	for i := range subs {
		s := subFromItem(&subs[i])
		if s == nil || !strings.EqualFold(s.MediaSource, snap.MediaSource) || s.MediaID != snap.MediaID || s.Season != snap.Season || strings.TrimSpace(s.EpisodeGroup) != strings.TrimSpace(snap.EpisodeGroupID) {
			continue
		}
		matched = append(matched, s)
		if s.isFullBestVersion() {
			fullBV = append(fullBV, s)
		}
	}
	host := p.hostClient()
	if host == nil {
		return false, fmt.Errorf("宿主客户端未初始化")
	}
	if len(fullBV) > 0 {
		var ids []int64
		for _, s := range fullBV {
			ids = append(ids, s.ID)
		}
		if _, err := host.RemoveSubscribes(ctx, ids); err != nil {
			return false, err
		}
		matched = nil
	} else if len(matched) > 0 {
		oldTotal := snap.TotalAtCompletion
		reqStart := oldTotal + 1
		reqBV := snapshotBestVersionMode(snap)
		for _, s := range matched {
			actualStart := s.StartEpisode
			if actualStart <= 0 {
				actualStart = 1
			}
			if actualStart <= reqStart && s.TotalEpisode >= currentTotal && s.BestVersion == (reqBV == 1) && !s.BestVersionFull {
				return true, nil
			}
		}
		// 已有其它订阅但尚未覆盖新增集，保留快照等待主程序或后续巡检处理。
		return false, nil
	}
	cfg := snap.SubscribeConfig
	if cfg == nil {
		cfg = map[string]any{}
	}
	oldTotal := snap.TotalAtCompletion
	req := pluginsdk.AddSubscribeRequest{
		Title: stringFromMap(cfg, "name"), Year: stringFromMap(cfg, "year"), Type: "电视剧",
		MediaSource: snap.MediaSource, MediaID: snap.MediaID, Season: intPtr(snap.Season), EpisodeGroup: snap.EpisodeGroupID,
		StartEpisode: intPtr(oldTotal + 1), TotalEpisode: intPtr(currentTotal),
		Keyword: stringFromMap(cfg, "keyword"), SavePath: stringFromMap(cfg, "save_path"),
		Downloader: stringFromMap(cfg, "downloader"), Filter: stringFromMap(cfg, "filter"),
		Include: stringFromMap(cfg, "include"), Exclude: stringFromMap(cfg, "exclude"),
		Quality: stringFromMap(cfg, "quality"), Resolution: stringFromMap(cfg, "resolution"),
		Effect: stringFromMap(cfg, "effect"), CustomWords: stringFromMap(cfg, "custom_words"),
		MediaCategory: stringFromMap(cfg, "media_category"),
		BestVersion:   snapshotBestVersionMode(snap), BestVersionFull: false,
		ManualTotalEpisode: boolPtr(false), State: "N", Username: firstNonEmpty(stringFromMap(cfg, "username"), pluginName),
		ExistOK: true, SkipNotify: true,
	}
	if n, err := parseInt64Strict(snap.MediaID); err == nil && n > 0 {
		req.TMDBID = intPtr(int(n))
	}
	if sites, ok := cfg["sites"].([]any); ok {
		for _, v := range sites {
			if n, ok := v.(float64); ok && n > 0 {
				req.Sites = append(req.Sites, int64(n))
			}
		}
	}
	if groups, ok := cfg["filter_groups"].([]any); ok {
		for _, v := range groups {
			if s, ok := v.(string); ok {
				req.FilterGroups = append(req.FilterGroups, s)
			}
		}
	}
	res, err := host.CreateSubscribe(ctx, req)
	if err != nil {
		return false, err
	}
	if res == nil || !res.Success || res.SubscribeID <= 0 {
		if res != nil && res.Message != "" {
			return false, fmt.Errorf("%s", res.Message)
		}
		return false, fmt.Errorf("宿主未返回新建订阅")
	}
	return true, nil
}

func stringFromMap(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok && v != nil {
		return strings.TrimSpace(fmt.Sprint(v))
	}
	return ""
}

func snapshotBestVersionMode(snap *CompletionSnapshot) int {
	if snap == nil || snap.SubscribeConfig == nil {
		return 0
	}
	bv := mapIntValue(snap.SubscribeConfig["best_version"])
	full := mapIntValue(snap.SubscribeConfig["best_version_full"])
	if bv != 0 && full == 0 {
		return 1
	}
	return 0
}

func mapIntValue(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case bool:
		if x {
			return 1
		}
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			return n
		}
	}
	return 0
}

func (p *Plugin) removeSnapshot(snap *CompletionSnapshot) {
	if snap == nil {
		return
	}
	p.updateState(func(st *State) {
		out := st.Snapshots[:0]
		for _, s := range st.Snapshots {
			if s != nil && s.MediaSource == snap.MediaSource && s.MediaID == snap.MediaID && s.Season == snap.Season && s.EpisodeGroupID == snap.EpisodeGroupID {
				continue
			}
			out = append(out, s)
		}
		st.Snapshots = out
	})
}

func (p *Plugin) cleanupExpiredSnapshots() int {
	days := p.config().VerifyRetentionDays
	if days <= 0 {
		return 0
	}
	cutoff := nowFloat() - float64(days)*86400
	removed := 0
	p.updateState(func(st *State) {
		out := st.Snapshots[:0]
		for _, s := range st.Snapshots {
			if s != nil && s.CompletedAt > 0 && s.CompletedAt < cutoff {
				removed++
				continue
			}
			out = append(out, s)
		}
		st.Snapshots = out
	})
	return removed
}
