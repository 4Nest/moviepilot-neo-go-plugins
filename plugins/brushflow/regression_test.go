package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type fakeBrushHost struct {
	mu                 sync.Mutex
	features           []string
	sites              []pluginsdk.SiteSummary
	downloaders        []pluginsdk.DownloaderSnapshot
	subscribes         []pluginsdk.SubscribeItem
	browseItems        map[int64][]pluginsdk.SiteBrowseItem
	torrentData        []byte
	downloaderFiles    map[string][]pluginsdk.DownloaderFileItem
	addResp            *pluginsdk.AddTorrentResponse
	addErrStatus       int
	onAddTorrent       func(req pluginsdk.AddTorrentRequest) (*pluginsdk.AddTorrentResponse, int)
	addReqs            []pluginsdk.AddTorrentRequest
	setTagReqs         []pluginsdk.SetTorrentTagsRequest
	deleteReqs         []pluginsdk.DeleteTorrentRequest
	notifyReqs         []pluginsdk.NotifyMessageRequest
	listDownloadersErr bool
}

func startFakeBrushHost(t *testing.T, fh *fakeBrushHost) *pluginsdk.HostClient {
	t.Helper()
	if fh.torrentData == nil {
		info := "d6:lengthi1048576e4:name8:test.mkv12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaae"
		fh.torrentData = []byte("d4:info" + info + "e")
	}
	sockDir, err := os.MkdirTemp("/tmp", "bf-test-*")
	if err != nil {
		sockDir = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	}
	sock := filepath.Join(sockDir, "host.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("监听测试 UDS 失败: %v", err)
	}
	srv := &http.Server{Handler: fh}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return pluginsdk.NewHostClient(sock, "test-token")
}

func (f *fakeBrushHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	writeJSON := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	switch r.URL.Path {
	case "/host/v1/capabilities":
		writeJSON(pluginsdk.HostCapabilitiesResponse{
			CoreVersion: "1.0.21",
			APIVersion:  1,
			Features:    append([]string(nil), f.features...),
		})
	case "/host/v1/sites":
		writeJSON(map[string]any{"sites": f.sites})
	case "/host/v1/sites/browse":
		var req pluginsdk.SiteBrowseRequest
		_ = json.Unmarshal(body, &req)
		writeJSON(pluginsdk.SiteBrowseResponse{Items: append([]pluginsdk.SiteBrowseItem(nil), f.browseItems[req.SiteID]...)})
	case "/host/v1/sites/fetch-torrent":
		writeJSON(pluginsdk.SiteFetchTorrentResponse{
			Filename:   "test.torrent",
			DataBase64: base64.StdEncoding.EncodeToString(f.torrentData),
			StatusCode: http.StatusOK,
		})
	case "/host/v1/downloaders":
		if f.listDownloadersErr {
			http.Error(w, "downloader error", http.StatusInternalServerError)
			return
		}
		snaps := make([]pluginsdk.DownloaderSnapshot, len(f.downloaders))
		for i := range f.downloaders {
			cp := f.downloaders[i]
			cp.Torrents = append([]map[string]any(nil), f.downloaders[i].Torrents...)
			snaps[i] = cp
		}
		writeJSON(map[string]any{"downloaders": snaps})
	case "/host/v1/downloaders/add":
		var req pluginsdk.AddTorrentRequest
		_ = json.Unmarshal(body, &req)
		f.addReqs = append(f.addReqs, req)
		if f.onAddTorrent != nil {
			resp, status := f.onAddTorrent(req)
			if status >= 400 {
				http.Error(w, "add failed", status)
				return
			}
			writeJSON(resp)
			return
		}
		if f.addErrStatus >= 400 {
			http.Error(w, "add failed", f.addErrStatus)
			return
		}
		if f.addResp != nil {
			writeJSON(f.addResp)
			return
		}
		writeJSON(pluginsdk.AddTorrentResponse{Success: true, Hash: "newhash001"})
	case "/host/v1/downloaders/tags/set":
		var req pluginsdk.SetTorrentTagsRequest
		_ = json.Unmarshal(body, &req)
		f.setTagReqs = append(f.setTagReqs, req)
		writeJSON(pluginsdk.SetTorrentTagsResponse{Success: true})
	case "/host/v1/downloaders/tags":
		writeJSON(pluginsdk.ListDownloaderTagsResponse{Tags: []string{}})
	case "/host/v1/downloaders/delete":
		var req pluginsdk.DeleteTorrentRequest
		_ = json.Unmarshal(body, &req)
		f.deleteReqs = append(f.deleteReqs, req)
		writeJSON(pluginsdk.DeleteTorrentResponse{Deleted: true})
	case "/host/v1/downloaders/files":
		var req struct {
			Downloader string `json:"downloader"`
			Hash       string `json:"hash"`
		}
		_ = json.Unmarshal(body, &req)
		writeJSON(pluginsdk.DownloaderFilesResponse{
			Downloader: req.Downloader,
			Hash:       req.Hash,
			Files:      append([]pluginsdk.DownloaderFileItem(nil), f.downloaderFiles[req.Hash]...),
		})
	case "/host/v1/subscribes":
		writeJSON(map[string]any{"items": f.subscribes})
	case "/host/v1/notify/send":
		var req pluginsdk.NotifyMessageRequest
		_ = json.Unmarshal(body, &req)
		f.notifyReqs = append(f.notifyReqs, req)
		writeJSON(map[string]any{"sent": true})
	default:
		http.NotFound(w, r)
	}
}

