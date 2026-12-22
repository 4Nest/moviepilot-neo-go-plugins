package main

import "github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"

// SourceID 标识三大专属年度报告数据源分册。
type SourceID string

const (
	SourceMoviePilot SourceID = "moviepilot"
	SourceEmby       SourceID = "emby"
	SourcePlex       SourceID = "plex"
)

// MetricCell 表示展厅与分享长海报中的结构化核心指标砖。
type MetricCell struct {
	Value   string `json:"value"`
	Unit    string `json:"unit,omitempty"`
	Label   string `json:"label"`
	SubNote string `json:"sub_note,omitempty"`
	Privacy bool   `json:"privacy,omitempty"`
}

// SpotlightSlide 驱动「展厅 I · 流光巨幕」中的单部焦点作品叙事幻灯片。
type SpotlightSlide struct {
	RankBadge     string       `json:"rank_badge"`
	Title         string       `json:"title"`
	OriginalLine  string       `json:"original_line"`
	Specs         []string     `json:"specs"`
	Story         string       `json:"story"`
	PosterURL     string       `json:"poster_url"`
	BackdropURL   string       `json:"backdrop_url"`
	InlineMetrics []MetricCell `json:"inline_metrics"`
}

// JournalCard 驱动「展厅 II · 珠光画廊」中的宽幅剧照高光记忆卡。
type JournalCard struct {
	Tag         string `json:"tag"`
	Title       string `json:"title"`
	Description string `json:"description"`
	BackdropURL string `json:"backdrop_url,omitempty"`
	PosterURL   string `json:"poster_url,omitempty"`
}

// SeasonStamp 驱动「展厅 III · 典藏画册」中的 Q1-Q4 四季胶片印记带。
type SeasonStamp struct {
	SeasonCode string `json:"season_code"` // SPRING / SUMMER / AUTUMN / WINTER
	SeasonName string `json:"season_name"` // 春季 / 夏季 / 秋季 / 冬季
	Title      string `json:"title"`
	Meta       string `json:"meta"`
	PosterURL  string `json:"poster_url,omitempty"`
}

// PersonaVerdict 描述针对单个数据源推导出的专属年度人格与判词。
type PersonaVerdict struct {
	Code    string   `json:"code"`
	Title   string   `json:"title"`
	Badges  []string `json:"badges"`
	Summary string   `json:"summary"`
}

// SharePosterPayload 驱动 1080×1800 视网膜级双皮肤脱敏 PNG 分享海报与 Telegram 图文战报。
type SharePosterPayload struct {
	IssueHeader  string       `json:"issue_header"`  // 如 EMBY CINEMA · 2026 / NEO AUTOMATION · 2026 / PLEX ARCHIVE · 2026
	SealStamp    string       `json:"seal_stamp"`    // 如 银幕藏票 / 星际馆长 / 典藏母带
	PersonaTitle string       `json:"persona_title"` // 如 午夜银幕守夜人
	PersonaQuote string       `json:"persona_quote"` // 锚定真实数据的凝练判词
	HeroBadge    string       `json:"hero_badge"`    // Top 1 左下角徽章，如 NO.1 · 20.9 HRS
	Posters      []string     `json:"posters"`       // Top 1..5 同源签名海报 URL
	PosterTitles []string     `json:"poster_titles"` // Top 1..5 作品名（无海报时做优雅文字封套兜底）
	Stats        []MetricCell `json:"stats"`         // 2x2 脱敏核心战绩
	Colophon     string       `json:"colophon"`      // 底部票根署名，如 CURATED BY NEST · MP-NEO
}

