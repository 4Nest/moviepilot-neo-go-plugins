package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	globalBrushTag        = "刷流"
	maxRunHistory         = 50
	maxArchivedPerTask    = 2000
	maxUnmanagedPerTask   = 500
	maxAliasCacheEntries  = 2000
)

// isReservedTaskTag 拦截系统必需标签与宽泛全局标签，防止误纳管并误删非刷流种子。
func isReservedTaskTag(tag string) bool {
	lower := strings.ToLower(strings.TrimSpace(tag))
	switch lower {
	case "", "moviepilot", "mp", "整理", "已整理", strings.ToLower(globalBrushTag):
		return true
	default:
		return false
	}
}

// Settings 是插件全局设置，字段名与 v3 保持一致，便于前端复用。
type Settings struct {
	Enabled               bool     `json:"enabled"`
	ShowSidebarNav        bool     `json:"show_sidebar_nav"`
	GlobalDiskSize        *float64 `json:"global_disksize,omitempty"`
	GlobalMaxDlCount      *int     `json:"global_maxdlcount,omitempty"`
	GlobalMaxUpSpeed      *float64 `json:"global_maxupspeed,omitempty"`
	GlobalMaxDlSpeed      *float64 `json:"global_maxdlspeed,omitempty"`
	GlobalProxyDelete     bool     `json:"global_proxy_delete"`
	GlobalDeleteSizeRange string   `json:"global_delete_size_range,omitempty"`
}

func defaultSettings() Settings {
	return Settings{Enabled: true, ShowSidebarNav: true}
}

// TaskConfig 是单个刷流任务的完整配置。可选数值使用指针，nil 表示未设置/不限制。
type TaskConfig struct {
	ID   string `json:"id"`
	Name string `json:"name"`

	Enabled bool  `json:"enabled"`
	Notify  bool  `json:"notify"`
	SiteID  int64 `json:"site_id"`

	Downloader    string `json:"downloader"`
	BrushInterval int    `json:"brush_interval"`
	CheckInterval int    `json:"check_interval"`

	Cron            string `json:"cron,omitempty"`
	ActiveTimeRange string `json:"active_time_range,omitempty"`

	SiteRatioControl bool     `json:"site_ratio_control"`
	SiteRatioTarget  *float64 `json:"site_ratio_target,omitempty"`

	DiskSize   *float64 `json:"disksize,omitempty"`
	MaxUpSpeed *float64 `json:"maxupspeed,omitempty"`
	MaxDlSpeed *float64 `json:"maxdlspeed,omitempty"`
	MaxDlCount *int     `json:"maxdlcount,omitempty"`
	UpSpeed    *float64 `json:"up_speed,omitempty"`
	DlSpeed    *float64 `json:"dl_speed,omitempty"`

	Freeleech string `json:"freeleech"`
	HR        string `json:"hr"`

	Include string `json:"include,omitempty"`
	Exclude string `json:"exclude,omitempty"`
	Size    string `json:"size,omitempty"`
	Seeder  string `json:"seeder,omitempty"`

	TimezoneOffset float64 `json:"timezone_offset"`
	Pubtime        string  `json:"pubtime,omitempty"`

	SeedTime         *float64 `json:"seed_time,omitempty"`
	HRSeedTime       *float64 `json:"hr_seed_time,omitempty"`
	SeedRatio        *float64 `json:"seed_ratio,omitempty"`
	SeedSize         *float64 `json:"seed_size,omitempty"`
	DownloadTime     *float64 `json:"download_time,omitempty"`
	SeedAvgSpeed     *float64 `json:"seed_avgspeed,omitempty"`
	SeedInactiveTime *float64 `json:"seed_inactivetime,omitempty"`

	DeleteSizeRange string `json:"delete_size_range,omitempty"`
	ProxyDelete     bool   `json:"proxy_delete"`
	DelNoFree       bool   `json:"del_no_free"`

	AutoArchiveDays *float64 `json:"auto_archive_days,omitempty"`
	SavePath        string   `json:"save_path,omitempty"`
	QbCategory      string   `json:"qb_category,omitempty"`

	DeleteExceptTags string `json:"delete_except_tags,omitempty"`
	ExceptSubscribe  bool   `json:"except_subscribe"`

	StrictAdmission bool   `json:"strict_admission"`
	MinFreeMinutes  *int   `json:"min_free_minutes,omitempty"`
	NonHRLabel      string `json:"non_hr_label,omitempty"`
	SiteHRActive    bool   `json:"site_hr_active"`
	SiteSkipTips    bool   `json:"site_skip_tips"`
	RSSSupport      bool   `json:"rss_support"`
	Tag             string `json:"tag,omitempty"`

	CreatedAt int64 `json:"created_at,omitempty"`
	UpdatedAt int64 `json:"updated_at,omitempty"`
}

