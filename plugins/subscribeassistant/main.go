package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const pluginID = "SubscribeAssistantEnhanced"
const pluginVersion = "0.8.3"
const pluginName = "订阅助手（增强版）"

type tmdbMetaCacheEntry struct {
	meta      *pluginsdk.TMDBMetadataResponse
	expiresAt time.Time
}

type tmdbEpCacheEntry struct {
	resp      *pluginsdk.TMDBTVEpisodesResponse
	expiresAt time.Time
}

type recogCacheEntry struct {
	resp      *pluginsdk.MediaRecognizeResponse
	expiresAt time.Time
}

type Plugin struct {
	host    *pluginsdk.HostClient
	dataDir string
	tempDir string

	stateMu sync.Mutex
	state   *State

	cfgMu sync.RWMutex
	cfg   Config

	baseCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	features map[string]bool

	tmdbMu     sync.Mutex
	tmdbMeta   map[string]tmdbMetaCacheEntry
	tmdbEps    map[string]tmdbEpCacheEntry
	recogMu    sync.Mutex
	recogCache map[string]recogCacheEntry
}

var (
	_ pluginsdk.Plugin                         = (*Plugin)(nil)
	_ pluginsdk.EventPlugin                    = (*Plugin)(nil)
	_ pluginsdk.CronPlugin                     = (*Plugin)(nil)
	_ pluginsdk.RuntimeStatusPlugin            = (*Plugin)(nil)
	_ pluginsdk.UISchemaPlugin                 = (*Plugin)(nil)
	_ pluginsdk.SubscribeCompletionCheckPlugin = (*Plugin)(nil)
	_ pluginsdk.SubscribeEpisodesRefreshPlugin = (*Plugin)(nil)
	_ pluginsdk.ResourceSelectionPlugin        = (*Plugin)(nil)
	_ pluginsdk.ResourceSubmitPlugin           = (*Plugin)(nil)
	_ pluginsdk.ResourceDownloadPlugin         = (*Plugin)(nil)
	_ pluginsdk.TransferInterceptPlugin        = (*Plugin)(nil)
	_ pluginsdk.PluginDataResetPlugin          = (*Plugin)(nil)
)

func main() {
	pluginsdk.Serve(&Plugin{})
}

func logInfo(msg string, fields ...map[string]any)  { pluginsdk.LogInfo(msg, fields...) }
func logWarn(msg string, fields ...map[string]any)  { pluginsdk.LogWarn(msg, fields...) }
func logError(msg string, fields ...map[string]any) { pluginsdk.LogError(msg, fields...) }
func logDebug(msg string, fields ...map[string]any) { pluginsdk.LogDebug(msg, fields...) }

func (p *Plugin) Manifest() pluginsdk.Manifest {
	if dir := strings.TrimSpace(os.Getenv(pluginsdk.EnvPluginDir)); dir != "" {
		if m, err := pluginsdk.LoadManifestFile(filepath.Join(dir, "manifest.yaml")); err == nil && m != nil {
			return *m
		}
	}
	if m, err := pluginsdk.LoadManifestFile("manifest.yaml"); err == nil && m != nil {
		return *m
	}
	return pluginsdk.Manifest{
		APIVersion: pluginsdk.CurrentAPIVersion, Runtime: pluginsdk.RuntimeBinary,
		ID: pluginID, StorageNamespace: pluginID, Name: pluginName, Version: pluginVersion,
		Binary: "subscribeassistant",
	}
}

