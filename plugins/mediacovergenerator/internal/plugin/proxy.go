package plugin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/media"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/render"
)

// LibraryView is the enriched library card payload returned by GET /state.
type LibraryView struct {
	Key               string                 `json:"key"`
	ServerID          string                 `json:"server_id"`
	ServerName        string                 `json:"server_name"`
	ServerType        string                 `json:"server_type"`
	LibraryID         string                 `json:"library_id"`
	Name              string                 `json:"name"`
	CollectionType    string                 `json:"collection_type"`
	EffectiveStyle    string                 `json:"effective_style"`
	EffectiveAnimated bool                   `json:"effective_animated"`
	CustomStyle       string                 `json:"custom_style,omitempty"`
	Locked            bool                   `json:"locked"`
	Title             string                 `json:"title"`
	Subtitle          string                 `json:"subtitle"`
	TitleColor        string                 `json:"title_color,omitempty"`
	LatestCoverFile   string                 `json:"latest_cover_file,omitempty"`
	LastStatus        string                 `json:"last_status,omitempty"`
	LastError         string                 `json:"last_error,omitempty"`
	LastWarning       string                 `json:"last_warning,omitempty"`
	LastUpdated       string                 `json:"last_updated,omitempty"`
	MaterialCount     int                    `json:"material_count"`
	Override          config.LibraryOverride `json:"override"`
}

// StatePayload is the full state snapshot returned by GET /state (supporting both #12 & #13 keys).
type StatePayload struct {
	Config           config.Config                  `json:"config"`
	Styles           []render.StyleSpec             `json:"styles"`
	Servers          []pluginsdk.MediaServerSummary `json:"servers"`
	Libraries        []LibraryView                  `json:"libraries"`
	DiscoveryError   string                         `json:"discovery_error,omitempty"`
	History          []media.HistoryEntry           `json:"history"`
	SavedCovers      []media.HistoryEntry           `json:"saved_covers"`
	Fonts            media.FontInventory            `json:"fonts"`
	Capabilities     render.EngineCapabilities      `json:"capabilities"`
	HostCapabilities HostCapabilities               `json:"host_capabilities"`
	Cache            media.CacheStats               `json:"cache"`
	Storage          media.CacheStats               `json:"storage"`
	Task             TaskState                      `json:"task"`
	BuiltinSubtitles map[string]string              `json:"builtin_subtitles"`
}

type materialSaverWithLimit interface {
	SaveMaterialWithLimit(libraryKey, filename string, data []byte, maxCacheMB int) (string, int, error)
}

type fontSaverWithLimit interface {
	SaveUploadedFontWithLimit(filename string, data []byte, maxCacheMB int) (media.FontOption, error)
}

