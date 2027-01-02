package main

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

// Sub 是插件内部使用的订阅投影，字段与 v3 订阅对象保持一一对应。
type Sub struct {
	ID                     int64
	Name                   string
	Year                   string
	Type                   string
	Keyword                string
	TMDBID                 int
	IMDBID                 string
	DoubanID               string
	BangumiID              int
	MediaSource            string
	MediaID                string
	Season                 int
	EpisodeGroup           string
	Poster                 string
	Backdrop               string
	State                  string
	TotalEpisode           int
	StartEpisode           int
	LackEpisode            int
	ManualTotalEpisode     bool
	CompletedEpisodes      []int
	Sites                  []int64
	Downloader             string
	SavePath               string
	TargetStorage          string
	Filter                 string
	FilterGroups           []string
	Include                string
	Exclude                string
	Quality                string
	Resolution             string
	Effect                 string
	ReleaseGroup           string
	EpisodeOffset          string
	CustomWords            string
	UpgradeMinDelta        int
	BestVersion            bool
	BestVersionFull        bool
	BestVersionTimeoutDays *int
	CurrentPriority        int
	EpisodePriority        map[string]int
	ReplaceOldOnUpgrade    bool
	HoldForBestVersion     bool
	SearchIMDBID           bool
	SkipLibraryCheck       bool
	MediaCategory          string
	IncludeVariants        bool
	IncludeVariantTypes    []string
	VersionMode            string
	UserNote               string
	Date                   string
	LastUpdate             string
	Username               string
}

func subFromItem(it *pluginsdk.SubscribeItem) *Sub {
	if it == nil {
		return nil
	}
	s := &Sub{
		ID: it.ID, Name: it.Name, Year: it.Year, Type: it.Type, Keyword: it.Keyword,
		TMDBID: it.TMDBID, IMDBID: it.IMDBID, DoubanID: it.DoubanID, BangumiID: it.BangumiID,
		MediaSource: it.MediaSource, MediaID: it.MediaID, EpisodeGroup: it.EpisodeGroup,
		Poster: it.Poster, Backdrop: it.Backdrop, State: it.State,
		ManualTotalEpisode: it.ManualTotalEpisode, Downloader: it.Downloader, SavePath: it.SavePath,
		TargetStorage: it.TargetStorage, Filter: it.Filter, FilterGroups: append([]string(nil), it.FilterGroups...),
		Include: it.Include, Exclude: it.Exclude, Quality: it.Quality, Resolution: it.Resolution,
		Effect: it.Effect, ReleaseGroup: it.ReleaseGroup, EpisodeOffset: it.EpisodeOffset,
		CustomWords: it.CustomWords, UpgradeMinDelta: it.UpgradeMinDelta, BestVersion: it.BestVersion,
		BestVersionFull: it.BestVersionFull, BestVersionTimeoutDays: it.BestVersionTimeoutDays,
		CurrentPriority: it.CurrentPriority, EpisodePriority: copyIntMap(it.EpisodePriority),
		ReplaceOldOnUpgrade: it.ReplaceOldOnUpgrade, HoldForBestVersion: it.HoldForBestVersion,
		SearchIMDBID: it.SearchIMDBID, SkipLibraryCheck: it.SkipLibraryCheck, MediaCategory: it.MediaCategory,
		IncludeVariants: it.IncludeVariants, IncludeVariantTypes: append([]string(nil), it.IncludeVariantTypes...),
		VersionMode: it.VersionMode, UserNote: it.UserNote, Date: it.Date, LastUpdate: it.LastUpdate,
		Username: it.Username, CompletedEpisodes: append([]int(nil), it.CompletedEpisodes...),
		Sites: append([]int64(nil), it.Sites...),
	}
	if it.Season != nil {
		s.Season = *it.Season
	}
	if it.TotalEpisode != nil {
		s.TotalEpisode = *it.TotalEpisode
	}
	if it.StartEpisode != nil {
		s.StartEpisode = *it.StartEpisode
	}
	if it.LackEpisode != nil {
		s.LackEpisode = *it.LackEpisode
	}
	if s.TMDBID == 0 {
		s.TMDBID = tmdbIDFromIdentity(s.MediaSource, s.MediaID)
	}
	return s
}

