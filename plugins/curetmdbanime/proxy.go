package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	proxyPlanCacheTTL      = 2 * time.Hour
	proxySeasonCacheTTL    = 30 * time.Minute
	proxyPlanCacheMax      = 1024
	proxySeasonCacheMax    = 256
	proxySeasonMaxBytes    = 32 << 20 // 32 MiB 上限，防止击穿 192MB 内存配额
	proxySelfLoopHeader    = "X-CureTMDb-Proxy-Hop"
	maxProxyConcurrentReqs = 32
)

var (
	reTVDetailPath     = regexp.MustCompile(`^/3/tv/(\d+)$`)
	reTVSeasonPath     = regexp.MustCompile(`^/3/tv/(\d+)/season/(\d+)$`)
	reTVSeasonSubPath  = regexp.MustCompile(`^/3/tv/(\d+)/season/(\d+)/(images|credits|external_ids|videos|translations)$`)
	reTVEpisodePath    = regexp.MustCompile(`^/3/tv/(\d+)/season/(\d+)/episode/(\d+)$`)
	reTVEpisodeSubPath = regexp.MustCompile(`^/3/tv/(\d+)/season/(\d+)/episode/(\d+)/(images|credits|translations)$`)
	reCacheMapPath     = regexp.MustCompile(`^/cache/mapping/(\d+)$`)
	reSafeLangTag      = regexp.MustCompile(`^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,4})?$`)
)

// sfCall / sfGroup 是零依赖轻量 singleflight，用于合并并发相同的缓存回源请求。
type sfCall[T any] struct {
	wg  sync.WaitGroup
	val T
	err error
}

type sfGroup[T any] struct {
	mu sync.Mutex
	m  map[string]*sfCall[T]
}

func (g *sfGroup[T]) Do(key string, fn func() (T, error)) (T, error) {
	g.mu.Lock()
	if g.m == nil {
		g.m = make(map[string]*sfCall[T])
	}
	if c, ok := g.m[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err
	}
	c := new(sfCall[T])
	c.wg.Add(1)
	g.m[key] = c
	g.mu.Unlock()

	c.val, c.err = fn()
	c.wg.Done()

	g.mu.Lock()
	delete(g.m, key)
	g.mu.Unlock()
	return c.val, c.err
}

type cachedSplitPlan struct {
	plan      *SplitPlan
	expiresAt time.Time
}

type cachedRawPayload struct {
	statusCode  int
	contentType string
	body        []byte
	expiresAt   time.Time
}

// BuiltinTMDBProxy 内嵌于插件进程的纯 Go TMDB 分季反向代理。
type BuiltinTMDBProxy struct {
	lifecycleMu sync.Mutex // 严格串行化 Start / Stop 生命周期操作

	mu         sync.RWMutex
	cfg        Config
	rules      *RuleStore
	fetcher    *PublicHTTPFetcher
	server     *http.Server
	listener   net.Listener
	running    bool
	listenAddr string
	startedAt  time.Time
	lastError  string

	reqCount    atomic.Int64
	rewriteHits atomic.Int64
	sem         chan struct{}

	cacheMu         sync.RWMutex
	planCache       map[int]cachedSplitPlan
	seasonCache     map[string]cachedRawPayload
	seasonCacheByte int64

	planSF   sfGroup[*SplitPlan]
	seasonSF sfGroup[[]byte]
}

func NewBuiltinTMDBProxy(rules *RuleStore) *BuiltinTMDBProxy {
	return &BuiltinTMDBProxy{
		rules:       rules,
		sem:         make(chan struct{}, maxProxyConcurrentReqs),
		planCache:   make(map[int]cachedSplitPlan),
		seasonCache: make(map[string]cachedRawPayload),
	}
}