// TorrentRecord 是任务托管的一颗种子。字段尽量沿用 v3 命名，便于工作台直接展示。
type TorrentRecord struct {
	Hash     string `json:"hash,omitempty"`
	TaskID   string `json:"task_id"`
	TaskName string `json:"task_name"`
	Site     int64  `json:"site"`
	SiteName string `json:"site_name"`

	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Size        int64  `json:"size"`
	Pubdate     string `json:"pubdate,omitempty"`
	PageURL     string `json:"page_url,omitempty"`
	Freedate    string `json:"freedate,omitempty"`
	TorrentID   string `json:"torrent_id,omitempty"`

	DownloadVolumeFactor float64  `json:"downloadvolumefactor"`
	UploadVolumeFactor   float64  `json:"uploadvolumefactor"`
	HitAndRun            *bool    `json:"hit_and_run,omitempty"`
	SiteHRActive         bool     `json:"site_hr_active,omitempty"`
	Labels               []string `json:"labels,omitempty"`

	Ratio             float64 `json:"ratio"`
	Downloaded        int64   `json:"downloaded"`
	Uploaded          int64   `json:"uploaded"`
	Progress          float64 `json:"progress"`
	SeedingTime       int64   `json:"seeding_time"`
	ActiveSeedingTime int64   `json:"active_seeding_time,omitempty"`
	AddedOn           int64   `json:"added_on,omitempty"`
	CompletionOn      int64   `json:"completion_on,omitempty"`
	LastActivity      int64   `json:"last_activity,omitempty"`
	State             string  `json:"state,omitempty"`

	Deleted     bool  `json:"deleted"`
	DeletedTime int64 `json:"deleted_time,omitempty"`
	Time        int64 `json:"time"`
	StrictOwned bool  `json:"strict_owned,omitempty"`

	// SampleAt / UploadSamples 记录严格准入任务的上传计数采样（[[时间, 上传量], ...]），供容量预演计算近期速率。
	SampleAt      int64     `json:"sample_at,omitempty"`
	UploadSamples [][]int64 `json:"upload_samples,omitempty"`
}

// RunReport 是一次刷流/检查运行的可诊断报告。
type RunReport struct {
	ID                   string         `json:"id"`
	Kind                 string         `json:"kind"`
	StartedAt            string         `json:"started_at"`
	FinishedAt           string         `json:"finished_at,omitempty"`
	Success              *bool          `json:"success,omitempty"`
	Result               string         `json:"result,omitempty"`
	Error                string         `json:"error,omitempty"`
	SourceCount          int            `json:"source_count"`
	SubscriptionExcluded int            `json:"subscription_excluded"`
	CandidateCount       int            `json:"candidate_count"`
	FilteredCount        int            `json:"filtered_count"`
	AddedCount           int            `json:"added_count"`
	DeletedCount         int            `json:"deleted_count"`
	GlobalDeletedCount   int            `json:"global_deleted_count,omitempty"`
	ActiveCount          int            `json:"active_count"`
	ReasonCounts         map[string]int `json:"reason_counts"`
	AddedTitles          []string       `json:"added_titles,omitempty"`
}

