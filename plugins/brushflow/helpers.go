package main

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

func normalizeDomain(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			s = u.Hostname()
		}
	} else if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimPrefix(s, "www.")
	if h, _, ok := strings.Cut(s, ":"); ok {
		s = h
	}
	return s
}

func formatBytes(size int64) string {
	if size <= 0 {
		return "0 B"
	}
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit && exp < 5; n /= unit {
		div *= unit
		exp++
	}
	units := []string{"KB", "MB", "GB", "TB", "PB", "EB"}
	return fmt.Sprintf("%.2f %s", float64(size)/float64(div), units[exp])
}

func rowToStrings(v any) []string {
	switch t := v.(type) {
	case []string:
		out := make([]string, 0, len(t))
		for _, s := range t {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			s, ok := item.(string)
			if !ok {
				continue
			}
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		var out []string
		for _, part := range strings.Split(t, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
		return out
	default:
		return nil
	}
}

func containsTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

func rowString(row map[string]any, key string) string {
	if v, ok := row[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func rowInt64(row map[string]any, key string) int64 {
	v, ok := row[key]
	if !ok || v == nil {
		return 0
	}
	switch t := v.(type) {
	case float64:
		return int64(t)
	case float32:
		return int64(t)
	case int:
		return int64(t)
	case int64:
		return t
	case int32:
		return int64(t)
	case uint64:
		return int64(t)
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

func rowFloat64(row map[string]any, key string) float64 {
	v, ok := row[key]
	if !ok || v == nil {
		return 0
	}
	switch t := v.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			return f
		}
	}
	return 0
}

// sanitizeHTTPURL 严格校验 URL 仅允许 http:// 或 https:// 协议并剥离内嵌凭据，防止前端同源 XSS。
func sanitizeHTTPURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return ""
	}
	if strings.TrimSpace(u.Host) == "" {
		return ""
	}
	u.User = nil
	return u.String()
}

// refreshRecordFromLive 统一刷新在管种子的下载器实时状态（check 与 global 复用同一口径）。
func refreshRecordFromLive(task *TaskConfig, siteName string, rec *TorrentRecord, lt liveTorrent, nowUnix int64) {
	if task == nil || rec == nil {
		return
	}
	rec.Hash = lt.Hash
	rec.TaskID = task.ID
	rec.TaskName = task.Name
	rec.Site = task.SiteID
	if rec.SiteName == "" && siteName != "" {
		rec.SiteName = siteName
	}
	if rec.Title == "" {
		rec.Title = lt.Name
	}
	if rec.Size == 0 {
		rec.Size = lt.Size
	}
	if task.StrictAdmission {
		sampleUpload(rec, lt.Uploaded, nowUnix)
	} else {
		rec.SampleAt = 0
		rec.UploadSamples = nil
	}
	rec.Downloaded = lt.Downloaded
	rec.Uploaded = lt.Uploaded
	rec.Ratio = lt.Ratio
	rec.Progress = lt.Progress
	rec.ActiveSeedingTime = lt.SeedingTime
	rec.AddedOn = lt.AddedOn
	rec.CompletionOn = lt.CompletionOn
	rec.LastActivity = lt.LastActivity
	rec.State = lt.State
	rec.SeedingTime = derivedSeedingTime(lt.CompletionOn, nowUnix)
	rec.Labels = append([]string(nil), lt.Tags...)
	if task.SiteHRActive {
		hit := true
		rec.HitAndRun = &hit
		rec.SiteHRActive = true
	}
}

// trimRecordMap 限制归档/隔离集合容量，超出上限时按最早记录时间淘汰，防止状态文件无限膨胀。
func trimRecordMap(m map[string]*TorrentRecord, limit int) {
	if len(m) <= limit || limit <= 0 {
		return
	}
	type item struct {
		hash string
		ts   int64
	}
	list := make([]item, 0, len(m))
	for h, rec := range m {
		var ts int64
		if rec != nil {
			ts = rec.DeletedTime
			if ts == 0 {
				ts = rec.Time
			}
		}
		list = append(list, item{hash: h, ts: ts})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].ts != list[j].ts {
			return list[i].ts < list[j].ts
		}
		return list[i].hash < list[j].hash
	})
	excess := len(m) - limit
	for i := 0; i < excess; i++ {
		delete(m, list[i].hash)
	}
}

