package main

import (
	"context"
	"fmt"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func opt(label, value string) pluginsdk.UIOption {
	return pluginsdk.UIOption{Label: label, Value: value}
}

func boolField(key, label string, def bool, help string) pluginsdk.UIFormField {
	return pluginsdk.UIFormField{Key: key, Label: label, Type: "boolean", Default: def, Help: help}
}

func intField(key, label string, def int, help string) pluginsdk.UIFormField {
	min := float64(0)
	return pluginsdk.UIFormField{Key: key, Label: label, Type: "number", Default: def, Min: &min, Help: help}
}

func floatField(key, label string, def float64, help string) pluginsdk.UIFormField {
	min := float64(0)
	return pluginsdk.UIFormField{Key: key, Label: label, Type: "number", Default: def, Min: &min, Help: help}
}

func textField(key, label, def, help string) pluginsdk.UIFormField {
	return pluginsdk.UIFormField{Key: key, Label: label, Type: "text", Default: def, Help: help}
}

func selectField(key, label, def string, options []pluginsdk.UIOption, help string) pluginsdk.UIFormField {
	return pluginsdk.UIFormField{Key: key, Label: label, Type: "select", Default: def, Options: options, Help: help}
}

func multiField(key, label string, def []string, options []pluginsdk.UIOption, help string) pluginsdk.UIFormField {
	return pluginsdk.UIFormField{Key: key, Label: label, Type: "multiselect", Default: def, Options: options, Help: help}
}

func (p *Plugin) UISchema(_ context.Context) (*pluginsdk.UISchema, error) {
	cfg := p.config()
	snapshot := p.summaryPayload()

	baseFields := []pluginsdk.UIFormField{
		boolField("enabled", "启用插件", cfg.Enabled, "关闭后不执行任何自动任务，也不处理事件与 Hook"),
		boolField("notify", "发送通知", cfg.Notify, "关键事件是否推送通知"),
		boolField("onlyonce", "立即运行一次", cfg.OnlyOnce, "保存后约 3 秒执行一次全量巡检，执行后自动复位"),
		boolField("reset_task", "重置数据", cfg.ResetTask, "恢复插件持有的订阅状态并清空任务数据，执行后自动复位"),
		intField("auto_check_interval_minutes", "通用巡检周期（分钟）", cfg.AutoCheckMinutes, "待定释放、无下载处理、站点证据采样等周期"),
		intField("download_check_interval_minutes", "下载检查周期（分钟）", cfg.DownloadCheckMins, "下载任务检查周期"),
		intField("meta_check_interval_hours", "元数据检查周期（小时）", cfg.MetaCheckHours, "订阅元数据巡检周期"),
		{Key: "best_version_cron", Label: "洗版检查周期", Type: "cron", Default: cfg.BestVersionCron, Help: "Cron 表达式，默认每日 15:00"},
	}

	downloadFields := []pluginsdk.UIFormField{
		boolField("download_monitor_enabled", "下载超时自动删除", cfg.DownloadMonitor, "按超时、Tracker 关键字、手动删种处理下载任务"),
		boolField("manual_delete_listen", "监听手动删除种子", cfg.ManualDeleteListen, "连续确认种子不存在后才按手动删除处理"),
		boolField("tracker_response_listen", "监听 Tracker 响应关键字", cfg.TrackerListen, "Tracker 返回内容包含关键字时删种"),
		boolField("auto_search_when_delete", "删除后触发搜索补全", cfg.AutoSearchOnDelete, "删种后触发订阅补搜"),
		boolField("skip_deletion", "跳过近期删除资源", cfg.SkipDeletion, "候选选择与提交时跳过近期删除指纹"),
		intField("download_timeout_minutes", "下载超时时间（分钟）", cfg.DownloadTimeoutMin, "进度观察窗口长度，不是总下载时长上限"),
		intField("download_progress_threshold", "下载超时进度阈值（%）", cfg.ProgressThreshold, "窗口内进度低于阈值视为停滞"),
		intField("download_queue_grace_multiplier", "下载排队宽限倍数", cfg.QueueGraceMulti, "排队状态额外宽限的超时窗口倍数"),
		intField("download_retry_limit", "下载连续超时重试次数", cfg.DownloadRetryLimit, "达到上限后保留当前种子等待人工复核"),
		textField("delete_exclude_tags", "排除标签", cfg.DeleteExcludeTags, "多个标签用逗号分隔，默认跳过 H&R"),
		{Key: "default_tracker_response", Label: "Tracker 响应关键字", Type: "textarea", Default: cfg.TrackerResponse, Help: "每行一个关键字，支持正则表达式"},
		intField("delete_record_retention_hours", "删除记录保留（小时）", cfg.DeleteRetentionHrs, "近期删除资源指纹保留时长"),
		selectField("subscription_cleanup_history_type", "清理整理记录范围", cfg.CleanupHistoryType, []pluginsdk.UIOption{opt("关闭", "no"), opt("全部", "all"), opt("电影", "movie"), opt("剧集", "tv")}, "破坏性操作；默认关闭"),
		multiField("subscription_cleanup_history_scenes", "清理整理记录场景", cfg.CleanupScenes, []pluginsdk.UIOption{opt("普通订阅", "normal"), opt("洗版订阅", "best_version"), opt("分集洗版", "best_version_episode")}, "选择下载前触发订阅清理的场景"),
	}

	pendingPauseFields := []pluginsdk.UIFormField{
		boolField("pending_enhanced_enabled", "自动待定剧集订阅", cfg.PendingEnhanced, "剧集信息不足时进入待定（P）"),
		boolField("pending_download_enabled", "自动待定下载中订阅", cfg.PendingDownload, "存在进行中下载时保持待定"),
		intField("auto_tv_pending_days", "剧集待定天数", cfg.AutoTVPendingDays, "当前日期早于开播日期 + N 天时保持待定，0 表示不处理"),
		intField("auto_tv_pending_episodes", "剧集待定集数", cfg.AutoTVPendingEps, "集数不超过阈值时待定，0 表示不处理"),
		boolField("pending_use_volatility", "待定参考变更速率", cfg.PendingVolatility, "目标总集数近期变化且接近完结时提前待定"),
		boolField("pause_enhanced_enabled", "自动暂停订阅", cfg.PauseEnhanced, "用户名、上映前、播出间隔、外部暂停接管与下载命中恢复"),
		textField("auto_pause_users", "自动暂停新增订阅的用户", cfg.AutoPauseUsers, "多个用户用英文逗号分隔"),
		intField("airing_pause_days", "即将播出暂停天数", cfg.AiringPauseDays, "下一集距离当前日期超过该天数时暂停，0 表示不处理"),
		intField("airing_pause_delay_days", "播出间隔暂停延迟天数", cfg.AiringPauseDelay, "最近一次下载后 N 天内暂不因播出间隔暂停"),
		intField("movie_air_pause_days", "电影上映暂停天数", cfg.MovieAirPauseDays, "上映前 N 天外暂停电影，0 表示不处理"),
		intField("tv_air_pause_days", "剧集上映暂停天数", cfg.TVAirPauseDays, "开播前 N 天外暂停剧集，0 表示不处理"),
		intField("movie_no_download_days", "电影无下载处理天数", cfg.MovieNoDownload, "上映后超期无下载时处理，0 表示不处理"),
		intField("tv_no_download_days", "剧集无下载处理天数", cfg.TVNoDownload, "开播后超期无下载时处理，0 表示不处理"),
		multiField("no_download_actions", "无下载处理策略", cfg.NoDownloadActions, []pluginsdk.UIOption{opt("暂停电影订阅", "pause_movie"), opt("暂停剧集订阅", "pause_tv"), opt("完成电影订阅", "complete_movie"), opt("完成剧集订阅", "complete_tv"), opt("删除电影订阅", "delete_movie"), opt("删除剧集订阅", "delete_tv")}, "按配置顺序取该媒体类型的第一个动作"),
	}

	completionBestFields := []pluginsdk.UIFormField{
		boolField("site_total_probe_enabled", "站点集数探测", cfg.SiteTotalProbe, "用站点缓存资源辅助发现目标集数不足"),
		multiField("paused_probe_reasons", "暂停订阅补搜场景", cfg.PausedProbeReasons, []pluginsdk.UIOption{opt("无下载", "no_download"), opt("上映/开播", "pre_air"), opt("播出间隔", "airing_gap"), opt("用户名", "auto_user"), opt("外部暂停", "external"), opt("全部", "all")}, "选择允许低频补搜的暂停原因"),
		intField("paused_probe_min_pause_days", "暂停满 N 天后补搜", cfg.PausedProbeMinDays, "0 表示不处理"),
		intField("paused_probe_interval_hours", "补搜间隔（小时）", cfg.PausedProbeInterval, "同一订阅两次补搜的最小间隔"),
		selectField("best_version_type", "洗版类型", cfg.BestVersionType, []pluginsdk.UIOption{opt("关闭", "no"), opt("全部", "all"), opt("电影", "movie"), opt("剧集", "tv"), opt("剧集（分集下载）", "tv_episode")}, "关闭时不自动创建和巡检洗版订阅"),
		intField("best_version_movie_remaining_days", "电影洗版时限（天）", cfg.BestVersionMovieDays, "0 表示不限"),
		intField("best_version_tv_remaining_days", "全集洗版时限（天）", cfg.BestVersionTVRemainingDays, "0 表示不限"),
		intField("best_version_episode_remaining_days", "分集洗版时限（天）", cfg.BestVersionEpisodeDays, "0 表示不限"),
		textField("best_version_movie_save_path", "电影洗版保存路径", cfg.BestVersionMovieSavePath, "留空沿用原订阅设置"),
		textField("best_version_tv_save_path", "全集洗版保存路径", cfg.BestVersionTVSavePath, "留空沿用原订阅设置"),
		boolField("best_version_episode_to_full", "分集转全集", cfg.BestVersionEpisodeToFull, "分集目标满足且无进行中下载时切换为全集洗版"),
		boolField("best_version_backfill_enabled", "回填已存在集", cfg.BestVersionBackfill, "新增或转分集洗版时回填库内已有集"),
		boolField("backfill_best_version_now", "立即扫描存量并回填", cfg.BackfillNow, "一次性动作，执行后自动复位"),
	}

	guardVerifyFields := []pluginsdk.UIFormField{
		selectField("completion_guard_mode", "完结守卫模式", cfg.CompletionGuardMode, []pluginsdk.UIOption{opt("关闭", "off"), opt("严格", "strict"), opt("平衡", "balanced"), opt("宽松", "loose")}, "选择完成前复核强度"),
		boolField("site_completion_evidence_enabled", "站点完结信号", cfg.SiteCompletionEnabled, "使用站点资源标题佐证完结信号"),
		boolField("volatility_enabled", "变更速率信号", cfg.VolatilityEnabled, "总集数近期变化时视为不稳定"),
		intField("volatility_window_days", "变更速率窗口（天）", cfg.VolatilityWindowDays, "统计总集数变化的天数"),
		boolField("cadence_enabled", "播出节奏信号", cfg.CadenceEnabled, "按已播间隔判断等待期"),
		floatField("cadence_multiplier", "节奏窗口系数", cfg.CadenceMultiplier, "放大预计等待时间"),
		intField("cadence_min_window_days", "节奏窗口下限（天）", cfg.CadenceMinWindow, "防止短间隔剧集过早释放"),
		intField("cadence_min_episodes", "节奏参与最少集数", cfg.CadenceMinEpisodes, "少于阈值不推算节奏"),
		intField("season_cooldown_days", "季冷却期（天）", cfg.SeasonCooldownDays, "最后一集播出后的观察期"),
		boolField("verify_enabled", "自动纠错", cfg.VerifyEnabled, "完成后复查 TMDB 增集并重建订阅"),
		intField("verify_interval_hours", "自动纠错间隔（小时）", cfg.VerifyIntervalHours, "完成后复查周期"),
		intField("verify_retention_days", "快照保留（天）", cfg.VerifyRetentionDays, "完成快照保留时间"),
		intField("timeout_release_days", "完成前观察天数", cfg.TimeoutReleaseDays, "完成前观察最长保留天数"),
		boolField("timeout_cadence_acceleration", "按节奏加速释放", cfg.TimeoutCadenceAccel, "播出节奏到期时观察阈值减半"),
	}

	recognitionFields := []pluginsdk.UIFormField{
		selectField("recognition_guard_mode", "识别增强模式", cfg.RecognitionMode, []pluginsdk.UIOption{opt("关闭", "off"), opt("审计", "audit"), opt("宽松", "loose"), opt("平衡", "balanced"), opt("严格", "strict")}, "在订阅候选入闸时复核目标身份、媒体形态和集数范围"),
		selectField("recognition_guard_notify", "识别增强通知", cfg.RecognitionNotify, []pluginsdk.UIOption{opt("关闭", "off"), opt("摘要", "summary"), opt("详情", "detail"), opt("全部", "all")}, "控制风险消息推送，不影响审计日志"),
		intField("recognition_guard_notify_interval", "识别增强通知限频（秒）", cfg.RecognitionNotifySec, "同一订阅、动作、原因的最小通知间隔"),
		selectField("recognition_guard_tmdb_recheck_mode", "识别增强二次识别", cfg.RecognitionRecheck, []pluginsdk.UIOption{opt("关闭", "off"), opt("全部", "all"), opt("严格", "strict"), opt("平衡严格", "balanced_strict")}, "对候选做二次识别复核"),
		intField("recognition_guard_cache_maxsize", "识别增强缓存大小", cfg.RecognitionCacheMax, "二次识别结果缓存条数"),
		{Key: "recognition_guard_custom_config", Label: "自定义识别规则", Type: "textarea", Default: cfg.RecognitionCustomConfig, Help: "YAML，支持 actions / empty_pool / keywords 覆盖"},
	}

	formSection := func(id, title, desc string, fields []pluginsdk.UIFormField) pluginsdk.UISection {
		return pluginsdk.UISection{ID: id, Title: title, Description: desc, Kind: pluginsdk.SectionKindForm, DataAction: "/config", SubmitAction: "/save", Fields: fields}
	}

	schema := &pluginsdk.UISchema{
		SchemaVersion: pluginsdk.UISchemaVersion, PluginID: pluginID, Title: pluginName,
		Subtitle: "多场景管理订阅，实现订阅全生命周期管理（v0.8.2 原生 Go 版）", RenderMode: pluginsdk.RenderModeHybrid,
		KPIs: []pluginsdk.KPICard{
			{ID: "pending", Label: "待定订阅", Value: fmt.Sprint(snapshot["pending_count"]), DataAction: "/summary", DataPath: "pending_count", Tone: "warning"},
			{ID: "paused", Label: "暂停订阅", Value: fmt.Sprint(snapshot["paused_count"]), DataAction: "/summary", DataPath: "paused_count", Tone: "info"},
			{ID: "downloads", Label: "下载待定", Value: fmt.Sprint(snapshot["download_pending_count"]), DataAction: "/summary", DataPath: "download_pending_count", Tone: "neutral"},
			{ID: "snapshots", Label: "完成快照", Value: fmt.Sprint(snapshot["snapshot_count"]), DataAction: "/summary", DataPath: "snapshot_count", Tone: "success"},
		},
		HeaderActions: []pluginsdk.UIActionButton{
			{ID: "run", Label: "立即全量巡检", Action: "/run", Method: "POST", Variant: "primary", RefreshAfter: true},
			{ID: "backfill", Label: "扫描并回填洗版", Action: "/backfill", Method: "POST", Variant: "secondary", RefreshAfter: true},
			{ID: "reset", Label: "重置插件数据", Action: "/reset", Method: "POST", Variant: "danger", ConfirmTitle: "确认重置", ConfirmMessage: "将恢复插件持有的订阅状态并清空插件任务数据，是否继续？", RefreshAfter: true},
		},
		Tabs: []pluginsdk.UITab{
			{ID: "base", Label: "基础配置", Sections: []pluginsdk.UISection{formSection("base_form", "全局开关与公共周期", "插件总开关、通知、一次性动作和调度周期。", baseFields)}},
			{ID: "download", Label: "下载与清理", Sections: []pluginsdk.UISection{formSection("download_form", "下载管理与订阅清理", "超时删种、Tracker 关键字与旧整理记录清理。", downloadFields)}},
			{ID: "lifecycle", Label: "待定与暂停", Sections: []pluginsdk.UISection{formSection("lifecycle_form", "订阅待定与暂停", "剧集待定、下载待定、自动暂停与无下载处理。", pendingPauseFields)}},
			{ID: "best", Label: "补全与洗版", Sections: []pluginsdk.UISection{formSection("best_form", "订阅补全与洗版", "暂停订阅低频补搜、站点集数探测和洗版订阅管理。", completionBestFields)}},
			{ID: "guard", Label: "守卫与纠错", Sections: []pluginsdk.UISection{formSection("guard_form", "完结守卫与自动纠错", "完成证据流水线、播出节奏与完成快照纠错。", guardVerifyFields)}},
			{ID: "recognition", Label: "识别增强", Sections: []pluginsdk.UISection{formSection("recognition_form", "候选准入识别增强", "识别模式、通知、二次识别与自定义规则。", recognitionFields)}},
		},
	}
	return schema, nil
}