// TaskRuntime 为任务瞬时运行状态（非持久化语义，但随状态文件保存以便诊断）。
type TaskRuntime struct {
	State     string `json:"state"`
	Operation string `json:"operation,omitempty"`
	LastError string `json:"last_error,omitempty"`
}

// State 是插件完整持久化状态。
type State struct {
	Version   int                                  `json:"version"`
	Settings  Settings                             `json:"settings"`
	Tasks     []*TaskConfig                        `json:"tasks"`
	Torrents  map[string]map[string]*TorrentRecord `json:"torrents"`
	Unmanaged map[string]map[string]*TorrentRecord `json:"unmanaged,omitempty"`
	Archived  map[string]map[string]*TorrentRecord `json:"archived,omitempty"`
	Runs      map[string][]RunReport               `json:"runs,omitempty"`
	Runtime   map[string]*TaskRuntime              `json:"runtime,omitempty"`
	LastBrush map[string]int64                     `json:"last_brush,omitempty"`
	LastCheck map[string]int64                     `json:"last_check,omitempty"`
}

func newState() *State {
	return &State{
		Version:   1,
		Settings:  defaultSettings(),
		Torrents:  make(map[string]map[string]*TorrentRecord),
		Unmanaged: make(map[string]map[string]*TorrentRecord),
		Archived:  make(map[string]map[string]*TorrentRecord),
		Runs:      make(map[string][]RunReport),
		Runtime:   make(map[string]*TaskRuntime),
		LastBrush: make(map[string]int64),
		LastCheck: make(map[string]int64),
	}
}

func (s *State) ensureMaps() {
	if s.Torrents == nil {
		s.Torrents = make(map[string]map[string]*TorrentRecord)
	}
	if s.Unmanaged == nil {
		s.Unmanaged = make(map[string]map[string]*TorrentRecord)
	}
	if s.Archived == nil {
		s.Archived = make(map[string]map[string]*TorrentRecord)
	}
	if s.Runs == nil {
		s.Runs = make(map[string][]RunReport)
	}
	if s.Runtime == nil {
		s.Runtime = make(map[string]*TaskRuntime)
	}
	if s.LastBrush == nil {
		s.LastBrush = make(map[string]int64)
	}
	if s.LastCheck == nil {
		s.LastCheck = make(map[string]int64)
	}
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func newRunReport(kind string, now time.Time) *RunReport {
	return &RunReport{
		ID:           newID(),
		Kind:         kind,
		StartedAt:    now.Format(time.RFC3339),
		ReasonCounts: make(map[string]int),
	}
}

func (r *RunReport) addReason(reason string) {
	if r.ReasonCounts == nil {
		r.ReasonCounts = make(map[string]int)
	}
	r.ReasonCounts[reason]++
}

func (r *RunReport) finish(now time.Time) {
	r.FinishedAt = now.Format(time.RFC3339)
	ok := r.Error == ""
	if ok {
		switch r.Result {
		case "downloader_unavailable", "downloader_error", "site_missing", "task_missing", "browse_failed":
			ok = false
		}
	}
	r.Success = &ok
}

var (
	numberRangeRe = regexp.MustCompile(`^\d+(?:\.\d+)?(?:-\d+(?:\.\d+)?)?$`)
	timeRangeRe   = regexp.MustCompile(`^\d{2}:\d{2}-\d{2}:\d{2}$`)
	pluginIDRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
)

func trimText(s string) string { return strings.TrimSpace(s) }

func validateNumberRange(raw, field string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if !numberRangeRe.MatchString(s) {
		return fmt.Errorf("%s 需为数字或数字区间（例如 10 或 10-80）", field)
	}
	parts := strings.Split(s, "-")
	if len(parts) == 2 {
		lo, _ := strconv.ParseFloat(parts[0], 64)
		hi, _ := strconv.ParseFloat(parts[1], 64)
		if lo > hi {
			return fmt.Errorf("%s 区间下限不能大于上限", field)
		}
	}
	return nil
}

func parseFloatRange(raw string) (lo, hi float64, single bool, err error) {
	s := strings.TrimSpace(raw)
	if !numberRangeRe.MatchString(s) {
		return 0, 0, false, fmt.Errorf("非法数字区间: %q", raw)
	}
	parts := strings.Split(s, "-")
	lo, _ = strconv.ParseFloat(parts[0], 64)
	if len(parts) == 1 {
		return lo, lo, true, nil
	}
	hi, _ = strconv.ParseFloat(parts[1], 64)
	if lo > hi {
		return 0, 0, false, fmt.Errorf("区间下限大于上限: %q", raw)
	}
	return lo, hi, false, nil
}

func parseDeleteRange(raw string) (minGB, maxGB float64, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, 0, fmt.Errorf("动态删种阈值不能为空")
	}
	lo, hi, single, perr := parseFloatRange(s)
	if perr != nil {
		return 0, 0, perr
	}
	if lo <= 0 || (single && hi <= 0) {
		return 0, 0, fmt.Errorf("动态删种阈值必须大于 0")
	}
	if single {
		return lo, lo, nil
	}
	if hi <= 0 || lo >= hi {
		return 0, 0, fmt.Errorf("动态删种区间下限必须小于上限")
	}
	return lo, hi, nil
}

