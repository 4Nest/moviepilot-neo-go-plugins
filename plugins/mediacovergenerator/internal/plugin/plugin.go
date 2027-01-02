package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/media"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/render"
)

const (
	PluginID             = "MediaCoverGenerator"
	CronIDScheduledRun   = "scheduled_update"
	CronIDScheduledRot   = "scheduled_rotate"
	kvKeyLibraryStatuses = "library_statuses_v1"

	maxConfigCASRetries       = 3
	defaultDebounceRetryDelay = 5 * time.Second
)

// LibraryRunStatus tracks the last cover generation outcome for one library.
type LibraryRunStatus struct {
	LastStatus  string `json:"last_status"` // "ok" | "error" | "skipped" | ""
	LastError   string `json:"last_error,omitempty"`
	LastWarning string `json:"last_warning,omitempty"`
	LastUpdated string `json:"last_updated,omitempty"`
	LastStyleID string `json:"last_style_id,omitempty"`
	LastFile    string `json:"last_file,omitempty"`
}

// HostCapabilities records optional host features negotiated during Init for graceful degradation.
type HostCapabilities struct {
	CoreVersion              string `json:"core_version,omitempty"`
	MediaServerLibraryMedia  bool   `json:"mediaserver_library_media"`
	MediaServerArtworkWrite  bool   `json:"mediaserver_artwork_write"`
	MediaExistsLibraries     bool   `json:"media_exists_libraries"`
	EventMediaScrapedDetails bool   `json:"event_media_scraped_details"`
	UIDirectoryPicker        bool   `json:"ui_directory_picker"`
}

// Optional host capabilities satisfied by *pluginsdk.HostClient without modifying media.HostBridge.
type configCASBridge interface {
	ConfigGetWithRevision(ctx context.Context) (map[string]any, string, error)
	ConfigSaveIfMatch(ctx context.Context, cfg map[string]any, ifMatch string) (string, error)
}

type tgApproverBridge interface {
	CheckTGApprover(ctx context.Context, req pluginsdk.CheckTGApproverRequest) (bool, error)
}

type mpUserListBridge interface {
	ListMPUsers(ctx context.Context) ([]pluginsdk.MPUserSummary, error)
}

type maxCacheSetter interface {
	SetMaxCacheMB(mb int)
}

// Plugin implements MoviePilot-Neo Plugin API v1 for MediaCoverGenerator.
type Plugin struct {
	// Strict lock separation: cfgMu is ONLY held for fast in-memory config reads/writes,
	// NEVER during rendering, ffmpeg encoding, or network I/O!
	// cfgSaveMu serializes read-modify-write config persistence (CAS RPCs) outside cfgMu.
	cfgMu     sync.RWMutex
	cfg       config.Config
	cfgSaveMu sync.Mutex

	hostMu     sync.RWMutex
	host       media.HostBridge
	hostCaps   HostCapabilities
	pluginDir  string
	dataDir    string
	tempDir    string
	ffmpegPath string
	manifest   pluginsdk.Manifest
	mediaSvc   *media.Service
	engine     *render.Engine

	exampleMu    sync.RWMutex
	exampleCache map[int][]byte

	taskMu     sync.Mutex
	task       TaskState
	taskCancel context.CancelFunc
	taskJobID  string
	taskSeq    uint64
	libStatus  map[string]LibraryRunStatus

	kvSaveMu      sync.Mutex
	kvSavePending bool
	kvSaveRunning bool

	previewSem chan struct{}

	unauthReplyMu   sync.Mutex
	unauthReplyLast map[string]time.Time

	debounceMu         sync.Mutex
	debounceTimer      *time.Timer
	pendingMedia       map[string]pendingMediaEntry
	pendingLibs        map[string]time.Time
	debounceRetryDelay time.Duration

	lifeMu     sync.Mutex
	lifeCtx    context.Context
	lifeCancel context.CancelFunc
}

