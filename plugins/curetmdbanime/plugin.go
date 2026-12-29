package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	pluginID            = "CureTMDbAnime"
	kvHistoryStateKey   = "correction_history_v1"
	kvRemoteRulesKey    = "remote_rules_cache_v1"
	kvUpstreamSampleKey = "upstream_monitor_v1"

	cronJobRulesRefresh    = "CureTMDbAnime_RulesRefresh"
	cronJobUpstreamMonitor = "CureTMDbAnime_UpstreamMonitor"

	metaCacheTTL           = 30 * time.Minute
	metaNegCacheTTL        = 45 * time.Second
	metaCacheMax           = 1024
	defaultPersistDebounce = 500 * time.Millisecond
	kvPersistTimeout       = 4 * time.Second
)

// cureHostClient 抽象宿主 UDS 能力桥方法（遵循最小权限原则，仅依赖 metadata:read / kv / config）。
type cureHostClient interface {
	KVGet(ctx context.Context, key string, dst any) (bool, error)
	KVSet(ctx context.Context, key string, value any) error
	ConfigSave(ctx context.Context, cfg map[string]any) error
	GetTMDBMetadata(ctx context.Context, mediaType string, tmdbID int, language string) (*pluginsdk.TMDBMetadataResponse, error)
	GetTMDBTVEpisodes(ctx context.Context, tmdbID int, season *int) (*pluginsdk.TMDBTVEpisodesResponse, error)
	NetFetch(ctx context.Context, req pluginsdk.NetFetchRequest) (*pluginsdk.NetFetchResponse, error)
}

// HostCapabilitiesView 向前端反馈当前宿主装配的只读能力状态。
type HostCapabilitiesView struct {
	CoreVersion    string `json:"core_version,omitempty"`
	EpisodeRemap   bool   `json:"episode_remap"`
	TMDBTVEpisodes bool   `json:"tmdb_tv_episodes"`
	NetFetch       bool   `json:"net_fetch"`
}

type cachedHostShowMeta struct {
	tmdbID         int
	title          string
	year           string
	isAnime        bool
	seasons        map[int][]int
	episodeAirs    []EpisodeAirRecord
	seasonDates    map[int]time.Time
	countFinalized bool
	failed         bool
	expiresAt      time.Time
}

// clone 返回完整深拷贝，彻底杜绝并发协程读写共享 map/slice 触发 runtime fatal。
func (m cachedHostShowMeta) clone() cachedHostShowMeta {
	cp := m
	if len(m.seasons) > 0 {
		cp.seasons = make(map[int][]int, len(m.seasons))
		for k, v := range m.seasons {
			cp.seasons[k] = append([]int(nil), v...)
		}
	} else {
		cp.seasons = make(map[int][]int)
	}
	if len(m.episodeAirs) > 0 {
		cp.episodeAirs = make([]EpisodeAirRecord, len(m.episodeAirs))
		for i, rec := range m.episodeAirs {
			if rec.AirDate != nil {
				d := *rec.AirDate
				rec.AirDate = &d
			}
			cp.episodeAirs[i] = rec
		}
	}
	if len(m.seasonDates) > 0 {
		cp.seasonDates = make(map[int]time.Time, len(m.seasonDates))
		for k, v := range m.seasonDates {
			cp.seasonDates[k] = v
		}
	} else {
		cp.seasonDates = make(map[int]time.Time)
	}
	return cp
}

type persistedRemoteRules struct {
	SourceURL   string              `json:"source_url"`
	RefreshedAt string              `json:"refreshed_at"`
	Rules       map[string]CureRule `json:"rules"`
}

// bgGeneration 为每代生命周期封装独立的 Context 与 WaitGroup，避免重用 WaitGroup 触发 panic。
type bgGeneration struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// CureTMDbAnimePlugin 是 CureTMDbAnime 的 MoviePilot-Neo-Go 纯 Go 原生插件主控。
type CureTMDbAnimePlugin struct {
	opMu        sync.Mutex // 串行化 Init / Stop / 配置保存 / 自定义规则编辑 / 代理控制
	initialized bool

	mu       sync.RWMutex
	cfg      Config
	host     cureHostClient
	rawHost  *pluginsdk.HostClient
	hostCaps HostCapabilitiesView
	fetcher  *PublicHTTPFetcher
	rules    *RuleStore
	proxy    *BuiltinTMDBProxy
	external *ExternalServiceClient
	monitor  *UpstreamMonitor
	history  *HistoryStore
	nowFunc  func() time.Time

	metaMu    sync.RWMutex
	metaCache map[int]cachedHostShowMeta
	metaSF    sfGroup[*cachedHostShowMeta]

	extHealthMu sync.RWMutex
	extHealth   *ExternalHealthInfo

	bgMu      sync.Mutex
	bgGen     *bgGeneration
	bgStopped bool

	rulesCronRunning    atomic.Bool
	upstreamCronRunning atomic.Bool

	kvWriteMu       sync.Mutex
	persistMu       sync.Mutex
	persistCh       chan struct{}
	persistStopCh   chan struct{}
	persistDoneCh   chan struct{}
	persistRunning  bool
	persistStopped  bool
	persistDebounce time.Duration
}

// NewPlugin 创建默认未启用的 CureTMDbAnime 原生插件实例。
func NewPlugin() *CureTMDbAnimePlugin {
	rules := NewRuleStore()
	def := DefaultConfig()
	return &CureTMDbAnimePlugin{
		cfg:       def,
		rules:     rules,
		proxy:     NewBuiltinTMDBProxy(rules),
		external:  NewExternalServiceClient(),
		monitor:   NewUpstreamMonitor(),
		history:   NewHistoryStore(def.HistoryMaxRecords),
		metaCache: make(map[int]cachedHostShowMeta),
	}
}

func (p *CureTMDbAnimePlugin) now() time.Time {
	if p.nowFunc != nil {
		return p.nowFunc()
	}
	return time.Now()
}

func (p *CureTMDbAnimePlugin) Manifest() pluginsdk.Manifest {
	return pluginsdk.Manifest{
		APIVersion:       1,
		Runtime:          pluginsdk.RuntimeBinary,
		ID:               pluginID,
		StorageNamespace: pluginID,
		Name:             "番剧分季修正 (CTMDbA)",
		Version:          "1.0.1",
		MinCoreVersion:   "1.0.16",
		Description:      "番剧多季拆分与季集映射修正（Go 原生移植）：内置轻量纯 Go TMDB 分季代理（兼容 v3 Key 与 v4 Bearer，亦支持对接外部 CureTMDbAnime 容器或免代理反向合并模式），结合 CureTMDb 规则库、本地自定义规则与 6 级级联决策引擎，通过 episode.remap Hook 无入侵完成搜索、RSS、订阅与整理全链路番剧季集修正与跨季拆分。",
		Author:           "Attente / wikrin (Go native port)",
		AuthorURL:        "https://github.com/wikrin/MoviePilot-Plugins",
		Icon:             "icon.png",
		Label:            "动漫,番剧,TMDB,分季,季集修正",
		Order:            45,
		AuthLevel:        1,
		Binary:           "curetmdbanime",
		Permissions: []string{
			pluginsdk.PermConfigRead,
			pluginsdk.PermConfigWrite,
			pluginsdk.PermKVRead,
			pluginsdk.PermKVWrite,
			pluginsdk.PermMetadataRead,
			pluginsdk.PermNetFetch,
			pluginsdk.PermUIESM,
		},
		Hooks: []string{
			pluginsdk.HookEpisodeRemap,
		},
		Resources: pluginsdk.ResourcesSpec{
			MaxMemoryMB: 192,
		},
		SidebarNav: []pluginsdk.SidebarNavItem{
			{
				NavKey:     "main",
				Title:      "番剧分季修正",
				Icon:       "film",
				Section:    "automation",
				Permission: "manage",
				Order:      45,
			},
		},
		UI: pluginsdk.UISpec{
			Mode:          pluginsdk.RenderModeHybrid,
			ESMEntry:      "ui/dist/index.mjs",
			MountProtocol: "legacy_react",
		},
	}
}

