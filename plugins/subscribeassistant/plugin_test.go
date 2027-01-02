package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type fakeHost struct {
	t              *testing.T
	mu             sync.Mutex
	subs           map[int64]pluginsdk.SubscribeItem
	missing        map[int64]pluginsdk.ResolveSubscribeMissingResponse
	meta           map[string]pluginsdk.TMDBMetadataResponse
	episodes       map[string]pluginsdk.TMDBTVEpisodesResponse
	evidence       map[int64]pluginsdk.SubscribeCandidateEvidenceResponse
	lastSetStates  []pluginsdk.SetSubscribeStateRequest
	lastUpdates    []pluginsdk.UpdateSubscribeRequest
	nextID         int64
	downloaders    []pluginsdk.DownloaderSnapshot
	deleted        []pluginsdk.DeleteTorrentRequest
	deletedHistory []int64
	deletedStorage []pluginsdk.DeleteStorageFileRequest
	backfills      []pluginsdk.BackfillSubscribeEpisodesRequest
	forceSearches  []int64
	history        []pluginsdk.TransferHistoryEntry
	createdReqs    []pluginsdk.AddSubscribeRequest
	notifications  []pluginsdk.NotifyMessageRequest
	savedConfigs   []map[string]any
	recognizeReqs  []pluginsdk.MediaRecognizeRequest
	recognizeResp  *pluginsdk.MediaRecognizeResponse
	getSubCalls    int
	onGetSubscribe func(id int64)
}

