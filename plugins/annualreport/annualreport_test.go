package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type recordedQueries struct {
	mu           sync.Mutex
	mpUser       string
	embyUser     string
	embyUID      string
	plexUser     string
	plexAccID    string
	notifyReqs   []pluginsdk.NotifyMessageRequest
	notifyReject bool
}

func startFakeAnnualHostBridge(t *testing.T, rec *recordedQueries) (*pluginsdk.HostClient, func()) {
	t.Helper()
	sockDir, err := os.MkdirTemp("/tmp", "ar-host-*")
	if err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(sockDir, "host.sock")

	mux := http.NewServeMux()
	kvStore := make(map[string]any)
	var kvMu sync.Mutex

	mux.HandleFunc("/host/v1/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(pluginsdk.HostCapabilitiesResponse{
			CoreVersion: "v1.0.11",
			APIVersion:  1,
			Features:    []string{pluginsdk.HostFeatureAnnualStats},
		})
	})
	mux.HandleFunc("/host/v1/kv/", func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/host/v1/kv/")
		kvMu.Lock()
		defer kvMu.Unlock()
		if r.Method == http.MethodGet {
			val, ok := kvStore[key]
			_ = json.NewEncoder(w).Encode(map[string]any{"key": key, "found": ok, "value": val})
			return
		}
		var body struct {
			Value any `json:"value"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		kvStore[key] = body.Value
		_ = json.NewEncoder(w).Encode(pluginsdk.APIResponse{Success: true})
	})
	mux.HandleFunc("/host/v1/config", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(pluginsdk.APIResponse{Success: true})
	})
	mux.HandleFunc("/host/v1/users/local", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"users": []pluginsdk.MPUserSummary{{ID: 1, Name: "admin", IsActive: true, IsSuperuser: true}, {ID: 2, Name: "alice", IsActive: true}},
		})
	})
	mux.HandleFunc("/host/v1/stats/mediaservers", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"servers": []pluginsdk.AnnualMediaServerOverview{
				{Name: "Emby", Type: "emby", Enabled: true, Users: []pluginsdk.AnnualServerUser{{ID: "u_alice", Name: "alice"}}},
				{Name: "PLEX", Type: "plex", Enabled: true, Users: []pluginsdk.AnnualServerUser{{ID: "1", Name: "4NEST"}}},
			},
		})
	})
	mux.HandleFunc("/host/v1/stats/mp-annual", func(w http.ResponseWriter, r *http.Request) {
		var q pluginsdk.MPAnnualStatsQuery
		_ = json.NewDecoder(r.Body).Decode(&q)
		rec.mu.Lock()
		rec.mpUser = q.Username
		rec.mu.Unlock()
		_ = json.NewEncoder(w).Encode(pluginsdk.MPAnnualStatsResponse{
			AvailableYears: []int{2026},
			Transfer:       &pluginsdk.MPAnnualTransferStats{SuccessCount: 512, ActiveDays: 120, TotalBytes: 2 << 40},
			CloudStrm:      &pluginsdk.MPAnnualCloudStrmStats{TotalStrmFiles: 8000, TotalPlayOK: 600, FourKDoViPct: 62.5},
			TopWorks:       []pluginsdk.AnnualMediaPosterItem{{Title: "蜘蛛侠：崭新之日", MediaType: "movie", Year: "2026", Rating: 8.5, PosterURL: "/api/v1/plugin/artwork?token=p1", EpisodeCount: 1}},
		})
	})
	mux.HandleFunc("/host/v1/mediaserver/emby/annual", func(w http.ResponseWriter, r *http.Request) {
		var q pluginsdk.EmbyAnnualStatsQuery
		_ = json.NewDecoder(r.Body).Decode(&q)
		rec.mu.Lock()
		rec.embyUser = q.Username
		rec.embyUID = q.UserID
		rec.mu.Unlock()
		_ = json.NewEncoder(w).Encode(pluginsdk.EmbyAnnualStatsResponse{
			Configured:    true,
			ServerName:    "Emby",
			WatchOverview: pluginsdk.EmbyAnnualWatchOverview{TotalWatchSeconds: 180 * 3600, TotalSessions: 210, UniqueMovies: 32, UniqueSeries: 14, ActiveDays: 95, MaxStreakDays: 9},
			Circadian:     pluginsdk.AnnualCircadianProfile{NightOwlPct: 36.4, PrimeHour: 23},
			PlaybackTech:  pluginsdk.EmbyAnnualPlaybackTech{DirectRatePct: 98.2},
			TopWorks:      []pluginsdk.AnnualMediaPosterItem{{Title: "机智的医生生活", MediaType: "tv", WatchSeconds: 72 * 3600, PlayCount: 80, DirectPlayPct: 100, PosterURL: "/api/v1/plugin/artwork?token=e1"}},
		})
	})
	mux.HandleFunc("/host/v1/mediaserver/plex/annual", func(w http.ResponseWriter, r *http.Request) {
		var q pluginsdk.PlexAnnualStatsQuery
		_ = json.NewDecoder(r.Body).Decode(&q)
		rec.mu.Lock()
		rec.plexUser = q.Username
		rec.plexAccID = q.AccountID
		rec.mu.Unlock()
		_ = json.NewEncoder(w).Encode(pluginsdk.PlexAnnualStatsResponse{
			Configured:     true,
			ServerName:     "PLEX",
			EngineUsed:     "library_curation",
			LibrarySummary: pluginsdk.PlexAnnualLibrarySummary{MovieTotal: 600, SeriesTotal: 400, EpisodeTotal: 9000, SectionCount: 12, TotalDurationHours: 4800},
			CodecMatrix:    pluginsdk.PlexAnnualCodecMatrix{FourKPct: 48.0, HEVCOrAV1Pct: 72.0, PeakBitrateMbps: 64.2, PeakBitrateTitle: "无限城篇"},
			TopWorks:       []pluginsdk.AnnualMediaPosterItem{{Title: "鬼灭之刃：无限城篇", MediaType: "movie", Rating: 8.8, BitrateMbps: 64.2, LibraryName: "动画电影", PosterURL: "/api/v1/plugin/artwork?token=x1"}},
		})
	})

	mux.HandleFunc("/host/v1/notify/send", func(w http.ResponseWriter, r *http.Request) {
		var req pluginsdk.NotifyMessageRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		rec.mu.Lock()
		rec.notifyReqs = append(rec.notifyReqs, req)
		reject := rec.notifyReject
		rec.mu.Unlock()
		if reject {
			_ = json.NewEncoder(w).Encode(pluginsdk.NotifySendResponse{
				Success: false,
				Message: "没有匹配的可发送通知渠道（目标渠道未启用或未勾选对应消息分类开关）",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(pluginsdk.NotifySendResponse{
			Success:   true,
			Delivered: 1,
			MessageID: "msg-1",
		})
	})

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()

	cli := pluginsdk.NewHostClient(sockPath, "test-plugin-token")
	cleanup := func() {
		_ = srv.Close()
		_ = os.RemoveAll(sockDir)
	}
	return cli, cleanup
}

func TestAnnualReportPlugin_ThreeEditionsAndMemberIsolationLock(t *testing.T) {
	rec := &recordedQueries{}
	hostCli, cleanup := startFakeAnnualHostBridge(t, rec)
	defer cleanup()

	plug := NewPlugin()
	initResp, err := plug.Init(context.Background(), hostCli, pluginsdk.InitRequest{
		PluginID:     "AnnualReport",
		Superuser:    "admin",
		HostFeatures: []string{pluginsdk.HostFeatureAnnualStats},
		Config: map[string]any{
			"enabled":             true,
			"allow_member_access": true,
			"cache_minutes":       0,
		},
	})
	if err != nil || !initResp.OK || len(initResp.SidebarNav) != 1 || initResp.SidebarNav[0].Section != "discover" || initResp.SidebarNav[0].Permission != "user" {
		t.Fatalf("unexpected init response: %+v err=%v", initResp, err)
	}

	// 1. 普通成员 alice 试图篡改查询参数请求 global 与 admin 账号，后端必须强制锁定为 alice 本人
	req := httptest.NewRequest(http.MethodGet, "/report?scope=global&mp_user=admin&emby_user_id=u_admin&plex_account=1", nil)
	req.Header.Set(pluginsdk.HeaderActor, "alice")
	req.Header.Set(pluginsdk.HeaderRole, "user")
	req.Header.Set(pluginsdk.HeaderIsSuperuser, "false")
	rr := httptest.NewRecorder()
	plug.ServeProxyHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("member /report expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	rec.mu.Lock()
	gotMP, gotEmby, gotEmbyUID, gotPlex, gotPlexID := rec.mpUser, rec.embyUser, rec.embyUID, rec.plexUser, rec.plexAccID
	rec.mu.Unlock()

	if gotMP != "alice" || gotEmby != "alice" || gotEmbyUID != "" || gotPlex != "alice" || gotPlexID != "" {
		t.Fatalf("privilege escalation NOT blocked! queries: mp=%q emby=%q(uid=%q) plex=%q(acc=%q)", gotMP, gotEmby, gotEmbyUID, gotPlex, gotPlexID)
	}

	var apiEnv struct {
		Success bool               `json:"success"`
		Data    AnnualReportBundle `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &apiEnv); err != nil || !apiEnv.Success {
		t.Fatalf("decode bundle failed: %v body=%s", err, rr.Body.String())
	}

	// 验证三套报告分册全部生成且各自印章、人格专属对应
	mpEd := apiEnv.Data.Editions[SourceMoviePilot]
	emEd := apiEnv.Data.Editions[SourceEmby]
	pxEd := apiEnv.Data.Editions[SourcePlex]
	if mpEd == nil || emEd == nil || pxEd == nil {
		t.Fatalf("missing editions in bundle: %+v", apiEnv.Data.Editions)
	}
	if mpEd.SharePoster.SealStamp != "星际馆长" || emEd.SharePoster.SealStamp != "银幕藏票" || pxEd.SharePoster.SealStamp != "典藏母带" {
		t.Fatalf("unexpected edition seals: mp=%s emby=%s plex=%s", mpEd.SharePoster.SealStamp, emEd.SharePoster.SealStamp, pxEd.SharePoster.SealStamp)
	}
	if emEd.Persona.Title == "" || strings.Contains(emEd.Persona.Title, "零转码") || strings.Contains(emEd.HeroProse, "无损直放") {
		t.Fatalf("emby edition should use pure viewer persona without ops/transcode jargon, got title=%q prose=%q", emEd.Persona.Title, emEd.HeroProse)
	}
	for _, cell := range emEd.StripMetrics {
		if strings.Contains(cell.Label, "无损") || strings.Contains(cell.Label, "直连") || strings.Contains(cell.Label, "DirectPlay") {
			t.Fatalf("emby strip metrics should not contain transcode/direct-play ops jargon: %+v", cell)
		}
	}
	if emEd.EasterEgg == nil || len(emEd.Credits) == 0 {
		t.Fatalf("expected emby easter egg and end credits, got egg=%+v credits=%+v", emEd.EasterEgg, emEd.Credits)
	}
	if pxEd.Persona.Title != "高码率母带收藏家" {
		t.Fatalf("expected master archivist persona for Plex curation, got: %s", pxEd.Persona.Title)
	}

	// 2. 普通成员访问 /admin/config 必须被拦截返回 403
	admReq := httptest.NewRequest(http.MethodGet, "/admin/config", nil)
	admReq.Header.Set(pluginsdk.HeaderActor, "alice")
	admReq.Header.Set(pluginsdk.HeaderRole, "user")
	admRR := httptest.NewRecorder()
	plug.ServeProxyHTTP(admRR, admReq)
	if admRR.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on /admin/config for member, got %d", admRR.Code)
	}

	// 3. 超管关闭 allow_member_access 后，RuntimeStatus 动态侧栏自动切为 admin，且成员请求 /report 立即 403
	saveReq := httptest.NewRequest(http.MethodPut, "/admin/config", strings.NewReader(`{"allow_member_access":false}`))
	saveReq.Header.Set(pluginsdk.HeaderActor, "admin")
	saveReq.Header.Set(pluginsdk.HeaderRole, "admin")
	saveReq.Header.Set(pluginsdk.HeaderIsSuperuser, "true")
	saveRR := httptest.NewRecorder()
	plug.ServeProxyHTTP(saveRR, saveReq)
	if saveRR.Code != http.StatusOK {
		t.Fatalf("admin save config failed: %d", saveRR.Code)
	}
	_, nav, _ := plug.RuntimeStatus(context.Background())
	if len(nav) != 1 || nav[0].Permission != "admin" {
		t.Fatalf("expected sidebar permission switched to admin, got: %+v", nav)
	}

	rr2 := httptest.NewRecorder()
	plug.ServeProxyHTTP(rr2, req)
	if rr2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on /report after disabling allow_member_access, got %d", rr2.Code)
	}
}