// ProxyRuntimeStatus 描述内嵌代理的运行快照。
type ProxyRuntimeStatus struct {
	Running     bool   `json:"running"`
	ListenAddr  string `json:"listen_addr,omitempty"`
	AccessURL   string `json:"access_url,omitempty"`
	StartedAt   string `json:"started_at,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	ReqCount    int64  `json:"req_count"`
	RewriteHits int64  `json:"rewrite_hits"`
	CachedPlans int    `json:"cached_plans"`
}

func (p *BuiltinTMDBProxy) Status() ProxyRuntimeStatus {
	p.mu.RLock()
	st := ProxyRuntimeStatus{
		Running:     p.running,
		ListenAddr:  p.listenAddr,
		AccessURL:   p.cfg.LocalProxyBaseURL(),
		LastError:   p.lastError,
		ReqCount:    p.reqCount.Load(),
		RewriteHits: p.rewriteHits.Load(),
	}
	if !p.startedAt.IsZero() && p.running {
		st.StartedAt = p.startedAt.Format(time.RFC3339)
	}
	p.mu.RUnlock()

	p.cacheMu.RLock()
	st.CachedPlans = len(p.planCache)
	p.cacheMu.RUnlock()
	return st
}

// ClearCache 清空内置代理的计划与上游季详情缓存（规则更新或配置变更时调用）。
func (p *BuiltinTMDBProxy) ClearCache() {
	p.cacheMu.Lock()
	p.planCache = make(map[int]cachedSplitPlan)
	p.seasonCache = make(map[string]cachedRawPayload)
	p.seasonCacheByte = 0
	p.cacheMu.Unlock()
}

// Start 启动或热重启内置 TMDB 分季代理服务（串行互斥，无端口泄漏）。
func (p *BuiltinTMDBProxy) Start(cfg Config, fetcher *PublicHTTPFetcher) error {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	p.stopLocked(context.Background())

	bindAddr := net.JoinHostPort(cfg.ProxyBindHost, strconv.Itoa(cfg.ProxyPort))
	ln, err := net.Listen("tcp", bindAddr)
	if err != nil {
		p.mu.Lock()
		p.cfg = cfg
		p.lastError = redactSensitive(fmt.Sprintf("监听 %s 失败: %v", bindAddr, err))
		p.running = false
		p.mu.Unlock()
		return fmt.Errorf("内置 TMDB 代理监听 %s 失败: %w", bindAddr, err)
	}

	srv := &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	p.mu.Lock()
	p.cfg = cfg
	p.fetcher = fetcher
	p.server = srv
	p.listener = ln
	p.listenAddr = ln.Addr().String()
	p.startedAt = time.Now()
	p.lastError = ""
	p.running = true
	p.mu.Unlock()

	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			p.mu.Lock()
			if p.server == srv {
				p.running = false
				p.lastError = redactSensitive(serveErr.Error())
			}
			p.mu.Unlock()
			pluginsdk.LogWarn("内置 TMDB 分季代理异常退出: " + redactSensitive(serveErr.Error()))
		}
	}()

	pluginsdk.LogInfo(fmt.Sprintf("内置 TMDB 分季代理已启动: http://%s", ln.Addr().String()))
	return nil
}

// Stop 优雅关闭内置 TMDB 分季代理并释放端口（Shutdown 超时则强关）。
func (p *BuiltinTMDBProxy) Stop(ctx context.Context) {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()
	p.stopLocked(ctx)
}

func (p *BuiltinTMDBProxy) stopLocked(ctx context.Context) {
	p.mu.Lock()
	srv := p.server
	p.server = nil
	p.listener = nil
	p.running = false
	p.mu.Unlock()

	if srv != nil {
		shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutCtx); err != nil {
			_ = srv.Close()
		}
	}
}

// LookupMappingPlan 只读查询已缓存的代理分季计划或基于规则即时构建（绝不因外部调用覆写代理 planCache）。
func (p *BuiltinTMDBProxy) LookupMappingPlan(tmdbID int) *SplitPlan {
	if tmdbID <= 0 {
		return nil
	}
	if rule, src, ok := p.rules.Lookup(tmdbID); ok {
		if cached := p.getCachedPlan(tmdbID); cached != nil && cached.Source == src {
			return cached
		}
		return BuildSplitPlanFromRule(tmdbID, rule, src, nil)
	}
	return p.getCachedPlan(tmdbID)
}

func (p *BuiltinTMDBProxy) getCachedPlan(tmdbID int) *SplitPlan {
	p.cacheMu.RLock()
	entry, ok := p.planCache[tmdbID]
	p.cacheMu.RUnlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return nil
	}
	return entry.plan
}

func (p *BuiltinTMDBProxy) storePlan(tmdbID int, plan *SplitPlan) {
	if plan == nil {
		return
	}
	now := time.Now()
	p.cacheMu.Lock()
	if len(p.planCache) >= proxyPlanCacheMax {
		for k, v := range p.planCache {
			if now.After(v.expiresAt) {
				delete(p.planCache, k)
			}
		}
		// 仍满载时按最早过期强制淘汰 1/4，避免无界增长与锁内空转
		if len(p.planCache) >= proxyPlanCacheMax {
			evictOldestPlansLocked(p.planCache, proxyPlanCacheMax/4)
		}
	}
	p.planCache[tmdbID] = cachedSplitPlan{
		plan:      plan,
		expiresAt: now.Add(proxyPlanCacheTTL),
	}
	p.cacheMu.Unlock()
}

func evictOldestPlansLocked(m map[int]cachedSplitPlan, target int) {
	type pair struct {
		k   int
		exp time.Time
	}
	list := make([]pair, 0, len(m))
	for k, v := range m {
		list = append(list, pair{k: k, exp: v.expiresAt})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].exp.Before(list[j].exp) })
	for i := 0; i < target && i < len(list); i++ {
		delete(m, list[i].k)
	}
}

func evictOldestSeasonsLocked(m map[string]cachedRawPayload, totalBytes *int64, targetBytes int64, maxItems int) {
	type pair struct {
		k   string
		exp time.Time
	}
	list := make([]pair, 0, len(m))
	for k, v := range m {
		list = append(list, pair{k: k, exp: v.expiresAt})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].exp.Before(list[j].exp) })
	for _, item := range list {
		if len(m) < maxItems && *totalBytes <= targetBytes {
			break
		}
		if v, ok := m[item.k]; ok {
			*totalBytes -= int64(len(v.body))
			delete(m, item.k)
		}
	}
}

// ServeHTTP 实现标准 TMDB 代理与管理接口路由（严格防路径绕过、Authority 注入与自环递归）。
func (p *BuiltinTMDBProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")

	// 1. 严格拒绝 opaque URI、绝对代理 URI、非法方法、自环头及编码斜杠/路径穿越
	if r.URL == nil || r.URL.Opaque != "" || r.URL.Host != "" || !strings.HasPrefix(r.URL.Path, "/") {
		writeProxyJSON(w, http.StatusBadRequest, map[string]any{"status_message": "invalid request URI"})
		return
	}
	if r.Header.Get(proxySelfLoopHeader) != "" {
		writeProxyJSON(w, http.StatusLoopDetected, map[string]any{"status_message": "proxy self-loop detected"})
		return
	}
	escLow := strings.ToLower(r.URL.EscapedPath())
	if strings.Contains(escLow, "%2f") || strings.Contains(escLow, "%5c") || strings.Contains(r.URL.Path, "\\") || hasDotDotSegment(r.URL.Path) {
		writeProxyJSON(w, http.StatusBadRequest, map[string]any{"status_message": "invalid path encoding or traversal"})
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeProxyJSON(w, http.StatusMethodNotAllowed, map[string]any{"status_message": "method not allowed"})
		return
	}

	cleanPath := path.Clean(r.URL.Path)
	p.reqCount.Add(1)

	p.mu.RLock()
	cfg := p.cfg
	fetcher := p.fetcher
	p.mu.RUnlock()

	// 2. 管理命名空间（大小写不敏感 + 规范化后）必须在本地终结，绝不转发到上游 TMDB；健康检查仅精确匹配小写路径
	cleanLow := strings.ToLower(cleanPath)
	if cleanLow == "/management" || strings.HasPrefix(cleanLow, "/management/") {
		if cleanPath == "/management/health" {
			p.handleHealth(w)
			return
		}
		writeProxyJSON(w, http.StatusNotFound, map[string]any{"message": "management endpoint not found"})
		return
	}

	// 3. 兼容原版 /cache/mapping/{tmdb_id} 接口（过滤纯恒等项或原样输出映射表）
	if m := reCacheMapPath.FindStringSubmatch(cleanPath); len(m) == 2 {
		tmdbID, _ := strconv.Atoi(m[1])
		p.handleCacheMapping(w, tmdbID)
		return
	}

	// 4. 仅允许转发 TMDB v3 路径（/3/*），其余路径一律本地 404，防止开放代理
	if !strings.HasPrefix(cleanPath, "/3/") {
		writeProxyJSON(w, http.StatusNotFound, map[string]any{"status_message": "unsupported path"})
		return
	}
	if fetcher == nil {
		writeProxyJSON(w, http.StatusServiceUnavailable, map[string]any{"status_message": "proxy fetcher not initialized"})
		return
	}

	// 并发限流护栏，防大并发打满内存或连接
	select {
	case p.sem <- struct{}{}:
		defer func() { <-p.sem }()
	case <-r.Context().Done():
		return
	default:
		writeProxyJSON(w, http.StatusTooManyRequests, map[string]any{"status_message": "proxy concurrency limit reached"})
		return
	}

	// 5. 拦截并重写 TMDB TV 详情 / 季 / 季子资源 / 单集 / 单集子资源
	if m := reTVDetailPath.FindStringSubmatch(cleanPath); len(m) == 2 {
		tmdbID, _ := strconv.Atoi(m[1])
		p.handleTVDetail(w, r, cfg, fetcher, cleanPath, tmdbID)
		return
	}
	if m := reTVSeasonPath.FindStringSubmatch(cleanPath); len(m) == 3 {
		tmdbID, _ := strconv.Atoi(m[1])
		seasonNum, _ := strconv.Atoi(m[2])
		p.handleTVSeason(w, r, cfg, fetcher, cleanPath, tmdbID, seasonNum)
		return
	}
	if m := reTVSeasonSubPath.FindStringSubmatch(cleanPath); len(m) == 4 {
		tmdbID, _ := strconv.Atoi(m[1])
		seasonNum, _ := strconv.Atoi(m[2])
		p.handleTVSeasonSubResource(w, r, cfg, fetcher, cleanPath, tmdbID, seasonNum, m[3])
		return
	}
	if m := reTVEpisodePath.FindStringSubmatch(cleanPath); len(m) == 4 {
		tmdbID, _ := strconv.Atoi(m[1])
		seasonNum, _ := strconv.Atoi(m[2])
		epNum, _ := strconv.Atoi(m[3])
		p.handleTVEpisode(w, r, cfg, fetcher, cleanPath, tmdbID, seasonNum, epNum)
		return
	}
	if m := reTVEpisodeSubPath.FindStringSubmatch(cleanPath); len(m) == 5 {
		tmdbID, _ := strconv.Atoi(m[1])
		seasonNum, _ := strconv.Atoi(m[2])
		epNum, _ := strconv.Atoi(m[3])
		p.handleTVEpisodeSubResource(w, r, cfg, fetcher, cleanPath, tmdbID, seasonNum, epNum, m[4])
		return
	}

	// 6. 其余 /3/* 只读请求透明转发至上游 TMDB（兼容 v3 api_key 与 v4 Bearer）
	p.handlePassthrough(w, r, cfg, fetcher, cleanPath, r.URL.RawQuery)
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func (p *BuiltinTMDBProxy) handleHealth(w http.ResponseWriter) {
	st := p.Status()
	writeProxyJSON(w, http.StatusOK, map[string]any{
		"service":     "curetmdbanime",
		"api_version": 1,
		"status":      "ok",
		"version":     "1.0.0-neogo",
		"mode":        "builtin",
		"uptime_at":   st.StartedAt,
		"capabilities": map[string]bool{
			"logs":            false,
			"persistent_logs": false,
			"log_stream":      false,
			"upstreams":       true,
		},
	})
}

func (p *BuiltinTMDBProxy) handleCacheMapping(w http.ResponseWriter, tmdbID int) {
	out := make(map[string]map[string]map[string]int)
	if plan := p.LookupMappingPlan(tmdbID); plan != nil {
		for src, dst := range plan.OrigToSplit {
			sKey := strconv.Itoa(src.Season)
			eKey := strconv.Itoa(src.Episode)
			if out[sKey] == nil {
				out[sKey] = make(map[string]map[string]int)
			}
			out[sKey][eKey] = map[string]int{
				"season":  dst.Season,
				"episode": dst.Episode,
			}
		}
	}
	writeProxyJSON(w, http.StatusOK, out)
}

// buildUpstreamTMDBURL 用 *url.URL 安全构造上游地址，断言 Scheme/Host 与配置基础地址严格一致。
func buildUpstreamTMDBURL(baseRaw, cleanPath, rawQuery string) (string, error) {
	base, err := url.Parse(baseRaw)
	if err != nil || base == nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil {
		return "", errors.New("TMDB 上游基础地址无效")
	}
	target := *base
	basePrefix := strings.TrimRight(base.Path, "/")
	target.Path = basePrefix + "/" + strings.TrimPrefix(cleanPath, "/")
	target.RawPath = ""
	target.RawQuery = rawQuery
	target.Fragment = ""
	if !strings.EqualFold(target.Scheme, base.Scheme) || !strings.EqualFold(target.Host, base.Host) || target.User != nil {
		return "", errors.New("上游 URL 安全校验失败")
	}
	return target.String(), nil
}

func (p *BuiltinTMDBProxy) fetchUpstreamTMDB(ctx context.Context, cfg Config, fetcher *PublicHTTPFetcher, cleanPath, rawQuery string, inHeaders http.Header) (int, string, []byte, error) {
	upstreamURL, err := buildUpstreamTMDBURL(cfg.TMDBAPIURL, cleanPath, rawQuery)
	if err != nil {
		return 0, "", nil, err
	}
	fwdHeaders := map[string]string{
		proxySelfLoopHeader: "1",
	}
	for _, h := range []string{"Authorization", "Accept", "Accept-Language"} {
		if val := strings.TrimSpace(inHeaders.Get(h)); val != "" {
			fwdHeaders[h] = val
		}
	}
	return fetcher.Fetch(ctx, http.MethodGet, upstreamURL, fwdHeaders, "", cfg.UseHostProxy, 20)
}

func (p *BuiltinTMDBProxy) handlePassthrough(w http.ResponseWriter, r *http.Request, cfg Config, fetcher *PublicHTTPFetcher, cleanPath, rawQuery string) {
	status, ct, data, err := p.fetchUpstreamTMDB(r.Context(), cfg, fetcher, cleanPath, rawQuery, r.Header)
	if err != nil {
		writeProxyJSON(w, http.StatusBadGateway, map[string]any{"status_message": "上游 TMDB 请求失败: " + redactSensitive(err.Error())})
		return
	}
	writeRawResponse(w, status, sanitizeProxyContentType(ct), data)
}

func (p *BuiltinTMDBProxy) handleTVDetail(w http.ResponseWriter, r *http.Request, cfg Config, fetcher *PublicHTTPFetcher, cleanPath string, tmdbID int) {
	status, ct, data, err := p.fetchUpstreamTMDB(r.Context(), cfg, fetcher, cleanPath, r.URL.RawQuery, r.Header)
	if err != nil {
		writeProxyJSON(w, http.StatusBadGateway, map[string]any{"status_message": "上游 TMDB 请求失败: " + redactSensitive(err.Error())})
		return
	}
	if status != http.StatusOK {
		writeRawResponse(w, status, sanitizeProxyContentType(ct), data)
		return
	}

	var tvMap map[string]any
	if err := json.Unmarshal(data, &tvMap); err != nil {
		writeRawResponse(w, status, sanitizeProxyContentType(ct), data)
		return
	}

	rule, src, ok := p.rules.Lookup(tmdbID)
	if !ok {
		writeRawResponse(w, status, sanitizeProxyContentType(ct), data)
		return
	}

	origSeasons := extractOrigSeasonsFromTVJSON(tvMap)
	plan := BuildSplitPlanFromRule(tmdbID, rule, src, origSeasons)
	if plan == nil {
		writeRawResponse(w, status, sanitizeProxyContentType(ct), data)
		return
	}
	p.storePlan(tmdbID, plan)
	p.rewriteHits.Add(1)

	rewriteTVDetailMap(tvMap, plan)
	rewritten, err := json.Marshal(tvMap)
	if err != nil {
		writeRawResponse(w, status, sanitizeProxyContentType(ct), data)
		return
	}
	writeRawResponse(w, http.StatusOK, "application/json; charset=utf-8", rewritten)
}

func (p *BuiltinTMDBProxy) handleTVSeason(w http.ResponseWriter, r *http.Request, cfg Config, fetcher *PublicHTTPFetcher, cleanPath string, tmdbID, seasonNum int) {
	if seasonNum <= 0 {
		p.handlePassthrough(w, r, cfg, fetcher, cleanPath, r.URL.RawQuery)
		return
	}
	plan, err := p.ensurePlanForProxy(r.Context(), cfg, fetcher, r.Header, r.URL.Query(), tmdbID)
	if err != nil {
		writeProxyJSON(w, http.StatusBadGateway, map[string]any{"status_message": "构建分季计划失败: " + redactSensitive(err.Error())})
		return
	}
	if plan == nil {
		p.handlePassthrough(w, r, cfg, fetcher, cleanPath, r.URL.RawQuery)
		return
	}

	seasonEpsMap := plan.SplitSeasonEps
	if plan.HasOrigSnapshot {
		seasonEpsMap = plan.RealSplitSeasonEps
	}
	splitEps, ok := seasonEpsMap[seasonNum]
	if !ok || len(splitEps) == 0 {
		writeProxyJSON(w, http.StatusNotFound, map[string]any{"status_message": fmt.Sprintf("未找到 TMDB #%d 第 %d 季", tmdbID, seasonNum)})
		return
	}

	// 有序收集该逻辑季依赖的上游原始季号
	neededSet := make(map[int]struct{})
	var neededOrder []int
	for _, ep := range splitEps {
		if orig, hit := plan.SplitToOrig[EpisodePoint{Season: seasonNum, Episode: ep}]; hit {
			if _, seen := neededSet[orig.Season]; !seen {
				neededSet[orig.Season] = struct{}{}
				neededOrder = append(neededOrder, orig.Season)
			}
		}
	}
	sort.Ints(neededOrder)

	origSeasonData := make(map[int]map[string]any, len(neededOrder))
	origEpLookup := make(map[EpisodePoint]map[string]any)
	for _, origS := range neededOrder {
		sm, sErr := p.fetchCachedOrigSeason(r.Context(), cfg, fetcher, r.Header, r.URL.Query(), tmdbID, origS)
		if sErr != nil {
			writeProxyJSON(w, http.StatusBadGateway, map[string]any{"status_message": "拉取上游原始季失败: " + redactSensitive(sErr.Error())})
			return
		}
		origSeasonData[origS] = sm
		if epsRaw, okArr := sm["episodes"].([]any); okArr {
			for _, item := range epsRaw {
				em, okObj := item.(map[string]any)
				if !okObj {
					continue
				}
				if en, okInt := anyToInt(em["episode_number"]); okInt && en > 0 {
					origEpLookup[EpisodePoint{Season: origS, Episode: en}] = em
				}
			}
		}
	}

	var firstAirDate any // 无有效首播日时保持 JSON null，避免强类型客户端解析 "" 失败
	episodesOut := make([]map[string]any, 0, len(splitEps))
	for _, ep := range splitEps {
		orig, hit := plan.SplitToOrig[EpisodePoint{Season: seasonNum, Episode: ep}]
		if !hit {
			continue
		}
		origEp, exists := origEpLookup[orig]
		if !exists {
			continue
		}
		cloned := cloneJSONMap(origEp)
		cloned["season_number"] = seasonNum
		cloned["episode_number"] = ep
		if firstAirDate == nil {
			if ad, _ := cloned["air_date"].(string); strings.TrimSpace(ad) != "" {
				firstAirDate = strings.TrimSpace(ad)
			}
		}
		episodesOut = append(episodesOut, cloned)
	}

	seasonName := fmt.Sprintf("第 %d 季", seasonNum)
	for _, s := range plan.Seasons {
		if s.SeasonNumber == seasonNum && strings.TrimSpace(s.Name) != "" {
			seasonName = s.Name
			break
		}
	}

	// 基于首个关联原季克隆，完整保留 append_to_response（credits/images/external_ids/videos/overview/vote_average）
	var resp map[string]any
	if len(neededOrder) > 0 && origSeasonData[neededOrder[0]] != nil {
		resp = cloneJSONMap(origSeasonData[neededOrder[0]])
	} else {
		resp = make(map[string]any)
	}
	// 与 /3/tv/:id 保持一致的季 ID 规则：S01 保留原季真实 id，新拆分季使用稳定合成 id
	if seasonNum != 1 || resp["id"] == nil {
		resp["id"] = syntheticSeasonID(tmdbID, seasonNum)
		resp["_id"] = fmt.Sprintf("cure-%d-s%d", tmdbID, seasonNum)
	}
	resp["name"] = seasonName
	resp["air_date"] = firstAirDate
	resp["season_number"] = seasonNum
	resp["episodes"] = episodesOut
	if resp["poster_path"] == nil {
		for _, origS := range neededOrder {
			if sm := origSeasonData[origS]; sm != nil && sm["poster_path"] != nil {
				resp["poster_path"] = sm["poster_path"]
				break
			}
		}
	}

	p.rewriteHits.Add(1)
	writeProxyJSON(w, http.StatusOK, resp)
}

func (p *BuiltinTMDBProxy) handleTVSeasonSubResource(w http.ResponseWriter, r *http.Request, cfg Config, fetcher *PublicHTTPFetcher, cleanPath string, tmdbID, seasonNum int, sub string) {
	if seasonNum <= 0 {
		p.handlePassthrough(w, r, cfg, fetcher, cleanPath, r.URL.RawQuery)
		return
	}
	plan, err := p.ensurePlanForProxy(r.Context(), cfg, fetcher, r.Header, r.URL.Query(), tmdbID)
	if err != nil {
		writeProxyJSON(w, http.StatusBadGateway, map[string]any{"status_message": "构建分季计划失败: " + redactSensitive(err.Error())})
		return
	}
	if plan == nil {
		p.handlePassthrough(w, r, cfg, fetcher, cleanPath, r.URL.RawQuery)
		return
	}
	orig, ok := plan.SplitToOrig[EpisodePoint{Season: seasonNum, Episode: 1}]
	if !ok {
		writeProxyJSON(w, http.StatusNotFound, map[string]any{"status_message": fmt.Sprintf("未找到 TMDB #%d 第 %d 季", tmdbID, seasonNum)})
		return
	}
	mappedPath := fmt.Sprintf("/3/tv/%d/season/%d/%s", tmdbID, orig.Season, sub)
	p.handlePassthrough(w, r, cfg, fetcher, mappedPath, r.URL.RawQuery)
}

func (p *BuiltinTMDBProxy) handleTVEpisode(w http.ResponseWriter, r *http.Request, cfg Config, fetcher *PublicHTTPFetcher, cleanPath string, tmdbID, seasonNum, epNum int) {
	if seasonNum <= 0 || epNum <= 0 {
		p.handlePassthrough(w, r, cfg, fetcher, cleanPath, r.URL.RawQuery)
		return
	}
	plan, err := p.ensurePlanForProxy(r.Context(), cfg, fetcher, r.Header, r.URL.Query(), tmdbID)
	if err != nil {
		writeProxyJSON(w, http.StatusBadGateway, map[string]any{"status_message": "构建分季计划失败: " + redactSensitive(err.Error())})
		return
	}
	if plan == nil {
		p.handlePassthrough(w, r, cfg, fetcher, cleanPath, r.URL.RawQuery)
		return
	}
	orig, ok := plan.SplitToOrig[EpisodePoint{Season: seasonNum, Episode: epNum}]
	if !ok {
		// 存在拆分计划时，已被拆走到其他季的旧集号（如 S01E25）必须返回 404，绝不透传泄露重复单集
		writeProxyJSON(w, http.StatusNotFound, map[string]any{"status_message": fmt.Sprintf("未找到 TMDB #%d S%02dE%02d", tmdbID, seasonNum, epNum)})
		return
	}

	mappedPath := fmt.Sprintf("/3/tv/%d/season/%d/episode/%d", tmdbID, orig.Season, orig.Episode)
	status, ct, data, err := p.fetchUpstreamTMDB(r.Context(), cfg, fetcher, mappedPath, r.URL.RawQuery, r.Header)
	if err != nil {
		writeProxyJSON(w, http.StatusBadGateway, map[string]any{"status_message": "上游单集请求失败: " + redactSensitive(err.Error())})
		return
	}
	if status != http.StatusOK {
		writeRawResponse(w, status, sanitizeProxyContentType(ct), data)
		return
	}
	var epMap map[string]any
	if err := json.Unmarshal(data, &epMap); err != nil {
		writeRawResponse(w, status, sanitizeProxyContentType(ct), data)
		return
	}
	epMap["season_number"] = seasonNum
	epMap["episode_number"] = epNum
	p.rewriteHits.Add(1)
	writeProxyJSON(w, http.StatusOK, epMap)
}

func (p *BuiltinTMDBProxy) handleTVEpisodeSubResource(w http.ResponseWriter, r *http.Request, cfg Config, fetcher *PublicHTTPFetcher, cleanPath string, tmdbID, seasonNum, epNum int, sub string) {
	if seasonNum <= 0 || epNum <= 0 {
		p.handlePassthrough(w, r, cfg, fetcher, cleanPath, r.URL.RawQuery)
		return
	}
	plan, err := p.ensurePlanForProxy(r.Context(), cfg, fetcher, r.Header, r.URL.Query(), tmdbID)
	if err != nil {
		writeProxyJSON(w, http.StatusBadGateway, map[string]any{"status_message": "构建分季计划失败: " + redactSensitive(err.Error())})
		return
	}
	if plan == nil {
		p.handlePassthrough(w, r, cfg, fetcher, cleanPath, r.URL.RawQuery)
		return
	}
	orig, ok := plan.SplitToOrig[EpisodePoint{Season: seasonNum, Episode: epNum}]
	if !ok {
		writeProxyJSON(w, http.StatusNotFound, map[string]any{"status_message": fmt.Sprintf("未找到 TMDB #%d S%02dE%02d", tmdbID, seasonNum, epNum)})
		return
	}
	mappedPath := fmt.Sprintf("/3/tv/%d/season/%d/episode/%d/%s", tmdbID, orig.Season, orig.Episode, sub)
	p.handlePassthrough(w, r, cfg, fetcher, mappedPath, r.URL.RawQuery)
}

func (p *BuiltinTMDBProxy) ensurePlanForProxy(ctx context.Context, cfg Config, fetcher *PublicHTTPFetcher, headers http.Header, query url.Values, tmdbID int) (*SplitPlan, error) {
	if cached := p.getCachedPlan(tmdbID); cached != nil {
		return cached, nil
	}
	rule, src, ok := p.rules.Lookup(tmdbID)
	if !ok {
		return nil, nil
	}
	sfKey := strconv.Itoa(tmdbID)
	return p.planSF.Do(sfKey, func() (*SplitPlan, error) {
		if cached := p.getCachedPlan(tmdbID); cached != nil {
			return cached, nil
		}
		// 仅向上游 /3/tv/{id} 透传鉴权 api_key 与 language，绝不把季请求的 append_to_response 误发给剧集详情
		q := url.Values{}
		if k := query.Get("api_key"); k != "" {
			q.Set("api_key", k)
		}
		if lang := normalizeLangParam(query.Get("language")); lang != "" {
			q.Set("language", lang)
		}
		status, _, data, err := p.fetchUpstreamTMDB(ctx, cfg, fetcher, fmt.Sprintf("/3/tv/%d", tmdbID), q.Encode(), headers)
		if err != nil {
			// 上游失败时不把退化计划写入 2h 缓存，避免级联污染
			return nil, err
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("上游剧集详情返回 HTTP %d", status)
		}
		var tvMap map[string]any
		if err := json.Unmarshal(data, &tvMap); err != nil {
			return nil, err
		}
		origSeasons := extractOrigSeasonsFromTVJSON(tvMap)
		plan := BuildSplitPlanFromRule(tmdbID, rule, src, origSeasons)
		if plan != nil {
			p.storePlan(tmdbID, plan)
		}
		return plan, nil
	})
}

func (p *BuiltinTMDBProxy) fetchCachedOrigSeason(ctx context.Context, cfg Config, fetcher *PublicHTTPFetcher, headers http.Header, query url.Values, tmdbID, origSeason int) (map[string]any, error) {
	lang := normalizeLangParam(query.Get("language"))
	appendResp := strings.TrimSpace(query.Get("append_to_response"))
	imgLang := strings.TrimSpace(query.Get("include_image_language"))
	acceptLang := strings.TrimSpace(headers.Get("Accept-Language"))
	if len(appendResp) > 128 {
		appendResp = appendResp[:128]
	}
	if len(imgLang) > 64 {
		imgLang = imgLang[:64]
	}
	if len(acceptLang) > 32 {
		acceptLang = acceptLang[:32]
	}
	cacheKey := fmt.Sprintf("%d:%d:%s:%s:%s:%s", tmdbID, origSeason, lang, appendResp, imgLang, acceptLang)

	p.cacheMu.RLock()
	entry, ok := p.seasonCache[cacheKey]
	p.cacheMu.RUnlock()
	if ok && time.Now().Before(entry.expiresAt) {
		var sm map[string]any
		if json.Unmarshal(entry.body, &sm) == nil {
			return sm, nil
		}
	}

	rawBytes, err := p.seasonSF.Do(cacheKey, func() ([]byte, error) {
		p.cacheMu.RLock()
		entry2, ok2 := p.seasonCache[cacheKey]
		p.cacheMu.RUnlock()
		if ok2 && time.Now().Before(entry2.expiresAt) {
			return entry2.body, nil
		}

		seasonPath := fmt.Sprintf("/3/tv/%d/season/%d", tmdbID, origSeason)
		status, ct, data, err := p.fetchUpstreamTMDB(ctx, cfg, fetcher, seasonPath, query.Encode(), headers)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("上游季详情返回 HTTP %d", status)
		}
		var check map[string]any
		if err := json.Unmarshal(data, &check); err != nil {
			return nil, err
		}

		now := time.Now()
		p.cacheMu.Lock()
		if old, exists := p.seasonCache[cacheKey]; exists {
			p.seasonCacheByte -= int64(len(old.body))
			delete(p.seasonCache, cacheKey)
		}
		if len(p.seasonCache) >= proxySeasonCacheMax || p.seasonCacheByte+int64(len(data)) > proxySeasonMaxBytes {
			for k, v := range p.seasonCache {
				if now.After(v.expiresAt) {
					p.seasonCacheByte -= int64(len(v.body))
					delete(p.seasonCache, k)
				}
			}
			if len(p.seasonCache) >= proxySeasonCacheMax || p.seasonCacheByte+int64(len(data)) > proxySeasonMaxBytes {
				evictOldestSeasonsLocked(p.seasonCache, &p.seasonCacheByte, proxySeasonMaxBytes*3/4, proxySeasonCacheMax*3/4)
			}
		}
		p.seasonCache[cacheKey] = cachedRawPayload{
			statusCode:  status,
			contentType: ct,
			body:        data,
			expiresAt:   now.Add(proxySeasonCacheTTL),
		}
		p.seasonCacheByte += int64(len(data))
		p.cacheMu.Unlock()
		return data, nil
	})
	if err != nil {
		return nil, err
	}
	var sm map[string]any
	if err := json.Unmarshal(rawBytes, &sm); err != nil {
		return nil, err
	}
	return sm, nil
}

func normalizeLangParam(raw string) string {
	val := strings.TrimSpace(raw)
	if val == "" || !reSafeLangTag.MatchString(val) {
		return ""
	}
	return val
}

func syntheticSeasonID(tmdbID, seasonNum int) int {
	return tmdbID*100 + seasonNum
}

func extractOrigSeasonsFromTVJSON(tvMap map[string]any) map[int][]int {
	seasonsRaw, ok := tvMap["seasons"].([]any)
	if !ok {
		return nil
	}
	out := make(map[int][]int)
	for _, raw := range seasonsRaw {
		sm, okObj := raw.(map[string]any)
		if !okObj {
			continue
		}
		sn, okSN := anyToInt(sm["season_number"])
		ec, okEC := anyToInt(sm["episode_count"])
		if !okSN || sn <= 0 || !okEC || ec <= 0 {
			continue
		}
		if ec > maxRuleEpisodeCount {
			ec = maxRuleEpisodeCount
		}
		eps := make([]int, 0, ec)
		for i := 1; i <= ec; i++ {
			eps = append(eps, i)
		}
		out[sn] = eps
	}
	return out
}

func rewriteTVDetailMap(tvMap map[string]any, plan *SplitPlan) {
	var specials map[string]any
	var firstOrigSeason map[string]any
	if seasonsRaw, ok := tvMap["seasons"].([]any); ok {
		for _, item := range seasonsRaw {
			sm, okObj := item.(map[string]any)
			if !okObj {
				continue
			}
			sn, okSN := anyToInt(sm["season_number"])
			if !okSN {
				continue
			}
			if sn == 0 {
				specials = cloneJSONMap(sm)
			} else if sn == 1 {
				firstOrigSeason = sm
			}
		}
	}

	seasonEpsSource := plan.SplitSeasonEps
	if plan.HasOrigSnapshot {
		seasonEpsSource = plan.RealSplitSeasonEps
	}

	newSeasons := make([]map[string]any, 0, len(plan.Seasons)+1)
	if specials != nil {
		newSeasons = append(newSeasons, specials)
	}
	totalEps := 0
	activeMainSeasons := 0
	for _, s := range plan.Seasons {
		count := len(seasonEpsSource[s.SeasonNumber])
		if count <= 0 {
			// 上游尚未录入该季集数时，不对外虚构空季
			continue
		}
		activeMainSeasons++
		totalEps += count
		var seasonObj map[string]any
		if s.SeasonNumber == 1 && firstOrigSeason != nil {
			seasonObj = cloneJSONMap(firstOrigSeason)
		} else {
			seasonObj = map[string]any{
				"id":           syntheticSeasonID(plan.TMDBID, s.SeasonNumber),
				"overview":     "",
				"air_date":     nil,
				"poster_path":  nil,
				"vote_average": 0.0,
			}
			if firstOrigSeason != nil && firstOrigSeason["poster_path"] != nil {
				seasonObj["poster_path"] = firstOrigSeason["poster_path"]
			}
		}
		seasonObj["season_number"] = s.SeasonNumber
		seasonObj["episode_count"] = count
		if strings.TrimSpace(s.Name) != "" {
			seasonObj["name"] = s.Name
		}
		newSeasons = append(newSeasons, seasonObj)
	}

	sort.Slice(newSeasons, func(i, j int) bool {
		si, _ := anyToInt(newSeasons[i]["season_number"])
		sj, _ := anyToInt(newSeasons[j]["season_number"])
		return si < sj
	})

	tvMap["seasons"] = newSeasons
	if activeMainSeasons > 0 {
		tvMap["number_of_seasons"] = activeMainSeasons
	}
	if totalEps > 0 {
		tvMap["number_of_episodes"] = totalEps
	}

	remapEpisodeRef := func(field string) {
		em, ok := tvMap[field].(map[string]any)
		if !ok || em == nil {
			return
		}
		sn, okS := anyToInt(em["season_number"])
		en, okE := anyToInt(em["episode_number"])
		if !okS || !okE || sn <= 0 || en <= 0 {
			return
		}
		if mapped, hit := plan.OrigToSplit[EpisodePoint{Season: sn, Episode: en}]; hit {
			cloned := cloneJSONMap(em)
			cloned["season_number"] = mapped.Season
			cloned["episode_number"] = mapped.Episode
			tvMap[field] = cloned
		}
	}
	remapEpisodeRef("last_episode_to_air")
	remapEpisodeRef("next_episode_to_air")
}

func sanitizeProxyContentType(ct string) string {
	low := strings.ToLower(strings.TrimSpace(ct))
	if low == "" || strings.Contains(low, "text/html") || strings.Contains(low, "application/xhtml") {
		return "application/json; charset=utf-8"
	}
	return ct
}

func cloneJSONMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	buf, err := json.Marshal(src)
	if err != nil {
		out := make(map[string]any, len(src))
		for k, v := range src {
			out[k] = v
		}
		return out
	}
	var out map[string]any
	if err := json.Unmarshal(buf, &out); err != nil {
		return src
	}
	return out
}

func writeProxyJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeRawResponse(w http.ResponseWriter, status int, contentType string, data []byte) {
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	} else {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