func (p *CureTMDbAnimePlugin) Init(ctx context.Context, host *pluginsdk.HostClient, req pluginsdk.InitRequest) (*pluginsdk.InitResponse, error) {
	p.opMu.Lock()
	defer p.opMu.Unlock()

	p.mu.RLock()
	prevCfg := p.cfg
	p.mu.RUnlock()

	cfg, cfgErr := ConfigFromMap(req.Config)
	if cfgErr != nil {
		if p.initialized {
			// 热更新阶段配置非法时保留旧状态并返回 OK: false，触发宿主自动回滚
			return &pluginsdk.InitResponse{
				OK:         false,
				Message:    redactSensitive("配置校验失败: " + cfgErr.Error()),
				Enabled:    prevCfg.Enabled,
				SidebarNav: p.Manifest().SidebarNav,
				CronJobs:   p.cronJobs(prevCfg),
			}, nil
		}
		// 冷启动阶段兜底降级为禁用，防止旧脏配置导致进程无限崩溃循环
		cfg = DefaultConfig()
		cfg.Enabled = false
		pluginsdk.LogWarn("初始化配置解析失败，已暂缓启用请检查配置: " + redactSensitive(cfgErr.Error()))
	} else if p.initialized {
		cfg.PreserveMaskedSecrets(prevCfg)
		if validated, valErr := cfg.NormalizeAndValidate(); valErr != nil {
			return &pluginsdk.InitResponse{
				OK:         false,
				Message:    redactSensitive("配置校验失败: " + valErr.Error()),
				Enabled:    prevCfg.Enabled,
				SidebarNav: p.Manifest().SidebarNav,
				CronJobs:   p.cronJobs(prevCfg),
			}, nil
		} else {
			cfg = validated
		}
	}

	p.stopBackgroundTasks(ctx)
	p.stopAndFlushPersistWorker(ctx)
	p.proxy.Stop(ctx)

	caps := detectHostCapabilities(ctx, host, req)
	var hostIface cureHostClient
	if host != nil {
		hostIface = host
	}
	fetcher := NewPublicHTTPFetcher(hostIface, caps.NetFetch)

	p.mu.Lock()
	p.cfg = cfg
	p.host = hostIface
	p.rawHost = host
	p.hostCaps = caps
	p.fetcher = fetcher
	p.mu.Unlock()

	p.history.SetMaxRecords(cfg.HistoryMaxRecords)
	if err := p.rules.SetCustomRulesJSON(cfg.CustomRulesJSON); err != nil {
		pluginsdk.LogWarn("解析本地自定义规则失败: " + redactSensitive(err.Error()))
	}
	p.proxy.ClearCache()
	p.external.ClearCache()
	p.clearMetaCache()

	p.persistMu.Lock()
	p.persistStopped = false
	p.persistMu.Unlock()

	p.bgMu.Lock()
	p.bgStopped = false
	p.bgMu.Unlock()

	// 仅在冷启动首次初始化时从 KV 恢复历史与缓存，避免热更新覆盖内存中尚未刷盘的新记录
	if !p.initialized && hostIface != nil {
		p.loadPersistedState(ctx, hostIface)
	}
	p.initialized = true

	if err := p.applyRuntimeServicesLocked(ctx, cfg, fetcher); err != nil {
		pluginsdk.LogWarn("运行时服务启动告警: " + redactSensitive(err.Error()))
	}

	return &pluginsdk.InitResponse{
		OK:         true,
		Enabled:    cfg.Enabled,
		SidebarNav: p.Manifest().SidebarNav,
		CronJobs:   p.cronJobs(cfg),
	}, nil
}

func (p *CureTMDbAnimePlugin) Stop(ctx context.Context) error {
	p.opMu.Lock()
	defer p.opMu.Unlock()

	p.mu.Lock()
	p.cfg.Enabled = false
	p.mu.Unlock()

	p.bgMu.Lock()
	p.bgStopped = true
	p.bgMu.Unlock()

	p.stopBackgroundTasks(ctx)
	p.proxy.Stop(ctx)
	p.stopAndFlushPersistWorker(ctx)
	return nil
}

func (p *CureTMDbAnimePlugin) RuntimeStatus(_ context.Context) (bool, []pluginsdk.SidebarNavItem, []pluginsdk.CronJobSpec) {
	p.mu.RLock()
	cfg := p.cfg
	p.mu.RUnlock()
	return cfg.Enabled, p.Manifest().SidebarNav, p.cronJobs(cfg)
}

func (p *CureTMDbAnimePlugin) cronJobs(cfg Config) []pluginsdk.CronJobSpec {
	jobs := make([]pluginsdk.CronJobSpec, 0, 2)
	if !cfg.Enabled {
		return jobs
	}
	if strings.TrimSpace(cfg.CureSourceURL) != "" {
		jobs = append(jobs, pluginsdk.CronJobSpec{
			ID:          cronJobRulesRefresh,
			Name:        "番剧分季规则源定时刷新",
			Expr:        "0 */6 * * *",
			Description: "定期从 CureTMDb 规则源同步最新番剧分季表并备份至 KV",
		})
	}
	jobs = append(jobs, pluginsdk.CronJobSpec{
		ID:          cronJobUpstreamMonitor,
		Name:        "番剧分季上游连通性定时巡检",
		Expr:        "*/30 * * * *",
		Description: "每 30 分钟巡检 TMDB / TVDB / Bangumi / 规则源连通性与延迟并滚动统计 24 小时指标",
	})
	return jobs
}

// OnCron 同步执行并尊重宿主 ctx，内部单飞互斥防重入；未知 jobID 显式返回错误。
func (p *CureTMDbAnimePlugin) OnCron(ctx context.Context, jobID string) error {
	p.mu.RLock()
	enabled := p.cfg.Enabled
	p.mu.RUnlock()
	if !enabled {
		return nil
	}
	switch jobID {
	case cronJobRulesRefresh:
		if !p.rulesCronRunning.CompareAndSwap(false, true) {
			return nil
		}
		defer p.rulesCronRunning.Store(false)
		_, err := p.RefreshRemoteRules(ctx)
		return err
	case cronJobUpstreamMonitor:
		if !p.upstreamCronRunning.CompareAndSwap(false, true) {
			return nil
		}
		defer p.upstreamCronRunning.Store(false)
		p.collectAutoUpstreamSample(ctx)
		return nil
	default:
		return fmt.Errorf("未知定时任务 ID: %s", jobID)
	}
}

func (p *CureTMDbAnimePlugin) UISchema(_ context.Context) (*pluginsdk.UISchema, error) {
	m := p.Manifest()
	return &pluginsdk.UISchema{
		SchemaVersion: pluginsdk.UISchemaVersion,
		PluginID:      m.ID,
		Title:         m.Name,
		Subtitle:      m.Description,
		RenderMode:    m.UI.Mode,
		ESMEntry:      m.UI.ESMEntry,
	}, nil
}

// ==================== episode.remap 同步批量 Hook ====================

