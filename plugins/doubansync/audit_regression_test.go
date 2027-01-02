package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

// H-1: 并发 Stop + runSync（-race 下零数据竞争，且不遗留损坏的 state.json 或临时文件）
func TestStopConcurrentWithRunSync_NoDataRace(t *testing.T) {
	now := time.Now().UTC()
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
<item><title>想看并发测试片</title><link>https://movie.douban.com/subject/801/</link><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
</channel></rss>`

	started := make(chan struct{})
	release := make(chan struct{})
	host := &fakeHost{
		feedBody: feed,
		doubanByID: map[string]*pluginsdk.DoubanMetadataResponse{
			"801": {DoubanID: "801", Title: "并发测试片", Year: "2026", MediaType: "movie"},
		},
		candByID: map[string]*pluginsdk.MediaCandidate{
			"801": {Title: "并发测试片", Year: "2026", Type: "电影", TMDBID: 8001},
		},
		onFetchRSS: func(ctx context.Context, req pluginsdk.RSSFetchRequest) (*pluginsdk.RSSFetchResponse, error) {
			close(started)
			<-release
			return &pluginsdk.RSSFetchResponse{StatusCode: 200, Body: feed}, nil
		},
	}

	dir := t.TempDir()
	p := &DoubanSyncPlugin{}
	if _, err := p.initWithHost(context.Background(), host, pluginsdk.InitRequest{
		DataDir: dir,
		Config:  map[string]any{"enabled": true, "users": "10001", "days": 7},
	}); err != nil {
		t.Fatalf("initWithHost 失败: %v", err)
	}

	done, ok := p.launchRun()
	if !ok {
		t.Fatalf("应成功启动 runSync")
	}
	<-started

	// 用极短超时触发 Stop 等待超时路径，确保不会无锁读写 state 导致 Data Race
	stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := p.Stop(stopCtx); err != nil {
		t.Fatalf("Stop 异常: %v", err)
	}

	close(release)
	<-done

	// 验证磁盘上的 state.json 完整可解析，且无残留临时文件
	if _, existed, err := loadState(dir); err != nil || !existed {
		t.Fatalf("state.json 应完整可解析，existed=%v err=%v", existed, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取数据目录失败: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("不应残留临时文件: %s", e.Name())
		}
	}
}

func TestSaveState_ConcurrentAtomic(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			st := newState()
			st.Settings.Users = fmt.Sprintf("user_%d", idx)
			if err := saveState(dir, st); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("并发原子落盘失败: %v", err)
	}
	if _, existed, err := loadState(dir); err != nil || !existed {
		t.Fatalf("并发落盘后状态文件应有效，existed=%v err=%v", existed, err)
	}
}

// H-2: 多季续集（第 1 步 ConvertMediaIdentity 命中无季号原剧 & 第 3 步 RecognizeMedia 带 Season）均不误订成 S01
func TestResolveMedia_MultiSeasonSequel_DoesNotHardcodeS01(t *testing.T) {
	now := time.Now().UTC()
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
<item><title>想看庆余年 第二季</title><link>https://movie.douban.com/subject/9101/</link><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
<item><title>想看漫长的季节2</title><link>https://movie.douban.com/subject/9102/</link><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
<item><title>想看三体 第3季</title><link>https://movie.douban.com/subject/9103/</link><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
</channel></rss>`

	season2 := 2
	host := &fakeHost{
		feedBody: feed,
		doubanByID: map[string]*pluginsdk.DoubanMetadataResponse{
			"9101": {DoubanID: "9101", Title: "庆余年 第二季", Year: "2024", MediaType: "tv"},
			"9102": {DoubanID: "9102", Title: "漫长的季节2", Year: "2026", MediaType: "tv"},
			"9103": {DoubanID: "9103", Title: "三体 第3季", Year: "2028", MediaType: "tv"},
		},
		// 9101 在第 1 步 ConvertMediaIdentity 映射到无季号的 TMDB 原剧 TV ID=5001
		candByID: map[string]*pluginsdk.MediaCandidate{
			"9101": {Title: "庆余年", Year: "2019", Type: "电视剧", TMDBID: 5001},
		},
		// 9102 在第 3 步 RecognizeMedia 识别出 TMDBID=5002 且 Season=2
		recognizeMap: map[string]*pluginsdk.MediaRecognizeResponse{
			"9102": {Recognized: true, Title: "漫长的季节", Year: "2023", Type: "电视剧", TMDBID: 5002, Season: &season2},
		},
		// 9103 走第 2 步续集搜索，TMDB 第 3 季尚未开播（AirDate 为空，EpisodeCount=0）
		searchItems: []pluginsdk.MediaCandidate{
			{Title: "三体", Type: "电视剧", TMDBID: 5003},
		},
		episodes: map[int]*pluginsdk.TMDBTVEpisodesResponse{
			5001: {TMDBID: 5001, Seasons: []pluginsdk.TMDBSeasonEpisodes{
				{SeasonNumber: 1, EpisodeCount: 46, AirDate: "2019-11-26"},
				{SeasonNumber: 2, EpisodeCount: 36, AirDate: "2024-05-16"},
			}},
			5002: {TMDBID: 5002, Seasons: []pluginsdk.TMDBSeasonEpisodes{
				{SeasonNumber: 1, EpisodeCount: 12, AirDate: "2023-04-22"},
				{SeasonNumber: 2, EpisodeCount: 12, AirDate: "2026-06-01"},
			}},
			5003: {TMDBID: 5003, Seasons: []pluginsdk.TMDBSeasonEpisodes{
				{SeasonNumber: 1, EpisodeCount: 30, AirDate: "2023-01-15"},
				{SeasonNumber: 3, EpisodeCount: 0, AirDate: ""},
			}},
		},
	}

	p := newTestPlugin(t, Config{Enabled: true, Users: "10001", Days: 7}, host)
	report := p.runSync(context.Background())
	if report.Subscribed != 3 || len(host.addReqs) != 3 {
		t.Fatalf("应新增 3 条续集订阅，report=%+v addReqs=%d", report, len(host.addReqs))
	}

	req1 := host.addReqs[0]
	if req1.Season == nil || *req1.Season != 2 || req1.TotalEpisode == nil || *req1.TotalEpisode != 36 {
		t.Fatalf("第 1 步映射续集不应误订 S01，实际 season=%v total_ep=%v", intPtrValue(req1.Season), intPtrValue(req1.TotalEpisode))
	}
	req2 := host.addReqs[1]
	if req2.Season == nil || *req2.Season != 2 || req2.TotalEpisode == nil || *req2.TotalEpisode != 12 {
		t.Fatalf("第 3 步 RecognizeMedia 续集不应丢弃 rec.Season，实际 season=%v total_ep=%v", intPtrValue(req2.Season), intPtrValue(req2.TotalEpisode))
	}
	req3 := host.addReqs[2]
	if req3.Season == nil || *req3.Season != 3 {
		t.Fatalf("未开播续集应保留 S03 而非 S01，实际 season=%v", intPtrValue(req3.Season))
	}
}