func (p *Plugin) Init(ctx context.Context, host *pluginsdk.HostClient, req pluginsdk.InitRequest) (*pluginsdk.InitResponse, error) {
	dataDir := strings.TrimSpace(req.DataDir)
	if dataDir == "" {
		dataDir = strings.TrimSpace(os.Getenv("MP_PLUGIN_DATA_DIR"))
	}
	if dataDir == "" {
		dataDir = filepath.Join(".", "subscribeassistant-data")
	}
	features := make(map[string]bool, len(req.HostFeatures))
	for _, f := range req.HostFeatures {
		features[strings.ToLower(strings.TrimSpace(f))] = true
	}

	rawCfg := req.Config
	if rawCfg == nil && host != nil {
		if m, err := host.ConfigGet(ctx); err == nil {
			rawCfg = m
		}
	}
	cfg := configFromMap(rawCfg)
	oneTime := cfg.OnlyOnce
	oneTimeReset := cfg.ResetTask
	oneTimeBackfill := cfg.BackfillNow
	// 一次性动作在 Init 内只安排执行并立即在内存中复位，异步持久化，避免 ConfigSave 递归触发 Init 取消本轮任务。
	cfg.OnlyOnce = false
	cfg.ResetTask = false
	cfg.BackfillNow = false

	p.cfgMu.Lock()
	p.host = host
	p.dataDir = dataDir
	p.tempDir = strings.TrimSpace(req.TempDir)
	p.features = features
	p.cfg = cfg
	if p.cancel != nil {
		p.cancel()
	}
	runCtx, cancel := context.WithCancel(context.Background())
	p.baseCtx = runCtx
	p.cancel = cancel
	p.cfgMu.Unlock()

	p.tmdbMu.Lock()
	p.tmdbMeta = map[string]tmdbMetaCacheEntry{}
	p.tmdbEps = map[string]tmdbEpCacheEntry{}
	p.tmdbMu.Unlock()

	p.recogMu.Lock()
	p.recogCache = map[string]recogCacheEntry{}
	p.recogMu.Unlock()

	st, err := loadState(dataDir)
	if err != nil {
		return nil, err
	}
	p.stateMu.Lock()
	p.state = st
	p.stateMu.Unlock()

	if oneTime || oneTimeReset || oneTimeBackfill {
		cfgToPersist := configToMap(cfg)
		p.startBackground(func(bgCtx context.Context) {
			if !sleepWithContext(bgCtx, 500*time.Millisecond) {
				return
			}
			_ = p.persistConfig(bgCtx, cfgToPersist)
		})
	}
	if oneTime {
		p.startBackground(func(bgCtx context.Context) {
			if !sleepWithContext(bgCtx, 3*time.Second) {
				return
			}
			p.runAllChecks(bgCtx)
		})
	}
	if oneTimeReset {
		p.startBackground(func(bgCtx context.Context) {
			if !sleepWithContext(bgCtx, 100*time.Millisecond) {
				return
			}
			p.resetTaskData(bgCtx)
		})
	}
	if oneTimeBackfill {
		p.startBackground(func(bgCtx context.Context) {
			if !sleepWithContext(bgCtx, 100*time.Millisecond) {
				return
			}
			p.runBackfillNow(bgCtx)
		})
	}

	logInfo("订阅助手（增强版）已启动", map[string]any{
		"version": pluginVersion, "enabled": cfg.Enabled, "guard": cfg.CompletionGuardMode,
		"pending": cfg.PendingEnhanced, "pause": cfg.PauseEnhanced, "best_version": cfg.BestVersionType,
		"recognition": cfg.RecognitionMode, "verify": cfg.VerifyEnabled,
	})
	m := p.Manifest()
	return &pluginsdk.InitResponse{OK: true, Enabled: true, SidebarNav: m.SidebarNav, CronJobs: p.cronJobs()}, nil
}

func (p *Plugin) Stop(_ context.Context) error {
	p.cfgMu.RLock()
	cancel := p.cancel
	p.cfgMu.RUnlock()
	if cancel != nil {
		cancel()
	}
	p.wg.Wait()
	return nil
}

func (p *Plugin) RuntimeStatus(_ context.Context) (bool, []pluginsdk.SidebarNavItem, []pluginsdk.CronJobSpec) {
	return true, p.Manifest().SidebarNav, p.cronJobs()
}

func (p *Plugin) config() Config {
	p.cfgMu.RLock()
	defer p.cfgMu.RUnlock()
	return p.cfg
}

func (p *Plugin) hostClient() *pluginsdk.HostClient {
	p.cfgMu.RLock()
	defer p.cfgMu.RUnlock()
	return p.host
}

func (p *Plugin) pluginDataDir() string {
	p.cfgMu.RLock()
	defer p.cfgMu.RUnlock()
	return p.dataDir
}

func (p *Plugin) startBackground(fn func(ctx context.Context)) {
	ctx := p.baseContext()
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		fn(ctx)
	}()
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (p *Plugin) persistConfig(ctx context.Context, cfgMap map[string]any) error {
	host := p.hostClient()
	if host == nil {
		return nil
	}
	return host.ConfigSave(ctx, cfgMap)
}