func startFakeHost(t *testing.T) (*fakeHost, *pluginsdk.HostClient) {
	t.Helper()
	fh := &fakeHost{t: t, subs: map[int64]pluginsdk.SubscribeItem{}, missing: map[int64]pluginsdk.ResolveSubscribeMissingResponse{}, meta: map[string]pluginsdk.TMDBMetadataResponse{}, episodes: map[string]pluginsdk.TMDBTVEpisodesResponse{}, evidence: map[int64]pluginsdk.SubscribeCandidateEvidenceResponse{}, nextID: 1000}
	sockDir, err := os.MkdirTemp("/tmp", "sae-*")
	if err != nil {
		sockDir = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	}
	sock := filepath.Join(sockDir, "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: fh}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ln.Close() })
	return fh, pluginsdk.NewHostClient(sock, "test-token")
}

func (f *fakeHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	path := r.URL.Path
	f.mu.Lock()
	defer f.mu.Unlock()
	write := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
	switch path {
	case "/host/v1/capabilities":
		write(pluginsdk.HostCapabilitiesResponse{CoreVersion: "1.0.19", APIVersion: 1, Features: []string{
			pluginsdk.HostFeatureSubscribeControl, pluginsdk.HostFeatureSubscribeMutation,
			pluginsdk.HostFeatureSubscribeRollbackEpisodes, pluginsdk.HostFeatureSubscribeResolveMissing,
			pluginsdk.HostFeatureSubscribeCRUD, pluginsdk.HostFeatureTransferHistoryDelete,
			pluginsdk.HostFeatureTransferHistoryDeleteGuard, pluginsdk.HostFeatureHistoryRead,
			pluginsdk.HostFeatureTMDBEpisodeGroup, pluginsdk.HostFeatureMetadataReleaseDate,
			pluginsdk.HostFeatureSubscribeCandidateEvidence,
		}})
		return
	case "/host/v1/downloaders":
		write(map[string]any{"downloaders": f.downloaders})
		return
	case "/host/v1/downloaders/delete":
		var req pluginsdk.DeleteTorrentRequest
		_ = json.Unmarshal(body, &req)
		f.deleted = append(f.deleted, req)
		write(pluginsdk.DeleteTorrentResponse{Deleted: true})
		return
	case "/host/v1/subscribes/rollback-episodes":
		write(pluginsdk.RollbackSubscribeEpisodesResponse{Success: true, Changed: true})
		return
	case "/host/v1/subscribes/refresh-progress":
		write(pluginsdk.SubscribeMutationResponse{Success: true})
		return
	case "/host/v1/subscribes/best-version":
		write(pluginsdk.SubscribeMutationResponse{Success: true})
		return
	case "/host/v1/subscribes/backfill-episodes":
		var req pluginsdk.BackfillSubscribeEpisodesRequest
		_ = json.Unmarshal(body, &req)
		f.backfills = append(f.backfills, req)
		write(pluginsdk.SubscribeMutationResponse{Success: true})
		return
	case "/host/v1/transfer/history":
		write(pluginsdk.TransferHistoryPage{Items: append([]pluginsdk.TransferHistoryEntry(nil), f.history...)})
		return
	case "/host/v1/transfer/history/delete":
		var req pluginsdk.DeleteTransferHistoryRequest
		_ = json.Unmarshal(body, &req)
		f.deletedHistory = append(f.deletedHistory, req.ID)
		write(pluginsdk.DeleteTransferHistoryResponse{Success: true, RecordDeleted: true, SrcDeleted: req.DeleteSrc, DestDeleted: req.DeleteDest})
		return
	case "/host/v1/storage/delete-file":
		var req pluginsdk.DeleteStorageFileRequest
		_ = json.Unmarshal(body, &req)
		f.deletedStorage = append(f.deletedStorage, req)
		write(pluginsdk.StorageDeleteResponse{Success: true, Deleted: true, Storage: req.Storage, Path: req.Path})
		return
	case "/host/v1/config":
		if r.Method == http.MethodPut {
			var cfg map[string]any
			_ = json.Unmarshal(body, &cfg)
			f.savedConfigs = append(f.savedConfigs, cfg)
			write(map[string]any{"success": true})
			return
		}
		if len(f.savedConfigs) > 0 {
			write(f.savedConfigs[len(f.savedConfigs)-1])
			return
		}
		write(map[string]any{})
		return
	case "/host/v1/media/recognize":
		var req pluginsdk.MediaRecognizeRequest
		_ = json.Unmarshal(body, &req)
		f.recognizeReqs = append(f.recognizeReqs, req)
		if f.recognizeResp != nil {
			write(*f.recognizeResp)
			return
		}
		write(pluginsdk.MediaRecognizeResponse{Recognized: false})
		return
	}
	switch {
	case strings.HasPrefix(path, "/host/v1/metadata/tmdb/"):
		rest := strings.TrimPrefix(path, "/host/v1/metadata/tmdb/")
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		if len(parts) >= 3 && parts[2] == "episodes" {
			key := parts[0] + ":" + parts[1]
			if resp, ok := f.episodes[key]; ok {
				write(resp)
				return
			}
			http.NotFound(w, r)
			return
		}
		if len(parts) >= 2 {
			key := parts[0] + ":" + parts[1]
			if resp, ok := f.meta[key]; ok {
				write(resp)
				return
			}
			http.NotFound(w, r)
			return
		}
	case path == "/host/v1/subscribes/resolve-missing":
		var req pluginsdk.ResolveSubscribeMissingRequest
		_ = json.Unmarshal(body, &req)
		resp := f.missing[req.SubscribeID]
		write(resp)
		return
	case path == "/host/v1/subscribes/state":
		var req pluginsdk.SetSubscribeStateRequest
		_ = json.Unmarshal(body, &req)
		f.lastSetStates = append(f.lastSetStates, req)
		for _, id := range req.IDs {
			if s, ok := f.subs[id]; ok {
				s.State = req.State
				f.subs[id] = s
			}
		}
		write(pluginsdk.SetSubscribeStateResponse{UpdatedIDs: req.IDs})
		return
	case path == "/host/v1/subscribes/remove":
		var req pluginsdk.RemoveSubscribesRequest
		_ = json.Unmarshal(body, &req)
		for _, id := range req.IDs {
			delete(f.subs, id)
		}
		write(pluginsdk.RemoveSubscribesResponse{DeletedIDs: req.IDs})
		return
	case path == "/host/v1/subscribes/history":
		write(pluginsdk.SubscribeHistoryPage{Items: []pluginsdk.SubscribeHistoryItem{}})
		return
	case path == "/host/v1/subscribes" && r.Method == http.MethodGet:
		var items []pluginsdk.SubscribeItem
		for _, s := range f.subs {
			items = append(items, s)
		}
		write(map[string]any{"items": items})
		return
	case path == "/host/v1/subscribes" && r.Method == http.MethodPost:
		var req pluginsdk.AddSubscribeRequest
		_ = json.Unmarshal(body, &req)
		f.createdReqs = append(f.createdReqs, req)
		f.nextID++
		id := f.nextID
		tmdb := 0
		if req.TMDBID != nil {
			tmdb = *req.TMDBID
		}
		item := pluginsdk.SubscribeItem{ID: id, Name: req.Title, Year: req.Year, Type: req.Type, TMDBID: tmdb, MediaSource: req.MediaSource, MediaID: req.MediaID, Season: req.Season, EpisodeGroup: req.EpisodeGroup, BestVersion: req.BestVersion != 0, BestVersionFull: req.BestVersionFull, Username: req.Username, State: req.State, StartEpisode: req.StartEpisode, TotalEpisode: req.TotalEpisode}
		f.subs[id] = item
		write(pluginsdk.CreateSubscribeResponse{Success: true, SubscribeID: id, Subscribe: &item})
		return
	case strings.HasPrefix(path, "/host/v1/subscribes/"):
		rest := strings.TrimPrefix(path, "/host/v1/subscribes/")
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		id, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if len(parts) >= 2 && parts[1] == "candidate-evidence" {
			write(f.evidence[id])
			return
		}
		if len(parts) >= 2 && parts[1] == "force-search" {
			f.forceSearches = append(f.forceSearches, id)
			write(pluginsdk.ForceSearchSubscribeResponse{Success: true, SubscribeID: id, Status: "completed"})
			return
		}
		if len(parts) >= 2 && parts[1] == "refresh-progress" {
			write(pluginsdk.SubscribeMutationResponse{Success: true, Subscribe: nil})
			return
		}
		s, ok := f.subs[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPut {
			var req pluginsdk.UpdateSubscribeRequest
			_ = json.Unmarshal(body, &req)
			f.lastUpdates = append(f.lastUpdates, req)
			if req.State != nil {
				s.State = *req.State
			}
			if req.TotalEpisode != nil {
				s.TotalEpisode = req.TotalEpisode
			}
			if req.StartEpisode != nil {
				s.StartEpisode = req.StartEpisode
			}
			f.subs[id] = s
			write(pluginsdk.UpdateSubscribeResponse{Success: true, Subscribe: &s})
			return
		}
		if r.Method == http.MethodGet {
			f.getSubCalls++
			cb := f.onGetSubscribe
			if cb != nil {
				f.mu.Unlock()
				cb(id)
				f.mu.Lock()
			}
		}
		write(s)
		return
	case strings.HasSuffix(path, "/force-search") && r.Method == http.MethodPost:
		write(pluginsdk.ForceSearchSubscribeResponse{Success: true})
		return
	case path == "/host/v1/download/history":
		write(pluginsdk.DownloadHistoryPage{Items: []pluginsdk.DownloadHistoryItem{}})
		return
	case path == "/host/v1/notify/send":
		var req pluginsdk.NotifyMessageRequest
		_ = json.Unmarshal(body, &req)
		f.notifications = append(f.notifications, req)
		write(pluginsdk.NotifySendResponse{Success: true})
		return
	case strings.Contains(path, "/downloaders") && r.Method == http.MethodGet:
		write(map[string]any{"downloaders": []pluginsdk.DownloaderSnapshot{}})
		return
	}
	http.NotFound(w, r)
}

func newTestPlugin(t *testing.T, cfg Config) (*Plugin, *fakeHost) {
	t.Helper()
	fh, client := startFakeHost(t)
	p := &Plugin{host: client, dataDir: t.TempDir(), state: newState(), cfg: cfg, tmdbMeta: map[string]tmdbMetaCacheEntry{}, tmdbEps: map[string]tmdbEpCacheEntry{}, recogCache: map[string]recogCacheEntry{}}
	p.baseCtx = context.Background()
	return p, fh
}

func testTVSub() *Sub {
	return &Sub{ID: 1, Name: "测试剧", Year: "2026", Type: "电视剧", Season: 1, StartEpisode: 1, TotalEpisode: 8, TMDBID: 100, MediaSource: "themoviedb", MediaID: "100", State: "R", Username: "tester"}
}

func testConfig() Config {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.PendingDownload = false
	cfg.PendingEnhanced = false
	cfg.PauseEnhanced = false
	cfg.SkipDeletion = true
	return cfg
}

func (f *fakeHost) setMeta(key string, m pluginsdk.TMDBMetadataResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.meta[key] = m
}

func (f *fakeHost) setEpisodes(key string, eps []pluginsdk.TMDBEpisodeItem) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.episodes[key] = pluginsdk.TMDBTVEpisodesResponse{Episodes: eps}
}

func (f *fakeHost) setMissing(id int64, r pluginsdk.ResolveSubscribeMissingResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.missing[id] = r
}

func TestConfigDefaultsAndCoercion(t *testing.T) {
	cfg := configFromMap(map[string]any{"enabled": "true", "auto_check_interval_minutes": "45", "cadence_multiplier": "2.5", "paused_probe_reasons": []any{"no_download", "all"}, "delete_exclude_tags": "H&R, test"})
	if !cfg.Enabled || cfg.AutoCheckMinutes != 45 || cfg.CadenceMultiplier != 2.5 || len(cfg.PausedProbeReasons) != 2 || len(cfg.excludeTags()) != 2 {
		t.Fatalf("配置解析异常: %+v", cfg)
	}
	if cfg.BestVersionCron != "0 15 * * *" {
		t.Fatalf("默认 cron 异常: %q", cfg.BestVersionCron)
	}
}

func TestParseEpisodesFromString(t *testing.T) {
	cases := map[string][]int{
		"Show.S01E01-E03.1080p": {1, 2, 3},
		"剧名 第5-6集":              {5, 6},
		"Show E12":              {12},
		"other":                 nil,
	}
	for in, want := range cases {
		got := parseEpisodesFromString(in)
		if len(got) != len(want) {
			t.Fatalf("%q: got %v want %v", in, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%q: got %v want %v", in, got, want)
			}
		}
	}
}

func TestCompletionGuardHighConfidenceAllows(t *testing.T) {
	cfg := testConfig()
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.setMeta("tv:100", pluginsdk.TMDBMetadataResponse{MediaType: "tv", TMDBID: 100, Status: "Ended"})
	fh.setEpisodes("tv:100", []pluginsdk.TMDBEpisodeItem{{SeasonNumber: 1, EpisodeNumber: 1, AirDate: "2027-01-01"}})
	resp, err := p.OnSubscribeCompletionCheck(context.Background(), pluginsdk.SubscribeCompletionCheckRequest{
		Subscribe:    pluginsdk.SubscribeLifecycleEventData{SubscribeID: sub.ID, Name: sub.Name, Type: sub.Type, TMDBID: 100, MediaSource: "themoviedb", MediaID: "100", Season: intPtr(1), TotalEpisode: intPtr(8), StartEpisode: intPtr(1), State: "R"},
		TotalEpisode: 8, StartEpisode: 1, BestVersion: false,
		MediaInfo: &pluginsdk.SubscribeCompletionMediaSummary{TMDBID: 100, MediaType: "电视剧", Season: intPtr(1), SeriesStatus: "Ended"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Cancel {
		t.Fatalf("高置信完结不应被否决: %+v", resp)
	}
}

func TestCompletionGuardLowConfidenceSmallScopeVetoes(t *testing.T) {
	cfg := testConfig()
	cfg.CompletionGuardMode = "balanced"
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	sub.TotalEpisode = 2
	fh.setMeta("tv:100", pluginsdk.TMDBMetadataResponse{MediaType: "tv", TMDBID: 100, Status: "Returning Series", Seasons: []map[string]any{{"season_number": float64(1), "episode_count": float64(2), "air_date": "2027-01-01"}}})
	fh.setEpisodes("tv:100", []pluginsdk.TMDBEpisodeItem{{SeasonNumber: 1, EpisodeNumber: 1, AirDate: "2027-01-01"}, {SeasonNumber: 1, EpisodeNumber: 2, AirDate: "2027-01-01"}})
	fh.setMissing(1, pluginsdk.ResolveSubscribeMissingResponse{SubscribeID: 1, Type: "电视剧", Complete: false, LackEpisode: 2, MissingEpisodes: []int{1, 2}})
	resp, err := p.OnSubscribeCompletionCheck(context.Background(), pluginsdk.SubscribeCompletionCheckRequest{
		Subscribe:    pluginsdk.SubscribeLifecycleEventData{SubscribeID: 1, Name: sub.Name, Type: sub.Type, TMDBID: 100, MediaSource: "themoviedb", MediaID: "100", Season: intPtr(1), TotalEpisode: intPtr(2), StartEpisode: intPtr(1), State: "R"},
		TotalEpisode: 2, StartEpisode: 1,
		MediaInfo: &pluginsdk.SubscribeCompletionMediaSummary{TMDBID: 100, MediaType: "电视剧", Season: intPtr(1), SeriesStatus: "Returning Series"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Cancel || resp.NextState != "P" {
		t.Fatalf("小范围低置信应否决并待定: %+v", resp)
	}
	if _, ok := p.pendingSources(1)["guard_veto"]; !ok {
		t.Fatalf("应登记 guard_veto 待定来源: %+v", p.pendingSources(1))
	}
	p.readState(func(st *State) {
		if st.Blocks["1"] == nil {
			t.Fatal("应记录完成前观察")
		}
	})
}

func TestPendingJudgeSmallEpisodeCount(t *testing.T) {
	cfg := testConfig()
	cfg.PendingEnhanced = true
	cfg.AutoTVPendingEps = 1
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	sub.TotalEpisode = 1
	fh.subs[1] = *sub.subscriptionItem()
	fh.setMeta("tv:100", pluginsdk.TMDBMetadataResponse{MediaType: "tv", TMDBID: 100, Status: "Returning Series", Seasons: []map[string]any{{"season_number": float64(1), "episode_count": float64(1), "air_date": "2027-01-01"}}})
	fh.setEpisodes("tv:100", []pluginsdk.TMDBEpisodeItem{{SeasonNumber: 1, EpisodeNumber: 1, AirDate: "2027-01-01"}})
	fh.setMissing(1, pluginsdk.ResolveSubscribeMissingResponse{SubscribeID: 1, Type: "电视剧", Complete: false, LackEpisode: 1, MissingEpisodes: []int{1}})
	meta, _ := p.tmdbMetadata(context.Background(), "tv", 100)
	eps, _ := p.tmdbEpisodes(context.Background(), 100, 1, "")
	ev, _ := p.evaluateEvidence(context.Background(), sub, "Returning Series", true, false)
	if !p.enterPendingFromJudge(context.Background(), sub, ev, eps, meta) {
		t.Fatalf("应进入剧集待定: sources=%+v", p.pendingSources(1))
	}
	if _, ok := p.pendingSources(1)["pending_judge"]; !ok {
		t.Fatalf("缺少 pending_judge 来源: %+v", p.pendingSources(1))
	}
	p.muStateHas(t, 1, "P")
}

func (p *Plugin) muStateHas(t *testing.T, id int64, want string) {
	t.Helper()
	p.readState(func(st *State) {
		task := st.Subscribes[strconvFormatInt(id)]
		if task == nil || task.State != want {
			t.Fatalf("订阅 %d 状态=%v，期望 %s", id, task, want)
		}
	})
}

func TestPausePreAirMovie(t *testing.T) {
	cfg := testConfig()
	cfg.MovieAirPauseDays = 7
	p, fh := newTestPlugin(t, cfg)
	sub := &Sub{ID: 2, Name: "测试电影", Type: "电影", TMDBID: 200, MediaSource: "themoviedb", MediaID: "200", State: "R"}
	fh.setMeta("movie:200", pluginsdk.TMDBMetadataResponse{MediaType: "movie", TMDBID: 200, ReleaseDate: "2027-12-01"})
	meta, _ := p.tmdbMetadata(context.Background(), "movie", 200)
	rec := p.checkPreAir(context.Background(), sub, meta, nil)
	if rec == nil || rec.Reason != "pre_air" {
		t.Fatalf("电影应因上映前暂停: %+v", rec)
	}
}

func TestSiteEvidenceClassification(t *testing.T) {
	sub := testTVSub()
	sub.TotalEpisode = 10
	now := time.Now()
	items := []pluginsdk.SubscribeCandidateEvidenceItem{{Title: "测试剧 S01 全12集", TotalEpisode: 12, IsSeasonPack: true, BeginSeason: intPtr(1), EndSeason: intPtr(1), IsCompletedHint: true, MatchSource: "rss"}}
	ev := classifySiteEvidence(sub, items, now)
	if ev.Kind != "site_total_ahead" || ev.SiteCandidateTotal != 12 {
		t.Fatalf("站点证据分类异常: %+v", ev)
	}
	items = []pluginsdk.SubscribeCandidateEvidenceItem{{Title: "测试剧 S01 全集", TotalEpisode: 10, IsSeasonPack: true, BeginSeason: intPtr(1), EndSeason: intPtr(1), IsCompletedHint: true, MatchSource: "rss"}}
	ev = classifySiteEvidence(sub, items, now)
	if ev.Kind != "site_complete_total" {
		t.Fatalf("站点完成证据分类异常: %+v", ev)
	}
}

func TestRecognitionRangeDisjointBlocks(t *testing.T) {
	cfg := testConfig()
	cfg.RecognitionMode = "balanced"
	p, _ := newTestPlugin(t, cfg)
	sub := testTVSub()
	sub.TotalEpisode = 10
	sub.MediaCategory = "国产剧"
	cand := pluginsdk.ResourceSelectionCandidate{CandidateID: "c1", Title: "测试剧 S01E11-E12 1080p", Episodes: []int{11, 12}}
	budget := 0
	dec := p.evaluateRecognition(context.Background(), sub, cand, cfg, &budget)
	if dec.FinalAction != "block" || dec.Code != "target_range_not_covered" {
		t.Fatalf("完全不覆盖目标范围的候选应拦截: %+v", dec)
	}
}

func TestUISchemaCoversAllConfigKeys(t *testing.T) {
	p, _ := newTestPlugin(t, testConfig())
	schema, err := p.UISchema(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, tab := range schema.Tabs {
		for _, sec := range tab.Sections {
			for _, f := range sec.Fields {
				keys[f.Key] = true
			}
		}
	}
	for k := range configToMap(DefaultConfig()) {
		if !keys[k] {
			t.Fatalf("配置页缺少字段 %q，提交时会丢失该配置", k)
		}
	}
}

func TestStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := newState()
	st.Subscribes["1"] = &SubscribeTask{State: "P", PendingSources: map[string]PendingSource{"guard_veto": {Reason: "观察", Since: 1}}}
	st.Torrents["h"] = &TorrentTask{Hash: "h", SubscribeID: 1, Episodes: []int{1, 2}}
	st.Snapshots = append(st.Snapshots, &CompletionSnapshot{MediaSource: "themoviedb", MediaID: "100", Season: 1, TotalAtCompletion: 8, CompletedAt: 100})
	if err := st.save(dir); err != nil {
		t.Fatal(err)
	}
	got, err := loadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Subscribes["1"] == nil || got.Subscribes["1"].PendingSources["guard_veto"].Reason != "观察" || len(got.Torrents) != 1 || len(got.Snapshots) != 1 {
		t.Fatalf("状态往返失败: %+v", got)
	}
}

func TestPauseAndResumeState(t *testing.T) {
	cfg := testConfig()
	cfg.PauseEnhanced = true
	cfg.Notify = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	if !p.pauseSub(context.Background(), sub, PauseRecord{Reason: "pre_air", Detail: "开播日期未到"}, false) {
		t.Fatal("暂停应成功")
	}
	if sub.State != "S" {
		t.Fatalf("暂停后状态应为 S，实际 %s", sub.State)
	}
	if rec := p.getPauseRecord(sub); rec == nil || rec.Reason != "pre_air" {
		t.Fatalf("暂停记录异常: %+v", rec)
	}
	if !p.resumeTimed(context.Background(), sub, false) {
		t.Fatal("恢复应成功")
	}
	if sub.State != "R" {
		t.Fatalf("恢复后状态应为 R，实际 %s", sub.State)
	}
	if p.getPauseRecord(sub) != nil {
		t.Fatal("恢复后应清理暂停记录")
	}
}

func TestSiteEpisodesRefreshOverride(t *testing.T) {
	cfg := testConfig()
	cfg.SiteTotalProbe = true
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	p.updateState(func(st *State) {
		st.SiteEvidence["1"] = &SiteEvidenceRow{IdentityKey: sub.identityKey(), Snapshot: &SiteEvidence{Kind: "site_total_ahead", SiteCandidateTotal: 12, SiteTotal: 12, Reason: "站点候选最大集数 12 大于当前目标 8", ExpiresAt: nowFloat() + 3600, ScannedAt: nowFloat()}}
	})
	resp, err := p.OnSubscribeEpisodesRefresh(context.Background(), pluginsdk.SubscribeEpisodesRefreshRequest{
		Subscribe:    pluginsdk.SubscribeLifecycleEventData{SubscribeID: 1, Name: sub.Name, Type: sub.Type, TMDBID: 100, MediaSource: "themoviedb", MediaID: "100", Season: intPtr(1), TotalEpisode: intPtr(8), State: "R"},
		TotalEpisode: 8, ResolvedTotalEpisode: 8, SeriesStatus: "Returning Series",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Override || resp.TotalEpisode == nil || *resp.TotalEpisode != 12 {
		t.Fatalf("站点证据应向上扩展集数: %+v", resp)
	}
	p.readState(func(st *State) {
		row := st.SiteEvidence["1"]
		if row == nil || row.AppliedTotal != 12 {
			t.Fatalf("应记录扩集租约: %+v", row)
		}
	})
}

func TestCompletionVerifyRebuildsSubscribe(t *testing.T) {
	cfg := testConfig()
	cfg.Notify = false
	p, fh := newTestPlugin(t, cfg)
	p.updateState(func(st *State) {
		st.Snapshots = append(st.Snapshots, &CompletionSnapshot{MediaSource: "themoviedb", MediaID: "300", Season: 1, TotalAtCompletion: 8, CompletedAt: nowFloat(), SubscribeConfig: map[string]any{"name": "纠错剧", "year": "2026", "best_version": 0, "best_version_full": 0}})
	})
	eps := make([]pluginsdk.TMDBEpisodeItem, 10)
	for i := range eps {
		eps[i] = pluginsdk.TMDBEpisodeItem{SeasonNumber: 1, EpisodeNumber: i + 1, AirDate: "2026-12-01"}
	}
	fh.setEpisodes("tv:300", eps)
	p.runCompletionVerify(context.Background())
	fh.mu.Lock()
	defer fh.mu.Unlock()
	if len(fh.subs) != 1 {
		t.Fatalf("应重建 1 个订阅，实际 %d", len(fh.subs))
	}
	for _, s := range fh.subs {
		if s.StartEpisode == nil || *s.StartEpisode != 9 || s.TotalEpisode == nil || *s.TotalEpisode != 10 {
			t.Fatalf("重建订阅范围应为 9-10，实际 start=%v total=%v", s.StartEpisode, s.TotalEpisode)
		}
	}
	p.readState(func(st *State) {
		if len(st.Snapshots) != 0 {
			t.Fatalf("重建成功后应移除快照，实际 %d", len(st.Snapshots))
		}
	})
}

func TestDeletedResourceFingerprintAndCleanup(t *testing.T) {
	cfg := testConfig()
	p, _ := newTestPlugin(t, cfg)
	now := nowFloat()
	p.saveDeletedResource(&TorrentTask{Hash: "ABC123", SubscribeID: 7, Title: "Bad.Torrent", SiteName: "站点A"}, "timeout")
	if !p.isDeletedHash("abc123") {
		t.Fatal("应按 hash 命中删除指纹")
	}
	if !p.isDeletedCandidate("", "Bad.Torrent", "站点A") {
		t.Fatal("应按标题+站点命中删除指纹")
	}
	if p.cleanupExpiredDeletes(now+25*3600) != 1 {
		t.Fatal("超过 24 小时应清理删除指纹")
	}
	if p.isDeletedHash("abc123") {
		t.Fatal("清理后不应再命中")
	}
}

func TestResourceSelectionRejectsDeletedFingerprint(t *testing.T) {
	cfg := testConfig()
	cfg.RecognitionMode = "balanced"
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	p.saveDeletedResource(&TorrentTask{Hash: "badhash", Title: "Bad", SiteName: "Site"}, "timeout")
	req := pluginsdk.ResourceSelectionRequest{
		Subscribe: &pluginsdk.SubscribeLifecycleEventData{SubscribeID: 1, Name: sub.Name, Type: sub.Type, TMDBID: 100, MediaSource: "themoviedb", MediaID: "100", Season: intPtr(1), StartEpisode: intPtr(1), TotalEpisode: intPtr(8), State: "R"},
		Candidates: []pluginsdk.ResourceSelectionCandidate{
			{CandidateID: "c1", Title: "测试剧 S01E01 2026 1080p", InfoHash: "badhash", Episodes: []int{1}},
			{CandidateID: "c2", Title: "测试剧 S01E02 2026 1080p", InfoHash: "goodhash", Episodes: []int{2}},
		},
	}
	resp, err := p.OnResourceSelection(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.RejectIDs) != 1 || resp.RejectIDs["c1"] == "" {
		t.Fatalf("应仅拒绝命中删除指纹的候选: %+v", resp)
	}
}

func TestResourceSelectionRecoversAllSoftBlock(t *testing.T) {
	cfg := testConfig()
	cfg.RecognitionMode = "balanced"
	cfg.SkipDeletion = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	eps := make([]int, 40)
	for i := range eps {
		eps[i] = i + 1
	}
	mk := func(id string) pluginsdk.ResourceSelectionCandidate {
		return pluginsdk.ResourceSelectionCandidate{CandidateID: id, Title: "测试剧 S01 2026 全集", Episodes: eps, IsSeasonPack: true, BeginSeason: intPtr(1), EndSeason: intPtr(1)}
	}
	req := pluginsdk.ResourceSelectionRequest{
		Subscribe:  &pluginsdk.SubscribeLifecycleEventData{SubscribeID: 1, Name: sub.Name, Type: sub.Type, TMDBID: 100, MediaSource: "themoviedb", MediaID: "100", Season: intPtr(1), StartEpisode: intPtr(1), TotalEpisode: intPtr(8), State: "R"},
		Candidates: []pluginsdk.ResourceSelectionCandidate{mk("c1"), mk("c2")},
	}
	resp, err := p.OnResourceSelection(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.RejectIDs) != 0 {
		t.Fatalf("整轮被软拦截时应恢复观察，实际: %+v", resp.RejectIDs)
	}
}

func TestCompletionGuardSiteAheadHardVeto(t *testing.T) {
	cfg := testConfig()
	cfg.SiteTotalProbe = true
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	p.updateState(func(st *State) {
		st.SiteEvidence["1"] = &SiteEvidenceRow{IdentityKey: sub.identityKey(), Snapshot: &SiteEvidence{Kind: "site_total_ahead", SiteCandidateTotal: 12, SiteTotal: 12, Reason: "站点候选最大集数 12 大于当前目标 8", ExpiresAt: nowFloat() + 3600}}
	})
	fh.setMeta("tv:100", pluginsdk.TMDBMetadataResponse{MediaType: "tv", TMDBID: 100, Status: "Returning Series"})
	eps := make([]pluginsdk.TMDBEpisodeItem, 8)
	for i := range eps {
		eps[i] = pluginsdk.TMDBEpisodeItem{SeasonNumber: 1, EpisodeNumber: i + 1, AirDate: "2027-01-01"}
	}
	fh.setEpisodes("tv:100", eps)
	fh.setMissing(1, pluginsdk.ResolveSubscribeMissingResponse{SubscribeID: 1, Type: "电视剧", Complete: true})
	resp, err := p.OnSubscribeCompletionCheck(context.Background(), pluginsdk.SubscribeCompletionCheckRequest{
		Subscribe:    pluginsdk.SubscribeLifecycleEventData{SubscribeID: 1, Name: sub.Name, Type: sub.Type, TMDBID: 100, MediaSource: "themoviedb", MediaID: "100", Season: intPtr(1), TotalEpisode: intPtr(8), StartEpisode: intPtr(1), State: "R"},
		TotalEpisode: 8, StartEpisode: 1,
		MediaInfo: &pluginsdk.SubscribeCompletionMediaSummary{TMDBID: 100, MediaType: "电视剧", Season: intPtr(1), SeriesStatus: "Returning Series"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Cancel || resp.NextState != "P" {
		t.Fatalf("站点集数高于当前目标应硬否决: %+v", resp)
	}
}

func TestManifestValid(t *testing.T) {
	m, err := pluginsdk.LoadManifestFile("manifest.yaml")
	if err != nil {
		t.Fatalf("manifest 校验失败: %v", err)
	}
	if m.ID != pluginID || m.Version != pluginVersion {
		t.Fatalf("manifest 与代码常量不一致: id=%s version=%s", m.ID, m.Version)
	}
	if m.UI.Mode != pluginsdk.RenderModeHybrid {
		t.Fatalf("UI 应为 hybrid（ESM 工作台 + 声明式回退），实际 %s", m.UI.Mode)
	}
	if m.UI.ESMEntry != "ui/dist/index.mjs" || m.UI.MountProtocol != pluginsdk.MountProtocolLegacyReact {
		t.Fatalf("ESM UI 声明不完整: entry=%q protocol=%q", m.UI.ESMEntry, m.UI.MountProtocol)
	}
	if !strings.HasSuffix(strings.ToLower(m.Icon), ".png") {
		t.Fatalf("插件图标应为纯光栅 PNG（避免 ui:esm 资产门禁），实际 %s", m.Icon)
	}
}

func TestExpiredHashlessDownloadPendingClearsSource(t *testing.T) {
	cfg := testConfig()
	cfg.PendingDownload = true
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	sub.State = "P"
	fh.subs[1] = *sub.subscriptionItem()
	p.updateState(func(st *State) {
		st.Subscribes["1"] = &SubscribeTask{State: "P", PendingSources: map[string]PendingSource{"download_pending": {Reason: "等待下载器确认", Since: nowFloat() - 700}}, DownloadPending: map[string]DownloadPendingItem{"pending:x": {Title: "x", StartedAt: nowFloat() - 700}}}
	})
	if p.hasActiveDownloads(1) {
		t.Fatal("超过宽限期的无 hash 下载待定应视为失效")
	}
	if _, ok := p.pendingSources(1)["download_pending"]; ok {
		t.Fatalf("过期后应清除 download_pending 来源: %+v", p.pendingSources(1))
	}
	fh.mu.Lock()
	if fh.subs[1].State != "R" {
		t.Fatalf("应通过宿主恢复订阅为 R，实际 %s", fh.subs[1].State)
	}
	fh.mu.Unlock()
}

func TestDownloadMonitorTimeoutDeletesAndClearsPending(t *testing.T) {
	cfg := testConfig()
	cfg.DownloadMonitor = true
	cfg.PendingDownload = true
	cfg.Notify = false
	cfg.AutoSearchOnDelete = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	sub.State = "P"
	fh.subs[1] = *sub.subscriptionItem()
	now := nowFloat()
	p.updateState(func(st *State) {
		st.Torrents["h1"] = &TorrentTask{Hash: "h1", SubscribeID: 1, Episodes: []int{1}, Downloader: "QB", BaselineAt: now - 3*3600, LastTimeoutCheck: now - 3*3600, Time: now - 3*3600}
		st.Subscribes["1"] = &SubscribeTask{State: "P", PendingSources: map[string]PendingSource{"download_pending": {Reason: "等待下载"}}, DownloadPending: map[string]DownloadPendingItem{"h1": {Hash: "h1", StartedAt: now - 3*3600}}}
	})
	fh.downloaders = []pluginsdk.DownloaderSnapshot{{Name: "QB", Torrents: []map[string]any{{"hash": "h1", "progress": 0.01, "completed": false, "queue_waiting": false, "tags": "", "tracker_msg": ""}}}}
	p.runDownloadCheck(context.Background())
	fh.mu.Lock()
	deleted := append([]pluginsdk.DeleteTorrentRequest(nil), fh.deleted...)
	subState := fh.subs[1].State
	fh.mu.Unlock()
	if len(deleted) != 1 || deleted[0].Hash != "h1" || !deleted[0].DeleteFiles {
		t.Fatalf("超时任务应删除下载器种子并删文件: %+v", deleted)
	}
	if subState != "R" {
		t.Fatalf("删种后应恢复订阅 R，实际 %s", subState)
	}
	p.readState(func(st *State) {
		if _, ok := st.Torrents["h1"]; ok {
			t.Fatal("超时任务应从 torrents 表移除")
		}
		if st.Deletes["h1"] == nil {
			t.Fatal("应记录近期删除指纹")
		}
		if _, ok := st.Subscribes["1"].PendingSources["download_pending"]; ok {
			t.Fatal("删种后应清除 download_pending 来源")
		}
	})
}

func TestDownloadMonitorTrackerKeywordDeletes(t *testing.T) {
	cfg := testConfig()
	cfg.DownloadMonitor = true
	cfg.TrackerListen = true
	cfg.Notify = false
	cfg.AutoSearchOnDelete = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	now := nowFloat()
	p.updateState(func(st *State) {
		st.Torrents["h2"] = &TorrentTask{Hash: "h2", SubscribeID: 1, Downloader: "QB", BaselineAt: now, LastTimeoutCheck: now, Time: now}
	})
	fh.downloaders = []pluginsdk.DownloaderSnapshot{{Name: "QB", Torrents: []map[string]any{{"hash": "h2", "progress": 0.2, "completed": false, "queue_waiting": false, "tags": "", "tracker_msg": "torrent banned by tracker"}}}}
	p.runDownloadCheck(context.Background())
	fh.mu.Lock()
	deleted := append([]pluginsdk.DeleteTorrentRequest(nil), fh.deleted...)
	fh.mu.Unlock()
	if len(deleted) != 1 || deleted[0].Hash != "h2" {
		t.Fatalf("Tracker 关键字命中应删种: %+v", deleted)
	}
	p.readState(func(st *State) {
		if st.Torrents["h2"] != nil || st.Deletes["h2"] == nil {
			t.Fatalf("Tracker 删种后状态异常: torrent=%v delete=%v", st.Torrents["h2"], st.Deletes["h2"])
		}
	})
}

func TestDownloadMonitorManualDeleteNeedsTwoMisses(t *testing.T) {
	cfg := testConfig()
	cfg.DownloadMonitor = true
	cfg.ManualDeleteListen = true
	cfg.Notify = false
	cfg.AutoSearchOnDelete = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	now := nowFloat()
	p.updateState(func(st *State) {
		st.Torrents["h3"] = &TorrentTask{Hash: "h3", SubscribeID: 1, Downloader: "QB", BaselineAt: now, LastTimeoutCheck: now, Time: now}
	})
	fh.downloaders = []pluginsdk.DownloaderSnapshot{{Name: "QB", Torrents: []map[string]any{}}}
	p.runDownloadCheck(context.Background())
	if fh.deleted != nil {
		t.Fatal("首次 miss 不应触发处理")
	}
	p.readState(func(st *State) {
		if st.Torrents["h3"] == nil || st.Torrents["h3"].MissingCount != 1 {
			t.Fatalf("首次 miss 后应有缺失计数 1: %+v", st.Torrents["h3"])
		}
	})
	p.runDownloadCheck(context.Background())
	fh.mu.Lock()
	deleted := append([]pluginsdk.DeleteTorrentRequest(nil), fh.deleted...)
	fh.mu.Unlock()
	if len(deleted) != 0 {
		t.Fatalf("手动删除不应再调用下载器删种: %+v", deleted)
	}
	p.readState(func(st *State) {
		if st.Torrents["h3"] != nil || st.Deletes["h3"] == nil {
			t.Fatalf("连续两次缺失应按手动删除处理: torrent=%v delete=%v", st.Torrents["h3"], st.Deletes["h3"])
		}
	})
}

func TestDownloadAddedAndTransferCompleteClearsPending(t *testing.T) {
	cfg := testConfig()
	cfg.PendingDownload = true
	cfg.Notify = false
	cfg.AutoSearchOnDelete = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	p.recordDownloadAdded(context.Background(), sub, pluginsdk.DownloadAddedEventData{SubscribeID: 1, DownloadHash: "abc", Downloader: "QB", DownloadEpisodes: "E01", TorrentTitle: "测试剧 S01E01", SiteName: "site"})
	p.readState(func(st *State) {
		if st.Torrents["abc"] == nil {
			t.Fatal("DownloadAdded 应登记 torrent")
		}
		task := st.Subscribes["1"]
		if task == nil || task.DownloadPending["abc"].Hash != "abc" {
			t.Fatalf("DownloadAdded 应确认下载待定: %+v", task)
		}
		if _, ok := task.PendingSources["download_pending"]; !ok {
			t.Fatal("应登记 download_pending 来源")
		}
	})
	fh.mu.Lock()
	if fh.subs[1].State != "P" {
		t.Fatalf("下载待定应把订阅写为 P，实际 %s", fh.subs[1].State)
	}
	fh.mu.Unlock()
	if err := p.OnEvent(context.Background(), pluginsdk.PluginEvent{Type: pluginsdk.EventTransferComplete, Payload: map[string]any{"download_hash": "abc", "subscribe_id": float64(1), "success": true}}); err != nil {
		t.Fatal(err)
	}
	p.readState(func(st *State) {
		if st.Torrents["abc"] != nil {
			t.Fatal("TransferComplete 应清理 torrent")
		}
		task := st.Subscribes["1"]
		if task != nil {
			if _, ok := task.DownloadPending["abc"]; ok {
				t.Fatal("TransferComplete 应清理下载待定")
			}
			if _, ok := task.PendingSources["download_pending"]; ok {
				t.Fatal("TransferComplete 应清理 download_pending 来源")
			}
		}
	})
	fh.mu.Lock()
	if fh.subs[1].State != "R" {
		t.Fatalf("TransferComplete 后订阅应恢复 R，实际 %s", fh.subs[1].State)
	}
	fh.mu.Unlock()
}

func TestSubscribeToggleCommand(t *testing.T) {
	cfg := testConfig()
	cfg.Notify = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	ev := pluginsdk.PluginEvent{Type: pluginsdk.EventPluginAction, Payload: map[string]any{"command": "/subscribe_toggle", "args": "1", "channel": "feishu", "chat_id": "c1", "user_id": "u1"}}
	if err := p.OnEvent(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	fh.mu.Lock()
	state1 := fh.subs[1].State
	fh.mu.Unlock()
	if state1 != "S" {
		t.Fatalf("R 状态应切换为 S，实际 %s", state1)
	}
	if err := p.OnEvent(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	fh.mu.Lock()
	state2 := fh.subs[1].State
	notes := len(fh.notifications)
	fh.mu.Unlock()
	if state2 != "R" {
		t.Fatalf("S 状态应切换回 R，实际 %s", state2)
	}
	if notes < 2 {
		t.Fatalf("命令应发送回复通知，实际 %d 条", notes)
	}
}

func TestCleanupBeforeDownloadAndTransferIntercept(t *testing.T) {
	cfg := testConfig()
	cfg.CleanupHistoryType = "tv"
	cfg.CleanupScenes = []string{"normal"}
	cfg.Notify = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	fh.history = []pluginsdk.TransferHistoryEntry{
		{ID: 101, MediaSource: "themoviedb", MediaID: "100", Type: "电视剧", Season: "1", Episode: "E01", DestPath: "/media/old1.mkv", DestStorage: "local", Status: true},
		{ID: 102, MediaSource: "themoviedb", MediaID: "100", Type: "电视剧", Season: "1", Episode: "E02", DestPath: "/media/old2.mkv", DestStorage: "local", Status: true},
		{ID: 103, MediaSource: "themoviedb", MediaID: "999", Type: "电视剧", Season: "1", Episode: "E01", DestPath: "/media/other.mkv", DestStorage: "local", Status: true},
	}
	p.cleanupBeforeDownload(context.Background(), sub, []int{1}, "测试")
	fh.mu.Lock()
	deletedIDs := append([]int64(nil), fh.deletedHistory...)
	fh.mu.Unlock()
	if len(deletedIDs) != 1 || deletedIDs[0] != 101 {
		t.Fatalf("订阅清理应只删除目标集的旧整理记录，实际 %v", deletedIDs)
	}
	if _, err := p.OnTransferIntercept(context.Background(), pluginsdk.TransferInterceptRequest{TMDBID: 100, MediaType: "电视剧", Title: sub.Name, Season: intPtr(1), Episodes: []int{1}}); err != nil {
		t.Fatal(err)
	}
	fh.mu.Lock()
	deletedStorage := append([]pluginsdk.DeleteStorageFileRequest(nil), fh.deletedStorage...)
	fh.mu.Unlock()
	if len(deletedStorage) != 1 || deletedStorage[0].Path != "/media/old1.mkv" {
		t.Fatalf("整理拦截应删除旧目标文件，实际 %+v", deletedStorage)
	}
}

func TestBestVersionBackfill(t *testing.T) {
	cfg := testConfig()
	cfg.BestVersionBackfill = true
	cfg.Notify = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	sub.BestVersion = true
	sub.BestVersionFull = false
	fh.subs[1] = *sub.subscriptionItem()
	fh.setMissing(1, pluginsdk.ResolveSubscribeMissingResponse{SubscribeID: 1, Type: "电视剧", LibraryEpisodes: []int{1, 2}, ExistingEpisodes: []int{3}})
	p.backfillBestVersion(context.Background(), sub, "test")
	fh.mu.Lock()
	backfills := append([]pluginsdk.BackfillSubscribeEpisodesRequest(nil), fh.backfills...)
	fh.mu.Unlock()
	if len(backfills) != 1 || len(backfills[0].Episodes) != 3 || !backfills[0].MarkBestSatisfied {
		t.Fatalf("分集洗版应回填库内已有集: %+v", backfills)
	}
}

func TestSubscribeCompleteSnapshotAndBestVersion(t *testing.T) {
	cfg := testConfig()
	cfg.BestVersionType = "tv"
	cfg.Notify = false
	p, fh := newTestPlugin(t, cfg)
	dto := pluginsdk.SubscribeLifecycleEventData{SubscribeID: 50, Name: "完结剧", Year: "2026", Type: "电视剧", TMDBID: 500, MediaSource: "themoviedb", MediaID: "500", Season: intPtr(1), TotalEpisode: intPtr(12), StartEpisode: intPtr(1), State: "R", Username: "tester"}
	p.handleSubscribeComplete(context.Background(), dto)
	p.readState(func(st *State) {
		if len(st.Snapshots) != 1 || st.Snapshots[0].TotalAtCompletion != 12 {
			t.Fatalf("完成事件应保存完成快照: %+v", st.Snapshots)
		}
	})
	fh.mu.Lock()
	reqs := append([]pluginsdk.AddSubscribeRequest(nil), fh.createdReqs...)
	fh.mu.Unlock()
	if len(reqs) != 1 {
		t.Fatalf("应自动创建 1 个洗版订阅，实际 %d", len(reqs))
	}
	if reqs[0].BestVersion == 0 || !reqs[0].BestVersionFull || reqs[0].MediaID != "500" {
		t.Fatalf("自动洗版订阅参数异常: %+v", reqs[0])
	}
}

func TestResourceDownloadPendingAndSubmitDeletedHash(t *testing.T) {
	cfg := testConfig()
	cfg.PendingDownload = true
	cfg.SkipDeletion = true
	cfg.Notify = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	p.saveDeletedResource(&TorrentTask{Hash: "bad", Title: "bad torrent"}, "timeout")
	resp, err := p.OnResourceDownload(context.Background(), pluginsdk.ResourceDownloadRequest{SubscribeID: 1, Downloader: "QB", Episodes: []int{1}, Title: "测试剧 S01E01", Description: "desc"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Cancel {
		t.Fatal("资源下载 Hook 不应拦截正常资源")
	}
	p.readState(func(st *State) {
		task := st.Subscribes["1"]
		if task == nil || len(task.DownloadPending) != 1 {
			t.Fatalf("应写入无 hash 下载待定: %+v", task)
		}
		if _, ok := task.PendingSources["download_pending"]; !ok {
			t.Fatal("应登记 download_pending 来源")
		}
	})
	submit, err := p.OnResourceSubmit(context.Background(), pluginsdk.ResourceSubmitRequest{SubscribeID: 1, InfoHash: "bad", Title: "测试剧 S01E01", Description: "desc"})
	if err != nil {
		t.Fatal(err)
	}
	if !submit.Cancel {
		t.Fatal("提交命中删除指纹的种子应被取消")
	}
	p.readState(func(st *State) {
		task := st.Subscribes["1"]
		if task != nil && len(task.DownloadPending) > 0 {
			t.Fatalf("取消提交后应清掉无 hash 待定: %+v", task.DownloadPending)
		}
	})
}

func TestResetTaskDataRestoresOwnedPending(t *testing.T) {
	cfg := testConfig()
	cfg.Notify = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	sub.State = "P"
	fh.subs[1] = *sub.subscriptionItem()
	p.updateState(func(st *State) {
		st.Subscribes["1"] = &SubscribeTask{State: "P", PendingSources: map[string]PendingSource{"pending_judge": {Reason: "test"}}}
		st.Snapshots = append(st.Snapshots, &CompletionSnapshot{MediaSource: "themoviedb", MediaID: "100", Season: 1, TotalAtCompletion: 8})
		st.SiteEvidence["1"] = &SiteEvidenceRow{IdentityKey: sub.identityKey()}
	})
	p.resetTaskData(context.Background())
	fh.mu.Lock()
	state := fh.subs[1].State
	fh.mu.Unlock()
	if state != "R" {
		t.Fatalf("重置前应恢复插件持有的 P 状态为 R，实际 %s", state)
	}
	p.readState(func(st *State) {
		if len(st.Subscribes) != 0 || len(st.Snapshots) != 0 || len(st.SiteEvidence) != 0 {
			t.Fatalf("重置后任务数据应清空: subs=%d snapshots=%d site=%d", len(st.Subscribes), len(st.Snapshots), len(st.SiteEvidence))
		}
	})
}

func TestRunAllChecksDoesNotPanic(t *testing.T) {
	cfg := testConfig()
	cfg.Notify = false
	cfg.VerifyEnabled = true
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	p.runAllChecks(context.Background())
	// 只要能在缺失 TMDB/站点证据的环境下完整跑完且不 panic 即可。
	p.readState(func(st *State) {
		if len(st.SiteEvidence) == 0 {
			t.Fatal("全量巡检应执行站点证据扫描")
		}
	})
}

func TestSchemaActionReturnsUITabs(t *testing.T) {
	p, _ := newTestPlugin(t, testConfig())
	resp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{Action: "/schema"})
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("/schema 动作应返回 200: %+v", resp)
	}
	var envelope struct {
		Success bool `json:"success"`
		Data    struct {
			Tabs []struct {
				ID       string `json:"id"`
				Sections []struct {
					Fields []struct {
						Key string `json:"key"`
					} `json:"fields"`
				} `json:"sections"`
			} `json:"tabs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &envelope); err != nil {
		t.Fatalf("解析 /schema 响应失败: %v", err)
	}
	if !envelope.Success || len(envelope.Data.Tabs) != 6 {
		t.Fatalf("/schema 应返回 6 个配置分组，实际 success=%v tabs=%d", envelope.Success, len(envelope.Data.Tabs))
	}
	fields := 0
	for _, tab := range envelope.Data.Tabs {
		for _, section := range tab.Sections {
			fields += len(section.Fields)
		}
	}
	if fields != len(configToMap(DefaultConfig())) {
		t.Fatalf("/schema 字段数应覆盖全部配置，实际 %d", fields)
	}
}

func TestCompletionVerifyPreservesDifferentEpisodeGroupAndRebuildsTarget(t *testing.T) {
	cfg := testConfig()
	cfg.Notify = false
	p, fh := newTestPlugin(t, cfg)
	// 现存全集洗版订阅属于剧集组 B，不得被剧集组 A 的快照误删。
	fh.subs[200] = pluginsdk.SubscribeItem{
		ID: 200, Name: "纠错剧", Year: "2026", Type: "电视剧",
		TMDBID: 301, MediaSource: "themoviedb", MediaID: "301",
		Season: intPtr(1), EpisodeGroup: "group-B",
		BestVersion: true, BestVersionFull: true, State: "R",
		StartEpisode: intPtr(1), TotalEpisode: intPtr(8),
	}
	p.updateState(func(st *State) {
		st.Snapshots = append(st.Snapshots, &CompletionSnapshot{
			MediaSource: "themoviedb", MediaID: "301", Season: 1, EpisodeGroupID: "group-A",
			TotalAtCompletion: 8, CompletedAt: nowFloat(),
			SubscribeConfig: map[string]any{"name": "纠错剧", "year": "2026", "best_version": 0, "best_version_full": 0},
		})
	})
	eps := make([]pluginsdk.TMDBEpisodeItem, 10)
	for i := range eps {
		eps[i] = pluginsdk.TMDBEpisodeItem{SeasonNumber: 1, EpisodeNumber: i + 1, AirDate: "2026-12-01"}
	}
	fh.setEpisodes("tv:301", eps)

	p.runCompletionVerify(context.Background())

	fh.mu.Lock()
	defer fh.mu.Unlock()
	if _, ok := fh.subs[200]; !ok {
		t.Fatal("不同剧集组的全集洗版订阅不应被误删")
	}
	if len(fh.createdReqs) != 1 {
		t.Fatalf("应按快照为剧集组 A 新建 1 个订阅，实际 %d", len(fh.createdReqs))
	}
	req := fh.createdReqs[0]
	if req.EpisodeGroup != "group-A" || req.StartEpisode == nil || *req.StartEpisode != 9 || req.TotalEpisode == nil || *req.TotalEpisode != 10 {
		t.Fatalf("新建订阅剧集组或集数范围异常: %+v", req)
	}
	p.readState(func(st *State) {
		if len(st.Snapshots) != 0 {
			t.Fatalf("重建成功后应移除快照，实际残留 %d", len(st.Snapshots))
		}
	})
}

func TestHistorySeasonMatchesStrict(t *testing.T) {
	cases := []struct {
		raw    string
		season int
		want   bool
	}{
		{"1", 1, true},
		{"01", 1, true},
		{"S1", 1, true},
		{"S01", 1, true},
		{"s01", 1, true},
		{"Season 1", 1, true},
		{"Season 01", 1, true},
		{"第1季", 1, true},
		{"第 01 季", 1, true},
		{"Season 10", 1, false},
		{"S11", 1, false},
		{"10", 1, false},
		{"第10季", 1, false},
		{"S01-S02", 1, false},
		{"Season 1 Part 2", 1, false},
		{"abc1def", 1, false},
		{"", 1, false},
		{"Season 10", 10, true},
		{"S10", 10, true},
		{"第10季", 10, true},
		{"1", 10, false},
	}
	for _, tc := range cases {
		got := historySeasonMatches(pluginsdk.TransferHistoryEntry{Season: tc.raw}, tc.season)
		if got != tc.want {
			t.Fatalf("historySeasonMatches(%q, %d) = %v, want %v", tc.raw, tc.season, got, tc.want)
		}
	}
}

func TestTransferInterceptStrictMediaIdentityAndSeason(t *testing.T) {
	cfg := testConfig()
	cfg.CleanupHistoryType = "tv"
	cfg.CleanupScenes = []string{"normal"}
	cfg.Notify = false
	p, fh := newTestPlugin(t, cfg)
	now := nowFloat()

	p.updateState(func(st *State) {
		st.CleanupHistories["tv-valid"] = &CleanupTask{
			MediaSource: "themoviedb", MediaID: "100", TMDBID: 100, Scene: "normal",
			Title: "同名剧", Type: "电视剧", Season: "1", Episodes: []int{1},
			DestFiles: []StoragePathRef{{Storage: "local", Path: "/media/s1e01.mkv"}},
			CreatedAt: now, ExpiresAt: now + 3600,
		}
		st.CleanupHistories["no-tmdb"] = &CleanupTask{
			MediaSource: "themoviedb", MediaID: "", TMDBID: 0, Scene: "normal",
			Title: "无ID剧", Type: "电视剧", Season: "1", Episodes: []int{1},
			DestFiles: []StoragePathRef{{Storage: "local", Path: "/media/notmdb.mkv"}},
			CreatedAt: now, ExpiresAt: now + 3600,
		}
		st.CleanupHistories["expired"] = &CleanupTask{
			MediaSource: "themoviedb", MediaID: "999", TMDBID: 999, Scene: "normal",
			Title: "过期剧", Type: "电视剧", Season: "1", Episodes: []int{1},
			DestFiles: []StoragePathRef{{Storage: "local", Path: "/media/expired.mkv"}},
			CreatedAt: now - 7200, ExpiresAt: now - 60,
		}
	})

	// 1. 同名但不同 TMDBID：不得误删。
	if _, err := p.OnTransferIntercept(context.Background(), pluginsdk.TransferInterceptRequest{
		TMDBID: 200, MediaType: "电视剧", Title: "同名剧", Season: intPtr(1), Episodes: []int{1},
	}); err != nil {
		t.Fatal(err)
	}
	// 2. 缺失 TMDBID（请求侧缺或任务侧缺）：不得仅凭标题删除。
	if _, err := p.OnTransferIntercept(context.Background(), pluginsdk.TransferInterceptRequest{
		TMDBID: 0, MediaType: "电视剧", Title: "同名剧", Season: intPtr(1), Episodes: []int{1},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.OnTransferIntercept(context.Background(), pluginsdk.TransferInterceptRequest{
		TMDBID: 300, MediaType: "电视剧", Title: "无ID剧", Season: intPtr(1), Episodes: []int{1},
	}); err != nil {
		t.Fatal(err)
	}
	// 3. 剧集任务 Season="1" 但请求缺少季号：不得跳过季号直接删除。
	if _, err := p.OnTransferIntercept(context.Background(), pluginsdk.TransferInterceptRequest{
		TMDBID: 100, MediaType: "电视剧", Title: "同名剧", Season: nil, Episodes: []int{1},
	}); err != nil {
		t.Fatal(err)
	}

	fh.mu.Lock()
	deletedCount := len(fh.deletedStorage)
	fh.mu.Unlock()
	if deletedCount != 0 {
		t.Fatalf("不匹配或缺少身份/季号时不应删除任何旧目标文件，实际删除 %d 个", deletedCount)
	}

	// 验证过期任务已在磁盘落盘清理，而未消费的有效任务仍然保留。
	reloaded, err := loadState(p.pluginDataDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := reloaded.CleanupHistories["expired"]; exists {
		t.Fatal("过期 CleanupHistories 应在 updateState 中删除并落盘")
	}
	if _, exists := reloaded.CleanupHistories["tv-valid"]; !exists {
		t.Fatal("未命中的有效清理任务不应被误移除")
	}
}

func TestRecognitionMovieRulesActive(t *testing.T) {
	cfg := testConfig()
	cfg.RecognitionMode = "balanced"
	cfg.RecognitionRecheck = "off"
	cfg.RecognitionCustomConfig = `
keywords:
  block:
    - 枪版
`
	p, fh := newTestPlugin(t, cfg)
	movie := &Sub{ID: 10, Name: "星际穿越", Year: "2014", Type: "电影", TMDBID: 555, MediaSource: "themoviedb", MediaID: "555", State: "R"}
	budget := 0

	// 1. 电影订阅命中剧集信号 S01E01 → movie_series_conflict 硬拦截。
	decSeries := p.evaluateRecognition(context.Background(), movie, pluginsdk.ResourceSelectionCandidate{
		CandidateID: "m1", Title: "星际穿越 2014 S01E01 1080p",
	}, cfg, &budget)
	if decSeries.Code != "movie_series_conflict" || decSeries.FinalAction != "block" {
		t.Fatalf("电影订阅应拦截剧集资源，实际: %+v", decSeries)
	}

	// 2. 电影订阅命中普通黑名单关键字 → user_block（balanced 下 soft_block）。
	decBlock := p.evaluateRecognition(context.Background(), movie, pluginsdk.ResourceSelectionCandidate{
		CandidateID: "m2", Title: "星际穿越 2014 枪版 1080p",
	}, cfg, &budget)
	if decBlock.Code != "user_block" || decBlock.FinalAction != "soft_block" {
		t.Fatalf("电影订阅应命中 user_block，实际: %+v", decBlock)
	}

	// 3. strict 模式下电影候选缺少年份 → missing_year 硬拦截。
	strictCfg := cfg
	strictCfg.RecognitionMode = "strict"
	decYear := p.evaluateRecognition(context.Background(), movie, pluginsdk.ResourceSelectionCandidate{
		CandidateID: "m3", Title: "星际穿越 1080p BluRay",
	}, strictCfg, &budget)
	if decYear.Code != "missing_year" || decYear.FinalAction != "block" {
		t.Fatalf("strict 模式电影候选缺少年份应命中 missing_year block，实际: %+v", decYear)
	}

	// 4. 正常电影资源（含类似 Cine2014 字幕组后缀）不应误判为剧集信号。
	decClean := p.evaluateRecognition(context.Background(), movie, pluginsdk.ResourceSelectionCandidate{
		CandidateID: "m4", Title: "Interstellar.2014.2160p.UHD.BluRay.x265-Cine2014",
	}, cfg, &budget)
	if decClean.FinalAction != "allow" || decClean.Code != "allow" {
		t.Fatalf("正常电影资源不应误拦截，实际: %+v", decClean)
	}

	// 5. 电影二次识别不一致时应拦截 secondary_identity_conflict，且请求不传季号。
	recheckCfg := cfg
	recheckCfg.RecognitionRecheck = "strict"
	fh.mu.Lock()
	fh.recognizeResp = &pluginsdk.MediaRecognizeResponse{Recognized: true, TMDBID: 999}
	fh.mu.Unlock()
	recheckBudget := 2
	decRecheck := p.evaluateRecognition(context.Background(), movie, pluginsdk.ResourceSelectionCandidate{
		CandidateID: "m5", Title: "Other.Movie.2014.1080p.BluRay",
	}, recheckCfg, &recheckBudget)
	if decRecheck.Code != "secondary_identity_conflict" || decRecheck.FinalAction != "block" {
		t.Fatalf("电影二次识别不一致应命中 secondary_identity_conflict，实际: %+v", decRecheck)
	}
	fh.mu.Lock()
	reqs := append([]pluginsdk.MediaRecognizeRequest(nil), fh.recognizeReqs...)
	fh.mu.Unlock()
	if len(reqs) != 1 || reqs[0].Season != nil {
		t.Fatalf("电影二次识别应发送 1 次且不带季号，实际: %+v", reqs)
	}
}

func TestRecognizeMediaConcurrentRace(t *testing.T) {
	cfg := testConfig()
	p, fh := newTestPlugin(t, cfg)
	p.recogCache = nil
	fh.mu.Lock()
	fh.recognizeResp = &pluginsdk.MediaRecognizeResponse{Recognized: true, TMDBID: 777}
	fh.mu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			title := "Movie." + strconv.Itoa(idx%4) + ".2026"
			resp, err := p.recognizeMedia(context.Background(), title, "", "2026", "电影", nil)
			if err != nil || resp == nil || resp.TMDBID != 777 {
				t.Errorf("并发识别结果异常: resp=%+v err=%v", resp, err)
			}
		}(i)
	}
	wg.Wait()
}

func TestDownloadMonitorTimeoutNoLockDuringRPC(t *testing.T) {
	cfg := testConfig()
	cfg.DownloadMonitor = true
	cfg.Notify = false
	cfg.AutoSearchOnDelete = false
	cfg.DownloadRetryLimit = 2
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()

	now := nowFloat()
	p.updateState(func(st *State) {
		st.Torrents["h-lock"] = &TorrentTask{
			Hash: "h-lock", SubscribeID: 1, Episodes: []int{1}, Downloader: "QB",
			BaselineAt: now - 3*3600, LastTimeoutCheck: now - 3*3600, Time: now - 3*3600,
		}
		st.Subscribes["1"] = &SubscribeTask{
			TimeoutStates: map[string]TimeoutScopeState{
				"tv:1:1": {FailCount: 2, IgnoreUntil: now + 3600},
			},
		}
	})
	fh.downloaders = []pluginsdk.DownloaderSnapshot{{
		Name:     "QB",
		Torrents: []map[string]any{{"hash": "h-lock", "progress": 0.01, "completed": false, "queue_waiting": false}},
	}}

	// 在宿主处理 GetSubscribe RPC 时尝试获取 stateMu；若持锁发 RPC 将直接超时失败。
	lockCheckErr := make(chan string, 1)
	fh.mu.Lock()
	fh.onGetSubscribe = func(_ int64) {
		done := make(chan struct{})
		go func() {
			p.readState(func(_ *State) {})
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(1 * time.Second):
			select {
			case lockCheckErr <- "GetSubscribe RPC 期间 stateMu 被长时间持有，存在持锁同步 RPC 风险":
			default:
			}
		}
	}
	fh.mu.Unlock()

	p.runDownloadCheck(context.Background())

	select {
	case msg := <-lockCheckErr:
		t.Fatal(msg)
	default:
	}
	fh.mu.Lock()
	calls := fh.getSubCalls
	deleted := len(fh.deleted)
	fh.mu.Unlock()
	if calls != 1 {
		t.Fatalf("同一次超时检查应仅查询 1 次订阅，实际 %d 次", calls)
	}
	if deleted != 0 {
		t.Fatalf("命中 IgnoreUntil 时不应删种，实际删除 %d 次", deleted)
	}
}

func TestTimeoutReasonUsesMinutesUnit(t *testing.T) {
	cfg := testConfig()
	cfg.DownloadTimeoutMin = 120
	p, _ := newTestPlugin(t, cfg)
	reason := p.timeoutReason(TorrentTask{Time: nowFloat() - 3600}, 0.05, 0, 1)
	if !strings.Contains(reason, "超时窗口 120 分钟内") || strings.Contains(reason, "超时窗口 120 小时内") {
		t.Fatalf("超时窗口单位应为分钟，实际: %s", reason)
	}
}

func TestTransferCompleteFailureSkipsLibraryUpdated(t *testing.T) {
	cfg := testConfig()
	cfg.PauseEnhanced = true
	cfg.TVAirPauseDays = 14
	cfg.PendingDownload = true
	cfg.Notify = false
	p, fh := newTestPlugin(t, cfg)
	sub := testTVSub()
	fh.subs[1] = *sub.subscriptionItem()
	// 未来开播日期：若触发 handleLibraryUpdated 会将订阅置为 pre_air 暂停状态 S。
	fh.setMeta("tv:100", pluginsdk.TMDBMetadataResponse{
		MediaType: "tv", TMDBID: 100, ReleaseDate: "2029-12-01",
		Seasons: []map[string]any{{"season_number": float64(1), "air_date": "2029-12-01"}},
	})
	fh.setEpisodes("tv:100", []pluginsdk.TMDBEpisodeItem{{SeasonNumber: 1, EpisodeNumber: 1, AirDate: "2029-12-01"}})
	p.updateState(func(st *State) {
		st.Torrents["h-fail"] = &TorrentTask{Hash: "h-fail", SubscribeID: 1}
	})

	if err := p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type:    pluginsdk.EventTransferComplete,
		Payload: map[string]any{"download_hash": "h-fail", "subscribe_id": float64(1), "success": false},
	}); err != nil {
		t.Fatal(err)
	}
	fh.mu.Lock()
	stateAfterFail := fh.subs[1].State
	fh.mu.Unlock()
	if stateAfterFail != "R" {
		t.Fatalf("整理失败时不应触发 handleLibraryUpdated 改变订阅状态，实际 %s", stateAfterFail)
	}
	p.readState(func(st *State) {
		if st.Torrents["h-fail"] != nil {
			t.Fatal("整理失败事件仍应清理对应 torrent 记录")
		}
	})

	if err := p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type:    pluginsdk.EventTransferComplete,
		Payload: map[string]any{"download_hash": "h-ok", "subscribe_id": float64(1), "success": true},
	}); err != nil {
		t.Fatal(err)
	}
	fh.mu.Lock()
	stateAfterOK := fh.subs[1].State
	fh.mu.Unlock()
	if stateAfterOK != "S" {
		t.Fatalf("整理成功时应触发 handleLibraryUpdated 并按 pre_air 暂停，实际 %s", stateAfterOK)
	}
}

func TestHandleSaveConfigResetsAndTriggersOneTimeActions(t *testing.T) {
	p, fh := newTestPlugin(t, testConfig())
	sub := testTVSub()
	sub.BestVersion = true
	sub.BestVersionFull = false
	fh.subs[1] = *sub.subscriptionItem()
	fh.setMissing(1, pluginsdk.ResolveSubscribeMissingResponse{
		SubscribeID: 1, Type: "电视剧", LibraryEpisodes: []int{1, 2},
	})
	p.updateState(func(st *State) {
		st.Snapshots = append(st.Snapshots, &CompletionSnapshot{MediaSource: "themoviedb", MediaID: "100", Season: 1, TotalAtCompletion: 8})
	})

	rawCfg := configToMap(testConfig())
	rawCfg["notify"] = false
	rawCfg["onlyonce"] = true
	rawCfg["reset_task"] = true
	rawCfg["backfill_best_version_now"] = true
	body, err := json.Marshal(rawCfg)
	if err != nil {
		t.Fatal(err)
	}

	resp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{Action: "/save", Body: body})
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("/save 应成功返回 200: %+v", resp)
	}

	// 验证内存、响应与保存给宿主的配置中三个一次性开关均已复位为 false。
	savedCfg := p.config()
	if savedCfg.OnlyOnce || savedCfg.ResetTask || savedCfg.BackfillNow {
		t.Fatalf("内存中一次性开关应已复位为 false: %+v", savedCfg)
	}
	fh.mu.Lock()
	if len(fh.savedConfigs) != 1 {
		fh.mu.Unlock()
		t.Fatalf("应向宿主保存 1 次配置，实际 %d 次", len(fh.savedConfigs))
	}
	persisted := fh.savedConfigs[0]
	fh.mu.Unlock()
	for _, key := range []string{"onlyonce", "reset_task", "backfill_best_version_now"} {
		if v, ok := persisted[key].(bool); !ok || v {
			t.Fatalf("保存给宿主的 %s 应为 false，实际 %#v", key, persisted[key])
		}
	}

	// 等待后台一次性任务执行完成，验证 reset 与 backfill 均实际触发且 Stop 能等待收口。
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		fh.mu.Lock()
		bfCount := len(fh.backfills)
		fh.mu.Unlock()
		snapCount := -1
		p.readState(func(st *State) { snapCount = len(st.Snapshots) })
		if bfCount >= 1 && snapCount == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	fh.mu.Lock()
	bfCount := len(fh.backfills)
	fh.mu.Unlock()
	if bfCount < 1 {
		t.Fatalf("保存配置触发 BackfillNow 后应执行洗版回填，实际 %d 次", bfCount)
	}
	p.readState(func(st *State) {
		if len(st.Snapshots) != 0 {
			t.Fatalf("保存配置触发 ResetTask 后快照应清空，实际残留 %d", len(st.Snapshots))
		}
	})
}

func TestRuntimeStatusMatchesInitSidebarAndCrons(t *testing.T) {
	p := &Plugin{}
	_, client := startFakeHost(t)
	cfgMap := configToMap(testConfig())
	initResp, err := p.Init(context.Background(), client, pluginsdk.InitRequest{
		DataDir: t.TempDir(),
		Config:  cfgMap,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop(context.Background()) })

	enabled, nav, crons := p.RuntimeStatus(context.Background())
	if !enabled {
		t.Fatal("RuntimeStatus enabled 应为 true")
	}
	if len(nav) != len(initResp.SidebarNav) {
		t.Fatalf("RuntimeStatus SidebarNav 应与 Init 一致: got %+v want %+v", nav, initResp.SidebarNav)
	}
	if len(crons) != len(initResp.CronJobs) {
		t.Fatalf("RuntimeStatus CronJobs 应与 Init 一致: got %d want %d", len(crons), len(initResp.CronJobs))
	}
}

func TestConcurrentInitSaveAndActionsRace(t *testing.T) {
	p := &Plugin{}
	_, client := startFakeHost(t)
	dir := t.TempDir()
	cfgMap := configToMap(testConfig())
	cfgMap["notify"] = false
	if _, err := p.Init(context.Background(), client, pluginsdk.InitRequest{
		DataDir: dir,
		Config:  cfgMap,
	}); err != nil {
		t.Fatal(err)
	}

	saveBody, _ := json.Marshal(cfgMap)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = p.Init(context.Background(), client, pluginsdk.InitRequest{
				DataDir: dir,
				Config:  cfgMap,
			})
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = p.HandleAction(context.Background(), &pluginsdk.ActionRequest{Action: "/save", Body: saveBody})
			_ = p.HandleAction(context.Background(), &pluginsdk.ActionRequest{Action: "/run"})
			_ = p.HandleAction(context.Background(), &pluginsdk.ActionRequest{Action: "/backfill"})
			p.notifyMaintenance("并发测试", "detail")
			p.updateState(func(st *State) {
				st.LastRecognitionNotifyAt["k"] = nowFloat()
			})
		}()
	}
	wg.Wait()
	if err := p.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}
