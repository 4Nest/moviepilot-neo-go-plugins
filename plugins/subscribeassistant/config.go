package main

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
)

const defaultTrackerResponse = "torrent not registered with this tracker\ntorrent banned"
const defaultDeleteExcludeTags = "H&R"
const defaultRecognitionConfig = `####### 配置说明 BEGIN #######
# 1. 本配置只控制识别增强的策略覆盖和关键词，不控制通知、二次识别触发或缓存大小。
# 2. 未配置或保持注释的项目均继承 recognition_guard_mode 当前模板。
# 3. actions 的值可选：inherit / observe / soft_block / block：
#    - inherit：继承当前 recognition_guard_mode 模板，不单独覆盖。
#    - observe：只记录审计和可选通知，不移除候选，下载选择不受影响。
#    - soft_block：先从候选池移除；如果整轮候选被清空，且 empty_pool 策略允许，该候选可降级为 observe 恢复。
#    - block：从候选池移除，集合级保护也不得恢复；用于用户明确不想下载的风险。
# 4. allow 只能抵消非 hard veto 风险；不能覆盖显式 ID 错配、明确类型/形态互串、目标范围完全不覆盖等 hard veto。
# 5. block 是普通黑名单风险，动作由 mode 或 actions.user_block 决定；hard_block 才是一律强拦截。
# 6. 正则使用 Python re 语法；非法正则会跳过对应条目并记录配置告警，不影响其他规则。
# 7. keywords 下的内置证据词分组如果取消注释配置，表示替换该分组；未配置的分组继续使用内置默认。
####### 配置说明 END #######

actions:
  # 候选缺少年份。多站点用户可改为 block，少站点用户建议 inherit 或 observe。
  # missing_year: block

  # 候选全集范围明显大于目标窗口，例如目标缺 E08-E19，候选是全 60 集。
  # target_range_oversized: block

  # 命中 keywords.block 时的动作。
  # user_block: soft_block

  # 二次识别结果与订阅目标不一致。
  # secondary_identity_conflict: block

empty_pool:
  # 整轮候选被识别增强清空时的恢复策略：recover_soft_block / never_recover。
  # policy: recover_soft_block

  # 即使动作是 soft_block，也不允许因整轮候选清空而恢复的原因码。
  # non_recoverable_codes:
  #   - target_range_oversized
  #   - missing_year

keywords:
  # 白名单：只抵消非 hard veto 风险。
  # allow:
  #   - 官方合集

  # 普通黑名单：动作由 mode 或 actions.user_block 决定。
  # block:
  #   - 低可信风险词

  # 强黑名单：所有启用模式下 hard veto；audit 只记录 would block。
  # hard_block:
  #   - 强制错误词

  # 以下是内置证据词分组；如需覆盖某一组，取消注释并完整写出该组。
  # live_action:
  #   - 真人版
  #   - 电视剧版
  #   - 实拍版
  #   - 真人剧
  # animation:
  #   - 动画
  #   - 动漫
  #   - 国漫
  #   - 番剧
  # movie:
  #   - 电影版
  #   - 剧场版
  #   - 劇場版
  #   - '\bMovie\b'
  # tv:
  #   - '\bS\d{1,3}(?:E\d{1,4})?\b'
  #   - '第\s*\d+\s*[集季]'
  #   - '全\s*\d+\s*集'
`