func subFromLifecycle(d pluginsdk.SubscribeLifecycleEventData) *Sub {
	s := &Sub{
		ID: d.SubscribeID, Name: d.Name, Year: d.Year, Type: d.Type, Keyword: d.Keyword,
		TMDBID: d.TMDBID, IMDBID: d.IMDBID, DoubanID: d.DoubanID, BangumiID: d.BangumiID,
		MediaSource: d.MediaSource, MediaID: d.MediaID, EpisodeGroup: d.EpisodeGroup,
		Poster: d.Poster, State: d.State, ManualTotalEpisode: d.ManualTotalEpisode,
		Downloader: d.Downloader, SavePath: d.SavePath, TargetStorage: d.TargetStorage,
		Filter: d.Filter, FilterGroups: append([]string(nil), d.FilterGroups...), Include: d.Include,
		Exclude: d.Exclude, Quality: d.Quality, Resolution: d.Resolution, Effect: d.Effect,
		ReleaseGroup: d.ReleaseGroup, EpisodeOffset: d.EpisodeOffset, CustomWords: d.CustomWords,
		UpgradeMinDelta: d.UpgradeMinDelta, BestVersion: d.BestVersion, BestVersionFull: d.BestVersionFull,
		BestVersionTimeoutDays: d.BestVersionTimeoutDays, HoldForBestVersion: d.HoldForBestVersion,
		ReplaceOldOnUpgrade: d.ReplaceOldOnUpgrade, SearchIMDBID: d.SearchIMDBID,
		SkipLibraryCheck: d.SkipLibraryCheck, MediaCategory: d.MediaCategory,
		IncludeVariants: d.IncludeVariants, IncludeVariantTypes: append([]string(nil), d.IncludeVariantTypes...),
		VersionMode: d.VersionMode, Username: d.Username, Date: d.Date, LastUpdate: d.LastUpdate,
		Sites: append([]int64(nil), d.Sites...),
	}
	if d.Season != nil {
		s.Season = *d.Season
	}
	if d.TotalEpisode != nil {
		s.TotalEpisode = *d.TotalEpisode
	}
	if d.StartEpisode != nil {
		s.StartEpisode = *d.StartEpisode
	}
	if d.LackEpisode != nil {
		s.LackEpisode = *d.LackEpisode
	}
	if s.TMDBID == 0 {
		s.TMDBID = tmdbIDFromIdentity(s.MediaSource, s.MediaID)
	}
	return s
}

