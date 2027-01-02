package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type PauseRecord struct {
	Reason string
	Since  float64
	Detail string
}

var dateInTextRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)

var pausePriority = map[string]int{"pre_air": 0, "airing_gap": 1, "auto_user": 2, "no_download": 2, "external": 3}

func (p *Plugin) getPauseRecord(sub *Sub) *PauseRecord {
	if sub == nil || sub.ID <= 0 {
		return nil
	}
	var rec *PauseRecord
	p.readState(func(st *State) {
		task := st.Subscribes[strconvFormatInt(sub.ID)]
		if task != nil && task.PauseReason != "" {
			rec = &PauseRecord{Reason: task.PauseReason, Since: task.PauseSince, Detail: task.PauseDetail}
		}
	})
	return rec
}

func (p *Plugin) isResumeGuarded(sub *Sub, reason string) (bool, int) {
	if sub == nil || reason == "external" {
		return false, 0
	}
	var active bool
	var remaining int
	p.readState(func(st *State) {
		task := st.Subscribes[strconvFormatInt(sub.ID)]
		if task != nil && task.ResumeGuardReason == reason && task.ResumeGuardUntil > nowFloat() {
			active = true
			remaining = int(task.ResumeGuardUntil - nowFloat())
		}
	})
	return active, remaining
}

