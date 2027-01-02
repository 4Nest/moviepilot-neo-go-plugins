package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const guardSource = "subscribeassistantenhanced"

type ObservationDecision struct {
	Hold          bool
	ExitPending   bool
	WriteToken    bool
	AllowComplete bool
	Reason        string
}

func (p *Plugin) OnSubscribeCompletionCheck(ctx context.Context, req pluginsdk.SubscribeCompletionCheckRequest) (pluginsdk.SubscribeCompletionCheckResponse, error) {
	cfg := p.config()
	if !cfg.Enabled || cfg.CompletionGuardMode == "off" {
		return pluginsdk.SubscribeCompletionCheckResponse{}, nil
	}
	sub := subFromLifecycle(req.Subscribe)
	if sub.ID <= 0 {
		return pluginsdk.SubscribeCompletionCheckResponse{}, nil
	}
	if req.TotalEpisode > 0 {
		sub.TotalEpisode = req.TotalEpisode
	}
	if req.LackEpisode > 0 || req.LackEpisode == 0 {
		sub.LackEpisode = req.LackEpisode
	}
	if len(req.CompletedEpisodes) > 0 {
		sub.CompletedEpisodes = append([]int(nil), req.CompletedEpisodes...)
	}
	if req.BestVersion {
		sub.BestVersion = true
	}
	if sub.TMDBID == 0 && req.MediaInfo != nil {
		if req.MediaInfo.TMDBID > 0 {
			sub.TMDBID = req.MediaInfo.TMDBID
		}
		if sub.MediaSource == "" {
			sub.MediaSource = "themoviedb"
			sub.MediaID = fmt.Sprintf("%d", req.MediaInfo.TMDBID)
		}
	}
	seriesStatus := ""
	if req.MediaInfo != nil {
		seriesStatus = req.MediaInfo.SeriesStatus
	}
	logDebug("完成守卫收到完成检查", map[string]any{"sub_id": sub.ID, "name": sub.label(), "status": seriesStatus})

	if cfg.PendingDownload && p.hasActiveDownloads(sub.ID) {
		reason := "存在进行中的下载，等待下载完成并转移入库"
		p.markPendingSource(sub, "download_pending", reason, false)
		return pluginsdk.SubscribeCompletionCheckResponse{Cancel: true, Source: guardSource, Reason: reason, NextState: "P"}, nil
	}
	if !sub.isTV() || sub.isFullBestVersion() {
		return pluginsdk.SubscribeCompletionCheckResponse{}, nil
	}

	ev, _ := p.evaluateEvidence(ctx, sub, seriesStatus, seriesStatus != "", true)
	if ev.HardVeto != nil {
		return p.observeCompletion(sub, ev, ev.HardVeto, ev.ObservationKind, ""), nil
	}
	if ev.HighCompletion != nil && ev.PrimarySignal == ev.HighCompletion {
		p.clearReleaseToken(sub.ID)
		return pluginsdk.SubscribeCompletionCheckResponse{}, nil
	}
	if ev.UnstableSignal != nil {
		if !p.allowUnstableTargetComplete(ev, cfg.CompletionGuardMode) {
			return p.observeCompletion(sub, ev, ev.UnstableSignal, ev.ObservationKind, ""), nil
		}
		p.clearReleaseToken(sub.ID)
		return pluginsdk.SubscribeCompletionCheckResponse{}, nil
	}
	if ev.TargetCompleteSignal != nil {
		if cfg.CompletionGuardMode == "balanced" || cfg.CompletionGuardMode == "loose" {
			p.clearReleaseToken(sub.ID)
			return pluginsdk.SubscribeCompletionCheckResponse{}, nil
		}
		reason := "现有证据只能确认当前订阅目标已满足，尚不足以排除后续增集，需要继续观察"
		return p.observeCompletion(sub, ev, ev.TargetCompleteSignal, ev.ObservationKind, reason), nil
	}
	if ev.PrimarySignal != nil && ev.PrimarySignal.Completed && ev.PrimarySignal.Confidence == "medium" && ev.ObservationKind != "medium_target_complete" {
		p.clearReleaseToken(sub.ID)
		return pluginsdk.SubscribeCompletionCheckResponse{}, nil
	}
	if low := p.lowSignal(ev); low != nil {
		allow, obsReason := p.lowConfidencePolicy(low, cfg.CompletionGuardMode)
		if allow {
			p.clearReleaseToken(sub.ID)
			return pluginsdk.SubscribeCompletionCheckResponse{}, nil
		}
		total := p.signalTotal(low, ev, sub)
		if p.consumeReleaseToken(sub.ID, low, total) {
			if p.config().CompletionGuardMode != "off" {
				// 令牌消耗成功即放行本次完成。
				return pluginsdk.SubscribeCompletionCheckResponse{}, nil
			}
		}
		return p.observeCompletion(sub, ev, low, ev.ObservationKind, obsReason), nil
	}

	sig := ev.PrimarySignal
	if sig == nil {
		sig = &CompletionSignal{Signals: []string{"none"}, Reason: "无信号确认当前目标范围已播完"}
	}
	reason := sig.Reason
	if len(sig.Signals) == 1 && sig.Signals[0] == "none" && ev.LocalBlockedReason != "" && ev.LocalBlockedReason != "未命中 L" {
		reason = ev.LocalBlockedReason
	}
	return p.observeCompletion(sub, ev, sig, ev.ObservationKind, reason), nil
}