func validateTimeRange(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if !timeRangeRe.MatchString(s) {
		return fmt.Errorf("开启时间段格式应为 HH:MM-HH:MM")
	}
	parts := strings.Split(s, "-")
	if _, err := time.Parse("15:04", parts[0]); err != nil {
		return fmt.Errorf("开启时间段起始时间无效: %s", parts[0])
	}
	if _, err := time.Parse("15:04", parts[1]); err != nil {
		return fmt.Errorf("开启时间段结束时间无效: %s", parts[1])
	}
	return nil
}

func positiveFloatPtr(p *float64, field string) (*float64, error) {
	if p == nil {
		return nil, nil
	}
	if math.IsNaN(*p) || math.IsInf(*p, 0) {
		return nil, fmt.Errorf("%s 数值无效", field)
	}
	if *p == 0 {
		return nil, nil
	}
	if *p < 0 {
		return nil, fmt.Errorf("%s 必须大于 0", field)
	}
	return p, nil
}

func positiveIntPtr(p *int, field string) (*int, error) {
	if p == nil {
		return nil, nil
	}
	if *p == 0 {
		return nil, nil
	}
	if *p < 0 {
		return nil, fmt.Errorf("%s 必须大于 0", field)
	}
	return p, nil
}

func compileCaseInsensitive(raw string) (*regexp.Regexp, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	return regexp.Compile("(?i)" + raw)
}