// OnEpisodeRemap 实现 pluginsdk.EpisodeRemapPlugin，在搜索/RSS/订阅/整理全链路无入侵执行 6 级级联季集修正。
func (p *CureTMDbAnimePlugin) OnEpisodeRemap(ctx context.Context, req pluginsdk.EpisodeRemapRequest) (pluginsdk.EpisodeRemapResponse, error) {
	p.mu.RLock()
	cfg := p.cfg
	p.mu.RUnlock()

	if !cfg.Enabled || !cfg.EnableCorrection || len(req.Items) == 0 {
		return pluginsdk.EpisodeRemapResponse{}, nil
	}

	scene := strings.TrimSpace(req.Scene)
	if scene == "" {
		scene = "search"
	}

	// 计算本次批次网络查询截止时间（预留 350ms 余量，绝不触发宿主 2s 超时熔断）
	budgetDeadline := time.Now().Add(1500 * time.Millisecond)
	if dl, ok := ctx.Deadline(); ok {
		if safe := dl.Add(-350 * time.Millisecond); safe.Before(budgetDeadline) {
			budgetDeadline = safe
		}
	}

	engine := NewRangeDecisionEngine(cfg.GraceEpisodes, cfg.AssumeSeasonByWindow)
	results := make([]pluginsdk.EpisodeRemapResult, 0)
	recordedAny := false

	type ctxEntry struct {
		admitted bool
		showCtx  ShowContext
	}
	batchCache := make(map[string]*ctxEntry)

	for _, item := range req.Items {
		if item.TMDBID <= 0 {
			continue
		}
		if item.MediaType != "" && (item.MediaType == "电影" || strings.EqualFold(item.MediaType, "movie")) {
			continue
		}

		origRange, okRange := ParseEpisodeRangeFromRemapItem(item)
		if !okRange {
			continue
		}

		// 选定 TMDB 剧集组时跳过：当前不以标准 TMDB 季表覆盖用户指定的剧集组
		if strings.TrimSpace(item.EpisodeGroup) != "" {
			p.history.Record(CorrectionRecord{
				TMDBID:           item.TMDBID,
				MediaTitle:       firstNonEmptyStr(item.MediaTitle, p.ruleName(item.TMDBID), fmt.Sprintf("TMDB #%d", item.TMDBID)),
				ResourceTitle:    item.Title,
				ResourceSubtitle: item.Subtitle,
				Scene:            scene,
				Result:           ResultSkipped,
				OriginalRange:    origRange.Format(),
				FinalRange:       origRange.Format(),
				Reason:           "已指定自定义剧集组，跳过标准分季修正",
			})
			recordedAny = true
			continue
		}

		ctxKey := fmt.Sprintf("%d|%s|%d", item.TMDBID, cfg.RemapDirection, origRange.Begin.Season)
		ce, okCE := batchCache[ctxKey]
		if !okCE {
			admitted, sc := p.resolveShowContextForItem(ctx, cfg, item.TMDBID, origRange.Begin.Season, budgetDeadline)
			ce = &ctxEntry{admitted: admitted, showCtx: sc}
			batchCache[ctxKey] = ce
		}
		if !ce.admitted {
			continue
		}

		release := ReleaseInfo{
			Title:       item.Title,
			Subtitle:    item.Subtitle,
			ParsedRange: origRange,
			Year:        ParseYearInt(item.Year),
			PublishDate: ParseFlexibleDate(item.PublishTime),
		}
		decision := engine.Decide(release, ce.showCtx)

		resStatus := ResultUnchanged
		if decision.Skipped {
			resStatus = ResultSkipped
		} else if decision.Changed {
			resStatus = ResultChanged
			results = append(results, decisionToSDKResult(item.Index, decision))
		}

		p.history.Record(CorrectionRecord{
			TMDBID:           item.TMDBID,
			MediaTitle:       firstNonEmptyStr(item.MediaTitle, p.ruleName(item.TMDBID), fmt.Sprintf("TMDB #%d", item.TMDBID)),
			ResourceTitle:    item.Title,
			ResourceSubtitle: item.Subtitle,
			Scene:            scene,
			Result:           resStatus,
			Strategy:         decision.Strategy,
			StrategyName:     decision.StrategyName,
			OriginalRange:    origRange.Format(),
			FinalRange:       decision.FinalRange.Format(),
			Reason:           decision.Reason,
		})
		recordedAny = true
	}

	if recordedAny {
		p.scheduleHistoryPersist()
	}
	return pluginsdk.EpisodeRemapResponse{Results: results}, nil
}

func decisionToSDKResult(index int, d RangeDecision) pluginsdk.EpisodeRemapResult {
	res := pluginsdk.EpisodeRemapResult{
		Index:   index,
		Updated: true,
		Source:  pluginID,
	}
	if len(d.Segments) > 0 {
		res.Segments = d.Segments
		return res
	}
	bs := d.FinalRange.Begin.Season
	es := d.FinalRange.End.Season
	be := d.FinalRange.Begin.Episode
	ee := d.FinalRange.End.Episode
	res.BeginSeason = &bs
	res.EndSeason = &es
	res.BeginEpisode = &be
	res.EndEpisode = &ee
	if d.FinalRange.IsSameSeason() {
		res.SeasonList = []int{bs}
		eps := make([]int, 0, ee-be+1)
		for ep := be; ep <= ee; ep++ {
			eps = append(eps, ep)
		}
		res.EpisodeList = eps
		total := len(eps)
		res.TotalEpisode = &total
	}
	return res
}

func (p *CureTMDbAnimePlugin) ruleName(tmdbID int) string {
	if r, _, ok := p.rules.Lookup(tmdbID); ok && r.Name != "" {
		return r.Name
	}
	return ""
}

// resolveShowContextForItem 单次合并完成番剧准入检查、显式映射装配与按需宿主元数据加载，
// 规则命中且无需播出窗口时零网络回查（微秒级），避免击穿宿主 2s 硬超时。
func (p *CureTMDbAnimePlugin) resolveShowContextForItem(ctx context.Context, cfg Config, tmdbID, origSeason int, deadline time.Time) (bool, ShowContext) {
	explicitMap := make(map[EpisodePoint]EpisodePoint)
	var plan *SplitPlan
	var fromExternal bool

	// 1. 优先尝试外部映射或本地/远程规则库（零回环延迟）
	if cfg.ServiceMode == ServiceModeExternal {
		if extMap, err := p.fetchExternalMappingWithBudget(ctx, cfg.ExternalURL, tmdbID, deadline); err == nil && len(extMap) > 0 {
			fromExternal = true
			if cfg.RemapDirection == RemapDirectionMerge {
				for k, v := range extMap {
					explicitMap[v] = k
				}
			} else {
				explicitMap = extMap
			}
		}
	}
	if len(explicitMap) == 0 {
		plan = p.proxy.LookupMappingPlan(tmdbID)
		if plan != nil {
			if cfg.RemapDirection == RemapDirectionMerge {
				explicitMap = clonePointMap(plan.SplitToOrig)
			} else {
				explicitMap = clonePointMap(plan.OrigToSplit)
			}
		}
	}

	hasExplicit := len(explicitMap) > 0

	// 2. 快路径：规则/外部映射已命中且未开启播出窗口推季 -> 直接构造上下文，零网络回查！
	if hasExplicit && !cfg.AssumeSeasonByWindow {
		var targetSeasons map[int][]int
		if plan != nil {
			if cfg.RemapDirection == RemapDirectionMerge {
				targetSeasons = plan.OrigSeasonEps
			} else {
				targetSeasons = plan.SplitSeasonEps
			}
		} else {
			targetSeasons = inferSeasonsFromMappingTargets(explicitMap)
		}
		return true, BuildShowContext(tmdbID, "", cfg.RemapDirection, targetSeasons, nil, nil, explicitMap, false, cfg.ProductionCycleGapDays)
	}

	// 3. 按需回查宿主元数据（带 singleflight 与短时负缓存）
	needEpisodes := cfg.AssumeSeasonByWindow
	hostMeta := p.getOrFetchHostShowMeta(ctx, tmdbID, deadline, needEpisodes)

	// 番剧准入检查
	if cfg.AnimeOnly && !hasExplicit {
		if hostMeta != nil {
			if !hostMeta.isAnime {
				return false, ShowContext{}
			}
		} else if !fromExternal {
			return false, ShowContext{}
		}
	}

	var targetSeasons map[int][]int
	var epAirs []EpisodeAirRecord
	var seasonDates map[int]time.Time
	var countFinalized bool

	if hostMeta != nil {
		targetSeasons = hostMeta.seasons
		epAirs = hostMeta.episodeAirs
		seasonDates = hostMeta.seasonDates
		countFinalized = hostMeta.countFinalized
		// 当原季不在已知季中且尚未加载逐集日期时，补拉一次逐集日期以支持制作周期切分
		if !needEpisodes && len(epAirs) == 0 && origSeason > 0 && len(hostMeta.seasons[origSeason]) == 0 {
			if enriched := p.getOrFetchHostShowMeta(ctx, tmdbID, deadline, true); enriched != nil {
				targetSeasons = enriched.seasons
				epAirs = enriched.episodeAirs
				seasonDates = enriched.seasonDates
			}
		}
	}

	// 4. 合并规则/外部映射拓扑并同步校准逐集日期坐标系
	if plan != nil {
		if cfg.RemapDirection == RemapDirectionMerge {
			targetSeasons = plan.OrigSeasonEps
		} else {
			targetSeasons = plan.SplitSeasonEps
			// 若宿主未走代理（日期仍挂在原始未拆分坐标上），用 OrigToSplit 转换日期坐标到逻辑多季
			if len(epAirs) > 0 && !seasonDatesMatchSplit(epAirs, plan.SplitSeasonEps) {
				epAirs, seasonDates = remapEpisodeAirsByMapping(epAirs, plan.OrigToSplit)
			}
		}
	} else if len(explicitMap) > 0 {
		inferred := inferSeasonsFromMappingTargets(explicitMap)
		targetSeasons = mergeSeasonEpisodeMaps(targetSeasons, inferred)
	}

	return true, BuildShowContext(
		tmdbID,
		"",
		cfg.RemapDirection,
		targetSeasons,
		epAirs,
		seasonDates,
		explicitMap,
		countFinalized,
		cfg.ProductionCycleGapDays,
	)
}

