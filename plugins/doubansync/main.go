package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type DoubanSyncPlugin struct {
	mu      sync.Mutex
	host    HostAPI
	dataDir string
	state   *State

	runLock sync.Mutex
	running bool

	baseCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

var (
	_ pluginsdk.Plugin              = (*DoubanSyncPlugin)(nil)
	_ pluginsdk.RuntimeStatusPlugin = (*DoubanSyncPlugin)(nil)
	_ pluginsdk.EventPlugin         = (*DoubanSyncPlugin)(nil)
)

func main() {
	pluginsdk.Serve(&DoubanSyncPlugin{})
}

func (p *DoubanSyncPlugin) Manifest() pluginsdk.Manifest {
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
		ID:               pluginID,
		StorageNamespace: pluginID,
		Name:             pluginName,
		Version:          pluginVersion,
		Description:      "同步豆瓣用户「想看」列表并自动添加到 MoviePilot-Neo 订阅。移植自 MoviePilot 原版插件「豆瓣想看」，感谢原作者 jxxghp、dwhmofly。",
		Author:           "Kev1nT (Neo 移植)",
		AuthorURL:        "https://github.com/Kev1nT/mp-neo-plugins",
		Icon:             "icon.svg",
		Label:            "豆瓣,想看,订阅",
		Order:            22,
		AuthLevel:        2,
		Binary:           "doubansync",
		Permissions: []string{
			pluginsdk.PermConfigRead,
			pluginsdk.PermConfigWrite,
			pluginsdk.PermSubscribeRead,
			pluginsdk.PermSubscribeWrite,
			pluginsdk.PermMediaServerRead,
			pluginsdk.PermMediaRecognize,
			pluginsdk.PermMetadataRead,
			pluginsdk.PermNotifySend,
			pluginsdk.PermUIESM,
		},
		Resources: pluginsdk.ResourcesSpec{MaxMemoryMB: 128},
		ActionRoutes: []pluginsdk.ActionRouteSpec{
			{Prefix: "/status", MinRole: "admin"},
			{Prefix: "/settings", MinRole: "admin"},
			{Prefix: "/run", MinRole: "admin", TimeoutSeconds: 600},
			{Prefix: "/history", MinRole: "admin"},
			{Prefix: "/debug", MinRole: "admin"},
		},
		CronJobs: []pluginsdk.CronJobSpec{
			{ID: pluginID, Name: "豆瓣想看定时同步", Expr: defaultCronExpr, Action: "/run"},
		},
		SidebarNav: []pluginsdk.SidebarNavItem{
			{NavKey: "doubansync", Title: pluginName, Icon: "film", Section: "automation", Permission: "admin", Order: 22},
		},
		Events: []string{pluginsdk.EventPluginAction},
		Commands: []pluginsdk.PluginCommandSpec{
			{Cmd: "/douban_sync", Action: "douban_sync", Title: "同步豆瓣想看", Desc: "立即抓取已配置豆瓣用户的「想看」列表并添加订阅", Category: "订阅"},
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

func (p *DoubanSyncPlugin) Init(ctx context.Context, host *pluginsdk.HostClient, req pluginsdk.InitRequest) (*pluginsdk.InitResponse, error) {
	var h HostAPI
	if host != nil {
		h = host
	}
	return p.initWithHost(ctx, h, req)
}

func (p *DoubanSyncPlugin) initWithHost(_ context.Context, host HostAPI, req pluginsdk.InitRequest) (*pluginsdk.InitResponse, error) {
	dataDir := strings.TrimSpace(req.DataDir)
	if dataDir == "" {
		dataDir = strings.TrimSpace(os.Getenv("MP_PLUGIN_DATA_DIR"))
	}
	if dataDir == "" {
		dataDir = filepath.Join(".", "doubansync-data")
	}
	st, existed, err := loadState(dataDir)
	if err != nil {
		return nil, err
	}
	// 仅在本地尚无状态文件，或上次设置已成功同步回宿主时才用 req.Config 合并，
	// 防止宿主保存的旧配置在插件重启后静默覆盖用户最新的本地设置。
	if len(req.Config) > 0 && (!existed || st.HostConfigSynced) {
		st.Settings = mergeConfigFromMap(st.Settings, req.Config)
		st.HostConfigSynced = true
		_ = saveState(dataDir, st)
	}
	runCtx, cancel := context.WithCancel(context.Background())

	p.mu.Lock()
	p.host = host
	p.dataDir = dataDir
	p.state = st
	if p.cancel != nil {
		p.cancel()
	}
	p.baseCtx = runCtx
	p.cancel = cancel
	p.mu.Unlock()

	pluginsdk.LogInfo("DoubanSync 插件已初始化", map[string]any{
		"enabled": st.Settings.Enabled,
		"users":   len(st.Settings.UserIDs()),
		"cron":    st.Settings.EffectiveCron(),
	})
	m := p.Manifest()
	return &pluginsdk.InitResponse{
		OK:         true,
		Enabled:    st.Settings.Enabled,
		SidebarNav: m.SidebarNav,
		CronJobs:   p.cronJobs(),
	}, nil
}

func (p *DoubanSyncPlugin) Stop(ctx context.Context) error {
	p.mu.Lock()
	cancel := p.cancel
	p.cancel = nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	waitCtx := ctx
	var waitCancel context.CancelFunc
	if waitCtx == nil {
		waitCtx, waitCancel = context.WithTimeout(context.Background(), 2500*time.Millisecond)
		defer waitCancel()
	} else if _, hasDeadline := waitCtx.Deadline(); !hasDeadline {
		waitCtx, waitCancel = context.WithTimeout(waitCtx, 2500*time.Millisecond)
		defer waitCancel()
	}
	select {
	case <-done:
		p.mu.Lock()
		if p.state != nil && p.dataDir != "" {
			if err := saveState(p.dataDir, p.state); err != nil {
				pluginsdk.LogWarn("停止时保存豆瓣想看状态失败", map[string]any{"error": err.Error()})
			}
		}
		p.mu.Unlock()
	case <-waitCtx.Done():
		pluginsdk.LogWarn("停止等待豆瓣想看后台任务超时，跳过关停落盘以避免并发写状态")
	}
	return nil
}

func (p *DoubanSyncPlugin) RuntimeStatus(_ context.Context) (bool, []pluginsdk.SidebarNavItem, []pluginsdk.CronJobSpec) {
	m := p.Manifest()
	return p.isEnabled(), m.SidebarNav, p.cronJobs()
}

func (p *DoubanSyncPlugin) HandleAction(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	return p.handleAction(ctx, req)
}

func (p *DoubanSyncPlugin) OnCron(_ context.Context, jobID string) error {
	if jobID != "" && jobID != pluginID {
		return nil
	}
	if !p.isEnabled() {
		return nil
	}
	if _, started := p.launchRun(); !started {
		pluginsdk.LogInfo("豆瓣想看定时同步跳过：已有同步任务运行中")
	}
	return nil
}

func (p *DoubanSyncPlugin) isEnabled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state != nil && p.state.Settings.Enabled
}

func (p *DoubanSyncPlugin) isRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

func (p *DoubanSyncPlugin) cronJobs() []pluginsdk.CronJobSpec {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil || !p.state.Settings.Enabled {
		return []pluginsdk.CronJobSpec{}
	}
	return []pluginsdk.CronJobSpec{
		{
			ID:          pluginID,
			Name:        "豆瓣想看定时同步",
			Expr:        p.state.Settings.EffectiveCron(),
			Action:      "/run",
			Description: "抓取已配置豆瓣用户的「想看」列表并自动添加订阅",
		},
	}
}

func (p *DoubanSyncPlugin) getHost() HostAPI {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.host
}

func (p *DoubanSyncPlugin) snapshotState() (Config, []HistoryRecord) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return DefaultConfig(), []HistoryRecord{}
	}
	history := p.state.History
	if history == nil {
		history = []HistoryRecord{}
	}
	out := make([]HistoryRecord, len(history))
	copy(out, history)
	return p.state.Settings, out
}

