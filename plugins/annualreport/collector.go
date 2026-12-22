package main

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func resolvePeriodOption(rawKey string, now time.Time) PeriodOption {
	k := strings.ToLower(strings.TrimSpace(rawKey))
	today := now.Format("2006-01-02")
	curYear := now.Year()

	if k == "rolling:365d" || k == "365d" {
		start := now.AddDate(0, 0, -364).Format("2006-01-02")
		return PeriodOption{
			Key:       "rolling:365d",
			Label:     "近 365 天",
			StartDate: start,
			EndDate:   today,
		}
	}
	if k == "all_time" || k == "career" || k == "all" {
		return PeriodOption{
			Key:       "all_time",
			Label:     "全量生涯",
			StartDate: "2000-01-01",
			EndDate:   today,
		}
	}
	if strings.HasPrefix(k, "year:") {
		if yr, err := strconv.Atoi(strings.TrimPrefix(k, "year:")); err == nil && yr >= 2015 && yr <= 2100 {
			ed := fmt.Sprintf("%04d-12-31", yr)
			if yr == curYear && today < ed {
				ed = today
			}
			return PeriodOption{
				Key:       fmt.Sprintf("year:%d", yr),
				Label:     fmt.Sprintf("%d 年度", yr),
				StartDate: fmt.Sprintf("%04d-01-01", yr),
				EndDate:   ed,
			}
		}
	}
	return PeriodOption{
		Key:       fmt.Sprintf("year:%d", curYear),
		Label:     fmt.Sprintf("%d 年度", curYear),
		StartDate: fmt.Sprintf("%04d-01-01", curYear),
		EndDate:   today,
	}
}

func buildAvailablePeriods(now time.Time, yearLists ...[]int) []PeriodOption {
	yearsMap := map[int]struct{}{now.Year(): {}}
	for _, list := range yearLists {
		for _, yr := range list {
			if yr >= 2015 && yr <= now.Year()+1 {
				yearsMap[yr] = struct{}{}
			}
		}
	}
	years := make([]int, 0, len(yearsMap))
	for yr := range yearsMap {
		years = append(years, yr)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(years)))

	var out []PeriodOption
	for _, yr := range years {
		out = append(out, resolvePeriodOption(fmt.Sprintf("year:%d", yr), now))
	}
	out = append(out,
		resolvePeriodOption("rolling:365d", now),
		resolvePeriodOption("all_time", now),
	)
	return out
}

func periodTagShort(p PeriodOption) string {
	if strings.HasPrefix(p.Key, "year:") {
		return strings.TrimPrefix(p.Key, "year:")
	}
	if p.Key == "rolling:365d" {
		return "365D"
	}
	return "ARCHIVE"
}

func buildColophonText(cfg Config, actor string, isGlobal bool, suffix string) string {
	sig := strings.TrimSpace(cfg.CuratorSignature)
	if sig == "" {
		if isGlobal {
			sig = "CURATOR"
		} else if strings.TrimSpace(actor) != "" {
			sig = strings.ToUpper(strings.TrimSpace(actor))
		} else {
			sig = "PRIVATE CINEMA"
		}
	}
	return fmt.Sprintf("CURATED BY %s · %s", sig, suffix)
}

func formatStorageDisplayName(raw string) string {
	s := strings.TrimSpace(raw)
	switch strings.ToLower(s) {
	case "", "local":
		return "本地媒体库"
	case "u115", "115":
		return "115 云盘"
	case "u139", "139":
		return "移动云盘"
	case "alist":
		return "AList 挂载"
	case "rclone":
		return "Rclone 云盘"
	case "smb", "cifs":
		return "SMB 共享"
	case "webdav":
		return "WebDAV 存储"
	default:
		return s
	}
}

func formatStorageFlowLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if parts := strings.Split(s, " -> "); len(parts) == 2 {
		return formatStorageDisplayName(parts[0]) + " → " + formatStorageDisplayName(parts[1])
	}
	return formatStorageDisplayName(s)
}

func formatTransferModeLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "move":
		return "移动"
	case "copy":
		return "复制"
	case "link", "hardlink":
		return "硬链接"
	case "softlink", "symlink":
		return "软链接"
	case "rapid_115":
		return "115 秒传"
	case "upload_115":
		return "115 上传"
	case "rapid_139":
		return "移动云盘秒传"
	case "upload_139":
		return "移动云盘上传"
	case "cloud_rename_move":
		return "云端整理"
	case "rclone_move":
		return "Rclone 移动"
	case "rclone_copy":
		return "Rclone 复制"
	case "strm":
		return "生成 STRM"
	default:
		return strings.TrimSpace(raw)
	}
}

func collectTopPosters(works []pluginsdk.AnnualMediaPosterItem, limit int) (urls []string, titles []string) {
	for _, w := range works {
		if len(urls) >= limit {
			break
		}
		if strings.TrimSpace(w.PosterURL) != "" || strings.TrimSpace(w.Title) != "" {
			urls = append(urls, w.PosterURL)
			titles = append(titles, w.Title)
		}
	}
	return urls, titles
}

// ==================== 1. MoviePilot 专属分册编译器 ====================

