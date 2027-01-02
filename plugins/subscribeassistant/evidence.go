package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type CompletionSignal struct {
	Completed           bool
	Confidence          string
	Stable              bool
	CadenceExpired      bool
	Signals             []string
	Reason              string
	ScopeTotal          int
	ScopeHighRisk       bool
	VolatilityDirection string
	VolatilityDetail    string
}

type CompletionEvidence struct {
	ScopeTotal           int
	ScopeHighRisk        bool
	PrimarySignal        *CompletionSignal
	HardVeto             *CompletionSignal
	UnstableSignal       *CompletionSignal
	HighCompletion       *CompletionSignal
	ISignal              *CompletionSignal
	ILowSignal           *CompletionSignal
	LocalSignal          *CompletionSignal
	SiteSignal           *CompletionSignal
	SiteConflict         *CompletionSignal
	SiteTotalAheadVeto   *CompletionSignal
	TargetCompleteSignal *CompletionSignal
	CadenceExpired       bool
	ObservationKind      string
	LocalBlockedReason   string
}

type SeasonScope struct {
	TMDBID       int
	Season       int
	EpisodeGroup string
	Episodes     []pluginsdk.TMDBEpisodeItem
	Total        int
	Source       string
	HighRisk     bool
}

func (s *CompletionSignal) tags() string {
	if s == nil || len(s.Signals) == 0 {
		return "none"
	}
	return strings.Join(s.Signals, " + ")
}

func cloneSignal(sig *CompletionSignal) *CompletionSignal {
	if sig == nil {
		return nil
	}
	cp := *sig
	cp.Signals = append([]string(nil), sig.Signals...)
	return &cp
}

func (p *Plugin) buildScope(ctx context.Context, sub *Sub, meta *pluginsdk.TMDBMetadataResponse) (SeasonScope, error) {
	scope := SeasonScope{TMDBID: sub.tmdbID(), Season: sub.Season, EpisodeGroup: strings.TrimSpace(sub.EpisodeGroup), Source: "main_season"}
	if scope.TMDBID <= 0 {
		scope.Source = "tmdb_unavailable"
		return scope, nil
	}
	if scope.EpisodeGroup != "" {
		scope.Source = "episode_group"
	}
	eps, err := p.tmdbEpisodes(ctx, scope.TMDBID, scope.Season, scope.EpisodeGroup)
	if err != nil {
		return scope, err
	}
	scope.Episodes = eps
	scope.Total = len(eps)
	scope.HighRisk = detectHighRisk(scope)
	return scope, nil
}

func detectHighRisk(scope SeasonScope) bool {
	if len(scope.Episodes) >= 80 {
		return true
	}
	for i, ep := range scope.Episodes {
		if i < len(scope.Episodes)-1 && strings.EqualFold(ep.EpisodeType, "mid_season") {
			return true
		}
	}
	finales := 0
	finaleIndex := -1
	for i, ep := range scope.Episodes {
		if strings.EqualFold(ep.EpisodeType, "finale") {
			finales++
			finaleIndex = i
		}
	}
	if finales == 1 && finaleIndex != len(scope.Episodes)-1 {
		return true
	}
	return false
}

func checkMSignal(scope SeasonScope, today time.Time) *CompletionSignal {
	last := lastAiredEpisode(scope.Episodes, today)
	if last == nil {
		return nil
	}
	if strings.EqualFold(last.EpisodeType, "mid_season") {
		return &CompletionSignal{Completed: false, Stable: true, Signals: []string{"M:mid_season"}, Reason: "最后已播集为 mid_season，阶段中场"}
	}
	return nil
}

func checkESignal(seriesStatus string, scope SeasonScope, today time.Time) *CompletionSignal {
	status := strings.TrimSpace(seriesStatus)
	if strings.EqualFold(status, "Ended") || strings.EqualFold(status, "Canceled") || strings.EqualFold(status, "Cancelled") {
		return &CompletionSignal{Completed: true, Confidence: "high", Stable: true, Signals: []string{"E:" + strings.ToLower(status)}, Reason: "status=" + status}
	}
	if hasFinale(scope, today) && !hasFutureEpisode(scope.Episodes, today) {
		return &CompletionSignal{Completed: true, Confidence: "high", Stable: true, Signals: []string{"E:finale"}, Reason: "目标范围末集有 finale 标记"}
	}
	return nil
}