// appendHistory 在持锁状态下向最新历史切片增量去重追加单条记录并落盘，避免覆写并发删除或清空操作。
func (p *DoubanSyncPlugin) appendHistory(rec HistoryRecord) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return
	}
	if p.state.History == nil {
		p.state.History = []HistoryRecord{}
	}
	src := strings.ToLower(strings.TrimSpace(rec.MediaSource))
	id := strings.TrimSpace(rec.MediaID)
	replaced := false
	for i := range p.state.History {
		if strings.ToLower(strings.TrimSpace(p.state.History[i].MediaSource)) == src &&
			strings.TrimSpace(p.state.History[i].MediaID) == id {
			p.state.History[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		p.state.History = append(p.state.History, rec)
	}
	p.state.History = trimHistory(p.state.History)
	if err := saveState(p.dataDir, p.state); err != nil {
		pluginsdk.LogWarn("保存豆瓣想看历史失败", map[string]any{"error": err.Error()})
	}
}

// launchRun 抢占运行锁并在后台执行一次同步；返回完成通知通道与是否启动成功。
func (p *DoubanSyncPlugin) launchRun() (chan *RunReport, bool) {
	if !p.runLock.TryLock() {
		return nil, false
	}
	p.mu.Lock()
	p.running = true
	ctx := p.baseCtx
	p.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan *RunReport, 1)
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		defer p.runLock.Unlock()
		report := p.runSync(ctx)
		p.mu.Lock()
		p.running = false
		if p.state != nil {
			p.state.LastRun = report
			if err := saveState(p.dataDir, p.state); err != nil {
				pluginsdk.LogWarn("保存豆瓣想看运行报告失败", map[string]any{"error": err.Error()})
			}
		}
		p.mu.Unlock()
		done <- report
		close(done)
	}()
	return done, true
}