func (p *Plugin) pauseSub(ctx context.Context, sub *Sub, rec PauseRecord, notify bool) bool {
	if sub == nil || sub.ID <= 0 || rec.Reason == "" {
		return false
	}
	cfg := p.config()
	if cfg.PauseEnhanced {
		if guarded, _ := p.isResumeGuarded(sub, rec.Reason); guarded {
			logDebug("暂停保护窗口内跳过自动暂停", map[string]any{"sub_id": sub.ID, "reason": rec.Reason})
			return false
		}
	}
	current := p.getPauseRecord(sub)
	if current != nil {
		curPrio := pausePriority[current.Reason]
		newPrio := pausePriority[rec.Reason]
		if newPrio < curPrio {
			return false
		}
	}
	if rec.Since == 0 {
		rec.Since = nowFloat()
	}
	isRefresh := current != nil && current.Reason == rec.Reason
	key := strconvFormatInt(sub.ID)
	p.updateState(func(st *State) {
		task := st.Subscribes[key]
		if task == nil {
			task = &SubscribeTask{}
			st.Subscribes[key] = task
		}
		task.PauseReason = rec.Reason
		task.PauseSince = rec.Since
		task.PauseDetail = rec.Detail
		if len(task.PendingSources) > 0 {
			task.PendingSources = map[string]PendingSource{}
			task.State = "S"
			task.Source = ""
			task.Reason = "暂停覆盖：" + rec.Reason
			task.ExitAt = nowFloat()
		}
	})
	if !isRefresh && sub.State != "S" {
		if err := p.setSubscribeStateDB(ctx, sub.ID, "S"); err != nil {
			logWarn("写入订阅暂停状态失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
			return false
		}
		sub.State = "S"
	}
	if notify && !isRefresh {
		label := map[string]string{"pre_air": "上映", "airing_gap": "播出", "auto_user": "用户规则"}[rec.Reason]
		if label == "" {
			label = rec.Reason
		}
		p.notifyStatus(sub, label+"满足订阅暂停，已标记暂停", rec.Detail, "pause")
	}
	return !isRefresh
}

func (p *Plugin) adoptExternalPause(sub *Sub, detail string) bool {
	if sub == nil || sub.ID <= 0 || sub.State != "S" || p.getPauseRecord(sub) != nil {
		return false
	}
	if detail == "" {
		detail = "外部暂停"
	}
	key := strconvFormatInt(sub.ID)
	now := nowFloat()
	p.updateState(func(st *State) {
		task := st.Subscribes[key]
		if task == nil {
			task = &SubscribeTask{}
			st.Subscribes[key] = task
		}
		if task.PauseReason != "" {
			return
		}
		task.PauseReason = "external"
		task.PauseSince = now
		task.PauseDetail = detail
	})
	return true
}

func (p *Plugin) resumeTimed(ctx context.Context, sub *Sub, notify bool) bool {
	if sub == nil || sub.ID <= 0 {
		return false
	}
	rec := p.getPauseRecord(sub)
	if rec == nil {
		return false
	}
	key := strconvFormatInt(sub.ID)
	p.updateState(func(st *State) {
		if task := st.Subscribes[key]; task != nil {
			task.PauseReason, task.PauseSince, task.PauseDetail = "", 0, ""
			task.ProbeScheduledAt, task.ProbeReason = 0, ""
		}
	})
	if sub.State != "R" {
		if err := p.setSubscribeStateDB(ctx, sub.ID, "R"); err != nil {
			logWarn("恢复订阅启用状态失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
			return false
		}
		sub.State = "R"
	}
	if notify {
		p.notifyStatus(sub, "暂停条件解除，订阅已恢复启用", pauseResumeDetail(rec), "pause")
	}
	return true
}

func pauseResumeDetail(rec *PauseRecord) string {
	if rec == nil {
		return "暂停条件已解除"
	}
	switch rec.Reason {
	case "pre_air":
		return "已进入订阅窗口"
	case "airing_gap":
		if m := dateInTextRe.FindString(rec.Detail); m != "" {
			return "下一集日期：" + m + "，已进入播出窗口"
		}
		return "已进入播出窗口"
	case "auto_user":
		return "用户规则暂停已解除"
	}
	return "暂停条件已解除"
}

func (p *Plugin) setResumeGuard(sub *Sub, reason string, hours int) {
	if sub == nil || reason == "external" {
		return
	}
	key := strconvFormatInt(sub.ID)
	until := nowFloat() + float64(maxInt(hours, 0))*3600
	p.updateState(func(st *State) {
		task := st.Subscribes[key]
		if task == nil {
			task = &SubscribeTask{}
			st.Subscribes[key] = task
		}
		task.ResumeGuardReason = reason
		task.ResumeGuardUntil = until
	})
}

func (p *Plugin) checkAutoPauseUser(ctx context.Context, sub *Sub) bool {
	if sub == nil || !p.config().PauseEnhanced {
		return false
	}
	if !p.config().autoPauseUserSet()[strings.TrimSpace(sub.Username)] {
		return false
	}
	rec := PauseRecord{Reason: "auto_user", Detail: fmt.Sprintf("用户 %s 的订阅自动暂停", sub.Username)}
	p.pauseSub(ctx, sub, rec, true)
	return true
}

func (p *Plugin) checkPreAir(ctx context.Context, sub *Sub, meta *pluginsdk.TMDBMetadataResponse, episodes []pluginsdk.TMDBEpisodeItem) *PauseRecord {
	if meta == nil {
		return nil
	}
	cfg := p.config()
	today := time.Now()
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.Local)
	if sub.isMovie() {
		if cfg.MovieAirPauseDays <= 0 {
			return nil
		}
		release, ok := parseDateStr(meta.ReleaseDate)
		if !ok {
			return &PauseRecord{Reason: "pre_air", Detail: "上映日期未知，暂停等待"}
		}
		if today.Before(release.AddDate(0, 0, -cfg.MovieAirPauseDays)) {
			return &PauseRecord{Reason: "pre_air", Detail: dateContext("上映日期", release, today) + "，暂未到订阅窗口"}
		}
		return nil
	}
	if !sub.isTV() || cfg.TVAirPauseDays <= 0 {
		return nil
	}
	air := tvSeasonAirDate(meta, sub.Season)
	if air.IsZero() {
		for _, ep := range episodes {
			if d := episodeAirDate(ep); !d.IsZero() {
				air = d
				break
			}
		}
	}
	if air.IsZero() {
		return &PauseRecord{Reason: "pre_air", Detail: "开播日期未知"}
	}
	if today.Before(air.AddDate(0, 0, -cfg.TVAirPauseDays)) {
		return &PauseRecord{Reason: "pre_air", Detail: dateContext("开播日期", air, today) + "，暂未到订阅窗口"}
	}
	return nil
}

func resolveAiringNextEpisode(sub *Sub, meta *pluginsdk.TMDBMetadataResponse, episodes []pluginsdk.TMDBEpisodeItem, today time.Time) *pluginsdk.TMDBEpisodeItem {
	firstPending := sub.firstPendingEpisode()
	if firstPending <= 0 {
		return nil
	}
	var candidates []pluginsdk.TMDBEpisodeItem
	if meta != nil && meta.NextEpisodeToAir != nil {
		ne := *meta.NextEpisodeToAir
		air := episodeAirDate(ne)
		if ne.EpisodeNumber == firstPending && !air.IsZero() && air.After(today) {
			candidates = append(candidates, ne)
		}
	}
	for _, ep := range episodes {
		if ep.EpisodeNumber != firstPending {
			continue
		}
		air := episodeAirDate(ep)
		if !air.IsZero() && air.After(today) {
			candidates = append(candidates, ep)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	best := candidates[0]
	for _, ep := range candidates[1:] {
		if episodeAirDate(ep).Before(episodeAirDate(best)) {
			best = ep
		}
	}
	return &best
}

func (p *Plugin) checkAiringGap(ctx context.Context, sub *Sub, meta *pluginsdk.TMDBMetadataResponse, episodes []pluginsdk.TMDBEpisodeItem) *PauseRecord {
	cfg := p.config()
	if cfg.AiringPauseDays <= 0 || sub == nil || !sub.isTV() {
		return nil
	}
	today := time.Now()
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.Local)
	seriesStatus := ""
	if meta != nil {
		seriesStatus = meta.Status
	}
	ev, _ := p.evaluateEvidence(ctx, sub, seriesStatus, meta != nil, false)
	if ev.PrimarySignal != nil && ev.PrimarySignal.Completed {
		return nil
	}
	next := resolveAiringNextEpisode(sub, meta, episodes, today)
	if next == nil {
		return nil
	}
	air := episodeAirDate(*next)
	if air.IsZero() {
		return nil
	}
	daysUntil := daysBetween(air, today)
	if daysUntil <= cfg.AiringPauseDays {
		return nil
	}
	if cfg.AiringPauseDelay > 0 {
		if last, ok := p.lastDownloadDate(ctx, sub); ok {
			if daysBetween(today, last) < cfg.AiringPauseDelay {
				return nil
			}
		}
	}
	return &PauseRecord{Reason: "airing_gap", Detail: dateContext("下一集日期", air, today)}
}

func (p *Plugin) shouldResumeAiringGap(ctx context.Context, sub *Sub, meta *pluginsdk.TMDBMetadataResponse, episodes []pluginsdk.TMDBEpisodeItem, rec *PauseRecord) bool {
	cfg := p.config()
	if cfg.AiringPauseDays <= 0 {
		return true
	}
	today := time.Now()
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.Local)
	seriesStatus := ""
	if meta != nil {
		seriesStatus = meta.Status
	}
	ev, _ := p.evaluateEvidence(ctx, sub, seriesStatus, meta != nil, false)
	if ev.PrimarySignal != nil && ev.PrimarySignal.Completed {
		return true
	}
	if rec != nil {
		if m := dateInTextRe.FindString(rec.Detail); m != "" {
			if d, ok := parseDateStr(m); ok && !d.After(today) {
				return true
			}
		}
	}
	next := resolveAiringNextEpisode(sub, meta, episodes, today)
	if next == nil {
		return false
	}
	air := episodeAirDate(*next)
	if air.IsZero() {
		return false
	}
	return daysBetween(air, today) <= cfg.AiringPauseDays
}

func (p *Plugin) lastDownloadDate(ctx context.Context, sub *Sub) (time.Time, bool) {
	host := p.hostClient()
	if host == nil || sub == nil || sub.ID <= 0 {
		return time.Time{}, false
	}
	page, err := host.ListDownloadHistory(ctx, pluginsdk.ListDownloadHistoryRequest{SubscribeID: sub.ID, Count: 50})
	if err != nil || page == nil {
		return time.Time{}, false
	}
	var latest time.Time
	for _, it := range page.Items {
		if d, ok := parseDateStr(it.Date); ok && (latest.IsZero() || d.After(latest)) {
			latest = d
		}
	}
	return latest, !latest.IsZero()
}

// -------------------- 无下载策略 --------------------

type NoDownloadDecision struct {
	Action   string
	Reason   string
	AirDate  time.Time
	Deadline time.Time
	Days     int
}

func (p *Plugin) evaluateNoDownload(ctx context.Context, sub *Sub, meta *pluginsdk.TMDBMetadataResponse) *NoDownloadDecision {
	cfg := p.config()
	if sub == nil {
		return nil
	}
	var days int
	var airLabel string
	air := time.Time{}
	if sub.isMovie() {
		days = cfg.MovieNoDownload
		airLabel = "上映日期"
		if meta != nil {
			air, _ = parseDateStr(meta.ReleaseDate)
		}
	} else if sub.isTV() {
		days = cfg.TVNoDownload
		airLabel = "开播日期"
		air = tvSeasonAirDate(meta, sub.Season)
	} else {
		return nil
	}
	if days <= 0 || air.IsZero() {
		return nil
	}
	suffix := "_tv"
	if sub.isMovie() {
		suffix = "_movie"
	}
	action := ""
	for _, a := range p.config().NoDownloadActions {
		if strings.HasSuffix(a, suffix) {
			action = strings.Split(a, "_")[0]
			break
		}
	}
	if action != "pause" && action != "complete" && action != "delete" {
		return nil
	}
	today := time.Now()
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.Local)
	dates := []time.Time{air}
	for _, s := range []string{sub.Date, sub.LastUpdate} {
		if d, ok := parseDateStr(s); ok {
			dates = append(dates, d)
		}
	}
	if d, ok := p.lastDownloadDate(ctx, sub); ok {
		dates = append(dates, d)
	}
	latest := dates[0]
	for _, d := range dates[1:] {
		if d.After(latest) {
			latest = d
		}
	}
	deadline := latest.AddDate(0, 0, days)
	if !today.After(deadline) {
		return nil
	}
	overdue := daysBetween(today, deadline)
	return &NoDownloadDecision{Action: action, Reason: fmt.Sprintf("%s，无下载截止日：%s，已超过 %d 天", dateContext(airLabel, air, today), deadline.Format("2006-01-02"), overdue), AirDate: air, Deadline: deadline, Days: days}
}

