package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

// CureSeasonRule 描述单季拆分规则（与 CureTMDb tv.json 契约对齐）。
type CureSeasonRule struct {
	SeasonNumber int    `json:"season_number"`
	Name         string `json:"name,omitempty"`
	EpisodeCount int    `json:"episode_count"`
}

// CureRule 描述单部番剧的分季拆分规则。
type CureRule struct {
	Name    string           `json:"name"`
	Seasons []CureSeasonRule `json:"seasons"`
}

// RuleView 提供给前端搜索展示的标准化规则摘要。
type RuleView struct {
	TMDBID        int              `json:"tmdb_id"`
	Name          string           `json:"name"`
	Source        string           `json:"source"` // custom | remote
	SeasonCount   int              `json:"season_count"`
	TotalEpisodes int              `json:"total_episodes"`
	Seasons       []CureSeasonRule `json:"seasons"`
}

// SplitPlan 描述一部番剧从原始 TMDB 季集到拆分后逻辑多季的双向映射计划。
// - OrigToSplit / SplitToOrig / SplitSeasonEps 覆盖完整规则映射范围（供 episode.remap 热路径使用）；
// - RealSplitSeasonEps 仅统计上游 TMDB 真实已存在的集数（供内置代理 /3/tv/:id 输出准确 episode_count，避免虚构未播空季）。
type SplitPlan struct {
	TMDBID             int
	Name               string
	Source             string // custom | curetmdb | mock
	Seasons            []CureSeasonRule
	OrigToSplit        map[EpisodePoint]EpisodePoint
	SplitToOrig        map[EpisodePoint]EpisodePoint
	SplitSeasonEps     map[int][]int
	RealSplitSeasonEps map[int][]int
	OrigSeasonEps      map[int][]int
	HasOrigSnapshot    bool
	BuiltAt            time.Time
}

// ParseCureRulesJSON 解析与 CureTMDb tv.json 同构的规则字典。
// strict=true 时（用于用户自定义规则校验）拒绝任意非法条目；
// strict=false 时（用于远程 tv.json 加载）兼容 season_number=0 特别篇条目，并容忍单条畸形记录跳过而非整包失败。
func ParseCureRulesJSON(raw []byte, strict bool) (map[int]CureRule, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return map[int]CureRule{}, nil
	}
	var rawMap map[string]CureRule
	if err := json.Unmarshal([]byte(trimmed), &rawMap); err != nil {
		return nil, fmt.Errorf("JSON 解析失败: %w", err)
	}
	out := make(map[int]CureRule, len(rawMap))
	for idStr, rule := range rawMap {
		id, err := strconv.Atoi(strings.TrimSpace(idStr))
		if err != nil || id <= 0 {
			if strict {
				return nil, fmt.Errorf("无效的 TMDB ID 键 %q（必须为正整数）", idStr)
			}
			continue
		}
		if len(rule.Seasons) == 0 {
			continue
		}
		validSeasons := make([]CureSeasonRule, 0, len(rule.Seasons))
		seenSeason := make(map[int]struct{}, len(rule.Seasons))
		badRule := false
		for _, s := range rule.Seasons {
			// 上游 CureTMDb/tv.json 部分作品（如死神 30984）含 season_number=0 特别篇声明，解析允许保留但拆分正片时跳过
			if s.SeasonNumber < 0 || s.EpisodeCount < 1 || s.EpisodeCount > maxRuleEpisodeCount {
				if strict {
					return nil, fmt.Errorf("TMDB #%d 存在非法季配置: season=%d episodes=%d", id, s.SeasonNumber, s.EpisodeCount)
				}
				badRule = true
				break
			}
			if _, dup := seenSeason[s.SeasonNumber]; dup {
				if strict {
					return nil, fmt.Errorf("TMDB #%d 存在重复季号 %d", id, s.SeasonNumber)
				}
				badRule = true
				break
			}
			seenSeason[s.SeasonNumber] = struct{}{}
			if strings.TrimSpace(s.Name) == "" {
				if s.SeasonNumber == 0 {
					s.Name = "特别篇"
				} else {
					s.Name = fmt.Sprintf("第 %d 季", s.SeasonNumber)
				}
			}
			validSeasons = append(validSeasons, s)
		}
		if badRule {
			continue
		}
		// 至少需包含 1 个正片季 (season_number >= 1)
		hasMainSeason := false
		for _, s := range validSeasons {
			if s.SeasonNumber >= 1 {
				hasMainSeason = true
				break
			}
		}
		if !hasMainSeason {
			if strict {
				return nil, fmt.Errorf("TMDB #%d 至少需要包含 1 个正片季 (season_number >= 1)", id)
			}
			continue
		}
		sort.Slice(validSeasons, func(i, j int) bool {
			return validSeasons[i].SeasonNumber < validSeasons[j].SeasonNumber
		})
		rule.Name = strings.TrimSpace(rule.Name)
		rule.Seasons = validSeasons
		out[id] = rule
	}
	return out, nil
}