// ServeProxyHTTP handles all /_proxy/* HTTP requests from the Bridge v2 Workshop UI.
func (p *Plugin) ServeProxyHTTP(w http.ResponseWriter, r *http.Request) {
	path := "/" + strings.TrimPrefix(strings.TrimSpace(r.URL.Path), "/")

	switch path {
	case "/state":
		if r.Method != http.MethodGet {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyState(w, r)
	case "/task_state":
		if r.Method != http.MethodGet {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeProxyOK(w, p.TaskSnapshot(), "")
	case "/config":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxySaveConfig(w, r)
	case "/generate_now":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyGenerateNow(w, r)
	case "/stop_task":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var body map[string]any
		if err := decodeProxyJSON(r, 64<<10, &body, true); err != nil {
			writeProxyError(w, http.StatusBadRequest, "请求参数 JSON 无效: "+err.Error())
			return
		}
		writeProxyOK(w, p.StopTask(), "已请求停止任务")
	case "/set_style":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxySetStyle(w, r)
	case "/clear_library_style":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyClearLibraryStyle(w, r)
	case "/assign_styles":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyAssignStyles(w, r)
	case "/rotate_styles":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyRotateStyles(w, r)
	case "/library_override":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyLibraryOverride(w, r)
	case "/library_items":
		if r.Method != http.MethodGet {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyLibraryItems(w, r)
	case "/item_thumb":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyItemThumb(w, r)
	case "/example":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyExample(w, r)
	case "/saved_cover":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxySavedCover(w, r)
	case "/apply_saved_cover":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyApplySavedCover(w, r)
	case "/delete_saved_cover":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyDeleteSavedCover(w, r)
	case "/upload_material":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyUploadMaterial(w, r)
	case "/upload_font":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyUploadFont(w, r)
	case "/live_preview":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyLivePreview(w, r)
	case "/clean_cache":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyCleanCache(w, r)
	case "/export_preset":
		if r.Method != http.MethodGet {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		bundle := p.getConfig().ExportPreset()
		writeProxyOK(w, bundle, "")
	case "/import_preset":
		if r.Method != http.MethodPost {
			writeProxyError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p.handleProxyImportPreset(w, r)
	default:
		writeProxyError(w, http.StatusNotFound, "unknown proxy endpoint: "+path)
	}
}

func (p *Plugin) buildStatePayload(ctx context.Context, includeHistory bool) StatePayload {
	cfg := p.getConfig()
	svc := p.getMediaService()
	engine := p.getEngine()

	servers := []pluginsdk.MediaServerSummary{}
	discovered := []media.DiscoveredLibrary{}
	discoveryErr := ""
	if svc != nil {
		srvs, libs, err := svc.DiscoverServersAndLibraries(ctx, nil, nil)
		if srvs != nil {
			servers = srvs
		}
		if libs != nil {
			discovered = libs
		}
		if err != nil {
			discoveryErr = err.Error()
		}
	}

	p.taskMu.Lock()
	statusCopy := make(map[string]LibraryRunStatus, len(p.libStatus))
	for k, v := range p.libStatus {
		statusCopy[k] = v
	}
	taskSnap := cloneTaskState(p.task)
	p.taskMu.Unlock()

	libViews := make([]LibraryView, 0, len(discovered))
	for _, lib := range discovered {
		ov := cfg.LibraryOverrides[lib.Key]
		effStyle, effAnim := resolveEffectiveStyle(cfg, ov)
		title, sub, colorHex := config.ResolveLibraryTitle(lib.Name, lib.CollectionType, &ov)
		runSt := statusCopy[lib.Key]
		latestFile := ""
		matCount := 0
		if svc != nil && svc.Storage() != nil {
			if latest, ok := svc.Storage().LatestCoverForLibrary(lib.Key); ok {
				latestFile = latest.File
			} else if runSt.LastFile != "" {
				if _, ok := svc.Storage().FindHistoryEntry(runSt.LastFile); ok {
					latestFile = runSt.LastFile
				}
			}
			matCount = svc.Storage().MaterialCount(lib.Key)
		}
		libViews = append(libViews, LibraryView{
			Key:               lib.Key,
			ServerID:          lib.ServerID,
			ServerName:        lib.ServerName,
			ServerType:        lib.ServerType,
			LibraryID:         lib.LibraryID,
			Name:              lib.Name,
			CollectionType:    lib.CollectionType,
			EffectiveStyle:    effStyle,
			EffectiveAnimated: effAnim,
			CustomStyle:       ov.StyleID,
			Locked:            ov.Locked,
			Title:             title,
			Subtitle:          sub,
			TitleColor:        colorHex,
			LatestCoverFile:   latestFile,
			LastStatus:        runSt.LastStatus,
			LastError:         runSt.LastError,
			LastWarning:       runSt.LastWarning,
			LastUpdated:       runSt.LastUpdated,
			MaterialCount:     matCount,
			Override:          ov,
		})
	}

	history := []media.HistoryEntry{}
	var cacheStats media.CacheStats
	var fonts media.FontInventory
	if svc != nil {
		if svc.Fonts() != nil {
			fonts = svc.Fonts().ListFonts()
		}
		if svc.Storage() != nil {
			if includeHistory {
				history = svc.Storage().ListHistory("", cfg.CoversPageHistoryLimit)
			}
			cacheStats = svc.Storage().Stats(cfg.MaxCacheMB, svc.Fonts())
		}
	}

	var caps render.EngineCapabilities
	if engine != nil {
		caps = engine.Capabilities(ctx)
	}

	return StatePayload{
		Config:           cfg,
		Styles:           render.Catalog(),
		Servers:          servers,
		Libraries:        libViews,
		DiscoveryError:   discoveryErr,
		History:          history,
		SavedCovers:      history,
		Fonts:            fonts,
		Capabilities:     caps,
		HostCapabilities: p.getHostCapabilities(),
		Cache:            cacheStats,
		Storage:          cacheStats,
		Task:             taskSnap,
		BuiltinSubtitles: config.BuiltinSubtitles(),
	}
}

func (p *Plugin) handleProxyState(w http.ResponseWriter, r *http.Request) {
	writeProxyOK(w, p.buildStatePayload(r.Context(), true), "")
}

func (p *Plugin) handleProxySaveConfig(w http.ResponseWriter, r *http.Request) {
	raw, err := readBoundedBody(r, 4<<20)
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, err.Error())
		return
	}
	patch, err := decodeJSONMap(raw)
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, "配置 JSON 格式无效: "+err.Error())
		return
	}
	cfg, err := p.mutateConfig(r.Context(), func(c *config.Config) error {
		return c.ApplyPatch(patch)
	})
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeProxyOK(w, cfg, "配置已保存")
}

func (p *Plugin) handleProxyGenerateNow(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Library     string   `json:"library"`
		LibraryKey  string   `json:"library_key"`
		LibraryKeys []string `json:"library_keys"`
		Force       bool     `json:"force"`
	}
	if err := decodeProxyJSON(r, 1<<20, &body, true); err != nil {
		writeProxyError(w, http.StatusBadRequest, "请求参数 JSON 无效: "+err.Error())
		return
	}
	keys := append([]string(nil), body.LibraryKeys...)
	if k := firstNonEmpty(body.LibraryKey, body.Library); k != "" {
		keys = append(keys, k)
	}
	st, err := p.StartGenerateJob("manual", keys, body.Force)
	if err != nil {
		if errors.Is(err, errJobBusy) {
			writeProxyErrorWithData(w, http.StatusConflict, err.Error(), st)
			return
		}
		writeProxyFail(w, err.Error(), st)
		return
	}
	writeProxyOK(w, st, "已启动封面生成任务")
}