type liveTorrent struct {
	Hash         string
	Name         string
	Size         int64
	Progress     float64 // 0..1
	Ratio        float64
	Downloaded   int64
	Uploaded     int64
	State        string
	RawState     string
	Tags         []string
	Category     string
	SavePath     string
	ContentPath  string
	TotalSize    int64
	UpSpeed      int64
	AddedOn      int64
	CompletionOn int64
	SeedingTime  int64 // 下载器累计做种时间
	LastActivity int64
}

func parseLiveTorrent(row map[string]any) (liveTorrent, bool) {
	hash := strings.ToLower(rowString(row, "hash"))
	if hash == "" {
		return liveTorrent{}, false
	}
	progress := rowFloat64(row, "progress")
	if progress > 1 {
		progress /= 100
	}
	if progress < 0 {
		progress = 0
	}
	if progress > 1 {
		progress = 1
	}
	size := rowInt64(row, "size")
	downloaded := rowInt64(row, "downloaded")
	if downloaded == 0 && size > 0 && progress >= 1 {
		downloaded = size
	}
	ratio := rowFloat64(row, "ratio")
	if ratio == 0 && downloaded > 0 {
		ratio = float64(rowInt64(row, "uploaded")) / float64(downloaded)
	}
	return liveTorrent{
		Hash:         hash,
		Name:         rowString(row, "name"),
		Size:         size,
		Progress:     progress,
		Ratio:        ratio,
		Downloaded:   downloaded,
		Uploaded:     rowInt64(row, "uploaded"),
		State:        rowString(row, "state"),
		RawState:     rowString(row, "raw_state"),
		Tags:         rowToStrings(row["tags"]),
		Category:     rowString(row, "category"),
		SavePath:     rowString(row, "save_path"),
		ContentPath:  rowString(row, "content_path"),
		TotalSize:    rowInt64(row, "total_size"),
		UpSpeed:      rowInt64(row, "upspeed"),
		AddedOn:      rowInt64(row, "added_on"),
		CompletionOn: rowInt64(row, "completion_on"),
		SeedingTime:  rowInt64(row, "seeding_time"),
		LastActivity: rowInt64(row, "last_activity"),
	}, true
}