// BuildSplitPlanFromRule 根据规则与可选的原始 TMDB 各季集数表构造双向映射计划。
// 特别注意：跳过规则与原始数据中的 season_number <= 0（特别篇），确保正片集号永不被特别篇错位消耗。
func BuildSplitPlanFromRule(tmdbID int, rule CureRule, source string, origSeasons map[int][]int) *SplitPlan {
	if len(rule.Seasons) == 0 {
		return nil
	}
	seasons := make([]CureSeasonRule, 0, len(rule.Seasons))
	for _, s := range rule.Seasons {
		if s.SeasonNumber >= 1 && s.EpisodeCount >= 1 {
			seasons = append(seasons, s)
		}
	}
	if len(seasons) == 0 {
		return nil
	}
	sort.Slice(seasons, func(i, j int) bool {
		return seasons[i].SeasonNumber < seasons[j].SeasonNumber
	})

	totalRuleEps := 0
	for _, s := range seasons {
		totalRuleEps += s.EpisodeCount
	}
	if totalRuleEps <= 0 {
		return nil
	}

	// 收集原始 TMDB 正片季集序列（跳过 season <= 0 特别篇）
	origPoints := make([]EpisodePoint, 0, totalRuleEps)
	cleanOrig := make(map[int][]int)
	hasOrigSnapshot := false
	if len(origSeasons) > 0 {
		sNums := make([]int, 0, len(origSeasons))
		for sn := range origSeasons {
			if sn > 0 {
				sNums = append(sNums, sn)
			}
		}
		sort.Ints(sNums)
		for _, sn := range sNums {
			eps := sanitizePositiveSorted(origSeasons[sn])
			if len(eps) == 0 {
				continue
			}
			cleanOrig[sn] = eps
			for _, ep := range eps {
				origPoints = append(origPoints, EpisodePoint{Season: sn, Episode: ep})
			}
		}
		hasOrigSnapshot = len(origPoints) > 0
	}

	realOrigCount := len(origPoints)
	// 若无原始快照，按常见单季合并假设 (S01E01..EN) 构建规则映射；
	// 若有原始快照但总集数少于规则预留集数，在映射表中延伸补齐供 remap 使用，但代理输出仍以 realOrigCount 为准。
	if len(origPoints) == 0 {
		eps := make([]int, 0, totalRuleEps)
		for i := 1; i <= totalRuleEps; i++ {
			eps = append(eps, i)
			origPoints = append(origPoints, EpisodePoint{Season: 1, Episode: i})
		}
		cleanOrig[1] = eps
		realOrigCount = len(origPoints)
	} else if len(origPoints) < totalRuleEps {
		last := origPoints[len(origPoints)-1]
		extra := totalRuleEps - len(origPoints)
		for i := 1; i <= extra; i++ {
			ep := last.Episode + i
			origPoints = append(origPoints, EpisodePoint{Season: last.Season, Episode: ep})
			cleanOrig[last.Season] = append(cleanOrig[last.Season], ep)
		}
	}

	origToSplit := make(map[EpisodePoint]EpisodePoint, len(origPoints))
	splitToOrig := make(map[EpisodePoint]EpisodePoint, len(origPoints))
	splitSeasonEps := make(map[int][]int, len(seasons))
	realSplitSeasonEps := make(map[int][]int, len(seasons))

	cursor := 0
	for idx, s := range seasons {
		count := s.EpisodeCount
		// 若原始 TMDB 集数已超出规则声明总量，将多出的最新连载集顺延归入最后一季
		if idx == len(seasons)-1 && len(origPoints)-cursor > count {
			count = len(origPoints) - cursor
			seasons[idx].EpisodeCount = count
		}
		eps := make([]int, 0, count)
		realEps := make([]int, 0, count)
		for ep := 1; ep <= count && cursor < len(origPoints); ep++ {
			origPt := origPoints[cursor]
			splitPt := EpisodePoint{Season: s.SeasonNumber, Episode: ep}
			origToSplit[origPt] = splitPt
			splitToOrig[splitPt] = origPt
			eps = append(eps, ep)
			if cursor < realOrigCount {
				realEps = append(realEps, ep)
			}
			cursor++
		}
		if len(eps) > 0 {
			splitSeasonEps[s.SeasonNumber] = eps
		}
		if len(realEps) > 0 {
			realSplitSeasonEps[s.SeasonNumber] = realEps
		}
	}

	return &SplitPlan{
		TMDBID:             tmdbID,
		Name:               rule.Name,
		Source:             source,
		Seasons:            seasons,
		OrigToSplit:        origToSplit,
		SplitToOrig:        splitToOrig,
		SplitSeasonEps:     splitSeasonEps,
		RealSplitSeasonEps: realSplitSeasonEps,
		OrigSeasonEps:      cleanOrig,
		HasOrigSnapshot:    hasOrigSnapshot,
		BuiltAt:            time.Now(),
	}
}

