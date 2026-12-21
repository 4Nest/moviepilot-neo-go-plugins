package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	StrategyExplicitMapping       = "explicit_mapping"
	StrategyNormalizeEpisodeRange = "normalize_episode_range"
	StrategySeasonByWindow        = "season_by_window"
	StrategyAbsoluteEpisode       = "absolute_episode"
	StrategyProductionCycle       = "production_cycle"
	StrategyKeepOriginal          = "keep_original"

	maxRemapEpisodeSpan = 2000
)

var cascadeStrategyOrder = []string{
	StrategyExplicitMapping,
	StrategyNormalizeEpisodeRange,
	StrategySeasonByWindow,
	StrategyAbsoluteEpisode,
	StrategyProductionCycle,
	StrategyKeepOriginal,
}

// EpisodePoint 表示单个正整数季集坐标点。
type EpisodePoint struct {
	Season  int `json:"season"`
	Episode int `json:"episode"`
}

func (p EpisodePoint) Valid() bool {
	return p.Season >= 1 && p.Episode >= 1
}

func (p EpisodePoint) Less(other EpisodePoint) bool {
	if p.Season != other.Season {
		return p.Season < other.Season
	}
	return p.Episode < other.Episode
}

func (p EpisodePoint) Format() string {
	return fmt.Sprintf("S%02dE%02d", p.Season, p.Episode)
}

// EpisodeRange 表示单集、同季连续或跨季范围。
type EpisodeRange struct {
	Begin EpisodePoint `json:"begin"`
	End   EpisodePoint `json:"end"`
}

func (r EpisodeRange) Valid() bool {
	return r.Begin.Valid() && r.End.Valid() && !r.End.Less(r.Begin)
}

func (r EpisodeRange) IsSingle() bool {
	return r.Begin == r.End
}

func (r EpisodeRange) IsSameSeason() bool {
	return r.Begin.Season == r.End.Season
}

func (r EpisodeRange) IntraSeasonLength() (int, bool) {
	if !r.IsSameSeason() || !r.Valid() {
		return 0, false
	}
	span := r.End.Episode - r.Begin.Episode + 1
	if span <= 0 || span > maxRemapEpisodeSpan {
		return 0, false
	}
	return span, true
}

func (r EpisodeRange) ExpandSameSeasonPoints() []EpisodePoint {
	span, ok := r.IntraSeasonLength()
	if !ok {
		return nil
	}
	out := make([]EpisodePoint, 0, span)
	for ep := r.Begin.Episode; ep <= r.End.Episode; ep++ {
		out = append(out, EpisodePoint{Season: r.Begin.Season, Episode: ep})
	}
	return out
}

func (r EpisodeRange) Format() string {
	if r.IsSingle() {
		return r.Begin.Format()
	}
	if r.IsSameSeason() {
		return fmt.Sprintf("S%02dE%02d-E%02d", r.Begin.Season, r.Begin.Episode, r.End.Episode)
	}
	return fmt.Sprintf("%s-%s", r.Begin.Format(), r.End.Format())
}

// ProductionCycle 描述按播出节奏聚合的一段连续制作周期（cour）。
type ProductionCycle struct {
	CycleID       int
	Season        int
	StartAbsolute int
	EndAbsolute   int
	Points        []EpisodePoint
	Reason        string
	StartDate     *time.Time
	EndDate       *time.Time
}

func (c ProductionCycle) ContainsDate(target *time.Time) bool {
	if target == nil || c.StartDate == nil || c.EndDate == nil {
		return false
	}
	t := dateOnly(*target)
	return !t.Before(dateOnly(*c.StartDate)) && !t.After(dateOnly(*c.EndDate))
}

// ReleaseInfo 描述参与季集决策的单条候选/文件资源信息。
type ReleaseInfo struct {
	Title       string
	Subtitle    string
	ParsedRange EpisodeRange
	Year        int
	PublishDate *time.Time
}

// EpisodeAirRecord 表示单集的播出日期元数据（来自宿主 TMDB 逐集查询或代理缓存）。
type EpisodeAirRecord struct {
	Season  int
	Episode int
	AirDate *time.Time
}

// ShowContext 聚合作品的季集拓扑、累计集序映射、制作周期与显式映射表。
type ShowContext struct {
	TMDBID           int
	EpisodeGroup     string
	Direction        string // split | merge
	ExistingPoints   map[EpisodePoint]struct{}
	SeasonEpisodes   map[int][]int
	PointToAbsolute  map[EpisodePoint]int
	AbsoluteToPoint  map[int]EpisodePoint
	EpisodeAirDates  map[EpisodePoint]time.Time
	ProductionCycles []ProductionCycle
	LastAirDate      *time.Time
	CountFinalized   bool
	ExplicitMapping  map[EpisodePoint]EpisodePoint
}

