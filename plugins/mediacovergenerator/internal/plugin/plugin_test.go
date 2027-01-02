package plugin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/media"
)

type fakeHost struct {
	mu               sync.Mutex
	servers          []pluginsdk.MediaServerSummary
	listServersErr   error
	libraries        map[string][]pluginsdk.MediaServerLibrary
	items            map[string][]pluginsdk.MediaServerLibraryItem
	images           map[string][]byte
	savedConfigs     []map[string]any
	currentConfig    map[string]any
	configRev        int
	configSaveErr    error
	casUnsupported   bool
	conflictNextSave bool
	kv               map[string]any
	uploads          []string
	uploadedCTs      []string
	uploadHook       func(server, libID string)
	messages         []pluginsdk.NotifyMessageRequest
	editedMsgs       []pluginsdk.NotifyMessageRequest
	sendMsgHook      func(req pluginsdk.NotifyMessageRequest)
	existsResp       *pluginsdk.MediaExistsResponse
	existsHook       func(req pluginsdk.MediaExistsRequest) (*pluginsdk.MediaExistsResponse, error)
	tgApprovers      map[string]bool
	mpUsers          []pluginsdk.MPUserSummary
}

func newFakeHost() *fakeHost {
	jpg := makeSampleJPEG(480, 720)
	return &fakeHost{
		servers: []pluginsdk.MediaServerSummary{
			{ID: "emby1", Name: "主 Emby", Type: "emby", Enabled: true},
		},
		libraries: map[string][]pluginsdk.MediaServerLibrary{
			"emby1": {
				{ID: "lib1", Name: "电影", CollectionType: "movies"},
				{ID: "lib2", Name: "剧集", CollectionType: "tvshows"},
			},
		},
		items: map[string][]pluginsdk.MediaServerLibraryItem{
			"lib1": {
				{ID: "m1", Name: "Dune", HasPrimary: true, PrimaryTag: "t1", BackdropCount: 1, BackdropTag: "b1"},
				{ID: "m2", Name: "Interstellar", HasPrimary: true, PrimaryTag: "t2", BackdropCount: 1, BackdropTag: "b2"},
			},
			"lib2": {
				{ID: "s1", Name: "Severance", HasPrimary: true, PrimaryTag: "t3"},
			},
		},
		images: map[string][]byte{
			"m1": jpg,
			"m2": jpg,
			"s1": jpg,
		},
		configRev: 1,
		kv:        map[string]any{},
		existsResp: &pluginsdk.MediaExistsResponse{
			Exists: true,
			Locations: []pluginsdk.MediaExistsLocation{
				{ServerID: "emby1", LibraryIDs: []string{"lib1"}},
			},
		},
		tgApprovers: map[string]bool{
			"tg-admin": true,
		},
		mpUsers: []pluginsdk.MPUserSummary{
			{ID: 1, Name: "admin", IsActive: true, IsSuperuser: true},
			{ID: 2, Name: "alice", IsActive: true, IsSuperuser: false},
			{ID: 3, Name: "disabled_admin", IsActive: false, IsSuperuser: true},
		},
	}
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	b, _ := json.Marshal(in)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func (f *fakeHost) ListMediaServers(ctx context.Context) ([]pluginsdk.MediaServerSummary, error) {
	f.mu.Lock()
	err := f.listServersErr
	srvs := append([]pluginsdk.MediaServerSummary(nil), f.servers...)
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return srvs, nil
}
func (f *fakeHost) ListMediaServerLibraries(ctx context.Context, server string) ([]pluginsdk.MediaServerLibrary, error) {
	f.mu.Lock()
	libs := append([]pluginsdk.MediaServerLibrary(nil), f.libraries[server]...)
	f.mu.Unlock()
	return libs, nil
}
func (f *fakeHost) ListMediaServerLibraryItems(ctx context.Context, server, libraryID string, q pluginsdk.MediaServerLibraryItemsQuery) (*pluginsdk.MediaServerLibraryItemsResponse, error) {
	f.mu.Lock()
	list := append([]pluginsdk.MediaServerLibraryItem(nil), f.items[libraryID]...)
	f.mu.Unlock()
	return &pluginsdk.MediaServerLibraryItemsResponse{
		LibraryID: libraryID,
		Total:     len(list),
		SortBy:    q.SortBy,
		Items:     list,
	}, nil
}
func (f *fakeHost) GetMediaServerItemImage(ctx context.Context, server, itemID string, q pluginsdk.MediaServerItemImageQuery) (*pluginsdk.MediaServerItemImageResponse, error) {
	f.mu.Lock()
	img := f.images[itemID]
	f.mu.Unlock()
	return &pluginsdk.MediaServerItemImageResponse{
		Data:        img,
		ContentType: "image/jpeg",
	}, nil
}
func (f *fakeHost) SetMediaServerLibraryPrimaryImage(ctx context.Context, server, libraryID string, data []byte, ct string) (*pluginsdk.SetMediaServerLibraryPrimaryImageResponse, error) {
	f.mu.Lock()
	hook := f.uploadHook
	f.mu.Unlock()
	if hook != nil {
		hook(server, libraryID)
	}
	f.mu.Lock()
	f.uploads = append(f.uploads, server+"::"+libraryID)
	f.uploadedCTs = append(f.uploadedCTs, ct)
	f.mu.Unlock()
	return &pluginsdk.SetMediaServerLibraryPrimaryImageResponse{
		Success:     true,
		Server:      server,
		LibraryID:   libraryID,
		ContentType: ct,
		SizeBytes:   int64(len(data)),
	}, nil
}
func (f *fakeHost) CheckMediaExists(ctx context.Context, req pluginsdk.MediaExistsRequest) (*pluginsdk.MediaExistsResponse, error) {
	f.mu.Lock()
	hook := f.existsHook
	resp := f.existsResp
	f.mu.Unlock()
	if hook != nil {
		return hook(req)
	}
	return resp, nil
}
func (f *fakeHost) ListStorageFiles(ctx context.Context, storage, dirPath string) ([]pluginsdk.StorageEntry, error) {
	return nil, nil
}
func (f *fakeHost) ReadStorageStream(ctx context.Context, storage, filePath, pickCode, rangeHeader string) (*http.Response, error) {
	return &http.Response{StatusCode: 404, Body: io.NopCloser(bytes.NewReader(nil))}, nil
}
func (f *fakeHost) ConfigGetWithRevision(ctx context.Context) (map[string]any, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.casUnsupported {
		return nil, "", pluginsdk.ErrUnsupportedCapability
	}
	return cloneAnyMap(f.currentConfig), strconv.Itoa(f.configRev), nil
}
func (f *fakeHost) ConfigSaveIfMatch(ctx context.Context, cfg map[string]any, ifMatch string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.casUnsupported {
		return "", pluginsdk.ErrUnsupportedCapability
	}
	if f.configSaveErr != nil {
		return "", f.configSaveErr
	}
	if f.conflictNextSave {
		f.conflictNextSave = false
		f.configRev++
		return "", &pluginsdk.ConfigConflictError{
			StatusCode:      http.StatusPreconditionFailed,
			CurrentRevision: strconv.Itoa(f.configRev),
			Message:         "simulated CAS conflict",
		}
	}
	if strings.TrimSpace(ifMatch) != strconv.Itoa(f.configRev) {
		return "", &pluginsdk.ConfigConflictError{
			StatusCode:      http.StatusPreconditionFailed,
			CurrentRevision: strconv.Itoa(f.configRev),
			Message:         "revision mismatch",
		}
	}
	f.configRev++
	cp := cloneAnyMap(cfg)
	f.currentConfig = cp
	f.savedConfigs = append(f.savedConfigs, cp)
	return strconv.Itoa(f.configRev), nil
}
func (f *fakeHost) ConfigSave(ctx context.Context, cfg map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.configSaveErr != nil {
		return f.configSaveErr
	}
	f.configRev++
	cp := cloneAnyMap(cfg)
	f.currentConfig = cp
	f.savedConfigs = append(f.savedConfigs, cp)
	return nil
}
func (f *fakeHost) CheckTGApprover(ctx context.Context, req pluginsdk.CheckTGApproverRequest) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tgApprovers[req.UserID] || f.tgApprovers[req.Username] {
		return true, nil
	}
	return false, nil
}
func (f *fakeHost) ListMPUsers(ctx context.Context) ([]pluginsdk.MPUserSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pluginsdk.MPUserSummary(nil), f.mpUsers...), nil
}
func (f *fakeHost) KVGet(ctx context.Context, key string, dst any) (bool, error) {
	f.mu.Lock()
	v, ok := f.kv[key]
	f.mu.Unlock()
	if !ok {
		return false, nil
	}
	b, _ := json.Marshal(v)
	_ = json.Unmarshal(b, dst)
	return true, nil
}
func (f *fakeHost) KVSet(ctx context.Context, key string, value any) error {
	f.mu.Lock()
	f.kv[key] = value
	f.mu.Unlock()
	return nil
}
func (f *fakeHost) SendMessage(ctx context.Context, req pluginsdk.NotifyMessageRequest) (*pluginsdk.NotifySendResponse, error) {
	f.mu.Lock()
	hook := f.sendMsgHook
	f.messages = append(f.messages, req)
	f.mu.Unlock()
	if hook != nil {
		hook(req)
	}
	return &pluginsdk.NotifySendResponse{Success: true, MessageID: "msg-1"}, nil
}
func (f *fakeHost) EditMessage(ctx context.Context, req pluginsdk.NotifyMessageRequest) error {
	f.mu.Lock()
	f.editedMsgs = append(f.editedMsgs, req)
	f.mu.Unlock()
	return nil
}