// parseStrictTags 解析下载器快照标签：只接受字符串数组或逗号分隔字符串；
// 空字符串标签或非字符串元素视为不可信标签（返回 ok=false）。
func parseStrictTags(v any) ([]string, bool) {
	switch t := v.(type) {
	case []string:
		out := make([]string, 0, len(t))
		for _, s := range t {
			s = strings.TrimSpace(s)
			if s == "" {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			s, ok := x.(string)
			if !ok {
				return nil, false
			}
			s = strings.TrimSpace(s)
			if s == "" {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	case string:
		if strings.TrimSpace(t) == "" {
			return []string{}, true
		}
		parts := strings.Split(t, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				return nil, false
			}
			out = append(out, p)
		}
		return out, true
	default:
		return nil, false
	}
}

// buildLiveSnapshot 解析下载器快照（对齐 v3 _check_snapshot）：
// 重复哈希会把该 hash 从 live 与 labels 中同时剔除并返回 dup=true；
// 标签不可信的行仍保留在 live 中，但不出现在 labels 中。
func buildLiveSnapshot(rows []map[string]any) (live map[string]liveTorrent, labels map[string][]string, dup bool) {
	live = make(map[string]liveTorrent, len(rows))
	labels = make(map[string][]string, len(rows))
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		hash := strings.ToLower(strings.TrimSpace(rowString(row, "hash")))
		if hash == "" {
			continue
		}
		if seen[hash] {
			delete(live, hash)
			delete(labels, hash)
			dup = true
			continue
		}
		seen[hash] = true
		lt, ok := parseLiveTorrent(row)
		if !ok {
			continue
		}
		live[hash] = lt
		if tags, tok := parseStrictTags(row["tags"]); tok {
			labels[hash] = tags
		}
	}
	return live, labels, dup
}

// taskTagOf 计算任务实际使用的下载器标签（未显式配置时按站点名生成「刷流-站点」）。
func taskTagOf(task *TaskConfig, siteName string) string {
	if task == nil {
		return ""
	}
	if t := strings.TrimSpace(task.Tag); t != "" {
		return t
	}
	if strings.TrimSpace(siteName) == "" {
		siteName = fmt.Sprintf("站点%d", task.SiteID)
	}
	return globalBrushTag + "-" + siteName
}

func (lt liveTorrent) toRecord(task *TaskConfig, siteName string, now int64) *TorrentRecord {
	rec := &TorrentRecord{
		Hash:              lt.Hash,
		TaskID:            task.ID,
		TaskName:          task.Name,
		Site:              task.SiteID,
		SiteName:          siteName,
		Title:             lt.Name,
		Size:              lt.Size,
		HitAndRun:         nil,
		SiteHRActive:      task.SiteHRActive,
		Labels:            append([]string(nil), lt.Tags...),
		Ratio:             lt.Ratio,
		Downloaded:        lt.Downloaded,
		Uploaded:          lt.Uploaded,
		Progress:          lt.Progress,
		SeedingTime:       derivedSeedingTime(lt.CompletionOn, now),
		ActiveSeedingTime: lt.SeedingTime,
		AddedOn:           lt.AddedOn,
		CompletionOn:      lt.CompletionOn,
		LastActivity:      lt.LastActivity,
		State:             lt.State,
		Deleted:           false,
		Time:              now,
	}
	if task.SiteHRActive {
		hit := true
		rec.HitAndRun = &hit
	}
	return rec
}

func derivedSeedingTime(completionOn int64, now int64) int64 {
	if completionOn <= 0 || completionOn > now {
		return 0
	}
	return now - completionOn
}

func recordComplete(rec *TorrentRecord) bool {
	if rec == nil {
		return false
	}
	return rec.Progress >= 1 || (rec.Size > 0 && rec.Downloaded >= rec.Size && rec.Progress >= 1)
}

func recordOrdinary(task *TaskConfig, rec *TorrentRecord) bool {
	if task == nil || rec == nil {
		return false
	}
	if task.StrictAdmission || task.SiteHRActive || rec.SiteHRActive {
		return false
	}
	return rec.HitAndRun != nil && !*rec.HitAndRun
}

func parseSiteTime(raw string, tzOffset float64) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	// 优先兼容标准 RFC3339 / RFC3339Nano（已自带显式时区偏移或 Z 时不再叠加 tzOffset）。
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	s = strings.ReplaceAll(s, "T", " ")
	layouts := []string{
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.Add(time.Duration(tzOffset * float64(time.Hour))), true
		}
	}
	return time.Time{}, false
}

func isInActiveRange(raw string, now time.Time) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	parts := strings.SplitN(s, "-", 2)
	if len(parts) != 2 {
		return true
	}
	start, err1 := time.Parse("15:04", parts[0])
	end, err2 := time.Parse("15:04", parts[1])
	if err1 != nil || err2 != nil {
		return true
	}
	curMin := now.Hour()*60 + now.Minute()
	startMin := start.Hour()*60 + start.Minute()
	endMin := end.Hour()*60 + end.Minute()
	if startMin <= endMin {
		return curMin >= startMin && curMin <= endMin
	}
	return curMin >= startMin || curMin <= endMin
}

// ---------- Cron（标准 5 段 Vixie：分 时 日 月 周） ----------

type cronField struct {
	any    bool
	values map[int]struct{}
}

type cronSpec struct {
	minute, hour, dom, month, dow cronField
}

