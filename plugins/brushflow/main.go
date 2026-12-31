package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type BrushFlowPlugin struct {
	mu      sync.Mutex
	host    *pluginsdk.HostClient
	dataDir string
	tempDir string
	state   *State

	features map[string]bool

	baseCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	opLocks   map[string]*sync.Mutex
	brushMu   sync.Mutex
	globalMu  sync.Mutex
	tickReady bool

	aliasMu    sync.Mutex
	aliasCache map[string]aliasCacheEntry

	lastCronFired map[string]string
}

type aliasCacheEntry struct {
	expiresAt time.Time
	titles    []string
	// Resolved 表示 TMDB 别名解析成功；严格准入只接受已解析的缓存。
	Resolved bool
}

var (
	_ pluginsdk.Plugin              = (*BrushFlowPlugin)(nil)
	_ pluginsdk.RuntimeStatusPlugin = (*BrushFlowPlugin)(nil)
)

func main() {
	pluginsdk.Serve(&BrushFlowPlugin{})
}

func (p *BrushFlowPlugin) Manifest() pluginsdk.Manifest {
	if dir := strings.TrimSpace(os.Getenv(pluginsdk.EnvPluginDir)); dir != "" {
		if m, err := pluginsdk.LoadManifestFile(filepath.Join(dir, "manifest.yaml")); err == nil && m != nil {
			return *m
		}
	}
	if m, err := pluginsdk.LoadManifestFile("manifest.yaml"); err == nil && m != nil {
		return *m
	}
	return pluginsdk.Manifest{
		APIVersion:       pluginsdk.CurrentAPIVersion,
		Runtime:          pluginsdk.RuntimeBinary,
		ID:               "BrushFlow",
		StorageNamespace: "BrushFlow",
		Name:             "站点刷流",
		Version:          "1.1.0",
		Binary:           "brushflow",
		SidebarNav: []pluginsdk.SidebarNavItem{
			{NavKey: "brushflow", Title: "站点刷流", Icon: "brush", Section: "automation", Permission: "admin", Order: 21},
		},
		UI: pluginsdk.UISpec{
			Mode:          pluginsdk.RenderModeHybrid,
			ESMEntry:      "ui/dist/index.mjs",
			ESMCSS:        "ui/dist/style.css",
			IframeEntry:   "ui/index.html",
			MountProtocol: pluginsdk.MountProtocolLegacyReact,
		},
	}
}

func (p *BrushFlowPlugin) Init(ctx context.Context, host *pluginsdk.HostClient, req pluginsdk.InitRequest) (*pluginsdk.InitResponse, error) {
	dataDir := strings.TrimSpace(req.DataDir)
	if dataDir == "" {
		dataDir = strings.TrimSpace(os.Getenv("MP_PLUGIN_DATA_DIR"))
	}
	if dataDir == "" {
		dataDir = filepath.Join(".", "brushflow-data")
	}

	features := make(map[string]bool, len(req.HostFeatures))
	for _, f := range req.HostFeatures {
		features[strings.ToLower(strings.TrimSpace(f))] = true
	}

	p.mu.Lock()
	oldCancel := p.cancel
	p.cancel = nil
	p.host = host
	p.dataDir = dataDir
	p.tempDir = strings.TrimSpace(req.TempDir)
	p.features = features
	if p.opLocks == nil {
		p.opLocks = make(map[string]*sync.Mutex)
	}
	if p.aliasCache == nil {
		p.aliasCache = make(map[string]aliasCacheEntry)
	}
	if p.lastCronFired == nil {
		p.lastCronFired = make(map[string]string)
	}
	needLoad := p.state == nil
	state := p.state
	p.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}

	if needLoad {
		st, err := loadState(dataDir)
		if err != nil {
			return nil, err
		}
		now := time.Now().Unix()
		for _, t := range st.Tasks {
			if t == nil {
				continue
			}
			if st.LastBrush[t.ID] == 0 {
				// 与 v3/APScheduler interval 语义一致：初次加载不立即触发，等待一个周期。
				st.LastBrush[t.ID] = now
			}
			if st.LastCheck[t.ID] == 0 {
				st.LastCheck[t.ID] = now
			}
		}
		state = st
		p.mu.Lock()
		p.state = st
		p.mu.Unlock()
	}

	runCtx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	p.baseCtx = runCtx
	p.cancel = cancel
	p.mu.Unlock()

	p.wg.Add(1)
	go p.tickLoop(runCtx)

	enabled := true
	if state != nil {
		state.ensureMaps()
		p.mu.Lock()
		enabled = state.Settings.Enabled
		p.mu.Unlock()
	}
	m := p.Manifest()
	return &pluginsdk.InitResponse{
		OK:         true,
		Enabled:    enabled,
		SidebarNav: m.SidebarNav,
		CronJobs:   m.CronJobs,
	}, nil
}