// RuleStore 管理远程 CureTMDb 规则与用户本地自定义规则的并发安全存储、缓存与刷新。
type RuleStore struct {
	mu              sync.RWMutex
	remoteRules     map[int]CureRule
	customRules     map[int]CureRule
	lastRefreshedAt string
	lastSourceURL   string
	lastError       string
}

func NewRuleStore() *RuleStore {
	return &RuleStore{
		remoteRules: make(map[int]CureRule),
		customRules: make(map[int]CureRule),
	}
}

// SetCustomRulesJSON 解析并应用本地自定义规则（最高优先级）。
func (s *RuleStore) SetCustomRulesJSON(raw string) error {
	parsed, err := ParseCureRulesJSON([]byte(raw), true)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.customRules = parsed
	s.mu.Unlock()
	return nil
}

// SetRemoteRules 替换已加载的远程 CureTMDb 规则（源 URL 自动剥离 Query/Fragment 防止凭据落盘或暴露）。
func (s *RuleStore) SetRemoteRules(rules map[int]CureRule, sourceURL, refreshedAt string) {
	cp := make(map[int]CureRule, len(rules))
	for k, v := range rules {
		cp[k] = cloneCureRule(v)
	}
	s.mu.Lock()
	s.remoteRules = cp
	s.lastSourceURL = stripURLQueryAndFragment(sourceURL)
	s.lastRefreshedAt = refreshedAt
	s.lastError = ""
	s.mu.Unlock()
}

// SetLastError 记录最近一次规则刷新失败信息（不覆盖已有可用缓存规则）。
func (s *RuleStore) SetLastError(errMsg string) {
	s.mu.Lock()
	s.lastError = redactSensitive(errMsg)
	s.mu.Unlock()
}

