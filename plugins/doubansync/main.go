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
			pluginsdk.PermSubscribeRead,
			pluginsdk.PermSubscribeWrite,
			pluginsdk.PermMediaServerRead,
			pluginsdk.PermMediaRecognize,
			pluginsdk.PermMetadataRead,
			pluginsdk.PermNotifySend,
			pluginsdk.PermUIESM,
		},
		Resources: pluginsdk.ResourcesSpec{MaxMemoryMB: 128},
		SidebarNav: []pluginsdk.SidebarNavItem{
			{NavKey: "doubansync", Title: pluginName, Icon: "film", Section: "automation", Permission: "admin", Order: 22},
		},
		UI: pluginsdk.UISpec{Mode: pluginsdk.RenderModeHybrid, IframeEntry: "ui/index.html", MountProtocol: pluginsdk.MountProtocolIframe},
	}
}

func (p *DoubanSyncPlugin) Init(ctx context.Context, host *pluginsdk.HostClient, req pluginsdk.InitRequest) (*pluginsdk.InitResponse, error) {
	dataDir := strings.TrimSpace(req.DataDir)
	if dataDir == "" {
		dataDir = strings.TrimSpace(os.Getenv("MP_PLUGIN_DATA_DIR"))
	}
	if dataDir == "" {
		dataDir = filepath.Join(".", "doubansync-data")
	}
	st, err := loadState(dataDir)
	if err != nil {
		return nil, err
	}
	if len(req.Config) > 0 {
		st.Settings = mergeConfigFromMap(st.Settings, req.Config)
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
	state := p.state
	dataDir := p.dataDir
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
	case <-waitCtx.Done():
	}
	if state != nil && dataDir != "" {
		if err := saveState(dataDir, state); err != nil {
			pluginsdk.LogWarn("停止时保存豆瓣想看状态失败", map[string]any{"error": err.Error()})
		}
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
		return nil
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

func (p *DoubanSyncPlugin) persistHistory(history []HistoryRecord) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return
	}
	if history == nil {
		history = []HistoryRecord{}
	}
	p.state.History = append([]HistoryRecord(nil), history...)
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
		if _, err := host.SendMessage(context.Background(), pluginsdk.NotifyMessageRequest{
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
		go func() {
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