func makeSampleJPEG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x*4 + y) % 255),
				G: uint8((y*3 + 30) % 255),
				B: uint8(((x ^ y) * 5) % 255),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85})
	return buf.Bytes()
}

func pluginRootDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func TestManifestValidationAndLicenses(t *testing.T) {
	root := pluginRootDir()
	m, err := pluginsdk.LoadManifestFile(filepath.Join(root, "manifest.yaml"))
	if err != nil {
		t.Fatalf("manifest.yaml validation failed: %v", err)
	}
	if m.ID != PluginID || m.Runtime != pluginsdk.RuntimeBinary || m.Version != "1.0.0" {
		t.Fatalf("unexpected manifest identity/version: %+v", m)
	}
	if len(m.MCPTools) != 6 {
		t.Fatalf("expected 6 MCP tools, got %d", len(m.MCPTools))
	}
	if len(m.Commands) != 2 {
		t.Fatalf("expected 2 commands, got %d", len(m.Commands))
	}
	// P2-12: ffmpeg must be optional (not in requires.binaries).
	for _, bin := range m.Requires.Binaries {
		if strings.EqualFold(bin, "ffmpeg") {
			t.Fatalf("ffmpeg must NOT be in manifest requires.binaries so static fallback works")
		}
	}
	// P1-10/P3-02 & P0-01: manifest declares config:read and user:read.
	if !m.HasPermission(pluginsdk.PermConfigRead) || !m.HasPermission(pluginsdk.PermUserRead) {
		t.Fatalf("expected config:read and user:read permissions in manifest, got %v", m.Permissions)
	}
	// P2-15: THIRD_PARTY_LICENSES.txt exists and covers linked dependencies.
	licBytes, err := os.ReadFile(filepath.Join(root, "THIRD_PARTY_LICENSES.txt"))
	if err != nil {
		t.Fatalf("THIRD_PARTY_LICENSES.txt missing: %v", err)
	}
	licText := string(licBytes)
	for _, dep := range []string{"golang.org/x/image", "golang.org/x/sys", "gopkg.in/yaml.v3"} {
		if !strings.Contains(licText, dep) {
			t.Fatalf("THIRD_PARTY_LICENSES.txt missing notice for %s", dep)
		}
	}
}

func TestInitAndDualDynamicCrons(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	resp, err := p.Init(context.Background(), nil, pluginsdk.InitRequest{
		PluginID: PluginID,
		DataDir:  t.TempDir(),
		Config: map[string]any{
			"enabled":      true,
			"cron":         "0 4 * * *",
			"rotate_style": true,
			"rotate_cron":  "0 5 * * 1",
		},
	})
	if err != nil || !resp.OK || !resp.Enabled {
		t.Fatalf("Init failed: resp=%+v err=%v", resp, err)
	}
	if len(resp.CronJobs) != 2 {
		t.Fatalf("expected 2 dynamic crons, got %+v", resp.CronJobs)
	}

	enabled, _, crons := p.RuntimeStatus(context.Background())
	if !enabled || len(crons) != 2 {
		t.Fatalf("unexpected RuntimeStatus: enabled=%v crons=%+v", enabled, crons)
	}

	// Config convergence should succeed cleanly without blocking.
	resp2, err := p.Init(context.Background(), nil, pluginsdk.InitRequest{
		PluginID: PluginID,
		Reason:   pluginsdk.InitReasonConfigConvergence,
		Config: map[string]any{
			"enabled": true,
		},
	})
	if err != nil || !resp2.OK || resp2.CronJobs == nil || len(resp2.CronJobs) != 0 {
		t.Fatalf("expected non-nil empty crons after clearing, got %+v err=%v", resp2, err)
	}

	// P1-11: malformed config field type must be rejected by Init.
	respBad, err := p.Init(context.Background(), nil, pluginsdk.InitRequest{
		PluginID: PluginID,
		Config:   map[string]any{"blur_size": "not-a-number"},
	})
	if err != nil || respBad.OK {
		t.Fatalf("expected Init to reject invalid config type, got resp=%+v err=%v", respBad, err)
	}
}