// Lookup 按「本地自定义规则 > 远程 CureTMDb 规则」优先级查找番剧规则。
func (s *RuleStore) Lookup(tmdbID int) (CureRule, string, bool) {
	if tmdbID <= 0 {
		return CureRule{}, "", false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if r, ok := s.customRules[tmdbID]; ok {
		return cloneCureRule(r), "custom", true
	}
	if r, ok := s.remoteRules[tmdbID]; ok {
		return cloneCureRule(r), "curetmdb", true
	}
	return CureRule{}, "", false
}

// RuleStoreSummary 返回规则库统计快照。
type RuleStoreSummary struct {
	RemoteCount     int    `json:"remote_count"`
	CustomCount     int    `json:"custom_count"`
	EffectiveCount  int    `json:"effective_count"`
	LastRefreshedAt string `json:"last_refreshed_at,omitempty"`
	LastSourceURL   string `json:"last_source_url,omitempty"`
	LastError       string `json:"last_error,omitempty"`
}

func (s *RuleStore) Summary() RuleStoreSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	merged := make(map[int]struct{}, len(s.remoteRules)+len(s.customRules))
	for id := range s.remoteRules {
		merged[id] = struct{}{}
	}
	for id := range s.customRules {
		merged[id] = struct{}{}
	}
	return RuleStoreSummary{
		RemoteCount:     len(s.remoteRules),
		CustomCount:     len(s.customRules),
		EffectiveCount:  len(merged),
		LastRefreshedAt: s.lastRefreshedAt,
		LastSourceURL:   s.lastSourceURL,
		LastError:       s.lastError,
	}
}

// List 返回合并去重后的规则列表（支持关键词/TMDB ID/来源筛选与分页）。
func (s *RuleStore) List(query, sourceFilter string, page, pageSize int) ([]RuleView, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 30
	}
	q := strings.ToLower(strings.TrimSpace(query))
	sf := strings.ToLower(strings.TrimSpace(sourceFilter))

	s.mu.RLock()
	combined := make(map[int]RuleView, len(s.remoteRules)+len(s.customRules))
	for id, r := range s.remoteRules {
		combined[id] = toRuleView(id, r, "remote")
	}
	for id, r := range s.customRules {
		combined[id] = toRuleView(id, r, "custom")
	}
	s.mu.RUnlock()

	filtered := make([]RuleView, 0, len(combined))
	for _, rv := range combined {
		if sf == "custom" && rv.Source != "custom" {
			continue
		}
		if sf == "remote" && rv.Source != "remote" {
			continue
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(rv.Name), q) && !strings.Contains(strconv.Itoa(rv.TMDBID), q) {
				continue
			}
		}
		filtered = append(filtered, rv)
	}
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].Source != filtered[j].Source {
			return filtered[i].Source == "custom"
		}
		return filtered[i].TMDBID < filtered[j].TMDBID
	})
	total := len(filtered)
	start := (page - 1) * pageSize
	if start >= total {
		return []RuleView{}, total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return filtered[start:end], total
}

// ExportRemoteRulesMap 导出远程规则快照（用于 KV 冷启动备份）。
func (s *RuleStore) ExportRemoteRulesMap() map[string]CureRule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]CureRule, len(s.remoteRules))
	for id, r := range s.remoteRules {
		out[strconv.Itoa(id)] = cloneCureRule(r)
	}
	return out
}

func toRuleView(id int, r CureRule, source string) RuleView {
	total := 0
	mainSeasons := make([]CureSeasonRule, 0, len(r.Seasons))
	for _, s := range r.Seasons {
		if s.SeasonNumber >= 1 {
			total += s.EpisodeCount
			mainSeasons = append(mainSeasons, s)
		}
	}
	return RuleView{
		TMDBID:        id,
		Name:          r.Name,
		Source:        source,
		SeasonCount:   len(mainSeasons),
		TotalEpisodes: total,
		Seasons:       mainSeasons,
	}
}

func cloneCureRule(r CureRule) CureRule {
	return CureRule{
		Name:    r.Name,
		Seasons: append([]CureSeasonRule(nil), r.Seasons...),
	}
}

