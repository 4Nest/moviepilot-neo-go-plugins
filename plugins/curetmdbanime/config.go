package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	ServiceModeBuiltin   = "builtin"
	ServiceModeExternal  = "external"
	ServiceModeRemapOnly = "remap_only"

	RemapDirectionSplit = "split"
	RemapDirectionMerge = "merge"

	DefaultCureSourceURL = "https://raw.githubusercontent.com/wikrin/CureTMDb/main/tv.json"
	DefaultTMDBAPIURL    = "https://api.themoviedb.org"
	DefaultBangumiAPIURL = "https://api.bgm.tv"
	DefaultTVDBAPIURL    = "https://api4.thetvdb.com/v4"
	DefaultExternalURL   = "http://127.0.0.1:8632"

	secretMaskPlaceholder = "********"
	animeGenreID          = 16
	maxRuleEpisodeCount   = 5000
)

// Config 描述 CureTMDbAnime Go 原生插件的完整持久化配置。
type Config struct {
	Enabled                bool   `json:"enabled"`
	ServiceMode            string `json:"service_mode"`              // builtin | external | remap_only
	RemapDirection         string `json:"remap_direction"`           // split | merge
	ProxyBindHost          string `json:"proxy_bind_host"`           // 127.0.0.1 | 0.0.0.0 | ::1
	ProxyPort              int    `json:"proxy_port"`                // 1024..65535
	ExternalURL            string `json:"external_url"`              // 外部 CureTMDbAnime 容器地址
	ManagementToken        string `json:"management_token"`          // 外部管理令牌（对外返回脱敏掩码）
	TMDBAPIURL             string `json:"tmdb_api_url"`              // 内置代理上游 TMDB 地址
	BangumiAPIURL          string `json:"bangumi_api_url"`           // 上游监测用 Bangumi 地址
	TVDBAPIURL             string `json:"tvdb_api_url"`              // 上游监测用 TVDB v4 地址
	UseHostProxy           bool   `json:"use_host_proxy"`            // 公网请求优先走宿主 NetFetch（复用宿主 PROXY_HOST）
	BangumiUseProxy        bool   `json:"bangumi_use_proxy"`         // Bangumi 探测请求是否走代理
	CureSourceURL          string `json:"cure_source_url"`           // 远程 CureTMDb tv.json 地址
	CustomRulesJSON        string `json:"custom_rules_json"`         // 用户本地覆写规则 JSON（最高优先）
	EnableCorrection       bool   `json:"enable_correction"`         // 是否启用 episode.remap 季集修正
	AnimeOnly              bool   `json:"anime_only"`                // 仅对动画(genre=16)或命中规则库的剧集修正
	AssumeSeasonByWindow   bool   `json:"assume_season_by_window"`   // 默认落入 S01 时按发布时间匹配播出窗口推季号
	ProductionCycleGapDays int    `json:"production_cycle_gap_days"` // 逐集播出间隔超过该天数切分制作周期
	GraceEpisodes          int    `json:"grace_episodes"`            // 连载中最新季允许滞后的宽限集数
	HistoryMaxRecords      int    `json:"history_max_records"`       // 聚合修正历史最大保留条数
}

// DefaultConfig 返回开箱即用的推荐默认配置（默认禁用，由用户在配置页启用）。
func DefaultConfig() Config {
	return Config{
		Enabled:                false,
		ServiceMode:            ServiceModeBuiltin,
		RemapDirection:         RemapDirectionSplit,
		ProxyBindHost:          "127.0.0.1",
		ProxyPort:              8632,
		ExternalURL:            DefaultExternalURL,
		ManagementToken:        "",
		TMDBAPIURL:             DefaultTMDBAPIURL,
		BangumiAPIURL:          DefaultBangumiAPIURL,
		TVDBAPIURL:             DefaultTVDBAPIURL,
		UseHostProxy:           true,
		BangumiUseProxy:        true,
		CureSourceURL:          DefaultCureSourceURL,
		CustomRulesJSON:        "",
		EnableCorrection:       true,
		AnimeOnly:              true,
		AssumeSeasonByWindow:   false,
		ProductionCycleGapDays: 70,
		GraceEpisodes:          2,
		HistoryMaxRecords:      2000,
	}
}

