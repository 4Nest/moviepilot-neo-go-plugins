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

type tasteRule struct {
	label     string
	threshold float64 // 占比门槛 0..1
	keywords  []string
}

var categoryTasteRules = []tasteRule{
	{label: "动漫", threshold: 0.40, keywords: []string{"动漫", "动画", "番", "日漫", "国漫", "anime", "animation"}},
	{label: "纪录片", threshold: 0.25, keywords: []string{"纪录", "紀錄", "documentary"}},
	{label: "综艺", threshold: 0.28, keywords: []string{"综艺", "綜藝", "真人秀", "脱口秀", "variety", "reality"}},
	{label: "科幻", threshold: 0.30, keywords: []string{"科幻", "sci-fi", "science fiction"}},
	{label: "悬疑", threshold: 0.28, keywords: []string{"悬疑", "犯罪", "惊悚", "mystery", "thriller"}},
	{label: "日韩", threshold: 0.42, keywords: []string{"日韩", "日剧", "韩剧", "日韓", "日劇", "韓劇"}},
	{label: "欧美", threshold: 0.48, keywords: []string{"欧美", "歐美"}},
}

func pickTastePrefixFromCounts(items []pluginsdk.AnnualNamedCount, movies, seriesOrTV int) string {
	var bestLabel string
	bestStrength := 0.0
	for _, rule := range categoryTasteRules {
		var ratioSum float64
		for _, it := range items {
			low := strings.ToLower(it.Name)
			for _, kw := range rule.keywords {
				if strings.Contains(low, kw) {
					ratioSum += it.SharePct / 100.0
					break
				}
			}
		}
		if ratioSum > 0 {
			st := ratioSum / rule.threshold
			if st >= 1.0 && st > bestStrength {
				bestStrength = st
				bestLabel = rule.label
			}
		}
	}
	if bestLabel != "" {
		return bestLabel
	}
	if movies >= 15 && movies >= seriesOrTV {
		return "电影"
	}
	return ""
}

