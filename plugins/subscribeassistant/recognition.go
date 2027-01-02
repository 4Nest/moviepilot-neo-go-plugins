package main

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type RecognitionKeywordGroups struct {
	LiveAction []string `yaml:"live_action"`
	Animation  []string `yaml:"animation"`
	Movie      []string `yaml:"movie"`
	TV         []string `yaml:"tv"`
	Allow      []string `yaml:"allow"`
	Block      []string `yaml:"block"`
	HardBlock  []string `yaml:"hard_block"`
}

type RecognitionStrategy struct {
	Mode            string
	Actions         map[string]string
	ExplicitActions map[string]string
	EmptyPoolPolicy string
	NonRecoverable  map[string]bool
	Keywords        RecognitionKeywordGroups
	Warnings        []string
}

type RecognitionDecision struct {
	CandidateID string
	Action      string
	FinalAction string
	Code        string
	Reason      string
	Risk        string
}

var recognitionModeActions = map[string]map[string]string{
	"audit":    {"missing_year": "observe", "target_range_oversized": "soft_block", "user_block": "soft_block", "secondary_identity_conflict": "block"},
	"loose":    {"missing_year": "observe", "target_range_oversized": "observe", "user_block": "observe", "secondary_identity_conflict": "observe"},
	"balanced": {"missing_year": "observe", "target_range_oversized": "soft_block", "user_block": "soft_block", "secondary_identity_conflict": "block"},
	"strict":   {"missing_year": "block", "target_range_oversized": "soft_block", "user_block": "block", "secondary_identity_conflict": "block"},
}

func defaultKeywordGroups() RecognitionKeywordGroups {
	return RecognitionKeywordGroups{
		LiveAction: []string{"电视剧版", "真人版", "实拍版", "真人剧"},
		Animation:  []string{"动画", "动漫", "国漫", "番剧"},
		Movie:      []string{"电影版", "剧场版", "劇場版", `\bMovie\b`},
		TV:         []string{`\bS\d{1,3}(?:E\d{1,4})?\b`, `第\s*\d+\s*[集季]`, `全\s*\d+\s*集`},
	}
}

type recognitionYAML struct {
	Actions   map[string]string `yaml:"actions"`
	EmptyPool struct {
		Policy              string   `yaml:"policy"`
		NonRecoverableCodes []string `yaml:"non_recoverable_codes"`
	} `yaml:"empty_pool"`
	Keywords RecognitionKeywordGroups `yaml:"keywords"`
}

func parseRecognitionStrategy(mode, custom string) RecognitionStrategy {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	if _, ok := recognitionModeActions[normalized]; !ok {
		normalized = "balanced"
	}
	strategy := RecognitionStrategy{Mode: normalized, Actions: map[string]string{}, ExplicitActions: map[string]string{}, NonRecoverable: map[string]bool{}, Keywords: defaultKeywordGroups(), EmptyPoolPolicy: "recover_soft_block"}
	for k, v := range recognitionModeActions[normalized] {
		strategy.Actions[k] = v
	}
	if normalized == "strict" {
		strategy.EmptyPoolPolicy = "never_recover"
	}
	text := strings.TrimSpace(custom)
	if text == "" {
		return strategy
	}
	var parsed recognitionYAML
	if err := yaml.Unmarshal([]byte(text), &parsed); err != nil {
		strategy.Warnings = append(strategy.Warnings, "invalid_yaml")
		return strategy
	}
	validCodes := map[string]bool{"missing_year": true, "target_range_oversized": true, "user_block": true, "secondary_identity_conflict": true}
	validActions := map[string]bool{"inherit": true, "observe": true, "soft_block": true, "block": true}
	for code, action := range parsed.Actions {
		if !validCodes[code] {
			strategy.Warnings = append(strategy.Warnings, "unknown_action_code")
			continue
		}
		if !validActions[action] {
			strategy.Warnings = append(strategy.Warnings, "invalid_action_value")
			continue
		}
		if action != "inherit" {
			strategy.Actions[code] = action
			strategy.ExplicitActions[code] = action
		}
	}
	if parsed.EmptyPool.Policy == "recover_soft_block" || parsed.EmptyPool.Policy == "never_recover" {
		strategy.EmptyPoolPolicy = parsed.EmptyPool.Policy
	} else if parsed.EmptyPool.Policy != "" {
		strategy.Warnings = append(strategy.Warnings, "invalid_empty_pool_policy")
	}
	for _, code := range parsed.EmptyPool.NonRecoverableCodes {
		if validCodes[code] {
			strategy.NonRecoverable[code] = true
		} else {
			strategy.Warnings = append(strategy.Warnings, "unknown_non_recoverable_code")
		}
	}
	mergeRecognitionKeywords(&strategy.Keywords, parsed.Keywords)
	return strategy
}

