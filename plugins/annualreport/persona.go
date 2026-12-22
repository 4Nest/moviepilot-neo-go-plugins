package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func formatBytesHuman(b int64) (val, unit string) {
	if b <= 0 {
		return "0", "GB"
	}
	const (
		gb = float64(1 << 30)
		tb = float64(1 << 40)
	)
	fb := float64(b)
	if fb >= tb {
		return fmt.Sprintf("%.2f", fb/tb), "TB"
	}
	if fb >= 100*gb {
		return fmt.Sprintf("%.0f", fb/gb), "GB"
	}
	return fmt.Sprintf("%.1f", fb/gb), "GB"
}

func formatHoursHuman(seconds int64) string {
	if seconds <= 0 {
		return "0"
	}
	hrs := float64(seconds) / 3600.0
	if hrs >= 100 {
		return fmt.Sprintf("%.1f", hrs)
	}
	return fmt.Sprintf("%.1f", math.Max(0.1, hrs))
}

func formatIntComma(n int64) string {
	if n < 0 {
		return "-" + formatIntComma(-n)
	}
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var out []byte
	rem := len(s) % 3
	if rem > 0 {
		out = append(out, s[:rem]...)
		if len(s) > rem {
			out = append(out, ',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		out = append(out, s[i:i+3]...)
		if i+3 < len(s) {
			out = append(out, ',')
		}
	}
	return string(out)
}

// deriveMoviePilotPersona 基于 MoviePilot 自动化入库、洗版、STRM 与 PT 指标确定性推导自动化人格。
func deriveMoviePilotPersona(mp *pluginsdk.MPAnnualStatsResponse, isMember bool) PersonaVerdict {
	if mp == nil {
		return PersonaVerdict{
			Code:    "mp_curator",
			Title:   "光影自动化序章者",
			Badges:  []string{"静默值守", "智能识别"},
			Summary: "自动化管线已就位，静候第一缕银幕胶片归档入仓。",
		}
	}
	var (
		transfers int
		strmTotal int
		doviPct   float64
		washCnt   int
		netUpTB   float64
		subsDone  int
	)
	if mp.Transfer != nil {
		transfers = mp.Transfer.SuccessCount
	}
	if mp.CloudStrm != nil {
		strmTotal = mp.CloudStrm.TotalStrmFiles
		doviPct = mp.CloudStrm.FourKDoViPct
	}
	if mp.Download != nil {
		washCnt += mp.Download.WashGrabs
	}
	if mp.Subscribe != nil {
		washCnt += mp.Subscribe.BestVersionCount
		subsDone = mp.Subscribe.ArchivedInPeriod + mp.Subscribe.ActiveCount
	}
	if mp.Sites != nil && mp.Sites.NetUploadBytes > 0 {
		netUpTB = float64(mp.Sites.NetUploadBytes) / float64(1<<40)
	}

	var badges []string
	if doviPct >= 45 {
		badges = append(badges, fmt.Sprintf("4K/HDR %.0f%%", doviPct))
	}
	if washCnt >= 5 {
		badges = append(badges, fmt.Sprintf("洗版进阶 %d 次", washCnt))
	}
	if strmTotal >= 1000 {
		badges = append(badges, "多云零占盘")
	}
	if !isMember && netUpTB >= 5 {
		badges = append(badges, fmt.Sprintf("保种上传 +%.1fTB", netUpTB))
	}
	if len(badges) == 0 {
		badges = []string{"NeoLex 精准识别", "全自动归档"}
	}
	if len(badges) > 3 {
		badges = badges[:3]
	}

	if isMember {
		return PersonaVerdict{
			Code:   "mp_member_requester",
			Title:  "私人片单许愿策展人",
			Badges: badges,
			Summary: fmt.Sprintf("本周期发起与追踪 %d 部心仪剧目，累计触发 %s 次自动化归档交付，心想即达。",
				subsDone, formatIntComma(int64(transfers))),
		}
	}

	switch {
	case !isMember && netUpTB >= 15 && strmTotal >= 5000:
		return PersonaVerdict{
			Code:   "mp_interstellar_keeper",
			Title:  "星际粮仓总建筑师",
			Badges: badges,
			Summary: fmt.Sprintf("幕后静默完成 %s 次精准入库，守护 %s 份云端 STRM 典藏，并在星际网络贡献 %.1f TB 净上传。",
				formatIntComma(int64(transfers)), formatIntComma(int64(strmTotal)), netUpTB),
		}
	case doviPct >= 50 || washCnt >= 20:
		return PersonaVerdict{
			Code:   "mp_dovi_perfectionist",
			Title:  "杜比洗版完美主义者",
			Badges: badges,
			Summary: fmt.Sprintf("从首发入库到自动洗版替旧 %d 次，全库高规格 4K/HDR 覆盖率达 %.1f%%，绝不妥协每一帧动态范围。",
				washCnt, doviPct),
		}
	case strmTotal >= 2000:
		var strmSummary string
		if mp.CloudStrm.TotalPlayOK > 0 {
			strmSummary = fmt.Sprintf("将 %s 份云端母带化作轻盈的本地 STRM 索引，配合 Neo-Warp 302 直连累计起播 %s 次。",
				formatIntComma(int64(strmTotal)), formatIntComma(mp.CloudStrm.TotalPlayOK))
		} else if mp.CloudStrm.TotalRuntimeHours >= 10 {
			strmSummary = fmt.Sprintf("将 %s 份云端母带（总片长 %s 小时，4K / HDR 占比 %.1f%%）化作轻盈的本地 STRM 索引，万部典藏即刻待命而本地磁盘零负担。",
				formatIntComma(int64(strmTotal)), formatIntComma(int64(math.Round(mp.CloudStrm.TotalRuntimeHours))), doviPct)
		} else {
			strmSummary = fmt.Sprintf("将 %s 份云端母带化作轻盈的本地 STRM 索引（4K / HDR 高规格占比 %.1f%%），万部典藏随时就绪而本地磁盘零负担。",
				formatIntComma(int64(strmTotal)), doviPct)
		}
		return PersonaVerdict{
			Code:    "mp_cloud_architect",
			Title:   "云端零占盘策展家",
			Badges:  badges,
			Summary: strmSummary,
		}
	case transfers >= 300:
		return PersonaVerdict{
			Code:   "mp_auto_chronicler",
			Title:  "全天候追番执剑人",
			Badges: badges,
			Summary: fmt.Sprintf("全年在 %d 个活跃日持续自动运转，零人工干预完成 %s 次命名刮削与归档闭环。",
				mp.Transfer.ActiveDays, formatIntComma(int64(transfers))),
		}
	default:
		return PersonaVerdict{
			Code:   "mp_quiet_artisan",
			Title:  "高信噪比光影捕手",
			Badges: badges,
			Summary: fmt.Sprintf("克制选片、精准订阅，本周期完成 %s 次自动化入库与 %d 项追更闭环。",
				formatIntComma(int64(transfers)), subsDone),
		}
	}
}

// deriveEmbyPersona 基于 Emby 真实昼夜作息、直连率、剧集驻留与年代跨度确定性推导观影人格。
func deriveEmbyPersona(em *pluginsdk.EmbyAnnualStatsResponse) PersonaVerdict {
	if em == nil || !em.Configured || em.WatchOverview.TotalSessions == 0 {
		return PersonaVerdict{
			Code:    "emby_waiting",
			Title:   "暗房银幕候场人",
			Badges:  []string{"银幕待启", "无损就绪"},
			Summary: "放映机已预热完毕，本时间窗内暂未记录到 Emby 银幕点亮会话。",
		}
	}

	hrs := float64(em.WatchOverview.TotalWatchSeconds) / 3600.0
	nightPct := em.Circadian.NightOwlPct
	directPct := em.PlaybackTech.DirectRatePct
	span := em.Taste.SpanYears
	streak := em.WatchOverview.MaxStreakDays
	topTitle := ""
	var topHours float64
	if len(em.TopWorks) > 0 {
		topTitle = em.TopWorks[0].Title
		topHours = float64(em.TopWorks[0].WatchSeconds) / 3600.0
	}

	var badges []string
	if directPct >= 90 {
		badges = append(badges, fmt.Sprintf("%.1f%% 无损直放", directPct))
	}
	if nightPct >= 22 {
		badges = append(badges, fmt.Sprintf("深夜党 %.0f%%", nightPct))
	}
	if streak >= 5 {
		badges = append(badges, fmt.Sprintf("连刷 %d 天", streak))
	}
	if span >= 30 && len(badges) < 3 {
		badges = append(badges, fmt.Sprintf("横跨 %d 年影史", span))
	}
	if len(badges) == 0 {
		badges = []string{"沉浸完播", "私人放映室"}
	}
	if len(badges) > 3 {
		badges = badges[:3]
	}

	switch {
	case nightPct >= 28:
		return PersonaVerdict{
			Code:   "emby_midnight_watchman",
			Title:  "午夜银幕守夜人",
			Badges: badges,
			Summary: fmt.Sprintf("在 %d 个日子点亮银幕 %.1f 小时，%.1f%% 的故事发生在夜深人静的 23:00 之后，银幕是你的精神避风港。",
				em.WatchOverview.ActiveDays, hrs, nightPct),
		}
	case topHours >= 18 && topTitle != "":
		return PersonaVerdict{
			Code:   "emby_series_dweller",
			Title:  "长篇宇宙驻留家",
			Badges: badges,
			Summary: fmt.Sprintf("全年银幕驻留 %.1f 小时，其中为《%s》倾注 %.1f 小时深情陪伴，走过四季悲喜而不忍倍速。",
				hrs, topTitle, topHours),
		}
	case span >= 40:
		return PersonaVerdict{
			Code:   "emby_century_traveler",
			Title:  "跨世纪胶片旅人",
			Badges: badges,
			Summary: fmt.Sprintf("观影足迹横跨 %d 年影史（%d—%d），在 %d 部电影与 %d 部剧集中穿梭古典银盐与当代视效。",
				span, em.Taste.OldestYear, em.Taste.NewestYear, em.WatchOverview.UniqueMovies, em.WatchOverview.UniqueSeries),
		}
	case directPct >= 95 && hrs >= 40:
		return PersonaVerdict{
			Code:   "emby_direct_purist",
			Title:  "零转码原画鉴赏家",
			Badges: badges,
			Summary: fmt.Sprintf("累计 %s 次点播会话以 %.1f%% 无损直放达成，忠实还原导演监视器里的每一缕暗部光影。",
				formatIntComma(int64(em.WatchOverview.TotalSessions)), directPct),
		}
	default:
		quoteTarget := ""
		if topTitle != "" {
			quoteTarget = fmt.Sprintf("，与《%s》共度年度高光时刻", topTitle)
		}
		return PersonaVerdict{
			Code:   "emby_purist_viewer",
			Title:  "零倍速完播主义者",
			Badges: badges,
			Summary: fmt.Sprintf("在 %d 个夜晚从容入座，累计沉浸 %.1f 小时、点亮 %d 影 %d 剧%s。",
				em.WatchOverview.ActiveDays, hrs, em.WatchOverview.UniqueMovies, em.WatchOverview.UniqueSeries, quoteTarget),
		}
	}
}

// derivePlexPersona 基于 Plex 播放记录与 12 分区母带规格矩阵推导观影/策展人格。
func derivePlexPersona(px *pluginsdk.PlexAnnualStatsResponse) PersonaVerdict {
	if px == nil || !px.Configured {
		return PersonaVerdict{
			Code:    "plex_unconfigured",
			Title:   "典藏放映厅待接入",
			Badges:  []string{"Plex 未启用"},
			Summary: "当前宿主尚未接入启用的 Plex Media Server。",
		}
	}

	var badges []string
	if px.CodecMatrix.HEVCOrAV1Pct >= 40 {
		badges = append(badges, fmt.Sprintf("HEVC/AV1 %.0f%%", px.CodecMatrix.HEVCOrAV1Pct))
	}
	if px.CodecMatrix.PeakBitrateMbps >= 25 {
		badges = append(badges, fmt.Sprintf("峰值 %.1f Mbps", px.CodecMatrix.PeakBitrateMbps))
	}
	if px.LibrarySummary.SectionCount >= 4 {
		badges = append(badges, fmt.Sprintf("%d 大典藏分区", px.LibrarySummary.SectionCount))
	}
	if len(badges) == 0 {
		badges = []string{"母带策展", "海报美学"}
	}
	if len(badges) > 3 {
		badges = badges[:3]
	}

	if px.WatchOverview.TotalSessions > 0 {
		hrs := float64(px.WatchOverview.TotalWatchSeconds) / 3600.0
		topName := ""
		if len(px.TopWatched) > 0 {
			topName = px.TopWatched[0].Title
		}
		extra := ""
		if topName != "" {
			extra = fmt.Sprintf("，《%s》稳居年度点播榜首", topName)
		}
		return PersonaVerdict{
			Code:   "plex_master_projectionist",
			Title:  "母带级银幕放映师",
			Badges: badges,
			Summary: fmt.Sprintf("在 Plex 点亮 %d 场放映（累计 %.1f 小时）%s，横跨 %d 大分类馆藏与 %.1f Mbps 峰值母带画质。",
				px.WatchOverview.TotalSessions, hrs, extra, px.LibrarySummary.SectionCount, px.CodecMatrix.PeakBitrateMbps),
		}
	}

	totalWorks := px.LibrarySummary.MovieTotal + px.LibrarySummary.SeriesTotal
	if px.CodecMatrix.FourKPct >= 35 || px.CodecMatrix.PeakBitrateMbps >= 45 {
		return PersonaVerdict{
			Code:   "plex_master_archivist",
			Title:  "高码率母带收藏家",
			Badges: badges,
			Summary: fmt.Sprintf("坐拥 %d 大分类分区共 %s 部影视母带（总片长 %s 小时），峰值码率飙至 %.1f Mbps，堪称私人电影资料馆。",
				px.LibrarySummary.SectionCount, formatIntComma(int64(totalWorks)), formatIntComma(int64(px.LibrarySummary.TotalDurationHours)), px.CodecMatrix.PeakBitrateMbps),
		}
	}
	if px.LibrarySummary.SectionCount >= 8 {
		return PersonaVerdict{
			Code:   "plex_twelve_curator",
			Title:  "全景馆藏策展大师",
			Badges: badges,
			Summary: fmt.Sprintf("以严苛审美打理 %d 座 Plex 专题影库，收纳 %s 部电影与 %s 部剧集（横跨 %d 年全球影史）。",
				px.LibrarySummary.SectionCount,
				formatIntComma(int64(px.LibrarySummary.MovieTotal)),
				formatIntComma(int64(px.LibrarySummary.SeriesTotal)),
				px.Taste.SpanYears),
		}
	}
	return PersonaVerdict{
		Code:   "plex_gallery_keeper",
		Title:  "胶片海报馆主理人",
		Badges: badges,
		Summary: fmt.Sprintf("在 Plex 悉心策展 %s 部精选影视作品，随时可开启 %.0f 小时的不眠银幕马拉松。",
			formatIntComma(int64(totalWorks)), px.LibrarySummary.TotalDurationHours),
	}
}

func buildSeasonStampsFromMonthly(monthly []pluginsdk.AnnualMonthlyPoint, fallbackWorks []pluginsdk.AnnualMediaPosterItem, unitSuffix string) []SeasonStamp {
	quarters := []struct {
		code   string
		name   string
		months []int // 0-based
	}{
		{"SPRING", "春季篇 · Q1", []int{0, 1, 2}},
		{"SUMMER", "夏季篇 · Q2", []int{3, 4, 5}},
		{"AUTUMN", "秋季篇 · Q3", []int{6, 7, 8}},
		{"WINTER", "冬季篇 · Q4", []int{9, 10, 11}},
	}
	out := make([]SeasonStamp, 0, 4)
	usedFallback := 0
	for _, q := range quarters {
		var bestTitle, bestPoster string
		var totalCnt int
		var bestCnt int
		for _, mIdx := range q.months {
			if mIdx < len(monthly) {
				pt := monthly[mIdx]
				totalCnt += pt.Count
				if pt.TopTitle != "" && pt.Count >= bestCnt {
					bestCnt = pt.Count
					bestTitle = pt.TopTitle
					bestPoster = pt.TopPosterURL
				}
			}
		}
		meta := fmt.Sprintf("%d %s", totalCnt, strings.TrimSpace(unitSuffix))
		if bestTitle == "" && usedFallback < len(fallbackWorks) {
			fw := fallbackWorks[usedFallback]
			usedFallback++
			bestTitle = fw.Title
			bestPoster = fw.PosterURL
			if totalCnt == 0 {
				if fw.Year != "" {
					meta = fw.Year + " 精选"
				} else {
					meta = "馆藏精选"
				}
			}
		}
		if bestTitle == "" {
			bestTitle = "静候佳片"
			meta = "暂无记录"
		}
		out = append(out, SeasonStamp{
			SeasonCode: q.code,
			SeasonName: q.name,
			Title:      bestTitle,
			Meta:       meta,
			PosterURL:  bestPoster,
		})
	}
	return out
}
