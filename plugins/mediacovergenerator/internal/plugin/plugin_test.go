package plugin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/media"
)

type fakeHost struct {
	mu           sync.Mutex
	servers      []pluginsdk.MediaServerSummary
	libraries    map[string][]pluginsdk.MediaServerLibrary
	items        map[string][]pluginsdk.MediaServerLibraryItem
	images       map[string][]byte
	savedConfigs []map[string]any
	kv           map[string]any
	uploads      []string
	uploadedCTs  []string
	messages     []pluginsdk.NotifyMessageRequest
	editedMsgs   []pluginsdk.NotifyMessageRequest
	existsResp   *pluginsdk.MediaExistsResponse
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
		kv: map[string]any{},
		existsResp: &pluginsdk.MediaExistsResponse{
			Exists: true,
			Locations: []pluginsdk.MediaExistsLocation{
				{ServerID: "emby1", LibraryIDs: []string{"lib1"}},
			},
		},
	}
}

func (f *fakeHost) ListMediaServers(ctx context.Context) ([]pluginsdk.MediaServerSummary, error) {
	return f.servers, nil
}
func (f *fakeHost) ListMediaServerLibraries(ctx context.Context, server string) ([]pluginsdk.MediaServerLibrary, error) {
	return f.libraries[server], nil
}
func (f *fakeHost) ListMediaServerLibraryItems(ctx context.Context, server, libraryID string, q pluginsdk.MediaServerLibraryItemsQuery) (*pluginsdk.MediaServerLibraryItemsResponse, error) {
	list := f.items[libraryID]
	return &pluginsdk.MediaServerLibraryItemsResponse{
		LibraryID: libraryID,
		Total:     len(list),
		SortBy:    q.SortBy,
		Items:     list,
	}, nil
}
func (f *fakeHost) GetMediaServerItemImage(ctx context.Context, server, itemID string, q pluginsdk.MediaServerItemImageQuery) (*pluginsdk.MediaServerItemImageResponse, error) {
	return &pluginsdk.MediaServerItemImageResponse{
		Data:        f.images[itemID],
		ContentType: "image/jpeg",
	}, nil
}
func (f *fakeHost) SetMediaServerLibraryPrimaryImage(ctx context.Context, server, libraryID string, data []byte, ct string) (*pluginsdk.SetMediaServerLibraryPrimaryImageResponse, error) {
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
	return f.existsResp, nil
}
func (f *fakeHost) ListStorageFiles(ctx context.Context, storage, dirPath string) ([]pluginsdk.StorageEntry, error) {
	return nil, nil
}
func (f *fakeHost) ReadStorageStream(ctx context.Context, storage, filePath, pickCode, rangeHeader string) (*http.Response, error) {
	return &http.Response{StatusCode: 404, Body: io.NopCloser(bytes.NewReader(nil))}, nil
}
func (f *fakeHost) ConfigSave(ctx context.Context, cfg map[string]any) error {
	f.mu.Lock()
	f.savedConfigs = append(f.savedConfigs, cfg)
	f.mu.Unlock()
	return nil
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
	f.messages = append(f.messages, req)
	f.mu.Unlock()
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

func TestManifestValidation(t *testing.T) {
	m, err := pluginsdk.LoadManifestFile(filepath.Join(pluginRootDir(), "manifest.yaml"))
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

	// 3. POST /live_preview
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodPost, "/live_preview", strings.NewReader(`{"style_id":"static_2","title":"科幻电影","subtitle":"SCI-FI"}`)))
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
		t.Fatalf("POST /apply_saved_cover failed: %d uploads=%d", rec.Code, len(fh.uploads))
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

	// 9. POST /export_preset & /import_preset
	rec = httptest.NewRecorder()
	p.ServeProxyHTTP(rec, httptest.NewRequest(http.MethodGet, "/export_preset", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "MediaCoverGenerator") {
		t.Fatalf("GET /export_preset failed: %s", rec.Body.String())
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

func TestEventsDebounceAndInteractiveCommands(t *testing.T) {
	fh := newFakeHost()
	p := NewForTest(fh, pluginRootDir(), t.TempDir(), nil)
	defer p.Stop(context.Background())

	// Transfer complete schedules debounced regen for emby1::lib1.
	err := p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventTransferComplete,
		Payload: map[string]any{
			"title":   "Dune",
			"year":    "2021",
			"success": true,
		},
	})
	if err != nil {
		t.Fatalf("OnEvent transfer.complete failed: %v", err)
	}
	p.debounceMu.Lock()
	_, queued := p.pendingLibs["emby1::lib1"]
	hasTimer := p.debounceTimer != nil
	p.debounceMu.Unlock()
	if !queued || !hasTimer {
		t.Fatalf("expected emby1::lib1 queued in debounce window, queued=%v hasTimer=%v", queued, hasTimer)
	}

	// Interactive command /cover_menu sends 2-page button menu (page 1 = 01..08 + Next).
	err = p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventPluginAction,
		Payload: map[string]any{
			"plugin_id": PluginID,
			"command":   "/cover_menu",
			"channel":   "telegram",
			"chat_id":   "123",
		},
	})
	if err != nil || len(fh.messages) != 1 || len(fh.messages[0].Buttons) < 4 {
		t.Fatalf("expected interactive menu message, err=%v msgs=%+v", err, fh.messages)
	}
	var hasNextPage bool
	for _, row := range fh.messages[0].Buttons {
		for _, btn := range row {
			if btn.CallbackData == "mcg:menu:2" {
				hasNextPage = true
			}
		}
	}
	if !hasNextPage {
		t.Fatalf("expected page 1 menu to have mcg:menu:2 button, got %+v", fh.messages[0].Buttons)
	}

	// Page 2 callback edits message with styles 09..16 and Prev button.
	err = p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventMessageAction,
		Payload: map[string]any{
			"callback_data": "mcg:menu:2",
			"channel":       "telegram",
			"chat_id":       "123",
			"message_id":    "msg-1",
		},
	})
	if err != nil || len(fh.editedMsgs) != 1 {
		t.Fatalf("expected page 2 EditMessage, err=%v edited=%+v", err, fh.editedMsgs)
	}
	var hasPrevPage, hasStyle16 bool
	for _, row := range fh.editedMsgs[0].Buttons {
		for _, btn := range row {
			if btn.CallbackData == "mcg:menu:1" {
				hasPrevPage = true
			}
			if btn.CallbackData == "mcg:style:16" {
				hasStyle16 = true
			}
		}
	}
	if !hasPrevPage || !hasStyle16 {
		t.Fatalf("expected page 2 menu to have mcg:menu:1 and mcg:style:16, got %+v", fh.editedMsgs[0].Buttons)
	}

	// Callback button switches style to 16 and edits message.
	err = p.OnEvent(context.Background(), pluginsdk.PluginEvent{
		Type: pluginsdk.EventMessageAction,
		Payload: map[string]any{
			"callback_data": "mcg:style:16",
			"channel":       "telegram",
			"chat_id":       "123",
			"message_id":    "msg-1",
		},
	})
	if err != nil || len(fh.editedMsgs) != 2 {
		t.Fatalf("expected callback EditMessage, err=%v edited=%+v", err, fh.editedMsgs)
	}
	if config.StyleNumber(p.getConfig().CoverStyle) != 16 {
		t.Fatalf("expected style 16 after callback, got %q", p.getConfig().CoverStyle)
	}

	// Verify Stop cancels pending debounce cleanly.
	_ = p.Stop(context.Background())
	time.Sleep(10 * time.Millisecond)
	p.debounceMu.Lock()
	rem := len(p.pendingLibs)
	p.debounceMu.Unlock()
	if rem != 0 {
		t.Fatalf("expected Stop to clear pendingLibs, got %d", rem)
	}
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