func mergeRecognitionKeywords(dst *RecognitionKeywordGroups, src RecognitionKeywordGroups) {
	if len(src.LiveAction) > 0 {
		dst.LiveAction = src.LiveAction
	}
	if len(src.Animation) > 0 {
		dst.Animation = src.Animation
	}
	if len(src.Movie) > 0 {
		dst.Movie = src.Movie
	}
	if len(src.TV) > 0 {
		dst.TV = src.TV
	}
	if len(src.Allow) > 0 {
		dst.Allow = src.Allow
	}
	if len(src.Block) > 0 {
		dst.Block = src.Block
	}
	if len(src.HardBlock) > 0 {
		dst.HardBlock = src.HardBlock
	}
}

func matchKeywordPatterns(patterns []string, text string) string {
	for _, p := range patterns {
		re, err := regexp.Compile("(?i)" + p)
		if err != nil {
			continue
		}
		if re.MatchString(text) {
			return p
		}
	}
	return ""
}

func (s RecognitionStrategy) actionFor(code string) string {
	if a, ok := s.Actions[code]; ok {
		return a
	}
	return "observe"
}

func (s RecognitionStrategy) isRecoverable(code string) bool {
	return s.EmptyPoolPolicy == "recover_soft_block" && !s.NonRecoverable[code]
}