func newTestPlugin(t *testing.T, host *pluginsdk.HostClient, features []string) *BrushFlowPlugin {
	t.Helper()
	p := &BrushFlowPlugin{}
	_, err := p.Init(context.Background(), host, pluginsdk.InitRequest{
		DataDir:      t.TempDir(),
		HostFeatures: features,
	})
	if err != nil {
		t.Fatalf("Init 失败: %v", err)
	}
	t.Cleanup(func() { _ = p.Stop(context.Background()) })
	return p
}

// P0-1: AddTorrent 返回 AlreadyExists=true 时绝不覆写原有标签、绝不纳管、绝不删种。
func TestP0_1_AlreadyExistsDoesNotOverwriteTagsOrManageOrDelete(t *testing.T) {
	now := time.Now().Unix()
	fh := &fakeBrushHost{
		features: []string{pluginsdk.HostFeatureSiteBrowse}, // 模拟旧宿主无 skip_system_tags，检验不会调用 SetTorrentTags
		sites:    []pluginsdk.SiteSummary{{ID: 1, Name: "测试站"}},
		downloaders: []pluginsdk.DownloaderSnapshot{{
			Name: "qb",
			Type: "qbittorrent",
			Torrents: []map[string]any{{
				"hash":          "existinghash001",
				"name":          "User Subscribed Movie",
				"size":          1048576,
				"progress":      1.0,
				"ratio":         5.0,
				"uploaded":      5242880,
				"downloaded":    1048576,
				"tags":          []string{"MOVIEPILOT", "保种"},
				"added_on":      now - 7200,
				"completion_on": now - 7000,
				"seeding_time":  7000,
			}},
		}},
		browseItems: map[int64][]pluginsdk.SiteBrowseItem{
			1: {{
				SiteID:               1,
				Title:                "User Subscribed Movie",
				Size:                 1048576,
				TorrentID:            "1001",
				DownloadVolumeFactor: 0,
				PageURL:              "https://example.org/details.php?id=1001",
			}},
		},
		addResp: &pluginsdk.AddTorrentResponse{
			Success:       true,
			Hash:          "existinghash001",
			AlreadyExists: true,
		},
	}
	host := startFakeBrushHost(t, fh)
	p := newTestPlugin(t, host, fh.features)

	seedTime := 0.1
	task := &TaskConfig{
		ID:            "task1",
		Name:          "测试任务",
		Enabled:       true,
		SiteID:        1,
		Downloader:    "qb",
		BrushInterval: 10,
		CheckInterval: 5,
		Freeleech:     "free",
		HR:            "yes",
		Tag:           "刷流-测试站",
		SeedTime:      &seedTime,
	}
	p.mu.Lock()
	p.state.Tasks = []*TaskConfig{task}
	p.state.Torrents[task.ID] = map[string]*TorrentRecord{}
	p.mu.Unlock()

	report := newRunReport("brush", time.Now())
	if err := p.doBrush(context.Background(), task, report); err != nil {
		t.Fatalf("doBrush 失败: %v", err)
	}
	if report.AddedCount != 0 {
		t.Fatalf("AlreadyExists 种子不应计入 AddedCount: %d", report.AddedCount)
	}
	if report.ReasonCounts["下载器已存在该种子"] != 1 {
		t.Fatalf("应记录原因 下载器已存在该种子: %+v", report.ReasonCounts)
	}
	fh.mu.Lock()
	setTagsCount := len(fh.setTagReqs)
	fh.mu.Unlock()
	if setTagsCount != 0 {
		t.Fatalf("AlreadyExists 种子绝不可调用 SetTorrentTags 覆写标签，实际调用=%d", setTagsCount)
	}
	p.mu.Lock()
	_, managed := p.state.Torrents[task.ID]["existinghash001"]
	p.mu.Unlock()
	if managed {
		t.Fatal("AlreadyExists 种子绝不可写入 p.state.Torrents 纳管")
	}

	// 即使后续立即执行 doCheck，也绝不可删除该种子。
	chkReport := newRunReport("check", time.Now())
	if err := p.doCheck(context.Background(), task, chkReport); err != nil {
		t.Fatalf("doCheck 失败: %v", err)
	}
	fh.mu.Lock()
	delCount := len(fh.deleteReqs)
	fh.mu.Unlock()
	if delCount != 0 {
		t.Fatalf("非本插件添加的已存在种子绝不可被删除，实际删种=%d", delCount)
	}
}