// BuildShowContext 依据各季集数分布、逐集播出日、完结标记与显式映射表构造决策上下文。
func BuildShowContext(
	tmdbID int,
	episodeGroup string,
	direction string,
	seasonEpisodes map[int][]int,
	episodeAirs []EpisodeAirRecord,
	seasonFallbackDates map[int]time.Time,
	explicitMapping map[EpisodePoint]EpisodePoint,
	countFinalized bool,
	gapDays int,
) ShowContext {
	if gapDays < 20 {
		gapDays = 70
	}
	cleanSeasons := make(map[int][]int)
	sNums := make([]int, 0, len(seasonEpisodes))
	for s, eps := range seasonEpisodes {
		if s <= 0 {
			continue
		}
		clean := sanitizePositiveSorted(eps)
		if len(clean) == 0 {
			continue
		}
		cleanSeasons[s] = clean
		sNums = append(sNums, s)
	}
	sort.Ints(sNums)

	existing := make(map[EpisodePoint]struct{})
	pointToAbs := make(map[EpisodePoint]int)
	absToPoint := make(map[int]EpisodePoint)
	absIdx := 0
	for _, s := range sNums {
		for _, ep := range cleanSeasons[s] {
			pt := EpisodePoint{Season: s, Episode: ep}
			absIdx++
			existing[pt] = struct{}{}
			pointToAbs[pt] = absIdx
			absToPoint[absIdx] = pt
		}
	}

	airMap := make(map[EpisodePoint]time.Time, len(episodeAirs))
	var lastAir *time.Time
	for _, rec := range episodeAirs {
		if rec.Season <= 0 || rec.Episode <= 0 || rec.AirDate == nil {
			continue
		}
		d := dateOnly(*rec.AirDate)
		airMap[EpisodePoint{Season: rec.Season, Episode: rec.Episode}] = d
		if lastAir == nil || d.After(*lastAir) {
			cp := d
			lastAir = &cp
		}
	}

	cycles := make([]ProductionCycle, 0, len(sNums))
	cycleSeq := 0
	for i, s := range sNums {
		eps := cleanSeasons[s]
		seasonPts := make([]EpisodePoint, 0, len(eps))
		for _, ep := range eps {
			seasonPts = append(seasonPts, EpisodePoint{Season: s, Episode: ep})
		}
		groups := [][]EpisodePoint{{}}
		for _, pt := range seasonPts {
			cur := groups[len(groups)-1]
			if len(cur) > 0 {
				prevDate, okPrev := airMap[cur[len(cur)-1]]
				curDate, okCur := airMap[pt]
				if okPrev && okCur && int(curDate.Sub(prevDate).Hours()/24) > gapDays {
					groups = append(groups, []EpisodePoint{})
				}
			}
			groups[len(groups)-1] = append(groups[len(groups)-1], pt)
		}

		var fallbackStart, fallbackEnd *time.Time
		if d, ok := seasonFallbackDates[s]; ok {
			cp := dateOnly(d)
			fallbackStart = &cp
		}
		if i+1 < len(sNums) {
			if nextD, ok := seasonFallbackDates[sNums[i+1]]; ok {
				prevDay := dateOnly(nextD).AddDate(0, 0, -1)
				if fallbackStart == nil || !prevDay.Before(*fallbackStart) {
					fallbackEnd = &prevDay
				}
			}
		}
		if fallbackEnd == nil {
			if lastAir != nil {
				cp := *lastAir
				fallbackEnd = &cp
			} else if fallbackStart != nil {
				cp := *fallbackStart
				fallbackEnd = &cp
			}
		}

		for _, grp := range groups {
			if len(grp) == 0 {
				continue
			}
			cycleSeq++
			var minD, maxD *time.Time
			hasEpDate := false
			for _, pt := range grp {
				if d, ok := airMap[pt]; ok {
					hasEpDate = true
					if minD == nil || d.Before(*minD) {
						cp := d
						minD = &cp
					}
					if maxD == nil || d.After(*maxD) {
						cp := d
						maxD = &cp
					}
				}
			}
			reason := fmt.Sprintf("按逐集播出间隔 %d 天切分", gapDays)
			if !hasEpDate && len(groups) == 1 {
				minD = fallbackStart
				maxD = fallbackEnd
				reason = "按 TMDB season 分段"
			}
			cycles = append(cycles, ProductionCycle{
				CycleID:       cycleSeq,
				Season:        s,
				StartAbsolute: pointToAbs[grp[0]],
				EndAbsolute:   pointToAbs[grp[len(grp)-1]],
				Points:        grp,
				Reason:        reason,
				StartDate:     minD,
				EndDate:       maxD,
			})
		}
	}

	normMapping := make(map[EpisodePoint]EpisodePoint, len(explicitMapping))
	for k, v := range explicitMapping {
		if k.Valid() && v.Valid() {
			normMapping[k] = v
		}
	}

	return ShowContext{
		TMDBID:           tmdbID,
		EpisodeGroup:     episodeGroup,
		Direction:        direction,
		ExistingPoints:   existing,
		SeasonEpisodes:   cleanSeasons,
		PointToAbsolute:  pointToAbs,
		AbsoluteToPoint:  absToPoint,
		EpisodeAirDates:  airMap,
		ProductionCycles: cycles,
		LastAirDate:      lastAir,
		CountFinalized:   countFinalized,
		ExplicitMapping:  normMapping,
	}
}

func (c ShowContext) LatestSeasonNumber() int {
	best := 0
	for s := range c.SeasonEpisodes {
		if s > best {
			best = s
		}
	}
	return best
}

func (c ShowContext) KnownMaxEpisode(season int) int {
	eps := c.SeasonEpisodes[season]
	if len(eps) == 0 {
		return 0
	}
	return eps[len(eps)-1]
}

func (c ShowContext) ContainsPoint(pt EpisodePoint) bool {
	_, ok := c.ExistingPoints[pt]
	return ok
}

func (c ShowContext) SeasonHasAirDates(season int) bool {
	for pt := range c.EpisodeAirDates {
		if pt.Season == season {
			return true
		}
	}
	return false
}

func (c ShowContext) IsLatestSeasonGracePoint(pt EpisodePoint, graceEpisodes int) bool {
	if c.CountFinalized || graceEpisodes <= 0 {
		return false
	}
	latestSeason := c.LatestSeasonNumber()
	if latestSeason <= 0 || pt.Season != latestSeason {
		return false
	}
	maxEp := c.KnownMaxEpisode(latestSeason)
	return maxEp > 0 && pt.Episode > maxEp && pt.Episode <= maxEp+graceEpisodes
}

func (c ShowContext) RangeLength(r EpisodeRange) (int, bool) {
	bAbs, okB := c.PointToAbsolute[r.Begin]
	eAbs, okE := c.PointToAbsolute[r.End]
	if okB && okE && eAbs >= bAbs {
		return eAbs - bAbs + 1, true
	}
	if r.IsSameSeason() {
		return r.IntraSeasonLength()
	}
	// 跨季且终点可能落入最新季宽限区时，逐季展开计算真实长度
	pts := c.ExpandTargetPointsWithGrace(r, 5)
	if len(pts) > 0 && pts[0] == r.Begin && pts[len(pts)-1] == r.End {
		return len(pts), true
	}
	return 0, false
}

func (c ShowContext) ExpandTargetPoints(r EpisodeRange) []EpisodePoint {
	return c.ExpandTargetPointsWithGrace(r, 0)
}