func sanitizePositiveSorted(in []int) []int {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(in))
	out := make([]int, 0, len(in))
	for _, v := range in {
		if v <= 0 {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Ints(out)
	return out
}

// safePublicDialContext 拒绝指向云元数据/链路本地/私网/回环地址的直连拨号，防 SSRF 与 DNS 重绑定。
func safePublicDialContext(allowLoopback bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if isBlockedMetadataHost(host) {
			return nil, fmt.Errorf("拒绝连接受限地址: %s", host)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("解析主机 %s 失败: %w", host, err)
		}
		var chosen net.IP
		for _, ipAddr := range ips {
			ip := ipAddr.IP
			if allowLoopback {
				if isLinkLocalOrUnspecifiedIP(ip) {
					continue
				}
			} else {
				if isPrivateOrRestrictedIP(ip) {
					continue
				}
			}
			chosen = ip
			break
		}
		if chosen == nil {
			return nil, fmt.Errorf("拒绝连接内网或受限目标地址: %s", host)
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(chosen.String(), port))
	}
}

// PublicHTTPFetcher 封装公网 HTTP 请求（优先经宿主 NetFetch 复用 PROXY_HOST，降级使用带 SSRF 护栏的直连客户端）。
type PublicHTTPFetcher struct {
	host       cureHostClient
	directHTTP *http.Client
	hasNet     bool
}

func NewPublicHTTPFetcher(host cureHostClient, hasNetFetch bool) *PublicHTTPFetcher {
	return newPublicHTTPFetcherWithOptions(host, hasNetFetch, false)
}

func newPublicHTTPFetcherWithOptions(host cureHostClient, hasNetFetch bool, allowLocalForTest bool) *PublicHTTPFetcher {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = safePublicDialContext(allowLocalForTest)
	return &PublicHTTPFetcher{
		host: host,
		directHTTP: &http.Client{
			Transport: tr,
			Timeout:   20 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("重定向次数过多")
				}
				if req.URL == nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
					return errors.New("拒绝非 HTTP(S) 重定向")
				}
				if isBlockedMetadataHost(req.URL.Hostname()) {
					return errors.New("拒绝重定向至受限地址")
				}
				// 跨主机重定向时剥离敏感鉴权头
				if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
					req.Header.Del("Authorization")
					req.Header.Del("Cookie")
				}
				return nil
			},
		},
		hasNet: hasNetFetch,
	}
}

func (f *PublicHTTPFetcher) Fetch(ctx context.Context, method, targetURL string, headers map[string]string, body string, useHostProxy bool, timeoutSec int) (int, string, []byte, error) {
	if timeoutSec <= 0 {
		timeoutSec = 15
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodPost {
		return 0, "", nil, fmt.Errorf("拒绝不支持的 HTTP 方法 %s", method)
	}

	// 公网请求且宿主支持 NetFetch 且开启复用宿主代理时，经能力桥代发（凭据永不出宿主）
	if useHostProxy && f.hasNet && f.host != nil {
		resp, err := f.host.NetFetch(ctx, pluginsdk.NetFetchRequest{
			URL:            targetURL,
			Method:         method,
			Headers:        headers,
			Body:           body,
			UseProxy:       true,
			TimeoutSeconds: timeoutSec,
		})
		if err == nil && resp != nil {
			return resp.StatusCode, resp.ContentType, []byte(resp.Body), nil
		}
		if err != nil && !errors.Is(err, pluginsdk.ErrUnsupportedCapability) {
			return 0, "", nil, err
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	hreq, err := http.NewRequestWithContext(reqCtx, method, targetURL, bodyReader)
	if err != nil {
		return 0, "", nil, err
	}
	for k, v := range headers {
		if strings.TrimSpace(k) != "" {
			hreq.Header.Set(k, v)
		}
	}
	if hreq.Header.Get("User-Agent") == "" {
		hreq.Header.Set("User-Agent", "CureTMDbAnime-NeoGo/1.0")
	}
	resp, err := f.directHTTP.Do(hreq)
	if err != nil {
		return 0, "", nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, resp.Header.Get("Content-Type"), nil, err
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), raw, nil
}