func (p *Plugin) allowUnstableTargetComplete(ev CompletionEvidence, mode string) bool {
	if ev.TargetCompleteSignal == nil || ev.UnstableSignal == nil {
		return false
	}
	if ev.UnstableSignal.VolatilityDirection == "down" {
		return false
	}
	return mode == "balanced" || mode == "loose"
}

func (p *Plugin) lowSignal(ev CompletionEvidence) *CompletionSignal {
	for _, sig := range []*CompletionSignal{ev.ILowSignal, ev.LocalSignal, ev.PrimarySignal} {
		if sig != nil && sig.Completed && sig.Confidence == "low" {
			return sig
		}
	}
	return nil
}

func (p *Plugin) lowConfidencePolicy(sig *CompletionSignal, mode string) (bool, string) {
	if containsSignal(sig, "L:target_satisfied") && (sig.ScopeTotal < 3 || sig.ScopeHighRisk) {
		if sig.ScopeHighRisk {
			return false, fmt.Sprintf("当前目标范围共 %d 集且被标记为高风险，当前目标满足不足以排除后续增集，需要继续观察", sig.ScopeTotal)
		}
		return false, fmt.Sprintf("当前目标范围仅 %d 集，当前目标满足不足以排除后续增集，需要继续观察", sig.ScopeTotal)
	}
	if mode == "loose" {
		return true, ""
	}
	if mode == "balanced" {
		if sig.ScopeTotal >= 3 && !sig.ScopeHighRisk {
			return true, ""
		}
		if sig.ScopeHighRisk {
			return false, fmt.Sprintf("当前目标范围共 %d 集且被标记为高风险，现有完成证据不足以排除后续增集，需要继续观察", sig.ScopeTotal)
		}
		return false, fmt.Sprintf("当前目标范围仅 %d 集，现有完成证据样本不足以排除后续增集，需要继续观察", sig.ScopeTotal)
	}
	return false, "现有完成证据不足以排除后续增集，需要继续观察"
}

func (p *Plugin) signalTotal(sig *CompletionSignal, ev CompletionEvidence, sub *Sub) int {
	if sig != nil && sig.ScopeTotal > 0 {
		return sig.ScopeTotal
	}
	if ev.ScopeTotal > 0 {
		return ev.ScopeTotal
	}
	if sub != nil {
		return sub.TotalEpisode
	}
	return 0
}

func (p *Plugin) observeCompletion(sub *Sub, ev CompletionEvidence, sig *CompletionSignal, kind, policyReason string) pluginsdk.SubscribeCompletionCheckResponse {
	reason := sig.Reason
	if sig.Completed && policyReason != "" {
		if reason != "" {
			reason = reason + "。" + policyReason
		} else {
			reason = policyReason
		}
	}
	if kind == "" {
		kind = observationKindForSignal(sig)
	}
	p.clearReleaseToken(sub.ID)
	p.recordObservation(sub, sig, ev.ScopeTotal, kind, reason)
	reasonText := reason
	if reasonText == "" {
		reasonText = "完成证据需继续观察"
	}
	p.markPendingSource(sub, "guard_veto", reasonText, false)
	logInfo("完成守卫否决完成并进入观察", map[string]any{"sub_id": sub.ID, "name": sub.label(), "kind": kind, "reason": reasonText})
	return pluginsdk.SubscribeCompletionCheckResponse{Cancel: true, Source: guardSource, Reason: reasonText, NextState: "P"}
}