// ExpandTargetPointsWithGrace 展开目标范围的全部季集点，支持跨季以及最新季末尾宽限集延伸。
func (c ShowContext) ExpandTargetPointsWithGrace(r EpisodeRange, graceEpisodes int) []EpisodePoint {
	if !r.Valid() {
		return nil
	}
	bAbs, okB := c.PointToAbsolute[r.Begin]
	eAbs, okE := c.PointToAbsolute[r.End]
	if okB && okE && eAbs >= bAbs {
		if eAbs-bAbs+1 > maxRemapEpisodeSpan {
			return nil
		}
		out := make([]EpisodePoint, 0, eAbs-bAbs+1)
		for a := bAbs; a <= eAbs; a++ {
			if pt, ok := c.AbsoluteToPoint[a]; ok {
				out = append(out, pt)
			}
		}
		return out
	}
	if r.IsSameSeason() {
		return r.ExpandSameSeasonPoints()
	}

	// 跨季回退：逐季遍历已有季集，并在末季允许按宽限延伸至 r.End.Episode
	var out []EpisodePoint
	for s := r.Begin.Season; s <= r.End.Season; s++ {
		eps := c.SeasonEpisodes[s]
		startEp := 1
		if s == r.Begin.Season {
			startEp = r.Begin.Episode
		}
		maxKnown := c.KnownMaxEpisode(s)
		endEp := maxKnown
		if s == r.End.Season {
			endEp = r.End.Episode
			if graceEpisodes > 0 && maxKnown > 0 && endEp > maxKnown+graceEpisodes {
				return nil
			}
		}
		if len(eps) > 0 {
			for _, ep := range eps {
				if ep >= startEp && ep <= endEp {
					out = append(out, EpisodePoint{Season: s, Episode: ep})
					if len(out) > maxRemapEpisodeSpan {
						return nil
					}
				}
			}
			// 末季超出已知集数的连续宽限点
			if s == r.End.Season && endEp > maxKnown && maxKnown > 0 {
				from := maxKnown + 1
				if from < startEp {
					from = startEp
				}
				for ep := from; ep <= endEp; ep++ {
					out = append(out, EpisodePoint{Season: s, Episode: ep})
					if len(out) > maxRemapEpisodeSpan {
						return nil
					}
				}
			}
		}
	}
	if len(out) == 0 {
		return []EpisodePoint{r.Begin, r.End}
	}
	return out
}

func (c ShowContext) IsContiguousRange(r EpisodeRange) bool {
	bAbs, okB := c.PointToAbsolute[r.Begin]
	eAbs, okE := c.PointToAbsolute[r.End]
	if !okB || !okE || eAbs < bAbs {
		return false
	}
	for a := bAbs; a <= eAbs; a++ {
		if _, ok := c.AbsoluteToPoint[a]; !ok {
			return false
		}
	}
	return true
}

func (c ShowContext) IsContiguousWithGrace(r EpisodeRange, graceEpisodes int) bool {
	if c.IsContiguousRange(r) {
		return true
	}
	pts := c.ExpandTargetPointsWithGrace(r, graceEpisodes)
	if len(pts) == 0 {
		return false
	}
	existing := make([]EpisodePoint, 0, len(pts))
	gracePts := make([]EpisodePoint, 0)
	for _, pt := range pts {
		if c.ContainsPoint(pt) {
			existing = append(existing, pt)
		} else if c.IsLatestSeasonGracePoint(pt, graceEpisodes) {
			gracePts = append(gracePts, pt)
		} else {
			return false
		}
	}
	// 纯宽限区连续集（如周更新番刚播出的最新季单集 S02E13）应合法放行
	if len(existing) == 0 {
		if len(gracePts) == 0 {
			return false
		}
		for i := 1; i < len(gracePts); i++ {
			if gracePts[i].Season != gracePts[i-1].Season || gracePts[i].Episode != gracePts[i-1].Episode+1 {
				return false
			}
		}
		return true
	}
	if !c.IsContiguousRange(EpisodeRange{Begin: existing[0], End: existing[len(existing)-1]}) {
		return false
	}
	if len(gracePts) > 0 {
		// 宽限点必须紧接在最新季最后已知集之后连续延伸
		lastExisting := existing[len(existing)-1]
		if gracePts[0].Season != lastExisting.Season || gracePts[0].Episode != lastExisting.Episode+1 {
			return false
		}
		for i := 1; i < len(gracePts); i++ {
			if gracePts[i].Season != gracePts[i-1].Season || gracePts[i].Episode != gracePts[i-1].Episode+1 {
				return false
			}
		}
	}
	return true
}

func (c ShowContext) ProductionCycleForRange(r EpisodeRange) *ProductionCycle {
	bAbs, okB := c.PointToAbsolute[r.Begin]
	eAbs, okE := c.PointToAbsolute[r.End]
	if !okB || !okE {
		return nil
	}
	for i := range c.ProductionCycles {
		cy := &c.ProductionCycles[i]
		if cy.StartAbsolute <= bAbs && eAbs <= cy.EndAbsolute {
			return cy
		}
	}
	return nil
}

func (c ShowContext) LatestAvailableCycle(releaseDate *time.Time) *ProductionCycle {
	if releaseDate == nil {
		return nil
	}
	rd := dateOnly(*releaseDate)
	var latest *ProductionCycle
	for i := range c.ProductionCycles {
		cy := &c.ProductionCycles[i]
		if cy.StartDate == nil {
			continue
		}
		if !dateOnly(*cy.StartDate).After(rd) {
			latest = cy
		} else {
			break
		}
	}
	return latest
}

// BuildSegments 将跨季目标范围转为结构化 Segments（同季返回 nil，交由标量字段表达）。
func (c ShowContext) BuildSegments(r EpisodeRange, graceEpisodes int) []pluginsdk.EpisodeRemapSegment {
	if !r.Valid() || r.IsSameSeason() {
		return nil
	}
	pts := c.ExpandTargetPointsWithGrace(r, graceEpisodes)
	if len(pts) == 0 {
		return nil
	}
	bySeason := make(map[int][]int)
	var sOrder []int
	for _, pt := range pts {
		if _, exists := bySeason[pt.Season]; !exists {
			sOrder = append(sOrder, pt.Season)
		}
		bySeason[pt.Season] = append(bySeason[pt.Season], pt.Episode)
	}
	sort.Ints(sOrder)
	out := make([]pluginsdk.EpisodeRemapSegment, 0, len(sOrder))
	for _, s := range sOrder {
		out = append(out, pluginsdk.EpisodeRemapSegment{
			Season:   s,
			Episodes: sanitizePositiveSorted(bySeason[s]),
		})
	}
	return out
}