// P0-1: 保留系统标签校验 + 外部同标签存量种子隔离不误删。
func TestP0_1_ReservedTagValidationAndExternalTorrentIsolation(t *testing.T) {
	now := time.Now().Unix()
	for _, badTag := range []string{"MOVIEPILOT", "moviepilot", "mp", "刷流", "整理", "已整理"} {
		body, _ := json.Marshal(map[string]any{
			"name":           "测试任务",
			"site_id":        1,
			"downloader":     "qb",
			"brush_interval": 10,
			"check_interval": 5,
			"tag":            badTag,
		})
		if _, err := normalizeTaskPayload(body, nil, "示例站", now); err == nil {
			t.Fatalf("保留标签 %q 应被拒绝", badTag)
		}
	}

	// 外部人工种子恰好带有与任务相同的标签，doCheck 必须隔离到 Unmanaged，绝不删除源文件。
	fh := &fakeBrushHost{
		sites: []pluginsdk.SiteSummary{{ID: 1, Name: "示例站"}},
		downloaders: []pluginsdk.DownloaderSnapshot{{
			Name: "qb",
			Type: "qbittorrent",
			Torrents: []map[string]any{{
				"hash":          "externalhash999",
				"name":          "Manual Seed",
				"size":          2048,
				"progress":      1.0,
				"ratio":         10.0,
				"uploaded":      20480,
				"downloaded":    2048,
				"tags":          []string{"刷流-示例站"},
				"added_on":      now - 10000,
				"completion_on": now - 9000,
				"seeding_time":  9000,
			}},
		}},
	}
	host := startFakeBrushHost(t, fh)
	p := newTestPlugin(t, host, nil)
	seedTime := 0.1
	task := &TaskConfig{
		ID: "task-iso", Name: "隔离测试", Enabled: true, SiteID: 1, Downloader: "qb",
		BrushInterval: 10, CheckInterval: 5, Freeleech: "free", HR: "yes",
		Tag: "刷流-示例站", SeedTime: &seedTime,
	}
	p.mu.Lock()
	p.state.Tasks = []*TaskConfig{task}
	p.state.Torrents[task.ID] = map[string]*TorrentRecord{}
	p.mu.Unlock()

	chk := newRunReport("check", time.Now())
	if err := p.doCheck(context.Background(), task, chk); err != nil {
		t.Fatalf("doCheck 失败: %v", err)
	}
	fh.mu.Lock()
	delCount := len(fh.deleteReqs)
	fh.mu.Unlock()
	if delCount != 0 {
		t.Fatalf("外部同标签种子绝不可自动删除，实际删种=%d", delCount)
	}
	p.mu.Lock()
	_, inManaged := p.state.Torrents[task.ID]["externalhash999"]
	_, inUnmanaged := p.state.Unmanaged[task.ID]["externalhash999"]
	p.mu.Unlock()
	if inManaged || !inUnmanaged {
		t.Fatalf("外部同标签种子应隔离在 Unmanaged（inManaged=%v, inUnmanaged=%v）", inManaged, inUnmanaged)
	}
}

// P0-3: 并发后台任务、重入 Init、Stop 与原子落盘在 -race 下零竞争且状态文件完好。
func TestP0_3_ConcurrentStopInitAndBackgroundRace(t *testing.T) {
	fh := &fakeBrushHost{
		features: []string{pluginsdk.HostFeatureSiteBrowse, pluginsdk.HostFeatureDownloaderAddSkipSystemTags},
		sites:    []pluginsdk.SiteSummary{{ID: 1, Name: "示例站"}},
		downloaders: []pluginsdk.DownloaderSnapshot{{
			Name: "qb", Type: "qbittorrent",
		}},
		browseItems: map[int64][]pluginsdk.SiteBrowseItem{1: {}},
	}
	host := startFakeBrushHost(t, fh)
	dataDir := t.TempDir()
	p := &BrushFlowPlugin{}
	if _, err := p.Init(context.Background(), host, pluginsdk.InitRequest{DataDir: dataDir, HostFeatures: fh.features}); err != nil {
		t.Fatalf("初次 Init 失败: %v", err)
	}

	task := &TaskConfig{
		ID: "task-race", Name: "并发测试", Enabled: true, SiteID: 1, Downloader: "qb",
		BrushInterval: 10, CheckInterval: 5, Freeleech: "free", HR: "yes", Tag: "刷流-并发",
	}
	p.mu.Lock()
	p.state.Tasks = []*TaskConfig{task}
	p.state.Torrents[task.ID] = map[string]*TorrentRecord{
		"h1": {Hash: "h1", TaskID: task.ID, Title: "t1", Size: 1024},
	}
	p.mu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = p.enqueueTaskOperation(task.ID, "check")
			_ = p.persistState()
			p.mu.Lock()
			if p.state.Torrents[task.ID] != nil {
				p.state.Torrents[task.ID]["h1"].Uploaded = int64(idx * 100)
			}
			p.mu.Unlock()
		}(i)
	}
	wg.Wait()

	// 重入 Init + Stop 并发验证
	if _, err := p.Init(context.Background(), host, pluginsdk.InitRequest{DataDir: dataDir, HostFeatures: fh.features}); err != nil {
		t.Fatalf("重入 Init 失败: %v", err)
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}

	// 验证落盘状态文件完整可读且无残留临时文件
	loaded, err := loadState(dataDir)
	if err != nil {
		t.Fatalf("重读状态文件失败: %v", err)
	}
	if len(loaded.Tasks) != 1 || loaded.Tasks[0].ID != task.ID {
		t.Fatalf("落盘任务不一致: %+v", loaded.Tasks)
	}
	entries, _ := os.ReadDir(dataDir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("存在未清理的临时状态文件: %s", e.Name())
		}
	}
}

