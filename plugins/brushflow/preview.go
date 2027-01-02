package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const sandboxInodeNotice = "沙箱模式无宿主机 inode/硬链接计数证据，仅基于宿主下载器桥接文件清单与外部独占凭证预演"

// ---------- 上传计数采样（容量预演速率基线） ----------

// sampleUpload 刷新实时统计前保留一个成熟基线和一个待成熟样本，计数回退时重新计时。
func sampleUpload(rec *TorrentRecord, uploaded, now int64) {
	if rec == nil || uploaded < 0 {
		return
	}
	previous := rec.Uploaded
	var samples [][]int64
	if rec.SampleAt > 0 && now-rec.SampleAt >= 0 && now-rec.SampleAt <= 86400 &&
		previous >= 0 && previous <= uploaded {
		if len(rec.UploadSamples) > 0 {
			samples = append(samples, rec.UploadSamples...)
		} else {
			samples = append(samples, []int64{rec.SampleAt, previous})
		}
	}
	if len(samples) == 0 || now-samples[len(samples)-1][0] >= 900 {
		if len(samples) > 1 {
			samples = samples[len(samples)-1:]
		}
		samples = append(samples, []int64{now, uploaded})
	}
	rec.SampleAt = now
	rec.UploadSamples = samples
}

// uploadBaseline 兼容只有最近一次采样的旧记录，返回可用的上传计数基线。
func uploadBaseline(rec *TorrentRecord, now int64) (int64, int64) {
	for i := len(rec.UploadSamples) - 1; i >= 0; i-- {
		s := rec.UploadSamples[i]
		if len(s) != 2 {
			continue
		}
		if age := now - s[0]; age >= 900 && age <= 86400 {
			return s[0], s[1]
		}
	}
	return rec.SampleAt, rec.Uploaded
}

// ---------- 容量预演请求/结果 ----------

type ReclaimEvidence struct {
	Duty      string `json:"duty"`
	Exclusive bool   `json:"exclusive"`
	CheckedAt int64  `json:"checked_at"`
}

type ReclaimPreview struct {
	Title                string                     `json:"title"`
	Description          string                     `json:"description"`
	Size                 int64                      `json:"size"`
	Freedate             *string                    `json:"freedate"`
	DownloadVolumeFactor *float64                   `json:"downloadvolumefactor"`
	UploadVolumeFactor   *float64                   `json:"uploadvolumefactor"`
	HitAndRun            *bool                      `json:"hit_and_run"`
	Labels               []string                   `json:"labels"`
	Seeders              *int                       `json:"seeders"`
	Pubdate              *string                    `json:"pubdate"`
	SubscriptionExcluded bool                       `json:"subscription_excluded"`
	Evidence             map[string]ReclaimEvidence `json:"evidence"`
}

func parseReclaimPreview(body []byte) (*ReclaimPreview, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var pl ReclaimPreview
	if err := dec.Decode(&pl); err != nil {
		return nil, err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("请求体包含多余内容")
	}
	if strings.TrimSpace(pl.Title) == "" || utf8.RuneCountInString(pl.Title) > 512 {
		return nil, errors.New("title 无效")
	}
	if utf8.RuneCountInString(pl.Description) > 2048 {
		return nil, errors.New("description 过长")
	}
	if pl.Size <= 0 {
		return nil, errors.New("size 必须大于 0")
	}
	for key, ev := range pl.Evidence {
		if strings.TrimSpace(key) == "" {
			return nil, errors.New("evidence 键无效")
		}
		if ev.Duty != "exempt" && ev.Duty != "released" {
			return nil, errors.New("evidence duty 无效")
		}
		if ev.CheckedAt <= 0 {
			return nil, errors.New("evidence checked_at 无效")
		}
	}
	if pl.Labels == nil {
		pl.Labels = []string{}
	}
	return &pl, nil
}

func reclaimBlocked(reason string) map[string]any {
	return map[string]any{
		"selected":       []any{},
		"freed":          0,
		"reason":         reason,
		"inode_verified": false,
		"sandbox_notice": sandboxInodeNotice,
	}
}

// ---------- 候选条件（预演用，语义对齐 v3 __evaluate_conditions_for_brush / _strict_candidate） ----------