func compileMoviePilotEdition(mp *pluginsdk.MPAnnualStatsResponse, period PeriodOption, cfg Config, actor string, isMember bool) *SourceEditionReport {
	tag := periodTagShort(period)
	ed := &SourceEditionReport{
		Source:        SourceMoviePilot,
		Available:     mp != nil,
		BrandPill:     "MOVIEPILOT NEO · " + tag,
		BrandSubtitle: "来自 MoviePilot 自动化整理、订阅洗版与多云 STRM 引擎的真实档案",
		Persona:       deriveMoviePilotPersona(mp, isMember),
		MPDetail:      mp,
	}
	if isMember {
		ed.TargetAccount = actor
		ed.BrandSubtitle = fmt.Sprintf("%s 的专属求片、订阅追更与自动化归档年鉴", actor)
	}
	if mp == nil {
		ed.HeroNumber = "0"
		ed.HeroUnit = "次自动归档"
		ed.HeroProse = "当前尚未采集到 MoviePilot 统计记录。"
		return ed
	}

	var (
		transferOK  int
		transferBytes int64
		grabs       int
		washCnt     int
		strmTotal   int
		playOK      int64
		doviPct     float64
		netUpBytes  int64
		subDone     int
		activeDays  int
	)
	if mp.Transfer != nil {
		transferOK = mp.Transfer.SuccessCount
		transferBytes = mp.Transfer.TotalBytes
		activeDays = mp.Transfer.ActiveDays
		ed.MonthlySeries = mp.Transfer.Monthly
		if mp.Transfer.FirstTransfer != nil {
			ft := *mp.Transfer.FirstTransfer
			ft.Client = formatStorageDisplayName(ft.Client)
			ed.Tickets = append(ed.Tickets, ft)
		}
		if mp.Transfer.LatestNightTransfer != nil {
			nt := *mp.Transfer.LatestNightTransfer
			nt.Client = formatStorageDisplayName(nt.Client)
			ed.Tickets = append(ed.Tickets, nt)
		}
		if mp.Transfer.LatestTransfer != nil {
			lt := *mp.Transfer.LatestTransfer
			lt.Client = formatStorageDisplayName(lt.Client)
			ed.Tickets = append(ed.Tickets, lt)
		}
		for i := range mp.Transfer.StorageFlows {
			mp.Transfer.StorageFlows[i].Name = formatStorageFlowLabel(mp.Transfer.StorageFlows[i].Name)
		}
		for i := range mp.Transfer.TopModes {
			mp.Transfer.TopModes[i].Name = formatTransferModeLabel(mp.Transfer.TopModes[i].Name)
		}

		// 汇总 24H 自动化昼夜节律（合并整理 + 抓种），驱动前端「午夜星盘」SVG
		var hourly [24]int
		var totalActs, nightActs int
		for h := 0; h < 24; h++ {
			v := mp.Transfer.HourlyCounts[h]
			if mp.Download != nil {
				v += mp.Download.HourlyCounts[h]
			}
			hourly[h] = v
			totalActs += v
			if h < 5 {
				nightActs += v
			}
		}
		if totalActs > 0 {
			bestHr, bestCnt := 0, -1
			for h := 0; h < 24; h++ {
				if hourly[h] > bestCnt {
					bestCnt = hourly[h]
					bestHr = h
				}
			}
			ed.Circadian = &pluginsdk.AnnualCircadianProfile{
				HourlySessions:    hourly,
				NightOwlPct:       math.Round(float64(nightActs)*1000.0/float64(totalActs)) / 10.0,
				PrimeHour:         bestHr,
				LatestNightTicket: mp.Transfer.LatestNightTransfer,
				FirstWatchTicket:  mp.Transfer.FirstTransfer,
				LastWatchTicket:   mp.Transfer.LatestTransfer,
			}
		}
	}
	if mp.Ecosystem != nil && mp.Ecosystem.CompanionDays > 0 {
		ed.Companion = &CompanionSpan{
			SinceDate: mp.Ecosystem.CompanionSince,
			Days:      mp.Ecosystem.CompanionDays,
		}
	}
	ed.EasterEgg = deriveMoviePilotEasterEgg(mp)
	ed.Credits = collectMoviePilotCredits(mp, isMember)
	if mp.Download != nil {
		grabs = mp.Download.TotalGrabs
		washCnt += mp.Download.WashGrabs
	}
	if mp.Subscribe != nil {
		washCnt += mp.Subscribe.BestVersionCount
		subDone = mp.Subscribe.CreatedInPeriod + mp.Subscribe.ArchivedInPeriod + mp.Subscribe.ActiveCount
	}
	if mp.CloudStrm != nil {
		strmTotal = mp.CloudStrm.TotalStrmFiles
		playOK = mp.CloudStrm.TotalPlayOK
		doviPct = mp.CloudStrm.FourKDoViPct
	}
	if mp.Sites != nil {
		netUpBytes = mp.Sites.NetUploadBytes
	}

	ed.HasActivity = transferOK > 0 || grabs > 0 || strmTotal > 0 || subDone > 0
	ed.HeroNumber = formatIntComma(int64(transferOK))
	ed.HeroUnit = "次自动化归档入库"

	bVal, bUnit := formatBytesHuman(transferBytes)
	if isMember {
		ed.HeroProse = fmt.Sprintf(
			"在 %s 内累计发起 %d 次资源抓取、追踪 %d 项影视订阅，MoviePilot 管线在 %d 个活跃日为你静默归档 %s %s 影视文件。",
			period.Label, grabs, subDone, activeDays, bVal, bUnit,
		)
		ed.StripMetrics = []MetricCell{
			{Value: formatIntComma(int64(grabs)), Label: "我的求片抓种"},
			{Value: formatIntComma(int64(subDone)), Label: "订阅追更剧目"},
			{Value: bVal + " " + bUnit, Label: "自动归档体量"},
			{Value: fmt.Sprintf("%d 天", activeDays), Label: "活跃交付天数"},
		}
	} else {
		if strmTotal > 0 && playOK > 0 {
			ed.HeroProse = fmt.Sprintf(
				"在 %s 内自动抓种 %s 次、无感归档 %s %s，守护 %s 份多云 STRM 索引（Neo-Warp 302 累计直放 %s 次）。",
				period.Label, formatIntComma(int64(grabs)), bVal, bUnit, formatIntComma(int64(strmTotal)), formatIntComma(playOK),
			)
		} else if strmTotal > 0 {
			ed.HeroProse = fmt.Sprintf(
				"在 %s 内自动抓种 %s 次、无感归档 %s %s，守护 %s 份多云 STRM 索引（4K / HDR 高规格典藏占比 %.1f%%）。",
				period.Label, formatIntComma(int64(grabs)), bVal, bUnit, formatIntComma(int64(strmTotal)), doviPct,
			)
		} else {
			ed.HeroProse = fmt.Sprintf(
				"在 %s 内自动抓种 %s 次，在 %d 个活跃日零人工介入归档 %s %s 高清馆藏。",
				period.Label, formatIntComma(int64(grabs)), activeDays, bVal, bUnit,
			)
		}
		fourthMetric := MetricCell{Value: fmt.Sprintf("%d 次", washCnt), Label: "自动洗版升级"}
		if netUpBytes > 0 {
			upV, upU := formatBytesHuman(netUpBytes)
			fourthMetric = MetricCell{Value: "+" + upV + " " + upU, Label: "PT 星际净上传"}
		}
		ed.StripMetrics = []MetricCell{
			{Value: formatIntComma(int64(transferOK)), Label: "MP 自动整理入库"},
			{Value: formatIntComma(int64(strmTotal)), Label: "云端 STRM 典藏"},
			{Value: fmt.Sprintf("%.1f%%", doviPct), Label: "4K / HDR 高规率"},
			fourthMetric,
		}
	}

	// Gallery & Top 5 Spotlights（MP 自动化叙事专属定制）
	ed.Gallery = mp.TopWorks
	rankTitles := []string{"TOP 1 · 归档焦点", "TOP 2 · 洗版典范", "TOP 3 · 高分追更", "TOP 4 · 云端精选", "TOP 5 · 自动化代表"}
	for i, w := range mp.TopWorks {
		if i >= 5 {
			break
		}
		origLine := strings.TrimSpace(w.Year)
		if w.MediaType == "movie" {
			origLine += " · 电影归档"
		} else {
			origLine += " · 剧集追更"
		}
		if w.Rating > 0 {
			origLine += fmt.Sprintf(" · TMDB ★ %.1f", w.Rating)
		}
		origLine = strings.TrimPrefix(origLine, " · ")

		specs := append([]string(nil), w.Specs...)
		if len(specs) == 0 {
			specs = []string{"NeoLex 精准识别", "自动刮削归档"}
		}

		szV, szU := formatBytesHuman(w.SizeBytes)
		story := fmt.Sprintf("由 MoviePilot 自动化管线完成精准识别与重命名归档，累计入库 %d 个媒体文件", maxInt(1, w.EpisodeCount))
		if w.SizeBytes > 0 {
			story += fmt.Sprintf("（归档体量 %s %s）", szV, szU)
		}
		if w.WashCount > 0 {
			story += fmt.Sprintf("，期间触发 %d 次高规格洗版升级闭环。", w.WashCount)
		} else {
			story += "，零人工介入直达媒体库就绪。"
		}

		ed.Spotlights = append(ed.Spotlights, SpotlightSlide{
			RankBadge:    rankTitles[i],
			Title:        w.Title,
			OriginalLine: origLine,
			Specs:        specs,
			Story:        story,
			PosterURL:    w.PosterURL,
			BackdropURL:  w.BackdropURL,
			InlineMetrics: []MetricCell{
				{Value: strconv.Itoa(maxInt(1, w.EpisodeCount)), Unit: "文件", Label: "自动整理入库"},
				{Value: szV, Unit: szU, Label: "归档存储体量"},
				{Value: strconv.Itoa(maxInt(1, w.PlayCount+w.WashCount)), Unit: "次", Label: "抓种与洗版命中"},
			},
		})
	}

	// Journal 宽幅高光记忆卡（严格区分 16:9 BackdropURL 与 2:3 PosterURL，严禁将竖图塞进横图字段）
	if mp.Transfer != nil && mp.Transfer.PeakDay != "" {
		b0, p0 := "", ""
		if len(ed.Spotlights) > 0 {
			b0 = ed.Spotlights[0].BackdropURL
			p0 = ed.Spotlights[0].PosterURL
		}
		ed.Journals = append(ed.Journals, JournalCard{
			Tag:         fmt.Sprintf("年度爆肝归档峰值 · %d 份入库", mp.Transfer.PeakDayCount),
			Title:       fmt.Sprintf("%s 的自动化吞吐高光日", mp.Transfer.PeakDay),
			Description: fmt.Sprintf("单日连续完成 %d 次无损整理入库，最长连续活跃运转达 %d 天。", mp.Transfer.PeakDayCount, mp.Transfer.MaxStreakDays),
			BackdropURL: b0,
			PosterURL:   p0,
		})
	}
	if mp.Download != nil && len(mp.Download.TopGroups) > 0 {
		g0 := mp.Download.TopGroups[0]
		b1, p1 := "", ""
		if len(ed.Spotlights) > 1 {
			b1 = ed.Spotlights[1].BackdropURL
			p1 = ed.Spotlights[1].PosterURL
		} else if len(ed.Spotlights) > 0 {
			b1 = ed.Spotlights[0].BackdropURL
			p1 = ed.Spotlights[0].PosterURL
		}
		ed.Journals = append(ed.Journals, JournalCard{
			Tag:         fmt.Sprintf("年度致敬官组 · 命中 %d 次", g0.Count),
			Title:       fmt.Sprintf("最信赖的压制与发布厂牌：%s", g0.Name),
			Description: fmt.Sprintf("在全年 %d 次抓种决策中，%s 以高规格与稳定首发占据你的自动化偏好榜首（占比 %.1f%%）。", grabs, g0.Name, g0.SharePct),
			BackdropURL: b1,
			PosterURL:   p1,
		})
	}

	ed.SeasonStamps = buildSeasonStampsFromMonthly(ed.MonthlySeries, mp.TopWorks, "次入库")

	// Share Poster 1080×1800 载荷
	posters, pTitles := collectTopPosters(mp.TopWorks, 5)
	heroBadge := fmt.Sprintf("NO.1 · %s FILES", formatIntComma(int64(transferOK)))
	if len(mp.TopWorks) > 0 && mp.TopWorks[0].EpisodeCount > 0 {
		heroBadge = fmt.Sprintf("NO.1 · %d ARCHIVED", mp.TopWorks[0].EpisodeCount)
	}
	ed.SharePoster = SharePosterPayload{
		IssueHeader:  "NEO AUTOMATION · " + tag,
		SealStamp:    "星际馆长",
		PersonaTitle: ed.Persona.Title,
		PersonaQuote: ed.Persona.Summary,
		HeroBadge:    heroBadge,
		Posters:      posters,
		PosterTitles: pTitles,
		Stats:        ed.StripMetrics,
		Colophon:     buildColophonText(cfg, actor, !isMember, "MP-NEO"),
	}
	if ed.EasterEgg != nil {
		ed.SharePoster.EasterEggTag = ed.EasterEgg.Tag
		ed.SharePoster.EasterEggText = ed.EasterEgg.Text
	}
	if ed.Companion != nil {
		ed.SharePoster.CompanionDays = ed.Companion.Days
	}
	return ed
}