func TestProxyEndpointsAndGenerationFlow(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	// Switch to static style so tests run blazingly fast and deterministic even without ffmpeg.
	cfg := p.getConfig()
	cfg.CoverStyle = "static_1"
	cfg.CoverStyleBase = "static_1"
	cfg.CoverStyleVariant = "static"
	cfg.Notify = true
	p.setConfigInMemory(cfg)

	// 1. GET /state
	rec := httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodGet, "/state", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /state status=%d body=%s", rec.Code, rec.Body.String())
	}
	var stateResp struct {
		Success bool         `json:"success"`
		Data    StatePayload `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stateResp); err != nil || !stateResp.Success {
		t.Fatalf("decode /state failed: %v %s", err, rec.Body.String())
	}
	if len(stateResp.Data.Styles) != 16 || len(stateResp.Data.Libraries) != 2 {
		t.Fatalf("expected 16 styles & 2 libraries, got %d & %d", len(stateResp.Data.Styles), len(stateResp.Data.Libraries))
	}

	// 2. GET /example?style_id=static_1..static_16 (clean-room rendered JPEG, cached)
	for _, sid := range []string{"static_3", "static_9", "static_12", "static_13", "static_16"} {
		rec = httptest.NewRecorder()
		p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodGet, "/example?style_id="+sid, nil))
		body := rec.Body.Bytes()
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" || len(body) < 100 || body[0] != 0xFF || body[1] != 0xD8 {
			t.Fatalf("GET /example?style_id=%s failed: code=%d ct=%q len=%d", sid, rec.Code, rec.Header().Get("Content-Type"), len(body))
		}
	}

	// 3. POST /live_preview (including explicit blur_size=0 and color_ratio=0)
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/live_preview", strings.NewReader(`{"style_id":"static_2","title":"科幻电影","subtitle":"SCI-FI","blur_size":0,"color_ratio":0}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /live_preview status=%d body=%s", rec.Code, rec.Body.String())
	}
	var prevResp struct {
		Success bool `json:"success"`
		Data    struct {
			ContentType string `json:"content_type"`
			DataBase64  string `json:"data_base64"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prevResp); err != nil || !prevResp.Success || prevResp.Data.ContentType != "image/jpeg" || len(prevResp.Data.DataBase64) < 100 {
		t.Fatalf("unexpected live_preview response: %+v err=%v", prevResp, err)
	}

	// 4. POST /library_override (lock lib2)
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/library_override", strings.NewReader(`{"library":"emby1::lib2","locked":true,"title":"我的剧集","color_hex":"#2fa97c"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /library_override failed: %d %s", rec.Code, rec.Body.String())
	}

	// 5. Synchronous generation via HandleAction /generate -> lib1 succeeds, lib2 skipped because locked.
	actResp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/generate",
		Body:   []byte(`{}`),
	})
	if actResp.StatusCode != http.StatusOK {
		t.Fatalf("/generate failed: %s", string(actResp.Body))
	}
	st := p.TaskSnapshot()
	if st.Succeeded != 1 || st.Skipped != 1 || st.Failed != 0 {
		t.Fatalf("unexpected task stats: %+v", st)
	}
	if len(fh.uploads) != 1 || fh.uploads[0] != "emby1::lib1" || fh.uploadedCTs[0] != "image/jpeg" {
		t.Fatalf("unexpected uploads: %v cts=%v", fh.uploads, fh.uploadedCTs)
	}
	if len(fh.messages) == 0 {
		t.Fatal("expected summary notification when notify=true")
	}

	// 6. GET /saved_cover & POST /apply_saved_cover
	hist := p.getMediaService().Storage().ListHistory("", 10)
	if len(hist) != 1 {
		t.Fatalf("expected 1 saved cover in history, got %d", len(hist))
	}
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodGet, "/saved_cover?file="+hist[0].File, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("GET /saved_cover failed: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/apply_saved_cover", strings.NewReader(`{"file":"`+hist[0].File+`"}`)))
	if rec.Code != http.StatusOK || len(fh.uploads) != 2 {
		t.Fatalf("POST /apply_saved_cover failed: %d uploads=%d body=%s", rec.Code, len(fh.uploads), rec.Body.String())
	}

	// 7. POST /upload_material via JSON base64 AND POST /upload_font via multipart
	jpgB64 := base64.StdEncoding.EncodeToString(makeSampleJPEG(320, 480))
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/upload_material", strings.NewReader(`{"library_key":"emby1::lib1","filename":"hero.jpg","data_base64":"`+jpgB64+`"}`)))
	if rec.Code != http.StatusOK || p.getMediaService().Storage().MaterialCount("emby1::lib1") != 1 {
		t.Fatalf("JSON upload_material failed: %d %s", rec.Code, rec.Body.String())
	}

	fontRaw, err := os.ReadFile(filepath.Join(pluginRootDir(), "assets", "fonts", "anton.ttf"))
	if err != nil {
		t.Fatalf("read anton.ttf: %v", err)
	}
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, _ := mw.CreateFormFile("file", "myfont.ttf")
	_, _ = fw.Write(fontRaw)
	_ = mw.Close()
	mpReq := httptest.NewRequest(http.MethodPost, "/upload_font", &mpBuf)
	mpReq.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, mpReq)
	if rec.Code != http.StatusOK || p.getMediaService().Fonts().UploadedCount() != 1 {
		t.Fatalf("multipart upload_font failed: %d %s", rec.Code, rec.Body.String())
	}

	// 8. GET /library_items with search query
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodGet, "/library_items?server_id=emby1&library_id=lib1&q=dune", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Dune") || strings.Contains(rec.Body.String(), "Interstellar") {
		t.Fatalf("GET /library_items search failed: %s", rec.Body.String())
	}

	// 9. GET /export_preset & POST /import_preset
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodGet, "/export_preset", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "MediaCoverGenerator") {
		t.Fatalf("GET /export_preset failed: %s", rec.Body.String())
	}

	// 10. P2-16: POST /delete_saved_cover clears stale filename from library_status & /state
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/delete_saved_cover", strings.NewReader(`{"file":"`+hist[0].File+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /delete_saved_cover failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodGet, "/state", nil))
	var afterDel struct {
		Data StatePayload `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &afterDel)
	for _, lv := range afterDel.Data.Libraries {
		if lv.Key == "emby1::lib1" && lv.LatestCoverFile != "" {
			t.Fatalf("expected deleted cover filename cleared from /state, got %q", lv.LatestCoverFile)
		}
	}
}

func TestDashboardAndMCPTools(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	dash := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{Method: http.MethodGet, Action: "/dashboard"})
	if dash.StatusCode != http.StatusOK || !strings.Contains(string(dash.Body), "default_style_label") {
		t.Fatalf("unexpected dashboard response: %s", string(dash.Body))
	}

	mcpStatus := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/mcp/mcg_get_status",
		Body:   []byte(`{"include_history":true}`),
	})
	if mcpStatus.StatusCode != http.StatusOK || !strings.Contains(string(mcpStatus.Body), "styles") {
		t.Fatalf("mcg_get_status failed: %s", string(mcpStatus.Body))
	}

	mcpStyle := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/mcp/mcg_set_style",
		Body:   []byte(`{"style_id":"static_5","library_key":"电影"}`),
	})
	if mcpStyle.StatusCode != http.StatusOK || !strings.Contains(string(mcpStyle.Body), "static_5") {
		t.Fatalf("mcg_set_style failed: %s", string(mcpStyle.Body))
	}
	if got := p.getConfig().LibraryOverrides["emby1::lib1"].StyleID; got != "static_5" {
		t.Fatalf("expected library override static_5, got %q", got)
	}

	mcpMaintain := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/mcp/mcg_maintain",
		Body:   []byte(`{"operation":"rotate_styles","generate":false}`),
	})
	if mcpMaintain.StatusCode != http.StatusOK || !strings.Contains(string(mcpMaintain.Body), "static_6") {
		t.Fatalf("mcg_maintain rotate_styles failed: %s", string(mcpMaintain.Body))
	}
}