// SourceEditionReport 是三大数据源（MoviePilot / Emby / Plex）各自独立量身适配的完整报告分册。
type SourceEditionReport struct {
	Source         SourceID                          `json:"source"`
	Available      bool                              `json:"available"`
	HasActivity    bool                              `json:"has_activity"`
	ModeNote       string                            `json:"mode_note,omitempty"`
	BrandPill      string                            `json:"brand_pill"`
	BrandSubtitle  string                            `json:"brand_subtitle"`
	ServerName     string                            `json:"server_name,omitempty"`
	TargetAccount  string                            `json:"target_account,omitempty"`
	HeroNumber     string                            `json:"hero_number"`
	HeroUnit       string                            `json:"hero_unit"`
	HeroProse      string                            `json:"hero_prose"`
	Persona        PersonaVerdict                    `json:"persona"`
	StripMetrics   []MetricCell                      `json:"strip_metrics"`   // 4 项主概览指标
	Spotlights     []SpotlightSlide                  `json:"spotlights"`      // Top 5 流光巨幕焦点
	Gallery        []pluginsdk.AnnualMediaPosterItem `json:"gallery"`         // Top 8~12 全景海报画廊
	Journals       []JournalCard                     `json:"journals"`        // Apple Journal 宽幅高光记忆卡
	SeasonStamps   []SeasonStamp                     `json:"season_stamps"`   // Q1-Q4 四季代表作胶片带
	Tickets        []pluginsdk.AnnualTicketMilestone `json:"tickets"`         // 首尾/深夜纪念票根
	SharePoster    SharePosterPayload                `json:"share_poster"`    // 双皮肤 1080×1800 分享海报载荷
	MonthlySeries  []pluginsdk.AnnualMonthlyPoint    `json:"monthly_series"`  // 12 个月趋势
	Circadian      *pluginsdk.AnnualCircadianProfile `json:"circadian,omitempty"`
	Taste          *pluginsdk.AnnualTasteProfile     `json:"taste,omitempty"`
	MPDetail       *pluginsdk.MPAnnualStatsResponse  `json:"mp_detail,omitempty"`
	EmbyDetail     *pluginsdk.EmbyAnnualStatsResponse `json:"emby_detail,omitempty"`
	PlexDetail     *pluginsdk.PlexAnnualStatsResponse `json:"plex_detail,omitempty"`
}

// PeriodOption 描述可选的时间窗口。
type PeriodOption struct {
	Key       string `json:"key"`        // year:2026 | rolling:365d | all_time
	Label     string `json:"label"`      // 2026 年度 | 近 365 天 | 全量生涯
	StartDate string `json:"start_date"` // YYYY-MM-DD
	EndDate   string `json:"end_date"`   // YYYY-MM-DD
}

// ViewerContext 向前端返回当前登录者身份、可选成员视角与可用媒体服务器列表。
type ViewerContext struct {
	Actor             string                                `json:"actor"`
	IsSuperuser       bool                                  `json:"is_superuser"`
	Scope             string                                `json:"scope"` // global | member
	SelectedMPUser    string                                `json:"selected_mp_user,omitempty"`
	SelectedEmbyUser  string                                `json:"selected_emby_user,omitempty"`
	SelectedPlexAcc   string                                `json:"selected_plex_account,omitempty"`
	DefaultTheme      string                                `json:"default_theme"`
	RecommendedSource SourceID                              `json:"recommended_source"`
	Servers           []pluginsdk.AnnualMediaServerOverview `json:"servers,omitempty"`
	MPUsers           []string                              `json:"mp_users,omitempty"`
}

// AnnualReportBundle 是 GET /report 返回给前端的一次性完整三源年鉴载荷。
type AnnualReportBundle struct {
	GeneratedAt     string                            `json:"generated_at"`
	Cached          bool                              `json:"cached"`
	HostSupported   bool                              `json:"host_supported"`
	UpgradeHint     string                            `json:"upgrade_hint,omitempty"`
	Period          PeriodOption                      `json:"period"`
	AvailablePeriod []PeriodOption                    `json:"available_periods"`
	Viewer          ViewerContext                     `json:"viewer"`
	Editions        map[SourceID]*SourceEditionReport `json:"editions"`
}