// AdjustmentCandidate 表示单个策略生成的候选调整目标。
type AdjustmentCandidate struct {
	OriginalRange           EpisodeRange `json:"original_range"`
	TargetRange             EpisodeRange `json:"target_range"`
	Strategy                string       `json:"strategy"`
	StrategyName            string       `json:"strategy_name"`
	AllowLengthChange       bool         `json:"allow_length_change,omitempty"`
	RequiresProductionCycle bool         `json:"requires_production_cycle,omitempty"`
	CompleteExplicit        bool         `json:"complete_explicit,omitempty"`
	WindowConflict          string       `json:"window_conflict,omitempty"`
	WindowExactMatch        bool         `json:"window_exact_match,omitempty"`
	Reason                  string       `json:"reason"`
	RejectedReason          string       `json:"rejected_reason,omitempty"`
}

func (a AdjustmentCandidate) Changed() bool {
	return a.OriginalRange != a.TargetRange
}

// RangeDecision 是 6 级级联引擎的最终决策输出（含完整审计轨迹，供日志与演练沙盒使用）。
type RangeDecision struct {
	OriginalRange EpisodeRange                    `json:"original_range"`
	FinalRange    EpisodeRange                    `json:"final_range"`
	Changed       bool                            `json:"changed"`
	Skipped       bool                            `json:"skipped"`
	Strategy      string                          `json:"strategy"`
	StrategyName  string                          `json:"strategy_name"`
	Reason        string                          `json:"reason"`
	Segments      []pluginsdk.EpisodeRemapSegment `json:"segments,omitempty"`
	Rejected      []AdjustmentCandidate           `json:"rejected,omitempty"`
}

// RangeDecisionEngine 实现 6 级级联与统一硬约束门控的番剧季集决策引擎。
type RangeDecisionEngine struct {
	GraceEpisodes        int
	AssumeSeasonByWindow bool
}

func NewRangeDecisionEngine(graceEpisodes int, assumeSeasonByWindow bool) *RangeDecisionEngine {
	if graceEpisodes < 0 {
		graceEpisodes = 0
	}
	return &RangeDecisionEngine{
		GraceEpisodes:        graceEpisodes,
		AssumeSeasonByWindow: assumeSeasonByWindow,
	}
}

// Decide 按固定级联顺序逐策略评估候选，首个产生唯一合法目标的策略立即胜出；歧义或冲突一律保守保持原范围。
func (e *RangeDecisionEngine) Decide(release ReleaseInfo, ctx ShowContext) RangeDecision {
	orig := release.ParsedRange
	if !orig.Valid() {
		return RangeDecision{
			OriginalRange: orig,
			FinalRange:    orig,
			Skipped:       true,
			Reason:        "原始季集范围无效，跳过修正",
		}
	}

	var rejected []AdjustmentCandidate
	for _, strategy := range cascadeStrategyOrder {
		cands := e.generateCandidates(strategy, release, ctx)
		if len(cands) == 0 {
			continue
		}
		var accepted []AdjustmentCandidate
		for _, cand := range cands {
			if rej := e.evaluateCandidate(release, ctx, cand); rej != "" {
				cand.RejectedReason = rej
				rejected = append(rejected, cand)
				continue
			}
			accepted = append(accepted, cand)
		}
		if len(accepted) == 0 {
			continue
		}

		// 若同一策略产生多个不同的合法目标，判定为歧义，保守保持原始范围
		uniqTargets := make(map[EpisodeRange]struct{}, len(accepted))
		var targetLabels []string
		for _, cand := range accepted {
			if _, seen := uniqTargets[cand.TargetRange]; !seen {
				uniqTargets[cand.TargetRange] = struct{}{}
				targetLabels = append(targetLabels, cand.TargetRange.Format())
			}
		}
		if len(uniqTargets) > 1 {
			sort.Strings(targetLabels)
			return RangeDecision{
				OriginalRange: orig,
				FinalRange:    orig,
				Changed:       false,
				Strategy:      StrategyKeepOriginal,
				StrategyName:  "保留原始范围",
				Reason: fmt.Sprintf(
					"保持原始范围 %s：相对集号 E%02d 同时对应 %s，目标不唯一。",
					orig.Format(), orig.Begin.Episode, strings.Join(targetLabels, "、"),
				),
				Rejected: rejected,
			}
		}

		chosen := accepted[0]
		changed := chosen.Changed()
		reason := e.buildAcceptReason(chosen, rejected, release, ctx)
		var segs []pluginsdk.EpisodeRemapSegment
		if changed {
			segs = ctx.BuildSegments(chosen.TargetRange, e.GraceEpisodes)
		}
		return RangeDecision{
			OriginalRange: orig,
			FinalRange:    chosen.TargetRange,
			Changed:       changed,
			Strategy:      chosen.Strategy,
			StrategyName:  chosen.StrategyName,
			Reason:        reason,
			Segments:      segs,
			Rejected:      rejected,
		}
	}

	return RangeDecision{
		OriginalRange: orig,
		FinalRange:    orig,
		Changed:       false,
		Strategy:      StrategyKeepOriginal,
		StrategyName:  "保留原始范围",
		Reason:        e.buildFallbackReason(orig, rejected, release, ctx),
		Rejected:      rejected,
	}
}

func (e *RangeDecisionEngine) generateCandidates(strategy string, release ReleaseInfo, ctx ShowContext) []AdjustmentCandidate {
	orig := release.ParsedRange
	switch strategy {
	case StrategyExplicitMapping:
		return e.genExplicitMapping(release, orig, ctx)
	case StrategyNormalizeEpisodeRange:
		return e.genNormalizeRange(release, orig, ctx)
	case StrategySeasonByWindow:
		return e.genSeasonByWindow(release, ctx)
	case StrategyAbsoluteEpisode:
		return e.genAbsoluteEpisode(orig, ctx)
	case StrategyProductionCycle:
		return e.genProductionCycle(release, ctx)
	case StrategyKeepOriginal:
		return []AdjustmentCandidate{{
			OriginalRange: orig,
			TargetRange:   orig,
			Strategy:      StrategyKeepOriginal,
			StrategyName:  "保留原始范围",
			Reason:        "保留解析得到的原始范围",
		}}
	default:
		return nil
	}
}