// P0-4: 后端严格清洗 javascript:/data:/协议相对等非 http(s) URL，防同源 XSS。
func TestP0_4_SanitizeHTTPURLBlocksXSS(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"javascript:alert(1)", ""},
		{"  JaVaScRiPt:fetch('/api')  ", ""},
		{"data:text/html,<script>alert(1)</script>", ""},
		{"vbscript:msgbox(1)", ""},
		{"//evil.example/path", ""},
		{"ftp://example.org/file", ""},
		{"http://", ""},
		{"https://user:pass@example.org/details.php?id=42", "https://example.org/details.php?id=42"},
		{"http://example.org/torrents/1", "http://example.org/torrents/1"},
	}
	for _, tc := range cases {
		if got := sanitizeHTTPURL(tc.in); got != tc.want {
			t.Fatalf("sanitizeHTTPURL(%q)=%q, want %q", tc.in, got, tc.want)
		}
	}

	// 即使历史状态已落盘恶意链接，handleTaskDetail 返回给前端前也会二次清洗。
	p := newTestPlugin(t, nil, nil)
	task := &TaskConfig{ID: "task-xss", Name: "XSS检查", Enabled: true, SiteID: 1, Downloader: "qb", BrushInterval: 10, CheckInterval: 5}
	p.mu.Lock()
	p.state.Tasks = []*TaskConfig{task}
	p.state.Torrents[task.ID] = map[string]*TorrentRecord{
		"bad":  {Hash: "bad", TaskID: task.ID, Title: "evil", PageURL: "javascript:alert(document.cookie)", Time: 2},
		"good": {Hash: "good", TaskID: task.ID, Title: "ok", PageURL: "https://example.org/t/1", Time: 1},
	}
	p.mu.Unlock()

	resp := p.handleTaskDetail(context.Background(), task.ID, map[string]string{"state": "active"})
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("handleTaskDetail 返回异常: %+v", resp)
	}
	var envelope struct {
		Data struct {
			Torrents struct {
				Items []TorrentRecord `json:"items"`
			} `json:"torrents"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &envelope); err != nil {
		t.Fatalf("解析详情响应失败: %v", err)
	}
	for _, it := range envelope.Data.Torrents.Items {
		if it.Hash == "bad" && it.PageURL != "" {
			t.Fatalf("恶意 javascript: URL 未被清洗: %q", it.PageURL)
		}
		if it.Hash == "good" && it.PageURL != "https://example.org/t/1" {
			t.Fatalf("合法 https URL 被误改: %q", it.PageURL)
		}
	}
}

// H-1: previewReclaim 订阅排除正向/反向验证（无订阅放行、未命中放行、命中订阅拦截）。
func TestH1_PreviewReclaimSubscriptionExclusion(t *testing.T) {
	now := time.Now()
	future := now.Add(6 * time.Hour).Format("2006-01-02 15:04:05")
	dlFactor := 0.0
	hrFalse := false

	fh := &fakeBrushHost{
		features: []string{pluginsdk.HostFeatureDownloaderFiles},
		sites:    []pluginsdk.SiteSummary{{ID: 1, Name: "示例站"}},
		downloaders: []pluginsdk.DownloaderSnapshot{{
			Name: "qb", Type: "qbittorrent",
		}},
		subscribes: []pluginsdk.SubscribeItem{},
	}
	host := startFakeBrushHost(t, fh)
	p := newTestPlugin(t, host, fh.features)
	minFree := 60
	diskGB := 100.0
	task := &TaskConfig{
		ID: "task-prev", Name: "严格预演", Enabled: true, SiteID: 1, Downloader: "qb",
		BrushInterval: 10, CheckInterval: 5, Freeleech: "free", HR: "yes",
		ExceptSubscribe: true, StrictAdmission: true, NonHRLabel: "免考核",
		MinFreeMinutes: &minFree, DiskSize: &diskGB, Tag: "刷流-示例站", SavePath: "/virtual/dl",
	}
	p.mu.Lock()
	p.state.Tasks = []*TaskConfig{task}
	p.state.Torrents[task.ID] = map[string]*TorrentRecord{}
	p.mu.Unlock()

	pl := &ReclaimPreview{
		Title:                "Some Random Documentary 2026 1080p",
		Size:                 1024 * 1024,
		Freedate:             &future,
		DownloadVolumeFactor: &dlFactor,
		HitAndRun:            &hrFalse,
		Labels:               []string{"免考核"},
		SubscriptionExcluded: true,
	}

	// 1) 系统无活跃订阅时应放行（容量充足），不应报“未排除订阅”
	resNoSub := p.previewReclaim(context.Background(), host, task, pl).(map[string]any)
	if resNoSub["reason"] != "容量充足" {
		t.Fatalf("无活跃订阅时应放行至容量评估，实际=%+v", resNoSub)
	}

	// 2) 有活跃订阅但候选未命中时应放行
	fh.mu.Lock()
	fh.subscribes = []pluginsdk.SubscribeItem{{ID: 1, Name: "其他剧集", Keyword: "OtherShow"}}
	fh.mu.Unlock()
	resMiss := p.previewReclaim(context.Background(), host, task, pl).(map[string]any)
	if resMiss["reason"] != "容量充足" {
		t.Fatalf("未命中任何订阅时应放行，实际=%+v", resMiss)
	}

	// 3) 候选命中订阅名称或关键词时必须拦截返回“命中订阅内容”
	fh.mu.Lock()
	fh.subscribes = []pluginsdk.SubscribeItem{{ID: 2, Name: "无关名称", Keyword: "Random Documentary"}}
	fh.mu.Unlock()
	resHit := p.previewReclaim(context.Background(), host, task, pl).(map[string]any)
	if resHit["reason"] != "命中订阅内容" {
		t.Fatalf("命中订阅关键词时应拦截为 命中订阅内容，实际=%+v", resHit)
	}
}

// H-2: DelNoFree 促销刚到期时应立即触发检查（不再是永假死代码）。
func TestH2_DelNoFreeTriggersCheckImmediatelyOnExpiry(t *testing.T) {
	p := newTestPlugin(t, nil, nil)
	now := time.Now().Truncate(time.Second)
	expiredAt := now.Add(-20 * time.Second)
	task := &TaskConfig{
		ID: "task-nofree", Name: "促销到期测试", Enabled: true, SiteID: 1, Downloader: "qb",
		BrushInterval: 60, CheckInterval: 60, Freeleech: "free", DelNoFree: true,
	}
	p.mu.Lock()
	p.state.Tasks = []*TaskConfig{task}
	p.state.Torrents[task.ID] = map[string]*TorrentRecord{
		"dl1": {
			Hash:     "dl1",
			TaskID:   task.ID,
			Title:    "正在下载的促销种",
			Size:     1024,
			Progress: 0.4,
			Freedate: expiredAt.Format("2006-01-02 15:04:05"),
		},
	}
	// 上次检查早于到期时刻：必须立即触发
	dueBefore := p.hasExpiredPromotionDueLocked(task, now, expiredAt.Unix()-10)
	// 上次检查晚于到期时刻：不应重复触发
	dueAfter := p.hasExpiredPromotionDueLocked(task, now, expiredAt.Unix()+5)
	// 尚未到期：不应触发
	p.state.Torrents[task.ID]["dl1"].Freedate = now.Add(5 * time.Minute).Format("2006-01-02 15:04:05")
	dueFuture := p.hasExpiredPromotionDueLocked(task, now, expiredAt.Unix()-10)
	// 已完成种子即使过期：不应触发
	p.state.Torrents[task.ID]["dl1"].Freedate = expiredAt.Format("2006-01-02 15:04:05")
	p.state.Torrents[task.ID]["dl1"].Progress = 1.0
	dueComplete := p.hasExpiredPromotionDueLocked(task, now, expiredAt.Unix()-10)
	p.mu.Unlock()

	if !dueBefore {
		t.Fatal("促销已过期且上次检查早于到期时刻时必须立即触发检查")
	}
	if dueAfter {
		t.Fatal("过期后已检查过不应重复触发")
	}
	if dueFuture {
		t.Fatal("促销未过期不应触发")
	}
	if dueComplete {
		t.Fatal("已完成种子促销过期不应触发")
	}
}

// H-3: AddTorrent 报错后绝不重发第二次 AddTorrent；支持 skip_system_tags 时单次携带且不调 SetTorrentTags。
func TestH3_AddTorrentNoRetryOnErrorAndSkipSystemTags(t *testing.T) {
	fh := &fakeBrushHost{
		features: []string{pluginsdk.HostFeatureSiteBrowse, pluginsdk.HostFeatureDownloaderAddSkipSystemTags},
		sites:    []pluginsdk.SiteSummary{{ID: 1, Name: "示例站"}},
		downloaders: []pluginsdk.DownloaderSnapshot{{
			Name: "qb", Type: "qbittorrent",
		}},
		browseItems: map[int64][]pluginsdk.SiteBrowseItem{
			1: {{
				SiteID: 1, Title: "Torrent A", Size: 1048576, TorrentID: "1", DownloadVolumeFactor: 0,
			}},
		},
		addErrStatus: http.StatusInternalServerError,
	}
	host := startFakeBrushHost(t, fh)
	p := newTestPlugin(t, host, fh.features)
	task := &TaskConfig{
		ID: "task-h3", Name: "SDK测试", Enabled: true, SiteID: 1, Downloader: "qb",
		BrushInterval: 10, CheckInterval: 5, Freeleech: "free", HR: "yes", Tag: "刷流-示例站",
	}
	p.mu.Lock()
	p.state.Tasks = []*TaskConfig{task}
	p.state.Torrents[task.ID] = map[string]*TorrentRecord{}
	p.mu.Unlock()

	rep := newRunReport("brush", time.Now())
	_ = p.doBrush(context.Background(), task, rep)
	fh.mu.Lock()
	errAddCalls := len(fh.addReqs)
	firstSkip := errAddCalls > 0 && fh.addReqs[0].SkipSystemTags
	fh.addErrStatus = 0
	fh.addReqs = nil
	fh.mu.Unlock()
	if errAddCalls != 1 || !firstSkip {
		t.Fatalf("加种失败后绝不可重试重发 AddTorrent，calls=%d skip=%v", errAddCalls, firstSkip)
	}

	// 成功时支持 skip_system_tags 则不应再调用 SetTorrentTags
	rep2 := newRunReport("brush", time.Now())
	if err := p.doBrush(context.Background(), task, rep2); err != nil {
		t.Fatalf("doBrush 失败: %v", err)
	}
	fh.mu.Lock()
	okAddCalls := len(fh.addReqs)
	okSkip := okAddCalls == 1 && fh.addReqs[0].SkipSystemTags
	tagCalls := len(fh.setTagReqs)
	fh.mu.Unlock()
	if !okSkip || tagCalls != 0 {
		t.Fatalf("支持 skip_system_tags 时应单次携带 SkipSystemTags 且不调 SetTorrentTags: calls=%d skip=%v tagCalls=%d", okAddCalls, okSkip, tagCalls)
	}
}

// H-4: global.go 统一刷新口径、拦截 addedOn<=0、跨任务关联顺序无关、与 handleTaskState 并发零 Data Race。
func TestH4_GlobalDynamicDeleteRaceAndInvariants(t *testing.T) {
	now := time.Now().Unix()
	fh := &fakeBrushHost{
		features: []string{pluginsdk.HostFeatureDownloaderDeleteGuard},
		sites:    []pluginsdk.SiteSummary{{ID: 1, Name: "站A"}, {ID: 2, Name: "站B"}},
		downloaders: []pluginsdk.DownloaderSnapshot{{
			Name: "qb", Type: "qbittorrent",
			Torrents: []map[string]any{
				{
					"hash":          "deletable01",
					"name":          "Old Seed",
					"size":          int64(2 * 1024 * 1024 * 1024),
					"total_size":    int64(2 * 1024 * 1024 * 1024),
					"progress":      1.0,
					"ratio":         1.5,
					"uploaded":      int64(3 * 1024 * 1024 * 1024),
					"downloaded":    int64(2 * 1024 * 1024 * 1024),
					"tags":          []string{"刷流-站A"},
					"added_on":      now - 20000,
					"completion_on": now - 15000,
					"seeding_time":  1000,
				},
				{
					"hash":          "noaddedon02",
					"name":          "Missing AddedOn",
					"size":          int64(2 * 1024 * 1024 * 1024),
					"total_size":    int64(2 * 1024 * 1024 * 1024),
					"progress":      1.0,
					"ratio":         1.5,
					"uploaded":      int64(3 * 1024 * 1024 * 1024),
					"downloaded":    int64(2 * 1024 * 1024 * 1024),
					"tags":          []string{"刷流-站A"},
					"added_on":      0,
					"completion_on": now - 18000,
					"seeding_time":  1000,
				},
				{
					"hash":          "sharedhash03",
					"name":          "Shared Seed",
					"size":          int64(2 * 1024 * 1024 * 1024),
					"total_size":    int64(2 * 1024 * 1024 * 1024),
					"progress":      1.0,
					"tags":          []string{"刷流-站A", "刷流-站B"},
					"added_on":      now - 30000,
					"completion_on": now - 25000,
					"seeding_time":  20000,
				},
			},
		}},
	}
	host := startFakeBrushHost(t, fh)
	p := newTestPlugin(t, host, nil)
	hitFalse := false
	taskA := &TaskConfig{
		ID: "task-a", Name: "任务A", Enabled: true, Notify: true, SiteID: 1, Downloader: "qb",
		BrushInterval: 10, CheckInterval: 5, ProxyDelete: true, Tag: "刷流-站A",
	}
	taskB := &TaskConfig{
		ID: "task-b", Name: "任务B", Enabled: true, Notify: true, SiteID: 2, Downloader: "qb",
		BrushInterval: 10, CheckInterval: 5, ProxyDelete: true, Tag: "刷流-站B",
	}
	p.mu.Lock()
	p.state.Settings.GlobalProxyDelete = true
	p.state.Settings.GlobalDeleteSizeRange = "1-2"
	p.state.Tasks = []*TaskConfig{taskA, taskB}
	p.state.Torrents["task-a"] = map[string]*TorrentRecord{
		"deletable01":  {Hash: "deletable01", TaskID: "task-a", Title: "Old Seed", Size: 2 * 1024 * 1024 * 1024, HitAndRun: &hitFalse},
		"noaddedon02":  {Hash: "noaddedon02", TaskID: "task-a", Title: "Missing AddedOn", Size: 2 * 1024 * 1024 * 1024, HitAndRun: &hitFalse},
		"sharedhash03": {Hash: "sharedhash03", TaskID: "task-a", Title: "Shared Seed", Size: 2 * 1024 * 1024 * 1024, HitAndRun: &hitFalse},
	}
	p.state.Torrents["task-b"] = map[string]*TorrentRecord{
		"sharedhash03": {Hash: "sharedhash03", TaskID: "task-b", Title: "Shared Seed", Size: 2 * 1024 * 1024 * 1024, HitAndRun: &hitFalse},
	}
	p.mu.Unlock()

	// 并发切换任务状态（验证锁外通知值拷贝零 Data Race）
	stopFlip := make(chan struct{})
	var flipWG sync.WaitGroup
	flipWG.Add(1)
	go func() {
		defer flipWG.Done()
		for i := 0; i < 30; i++ {
			select {
			case <-stopFlip:
				return
			default:
				p.handleTaskState("task-a", &pluginsdk.ActionRequest{Body: []byte(`{"enabled":true}`)})
			}
		}
	}()

	rep := newRunReport("check", time.Now())
	deleted, err := p.runGlobalDynamicDeletes(context.Background(), rep)
	close(stopFlip)
	flipWG.Wait()
	if err != nil {
		t.Fatalf("runGlobalDynamicDeletes 失败: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("应仅删除 deletable01（跳过 noaddedon02 与受保护的 sharedhash03），实际 deleted=%d", deleted)
	}
	if rep.ReasonCounts["缺少 added_on，跳过删除"] != 1 {
		t.Fatalf("应记录缺少 added_on 跳过原因: %+v", rep.ReasonCounts)
	}
	p.mu.Lock()
	rec1 := p.state.Torrents["task-a"]["deletable01"]
	seedingTime := rec1.SeedingTime
	activeSeeding := rec1.ActiveSeedingTime
	addedOn := rec1.AddedOn
	p.mu.Unlock()
	if seedingTime < 14900 || activeSeeding != 1000 || addedOn != now-20000 {
		t.Fatalf("global.go 刷新口径应与 check.go 一致: SeedingTime=%d ActiveSeedingTime=%d AddedOn=%d", seedingTime, activeSeeding, addedOn)
	}
}

// H-5: 多任务并发加种由 brushMu 互斥防止突破 GlobalMaxDlCount；单任务带宽限额仅比对本任务下载器。
func TestH5_GlobalLimitMutexAndTaskDownloaderBandwidth(t *testing.T) {
	var dlCount int
	fh := &fakeBrushHost{
		features: []string{pluginsdk.HostFeatureSiteBrowse, pluginsdk.HostFeatureDownloaderAddSkipSystemTags},
		sites:    []pluginsdk.SiteSummary{{ID: 1, Name: "站1"}, {ID: 2, Name: "站2"}},
		downloaders: []pluginsdk.DownloaderSnapshot{
			{Name: "qb1", Type: "qbittorrent", UploadSpeed: 100 * 1024, DownloadSpeed: 100 * 1024},
			{Name: "qb2", Type: "qbittorrent", UploadSpeed: 50000 * 1024, DownloadSpeed: 50000 * 1024},
		},
		browseItems: map[int64][]pluginsdk.SiteBrowseItem{
			1: {{SiteID: 1, Title: "Site1 Torrent", Size: 1024 * 1024, TorrentID: "11", DownloadVolumeFactor: 0}},
			2: {{SiteID: 2, Title: "Site2 Torrent", Size: 1024 * 1024, TorrentID: "22", DownloadVolumeFactor: 0}},
		},
	}
	fh.onAddTorrent = func(req pluginsdk.AddTorrentRequest) (*pluginsdk.AddTorrentResponse, int) {
		dlCount++
		hash := "added-" + req.Tags[0]
		// 模拟下载器立即出现下载中的新种子
		fh.downloaders[0].Torrents = append(fh.downloaders[0].Torrents, map[string]any{
			"hash":     hash,
			"name":     hash,
			"size":     1024 * 1024,
			"progress": 0.1,
			"tags":     req.Tags,
		})
		return &pluginsdk.AddTorrentResponse{Success: true, Hash: hash}, http.StatusOK
	}

	host := startFakeBrushHost(t, fh)
	p := newTestPlugin(t, host, fh.features)
	maxGlobalDl := 1
	taskMaxUp := 500.0 // KB/s：qb1 仅 100KB/s 应放行，尽管 qb2 是 50000KB/s！
	t1 := &TaskConfig{
		ID: "t1", Name: "任务1", Enabled: true, SiteID: 1, Downloader: "qb1",
		BrushInterval: 10, CheckInterval: 5, Freeleech: "free", HR: "yes", Tag: "刷流-站1",
		MaxUpSpeed: &taskMaxUp,
	}
	t2 := &TaskConfig{
		ID: "t2", Name: "任务2", Enabled: true, SiteID: 2, Downloader: "qb1",
		BrushInterval: 10, CheckInterval: 5, Freeleech: "free", HR: "yes", Tag: "刷流-站2",
		MaxUpSpeed: &taskMaxUp,
	}
	p.mu.Lock()
	p.state.Settings.GlobalMaxDlCount = &maxGlobalDl
	p.state.Tasks = []*TaskConfig{t1, t2}
	p.state.Torrents["t1"] = map[string]*TorrentRecord{}
	p.state.Torrents["t2"] = map[string]*TorrentRecord{}
	p.mu.Unlock()

	var wg sync.WaitGroup
	r1 := newRunReport("brush", time.Now())
	r2 := newRunReport("brush", time.Now())
	wg.Add(2)
	go func() { defer wg.Done(); _ = p.doBrush(context.Background(), t1, r1) }()
	go func() { defer wg.Done(); _ = p.doBrush(context.Background(), t2, r2) }()
	wg.Wait()

	totalAdded := r1.AddedCount + r2.AddedCount
	if totalAdded != 1 {
		t.Fatalf("GlobalMaxDlCount=1 下双任务并发只能新增 1 颗（且不被无关下载器 qb2 速度拦截），实际 r1=%d r2=%d", r1.AddedCount, r2.AddedCount)
	}
}

// H-6: SeedAvgSpeed 按做种时间浮点计算 + H&R 种子不受低 SeedRatio(<1.0) 提前误删。
func TestH6_SeedAvgSpeedFloatAndHRProtection(t *testing.T) {
	now := time.Now()
	nowUnix := now.Unix()
	hitFalse := false
	hitTrue := true

	// 1) 种子下载耗时 10 小时，做种刚满 40 分钟（2400s），期间上传 500 KB/s * 2400s = 1.2GB。
	// 若错用下载+做种总时间（38400s）会算成 31 KB/s 误删；按做种时间应为 500 KB/s，高于阈值 100 KB/s 不删！
	avgThreshold := 100.0 // KB/s
	task := &TaskConfig{ID: "t-h6", SeedAvgSpeed: &avgThreshold}
	rec := &TorrentRecord{HitAndRun: &hitFalse}
	lt := liveTorrent{
		Progress:     1.0,
		AddedOn:      nowUnix - 10*3600 - 2400,
		CompletionOn: nowUnix - 2400,
		Uploaded:     500 * 1024 * 2400,
	}
	if should, reason := evaluateDeleteCondition(task, rec, lt, now, nowUnix); should {
		t.Fatalf("做种平均上传 500 KB/s 高于 100 KB/s 不应误删: %s", reason)
	}

	// 浮点精度：上传速度 0.4 KB/s（409.6 B/s），阈值 0.5 KB/s（512 B/s）应触发删除
	lowThresh := 0.5
	taskLow := &TaskConfig{ID: "t-h6-low", SeedAvgSpeed: &lowThresh}
	ltLow := liveTorrent{
		Progress:     1.0,
		AddedOn:      nowUnix - 3600,
		CompletionOn: nowUnix - 2000,
		Uploaded:     400 * 2000,
	}
	if should, _ := evaluateDeleteCondition(taskLow, rec, ltLow, now, nowUnix); !should {
		t.Fatal("平均上传 400 B/s 低于 0.5 KB/s 应触发删除")
	}

	// 2) H&R 保护：SeedRatio=0.5 (<1.0) 时，即便实际 ratio=0.8 也绝不可提前删 H&R 种子
	lowRatio := 0.5
	hrHours := 72.0
	hrTask := &TaskConfig{ID: "t-hr", SeedRatio: &lowRatio, HRSeedTime: &hrHours}
	hrRec := &TorrentRecord{HitAndRun: &hitTrue}
	hrLive := liveTorrent{
		Progress:    1.0,
		Downloaded:  1024 * 1024,
		Uploaded:    819 * 1024,
		Ratio:       0.8,
		SeedingTime: 10 * 3600, // 远未满 72h
	}
	if should, reason := evaluateDeleteCondition(hrTask, hrRec, hrLive, now, nowUnix); should {
		t.Fatalf("低 SeedRatio(<1.0) 不应提前误删未满考核的 H&R 种子: %s", reason)
	}

	// 当 SeedRatio=1.2 (>=1.0) 且实际 ratio=1.5 时，允许按高分享率豁免删除
	highRatio := 1.2
	hrTaskHigh := &TaskConfig{ID: "t-hr2", SeedRatio: &highRatio, HRSeedTime: &hrHours}
	hrLiveHigh := hrLive
	hrLiveHigh.Ratio = 1.5
	if should, _ := evaluateDeleteCondition(hrTaskHigh, hrRec, hrLiveHigh, now, nowUnix); !should {
		t.Fatal("SeedRatio>=1.0 且实际分享率达标时应允许 H&R 豁免删除")
	}
}

// H-7 & M-1 & M-2 & M-5 综合回归测试。
func TestH7_M1_M2_M5_Regressions(t *testing.T) {
	p := newTestPlugin(t, nil, nil)

	// H-7: /debug/browse 调试端点必须已移除返回 404
	debugResp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodGet,
		Action: "/debug/browse",
		Query:  map[string]string{"site_id": "1"},
	})
	if debugResp == nil || debugResp.StatusCode != http.StatusNotFound {
		t.Fatalf("/debug/browse 应返回 404，实际=%+v", debugResp)
	}

	// M-1: show_sidebar_nav 真正控制 RuntimeStatus / Init 的 SidebarNav，且图标非非法 brush
	_, navOn, _ := p.RuntimeStatus(context.Background())
	if len(navOn) != 1 || navOn[0].Icon == "brush" || navOn[0].Icon == "" {
		t.Fatalf("开启 show_sidebar_nav 时应返回合法侧边栏导航: %+v", navOn)
	}
	setResp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/settings",
		Body:   []byte(`{"enabled":true,"show_sidebar_nav":false}`),
	})
	if setResp == nil || setResp.StatusCode != http.StatusOK {
		t.Fatalf("保存全局设置失败: %+v", setResp)
	}
	_, navOff, _ := p.RuntimeStatus(context.Background())
	if len(navOff) != 0 {
		t.Fatalf("关闭 show_sidebar_nav 后 RuntimeStatus 必须返回空 SidebarNav，实际=%+v", navOff)
	}

	// M-2: 运行中任务拒绝 handleUpdateTask 修改
	fh := &fakeBrushHost{
		sites:       []pluginsdk.SiteSummary{{ID: 1, Name: "示例站"}},
		downloaders: []pluginsdk.DownloaderSnapshot{{Name: "qb", Type: "qbittorrent"}},
	}
	host := startFakeBrushHost(t, fh)
	p2 := newTestPlugin(t, host, nil)
	p2.mu.Lock()
	p2.state.Tasks = []*TaskConfig{{
		ID: "task-m2", Name: "原任务", Enabled: true, SiteID: 1, Downloader: "qb",
		BrushInterval: 10, CheckInterval: 5, Tag: "刷流-原任务",
	}}
	p2.state.Runtime["task-m2"] = &TaskRuntime{State: "running", Operation: "brush"}
	p2.mu.Unlock()
	updResp := p2.handleUpdateTask(context.Background(), "task-m2", &pluginsdk.ActionRequest{
		Method: http.MethodPut,
		Action: "/tasks/task-m2",
		Body:   []byte(`{"name":"新名字","site_id":1,"downloader":"qb","brush_interval":10,"check_interval":5,"tag":"刷流-原任务"}`),
	})
	var updBody pluginsdk.APIResponse
	_ = json.Unmarshal(updResp.Body, &updBody)
	if updBody.Success {
		t.Fatalf("运行中任务不应允许修改: %s", string(updResp.Body))
	}

	// M-5: parseSiteTime 正确兼容 RFC3339 带时区偏移
	ts, ok := parseSiteTime("2026-12-31T12:00:00+08:00", 0)
	if !ok {
		t.Fatal("parseSiteTime 应支持带时区偏移的 RFC3339")
	}
	wantUTC := time.Date(2026, 12, 31, 4, 0, 0, 0, time.UTC)
	if !ts.UTC().Equal(wantUTC) {
		t.Fatalf("RFC3339 解析时刻不符: got=%s want=%s", ts.UTC(), wantUTC)
	}
}
