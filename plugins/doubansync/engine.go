package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	doubanRSSFetchAttempts   = 2
	doubanRSSFetchTimeoutSec = 45
	doubanRSSRetryDelay      = 2 * time.Second
)

var (
	reChineseSeason   = regexp.MustCompile(`^(?P<base>.+?)\s*第\s*(?P<num>[0-9]{1,2}|[一二两三四五六七八九十]{1,3})\s*[季部](?:\s*$|\s+.*$)`)
	reEnglishSeason   = regexp.MustCompile(`(?i)^(?P<base>.+?)\s+(?:season\s*|s)(?P<num>0?[1-9]|[1-9][0-9])\s*$`)
	reHostStatusInErr = regexp.MustCompile(`\((\d{3})\)`)
)

// HostAPI 抽象插件依赖的宿主能力桥，便于单元测试注入假实现。
type HostAPI interface {
	ConfigSave(ctx context.Context, cfg map[string]any) error
	FetchRSSFeed(ctx context.Context, req pluginsdk.RSSFetchRequest) (*pluginsdk.RSSFetchResponse, error)
	GetDoubanMetadata(ctx context.Context, doubanID string, mediaType string) (*pluginsdk.DoubanMetadataResponse, error)
	ConvertMediaIdentity(ctx context.Context, req pluginsdk.MediaIdentityConvertRequest) (*pluginsdk.MediaCandidate, error)
	SearchMedia(ctx context.Context, req pluginsdk.MediaSearchRequest) (*pluginsdk.MediaSearchResponse, error)
	RecognizeMedia(ctx context.Context, req pluginsdk.MediaRecognizeRequest) (*pluginsdk.MediaRecognizeResponse, error)
	GetTMDBMetadata(ctx context.Context, mediaType string, tmdbID int, language string) (*pluginsdk.TMDBMetadataResponse, error)
	GetTMDBTVEpisodesWithOptions(ctx context.Context, tmdbID int, opts pluginsdk.TMDBTVEpisodesOptions) (*pluginsdk.TMDBTVEpisodesResponse, error)
	CheckMediaLibraryExists(ctx context.Context, req pluginsdk.MediaLibraryExistsRequest) (*pluginsdk.MediaLibraryExistsResponse, error)
	UserHasSubscribe(ctx context.Context, req pluginsdk.SubscribeExistsRequest) (bool, error)
	AddSubscribe(ctx context.Context, req pluginsdk.AddSubscribeRequest) (*pluginsdk.AddSubscribeResponse, error)
	SendMessage(ctx context.Context, req pluginsdk.NotifyMessageRequest) (*pluginsdk.NotifySendResponse, error)
}

type resolvedMedia struct {
	Title        string
	Year         string
	Type         string // 电影 | 电视剧
	TMDBID       int
	IMDBID       string
	DoubanID     string
	MediaSource  string
	MediaID      string
	Poster       string
	Backdrop     string
	Overview     string
	Vote         float64
	Season       *int
	TotalEpisode *int
}

type sequelMatch struct {
	TMDBID       int
	Season       int
	BaseTitle    string
	Year         string
	TotalEpisode int
}

func normalizeTypeCN(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "movie", "电影", "film":
		return "电影"
	case "tv", "tv_series", "tvseries", "电视剧", "series", "show", "anime", "综艺", "动漫", "剧集":
		return "电视剧"
	default:
		return ""
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func firstNonZeroFloat(values ...float64) float64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}

func normalizePosterURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "/assets/") || strings.Contains(low, "/assets/no-image") {
		return ""
	}
	// 含显式协议（含 javascript:/data:/http:/https:）或协议相对路径（//evil）时严格走 http(s) 白名单。
	if strings.Contains(s, ":") || strings.HasPrefix(s, "//") {
		return sanitizeHTTPURL(s)
	}
	if strings.ContainsAny(s, " \t\r\n") || strings.Contains(s, "..") {
		return ""
	}
	if strings.HasPrefix(s, "/") {
		return sanitizeHTTPURL("https://image.tmdb.org/t/p/w500" + s)
	}
	return sanitizeHTTPURL("https://image.tmdb.org/t/p/w500/" + s)
}

func parseSeasonNumber(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(s); err == nil {
		if n >= 1 && n <= 99 {
			return n, true
		}
		return 0, false
	}
	digits := map[rune]int{
		'一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
		'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
	}
	runes := []rune(s)
	if len(runes) == 1 {
		if runes[0] == '十' {
			return 10, true
		}
		if v, ok := digits[runes[0]]; ok {
			return v, true
		}
		return 0, false
	}
	if len(runes) == 2 {
		if runes[0] == '十' {
			if v, ok := digits[runes[1]]; ok {
				return 10 + v, true
			}
		} else if runes[1] == '十' {
			if v, ok := digits[runes[0]]; ok {
				return v * 10, true
			}
		}
		return 0, false
	}
	if len(runes) == 3 && runes[1] == '十' {
		v1, ok1 := digits[runes[0]]
		v2, ok2 := digits[runes[2]]
		if ok1 && ok2 {
			return v1*10 + v2, true
		}
	}
	return 0, false
}

