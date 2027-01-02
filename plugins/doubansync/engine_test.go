package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type fakeHost struct {
	mu              sync.Mutex
	feedBody        string
	lastFetchReq    pluginsdk.RSSFetchRequest
	savedConfigs    []map[string]any
	configSaveErr   error
	doubanByID      map[string]*pluginsdk.DoubanMetadataResponse
	doubanErr       error
	candByID        map[string]*pluginsdk.MediaCandidate
	convertErr      error
	libResult       *pluginsdk.MediaLibraryExistsResponse
	libErr          error
	subExists       bool
	addResp         *pluginsdk.AddSubscribeResponse
	addReqs         []pluginsdk.AddSubscribeRequest
	episodes        map[int]*pluginsdk.TMDBTVEpisodesResponse
	messages        []pluginsdk.NotifyMessageRequest
	searchItems     []pluginsdk.MediaCandidate
	recognizeMap    map[string]*pluginsdk.MediaRecognizeResponse
	recognizeErr    error
	onFetchRSS      func(ctx context.Context, req pluginsdk.RSSFetchRequest) (*pluginsdk.RSSFetchResponse, error)
	onAddSubscribe  func(ctx context.Context, req pluginsdk.AddSubscribeRequest)
	onGetDoubanMeta func(ctx context.Context, id string)
}

func (f *fakeHost) ConfigSave(_ context.Context, cfg map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.configSaveErr != nil {
		return f.configSaveErr
	}
	cp := make(map[string]any, len(cfg))
	for k, v := range cfg {
		cp[k] = v
	}
	f.savedConfigs = append(f.savedConfigs, cp)
	return nil
}

func (f *fakeHost) FetchRSSFeed(ctx context.Context, req pluginsdk.RSSFetchRequest) (*pluginsdk.RSSFetchResponse, error) {
	f.mu.Lock()
	f.lastFetchReq = req
	hook := f.onFetchRSS
	body := f.feedBody
	f.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	return &pluginsdk.RSSFetchResponse{StatusCode: 200, Body: body}, nil
}
func (f *fakeHost) GetDoubanMetadata(ctx context.Context, id string, _ string) (*pluginsdk.DoubanMetadataResponse, error) {
	f.mu.Lock()
	hook := f.onGetDoubanMeta
	err := f.doubanErr
	v := f.doubanByID[id]
	f.mu.Unlock()
	if hook != nil {
		hook(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	if v != nil {
		return v, nil
	}
	return nil, nil
}
func (f *fakeHost) ConvertMediaIdentity(_ context.Context, req pluginsdk.MediaIdentityConvertRequest) (*pluginsdk.MediaCandidate, error) {
	f.mu.Lock()
	err := f.convertErr
	v := f.candByID[req.MediaID]
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if v != nil {
		return v, nil
	}
	return nil, nil
}
func (f *fakeHost) SearchMedia(context.Context, pluginsdk.MediaSearchRequest) (*pluginsdk.MediaSearchResponse, error) {
	f.mu.Lock()
	items := append([]pluginsdk.MediaCandidate(nil), f.searchItems...)
	f.mu.Unlock()
	return &pluginsdk.MediaSearchResponse{Items: items}, nil
}
func (f *fakeHost) RecognizeMedia(_ context.Context, req pluginsdk.MediaRecognizeRequest) (*pluginsdk.MediaRecognizeResponse, error) {
	f.mu.Lock()
	err := f.recognizeErr
	v := f.recognizeMap[req.DoubanID]
	if v == nil {
		v = f.recognizeMap[req.Title]
	}
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if v != nil {
		return v, nil
	}
	return &pluginsdk.MediaRecognizeResponse{}, nil
}
func (f *fakeHost) GetTMDBMetadata(context.Context, string, int, string) (*pluginsdk.TMDBMetadataResponse, error) {
	return nil, nil
}
func (f *fakeHost) GetTMDBTVEpisodesWithOptions(_ context.Context, id int, opts pluginsdk.TMDBTVEpisodesOptions) (*pluginsdk.TMDBTVEpisodesResponse, error) {
	f.mu.Lock()
	v := f.episodes[id]
	f.mu.Unlock()
	if v != nil {
		return v, nil
	}
	return &pluginsdk.TMDBTVEpisodesResponse{TMDBID: id}, nil
}
func (f *fakeHost) CheckMediaLibraryExists(context.Context, pluginsdk.MediaLibraryExistsRequest) (*pluginsdk.MediaLibraryExistsResponse, error) {
	f.mu.Lock()
	err := f.libErr
	res := f.libResult
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return &pluginsdk.MediaLibraryExistsResponse{}, nil
}
func (f *fakeHost) UserHasSubscribe(context.Context, pluginsdk.SubscribeExistsRequest) (bool, error) {
	f.mu.Lock()
	v := f.subExists
	f.mu.Unlock()
	return v, nil
}
func (f *fakeHost) AddSubscribe(ctx context.Context, req pluginsdk.AddSubscribeRequest) (*pluginsdk.AddSubscribeResponse, error) {
	f.mu.Lock()
	f.addReqs = append(f.addReqs, req)
	resp := f.addResp
	n := len(f.addReqs)
	hook := f.onAddSubscribe
	f.mu.Unlock()
	if hook != nil {
		hook(ctx, req)
	}
	if resp != nil {
		return resp, nil
	}
	return &pluginsdk.AddSubscribeResponse{Success: true, SubscribeID: int64(n)}, nil
}
func (f *fakeHost) SendMessage(_ context.Context, req pluginsdk.NotifyMessageRequest) (*pluginsdk.NotifySendResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, req)
	return &pluginsdk.NotifySendResponse{Success: true, Delivered: 1}, nil
}

func (f *fakeHost) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.addReqs), len(f.messages)
}