// Regression test for P0-01: chat/event authorization bypass prevention.
func TestP001_ChatEventAuthorizationEnforcement(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	cfg := p.getConfig()
	cfg.CoverStyle = "static_1"
	cfg.CoverStyleBase = "static_1"
	cfg.CoverStyleVariant = "static"
	p.setConfigInMemory(cfg)

	// 1. Ordinary web user (IsSuperuser=false) running /update_covers -> DENIED!
	_ = p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventPluginAction,
		Payload: map[string]any{
			"plugin_id": PluginID,
			"command":   "/update_covers",
			"channel":   "web",
			"userid":    "alice",
			"username":  "alice",
			"chat_id":   "alice",
		},
	})
	if p.TaskSnapshot().Running || len(fh.uploads) != 0 {
		t.Fatalf("ordinary web user must NOT start generation")
	}
	if len(fh.messages) != 1 || !strings.Contains(fh.messages[0].Text, "权限不足") {
		t.Fatalf("expected permission-denied reply to ordinary web user, got %+v", fh.messages)
	}

	// 2. Ordinary web user sending plain text "mcg:style:9" via message.action -> IGNORED (not callback_data)!
	_ = p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventMessageAction,
		Payload: map[string]any{
			"channel": "web",
			"user":    "alice",
			"text":    "mcg:style:9",
		},
	})
	if config.StyleNumber(p.getConfig().CoverStyle) != 1 {
		t.Fatalf("plain text web message must NOT change cover style, got %q", p.getConfig().CoverStyle)
	}

	// 3. Unverified Telegram user clicking mcg:style:12 -> DENIED!
	_ = p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventMessageAction,
		Payload: map[string]any{
			"callback_data": "mcg:style:12",
			"channel":       "telegram",
			"chat_id":       "999",
			"userid":        "tg-stranger",
			"username":      "stranger",
			"message_id":    "m-9",
		},
	})
	if config.StyleNumber(p.getConfig().CoverStyle) != 1 {
		t.Fatalf("unverified TG user must NOT change cover style, got %q", p.getConfig().CoverStyle)
	}
	if len(fh.messages) < 2 || !strings.Contains(fh.messages[len(fh.messages)-1].Text, "权限不足") {
		t.Fatalf("expected permission-denied reply for unverified TG user, got %+v", fh.messages)
	}

	// 4. Disabled superuser on web -> DENIED!
	_ = p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventPluginAction,
		Payload: map[string]any{
			"plugin_id": PluginID,
			"command":   "/cover_menu",
			"channel":   "web",
			"userid":    "disabled_admin",
			"username":  "disabled_admin",
			"chat_id":   "disabled_admin",
		},
	})
	if !strings.Contains(fh.messages[len(fh.messages)-1].Text, "权限不足") {
		t.Fatalf("disabled superuser must be denied, got %+v", fh.messages[len(fh.messages)-1])
	}

	// 5. Missing identity or unknown channel -> fail closed!
	_ = p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventMessageAction,
		Payload: map[string]any{
			"callback_data": "mcg:style:10",
			"channel":       "unknown_im",
			"userid":        "admin",
		},
	})
	if config.StyleNumber(p.getConfig().CoverStyle) != 1 {
		t.Fatalf("unknown channel must fail closed, got %q", p.getConfig().CoverStyle)
	}

	// 6. Authorized Telegram approver clicking [PLUGIN]MediaCoverGenerator|mcg:style:16 -> ALLOWED!
	err := p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventMessageAction,
		Payload: map[string]any{
			"callback_data": pluginCallbackPrefix + "mcg:style:16",
			"channel":       "telegram",
			"chat_id":       "123",
			"userid":        "tg-admin",
			"message_id":    "msg-1",
		},
	})
	if err != nil || config.StyleNumber(p.getConfig().CoverStyle) != 16 {
		t.Fatalf("authorized TG admin should switch style to 16, err=%v style=%q", err, p.getConfig().CoverStyle)
	}

	// 7. Authorized Web superuser running /cover_menu -> ALLOWED!
	beforeMsgs := len(fh.messages)
	err = p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventPluginAction,
		Payload: map[string]any{
			"plugin_id": PluginID,
			"command":   "/cover_menu",
			"channel":   "web",
			"userid":    "admin",
			"username":  "admin",
			"chat_id":   "admin",
		},
	})
	if err != nil || len(fh.messages) != beforeMsgs+1 || len(fh.messages[len(fh.messages)-1].Buttons) < 4 {
		t.Fatalf("authorized web superuser should receive interactive menu, err=%v msgs=%+v", err, fh.messages)
	}

	// 8. P2-03: chat style saveConfig failure surfaces error and does NOT report success!
	fh.mu.Lock()
	fh.configSaveErr = errors.New("disk full")
	fh.mu.Unlock()
	beforeEdit := len(fh.editedMsgs)
	err = p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventMessageAction,
		Payload: map[string]any{
			"callback_data": "mcg:style:3",
			"channel":       "telegram",
			"chat_id":       "123",
			"userid":        "tg-admin",
			"message_id":    "msg-1",
		},
	})
	if err == nil {
		t.Fatal("expected error returned when chat style saveConfig fails")
	}
	if len(fh.editedMsgs) != beforeEdit+1 || !strings.Contains(fh.editedMsgs[len(fh.editedMsgs)-1].Text, "保存失败") {
		t.Fatalf("expected failure reply on saveConfig error, got %+v", fh.editedMsgs)
	}
}

// Regression test for P1-01 & P1-02: strict JSON decode, HTTP 405 enforcement, confirmed=true, and clean_cache scope safety.
func TestP101AndP102_StrictJSONMethodsAndCleanCacheScope(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	// Malformed JSON -> HTTP 400 on every mutating proxy endpoint.
	for _, ep := range []string{
		"/config", "/generate_now", "/stop_task", "/set_style", "/clear_library_style",
		"/assign_styles", "/rotate_styles", "/library_override", "/apply_saved_cover",
		"/delete_saved_cover", "/live_preview", "/clean_cache", "/import_preset",
	} {
		rec := httptest.NewRecorder()
		p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{bad-json`)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST %s malformed JSON expected 400, got %d (%s)", ep, rec.Code, rec.Body.String())
		}
	}

	// GET on mutating HandleAction routes -> 405 Method Not Allowed.
	for _, act := range []string{
		"/generate", "/rotate", "/mcp/mcg_set_style", "/mcp/mcg_generate_cover",
		"/mcp/mcg_manage_history", "/mcp/mcg_update_config", "/mcp/mcg_maintain",
	} {
		resp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
			Method: http.MethodGet,
			Action: act,
		})
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("GET action %s expected 405, got %d (%s)", act, resp.StatusCode, string(resp.Body))
		}
		badResp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
			Method: http.MethodPost,
			Action: act,
			Body:   []byte(`{truncated`),
		})
		if badResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST action %s malformed JSON expected 400, got %d (%s)", act, badResp.StatusCode, string(badResp.Body))
		}
	}

	// Seed 1 saved cover + 1 uploaded material.
	_, err := p.getMediaService().Storage().SaveCover(media.HistoryEntry{
		LibraryKey:  "emby1::lib1",
		ServerID:    "emby1",
		LibraryID:   "lib1",
		StyleID:     "static_1",
		ContentType: "image/jpeg",
	}, makeSampleJPEG(320, 180), 10, 128)
	if err != nil {
		t.Fatalf("SaveCover failed: %v", err)
	}
	if _, _, err := p.getMediaService().Storage().SaveMaterial("emby1::lib1", "orig.jpg", makeSampleJPEG(320, 480)); err != nil {
		t.Fatalf("SaveMaterial failed: %v", err)
	}

	// P1-01: POST /clean_cache without confirmed=true -> 400!
	rec := httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/clean_cache", strings.NewReader(`{"scope":"history"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /clean_cache without confirmed=true expected 400, got %d", rec.Code)
	}
	// Empty scope -> 400!
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/clean_cache", strings.NewReader(`{"confirmed":true}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /clean_cache with empty scope expected 400, got %d", rec.Code)
	}

	// P1-02: POST /clean_cache scope=all confirmed=true clears history ONLY, NOT uploaded original materials!
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/clean_cache", strings.NewReader(`{"scope":"all","confirmed":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /clean_cache scope=all failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(p.getMediaService().Storage().ListHistory("", 10)) != 0 {
		t.Fatalf("expected history cleared by scope=all")
	}
	if p.getMediaService().Storage().MaterialCount("emby1::lib1") != 1 {
		t.Fatalf("P1-02 regression: scope=all MUST NOT delete uploaded original materials!")
	}

	// Explicit scope=materials confirmed=true deletes materials.
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/clean_cache", strings.NewReader(`{"scope":"materials","confirmed":true}`)))
	if rec.Code != http.StatusOK || p.getMediaService().Storage().MaterialCount("emby1::lib1") != 0 {
		t.Fatalf("explicit scope=materials should clear uploaded materials: code=%d count=%d", rec.Code, p.getMediaService().Storage().MaterialCount("emby1::lib1"))
	}
}