func (e *RangeDecisionEngine) genExplicitMapping(release ReleaseInfo, orig EpisodeRange, ctx ShowContext) []AdjustmentCandidate {
	length, okLen := orig.IntraSeasonLength()
	if !okLen || len(ctx.ExplicitMapping) == 0 {
		return nil
	}
	mappedBegin, ok := ctx.ExplicitMapping[orig.Begin]
	if !ok {
		return nil
	}
	pts := orig.ExpandSameSeasonPoints()
	complete := true
	for _, pt := range pts {
		if _, hit := ctx.ExplicitMapping[pt]; !hit {
			complete = false
			break
		}
	}
	var mappedEnd EpisodePoint
	if complete {
		mappedEnd = ctx.ExplicitMapping[orig.End]
		if mappedEnd.Less(mappedBegin) {
			return nil
		}
	} else {
		mappedEnd = EpisodePoint{Season: mappedBegin.Season, Episode: mappedBegin.Episode + length - 1}
	}
	target := EpisodeRange{Begin: mappedBegin, End: mappedEnd}
	// 当启用按播出窗口推季号且资源落入 S01 非合集短范围时，纯恒等映射（S01E02 -> S01E02）
	// 不应提前终结级联，放行给后续 StrategySeasonByWindow 结合发布时间判断是否属于 S02+。
	if e.AssumeSeasonByWindow &&
		target == orig &&
		orig.IsSameSeason() &&
		orig.Begin.Season == 1 &&
		release.PublishDate != nil &&
		!looksLikeBatchRelease(orig, release) {
		return nil
	}
	reason := "命中起点映射，按范围长度推导终点"
	if complete {
		reason = "命中完整逐集映射"
	}
	return []AdjustmentCandidate{{
		OriginalRange:    orig,
		TargetRange:      target,
		Strategy:         StrategyExplicitMapping,
		StrategyName:     "显式逐集映射",
		CompleteExplicit: complete,
		Reason:           reason,
	}}
}

func (e *RangeDecisionEngine) genNormalizeRange(release ReleaseInfo, orig EpisodeRange, ctx ShowContext) []AdjustmentCandidate {
	if orig.IsSingle() || !orig.IsSameSeason() {
		return nil
	}
	// 防止将正常的第二季合集包（含合集关键字，或末集在目标季内真实存在如 S01=11/S02=12 时的 S02E01-E12）误坍缩为单集
	if hasBatchKeyword(release) || ctx.ContainsPoint(orig.End) {
		return nil
	}
	if beginAbs, ok := ctx.PointToAbsolute[orig.Begin]; ok && beginAbs == orig.End.Episode {
		target := EpisodeRange{Begin: orig.Begin, End: orig.Begin}
		return []AdjustmentCandidate{{
			OriginalRange:     orig,
			TargetRange:       target,
			Strategy:          StrategyNormalizeEpisodeRange,
			StrategyName:      "归一化集数范围",
			AllowLengthChange: true,
			Reason:            fmt.Sprintf("根据累计集序收敛重复范围 %s → %s", orig.Format(), target.Format()),
		}}
	}
	return nil
}

func (e *RangeDecisionEngine) genSeasonByWindow(release ReleaseInfo, ctx ShowContext) []AdjustmentCandidate {
	orig := release.ParsedRange
	if !e.AssumeSeasonByWindow || !orig.IsSameSeason() || orig.Begin.Season != 1 || release.PublishDate == nil {
		return nil
	}
	if looksLikeBatchRelease(orig, release) {
		return nil
	}
	matchedCycle, exact := findCycleByReleaseDate(release.PublishDate, ctx)
	if matchedCycle == nil || len(matchedCycle.Points) == 0 {
		return nil
	}
	targetSeason := matchedCycle.Points[0].Season
	if targetSeason == orig.Begin.Season {
		return nil
	}
	// 强制要求目标季具备逐集播出日期（与原版一致，无逐集日历不盲目凭季首播日改季）
	if !ctx.SeasonHasAirDates(targetSeason) {
		return nil
	}
	targetRange := EpisodeRange{
		Begin: EpisodePoint{Season: targetSeason, Episode: orig.Begin.Episode},
		End:   EpisodePoint{Season: targetSeason, Episode: orig.End.Episode},
	}
	// 校验目标范围归属当前命中的制作周期（避免 Split-Cour 的 Cour 2 误落入半年前的 Cour 1）
	targetCycle := ctx.ProductionCycleForRange(targetRange)
	if targetCycle == nil || targetCycle.CycleID != matchedCycle.CycleID {
		return nil
	}
	targetPts := ctx.ExpandTargetPoints(targetRange)
	if len(targetPts) == 0 {
		return nil
	}
	for _, pt := range targetPts {
		if !ctx.ContainsPoint(pt) {
			return nil
		}
	}
	// 逐集校验播出日期反证：允许 1 天 UTC/JST 时区容差，目标集播出日早于发布日+1天才放行
	var windowConflict string
	rd := dateOnly(*release.PublishDate)
	for _, pt := range targetPts {
		if airD, ok := ctx.EpisodeAirDates[pt]; ok && airD.AddDate(0, 0, -1).After(rd) {
			windowConflict = fmt.Sprintf(
				"推断目标 %s 的播出日期 %s 晚于资源发布时间 %s",
				pt.Format(), airD.Format("2006-01-02"), rd.Format("2006-01-02"),
			)
			break
		}
	}
	reason := "发布时间接近最新可用播出窗口，按同集号推断季号"
	if exact {
		reason = "发布时间命中目标季播出窗口，按同集号推断季号"
	}
	return []AdjustmentCandidate{{
		OriginalRange:           orig,
		TargetRange:             targetRange,
		Strategy:                StrategySeasonByWindow,
		StrategyName:            "按播出窗口推断季号",
		RequiresProductionCycle: true,
		WindowConflict:          windowConflict,
		WindowExactMatch:        exact,
		Reason:                  reason,
	}}
}

func (e *RangeDecisionEngine) genAbsoluteEpisode(orig EpisodeRange, ctx ShowContext) []AdjustmentCandidate {
	length, okLen := orig.IntraSeasonLength()
	if !okLen {
		return nil
	}
	knownMax := ctx.KnownMaxEpisode(orig.Begin.Season)
	if knownMax <= 0 || orig.Begin.Episode <= knownMax {
		return nil
	}
	// 非首季且落入最新季宽限区时（如 S02 刚更新第 13 集、TMDB 滞后仅录到 12 集），
	// 保守保留原坐标，绝不按绝对集数倒映回 S02E01 或更早季。
	if orig.Begin.Season > 1 && ctx.IsLatestSeasonGracePoint(orig.Begin, e.GraceEpisodes) {
		return nil
	}
	beginAbs := orig.Begin.Episode
	endAbs := beginAbs + length - 1
	targetBegin, okB := ctx.AbsoluteToPoint[beginAbs]
	targetEnd, okE := ctx.AbsoluteToPoint[endAbs]
	if !okB || !okE {
		return nil
	}
	// 禁止向更早季倒退（例如 S02E13 绝不允许倒映回 S01E13）
	if targetBegin.Season < orig.Begin.Season {
		return nil
	}
	return []AdjustmentCandidate{{
		OriginalRange: orig,
		TargetRange:   EpisodeRange{Begin: targetBegin, End: targetEnd},
		Strategy:      StrategyAbsoluteEpisode,
		StrategyName:  "累计集数定位",
		Reason:        fmt.Sprintf("原始集号超过 S%02d 已知上限 E%02d，按全作累计集序定位", orig.Begin.Season, knownMax),
	}}
}