func (p *Plugin) handleProxySetStyle(w http.ResponseWriter, r *http.Request) {
	var body struct {
		StyleID    string `json:"style_id"`
		Style      string `json:"style"`
		Animated   *bool  `json:"animated"`
		LibraryKey string `json:"library_key"`
		Library    string `json:"library"`
	}
	if err := decodeProxyJSON(r, 1<<20, &body, false); err != nil {
		writeProxyError(w, http.StatusBadRequest, "参数无效: "+err.Error())
		return
	}
	rawStyle := firstNonEmpty(body.StyleID, body.Style)
	libKey := firstNonEmpty(body.LibraryKey, body.Library)
	if libKey != "" {
		if _, _, ok := config.ParseLibraryKey(libKey); !ok {
			writeProxyError(w, http.StatusBadRequest, "无效的 library_key 格式（应为 server_id::library_id）")
			return
		}
	}

	cfg, err := p.mutateConfig(r.Context(), func(c *config.Config) error {
		defAnim := c.CoverStyleVariant == "animated"
		if body.Animated != nil {
			defAnim = *body.Animated
		}
		normStyle, baseID, anim, ok := config.ParseStyleID(rawStyle, defAnim)
		if !ok {
			return errors.New("无效的风格编号（仅支持 01-16）")
		}
		if body.Animated != nil {
			anim = *body.Animated
			normStyle = render.NormalizeStyleID(baseID, anim)
		}
		if libKey == "" {
			c.CoverStyle = normStyle
			c.CoverStyleBase = baseID
			if anim {
				c.CoverStyleVariant = "animated"
			} else {
				c.CoverStyleVariant = "static"
			}
		} else {
			ov := c.LibraryOverrides[libKey]
			ov.StyleID = normStyle
			ov.Normalize()
			c.LibraryOverrides[libKey] = ov
		}
		return nil
	})
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeProxyOK(w, cfg, "风格已更新")
}