// extractSeasonFromTitle 从豆瓣标题中解析显式季号（支持「第X季/部」、Season X / SX 及尾部续集数字）。
func extractSeasonFromTitle(title string) (string, int, bool) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return "", 0, false
	}
	if m := reChineseSeason.FindStringSubmatch(trimmed); len(m) >= 3 {
		base := strings.TrimRight(strings.TrimSpace(m[1]), " ：:·-")
		if n, ok := parseSeasonNumber(m[2]); ok && base != "" {
			return base, n, true
		}
	}
	if m := reEnglishSeason.FindStringSubmatch(trimmed); len(m) >= 3 {
		base := strings.TrimRight(strings.TrimSpace(m[1]), " ：:·-")
		if n, ok := parseSeasonNumber(m[2]); ok && base != "" {
			return base, n, true
		}
	}
	return parseSequelTitle(trimmed)
}

func firstValidSeason(candidates ...*int) *int {
	for _, s := range candidates {
		if s != nil && *s > 0 {
			v := *s
			return &v
		}
	}
	return nil
}

func compactTitle(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func validSequelBase(base string) bool {
	runes := []rune(strings.TrimSpace(base))
	if len(runes) < 3 {
		return false
	}
	last := runes[len(runes)-1]
	if last >= '0' && last <= '9' {
		return false
	}
	for _, r := range runes {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// parseSequelTitle 从豆瓣标题尾部裸数字推导「原剧标题 + 季号」，规则与原版一致。
func parseSequelTitle(title string) (string, int, bool) {
	m := reTrailingSeason.FindStringSubmatch(strings.TrimSpace(title))
	if len(m) < 3 {
		return "", 0, false
	}
	base := strings.TrimSpace(m[1])
	season, err := strconv.Atoi(m[2])
	if err != nil || season < 2 || season > 20 {
		return "", 0, false
	}
	if !validSequelBase(base) {
		return "", 0, false
	}
	return base, season, true
}

func findUniqueExactTV(items []pluginsdk.MediaCandidate, base string) int {
	want := compactTitle(base)
	if want == "" {
		return 0
	}
	ids := map[int]bool{}
	for _, c := range items {
		if normalizeTypeCN(c.Type) != "电视剧" {
			continue
		}
		matched := compactTitle(c.Title) == want || compactTitle(c.OriginalTitle) == want
		if !matched {
			continue
		}
		if c.TMDBID <= 0 {
			return 0
		}
		ids[c.TMDBID] = true
	}
	if len(ids) != 1 {
		return 0
	}
	for id := range ids {
		return id
	}
	return 0
}

func subscriptionUsername(nickname string) string {
	nickname = strings.TrimSpace(nickname)
	if nickname != "" {
		return "豆瓣" + nickname + "想看"
	}
	return "豆瓣想看"
}

func mediaDisplayName(m *resolvedMedia) string {
	if m == nil {
		return ""
	}
	if strings.TrimSpace(m.Year) != "" {
		return fmt.Sprintf("%s (%s)", m.Title, m.Year)
	}
	return m.Title
}

func intPtrValue(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func (p *DoubanSyncPlugin) resolveMedia(ctx context.Context, host HostAPI, item FeedItem) (*resolvedMedia, string) {
	if host == nil {
		return nil, "宿主未连接"
	}
	if ctx.Err() != nil {
		return nil, "同步已取消"
	}

	var dbInfo *pluginsdk.DoubanMetadataResponse
	var dbErr error
	if info, err := host.GetDoubanMetadata(ctx, item.DoubanID, ""); err != nil {
		dbErr = err
		if ctx.Err() != nil {
			return nil, "同步已取消"
		}
		pluginsdk.LogWarn("豆瓣条目详情查询失败，尝试识别回退", map[string]any{"douban_id": item.DoubanID, "error": err.Error()})
	} else if info != nil {
		if info.RateLimited {
			return nil, "豆瓣接口限流"
		}
		dbInfo = info
	}

	title := strings.TrimSpace(item.Title)
	year := ""
	typeCN := ""
	if dbInfo != nil {
		if t := strings.TrimSpace(dbInfo.Title); t != "" {
			title = t
		}
		year = strings.TrimSpace(dbInfo.Year)
		typeCN = normalizeTypeCN(dbInfo.MediaType)
	}
	if title == "" {
		return nil, "缺少标题"
	}

	var explicitSeason *int
	if _, s, ok := extractSeasonFromTitle(title); ok {
		v := s
		explicitSeason = &v
	} else if _, s, ok := extractSeasonFromTitle(item.Title); ok {
		v := s
		explicitSeason = &v
	}

	if ctx.Err() != nil {
		return nil, "同步已取消"
	}

	// 1) 豆瓣身份 → TMDB（与原版 RECOGNIZE_SOURCE=themoviedb 优先路径一致）
	var cand *pluginsdk.MediaCandidate
	var seasonHint *int
	var convertErr error
	if c, err := host.ConvertMediaIdentity(ctx, pluginsdk.MediaIdentityConvertRequest{
		Source:       "douban",
		MediaID:      item.DoubanID,
		TargetSource: "tmdb",
		Type:         typeCN,
		Year:         year,
	}); err != nil {
		convertErr = err
		if ctx.Err() != nil {
			return nil, "同步已取消"
		}
		pluginsdk.LogWarn("豆瓣身份转换 TMDB 失败", map[string]any{"douban_id": item.DoubanID, "error": err.Error()})
	} else if c != nil && c.TMDBID > 0 {
		cand = c
		candType := firstNonEmpty(normalizeTypeCN(c.Type), typeCN)
		if candType == "电视剧" && explicitSeason != nil {
			// TMDB 原剧所有季共享同一 TV ID，MediaCandidate 不含季号；
			// 若豆瓣标题携带显式续集季号，先与 TMDB 季列表核验并保留解析季号，绝不静默覆写为 S01。
			seasonHint = p.resolveCandidateSeason(ctx, host, c, *explicitSeason)
		}
	}

	if ctx.Err() != nil {
		return nil, "同步已取消"
	}

	// 2) 续集条目回退：仅电视剧，唯一精确同名原剧 + 目标季在 TMDB 季列表核验通过
	if cand == nil && (typeCN == "电视剧" || (explicitSeason != nil && *explicitSeason >= 2)) {
		if seq, ok := p.resolveSequelIdentity(ctx, host, title, year); ok {
			return p.buildSequelMedia(ctx, host, item, dbInfo, seq), ""
		}
	}

	if ctx.Err() != nil {
		return nil, "同步已取消"
	}

	// 3) 宿主 NeoLex 识别
	var recErr error
	recDegraded := false
	if cand == nil {
		rec, err := host.RecognizeMedia(ctx, pluginsdk.MediaRecognizeRequest{
			Title:     title,
			Year:      year,
			MediaType: typeCN,
			DoubanID:  item.DoubanID,
		})
		if err != nil {
			recErr = err
			if ctx.Err() != nil {
				return nil, "同步已取消"
			}
			pluginsdk.LogWarn("宿主媒体识别失败", map[string]any{"douban_id": item.DoubanID, "title": title, "error": err.Error()})
		} else if rec != nil {
			if rec.Degraded {
				recDegraded = true
			}
			if typeCN == "" {
				typeCN = normalizeTypeCN(rec.Type)
			}
			if year == "" {
				year = strings.TrimSpace(rec.Year)
			}
			recSeason := firstValidSeason(rec.Season, explicitSeason)
			if rec.TMDBID > 0 {
				cand = &pluginsdk.MediaCandidate{
					Title:         firstNonEmpty(rec.Title, title),
					OriginalTitle: rec.OriginalTitle,
					Year:          firstNonEmpty(rec.Year, year),
					Type:          firstNonEmpty(normalizeTypeCN(rec.Type), typeCN),
					TMDBID:        rec.TMDBID,
					IMDBID:        rec.IMDBID,
					DoubanID:      item.DoubanID,
					Poster:        rec.Poster,
					Backdrop:      rec.Backdrop,
					Overview:      rec.Overview,
					Vote:          rec.VoteAverage,
				}
				seasonHint = recSeason
			} else if rec.Recognized && strings.TrimSpace(rec.MediaSource) != "" && strings.TrimSpace(rec.MediaID) != "" {
				m := p.mediaFromRecognize(item, dbInfo, rec, title, year, typeCN, recSeason)
				return m, ""
			}
		}
	}

	if cand != nil {
		return p.mediaFromCandidate(ctx, host, item, dbInfo, cand, title, year, typeCN, firstValidSeason(seasonHint, explicitSeason)), ""
	}

	if ctx.Err() != nil {
		return nil, "同步已取消"
	}

	// 4) 严格区分“RPC/网络临时错误或降级”与“正常返回未命中”：
	// 发生任何 RPC 错误/降级，或缺乏豆瓣详情/无法确定媒体类型时，绝不盲猜为「电视剧 S01」并写入永久去重历史。
	if dbErr != nil || convertErr != nil || recErr != nil || recDegraded {
		return nil, "元数据识别服务暂不可用，留待下次重试"
	}
	if dbInfo == nil || typeCN == "" {
		return nil, "未能确定媒体类型，留待下次重试"
	}
	return p.mediaFromDouban(item, dbInfo, title, year, typeCN, explicitSeason), ""
}

func (p *DoubanSyncPlugin) resolveCandidateSeason(ctx context.Context, host HostAPI, cand *pluginsdk.MediaCandidate, parsedSeason int) *int {
	s := parsedSeason
	if cand == nil || parsedSeason <= 0 {
		return nil
	}
	if parsedSeason == 1 {
		return &s
	}
	if _, ok := cand.Seasons[parsedSeason]; ok {
		return &s
	}
	if host != nil && cand.TMDBID > 0 {
		if epResp, err := host.GetTMDBTVEpisodesWithOptions(ctx, cand.TMDBID, pluginsdk.TMDBTVEpisodesOptions{Season: &s}); err == nil && epResp != nil {
			for _, se := range epResp.Seasons {
				if se.SeasonNumber == parsedSeason {
					return &s
				}
			}
			if epResp.Season != nil && *epResp.Season == parsedSeason {
				return &s
			}
		}
	}
	// 即便 TMDB 尚未录入未开播续集的季信息，也保留豆瓣标题解析出的显式季号，绝不静默覆写为 S01。
	return &s
}

func (p *DoubanSyncPlugin) mediaFromCandidate(ctx context.Context, host HostAPI, item FeedItem, dbInfo *pluginsdk.DoubanMetadataResponse, cand *pluginsdk.MediaCandidate, title, year, typeCN string, seasonHint *int) *resolvedMedia {
	var dbPoster, dbOverview, dbIMDB string
	var dbVote float64
	if dbInfo != nil {
		dbPoster = normalizePosterURL(dbInfo.PosterPath)
		dbOverview = strings.TrimSpace(dbInfo.Overview)
		dbIMDB = strings.TrimSpace(dbInfo.IMDBID)
		dbVote = dbInfo.VoteAverage
	}
	m := &resolvedMedia{
		Title:       firstNonEmpty(cand.Title, title),
		Year:        firstNonEmpty(cand.Year, year),
		Type:        firstNonEmpty(normalizeTypeCN(cand.Type), typeCN),
		TMDBID:      cand.TMDBID,
		IMDBID:      firstNonEmpty(cand.IMDBID, dbIMDB),
		DoubanID:    item.DoubanID,
		MediaSource: "tmdb",
		MediaID:     strconv.Itoa(cand.TMDBID),
		Poster:      firstNonEmpty(normalizePosterURL(cand.Poster), dbPoster, normalizePosterURL(item.Poster)),
		Backdrop:    normalizePosterURL(cand.Backdrop),
		Overview:    firstNonEmpty(cand.Overview, dbOverview),
		Vote:        firstNonZeroFloat(cand.Vote, dbVote),
	}
	if m.Type == "" {
		m.Type = "电视剧"
	}
	if m.Type == "电视剧" {
		season := 1
		if seasonHint != nil && *seasonHint > 0 {
			season = *seasonHint
		}
		m.Season = &season
		if eps, ok := cand.Seasons[season]; ok && len(eps) > 0 {
			n := len(eps)
			m.TotalEpisode = &n
		} else {
			p.fillSeasonEpisodes(ctx, host, m, season)
		}
	}
	return m
}

func (p *DoubanSyncPlugin) mediaFromRecognize(item FeedItem, dbInfo *pluginsdk.DoubanMetadataResponse, rec *pluginsdk.MediaRecognizeResponse, title, year, typeCN string, seasonHint *int) *resolvedMedia {
	var dbPoster, dbOverview, dbIMDB string
	var dbVote float64
	if dbInfo != nil {
		dbPoster = normalizePosterURL(dbInfo.PosterPath)
		dbOverview = strings.TrimSpace(dbInfo.Overview)
		dbIMDB = strings.TrimSpace(dbInfo.IMDBID)
		dbVote = dbInfo.VoteAverage
	}
	m := &resolvedMedia{
		Title:       firstNonEmpty(rec.Title, title),
		Year:        firstNonEmpty(rec.Year, year),
		Type:        firstNonEmpty(normalizeTypeCN(rec.Type), typeCN),
		TMDBID:      rec.TMDBID,
		IMDBID:      firstNonEmpty(rec.IMDBID, dbIMDB),
		DoubanID:    item.DoubanID,
		MediaSource: strings.TrimSpace(rec.MediaSource),
		MediaID:     strings.TrimSpace(rec.MediaID),
		Poster:      firstNonEmpty(normalizePosterURL(rec.Poster), dbPoster, normalizePosterURL(item.Poster)),
		Backdrop:    normalizePosterURL(rec.Backdrop),
		Overview:    firstNonEmpty(rec.Overview, dbOverview),
		Vote:        firstNonZeroFloat(rec.VoteAverage, dbVote),
	}
	if m.Type == "" {
		m.Type = "电视剧"
	}
	if m.Type == "电视剧" {
		season := 1
		if rec.Season != nil && *rec.Season > 0 {
			season = *rec.Season
		} else if seasonHint != nil && *seasonHint > 0 {
			season = *seasonHint
		} else if rec.Season != nil && *rec.Season == 0 {
			season = 0
		}
		m.Season = &season
	}
	return m
}

func (p *DoubanSyncPlugin) mediaFromDouban(item FeedItem, dbInfo *pluginsdk.DoubanMetadataResponse, title, year, typeCN string, seasonHint *int) *resolvedMedia {
	m := &resolvedMedia{
		Title:       title,
		Year:        year,
		Type:        typeCN,
		DoubanID:    item.DoubanID,
		MediaSource: "douban",
		MediaID:     item.DoubanID,
		Poster:      normalizePosterURL(item.Poster),
	}
	if dbInfo != nil {
		m.IMDBID = strings.TrimSpace(dbInfo.IMDBID)
		m.Poster = firstNonEmpty(normalizePosterURL(dbInfo.PosterPath), m.Poster)
		m.Overview = strings.TrimSpace(dbInfo.Overview)
		m.Vote = dbInfo.VoteAverage
	}
	if m.Type == "电视剧" {
		season := 1
		if seasonHint != nil && *seasonHint > 0 {
			season = *seasonHint
		}
		m.Season = &season
	}
	return m
}

func (p *DoubanSyncPlugin) resolveSequelIdentity(ctx context.Context, host HostAPI, title, year string) (*sequelMatch, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	y := strings.TrimSpace(year)
	if y != "" && (len(y) != 4 || !isDigits(y)) {
		y = ""
	}
	base, season, ok := extractSeasonFromTitle(title)
	if ok && season < 2 {
		ok = false
	}
	if !ok {
		if rec, err := host.RecognizeMedia(ctx, pluginsdk.MediaRecognizeRequest{Title: title, Year: y, MediaType: "电视剧"}); err == nil && rec != nil && rec.Season != nil {
			if *rec.Season >= 2 && *rec.Season <= 20 {
				b := strings.TrimSpace(rec.Title)
				if validSequelBase(b) {
					base = b
					season = *rec.Season
					ok = true
				}
			}
		}
	}
	if !ok {
		return nil, false
	}
	resp, err := host.SearchMedia(ctx, pluginsdk.MediaSearchRequest{Source: "tmdb", Keyword: base, Type: "电视剧", Limit: 10})
	if err != nil || resp == nil {
		return nil, false
	}
	tmdbID := findUniqueExactTV(resp.Items, base)
	if tmdbID <= 0 {
		return nil, false
	}
	s := season
	epResp, err := host.GetTMDBTVEpisodesWithOptions(ctx, tmdbID, pluginsdk.TMDBTVEpisodesOptions{Season: &s})
	if err != nil || epResp == nil {
		return nil, false
	}
	count := 0
	verified := false
	var wantYear int
	if len(y) == 4 && isDigits(y) {
		wantYear, _ = strconv.Atoi(y)
	}
	for _, se := range epResp.Seasons {
		if se.SeasonNumber != season {
			continue
		}
		c := se.EpisodeCount
		if c <= 0 && len(se.Episodes) > 0 {
			c = len(se.Episodes)
		}
		air := strings.TrimSpace(se.AirDate)
		if wantYear > 0 && len(air) >= 4 && isDigits(air[:4]) {
			airYear, _ := strconv.Atoi(air[:4])
			diff := airYear - wantYear
			if diff < 0 {
				diff = -diff
			}
			// 允许豆瓣与 TMDB 跨年档期相差 1 年，超过 1 年视为不同剧集拒绝匹配。
			if diff > 1 {
				return nil, false
			}
		}
		count = c
		verified = true
		break
	}
	if !verified {
		return nil, false
	}
	return &sequelMatch{TMDBID: tmdbID, Season: season, BaseTitle: base, Year: y, TotalEpisode: count}, true
}

func (p *DoubanSyncPlugin) buildSequelMedia(ctx context.Context, host HostAPI, item FeedItem, dbInfo *pluginsdk.DoubanMetadataResponse, seq *sequelMatch) *resolvedMedia {
	m := &resolvedMedia{
		Title:       seq.BaseTitle,
		Year:        seq.Year,
		Type:        "电视剧",
		TMDBID:      seq.TMDBID,
		DoubanID:    item.DoubanID,
		MediaSource: "tmdb",
		MediaID:     strconv.Itoa(seq.TMDBID),
		Poster:      normalizePosterURL(item.Poster),
	}
	season := seq.Season
	m.Season = &season
	if seq.TotalEpisode > 0 {
		n := seq.TotalEpisode
		m.TotalEpisode = &n
	}
	if dbInfo != nil {
		m.IMDBID = strings.TrimSpace(dbInfo.IMDBID)
		m.Poster = firstNonEmpty(normalizePosterURL(dbInfo.PosterPath), m.Poster)
		m.Overview = strings.TrimSpace(dbInfo.Overview)
		m.Vote = dbInfo.VoteAverage
		if y := strings.TrimSpace(dbInfo.Year); y != "" {
			m.Year = y
		}
	}
	if meta, err := host.GetTMDBMetadata(ctx, "tv", seq.TMDBID, ""); err == nil && meta != nil {
		m.Title = firstNonEmpty(meta.Title, m.Title)
		m.Year = firstNonEmpty(meta.Year, m.Year)
		m.IMDBID = firstNonEmpty(meta.IMDBID, m.IMDBID)
		m.Poster = firstNonEmpty(normalizePosterURL(meta.PosterPath), m.Poster)
		m.Backdrop = normalizePosterURL(meta.BackdropPath)
		m.Overview = firstNonEmpty(meta.Overview, m.Overview)
		m.Vote = firstNonZeroFloat(meta.VoteAverage, m.Vote)
	}
	if m.TotalEpisode == nil {
		p.fillSeasonEpisodes(ctx, host, m, seq.Season)
	}
	return m
}

func (p *DoubanSyncPlugin) fillSeasonEpisodes(ctx context.Context, host HostAPI, m *resolvedMedia, season int) {
	if host == nil || m == nil || m.TMDBID <= 0 {
		return
	}
	s := season
	resp, err := host.GetTMDBTVEpisodesWithOptions(ctx, m.TMDBID, pluginsdk.TMDBTVEpisodesOptions{Season: &s})
	if err != nil || resp == nil {
		return
	}
	for _, se := range resp.Seasons {
		if se.SeasonNumber != season {
			continue
		}
		count := se.EpisodeCount
		if count <= 0 && len(se.Episodes) > 0 {
			count = len(se.Episodes)
		}
		if count > 0 {
			n := count
			m.TotalEpisode = &n
		}
		return
	}
	if resp.Season != nil && *resp.Season == season && len(resp.Episodes) > 0 {
		n := len(resp.Episodes)
		m.TotalEpisode = &n
	}
}

func (p *DoubanSyncPlugin) buildAddSubscribeRequest(media *resolvedMedia, item FeedItem, uid, username string, existOK bool) pluginsdk.AddSubscribeRequest {
	req := pluginsdk.AddSubscribeRequest{
		Title:         media.Title,
		Year:          media.Year,
		Type:          media.Type,
		IMDBID:        media.IMDBID,
		DoubanID:      media.DoubanID,
		MediaSource:   media.MediaSource,
		MediaID:       media.MediaID,
		Season:        media.Season,
		Poster:        sanitizeHTTPURL(media.Poster),
		Backdrop:      sanitizeHTTPURL(media.Backdrop),
		Description:   media.Overview,
		TotalEpisode:  media.TotalEpisode,
		Username:      username,
		UserNote:      "来源：豆瓣想看（用户 " + uid + "）",
		ExistOK:       existOK,
		SkipIntercept: true,
	}
	if media.TMDBID > 0 {
		id := media.TMDBID
		req.TMDBID = &id
		if req.MediaSource == "" {
			req.MediaSource = "tmdb"
			req.MediaID = strconv.Itoa(id)
		}
	}
	if media.Vote > 0 {
		v := media.Vote
		req.Vote = &v
	}
	return req
}

func makeHistoryRecord(item FeedItem, media *resolvedMedia, uid, action, username string, subscribeID int64, message string) HistoryRecord {
	now := time.Now()
	return HistoryRecord{
		Action:      action,
		Title:       media.Title,
		Type:        media.Type,
		Year:        media.Year,
		Poster:      sanitizeHTTPURL(media.Poster),
		Overview:    media.Overview,
		MediaSource: "douban",
		MediaID:     item.DoubanID,
		TMDBID:      media.TMDBID,
		Season:      media.Season,
		SubscribeID: subscribeID,
		UserID:      uid,
		Username:    username,
		Message:     message,
		Time:        now.Format("2006-01-02 15:04:05"),
		TimeUnix:    now.Unix(),
	}
}

func (p *DoubanSyncPlugin) runSync(ctx context.Context) *RunReport {
	start := time.Now()
	report := &RunReport{StartedAt: start.Format("2006-01-02 15:04:05")}
	finish := func() {
		report.FinishedAt = time.Now().Format("2006-01-02 15:04:05")
		report.DurationMs = time.Since(start).Milliseconds()
	}
	cfg, initialHistory := p.snapshotState()
	users := cfg.UserIDs()
	report.Users = len(users)
	if len(users) == 0 {
		report.Message = "未配置豆瓣用户 ID"
		finish()
		return report
	}
	host := p.getHost()
	if host == nil {
		report.Errors = 1
		report.Message = "宿主未连接"
		finish()
		return report
	}

	historySet := make(map[string]bool, len(initialHistory))
	for _, h := range initialHistory {
		if strings.EqualFold(strings.TrimSpace(h.MediaSource), "douban") && strings.TrimSpace(h.MediaID) != "" {
			historySet[strings.TrimSpace(h.MediaID)] = true
		}
	}
	now := time.Now()
	days := cfg.Days
	if days <= 0 {
		days = defaultDays
	}

	for _, uid := range users {
		if ctx.Err() != nil {
			break
		}
		ur := UserRunReport{UserID: uid}
		if err := ValidateDoubanUserID(uid); err != nil {
			ur.Errors++
			ur.Message = "跳过非法豆瓣用户 ID: " + err.Error()
			report.Errors++
			pluginsdk.LogWarn("跳过非法豆瓣用户 ID", map[string]any{"user": uid, "error": err.Error()})
			report.UserReports = append(report.UserReports, ur)
			continue
		}
		feedURL := fmt.Sprintf("https://www.douban.com/feed/people/%s/interests", url.PathEscape(uid))
		resp, err := fetchDoubanFeedWithRetry(ctx, host, feedURL, cfg.UseProxy, doubanRSSRetryDelay)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			ur.Errors++
			ur.Message = "抓取豆瓣 RSS 失败: " + err.Error()
			report.Errors++
			pluginsdk.LogWarn("抓取豆瓣想看 RSS 失败", map[string]any{"user": uid, "error": err.Error()})
			report.UserReports = append(report.UserReports, ur)
			continue
		}
		if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			code := 0
			if resp != nil {
				code = resp.StatusCode
			}
			ur.Errors++
			ur.Message = fmt.Sprintf("豆瓣 RSS 返回 HTTP %d", code)
			report.Errors++
			pluginsdk.LogWarn("豆瓣想看 RSS 状态异常", map[string]any{"user": uid, "status": code})
			report.UserReports = append(report.UserReports, ur)
			continue
		}
		items, perr := parseDoubanFeed([]byte(resp.Body))
		if perr != nil {
			ur.Errors++
			ur.Message = "解析豆瓣 RSS 失败: " + perr.Error()
			report.Errors++
			pluginsdk.LogWarn("解析豆瓣想看 RSS 失败", map[string]any{"user": uid, "error": perr.Error()})
			report.UserReports = append(report.UserReports, ur)
			continue
		}
		ur.Fetched = len(items)
		pluginsdk.LogInfo("开始同步豆瓣想看", map[string]any{"user": uid, "items": len(items)})

		for _, item := range items {
			if ctx.Err() != nil {
				break
			}
			ur.Scanned++
			report.Scanned++
			if item.PubDate != nil && now.Sub(*item.PubDate) > time.Duration(days)*24*time.Hour {
				ur.SkippedOld++
				report.SkippedOld++
				continue
			}
			if historySet[item.DoubanID] {
				ur.SkippedKnown++
				report.SkippedKnown++
				continue
			}
			media, reason := p.resolveMedia(ctx, host, item)
			if ctx.Err() != nil {
				break
			}
			if media == nil {
				ur.Unrecognized++
				report.Unrecognized++
				pluginsdk.LogWarn("豆瓣想看条目未识别", map[string]any{"user": uid, "title": item.Title, "douban_id": item.DoubanID, "reason": reason})
				continue
			}

			// 媒体库完整存在则记为已存在；仅在可信核验确认未完整入库时才向宿主传 ExistOK=true，
			// 若核验失败或不可用则保持 ExistOK=false 交由宿主二次查重兜底。
			existOK := false
			libRes, lerr := host.CheckMediaLibraryExists(ctx, pluginsdk.MediaLibraryExistsRequest{
				Type:         media.Type,
				Title:        media.Title,
				Year:         media.Year,
				TMDBID:       media.TMDBID,
				IMDBID:       media.IMDBID,
				DoubanID:     media.DoubanID,
				Season:       media.Season,
				TotalEpisode: intPtrValue(media.TotalEpisode),
			})
			if ctx.Err() != nil {
				break
			}
			if lerr != nil {
				pluginsdk.LogWarn("媒体库存在性核验失败，交由宿主二次查重兜底", map[string]any{"title": media.Title, "error": lerr.Error()})
			} else if libRes != nil {
				if (media.Type == "电影" && libRes.Exists) || libRes.Complete {
					ur.Exists++
					report.Exists++
					historySet[item.DoubanID] = true
					p.appendHistory(makeHistoryRecord(item, media, uid, "exist", "", 0, "媒体库已存在"))
					continue
				}
				if libRes.Verified {
					existOK = true
				}
			}

			// 宿主已存在活动订阅则跳过
			existsReq := pluginsdk.SubscribeExistsRequest{Type: media.Type, DoubanID: media.DoubanID, Season: media.Season}
			if media.TMDBID > 0 {
				id := media.TMDBID
				existsReq.TMDBID = &id
			}
			if media.MediaSource != "" && media.MediaID != "" {
				existsReq.MediaSource = media.MediaSource
				existsReq.MediaID = media.MediaID
			}
			if subExists, serr := host.UserHasSubscribe(ctx, existsReq); serr == nil && subExists {
				ur.SubExists++
				report.SubExists++
				historySet[item.DoubanID] = true
				p.appendHistory(makeHistoryRecord(item, media, uid, "sub_exists", "", 0, "订阅已存在"))
				continue
			}
			if ctx.Err() != nil {
				break
			}

			username := subscriptionUsername(item.Nickname)
			req := p.buildAddSubscribeRequest(media, item, uid, username, existOK)
			addResp, aerr := host.AddSubscribe(ctx, req)
			if aerr != nil {
				if ctx.Err() != nil {
					break
				}
				ur.Errors++
				report.Errors++
				pluginsdk.LogError("添加订阅失败", map[string]any{"title": media.Title, "douban_id": item.DoubanID, "error": aerr.Error()})
				continue
			}
			if addResp != nil && !addResp.Success {
				if strings.Contains(addResp.Message, "已存在") {
					ur.SubExists++
					report.SubExists++
					historySet[item.DoubanID] = true
					p.appendHistory(makeHistoryRecord(item, media, uid, "sub_exists", username, 0, addResp.Message))
					continue
				}
				ur.Errors++
				report.Errors++
				pluginsdk.LogWarn("宿主拒绝添加订阅", map[string]any{"title": media.Title, "message": addResp.Message})
				continue
			}
			var subID int64
			if addResp != nil {
				subID = addResp.SubscribeID
			}
			ur.Subscribed++
			report.Subscribed++
			report.AddedTitles = append(report.AddedTitles, mediaDisplayName(media))
			historySet[item.DoubanID] = true
			p.appendHistory(makeHistoryRecord(item, media, uid, "subscribe", username, subID, "已添加订阅"))
			pluginsdk.LogInfo("已添加豆瓣想看订阅", map[string]any{"title": media.Title, "year": media.Year, "type": media.Type, "tmdbid": media.TMDBID, "season": intPtrValue(media.Season), "user": uid})
		}
		report.UserReports = append(report.UserReports, ur)
	}

	if ctx.Err() != nil {
		report.Message = "同步已取消"
		finish()
		return report
	}
	if report.Subscribed > 0 {
		report.Message = fmt.Sprintf("同步完成：新增订阅 %d，媒体库已有 %d，订阅已存在 %d，未识别 %d，跳过过期 %d", report.Subscribed, report.Exists, report.SubExists, report.Unrecognized, report.SkippedOld)
	} else {
		report.Message = fmt.Sprintf("同步完成：无新增订阅（媒体库已有 %d，订阅已存在 %d，未识别 %d，跳过过期 %d）", report.Exists, report.SubExists, report.Unrecognized, report.SkippedOld)
	}
	finish()
	if cfg.Notify {
		p.sendSummaryNotification(ctx, host, report)
	}
	return report
}

func isNonRetryableHost4xxError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, pluginsdk.ErrForbidden) ||
		errors.Is(err, pluginsdk.ErrPolicyBlocked) ||
		errors.Is(err, pluginsdk.ErrUnsupportedCapability) ||
		errors.Is(err, pluginsdk.ErrResponseTooLarge) {
		return true
	}
	if pluginsdk.IsRateLimited(err) || pluginsdk.IsHostStatus(err, 429) {
		return false
	}
	if pluginsdk.IsHostStatus(err, 400, 401, 403, 404, 405, 422) {
		return true
	}
	if m := reHostStatusInErr.FindStringSubmatch(err.Error()); len(m) >= 2 {
		if code, convErr := strconv.Atoi(m[1]); convErr == nil && code >= 400 && code < 500 && code != 429 {
			return true
		}
	}
	return false
}