func (p *Plugin) runNoDownloadCheck(ctx context.Context) {
	cfg := p.config()
	if cfg.MovieNoDownload <= 0 && cfg.TVNoDownload <= 0 {
		return
	}
	subs, err := p.listAllSubscribes(ctx)
	if err != nil {
		return
	}
	for i := range subs {
		sub := subFromItem(&subs[i])
		if sub == nil || (!sub.isMovie() && !sub.isTV()) || sub.State == "S" {
			continue
		}
		meta, _ := p.tmdbMetadata(ctx, sub.mediaType(), sub.tmdbID())
		decision := p.evaluateNoDownload(ctx, sub, meta)
		if decision == nil {
			continue
		}
		logInfo("无下载处理命中", map[string]any{"sub_id": sub.ID, "name": sub.label(), "action": decision.Action, "reason": decision.Reason})
		switch decision.Action {
		case "pause":
			rec := PauseRecord{Reason: "no_download", Detail: decision.Reason}
			if p.pauseSub(ctx, sub, rec, false) {
				p.notifyStatus(sub, "长期无下载，订阅已暂停", decision.Reason, "no_download")
			}
		case "complete":
			_ = p.archiveSubscribe(ctx, sub)
			if host := p.hostClient(); host != nil {
				_, _ = host.RemoveSubscribes(ctx, []int64{sub.ID})
			}
			p.clearSubscribeState(sub.ID)
			p.notifyStatus(sub, "长期无下载，订阅已完成并归档", decision.Reason, "no_download")
		case "delete":
			if host := p.hostClient(); host != nil {
				_, _ = host.RemoveSubscribes(ctx, []int64{sub.ID})
			}
			p.clearSubscribeState(sub.ID)
			p.notifyStatus(sub, "长期无下载，订阅已删除", decision.Reason, "no_download")
		}
	}
}