func seasonDatesMatchSplit(airs []EpisodeAirRecord, splitSeasons map[int][]int) bool {
	if len(splitSeasons) <= 1 {
		return true
	}
	for _, a := range airs {
		if a.Season > 1 {
			return true
		}
	}
	return false
}

func remapEpisodeAirsByMapping(airs []EpisodeAirRecord, mapping map[EpisodePoint]EpisodePoint) ([]EpisodeAirRecord, map[int]time.Time) {
	outAirs := make([]EpisodeAirRecord, 0, len(airs))
	seasonStarts := make(map[int]time.Time)
	for _, a := range airs {
		pt := EpisodePoint{Season: a.Season, Episode: a.Episode}
		if dst, ok := mapping[pt]; ok {
			pt = dst
		}
		var dPtr *time.Time
		if a.AirDate != nil {
			d := dateOnly(*a.AirDate)
			dPtr = &d
			if cur, exists := seasonStarts[pt.Season]; !exists || d.Before(cur) {
				seasonStarts[pt.Season] = d
			}
		}
		outAirs = append(outAirs, EpisodeAirRecord{
			Season:  pt.Season,
			Episode: pt.Episode,
			AirDate: dPtr,
		})
	}
	return outAirs, seasonStarts
}

func mergeSeasonEpisodeMaps(base, extra map[int][]int) map[int][]int {
	out := make(map[int][]int, len(base)+len(extra))
	for s, eps := range base {
		out[s] = append([]int(nil), eps...)
	}
	for s, eps := range extra {
		out[s] = sanitizePositiveSorted(append(out[s], eps...))
	}
	return out
}

func inferSeasonsFromMappingTargets(m map[EpisodePoint]EpisodePoint) map[int][]int {
	bySeason := make(map[int][]int)
	for _, dst := range m {
		if dst.Valid() {
			bySeason[dst.Season] = append(bySeason[dst.Season], dst.Episode)
		}
	}
	for s, eps := range bySeason {
		bySeason[s] = sanitizePositiveSorted(eps)
	}
	return bySeason
}

func (p *CureTMDbAnimePlugin) fetchExternalMappingWithBudget(ctx context.Context, baseURL string, tmdbID int, deadline time.Time) (map[EpisodePoint]EpisodePoint, error) {
	rem := time.Until(deadline)
	if rem < 120*time.Millisecond {
		return nil, context.DeadlineExceeded
	}
	if rem > 800*time.Millisecond {
		rem = 800 * time.Millisecond
	}
	return p.external.FetchMapping(ctx, baseURL, tmdbID, rem)
}

func (p *CureTMDbAnimePlugin) getOrFetchHostShowMeta(ctx context.Context, tmdbID int, deadline time.Time, includeEpisodes bool) *cachedHostShowMeta {
	now := p.now()
	p.metaMu.RLock()
	entry, ok := p.metaCache[tmdbID]
	p.metaMu.RUnlock()
	fresh := ok && now.Before(entry.expiresAt)
	if fresh {
		if entry.failed {
			return nil
		}
		if !includeEpisodes || len(entry.episodeAirs) > 0 {
			cp := entry.clone()
			return &cp
		}
	}

	p.mu.RLock()
	host := p.host
	hasEps := p.hostCaps.TMDBTVEpisodes
	p.mu.RUnlock()
	if host == nil {
		return nil
	}

	rem := time.Until(deadline)
	if rem < 150*time.Millisecond {
		if fresh && !entry.failed {
			cp := entry.clone()
			return &cp
		}
		return nil
	}
	if rem > 600*time.Millisecond {
		rem = 600 * time.Millisecond
	}

	sfKey := fmt.Sprintf("%d:%v", tmdbID, includeEpisodes)
	res, _ := p.metaSF.Do(sfKey, func() (*cachedHostShowMeta, error) {
		// double-check
		nowInner := p.now()
		p.metaMu.RLock()
		e2, ok2 := p.metaCache[tmdbID]
		p.metaMu.RUnlock()
		fresh2 := ok2 && nowInner.Before(e2.expiresAt)
		if fresh2 {
			if e2.failed {
				return nil, nil
			}
			if !includeEpisodes || len(e2.episodeAirs) > 0 {
				cp := e2.clone()
				return &cp, nil
			}
		}

		reqCtx, cancel := context.WithTimeout(ctx, rem)
		defer cancel()

		var meta cachedHostShowMeta
		if fresh2 && !e2.failed {
			// 深拷贝后补拉逐集，彻底隔离并发读写
			meta = e2.clone()
			meta.expiresAt = nowInner.Add(metaCacheTTL)
		} else {
			meta = cachedHostShowMeta{
				tmdbID:      tmdbID,
				seasons:     make(map[int][]int),
				seasonDates: make(map[int]time.Time),
				expiresAt:   nowInner.Add(metaCacheTTL),
			}
			tmdbMeta, err := host.GetTMDBMetadata(reqCtx, "tv", tmdbID, "")
			if err != nil || tmdbMeta == nil {
				p.storeMetaCache(tmdbID, cachedHostShowMeta{
					tmdbID:    tmdbID,
					failed:    true,
					expiresAt: nowInner.Add(metaNegCacheTTL),
				})
				return nil, nil
			}
			meta.title = tmdbMeta.Title
			meta.year = tmdbMeta.Year
			for _, gid := range tmdbMeta.GenreIDs {
				if gid == animeGenreID {
					meta.isAnime = true
					break
				}
			}
			for _, g := range tmdbMeta.Genres {
				gl := strings.ToLower(strings.TrimSpace(g))
				if gl == "animation" || gl == "动画" || gl == "动漫" {
					meta.isAnime = true
					break
				}
			}
			for _, sm := range tmdbMeta.Seasons {
				sn, okSN := anyToInt(sm["season_number"])
				if !okSN || sn <= 0 {
					continue
				}
				var eps []int
				switch rawEps := sm["episodes"].(type) {
				case []int:
					eps = rawEps
				case []any:
					for _, item := range rawEps {
						if en, okE := anyToInt(item); okE && en > 0 {
							eps = append(eps, en)
						}
					}
				}
				if len(eps) == 0 {
					if cnt, okC := anyToInt(sm["episode_count"]); okC && cnt > 0 {
						if cnt > maxRuleEpisodeCount {
							cnt = maxRuleEpisodeCount
						}
						for i := 1; i <= cnt; i++ {
							eps = append(eps, i)
						}
					}
				}
				if clean := sanitizePositiveSorted(eps); len(clean) > 0 {
					meta.seasons[sn] = clean
				}
			}
		}

		if includeEpisodes && hasEps && len(meta.episodeAirs) == 0 && time.Until(deadline) > 180*time.Millisecond {
			if epResp, err := host.GetTMDBTVEpisodes(reqCtx, tmdbID, nil); err == nil && epResp != nil {
				airs := make([]EpisodeAirRecord, 0, len(epResp.Episodes))
				for _, ep := range epResp.Episodes {
					if ep.SeasonNumber <= 0 || ep.EpisodeNumber <= 0 {
						continue
					}
					airs = append(airs, EpisodeAirRecord{
						Season:  ep.SeasonNumber,
						Episode: ep.EpisodeNumber,
						AirDate: ParseFlexibleDate(ep.AirDate),
					})
					meta.seasons[ep.SeasonNumber] = append(meta.seasons[ep.SeasonNumber], ep.EpisodeNumber)
				}
				for _, s := range epResp.Seasons {
					if s.SeasonNumber > 0 {
						if d := ParseFlexibleDate(s.AirDate); d != nil {
							meta.seasonDates[s.SeasonNumber] = *d
						}
					}
				}
				for s, eps := range meta.seasons {
					meta.seasons[s] = sanitizePositiveSorted(eps)
				}
				meta.episodeAirs = airs
			}
		}

		p.storeMetaCache(tmdbID, meta.clone())
		return &meta, nil
	})
	if res == nil {
		return nil
	}
	cp := res.clone()
	return &cp
}