// normalizeTaskPayload 解析新建/更新任务请求，应用 v3 同款默认值并完成校验。
func normalizeTaskPayload(body []byte, existing *TaskConfig, siteName string, now int64) (*TaskConfig, error) {
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil, fmt.Errorf("请求体不能为空")
	}
	t := TaskConfig{
		Enabled:         true,
		Notify:          true,
		BrushInterval:   10,
		CheckInterval:   5,
		Freeleech:       "free",
		HR:              "yes",
		ExceptSubscribe: true,
	}
	if err := json.Unmarshal(body, &t); err != nil {
		return nil, fmt.Errorf("任务参数解析失败: %w", err)
	}

	t.Name = trimText(t.Name)
	if t.Name == "" {
		return nil, fmt.Errorf("任务名称不能为空")
	}
	if len([]rune(t.Name)) > 80 {
		return nil, fmt.Errorf("任务名称不能超过 80 个字符")
	}
	t.Downloader = trimText(t.Downloader)
	if t.Downloader == "" {
		return nil, fmt.Errorf("下载器不能为空")
	}
	if len([]rune(t.Downloader)) > 80 {
		return nil, fmt.Errorf("下载器名称不能超过 80 个字符")
	}
	if t.SiteID <= 0 {
		return nil, fmt.Errorf("site_id 必须为正整数")
	}
	if t.BrushInterval < 1 || t.BrushInterval > 1440 {
		return nil, fmt.Errorf("刷流间隔需在 1~1440 分钟之间")
	}
	if t.CheckInterval < 1 || t.CheckInterval > 1440 {
		return nil, fmt.Errorf("检查间隔需在 1~1440 分钟之间")
	}

	t.Cron = trimText(t.Cron)
	if t.Cron != "" {
		if err := validateCronExpr(t.Cron); err != nil {
			return nil, fmt.Errorf("cron 表达式无效: %w", err)
		}
	}
	t.ActiveTimeRange = trimText(t.ActiveTimeRange)
	if err := validateTimeRange(t.ActiveTimeRange); err != nil {
		return nil, err
	}

	switch t.Freeleech {
	case "", "free", "2xfree":
	default:
		return nil, fmt.Errorf("freeleech 仅支持 free、2xfree 或空（全部）")
	}
	switch t.HR {
	case "yes", "no":
	default:
		return nil, fmt.Errorf("hr 仅支持 yes 或 no")
	}

	t.Include = trimText(t.Include)
	t.Exclude = trimText(t.Exclude)
	for field, raw := range map[string]string{"include": t.Include, "exclude": t.Exclude} {
		if _, err := compileCaseInsensitive(raw); err != nil {
			return nil, fmt.Errorf("%s 正则表达式无效: %v", field, err)
		}
	}

	t.Size = trimText(t.Size)
	t.Seeder = trimText(t.Seeder)
	t.Pubtime = trimText(t.Pubtime)
	for field, raw := range map[string]string{"size": t.Size, "seeder": t.Seeder, "pubtime": t.Pubtime} {
		if err := validateNumberRange(raw, field); err != nil {
			return nil, err
		}
	}

	t.DeleteSizeRange = trimText(t.DeleteSizeRange)
	if t.DeleteSizeRange != "" {
		if _, _, err := parseDeleteRange(t.DeleteSizeRange); err != nil {
			return nil, err
		}
	}

	t.SavePath = trimText(t.SavePath)
	t.QbCategory = trimText(t.QbCategory)
	t.DeleteExceptTags = trimText(t.DeleteExceptTags)
	t.NonHRLabel = trimText(t.NonHRLabel)
	t.Tag = trimText(t.Tag)
	if strings.ContainsAny(t.Tag, ",\r\n\x00") {
		return nil, fmt.Errorf("下载器标签不能包含逗号或控制字符")
	}
	if len([]rune(t.Tag)) > 64 {
		return nil, fmt.Errorf("下载器标签不能超过 64 个字符")
	}
	if t.Tag != "" && isReservedTaskTag(t.Tag) {
		return nil, fmt.Errorf("下载器标签不能使用系统保留或通用标签 %q，请设置独立的刷流任务标签", t.Tag)
	}
	if strings.ContainsAny(t.SavePath, "\r\n\x00") {
		return nil, fmt.Errorf("保存路径包含非法控制字符")
	}

	var err error
	if t.SiteRatioTarget, err = positiveFloatPtr(t.SiteRatioTarget, "site_ratio_target"); err != nil {
		return nil, err
	}
	if t.DiskSize, err = positiveFloatPtr(t.DiskSize, "disksize"); err != nil {
		return nil, err
	}
	if t.MaxUpSpeed, err = positiveFloatPtr(t.MaxUpSpeed, "maxupspeed"); err != nil {
		return nil, err
	}
	if t.MaxDlSpeed, err = positiveFloatPtr(t.MaxDlSpeed, "maxdlspeed"); err != nil {
		return nil, err
	}
	if t.MaxDlCount, err = positiveIntPtr(t.MaxDlCount, "maxdlcount"); err != nil {
		return nil, err
	}
	if t.SeedTime, err = positiveFloatPtr(t.SeedTime, "seed_time"); err != nil {
		return nil, err
	}
	if t.HRSeedTime, err = positiveFloatPtr(t.HRSeedTime, "hr_seed_time"); err != nil {
		return nil, err
	}
	if t.SeedRatio, err = positiveFloatPtr(t.SeedRatio, "seed_ratio"); err != nil {
		return nil, err
	}
	if t.SeedSize, err = positiveFloatPtr(t.SeedSize, "seed_size"); err != nil {
		return nil, err
	}
	if t.DownloadTime, err = positiveFloatPtr(t.DownloadTime, "download_time"); err != nil {
		return nil, err
	}
	if t.SeedAvgSpeed, err = positiveFloatPtr(t.SeedAvgSpeed, "seed_avgspeed"); err != nil {
		return nil, err
	}
	if t.SeedInactiveTime, err = positiveFloatPtr(t.SeedInactiveTime, "seed_inactivetime"); err != nil {
		return nil, err
	}
	if t.UpSpeed, err = positiveFloatPtr(t.UpSpeed, "up_speed"); err != nil {
		return nil, err
	}
	if t.DlSpeed, err = positiveFloatPtr(t.DlSpeed, "dl_speed"); err != nil {
		return nil, err
	}
	if t.AutoArchiveDays, err = positiveFloatPtr(t.AutoArchiveDays, "auto_archive_days"); err != nil {
		return nil, err
	}
	if t.MinFreeMinutes, err = positiveIntPtr(t.MinFreeMinutes, "min_free_minutes"); err != nil {
		return nil, err
	}
	if t.SiteRatioControl && t.SiteRatioTarget == nil {
		return nil, fmt.Errorf("启用站点分享率控制时必须设置目标分享率")
	}
	if t.Freeleech != "free" && t.Freeleech != "2xfree" {
		t.DelNoFree = false
	}

	if existing != nil {
		t.ID = existing.ID
		t.CreatedAt = existing.CreatedAt
	} else if !pluginIDRe.MatchString(t.ID) {
		t.ID = newID()
	}
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	t.UpdatedAt = now

	if t.Tag == "" {
		if name := trimText(siteName); name != "" {
			t.Tag = "刷流-" + name
		} else {
			t.Tag = "刷流-" + t.ID
		}
	}
	if isReservedTaskTag(t.Tag) {
		t.Tag = "刷流-" + t.ID
	}
	return &t, nil
}