func (e *RangeDecisionEngine) genProductionCycle(release ReleaseInfo, ctx ShowContext) []AdjustmentCandidate {
	orig := release.ParsedRange
	length, okLen := orig.IntraSeasonLength()
	if !okLen {
		return nil
	}
	// 原范围各点均已存在时，不做无依据的周期猜测
	origPts := ctx.ExpandTargetPoints(orig)
	if len(origPts) > 0 {
		allExist := true
		for _, pt := range origPts {
			if !ctx.ContainsPoint(pt) {
				allExist = false
				break
			}
		}
		if allExist {
			return nil
		}
	}
	// 若作品未切分出多个制作周期（仅有 1 个从 S01E01 起始的默认周期），
	// 严禁将缺失的高季号（如未建季的 S02E04+）强行映射回第一季同集号 S01E04。
	if len(ctx.ProductionCycles) <= 1 {
		return nil
	}

	beginIdx := orig.Begin.Episode
	endIdx := beginIdx + length - 1
	eligible := ctx.ProductionCycles
	if release.PublishDate != nil {
		if matched, _ := findCycleByReleaseDate(release.PublishDate, ctx); matched != nil {
			eligible = []ProductionCycle{*matched}
		}
	}
	var out []AdjustmentCandidate
	for _, cy := range eligible {
		// 高季号（S02+）不应在制作周期策略下被静默回退到起始于绝对第 1 集的首周期
		if orig.Begin.Season > 1 && cy.StartAbsolute == 1 && cy.Season == 1 {
			continue
		}
		if beginIdx < 1 || endIdx > len(cy.Points) {
			continue
		}
		slicePts := cy.Points[beginIdx-1 : endIdx]
		out = append(out, AdjustmentCandidate{
			OriginalRange:           orig,
			TargetRange:             EpisodeRange{Begin: slicePts[0], End: slicePts[len(slicePts)-1]},
			Strategy:                StrategyProductionCycle,
			StrategyName:            "制作周期定位",
			RequiresProductionCycle: true,
			Reason:                  fmt.Sprintf("按制作周期 #%d 的相对集序生成范围", cy.CycleID),
		})
	}
	return out
}

func (e *RangeDecisionEngine) evaluateCandidate(release ReleaseInfo, ctx ShowContext, cand AdjustmentCandidate) string {
	// 1. 统一硬约束检查
	if rej := e.checkHardConstraints(release, ctx, cand); rej != "" {
		return rej
	}
	// 2. 显式映射一致性检查（非 keep_original 策略不得违背显式映射；
	//    对 season_by_window 放行源点本身为恒等映射的情形，避免规则表 S01 恒等项阻断窗口推季）
	if cand.Strategy != StrategyKeepOriginal && len(ctx.ExplicitMapping) > 0 {
		if conflict := checkExplicitMappingConflict(ctx, cand, cand.Strategy == StrategySeasonByWindow); conflict != "" {
			return conflict
		}
	}
	if !cand.Changed() {
		return ""
	}
	// 3. 播出窗口专用冲突检查
	if cand.Strategy == StrategySeasonByWindow {
		if cand.WindowConflict != "" {
			return cand.WindowConflict
		}
		cy := ctx.ProductionCycleForRange(cand.TargetRange)
		if titleYearSignal(release, cy) < 0 && releaseDateSignal(release, ctx, cy) < 0 {
			return fmt.Sprintf("目标 %s 的播出窗口与标题年份(%d)和发布时间均冲突", cand.TargetRange.Format(), release.Year)
		}
		return ""
	}
	// 4. 通用反证检查
	return e.checkContradictions(release, ctx, cand)
}

func (e *RangeDecisionEngine) checkHardConstraints(release ReleaseInfo, ctx ShowContext, cand AdjustmentCandidate) string {
	target := cand.TargetRange
	if !target.Valid() {
		return fmt.Sprintf("目标范围非法或逆序: %s", target.Format())
	}
	if !cand.AllowLengthChange {
		origLen, okO := ctx.RangeLength(cand.OriginalRange)
		targetLen, okT := ctx.RangeLength(target)
		if !okO || !okT {
			return fmt.Sprintf("无法可靠计算范围长度: 原始=%s 目标=%s", cand.OriginalRange.Format(), target.Format())
		}
		if origLen != targetLen {
			return fmt.Sprintf("输入输出范围长度不一致: 原始=%s(%d集) 目标=%s(%d集)", cand.OriginalRange.Format(), origLen, target.Format(), targetLen)
		}
	}
	if len(ctx.ExistingPoints) > 0 {
		for _, pt := range ctx.ExpandTargetPointsWithGrace(target, e.GraceEpisodes) {
			if ctx.ContainsPoint(pt) || ctx.IsLatestSeasonGracePoint(pt, e.GraceEpisodes) {
				continue
			}
			return fmt.Sprintf("目标范围包含不存在的季集点: 目标=%s，缺失=%s（宽限=%d）", target.Format(), pt.Format(), e.GraceEpisodes)
		}
		if !ctx.IsContiguousWithGrace(target, e.GraceEpisodes) {
			return fmt.Sprintf("目标范围在累计集序上不连续: %s", target.Format())
		}
	} else if cand.Strategy != StrategyExplicitMapping && cand.Strategy != StrategyKeepOriginal {
		return "缺少作品季集拓扑，无法验证推断目标"
	}

	cy := ctx.ProductionCycleForRange(target)
	if cand.RequiresProductionCycle && cy == nil {
		return fmt.Sprintf("制作周期候选未完整落入已知周期: %s", target.Format())
	}
	if release.PublishDate != nil && cy != nil && cy.StartDate != nil {
		// 至少留 1 天时区容差（应对 JST 凌晨首播与 UTC 日期差 1 天）
		graceDays := e.GraceEpisodes * 7
		if graceDays < 1 {
			graceDays = 1
		}
		minAllowed := dateOnly(*cy.StartDate).AddDate(0, 0, -graceDays)
		if dateOnly(*release.PublishDate).Before(minAllowed) {
			return fmt.Sprintf(
				"目标周期开播日(%s)显著晚于资源发布时间(%s)",
				cy.StartDate.Format("2006-01-02"), release.PublishDate.Format("2006-01-02"),
			)
		}
	}
	return ""
}