func (p *Plugin) evaluateRecognition(ctx context.Context, sub *Sub, cand pluginsdk.ResourceSelectionCandidate, cfg Config, budget *int) RecognitionDecision {
	decision := RecognitionDecision{CandidateID: cand.CandidateID, Action: "allow", FinalAction: "allow", Code: "allow", Reason: "未命中风险证据", Risk: "none"}
	if cfg.RecognitionMode == "off" {
		return decision
	}
	strategy := parseRecognitionStrategy(cfg.RecognitionMode, cfg.RecognitionCustomConfig)
	text := strings.TrimSpace(cand.Title + " " + cand.Description)
	allowMatch := matchKeywordPatterns(strategy.Keywords.Allow, text)
	hardBlockMatch := matchKeywordPatterns(strategy.Keywords.HardBlock, text)
	blockMatch := matchKeywordPatterns(strategy.Keywords.Block, text)
	liveActionMatch := matchKeywordPatterns(strategy.Keywords.LiveAction, text)
	episodes := append([]int(nil), cand.Episodes...)
	if len(episodes) == 0 {
		episodes = parseEpisodesFromString(cand.Title)
	}
	targetEpisodes := sub.targetEpisodes()
	targetSet := map[int]bool{}
	for _, ep := range targetEpisodes {
		targetSet[ep] = true
	}
	candidateSet := map[int]bool{}
	for _, ep := range episodes {
		candidateSet[ep] = true
	}
	candidateYear := tmdbYearFromTitle(cand.Title)
	candHasSeason := cand.IsSeasonPack || len(cand.SeasonList) > 0 || (cand.BeginSeason != nil && *cand.BeginSeason > 0)
	episodeSignal := len(episodes) > 0 || candHasSeason || matchKeywordPatterns(strategy.Keywords.TV, text) != ""
	movieMatch := matchKeywordPatterns(strategy.Keywords.Movie, text)
	targetAnimation := isAnimationSub(sub)
	targetType := sub.mediaType()

	if hardBlockMatch != "" {
		d := RecognitionDecision{CandidateID: cand.CandidateID, Action: "block", FinalAction: "block", Code: "user_hard_block", Reason: "命中 hard_block 关键字", Risk: "hard"}
		if cfg.RecognitionMode == "audit" {
			d.FinalAction = "observe"
		}
		return d
	}
	// 范围：仅对剧集订阅执行目标集数范围校验；目标范围不可用时 fail-open，已知候选季冲突直接硬拒。
	if sub.isTV() {
		if len(targetEpisodes) == 0 {
			d := RecognitionDecision{CandidateID: cand.CandidateID, Action: "fail_open", FinalAction: "observe", Code: "target_range_unknown", Reason: "目标范围不可用，范围 veto fail-open", Risk: "none"}
			if cfg.RecognitionMode != "audit" {
				d.Action, d.FinalAction = "allow", "allow"
			}
			return d
		}
		if seasonConflict(sub.Season, cand) {
			return recognitionDecisionWithMode(cfg.RecognitionMode, cand.CandidateID, "block", "target_range_not_covered", "候选季与订阅目标季不一致", "hard")
		}
		if len(candidateSet) > 0 {
			disjoint := true
			for ep := range candidateSet {
				if targetSet[ep] {
					disjoint = false
					break
				}
			}
			if disjoint {
				return recognitionDecisionWithMode(cfg.RecognitionMode, cand.CandidateID, "block", "target_range_not_covered", "候选集数范围与订阅目标完全不相交", "hard")
			}
			oversized := len(candidateSet) >= maxInt(len(targetSet)*3, len(targetSet)+24) && setContainsAll(episodes, targetEpisodes)
			if oversized {
				return recognitionDecisionWithMode(cfg.RecognitionMode, cand.CandidateID, strategy.actionFor("target_range_oversized"), "target_range_oversized", "候选全集范围明显大于本次目标窗口", "soft")
			}
		}
	}
	if targetAnimation && liveActionMatch != "" {
		return recognitionDecisionWithMode(cfg.RecognitionMode, cand.CandidateID, "block", "animation_live_action_conflict", "动画目标命中真人实拍信号："+liveActionMatch, "hard")
	}
	if targetType == "tv" && movieMatch != "" && !episodeSignal {
		return recognitionDecisionWithMode(cfg.RecognitionMode, cand.CandidateID, "block", "series_movie_conflict", "剧集目标命中电影版资源信号："+movieMatch, "hard")
	}
	if targetType == "movie" && episodeSignal {
		return recognitionDecisionWithMode(cfg.RecognitionMode, cand.CandidateID, "block", "movie_series_conflict", "电影目标命中剧集资源信号", "hard")
	}

	softAction, softCode, softReason := "", "", ""
	consider := func(action, code, reason string) {
		rank := map[string]int{"allow": 0, "observe": 1, "soft_block": 2, "block": 3}
		if softAction == "" || rank[action] > rank[softAction] {
			softAction, softCode, softReason = action, code, reason
		}
	}
	if blockMatch != "" {
		consider(strategy.actionFor("user_block"), "user_block", "命中 block 关键字")
	}
	// 二次 TMDB 识别复核：仅在配置启用且预算允许时执行，失败 fail-open。
	if cfg.RecognitionRecheck != "off" && budget != nil && *budget > 0 && sub.tmdbID() > 0 {
		if blockMatch != "" || len(episodes) == 0 || cfg.RecognitionRecheck == "strict" || cfg.RecognitionRecheck == "balanced_strict" {
			*budget = *budget - 1
			rctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			var season *int
			if sub.isTV() {
				season = sub.seasonPtr()
			}
			resp, err := p.recognizeMedia(rctx, cand.Title, cand.Description, candidateYear, sub.Type, season)
			cancel()
			if err != nil || resp == nil {
				consider("observe", "secondary_recognition_fail_open", "二次识别失败，按 fail-open 放行")
			} else if !resp.Recognized {
				consider("observe", "secondary_recognition_fail_open", "二次识别无结果，按 fail-open 放行")
			} else if resp.TMDBID > 0 && sub.tmdbID() > 0 && resp.TMDBID != sub.tmdbID() {
				if containsStrongTargetAlias(sub, text) {
					consider("observe", "secondary_identity_conflict_with_alias", "二次识别不一致但候选含目标别名")
				} else {
					consider(strategy.actionFor("secondary_identity_conflict"), "secondary_identity_conflict", "二次识别结果与订阅目标不一致")
				}
			}
		}
	}
	if candidateYear == "" {
		consider(strategy.actionFor("missing_year"), "missing_year", "候选缺少年份，按当前模式记录")
	}
	if softAction != "" {
		if allowMatch != "" && softAction != "block" {
			return RecognitionDecision{CandidateID: cand.CandidateID, Action: "allow", FinalAction: "allow", Code: "user_allow", Reason: "命中 allow 关键字", Risk: "none"}
		}
		return recognitionDecisionWithMode(cfg.RecognitionMode, cand.CandidateID, softAction, softCode, softReason, "soft")
	}
	if allowMatch != "" {
		return RecognitionDecision{CandidateID: cand.CandidateID, Action: "allow", FinalAction: "allow", Code: "user_allow", Reason: "命中 allow 关键字", Risk: "none"}
	}
	decision.CandidateID = cand.CandidateID
	return decision
}

func recognitionDecisionWithMode(mode, candidateID, action, code, reason, risk string) RecognitionDecision {
	final := action
	if mode == "audit" && action != "allow" {
		final = "observe"
	}
	// 失败放行类动作不参与拦截。
	if action == "fail_open" {
		action, final = "observe", "observe"
	}
	return RecognitionDecision{CandidateID: candidateID, Action: action, FinalAction: final, Code: code, Reason: reason, Risk: risk}
}