// MaskedCopy 返回向前端暴露的安全脱敏视图（不回传明文令牌，并脱敏规则源查询凭据）。
func (c Config) MaskedCopy() Config {
	cp := c
	if strings.TrimSpace(cp.ManagementToken) != "" {
		cp.ManagementToken = secretMaskPlaceholder
	}
	if cp.CureSourceURL != "" {
		cp.CureSourceURL = redactSensitive(cp.CureSourceURL)
	}
	return cp
}

// PreserveMaskedSecrets 在前端回传掩码占位符时，仅当目标端点 Origin 未变化时保留既有令牌，防止替换地址窃取旧令牌。
func (c *Config) PreserveMaskedSecrets(prev Config) {
	if strings.TrimSpace(c.ManagementToken) == secretMaskPlaceholder {
		if sameURLOrigin(c.ExternalURL, prev.ExternalURL) {
			c.ManagementToken = prev.ManagementToken
		} else {
			c.ManagementToken = ""
		}
	}
	// 若前端回传了被脱敏的 CureSourceURL（且基础路径一致），保留旧地址避免覆盖
	if c.CureSourceURL != "" && strings.Contains(c.CureSourceURL, "[REDACTED]") && prev.CureSourceURL != "" {
		if stripURLQueryAndFragment(c.CureSourceURL) == stripURLQueryAndFragment(prev.CureSourceURL) {
			c.CureSourceURL = prev.CureSourceURL
		}
	}
}

// ConfigFromMap 从松散 map（宿主持久化配置或前端 JSON）解析强类型 Config。
func ConfigFromMap(raw map[string]any) (Config, error) {
	cfg := DefaultConfig()
	if len(raw) == 0 {
		return cfg, nil
	}
	buf, err := json.Marshal(raw)
	if err != nil {
		return cfg, fmt.Errorf("序列化配置失败: %w", err)
	}
	if err := json.Unmarshal(buf, &cfg); err != nil {
		return cfg, fmt.Errorf("解析配置字段失败: %w", err)
	}
	// 兼容原版 Python 插件的旧字段名（source / port / service_mode=local）
	if v, ok := raw["source"].(string); ok && strings.TrimSpace(v) != "" && cfg.CureSourceURL == DefaultCureSourceURL {
		cfg.CureSourceURL = strings.TrimSpace(v)
	}
	if v, ok := raw["port"]; ok && raw["proxy_port"] == nil {
		if p, okInt := anyToInt(v); okInt && p > 0 {
			cfg.ProxyPort = p
		}
	}
	if v, ok := raw["service_mode"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "local") {
		cfg.ServiceMode = ServiceModeBuiltin
	}
	return cfg.NormalizeAndValidate()
}

// ToMap 将 Config 转为持久化字典。
func (c Config) ToMap() map[string]any {
	buf, err := json.Marshal(c)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(buf, &out); err != nil {
		return map[string]any{}
	}
	return out
}