// Regression test for P1-04: explicit invalid target library must NOT fall back to original or first library.
func TestP104_HistoryApplyStrictTargetResolution(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	entry, err := p.getMediaService().Storage().SaveCover(media.HistoryEntry{
		LibraryKey:  "emby1::lib1",
		ServerID:    "emby1",
		LibraryID:   "lib1",
		StyleID:     "static_1",
		ContentType: "image/jpeg",
	}, makeSampleJPEG(320, 180), 10, 128)
	if err != nil {
		t.Fatalf("SaveCover failed: %v", err)
	}

	// Proxy POST /apply_saved_cover with nonexistent library_key -> 400 and 0 uploads!
	rec := httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/apply_saved_cover", strings.NewReader(`{"file":"`+entry.File+`","library_key":"emby1::does-not-exist"}`)))
	if rec.Code != http.StatusBadRequest || len(fh.uploads) != 0 {
		t.Fatalf("expected 400 and 0 uploads for invalid library_key, got code=%d uploads=%v body=%s", rec.Code, fh.uploads, rec.Body.String())
	}

	// MCP mcg_manage_history apply with unresolved library name -> 400 and 0 uploads!
	resp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/mcp/mcg_manage_history",
		Body:   []byte(`{"operation":"apply","file":"` + entry.File + `","library_key":"不存在的库"}`),
	})
	if resp.StatusCode != http.StatusBadRequest || len(fh.uploads) != 0 {
		t.Fatalf("expected MCP apply with invalid library name to fail with 400, got %d uploads=%v body=%s", resp.StatusCode, fh.uploads, string(resp.Body))
	}

	// Explicit valid target lib2 -> succeeds and uploads ONLY to lib2!
	resp = p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/mcp/mcg_manage_history",
		Body:   []byte(`{"operation":"apply","file":"` + entry.File + `","library_key":"剧集"}`),
	})
	if resp.StatusCode != http.StatusOK || len(fh.uploads) != 1 || fh.uploads[0] != "emby1::lib2" {
		t.Fatalf("expected explicit apply to lib2, got %d uploads=%v body=%s", resp.StatusCode, fh.uploads, string(resp.Body))
	}
}

// Regression test for P1-06: finishing job stays Running until notification completes and cannot cancel its successor.
func TestP106_JobSlotLifecycleAndTaskCancelOwnership(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	cfg := p.getConfig()
	cfg.CoverStyle = "static_1"
	cfg.CoverStyleBase = "static_1"
	cfg.CoverStyleVariant = "static"
	cfg.Notify = true
	p.setConfigInMemory(cfg)

	notifyEntered := make(chan struct{})
	releaseNotify := make(chan struct{})
	var notifyOnce sync.Once
	fh.sendMsgHook = func(req pluginsdk.NotifyMessageRequest) {
		notifyOnce.Do(func() {
			close(notifyEntered)
			<-releaseNotify
		})
	}

	jobA, err := p.StartGenerateJob("test-a", []string{"emby1::lib1"}, false)
	if err != nil {
		t.Fatalf("StartGenerateJob A failed: %v", err)
	}

	select {
	case <-notifyEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for job A notification phase")
	}

	// While Job A is in notification phase, slot MUST remain occupied (Running=true) so Job B cannot collide.
	if !p.TaskSnapshot().Running {
		t.Fatal("P1-06 regression: TaskSnapshot().Running became false before notification completed")
	}
	if _, busyErr := p.StartGenerateJob("test-b", []string{"emby1::lib1"}, false); !errors.Is(busyErr, errJobBusy) {
		t.Fatalf("expected Job B rejected as busy while Job A notifying, got err=%v", busyErr)
	}

	close(releaseNotify)
	deadline := time.Now().Add(5 * time.Second)
	for p.TaskSnapshot().Running && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if p.TaskSnapshot().Running {
		t.Fatal("Job A did not finish after notification released")
	}

	// Now start Job B (blocked during upload), then call finishTaskSlot with Job A's stale jobID:
	// it MUST NOT cancel Job B's context or clear Job B's taskCancel!
	jobBStarted := make(chan struct{})
	releaseJobB := make(chan struct{})
	var bOnce sync.Once
	fh.mu.Lock()
	fh.sendMsgHook = nil
	fh.uploadHook = func(server, libID string) {
		bOnce.Do(func() {
			close(jobBStarted)
			<-releaseJobB
		})
	}
	fh.mu.Unlock()

	jobB, err := p.StartGenerateJob("test-b", []string{"emby1::lib1"}, false)
	if err != nil || jobB.JobID == jobA.JobID {
		t.Fatalf("StartGenerateJob B failed or duplicate ID: jobA=%s jobB=%s err=%v", jobA.JobID, jobB.JobID, err)
	}
	select {
	case <-jobBStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Job B upload")
	}

	// Stale finishTaskSlot for Job A must be a no-op!
	p.finishTaskSlot(jobA.JobID, "stale", "")
	p.taskMu.Lock()
	stillRunning := p.task.Running && p.taskJobID == jobB.JobID && p.taskCancel != nil
	p.taskMu.Unlock()
	if !stillRunning {
		t.Fatal("P1-06 regression: stale jobA finishTaskSlot disturbed jobB!")
	}

	close(releaseJobB)
	deadline = time.Now().Add(5 * time.Second)
	for p.TaskSnapshot().Running && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
}

// Regression test for P1-10: concurrent config updates serialize & retry CAS conflicts without clobbering.
func TestP110_ConfigConcurrencyCASAndFallback(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	// Inject a 412 conflict on the next CAS save -> mutateConfig must retry and succeed!
	fh.mu.Lock()
	fh.conflictNextSave = true
	fh.mu.Unlock()

	rec := httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/set_style", strings.NewReader(`{"style_id":"static_7","library_key":"emby1::lib1"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected CAS conflict retry to succeed, got %d %s", rec.Code, rec.Body.String())
	}

	// Concurrent distinct updates (global blur_size + lib2 override) must both survive!
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		r := httptest.NewRecorder()
		p.ServeProxyHTTP(r, httptest.NewRequest(http.MethodPost, "/config", strings.NewReader(`{"blur_size":12}`)))
		if r.Code != http.StatusOK {
			t.Errorf("concurrent /config failed: %d %s", r.Code, r.Body.String())
		}
	}()
	go func() {
		defer wg.Done()
		r := httptest.NewRecorder()
		p.ServeProxyHTTP(r, httptest.NewRequest(http.MethodPost, "/library_override", strings.NewReader(`{"library_key":"emby1::lib2","override":{"title":"并发测试","locked":true}}`)))
		if r.Code != http.StatusOK {
			t.Errorf("concurrent /library_override failed: %d %s", r.Code, r.Body.String())
		}
	}()
	wg.Wait()

	finalCfg := p.getConfig()
	if finalCfg.BlurSize != 12 || finalCfg.LibraryOverrides["emby1::lib1"].StyleID != "static_7" || finalCfg.LibraryOverrides["emby1::lib2"].Title != "并发测试" {
		t.Fatalf("concurrent updates lost data: %+v", finalCfg)
	}

	// Verify fallback to ConfigSave when host reports ErrUnsupportedCapability for CAS.
	fh.mu.Lock()
	fh.casUnsupported = true
	fh.mu.Unlock()
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/config", strings.NewReader(`{"blur_size":33}`)))
	if rec.Code != http.StatusOK || p.getConfig().BlurSize != 33 {
		t.Fatalf("expected graceful fallback to ConfigSave, got %d blur=%d", rec.Code, p.getConfig().BlurSize)
	}
}

// Regression test for P1-11: strict /import_preset rejects unrelated JSON without resetting config.
func TestP111_ImportPresetRejectsInvalidPayload(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	cfg := p.getConfig()
	cfg.BlurSize = 77
	cfg.LibraryOverrides["emby1::lib1"] = config.LibraryOverride{Title: "保留配置", Locked: true}
	p.setConfigInMemory(cfg)

	for _, body := range []string{
		`{}`,
		`{"hello":"world"}`,
		`{"preset":{"plugin":"Other","config":{"blur_size":10}}}`,
		`{"preset":{"plugin":"MediaCoverGenerator","config":{"unknown_field":1}}}`,
		`[]`,
	} {
		rec := httptest.NewRecorder()
		p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/import_preset", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid preset %s, got %d (%s)", body, rec.Code, rec.Body.String())
		}
	}
	after := p.getConfig()
	if after.BlurSize != 77 || !after.LibraryOverrides["emby1::lib1"].Locked {
		t.Fatalf("invalid preset imports must not reset existing config: %+v", after)
	}
}