func (p *CureTMDbAnimePlugin) storeMetaCache(tmdbID int, val cachedHostShowMeta) {
	now := p.now()
	p.metaMu.Lock()
	if len(p.metaCache) >= metaCacheMax {
		for k, v := range p.metaCache {
			if now.After(v.expiresAt) {
				delete(p.metaCache, k)
			}
		}
		if len(p.metaCache) >= metaCacheMax {
			type pair struct {
				k   int
				exp time.Time
			}
			list := make([]pair, 0, len(p.metaCache))
			for k, v := range p.metaCache {
				list = append(list, pair{k: k, exp: v.expiresAt})
			}
			sort.Slice(list, func(i, j int) bool { return list[i].exp.Before(list[j].exp) })
			for i := 0; i < metaCacheMax/4 && i < len(list); i++ {
				delete(p.metaCache, list[i].k)
			}
		}
	}
	p.metaCache[tmdbID] = val
	p.metaMu.Unlock()
}

// ==================== Action HTTP API ====================

func (p *CureTMDbAnimePlugin) HandleAction(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	if req == nil {
		return pluginsdk.Fail("请求为空")
	}
	action := "/" + strings.TrimPrefix(strings.TrimSpace(req.Action), "/")
	method := strings.ToUpper(strings.TrimSpace(req.Method))

	switch {
	case action == "/overview" && method == http.MethodGet:
		return pluginsdk.OK(p.buildOverview())

	case action == "/config" && method == http.MethodPost:
		return p.handleSaveConfig(ctx, req)

	case action == "/proxy/control" && method == http.MethodPost:
		return p.handleProxyControl(ctx, req)

	case action == "/rules/refresh" && method == http.MethodPost:
		summary, err := p.RefreshRemoteRules(ctx)
		if err != nil {
			// 业务失败按 pluginsdk 约定返回 HTTP 200 {success: false, data}，确保前端能同步更新 summary.last_error
			return pluginsdk.JSON(http.StatusOK, pluginsdk.APIResponse{
				Success: false,
				Message: redactSensitive(err.Error()),
				Data:    map[string]any{"summary": summary},
			})
		}
		return pluginsdk.OK(
			map[string]any{"summary": summary},
			fmt.Sprintf("规则源刷新完成，共加载 %d 部番剧分季规则", summary.RemoteCount),
		)

	case action == "/rules/list" && method == http.MethodGet:
		q := req.Query["query"]
		src := req.Query["source"]
		page := parseIntOr(req.Query["page"], 1)
		pageSize := parseIntOr(req.Query["page_size"], 30)
		items, total := p.rules.List(q, src, page, pageSize)
		return pluginsdk.OK(map[string]any{
			"items":     items,
			"total":     total,
			"page":      page,
			"page_size": pageSize,
			"summary":   p.rules.Summary(),
		})

	case action == "/rules/custom" && method == http.MethodPost:
		return p.handleEditCustomRule(ctx, req)

	case action == "/upstreams/probe" && method == http.MethodPost:
		p.mu.RLock()
		cfg := p.cfg
		fetcher := p.fetcher
		p.mu.RUnlock()
		items := ProbeAllLive(ctx, cfg, fetcher, p.external)
		var extHealth *ExternalHealthInfo
		if cfg.ServiceMode == ServiceModeExternal {
			h := p.external.ProbeHealth(ctx, cfg.ExternalURL, cfg.ManagementToken)
			extHealth = &h
			p.extHealthMu.Lock()
			p.extHealth = extHealth
			p.extHealthMu.Unlock()
		}
		return pluginsdk.OK(map[string]any{
			"checked_at":      p.now().Unix(),
			"items":           items,
			"external_health": extHealth,
		})

	case action == "/upstreams/history" && method == http.MethodGet:
		return pluginsdk.OK(p.monitor.Snapshot())

	case action == "/history" && method == http.MethodGet:
		q := req.Query["query"]
		resFilter := req.Query["result"]
		sceneFilter := req.Query["scene"]
		page := parseIntOr(req.Query["page"], 1)
		pageSize := parseIntOr(req.Query["page_size"], 20)
		return pluginsdk.OK(p.history.Query(q, resFilter, sceneFilter, page, pageSize))

	case action == "/history/cleanup" && method == http.MethodPost:
		return p.handleCleanupHistory(ctx, req)

	case action == "/sandbox/test" && method == http.MethodPost:
		return p.handleSandboxTest(ctx, req)

	default:
		return pluginsdk.JSON(http.StatusNotFound, pluginsdk.APIResponse{
			Success: false,
			Message: "未知动作端点: " + action,
		})
	}
}

func (p *CureTMDbAnimePlugin) buildOverview() map[string]any {
	p.mu.RLock()
	cfg := p.cfg
	caps := p.hostCaps
	p.mu.RUnlock()

	p.extHealthMu.RLock()
	var extHealth *ExternalHealthInfo
	if p.extHealth != nil {
		cp := *p.extHealth
		extHealth = &cp
	}
	p.extHealthMu.RUnlock()

	return map[string]any{
		"config":            cfg.MaskedCopy(),
		"proxy_status":      p.proxy.Status(),
		"external_health":   extHealth,
		"host_capabilities": caps,
		"rules_summary":     p.rules.Summary(),
		"stats":             p.history.Stats(),
		"effective_address": cfg.EffectiveServiceAddress(),
	}
}

func (p *CureTMDbAnimePlugin) handleSaveConfig(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	p.opMu.Lock()
	defer p.opMu.Unlock()

	var raw map[string]any
	if err := req.DecodeJSON(&raw); err != nil {
		return pluginsdk.Fail("配置 JSON 解析失败: " + redactSensitive(err.Error()))
	}
	cfg, err := ConfigFromMap(raw)
	if err != nil {
		return pluginsdk.Fail(redactSensitive(err.Error()))
	}

	p.mu.RLock()
	prev := p.cfg
	host := p.host
	fetcher := p.fetcher
	p.mu.RUnlock()

	cfg.PreserveMaskedSecrets(prev)
	if cfg, err = cfg.NormalizeAndValidate(); err != nil {
		return pluginsdk.Fail(redactSensitive(err.Error()))
	}

	if host != nil {
		if err := host.ConfigSave(ctx, cfg.ToMap()); err != nil {
			return pluginsdk.Fail("持久化配置失败: " + redactSensitive(err.Error()))
		}
	}

	p.mu.Lock()
	p.cfg = cfg
	p.mu.Unlock()

	p.history.SetMaxRecords(cfg.HistoryMaxRecords)
	_ = p.rules.SetCustomRulesJSON(cfg.CustomRulesJSON)
	p.proxy.ClearCache()
	p.external.ClearCache()
	p.clearMetaCache()

	if err := p.applyRuntimeServicesLocked(ctx, cfg, fetcher); err != nil {
		return pluginsdk.OK(map[string]any{
			"warning":  redactSensitive(err.Error()),
			"overview": p.buildOverview(),
		}, "配置已保存，但运行时服务启动存在告警")
	}
	return pluginsdk.OK(map[string]any{
		"overview": p.buildOverview(),
	}, "配置已保存并热应用")
}