// NormalizeAndValidate 归一化字段并校验所有安全与业务边界。
func (c Config) NormalizeAndValidate() (Config, error) {
	c.ServiceMode = strings.ToLower(strings.TrimSpace(c.ServiceMode))
	if c.ServiceMode == "" || c.ServiceMode == "local" {
		c.ServiceMode = ServiceModeBuiltin
	}
	switch c.ServiceMode {
	case ServiceModeBuiltin, ServiceModeExternal, ServiceModeRemapOnly:
	default:
		return c, fmt.Errorf("不支持的服务模式 %q（仅支持 builtin / external / remap_only）", c.ServiceMode)
	}

	c.RemapDirection = strings.ToLower(strings.TrimSpace(c.RemapDirection))
	if c.RemapDirection == "" {
		c.RemapDirection = RemapDirectionSplit
	}
	switch c.RemapDirection {
	case RemapDirectionSplit, RemapDirectionMerge:
	default:
		return c, fmt.Errorf("不支持的映射方向 %q（仅支持 split / merge）", c.RemapDirection)
	}

	c.ProxyBindHost = strings.TrimSpace(c.ProxyBindHost)
	if c.ProxyBindHost == "" {
		c.ProxyBindHost = "127.0.0.1"
	}
	switch c.ProxyBindHost {
	case "127.0.0.1", "0.0.0.0", "::1":
	default:
		return c, fmt.Errorf("内置代理监听地址仅支持 127.0.0.1、0.0.0.0 或 ::1，当前=%q", c.ProxyBindHost)
	}

	if c.ProxyPort == 0 {
		c.ProxyPort = 8632
	}
	if c.ProxyPort < 1024 || c.ProxyPort > 65535 {
		return c, fmt.Errorf("内置代理端口必须在 1024~65535 范围内，当前=%d", c.ProxyPort)
	}

	var err error
	c.ExternalURL, err = normalizeBaseHTTPURL(c.ExternalURL, DefaultExternalURL, "外部服务地址", true)
	if err != nil {
		return c, err
	}
	c.TMDBAPIURL, err = normalizeBaseHTTPURL(c.TMDBAPIURL, DefaultTMDBAPIURL, "TMDB 上游地址", false)
	if err != nil {
		return c, err
	}
	// 防止用户误填末尾 /3 导致上游请求拼成 /3/3/...
	if strings.HasSuffix(c.TMDBAPIURL, "/3") {
		c.TMDBAPIURL = strings.TrimSuffix(c.TMDBAPIURL, "/3")
	}
	// 防止内置代理模式将上游 TMDB 地址指向自身监听端口造成无限递归
	if c.ServiceMode == ServiceModeBuiltin && pointsToSelfProxy(c.TMDBAPIURL, c.ProxyPort) {
		return c, fmt.Errorf("TMDB 上游地址不能指向内置代理自身端口 %d", c.ProxyPort)
	}

	c.BangumiAPIURL, err = normalizeBaseHTTPURL(c.BangumiAPIURL, DefaultBangumiAPIURL, "Bangumi 上游地址", false)
	if err != nil {
		return c, err
	}
	c.TVDBAPIURL, err = normalizeBaseHTTPURL(c.TVDBAPIURL, DefaultTVDBAPIURL, "TVDB 上游地址", false)
	if err != nil {
		return c, err
	}

	c.CureSourceURL = strings.TrimSpace(c.CureSourceURL)
	if c.CureSourceURL != "" {
		u, parseErr := url.Parse(c.CureSourceURL)
		if parseErr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			return c, errors.New("规则源地址必须为合法且不含凭据的 HTTP(S) URL")
		}
		if isBlockedMetadataHost(u.Hostname()) {
			return c, errors.New("规则源地址禁止指向受限元数据地址")
		}
	}

	if c.ProductionCycleGapDays == 0 {
		c.ProductionCycleGapDays = 70
	}
	if c.ProductionCycleGapDays < 20 || c.ProductionCycleGapDays > 365 {
		return c, fmt.Errorf("制作周期间隔天数必须在 20~365 之间，当前=%d", c.ProductionCycleGapDays)
	}

	if c.GraceEpisodes < 0 || c.GraceEpisodes > 5 {
		return c, fmt.Errorf("连载宽限集数必须在 0~5 之间，当前=%d", c.GraceEpisodes)
	}

	if c.HistoryMaxRecords == 0 {
		c.HistoryMaxRecords = 2000
	}
	if c.HistoryMaxRecords < 100 || c.HistoryMaxRecords > 10000 {
		return c, fmt.Errorf("历史保留条数上限必须在 100~10000 之间，当前=%d", c.HistoryMaxRecords)
	}

	c.CustomRulesJSON = strings.TrimSpace(c.CustomRulesJSON)
	if c.CustomRulesJSON != "" {
		if _, parseErr := ParseCureRulesJSON([]byte(c.CustomRulesJSON), true); parseErr != nil {
			return c, fmt.Errorf("本地自定义规则 JSON 格式错误: %w", parseErr)
		}
	}

	c.ManagementToken = strings.TrimSpace(c.ManagementToken)
	return c, nil
}

// LocalProxyBaseURL 返回内置代理的可访问回环地址（供宿主 TMDB_API_DOMAIN 配置参考）。
func (c Config) LocalProxyBaseURL() string {
	host := c.ProxyBindHost
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	if host == "::1" {
		return fmt.Sprintf("http://[::1]:%d", c.ProxyPort)
	}
	return fmt.Sprintf("http://%s:%d", host, c.ProxyPort)
}

// EffectiveServiceAddress 返回当前模式下的代理服务地址（remap_only 模式为空）。
func (c Config) EffectiveServiceAddress() string {
	switch c.ServiceMode {
	case ServiceModeBuiltin:
		return c.LocalProxyBaseURL()
	case ServiceModeExternal:
		return c.ExternalURL
	default:
		return ""
	}
}