// ==================== 2. Emby / Jellyfin 专属分册编译器 ====================

func compileEmbyEdition(em *pluginsdk.EmbyAnnualStatsResponse, period PeriodOption, cfg Config, actor string, isMember bool) *SourceEditionReport {
	tag := periodTagShort(period)
	ed := &SourceEditionReport{
		Source:        SourceEmby,
		Available:     em != nil && em.Configured,
		BrandPill:     "EMBY CINEMA · REPLAY " + tag,
		BrandSubtitle: "来自你 Emby 私人放映室的真实海报、昼夜节律与观影档案",
		Persona:       deriveEmbyPersona(em),
		EmbyDetail:    em,
	}
	if em == nil || !em.Configured {
		ed.ModeNote = "当前宿主未启用 Emby / Jellyfin 媒体服务器"
		ed.HeroNumber = "—"
		ed.HeroUnit = "尚未连接 Emby"
		ed.HeroProse = "在系统设定中接入 Emby 或 Jellyfin 后，即可解锁私人影院放映年鉴。"
		return ed
	}

	ed.ServerName = em.ServerName
	ed.TargetAccount = em.TargetUserName
	if ed.TargetAccount != "" {
		ed.BrandSubtitle = fmt.Sprintf("%s 在 %s 媒体库的专属银幕记忆与真实海报墙", ed.TargetAccount, em.ServerName)
	}
	ed.HasActivity = em.WatchOverview.TotalSessions > 0
	ed.MonthlySeries = em.WatchOverview.Monthly
	ed.Circadian = &em.Circadian
	ed.Taste = &em.Taste
	ed.EasterEgg = deriveEmbyEasterEgg(em)
	ed.Credits = collectEmbyCredits(em)

	if em.Circadian.FirstWatchTicket != nil {
		ed.Tickets = append(ed.Tickets, *em.Circadian.FirstWatchTicket)
	}
	if em.Circadian.LatestNightTicket != nil {
		ed.Tickets = append(ed.Tickets, *em.Circadian.LatestNightTicket)
	}
	if em.Circadian.LastWatchTicket != nil {
		ed.Tickets = append(ed.Tickets, *em.Circadian.LastWatchTicket)
	}

	hrsStr := formatHoursHuman(em.WatchOverview.TotalWatchSeconds)
	ed.HeroNumber = hrsStr
	ed.HeroUnit = "小时银幕驻留"

	topClient := "私人放映终端"
	if len(em.PlaybackTech.TopClients) > 0 {
		topClient = em.PlaybackTech.TopClients[0].Name
	}
	if ed.HasActivity {
		ed.HeroProse = fmt.Sprintf(
			"在 %s 累计点亮 %s 次放映会话，完播/追看 %d 部电影与 %d 部剧集（%s 集），最常在 %s 上开启光影之旅。",
			period.Label,
			formatIntComma(int64(em.WatchOverview.TotalSessions)),
			em.WatchOverview.UniqueMovies,
			em.WatchOverview.UniqueSeries,
			formatIntComma(int64(em.WatchOverview.WatchedEpisodes)),
			topClient,
		)
	} else {
		ed.ModeNote = "本时间窗暂无播放会话"
		ed.HeroProse = fmt.Sprintf(
			"%s 馆藏已收录 %s 部电影与 %s 部剧集（共 %s 集），当前时间窗内暂未产生播放记录，可切换至「近 365 天」或「全量生涯」检视。",
			em.ServerName,
			formatIntComma(int64(em.LibrarySummary.MovieTotal)),
			formatIntComma(int64(em.LibrarySummary.SeriesTotal)),
			formatIntComma(int64(em.LibrarySummary.EpisodeTotal)),
		)
	}

	thirdStrip := MetricCell{Value: fmt.Sprintf("%d 天", em.WatchOverview.ActiveDays), Label: "活跃观影天数"}
	if em.WatchOverview.WatchedEpisodes > 0 {
		thirdStrip = MetricCell{Value: formatIntComma(int64(em.WatchOverview.WatchedEpisodes)), Unit: "集", Label: "全年追看剧集"}
	}
	ed.StripMetrics = []MetricCell{
		{Value: hrsStr, Unit: "小时", Label: "全年银幕沉浸时长"},
		{Value: fmt.Sprintf("%d影 · %d剧", em.WatchOverview.UniqueMovies, em.WatchOverview.UniqueSeries), Label: "点亮影视作品"},
		thirdStrip,
		{Value: fmt.Sprintf("%d 天", em.WatchOverview.MaxStreakDays), Label: "最长连续观影打卡"},
	}

	ed.Gallery = em.TopWorks
	rankLabels := []string{"TOP 1 · 年度至爱", "TOP 2 · 银幕焦点", "TOP 3 · 沉浸口碑", "TOP 4 · 深夜驻留", "TOP 5 · 年度严选"}
	for i, w := range em.TopWorks {
		if i >= 5 {
			break
		}
		orig := strings.TrimSpace(w.OriginalTitle)
		var metaParts []string
		if orig != "" && orig != w.Title {
			metaParts = append(metaParts, orig)
		}
		if w.Year != "" {
			metaParts = append(metaParts, w.Year)
		}
		if w.Rating > 0 {
			metaParts = append(metaParts, fmt.Sprintf("TMDB ★ %.1f", w.Rating))
		}
		if len(w.Genres) > 0 {
			gMax := 2
			if len(w.Genres) < gMax {
				gMax = len(w.Genres)
			}
			metaParts = append(metaParts, strings.Join(w.Genres[:gMax], " / "))
		}

		// Emby 观影页只呈现影迷视角标签（年代/流派/常伴终端），不堆砌直放/码率等运维词汇
		var specs []string
		if w.MediaType == "movie" {
			specs = append(specs, "电影院线")
		} else {
			specs = append(specs, "剧集追更")
		}
		for _, g := range w.Genres {
			if len(specs) < 3 {
				specs = append(specs, g)
			}
		}
		if topClient != "私人放映终端" && len(specs) < 4 {
			specs = append(specs, topClient)
		}

		wHrs := formatHoursHuman(w.WatchSeconds)
		var story string
		var thirdMetric MetricCell
		if w.MediaType == "tv" {
			epNote := ""
			if w.EpisodeCount > 0 {
				epNote = fmt.Sprintf("走过 %d 集剧情，", w.EpisodeCount)
				thirdMetric = MetricCell{Value: strconv.Itoa(w.EpisodeCount), Unit: "集", Label: "累计追看集数"}
			} else {
				avgMin := int(math.Max(1, math.Round(float64(w.WatchSeconds)/60.0/float64(maxInt(1, w.PlayCount)))))
				thirdMetric = MetricCell{Value: strconv.Itoa(avgMin), Unit: "分钟", Label: "场均银幕停留"}
			}
			story = fmt.Sprintf("累计点播 %d 次会话，%s倾注 %s 小时银幕时光，成为本周期最长情的剧集陪伴。",
				w.PlayCount, epNote, wHrs)
		} else {
			avgMin := int(math.Max(1, math.Round(float64(w.WatchSeconds)/60.0/float64(maxInt(1, w.PlayCount)))))
			thirdMetric = MetricCell{Value: strconv.Itoa(avgMin), Unit: "分钟", Label: "场均银幕停留"}
			story = fmt.Sprintf("在私人银幕沉浸放映 %s 小时（点亮 %d 次会话），把客厅变成专属的暗房影院。",
				wHrs, w.PlayCount)
		}

		ed.Spotlights = append(ed.Spotlights, SpotlightSlide{
			RankBadge:    rankLabels[i],
			Title:        w.Title,
			OriginalLine: strings.Join(metaParts, " · "),
			Specs:        specs,
			Story:        story,
			PosterURL:    w.PosterURL,
			BackdropURL:  w.BackdropURL,
			InlineMetrics: []MetricCell{
				{Value: wHrs, Unit: "小时", Label: "单片累计沉浸"},
				{Value: strconv.Itoa(w.PlayCount), Unit: "次", Label: "点亮放映会话"},
				thirdMetric,
			},
		})
	}

	if len(em.TopWorks) > 0 {
		top0 := em.TopWorks[0]
		ed.Journals = append(ed.Journals, JournalCard{
			Tag:         fmt.Sprintf("年度最长情陪伴 · %d 次点亮", top0.PlayCount),
			Title:       fmt.Sprintf("《%s》与 %02d:00 的私人黄金档", top0.Title, em.Circadian.PrimeHour),
			Description: fmt.Sprintf("你最常在 %02d:00 时段打开 %s，为这部作品驻留 %s 小时，沉浸在专属的光影节奏里。", em.Circadian.PrimeHour, topClient, formatHoursHuman(top0.WatchSeconds)),
			BackdropURL: top0.BackdropURL,
			PosterURL:   top0.PosterURL,
		})
	}
	if nt := em.Circadian.LatestNightTicket; nt != nil {
		ed.Journals = append(ed.Journals, JournalCard{
			Tag:         fmt.Sprintf("年度最晚散场 · %s %s", nt.Date, nt.Clock),
			Title:       fmt.Sprintf("凌晨未眠的《%s》", nt.Title),
			Description: fmt.Sprintf("在 %s 凌晨 %s 散场，单场驻留 %d 分钟；全年共有 %.1f%% 的放映发生在深夜。", nt.Date, nt.Clock, nt.DurationMin, em.Circadian.NightOwlPct),
			BackdropURL: nt.BackdropURL,
			PosterURL:   nt.PosterURL,
		})
	}

	ed.SeasonStamps = buildSeasonStampsFromMonthly(em.WatchOverview.Monthly, em.TopWorks, "场放映")

	posters, pTitles := collectTopPosters(em.TopWorks, 5)
	heroBadge := "NO.1 · CINEMA"
	if len(em.TopWorks) > 0 {
		heroBadge = fmt.Sprintf("NO.1 · %s HRS", formatHoursHuman(em.TopWorks[0].WatchSeconds))
	}
	ed.SharePoster = SharePosterPayload{
		IssueHeader:  "EMBY CINEMA · " + tag,
		SealStamp:    "银幕藏票",
		PersonaTitle: ed.Persona.Title,
		PersonaQuote: ed.Persona.Summary,
		HeroBadge:    heroBadge,
		Posters:      posters,
		PosterTitles: pTitles,
		Stats:        ed.StripMetrics,
		Colophon:     buildColophonText(cfg, actor, !isMember && em.TargetUserName == "", "EMBY"),
	}
	if ed.EasterEgg != nil {
		ed.SharePoster.EasterEggTag = ed.EasterEgg.Tag
		ed.SharePoster.EasterEggText = ed.EasterEgg.Text
	}
	return ed
}