func (f *fakeHost) messageSnapshot() []pluginsdk.NotifyMessageRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]pluginsdk.NotifyMessageRequest, len(f.messages))
	copy(out, f.messages)
	return out
}

func newTestPlugin(t *testing.T, cfg Config, host HostAPI) *DoubanSyncPlugin {
	t.Helper()
	p := &DoubanSyncPlugin{host: host, dataDir: t.TempDir(), state: newState()}
	p.state.Settings = normalizeConfig(cfg)
	if err := saveState(p.dataDir, p.state); err != nil {
		t.Fatalf("保存测试状态失败: %v", err)
	}
	return p
}

func TestRunSync_AddsMovieAndTVSubscriptions(t *testing.T) {
	now := time.Now().UTC()
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:dc="http://purl.org/dc/elements/1.1/"><channel>
<item><title>想看测试电影</title><link>https://movie.douban.com/subject/111/</link><dc:creator>豆友A</dc:creator><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
<item><title>想看测试剧集</title><link>https://movie.douban.com/subject/222/</link><dc:creator>豆友A</dc:creator><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
</channel></rss>`
	season := 1
	host := &fakeHost{
		feedBody: feed,
		doubanByID: map[string]*pluginsdk.DoubanMetadataResponse{
			"111": {DoubanID: "111", Title: "测试电影", Year: "2025", MediaType: "movie", PosterPath: "https://img.example.test/m.jpg", VoteAverage: 7.5},
			"222": {DoubanID: "222", Title: "测试剧集", Year: "2026", MediaType: "tv"},
		},
		candByID: map[string]*pluginsdk.MediaCandidate{
			"111": {Title: "测试电影", OriginalTitle: "Test Movie", Year: "2025", Type: "电影", TMDBID: 1001, Poster: "https://img.example.test/m.jpg", Vote: 7.5},
			"222": {Title: "测试剧集", OriginalTitle: "Test Show", Year: "2026", Type: "电视剧", TMDBID: 2002},
		},
		episodes: map[int]*pluginsdk.TMDBTVEpisodesResponse{
			2002: {TMDBID: 2002, Season: &season, Seasons: []pluginsdk.TMDBSeasonEpisodes{{SeasonNumber: 1, EpisodeCount: 12, AirDate: "2026-01-01"}}},
		},
	}
	p := newTestPlugin(t, Config{Enabled: true, Users: "10001", Days: 7, Notify: true}, host)
	report := p.runSync(context.Background())
	if report.Subscribed != 2 || len(host.addReqs) != 2 {
		t.Fatalf("应新增 2 条订阅，report=%+v addReqs=%d", report, len(host.addReqs))
	}
	movie := host.addReqs[0]
	if movie.Title != "测试电影" || movie.Type != "电影" || movie.TMDBID == nil || *movie.TMDBID != 1001 || movie.MediaSource != "tmdb" || movie.MediaID != "1001" || movie.DoubanID != "111" {
		t.Fatalf("电影订阅请求异常: %+v", movie)
	}
	if movie.Username != "豆瓣豆友A想看" {
		t.Fatalf("订阅用户名异常: %q", movie.Username)
	}
	tv := host.addReqs[1]
	if tv.Type != "电视剧" || tv.Season == nil || *tv.Season != 1 || tv.TotalEpisode == nil || *tv.TotalEpisode != 12 || tv.TMDBID == nil || *tv.TMDBID != 2002 {
		t.Fatalf("剧集订阅请求异常: %+v", tv)
	}
	_, history := p.snapshotState()
	if len(history) != 2 || history[0].Action != "subscribe" || history[0].MediaSource != "douban" || history[0].MediaID != "111" {
		t.Fatalf("历史记录异常: %+v", history)
	}
	if len(host.messages) != 1 || host.messages[0].MType != "SiteMessage" {
		t.Fatalf("通知发送异常: %+v", host.messages)
	}
	// 再次运行：历史去重，不应重复添加
	report2 := p.runSync(context.Background())
	if report2.Subscribed != 0 || report2.SkippedKnown != 2 || len(host.addReqs) != 2 {
		t.Fatalf("第二次同步应被历史去重，report=%+v", report2)
	}
}

func TestRunSync_SkipsOldAndExistingLibrary(t *testing.T) {
	old := time.Now().UTC().Add(-10 * 24 * time.Hour)
	now := time.Now().UTC()
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
<item><title>想看很久以前</title><link>https://movie.douban.com/subject/333/</link><pubDate>` + old.Format(time.RFC1123) + `</pubDate></item>
<item><title>想看库里已有</title><link>https://movie.douban.com/subject/444/</link><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
</channel></rss>`
	host := &fakeHost{
		feedBody: feed,
		doubanByID: map[string]*pluginsdk.DoubanMetadataResponse{
			"333": {DoubanID: "333", Title: "很久以前", Year: "2020", MediaType: "movie"},
			"444": {DoubanID: "444", Title: "库里已有", Year: "2025", MediaType: "movie"},
		},
		candByID: map[string]*pluginsdk.MediaCandidate{
			"444": {Title: "库里已有", Year: "2025", Type: "电影", TMDBID: 4004},
		},
		libResult: &pluginsdk.MediaLibraryExistsResponse{Exists: true, Complete: true},
	}
	p := newTestPlugin(t, Config{Enabled: true, Users: "123", Days: 7}, host)
	report := p.runSync(context.Background())
	if report.SkippedOld != 1 || report.Exists != 1 || report.Subscribed != 0 || len(host.addReqs) != 0 {
		t.Fatalf("应跳过超期条目并识别媒体库已有，report=%+v", report)
	}
	_, history := p.snapshotState()
	if len(history) != 1 || history[0].Action != "exist" || history[0].MediaID != "444" {
		t.Fatalf("历史记录异常: %+v", history)
	}
}