// Regression test for P2-01, P2-03: HostCapabilities enforcement and discovery_error surfacing.
func TestP201AndP203_HostCapabilitiesAndDiscoveryError(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	// Disable library media & artwork write capabilities.
	p.hostMu.Lock()
	p.hostCaps.MediaServerLibraryMedia = false
	p.hostCaps.MediaServerArtworkWrite = false
	p.hostMu.Unlock()

	rec := httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodGet, "/library_items?server_id=emby1&library_id=lib1", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 when MediaServerLibraryMedia=false, got %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodGet, "/item_thumb?server_id=emby1&item_id=m1", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 on /item_thumb when MediaServerLibraryMedia=false, got %d", rec.Code)
	}
	if _, err := p.StartGenerateJob("test", nil, false); err == nil {
		t.Fatal("expected StartGenerateJob to fail when MediaServerArtworkWrite=false")
	}

	// P2-03: GET /state surfaces discovery_error when ListMediaServers fails.
	fh.mu.Lock()
	fh.listServersErr = errors.New("emby unreachable")
	fh.mu.Unlock()
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodGet, "/state", nil))
	var stateResp struct {
		Data StatePayload `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &stateResp)
	if !strings.Contains(stateResp.Data.DiscoveryError, "emby unreachable") {
		t.Fatalf("expected discovery_error surfaced in /state, got %+v", stateResp.Data.DiscoveryError)
	}
}

// Regression test for P2-02 (Copilot #8, #9): post-delay resolution, items[], per-library deadlines, busy requeue.
func TestP202_PostDelayResolutionItemsPerLibAndBusyRequeue(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	cfg := p.getConfig()
	cfg.CoverStyle = "static_1"
	cfg.CoverStyleBase = "static_1"
	cfg.CoverStyleVariant = "static"
	p.setConfigInMemory(cfg)

	p.debounceMu.Lock()
	p.debounceRetryDelay = 40 * time.Millisecond
	p.debounceMu.Unlock()

	// 1. media.scraped with BOTH top-level AND items[] must queue both!
	var checkCalls atomic.Int32
	fh.existsHook = func(req pluginsdk.MediaExistsRequest) (*pluginsdk.MediaExistsResponse, error) {
		checkCalls.Add(1)
		if req.Title == "TopMovie" {
			return &pluginsdk.MediaExistsResponse{
				Exists:    true,
				Locations: []pluginsdk.MediaExistsLocation{{ServerID: "emby1", LibraryIDs: []string{"lib1"}}},
			}, nil
		}
		if req.Title == "ItemShow" {
			return &pluginsdk.MediaExistsResponse{
				Exists:    true,
				Locations: []pluginsdk.MediaExistsLocation{{ServerID: "emby1", LibraryIDs: []string{"lib2"}}},
			}, nil
		}
		return &pluginsdk.MediaExistsResponse{Exists: false}, nil
	}

	err := p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventMediaScraped,
		Payload: map[string]any{
			"title": "TopMovie",
			"items": []any{
				map[string]any{"title": "ItemShow", "media_type": "tv"},
			},
		},
	})
	if err != nil {
		t.Fatalf("OnEvent media.scraped failed: %v", err)
	}
	// Post-delay resolution: CheckMediaExists must NOT have been called synchronously inside OnEvent!
	if checkCalls.Load() != 0 {
		t.Fatalf("expected post-delay resolution (0 immediate CheckMediaExists calls), got %d", checkCalls.Load())
	}

	p.debounceMu.Lock()
	queuedCount := len(p.pendingMedia)
	// Fast-forward deadlines so flushDebouncedRegen processes them right now.
	past := time.Now().Add(-time.Second)
	for k, e := range p.pendingMedia {
		e.readyAt = past
		p.pendingMedia[k] = e
	}
	p.debounceMu.Unlock()
	if queuedCount != 2 {
		t.Fatalf("expected both top-level and items[] queued (2), got %d", queuedCount)
	}

	// 2. Simulate busy task slot during flush -> resolved libraries MUST be requeued in pendingLibs!
	_, busyJobID, _, err := p.claimTaskSlot(context.Background(), "occupier")
	if err != nil {
		t.Fatalf("claimTaskSlot failed: %v", err)
	}
	p.flushDebouncedRegen()

	p.debounceMu.Lock()
	_, lib1Requeued := p.pendingLibs["emby1::lib1"]
	_, lib2Requeued := p.pendingLibs["emby1::lib2"]
	hasTimer := p.debounceTimer != nil
	p.debounceMu.Unlock()
	if !lib1Requeued || !lib2Requeued || !hasTimer {
		t.Fatalf("P2-02 regression: busy flush dropped libraries instead of requeuing! lib1=%v lib2=%v timer=%v", lib1Requeued, lib2Requeued, hasTimer)
	}

	// 3. Per-library independent deadlines: sliding lib1 into the future MUST NOT starve due lib2!
	p.finishTaskSlot(busyJobID, "done", "")
	p.debounceMu.Lock()
	p.pendingLibs["emby1::lib1"] = time.Now().Add(time.Hour)
	p.pendingLibs["emby1::lib2"] = time.Now().Add(-time.Second)
	p.debounceMu.Unlock()

	p.flushDebouncedRegen()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		fh.mu.Lock()
		n := len(fh.uploads)
		fh.mu.Unlock()
		if n > 0 && !p.TaskSnapshot().Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	fh.mu.Lock()
	uploadsCopy := append([]string(nil), fh.uploads...)
	fh.mu.Unlock()
	if len(uploadsCopy) != 1 || uploadsCopy[0] != "emby1::lib2" {
		t.Fatalf("expected only due lib2 generated while lib1 stays pending, got uploads=%v", uploadsCopy)
	}
	p.debounceMu.Lock()
	_, lib1StillPending := p.pendingLibs["emby1::lib1"]
	p.debounceMu.Unlock()
	if !lib1StillPending {
		t.Fatal("expected future lib1 to remain pending")
	}

	// Verify Stop clears all pending queues cleanly.
	_ = p.Stop(context.Background())
	p.debounceMu.Lock()
	remMedia := len(p.pendingMedia)
	remLibs := len(p.pendingLibs)
	p.debounceMu.Unlock()
	if remMedia != 0 || remLibs != 0 {
		t.Fatalf("expected Stop to clear debounce queues, got media=%d libs=%d", remMedia, remLibs)
	}
}

// Regression test for P2-17: assign_styles / rotate_styles with generate=true must NOT mutate styles when task slot is busy.
func TestP217_BatchStyleMutationsAtomicWhenBusy(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	cfg := p.getConfig()
	cfg.LibraryOverrides["emby1::lib1"] = config.LibraryOverride{StyleID: "static_2"}
	p.setConfigInMemory(cfg)

	_, jobID, _, err := p.claimTaskSlot(context.Background(), "busy-job")
	if err != nil {
		t.Fatalf("claimTaskSlot failed: %v", err)
	}
	defer p.finishTaskSlot(jobID, "done", "")

	// POST /assign_styles with generate=true -> 409 Conflict AND lib1 remains static_2!
	rec := httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/assign_styles", strings.NewReader(`{"animated":false,"generate":true}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on busy /assign_styles, got %d %s", rec.Code, rec.Body.String())
	}
	if got := p.getConfig().LibraryOverrides["emby1::lib1"].StyleID; got != "static_2" {
		t.Fatalf("P2-17 regression: busy /assign_styles half-mutated style to %q", got)
	}

	// POST /rotate_styles with generate=true -> 409 Conflict AND lib1 remains static_2!
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/rotate_styles", strings.NewReader(`{"generate":true}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on busy /rotate_styles, got %d %s", rec.Code, rec.Body.String())
	}
	if got := p.getConfig().LibraryOverrides["emby1::lib1"].StyleID; got != "static_2" {
		t.Fatalf("P2-17 regression: busy /rotate_styles half-mutated style to %q", got)
	}
}