func (p *CureTMDbAnimePlugin) handleProxyControl(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	p.opMu.Lock()
	defer p.opMu.Unlock()

	var body struct {
		Action string `json:"action"` // start | stop | restart | probe
	}
	if err := req.DecodeJSON(&body); err != nil {
		return pluginsdk.Fail("请求体无效")
	}
	action := strings.ToLower(strings.TrimSpace(body.Action))
	p.mu.RLock()
	cfg := p.cfg
	fetcher := p.fetcher
	p.mu.RUnlock()

	switch action {
	case "probe":
		if cfg.ServiceMode == ServiceModeExternal {
			h := p.external.ProbeHealth(ctx, cfg.ExternalURL, cfg.ManagementToken)
			p.extHealthMu.Lock()
			p.extHealth = &h
			p.extHealthMu.Unlock()
			return pluginsdk.OK(map[string]any{"connected": h.Connected, "external_health": h, "overview": p.buildOverview()})
		}
		st := p.proxy.Status()
		return pluginsdk.OK(map[string]any{"connected": st.Running, "proxy_status": st, "overview": p.buildOverview()})

	case "stop":
		if cfg.ServiceMode != ServiceModeBuiltin {
			return pluginsdk.JSON(http.StatusOK, pluginsdk.APIResponse{Success: false, Message: "仅内置代理模式支持启停控制", Data: map[string]any{"overview": p.buildOverview()}})
		}
		p.proxy.Stop(ctx)
		return pluginsdk.OK(map[string]any{"overview": p.buildOverview()}, "内置 TMDB 分季代理已停止")

	case "start", "restart":
		if cfg.ServiceMode != ServiceModeBuiltin {
			return pluginsdk.JSON(http.StatusOK, pluginsdk.APIResponse{Success: false, Message: "仅内置代理模式支持启停控制", Data: map[string]any{"overview": p.buildOverview()}})
		}
		if !cfg.Enabled {
			return pluginsdk.JSON(http.StatusOK, pluginsdk.APIResponse{Success: false, Message: "请先启用插件并保存配置", Data: map[string]any{"overview": p.buildOverview()}})
		}
		if err := p.proxy.Start(cfg, fetcher); err != nil {
			return pluginsdk.JSON(http.StatusOK, pluginsdk.APIResponse{
				Success: false,
				Message: redactSensitive(err.Error()),
				Data:    map[string]any{"overview": p.buildOverview()},
			})
		}
		return pluginsdk.OK(map[string]any{"overview": p.buildOverview()}, "内置 TMDB 分季代理已就绪")

	default:
		return pluginsdk.Fail("不支持的控制操作: " + action)
	}
}

func (p *CureTMDbAnimePlugin) handleEditCustomRule(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	p.opMu.Lock()
	defer p.opMu.Unlock()

	var body struct {
		Action  string           `json:"action"` // upsert | delete
		TMDBID  int              `json:"tmdb_id"`
		Name    string           `json:"name"`
		Seasons []CureSeasonRule `json:"seasons"`
	}
	if err := req.DecodeJSON(&body); err != nil {
		return pluginsdk.Fail("请求体解析失败")
	}
	if body.TMDBID <= 0 {
		return pluginsdk.Fail("TMDB ID 必须为正整数")
	}

	p.mu.RLock()
	cfg := p.cfg
	host := p.host
	p.mu.RUnlock()

	curMap, err := ParseCureRulesJSON([]byte(cfg.CustomRulesJSON), false)
	if err != nil {
		curMap = make(map[int]CureRule)
	}

	switch strings.ToLower(strings.TrimSpace(body.Action)) {
	case "delete":
		delete(curMap, body.TMDBID)
	default:
		if len(body.Seasons) == 0 {
			return pluginsdk.Fail("至少需要配置 1 个季度拆分条目")
		}
		curMap[body.TMDBID] = CureRule{
			Name:    strings.TrimSpace(body.Name),
			Seasons: body.Seasons,
		}
	}

	rawOut := make(map[string]CureRule, len(curMap))
	for id, r := range curMap {
		rawOut[strconv.Itoa(id)] = r
	}
	var nextJSON string
	if len(rawOut) > 0 {
		buf, mErr := json.MarshalIndent(rawOut, "", "  ")
		if mErr != nil {
			return pluginsdk.Fail(redactSensitive(mErr.Error()))
		}
		nextJSON = string(buf)
		if _, valErr := ParseCureRulesJSON(buf, true); valErr != nil {
			return pluginsdk.Fail(redactSensitive(valErr.Error()))
		}
	}

	cfg.CustomRulesJSON = nextJSON
	if host != nil {
		if err := host.ConfigSave(ctx, cfg.ToMap()); err != nil {
			return pluginsdk.Fail("保存自定义规则失败: " + redactSensitive(err.Error()))
		}
	}
	p.mu.Lock()
	p.cfg = cfg
	p.mu.Unlock()
	_ = p.rules.SetCustomRulesJSON(nextJSON)
	p.proxy.ClearCache()
	p.clearMetaCache()

	return pluginsdk.OK(map[string]any{
		"custom_rules_json": nextJSON,
		"summary":           p.rules.Summary(),
	}, "自定义番剧规则已更新")
}

func (p *CureTMDbAnimePlugin) handleCleanupHistory(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		Scope     string `json:"scope"` // all | filtered
		Query     string `json:"query"`
		Result    string `json:"result"`
		Scene     string `json:"scene"`
		Confirmed bool   `json:"confirmed"`
	}
	if err := req.DecodeJSON(&body); err != nil {
		return pluginsdk.Fail("请求体解析失败")
	}
	if !body.Confirmed {
		return pluginsdk.Fail("请先确认清理范围")
	}
	scope := strings.ToLower(strings.TrimSpace(body.Scope))
	if scope != "all" && scope != "filtered" {
		scope = "filtered"
	}
	removed := p.history.Cleanup(scope, body.Query, body.Result, body.Scene)
	p.flushHistoryNow(ctx)
	return pluginsdk.OK(map[string]any{
		"removed": removed,
		"stats":   p.history.Stats(),
	}, fmt.Sprintf("已清理 %d 条修正历史", removed))
}