// shouldRetryDoubanRSS 仅对网络/超时错误与 429/5xx 做重试；4xx（非 429）宿主参数/权限错误与取消错误直接返回。
func shouldRetryDoubanRSS(err error, resp *pluginsdk.RSSFetchResponse) bool {
	if err != nil {
		return !isNonRetryableHost4xxError(err)
	}
	if resp == nil {
		return true
	}
	return resp.StatusCode == 429 || resp.StatusCode >= 500
}

func doubanRSSStatusCode(resp *pluginsdk.RSSFetchResponse) int {
	if resp == nil {
		return 0
	}
	return resp.StatusCode
}

func doubanRSSErrorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// fetchDoubanFeedWithRetry 抓取豆瓣 RSS；豆瓣偶发 503 或请求超时时，短暂等待后重试一次。
func fetchDoubanFeedWithRetry(
	ctx context.Context,
	host HostAPI,
	feedURL string,
	useProxy bool,
	retryDelay time.Duration,
) (*pluginsdk.RSSFetchResponse, error) {
	var lastResp *pluginsdk.RSSFetchResponse
	var lastErr error
	for attempt := 1; attempt <= doubanRSSFetchAttempts; attempt++ {
		resp, err := host.FetchRSSFeed(ctx, pluginsdk.RSSFetchRequest{
			URL:        feedURL,
			UseProxy:   useProxy,
			TimeoutSec: doubanRSSFetchTimeoutSec,
		})
		lastResp, lastErr = resp, err
		if err == nil && resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp, nil
		}
		if attempt >= doubanRSSFetchAttempts || !shouldRetryDoubanRSS(err, resp) || ctx.Err() != nil {
			break
		}
		pluginsdk.LogInfo("豆瓣想看 RSS 请求失败，准备重试", map[string]any{
			"url":     feedURL,
			"attempt": attempt,
			"status":  doubanRSSStatusCode(resp),
			"error":   doubanRSSErrorText(err),
		})
		if retryDelay > 0 {
			timer := time.NewTimer(retryDelay * time.Duration(attempt))
			select {
			case <-ctx.Done():
				timer.Stop()
				return lastResp, lastErr
			case <-timer.C:
			}
		}
	}
	return lastResp, lastErr
}

func (p *DoubanSyncPlugin) sendSummaryNotification(ctx context.Context, host HostAPI, report *RunReport) {
	if host == nil || report == nil || report.Subscribed == 0 {
		return
	}
	text := fmt.Sprintf("用户：%d\n扫描：%d\n新增订阅：%d\n媒体库已有：%d\n订阅已存在：%d\n未识别：%d",
		report.Users, report.Scanned, report.Subscribed, report.Exists, report.SubExists, report.Unrecognized)
	if len(report.AddedTitles) > 0 {
		titles := report.AddedTitles
		if len(titles) > 10 {
			titles = titles[:10]
		}
		text += "\n新增：" + strings.Join(titles, "、")
	}
	if _, err := host.SendMessage(ctx, pluginsdk.NotifyMessageRequest{
		Source: "DoubanSync",
		MType:  "SiteMessage",
		Title:  "【豆瓣想看同步】",
		Text:   text,
	}); err != nil {
		pluginsdk.LogWarn("发送豆瓣想看同步通知失败", map[string]any{"error": err.Error()})
	}
}