func (p *Plugin) handleProxyClearLibraryStyle(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LibraryKey string `json:"library_key"`
		Library    string `json:"library"`
	}
	if err := decodeProxyJSON(r, 1<<20, &body, false); err != nil {
		writeProxyError(w, http.StatusBadRequest, "参数无效: "+err.Error())
		return
	}
	libKey := firstNonEmpty(body.LibraryKey, body.Library)
	if libKey == "" {
		writeProxyError(w, http.StatusBadRequest, "library_key 不能为空")
		return
	}
	cfg, err := p.mutateConfig(r.Context(), func(c *config.Config) error {
		if ov, ok := c.LibraryOverrides[libKey]; ok {
			ov.StyleID = ""
			ov.Normalize()
			c.LibraryOverrides[libKey] = ov
		}
		return nil
	})
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeProxyOK(w, cfg, "已恢复继承全局默认风格")
}

func (p *Plugin) handleProxyAssignStyles(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Animated    *bool    `json:"animated"`
		Generate    bool     `json:"generate"`
		LibraryKeys []string `json:"library_keys"`
	}
	if err := decodeProxyJSON(r, 1<<20, &body, true); err != nil {
		writeProxyError(w, http.StatusBadRequest, "请求参数 JSON 无效: "+err.Error())
		return
	}
	cfg, st, err := p.AssignStylesSequential(r.Context(), body.Animated, body.LibraryKeys, body.Generate)
	if err != nil {
		if errors.Is(err, errJobBusy) {
			writeProxyErrorWithData(w, http.StatusConflict, err.Error(), map[string]any{"config": cfg, "task": st})
			return
		}
		writeProxyFail(w, err.Error(), map[string]any{"config": cfg, "task": st})
		return
	}
	writeProxyOK(w, map[string]any{"config": cfg, "task": st}, "已顺序分配 01-16 风格")
}

func (p *Plugin) handleProxyRotateStyles(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Generate     bool     `json:"generate"`
		LibraryKeys  []string `json:"library_keys"`
		RotateStyles []int    `json:"rotate_styles"`
	}
	if err := decodeProxyJSON(r, 1<<20, &body, true); err != nil {
		writeProxyError(w, http.StatusBadRequest, "请求参数 JSON 无效: "+err.Error())
		return
	}
	rotated, st, err := p.RotateStyles(r.Context(), body.LibraryKeys, body.RotateStyles, body.Generate)
	if err != nil {
		if errors.Is(err, errJobBusy) {
			writeProxyErrorWithData(w, http.StatusConflict, err.Error(), map[string]any{"rotated": rotated, "task": st})
			return
		}
		writeProxyFail(w, err.Error(), map[string]any{"rotated": rotated, "task": st})
		return
	}
	writeProxyOK(w, map[string]any{"rotated": rotated, "task": st}, fmt.Sprintf("已轮换 %d 个媒体库风格", len(rotated)))
}

func (p *Plugin) handleProxyLibraryOverride(w http.ResponseWriter, r *http.Request) {
	raw, err := readBoundedBody(r, 2<<20)
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, err.Error())
		return
	}
	var wrapper struct {
		LibraryKey string                  `json:"library_key"`
		Library    string                  `json:"library"`
		Override   *config.LibraryOverride `json:"override"`
	}
	if err := decodeStrictJSONBytes(raw, &wrapper, false); err != nil {
		writeProxyError(w, http.StatusBadRequest, "参数 JSON 无效: "+err.Error())
		return
	}
	libKey := firstNonEmpty(wrapper.LibraryKey, wrapper.Library)
	if libKey == "" {
		writeProxyError(w, http.StatusBadRequest, "library_key 不能为空")
		return
	}
	if _, _, ok := config.ParseLibraryKey(libKey); !ok {
		writeProxyError(w, http.StatusBadRequest, "无效的 library_key 格式（应为 server_id::library_id）")
		return
	}

	cfg, err := p.mutateConfig(r.Context(), func(c *config.Config) error {
		existing := c.LibraryOverrides[libKey]
		var ov config.LibraryOverride
		if wrapper.Override != nil {
			ov = *wrapper.Override
		} else {
			// Flat format (#12): unmarshal directly into LibraryOverride on top of existing override.
			ov = existing
			if err := json.Unmarshal(raw, &ov); err != nil {
				return fmt.Errorf("覆盖配置解析失败: %w", err)
			}
		}
		// Preserve existing per-library custom StyleID when omitted (clearing style uses /clear_library_style).
		if strings.TrimSpace(ov.StyleID) == "" && strings.TrimSpace(existing.StyleID) != "" {
			ov.StyleID = existing.StyleID
		}
		ov.Normalize()
		c.LibraryOverrides[libKey] = ov
		return nil
	})
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeProxyOK(w, cfg, "媒体库配置已保存")
}

