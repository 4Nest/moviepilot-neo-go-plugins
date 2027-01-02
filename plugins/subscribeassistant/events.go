package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func decodePayload(payload map[string]any, dst any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

func (p *Plugin) OnEvent(ctx context.Context, ev pluginsdk.PluginEvent) error {
	if !p.isEnabled() {
		return nil
	}
	switch ev.Type {
	case pluginsdk.EventSubscribeAdded:
		var d pluginsdk.SubscribeLifecycleEventData
		if err := decodePayload(ev.Payload, &d); err != nil {
			return nil
		}
		p.handleSubscribeAdded(ctx, d)
	case pluginsdk.EventSubscribeModified:
		var d pluginsdk.SubscribeLifecycleEventData
		if err := decodePayload(ev.Payload, &d); err != nil {
			return nil
		}
		p.handleSubscribeModified(ctx, d)
	case pluginsdk.EventSubscribeComplete:
		var d pluginsdk.SubscribeLifecycleEventData
		if err := decodePayload(ev.Payload, &d); err != nil {
			return nil
		}
		p.handleSubscribeComplete(ctx, d)
	case pluginsdk.EventSubscribeDeleted:
		var d pluginsdk.SubscribeLifecycleEventData
		if err := decodePayload(ev.Payload, &d); err == nil && d.SubscribeID > 0 {
			p.clearSubscribeState(d.SubscribeID)
		}
	case pluginsdk.EventDownloadAdded:
		var d pluginsdk.DownloadAddedEventData
		if err := decodePayload(ev.Payload, &d); err == nil && d.SubscribeID > 0 {
			if sub, err := p.getSubscribe(ctx, d.SubscribeID); err == nil && sub != nil {
				p.recordDownloadAdded(ctx, sub, d)
			}
		}
	case pluginsdk.EventTransferComplete:
		var d pluginsdk.TransferCompleteEventData
		if err := decodePayload(ev.Payload, &d); err == nil {
			if d.DownloadHash != "" {
				if d.SubscribeID > 0 {
					p.clearDownloadPending(ctx, d.SubscribeID, d.DownloadHash)
				}
				p.updateState(func(st *State) { delete(st.Torrents, strings.ToLower(d.DownloadHash)) })
			}
			if d.SubscribeID > 0 && (d.Success || !d.Success) {
				p.handleLibraryUpdated(ctx, d.SubscribeID)
			}
		}
	case pluginsdk.EventPluginAction:
		var d pluginsdk.PluginActionEventData
		if err := decodePayload(ev.Payload, &d); err != nil {
			return nil
		}
		if d.Command == "/subscribe_toggle" {
			p.handleToggleCommand(ctx, d)
		}
	}
	return nil
}

func (p *Plugin) handleSubscribeAdded(ctx context.Context, d pluginsdk.SubscribeLifecycleEventData) {
	sub, err := p.getSubscribe(ctx, d.SubscribeID)
	if err != nil || sub == nil {
		sub = subFromLifecycle(d)
	}
	if sub == nil || (!sub.isMovie() && !sub.isTV()) {
		return
	}
	if sub.BestVersion && p.config().BestVersionBackfill {
		p.backfillBestVersion(ctx, sub, "subscribe_added")
	}
	if p.checkAutoPauseUser(ctx, sub) {
		return
	}
	meta, _ := p.tmdbMetadata(ctx, sub.mediaType(), sub.tmdbID())
	if meta == nil {
		return
	}
	episodes, _ := p.tmdbEpisodes(ctx, sub.tmdbID(), sub.Season, sub.EpisodeGroup)
	if rec := p.checkPreAir(ctx, sub, meta, episodes); rec != nil {
		p.pauseSub(ctx, sub, *rec, true)
		return
	}
	if sub.isFullBestVersion() || !sub.isTV() {
		return
	}
	seriesStatus := ""
	if meta != nil {
		seriesStatus = meta.Status
	}
	ev, _ := p.evaluateEvidence(ctx, sub, seriesStatus, meta != nil, false)
	if p.enterPendingFromJudge(ctx, sub, ev, episodes, meta) {
		return
	}
	if sub.State == "N" {
		return
	}
	if rec := p.checkAiringGap(ctx, sub, meta, episodes); rec != nil {
		p.pauseSub(ctx, sub, *rec, true)
	}
}

func (p *Plugin) handleSubscribeModified(ctx context.Context, d pluginsdk.SubscribeLifecycleEventData) {
	sub, err := p.getSubscribe(ctx, d.SubscribeID)
	if err != nil || sub == nil {
		return
	}
	rec := p.getPauseRecord(sub)
	if sub.State == "R" && rec != nil {
		key := strconvFormatInt(sub.ID)
		p.updateState(func(st *State) {
			if task := st.Subscribes[key]; task != nil {
				task.PauseReason, task.PauseSince, task.PauseDetail = "", 0, ""
			}
		})
	} else if sub.State == "S" && rec == nil {
		p.adoptExternalPause(sub, "外部暂停")
	} else if sub.State == "P" && len(p.pendingSources(sub.ID)) == 0 {
		p.reconcilePending(ctx, sub)
	}
	// 用户/插件把普通订阅切成洗版时，回填库内已有集。
	if sub.isEpisodeBestVersion() && p.config().BestVersionBackfill {
		p.backfillBestVersion(ctx, sub, "subscribe_modified")
	}
}

func (p *Plugin) handleSubscribeComplete(ctx context.Context, d pluginsdk.SubscribeLifecycleEventData) {
	sub := subFromLifecycle(d)
	if sub.MediaSource == "" && sub.TMDBID > 0 {
		sub.MediaSource = "themoviedb"
		sub.MediaID = strconv.Itoa(sub.TMDBID)
	}
	if sub.isTV() {
		p.saveCompletionSnapshotFromEvent(d)
	}
	p.clearSubscribeState(d.SubscribeID)
	if sub.isMovie() || sub.isTV() {
		if _, err := p.startBestVersion(ctx, sub); err != nil {
			logWarn("完成事件自动创建洗版订阅失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
		}
	}
}

func (p *Plugin) handleLibraryUpdated(ctx context.Context, id int64) {
	sub, err := p.getSubscribe(ctx, id)
	if err != nil || sub == nil || sub.State != "R" || sub.isFullBestVersion() {
		return
	}
	meta, _ := p.tmdbMetadata(ctx, sub.mediaType(), sub.tmdbID())
	episodes, _ := p.tmdbEpisodes(ctx, sub.tmdbID(), sub.Season, sub.EpisodeGroup)
	if rec := p.checkPreAir(ctx, sub, meta, episodes); rec != nil {
		p.pauseSub(ctx, sub, *rec, true)
		return
	}
	if rec := p.checkAiringGap(ctx, sub, meta, episodes); rec != nil {
		p.pauseSub(ctx, sub, *rec, true)
	}
}

func (p *Plugin) handleToggleCommand(ctx context.Context, ev pluginsdk.PluginActionEventData) {
	arg := strings.TrimSpace(ev.Args)
	if arg == "" {
		raw := strings.TrimSpace(ev.RawText)
		if strings.HasPrefix(raw, "/subscribe_toggle") {
			arg = strings.TrimSpace(strings.TrimPrefix(raw, "/subscribe_toggle"))
		}
	}
	if arg == "" {
		p.sendCommandReply(ctx, ev, "用法：/subscribe_toggle 订阅ID 或 完整订阅名")
		return
	}
	var target *Sub
	if id, err := strconv.ParseInt(arg, 10, 64); err == nil && id > 0 {
		target, _ = p.getSubscribe(ctx, id)
		if target == nil {
			p.sendCommandReply(ctx, ev, fmt.Sprintf("未找到订阅 ID %d", id))
			return
		}
	} else {
		subs, err := p.listAllSubscribes(ctx)
		if err != nil {
			p.sendCommandReply(ctx, ev, "读取订阅失败: "+err.Error())
			return
		}
		var matches []*Sub
		for i := range subs {
			s := subFromItem(&subs[i])
			if s != nil && (strings.EqualFold(s.Name, arg) || s.label() == arg || strings.EqualFold(s.label(), arg)) {
				matches = append(matches, s)
			}
		}
		if len(matches) == 0 {
			p.sendCommandReply(ctx, ev, "未找到订阅："+arg)
			return
		}
		if len(matches) > 1 {
			var lines []string
			for _, s := range matches {
				lines = append(lines, fmt.Sprintf("%d %s", s.ID, s.label()))
			}
			p.sendCommandReply(ctx, ev, "命中多个同名订阅，请带 ID 重试：\n"+strings.Join(lines, "\n"))
			return
		}
		target = matches[0]
	}
	newState := "S"
	if target.State == "S" {
		newState = "R"
	} else if target.State == "P" {
		newState = "R"
	}
	if err := p.setSubscribeStateDB(ctx, target.ID, newState); err != nil {
		p.sendCommandReply(ctx, ev, "切换失败："+err.Error())
		return
	}
	if newState == "S" {
		p.adoptExternalPause(target, "命令暂停")
	} else {
		key := strconvFormatInt(target.ID)
		p.updateState(func(st *State) {
			if task := st.Subscribes[key]; task != nil {
				task.PauseReason, task.PauseSince, task.PauseDetail = "", 0, ""
				task.PendingSources = map[string]PendingSource{}
			}
		})
	}
	stateLabel := map[string]string{"R": "启用", "S": "暂停"}[newState]
	p.sendCommandReply(ctx, ev, fmt.Sprintf("%s 已切换为%s（%s）", target.label(), stateLabel, newState))
}

func (p *Plugin) resetTaskData(ctx context.Context) {
	p.restoreOwnedStates(ctx)
	p.updateState(func(st *State) {
		st.Subscribes = map[string]*SubscribeTask{}
		st.Torrents = map[string]*TorrentTask{}
		st.Blocks = map[string]*BlockRecord{}
		st.Releases = map[string]*ReleaseToken{}
		st.Snapshots = []*CompletionSnapshot{}
		st.Deletes = map[string]*DeletedResource{}
		st.Volatility = map[string]*VolatilityEntry{}
		st.SiteEvidence = map[string]*SiteEvidenceRow{}
		st.CleanupHistories = map[string]*CleanupTask{}
		st.RecognitionAudits = nil
		st.LastRecognitionNotifyAt = map[string]float64{}
	})
	p.notifyMaintenance("订阅助手数据已重置", "数据清空前已恢复插件持有的订阅状态，并清空全部任务数据")
}

func (p *Plugin) runMetaCheck(ctx context.Context) {
	cfg := p.config()
	if !cfg.Enabled {
		return
	}
	subs, err := p.listAllSubscribes(ctx)
	if err != nil {
		logWarn("元数据巡检读取订阅失败", map[string]any{"error": err.Error()})
		return
	}
	for i := range subs {
		sub := subFromItem(&subs[i])
		if sub == nil || (!sub.isMovie() && !sub.isTV()) {
			continue
		}
		rec := p.getPauseRecord(sub)
		if rec != nil && (rec.Reason == "no_download" || rec.Reason == "auto_user") {
			if sub.State == "S" {
				continue
			}
			key := strconvFormatInt(sub.ID)
			p.updateState(func(st *State) {
				if task := st.Subscribes[key]; task != nil {
					task.PauseReason, task.PauseSince, task.PauseDetail = "", 0, ""
				}
			})
			rec = nil
		}
		if sub.State == "P" {
			for _, src := range []string{"pending_judge", "guard_veto"} {
				if p.hasPendingSource(sub.ID, src) {
					p.pendingJudgeExit(ctx, sub, src)
				}
			}
			sub, _ = p.getSubscribe(ctx, sub.ID)
			if sub == nil {
				continue
			}
		}
		meta, _ := p.tmdbMetadata(ctx, sub.mediaType(), sub.tmdbID())
		if meta == nil {
			continue
		}
		episodes, _ := p.tmdbEpisodes(ctx, sub.tmdbID(), sub.Season, sub.EpisodeGroup)
		if rec != nil && rec.Reason == "pre_air" {
			if p.checkPreAir(ctx, sub, meta, episodes) == nil {
				p.resumeTimed(ctx, sub, true)
			}
			continue
		}
		if rec != nil && rec.Reason == "airing_gap" {
			if p.shouldResumeAiringGap(ctx, sub, meta, episodes, rec) {
				p.resumeTimed(ctx, sub, true)
			}
			continue
		}
		if !sub.isFullBestVersion() && cfg.PauseEnhanced && sub.State != "S" && sub.State != "P" {
			if pre := p.checkPreAir(ctx, sub, meta, episodes); pre != nil {
				p.pauseSub(ctx, sub, *pre, true)
				continue
			}
			if gap := p.checkAiringGap(ctx, sub, meta, episodes); gap != nil {
				p.pauseSub(ctx, sub, *gap, true)
				continue
			}
		}
		if sub.isTV() && cfg.PendingEnhanced && sub.State != "S" && sub.State != "P" {
			seriesStatus := ""
			if meta != nil {
				seriesStatus = meta.Status
			}
			ev, _ := p.evaluateEvidence(ctx, sub, seriesStatus, meta != nil, false)
			p.enterPendingFromJudge(ctx, sub, ev, episodes, meta)
		}
	}
}

func (p *Plugin) runCommonCheck(ctx context.Context) {
	cfg := p.config()
	if !cfg.Enabled {
		return
	}
	p.runPendingRelease(ctx)
	p.runPendingReconcile(ctx)
	p.runNoDownloadCheck(ctx)
	p.runPausedProbe(ctx)
	p.runSiteEvidenceScan(ctx)
	if cfg.DownloadMonitor {
		if n := p.cleanupExpiredDeletes(nowFloat()); n > 0 {
			logInfo("删除指纹清理完成", map[string]any{"removed": n})
		}
	}
	if n := p.cleanupExpiredSnapshots(); n > 0 {
		logInfo("完成快照清理完成", map[string]any{"removed": n})
	}
	if n := p.cleanupExpiredCleanupTasks(nowFloat()); n > 0 {
		logInfo("订阅清理事务清理完成", map[string]any{"removed": n})
	}
}