// Config 对应 v3 插件 0.8.2 的全部持久化配置键与默认值。
type Config struct {
	Enabled            bool     `json:"enabled"`
	Notify             bool     `json:"notify"`
	OnlyOnce           bool     `json:"onlyonce"`
	ResetTask          bool     `json:"reset_task"`
	AutoCheckMinutes   int      `json:"auto_check_interval_minutes"`
	DownloadCheckMins  int      `json:"download_check_interval_minutes"`
	MetaCheckHours     int      `json:"meta_check_interval_hours"`
	BestVersionCron    string   `json:"best_version_cron"`
	DownloadMonitor    bool     `json:"download_monitor_enabled"`
	ManualDeleteListen bool     `json:"manual_delete_listen"`
	TrackerListen      bool     `json:"tracker_response_listen"`
	AutoSearchOnDelete bool     `json:"auto_search_when_delete"`
	SkipDeletion       bool     `json:"skip_deletion"`
	DownloadTimeoutMin int      `json:"download_timeout_minutes"`
	ProgressThreshold  int      `json:"download_progress_threshold"`
	QueueGraceMulti    int      `json:"download_queue_grace_multiplier"`
	DownloadRetryLimit int      `json:"download_retry_limit"`
	DeleteExcludeTags  string   `json:"delete_exclude_tags"`
	TrackerResponse    string   `json:"default_tracker_response"`
	DeleteRetentionHrs int      `json:"delete_record_retention_hours"`
	CleanupHistoryType string   `json:"subscription_cleanup_history_type"`
	CleanupScenes      []string `json:"subscription_cleanup_history_scenes"`

	RecognitionMode         string `json:"recognition_guard_mode"`
	RecognitionNotify       string `json:"recognition_guard_notify"`
	RecognitionNotifySec    int    `json:"recognition_guard_notify_interval"`
	RecognitionRecheck      string `json:"recognition_guard_tmdb_recheck_mode"`
	RecognitionCacheMax     int    `json:"recognition_guard_cache_maxsize"`
	RecognitionCustomConfig string `json:"recognition_guard_custom_config"`

	PendingEnhanced   bool `json:"pending_enhanced_enabled"`
	PendingDownload   bool `json:"pending_download_enabled"`
	AutoTVPendingDays int  `json:"auto_tv_pending_days"`
	AutoTVPendingEps  int  `json:"auto_tv_pending_episodes"`
	PendingVolatility bool `json:"pending_use_volatility"`

	PauseEnhanced     bool     `json:"pause_enhanced_enabled"`
	AutoPauseUsers    string   `json:"auto_pause_users"`
	AiringPauseDays   int      `json:"airing_pause_days"`
	AiringPauseDelay  int      `json:"airing_pause_delay_days"`
	MovieAirPauseDays int      `json:"movie_air_pause_days"`
	TVAirPauseDays    int      `json:"tv_air_pause_days"`
	MovieNoDownload   int      `json:"movie_no_download_days"`
	TVNoDownload      int      `json:"tv_no_download_days"`
	NoDownloadActions []string `json:"no_download_actions"`

	SiteTotalProbe      bool     `json:"site_total_probe_enabled"`
	PausedProbeReasons  []string `json:"paused_probe_reasons"`
	PausedProbeMinDays  int      `json:"paused_probe_min_pause_days"`
	PausedProbeInterval int      `json:"paused_probe_interval_hours"`

	BestVersionType            string `json:"best_version_type"`
	BestVersionMovieDays       int    `json:"best_version_movie_remaining_days"`
	BestVersionTVRemainingDays int    `json:"best_version_tv_remaining_days"`
	BestVersionEpisodeDays     int    `json:"best_version_episode_remaining_days"`
	BestVersionMovieSavePath   string `json:"best_version_movie_save_path"`
	BestVersionTVSavePath      string `json:"best_version_tv_save_path"`
	BestVersionEpisodeToFull   bool   `json:"best_version_episode_to_full"`
	BestVersionBackfill        bool   `json:"best_version_backfill_enabled"`
	BackfillNow                bool   `json:"backfill_best_version_now"`

	CompletionGuardMode   string  `json:"completion_guard_mode"`
	SiteCompletionEnabled bool    `json:"site_completion_evidence_enabled"`
	VolatilityEnabled     bool    `json:"volatility_enabled"`
	VolatilityWindowDays  int     `json:"volatility_window_days"`
	CadenceEnabled        bool    `json:"cadence_enabled"`
	CadenceMultiplier     float64 `json:"cadence_multiplier"`
	CadenceMinWindow      int     `json:"cadence_min_window_days"`
	CadenceMinEpisodes    int     `json:"cadence_min_episodes"`
	SeasonCooldownDays    int     `json:"season_cooldown_days"`
	VerifyEnabled         bool    `json:"verify_enabled"`
	VerifyIntervalHours   int     `json:"verify_interval_hours"`
	VerifyRetentionDays   int     `json:"verify_retention_days"`
	TimeoutReleaseDays    int     `json:"timeout_release_days"`
	TimeoutCadenceAccel   bool    `json:"timeout_cadence_acceleration"`
}

func DefaultConfig() Config {
	return Config{
		Enabled: false, Notify: true,
		AutoCheckMinutes: 30, DownloadCheckMins: 10, MetaCheckHours: 3,
		BestVersionCron: "0 15 * * *",
		DownloadMonitor: true, ManualDeleteListen: true, TrackerListen: true,
		AutoSearchOnDelete: true, SkipDeletion: true,
		DownloadTimeoutMin: 120, ProgressThreshold: 10, QueueGraceMulti: 2, DownloadRetryLimit: 3,
		DeleteExcludeTags: defaultDeleteExcludeTags, TrackerResponse: defaultTrackerResponse,
		DeleteRetentionHrs: 24, CleanupHistoryType: "no", CleanupScenes: []string{},
		RecognitionMode: "off", RecognitionNotify: "off", RecognitionNotifySec: 3600,
		RecognitionRecheck: "balanced_strict", RecognitionCacheMax: 100000,
		RecognitionCustomConfig: defaultRecognitionConfig,
		PendingEnhanced:         true, PendingDownload: true, AutoTVPendingDays: 0,
		AutoTVPendingEps: 1, PendingVolatility: false,
		PauseEnhanced: false, AutoPauseUsers: "", AiringPauseDays: 30, AiringPauseDelay: 0,
		MovieAirPauseDays: 7, TVAirPauseDays: 14, MovieNoDownload: 365, TVNoDownload: 180,
		NoDownloadActions: []string{},
		SiteTotalProbe:    false, PausedProbeReasons: []string{"no_download"},
		PausedProbeMinDays: 14, PausedProbeInterval: 72,
		BestVersionType: "no", BestVersionMovieDays: 0, BestVersionTVRemainingDays: 0,
		BestVersionEpisodeDays: 0, BestVersionMovieSavePath: "", BestVersionTVSavePath: "",
		BestVersionEpisodeToFull: false, BestVersionBackfill: false, BackfillNow: false,
		CompletionGuardMode: "balanced", SiteCompletionEnabled: true, VolatilityEnabled: true,
		VolatilityWindowDays: 3, CadenceEnabled: true, CadenceMultiplier: 2.5,
		CadenceMinWindow: 7, CadenceMinEpisodes: 3, SeasonCooldownDays: 14,
		VerifyEnabled: false, VerifyIntervalHours: 12, VerifyRetentionDays: 180,
		TimeoutReleaseDays: 7, TimeoutCadenceAccel: true,
	}
}

