package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	upstreamSlotSeconds    = 1800 // 每 30 分钟 1 槽
	upstreamSlotCount      = 48   // 保留最近 24 小时
	externalMapCacheTTL    = 2 * time.Hour
	externalMapNegCacheTTL = 30 * time.Second
	externalMapCacheMax    = 1024
)

var monitoredUpstreamNames = []string{"tmdb", "tvdb", "bangumi", "curetmdb"}

// UpstreamProbeItem 描述单个上游服务的单次探测结果。
type UpstreamProbeItem struct {
	Name       string   `json:"name"`
	State      string   `json:"state"` // available | degraded | failed | unknown
	Reachable  *bool    `json:"reachable"`
	Available  *bool    `json:"available"`
	StatusCode *int     `json:"status_code"`
	LatencyMS  *float64 `json:"latency_ms"`
	Message    string   `json:"message"`
	SlotStart  int64    `json:"slot_start,omitempty"`
	SlotEnd    int64    `json:"slot_end,omitempty"`
	CheckedAt  *int64   `json:"checked_at,omitempty"`
}

// UpstreamStats 统计 24 小时窗口内单个上游的可用率与延迟分位。
type UpstreamStats struct {
	SampleCount        int      `json:"sample_count"`
	ReachableCount     int      `json:"reachable_count"`
	ReachabilityPct    *float64 `json:"reachability_percent"`
	LatencySampleCount int      `json:"latency_sample_count"`
	AvgLatencyMS       *float64 `json:"avg_latency_ms"`
	P90LatencyMS       *float64 `json:"p90_latency_ms"`
}

// UpstreamSeriesView 返回给前端的单个上游 24h 时间条与统计视图。
type UpstreamSeriesView struct {
	Name    string              `json:"name"`
	Latest  *UpstreamProbeItem  `json:"latest"`
	Samples []UpstreamProbeItem `json:"samples"`
	Stats   UpstreamStats       `json:"stats"`
}

// UpstreamBatchSample 是持久化到 KV 的单次自动巡检批次。
type UpstreamBatchSample struct {
	Slot      int64               `json:"slot"`
	CheckedAt int64               `json:"checked_at"`
	Items     []UpstreamProbeItem `json:"items"`
}

// UpstreamHistorySnapshot 是 /action/upstreams/history 的完整返回体。
type UpstreamHistorySnapshot struct {
	IntervalSeconds int                  `json:"interval_seconds"`
	WindowHours     int                  `json:"window_hours"`
	WindowStart     int64                `json:"window_start"`
	WindowEnd       int64                `json:"window_end"`
	GeneratedAt     int64                `json:"generated_at"`
	CheckedAt       *int64               `json:"checked_at"`
	Items           []UpstreamSeriesView `json:"items"`
}

// ExternalHealthInfo 描述外部 CureTMDbAnime 服务健康探测响应。
type ExternalHealthInfo struct {
	Connected    bool            `json:"connected"`
	Service      string          `json:"service,omitempty"`
	Status       string          `json:"status,omitempty"`
	Version      string          `json:"version,omitempty"`
	LatencyMS    float64         `json:"latency_ms,omitempty"`
	Capabilities map[string]bool `json:"capabilities,omitempty"`
	Error        string          `json:"error,omitempty"`
}

type cachedExternalMap struct {
	mapping   map[EpisodePoint]EpisodePoint
	failed    bool
	expiresAt time.Time
}

// ExternalServiceClient 对接用户独立部署的 CureTMDbAnime 容器（直连内网/回环，但阻断云元数据/链路本地地址）。
type ExternalServiceClient struct {
	httpClient *http.Client
	cacheMu    sync.RWMutex
	mapCache   map[string]cachedExternalMap
	mapSF      sfGroup[map[EpisodePoint]EpisodePoint]
}