func (p *CureTMDbAnimePlugin) handleSandboxTest(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		TMDBID               int    `json:"tmdb_id"`
		Title                string `json:"title"`
		Subtitle             string `json:"subtitle"`
		Year                 string `json:"year"`
		PublishTime          string `json:"publish_time"`
		BeginSeason          int    `json:"begin_season"`
		EndSeason            int    `json:"end_season"`
		BeginEpisode         int    `json:"begin_episode"`
		EndEpisode           int    `json:"end_episode"`
		Scene                string `json:"scene"`
		Direction            string `json:"direction"`
		AssumeSeasonByWindow *bool  `json:"assume_season_by_window,omitempty"`
		MockSeasons          string `json:"mock_seasons,omitempty"`      // 作品季集拓扑（如 "1:24,2:24"）
		MockRuleSeasons      string `json:"mock_rule_seasons,omitempty"` // 规则库未命中时的模拟分季规则（如 "1:24,2:24"）
	}
	if err := req.DecodeJSON(&body); err != nil {
		return pluginsdk.Fail("沙盒入参解析失败")
	}
	if body.BeginSeason <= 0 {
		body.BeginSeason = 1
	}
	if body.EndSeason < body.BeginSeason {
		body.EndSeason = body.BeginSeason
	}
	if body.BeginEpisode <= 0 {
		return pluginsdk.Fail("起始集号必须为正整数")
	}
	// 仅在同季范围时校验 EndEpisode >= BeginEpisode，保留跨季输入（如 S01E12-S02E01）的合法性
	if body.EndSeason == body.BeginSeason && body.EndEpisode < body.BeginEpisode {
		body.EndEpisode = body.BeginEpisode
	}
	if body.EndEpisode <= 0 {
		body.EndEpisode = body.BeginEpisode
	}
	if body.EndSeason == body.BeginSeason && body.EndEpisode-body.BeginEpisode+1 > maxRemapEpisodeSpan {
		return pluginsdk.Fail(fmt.Sprintf("集数范围跨度不能超过 %d 集", maxRemapEpisodeSpan))
	}

	p.mu.RLock()
	cfg := p.cfg
	p.mu.RUnlock()

	if d := strings.ToLower(strings.TrimSpace(body.Direction)); d == RemapDirectionSplit || d == RemapDirectionMerge {
		cfg.RemapDirection = d
	}
	if body.AssumeSeasonByWindow != nil {
		cfg.AssumeSeasonByWindow = *body.AssumeSeasonByWindow
	}

	origRange := EpisodeRange{
		Begin: EpisodePoint{Season: body.BeginSeason, Episode: body.BeginEpisode},
		End:   EpisodePoint{Season: body.EndSeason, Episode: body.EndEpisode},
	}

	ruleMatchedSource := ""
	var matchedRule *CureRule
	if body.TMDBID > 0 {
		if r, src, ok := p.rules.Lookup(body.TMDBID); ok {
			ruleMatchedSource = src
			matchedRule = &r
		}
	}
	// 若规则库尚未加载且沙盒传入了 mock_rule_seasons，构造临时模拟规则确保预置案例开箱可演示
	if matchedRule == nil && strings.TrimSpace(body.MockRuleSeasons) != "" {
		if seasons := parseMockRuleSeasonsSpec(body.MockRuleSeasons); len(seasons) > 0 {
			r := CureRule{Name: "沙盒模拟规则", Seasons: seasons}
			matchedRule = &r
			ruleMatchedSource = "mock"
		}
	}

	deadline := time.Now().Add(4 * time.Second)
	var showCtx ShowContext
	if strings.TrimSpace(body.MockSeasons) != "" || ruleMatchedSource == "mock" {
		mockSeasons := parseMockSeasonsSpec(body.MockSeasons)
		explicit := map[EpisodePoint]EpisodePoint{}
		if matchedRule != nil {
			plan := BuildSplitPlanFromRule(body.TMDBID, *matchedRule, ruleMatchedSource, nil)
			if plan != nil {
				if cfg.RemapDirection == RemapDirectionMerge {
					explicit = plan.SplitToOrig
					if len(mockSeasons) == 0 {
						mockSeasons = plan.OrigSeasonEps
					}
				} else {
					explicit = plan.OrigToSplit
					if len(mockSeasons) == 0 {
						mockSeasons = plan.SplitSeasonEps
					}
				}
			}
		}
		showCtx = BuildShowContext(body.TMDBID, "", cfg.RemapDirection, mockSeasons, nil, nil, explicit, false, cfg.ProductionCycleGapDays)
	} else {
		_, showCtx = p.resolveShowContextForItem(ctx, cfg, body.TMDBID, origRange.Begin.Season, deadline)
	}

	engine := NewRangeDecisionEngine(cfg.GraceEpisodes, cfg.AssumeSeasonByWindow)
	release := ReleaseInfo{
		Title:       firstNonEmptyStr(body.Title, fmt.Sprintf("Sandbox.Anime.%s", origRange.Format())),
		Subtitle:    body.Subtitle,
		ParsedRange: origRange,
		Year:        ParseYearInt(body.Year),
		PublishDate: ParseFlexibleDate(body.PublishTime),
	}
	decision := engine.Decide(release, showCtx)

	ruleName := ""
	if matchedRule != nil {
		ruleName = matchedRule.Name
	}

	return pluginsdk.OK(map[string]any{
		"original_range":      origRange.Format(),
		"final_range":         decision.FinalRange.Format(),
		"changed":             decision.Changed,
		"skipped":             decision.Skipped,
		"strategy":            decision.Strategy,
		"strategy_name":       decision.StrategyName,
		"reason":              decision.Reason,
		"segments":            decision.Segments,
		"rejected_candidates": decision.Rejected,
		"direction":           cfg.RemapDirection,
		"rule_source":         ruleMatchedSource,
		"rule_name":           ruleName,
		"mapping_size":        len(showCtx.ExplicitMapping),
		"known_season_counts": summarizeSeasonCounts(showCtx.SeasonEpisodes),
	})
}

// ==================== 后台任务、规则刷新与 KV 持久化 ====================

func (p *CureTMDbAnimePlugin) applyRuntimeServicesLocked(ctx context.Context, cfg Config, fetcher *PublicHTTPFetcher) error {
	if !cfg.Enabled {
		p.proxy.Stop(ctx)
		return nil
	}

	// 启动后台初次规则拉取（当内存尚未加载远程规则时）
	if cfg.CureSourceURL != "" && p.rules.Summary().RemoteCount == 0 {
		p.launchBackground(func(bgCtx context.Context) {
			if _, err := p.RefreshRemoteRules(bgCtx); err != nil {
				pluginsdk.LogWarn("首次加载 CureTMDb 规则失败（可稍后在插件页手动刷新）: " + redactSensitive(err.Error()))
			}
		})
	}

	switch cfg.ServiceMode {
	case ServiceModeBuiltin:
		return p.proxy.Start(cfg, fetcher)
	case ServiceModeExternal:
		p.proxy.Stop(ctx)
		p.launchBackground(func(bgCtx context.Context) {
			h := p.external.ProbeHealth(bgCtx, cfg.ExternalURL, cfg.ManagementToken)
			p.extHealthMu.Lock()
			p.extHealth = &h
			p.extHealthMu.Unlock()
		})
		return nil
	default:
		p.proxy.Stop(ctx)
		return nil
	}
}

// RefreshRemoteRules 从配置的 CureSourceURL 拉取并解析最新番剧分季规则，成功后写入 KV 冷启动备份。
func (p *CureTMDbAnimePlugin) RefreshRemoteRules(ctx context.Context) (RuleStoreSummary, error) {
	p.mu.RLock()
	cfg := p.cfg
	fetcher := p.fetcher
	host := p.host
	p.mu.RUnlock()

	if strings.TrimSpace(cfg.CureSourceURL) == "" {
		return p.rules.Summary(), errors.New("未配置规则源 URL")
	}
	if fetcher == nil {
		return p.rules.Summary(), errors.New("HTTP 客户端尚未初始化")
	}

	status, _, data, err := fetcher.Fetch(ctx, http.MethodGet, cfg.CureSourceURL, map[string]string{
		"Accept": "application/json",
	}, "", cfg.UseHostProxy, 20)
	if err != nil {
		p.rules.SetLastError(err.Error())
		return p.rules.Summary(), fmt.Errorf("拉取规则源失败: %w", err)
	}
	if status != http.StatusOK {
		msg := fmt.Sprintf("规则源返回 HTTP %d", status)
		p.rules.SetLastError(msg)
		return p.rules.Summary(), errors.New(msg)
	}

	parsed, err := ParseCureRulesJSON(data, false)
	if err != nil {
		p.rules.SetLastError(err.Error())
		return p.rules.Summary(), fmt.Errorf("解析规则源 JSON 失败: %w", err)
	}

	nowStr := p.now().Format("2006-01-02 15:04:05")
	p.rules.SetRemoteRules(parsed, cfg.CureSourceURL, nowStr)
	p.proxy.ClearCache()
	p.clearMetaCache()

	if host != nil {
		saveCtx, cancel := context.WithTimeout(ctx, kvPersistTimeout)
		defer cancel()
		p.kvWriteMu.Lock()
		_ = host.KVSet(saveCtx, kvRemoteRulesKey, persistedRemoteRules{
			SourceURL:   stripURLQueryAndFragment(cfg.CureSourceURL),
			RefreshedAt: nowStr,
			Rules:       p.rules.ExportRemoteRulesMap(),
		})
		p.kvWriteMu.Unlock()
	}

	summary := p.rules.Summary()
	pluginsdk.LogInfo(fmt.Sprintf("已更新 CureTMDb 规则库：远程 %d 部，自定义 %d 部", summary.RemoteCount, summary.CustomCount))
	return summary, nil
}

func (p *CureTMDbAnimePlugin) collectAutoUpstreamSample(ctx context.Context) {
	p.mu.RLock()
	cfg := p.cfg
	fetcher := p.fetcher
	host := p.host
	p.mu.RUnlock()

	if !cfg.Enabled {
		return
	}
	items := ProbeAllLive(ctx, cfg, fetcher, p.external)
	if p.monitor.RecordAutoSample(items) && host != nil {
		saveCtx, cancel := context.WithTimeout(ctx, kvPersistTimeout)
		defer cancel()
		p.kvWriteMu.Lock()
		_ = host.KVSet(saveCtx, kvUpstreamSampleKey, p.monitor.ExportSamples())
		p.kvWriteMu.Unlock()
	}
}