func strictCandidatePreview(task *TaskConfig, pl *ReclaimPreview) string {
	if !task.ExceptSubscribe || task.Freeleech == "" || pl.DownloadVolumeFactor == nil || *pl.DownloadVolumeFactor != 0 {
		return "严格准入要求排除订阅且仅选免费"
	}
	if task.SiteHRActive && task.HR == "yes" {
		return "全站考核与排除 H&R 冲突"
	}
	if !task.SiteHRActive {
		if task.HR != "yes" || pl.HitAndRun == nil || *pl.HitAndRun || task.NonHRLabel == "" || !containsTag(pl.Labels, task.NonHRLabel) {
			return "缺少明确的免考核标记"
		}
	}
	if task.MinFreeMinutes == nil || *task.MinFreeMinutes <= 0 || pl.Size <= 0 {
		return "免费时长要求或种子大小未知"
	}
	freedate := ""
	if pl.Freedate != nil {
		freedate = strings.TrimSpace(*pl.Freedate)
	}
	expiry, ok := parseSiteTime(freedate, task.TimezoneOffset)
	if !ok {
		return "免费截止时间未知"
	}
	required := float64(*task.MinFreeMinutes * 60)
	if task.DlSpeed != nil && *task.DlSpeed > 0 {
		if estimate := float64(pl.Size) / (*task.DlSpeed * 1024); estimate > required {
			required = estimate
		}
	}
	if expiry.Sub(time.Now()).Seconds() < required {
		return "免费剩余时间不足"
	}
	return ""
}

func (p *BrushFlowPlugin) evaluatePreviewCandidate(task *TaskConfig, siteName string, pl *ReclaimPreview) (bool, string) {
	includeRe, _ := compileCaseInsensitive(task.Include)
	excludeRe, _ := compileCaseInsensitive(task.Exclude)

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return false, "插件状态未就绪"
	}
	for _, rows := range p.state.Torrents {
		for _, rec := range rows {
			if rec == nil {
				continue
			}
			if rec.Title == pl.Title && rec.SiteName == siteName {
				return false, "重复种子"
			}
			if rec.Title == pl.Title && rec.SiteName != siteName && !rec.Deleted && !recordComplete(rec) {
				return false, "其他站点存在尚未下载完成的相同种子"
			}
		}
	}
	if task.Freeleech != "" && (pl.DownloadVolumeFactor == nil || *pl.DownloadVolumeFactor != 0) {
		return false, "非免费种子"
	}
	if task.Freeleech == "2xfree" && (pl.UploadVolumeFactor == nil || *pl.UploadVolumeFactor != 2) {
		return false, "非双倍上传种子"
	}
	if task.StrictAdmission {
		if reason := strictCandidatePreview(task, pl); reason != "" {
			return false, reason
		}
	}
	if task.HR == "yes" && (task.SiteHRActive || (pl.HitAndRun != nil && *pl.HitAndRun)) {
		return false, "存在 H&R"
	}
	if includeRe != nil && !includeRe.MatchString(pl.Title) && !includeRe.MatchString(pl.Description) {
		return false, "不符合包含规则"
	}
	if excludeRe != nil && (excludeRe.MatchString(pl.Title) || excludeRe.MatchString(pl.Description)) {
		return false, "符合排除规则"
	}
	if task.Size != "" {
		if lo, hi, single, err := parseFloatRange(task.Size); err == nil {
			gb := float64(pl.Size) / (1024 * 1024 * 1024)
			if single {
				if gb < lo {
					return false, "种子大小低于下限"
				}
			} else if gb < lo || gb > hi {
				return false, "种子大小不在范围内"
			}
		}
	}
	if task.Seeder != "" {
		if lo, hi, single, err := parseFloatRange(task.Seeder); err == nil {
			seeders := 0
			if pl.Seeders != nil {
				seeders = *pl.Seeders
			}
			sv := float64(seeders)
			if single {
				if sv > hi {
					return false, "做种人数超过上限"
				}
			} else if sv < lo || sv > hi {
				return false, "做种人数不在范围内"
			}
		}
	}
	if task.Pubtime != "" {
		if lo, hi, single, err := parseFloatRange(task.Pubtime); err == nil {
			minutes := 0.0
			if pl.Pubdate != nil {
				if t, ok := parseSiteTime(*pl.Pubdate, task.TimezoneOffset); ok {
					minutes = time.Since(t).Minutes()
				}
			}
			if single {
				if minutes > hi {
					return false, "发布时间超过上限"
				}
			} else if minutes < lo || minutes > hi {
				return false, "发布时间不在范围内"
			}
		}
	}
	return true, ""
}