func observationKindForSignal(sig *CompletionSignal) string {
	if sig == nil {
		return "none"
	}
	if sig.Confidence == "low" && len(sig.Signals) == 1 && sig.Signals[0] == "L:target_satisfied" {
		return "low_l"
	}
	if sig.Confidence == "low" && (len(sig.Signals) == 1 && (sig.Signals[0] == "I:all_aired" || sig.Signals[0] == "I:cooldown")) {
		return "low_i"
	}
	if sig.Confidence == "medium" && containsSignal(sig, "L:target_satisfied") {
		return "medium_target_complete"
	}
	if sig.Confidence == "medium" {
		return "i_medium"
	}
	if sig.Confidence == "high" {
		return "high_completion"
	}
	if containsSignal(sig, "M:mid_season") || (containsSignal(sig, "F:unstable") && sig.VolatilityDirection == "down") {
		return "hard_veto"
	}
	if containsSignal(sig, "F:unstable") || !sig.Stable {
		return "unstable"
	}
	return "none"
}

// -------------------- 完成前观察与一次性放行令牌 --------------------

func (p *Plugin) recordObservation(sub *Sub, sig *CompletionSignal, total int, kind, reason string) {
	if sub == nil || sub.ID <= 0 {
		return
	}
	key := strconvFormatInt(sub.ID)
	now := nowFloat()
	if kind == "" {
		kind = observationKindForSignal(sig)
	}
	p.updateState(func(st *State) {
		cur := st.Blocks[key]
		same := cur != nil && cur.IdentityKey == sub.identityKey() && cur.ObservationKind == kind && sameStringSlice(cur.Signals, signalsOf(sig)) && (cur.TotalEpisode == 0 || total == 0 || cur.TotalEpisode == total)
		blockedAt := now
		if same && cur.BlockedAt > 0 {
			blockedAt = cur.BlockedAt
		}
		st.Blocks[key] = &BlockRecord{BlockedAt: blockedAt, Reason: reason, ObservationKind: kind, Signals: signalsOf(sig), Confidence: sigConfidence(sig), TotalEpisode: total, IdentityKey: sub.identityKey()}
	})
}

func (p *Plugin) clearObservation(id int64) {
	if id <= 0 {
		return
	}
	p.updateState(func(st *State) { delete(st.Blocks, strconvFormatInt(id)) })
}

func (p *Plugin) clearReleaseToken(id int64) {
	if id <= 0 {
		return
	}
	p.updateState(func(st *State) { delete(st.Releases, strconvFormatInt(id)) })
}

func (p *Plugin) recordReleaseToken(sub *Sub, sig *CompletionSignal, total int) {
	if sub == nil || sig == nil {
		return
	}
	key := strconvFormatInt(sub.ID)
	p.updateState(func(st *State) {
		st.Releases[key] = &ReleaseToken{Signals: signalsOf(sig), Confidence: sig.Confidence, TotalEpisode: total, ReleasedAt: nowFloat(), IdentityKey: sub.identityKey()}
	})
}

func (p *Plugin) consumeReleaseToken(id int64, sig *CompletionSignal, total int) bool {
	if id <= 0 || sig == nil {
		return false
	}
	key := strconvFormatInt(id)
	consumed := false
	p.updateState(func(st *State) {
		tok := st.Releases[key]
		if tok == nil {
			return
		}
		match := tok.Confidence == sig.Confidence && sameStringSlice(tok.Signals, signalsOf(sig)) && (tok.TotalEpisode == 0 || tok.TotalEpisode == total)
		delete(st.Releases, key)
		consumed = match
	})
	return consumed
}

func signalsOf(sig *CompletionSignal) []string {
	if sig == nil || len(sig.Signals) == 0 {
		return []string{"none"}
	}
	return append([]string(nil), sig.Signals...)
}

func sigConfidence(sig *CompletionSignal) string {
	if sig == nil {
		return ""
	}
	return sig.Confidence
}

func sameStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (p *Plugin) checkObservation(sub *Sub, ev CompletionEvidence, mode string) ObservationDecision {
	if sub == nil {
		return ObservationDecision{ExitPending: true, Reason: "订阅不存在"}
	}
	key := strconvFormatInt(sub.ID)
	if mode == "off" {
		p.clearObservation(sub.ID)
		p.clearReleaseToken(sub.ID)
		return ObservationDecision{ExitPending: true, Reason: "完成守卫已关闭"}
	}
	var record *BlockRecord
	p.readState(func(st *State) {
		if cur := st.Blocks[key]; cur != nil {
			cp := *cur
			cp.Signals = append([]string(nil), cur.Signals...)
			record = &cp
		}
	})
	if record != nil && record.IdentityKey != "" && record.IdentityKey != sub.identityKey() {
		p.clearObservation(sub.ID)
		p.clearReleaseToken(sub.ID)
		record = nil
	}
	if record != nil && record.TotalEpisode > 0 && ev.ScopeTotal > record.TotalEpisode {
		p.clearObservation(sub.ID)
		p.clearReleaseToken(sub.ID)
		return ObservationDecision{ExitPending: true, Reason: "观察期间目标总集数增长"}
	}
	kind := ev.ObservationKind
	if kind == "" {
		kind = "none"
	}
	sig := signalFromEvidence(ev)
	total := ev.ScopeTotal

	if kind == "hard_veto" || kind == "unstable" {
		p.writeObservation(sub, sig, total, kind, true)
		p.clearReleaseToken(sub.ID)
		return ObservationDecision{Hold: true, Reason: "继续观察"}
	}
	if p.isAllowedCompletion(ev, sig, mode) {
		p.clearObservation(sub.ID)
		p.clearReleaseToken(sub.ID)
		return ObservationDecision{ExitPending: true, AllowComplete: true, Reason: "信号确认完结"}
	}
	if kind == "medium_target_complete" {
		p.writeObservation(sub, sig, total, kind, false)
		p.refreshObsRecord(sub, &record)
		effective := p.effectiveObservationTimeout(ev, sig)
		elapsed := nowFloat() - record.BlockedAt
		if elapsed <= effective.Seconds() {
			return ObservationDecision{Hold: true, Reason: "继续观察"}
		}
		p.clearObservation(sub.ID)
		return ObservationDecision{ExitPending: true, Reason: "完成前观察到期"}
	}
	if p.isLowObservation(sig, kind) {
		if record == nil {
			p.writeObservation(sub, sig, total, kind, true)
		} else if record.ObservationKind == kind && sameStringSlice(record.Signals, signalsOf(sig)) && (record.TotalEpisode == 0 || record.TotalEpisode == total) {
			p.writeObservation(sub, sig, total, kind, false)
		} else {
			p.writeObservation(sub, sig, total, kind, true)
		}
		p.refreshObsRecord(sub, &record)
		p.clearReleaseToken(sub.ID)
		effective := p.effectiveObservationTimeout(ev, sig)
		if nowFloat()-record.BlockedAt <= effective.Seconds() {
			return ObservationDecision{Hold: true, Reason: "继续观察"}
		}
		p.recordReleaseToken(sub, sig, total)
		p.clearObservation(sub.ID)
		return ObservationDecision{ExitPending: true, WriteToken: true, Reason: "完成前观察到期"}
	}
	if record == nil {
		p.clearReleaseToken(sub.ID)
		return ObservationDecision{ExitPending: true, Reason: "完成前观察记录缺失"}
	}
	p.clearReleaseToken(sub.ID)
	effective := p.effectiveObservationTimeout(ev, sig)
	if nowFloat()-record.BlockedAt <= effective.Seconds() {
		return ObservationDecision{Hold: true, Reason: "继续观察"}
	}
	p.clearObservation(sub.ID)
	return ObservationDecision{ExitPending: true, Reason: "完成前观察到期"}
}

func (p *Plugin) writeObservation(sub *Sub, sig *CompletionSignal, total int, kind string, reset bool) {
	p.recordObservationWithReset(sub, sig, total, kind, reset)
}

func (p *Plugin) recordObservationWithReset(sub *Sub, sig *CompletionSignal, total int, kind string, reset bool) {
	key := strconvFormatInt(sub.ID)
	now := nowFloat()
	p.updateState(func(st *State) {
		cur := st.Blocks[key]
		blocked := now
		if !reset && cur != nil && cur.IdentityKey == sub.identityKey() && cur.ObservationKind == kind && sameStringSlice(cur.Signals, signalsOf(sig)) && (cur.TotalEpisode == 0 || total == 0 || cur.TotalEpisode == total) {
			blocked = cur.BlockedAt
		}
		st.Blocks[key] = &BlockRecord{BlockedAt: blocked, Reason: sigReason(sig), ObservationKind: kind, Signals: signalsOf(sig), Confidence: sigConfidence(sig), TotalEpisode: total, IdentityKey: sub.identityKey()}
	})
}