func hasFinale(scope SeasonScope, today time.Time) bool {
	if len(scope.Episodes) == 0 {
		return false
	}
	count := 0
	idx := -1
	for i, ep := range scope.Episodes {
		if strings.EqualFold(ep.EpisodeType, "finale") {
			count++
			idx = i
		}
	}
	if count != 1 || idx != len(scope.Episodes)-1 {
		return false
	}
	air := episodeAirDate(scope.Episodes[idx])
	return !air.IsZero() && !air.After(today)
}

func checkISignal(meta *pluginsdk.TMDBMetadataResponse, scope SeasonScope, cooldownDays int, today time.Time) *CompletionSignal {
	if meta == nil {
		return nil
	}
	if hasFutureEpisode(scope.Episodes, today) {
		return nil
	}
	for _, s := range meta.Seasons {
		if n, ok := mapInt(s, "season_number"); ok && n > scope.Season {
			return &CompletionSignal{Completed: true, Confidence: "medium", Stable: true, Signals: []string{"I:next_season"}, Reason: fmt.Sprintf("TMDB 存在 S%d", n)}
		}
	}
	if meta.LastEpisodeToAir != nil && meta.LastEpisodeToAir.SeasonNumber > scope.Season {
		return &CompletionSignal{Completed: true, Confidence: "medium", Stable: true, Signals: []string{"I:last_ep_beyond"}, Reason: fmt.Sprintf("last_episode_to_air 属于 S%d", meta.LastEpisodeToAir.SeasonNumber)}
	}
	if scope.HighRisk {
		return nil
	}
	if allEpisodesAired(scope.Episodes, today) && !hasFutureEpisode(scope.Episodes, today) {
		return &CompletionSignal{Completed: true, Confidence: "low", Stable: true, Signals: []string{"I:all_aired"}, Reason: "目标范围内所有集已播且未发现后续集"}
	}
	if last := lastAiredEpisode(scope.Episodes, today); last != nil {
		air := episodeAirDate(*last)
		if !air.IsZero() && daysBetween(today, air) > cooldownDays {
			return &CompletionSignal{Completed: true, Confidence: "low", Stable: true, Signals: []string{"I:cooldown"}, Reason: fmt.Sprintf("最后集播出超 %d 天，未发现后续集", cooldownDays)}
		}
	}
	return nil
}

func checkCadenceExpired(scope SeasonScope, multiplier float64, minWindowDays, minEpisodes int, today time.Time) bool {
	if scope.HighRisk {
		return allEpisodesAired(scope.Episodes, today) && !hasFutureEpisode(scope.Episodes, today)
	}
	if minEpisodes <= 0 {
		minEpisodes = 3
	}
	var aired []time.Time
	for _, ep := range scope.Episodes {
		d := episodeAirDate(ep)
		if !d.IsZero() && !d.After(today) {
			aired = append(aired, d)
		}
	}
	if len(aired) < minEpisodes {
		return false
	}
	sort.Slice(aired, func(i, j int) bool { return aired[i].Before(aired[j]) })
	var intervals []float64
	for i := 1; i < len(aired); i++ {
		iv := aired[i].Sub(aired[i-1]).Hours() / 24
		if iv > 0 {
			intervals = append(intervals, iv)
		}
	}
	if len(intervals) == 0 {
		return false
	}
	sort.Float64s(intervals)
	var median float64
	if len(intervals)%2 == 1 {
		median = intervals[len(intervals)/2]
	} else {
		median = (intervals[len(intervals)/2-1] + intervals[len(intervals)/2]) / 2
	}
	window := median * multiplier
	if window < float64(minWindowDays) {
		window = float64(minWindowDays)
	}
	deadline := aired[len(aired)-1].Add(time.Duration(window*24) * time.Hour)
	return today.After(deadline)
}

func (p *Plugin) resolveMissing(ctx context.Context, sub *Sub) (*pluginsdk.ResolveSubscribeMissingResponse, error) {
	host := p.hostClient()
	if host == nil || sub == nil {
		return nil, fmt.Errorf("宿主客户端未初始化")
	}
	req := pluginsdk.ResolveSubscribeMissingRequest{
		SubscribeID: sub.ID, Type: sub.Type, Title: sub.Name, Year: sub.Year, TMDBID: sub.tmdbID(),
		IMDBID: sub.IMDBID, DoubanID: sub.DoubanID, BangumiID: sub.BangumiID, Season: sub.seasonPtr(),
		BestVersion: boolPtr(sub.BestVersion), BestVersionFull: boolPtr(sub.BestVersionFull),
		HoldForBestVersion: boolPtr(sub.HoldForBestVersion), ManualTotalEpisode: boolPtr(sub.ManualTotalEpisode),
		BestVersionAcceptDownloaded: sub.isEpisodeBestVersion(),
	}
	if sub.TotalEpisode > 0 {
		req.TotalEpisode = intPtr(sub.TotalEpisode)
	}
	if sub.StartEpisode > 0 {
		req.StartEpisode = intPtr(sub.StartEpisode)
	}
	req.CompletedEpisodes = append([]int(nil), sub.CompletedEpisodes...)
	return host.ResolveSubscribeMissing(ctx, req)
}