func NewExternalServiceClient() *ExternalServiceClient {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // 外部容器通常位于局域网或回环地址，直接连接避免被环境代理劫持
	tr.DialContext = safePublicDialContext(true)
	return &ExternalServiceClient{
		httpClient: &http.Client{
			Transport: tr,
			Timeout:   8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		mapCache: make(map[string]cachedExternalMap),
	}
}

func (c *ExternalServiceClient) ClearCache() {
	c.cacheMu.Lock()
	c.mapCache = make(map[string]cachedExternalMap)
	c.cacheMu.Unlock()
}

func (c *ExternalServiceClient) getJSON(ctx context.Context, baseURL, path, token string, timeout time.Duration, dst any) (int, time.Duration, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fullURL := strings.TrimRight(baseURL, "/") + path
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fullURL, nil)
	if err != nil {
		return 0, 0, err
	}
	if token != "" && (strings.HasPrefix(path, "/management/logs") || strings.HasPrefix(path, "/management/upstreams")) {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	start := time.Now()
	resp, err := c.httpClient.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		return 0, elapsed, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, elapsed, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return resp.StatusCode, elapsed, fmt.Errorf("管理令牌未配置或不匹配 (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, elapsed, fmt.Errorf("外部服务返回 HTTP %d", resp.StatusCode)
	}
	if dst != nil {
		if err := json.Unmarshal(raw, dst); err != nil {
			return resp.StatusCode, elapsed, fmt.Errorf("响应 JSON 解析失败: %w", err)
		}
	}
	return resp.StatusCode, elapsed, nil
}

// ProbeHealth 探测外部 CureTMDbAnime 容器健康接口，兼容老版本回退 /cache/mapping/0。
func (c *ExternalServiceClient) ProbeHealth(ctx context.Context, baseURL, token string) ExternalHealthInfo {
	var raw map[string]any
	_, elapsed, err := c.getJSON(ctx, baseURL, "/management/health", token, 3*time.Second, &raw)
	if err == nil && raw != nil {
		svc, _ := raw["service"].(string)
		if svc == "curetmdbanime" {
			status, _ := raw["status"].(string)
			ver, _ := raw["version"].(string)
			caps := make(map[string]bool)
			if cm, ok := raw["capabilities"].(map[string]any); ok {
				for k, v := range cm {
					if b, okB := v.(bool); okB {
						caps[k] = b
					}
				}
			}
			return ExternalHealthInfo{
				Connected:    true,
				Service:      svc,
				Status:       status,
				Version:      ver,
				LatencyMS:    round1(float64(elapsed.Milliseconds())),
				Capabilities: caps,
			}
		}
	}
	var legacy map[string]any
	_, legacyElapsed, legacyErr := c.getJSON(ctx, baseURL, "/cache/mapping/0", "", 2*time.Second, &legacy)
	if legacyErr == nil && legacy != nil {
		return ExternalHealthInfo{
			Connected: true,
			Service:   "curetmdbanime",
			Status:    "legacy",
			Version:   "旧版兼容",
			LatencyMS: round1(float64(legacyElapsed.Milliseconds())),
		}
	}
	errMsg := "服务连接失败"
	if err != nil {
		errMsg = redactSensitive(err.Error())
	}
	return ExternalHealthInfo{
		Connected: false,
		Error:     errMsg,
	}
}

// FetchMapping 从外部 CureTMDbAnime 的 /cache/mapping/{tmdb_id} 拉取逐集映射（singleflight + 负缓存 + 强制上限驱逐）。
func (c *ExternalServiceClient) FetchMapping(ctx context.Context, baseURL string, tmdbID int, timeout time.Duration) (map[EpisodePoint]EpisodePoint, error) {
	if tmdbID <= 0 || strings.TrimSpace(baseURL) == "" {
		return nil, nil
	}
	cacheKey := fmt.Sprintf("%s#%d", strings.TrimRight(baseURL, "/"), tmdbID)
	c.cacheMu.RLock()
	entry, ok := c.mapCache[cacheKey]
	c.cacheMu.RUnlock()
	if ok && time.Now().Before(entry.expiresAt) {
		if entry.failed {
			return nil, fmt.Errorf("外部映射短暂不可用")
		}
		return clonePointMap(entry.mapping), nil
	}

	res, err := c.mapSF.Do(cacheKey, func() (map[EpisodePoint]EpisodePoint, error) {
		var raw map[string]map[string]struct {
			Season  int `json:"season"`
			Episode int `json:"episode"`
		}
		if timeout <= 0 {
			timeout = 1000 * time.Millisecond
		}
		_, _, err := c.getJSON(ctx, baseURL, fmt.Sprintf("/cache/mapping/%d", tmdbID), "", timeout, &raw)
		if err != nil {
			c.storeCache(cacheKey, cachedExternalMap{
				failed:    true,
				expiresAt: time.Now().Add(externalMapNegCacheTTL),
			})
			return nil, err
		}
		out := make(map[EpisodePoint]EpisodePoint)
		for sStr, eps := range raw {
			sn, errS := strconv.Atoi(sStr)
			if errS != nil || sn < 1 {
				continue
			}
			for eStr, dst := range eps {
				en, errE := strconv.Atoi(eStr)
				if errE != nil || en < 1 || dst.Season < 1 || dst.Episode < 1 {
					continue
				}
				out[EpisodePoint{Season: sn, Episode: en}] = EpisodePoint{Season: dst.Season, Episode: dst.Episode}
			}
		}
		c.storeCache(cacheKey, cachedExternalMap{
			mapping:   out,
			expiresAt: time.Now().Add(externalMapCacheTTL),
		})
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return clonePointMap(res), nil
}

func (c *ExternalServiceClient) storeCache(key string, val cachedExternalMap) {
	now := time.Now()
	c.cacheMu.Lock()
	if len(c.mapCache) >= externalMapCacheMax {
		for k, v := range c.mapCache {
			if now.After(v.expiresAt) {
				delete(c.mapCache, k)
			}
		}
		if len(c.mapCache) >= externalMapCacheMax {
			type pair struct {
				k   string
				exp time.Time
			}
			list := make([]pair, 0, len(c.mapCache))
			for k, v := range c.mapCache {
				list = append(list, pair{k: k, exp: v.expiresAt})
			}
			sort.Slice(list, func(i, j int) bool { return list[i].exp.Before(list[j].exp) })
			for i := 0; i < externalMapCacheMax/4 && i < len(list); i++ {
				delete(c.mapCache, list[i].k)
			}
		}
	}
	c.mapCache[key] = val
	c.cacheMu.Unlock()
}

func clonePointMap(src map[EpisodePoint]EpisodePoint) map[EpisodePoint]EpisodePoint {
	if len(src) == 0 {
		return nil
	}
	out := make(map[EpisodePoint]EpisodePoint, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// ProbeExternalUpstreams 调用外部容器的 /management/upstreams。
func (c *ExternalServiceClient) ProbeExternalUpstreams(ctx context.Context, baseURL, token string) ([]UpstreamProbeItem, error) {
	var raw struct {
		Items []UpstreamProbeItem `json:"items"`
	}
	_, _, err := c.getJSON(ctx, baseURL, "/management/upstreams", token, 8*time.Second, &raw)
	if err != nil {
		return nil, err
	}
	return raw.Items, nil
}

// UpstreamMonitor 管理 24 小时 48 槽自动上游监测历史与即时手动探测。
type UpstreamMonitor struct {
	mu      sync.RWMutex
	samples []UpstreamBatchSample
	nowFunc func() time.Time
}

func NewUpstreamMonitor() *UpstreamMonitor {
	return &UpstreamMonitor{
		samples: make([]UpstreamBatchSample, 0, upstreamSlotCount),
	}
}

func (m *UpstreamMonitor) now() time.Time {
	if m.nowFunc != nil {
		return m.nowFunc()
	}
	return time.Now()
}

func slotForUnix(ts int64) int64 {
	return (ts / upstreamSlotSeconds) * upstreamSlotSeconds
}

func windowBounds(nowUnix int64) (int64, int64) {
	end := slotForUnix(nowUnix) + upstreamSlotSeconds
	return end - upstreamSlotCount*upstreamSlotSeconds, end
}

func (m *UpstreamMonitor) LoadSamples(samples []UpstreamBatchSample) {
	m.mu.Lock()
	m.samples = retainSamples(samples, m.now().Unix())
	m.mu.Unlock()
}

func (m *UpstreamMonitor) ExportSamples() []UpstreamBatchSample {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]UpstreamBatchSample, len(m.samples))
	copy(out, m.samples)
	return out
}

// RecordAutoSample 仅由定时后台巡检调用；同一半小时时段保留首次采样结果不覆盖。
func (m *UpstreamMonitor) RecordAutoSample(items []UpstreamProbeItem) bool {
	nowUnix := m.now().Unix()
	slot := slotForUnix(nowUnix)
	m.mu.Lock()
	defer m.mu.Unlock()
	retained := retainSamples(m.samples, nowUnix)
	for _, s := range retained {
		if s.Slot == slot {
			m.samples = retained
			return false
		}
	}
	norm := normalizeProbeItems(items)
	retained = append(retained, UpstreamBatchSample{
		Slot:      slot,
		CheckedAt: nowUnix,
		Items:     norm,
	})
	m.samples = retainSamples(retained, nowUnix)
	return true
}

// Snapshot 只读生成 48 槽 24 小时视图与可用率/延迟统计，不触发任何网络探测。
func (m *UpstreamMonitor) Snapshot() UpstreamHistorySnapshot {
	nowUnix := m.now().Unix()
	start, end := windowBounds(nowUnix)

	m.mu.RLock()
	retained := retainSamples(m.samples, nowUnix)
	m.mu.RUnlock()

	bySlot := make(map[int64]UpstreamBatchSample, len(retained))
	for _, s := range retained {
		bySlot[s.Slot] = s
	}

	views := make([]UpstreamSeriesView, 0, len(monitoredUpstreamNames))
	for idx, name := range monitoredUpstreamNames {
		rows := make([]UpstreamProbeItem, 0, upstreamSlotCount)
		var latest *UpstreamProbeItem
		for slot := start; slot < end; slot += upstreamSlotSeconds {
			var item UpstreamProbeItem
			if batch, ok := bySlot[slot]; ok && idx < len(batch.Items) {
				item = batch.Items[idx]
				checked := batch.CheckedAt
				item.CheckedAt = &checked
			} else {
				item = unknownProbeItem(name, "此时段未采样")
			}
			item.SlotStart = slot
			item.SlotEnd = slot + upstreamSlotSeconds
			rows = append(rows, item)
			if item.CheckedAt != nil {
				cp := item
				latest = &cp
			}
		}
		views = append(views, UpstreamSeriesView{
			Name:    name,
			Latest:  latest,
			Samples: rows,
			Stats:   calcUpstreamStats(rows),
		})
	}

	var lastChecked *int64
	if len(retained) > 0 {
		v := retained[len(retained)-1].CheckedAt
		lastChecked = &v
	}
	return UpstreamHistorySnapshot{
		IntervalSeconds: upstreamSlotSeconds,
		WindowHours:     (upstreamSlotCount * upstreamSlotSeconds) / 3600,
		WindowStart:     start,
		WindowEnd:       end,
		GeneratedAt:     nowUnix,
		CheckedAt:       lastChecked,
		Items:           views,
	}
}

// ProbeAllLive 并发实时探测 TMDB / TVDB / Bangumi / CureTMDb 规则源的连通性与延迟。
func ProbeAllLive(ctx context.Context, cfg Config, fetcher *PublicHTTPFetcher, ext *ExternalServiceClient) []UpstreamProbeItem {
	extItems := make(map[string]UpstreamProbeItem)
	if cfg.ServiceMode == ServiceModeExternal && ext != nil {
		if list, err := ext.ProbeExternalUpstreams(ctx, cfg.ExternalURL, cfg.ManagementToken); err == nil {
			for _, it := range list {
				extItems[strings.ToLower(strings.TrimSpace(it.Name))] = it
			}
		}
	}

	type probeSpec struct {
		name     string
		url      string
		useProxy bool
	}
	specs := []probeSpec{
		{name: "tmdb", url: cfg.TMDBAPIURL + "/3/configuration", useProxy: cfg.UseHostProxy},
		{name: "tvdb", url: cfg.TVDBAPIURL + "/login", useProxy: cfg.UseHostProxy},
		{name: "bangumi", url: cfg.BangumiAPIURL + "/calendar", useProxy: cfg.UseHostProxy && cfg.BangumiUseProxy},
		{name: "curetmdb", url: cfg.CureSourceURL, useProxy: cfg.UseHostProxy},
	}

	results := make([]UpstreamProbeItem, len(specs))
	var wg sync.WaitGroup
	for i, sp := range specs {
		if existing, ok := extItems[sp.name]; ok {
			results[i] = existing
			continue
		}
		if strings.TrimSpace(sp.url) == "" {
			results[i] = unknownProbeItem(sp.name, "未配置目标地址")
			continue
		}
		wg.Add(1)
		go func(idx int, spec probeSpec) {
			defer wg.Done()
			results[idx] = probeSingleURL(ctx, fetcher, spec.name, spec.url, spec.useProxy)
		}(i, sp)
	}
	wg.Wait()
	return normalizeProbeItems(results)
}

func probeSingleURL(ctx context.Context, fetcher *PublicHTTPFetcher, name, targetURL string, useProxy bool) UpstreamProbeItem {
	if fetcher == nil {
		return unknownProbeItem(name, "HTTP 探测客户端未就绪")
	}
	start := time.Now()
	status, _, _, err := fetcher.Fetch(ctx, http.MethodGet, targetURL, map[string]string{
		"Accept": "application/json",
	}, "", useProxy, 8)
	elapsedMS := round1(float64(time.Since(start).Microseconds()) / 1000.0)
	if err != nil {
		f := false
		zero := 0
		return UpstreamProbeItem{
			Name:       name,
			State:      "failed",
			Reachable:  &f,
			Available:  &f,
			StatusCode: &zero,
			LatencyMS:  &elapsedMS,
			Message:    redactSensitive(err.Error()),
		}
	}
	reachable := status > 0
	available := status >= 200 && status < 300
	if !available && (name == "tmdb" || name == "tvdb") && (status == http.StatusUnauthorized || status == http.StatusMethodNotAllowed) {
		available = true
	}
	state := "failed"
	if available {
		state = "available"
	} else if reachable {
		state = "degraded"
	}
	msg := fmt.Sprintf("HTTP %d", status)
	return UpstreamProbeItem{
		Name:       name,
		State:      state,
		Reachable:  &reachable,
		Available:  &available,
		StatusCode: &status,
		LatencyMS:  &elapsedMS,
		Message:    msg,
	}
}

func unknownProbeItem(name, msg string) UpstreamProbeItem {
	return UpstreamProbeItem{
		Name:    name,
		State:   "unknown",
		Message: redactSensitive(msg),
	}
}

func normalizeProbeItems(items []UpstreamProbeItem) []UpstreamProbeItem {
	byName := make(map[string]UpstreamProbeItem, len(items))
	for _, it := range items {
		k := strings.ToLower(strings.TrimSpace(it.Name))
		if k != "" {
			it.Name = k
			it.Message = redactSensitive(it.Message)
			byName[k] = it
		}
	}
	out := make([]UpstreamProbeItem, 0, len(monitoredUpstreamNames))
	for _, name := range monitoredUpstreamNames {
		if it, ok := byName[name]; ok {
			out = append(out, it)
		} else {
			out = append(out, unknownProbeItem(name, "未返回检测结果"))
		}
	}
	return out
}

func retainSamples(samples []UpstreamBatchSample, nowUnix int64) []UpstreamBatchSample {
	start, end := windowBounds(nowUnix)
	bySlot := make(map[int64]UpstreamBatchSample, len(samples))
	for _, s := range samples {
		if s.Slot < start || s.Slot >= end || s.Slot%upstreamSlotSeconds != 0 {
			continue
		}
		prev, exists := bySlot[s.Slot]
		if !exists || s.CheckedAt < prev.CheckedAt {
			bySlot[s.Slot] = UpstreamBatchSample{
				Slot:      s.Slot,
				CheckedAt: s.CheckedAt,
				Items:     normalizeProbeItems(s.Items),
			}
		}
	}
	slots := make([]int64, 0, len(bySlot))
	for k := range bySlot {
		slots = append(slots, k)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	if len(slots) > upstreamSlotCount {
		slots = slots[len(slots)-upstreamSlotCount:]
	}
	out := make([]UpstreamBatchSample, 0, len(slots))
	for _, k := range slots {
		out = append(out, bySlot[k])
	}
	return out
}

func calcUpstreamStats(samples []UpstreamProbeItem) UpstreamStats {
	observed := 0
	reachable := 0
	var latencies []float64
	for _, s := range samples {
		if s.Reachable == nil {
			continue
		}
		observed++
		if *s.Reachable {
			reachable++
			if s.LatencyMS != nil && *s.LatencyMS >= 0 && !math.IsNaN(*s.LatencyMS) {
				latencies = append(latencies, *s.LatencyMS)
			}
		}
	}
	st := UpstreamStats{
		SampleCount:        observed,
		ReachableCount:     reachable,
		LatencySampleCount: len(latencies),
	}
	if observed > 0 {
		pct := math.Round(float64(reachable)*10000/float64(observed)) / 100
		st.ReachabilityPct = &pct
	}
	if len(latencies) > 0 {
		sort.Float64s(latencies)
		sum := 0.0
		for _, v := range latencies {
			sum += v
		}
		avg := round1(sum / float64(len(latencies)))
		p90Idx := int(math.Ceil(0.9*float64(len(latencies)))) - 1
		if p90Idx < 0 {
			p90Idx = 0
		}
		if p90Idx >= len(latencies) {
			p90Idx = len(latencies) - 1
		}
		p90 := round1(latencies[p90Idx])
		st.AvgLatencyMS = &avg
		st.P90LatencyMS = &p90
	}
	return st
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}
