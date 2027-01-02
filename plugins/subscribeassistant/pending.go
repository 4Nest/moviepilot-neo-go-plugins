package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

// markPendingSource 记录一个待定来源；updateDB 为 true 时把订阅状态写为 P。
func (p *Plugin) markPendingSource(sub *Sub, source, reason string, updateDB bool) bool {
	if sub == nil || sub.ID <= 0 || source == "" {
		return false
	}
	key := strconvFormatInt(sub.ID)
	now := nowFloat()
	changed := false
	p.updateState(func(st *State) {
		task := st.Subscribes[key]
		if task == nil {
			task = &SubscribeTask{}
			st.Subscribes[key] = task
		}
		if task.PendingSources == nil {
			task.PendingSources = map[string]PendingSource{}
		}
		prev, existed := task.PendingSources[source]
		since := now
		if existed && prev.Since > 0 {
			since = prev.Since
		}
		task.PendingSources[source] = PendingSource{Reason: reason, Since: since, UpdatedAt: now}
		task.State = "P"
		task.Source = primaryPendingSource(task.PendingSources)
		task.Reason = task.PendingSources[task.Source].Reason
		task.Since = task.PendingSources[task.Source].Since
		changed = sub.State != "P"
	})
	if updateDB && changed && sub.ID > 0 {
		if err := p.setSubscribeStateDB(context.Background(), sub.ID, "P"); err != nil {
			logWarn("写入订阅待定状态失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
			return false
		}
		sub.State = "P"
	}
	return changed
}

func primaryPendingSource(sources map[string]PendingSource) string {
	for _, s := range []string{"pending_judge", "guard_veto", "download_pending"} {
		if _, ok := sources[s]; ok {
			return s
		}
	}
	for s := range sources {
		return s
	}
	return ""
}

func (p *Plugin) pendingSources(id int64) map[string]PendingSource {
	out := map[string]PendingSource{}
	if id <= 0 {
		return out
	}
	p.readState(func(st *State) {
		if task := st.Subscribes[strconvFormatInt(id)]; task != nil {
			for k, v := range task.PendingSources {
				out[k] = v
			}
			if len(out) == 0 && task.State == "P" && task.Source != "" {
				out[task.Source] = PendingSource{Reason: task.Reason, Since: task.Since}
			}
		}
	})
	return out
}

func (p *Plugin) hasPendingSource(id int64, source string) bool {
	_, ok := p.pendingSources(id)[source]
	return ok
}

// clearPendingSource 移除待定来源；所有来源清除后才恢复 R。
func (p *Plugin) clearPendingSource(ctx context.Context, sub *Sub, source, reason string, updateDB bool) bool {
	if sub == nil || sub.ID <= 0 || source == "" {
		return false
	}
	key := strconvFormatInt(sub.ID)
	active := false
	now := nowFloat()
	p.updateState(func(st *State) {
		task := st.Subscribes[key]
		if task == nil {
			return
		}
		delete(task.PendingSources, source)
		if len(task.PendingSources) > 0 {
			active = true
			task.State = "P"
			task.Source = primaryPendingSource(task.PendingSources)
			task.Reason = task.PendingSources[task.Source].Reason
			task.Since = task.PendingSources[task.Source].Since
			return
		}
		task.State = "R"
		task.Source = ""
		task.Reason = reason
		task.ExitAt = now
	})
	if active {
		return false
	}
	if updateDB && sub.State == "P" {
		if err := p.setSubscribeStateDB(ctx, sub.ID, "R"); err != nil {
			logWarn("恢复订阅启用状态失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
			return false
		}
		sub.State = "R"
		return true
	}
	return false
}

func (p *Plugin) clearPendingForPause(sub *Sub, reason string) {
	if sub == nil || sub.ID <= 0 {
		return
	}
	key := strconvFormatInt(sub.ID)
	p.updateState(func(st *State) {
		if task := st.Subscribes[key]; task != nil && len(task.PendingSources) > 0 {
			task.PendingSources = map[string]PendingSource{}
			task.State = "S"
			task.Source = ""
			task.Reason = reason
			task.ExitAt = nowFloat()
		}
	})
}

func (p *Plugin) clearAllPendingOwned(ctx context.Context, sub *Sub, reason string) bool {
	if sub == nil || sub.ID <= 0 {
		return false
	}
	changed := false
	p.updateState(func(st *State) {
		task := st.Subscribes[strconvFormatInt(sub.ID)]
		if task == nil || task.State != "P" {
			return
		}
		task.PendingSources = map[string]PendingSource{}
		task.State = "R"
		task.Source = ""
		task.Reason = reason
		task.ExitAt = nowFloat()
		changed = true
	})
	if !changed {
		return false
	}
	if sub.State == "P" {
		if err := p.setSubscribeStateDB(ctx, sub.ID, "R"); err != nil {
			logWarn("恢复订阅启用状态失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
			return false
		}
		sub.State = "R"
	}
	return true
}

// pendingJudgeEnter 按配置判断剧集订阅是否应进入待定（P）。
func (p *Plugin) pendingJudgeEnter(ctx context.Context, sub *Sub, ev CompletionEvidence, episodes []pluginsdk.TMDBEpisodeItem, meta *pluginsdk.TMDBMetadataResponse) (bool, string) {
	cfg := p.config()
	if !cfg.PendingEnhanced || sub == nil || !sub.isTV() || sub.isFullBestVersion() {
		return false, ""
	}
	strong := ev.HighCompletion != nil && ev.HighCompletion.Completed && ev.HighCompletion.Confidence == "high"
	if strong {
		return false, ""
	}
	today := time.Now()
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.Local)
	if cfg.AutoTVPendingDays > 0 {
		air := tvSeasonAirDate(meta, sub.Season)
		if !air.IsZero() && !air.AddDate(0, 0, cfg.AutoTVPendingDays).Before(today) {
			return true, fmt.Sprintf("%s，仍在开播待定窗口内", dateContext("开播日期", air, today))
		}
	}
	if cfg.AutoTVPendingEps > 0 {
		if count, ok := tvSeasonEpisodeCount(meta, sub.Season, episodes); ok && count <= cfg.AutoTVPendingEps {
			return true, fmt.Sprintf("集数不足（%d ≤ %d）", count, cfg.AutoTVPendingEps)
		}
	}
	if cfg.PendingVolatility && ev.UnstableSignal != nil {
		total := ev.UnstableSignal.ScopeTotal
		if total == 0 {
			total = sub.TotalEpisode
		}
		if completionProximity(episodes, total, today) {
			detail := ""
			if ev.UnstableSignal.VolatilityDetail != "" {
				detail = "（" + ev.UnstableSignal.VolatilityDetail + "）"
			}
			return true, "目标总集数近期变化" + detail
		}
	}
	if len(episodes) > 0 {
		hasDate := false
		for _, ep := range episodes {
			if strings.TrimSpace(ep.AirDate) != "" {
				hasDate = true
				break
			}
		}
		if !hasDate {
			return true, "本季无任何 air_date 信息"
		}
	}
	return false, ""
}

func completionProximity(episodes []pluginsdk.TMDBEpisodeItem, total int, today time.Time) bool {
	if total <= 0 {
		total = len(episodes)
	}
	if total >= 3 {
		aired := 0
		for _, ep := range episodes {
			if d := episodeAirDate(ep); !d.IsZero() && !d.After(today) {
				aired++
			}
		}
		if float64(aired)/float64(total) >= 0.8 {
			return true
		}
	}
	if len(episodes) > 0 {
		if last := episodeAirDate(episodes[len(episodes)-1]); !last.IsZero() && !today.Before(last.AddDate(0, 0, -3)) {
			return true
		}
	}
	return false
}

func (p *Plugin) enterPendingFromJudge(ctx context.Context, sub *Sub, ev CompletionEvidence, episodes []pluginsdk.TMDBEpisodeItem, meta *pluginsdk.TMDBMetadataResponse) bool {
	should, reason := p.pendingJudgeEnter(ctx, sub, ev, episodes, meta)
	if !should {
		return false
	}
	changed := p.markPendingSource(sub, "pending_judge", reason, true)
	if changed {
		logInfo("订阅因剧集信息待定进入待定", map[string]any{"sub_id": sub.ID, "name": sub.label(), "reason": reason})
		p.notifyStatus(sub, "剧集信息待确认，订阅已进入待定", reason, "pending")
	}
	return changed
}

func (p *Plugin) pendingJudgeExit(ctx context.Context, sub *Sub, source string) bool {
	if sub == nil || sub.ID <= 0 {
		return false
	}
	if !p.hasPendingSource(sub.ID, source) {
		return false
	}
	meta, _ := p.tmdbMetadata(ctx, sub.mediaType(), sub.tmdbID())
	episodes, _ := p.tmdbEpisodes(ctx, sub.tmdbID(), sub.Season, sub.EpisodeGroup)
	seriesStatus := ""
	if meta != nil {
		seriesStatus = meta.Status
	}
	ev, _ := p.evaluateEvidence(ctx, sub, seriesStatus, meta != nil, false)
	if source == "pending_judge" {
		if ev.HighCompletion != nil && ev.HighCompletion.Completed && ev.HighCompletion.Confidence == "high" {
			p.exitPendingSource(ctx, sub, source, "信号确认完结")
			return true
		}
		if len(episodes) == 0 {
			return false
		}
		should, _ := p.pendingJudgeEnter(ctx, sub, ev, episodes, meta)
		if !should {
			p.exitPendingSource(ctx, sub, source, "待定条件不再满足")
			return true
		}
		return false
	}
	if source == "guard_veto" {
		decision := p.checkObservation(sub, ev, p.config().CompletionGuardMode)
		if decision.ExitPending {
			p.exitPendingSource(ctx, sub, source, normalizeReason(decision.Reason, "完成前观察结束"))
			return true
		}
		return false
	}
	return false
}

func (p *Plugin) exitPendingSource(ctx context.Context, sub *Sub, source, reason string) {
	if source == "guard_veto" {
		p.clearObservation(sub.ID)
	}
	changed := p.clearPendingSource(ctx, sub, source, reason, true)
	if changed {
		logInfo("订阅退出待定", map[string]any{"sub_id": sub.ID, "name": sub.label(), "source": source, "reason": reason})
		title := "订阅已恢复启用"
		if source == "pending_judge" {
			title = "剧集待定条件解除，订阅已恢复启用"
		} else if source == "guard_veto" {
			title = "完成前观察结束，订阅已恢复启用"
		}
		p.notifyStatus(sub, title, reason, "pending")
	}
}

func (p *Plugin) releasePendingSourcesFor(ctx context.Context, sub *Sub) {
	if sub == nil || sub.State != "P" {
		return
	}
	sources := p.pendingSources(sub.ID)
	var ordered []string
	for _, s := range []string{"pending_judge", "guard_veto"} {
		if _, ok := sources[s]; ok {
			ordered = append(ordered, s)
		}
	}
	if len(ordered) == 0 {
		return
	}
	for _, src := range ordered {
		p.pendingJudgeExit(ctx, sub, src)
		if p.config().CompletionGuardMode == "off" && src == "guard_veto" {
			p.exitPendingSource(ctx, sub, src, "完成守卫已关闭")
		}
	}
}

func (p *Plugin) reconcilePending(ctx context.Context, sub *Sub) {
	if sub == nil || sub.State != "P" {
		return
	}
	sources := p.pendingSources(sub.ID)
	if len(sources) > 0 {
		return
	}
	key := strconvFormatInt(sub.ID)
	hasTask := false
	p.readState(func(st *State) { _, hasTask = st.Subscribes[key] })
	if !hasTask {
		if err := p.setSubscribeStateDB(ctx, sub.ID, "R"); err == nil {
			sub.State = "R"
			p.updateState(func(st *State) {
				task := st.Subscribes[key]
				if task == nil {
					task = &SubscribeTask{}
					st.Subscribes[key] = task
				}
				task.State = "R"
				task.Reason = "待定状态一致性检查恢复"
				task.ExitAt = nowFloat()
			})
		}
		return
	}
	p.clearAllPendingOwned(ctx, sub, "待定状态一致性检查")
}

func (p *Plugin) restoreOwnedStates(ctx context.Context) {
	subs, err := p.listAllSubscribes(ctx)
	if err != nil {
		return
	}
	for i := range subs {
		sub := subFromItem(&subs[i])
		if sub == nil {
			continue
		}
		if sub.State == "P" {
			if len(p.pendingSources(sub.ID)) > 0 {
				p.clearAllPendingOwned(ctx, sub, "插件数据重置恢复")
			}
		}
		if sub.State == "S" {
			rec := p.getPauseRecord(sub)
			if rec != nil && rec.Reason != "external" {
				p.resumeTimed(ctx, sub, false)
			}
		}
	}
}

// setSubscribeStateDB 写入订阅状态；P 使用 UpdateSubscribe，R/S 使用 SetSubscribeState。
func (p *Plugin) setSubscribeStateDB(ctx context.Context, id int64, state string) error {
	host := p.hostClient()
	if host == nil || id <= 0 {
		return fmt.Errorf("宿主客户端或订阅 ID 无效")
	}
	state = strings.ToUpper(strings.TrimSpace(state))
	if state == "P" {
		_, err := host.UpdateSubscribe(ctx, pluginsdk.UpdateSubscribeRequest{ID: id, State: &state})
		return err
	}
	res, err := host.SetSubscribeState(ctx, pluginsdk.SetSubscribeStateRequest{IDs: []int64{id}, State: state})
	if err != nil {
		return err
	}
	if res != nil {
		if msg, bad := res.FailedIDs[id]; bad {
			return fmt.Errorf("%s", msg)
		}
	}
	return nil
}

func (p *Plugin) listAllSubscribes(ctx context.Context) ([]pluginsdk.SubscribeItem, error) {
	host := p.hostClient()
	if host == nil {
		return nil, fmt.Errorf("宿主客户端未初始化")
	}
	return host.ListAllSubscribes(ctx, "")
}

func (p *Plugin) getSubscribe(ctx context.Context, id int64) (*Sub, error) {
	host := p.hostClient()
	if host == nil {
		return nil, fmt.Errorf("宿主客户端未初始化")
	}
	it, err := host.GetSubscribe(ctx, id)
	if err != nil {
		return nil, err
	}
	return subFromItem(it), nil
}

func (p *Plugin) runPendingRelease(ctx context.Context) {
	subs, err := p.listAllSubscribes(ctx)
	if err != nil {
		logWarn("待定释放巡检读取订阅失败", map[string]any{"error": err.Error()})
		return
	}
	for i := range subs {
		sub := subFromItem(&subs[i])
		if sub == nil || sub.State != "P" {
			continue
		}
		p.releasePendingSourcesFor(ctx, sub)
		if p.hasPendingSource(sub.ID, "download_pending") && !p.hasActiveDownloads(sub.ID) {
			p.clearPendingSource(ctx, sub, "download_pending", "下载待定已释放", true)
		}
	}
	// 清理没有活跃订阅的孤儿观察记录。
	p.updateState(func(st *State) {
		for key := range st.Blocks {
			var id int64
			_, _ = fmt.Sscanf(key, "%d", &id)
			found := false
			for _, s := range subs {
				if s.ID == id {
					found = true
					break
				}
			}
			if !found {
				delete(st.Blocks, key)
				delete(st.Releases, key)
			}
		}
	})
}

func (p *Plugin) runPendingReconcile(ctx context.Context) {
	subs, err := p.listAllSubscribes(ctx)
	if err != nil {
		return
	}
	for i := range subs {
		sub := subFromItem(&subs[i])
		if sub != nil && sub.State == "P" {
			p.reconcilePending(ctx, sub)
		}
	}
}