func (p *Plugin) handleProxyLibraryItems(w http.ResponseWriter, r *http.Request) {
	if !p.getHostCapabilities().MediaServerLibraryMedia {
		writeProxyError(w, http.StatusNotImplemented, "当前宿主版本不支持读取媒体库条目（缺少 mediaserver.library_media.v1），请升级 MoviePilot-Neo 核心")
		return
	}
	q := r.URL.Query()
	serverID := strings.TrimSpace(q.Get("server_id"))
	libraryID := strings.TrimSpace(q.Get("library_id"))
	if key := strings.TrimSpace(firstNonEmpty(q.Get("library_key"), q.Get("library"))); key != "" && (serverID == "" || libraryID == "") {
		if s, l, ok := config.ParseLibraryKey(key); ok {
			serverID, libraryID = s, l
		}
	}
	if serverID == "" || libraryID == "" {
		writeProxyError(w, http.StatusBadRequest, "server_id 与 library_id 不能为空")
		return
	}
	start, _ := strconv.Atoi(q.Get("start"))
	if start < 0 {
		start = 0
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 60
	}
	search := strings.TrimSpace(q.Get("q"))
	sortBy := strings.TrimSpace(q.Get("sort_by"))
	colType := strings.TrimSpace(q.Get("collection_type"))

	svc := p.getMediaService()
	resp, err := svc.ListLibraryItems(r.Context(), serverID, libraryID, colType, sortBy, search, start, limit)
	if err != nil {
		writeProxyFail(w, err.Error(), nil)
		return
	}

	cfg := p.getConfig()
	ov := cfg.LibraryOverrides[config.LibraryKey(serverID, libraryID)]
	pinned := make(map[string]bool, len(ov.PinnedItems))
	for _, it := range ov.PinnedItems {
		pinned[it.ID] = true
	}
	excluded := make(map[string]bool, len(ov.ExcludedItems))
	for _, it := range ov.ExcludedItems {
		excluded[it.ID] = true
	}

	type annotatedItem struct {
		pluginsdk.MediaServerLibraryItem
		Pinned   bool `json:"pinned"`
		Excluded bool `json:"excluded"`
	}
	items := make([]annotatedItem, 0, len(resp.Items))
	for _, it := range resp.Items {
		items = append(items, annotatedItem{
			MediaServerLibraryItem: it,
			Pinned:                 pinned[it.ID],
			Excluded:               excluded[it.ID],
		})
	}
	writeProxyOK(w, map[string]any{
		"library_id": resp.LibraryID,
		"total":      resp.Total,
		"start":      start,
		"limit":      limit,
		"sort_by":    resp.SortBy,
		"items":      items,
	}, "")
}

func (p *Plugin) handleProxyItemThumb(w http.ResponseWriter, r *http.Request) {
	if !p.getHostCapabilities().MediaServerLibraryMedia {
		writeProxyError(w, http.StatusNotImplemented, "当前宿主版本不支持读取媒体库缩略图（缺少 mediaserver.library_media.v1）")
		return
	}
	q := r.URL.Query()
	serverID := strings.TrimSpace(q.Get("server_id"))
	itemID := strings.TrimSpace(q.Get("item_id"))
	if serverID == "" || itemID == "" {
		writeProxyError(w, http.StatusBadRequest, "server_id 与 item_id 不能为空")
		return
	}
	imgType := firstNonEmpty(q.Get("type"), "Primary")
	tag := strings.TrimSpace(q.Get("tag"))
	maxWidth, _ := strconv.Atoi(q.Get("max_width"))
	if maxWidth <= 0 {
		maxWidth = 320
	}
	resp, err := p.getMediaService().FetchItemImage(r.Context(), serverID, itemID, imgType, tag, maxWidth)
	if err != nil {
		writeProxyError(w, http.StatusBadGateway, err.Error())
		return
	}
	ct := resp.ContentType
	if ct == "" {
		ct = media.DetectRasterMIME(resp.Data)
	}
	if ct == "" {
		ct = "image/jpeg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(resp.Data)))
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(resp.Data)
	}
}