func isAnimationSub(sub *Sub) bool {
	if sub == nil {
		return false
	}
	cat := strings.ToLower(strings.TrimSpace(sub.MediaCategory))
	if strings.Contains(cat, "番") || strings.Contains(cat, "动漫") || strings.Contains(cat, "动画") {
		return true
	}
	return false
}

func seasonConflict(targetSeason int, cand pluginsdk.ResourceSelectionCandidate) bool {
	if cand.IsSeasonPack {
		if len(cand.SeasonList) > 0 {
			for _, s := range cand.SeasonList {
				if s == targetSeason {
					return false
				}
			}
			return true
		}
		if cand.BeginSeason != nil && cand.EndSeason != nil {
			return targetSeason < *cand.BeginSeason || targetSeason > *cand.EndSeason
		}
		return false
	}
	if cand.BeginSeason != nil && *cand.BeginSeason > 0 {
		if cand.EndSeason != nil && *cand.EndSeason > 0 {
			return targetSeason < *cand.BeginSeason || targetSeason > *cand.EndSeason
		}
		return *cand.BeginSeason != targetSeason
	}
	return false
}

func (p *Plugin) recordRecognitionAudit(sub *Sub, decisions []RecognitionDecision) {
	if sub == nil || len(decisions) == 0 {
		return
	}
	now := nowFloat()
	var items []RecognitionAuditItem
	summary := map[string]int{}
	for _, d := range decisions {
		if d.Code == "allow" {
			continue
		}
		summary[d.FinalAction]++
		items = append(items, RecognitionAuditItem{CandidateID: d.CandidateID, Action: d.FinalAction, Code: d.Code, Reason: d.Reason})
	}
	if len(items) == 0 {
		return
	}
	text := fmt.Sprintf("拦截 %d 条，软拦截 %d 条，观察 %d 条", summary["block"], summary["soft_block"], summary["observe"])
	p.updateState(func(st *State) {
		st.RecognitionAudits = append(st.RecognitionAudits, RecognitionAuditRecord{Time: now, SubscribeID: sub.ID, Name: sub.Name, Mode: p.config().RecognitionMode, Summary: text, Items: items})
		if len(st.RecognitionAudits) > 500 {
			st.RecognitionAudits = st.RecognitionAudits[len(st.RecognitionAudits)-500:]
		}
	})
	cfg := p.config()
	if cfg.RecognitionNotify == "off" || len(items) == 0 {
		return
	}
	// 通知限频：同订阅 + 主动作 + 原因码。
	key := fmt.Sprintf("%d|%s|%s", sub.ID, decisions[0].FinalAction, decisions[0].Code)
	throttled := false
	p.updateState(func(st *State) {
		if st.LastRecognitionNotifyAt == nil {
			st.LastRecognitionNotifyAt = map[string]float64{}
		}
		nowSec := nowFloat()
		if until := st.LastRecognitionNotifyAt[key]; until > nowSec {
			throttled = true
			return
		}
		st.LastRecognitionNotifyAt[key] = nowSec + float64(maxInt(cfg.RecognitionNotifySec, 60))
	})
	if throttled {
		return
	}
	detailLines := []string{text}
	if cfg.RecognitionNotify != "summary" {
		for i, it := range items {
			if i >= 10 {
				detailLines = append(detailLines, fmt.Sprintf("…另有 %d 条候选未展示", len(items)-i))
				break
			}
			detailLines = append(detailLines, fmt.Sprintf("- %s：%s；%s", it.Code, it.Reason, it.Title))
		}
	}
	subCopy := *sub
	msg := strings.Join(detailLines, "\n")
	p.startBackground(func(_ context.Context) {
		p.notifyStatus(&subCopy, "识别增强："+subCopy.Name+" 候选风险", msg, "recognition")
	})
}

func sortRecognitionRejects(reject map[string]string) []string {
	keys := make([]string, 0, len(reject))
	for k := range reject {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func containsStrongTargetAlias(sub *Sub, text string) bool {
	if sub == nil || text == "" {
		return false
	}
	lower := strings.ToLower(text)
	for _, alias := range []string{strings.TrimSpace(sub.Name), strings.TrimSpace(sub.Keyword)} {
		if alias == "" {
			continue
		}
		la := strings.ToLower(alias)
		if len([]rune(la)) < 2 {
			continue
		}
		if strings.Contains(lower, la) {
			return true
		}
	}
	return false
}
