package main

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	pluginID          = "DoubanSync"
	pluginName        = "豆瓣想看"
	pluginVersion     = "1.1.0"
	defaultCronExpr   = "*/30 * * * *"
	defaultDays       = 7
	maxHistoryRecords = 2000
)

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

// ValidateCronExpr 校验标准 5 段 Cron 表达式（允许留空以使用默认值）。
func ValidateCronExpr(expr string) error {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil
	}
	fields := strings.Fields(trimmed)
	if len(fields) != 5 {
		return fmt.Errorf("需要 5 段字段（分 时 日 月 周），当前为 %d 段", len(fields))
	}
	bounds := [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	for i, field := range fields {
		minV, maxV := bounds[i][0], bounds[i][1]
		for _, part := range strings.Split(field, ",") {
			if part == "" {
				return fmt.Errorf("第 %d 段存在空项", i+1)
			}
			rangePart := part
			if strings.Contains(part, "/") {
				segs := strings.Split(part, "/")
				if len(segs) != 2 || segs[1] == "" {
					return fmt.Errorf("第 %d 段步长格式无效: %s", i+1, part)
				}
				step, err := strconv.Atoi(segs[1])
				if err != nil || step <= 0 {
					return fmt.Errorf("第 %d 段步长必须为正整数: %s", i+1, part)
				}
				rangePart = segs[0]
			}
			if rangePart == "*" {
				continue
			}
			if strings.Contains(rangePart, "-") {
				segs := strings.Split(rangePart, "-")
				if len(segs) != 2 {
					return fmt.Errorf("第 %d 段范围格式无效: %s", i+1, part)
				}
				start, err1 := strconv.Atoi(segs[0])
				end, err2 := strconv.Atoi(segs[1])
				if err1 != nil || err2 != nil || start < minV || end > maxV || start > end {
					return fmt.Errorf("第 %d 段范围越界(%d-%d): %s", i+1, minV, maxV, part)
				}
				continue
			}
			v, err := strconv.Atoi(rangePart)
			if err != nil || v < minV || v > maxV {
				return fmt.Errorf("第 %d 段数值越界(%d-%d): %s", i+1, minV, maxV, part)
			}
		}
	}
	return nil
}