func (p *Plugin) handleProxyExample(w http.ResponseWriter, r *http.Request) {
	rawStyle := firstNonEmpty(r.URL.Query().Get("style_id"), r.URL.Query().Get("style"), "static_1")
	num := config.StyleNumber(rawStyle)
	data, err := p.renderExampleJPEG(r.Context(), num)
	if err != nil {
		writeProxyError(w, http.StatusInternalServerError, "生成示例图失败: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (p *Plugin) handleProxySavedCover(w http.ResponseWriter, r *http.Request) {
	file := strings.TrimSpace(r.URL.Query().Get("file"))
	if file == "" {
		writeProxyError(w, http.StatusBadRequest, "file 不能为空")
		return
	}
	data, ct, err := p.getMediaService().Storage().ReadSavedCover(file)
	if err != nil {
		writeProxyError(w, http.StatusNotFound, "历史封面不存在")
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (p *Plugin) handleProxyApplySavedCover(w http.ResponseWriter, r *http.Request) {
	var body struct {
		File       string `json:"file"`
		ServerID   string `json:"server_id"`
		LibraryID  string `json:"library_id"`
		LibraryKey string `json:"library_key"`
		Library    string `json:"library"`
	}
	if err := decodeProxyJSON(r, 1<<20, &body, false); err != nil {
		writeProxyError(w, http.StatusBadRequest, "参数无效: "+err.Error())
		return
	}
	if strings.TrimSpace(body.File) == "" {
		writeProxyError(w, http.StatusBadRequest, "file 不能为空")
		return
	}
	if err := p.ApplySavedCover(r.Context(), body.File, body.ServerID, body.LibraryID, firstNonEmpty(body.LibraryKey, body.Library)); err != nil {
		if errors.Is(err, errInvalidTargetLibrary) {
			writeProxyError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeProxyFail(w, err.Error(), nil)
		return
	}
	writeProxyOK(w, map[string]any{"file": body.File}, "已重新应用封面到媒体库")
}

func (p *Plugin) handleProxyDeleteSavedCover(w http.ResponseWriter, r *http.Request) {
	var body struct {
		File string `json:"file"`
	}
	if err := decodeProxyJSON(r, 1<<20, &body, false); err != nil {
		writeProxyError(w, http.StatusBadRequest, "参数无效: "+err.Error())
		return
	}
	if strings.TrimSpace(body.File) == "" {
		writeProxyError(w, http.StatusBadRequest, "file 不能为空")
		return
	}
	if err := p.getMediaService().Storage().DeleteSavedCover(body.File); err != nil {
		writeProxyFail(w, err.Error(), nil)
		return
	}
	p.clearDeletedCoverFromStatus(body.File)
	writeProxyOK(w, map[string]any{"deleted": body.File}, "历史封面已删除")
}

func (p *Plugin) handleProxyUploadMaterial(w http.ResponseWriter, r *http.Request) {
	libKey, filename, data, err := extractUploadedFile(r, media.MaxMaterialFileBytes)
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, err.Error())
		return
	}
	st := p.getMediaService().Storage()
	maxMB := p.getConfig().MaxCacheMB
	var (
		savedName string
		count     int
	)
	if saver, ok := any(st).(materialSaverWithLimit); ok {
		savedName, count, err = saver.SaveMaterialWithLimit(libKey, filename, data, maxMB)
	} else {
		savedName, count, err = st.SaveMaterial(libKey, filename, data)
	}
	if err != nil {
		writeProxyFail(w, err.Error(), nil)
		return
	}
	writeProxyOK(w, map[string]any{
		"library_key": libKey,
		"filename":    savedName,
		"count":       count,
	}, "素材已上传")
}

func (p *Plugin) handleProxyUploadFont(w http.ResponseWriter, r *http.Request) {
	_, filename, data, err := extractUploadedFile(r, media.MaxFontFileBytes)
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, err.Error())
		return
	}
	fm := p.getMediaService().Fonts()
	maxMB := p.getConfig().MaxCacheMB
	var opt media.FontOption
	if saver, ok := any(fm).(fontSaverWithLimit); ok {
		opt, err = saver.SaveUploadedFontWithLimit(filename, data, maxMB)
	} else {
		opt, err = fm.SaveUploadedFont(filename, data)
	}
	if err != nil {
		writeProxyFail(w, err.Error(), nil)
		return
	}
	writeProxyOK(w, opt, "字体已上传")
}

func (p *Plugin) handleProxyLivePreview(w http.ResponseWriter, r *http.Request) {
	var req LivePreviewRequest
	if err := decodeProxyJSON(r, 1<<20, &req, false); err != nil {
		writeProxyError(w, http.StatusBadRequest, "预览参数无效: "+err.Error())
		return
	}
	if p.previewSem != nil {
		waitTimer := time.NewTimer(2 * time.Second)
		select {
		case p.previewSem <- struct{}{}:
			waitTimer.Stop()
			defer func() { <-p.previewSem }()
		case <-r.Context().Done():
			waitTimer.Stop()
			writeProxyError(w, http.StatusRequestTimeout, "实时预览请求已取消")
			return
		case <-waitTimer.C:
			writeProxyError(w, http.StatusTooManyRequests, "实时预览并发请求过多，请稍后再试")
			return
		}
	}
	res, err := p.RenderLivePreview(r.Context(), req)
	if err != nil {
		writeProxyFail(w, err.Error(), nil)
		return
	}
	writeProxyOK(w, map[string]any{
		"content_type": res.ContentType,
		"data_base64":  base64.StdEncoding.EncodeToString(res.Data),
		"width":        res.Width,
		"height":       res.Height,
	}, "")
}

func validateCleanCacheScope(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "history", "materials", "all":
		return s, nil
	case "":
		return "", errors.New("必须显式指定清理范围 scope（history / materials / all）")
	default:
		return "", fmt.Errorf("不支持的清理范围 scope: %s（仅支持 history / materials / all）", s)
	}
}