// New constructs a MediaCoverGenerator plugin instance with default runtime settings.
func New() *Plugin {
	ctx, cancel := context.WithCancel(context.Background())
	pluginDir := strings.TrimSpace(os.Getenv("MP_PLUGIN_DIR"))
	if pluginDir == "" {
		if exe, err := os.Executable(); err == nil {
			pluginDir = filepath.Dir(exe)
		} else {
			pluginDir = "."
		}
	}
	dataDir := strings.TrimSpace(os.Getenv("MP_PLUGIN_DATA_DIR"))
	if dataDir == "" {
		dataDir = filepath.Join(os.TempDir(), "mp-mediacovergenerator-data")
	}
	tempDir := strings.TrimSpace(os.Getenv("MP_PLUGIN_TEMP_DIR"))
	if tempDir == "" {
		tempDir = os.TempDir()
	}
	ffmpegPath := detectFFmpegPath()
	engine := render.NewEngine(ffmpegPath)
	engine.SetTempDir(tempDir)

	p := &Plugin{
		cfg: config.DefaultConfig(),
		hostCaps: HostCapabilities{
			MediaServerLibraryMedia:  true,
			MediaServerArtworkWrite:  true,
			MediaExistsLibraries:     true,
			EventMediaScrapedDetails: true,
			UIDirectoryPicker:        true,
		},
		pluginDir:          pluginDir,
		dataDir:            dataDir,
		tempDir:            tempDir,
		ffmpegPath:         ffmpegPath,
		manifest:           loadManifestOrFallback(pluginDir),
		engine:             engine,
		exampleCache:       map[int][]byte{},
		libStatus:          map[string]LibraryRunStatus{},
		previewSem:         make(chan struct{}, 2),
		unauthReplyLast:    map[string]time.Time{},
		pendingMedia:       map[string]pendingMediaEntry{},
		pendingLibs:        map[string]time.Time{},
		debounceRetryDelay: defaultDebounceRetryDelay,
		lifeCtx:            ctx,
		lifeCancel:         cancel,
	}
	st := media.NewStorage(dataDir)
	fm := media.NewFontManager(pluginDir, dataDir)
	p.mediaSvc = media.NewService(nil, st, fm)
	syncMediaQuota(p.mediaSvc, p.cfg.MaxCacheMB)
	return p
}

// NewForTest constructs a Plugin with injected dependencies for unit tests.
func NewForTest(host media.HostBridge, pluginDir, dataDir string, engine *render.Engine) *Plugin {
	ctx, cancel := context.WithCancel(context.Background())
	st := media.NewStorage(dataDir)
	fm := media.NewFontManager(pluginDir, dataDir)
	if engine == nil {
		engine = render.NewEngine(detectFFmpegPath())
	}
	if engine.TempDir() == "" {
		engine.SetTempDir(dataDir)
	}
	cfg := config.DefaultConfig()
	svc := media.NewService(host, st, fm)
	syncMediaQuota(svc, cfg.MaxCacheMB)
	return &Plugin{
		cfg:  cfg,
		host: host,
		hostCaps: HostCapabilities{
			MediaServerLibraryMedia:  true,
			MediaServerArtworkWrite:  true,
			MediaExistsLibraries:     true,
			EventMediaScrapedDetails: true,
			UIDirectoryPicker:        true,
		},
		pluginDir:          pluginDir,
		dataDir:            dataDir,
		tempDir:            dataDir,
		ffmpegPath:         detectFFmpegPath(),
		manifest:           loadManifestOrFallback(pluginDir),
		mediaSvc:           svc,
		engine:             engine,
		exampleCache:       map[int][]byte{},
		libStatus:          map[string]LibraryRunStatus{},
		previewSem:         make(chan struct{}, 2),
		unauthReplyLast:    map[string]time.Time{},
		pendingMedia:       map[string]pendingMediaEntry{},
		pendingLibs:        map[string]time.Time{},
		debounceRetryDelay: defaultDebounceRetryDelay,
		lifeCtx:            ctx,
		lifeCancel:         cancel,
	}
}

// Manifest returns the plugin's API v1 manifest.
func (p *Plugin) Manifest() pluginsdk.Manifest {
	p.hostMu.RLock()
	defer p.hostMu.RUnlock()
	return p.manifest
}