func parseCronField(raw string, minVal, maxVal int) (cronField, error) {
	f := cronField{values: make(map[int]struct{})}
	s := strings.TrimSpace(raw)
	if s == "" {
		return f, fmt.Errorf("空字段")
	}
	if s == "*" {
		f.any = true
		return f, nil
	}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return f, fmt.Errorf("空列表项")
		}
		step := 1
		if i := strings.Index(part, "/"); i >= 0 {
			n, err := strconv.Atoi(part[i+1:])
			if err != nil || n <= 0 {
				return f, fmt.Errorf("步长无效: %s", part)
			}
			step = n
			part = part[:i]
		}
		lo, hi := minVal, maxVal
		if part != "*" {
			if i := strings.Index(part, "-"); i >= 0 {
				a, err1 := strconv.Atoi(part[:i])
				b, err2 := strconv.Atoi(part[i+1:])
				if err1 != nil || err2 != nil {
					return f, fmt.Errorf("范围无效: %s", part)
				}
				lo, hi = a, b
			} else {
				v, err := strconv.Atoi(part)
				if err != nil {
					return f, fmt.Errorf("值无效: %s", part)
				}
				lo, hi = v, v
			}
		}
		if lo < minVal || hi > maxVal || lo > hi {
			return f, fmt.Errorf("超出范围: %s", part)
		}
		for v := lo; v <= hi; v += step {
			f.values[v] = struct{}{}
		}
	}
	if len(f.values) == 0 {
		return f, fmt.Errorf("无有效值")
	}
	return f, nil
}

func parseCronExpr(expr string) (*cronSpec, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return nil, fmt.Errorf("需要 5 段（分 时 日 月 周）")
	}
	var spec cronSpec
	var err error
	if spec.minute, err = parseCronField(fields[0], 0, 59); err != nil {
		return nil, fmt.Errorf("分钟: %w", err)
	}
	if spec.hour, err = parseCronField(fields[1], 0, 23); err != nil {
		return nil, fmt.Errorf("小时: %w", err)
	}
	if spec.dom, err = parseCronField(fields[2], 1, 31); err != nil {
		return nil, fmt.Errorf("日: %w", err)
	}
	if spec.month, err = parseCronField(fields[3], 1, 12); err != nil {
		return nil, fmt.Errorf("月: %w", err)
	}
	if spec.dow, err = parseCronField(fields[4], 0, 7); err != nil {
		return nil, fmt.Errorf("周: %w", err)
	}
	if _, ok := spec.dow.values[7]; ok {
		spec.dow.values[0] = struct{}{}
		delete(spec.dow.values, 7)
	}
	return &spec, nil
}

func validateCronExpr(expr string) error {
	_, err := parseCronExpr(expr)
	return err
}

func (f cronField) matches(v int) bool {
	if f.any {
		return true
	}
	_, ok := f.values[v]
	return ok
}

func cronMatches(expr string, t time.Time) bool {
	spec, err := parseCronExpr(expr)
	if err != nil {
		return false
	}
	if !spec.minute.matches(t.Minute()) || !spec.hour.matches(t.Hour()) || !spec.month.matches(int(t.Month())) {
		return false
	}
	domOK := spec.dom.matches(t.Day())
	dowOK := spec.dow.matches(int(t.Weekday()))
	if spec.dom.any && spec.dow.any {
		return true
	}
	if spec.dom.any {
		return dowOK
	}
	if spec.dow.any {
		return domOK
	}
	return domOK || dowOK
}

// nextCronTime 返回严格晚于 now 的下一个匹配时刻（分钟精度，最多向后扫描 14 天）。
func nextCronTime(expr string, now time.Time) (time.Time, bool) {
	if _, err := parseCronExpr(expr); err != nil {
		return time.Time{}, false
	}
	t := now.Truncate(time.Minute).Add(time.Minute)
	limit := 14 * 24 * 60
	for i := 0; i < limit; i++ {
		if cronMatches(expr, t) {
			return t, true
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}, false
}