func normalizeSettings(body []byte, existing Settings) (Settings, error) {
	s := existing
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &s); err != nil {
			return s, fmt.Errorf("全局设置解析失败: %w", err)
		}
	}
	var err error
	if s.GlobalDiskSize, err = positiveFloatPtr(s.GlobalDiskSize, "global_disksize"); err != nil {
		return s, err
	}
	if s.GlobalMaxUpSpeed, err = positiveFloatPtr(s.GlobalMaxUpSpeed, "global_maxupspeed"); err != nil {
		return s, err
	}
	if s.GlobalMaxDlSpeed, err = positiveFloatPtr(s.GlobalMaxDlSpeed, "global_maxdlspeed"); err != nil {
		return s, err
	}
	if s.GlobalMaxDlCount, err = positiveIntPtr(s.GlobalMaxDlCount, "global_maxdlcount"); err != nil {
		return s, err
	}
	s.GlobalDeleteSizeRange = trimText(s.GlobalDeleteSizeRange)
	if s.GlobalDeleteSizeRange != "" {
		if _, _, err := parseDeleteRange(s.GlobalDeleteSizeRange); err != nil {
			return s, err
		}
	}
	if s.GlobalProxyDelete && s.GlobalDeleteSizeRange == "" {
		return s, fmt.Errorf("启用全局动态删种时必须设置动态删种阈值")
	}
	if !s.GlobalProxyDelete {
		s.GlobalDeleteSizeRange = ""
	}
	return s, nil
}
