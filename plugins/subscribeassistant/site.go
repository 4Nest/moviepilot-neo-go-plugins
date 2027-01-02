package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

var siteCompleteHintRe = regexp.MustCompile(`(?i)\b(?:complete|completed|end|ended)\b|完结|全集|全\s*\d+\s*集`)

func (p *Plugin) recordVolatility(sub *Sub, total int) {
	if sub == nil || sub.ID <= 0 || total <= 0 {
		return
	}
	key := strconvFormatInt(sub.ID)
	window := float64(maxInt(p.config().VolatilityWindowDays, 1)) * 86400
	now := nowFloat()
	p.updateState(func(st *State) {
		e := st.Volatility[key]
		if e == nil || (e.IdentityKey != "" && e.IdentityKey != sub.identityKey()) {
			e = &VolatilityEntry{IdentityKey: sub.identityKey()}
			st.Volatility[key] = e
		}
		last := e.LastTotal
		if last > 0 && last != total {
			e.LastChangedAt = now
			e.UnstableUntil = now + window
			e.BeforeChange = last
			e.AfterChange = total
			if total < last {
				e.Direction = "down"
			} else {
				e.Direction = "up"
			}
		}
		e.LastTotal = total
		e.Records = append(e.Records, VolatilitySample{Total: total, TS: now})
		if len(e.Records) > 20 {
			e.Records = e.Records[len(e.Records)-20:]
		}
	})
}

func (p *Plugin) OnSubscribeEpisodesRefresh(ctx context.Context, req pluginsdk.SubscribeEpisodesRefreshRequest) (pluginsdk.SubscribeEpisodesRefreshResponse, error) {
	cfg := p.config()
	if !cfg.Enabled {
		return pluginsdk.SubscribeEpisodesRefreshResponse{}, nil
	}
	sub := subFromLifecycle(req.Subscribe)
	if sub == nil || sub.ID <= 0 {
		return pluginsdk.SubscribeEpisodesRefreshResponse{}, nil
	}
	total := req.ResolvedTotalEpisode
	if total <= 0 {
		total = req.TotalEpisode
	}
	p.recordVolatility(sub, total)

	if !cfg.SiteTotalProbe || !sub.isTV() || sub.isFullBestVersion() || sub.ManualTotalEpisode {
		return pluginsdk.SubscribeEpisodesRefreshResponse{}, nil
	}
	key := strconvFormatInt(sub.ID)
	now := nowFloat()
	var row *SiteEvidenceRow
	p.readState(func(st *State) {
		if r := st.SiteEvidence[key]; r != nil {
			cp := *r
			if r.Snapshot != nil {
				s := *r.Snapshot
				cp.Snapshot = &s
			}
			row = &cp
		}
	})
	if row == nil || row.Snapshot == nil {
		return pluginsdk.SubscribeEpisodesRefreshResponse{}, nil
	}
	if row.IdentityKey != "" && row.IdentityKey != sub.identityKey() {
		return pluginsdk.SubscribeEpisodesRefreshResponse{}, nil
	}
	snap := row.Snapshot
	if snap.ExpiresAt > 0 && snap.ExpiresAt < now {
		return pluginsdk.SubscribeEpisodesRefreshResponse{}, nil
	}
	if snap.Kind != "site_total_ahead" && snap.Kind != "site_complete_total" {
		return pluginsdk.SubscribeEpisodesRefreshResponse{}, nil
	}
	siteTotal := snap.SiteCandidateTotal
	if siteTotal <= 0 {
		siteTotal = snap.SiteTotal
	}
	if siteTotal <= 0 || siteTotal > 5000 {
		return pluginsdk.SubscribeEpisodesRefreshResponse{}, nil
	}
	// 目标已经达到或超过站点证据：清理扩集租约。
	if req.TotalEpisode >= siteTotal || (row.AppliedTotal > 0 && req.TotalEpisode >= row.AppliedTotal) {
		p.updateState(func(st *State) {
			if r := st.SiteEvidence[key]; r != nil {
				r.AppliedTotal, r.AppliedAt, r.AppliedReason = 0, 0, ""
			}
		})
		return pluginsdk.SubscribeEpisodesRefreshResponse{}, nil
	}
	// 观察租约：已经扩展过的目标在 24 小时内保持，除非主程序已追上。
	if row.AppliedTotal > siteTotal || (row.AppliedTotal > 0 && now-row.AppliedAt < 24*3600 && req.TotalEpisode < row.AppliedTotal) {
		target := row.AppliedTotal
		if target < siteTotal {
			target = siteTotal
		}
		p.updateState(func(st *State) {
			if r := st.SiteEvidence[key]; r != nil {
				r.AppliedTotal, r.AppliedAt, r.AppliedReason = target, now, snap.Reason
			}
		})
		return pluginsdk.SubscribeEpisodesRefreshResponse{Override: true, TotalEpisode: intPtr(target), Source: "站点集数探测", Reason: snap.Reason, LeaseHours: 24}, nil
	}
	if siteTotal <= req.TotalEpisode {
		return pluginsdk.SubscribeEpisodesRefreshResponse{}, nil
	}
	if strings.EqualFold(req.SeriesStatus, "Ended") || strings.EqualFold(req.SeriesStatus, "Canceled") {
		return pluginsdk.SubscribeEpisodesRefreshResponse{}, nil
	}
	p.updateState(func(st *State) {
		if r := st.SiteEvidence[key]; r != nil {
			r.AppliedTotal, r.AppliedAt, r.AppliedReason = siteTotal, now, snap.Reason
		}
	})
	logInfo("站点证据扩展订阅总集数", map[string]any{"sub_id": sub.ID, "total": siteTotal, "reason": snap.Reason})
	return pluginsdk.SubscribeEpisodesRefreshResponse{Override: true, TotalEpisode: intPtr(siteTotal), Source: "站点集数探测", Reason: snap.Reason, LeaseHours: 24}, nil
}