// Regression test for P1-05: hot Init concurrent with state/discovery reads must be race-free.
func TestP105_HotInitConcurrentRaceFree(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	hostClient := pluginsdk.NewHostClient("/tmp/nonexistent-test.sock", "tok")
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			_, _ = p.Init(context.Background(), hostClient, pluginsdk.InitRequest{
				PluginID: PluginID,
				Reason:   pluginsdk.InitReasonConfigConvergence,
				Config:   map[string]any{"enabled": true, "blur_size": i},
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			svc := p.getMediaService()
			if svc != nil {
				_ = svc.Storage().Stats(128, svc.Fonts())
			}
		}
	}()
	wg.Wait()
}

func TestLibraryOverridePreservesStyleAndContentLength(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	// 1. Set per-library style via POST /set_style
	rec := httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/set_style", strings.NewReader(`{"style_id":"animated_4","library_key":"emby1::lib1"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /set_style failed: %d %s", rec.Code, rec.Body.String())
	}
	if got := p.getConfig().LibraryOverrides["emby1::lib1"].StyleID; got != "animated_4" {
		t.Fatalf("expected StyleID animated_4, got %q", got)
	}

	// 2. Nested POST /library_override WITHOUT style_id MUST preserve animated_4!
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/library_override", strings.NewReader(`{"library_key":"emby1::lib1","override":{"title":"新电影","locked":true}}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /library_override failed: %d %s", rec.Code, rec.Body.String())
	}
	ov := p.getConfig().LibraryOverrides["emby1::lib1"]
	if ov.StyleID != "animated_4" || ov.Title != "新电影" || !ov.Locked {
		t.Fatalf("expected StyleID preserved after override, got %+v", ov)
	}

	// 3. Clearing style still works via POST /clear_library_style
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/clear_library_style", strings.NewReader(`{"library_key":"emby1::lib1"}`)))
	if rec.Code != http.StatusOK || p.getConfig().LibraryOverrides["emby1::lib1"].StyleID != "" {
		t.Fatalf("POST /clear_library_style failed: %d style=%q", rec.Code, p.getConfig().LibraryOverrides["emby1::lib1"].StyleID)
	}

	// 4. POST /config persists zh_font/en_font aliases
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/config", strings.NewReader(`{"zh_font":"smiley.ttf","en_font":"anton.ttf"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /config failed: %d %s", rec.Code, rec.Body.String())
	}
	if cfg := p.getConfig(); cfg.ZHFontPreset != "smiley.ttf" || cfg.ENFontPreset != "anton.ttf" {
		t.Fatalf("expected font aliases persisted via /config, got zh=%q en=%q", cfg.ZHFontPreset, cfg.ENFontPreset)
	}

	// 5. Verify Content-Length header on /example, /item_thumb, and /saved_cover (HEAD & GET)
	for _, path := range []string{"/example?style_id=static_1", "/item_thumb?server_id=emby1&item_id=m1"} {
		rec = httptest.NewRecorder()
		p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodHead, path, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Length") == "" || rec.Header().Get("Content-Length") == "0" {
			t.Fatalf("HEAD %s missing Content-Length: code=%d hdr=%v", path, rec.Code, rec.Header())
		}
	}
	entry, err := p.getMediaService().Storage().SaveCover(media.HistoryEntry{
		LibraryKey:  "emby1::lib1",
		ServerID:    "emby1",
		LibraryID:   "lib1",
		StyleID:     "static_1",
		ContentType: "image/jpeg",
	}, makeSampleJPEG(320, 180), 10, 128)
	if err != nil {
		t.Fatalf("SaveCover failed: %v", err)
	}
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodHead, "/saved_cover?file="+entry.File, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Length") == "" || rec.Header().Get("Content-Length") == "0" {
		t.Fatalf("HEAD /saved_cover missing Content-Length: code=%d hdr=%v", rec.Code, rec.Header())
	}
}

func TestAssignAndRotateAcross16Styles(t *testing.T) {
	fh := newFakeHost()
	libs := make([]pluginsdk.MediaServerLibrary, 18)
	for i := 0; i < 18; i++ {
		libs[i] = pluginsdk.MediaServerLibrary{
			ID:             fmt.Sprintf("lib%d", i+1),
			Name:           fmt.Sprintf("库%d", i+1),
			CollectionType: "movies",
		}
	}
	fh.libraries["emby1"] = libs

	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	anim := false
	cfg, _, err := p.AssignStylesSequential(context.Background(), &anim, nil, false)
	if err != nil {
		t.Fatalf("AssignStylesSequential failed: %v", err)
	}
	if got := cfg.LibraryOverrides["emby1::lib9"].StyleID; got != "static_9" {
		t.Fatalf("expected lib9 -> static_9, got %q", got)
	}
	if got := cfg.LibraryOverrides["emby1::lib16"].StyleID; got != "static_16" {
		t.Fatalf("expected lib16 -> static_16, got %q", got)
	}
	if got := cfg.LibraryOverrides["emby1::lib17"].StyleID; got != "static_1" {
		t.Fatalf("expected lib17 to wrap to static_1, got %q", got)
	}

	// Rotate using custom pool [9, 13, 16]: lib9 -> static_13, lib16 -> static_9.
	rotated, _, err := p.RotateStyles(context.Background(), []string{"emby1::lib9", "emby1::lib16"}, []int{9, 13, 16}, false)
	if err != nil {
		t.Fatalf("RotateStyles failed: %v", err)
	}
	if rotated["emby1::lib9"] != "static_13" || rotated["emby1::lib16"] != "static_9" {
		t.Fatalf("unexpected rotation results: %+v", rotated)
	}
}

func TestHostCapabilitiesNegotiationAndExampleCache(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	resp, err := p.Init(context.Background(), nil, pluginsdk.InitRequest{
		PluginID:    PluginID,
		CoreVersion: "1.0.18",
		DataDir:     t.TempDir(),
		HostFeatures: []string{
			pluginsdk.HostFeatureMediaServerLibraryMedia,
			pluginsdk.HostFeatureMediaServerLibraryArtworkWrite,
		},
		Config: map[string]any{"enabled": true},
	})
	if err != nil || !resp.OK {
		t.Fatalf("Init with host features failed: resp=%+v err=%v", resp, err)
	}
	caps := p.getHostCapabilities()
	if !caps.MediaServerLibraryMedia || !caps.MediaServerArtworkWrite || caps.UIDirectoryPicker || caps.CoreVersion != "1.0.18" {
		t.Fatalf("unexpected negotiated HostCapabilities: %+v", caps)
	}

	// Render style 1 example twice and confirm identical cached JPEG bytes.
	b1, err := p.renderExampleJPEG(context.Background(), 1)
	if err != nil || len(b1) < 100 || b1[0] != 0xFF || b1[1] != 0xD8 {
		t.Fatalf("first renderExampleJPEG(1) failed: len=%d err=%v", len(b1), err)
	}
	b2, err := p.renderExampleJPEG(context.Background(), 1)
	if err != nil || !bytes.Equal(b1, b2) {
		t.Fatalf("cached renderExampleJPEG(1) mismatch: len1=%d len2=%d err=%v", len(b1), len(b2), err)
	}
}