// ==================== 3. Plex 专属分册编译器 ====================

func compilePlexEdition(px *pluginsdk.PlexAnnualStatsResponse, period PeriodOption, cfg Config, actor string, isMember bool) *SourceEditionReport {
	tag := periodTagShort(period)
	ed := &SourceEditionReport{
		Source:        SourcePlex,
		Available:     px != nil && px.Configured,
		BrandPill:     "PLEX ARCHIVE · MONOGRAPH " + tag,
		BrandSubtitle: "来自你 Plex 媒体库的分区策展版图、母带编码矩阵与放映档案",
		Persona:       derivePlexPersona(px),
		PlexDetail:    px,
	}
	if px == nil || !px.Configured {
		ed.ModeNote = "当前宿主未启用 Plex 媒体服务器"
		ed.HeroNumber = "—"
		ed.HeroUnit = "尚未连接 Plex"
		ed.HeroProse = "在系统设定中接入 Plex Media Server 后，即可开启分区母带策展与观影年鉴。"
		return ed
	}

	ed.ServerName = px.ServerName
	ed.TargetAccount = px.TargetUserName
	ed.Taste = &px.Taste
	ed.EasterEgg = derivePlexEasterEgg(px)
	ed.Credits = collectPlexCredits(px)
	hasWatch := px.WatchOverview.TotalSessions > 0
	totalWorks := px.LibrarySummary.MovieTotal + px.LibrarySummary.SeriesTotal
	ed.HasActivity = hasWatch || totalWorks > 0

	if hasWatch {
		ed.Circadian = &px.Circadian
		ed.MonthlySeries = px.WatchOverview.MonthlyWatch
		hrsStr := formatHoursHuman(px.WatchOverview.TotalWatchSeconds)
		ed.HeroNumber = hrsStr
		ed.HeroUnit = "小时 Plex 银幕放映"
		ed.HeroProse = fmt.Sprintf(
			"在 %s 点亮 %d 次 Plex 会话（覆盖 %d 影 %d 剧），依托 %d 大分类影库与 %.1f Mbps 峰值母带画质呈现。",
			period.Label, px.WatchOverview.TotalSessions, px.WatchOverview.UniqueMovies, px.WatchOverview.UniqueSeries,
			px.LibrarySummary.SectionCount, px.CodecMatrix.PeakBitrateMbps,
		)
		ed.StripMetrics = []MetricCell{
			{Value: hrsStr, Unit: "小时", Label: "Plex 放映总时长"},
			{Value: fmt.Sprintf("%d影 · %d剧", px.WatchOverview.UniqueMovies, px.WatchOverview.UniqueSeries), Label: "点亮馆藏作品"},
			{Value: fmt.Sprintf("%.1f%%", px.CodecMatrix.HEVCOrAV1Pct), Label: "HEVC / AV1 母带率"},
			{Value: fmt.Sprintf("%.1f Mbps", px.CodecMatrix.PeakBitrateMbps), Label: "馆藏峰值码率"},
		}
		if px.Circadian.FirstWatchTicket != nil {
			ed.Tickets = append(ed.Tickets, *px.Circadian.FirstWatchTicket)
		}
		if px.Circadian.LatestNightTicket != nil {
			ed.Tickets = append(ed.Tickets, *px.Circadian.LatestNightTicket)
		}
		if px.Circadian.LastWatchTicket != nil {
			ed.Tickets = append(ed.Tickets, *px.Circadian.LastWatchTicket)
		}
		ed.SeasonStamps = buildSeasonStampsFromMonthly(px.WatchOverview.MonthlyWatch, px.TopWorks, "场放映")
	} else {
		ed.ModeNote = "母带策展年鉴模式（当前周期播放会话 0 次）"
		ed.MonthlySeries = px.LibrarySummary.MonthlyAdded
		ed.HeroNumber = formatIntComma(int64(totalWorks))
		ed.HeroUnit = fmt.Sprintf("部影视典藏（%d 大分区）", px.LibrarySummary.SectionCount)
		ed.HeroProse = fmt.Sprintf(
			"Plex 私人资料馆横跨 %d 座专题影库（%s 电影 · %s 剧集 · %s 集），总片长 %s 小时；本周期新增入库 %s 部，当前无播放会话记录。",
			px.LibrarySummary.SectionCount,
			formatIntComma(int64(px.LibrarySummary.MovieTotal)),
			formatIntComma(int64(px.LibrarySummary.SeriesTotal)),
			formatIntComma(int64(px.LibrarySummary.EpisodeTotal)),
			formatIntComma(int64(math.Round(px.LibrarySummary.TotalDurationHours))),
			formatIntComma(int64(px.LibrarySummary.AddedInPeriod)),
		)
		ed.StripMetrics = []MetricCell{
			{Value: formatIntComma(int64(totalWorks)), Unit: "部", Label: fmt.Sprintf("%d 大分区馆藏总量", px.LibrarySummary.SectionCount)},
			{Value: formatIntComma(int64(math.Round(px.LibrarySummary.TotalDurationHours))), Unit: "小时", Label: "全库可放映总片长"},
			{Value: fmt.Sprintf("%.1f%%", px.CodecMatrix.HEVCOrAV1Pct), Label: "HEVC / AV1 编码率"},
			{Value: fmt.Sprintf("%.1f Mbps", px.CodecMatrix.PeakBitrateMbps), Label: "最高参考级码率"},
		}
		ed.SeasonStamps = buildSeasonStampsFromMonthly(px.LibrarySummary.MonthlyAdded, px.TopWorks, "部入库")
	}

	ed.Gallery = px.TopWorks
	rankLabels := []string{"NO.1 · 殿堂之冠", "NO.2 · 口碑甄选", "NO.3 · 视听母带", "NO.4 · 策展焦点", "NO.5 · 典藏必看"}
	if hasWatch {
		rankLabels = []string{"TOP 1 · Plex 至爱", "TOP 2 · 银幕热播", "TOP 3 · 高分完播", "TOP 4 · 深夜精选", "TOP 5 · 年度严选"}
	}
	for i, w := range px.TopWorks {
		if i >= 5 {
			break
		}
		var metaParts []string
		if w.OriginalTitle != "" && w.OriginalTitle != w.Title {
			metaParts = append(metaParts, w.OriginalTitle)
		}
		if w.Year != "" {
			metaParts = append(metaParts, w.Year)
		}
		if w.LibraryName != "" {
			metaParts = append(metaParts, "分区："+w.LibraryName)
		}
		if w.Rating > 0 {
			metaParts = append(metaParts, fmt.Sprintf("★ %.1f", w.Rating))
		}

		specs := append([]string(nil), w.Specs...)
		if w.LibraryName != "" && len(specs) < 4 {
			specs = append(specs, w.LibraryName)
		}

		var story string
		var inline []MetricCell
		if hasWatch && w.PlayCount > 0 {
			wHrs := formatHoursHuman(w.WatchSeconds)
			story = fmt.Sprintf("在 Plex「%s」分区累计点播 %d 次（沉浸 %s 小时），原生母带流畅享影院级画质与音场。",
				nonEmptyStr(w.LibraryName, "精选"), w.PlayCount, wHrs)
			inline = []MetricCell{
				{Value: wHrs, Unit: "小时", Label: "Plex 累计放映"},
				{Value: strconv.Itoa(w.PlayCount), Unit: "次", Label: "点播会话"},
				{Value: fmt.Sprintf("%.1f", maxFloat(w.Rating, 8.0)), Unit: "★", Label: "口碑评分"},
			}
		} else {
			durHrs := formatHoursHuman(w.WatchSeconds)
			brLabel := fmt.Sprintf("%.1f", w.BitrateMbps)
			if w.BitrateMbps <= 0 {
				brLabel = fmt.Sprintf("%.1f", px.CodecMatrix.AvgBitrateMbps)
			}
			story = fmt.Sprintf("典藏于 Plex「%s」专题分区，口碑评分高达 %.1f 分，母带流规格经 Plex 引擎原生索引就绪，随时静候点亮。",
				nonEmptyStr(w.LibraryName, "核心"), w.Rating)
			inline = []MetricCell{
				{Value: fmt.Sprintf("%.1f", w.Rating), Unit: "/ 10", Label: "观众口碑评分"},
				{Value: brLabel, Unit: "Mbps", Label: "母带视频码率"},
				{Value: durHrs, Unit: "小时", Label: "单部标准片长"},
			}
		}

		ed.Spotlights = append(ed.Spotlights, SpotlightSlide{
			RankBadge:     rankLabels[i],
			Title:         w.Title,
			OriginalLine:  strings.Join(metaParts, " · "),
			Specs:         specs,
			Story:         story,
			PosterURL:     w.PosterURL,
			BackdropURL:   w.BackdropURL,
			InlineMetrics: inline,
		})
	}

	if px.CodecMatrix.PeakBitrateTitle != "" {
		b0, p0 := "", ""
		if len(ed.Spotlights) > 0 {
			b0 = ed.Spotlights[0].BackdropURL
			p0 = ed.Spotlights[0].PosterURL
		}
		ed.Journals = append(ed.Journals, JournalCard{
			Tag:         fmt.Sprintf("参考级母带巅峰 · %.1f Mbps", px.CodecMatrix.PeakBitrateMbps),
			Title:       fmt.Sprintf("《%s》领衔高码率视听馆藏", px.CodecMatrix.PeakBitrateTitle),
			Description: fmt.Sprintf("全库平均码率 %.1f Mbps，4K 占比 %.1f%%，HEVC/AV1 现代编码覆盖率达 %.1f%%。", px.CodecMatrix.AvgBitrateMbps, px.CodecMatrix.FourKPct, px.CodecMatrix.HEVCOrAV1Pct),
			BackdropURL: b0,
			PosterURL:   p0,
		})
	}
	if len(px.LibrarySummary.SectionBreakdown) > 0 {
		s0 := px.LibrarySummary.SectionBreakdown[0]
		b1, p1 := "", ""
		if len(ed.Spotlights) > 1 {
			b1 = ed.Spotlights[1].BackdropURL
			p1 = ed.Spotlights[1].PosterURL
		} else if len(ed.Spotlights) > 0 {
			b1 = ed.Spotlights[0].BackdropURL
			p1 = ed.Spotlights[0].PosterURL
		}
		ed.Journals = append(ed.Journals, JournalCard{
			Tag:         fmt.Sprintf("%d 大专题影库 · 首席分区", px.LibrarySummary.SectionCount),
			Title:       fmt.Sprintf("「%s」冠绝全库（%d 部作品）", s0.Name, s0.Count),
			Description: fmt.Sprintf("占 Plex 总馆藏 %.1f%%，横跨 %d 年影史（%d—%d），构成最具辨识度的私人策展底色。", s0.SharePct, px.Taste.SpanYears, px.Taste.OldestYear, px.Taste.NewestYear),
			BackdropURL: b1,
			PosterURL:   p1,
		})
	}

	posters, pTitles := collectTopPosters(px.TopWorks, 5)
	heroBadge := "NO.1 · ARCHIVE"
	if len(px.TopWorks) > 0 {
		if hasWatch && px.TopWorks[0].PlayCount > 0 {
			heroBadge = fmt.Sprintf("NO.1 · %s HRS", formatHoursHuman(px.TopWorks[0].WatchSeconds))
		} else if px.TopWorks[0].Rating > 0 {
			heroBadge = fmt.Sprintf("NO.1 · ★ %.1f", px.TopWorks[0].Rating)
		}
	}
	ed.SharePoster = SharePosterPayload{
		IssueHeader:  "PLEX ARCHIVE · " + tag,
		SealStamp:    "典藏母带",
		PersonaTitle: ed.Persona.Title,
		PersonaQuote: ed.Persona.Summary,
		HeroBadge:    heroBadge,
		Posters:      posters,
		PosterTitles: pTitles,
		Stats:        ed.StripMetrics,
		Colophon:     buildColophonText(cfg, actor, !isMember && px.TargetUserName == "", "PLEX"),
	}
	if ed.EasterEgg != nil {
		ed.SharePoster.EasterEggTag = ed.EasterEgg.Tag
		ed.SharePoster.EasterEggText = ed.EasterEgg.Text
	}
	return ed
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func nonEmptyStr(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return fallback
}

// ==================== 4. 并发三源采集编排与 KV 缓存 ====================

type reportQueryParams struct {
	PeriodKey   string
	Scope       string // global | member
	MPUser      string
	EmbyServer  string
	EmbyUserID  string
	EmbyUser    string
	PlexServer  string
	PlexAccount string
	PlexUser    string
	Force       bool
}

type cachedReportEnvelope struct {
	SavedAtUnix int64              `json:"saved_at_unix"`
	Bundle      AnnualReportBundle `json:"bundle"`
}

func (p *AnnualReportPlugin) buildAnnualReportBundle(ctx context.Context, actor string, isSuperuser bool, qp reportQueryParams) (*AnnualReportBundle, error) {
	p.mu.RLock()
	cfg := p.cfg
	host := p.host
	hostSupported := p.hostSupported
	p.mu.RUnlock()

	now := time.Now()
	periodKey := strings.TrimSpace(qp.PeriodKey)
	if periodKey == "" || periodKey == "auto" {
		periodKey = cfg.DefaultPeriod
	}
	period := resolvePeriodOption(periodKey, now)

	// 严格权限与物理隔离：非超管无条件锁定为 member 视角与本人身份！
	isMemberScope := !isSuperuser || strings.EqualFold(strings.TrimSpace(qp.Scope), "member")
	if !isSuperuser {
		mappedEmby, mappedPlex := cfg.resolveMappedAccounts(actor)
		qp.Scope = "member"
		qp.MPUser = actor
		qp.EmbyUserID = ""
		qp.EmbyUser = mappedEmby
		qp.PlexAccount = ""
		qp.PlexUser = mappedPlex
	} else if isMemberScope && qp.MPUser != "" && qp.EmbyUserID == "" && qp.EmbyUser == "" && qp.PlexAccount == "" && qp.PlexUser == "" {
		mappedEmby, mappedPlex := cfg.resolveMappedAccounts(qp.MPUser)
		qp.EmbyUser = mappedEmby
		qp.PlexUser = mappedPlex
	}

	if host == nil || !hostSupported {
		return &AnnualReportBundle{
			GeneratedAt:   now.Format(time.RFC3339),
			HostSupported: false,
			UpgradeHint:   "当前 MoviePilot-Neo-Go 核心版本尚未包含年度统计能力桥（stats.annual.v1），请将主程序升级至最新二进制后重载本插件。",
			Period:        period,
			AvailablePeriod: []PeriodOption{
				period,
				resolvePeriodOption("rolling:365d", now),
				resolvePeriodOption("all_time", now),
			},
			Viewer: ViewerContext{
				Actor:             actor,
				IsSuperuser:       isSuperuser,
				Scope:             "global",
				DefaultTheme:      cfg.DefaultTheme,
				RecommendedSource: SourceMoviePilot,
			},
			Editions: map[SourceID]*SourceEditionReport{},
		}, nil
	}

	cacheKey := fmt.Sprintf("annual_v4|%s|super:%t|scope:%s|mp:%s|es:%s|eu:%s:%s|ps:%s|pu:%s:%s",
		period.Key, isSuperuser, qp.Scope, strings.ToLower(qp.MPUser),
		strings.ToLower(qp.EmbyServer), qp.EmbyUserID, strings.ToLower(qp.EmbyUser),
		strings.ToLower(qp.PlexServer), qp.PlexAccount, strings.ToLower(qp.PlexUser),
	)

	if !qp.Force && cfg.CacheMinutes > 0 {
		var env cachedReportEnvelope
		if found, err := host.KVGet(ctx, cacheKey, &env); err == nil && found {
			ttlSec := int64(cfg.CacheMinutes) * 60
			if now.Unix()-env.SavedAtUnix <= ttlSec && len(env.Bundle.Editions) > 0 {
				cachedBundle := env.Bundle
				cachedBundle.Cached = true
				return &cachedBundle, nil
			}
		}
	}

	var (
		wg       sync.WaitGroup
		mpResp   *pluginsdk.MPAnnualStatsResponse
		embyResp *pluginsdk.EmbyAnnualStatsResponse
		plexResp *pluginsdk.PlexAnnualStatsResponse
		servers  []pluginsdk.AnnualMediaServerOverview
		mpUsers  []string
	)

	wg.Add(3)
	go func() {
		defer wg.Done()
		mpQ := pluginsdk.MPAnnualStatsQuery{
			StartDate: period.StartDate,
			EndDate:   period.EndDate,
		}
		if isMemberScope {
			mpQ.Username = nonEmptyStr(qp.MPUser, actor)
		}
		res, err := host.GetMPAnnualStats(ctx, mpQ)
		if err == nil && res != nil {
			mpResp = res
			if len(res.Servers) > 0 && isSuperuser {
				servers = res.Servers
			}
		}
	}()

	go func() {
		defer wg.Done()
		emQ := pluginsdk.EmbyAnnualStatsQuery{
			Server:    qp.EmbyServer,
			StartDate: period.StartDate,
			EndDate:   period.EndDate,
		}
		if isMemberScope {
			emQ.UserID = qp.EmbyUserID
			if emQ.UserID == "" {
				emQ.Username = nonEmptyStr(qp.EmbyUser, actor)
			}
		} else if qp.EmbyUserID != "" {
			emQ.UserID = qp.EmbyUserID
		}
		if res, err := host.GetEmbyAnnualStats(ctx, emQ); err == nil {
			embyResp = res
		}
	}()

	go func() {
		defer wg.Done()
		pxQ := pluginsdk.PlexAnnualStatsQuery{
			Server:    qp.PlexServer,
			StartDate: period.StartDate,
			EndDate:   period.EndDate,
		}
		if isMemberScope {
			pxQ.AccountID = qp.PlexAccount
			if pxQ.AccountID == "" {
				pxQ.Username = nonEmptyStr(qp.PlexUser, actor)
			}
		} else if qp.PlexAccount != "" {
			pxQ.AccountID = qp.PlexAccount
		}
		if res, err := host.GetPlexAnnualStats(ctx, pxQ); err == nil {
			plexResp = res
		}
	}()

	if isSuperuser {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if users, err := host.ListMPUsers(ctx); err == nil {
				for _, u := range users {
					if u.IsActive && strings.TrimSpace(u.Name) != "" {
						mpUsers = append(mpUsers, u.Name)
					}
				}
			}
		}()
	}
	wg.Wait()

	if isSuperuser && len(servers) == 0 {
		if srvs, err := host.ListAnnualMediaServers(ctx); err == nil {
			servers = srvs
		}
	}

	var mpYears, emYears, pxYears []int
	if mpResp != nil {
		mpYears = mpResp.AvailableYears
	}
	if embyResp != nil {
		emYears = embyResp.AvailableYears
	}
	if plexResp != nil {
		pxYears = plexResp.AvailableYears
	}
	availPeriods := buildAvailablePeriods(now, mpYears, emYears, pxYears)

	targetLabelActor := actor
	if isSuperuser && isMemberScope && qp.MPUser != "" {
		targetLabelActor = qp.MPUser
	}

	mpEd := compileMoviePilotEdition(mpResp, period, cfg, targetLabelActor, isMemberScope)
	emEd := compileEmbyEdition(embyResp, period, cfg, targetLabelActor, isMemberScope)
	pxEd := compilePlexEdition(plexResp, period, cfg, targetLabelActor, isMemberScope)

	// 智能推荐首选激活频道
	recSource := SourceEmby
	switch cfg.DefaultSource {
	case "moviepilot":
		recSource = SourceMoviePilot
	case "emby":
		if emEd.Available {
			recSource = SourceEmby
		} else {
			recSource = SourceMoviePilot
		}
	case "plex":
		if pxEd.Available {
			recSource = SourcePlex
		} else {
			recSource = SourceMoviePilot
		}
	default:
		if emEd.Available && emEd.HasActivity {
			recSource = SourceEmby
		} else if mpEd.Available && mpEd.HasActivity {
			recSource = SourceMoviePilot
		} else if pxEd.Available && pxEd.HasActivity {
			recSource = SourcePlex
		} else if emEd.Available {
			recSource = SourceEmby
		} else {
			recSource = SourceMoviePilot
		}
	}

	scopeLabel := "global"
	if isMemberScope {
		scopeLabel = "member"
	}

	bundle := &AnnualReportBundle{
		GeneratedAt:     now.Format(time.RFC3339),
		Cached:          false,
		HostSupported:   true,
		Period:          period,
		AvailablePeriod: availPeriods,
		Viewer: ViewerContext{
			Actor:             actor,
			IsSuperuser:       isSuperuser,
			Scope:             scopeLabel,
			SelectedMPUser:    qp.MPUser,
			SelectedEmbyUser:  nonEmptyStr(qp.EmbyUserID, qp.EmbyUser),
			SelectedPlexAcc:   nonEmptyStr(qp.PlexAccount, qp.PlexUser),
			DefaultTheme:      cfg.DefaultTheme,
			RecommendedSource: recSource,
			Servers:           servers,
			MPUsers:           mpUsers,
		},
		Editions: map[SourceID]*SourceEditionReport{
			SourceMoviePilot: mpEd,
			SourceEmby:       emEd,
			SourcePlex:       pxEd,
		},
	}

	if cfg.CacheMinutes > 0 {
		saveCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = host.KVSet(saveCtx, cacheKey, cachedReportEnvelope{
			SavedAtUnix: now.Unix(),
			Bundle:      *bundle,
		})
		cancel()
	}

	return bundle, nil
}