func (p *Plugin) checkLocalSignal(ctx context.Context, sub *Sub) (*CompletionSignal, string) {
	start := sub.StartEpisode
	if start <= 0 {
		start = 1
	}
	if sub.TotalEpisode < start {
		return nil, "目标范围无效，未命中 L"
	}
	res, err := p.resolveMissing(ctx, sub)
	if err != nil {
		return nil, "主程序缺集口径查询失败，未命中 L"
	}
	if res == nil || res.QueryFailed {
		return nil, "主程序缺集口径未满足，未命中 L"
	}
	satisfied := res.Complete || (res.LackEpisode <= 0 && !res.QueryFailed)
	if !satisfied {
		return nil, "主程序缺集口径未满足，未命中 L"
	}
	return &CompletionSignal{Completed: true, Confidence: "low", Stable: true, Signals: []string{"L:target_satisfied"}, Reason: "订阅目标范围已无待下载集"}, ""
}

func (p *Plugin) recentVolatilitySignal(sub *Sub) (*CompletionSignal, bool) {
	if sub == nil || sub.ID <= 0 {
		return nil, true
	}
	cfg := p.config()
	if !cfg.VolatilityEnabled {
		return nil, true
	}
	key := strconvFormatInt(sub.ID)
	var entry *VolatilityEntry
	p.readState(func(st *State) {
		if e := st.Volatility[key]; e != nil {
			cp := *e
			cp.Records = append([]VolatilitySample(nil), e.Records...)
			entry = &cp
		}
	})
	if entry == nil {
		return nil, true
	}
	window := float64(maxInt(cfg.VolatilityWindowDays, 1)) * 86400
	now := nowFloat()
	// 身份不匹配时按新订阅处理。
	if entry.IdentityKey != "" && entry.IdentityKey != sub.identityKey() {
		return nil, true
	}
	effectiveUntil := entry.UnstableUntil
	if entry.LastChangedAt > 0 {
		effectiveUntil = entry.LastChangedAt + window
	}
	unstable := effectiveUntil >= now
	if !unstable {
		cutoff := now - window
		var totals []int
		for _, r := range entry.Records {
			if r.TS >= cutoff && r.Total > 0 {
				totals = append(totals, r.Total)
			}
		}
		seen := map[int]bool{}
		for _, t := range totals {
			seen[t] = true
		}
		unstable = len(totals) > 1 && len(seen) > 1
	}
	if !unstable {
		return nil, true
	}
	detail := ""
	if entry.BeforeChange > 0 && entry.AfterChange > 0 {
		detail = fmt.Sprintf("%d -> %d", entry.BeforeChange, entry.AfterChange)
	} else if len(entry.Records) > 0 {
		cutoff := now - window
		prev := 0
		for _, r := range entry.Records {
			if r.TS < cutoff || r.Total <= 0 {
				continue
			}
			if prev > 0 && prev != r.Total {
				detail = fmt.Sprintf("%d -> %d", prev, r.Total)
			}
			prev = r.Total
		}
	}
	reason := fmt.Sprintf("目标总集数最近 %d 天发生变化", cfg.VolatilityWindowDays)
	if detail != "" {
		reason += "（" + detail + "）"
	}
	return &CompletionSignal{Completed: false, Stable: false, Signals: []string{"F:unstable"}, Reason: reason, VolatilityDirection: entry.Direction, VolatilityDetail: detail}, false
}

func strconvFormatInt(v int64) string {
	return fmt.Sprintf("%d", v)
}

func (p *Plugin) siteEvidenceFor(sub *Sub, now time.Time) *SiteEvidence {
	if sub == nil {
		return nil
	}
	var snap *SiteEvidence
	p.readState(func(st *State) {
		row := st.SiteEvidence[strconvFormatInt(sub.ID)]
		if row == nil || row.Snapshot == nil {
			return
		}
		if row.IdentityKey != "" && row.IdentityKey != sub.identityKey() {
			return
		}
		cp := *row.Snapshot
		snap = &cp
	})
	if snap == nil || snap.ExpiresAt <= float64(now.Unix()) {
		return nil
	}
	return snap
}