func (p *Plugin) handleProxyCleanCache(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Scope      string `json:"scope"`
		LibraryKey string `json:"library_key"`
		Library    string `json:"library"`
		Confirmed  bool   `json:"confirmed"`
	}
	if err := decodeProxyJSON(r, 1<<20, &body, false); err != nil {
		writeProxyError(w, http.StatusBadRequest, "请求参数 JSON 无效: "+err.Error())
		return
	}
	if !body.Confirmed {
		writeProxyError(w, http.StatusBadRequest, "清理缓存需要显式确认（confirmed=true）")
		return
	}
	scope, err := validateCleanCacheScope(body.Scope)
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, err.Error())
		return
	}
	libKey := firstNonEmpty(body.LibraryKey, body.Library)
	svc := p.getMediaService()
	removed, err := svc.Storage().CleanCache(scope, libKey)
	if err != nil {
		writeProxyFail(w, err.Error(), nil)
		return
	}
	if scope == "history" || scope == "all" {
		p.clearLibraryStatusFiles(libKey)
	}
	stats := svc.Storage().Stats(p.getConfig().MaxCacheMB, svc.Fonts())
	writeProxyOK(w, map[string]any{
		"removed": removed,
		"scope":   scope,
		"cache":   stats,
		"storage": stats,
	}, fmt.Sprintf("已清理 %d 个缓存文件", removed))
}

func (p *Plugin) handleProxyImportPreset(w http.ResponseWriter, r *http.Request) {
	raw, err := readBoundedBody(r, 4<<20)
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, err.Error())
		return
	}
	payload, err := decodeJSONMap(raw)
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, "预设 JSON 格式无效: "+err.Error())
		return
	}
	merge := false
	if m, ok := payload["merge"].(bool); ok {
		merge = m
	}
	cfg, err := p.mutateConfig(r.Context(), func(c *config.Config) error {
		return c.ApplyPreset(payload, merge)
	})
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, "导入预设失败: "+err.Error())
		return
	}
	writeProxyOK(w, cfg, "预设已导入")
}