func (p *Plugin) cronJobs() []pluginsdk.CronJobSpec {
	cfg := p.config()
	if !cfg.Enabled {
		return []pluginsdk.CronJobSpec{}
	}
	jobs := []pluginsdk.CronJobSpec{
		{ID: "SubscribeAssistantEnhanced_meta_check", Name: "元数据检查", Expr: everyHoursCron(maxInt(cfg.MetaCheckHours, 1))},
		{ID: "SubscribeAssistantEnhanced_common_check", Name: "通用巡检", Expr: everyMinutesCron(maxInt(cfg.AutoCheckMinutes, 1))},
	}
	if cfg.PendingDownload || cfg.DownloadMonitor {
		jobs = append(jobs, pluginsdk.CronJobSpec{ID: "SubscribeAssistantEnhanced_download_check", Name: "下载任务检查", Expr: everyMinutesCron(maxInt(cfg.DownloadCheckMins, 1))})
	}
	if cfg.BestVersionType != "no" && strings.TrimSpace(cfg.BestVersionCron) != "" {
		if err := pluginsdk.ValidateCronExpr(cfg.BestVersionCron); err == nil {
			jobs = append(jobs, pluginsdk.CronJobSpec{ID: "SubscribeAssistantEnhanced_best_version_check", Name: "洗版订阅检查", Expr: cfg.BestVersionCron})
		}
	}
	if cfg.VerifyEnabled {
		jobs = append(jobs, pluginsdk.CronJobSpec{ID: "SubscribeAssistantEnhanced_verify_check", Name: "自动纠错", Expr: everyHoursCron(maxInt(cfg.VerifyIntervalHours, 1))})
	}
	return jobs
}

func everyMinutesCron(minutes int) string {
	if minutes >= 60 {
		hours := minutes / 60
		if hours < 1 {
			hours = 1
		}
		if hours >= 24 {
			return "0 0 * * *"
		}
		return fmt.Sprintf("0 */%d * * *", hours)
	}
	return fmt.Sprintf("*/%d * * * *", minutes)
}

func everyHoursCron(hours int) string {
	if hours >= 24 || hours <= 0 {
		return "0 0 * * *"
	}
	return fmt.Sprintf("0 */%d * * *", hours)
}

func (p *Plugin) OnCron(ctx context.Context, jobID string) error {
	if !p.isEnabled() {
		return nil
	}
	id := strings.TrimPrefix(jobID, "SubscribeAssistantEnhanced_")
	switch id {
	case "meta_check":
		p.runMetaCheck(ctx)
	case "download_check":
		p.runDownloadCheck(ctx)
	case "common_check":
		p.runCommonCheck(ctx)
	case "best_version_check":
		p.runBestVersionCheck(ctx)
	case "verify_check":
		p.runCompletionVerify(ctx)
	case "onlyonce":
		p.runAllChecks(ctx)
	default:
		logDebug("忽略未知定时任务", map[string]any{"job_id": jobID})
	}
	return nil
}

func (p *Plugin) isEnabled() bool {
	return p.config().Enabled
}

func (p *Plugin) runAllChecks(ctx context.Context) {
	if !p.isEnabled() {
		return
	}
	p.runMetaCheck(ctx)
	p.runDownloadCheck(ctx)
	p.runBestVersionCheck(ctx)
	if p.config().VerifyEnabled {
		p.runCompletionVerify(ctx)
	}
	p.runCommonCheck(ctx)
}

// OnPluginDataReset 在宿主清空本插件数据前恢复由插件持有的订阅状态。
func (p *Plugin) OnPluginDataReset(ctx context.Context, req pluginsdk.PluginDataResetRequest) (pluginsdk.PluginDataResetResponse, error) {
	p.restoreOwnedStates(ctx)
	dir := p.pluginDataDir()
	p.stateMu.Lock()
	p.state = newState()
	_ = p.state.save(dir)
	p.stateMu.Unlock()
	return pluginsdk.PluginDataResetResponse{OK: true, Message: "已恢复插件持有的订阅状态并清空任务数据"}, nil
}