// OnEvent 处理宿主投递的 IM 远程命令（/douban_sync）：立即触发一次同步并回复结果。
func (p *DoubanSyncPlugin) OnEvent(_ context.Context, ev pluginsdk.PluginEvent) error {
	if ev.Type != pluginsdk.EventPluginAction {
		return nil
	}
	raw, err := json.Marshal(ev.Payload)
	if err != nil {
		return nil
	}
	var data pluginsdk.PluginActionEventData
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil
	}
	if pid := strings.TrimSpace(data.PluginID); pid != "" && !strings.EqualFold(pid, pluginID) {
		return nil
	}
	action := strings.ToLower(strings.TrimSpace(data.Action))
	command := strings.ToLower(strings.TrimSpace(data.Command))
	if action != "douban_sync" && command != "/douban_sync" && command != "douban_sync" {
		return nil
	}
	host := p.getHost()
	if host == nil {
		return nil
	}
	reply := func(title, text string) {
		if strings.TrimSpace(data.Channel) == "" {
			return
		}
		sendCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := host.SendMessage(sendCtx, pluginsdk.NotifyMessageRequest{
			Channel: data.Channel,
			ChatID:  data.ChatID,
			UserID:  data.UserID,
			Source:  pluginID,
			MType:   "SiteMessage",
			Title:   title,
			Text:    text,
		}); err != nil {
			pluginsdk.LogWarn("回复豆瓣想看远程命令失败", map[string]any{"error": err.Error()})
		}
	}
	cfg, _ := p.snapshotState()
	if len(cfg.UserIDs()) == 0 {
		reply("豆瓣想看同步", "未配置豆瓣用户 ID，请先在插件工作台填写并保存。")
		return nil
	}
	done, started := p.launchRun()
	if !started {
		reply("豆瓣想看同步", "已有同步任务运行中，请稍候。")
		return nil
	}
	reply("开始同步豆瓣想看 ...", "正在抓取豆瓣「想看」列表")
	if done != nil {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			report := <-done
			msg := "同步完成"
			if report != nil && strings.TrimSpace(report.Message) != "" {
				msg = report.Message
			}
			reply("同步豆瓣想看数据完成！", msg)
		}()
	}
	return nil
}