func normalizeBaseHTTPURL(raw, fallback, label string, allowPrivate bool) (string, error) {
	val := strings.TrimRight(strings.TrimSpace(raw), "/")
	if val == "" {
		val = fallback
	}
	u, err := url.Parse(val)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%s必须为不含账号、查询参数或片段的 HTTP(S) 基础地址", label)
	}
	if p := u.Port(); p != "" {
		n, perr := strconv.Atoi(p)
		if perr != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("%s端口无效: %s", label, p)
		}
	}
	host := u.Hostname()
	if isBlockedMetadataHost(host) {
		return "", fmt.Errorf("%s禁止指向云元数据或链路本地地址", label)
	}
	if !allowPrivate {
		if ip := net.ParseIP(host); ip != nil && isLinkLocalOrUnspecifiedIP(ip) {
			return "", fmt.Errorf("%s禁止指向链路本地或未指定 IP 地址", label)
		}
	}
	return val, nil
}

func sameURLOrigin(a, b string) bool {
	ua, errA := url.Parse(strings.TrimSpace(a))
	ub, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil || ua == nil || ub == nil {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) &&
		strings.EqualFold(ua.Hostname(), ub.Hostname()) &&
		effectiveURLPort(ua) == effectiveURLPort(ub)
}

func effectiveURLPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

func stripURLQueryAndFragment(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return ""
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.User = nil
	return u.String()
}

func pointsToSelfProxy(rawURL string, port int) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	isLocal := host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "0.0.0.0"
	if !isLocal {
		if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
			isLocal = true
		}
	}
	return isLocal && effectiveURLPort(u) == strconv.Itoa(port)
}

func isBlockedMetadataHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return true
	}
	if h == "metadata.google.internal" || h == "metadata" || h == "instance-data" || strings.HasSuffix(h, ".metadata.google.internal") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return isLinkLocalOrUnspecifiedIP(ip)
	}
	return false
}

func isLinkLocalOrUnspecifiedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
		// 0.0.0.0/8 与 169.254.0.0/16（含云元数据 IMDS 169.254.169.254）
		if ip[0] == 0 || (ip[0] == 169 && ip[1] == 254) {
			return true
		}
	}
	return ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast()
}

func isPrivateOrRestrictedIP(ip net.IP) bool {
	if isLinkLocalOrUnspecifiedIP(ip) || ip.IsLoopback() || ip.IsPrivate() {
		return true
	}
	// CGNAT 100.64.0.0/10
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
	}
	return false
}

func anyToInt(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case int64:
		return int(t), true
	case float64:
		return int(t), true
	case json.Number:
		n, err := t.Int64()
		return int(n), err == nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		return n, err == nil
	default:
		return 0, false
	}
}

var (
	reRedactAuthSchemes = regexp.MustCompile(`(?i)\b(bearer|basic|token)\s+[A-Za-z0-9._~+/=-]{6,}`)
	reRedactQueryKeys   = regexp.MustCompile(`(?i)(api_key|apikey|x-api-key|token|authorization|password|passwd|pwd|passkey|authkey|secret|sign|sig|session_id|guest_session_id|proxy|cookie)=([^\s&"']+)`)
	reRedactJSONKeys    = regexp.MustCompile(`(?i)("(?:api_key|apikey|token|access_token|refresh_token|auth_token|management_token|password|secret|passkey|session_id|guest_session_id|authorization|cookie)"\s*:\s*")[^"]*(")`)
	reRedactURLCreds    = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^\s/@]+@`)
)

// redactSensitive 对日志、错误与历史理由中的常见凭据做脱敏截断。
func redactSensitive(msg string) string {
	if msg == "" {
		return ""
	}
	out := reRedactAuthSchemes.ReplaceAllString(msg, "${1} [REDACTED]")
	out = reRedactQueryKeys.ReplaceAllString(out, "${1}=[REDACTED]")
	out = reRedactJSONKeys.ReplaceAllString(out, `${1}[REDACTED]${2}`)
	out = reRedactURLCreds.ReplaceAllString(out, "${1}[REDACTED]@")
	runes := []rune(out)
	if len(runes) > 1024 {
		return string(runes[:1024]) + "..."
	}
	return out
}