func siteSeasonMatch(sub *Sub, item pluginsdk.SubscribeCandidateEvidenceItem) bool {
	if item.IsSeasonPack {
		if len(item.SeasonList) > 0 {
			for _, s := range item.SeasonList {
				if s == sub.Season {
					return true
				}
			}
			return false
		}
		if item.BeginSeason != nil && item.EndSeason != nil {
			return sub.Season >= *item.BeginSeason && sub.Season <= *item.EndSeason
		}
		return true
	}
	if item.BeginSeason != nil && *item.BeginSeason > 0 {
		if item.EndSeason != nil && *item.EndSeason > 0 {
			return sub.Season >= *item.BeginSeason && sub.Season <= *item.EndSeason
		}
		return *item.BeginSeason == sub.Season
	}
	return true
}

func siteCompleteHint(item pluginsdk.SubscribeCandidateEvidenceItem) bool {
	return item.IsCompletedHint || siteCompleteHintRe.MatchString(item.Title+" "+item.Description)
}

func maxSiteCandidateEpisode(item pluginsdk.SubscribeCandidateEvidenceItem) int {
	maxEp := item.TotalEpisode
	for _, ep := range item.Episodes {
		if ep > maxEp {
			maxEp = ep
		}
	}
	return maxEp
}

func classifySiteEvidence(sub *Sub, items []pluginsdk.SubscribeCandidateEvidenceItem, now time.Time) *SiteEvidence {
	base := &SiteEvidence{MediaSource: sub.MediaSource, MediaID: sub.MediaID, Season: sub.seasonPtr(), EpisodeGroup: sub.EpisodeGroup, Type: sub.Type, CurrentTargetTotal: sub.TotalEpisode, MatchLevel: "strict", Source: "mixed", ScannedAt: float64(now.Unix()), ExpiresAt: float64(now.Add(24 * time.Hour).Unix())}
	if len(items) == 0 {
		base.Kind, base.Confidence, base.Reason = "no_evidence", "none", "未发现可用站点证据"
		return base
	}
	target := sub.TotalEpisode
	var best *SiteEvidence
	var conflicts []*SiteEvidence
	explicitCompletion := false
	aheadFound := false
	for _, item := range items {
		if strings.EqualFold(item.MatchSource, "title_fallback") || strings.EqualFold(item.MatchSource, "title") {
			conflicts = append(conflicts, &SiteEvidence{Kind: "site_conflict", MatchLevel: "title", Reason: "标题兜底候选只记录诊断", Source: item.ResourceSource, SiteCandidateTotal: maxSiteCandidateEpisode(item), ScannedAt: base.ScannedAt, ExpiresAt: base.ExpiresAt})
			continue
		}
		if !siteSeasonMatch(sub, item) {
			conflicts = append(conflicts, &SiteEvidence{Kind: "site_conflict", MatchLevel: "season", Reason: "站点候选季与订阅目标不一致", Source: item.ResourceSource, SiteCandidateTotal: maxSiteCandidateEpisode(item), ScannedAt: base.ScannedAt, ExpiresAt: base.ExpiresAt})
			continue
		}
		siteTotal := item.TotalEpisode
		candidateTotal := maxSiteCandidateEpisode(item)
		hint := siteCompleteHint(item)
		if candidateTotal <= 0 {
			if hint {
				if best == nil || best.Kind != "site_complete_pack" {
					best = &SiteEvidence{Kind: "site_complete_pack", Confidence: "low", MatchLevel: "strict", SiteCandidateTotal: candidateTotal, SiteTotal: siteTotal, CompleteHint: true, Reason: "站点标题包含完结提示但缺少可靠总集数", Source: item.ResourceSource, SampleTitles: []string{item.Title}, ScannedAt: base.ScannedAt, ExpiresAt: base.ExpiresAt}
				}
			}
			continue
		}
		if siteTotal > 0 && siteTotal < target {
			conflicts = append(conflicts, &SiteEvidence{Kind: "site_conflict", MatchLevel: "strict", SiteCandidateTotal: candidateTotal, SiteTotal: siteTotal, CompleteHint: hint, Reason: fmt.Sprintf("站点候选总集数 %d 小于当前目标 %d", siteTotal, target), Source: item.ResourceSource, ScannedAt: base.ScannedAt, ExpiresAt: base.ExpiresAt})
			continue
		}
		if candidateTotal > target {
			aheadFound = true
			cand := &SiteEvidence{Kind: "site_total_ahead", Confidence: "medium", MatchLevel: "strict", SiteCandidateTotal: candidateTotal, SiteTotal: siteTotal, CompleteHint: hint, Reason: fmt.Sprintf("站点候选最大集数 %d 大于当前目标 %d", candidateTotal, target), Source: item.ResourceSource, SampleTitles: []string{item.Title}, ScannedAt: base.ScannedAt, ExpiresAt: base.ExpiresAt}
			if best == nil || cand.SiteCandidateTotal > best.SiteCandidateTotal {
				best = cand
			}
			continue
		}
		if hint && candidateTotal <= target {
			explicitCompletion = true
		}
		if candidateTotal == target && siteTotal > 0 {
			cand := &SiteEvidence{Kind: "site_complete_total", Confidence: "medium", MatchLevel: "strict", SiteCandidateTotal: candidateTotal, SiteTotal: siteTotal, CompleteHint: hint, Reason: fmt.Sprintf("站点候选总集数等于当前目标 %d", target), Source: item.ResourceSource, SampleTitles: []string{item.Title}, ScannedAt: base.ScannedAt, ExpiresAt: base.ExpiresAt}
			if best == nil || best.Kind != "site_total_ahead" {
				best = cand
			}
			continue
		}
		if candidateTotal == target && hint {
			if best == nil || (best.Kind != "site_total_ahead" && best.Kind != "site_complete_total") {
				best = &SiteEvidence{Kind: "site_complete_pack", Confidence: "low", MatchLevel: "strict", SiteCandidateTotal: candidateTotal, SiteTotal: siteTotal, CompleteHint: true, Reason: "站点标题包含完结提示", Source: item.ResourceSource, SampleTitles: []string{item.Title}, ScannedAt: base.ScannedAt, ExpiresAt: base.ExpiresAt}
			}
		}
	}
	if aheadFound && explicitCompletion {
		base.Kind, base.MatchLevel, base.Reason = "site_conflict", "strict", "站点候选同时出现扩集与当前目标完成证据"
		return base
	}
	if best != nil {
		best.MediaSource, best.MediaID, best.Season, best.EpisodeGroup, best.Type = base.MediaSource, base.MediaID, base.Season, base.EpisodeGroup, base.Type
		best.CurrentTargetTotal = target
		best.ScannedAt, best.ExpiresAt = base.ScannedAt, base.ExpiresAt
		return best
	}
	if len(conflicts) > 0 {
		chosen := conflicts[0]
		for _, c := range conflicts[1:] {
			if c.MatchLevel == "strict" && c.SiteCandidateTotal > chosen.SiteCandidateTotal {
				chosen = c
			}
		}
		chosen.MediaSource, chosen.MediaID, chosen.Season, chosen.EpisodeGroup, chosen.Type = base.MediaSource, base.MediaID, base.Season, base.EpisodeGroup, base.Type
		chosen.CurrentTargetTotal = target
		return chosen
	}
	base.Kind, base.Confidence, base.Reason = "no_evidence", "none", "未发现可用站点证据"
	return base
}

func (p *Plugin) runSiteEvidenceScan(ctx context.Context) {
	cfg := p.config()
	if !cfg.Enabled || (!cfg.SiteTotalProbe && !cfg.SiteCompletionEnabled) {
		return
	}
	subs, err := p.listAllSubscribes(ctx)
	if err != nil {
		return
	}
	for i := range subs {
		sub := subFromItem(&subs[i])
		if sub == nil || !sub.isTV() || sub.isFullBestVersion() || sub.ManualTotalEpisode || (sub.State != "P" && sub.State != "R") {
			continue
		}
		host := p.hostClient()
		if host == nil {
			continue
		}
		resp, err := host.ListSubscribeCandidateEvidence(ctx, sub.ID)
		if err != nil || resp == nil {
			continue
		}
		ev := classifySiteEvidence(sub, resp.Items, time.Now())
		key := strconvFormatInt(sub.ID)
		p.updateState(func(st *State) {
			row := st.SiteEvidence[key]
			if row == nil {
				row = &SiteEvidenceRow{}
				st.SiteEvidence[key] = row
			}
			row.IdentityKey = sub.identityKey()
			row.Snapshot = ev
		})
	}
}
