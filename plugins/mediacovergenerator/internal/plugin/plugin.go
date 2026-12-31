package plugin

import (
	"context"
	"encoding/json"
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
)

// LibraryRunStatus tracks the last cover generation outcome for one library.
type LibraryRunStatus struct {
	LastStatus  string `json:"last_status"` // "ok" | "error" | "skipped" | ""
	LastError   string `json:"last_error,omitempty"`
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

// Plugin implements MoviePilot-Neo Plugin API v1 for MediaCoverGenerator.
type Plugin struct {
	// Strict lock separation: cfgMu is ONLY held for fast in-memory config reads/writes,
	// NEVER during rendering, ffmpeg encoding, or network I/O!
	cfgMu sync.RWMutex
	cfg   config.Config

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
	libStatus  map[string]LibraryRunStatus

	debounceMu    sync.Mutex
	debounceTimer *time.Timer
	pendingLibs   map[string]struct{}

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

	p := &Plugin{
		cfg: config.DefaultConfig(),
		hostCaps: HostCapabilities{
			MediaServerLibraryMedia:  true,
			MediaServerArtworkWrite:  true,
			MediaExistsLibraries:     true,
			EventMediaScrapedDetails: true,
			UIDirectoryPicker:        true,
		},
		pluginDir:    pluginDir,
		dataDir:      dataDir,
		tempDir:      tempDir,
		ffmpegPath:   ffmpegPath,
		manifest:     loadManifestOrFallback(pluginDir),
		engine:       render.NewEngine(ffmpegPath),
		exampleCache: map[int][]byte{},
		libStatus:    map[string]LibraryRunStatus{},
		pendingLibs:  map[string]struct{}{},
		lifeCtx:      ctx,
		lifeCancel:   cancel,
	}
	st := media.NewStorage(dataDir)
	fm := media.NewFontManager(pluginDir, dataDir)
	p.mediaSvc = media.NewService(nil, st, fm)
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
	return &Plugin{
		cfg:  config.DefaultConfig(),
		host: host,
		hostCaps: HostCapabilities{
			MediaServerLibraryMedia:  true,
			MediaServerArtworkWrite:  true,
			MediaExistsLibraries:     true,
			EventMediaScrapedDetails: true,
			UIDirectoryPicker:        true,
		},
		pluginDir:    pluginDir,
		dataDir:      dataDir,
		tempDir:      dataDir,
		ffmpegPath:   detectFFmpegPath(),
		manifest:     loadManifestOrFallback(pluginDir),
		mediaSvc:     media.NewService(host, st, fm),
		engine:       engine,
		exampleCache: map[int][]byte{},
		libStatus:    map[string]LibraryRunStatus{},
		pendingLibs:  map[string]struct{}{},
		lifeCtx:      ctx,
		lifeCancel:   cancel,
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
	cfg := config.FromMap(req.Config)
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
	if len(req.HostFeatures) > 0 || strings.TrimSpace(req.CoreVersion) != "" {
		hasAll := len(req.HostFeatures) == 0
		p.hostCaps = HostCapabilities{
			CoreVersion:              strings.TrimSpace(req.CoreVersion),
			MediaServerLibraryMedia:  hasAll || req.HasHostFeature(pluginsdk.HostFeatureMediaServerLibraryMedia),
			MediaServerArtworkWrite:  hasAll || req.HasHostFeature(pluginsdk.HostFeatureMediaServerLibraryArtworkWrite),
			MediaExistsLibraries:     hasAll || req.HasHostFeature(pluginsdk.HostFeatureMediaExistsLibraries),
			EventMediaScrapedDetails: hasAll || req.HasHostFeature(pluginsdk.HostFeatureEventMediaScrapedDetails),
			UIDirectoryPicker:        hasAll || req.HasHostFeature(pluginsdk.HostFeatureUIDirectoryPicker),
		}
	}
	if d := strings.TrimSpace(req.DataDir); d != "" && d != p.dataDir {
		p.dataDir = d
		st := media.NewStorage(d)
		fm := media.NewFontManager(p.pluginDir, d)
		p.mediaSvc = media.NewService(p.host, st, fm)
	} else if p.mediaSvc != nil && host != nil {
		p.mediaSvc.SetHost(host)
	}
	if td := strings.TrimSpace(req.TempDir); td != "" {
		p.tempDir = td
	}
	if ff := detectFFmpegPath(); ff != "" && ff != p.ffmpegPath {
		p.ffmpegPath = ff
		p.engine = render.NewEngine(ff)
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
	p.pendingLibs = map[string]struct{}{}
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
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

func (p *Plugin) saveLibraryStatusesAsync() {
	host := p.getHost()
	if host == nil {
		return
	}
	p.taskMu.Lock()
	snap := make(map[string]LibraryRunStatus, len(p.libStatus))
	for k, v := range p.libStatus {
		snap[k] = v
	}
	p.taskMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = host.KVSet(ctx, kvKeyLibraryStatuses, snap)
	}()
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
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// Compile-time interface assertions.
var (
	_ pluginsdk.Plugin              = (*Plugin)(nil)
	_ pluginsdk.RuntimeStatusPlugin = (*Plugin)(nil)
	_ pluginsdk.CronPlugin          = (*Plugin)(nil)
	_ pluginsdk.EventPlugin         = (*Plugin)(nil)
	_ pluginsdk.HTTPProxyPlugin     = (*Plugin)(nil)
)