func copyIntMap(in map[string]int) map[string]int {
	if in == nil {
		return nil
	}
	out := make(map[string]int, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func tmdbIDFromIdentity(source, id string) int {
	if strings.EqualFold(strings.TrimSpace(source), "themoviedb") || strings.EqualFold(strings.TrimSpace(source), "tmdb") {
		if n, err := strconv.Atoi(strings.TrimSpace(id)); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func (s *Sub) mediaType() string {
	t := strings.ToLower(strings.TrimSpace(s.Type))
	switch t {
	case "电影", "movie":
		return "movie"
	case "电视剧", "tv", "series":
		return "tv"
	}
	return "unknown"
}

func (s *Sub) isMovie() bool { return s.mediaType() == "movie" }
func (s *Sub) isTV() bool    { return s.mediaType() == "tv" }

func (s *Sub) isFullBestVersion() bool {
	return s != nil && s.BestVersion && (s.isMovie() || s.BestVersionFull)
}

func (s *Sub) isEpisodeBestVersion() bool {
	return s != nil && s.BestVersion && s.isTV() && !s.BestVersionFull
}

func (s *Sub) identityKey() string {
	if s == nil {
		return ""
	}
	ms, mid := strings.TrimSpace(s.MediaSource), strings.TrimSpace(s.MediaID)
	if ms == "" && s.TMDBID > 0 {
		ms, mid = "themoviedb", strconv.Itoa(s.TMDBID)
	}
	if ms == "" || mid == "" {
		return fmt.Sprintf("id:%d", s.ID)
	}
	return fmt.Sprintf("%s|%s|%d|%s", strings.ToLower(ms), mid, s.Season, strings.TrimSpace(s.EpisodeGroup))
}

func (s *Sub) label() string {
	if s == nil {
		return "未知订阅"
	}
	name := strings.TrimSpace(s.Name)
	if name == "" {
		name = "未命名订阅"
	}
	if s.Season > 0 {
		return fmt.Sprintf("%s S%d", name, s.Season)
	}
	return name
}

func (s *Sub) labelID() string {
	if s == nil {
		return "未知订阅"
	}
	return fmt.Sprintf("%s(id=%d)", s.label(), s.ID)
}

func (s *Sub) targetEpisodes() []int {
	if s == nil || !s.isTV() {
		return nil
	}
	start := s.StartEpisode
	if start <= 0 {
		start = 1
	}
	total := s.TotalEpisode
	if total < start {
		return nil
	}
	out := make([]int, 0, total-start+1)
	for ep := start; ep <= total; ep++ {
		out = append(out, ep)
	}
	return out
}

func (s *Sub) pendingEpisodes() []int {
	if s == nil {
		return nil
	}
	target := s.targetEpisodes()
	if len(target) == 0 {
		return nil
	}
	done := map[int]bool{}
	for _, ep := range s.CompletedEpisodes {
		done[ep] = true
	}
	for k, v := range s.EpisodePriority {
		if n, err := strconv.Atoi(k); err == nil && v > 0 {
			done[n] = true
		}
	}
	out := make([]int, 0, len(target))
	for _, ep := range target {
		if !done[ep] {
			out = append(out, ep)
		}
	}
	return out
}

func (s *Sub) firstPendingEpisode() int {
	p := s.pendingEpisodes()
	if len(p) == 0 {
		return 0
	}
	return p[0]
}

func (s *Sub) subscriptionItem() *pluginsdk.SubscribeItem {
	if s == nil {
		return nil
	}
	it := &pluginsdk.SubscribeItem{
		ID: s.ID, Name: s.Name, Year: s.Year, Type: s.Type, Keyword: s.Keyword,
		TMDBID: s.TMDBID, IMDBID: s.IMDBID, DoubanID: s.DoubanID, BangumiID: s.BangumiID,
		MediaSource: s.MediaSource, MediaID: s.MediaID, EpisodeGroup: s.EpisodeGroup,
		Poster: s.Poster, Backdrop: s.Backdrop, State: s.State, ManualTotalEpisode: s.ManualTotalEpisode,
		CompletedEpisodes: append([]int(nil), s.CompletedEpisodes...), Sites: append([]int64(nil), s.Sites...),
		Downloader: s.Downloader, SavePath: s.SavePath, TargetStorage: s.TargetStorage,
		Filter: s.Filter, FilterGroups: append([]string(nil), s.FilterGroups...), Include: s.Include,
		Exclude: s.Exclude, Quality: s.Quality, Resolution: s.Resolution, Effect: s.Effect,
		ReleaseGroup: s.ReleaseGroup, EpisodeOffset: s.EpisodeOffset, CustomWords: s.CustomWords,
		UpgradeMinDelta: s.UpgradeMinDelta, BestVersion: s.BestVersion, BestVersionFull: s.BestVersionFull,
		BestVersionTimeoutDays: s.BestVersionTimeoutDays, CurrentPriority: s.CurrentPriority,
		EpisodePriority: copyIntMap(s.EpisodePriority), ReplaceOldOnUpgrade: s.ReplaceOldOnUpgrade,
		HoldForBestVersion: s.HoldForBestVersion, SearchIMDBID: s.SearchIMDBID,
		SkipLibraryCheck: s.SkipLibraryCheck, MediaCategory: s.MediaCategory,
		IncludeVariants: s.IncludeVariants, IncludeVariantTypes: append([]string(nil), s.IncludeVariantTypes...),
		VersionMode: s.VersionMode, UserNote: s.UserNote, Date: s.Date, LastUpdate: s.LastUpdate,
		Username: s.Username,
	}
	season := s.Season
	total, start, lack := s.TotalEpisode, s.StartEpisode, s.LackEpisode
	it.Season = &season
	it.TotalEpisode = &total
	it.StartEpisode = &start
	it.LackEpisode = &lack
	return it
}

func (s *Sub) tmdbID() int {
	if s == nil {
		return 0
	}
	if s.TMDBID > 0 {
		return s.TMDBID
	}
	return tmdbIDFromIdentity(s.MediaSource, s.MediaID)
}

func (s *Sub) seasonPtr() *int {
	if s == nil {
		return nil
	}
	v := s.Season
	return &v
}

// -------------------- TMDB 数据与缓存 --------------------

func (p *Plugin) tmdbMetadata(ctx context.Context, mediaType string, tmdbID int) (*pluginsdk.TMDBMetadataResponse, error) {
	if tmdbID <= 0 {
		return nil, fmt.Errorf("无效 TMDB ID")
	}
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	if mt != "movie" && mt != "电影" {
		mt = "tv"
	} else {
		mt = "movie"
	}
	key := fmt.Sprintf("%s|%d", mt, tmdbID)
	now := time.Now()
	p.tmdbMu.Lock()
	if e, ok := p.tmdbMeta[key]; ok && e.meta != nil && now.Before(e.expiresAt) {
		p.tmdbMu.Unlock()
		return e.meta, nil
	}
	p.tmdbMu.Unlock()
	host := p.hostClient()
	if host == nil {
		return nil, fmt.Errorf("宿主客户端未初始化")
	}
	meta, err := host.GetTMDBMetadata(ctx, mt, tmdbID, "")
	if err != nil {
		return nil, err
	}
	p.tmdbMu.Lock()
	if p.tmdbMeta == nil {
		p.tmdbMeta = map[string]tmdbMetaCacheEntry{}
	}
	p.tmdbMeta[key] = tmdbMetaCacheEntry{meta: meta, expiresAt: now.Add(10 * time.Minute)}
	p.tmdbMu.Unlock()
	return meta, nil
}

func (p *Plugin) tmdbEpisodes(ctx context.Context, tmdbID, season int, episodeGroup string) ([]pluginsdk.TMDBEpisodeItem, error) {
	if tmdbID <= 0 {
		return nil, fmt.Errorf("无效 TMDB ID")
	}
	group := strings.TrimSpace(episodeGroup)
	key := fmt.Sprintf("%d|%d|%s", tmdbID, season, group)
	now := time.Now()
	p.tmdbMu.Lock()
	if e, ok := p.tmdbEps[key]; ok && e.resp != nil && now.Before(e.expiresAt) {
		out := append([]pluginsdk.TMDBEpisodeItem(nil), e.resp.Episodes...)
		p.tmdbMu.Unlock()
		return out, nil
	}
	p.tmdbMu.Unlock()
	host := p.hostClient()
	if host == nil {
		return nil, fmt.Errorf("宿主客户端未初始化")
	}
	seasonCopy := season
	opts := pluginsdk.TMDBTVEpisodesOptions{Season: &seasonCopy, EpisodeGroup: group}
	resp, err := host.GetTMDBTVEpisodesWithOptions(ctx, tmdbID, opts)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return []pluginsdk.TMDBEpisodeItem{}, nil
	}
	p.tmdbMu.Lock()
	if p.tmdbEps == nil {
		p.tmdbEps = map[string]tmdbEpCacheEntry{}
	}
	p.tmdbEps[key] = tmdbEpCacheEntry{resp: resp, expiresAt: now.Add(10 * time.Minute)}
	p.tmdbMu.Unlock()
	return append([]pluginsdk.TMDBEpisodeItem(nil), resp.Episodes...), nil
}

func (p *Plugin) recognizeMedia(ctx context.Context, title, subtitle, year, mediaType string, season *int) (*pluginsdk.MediaRecognizeResponse, error) {
	key := strings.Join([]string{title, subtitle, year, mediaType, fmt.Sprint(ptrInt(season))}, "|")
	now := time.Now()
	p.recogMu.Lock()
	if e, ok := p.recogCache[key]; ok && e.resp != nil && now.Before(e.expiresAt) {
		p.recogMu.Unlock()
		return e.resp, nil
	}
	p.recogMu.Unlock()
	host := p.hostClient()
	if host == nil {
		return nil, fmt.Errorf("宿主客户端未初始化")
	}
	resp, err := host.RecognizeMedia(ctx, pluginsdk.MediaRecognizeRequest{
		Title: title, Subtitle: subtitle, Year: year, MediaType: mediaType, Season: season,
	})
	if err != nil {
		return nil, err
	}
	p.recogMu.Lock()
	if p.recogCache == nil {
		p.recogCache = map[string]recogCacheEntry{}
	}
	if len(p.recogCache) > maxInt(p.config().RecognitionCacheMax, 100) {
		p.recogCache = map[string]recogCacheEntry{}
	}
	p.recogCache[key] = recogCacheEntry{resp: resp, expiresAt: now.Add(15 * time.Minute)}
	p.recogMu.Unlock()
	return resp, nil
}

func ptrInt(p *int) int {
	if p == nil {
		return -1
	}
	return *p
}

// -------------------- 日期与集数工具 --------------------

var (
	reEpisodeRange  = regexp.MustCompile(`(?i)(?:S\d{1,3}|^|[^A-Za-z])E(\d{1,4})(?:\s*[-~]\s*E?(\d{1,4}))?`)
	reEpisodeCN     = regexp.MustCompile(`第\s*(\d{1,4})(?:\s*[-~]\s*(\d{1,4}))?\s*[集话期]`)
	reSeasonEpisode = regexp.MustCompile(`(?i)\bS(\d{1,3})(?:E(\d{1,4}))?\b`)
	reYear          = regexp.MustCompile(`(?:19|20)\d{2}`)
)

func parseSeasonEpisodes(s string) (int, int, bool) {
	if m := reSeasonEpisode.FindStringSubmatch(s); len(m) > 2 && m[2] != "" {
		if season, err1 := strconv.Atoi(m[1]); err1 == nil {
			if ep, err2 := strconv.Atoi(m[2]); err2 == nil {
				return season, ep, true
			}
		}
	}
	return 0, 0, false
}

func parseEpisodesFromString(s string) []int {
	seen := map[int]bool{}
	var out []int
	addRange := func(a, b int) {
		if a <= 0 || a > 10000 {
			return
		}
		if b < a {
			b = a
		}
		if b > a+1000 {
			b = a + 1000
		}
		for i := a; i <= b; i++ {
			if !seen[i] {
				seen[i] = true
				out = append(out, i)
			}
		}
	}
	for _, m := range reEpisodeRange.FindAllStringSubmatch(s, -1) {
		a, _ := strconv.Atoi(m[1])
		b := a
		if len(m) > 2 && m[2] != "" {
			b, _ = strconv.Atoi(m[2])
		}
		addRange(a, b)
	}
	for _, m := range reEpisodeCN.FindAllStringSubmatch(s, -1) {
		a, _ := strconv.Atoi(m[1])
		b := a
		if len(m) > 2 && m[2] != "" {
			b, _ = strconv.Atoi(m[2])
		}
		addRange(a, b)
	}
	sort.Ints(out)
	return out
}

func parseDateStr(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	layouts := []string{"2006-01-02", "2006-01-02 15:04:05", time.RFC3339}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local), true
		}
	}
	return time.Time{}, false
}