// Init initializes or hot-reloads plugin state without blocking on I/O or rendering.
func (p *Plugin) Init(ctx context.Context, host *pluginsdk.HostClient, req pluginsdk.InitRequest) (*pluginsdk.InitResponse, error) {
	cfg, err := config.FromMapStrict(req.Config)
	if err != nil {
		return &pluginsdk.InitResponse{
			OK:      false,
			Enabled: false,
			Message: "配置解析失败: " + err.Error(),
		}, nil
	}
	if err := cfg.Validate(); err != nil {
		return &pluginsdk.InitResponse{
			OK:      false,
			Enabled: false,
			Message: err.Error(),
		}, nil
	}

	p.cfgMu.Lock()
	p.cfg = cfg
	p.cfgMu.Unlock()

	p.hostMu.Lock()
	if host != nil {
		p.host = host
	}
	if len(req.HostFeatures) > 0 {
		p.hostCaps = HostCapabilities{
			CoreVersion:              strings.TrimSpace(req.CoreVersion),
			MediaServerLibraryMedia:  req.HasHostFeature(pluginsdk.HostFeatureMediaServerLibraryMedia),
			MediaServerArtworkWrite:  req.HasHostFeature(pluginsdk.HostFeatureMediaServerLibraryArtworkWrite),
			MediaExistsLibraries:     req.HasHostFeature(pluginsdk.HostFeatureMediaExistsLibraries),
			EventMediaScrapedDetails: req.HasHostFeature(pluginsdk.HostFeatureEventMediaScrapedDetails),
			UIDirectoryPicker:        req.HasHostFeature(pluginsdk.HostFeatureUIDirectoryPicker),
		}
	} else if cv := strings.TrimSpace(req.CoreVersion); cv != "" {
		// Older core that sends CoreVersion without HostFeatures supports core v1.0.18 artwork bridge,
		// while optional newer capabilities degrade conservatively.
		p.hostCaps = HostCapabilities{
			CoreVersion:              cv,
			MediaServerLibraryMedia:  true,
			MediaServerArtworkWrite:  true,
			MediaExistsLibraries:     false,
			EventMediaScrapedDetails: false,
			UIDirectoryPicker:        false,
		}
	}
	if d := strings.TrimSpace(req.DataDir); d != "" && d != p.dataDir {
		p.dataDir = d
		st := media.NewStorage(d)
		fm := media.NewFontManager(p.pluginDir, d)
		p.mediaSvc = media.NewService(p.host, st, fm)
	} else if p.mediaSvc != nil && host != nil {
		// Construct an immutable replacement Service reusing existing Storage & FontManager
		// so concurrent readers using the old pointer never race with hot Init.
		p.mediaSvc = media.NewService(host, p.mediaSvc.Storage(), p.mediaSvc.Fonts())
	}
	syncMediaQuota(p.mediaSvc, cfg.MaxCacheMB)
	if td := strings.TrimSpace(req.TempDir); td != "" {
		p.tempDir = td
	}
	if ff := detectFFmpegPath(); ff != p.ffmpegPath {
		p.ffmpegPath = ff
		p.engine = render.NewEngine(ff)
	}
	if p.engine != nil {
		p.engine.SetTempDir(p.tempDir)
	}
	nav := p.manifest.SidebarNav
	p.hostMu.Unlock()

	// Restore cached per-library run statuses asynchronously on startup (never block Init or write back config).
	if req.Reason != pluginsdk.InitReasonConfigConvergence && host != nil {
		go p.loadLibraryStatuses(host)
	}

	crons := p.buildDynamicCrons(cfg)
	return &pluginsdk.InitResponse{
		OK:         true,
		Enabled:    cfg.Enabled,
		Message:    "动态封面工坊初始化完成",
		SidebarNav: nav,
		CronJobs:   crons,
	}, nil
}

// RuntimeStatus reports latest enabled state, sidebar nav, and dynamic crons to Neo heartbeat.
func (p *Plugin) RuntimeStatus(ctx context.Context) (bool, []pluginsdk.SidebarNavItem, []pluginsdk.CronJobSpec) {
	cfg := p.getConfig()
	p.hostMu.RLock()
	nav := p.manifest.SidebarNav
	p.hostMu.RUnlock()
	return cfg.Enabled, nav, p.buildDynamicCrons(cfg)
}