func (p *Plugin) evaluateEvidence(ctx context.Context, sub *Sub, seriesStatus string, seriesStatusFromReq bool, consumeSite bool) (CompletionEvidence, SeasonScope) {
	cfg := p.config()
	today := time.Now()
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.Local)
	meta, _ := p.tmdbMetadata(ctx, sub.mediaType(), sub.tmdbID())
	if meta != nil && !seriesStatusFromReq {
		seriesStatus = meta.Status
	}
	scope, _ := p.buildScope(ctx, sub, meta)
	ev := CompletionEvidence{ScopeTotal: scope.Total, ScopeHighRisk: scope.HighRisk}

	if m := checkMSignal(scope, today); m != nil {
		attachScope(m, scope)
		ev.HardVeto, ev.PrimarySignal, ev.ObservationKind = m, m, "hard_veto"
		return ev, scope
	}
	e := checkESignal(seriesStatus, scope, today)
	attachScope(e, scope)
	f, stable := p.recentVolatilitySignal(sub)
	if !stable && f != nil {
		attachScope(f, scope)
		if f.VolatilityDirection == "down" {
			ev.HardVeto, ev.PrimarySignal, ev.ObservationKind = f, f, "hard_veto"
			return ev, scope
		}
		ev.UnstableSignal = f
	}
	future := hasFutureEpisode(scope.Episodes, today)
	if e != nil {
		ev.HighCompletion = e
		if ev.UnstableSignal == nil || !future {
			ev.PrimarySignal, ev.ObservationKind = e, "high_completion"
			ev.CadenceExpired = p.cadenceExpired(scope, today)
			e.CadenceExpired = ev.CadenceExpired
			return ev, scope
		}
	}

	if block := firstBlockingFuture(sub, scope.Episodes, today); block != nil {
		ev.LocalBlockedReason = fmt.Sprintf("TMDB 已存在目标范围外的后续集（E%d，播出日期：%s）", block.EpisodeNumber, block.AirDate)
	}

	i := checkISignal(meta, scope, cfg.SeasonCooldownDays, today)
	attachScope(i, scope)
	if i != nil {
		if i.Confidence == "low" {
			if ev.LocalBlockedReason == "" {
				ev.ISignal, ev.ILowSignal = i, i
			}
		} else {
			ev.ISignal = i
		}
	}

	if ev.LocalBlockedReason == "" {
		l, blocked := p.checkLocalSignal(ctx, sub)
		if l != nil {
			attachScope(l, scope)
			ev.LocalSignal = l
		}
		if blocked != "" {
			ev.LocalBlockedReason = blocked
		}
	}

	if consumeSite {
		site := p.siteEvidenceFor(sub, time.Now())
		if site != nil && site.Kind != "" && site.Kind != "no_evidence" {
			liveTotal := sub.TotalEpisode
			if scope.Total > liveTotal {
				liveTotal = scope.Total
			}
			switch site.Kind {
			case "site_complete_pack":
				p.applySiteCompletion(&ev, sub, scope, site, "S:site_complete_pack", "站点标题包含完结提示")
			case "site_total_ahead":
				if site.SiteCandidateTotal > liveTotal {
					if e == nil && cfg.SiteTotalProbe {
						sig := &CompletionSignal{Completed: false, Stable: true, Signals: []string{"S:site_total_ahead"}, Reason: fmt.Sprintf("站点证据显示目标总集数 %d 高于当前目标 %d，等待扩展订阅目标", site.SiteCandidateTotal, liveTotal)}
						attachScope(sig, scope)
						ev.HardVeto, ev.SiteTotalAheadVeto, ev.PrimarySignal, ev.ObservationKind = sig, sig, sig, "hard_veto"
						return ev, scope
					}
					ev.SiteConflict = siteConflictSignal(site, scope)
				}
			case "site_complete_total":
				if site.SiteTotal > 0 && site.SiteTotal == liveTotal {
					p.applySiteCompletion(&ev, sub, scope, site, "S:site_complete_total", fmt.Sprintf("站点证据确认目标总集数 %d", liveTotal))
				} else {
					ev.SiteConflict = siteConflictSignal(site, scope)
				}
			case "site_conflict":
				ev.SiteConflict = siteConflictSignal(site, scope)
			}
			if ev.TargetCompleteSignal != nil && (ev.SiteSignal != nil) {
				ev.PrimarySignal, ev.ObservationKind = ev.TargetCompleteSignal, "medium_target_complete"
				ev.CadenceExpired = p.cadenceExpired(scope, today)
				return ev, scope
			}
		}
	}

	if l := ev.LocalSignal; l != nil && i != nil && (containsSignal(i, "I:all_aired") || containsSignal(i, "I:cooldown")) {
		tc := &CompletionSignal{Completed: true, Confidence: "medium", Stable: true, Signals: []string{"L:target_satisfied", i.Signals[0]}, Reason: l.Reason + "，" + i.Reason}
		attachScope(tc, scope)
		ev.TargetCompleteSignal = tc
		ev.PrimarySignal, ev.ObservationKind = tc, "medium_target_complete"
		ev.CadenceExpired = p.cadenceExpired(scope, today)
		return ev, scope
	}
	if ev.UnstableSignal != nil {
		ev.PrimarySignal, ev.ObservationKind = ev.UnstableSignal, "unstable"
		return ev, scope
	}
	if ev.HighCompletion != nil {
		ev.PrimarySignal, ev.ObservationKind = ev.HighCompletion, "high_completion"
		return ev, scope
	}
	if ev.ISignal != nil {
		ev.PrimarySignal = ev.ISignal
		if ev.ISignal.Confidence == "low" {
			ev.ObservationKind = "low_i"
		} else {
			ev.ObservationKind = "i_medium"
		}
		ev.CadenceExpired = p.cadenceExpired(scope, today)
		ev.ISignal.CadenceExpired = ev.CadenceExpired
		return ev, scope
	}
	if ev.LocalSignal != nil {
		ev.PrimarySignal, ev.ObservationKind = ev.LocalSignal, "low_l"
		ev.CadenceExpired = p.cadenceExpired(scope, today)
		ev.LocalSignal.CadenceExpired = ev.CadenceExpired
		return ev, scope
	}
	ev.CadenceExpired = p.cadenceExpired(scope, today)
	ev.PrimarySignal = &CompletionSignal{Signals: []string{"none"}, Reason: "无信号确认当前目标范围已播完", CadenceExpired: ev.CadenceExpired}
	attachScope(ev.PrimarySignal, scope)
	return ev, scope
}