func dateContext(label string, d time.Time, today time.Time) string {
	days := int(d.Sub(today).Hours() / 24)
	var rel string
	if days > 0 {
		rel = fmt.Sprintf("距今 %d 天", days)
	} else if days < 0 {
		rel = fmt.Sprintf("已过 %d 天", -days)
	} else {
		rel = "今天"
	}
	return fmt.Sprintf("%s：%s，%s", label, d.Format("2006-01-02"), rel)
}

func daysBetween(a, b time.Time) int {
	return int(a.Sub(b).Hours() / 24)
}

func formatRelativeDays(target, today time.Time) string {
	days := int(target.Sub(today).Hours() / 24)
	if days > 0 {
		return fmt.Sprintf("距今 %d 天", days)
	}
	if days < 0 {
		return fmt.Sprintf("已过 %d 天", -days)
	}
	return "今天"
}

func tmdbYearFromTitle(title string) string {
	if m := reYear.FindString(title); m != "" {
		return m
	}
	return ""
}

func seasonInfo(meta *pluginsdk.TMDBMetadataResponse, season int) map[string]any {
	if meta == nil {
		return nil
	}
	for _, item := range meta.Seasons {
		if item == nil {
			continue
		}
		if n, ok := mapInt(item, "season_number"); ok && n == season {
			return item
		}
		if n, ok := mapInt(item, "order"); ok && n == season {
			return item
		}
	}
	return nil
}