// H-3: RPC 失败或媒体类型未知时绝不盲建「电视剧 S01」纯豆瓣订阅并写入永久历史
func TestResolveMedia_RPCFailure_DoesNotFallbackToTVS01(t *testing.T) {
	now := time.Now().UTC()
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
<item><title>想看某部电影</title><link>https://movie.douban.com/subject/9201/</link><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
</channel></rss>`

	t.Run("RPC全部失败不建订阅不写历史", func(t *testing.T) {
		host := &fakeHost{
			feedBody:     feed,
			doubanErr:    errors.New("502 bad gateway"),
			convertErr:   errors.New("timeout"),
			recognizeErr: errors.New("timeout"),
		}
		p := newTestPlugin(t, Config{Enabled: true, Users: "10001", Days: 7}, host)
		report := p.runSync(context.Background())
		if report.Subscribed != 0 || len(host.addReqs) != 0 {
			t.Fatalf("RPC 失败绝不应盲建订阅，report=%+v addReqs=%+v", report, host.addReqs)
		}
		if report.Unrecognized != 1 {
			t.Fatalf("应计为未识别留待下次重试，report=%+v", report)
		}
		_, hist := p.snapshotState()
		if len(hist) != 0 {
			t.Fatalf("RPC 失败不应写入永久去重历史，hist=%+v", hist)
		}
	})

	t.Run("缺少豆瓣详情且类型未知不盲猜电视剧S01", func(t *testing.T) {
		host := &fakeHost{
			feedBody: feed,
			recognizeMap: map[string]*pluginsdk.MediaRecognizeResponse{
				"9201": {Recognized: false, Degraded: false},
			},
		}
		p := newTestPlugin(t, Config{Enabled: true, Users: "10001", Days: 7}, host)
		report := p.runSync(context.Background())
		if report.Subscribed != 0 || len(host.addReqs) != 0 {
			t.Fatalf("类型未知绝不应盲建电视剧 S01 订阅，report=%+v addReqs=%+v", report, host.addReqs)
		}
		_, hist := p.snapshotState()
		if len(hist) != 0 {
			t.Fatalf("类型未知不应写入永久历史，hist=%+v", hist)
		}
	})
}

// H-4: 禁用返回非 nil 空 Cron 切片，且配置修改后重启不回滚
func TestCronJobs_DisabledNonNilAndRestartDoesNotRollbackConfig(t *testing.T) {
	dir := t.TempDir()
	host := &fakeHost{}
	p := &DoubanSyncPlugin{}

	// 1) 初始禁用态 Init：必须返回非 nil 空切片清空宿主 Cron
	initResp, err := p.initWithHost(context.Background(), host, pluginsdk.InitRequest{
		DataDir: dir,
		Config:  map[string]any{"enabled": false, "users": "old_user", "days": 7},
	})
	if err != nil {
		t.Fatalf("Init 失败: %v", err)
	}
	if initResp.CronJobs == nil || len(initResp.CronJobs) != 0 {
		t.Fatalf("禁用态 CronJobs 必须为非 nil 空切片，实际 %#v", initResp.CronJobs)
	}
	_, _, rtCrons := p.RuntimeStatus(context.Background())
	if rtCrons == nil || len(rtCrons) != 0 {
		t.Fatalf("RuntimeStatus 禁用态 CronJobs 必须为非 nil 空切片，实际 %#v", rtCrons)
	}

	// 2) 通过面板修改配置（模拟宿主 ConfigSave 成功）
	body, _ := json.Marshal(map[string]any{
		"enabled": true,
		"users":   "new_user_1",
		"days":    15,
		"cron":    "0 9 * * MON-FRI",
	})
	resp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Action: "/settings",
		Method: http.MethodPost,
		Body:   body,
	})
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("保存配置失败: %+v", resp)
	}
	if len(host.savedConfigs) != 1 || host.savedConfigs[0]["users"] != "new_user_1" {
		t.Fatalf("应同步调用 host.ConfigSave 写回宿主，savedConfigs=%+v", host.savedConfigs)
	}

	// 3) 模拟宿主 ConfigSave 失败场景：用户再次修改配置后重启，即使宿主传回旧 req.Config 也不得回滚
	host.configSaveErr = pluginsdk.ErrForbidden
	body2, _ := json.Marshal(map[string]any{
		"enabled": true,
		"users":   "local_latest_user",
		"days":    21,
	})
	resp2 := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Action: "/settings",
		Method: http.MethodPost,
		Body:   body2,
	})
	if resp2 == nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("降级本地保存失败: %+v", resp2)
	}

	// 重启插件，宿主传入陈旧配置
	pRestart := &DoubanSyncPlugin{}
	if _, err := pRestart.initWithHost(context.Background(), host, pluginsdk.InitRequest{
		DataDir: dir,
		Config:  map[string]any{"enabled": false, "users": "old_user", "days": 7},
	}); err != nil {
		t.Fatalf("重启 Init 失败: %v", err)
	}
	cfg, _ := pRestart.snapshotState()
	if !cfg.Enabled || cfg.Users != "local_latest_user" || cfg.Days != 21 {
		t.Fatalf("重启不应回滚本地最新配置，实际 cfg=%+v", cfg)
	}
}

// H-5: 同步期间并发删除/清空历史不被复活，且 ctx 取消及时退出
func TestRunSync_ConcurrentHistoryDeleteNotOverwritten_AndCtxCancel(t *testing.T) {
	now := time.Now().UTC()
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
<item><title>想看新电影</title><link>https://movie.douban.com/subject/9502/</link><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
</channel></rss>`

	t.Run("并发删历史不被同步复活", func(t *testing.T) {
		inSync := make(chan struct{})
		proceed := make(chan struct{})
		host := &fakeHost{
			feedBody: feed,
			doubanByID: map[string]*pluginsdk.DoubanMetadataResponse{
				"9502": {DoubanID: "9502", Title: "新电影", Year: "2026", MediaType: "movie"},
			},
			candByID: map[string]*pluginsdk.MediaCandidate{
				"9502": {Title: "新电影", Year: "2026", Type: "电影", TMDBID: 95020},
			},
			onGetDoubanMeta: func(_ context.Context, id string) {
				if id == "9502" {
					close(inSync)
					<-proceed
				}
			},
		}
		p := newTestPlugin(t, Config{Enabled: true, Users: "10001", Days: 7}, host)
		// 预先存在一条历史记录 9501
		p.appendHistory(HistoryRecord{Action: "subscribe", Title: "旧电影", MediaSource: "douban", MediaID: "9501", Time: now.Format("2006-01-02 15:04:05"), TimeUnix: now.Unix()})

		done := make(chan *RunReport, 1)
		go func() {
			done <- p.runSync(context.Background())
		}()

		<-inSync
		// 同步进行中并发删除 9501
		delBody, _ := json.Marshal(map[string]any{"media_source": "douban", "media_id": "9501"})
		delResp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
			Action: "/history/delete",
			Method: http.MethodPost,
			Body:   delBody,
		})
		if delResp == nil || delResp.StatusCode != http.StatusOK {
			t.Fatalf("删除历史失败: %+v", delResp)
		}
		close(proceed)
		<-done

		_, hist := p.snapshotState()
		if len(hist) != 1 || hist[0].MediaID != "9502" {
			t.Fatalf("已删除的历史 9501 不应被同步复活，实际 hist=%+v", hist)
		}
	})

	t.Run("ctx 取消立即退出主循环", func(t *testing.T) {
		multiFeed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
<item><title>想看片一</title><link>https://movie.douban.com/subject/9601/</link><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
<item><title>想看片二</title><link>https://movie.douban.com/subject/9602/</link><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
</channel></rss>`
		ctx, cancel := context.WithCancel(context.Background())
		host := &fakeHost{
			feedBody: multiFeed,
			doubanByID: map[string]*pluginsdk.DoubanMetadataResponse{
				"9601": {DoubanID: "9601", Title: "片一", Year: "2026", MediaType: "movie"},
				"9602": {DoubanID: "9602", Title: "片二", Year: "2026", MediaType: "movie"},
			},
			candByID: map[string]*pluginsdk.MediaCandidate{
				"9601": {Title: "片一", Year: "2026", Type: "电影", TMDBID: 96010},
				"9602": {Title: "片二", Year: "2026", Type: "电影", TMDBID: 96020},
			},
			onAddSubscribe: func(_ context.Context, _ pluginsdk.AddSubscribeRequest) {
				cancel()
			},
		}
		p := newTestPlugin(t, Config{Enabled: true, Users: "10001,10002", Days: 7, Notify: true}, host)
		report := p.runSync(ctx)
		if report.Subscribed != 1 || len(host.addReqs) != 1 {
			t.Fatalf("ctx 取消后应立即中止，不再继续处理后续条目和用户，report=%+v addReqs=%d", report, len(host.addReqs))
		}
		if report.Message != "同步已取消" {
			t.Fatalf("取消态消息异常: %q", report.Message)
		}
		if len(host.messageSnapshot()) != 0 {
			t.Fatalf("取消同步不应发送完成通知")
		}
	})
}

// M-1: 豆瓣 user_id 校验与用户数上限（覆盖 settings 与 debug/feed）
func TestValidateDoubanUsers_AndAPIRejection(t *testing.T) {
	badIDs := []string{".", "..", "a..b", "../etc", "user/1", "user?x=1", strings.Repeat("a", 65)}
	for _, id := range badIDs {
		if err := ValidateDoubanUserID(id); err == nil {
			t.Errorf("非法 user_id %q 应被拒绝", id)
		}
	}
	goodIDs := []string{"10001", "user_name-1.2"}
	for _, id := range goodIDs {
		if err := ValidateDoubanUserID(id); err != nil {
			t.Errorf("合法 user_id %q 被拒: %v", id, err)
		}
	}
	many := make([]string, maxDoubanUsers+1)
	for i := range many {
		many[i] = fmt.Sprintf("u%d", i+1)
	}
	if _, err := ValidateDoubanUsers(strings.Join(many, ",")); err == nil {
		t.Fatalf("超过 %d 个用户 ID 应被拒绝", maxDoubanUsers)
	}

	host := &fakeHost{feedBody: "<rss/>"}
	p := newTestPlugin(t, Config{Enabled: true, Users: "10001", UseProxy: true}, host)

	// /settings 拒绝非法 user_id
	badBody, _ := json.Marshal(map[string]any{"users": "10001, .."})
	res := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Action: "/settings",
		Method: http.MethodPost,
		Body:   badBody,
	})
	var apiRes pluginsdk.APIResponse
	_ = json.Unmarshal(res.Body, &apiRes)
	if apiRes.Success {
		t.Fatalf("/settings 应拒绝包含 .. 的 user_id")
	}

	// /debug/feed 拒绝非法 user_id
	dbgBad := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Action: "/debug/feed",
		Method: http.MethodGet,
		Query:  map[string]string{"user_id": ".."},
	})
	apiRes = pluginsdk.APIResponse{}
	_ = json.Unmarshal(dbgBad.Body, &apiRes)
	if apiRes.Success {
		t.Fatalf("/debug/feed 应拒绝 ..")
	}

	// M-5: /debug/feed 支持 proxy=0/false 显式关闭代理覆盖配置中的 UseProxy=true
	dbgOK := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Action: "/debug/feed",
		Method: http.MethodGet,
		Query:  map[string]string{"user_id": "10001", "proxy": "false"},
	})
	apiRes = pluginsdk.APIResponse{}
	_ = json.Unmarshal(dbgOK.Body, &apiRes)
	if !apiRes.Success {
		t.Fatalf("/debug/feed 合法请求应成功: %+v", apiRes)
	}
	if host.lastFetchReq.UseProxy {
		t.Fatalf("proxy=false 应覆盖配置关闭代理")
	}
}

// M-2: RSS 域名白名单、单次解析上限 500 与海报 URL scheme 白名单
func TestParseDoubanFeed_WhitelistPosterSchemeAndLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel>`)
	// 非白名单域名与危险海报 scheme
	b.WriteString(`<item><title>想看外站钓鱼</title><link>https://evil.example.com/subject/11111/</link></item>`)
	b.WriteString(`<item><title>想看某本书</title><link>https://book.douban.com/subject/22222/</link></item>`)
	b.WriteString(`<item><title>想看正常片带危险海报</title><link>https://movie.douban.com/subject/33333/</link><description><![CDATA[<img src="javascript:alert(1)">]]></description></item>`)
	b.WriteString(`<item><title>想看正常片带Data海报</title><link>https://movie.douban.com/subject/33334/</link><description><![CDATA[<img src="data:image/svg+xml,<svg/>">]]></description></item>`)
	for i := 0; i < 520; i++ {
		fmt.Fprintf(&b, `<item><title>想看批量片%d</title><link>https://movie.douban.com/subject/%d/</link></item>`, i, 40000+i)
	}
	b.WriteString(`</channel></rss>`)

	items, err := parseDoubanFeed([]byte(b.String()))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(items) != maxFeedItems {
		t.Fatalf("解析条数应被限制为 %d，实际 %d", maxFeedItems, len(items))
	}
	if items[0].DoubanID != "33333" || items[0].Poster != "" {
		t.Fatalf("javascript: 海报应被过滤且外站/book 条目应被剔除，items[0]=%+v", items[0])
	}
	if items[1].DoubanID != "33334" || items[1].Poster != "" {
		t.Fatalf("data: 海报应被过滤，items[1]=%+v", items[1])
	}

	if got := normalizePosterURL("javascript:alert(1)"); got != "" {
		t.Fatalf("normalizePosterURL 不应放行 javascript:，实际 %q", got)
	}
	if got := normalizePosterURL("data:text/html,hi"); got != "" {
		t.Fatalf("normalizePosterURL 不应放行 data:，实际 %q", got)
	}
	if got := normalizePosterURL("//evil.example/a.jpg"); got != "" {
		t.Fatalf("normalizePosterURL 不应放行协议相对路径，实际 %q", got)
	}
	if got := normalizePosterURL("/abc.jpg"); got != "https://image.tmdb.org/t/p/w500/abc.jpg" {
		t.Fatalf("TMDB 相对路径规范化异常: %q", got)
	}
}