func TestRunSync_DaysZeroStillFiltersOldItems(t *testing.T) {
	old := time.Now().UTC().Add(-10 * 24 * time.Hour)
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
<item><title>想看十天前的旧条目</title><link>https://movie.douban.com/subject/777/</link><pubDate>` + old.Format(time.RFC1123) + `</pubDate></item>
</channel></rss>`
	host := &fakeHost{
		feedBody: feed,
		doubanByID: map[string]*pluginsdk.DoubanMetadataResponse{
			"777": {DoubanID: "777", Title: "十天前的旧条目", Year: "2025", MediaType: "movie"},
		},
		candByID: map[string]*pluginsdk.MediaCandidate{
			"777": {Title: "十天前的旧条目", Year: "2025", Type: "电影", TMDBID: 7777},
		},
	}
	p := newTestPlugin(t, Config{Enabled: true, Users: "10001", Days: 0}, host)
	// 直接构造未归一化的 0，确认运行期也按默认 7 天过滤，绝不退化为“不限天数”。
	p.state.Settings.Days = 0
	report := p.runSync(context.Background())
	if report.SkippedOld != 1 || report.Subscribed != 0 || len(host.addReqs) != 0 {
		t.Fatalf("days=0 仍必须过滤超过 7 天的旧条目，report=%+v", report)
	}
}

func TestParseSequelTitleAndFindUniqueExactTV(t *testing.T) {
	base, season, ok := parseSequelTitle("漫长的季节2")
	if !ok || base != "漫长的季节" || season != 2 {
		t.Fatalf("续集标题解析异常: base=%q season=%d ok=%v", base, season, ok)
	}
	if _, _, ok := parseSequelTitle("问心2"); ok {
		t.Fatalf("原剧名不足 3 字时不应识别为续集")
	}
	items := []pluginsdk.MediaCandidate{
		{Title: "漫长的季节", Type: "电视剧", TMDBID: 9001},
		{Title: "漫长的季节", Type: "电视剧", TMDBID: 9002},
	}
	if id := findUniqueExactTV(items, "漫长的季节"); id != 0 {
		t.Fatalf("多条同名候选必须 fail-closed，实际 %d", id)
	}
	items = items[:1]
	if id := findUniqueExactTV(items, "漫长的季节"); id != 9001 {
		t.Fatalf("唯一同名候选应返回 9001，实际 %d", id)
	}
}

func TestOnEvent_RemoteCommandTriggersSync(t *testing.T) {
	now := time.Now().UTC()
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
<item><title>想看远程命令电影</title><link>https://movie.douban.com/subject/555/</link><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
</channel></rss>`
	host := &fakeHost{
		feedBody: feed,
		doubanByID: map[string]*pluginsdk.DoubanMetadataResponse{
			"555": {DoubanID: "555", Title: "远程命令电影", Year: "2025", MediaType: "movie"},
		},
		candByID: map[string]*pluginsdk.MediaCandidate{
			"555": {Title: "远程命令电影", Year: "2025", Type: "电影", TMDBID: 5555},
		},
	}
	p := newTestPlugin(t, Config{Enabled: true, Users: "123", Days: 7}, host)
	ev := pluginsdk.PluginEvent{
		Type: pluginsdk.EventPluginAction,
		Payload: map[string]any{
			"plugin_id": "DoubanSync",
			"command":   "/douban_sync",
			"action":    "douban_sync",
			"channel":   "telegram",
			"userid":    "u1",
			"chat_id":   "c1",
		},
	}
	if err := p.OnEvent(context.Background(), ev); err != nil {
		t.Fatalf("OnEvent 异常: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		adds, msgs := host.counts()
		if adds >= 1 && msgs >= 2 {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	adds, msgs := host.counts()
	if adds != 1 {
		t.Fatalf("远程命令应触发 1 条订阅，实际 %d", adds)
	}
	if msgs < 2 {
		t.Fatalf("远程命令应回复开始与完成通知，实际 %d", msgs)
	}
	messages := host.messageSnapshot()
	if messages[0].Channel != "telegram" || messages[1].ChatID != "c1" || messages[1].UserID != "u1" {
		t.Fatalf("远程命令回复目标异常: %+v", messages)
	}
}