// OnCron runs scheduled update or style rotation jobs triggered by Neo host scheduler.
func (p *Plugin) OnCron(ctx context.Context, jobID string) error {
	cfg := p.getConfig()
	if !cfg.Enabled {
		return nil
	}
	switch strings.TrimSpace(jobID) {
	case CronIDScheduledRun:
		_, err := p.RunGenerateSync(ctx, "cron:update", nil, false)
		return err
	case CronIDScheduledRot:
		if !cfg.RotateStyle {
			return nil
		}
		_, _, err := p.RotateStyles(ctx, nil, nil, true)
		return err
	default:
		return nil
	}
}

// Stop gracefully cancels background jobs and pending debounce timers.
func (p *Plugin) Stop(ctx context.Context) error {
	p.debounceMu.Lock()
	if p.debounceTimer != nil {
		p.debounceTimer.Stop()
		p.debounceTimer = nil
	}
	p.pendingMedia = map[string]pendingMediaEntry{}
	p.pendingLibs = map[string]time.Time{}
	p.debounceMu.Unlock()

	p.taskMu.Lock()
	if p.taskCancel != nil {
		p.taskCancel()
	}
	p.taskMu.Unlock()

	p.lifeMu.Lock()
	if p.lifeCancel != nil {
		p.lifeCancel()
	}
	p.lifeMu.Unlock()
	return nil
}

func (p *Plugin) getConfig() config.Config {
	p.cfgMu.RLock()
	defer p.cfgMu.RUnlock()
	return p.cfg.Clone()
}

func (p *Plugin) setConfigInMemory(cfg config.Config) {
	p.cfgMu.Lock()
	p.cfg = cfg.Clone()
	p.cfgMu.Unlock()
	syncMediaQuota(p.getMediaService(), cfg.MaxCacheMB)
}

func (p *Plugin) getHost() media.HostBridge {
	p.hostMu.RLock()
	defer p.hostMu.RUnlock()
	return p.host
}

func (p *Plugin) getHostCapabilities() HostCapabilities {
	p.hostMu.RLock()
	defer p.hostMu.RUnlock()
	return p.hostCaps
}

func (p *Plugin) getMediaService() *media.Service {
	p.hostMu.RLock()
	defer p.hostMu.RUnlock()
	return p.mediaSvc
}

func (p *Plugin) getEngine() *render.Engine {
	p.hostMu.RLock()
	defer p.hostMu.RUnlock()
	return p.engine
}

func (p *Plugin) getPluginDir() string {
	p.hostMu.RLock()
	defer p.hostMu.RUnlock()
	return p.pluginDir
}

func (p *Plugin) getFFmpegPath() string {
	p.hostMu.RLock()
	defer p.hostMu.RUnlock()
	return p.ffmpegPath
}

func (p *Plugin) lifecycleContext() context.Context {
	p.lifeMu.Lock()
	defer p.lifeMu.Unlock()
	if p.lifeCtx == nil {
		p.lifeCtx, p.lifeCancel = context.WithCancel(context.Background())
	}
	return p.lifeCtx
}

// mutateConfig serializes read-modify-write config updates under cfgSaveMu (never holding cfgMu during RPC)
// and uses ConfigGetWithRevision + ConfigSaveIfMatch CAS with conflict retries when the host supports it.
func (p *Plugin) mutateConfig(ctx context.Context, mutate func(cfg *config.Config) error) (config.Config, error) {
	p.cfgSaveMu.Lock()
	defer p.cfgSaveMu.Unlock()

	host := p.getHost()
	cas, hasCAS := host.(configCASBridge)

	for attempt := 0; attempt < maxConfigCASRetries; attempt++ {
		base := p.getConfig()
		rev := ""
		useCAS := false

		if hasCAS && host != nil {
			remoteRaw, remoteRev, err := cas.ConfigGetWithRevision(ctx)
			if err == nil {
				if len(remoteRaw) > 0 {
					if decoded, decErr := config.FromMapStrict(remoteRaw); decErr == nil {
						base = decoded
					}
				}
				rev = strings.TrimSpace(remoteRev)
				useCAS = rev != ""
			} else if isCASFallbackError(err) {
				hasCAS = false
			} else {
				return base, fmt.Errorf("读取最新配置版本失败: %w", err)
			}
		}

		candidate := base.Clone()
		if err := mutate(&candidate); err != nil {
			return base, err
		}
		candidate.Normalize()
		if err := candidate.Validate(); err != nil {
			return base, err
		}

		if host != nil {
			if useCAS {
				_, err := cas.ConfigSaveIfMatch(ctx, candidate.ToMap(), rev)
				if err == nil {
					p.setConfigInMemory(candidate)
					return candidate, nil
				}
				if pluginsdk.IsConfigConflict(err) {
					continue
				}
				if isCASFallbackError(err) {
					hasCAS = false
					if saveErr := host.ConfigSave(ctx, candidate.ToMap()); saveErr != nil {
						return base, saveErr
					}
					p.setConfigInMemory(candidate)
					return candidate, nil
				}
				return base, err
			}
			if err := host.ConfigSave(ctx, candidate.ToMap()); err != nil {
				return base, err
			}
		}
		p.setConfigInMemory(candidate)
		return candidate, nil
	}

	return p.getConfig(), pluginsdk.ErrConfigConflict
}