func (p *BrushFlowPlugin) Stop(ctx context.Context) error {
	p.mu.Lock()
	cancel := p.cancel
	p.cancel = nil
	state := p.state
	dataDir := p.dataDir
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if state != nil && dataDir != "" {
		if err := saveState(dataDir, state); err != nil {
			log.Printf("[BrushFlow] 停止时保存状态失败: %v", err)
		}
	}
	return nil
}

func (p *BrushFlowPlugin) RuntimeStatus(_ context.Context) (bool, []pluginsdk.SidebarNavItem, []pluginsdk.CronJobSpec) {
	m := p.Manifest()
	return p.isEnabled(), m.SidebarNav, nil
}

func (p *BrushFlowPlugin) isEnabled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state != nil && p.state.Settings.Enabled
}

func (p *BrushFlowPlugin) tickLoop(ctx context.Context) {
	defer p.wg.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.tick(ctx)
		}
	}
}

func (p *BrushFlowPlugin) tick(ctx context.Context) {
	if !p.isEnabled() {
		return
	}
	now := time.Now()

	type dueTask struct {
		id string
		op string
	}
	var due []dueTask

	p.mu.Lock()
	if p.state == nil {
		p.mu.Unlock()
		return
	}
	for _, task := range p.state.Tasks {
		if task == nil || !task.Enabled || !p.state.Settings.Enabled {
			continue
		}
		rt := p.state.Runtime[task.ID]
		if rt != nil && (rt.State == "queued" || rt.State == "running") {
			continue
		}

		brushDue := false
		if task.Cron != "" {
			key := now.Format("2006-01-02 15:04")
			if cronMatches(task.Cron, now) && p.lastCronFired[task.ID] != key {
				p.lastCronFired[task.ID] = key
				brushDue = true
			}
		} else {
			last := p.state.LastBrush[task.ID]
			if last == 0 || now.Unix()-last >= int64(task.BrushInterval)*60 {
				brushDue = true
			}
		}
		if brushDue {
			due = append(due, dueTask{task.ID, "brush"})
			continue
		}

		checkDue := false
		lastCheck := p.state.LastCheck[task.ID]
		if task.DelNoFree {
			if expiry, ok := p.nextPromotionExpiryLocked(task, now); ok && !now.Before(expiry) && lastCheck < expiry.Unix() {
				checkDue = true
			}
		}
		if !checkDue && (lastCheck == 0 || now.Unix()-lastCheck >= int64(task.CheckInterval)*60) {
			checkDue = true
		}
		if checkDue {
			due = append(due, dueTask{task.ID, "check"})
		}
	}
	p.mu.Unlock()

	for _, d := range due {
		if err := p.enqueueTaskOperation(d.id, d.op); err != nil {
			infoLog("[BrushFlow] 排队 %s 任务 %s 跳过: %v", d.op, d.id, err)
		}
	}
}

// nextPromotionExpiryLocked 返回任务中下一项未完成下载的促销截止时间（需持有 p.mu）。
func (p *BrushFlowPlugin) nextPromotionExpiryLocked(task *TaskConfig, now time.Time) (time.Time, bool) {
	if !task.DelNoFree || task.Freeleech == "" {
		return time.Time{}, false
	}
	var earliest time.Time
	for _, rec := range p.state.Torrents[task.ID] {
		if rec == nil || rec.Deleted || rec.Freedate == "" || recordComplete(rec) {
			continue
		}
		exp, ok := parseSiteTime(rec.Freedate, task.TimezoneOffset)
		if !ok || !exp.After(now) {
			continue
		}
		if earliest.IsZero() || exp.Before(earliest) {
			earliest = exp
		}
	}
	if earliest.IsZero() {
		return time.Time{}, false
	}
	return earliest, true
}

func (p *BrushFlowPlugin) taskSnapshot(id string) (*TaskConfig, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return nil, false
	}
	t := findTaskLocked(p.state, id)
	if t == nil {
		return nil, false
	}
	cp := *t
	return &cp, true
}

func findTaskLocked(st *State, id string) *TaskConfig {
	if st == nil {
		return nil
	}
	for _, t := range st.Tasks {
		if t != nil && t.ID == id {
			return t
		}
	}
	return nil
}

func (p *BrushFlowPlugin) saveLocked() {
	if p.state == nil || p.dataDir == "" {
		return
	}
	if err := saveState(p.dataDir, p.state); err != nil {
		log.Printf("[BrushFlow] 保存状态失败: %v", err)
	}
}

// HandleAction 由 api.go 中的分发器实现。
func (p *BrushFlowPlugin) HandleAction(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	return p.handleAction(ctx, req)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(pluginsdk.APIResponse{Success: false, Message: msg})
}

func decodeTaskBody(req *pluginsdk.ActionRequest) ([]byte, error) {
	if req == nil || len(req.Body) == 0 {
		return nil, errors.New("请求体不能为空")
	}
	return req.Body, nil
}