func (p *Plugin) cadenceExpired(scope SeasonScope, today time.Time) bool {
	cfg := p.config()
	if scope.HighRisk {
		return allEpisodesAired(scope.Episodes, today) && !hasFutureEpisode(scope.Episodes, today)
	}
	if !cfg.CadenceEnabled {
		return false
	}
	return checkCadenceExpired(scope, cfg.CadenceMultiplier, cfg.CadenceMinWindow, cfg.CadenceMinEpisodes, today)
}

func (p *Plugin) applySiteCompletion(ev *CompletionEvidence, sub *Sub, scope SeasonScope, site *SiteEvidence, signalName, reason string) {
	cfg := p.config()
	if !cfg.SiteCompletionEnabled {
		return
	}
	if ev.LocalSignal == nil || len(ev.LocalSignal.Signals) != 1 || ev.LocalSignal.Signals[0] != "L:target_satisfied" {
		ev.SiteConflict = siteConflictSignal(site, scope)
		return
	}
	sig := &CompletionSignal{Completed: true, Confidence: "medium", Stable: true, Signals: []string{"L:target_satisfied", signalName}, Reason: ev.LocalSignal.Reason + "，" + reason}
	attachScope(sig, scope)
	ev.SiteSignal, ev.TargetCompleteSignal = sig, sig
}

func containsSignal(sig *CompletionSignal, name string) bool {
	if sig == nil {
		return false
	}
	for _, s := range sig.Signals {
		if s == name {
			return true
		}
	}
	return false
}

func siteConflictSignal(site *SiteEvidence, scope SeasonScope) *CompletionSignal {
	kind, reason := "site_conflict", "站点证据与当前订阅目标不一致"
	if site != nil {
		if site.Kind != "" {
			kind = site.Kind
		}
		if site.Reason != "" {
			reason = site.Reason
		}
	}
	sig := &CompletionSignal{Completed: false, Confidence: "none", Stable: true, Signals: []string{"S:site_conflict"}, Reason: kind + ": " + reason}
	attachScope(sig, scope)
	return sig
}

func attachScope(sig *CompletionSignal, scope SeasonScope) {
	if sig == nil {
		return
	}
	sig.ScopeTotal = scope.Total
	sig.ScopeHighRisk = scope.HighRisk
}