func isCASFallbackError(err error) bool {
	if err == nil {
		return false
	}
	return pluginsdk.IsUnsupportedCapability(err) ||
		errors.Is(err, pluginsdk.ErrForbidden) ||
		pluginsdk.IsHostStatus(err, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented)
}

func syncMediaQuota(svc *media.Service, maxCacheMB int) {
	if svc == nil || maxCacheMB <= 0 {
		return
	}
	if s, ok := any(svc).(maxCacheSetter); ok {
		s.SetMaxCacheMB(maxCacheMB)
	}
}

// buildDynamicCrons returns a non-nil slice so Neo clears removed crons explicitly.
func (p *Plugin) buildDynamicCrons(cfg config.Config) []pluginsdk.CronJobSpec {
	crons := []pluginsdk.CronJobSpec{}
	if !cfg.Enabled {
		return crons
	}
	if cfg.Cron != "" && pluginsdk.ValidateCronExpr(cfg.Cron) == nil {
		crons = append(crons, pluginsdk.CronJobSpec{
			ID:          CronIDScheduledRun,
			Name:        "定时更新媒体库封面",
			Expr:        cfg.Cron,
			Description: "按计划重新生成已启用媒体库的封面",
		})
	}
	if cfg.RotateStyle && cfg.RotateCron != "" && pluginsdk.ValidateCronExpr(cfg.RotateCron) == nil {
		crons = append(crons, pluginsdk.CronJobSpec{
			ID:          CronIDScheduledRot,
			Name:        "定时轮换封面风格",
			Expr:        cfg.RotateCron,
			Description: "按轮换池自动切换媒体库封面风格并重新生成",
		})
	}
	return crons
}

func (p *Plugin) loadLibraryStatuses(host media.HostBridge) {
	lifeCtx := p.lifecycleContext()
	if lifeCtx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(lifeCtx, 5*time.Second)
	defer cancel()
	var loaded map[string]LibraryRunStatus
	ok, err := host.KVGet(ctx, kvKeyLibraryStatuses, &loaded)
	if err != nil || !ok || len(loaded) == 0 {
		return
	}
	p.taskMu.Lock()
	for k, v := range loaded {
		if _, exists := p.libStatus[k]; !exists {
			p.libStatus[k] = v
		}
	}
	p.taskMu.Unlock()
}

// saveLibraryStatusesAsync serializes KV persistence through a single-flight coalescing worker
// bound to p.lifecycleContext(), preventing out-of-order stale snapshots from overwriting newer state.
func (p *Plugin) saveLibraryStatusesAsync() {
	if p.getHost() == nil {
		return
	}
	p.kvSaveMu.Lock()
	p.kvSavePending = true
	if p.kvSaveRunning {
		p.kvSaveMu.Unlock()
		return
	}
	p.kvSaveRunning = true
	p.kvSaveMu.Unlock()

	go func() {
		for {
			p.kvSaveMu.Lock()
			if !p.kvSavePending {
				p.kvSaveRunning = false
				p.kvSaveMu.Unlock()
				return
			}
			p.kvSavePending = false
			p.kvSaveMu.Unlock()

			lifeCtx := p.lifecycleContext()
			if lifeCtx.Err() != nil {
				p.kvSaveMu.Lock()
				p.kvSaveRunning = false
				p.kvSaveMu.Unlock()
				return
			}
			host := p.getHost()
			if host == nil {
				continue
			}

			p.taskMu.Lock()
			snap := make(map[string]LibraryRunStatus, len(p.libStatus))
			for k, v := range p.libStatus {
				snap[k] = v
			}
			p.taskMu.Unlock()

			ctx, cancel := context.WithTimeout(lifeCtx, 5*time.Second)
			_ = host.KVSet(ctx, kvKeyLibraryStatuses, snap)
			cancel()
		}
	}()
}