func configFromMap(raw map[string]any) Config {
	cfg := DefaultConfig()
	applyMapToStruct(reflect.ValueOf(&cfg).Elem(), raw)
	return cfg
}

func configToMap(cfg Config) map[string]any {
	b, _ := json.Marshal(cfg)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

func applyMapToStruct(v reflect.Value, raw map[string]any) {
	if v.Kind() != reflect.Struct {
		return
	}
	t := v.Type()
	for i := 0; i < v.NumField(); i++ {
		field := t.Field(i)
		tag := strings.Split(field.Tag.Get("json"), ",")[0]
		if tag == "" || tag == "-" {
			continue
		}
		val, ok := raw[tag]
		if !ok || val == nil {
			continue
		}
		dst := v.Field(i)
		switch dst.Kind() {
		case reflect.Bool:
			dst.SetBool(coerceBool(val, dst.Bool()))
		case reflect.Int, reflect.Int32, reflect.Int64:
			dst.SetInt(coerceInt64(val, dst.Int()))
		case reflect.Float32, reflect.Float64:
			dst.SetFloat(coerceFloat64(val, dst.Float()))
		case reflect.String:
			dst.SetString(coerceString(val, dst.String()))
		case reflect.Slice:
			if dst.Type().Elem().Kind() == reflect.String {
				dst.Set(reflect.ValueOf(coerceStringSlice(val, nil)))
			}
		}
	}
}

func coerceBool(v any, def bool) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		switch s {
		case "true", "on", "yes", "1", "guard":
			return true
		case "false", "off", "no", "0", "":
			return false
		}
		return def
	case float64:
		return x != 0
	case int:
		return x != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return def
}

func coerceInt64(v any, def int64) int64 {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return def
		}
		return int64(x)
	case int:
		return int64(x)
	case int64:
		return x
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return def
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f)
		}
	}
	return def
}

func coerceFloat64(v any, def float64) float64 {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return def
		}
		return x
	case int:
		return float64(x)
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return def
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	}
	return def
}

func coerceString(v any, def string) string {
	if v == nil {
		return def
	}
	switch x := v.(type) {
	case string:
		return x
	default:
		return fmt.Sprint(v)
	}
}

func coerceStringSlice(v any, def []string) []string {
	switch x := v.(type) {
	case []string:
		out := make([]string, 0, len(x))
		for _, s := range x {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			s := strings.TrimSpace(fmt.Sprint(item))
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if strings.TrimSpace(x) == "" {
			return []string{}
		}
		parts := strings.Split(x, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	if def == nil {
		return []string{}
	}
	return append([]string(nil), def...)
}

func (c Config) autoPauseUserSet() map[string]bool {
	out := map[string]bool{}
	for _, u := range coerceStringSlice(c.AutoPauseUsers, nil) {
		out[strings.TrimSpace(u)] = true
	}
	return out
}

func (c Config) trackerKeywords() []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(c.TrackerResponse, "\r\n", "\n"), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (c Config) excludeTags() []string {
	return coerceStringSlice(c.DeleteExcludeTags, nil)
}

func (c Config) cleanupEnabled() bool {
	return strings.TrimSpace(c.CleanupHistoryType) != "" && c.CleanupHistoryType != "no" && len(c.CleanupScenes) > 0
}

func (c Config) cleanupTypeMatch(isMovie bool) bool {
	switch c.CleanupHistoryType {
	case "all":
		return true
	case "movie":
		return isMovie
	case "tv":
		return !isMovie
	}
	return false
}

func (c Config) bestVersionTypeMatch(isMovie bool) bool {
	switch c.BestVersionType {
	case "all":
		return true
	case "movie":
		return isMovie
	case "tv", "tv_episode":
		return !isMovie
	}
	return false
}