// HandleAction 处理配置页与手工动作路由。
func (p *Plugin) HandleAction(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	path := strings.TrimSuffix(strings.TrimSpace(req.Action), "/")
	if path == "" {
		path = "/"
	}
	switch path {
	case "/config", "/status":
		return p.handleGetConfig(ctx)
	case "/schema":
		schema, err := p.UISchema(ctx)
		if err != nil {
			return pluginsdk.Fail("读取配置结构失败: " + err.Error())
		}
		return pluginsdk.OK(schema)
	case "/save":
		return p.handleSaveConfig(ctx, req)
	case "/summary":
		return pluginsdk.OK(p.summaryPayload())
	case "/run":
		p.startBackground(func(bgCtx context.Context) {
			p.runAllChecks(bgCtx)
		})
		return pluginsdk.OK(map[string]any{"started": true}, "已开始全量巡检")
	case "/reset":
		p.resetTaskData(ctx)
		return pluginsdk.OK(map[string]any{"reset": true}, "已恢复订阅状态并清空任务数据")
	case "/backfill":
		p.startBackground(func(bgCtx context.Context) {
			p.runBackfillNow(bgCtx)
		})
		return pluginsdk.OK(map[string]any{"started": true}, "已开始扫描并回填洗版订阅")
	default:
		return pluginsdk.JSON(http.StatusNotFound, pluginsdk.APIResponse{Success: false, Message: "未知动作: " + path})
	}
}

func (p *Plugin) baseContext() context.Context {
	p.cfgMu.RLock()
	defer p.cfgMu.RUnlock()
	if p.baseCtx != nil {
		return p.baseCtx
	}
	return context.Background()
}

func (p *Plugin) summaryPayload() map[string]any {
	cfg := p.config()
	payload := map[string]any{
		"enabled": cfg.Enabled, "notify": cfg.Notify,
		"completion_guard_mode":    cfg.CompletionGuardMode,
		"pending_enhanced_enabled": cfg.PendingEnhanced,
		"pending_download_enabled": cfg.PendingDownload,
		"pause_enhanced_enabled":   cfg.PauseEnhanced,
		"best_version_type":        cfg.BestVersionType,
		"verify_enabled":           cfg.VerifyEnabled,
		"recognition_guard_mode":   cfg.RecognitionMode,
		"site_total_probe_enabled": cfg.SiteTotalProbe,
	}
	p.stateMu.Lock()
	st := p.state
	if st == nil {
		st = newState()
	}
	pending, pause, downloads := 0, 0, 0
	for _, t := range st.Subscribes {
		if t == nil {
			continue
		}
		if len(t.PendingSources) > 0 || t.State == "P" {
			pending++
		}
		if t.PauseReason != "" || t.State == "S" {
			pause++
		}
		downloads += len(t.DownloadPending)
	}
	snapshots := len(st.Snapshots)
	audits := len(st.RecognitionAudits)
	p.stateMu.Unlock()
	payload["pending_count"] = pending
	payload["paused_count"] = pause
	payload["download_pending_count"] = downloads
	payload["snapshot_count"] = snapshots
	payload["recognition_audit_count"] = audits
	payload["version"] = pluginVersion
	return payload
}

func (p *Plugin) handleGetConfig(_ context.Context) *pluginsdk.ActionResponse {
	return pluginsdk.OK(configToMap(p.config()))
}

func (p *Plugin) handleSaveConfig(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var raw map[string]any
	if err := req.DecodeJSON(&raw); err != nil || len(raw) == 0 {
		return pluginsdk.Fail("配置内容为空或格式无效")
	}
	cfg := configFromMap(raw)
	oneTime := cfg.OnlyOnce
	oneTimeReset := cfg.ResetTask
	oneTimeBackfill := cfg.BackfillNow
	// 一次性开关在内存中立即复位，避免落盘后在宿主重载 Init 时重复触发。
	cfg.OnlyOnce = false
	cfg.ResetTask = false
	cfg.BackfillNow = false

	p.cfgMu.Lock()
	p.cfg = cfg
	p.cfgMu.Unlock()

	savedMap := configToMap(cfg)
	if host := p.hostClient(); host != nil {
		if err := host.ConfigSave(ctx, savedMap); err != nil {
			return pluginsdk.Fail("保存配置失败: " + err.Error())
		}
	}
	if oneTimeReset || oneTimeBackfill || oneTime {
		p.startBackground(func(bgCtx context.Context) {
			if oneTimeReset {
				p.resetTaskData(bgCtx)
			}
			if oneTimeBackfill {
				p.runBackfillNow(bgCtx)
			}
			if oneTime {
				p.runAllChecks(bgCtx)
			}
		})
	}
	return pluginsdk.OK(configToMap(p.config()), "配置已保存")
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func intPtr(v int) *int { return &v }

func boolPtr(v bool) *bool { return &v }

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