// extractUploadedFile supports both multipart/form-data and JSON {filename, data_base64, library_key/library}.
func extractUploadedFile(r *http.Request, maxBytes int64) (libraryKey, filename string, data []byte, err error) {
	const multipartMemoryLimit = 2 << 20 // 2 MiB in RAM; larger parts spill to temporary files
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(nil, r.Body, maxBytes+(1<<20))
		}
		if parseErr := r.ParseMultipartForm(multipartMemoryLimit); parseErr != nil {
			return "", "", nil, fmt.Errorf("解析上传表单失败: %w", parseErr)
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		libraryKey = firstNonEmpty(r.FormValue("library_key"), r.FormValue("library"))
		f, hdr, formErr := r.FormFile("file")
		if formErr != nil {
			return "", "", nil, fmt.Errorf("缺少上传文件字段 file: %w", formErr)
		}
		defer f.Close()
		filename = hdr.Filename
		data, err = io.ReadAll(io.LimitReader(f, maxBytes+1))
		if err != nil {
			return "", "", nil, err
		}
		if int64(len(data)) > maxBytes {
			return "", "", nil, fmt.Errorf("文件大小超过限制 (%d MiB)", maxBytes>>20)
		}
		return libraryKey, filename, data, nil
	}

	var jsonBody struct {
		LibraryKey string `json:"library_key"`
		Library    string `json:"library"`
		Filename   string `json:"filename"`
		DataBase64 string `json:"data_base64"`
	}
	if decErr := decodeProxyJSON(r, (maxBytes*4/3)+(1<<20), &jsonBody, false); decErr != nil {
		return "", "", nil, fmt.Errorf("解析 JSON 上传内容失败: %w", decErr)
	}
	b64 := strings.TrimSpace(jsonBody.DataBase64)
	if idx := strings.Index(b64, ","); idx >= 0 && strings.Contains(b64[:idx], "base64") {
		b64 = b64[idx+1:]
	}
	decoded, decErr := base64.StdEncoding.DecodeString(b64)
	if decErr != nil {
		return "", "", nil, fmt.Errorf("Base64 解码失败: %w", decErr)
	}
	if int64(len(decoded)) > maxBytes {
		return "", "", nil, fmt.Errorf("文件大小超过限制 (%d MiB)", maxBytes>>20)
	}
	return firstNonEmpty(jsonBody.LibraryKey, jsonBody.Library), jsonBody.Filename, decoded, nil
}

func readBoundedBody(r *http.Request, maxBytes int64) ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		return nil, errors.New("读取请求体失败")
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("请求体超过大小限制 (%d bytes)", maxBytes)
	}
	return raw, nil
}

func decodeProxyJSON(r *http.Request, maxBytes int64, dst any, allowEmpty bool) error {
	raw, err := readBoundedBody(r, maxBytes)
	if err != nil {
		return err
	}
	return decodeStrictJSONBytes(raw, dst, allowEmpty)
}

func writeProxyOK(w http.ResponseWriter, data any, msg string) {
	writeProxyJSON(w, http.StatusOK, pluginsdk.APIResponse{
		Success: true,
		Message: msg,
		Data:    data,
	})
}

func writeProxyFail(w http.ResponseWriter, msg string, data any) {
	writeProxyJSON(w, http.StatusOK, pluginsdk.APIResponse{
		Success: false,
		Message: msg,
		Data:    data,
	})
}

func writeProxyError(w http.ResponseWriter, status int, msg string) {
	writeProxyJSON(w, status, pluginsdk.APIResponse{
		Success: false,
		Message: msg,
	})
}

func writeProxyErrorWithData(w http.ResponseWriter, status int, msg string, data any) {
	writeProxyJSON(w, status, pluginsdk.APIResponse{
		Success: false,
		Message: msg,
		Data:    data,
	})
}

func writeProxyJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