func (e *RangeDecisionEngine) checkContradictions(release ReleaseInfo, ctx ShowContext, cand AdjustmentCandidate) string {
	cy := ctx.ProductionCycleForRange(cand.TargetRange)
	if titleYearSignal(release, cy) < 0 && releaseDateSignal(release, ctx, cy) < 0 {
		return "标题年份与发布时间均与目标周期冲突，拒绝改写"
	}
	if (cand.Strategy == StrategyAbsoluteEpisode || cand.Strategy == StrategyProductionCycle) &&
		!ctx.ContainsPoint(cand.OriginalRange.Begin) &&
		cand.OriginalRange.Begin.Episode <= 3 &&
		len(ctx.ExplicitMapping) == 0 {
		return "缺失季低位集号在无显式映射时不允许强行重映射"
	}
	if cand.TargetRange.IsSameSeason() {
		knownMax := ctx.KnownMaxEpisode(cand.TargetRange.Begin.Season)
		if knownMax > 0 && cand.TargetRange.End.Episode > knownMax {
			exceed := cand.TargetRange.End.Episode - knownMax
			if !ctx.IsLatestSeasonGracePoint(cand.TargetRange.End, e.GraceEpisodes) {
				if ctx.CountFinalized {
					return fmt.Sprintf("作品已完结，候选结束集号 E%02d 超出已知上限 E%02d", cand.TargetRange.End.Episode, knownMax)
				}
				if exceed > e.GraceEpisodes*2 {
					return fmt.Sprintf("候选结束集号 E%02d 大幅超出已知上限 E%02d（超出 %d 集）", cand.TargetRange.End.Episode, knownMax, exceed)
				}
			}
		}
	}
	return ""
}

func checkExplicitMappingConflict(ctx ShowContext, cand AdjustmentCandidate, allowIdentitySource bool) string {
	orig := cand.OriginalRange
	target := cand.TargetRange
	if !orig.IsSameSeason() {
		return ""
	}
	var targetPts []EpisodePoint
	if !target.IsSameSeason() {
		targetPts = ctx.ExpandTargetPoints(target)
	}
	for offset, srcPt := range orig.ExpandSameSeasonPoints() {
		mapped, ok := ctx.ExplicitMapping[srcPt]
		if !ok {
			continue
		}
		if allowIdentitySource && mapped == srcPt {
			continue
		}
		var matches bool
		if target.IsSameSeason() {
			matches = mapped.Season == target.Begin.Season &&
				mapped.Episode == target.Begin.Episode+offset &&
				mapped.Episode <= target.End.Episode
		} else {
			matches = offset < len(targetPts) && mapped == targetPts[offset]
		}
		if !matches {
			return fmt.Sprintf("候选目标 %s 与显式映射冲突：%s 应映射为 %s", target.Format(), srcPt.Format(), mapped.Format())
		}
	}
	return ""
}

func (e *RangeDecisionEngine) buildAcceptReason(cand AdjustmentCandidate, rejected []AdjustmentCandidate, release ReleaseInfo, ctx ShowContext) string {
	if !cand.Changed() {
		for _, r := range rejected {
			if r.WindowConflict != "" {
				return fmt.Sprintf("保持原始范围 %s：%s。", cand.OriginalRange.Format(), r.WindowConflict)
			}
		}
		if ctx.IsContiguousRange(cand.OriginalRange) {
			return fmt.Sprintf("保持原始范围 %s：原始范围已在当前上下文中连续存在，未发现更强改写依据。", cand.OriginalRange.Format())
		}
		return fmt.Sprintf("保持原始范围 %s：原始范围通过上下文校验。", cand.OriginalRange.Format())
	}
	switch cand.Strategy {
	case StrategyExplicitMapping:
		kind := "起点"
		if cand.CompleteExplicit {
			kind = "完整"
		}
		dir := "分季"
		if ctx.Direction == RemapDirectionMerge {
			dir = "合并"
		}
		return fmt.Sprintf("按%s%s映射改写：%s → %s。", kind, dir, cand.OriginalRange.Format(), cand.TargetRange.Format())
	case StrategySeasonByWindow:
		matchTxt := "接近最新可用播出窗口"
		if cand.WindowExactMatch {
			matchTxt = "命中目标季播出窗口"
		}
		dateTxt := ""
		if release.PublishDate != nil {
			dateTxt = "发布时间 " + release.PublishDate.Format("2006-01-02") + " "
		}
		return fmt.Sprintf("按播出窗口改写：%s%s，%s → %s。", dateTxt, matchTxt, cand.OriginalRange.Format(), cand.TargetRange.Format())
	case StrategyAbsoluteEpisode:
		knownMax := ctx.KnownMaxEpisode(cand.OriginalRange.Begin.Season)
		return fmt.Sprintf(
			"按累计集数改写：E%02d 超过 S%02d 已知上限 E%02d，累计集序定位为 %s。",
			cand.OriginalRange.Begin.Episode, cand.OriginalRange.Begin.Season, knownMax, cand.TargetRange.Format(),
		)
	case StrategyProductionCycle:
		return fmt.Sprintf("按制作周期改写：相对集号 E%02d 唯一定位为 %s。", cand.OriginalRange.Begin.Episode, cand.TargetRange.Format())
	case StrategyNormalizeEpisodeRange:
		return fmt.Sprintf("按范围归一化改写：%s 收敛为 %s。", cand.OriginalRange.Format(), cand.TargetRange.Format())
	default:
		return fmt.Sprintf("按%s改写：%s → %s。", cand.StrategyName, cand.OriginalRange.Format(), cand.TargetRange.Format())
	}
}