func mapInt(m map[string]any, key string) (int, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	case int64:
		return int(x), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		return n, err == nil
	}
	return 0, false
}

func mapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok && v != nil {
		return strings.TrimSpace(fmt.Sprint(v))
	}
	return ""
}

func tvSeasonAirDate(meta *pluginsdk.TMDBMetadataResponse, season int) time.Time {
	info := seasonInfo(meta, season)
	if info != nil {
		if d, ok := parseDateStr(mapString(info, "air_date")); ok {
			return d
		}
	}
	if meta != nil {
		if d, ok := parseDateStr(meta.ReleaseDate); ok {
			return d
		}
	}
	return time.Time{}
}

func tvSeasonEpisodeCount(meta *pluginsdk.TMDBMetadataResponse, season int, episodes []pluginsdk.TMDBEpisodeItem) (int, bool) {
	info := seasonInfo(meta, season)
	if info != nil {
		if n, ok := mapInt(info, "episode_count"); ok && n > 0 {
			return n, true
		}
		if arr, ok := info["episodes"].([]any); ok && len(arr) > 0 {
			return len(arr), true
		}
	}
	if len(episodes) > 0 {
		count := 0
		for _, ep := range episodes {
			if ep.EpisodeNumber > 0 {
				count++
			}
		}
		if count > 0 {
			return count, true
		}
	}
	return 0, false
}