// deriveMoviePilotPersona 采用「口味前缀 × 归一化强度竞赛习惯」（借鉴 mpv3）推导 MoviePilot 自动化人格。
func deriveMoviePilotPersona(mp *pluginsdk.MPAnnualStatsResponse, isMember bool) PersonaVerdict {
	if mp == nil {
		return PersonaVerdict{
			Code:    "mp_curator",
			Title:   "片库启航者",
			Badges:  []string{"静默值守", "智能识别"},
			Summary: "自动化轨道已经就位，静候新一年第一部作品归档入仓。",
		}
	}
	var (
		transfers   int
		movies      int
		tvFiles     int
		totalBytes  int64
		activeDays  int
		streakDays  int
		peakDayCnt  int
		nightTotal  int
		nightRatio  float64
		strmTotal   int
		doviPct     float64
		washCnt     int
		netUpTB     float64
		subsDone    int
		cats        []pluginsdk.AnnualNamedCount
		flows       []pluginsdk.AnnualNamedCount
	)
	if mp.Transfer != nil {
		transfers = mp.Transfer.SuccessCount
		movies = mp.Transfer.MovieCount
		tvFiles = mp.Transfer.TVFileCount
		totalBytes = mp.Transfer.TotalBytes
		activeDays = mp.Transfer.ActiveDays
		streakDays = mp.Transfer.MaxStreakDays
		peakDayCnt = mp.Transfer.PeakDayCount
		nightTotal = mp.Transfer.NightTotal
		nightRatio = mp.Transfer.NightRatio
		cats = mp.Transfer.TopCategories
		flows = mp.Transfer.StorageFlows
	}
	if mp.CloudStrm != nil {
		strmTotal = mp.CloudStrm.TotalStrmFiles
		doviPct = mp.CloudStrm.FourKDoViPct
	}
	if mp.Download != nil {
		washCnt += mp.Download.WashGrabs
		nightTotal += mp.Download.NightGrabs
	}
	if mp.Subscribe != nil {
		washCnt += mp.Subscribe.BestVersionCount
		subsDone = mp.Subscribe.ArchivedInPeriod + mp.Subscribe.ActiveCount
	}
	if mp.Sites != nil && mp.Sites.NetUploadBytes > 0 {
		netUpTB = float64(mp.Sites.NetUploadBytes) / float64(1<<40)
	}

	var badges []string
	if doviPct >= 40 {
		badges = append(badges, fmt.Sprintf("4K/HDR %.0f%%", doviPct))
	}
	if nightTotal >= 20 {
		badges = append(badges, fmt.Sprintf("凌晨值守 %s 次", formatIntComma(int64(nightTotal))))
	}
	if washCnt >= 5 && len(badges) < 3 {
		badges = append(badges, fmt.Sprintf("洗版进阶 %d 次", washCnt))
	}
	if strmTotal >= 1000 && len(badges) < 3 {
		badges = append(badges, "多云零占盘")
	}
	if !isMember && netUpTB >= 5 && len(badges) < 3 {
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

	if transfers == 0 && (mp.Download == nil || mp.Download.TotalGrabs == 0) && strmTotal == 0 {
		return PersonaVerdict{
			Code:    "mp_starter",
			Title:   "片库启航者",
			Badges:  badges,
			Summary: "自动化轨道已经就位，静候新一年第一部作品自动入库。",
		}
	}

	tastePrefix := ""
	if transfers >= 10 {
		tastePrefix = pickTastePrefixFromCounts(cats, movies, tvFiles)
	}

	type habitCand struct {
		strength float64
		code     string
		suffix   string
		summary  string
	}
	tbVal := float64(totalBytes) / float64(1<<40)
	nightStrength := 0.0
	if nightTotal >= 30 {
		nightStrength = (nightRatio / 100.0) / 0.25
	}
	streakStrength := math.Max(float64(activeDays)/180.0, float64(streakDays)/20.0)
	streakSum := fmt.Sprintf("全年 %d 天稳步运转，把自动化跑成了零操心日常。", activeDays)
	if streakDays >= 2 {
		streakSum = fmt.Sprintf("全年 %d 天稳步运转，最长连续 %d 天不间断自动入库。", activeDays, streakDays)
	}

	cands := []habitCand{
		{
			strength: float64(peakDayCnt) / 80.0,
			code:     "mp_burst_captain",
			suffix:   "爆量机长",
			summary:  fmt.Sprintf("最忙的一天一口气自动入库 %d 次，片库瞬间扩容。", peakDayCnt),
		},
		{
			strength: netUpTB / 20.0,
			code:     "mp_interstellar_keeper",
			suffix:   "星际建筑师",
			summary:  fmt.Sprintf("幕后静默完成 %s 次精准入库，守护 %s 份云端 STRM 典藏，并贡献 %.1f TB 星际净上传。", formatIntComma(int64(transfers)), formatIntComma(int64(strmTotal)), netUpTB),
		},
		{
			strength: nightStrength,
			code:     "mp_night_guard",
			suffix:   "午夜守夜人",
			summary:  fmt.Sprintf("凌晨完成 %s 次静默自动值守，你熟睡时片库仍在持续扩航。", formatIntComma(int64(nightTotal))),
		},
		{
			strength: tbVal / 10.0,
			code:     "mp_hamster",
			suffix:   "大仓鼠",
			summary:  fmt.Sprintf("全年自动搬运 %.1f TB 影视资料，硬盘与云端都在高能运转。", tbVal),
		},
		{
			strength: float64(washCnt) / 25.0,
			code:     "mp_wash_perfectionist",
			suffix:   "洗版完美家",
			summary:  fmt.Sprintf("自动洗版进阶 %d 次，全库 4K / HDR 高规格覆盖率达 %.1f%%，绝不妥协每一帧动态范围。", washCnt, doviPct),
		},
		{
			strength: float64(tvFiles) / 600.0,
			code:     "mp_marathon_runner",
			suffix:   "追更长跑者",
			summary:  fmt.Sprintf("全年自动整理 %s 集剧集，追更变成零操心的静默日常。", formatIntComma(int64(tvFiles))),
		},
		{
			strength: float64(movies) / 80.0,
			code:     "mp_collector",
			suffix:   "收藏家",
			summary:  fmt.Sprintf("全年归档 %s 部电影，让客厅拥有了影院的温度。", formatIntComma(int64(movies))),
		},
		{
			strength: streakStrength,
			code:     "mp_navigator",
			suffix:   "全勤领航员",
			summary:  streakSum,
		},
	}

	var best *habitCand
	for i := range cands {
		if cands[i].strength < 1.0 {
			continue
		}
		if best == nil || cands[i].strength > best.strength {
			best = &cands[i]
		}
	}

	var code, suffix, summary string
	if best != nil {
		code, suffix, summary = best.code, best.suffix, best.summary
	} else {
		var cloudPct float64
		for _, f := range flows {
			low := strings.ToLower(f.Name)
			if strings.Contains(low, "115") || strings.Contains(low, "云") || strings.Contains(low, "alist") || strings.Contains(low, "rclone") {
				cloudPct += f.SharePct
			}
		}
		if (cloudPct >= 75 || strmTotal >= 2000) && transfers >= 30 {
			code = "mp_cloud_dispatcher"
			suffix = "云端调度师"
			summary = fmt.Sprintf("守护 %s 份云端 STRM 典藏，跨存储流转自如，把云盘与媒体库织成一张顺滑网络。", formatIntComma(int64(strmTotal)))
		} else {
			code = "mp_autopilot"
			suffix = "全自动管家"
			summary = fmt.Sprintf("把繁琐的搜片、下载与整理交给规则，全年完成 %s 次自动化归档，把时间留给观影本身。", formatIntComma(int64(transfers)))
		}
	}

	title := suffix
	if tastePrefix != "" {
		title = tastePrefix + suffix
	} else if suffix == "大仓鼠" {
		title = "片库大仓鼠"
	} else if suffix == "收藏家" {
		title = "电影收藏家"
	}

	return PersonaVerdict{
		Code:    code,
		Title:   title,
		Badges:  badges,
		Summary: summary,
	}
}

// deriveEmbyPersona 纯粹聚焦观影节奏、挚爱流派、深夜陪伴与影史跨度（彻底剔除无损直放/零转码等运维术语）。
func deriveEmbyPersona(em *pluginsdk.EmbyAnnualStatsResponse) PersonaVerdict {
	if em == nil || !em.Configured || em.WatchOverview.TotalSessions == 0 {
		return PersonaVerdict{
			Code:    "emby_waiting",
			Title:   "暗房银幕候场人",
			Badges:  []string{"银幕待启", "私人影院"},
			Summary: "放映机已预热完毕，本时间窗内暂未记录到 Emby 银幕点亮会话。",
		}
	}

	hrs := float64(em.WatchOverview.TotalWatchSeconds) / 3600.0
	nightPct := em.Circadian.NightOwlPct
	span := em.Taste.SpanYears
	streak := em.WatchOverview.MaxStreakDays
	watchedEps := em.WatchOverview.WatchedEpisodes
	topTitle := ""
	var topHours float64
	if len(em.TopWorks) > 0 {
		topTitle = em.TopWorks[0].Title
		topHours = float64(em.TopWorks[0].WatchSeconds) / 3600.0
	}

	var badges []string
	if nightPct >= 20 {
		badges = append(badges, fmt.Sprintf("深夜党 %.0f%%", nightPct))
	}
	if streak >= 5 {
		badges = append(badges, fmt.Sprintf("连刷 %d 天", streak))
	}
	if span >= 20 && len(badges) < 3 {
		badges = append(badges, fmt.Sprintf("横跨 %d 年影史", span))
	}
	if watchedEps >= 100 && len(badges) < 3 {
		badges = append(badges, fmt.Sprintf("追看 %s 集", formatIntComma(int64(watchedEps))))
	}
	if len(badges) == 0 {
		badges = []string{"沉浸完播", "私人放映室"}
	}
	if len(badges) > 3 {
		badges = badges[:3]
	}

	tastePrefix := pickTastePrefixFromCounts(em.Taste.TopGenres, em.WatchOverview.UniqueMovies, em.WatchOverview.UniqueSeries)

	type watchHabit struct {
		strength float64
		code     string
		suffix   string
		summary  string
	}
	cands := []watchHabit{
		{
			strength: nightPct / 26.0,
			code:     "emby_midnight_watchman",
			suffix:   "午夜守夜人",
			summary:  fmt.Sprintf("在 %d 个日子点亮银幕 %.1f 小时，%.1f%% 的故事发生在夜深人静的 23:00 之后，银幕是你的精神避风港。", em.WatchOverview.ActiveDays, hrs, nightPct),
		},
		{
			strength: topHours / 22.0,
			code:     "emby_series_dweller",
			suffix:   "长篇驻留家",
			summary:  fmt.Sprintf("全年银幕驻留 %.1f 小时，其中为《%s》倾注 %.1f 小时深情陪伴，走过四季悲喜而不忍倍速。", hrs, topTitle, topHours),
		},
		{
			strength: float64(span) / 40.0,
			code:     "emby_century_traveler",
			suffix:   "胶片旅人",
			summary:  fmt.Sprintf("观影足迹横跨 %d 年影史（%d—%d），在 %d 部电影与 %d 部剧集中穿梭古典银盐与当代银幕。", span, em.Taste.OldestYear, em.Taste.NewestYear, em.WatchOverview.UniqueMovies, em.WatchOverview.UniqueSeries),
		},
		{
			strength: float64(streak) / 21.0,
			code:     "emby_streak_binge",
			suffix:   "连刷打卡王",
			summary:  fmt.Sprintf("创下连续 %d 天点亮银幕的观影纪录，累计追看 %s 集精彩剧情，把好故事过成了日常仪式。", streak, formatIntComma(int64(watchedEps))),
		},
		{
			strength: float64(em.WatchOverview.UniqueMovies) / 40.0,
			code:     "emby_cinephile",
			suffix:   "院线鉴赏家",
			summary:  fmt.Sprintf("本周期完整放映 %d 部电影与 %d 部剧集，总沉浸 %.1f 小时，客厅即是专属影展。", em.WatchOverview.UniqueMovies, em.WatchOverview.UniqueSeries, hrs),
		},
	}

	var best *watchHabit
	for i := range cands {
		if cands[i].strength < 1.0 {
			continue
		}
		if best == nil || cands[i].strength > best.strength {
			best = &cands[i]
		}
	}

	code := "emby_purist_viewer"
	suffix := "银幕漫游者"
	quoteTarget := ""
	if topTitle != "" {
		quoteTarget = fmt.Sprintf("，与《%s》共度年度高光时刻", topTitle)
	}
	summary := fmt.Sprintf("在 %d 个日子从容入座，累计沉浸 %.1f 小时、点亮 %d 影 %d 剧%s。",
		em.WatchOverview.ActiveDays, hrs, em.WatchOverview.UniqueMovies, em.WatchOverview.UniqueSeries, quoteTarget)

	if best != nil {
		code, suffix, summary = best.code, best.suffix, best.summary
	}

	title := suffix
	if tastePrefix != "" {
		title = tastePrefix + suffix
	}

	return PersonaVerdict{
		Code:    code,
		Title:   title,
		Badges:  badges,
		Summary: summary,
	}
}

// derivePlexPersona 基于 Plex 播放记录与分区母带规格矩阵推导观影/策展人格。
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

// ==================== 专属趣味彩蛋 & 片尾演职员表（借鉴 mpv3） ====================

func deriveMoviePilotEasterEgg(mp *pluginsdk.MPAnnualStatsResponse) *EasterEgg {
	if mp == nil || mp.Transfer == nil {
		return nil
	}
	tr := mp.Transfer
	for _, w := range mp.TopWorks {
		if w.MediaType == "tv" && w.EpisodeCount >= 30 {
			return &EasterEgg{
				Key:   "long_chase",
				Tag:   "长情追更",
				Text:  fmt.Sprintf("全年自动整理入库 %d 个文件，一路追更全程零手动。", w.EpisodeCount),
				Title: w.Title,
			}
		}
	}
	if tr.OldestYear > 0 && tr.NewestYear > 0 && tr.NewestYear-tr.OldestYear >= 40 {
		return &EasterEgg{
			Key:  "cinema_time_travel",
			Tag:  "影史考古",
			Text: fmt.Sprintf("一年之间，你的片库穿越了 %d 年银幕时光（%d → %d）。", tr.NewestYear-tr.OldestYear, tr.OldestYear, tr.NewestYear),
		}
	}
	const fourTB = int64(4) << 40
	if tr.TotalBytes >= 3*fourTB {
		disks := int(math.Max(1, math.Round(float64(tr.TotalBytes)/float64(fourTB))))
		return &EasterEgg{
			Key:  "storage_disks",
			Tag:  "仓鼠本色",
			Text: fmt.Sprintf("今年自动搬运的数据体量，约等于默默填满了 %d 块 4TB 硬盘。", disks),
		}
	}
	if tr.TotalCount >= 100 && float64(tr.SuccessCount)/float64(tr.TotalCount) >= 0.985 {
		pct := float64(tr.SuccessCount) * 100.0 / float64(tr.TotalCount)
		return &EasterEgg{
			Key:  "steady_autopilot",
			Tag:  "装完就忘",
			Text: fmt.Sprintf("%.1f%% 自动化成功率零人工介入，真正把管线跑成了空气一样的存在。", pct),
		}
	}
	if mp.Ecosystem != nil && mp.Ecosystem.CompanionDays >= 180 {
		return &EasterEgg{
			Key:  "long_companion",
			Tag:  "星海同行",
			Text: fmt.Sprintf("自 %s 启航至今，MoviePilot 已与你并肩守护片库 %s 天。", mp.Ecosystem.CompanionSince, formatIntComma(int64(mp.Ecosystem.CompanionDays))),
		}
	}
	return nil
}

func deriveEmbyEasterEgg(em *pluginsdk.EmbyAnnualStatsResponse) *EasterEgg {
	if em == nil || !em.Configured || em.WatchOverview.TotalSessions == 0 {
		return nil
	}
	if len(em.TopWorks) > 0 && em.TopWorks[0].WatchSeconds >= 20*3600 {
		w := em.TopWorks[0]
		return &EasterEgg{
			Key:   "deep_companion",
			Tag:   "年度挚爱",
			Text:  fmt.Sprintf("累计点亮 %d 场放映、倾注 %s 小时，成为本年度最舍不得按暂停键的故事。", w.PlayCount, formatHoursHuman(w.WatchSeconds)),
			Title: w.Title,
		}
	}
	if em.Taste.SpanYears >= 30 && em.Taste.OldestYear > 0 && em.Taste.NewestYear > 0 {
		return &EasterEgg{
			Key:  "cinema_time_travel",
			Tag:  "影史考古",
			Text: fmt.Sprintf("观影足迹横跨 %d 年银幕时光（%d → %d），从黑白胶片一路看到院线新作。", em.Taste.SpanYears, em.Taste.OldestYear, em.Taste.NewestYear),
		}
	}
	if em.WatchOverview.MaxStreakDays >= 14 {
		return &EasterEgg{
			Key:  "streak_marathon",
			Tag:  "全勤追剧",
			Text: fmt.Sprintf("连续 %d 天准时点亮私人银幕，好剧成了最稳固的睡前仪式。", em.WatchOverview.MaxStreakDays),
		}
	}
	if em.Circadian.NightOwlPct >= 25 {
		return &EasterEgg{
			Key:  "midnight_cinema",
			Tag:  "午夜场常客",
			Text: fmt.Sprintf("%.1f%% 的银幕时光发生在 23:00 之后，深夜的片头曲最懂疲惫后的片刻松弛。", em.Circadian.NightOwlPct),
		}
	}
	return nil
}

func derivePlexEasterEgg(px *pluginsdk.PlexAnnualStatsResponse) *EasterEgg {
	if px == nil || !px.Configured {
		return nil
	}
	if px.Taste.SpanYears >= 35 && px.Taste.OldestYear > 0 && px.Taste.NewestYear > 0 {
		return &EasterEgg{
			Key:  "plex_span",
			Tag:  "资料馆跨度",
			Text: fmt.Sprintf("Plex 馆藏横跨 %d 年影史（%d → %d），随时可开启一场跨越半个世纪的影展。", px.Taste.SpanYears, px.Taste.OldestYear, px.Taste.NewestYear),
		}
	}
	if px.LibrarySummary.TotalDurationHours >= 1000 {
		days := int(math.Round(px.LibrarySummary.TotalDurationHours / 24.0))
		return &EasterEgg{
			Key:  "plex_marathon",
			Tag:  "不眠马拉松",
			Text: fmt.Sprintf("全库累计片长 %s 小时，不眠不休连看也要整整 %d 天才能刷完。", formatIntComma(int64(math.Round(px.LibrarySummary.TotalDurationHours))), days),
		}
	}
	return nil
}

func collectMoviePilotCredits(mp *pluginsdk.MPAnnualStatsResponse, isMember bool) []CreditHighlight {
	if mp == nil {
		return nil
	}
	var out []CreditHighlight
	add := func(key, label, value string, privacy bool) {
		if value == "" || len(out) >= 6 {
			return
		}
		out = append(out, CreditHighlight{Key: key, Label: label, Value: value, Privacy: privacy})
	}
	if mp.Transfer != nil && mp.Transfer.TotalBytes > 0 {
		v, u := formatBytesHuman(mp.Transfer.TotalBytes)
		add("transfer_bytes", "全年自动搬运体量", v+" "+u, false)
	}
	if mp.Transfer != nil && mp.Transfer.TotalCount > 0 {
		pct := float64(mp.Transfer.SuccessCount) * 100.0 / float64(mp.Transfer.TotalCount)
		add("transfer_success_rate", "自动化整理成功率", fmt.Sprintf("%.1f%%", pct), false)
	}
	if !isMember && mp.Ecosystem != nil && mp.Ecosystem.WorkflowRuns > 0 {
		add("workflow_runs", "自动化工作流静默执行", formatIntComma(int64(mp.Ecosystem.WorkflowRuns))+" 次", false)
	}
	if !isMember && mp.Ecosystem != nil && mp.Ecosystem.MCPActiveClients > 0 {
		add("mcp_clients", "MCP 外部智能体接入", fmt.Sprintf("%d 个活跃密钥", mp.Ecosystem.MCPActiveClients), false)
	}
	if !isMember && mp.Sites != nil && mp.Sites.TotalSeedingBytes > 0 {
		v, u := formatBytesHuman(mp.Sites.TotalSeedingBytes)
		add("site_seeding", "在保总体积量级", fmt.Sprintf("%s %s（%s 种）", v, u, formatIntComma(int64(mp.Sites.TotalSeedingCount))), false)
	}
	if mp.Download != nil && len(mp.Download.TopDownloaders) > 0 {
		add("top_downloader", "主力下载引擎", mp.Download.TopDownloaders[0].Name, false)
	}
	if !isMember && mp.Ecosystem != nil && mp.Ecosystem.EnabledPlugins > 0 {
		val := fmt.Sprintf("%d 款已启用", mp.Ecosystem.EnabledPlugins)
		if mp.Ecosystem.OldestPluginName != "" {
			val += " · 元老 " + mp.Ecosystem.OldestPluginName
		}
		add("plugins_enabled", "插件生态装机", val, false)
	}
	if mp.Transfer != nil && mp.Transfer.ActiveDays > 0 {
		add("active_days", "年度自动化运转天数", fmt.Sprintf("%d 天", mp.Transfer.ActiveDays), false)
	}
	return out
}

func collectEmbyCredits(em *pluginsdk.EmbyAnnualStatsResponse) []CreditHighlight {
	if em == nil || !em.Configured {
		return nil
	}
	var out []CreditHighlight
	add := func(key, label, value string) {
		if value == "" || len(out) >= 6 {
			return
		}
		out = append(out, CreditHighlight{Key: key, Label: label, Value: value})
	}
	if em.WatchOverview.TotalSessions > 0 {
		add("sessions", "全年放映场次", formatIntComma(int64(em.WatchOverview.TotalSessions))+" 场")
	}
	if em.WatchOverview.ActiveDays > 0 && em.WatchOverview.TotalWatchSeconds > 0 {
		avgH := (float64(em.WatchOverview.TotalWatchSeconds) / 3600.0) / float64(em.WatchOverview.ActiveDays)
		add("daily_avg", "活跃日均银幕陪伴", fmt.Sprintf("%.1f 小时 / 天", avgH))
	}
	if len(em.PlaybackTech.TopClients) > 0 {
		add("top_client", "最常相伴观影终端", em.PlaybackTech.TopClients[0].Name)
	}
	if len(em.Taste.TopGenres) > 0 {
		add("top_genre", "年度最爱类型", em.Taste.TopGenres[0].Name)
	}
	if em.WatchOverview.PeakDay != "" && em.WatchOverview.PeakDaySeconds > 0 {
		add("peak_day", "单日最高观影纪录", fmt.Sprintf("%s · %s 小时", em.WatchOverview.PeakDay, formatHoursHuman(em.WatchOverview.PeakDaySeconds)))
	}
	if em.LibrarySummary.MovieTotal+em.LibrarySummary.SeriesTotal > 0 {
		add("inventory", "私人放映室家底", fmt.Sprintf("%s 影 · %s 剧", formatIntComma(int64(em.LibrarySummary.MovieTotal)), formatIntComma(int64(em.LibrarySummary.SeriesTotal))))
	}
	return out
}

func collectPlexCredits(px *pluginsdk.PlexAnnualStatsResponse) []CreditHighlight {
	if px == nil || !px.Configured {
		return nil
	}
	var out []CreditHighlight
	add := func(key, label, value string) {
		if value == "" || len(out) >= 6 {
			return
		}
		out = append(out, CreditHighlight{Key: key, Label: label, Value: value})
	}
	if px.LibrarySummary.SectionCount > 0 {
		add("sections", "专题影库分区", fmt.Sprintf("%d 座分区", px.LibrarySummary.SectionCount))
	}
	if px.LibrarySummary.TotalDurationHours > 0 {
		add("duration", "全库可放映片长", formatIntComma(int64(math.Round(px.LibrarySummary.TotalDurationHours)))+" 小时")
	}
	if px.CodecMatrix.PeakBitrateMbps > 0 {
		add("peak_bitrate", "参考级峰值码率", fmt.Sprintf("%.1f Mbps", px.CodecMatrix.PeakBitrateMbps))
	}
	if px.CodecMatrix.FourKPct > 0 {
		add("four_k", "4K UHD 覆盖率", fmt.Sprintf("%.1f%%", px.CodecMatrix.FourKPct))
	}
	if px.CodecMatrix.LosslessAudioPct > 0 {
		add("lossless_audio", "无损次世代音轨占比", fmt.Sprintf("%.1f%%", px.CodecMatrix.LosslessAudioPct))
	}
	return out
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