func (e *RangeDecisionEngine) buildFallbackReason(orig EpisodeRange, rejected []AdjustmentCandidate, release ReleaseInfo, ctx ShowContext) string {
	for _, r := range rejected {
		if r.WindowConflict != "" {
			return fmt.Sprintf("保持原始范围 %s：%s。", orig.Format(), r.WindowConflict)
		}
	}
	if ctx.IsContiguousRange(orig) {
		return fmt.Sprintf("保持原始范围 %s：原始范围已在当前上下文中连续存在。", orig.Format())
	}
	if len(rejected) > 0 && rejected[0].RejectedReason != "" {
		return fmt.Sprintf("保持原始范围 %s：候选 %s 被拒绝（%s）。", orig.Format(), rejected[0].TargetRange.Format(), rejected[0].RejectedReason)
	}
	if e.AssumeSeasonByWindow && release.PublishDate == nil {
		return fmt.Sprintf("保持原始范围 %s：未命中映射且缺少发布时间。", orig.Format())
	}
	return fmt.Sprintf("保持原始范围 %s：未形成唯一改写目标。", orig.Format())
}

func hasBatchKeyword(release ReleaseInfo) bool {
	low := strings.ToLower(release.Title + " " + release.Subtitle)
	for _, marker := range []string{"complete", "batch", "合集", "全集", "bluray", "bdrip", "[bd]", ".bd."} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func looksLikeBatchRelease(r EpisodeRange, release ReleaseInfo) bool {
	if hasBatchKeyword(release) {
		return true
	}
	if !r.IsSameSeason() {
		return true
	}
	if l, ok := r.IntraSeasonLength(); ok && l >= 6 {
		return true
	}
	return false
}

func titleYearSignal(release ReleaseInfo, cy *ProductionCycle) int {
	if release.Year <= 0 || cy == nil || cy.StartDate == nil {
		return 0
	}
	if release.Year == cy.StartDate.Year() {
		return 1
	}
	return -1
}

func releaseDateSignal(release ReleaseInfo, ctx ShowContext, cy *ProductionCycle) int {
	if release.PublishDate == nil || cy == nil {
		return 0
	}
	if cy.ContainsDate(release.PublishDate) {
		return 1
	}
	latest := ctx.LatestAvailableCycle(release.PublishDate)
	if latest == nil {
		return 0
	}
	if latest.CycleID == cy.CycleID {
		return 1
	}
	return -1
}

func findCycleByReleaseDate(releaseDate *time.Time, ctx ShowContext) (*ProductionCycle, bool) {
	if releaseDate == nil {
		return nil, false
	}
	for i := range ctx.ProductionCycles {
		if ctx.ProductionCycles[i].ContainsDate(releaseDate) {
			return &ctx.ProductionCycles[i], true
		}
	}
	return ctx.LatestAvailableCycle(releaseDate), false
}

func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// ParseFlexibleDate 解析多种常见发布日期或播出日期字符串为 UTC 日期。
func ParseFlexibleDate(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	layouts := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02",
		time.RFC1123,
		time.RFC1123Z,
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			d := dateOnly(t)
			return &d
		}
	}
	if len(s) >= 10 {
		if t, err := time.Parse("2006-01-02", s[:10]); err == nil {
			d := dateOnly(t)
			return &d
		}
	}
	return nil
}

// ParseEpisodeRangeFromRemapItem 从宿主下发的 EpisodeRemapItem 提取正整数连续季集范围。
// 严格拒绝任何特别篇 S00 / E00 或含非正数的列表，以及超限集数跨度，避免把特别篇伪装成 S01 正片。
func ParseEpisodeRangeFromRemapItem(item pluginsdk.EpisodeRemapItem) (EpisodeRange, bool) {
	// 1. 优先拦截特别篇 S00 与非法季号
	if item.BeginSeason != nil && *item.BeginSeason <= 0 {
		return EpisodeRange{}, false
	}
	if item.EndSeason != nil && *item.EndSeason <= 0 {
		return EpisodeRange{}, false
	}
	for _, s := range item.SeasonList {
		if s <= 0 {
			return EpisodeRange{}, false
		}
	}
	// 2. 拦截 E00 与非法集号
	if item.BeginEpisode != nil && *item.BeginEpisode <= 0 {
		return EpisodeRange{}, false
	}
	if item.EndEpisode != nil && *item.EndEpisode <= 0 {
		return EpisodeRange{}, false
	}
	for _, ep := range item.EpisodeList {
		if ep <= 0 {
			return EpisodeRange{}, false
		}
	}

	var beginEp, endEp int
	if len(item.EpisodeList) > 0 {
		eps := sanitizePositiveSorted(item.EpisodeList)
		if len(eps) == 0 || len(eps) > maxRemapEpisodeSpan {
			return EpisodeRange{}, false
		}
		for i := 1; i < len(eps); i++ {
			if eps[i] != eps[i-1]+1 {
				return EpisodeRange{}, false
			}
		}
		beginEp, endEp = eps[0], eps[len(eps)-1]
	} else if item.BeginEpisode != nil && *item.BeginEpisode >= 1 {
		beginEp = *item.BeginEpisode
		endEp = beginEp
		if item.EndEpisode != nil && *item.EndEpisode >= beginEp {
			endEp = *item.EndEpisode
		}
		if endEp-beginEp+1 > maxRemapEpisodeSpan {
			return EpisodeRange{}, false
		}
	} else {
		return EpisodeRange{}, false
	}

	beginSeason, endSeason := 1, 1
	if len(item.SeasonList) > 0 {
		seasons := sanitizePositiveSorted(item.SeasonList)
		if len(seasons) == 0 {
			return EpisodeRange{}, false
		}
		beginSeason, endSeason = seasons[0], seasons[len(seasons)-1]
	} else if item.BeginSeason != nil && *item.BeginSeason >= 1 {
		beginSeason = *item.BeginSeason
		endSeason = beginSeason
		if item.EndSeason != nil && *item.EndSeason >= beginSeason {
			endSeason = *item.EndSeason
		}
	}

	r := EpisodeRange{
		Begin: EpisodePoint{Season: beginSeason, Episode: beginEp},
		End:   EpisodePoint{Season: endSeason, Episode: endEp},
	}
	return r, r.Valid()
}

// ParseYearInt 从年份字符串提取合理年份整数。
func ParseYearInt(raw string) int {
	s := strings.TrimSpace(raw)
	if len(s) >= 4 {
		s = s[:4]
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1900 || n > 2100 {
		return 0
	}
	return n
}