func episodeAirDate(ep pluginsdk.TMDBEpisodeItem) time.Time {
	d, _ := parseDateStr(ep.AirDate)
	return d
}

func lastAiredEpisode(episodes []pluginsdk.TMDBEpisodeItem, today time.Time) *pluginsdk.TMDBEpisodeItem {
	var best *pluginsdk.TMDBEpisodeItem
	var bestDate time.Time
	for i := range episodes {
		ep := &episodes[i]
		if ep.EpisodeNumber <= 0 {
			continue
		}
		air := episodeAirDate(*ep)
		if air.IsZero() || air.After(today) {
			continue
		}
		if best == nil || air.After(bestDate) || (air.Equal(bestDate) && ep.EpisodeNumber > best.EpisodeNumber) {
			best, bestDate = ep, air
		}
	}
	return best
}

func allEpisodesAired(episodes []pluginsdk.TMDBEpisodeItem, today time.Time) bool {
	if len(episodes) == 0 {
		return false
	}
	for _, ep := range episodes {
		air := episodeAirDate(ep)
		if air.IsZero() || air.After(today) {
			return false
		}
	}
	return true
}

func futureEpisodes(episodes []pluginsdk.TMDBEpisodeItem, today time.Time) []pluginsdk.TMDBEpisodeItem {
	last := lastAiredEpisode(episodes, today)
	lastNum := 0
	if last != nil {
		lastNum = last.EpisodeNumber
	}
	var out []pluginsdk.TMDBEpisodeItem
	for _, ep := range episodes {
		air := episodeAirDate(ep)
		if !air.IsZero() && air.After(today) {
			out = append(out, ep)
		} else if air.IsZero() && ep.EpisodeNumber > 0 && lastNum > 0 && ep.EpisodeNumber > lastNum {
			out = append(out, ep)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := episodeAirDate(out[i]), episodeAirDate(out[j])
		if a.IsZero() && b.IsZero() {
			return out[i].EpisodeNumber < out[j].EpisodeNumber
		}
		if a.IsZero() {
			return false
		}
		if b.IsZero() {
			return true
		}
		if a.Equal(b) {
			return out[i].EpisodeNumber < out[j].EpisodeNumber
		}
		return a.Before(b)
	})
	return out
}

func hasFutureEpisode(episodes []pluginsdk.TMDBEpisodeItem, today time.Time) bool {
	return len(futureEpisodes(episodes, today)) > 0
}

func firstBlockingFuture(sub *Sub, episodes []pluginsdk.TMDBEpisodeItem, today time.Time) *pluginsdk.TMDBEpisodeItem {
	target := map[int]bool{}
	for _, ep := range sub.targetEpisodes() {
		target[ep] = true
	}
	futures := futureEpisodes(episodes, today)
	for i := range futures {
		ep := &futures[i]
		if ep.EpisodeNumber <= 0 || len(target) == 0 || !target[ep.EpisodeNumber] {
			return ep
		}
	}
	return nil
}

func episodeNumberSet(eps []pluginsdk.TMDBEpisodeItem) map[int]bool {
	out := map[int]bool{}
	for _, ep := range eps {
		if ep.EpisodeNumber > 0 {
			out[ep.EpisodeNumber] = true
		}
	}
	return out
}