// ---------- 纯受控桥接路径独占核对（零 syscall / 零宿主机读盘，全平台兼容） ----------

var errReclaimProof = errors.New("路径或证据无法核对")

// normalizeBridgePath 将宿主下载器返回的路径字符串规范化为 POSIX 风格绝对路径（不访问本地磁盘）。
// 同时支持 POSIX 绝对路径（/downloads/...）与 Windows 盘符路径（C:\downloads\... -> /c:/downloads/...）。
func normalizeBridgePath(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsRune(s, '\x00') {
		return "", false
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if len(s) >= 3 && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) && s[1] == ':' && s[2] == '/' {
		drive := strings.ToLower(s[:2])
		rest := path.Clean("/" + s[2:])
		return "/" + drive + rest, true
	}
	if !strings.HasPrefix(s, "/") {
		return "", false
	}
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == "" {
		return "", false
	}
	return cleaned, true
}

func isWithinBridgePath(base, target string) bool {
	if base == "" || target == "" {
		return false
	}
	if target == base {
		return true
	}
	if base == "/" {
		return strings.HasPrefix(target, "/")
	}
	return strings.HasPrefix(target, base+"/")
}

func safeRelativeName(name string) bool {
	s := strings.TrimSpace(name)
	if s == "" || strings.ContainsRune(s, '\x00') {
		return false
	}
	slash := strings.ReplaceAll(s, "\\", "/")
	if strings.HasPrefix(slash, "/") {
		return false
	}
	if len(slash) >= 2 && ((slash[0] >= 'A' && slash[0] <= 'Z') || (slash[0] >= 'a' && slash[0] <= 'z')) && slash[1] == ':' {
		return false
	}
	for _, part := range strings.Split(slash, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func bridgeParentDir(p string) string {
	parent := path.Dir(p)
	if parent == p || parent == "." {
		return p
	}
	return parent
}

// sharedCandidates 完全基于宿主下载器桥接快照与 downloader.files.v1 文件清单进行交叉重叠比对，
// 不访问宿主机文件系统、不依赖 syscall；任一下载器路径或文件清单缺失时按 Fail-Closed 全部拦截。
func sharedCandidates(
	live map[string]liveTorrent,
	getFiles func(hash string) ([]pluginsdk.DownloaderFileItem, error),
	candidates map[string]*TorrentRecord,
) map[string]bool {
	blocked := map[string]bool{}
	allBlocked := func() map[string]bool {
		out := make(map[string]bool, len(candidates))
		for k := range candidates {
			out[k] = true
		}
		return out
	}

	if getFiles == nil {
		return allBlocked()
	}

	roots := make(map[string]string, len(live))
	owners := make(map[string]string, len(live))
	keys := make([]string, 0, len(live))
	for k := range live {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		item := live[key]
		resolved, ok := normalizeBridgePath(item.ContentPath)
		if !ok {
			return allBlocked()
		}
		roots[key] = resolved
		if owner, exists := owners[resolved]; exists {
			blocked[key] = true
			blocked[owner] = true
		}
		owners[resolved] = key
	}

	checkPath := func(key, target string) {
		for cur := target; ; {
			if owner, exists := owners[cur]; exists && owner != key {
				blocked[key] = true
				blocked[owner] = true
			}
			parent := bridgeParentDir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}

	fileOwners := make(map[string]string)
	for _, key := range keys {
		root := roots[key]
		checkPath(key, root)

		item := live[key]
		base, ok := normalizeBridgePath(item.SavePath)
		if !ok {
			return allBlocked()
		}
		files, err := getFiles(key)
		if err != nil || len(files) == 0 {
			return allBlocked()
		}

		seenPaths := map[string]bool{}
		var total int64
		for _, f := range files {
			if f.Size < 0 || !safeRelativeName(f.Name) {
				return allBlocked()
			}
			rel := strings.ReplaceAll(strings.TrimSpace(f.Name), "\\", "/")
			joined := path.Clean(base + "/" + rel)
			if !isWithinBridgePath(base, joined) || !isWithinBridgePath(root, joined) || seenPaths[joined] {
				return allBlocked()
			}
			seenPaths[joined] = true
			checkPath(key, joined)
			if owner, exists := fileOwners[joined]; exists && owner != key {
				blocked[key] = true
				blocked[owner] = true
			}
			fileOwners[joined] = key
			total += f.Size
		}
		if item.TotalSize <= 0 || total != item.TotalSize {
			return allBlocked()
		}
	}
	return blocked
}

// isBridgeContentWithinSavePath 仅基于规范化字符串检查内容路径位于任务保存路径下，不触碰宿主机磁盘。
func isBridgeContentWithinSavePath(root, content string) bool {
	base, ok1 := normalizeBridgePath(root)
	target, ok2 := normalizeBridgePath(content)
	if !ok1 || !ok2 {
		return false
	}
	return target != base && isWithinBridgePath(base, target)
}

// protectionReason 返回不能进入容量预演汰换计划的原因；缺证据即保留（Fail-Closed）。
func protectionReason(task *TaskConfig, taskTag string, rec *TorrentRecord, lt liveTorrent, proof *ReclaimEvidence, now int64) string {
	if proof == nil || !proof.Exclusive || now-proof.CheckedAt < 0 || now-proof.CheckedAt > 300 {
		return "缺少近期独占与考核证据"
	}
	if rec == nil || rec.TaskID != task.ID || rec.Site != task.SiteID || !rec.StrictOwned {
		return "接管或归属未知"
	}
	if proof.Duty != "released" && (task.SiteHRActive || rec.SiteHRActive || rec.HitAndRun == nil || *rec.HitAndRun) {
		return "考核未解除"
	}
	if len(lt.Tags) != 1 || lt.Tags[0] != taskTag || lt.Category != task.QbCategory || tagsExcluded(lt.Tags, task.DeleteExceptTags) {
		return "共享或排除标签"
	}
	if lt.Progress < 1 {
		return "未完成或活跃"
	}
	state := strings.TrimSpace(lt.RawState)
	if state == "" {
		state = strings.TrimSpace(lt.State)
	}
	switch state {
	case "stalledUP", "stoppedUP", "pausedUP":
	default:
		return "未完成或活跃"
	}
	if lt.UpSpeed != 0 || !(lt.CompletionOn > 0 && lt.CompletionOn <= now-86400) {
		return "新种或正在上传"
	}
	if !(lt.LastActivity > 0 && lt.LastActivity <= now-3600) {
		return "近期活跃或活动时间未知"
	}
	at, count := uploadBaseline(rec, now)
	if at <= 0 || now-at < 900 || now-at > 86400 {
		return "缺少近期上传快照"
	}
	if count < 0 || count > rec.Uploaded || rec.Uploaded > lt.Uploaded {
		return "上传计数不可比"
	}
	if lt.TotalSize <= 0 || lt.TotalSize != rec.Size {
		return "下载器体积与托管记录不一致"
	}
	if !isBridgeContentWithinSavePath(task.SavePath, lt.ContentPath) {
		return "文件路径不在任务保存目录下或无法核对"
	}
	return ""
}

type reclaimCandidate struct {
	Hash string  `json:"hash"`
	Size int64   `json:"size"`
	Rate float64 `json:"rate"`
}

func planReclaim(
	task *TaskConfig,
	taskTag string,
	records map[string]*TorrentRecord,
	live map[string]liveTorrent,
	evidence map[string]ReclaimEvidence,
	deficit int64,
	now int64,
	protected map[string]bool,
	getFiles func(hash string) ([]pluginsdk.DownloaderFileItem, error),
) map[string]any {
	result := map[string]any{
		"deficit":        deficit,
		"selected":       []reclaimCandidate{},
		"protected":      map[string]string{},
		"freed":          int64(0),
		"inode_verified": false,
		"sandbox_notice": sandboxInodeNotice,
	}
	if deficit <= 0 {
		result["reason"] = "容量充足"
		return result
	}
	keys := make([]string, 0, len(records))
	for k := range records {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	protectedOut := result["protected"].(map[string]string)
	candidates := map[string]*TorrentRecord{}
	for _, key := range keys {
		rec := records[key]
		if rec == nil || rec.Deleted {
			continue
		}
		if protected[key] {
			protectedOut[key] = "其他任务仍保护或归属未知"
			continue
		}
		var proof *ReclaimEvidence
		if ev, ok := evidence[key]; ok {
			cp := ev
			proof = &cp
		}
		if reason := protectionReason(task, taskTag, rec, live[key], proof, now); reason != "" {
			protectedOut[key] = reason
		} else {
			candidates[key] = rec
		}
	}
	shared := map[string]bool{}
	if len(candidates) > 0 {
		shared = sharedCandidates(live, getFiles, candidates)
	}
	eligible := make([]reclaimCandidate, 0, len(candidates))
	for _, key := range keys {
		rec := candidates[key]
		if rec == nil {
			continue
		}
		if shared[key] {
			protectedOut[key] = "文件路径共享或桥接清单无法核对"
			continue
		}
		lt := live[key]
		at, count := uploadBaseline(rec, now)
		if rec.Size <= 0 || now-at <= 0 {
			protectedOut[key] = "缺少近期上传快照"
			continue
		}
		rate := float64(lt.Uploaded-count) / float64(rec.Size) / float64(now-at)
		eligible = append(eligible, reclaimCandidate{Hash: key, Size: rec.Size, Rate: rate})
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		if eligible[i].Rate != eligible[j].Rate {
			return eligible[i].Rate < eligible[j].Rate
		}
		if eligible[i].Size != eligible[j].Size {
			return eligible[i].Size < eligible[j].Size
		}
		return eligible[i].Hash < eligible[j].Hash
	})
	selected := make([]reclaimCandidate, 0, len(eligible))
	var freed int64
	for _, row := range eligible {
		selected = append(selected, row)
		freed += row.Size
		if freed >= deficit {
			break
		}
	}
	if freed < deficit {
		result["selected"] = []reclaimCandidate{}
		result["freed"] = int64(0)
		result["reason"] = "合格容量不足"
		return result
	}
	for i := len(selected) - 1; i >= 0; i-- {
		if freed-selected[i].Size >= deficit {
			freed -= selected[i].Size
			selected = append(selected[:i], selected[i+1:]...)
		}
	}
	result["selected"] = selected
	result["freed"] = freed
	result["reason"] = "仅预演"
	return result
}

// ---------- 预演入口 ----------

func (p *BrushFlowPlugin) handleTaskPreview(ctx context.Context, id string, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	host := p.hostSnapshot()
	if host == nil {
		return pluginsdk.Fail("宿主未连接")
	}
	p.mu.Lock()
	var task *TaskConfig
	if p.state != nil {
		if t := findTaskLocked(p.state, id); t != nil {
			cp := *t
			task = &cp
		}
	}
	p.mu.Unlock()
	if task == nil {
		return pluginsdk.Fail("刷流任务不存在")
	}
	if !task.StrictAdmission {
		return pluginsdk.Fail("请指定严格准入任务")
	}
	pl, err := parseReclaimPreview(req.Body)
	if err != nil {
		return pluginsdk.Fail("预演请求无效: " + err.Error())
	}
	var data any
	func() {
		defer func() {
			if r := recover(); r != nil {
				data = nil
			}
		}()
		data = p.previewReclaim(ctx, host, task, pl)
	}()
	if data == nil {
		return pluginsdk.Fail("预演证据无法核对")
	}
	return pluginsdk.OK(data, "预演完成")
}

func (p *BrushFlowPlugin) previewProtected(task *TaskConfig, taskTag string, live map[string]liveTorrent, siteNames map[int64]string) map[string]bool {
	protected := map[string]bool{}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return protected
	}
	for _, other := range p.state.Tasks {
		if other == nil || other.ID == task.ID || other.Downloader != task.Downloader {
			continue
		}
		rows := p.state.Torrents[other.ID]
		ownerTag := taskTagOf(other, siteNames[other.SiteID])
		for hash := range live {
			rec := rows[hash]
			if rec == nil {
				continue
			}
			var tags []string
			if lt, ok := live[hash]; ok && len(lt.Tags) == 1 && lt.Tags[0] == taskTag {
				tags = []string{taskTag}
			}
			if rec.Deleted && recordOrdinary(other, rec) && len(tags) == 1 && tags[0] == taskTag &&
				ownerTag != taskTag && !containsTag(tags, ownerTag) && !containsTag(tags, globalBrushTag) {
				continue
			}
			protected[hash] = true
		}
	}
	return protected
}

func (p *BrushFlowPlugin) previewReclaim(ctx context.Context, host *pluginsdk.HostClient, task *TaskConfig, pl *ReclaimPreview) any {
	siteName := fmt.Sprintf("站点%d", task.SiteID)
	siteNames := map[int64]string{}
	var site *pluginsdk.SiteSummary
	if sites, err := host.ListSites(ctx); err == nil {
		for i := range sites {
			if nm := strings.TrimSpace(sites[i].Name); nm != "" {
				siteNames[sites[i].ID] = nm
			}
			if sites[i].ID == task.SiteID {
				cp := sites[i]
				site = &cp
				if nm := strings.TrimSpace(sites[i].Name); nm != "" {
					siteName = nm
				}
			}
		}
	}
	if !pl.SubscriptionExcluded {
		return reclaimBlocked("未排除订阅")
	}
	// 复用严格模式订阅标题/关键词/TMDB别名集合：命中订阅内容时拦截，未命中（含无活跃订阅）时放行。
	subscribeTitles, err := p.subscribeTitles(ctx, host, true)
	if err != nil {
		return reclaimBlocked("无法核对订阅")
	}
	if len(subscribeTitles) > 0 && containsAnyFold(pl.Title, pl.Description, subscribeTitles) {
		return reclaimBlocked("命中订阅内容")
	}
	if ok, reason := p.evaluatePreviewCandidate(task, siteName, pl); !ok {
		return reclaimBlocked(reason)
	}
	if task.SiteRatioControl {
		var userData []pluginsdk.SiteUserDataItem
		if resp, uerr := host.ListSiteUserData(ctx); uerr == nil && resp != nil {
			userData = resp.Items
		}
		if ok, reason, _ := evaluateSiteRatio(task, site, userData, time.Now()); !ok {
			return reclaimBlocked(reason)
		}
	}
	live := map[string]liveTorrent{}
	if reason, _ := p.strictInventory(ctx, host, task, "", live); reason != "" {
		return reclaimBlocked(reason)
	}
	localSize, globalSize := p.seedingSizes(task.ID)
	p.mu.Lock()
	records := make(map[string]*TorrentRecord, len(p.state.Torrents[task.ID]))
	for k, v := range p.state.Torrents[task.ID] {
		if v != nil {
			cp := *v
			records[k] = &cp
		}
	}
	settings := p.state.Settings
	p.mu.Unlock()

	deficit := int64(0)
	if settings.GlobalDiskSize != nil {
		limit := int64(*settings.GlobalDiskSize * 1024 * 1024 * 1024)
		if d := globalSize + pl.Size - limit; d > deficit {
			deficit = d
		}
	}
	if task.DiskSize != nil {
		limit := int64(*task.DiskSize * 1024 * 1024 * 1024)
		if d := localSize + pl.Size - limit; d > deficit {
			deficit = d
		}
	}
	taskTag := taskTagOf(task, siteName)
	protected := p.previewProtected(task, taskTag, live, siteNames)
	supportsFiles := p.hasHostFeature(ctx, host, pluginsdk.HostFeatureDownloaderFiles)
	getFiles := func(hash string) ([]pluginsdk.DownloaderFileItem, error) {
		if !supportsFiles {
			return nil, errReclaimProof
		}
		resp, ferr := host.ListDownloaderFiles(ctx, task.Downloader, hash)
		if ferr != nil || resp == nil {
			return nil, errReclaimProof
		}
		return resp.Files, nil
	}
	return planReclaim(task, taskTag, records, live, pl.Evidence, deficit, time.Now().Unix(), protected, getFiles)
}