// M-4: 仅当 CheckMediaLibraryExists 成功且 Verified=true 时才置 ExistOK=true
func TestRunSync_ExistOKGuards(t *testing.T) {
	now := time.Now().UTC()
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
<item><title>想看核验测试片</title><link>https://movie.douban.com/subject/9801/</link><pubDate>` + now.Format(time.RFC1123) + `</pubDate></item>
</channel></rss>`

	cases := []struct {
		name        string
		libRes      *pluginsdk.MediaLibraryExistsResponse
		libErr      error
		wantExistOK bool
	}{
		{"核验报错保持false", nil, errors.New("mediaserver down"), false},
		{"未核验Verified=false保持false", &pluginsdk.MediaLibraryExistsResponse{Verified: false}, nil, false},
		{"核验通过且未完整入库置true", &pluginsdk.MediaLibraryExistsResponse{Verified: true, Exists: false, Complete: false}, nil, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host := &fakeHost{
				feedBody: feed,
				doubanByID: map[string]*pluginsdk.DoubanMetadataResponse{
					"9801": {DoubanID: "9801", Title: "核验测试片", Year: "2026", MediaType: "movie"},
				},
				candByID: map[string]*pluginsdk.MediaCandidate{
					"9801": {Title: "核验测试片", Year: "2026", Type: "电影", TMDBID: 98010},
				},
				libResult: tc.libRes,
				libErr:    tc.libErr,
			}
			p := newTestPlugin(t, Config{Enabled: true, Users: "10001", Days: 7}, host)
			report := p.runSync(context.Background())
			if report.Subscribed != 1 || len(host.addReqs) != 1 {
				t.Fatalf("应提交 1 条订阅，report=%+v", report)
			}
			if host.addReqs[0].ExistOK != tc.wantExistOK {
				t.Fatalf("%s: ExistOK=%v, want %v", tc.name, host.addReqs[0].ExistOK, tc.wantExistOK)
			}
		})
	}
}

// M-5: OnEvent 核对非空 PluginID
func TestOnEvent_IgnoresOtherPluginID(t *testing.T) {
	host := &fakeHost{feedBody: "<rss/>"}
	p := newTestPlugin(t, Config{Enabled: true, Users: "10001"}, host)
	ev := pluginsdk.PluginEvent{
		Type: pluginsdk.EventPluginAction,
		Payload: map[string]any{
			"plugin_id": "OtherPlugin",
			"command":   "/douban_sync",
			"action":    "douban_sync",
			"channel":   "telegram",
		},
	}
	if err := p.OnEvent(context.Background(), ev); err != nil {
		t.Fatalf("OnEvent 异常: %v", err)
	}
	if len(host.messageSnapshot()) != 0 {
		t.Fatalf("不匹配的 plugin_id 不应触发回复或同步")
	}
}

// 补充验证 state 文件权限为 0600
func TestSaveState_FilePermission0600(t *testing.T) {
	dir := t.TempDir()
	if err := saveState(dir, newState()); err != nil {
		t.Fatalf("saveState 失败: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, stateFileName))
	if err != nil {
		t.Fatalf("Stat 失败: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("state.json 权限应为 0600，实际 %o", perm)
	}
}