func TestAnnualReportPlugin_PushDigestUsesPluginMTypeAndReportsFailure(t *testing.T) {
	rec := &recordedQueries{}
	hostCli, cleanup := startFakeAnnualHostBridge(t, rec)
	defer cleanup()

	plug := NewPlugin()
	if _, err := plug.Init(context.Background(), hostCli, pluginsdk.InitRequest{
		PluginID:     "AnnualReport",
		Superuser:    "admin",
		HostFeatures: []string{pluginsdk.HostFeatureAnnualStats},
		Config: map[string]any{
			"enabled":       true,
			"cache_minutes": 0,
		},
	}); err != nil {
		t.Fatalf("init failed: %v", err)
	}

	// 1. 推送三源联名战报必须使用宿主标准分类 "插件"
	pushReq := httptest.NewRequest(http.MethodPost, "/admin/push-digest", strings.NewReader(`{"period":"year:2026","source":"all","scope":"global"}`))
	pushReq.Header.Set(pluginsdk.HeaderActor, "admin")
	pushReq.Header.Set(pluginsdk.HeaderRole, "admin")
	pushReq.Header.Set(pluginsdk.HeaderIsSuperuser, "true")
	pushRR := httptest.NewRecorder()
	plug.ServeProxyHTTP(pushRR, pushReq)

	var env pluginsdk.APIResponse
	if err := json.Unmarshal(pushRR.Body.Bytes(), &env); err != nil || !env.Success {
		t.Fatalf("expected push success, got status=%d body=%s", pushRR.Code, pushRR.Body.String())
	}
	rec.mu.Lock()
	if len(rec.notifyReqs) != 1 {
		rec.mu.Unlock()
		t.Fatalf("expected 1 notify request, got %d", len(rec.notifyReqs))
	}
	got := rec.notifyReqs[0]
	rec.mu.Unlock()
	if got.MType != "插件" {
		t.Fatalf("expected MType=插件, got %q", got.MType)
	}
	if !strings.Contains(got.Text, "Emby 私人影院") || !strings.Contains(got.Text, "MoviePilot 自动化中枢") {
		t.Fatalf("expected digest text to include editions, got: %s", got.Text)
	}

	// 2. 当宿主判定 0 渠道送达返回 Success=false 时，插件必须如实返回失败而非静默成功
	rec.mu.Lock()
	rec.notifyReject = true
	rec.mu.Unlock()
	pushReq2 := httptest.NewRequest(http.MethodPost, "/admin/push-digest", strings.NewReader(`{"period":"year:2026","source":"emby","scope":"global"}`))
	pushReq2.Header.Set(pluginsdk.HeaderActor, "admin")
	pushReq2.Header.Set(pluginsdk.HeaderRole, "admin")
	pushReq2.Header.Set(pluginsdk.HeaderIsSuperuser, "true")
	pushRR2 := httptest.NewRecorder()
	plug.ServeProxyHTTP(pushRR2, pushReq2)

	var env2 pluginsdk.APIResponse
	if err := json.Unmarshal(pushRR2.Body.Bytes(), &env2); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if env2.Success || !strings.Contains(env2.Message, "没有匹配的可发送通知渠道") {
		t.Fatalf("expected explicit delivery failure, got: %+v", env2)
	}

	// 3. 携带前端生成的海报图片 Base64 时，必须纯图片直推（Title/Text 为空、ImageData 有字节、ForcePlain=true、MType=插件）
	rec.mu.Lock()
	rec.notifyReject = false
	rec.notifyReqs = nil
	rec.mu.Unlock()
	const samplePNGB64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a8b8AAAAASUVORK5CYII="
	pushImgReq := httptest.NewRequest(http.MethodPost, "/admin/push-digest", strings.NewReader(`{"source":"emby","image_base64":"data:image/png;base64,`+samplePNGB64+`","image_name":"AnnualReport-emby-2026.png"}`))
	pushImgReq.Header.Set(pluginsdk.HeaderActor, "admin")
	pushImgReq.Header.Set(pluginsdk.HeaderRole, "admin")
	pushImgReq.Header.Set(pluginsdk.HeaderIsSuperuser, "true")
	pushImgRR := httptest.NewRecorder()
	plug.ServeProxyHTTP(pushImgRR, pushImgReq)

	var env3 pluginsdk.APIResponse
	if err := json.Unmarshal(pushImgRR.Body.Bytes(), &env3); err != nil || !env3.Success {
		t.Fatalf("expected image push success, got status=%d body=%s", pushImgRR.Code, pushImgRR.Body.String())
	}
	rec.mu.Lock()
	if len(rec.notifyReqs) != 1 {
		rec.mu.Unlock()
		t.Fatalf("expected 1 image notify request, got %d", len(rec.notifyReqs))
	}
	imgGot := rec.notifyReqs[0]
	rec.mu.Unlock()
	if imgGot.MType != "插件" || imgGot.Title != "" || imgGot.Text != "" || !imgGot.ForcePlain || len(imgGot.ImageData) == 0 || imgGot.ImageName != "AnnualReport-emby-2026.png" {
		t.Fatalf("expected pure image push without text, got: mtype=%q title=%q text=%q forcePlain=%v bytes=%d name=%q",
			imgGot.MType, imgGot.Title, imgGot.Text, imgGot.ForcePlain, len(imgGot.ImageData), imgGot.ImageName)
	}
}