func (p *CureTMDbAnimePlugin) loadPersistedState(ctx context.Context, host cureHostClient) {
	var hist persistedHistoryState
	if found, err := host.KVGet(ctx, kvHistoryStateKey, &hist); err == nil && found {
		p.history.Load(hist)
	}
	var cachedRules persistedRemoteRules
	if found, err := host.KVGet(ctx, kvRemoteRulesKey, &cachedRules); err == nil && found && len(cachedRules.Rules) > 0 {
		rawBuf, mErr := json.Marshal(cachedRules.Rules)
		if mErr == nil {
			if parsed, pErr := ParseCureRulesJSON(rawBuf, false); pErr == nil && len(parsed) > 0 {
				p.rules.SetRemoteRules(parsed, cachedRules.SourceURL, cachedRules.RefreshedAt)
			}
		}
	}
	var samples []UpstreamBatchSample
	if found, err := host.KVGet(ctx, kvUpstreamSampleKey, &samples); err == nil && found && len(samples) > 0 {
		p.monitor.LoadSamples(samples)
	}
}

func (p *CureTMDbAnimePlugin) clearMetaCache() {
	p.metaMu.Lock()
	p.metaCache = make(map[int]cachedHostShowMeta)
	p.metaMu.Unlock()
}

func (p *CureTMDbAnimePlugin) launchBackground(fn func(ctx context.Context)) {
	p.bgMu.Lock()
	if p.bgStopped {
		p.bgMu.Unlock()
		return
	}
	if p.bgGen == nil {
		ctx, cancel := context.WithCancel(context.Background())
		p.bgGen = &bgGeneration{ctx: ctx, cancel: cancel}
	}
	gen := p.bgGen
	taskCtx, cancel := context.WithTimeout(gen.ctx, 30*time.Second)
	gen.wg.Add(1)
	p.bgMu.Unlock()

	go func() {
		defer cancel()
		defer gen.wg.Done()
		fn(taskCtx)
	}()
}

func (p *CureTMDbAnimePlugin) stopBackgroundTasks(ctx context.Context) {
	p.bgMu.Lock()
	gen := p.bgGen
	p.bgGen = nil
	p.bgMu.Unlock()
	if gen == nil {
		return
	}
	gen.cancel()
	done := make(chan struct{})
	go func() {
		gen.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
	}
}

func (p *CureTMDbAnimePlugin) scheduleHistoryPersist() {
	p.persistMu.Lock()
	if p.persistStopped {
		p.persistMu.Unlock()
		return
	}
	if !p.persistRunning {
		p.persistRunning = true
		p.persistCh = make(chan struct{}, 1)
		p.persistStopCh = make(chan struct{})
		p.persistDoneCh = make(chan struct{})
		debounce := p.persistDebounce
		if debounce <= 0 {
			debounce = defaultPersistDebounce
		}
		go p.runPersistWorker(debounce, p.persistCh, p.persistStopCh, p.persistDoneCh)
	}
	ch := p.persistCh
	p.persistMu.Unlock()

	select {
	case ch <- struct{}{}:
	default:
	}
}

func (p *CureTMDbAnimePlugin) runPersistWorker(debounce time.Duration, notifyCh <-chan struct{}, stopCh <-chan struct{}, doneCh chan<- struct{}) {
	defer close(doneCh)
	timer := time.NewTimer(debounce)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	pending := false
	for {
		select {
		case <-notifyCh:
			if !pending {
				timer.Reset(debounce)
				pending = true
			}
		case <-timer.C:
			pending = false
			p.flushHistoryNow(context.Background())
		case <-stopCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			p.flushHistoryNow(context.Background())
			return
		}
	}
}

func (p *CureTMDbAnimePlugin) stopAndFlushPersistWorker(ctx context.Context) {
	p.persistMu.Lock()
	p.persistStopped = true
	running := p.persistRunning
	stopCh := p.persistStopCh
	doneCh := p.persistDoneCh
	p.persistRunning = false
	p.persistCh = nil
	p.persistStopCh = nil
	p.persistDoneCh = nil
	p.persistMu.Unlock()

	if running && stopCh != nil {
		close(stopCh)
		select {
		case <-doneCh:
		case <-ctx.Done():
		case <-time.After(kvPersistTimeout):
		}
		return
	}
	p.flushHistoryNow(ctx)
}

func (p *CureTMDbAnimePlugin) flushHistoryNow(ctx context.Context) {
	p.mu.RLock()
	host := p.host
	p.mu.RUnlock()
	if host == nil {
		return
	}
	// 在 kvWriteMu 内部原子导出快照并写入 KV，防止并发 cleanup 与防抖刷盘乱序覆盖，且仅在写入成功后推进 flushedSeq
	p.kvWriteMu.Lock()
	defer p.kvWriteMu.Unlock()

	snap, seq, dirty := p.history.SnapshotForFlush()
	if !dirty {
		return
	}
	saveCtx, cancel := context.WithTimeout(ctx, kvPersistTimeout)
	defer cancel()
	if err := host.KVSet(saveCtx, kvHistoryStateKey, snap); err == nil {
		p.history.MarkFlushed(seq)
	}
}

func detectHostCapabilities(ctx context.Context, host *pluginsdk.HostClient, req pluginsdk.InitRequest) HostCapabilitiesView {
	view := HostCapabilitiesView{
		CoreVersion:    strings.TrimSpace(req.CoreVersion),
		EpisodeRemap:   req.HasHostFeature(pluginsdk.HostFeatureEpisodeRemapHook),
		TMDBTVEpisodes: req.HasHostFeature(pluginsdk.HostFeatureTMDBTVEpisodes),
		NetFetch:       req.HasHostFeature(pluginsdk.HostFeatureNetFetch),
	}
	if len(req.HostFeatures) == 0 && host != nil {
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if caps, err := host.GetHostCapabilities(probeCtx); err == nil && caps != nil {
			if view.CoreVersion == "" {
				view.CoreVersion = caps.CoreVersion
			}
			view.EpisodeRemap = caps.HasFeature(pluginsdk.HostFeatureEpisodeRemapHook)
			view.TMDBTVEpisodes = caps.HasFeature(pluginsdk.HostFeatureTMDBTVEpisodes)
			view.NetFetch = caps.HasFeature(pluginsdk.HostFeatureNetFetch)
		}
	}
	return view
}

func parseIntOr(raw string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return n
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func parseMockSeasonsSpec(spec string) map[int][]int {
	out := make(map[int][]int)
	for _, part := range strings.Split(spec, ",") {
		kv := strings.Split(strings.TrimSpace(part), ":")
		if len(kv) != 2 {
			continue
		}
		sn, errS := strconv.Atoi(strings.TrimSpace(kv[0]))
		cnt, errC := strconv.Atoi(strings.TrimSpace(kv[1]))
		if errS != nil || errC != nil || sn < 1 || cnt < 1 || cnt > maxRemapEpisodeSpan {
			continue
		}
		eps := make([]int, 0, cnt)
		for i := 1; i <= cnt; i++ {
			eps = append(eps, i)
		}
		out[sn] = eps
	}
	return out
}

func parseMockRuleSeasonsSpec(spec string) []CureSeasonRule {
	var out []CureSeasonRule
	for _, part := range strings.Split(spec, ",") {
		kv := strings.Split(strings.TrimSpace(part), ":")
		if len(kv) != 2 {
			continue
		}
		sn, errS := strconv.Atoi(strings.TrimSpace(kv[0]))
		cnt, errC := strconv.Atoi(strings.TrimSpace(kv[1]))
		if errS != nil || errC != nil || sn < 1 || cnt < 1 || cnt > maxRemapEpisodeSpan {
			continue
		}
		out = append(out, CureSeasonRule{
			SeasonNumber: sn,
			Name:         fmt.Sprintf("第 %d 季", sn),
			EpisodeCount: cnt,
		})
	}
	return out
}

func summarizeSeasonCounts(seasons map[int][]int) []map[string]int {
	sNums := make([]int, 0, len(seasons))
	for s := range seasons {
		sNums = append(sNums, s)
	}
	sort.Ints(sNums)
	out := make([]map[string]int, 0, len(sNums))
	for _, s := range sNums {
		out = append(out, map[string]int{
			"season": s,
			"count":  len(seasons[s]),
		})
	}
	return out
}