func TestStateEndpointConcurrentTaskWarningsRaceSafe(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	p.taskMu.Lock()
	p.taskJobID = "race-job"
	p.task = TaskState{
		Running:  true,
		JobID:    "race-job",
		Total:    50,
		Warnings: make([]string, 0, 32), // pre-allocated capacity to maximize slice append aliasing risk
	}
	p.taskMu.Unlock()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 32; i++ {
			p.incrementTaskProgress("race-job", true, false, false, "", []string{fmt.Sprintf("warn-%d", i)})
			time.Sleep(time.Millisecond)
		}
	}()

	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				rec := httptest.NewRecorder()
				p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodGet, "/state", nil))
				if rec.Code != http.StatusOK {
					t.Errorf("GET /state failed during concurrent warnings update: %d", rec.Code)
				}
			}
		}()
	}
	wg.Wait()
}

func TestInitSyncsTempDirAndEmptyFFmpeg(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	newTemp := t.TempDir()
	// Force PATH empty and MP_PLUGIN_BIN_FFMPEG unset so detectFFmpegPath() returns "".
	t.Setenv("MP_PLUGIN_BIN_FFMPEG", "")
	t.Setenv("PATH", "")

	p.hostMu.Lock()
	p.ffmpegPath = "/nonexistent/old-ffmpeg"
	p.hostMu.Unlock()

	resp, err := p.Init(context.Background(), nil, pluginsdk.InitRequest{
		PluginID: PluginID,
		DataDir:  t.TempDir(),
		TempDir:  newTemp,
		Config:   map[string]any{"enabled": true},
	})
	if err != nil || !resp.OK {
		t.Fatalf("Init failed: resp=%+v err=%v", resp, err)
	}
	if got := p.getEngine().TempDir(); got != newTemp {
		t.Fatalf("expected engine TempDir=%q after Init, got %q", newTemp, got)
	}
	if got := p.getFFmpegPath(); got != "" {
		t.Fatalf("expected empty ffmpegPath after Init when ffmpeg removed, got %q", got)
	}
}

func TestSaveLibraryStatusesSerializedAndBoundToLifecycle(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)

	for i := 1; i <= 25; i++ {
		p.recordLibResult("emby1::lib1", LibraryRunStatus{
			LastStatus: "ok",
			LastFile:   fmt.Sprintf("cover_%02d.jpg", i),
		})
		p.saveLibraryStatusesAsync()
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p.kvSaveMu.Lock()
		running := p.kvSaveRunning
		pending := p.kvSavePending
		p.kvSaveMu.Unlock()
		if !running && !pending {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	var saved map[string]LibraryRunStatus
	ok, err := fh.KVGet(context.Background(), kvKeyLibraryStatuses, &saved)
	if err != nil || !ok {
		t.Fatalf("expected library statuses persisted in KV, ok=%v err=%v", ok, err)
	}
	if got := saved["emby1::lib1"].LastFile; got != "cover_25.jpg" {
		t.Fatalf("expected latest snapshot cover_25.jpg in KV, got %q", got)
	}

	// Verify Stop cancels lifecycle context so subsequent async saves abort immediately.
	_ = p.Stop(context.Background())
	if p.lifecycleContext().Err() == nil {
		t.Fatal("expected lifecycleContext canceled after Stop")
	}
}

func TestPreviewSampleDownsamplingAndConcurrencyLimit(t *testing.T) {
	fh := newFakeHost()
	dataDir := t.TempDir()
	p := NewForTest(fh, pluginRootDir(), dataDir, nil)
	defer p.Stop(context.Background())

	// Save a large 1600x1200 material image and confirm preview sample downsamples to <= 640px.
	largeJPG := makeSampleJPEG(1600, 1200)
	if _, _, err := p.getMediaService().Storage().SaveMaterial("emby1::lib1", "large.jpg", largeJPG); err != nil {
		t.Fatalf("SaveMaterial failed: %v", err)
	}
	imgs := p.loadPreviewSampleImages(context.Background(), "emby1::lib1")
	if len(imgs) != 1 {
		t.Fatalf("expected 1 preview sample image, got %d", len(imgs))
	}
	b := imgs[0].Bounds()
	if b.Dx() > previewMaxSampleDim || b.Dy() > previewMaxSampleDim {
		t.Fatalf("expected preview sample downsampled to <= %dpx, got %dx%d", previewMaxSampleDim, b.Dx(), b.Dy())
	}

	// Saturate previewSem (2 slots) and verify canceled request fails fast with 408.
	p.previewSem <- struct{}{}
	p.previewSem <- struct{}{}
	defer func() {
		<-p.previewSem
		<-p.previewSem
	}()

	reqCtx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/live_preview", strings.NewReader(`{"style_id":"static_1","title":"测试"}`)).WithContext(reqCtx)
	rec := httptest.NewRecorder()
	p.ServeProxyHTTP(rec, req)
	if rec.Code != http.StatusRequestTimeout {
		t.Fatalf("expected 408 when previewSem saturated and request canceled, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestProxyValidationDashboardRedactionAndChatAuthHardening(t *testing.T) {
	fh := newFakeHost()
	fh.listServersErr = errors.New("dial tcp 10.20.30.40:8096: connection refused")
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	// P2-4: /set_style and /library_override reject malformed library_key.
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/set_style", `{"style_id":"static_1","library_key":"invalid_no_separator"}`},
		{"/library_override", `{"library_key":"invalid_no_separator","override":{"title":"test"}}`},
	} {
		rec := httptest.NewRecorder()
		p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for malformed library_key on %s, got %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}

	// P2-7: /dashboard redacts raw discovery_error so internal IP/port is not leaked to user role.
	dashResp := p.HandleAction(context.Background(), &pluginsdk.ActionRequest{
		Action: "/dashboard",
		Method: http.MethodGet,
	})
	if dashResp == nil || dashResp.StatusCode != http.StatusOK {
		t.Fatalf("/dashboard failed: %+v", dashResp)
	}
	bodyStr := string(dashResp.Body)
	if strings.Contains(bodyStr, "10.20.30.40") || strings.Contains(bodyStr, "8096") {
		t.Fatalf("/dashboard leaked raw discovery_error details: %s", bodyStr)
	}
	if !strings.Contains(bodyStr, "媒体服务器连接或媒体库同步异常") {
		t.Fatalf("/dashboard expected sanitized discovery_error summary, got: %s", bodyStr)
	}

	// P2-1: Non-telegram channel whose source name contains "telegram" must NOT enter Telegram approver branch.
	fh.tgApprovers["admin1"] = true
	if p.isAuthorizedChatAdmin(context.Background(), "wecom", "custom-telegram-bridge", "admin1", "admin1") {
		t.Fatal("expected non-telegram channel with 'telegram' in source to fail closed")
	}
	if !p.isAuthorizedChatAdmin(context.Background(), "telegram", "tg-bot", "admin1", "") {
		t.Fatal("expected explicit telegram channel with approved user to succeed")
	}

	// P2-1: Unauthorized chat callbacks are throttled to avoid reply flooding.
	fh.mu.Lock()
	beforeMsgs := len(fh.messages)
	fh.mu.Unlock()
	for i := 0; i < 5; i++ {
		_ = p.OnEvent(context.Background(), pluginsdk.PluginEvent{
			Type: pluginsdk.EventMessageAction,
			Payload: map[string]any{
				"channel":       "telegram",
				"chat_id":       "chat-flood",
				"userid":        "intruder-1",
				"callback_data": "[PLUGIN]MediaCoverGenerator|mcg:update_all",
			},
		})
	}
	fh.mu.Lock()
	sentDelta := len(fh.messages) - beforeMsgs
	fh.mu.Unlock()
	if sentDelta != 1 {
		t.Fatalf("expected unauthorized callback replies to be throttled to 1, got %d", sentDelta)
	}
}
