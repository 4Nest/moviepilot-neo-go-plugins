package main

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	SiteModeAll     = "all"
	SiteModeInclude = "include"
	SiteModeExclude = "exclude"

	ActionSignIn = "signin" // 站点签到
	ActionLogin  = "login"  // 模拟登录（仅刷新活跃度与校验登录态）

	RunModeAuto   = "auto"   // 按站点已配置策略自动执行
	RunModeSignIn = "signin" // 仅执行签到
	RunModeLogin  = "login"  // 仅执行模拟登录

	StepModeDirect = "direct" // 自定义规则直接请求目标路径
	StepModeForm   = "form"   // 自定义规则先 GET 表单页再解析提交

	CronJobDailySign = "daily_sign"

	maxCustomRuleHeaders = 16
)

// SitePolicy 定义单个站点的独立执行策略（签到与模拟登录互不强绑）。
type SitePolicy struct {
	SignIn bool `json:"signin"`
	Login  bool `json:"login"`
}

// CustomSiteRule 定义针对特殊站点的自定义签到规则（按 site_id 或 domain 匹配，仅用于签到动作）。
type CustomSiteRule struct {
	SiteID          int64             `json:"site_id,omitempty"`
	Domain          string            `json:"domain,omitempty"`
	Method          string            `json:"method,omitempty"`    // GET | POST（默认 GET）
	Path            string            `json:"path"`                // 相对路径，如 /attendance.php 或 /api/signin
	StepMode        string            `json:"step_mode,omitempty"` // direct | form（默认 direct）
	Headers         map[string]string `json:"headers,omitempty"`   // 可选非敏感请求头（自动过滤受保护头）
	Body            string            `json:"body,omitempty"`
	ContentType     string            `json:"content_type,omitempty"`
	SuccessKeywords []string          `json:"success_keywords,omitempty"`
	AlreadyKeywords []string          `json:"already_keywords,omitempty"`
	FailKeywords    []string          `json:"fail_keywords,omitempty"`
}

// AutoSignInConfig 为站点自动签到插件持久化配置。
type AutoSignInConfig struct {
	Enabled             bool                  `json:"enabled"`
	Cron                string                `json:"cron"`
	Notify              bool                  `json:"notify"`
	NotifyOnFailureOnly bool                  `json:"notify_on_failure_only"`
	SkipSignedToday     bool                  `json:"skip_signed_today"`
	SiteMode            string                `json:"site_mode"`               // all | include | exclude（未在 site_policies 显式配置时的默认策略，100% 兼容 v1.0.0）
	SelectedSites       []int64               `json:"selected_sites"`          // 兼容 v1.0.0 的站点 ID 列表
	SitePolicies        map[string]SitePolicy `json:"site_policies,omitempty"` // key 为正整数站点 ID 字符串，如 "12"
	RetryCount          int                   `json:"retry_count"`
	DelayMinSec         int                   `json:"delay_min_sec"`
	DelayMaxSec         int                   `json:"delay_max_sec"`
	Concurrency         int                   `json:"concurrency"`
	TimeoutSec          int                   `json:"timeout_sec"`
	CleanDays           int                   `json:"clean_days"`
	CustomRules         []CustomSiteRule      `json:"custom_rules"`
}

func defaultConfig() AutoSignInConfig {
	return AutoSignInConfig{
		Enabled:             false,
		Cron:                "0 8 * * *",
		Notify:              true,
		NotifyOnFailureOnly: false,
		SkipSignedToday:     true,
		SiteMode:            SiteModeAll,
		SelectedSites:       []int64{},
		SitePolicies:        map[string]SitePolicy{},
		RetryCount:          1,
		DelayMinSec:         1,
		DelayMaxSec:         4,
		Concurrency:         2,
		TimeoutSec:          20,
		CleanDays:           30,
		CustomRules:         []CustomSiteRule{},
	}
}

func sitePolicyKey(siteID int64) string {
	return strconv.FormatInt(siteID, 10)
}

// resolveSitePolicy 解析单个站点生效的签到/模拟登录策略：
// 1) 若 site_policies 中存在该站显式配置，优先按显式配置生效；
// 2) 否则平滑回退到 v1.0.0 的 site_mode + selected_sites 默认勾选意图，确保旧配置零丢失。
func resolveSitePolicy(siteID int64, cfg AutoSignInConfig) SitePolicy {
	if len(cfg.SitePolicies) > 0 {
		if p, ok := cfg.SitePolicies[sitePolicyKey(siteID)]; ok {
			return p
		}
	}
	inSelected := false
	for _, id := range cfg.SelectedSites {
		if id == siteID {
			inSelected = true
			break
		}
	}
	switch cfg.SiteMode {
	case SiteModeInclude:
		return SitePolicy{SignIn: inSelected, Login: false}
	case SiteModeExclude:
		return SitePolicy{SignIn: !inSelected, Login: false}
	default:
		return SitePolicy{SignIn: true, Login: false}
	}
}

func normalizeRunMode(mode string, fallback string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		return fallback, nil
	}
	switch m {
	case RunModeAuto, RunModeSignIn, RunModeLogin:
		return m, nil
	default:
		return "", fmt.Errorf("不支持的执行模式: %q（仅支持 auto / signin / login）", mode)
	}
}

func isProtectedHeaderKey(key string) bool {
	kl := strings.ToLower(strings.TrimSpace(key))
	if kl == "" {
		return true
	}
	switch kl {
	case "cookie", "user-agent", "host", "content-length", "authorization", "proxy-authorization", "set-cookie", "x-api-key":
		return true
	}
	return strings.HasPrefix(kl, "x-mp-")
}

func sanitizeCustomRuleHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		tk := strings.TrimSpace(k)
		tv := strings.TrimSpace(v)
		if tk == "" || tv == "" || isProtectedHeaderKey(tk) {
			continue
		}
		if strings.ContainsAny(tk, "\r\n:") || strings.ContainsAny(tv, "\r\n") {
			continue
		}
		out[tk] = tv
		if len(out) >= maxCustomRuleHeaders {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeAndValidateConfig(in AutoSignInConfig) (AutoSignInConfig, error) {
	cfg := in
	cfg.Cron = strings.TrimSpace(cfg.Cron)
	if cfg.Cron == "" {
		cfg.Cron = "0 8 * * *"
	}
	if err := validateFiveFieldCron(cfg.Cron); err != nil {
		return cfg, err
	}

	cfg.SiteMode = strings.ToLower(strings.TrimSpace(cfg.SiteMode))
	switch cfg.SiteMode {
	case "", SiteModeAll:
		cfg.SiteMode = SiteModeAll
	case SiteModeInclude, SiteModeExclude:
	default:
		return cfg, fmt.Errorf("不支持的站点筛选模式: %s", cfg.SiteMode)
	}

	// 去重并过滤非法站点 ID
	seenSite := make(map[int64]struct{}, len(cfg.SelectedSites))
	cleanSites := make([]int64, 0, len(cfg.SelectedSites))
	for _, id := range cfg.SelectedSites {
		if id <= 0 {
			continue
		}
		if _, ok := seenSite[id]; ok {
			continue
		}
		seenSite[id] = struct{}{}
		cleanSites = append(cleanSites, id)
	}
	cfg.SelectedSites = cleanSites

	// 规范化站点独立策略映射，过滤非法 key
	cleanPolicies := make(map[string]SitePolicy, len(cfg.SitePolicies))
	for rawKey, policy := range cfg.SitePolicies {
		id, err := strconv.ParseInt(strings.TrimSpace(rawKey), 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		cleanPolicies[sitePolicyKey(id)] = policy
	}
	cfg.SitePolicies = cleanPolicies

	if cfg.RetryCount < 0 {
		cfg.RetryCount = 0
	}
	if cfg.RetryCount > 3 {
		cfg.RetryCount = 3
	}
	if cfg.DelayMinSec < 0 {
		cfg.DelayMinSec = 0
	}
	if cfg.DelayMinSec > 30 {
		cfg.DelayMinSec = 30
	}
	if cfg.DelayMaxSec < cfg.DelayMinSec {
		cfg.DelayMaxSec = cfg.DelayMinSec
	}
	if cfg.DelayMaxSec > 60 {
		cfg.DelayMaxSec = 60
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 2
	}
	if cfg.Concurrency > 4 {
		cfg.Concurrency = 4
	}
	if cfg.TimeoutSec < 5 {
		cfg.TimeoutSec = 5
	}
	if cfg.TimeoutSec > 30 {
		cfg.TimeoutSec = 30
	}
	if cfg.CleanDays < 7 {
		cfg.CleanDays = 7
	}
	if cfg.CleanDays > 90 {
		cfg.CleanDays = 90
	}

	cleanRules := make([]CustomSiteRule, 0, len(cfg.CustomRules))
	for i, r := range cfg.CustomRules {
		r.Domain = strings.ToLower(strings.TrimSpace(r.Domain))
		r.Path = strings.TrimSpace(r.Path)
		r.Method = strings.ToUpper(strings.TrimSpace(r.Method))
		if r.Method == "" {
			r.Method = "GET"
		}
		if r.Method != "GET" && r.Method != "POST" {
			return cfg, fmt.Errorf("自定义规则 #%d 方法仅支持 GET/POST，实际为 %q", i+1, r.Method)
		}
		r.StepMode = strings.ToLower(strings.TrimSpace(r.StepMode))
		if r.StepMode == "" {
			r.StepMode = StepModeDirect
		}
		if r.StepMode != StepModeDirect && r.StepMode != StepModeForm {
			return cfg, fmt.Errorf("自定义规则 #%d 请求模式仅支持 direct/form，实际为 %q", i+1, r.StepMode)
		}
		if r.SiteID <= 0 && r.Domain == "" {
			return cfg, fmt.Errorf("自定义规则 #%d 必须指定站点 ID 或域名", i+1)
		}
		if r.Path == "" {
			return cfg, fmt.Errorf("自定义规则 #%d 签到路径不能为空", i+1)
		}
		if !strings.HasPrefix(r.Path, "/") {
			return cfg, fmt.Errorf("自定义规则 #%d 签到路径必须以 / 开头（仅允许相对路径）", i+1)
		}
		r.ContentType = strings.TrimSpace(r.ContentType)
		r.Headers = sanitizeCustomRuleHeaders(r.Headers)
		r.SuccessKeywords = trimStringSlice(r.SuccessKeywords)
		r.AlreadyKeywords = trimStringSlice(r.AlreadyKeywords)
		r.FailKeywords = trimStringSlice(r.FailKeywords)
		cleanRules = append(cleanRules, r)
	}
	cfg.CustomRules = cleanRules
	return cfg, nil
}

func trimStringSlice(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if v := strings.TrimSpace(s); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func validateFiveFieldCron(expr string) error {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return fmt.Errorf("Cron 表达式必须为标准 5 段格式（分 时 日 月 周），实际为 %q", expr)
	}
	for _, f := range fields {
		for _, ch := range f {
			if (ch >= '0' && ch <= '9') || ch == '*' || ch == '/' || ch == '-' || ch == ',' {
				continue
			}
			return fmt.Errorf("Cron 表达式包含非法字符 %q", expr)
		}
	}
	return nil
}
