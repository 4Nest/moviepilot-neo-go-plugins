package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	pluginID          = "DoubanSync"
	pluginName        = "豆瓣想看"
	pluginVersion     = "1.1.1"
	defaultCronExpr   = "*/30 * * * *"
	defaultDays       = 7
	maxHistoryRecords = 2000
	maxDoubanUsers    = 20
)

var reDoubanUserID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Config 是插件配置，字段名与 v3 版 DoubanSync 保持兼容。
type Config struct {
	Enabled  bool   `json:"enabled"`
	Notify   bool   `json:"notify"`
	OnlyOnce bool   `json:"onlyonce,omitempty"`
	Cron     string `json:"cron"`
	Days     int    `json:"days"`
	Users    string `json:"users"`
	Clear    bool   `json:"clear,omitempty"`
	UseProxy bool   `json:"use_proxy,omitempty"`
}

func DefaultConfig() Config {
	return Config{
		Enabled:  false,
		Notify:   true,
		Cron:     defaultCronExpr,
		Days:     defaultDays,
		Users:    "",
		UseProxy: false,
	}
}

func (c Config) EffectiveCron() string {
	if strings.TrimSpace(c.Cron) == "" {
		return defaultCronExpr
	}
	return strings.TrimSpace(c.Cron)
}

// UserIDs 解析用户填写的豆瓣用户 ID 列表（支持英文/中文逗号、分号、空格与换行分隔）。
func (c Config) UserIDs() []string {
	replacer := strings.NewReplacer("，", ",", "；", ",", ";", ",", "\n", ",", "\r", ",", "\t", ",", " ", ",")
	raw := replacer.Replace(strings.TrimSpace(c.Users))
	out := make([]string, 0, 4)
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		id := strings.TrimSpace(part)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func normalizeConfig(c Config) Config {
	c.Cron = strings.TrimSpace(c.Cron)
	if c.Cron == "" {
		c.Cron = defaultCronExpr
	}
	c.Users = strings.TrimSpace(c.Users)
	// 同步天数必须为正数：空值、0 或负数统一回退到默认 7 天，避免把 0 当成“不限天数”
	// 而回溯订阅全部历史「想看」条目。
	if c.Days <= 0 {
		c.Days = defaultDays
	}
	if c.Days > 3650 {
		c.Days = 3650
	}
	return c
}

func mergeConfigFromMap(base Config, raw map[string]any) Config {
	if raw == nil {
		return base
	}
	if v, ok := raw["enabled"]; ok {
		base.Enabled = parseBoolAny(v)
	}
	if v, ok := raw["notify"]; ok {
		base.Notify = parseBoolAny(v)
	}
	if v, ok := raw["onlyonce"]; ok {
		base.OnlyOnce = parseBoolAny(v)
	}
	if v, ok := raw["clear"]; ok {
		base.Clear = parseBoolAny(v)
	}
	if v, ok := raw["use_proxy"]; ok {
		base.UseProxy = parseBoolAny(v)
	}
	if v, ok := raw["cron"]; ok {
		base.Cron = strings.TrimSpace(fmt.Sprint(v))
	}
	if v, ok := raw["users"]; ok {
		base.Users = strings.TrimSpace(fmt.Sprint(v))
	}
	if v, ok := raw["days"]; ok {
		base.Days = parseIntAny(v, base.Days)
	}
	return normalizeConfig(base)
}

func parseBoolAny(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "1" || s == "true" || s == "yes" || s == "on"
	default:
		return false
	}
}

func parseIntAny(v any, fallback int) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		if err == nil {
			return n
		}
	}
	return fallback
}

func configToMap(c Config) map[string]any {
	n := normalizeConfig(c)
	return map[string]any{
		"enabled":   n.Enabled,
		"notify":    n.Notify,
		"cron":      n.Cron,
		"days":      n.Days,
		"users":     n.Users,
		"use_proxy": n.UseProxy,
	}
}

// ValidateDoubanUserID 严格校验单个豆瓣用户 ID，防路径遍历与非法字符注入。
func ValidateDoubanUserID(uid string) error {
	s := strings.TrimSpace(uid)
	if s == "" {
		return fmt.Errorf("豆瓣用户 ID 不能为空")
	}
	if s == "." || s == ".." || strings.Contains(s, "..") {
		return fmt.Errorf("豆瓣用户 ID 非法: %q", s)
	}
	if !reDoubanUserID.MatchString(s) {
		return fmt.Errorf("豆瓣用户 ID 仅允许 1-64 位字母、数字、点、下划线或连字符: %q", s)
	}
	return nil
}

// ValidateDoubanUsers 解析并校验全部豆瓣用户 ID 及数量上限。
func ValidateDoubanUsers(raw string) ([]string, error) {
	ids := (Config{Users: raw}).UserIDs()
	if len(ids) > maxDoubanUsers {
		return nil, fmt.Errorf("豆瓣用户数量过多（最多支持 %d 个，当前 %d 个）", maxDoubanUsers, len(ids))
	}
	for _, id := range ids {
		if err := ValidateDoubanUserID(id); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// ValidateCronExpr 校验标准 5 段 Cron 表达式（允许留空以使用默认值），直接复用宿主 pluginsdk 规则。
func ValidateCronExpr(expr string) error {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil
	}
	return pluginsdk.ValidateCronExpr(trimmed)
}