func (p *Plugin) refreshObsRecord(sub *Sub, record **BlockRecord) {
	var out *BlockRecord
	p.readState(func(st *State) {
		if cur := st.Blocks[strconvFormatInt(sub.ID)]; cur != nil {
			cp := *cur
			out = &cp
		}
	})
	*record = out
}

func sigReason(sig *CompletionSignal) string {
	if sig == nil {
		return "guard_veto"
	}
	return sig.Reason
}

func signalFromEvidence(ev CompletionEvidence) *CompletionSignal {
	switch ev.ObservationKind {
	case "hard_veto":
		if ev.HardVeto != nil {
			return ev.HardVeto
		}
	case "unstable":
		if ev.UnstableSignal != nil {
			return ev.UnstableSignal
		}
	case "medium_target_complete":
		if ev.TargetCompleteSignal != nil {
			return ev.TargetCompleteSignal
		}
	case "high_completion":
		if ev.HighCompletion != nil {
			return ev.HighCompletion
		}
	case "low_l":
		if ev.LocalSignal != nil {
			return ev.LocalSignal
		}
	case "low_i":
		if ev.ILowSignal != nil {
			return ev.ILowSignal
		}
	case "i_medium":
		if ev.ISignal != nil {
			return ev.ISignal
		}
	}
	for _, s := range []*CompletionSignal{ev.HardVeto, ev.HighCompletion, ev.TargetCompleteSignal, ev.UnstableSignal, ev.LocalSignal, ev.ILowSignal, ev.ISignal, ev.PrimarySignal} {
		if s != nil {
			return s
		}
	}
	return &CompletionSignal{Signals: []string{"none"}}
}

func (p *Plugin) isAllowedCompletion(ev CompletionEvidence, sig *CompletionSignal, mode string) bool {
	if sig != nil && sig.Completed && sig.Confidence == "high" {
		return true
	}
	if sig == nil || !sig.Completed || sig.Confidence != "medium" {
		return false
	}
	if ev.TargetCompleteSignal == sig || ev.ObservationKind == "medium_target_complete" || containsSignal(sig, "L:target_satisfied") {
		return mode == "balanced" || mode == "loose"
	}
	return ev.ObservationKind == "i_medium" || ev.ISignal == sig
}

func (p *Plugin) isLowObservation(sig *CompletionSignal, kind string) bool {
	return sig != nil && sig.Completed && sig.Confidence == "low" && (kind == "low_l" || kind == "low_i")
}

func (p *Plugin) effectiveObservationTimeout(ev CompletionEvidence, sig *CompletionSignal) timeDuration {
	cfg := p.config()
	days := cfg.TimeoutReleaseDays
	if days < 0 {
		days = 0
	}
	secs := float64(days * 86400)
	if cfg.TimeoutCadenceAccel && (ev.CadenceExpired || (sig != nil && sig.CadenceExpired)) {
		secs /= 2
	}
	return timeDuration(secs)
}

// timeDuration 用秒数表示时长，避免在状态机中反复换算。
type timeDuration float64

func (d timeDuration) Seconds() float64 { return float64(d) }

// hasActiveDownloads 检查下载待定记录。
func (p *Plugin) hasActiveDownloads(id int64) bool {
	key := strconvFormatInt(id)
	active := false
	needClear := false
	now := nowFloat()
	p.updateState(func(st *State) {
		task := st.Subscribes[key]
		if task == nil || len(task.DownloadPending) == 0 {
			return
		}
		kept := map[string]DownloadPendingItem{}
		for k, item := range task.DownloadPending {
			if item.Hash != "" {
				kept[k] = item
				continue
			}
			if item.StartedAt > 0 && now-item.StartedAt <= 600 {
				kept[k] = item
			}
		}
		if len(kept) == 0 {
			task.DownloadPending = nil
			if _, ok := task.PendingSources["download_pending"]; ok {
				needClear = true
			}
		} else {
			task.DownloadPending = kept
			active = true
		}
	})
	if needClear {
		if sub, err := p.getSubscribe(context.Background(), id); err == nil && sub != nil {
			p.clearPendingSource(context.Background(), sub, "download_pending", "下载器长时间未确认任务", true)
		}
	}
	return active
}

// normalizeReason 统一空原因文本。
func normalizeReason(s string, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}