// -------------------- 暂停订阅低频补搜 --------------------

func (p *Plugin) runPausedProbe(ctx context.Context) {
	cfg := p.config()
	if !cfg.PauseEnhanced || cfg.PausedProbeMinDays <= 0 {
		return
	}
	subs, err := p.listAllSubscribes(ctx)
	if err != nil {
		return
	}
	reasons := map[string]bool{}
	for _, r := range cfg.PausedProbeReasons {
		reasons[r] = true
	}
	now := nowFloat()
	for i := range subs {
		sub := subFromItem(&subs[i])
		if sub == nil || sub.State != "S" || (!sub.isMovie() && !sub.isTV()) {
			continue
		}
		rec := p.getPauseRecord(sub)
		if rec == nil {
			p.adoptExternalPause(sub, "外部暂停")
			rec = p.getPauseRecord(sub)
		}
		if rec == nil {
			continue
		}
		if !reasons["all"] && !reasons[rec.Reason] {
			continue
		}
		if now-rec.Since < float64(cfg.PausedProbeMinDays)*86400 {
			continue
		}
		last := 0.0
		p.readState(func(st *State) {
			if task := st.Subscribes[strconvFormatInt(sub.ID)]; task != nil {
				last = task.ProbeLastAt
			}
		})
		if last > 0 && now-last < float64(maxInt(cfg.PausedProbeInterval, 1))*3600 {
			continue
		}
		p.updateState(func(st *State) {
			task := st.Subscribes[strconvFormatInt(sub.ID)]
			if task == nil {
				task = &SubscribeTask{}
				st.Subscribes[strconvFormatInt(sub.ID)] = task
			}
			task.ProbeLastAt = now
			task.ProbeReason = rec.Reason
		})
		host := p.hostClient()
		if host == nil {
			continue
		}
		if _, err := host.ForceSearchSubscribe(ctx, sub.ID); err != nil {
			logWarn("暂停订阅低频补搜失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
		} else {
			logInfo("暂停订阅低频补搜已触发", map[string]any{"sub_id": sub.ID, "reason": rec.Reason})
		}
	}
}

// handlePausedDownloadResume 在下载命中暂停订阅时恢复订阅并写入 48 小时防打回保护。
func (p *Plugin) handlePausedDownloadResume(ctx context.Context, sub *Sub) bool {
	if sub == nil || sub.State != "S" || !p.config().PauseEnhanced {
		return false
	}
	rec := p.getPauseRecord(sub)
	if rec == nil {
		p.adoptExternalPause(sub, "外部暂停")
		rec = p.getPauseRecord(sub)
	}
	if rec == nil {
		return false
	}
	reason := rec.Reason
	if !p.resumeTimed(ctx, sub, true) {
		return false
	}
	if reason != "external" {
		p.setResumeGuard(sub, reason, 48)
	}
	return true
}

func (p *Plugin) archiveSubscribe(ctx context.Context, sub *Sub) error {
	host := p.hostClient()
	if host == nil || sub == nil {
		return fmt.Errorf("参数无效")
	}
	req := addRequestFromSub(sub)
	return host.AddSubscribeHistory(ctx, req)
}

func (p *Plugin) clearSubscribeState(id int64) {
	if id <= 0 {
		return
	}
	key := strconvFormatInt(id)
	p.updateState(func(st *State) {
		delete(st.Subscribes, key)
		for hash, task := range st.Torrents {
			if task != nil && task.SubscribeID == id {
				delete(st.Torrents, hash)
			}
		}
	})
}

func addRequestFromSub(sub *Sub) pluginsdk.AddSubscribeRequest {
	req := pluginsdk.AddSubscribeRequest{
		Title: sub.Name, Year: sub.Year, Type: sub.Type, Keyword: sub.Keyword,
		MediaSource: sub.MediaSource, MediaID: sub.MediaID, EpisodeGroup: sub.EpisodeGroup,
		Season: sub.seasonPtr(), Poster: sub.Poster, Backdrop: sub.Backdrop,
		Sites: sub.Sites, Filter: sub.Filter, FilterGroups: sub.FilterGroups,
		Downloader: sub.Downloader, SavePath: sub.SavePath, TargetStorage: sub.TargetStorage,
		Quality: sub.Quality, Resolution: sub.Resolution, Effect: sub.Effect, ReleaseGroup: sub.ReleaseGroup,
		EpisodeOffset: sub.EpisodeOffset, Include: sub.Include, Exclude: sub.Exclude,
		CustomWords: sub.CustomWords, UpgradeMinDelta: sub.UpgradeMinDelta,
		BestVersionTimeoutDays: sub.BestVersionTimeoutDays, HoldForBestVersion: sub.HoldForBestVersion,
		ReplaceOldOnUpgrade: sub.ReplaceOldOnUpgrade, SearchIMDBID: sub.SearchIMDBID,
		SkipLibraryCheck: sub.SkipLibraryCheck, MediaCategory: sub.MediaCategory,
		IncludeVariants: sub.IncludeVariants, IncludeVariantTypes: sub.IncludeVariantTypes,
		VersionMode: sub.VersionMode, UserNote: sub.UserNote, Username: sub.Username,
		ExistOK: true,
	}
	if sub.TMDBID > 0 {
		req.TMDBID = intPtr(sub.TMDBID)
	}
	if sub.IMDBID != "" {
		req.IMDBID = sub.IMDBID
	}
	if sub.DoubanID != "" {
		req.DoubanID = sub.DoubanID
	}
	if sub.BangumiID > 0 {
		req.BangumiID = intPtr(sub.BangumiID)
	}
	if sub.TotalEpisode > 0 {
		req.TotalEpisode = intPtr(sub.TotalEpisode)
	}
	if sub.StartEpisode > 0 {
		req.StartEpisode = intPtr(sub.StartEpisode)
	}
	if sub.BestVersion {
		req.BestVersion = 1
	}
	req.BestVersionFull = sub.BestVersionFull
	req.ManualTotalEpisode = boolPtr(sub.ManualTotalEpisode)
	return req
}