// clearDeletedCoverFromStatus removes stale filename references after a saved cover is deleted.
func (p *Plugin) clearDeletedCoverFromStatus(filename string) {
	name := strings.TrimSpace(filename)
	if name == "" {
		return
	}
	changed := false
	p.taskMu.Lock()
	for k, st := range p.libStatus {
		if st.LastFile == name {
			st.LastFile = ""
			p.libStatus[k] = st
			changed = true
		}
	}
	p.taskMu.Unlock()
	if changed {
		p.saveLibraryStatusesAsync()
	}
}

// clearLibraryStatusFiles clears cached LastFile references when history is cleaned.
func (p *Plugin) clearLibraryStatusFiles(libraryKey string) {
	target := strings.TrimSpace(libraryKey)
	changed := false
	p.taskMu.Lock()
	for k, st := range p.libStatus {
		if st.LastFile == "" {
			continue
		}
		if target == "" || k == target {
			st.LastFile = ""
			p.libStatus[k] = st
			changed = true
		}
	}
	p.taskMu.Unlock()
	if changed {
		p.saveLibraryStatusesAsync()
	}
}

func detectFFmpegPath() string {
	if env := strings.TrimSpace(os.Getenv("MP_PLUGIN_BIN_FFMPEG")); env != "" {
		return env
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return ""
}

func loadManifestOrFallback(pluginDir string) pluginsdk.Manifest {
	if pluginDir != "" {
		if m, err := pluginsdk.LoadManifestFile(filepath.Join(pluginDir, "manifest.yaml")); err == nil && m != nil {
			return *m
		}
	}
	if m, err := pluginsdk.LoadManifestFile("manifest.yaml"); err == nil && m != nil {
		return *m
	}
	return pluginsdk.Manifest{
		APIVersion: pluginsdk.CurrentAPIVersion,
		Runtime:    pluginsdk.RuntimeBinary,
		ID:         PluginID,
		Name:       "动态封面工坊",
		Version:    "1.0.0",
		Binary:     "mediacovergenerator",
		HTTPProxy: pluginsdk.HTTPProxySpec{
			Enabled:        true,
			MaxBodyMB:      32,
			MaxConcurrency: 8,
		},
		SidebarNav: []pluginsdk.SidebarNavItem{
			{
				NavKey:     "main",
				Title:      "封面工坊",
				Icon:       "image",
				Section:    "organize",
				Permission: "manage",
				Order:      36,
			},
		},
	}
}

func decodeJSONMap(raw []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("JSON 请求体不能为空")
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if err := ensureNoTrailingJSON(dec); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("JSON 必须为对象")
	}
	return m, nil
}

func decodeStrictJSONBytes(raw []byte, dst any, allowEmpty bool) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if allowEmpty {
			return nil
		}
		return errors.New("JSON 请求体不能为空")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return ensureNoTrailingJSON(dec)
}

func ensureNoTrailingJSON(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	return errors.New("JSON 包含多余内容")
}

// Compile-time interface assertions.
var (
	_ pluginsdk.Plugin              = (*Plugin)(nil)
	_ pluginsdk.RuntimeStatusPlugin = (*Plugin)(nil)
	_ pluginsdk.CronPlugin          = (*Plugin)(nil)
	_ pluginsdk.EventPlugin         = (*Plugin)(nil)
	_ pluginsdk.HTTPProxyPlugin     = (*Plugin)(nil)
	_ configCASBridge               = (*pluginsdk.HostClient)(nil)
	_ tgApproverBridge              = (*pluginsdk.HostClient)(nil)
	_ mpUserListBridge              = (*pluginsdk.HostClient)(nil)
)
