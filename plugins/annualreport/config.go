package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// UserAccountMapping 定义单个 MoviePilot 本地用户名到 Emby / Plex 账号的可选显式映射。
type UserAccountMapping struct {
	EmbyUser    string `json:"emby_user,omitempty"`
	PlexAccount string `json:"plex_account,omitempty"`
}

// Config 定义 AnnualReport 插件持久化配置。
type Config struct {
	Enabled           bool                          `json:"enabled"`
	AllowMemberAccess bool                          `json:"allow_member_access"`
	DefaultPeriod     string                        `json:"default_period"` // auto | year:2026 | rolling:365d | all_time
	DefaultTheme      string                        `json:"default_theme"`  // auto | lumiere | cupertino | criterion
	DefaultSource     string                        `json:"default_source"` // auto | emby | moviepilot | plex
	CacheMinutes      int                           `json:"cache_minutes"`
	EnableCronDigest  bool                          `json:"enable_cron_digest"`
	CronExpr          string                        `json:"cron_expr"`
	NotifyChannel     string                        `json:"notify_channel,omitempty"`
	NotifyTitlePrefix string                        `json:"notify_title_prefix"`
	CuratorSignature  string                        `json:"curator_signature,omitempty"` // 海报落款署名（空则自动使用当前用户名）
	UserMappings      map[string]UserAccountMapping `json:"user_mappings,omitempty"`
	ExcludedUsers     []string                      `json:"excluded_users,omitempty"`
}

func defaultConfig() Config {
	return Config{
		Enabled:           true,
		AllowMemberAccess: true,
		DefaultPeriod:     fmt.Sprintf("year:%d", time.Now().Year()),
		DefaultTheme:      "auto",
		DefaultSource:     "auto",
		CacheMinutes:      30,
		EnableCronDigest:  false,
		CronExpr:          "0 21 31 12 *",
		NotifyTitlePrefix: "光影年鉴 · 年度报告",
		UserMappings:      map[string]UserAccountMapping{},
	}
}

func parseConfigFromMap(raw map[string]any) Config {
	cfg := defaultConfig()
	if len(raw) == 0 {
		return cfg
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(b, &cfg)
	cfg.normalize()
	return cfg
}

func (c *Config) normalize() {
	if c.CacheMinutes < 0 {
		c.CacheMinutes = 0
	}
	if c.CacheMinutes > 1440 {
		c.CacheMinutes = 1440
	}
	switch strings.ToLower(strings.TrimSpace(c.DefaultTheme)) {
	case "lumiere", "cupertino", "criterion", "auto":
		c.DefaultTheme = strings.ToLower(strings.TrimSpace(c.DefaultTheme))
	default:
		c.DefaultTheme = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(c.DefaultSource)) {
	case "moviepilot", "emby", "plex", "auto":
		c.DefaultSource = strings.ToLower(strings.TrimSpace(c.DefaultSource))
	default:
		c.DefaultSource = "auto"
	}
	c.DefaultPeriod = strings.TrimSpace(c.DefaultPeriod)
	if c.DefaultPeriod == "" {
		c.DefaultPeriod = fmt.Sprintf("year:%d", time.Now().Year())
	}
	c.CronExpr = strings.TrimSpace(c.CronExpr)
	if c.CronExpr == "" {
		c.CronExpr = "0 21 31 12 *"
	}
	c.NotifyTitlePrefix = strings.TrimSpace(c.NotifyTitlePrefix)
	if c.NotifyTitlePrefix == "" {
		c.NotifyTitlePrefix = "光影年鉴 · 年度报告"
	}
	if c.UserMappings == nil {
		c.UserMappings = map[string]UserAccountMapping{}
	}
}

func (c Config) toMap() map[string]any {
	var out map[string]any
	b, _ := json.Marshal(c)
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func (c Config) resolveMappedAccounts(mpUsername string) (embyUser, plexAcc string) {
	u := strings.TrimSpace(mpUsername)
	if u == "" {
		return "", ""
	}
	for k, v := range c.UserMappings {
		if strings.EqualFold(strings.TrimSpace(k), u) {
			eu := strings.TrimSpace(v.EmbyUser)
			pa := strings.TrimSpace(v.PlexAccount)
			if eu == "" {
				eu = u
			}
			if pa == "" {
				pa = u
			}
			return eu, pa
		}
	}
	return u, u
}
