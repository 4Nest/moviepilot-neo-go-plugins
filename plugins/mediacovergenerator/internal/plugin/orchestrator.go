package plugin

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/media"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/render"
)

// TaskState describes the current or last background cover generation job.
// Includes both #12 and #13 field names so the Workshop UI can read seamlessly.
type TaskState struct {
	Running         bool   `json:"running"`
	JobID           string `json:"job_id,omitempty"`
	Trigger         string `json:"trigger,omitempty"`
	Total           int    `json:"total"`
	Completed       int    `json:"completed"`
	Done            int    `json:"done"`
	Succeeded       int    `json:"succeeded"`
	Failed          int    `json:"failed"`
	Skipped         int    `json:"skipped"`
	Current         string `json:"current,omitempty"`
	CurrentLibrary  string `json:"current_library,omitempty"`
	Library         string `json:"library,omitempty"`
	Message         string `json:"message,omitempty"`
	StartedAt       string `json:"started_at,omitempty"`
	FinishedAt      string `json:"finished_at,omitempty"`
	LastError       string `json:"last_error,omitempty"`
	CancelRequested bool   `json:"cancel_requested,omitempty"`
}

// LivePreviewRequest describes parameters for on-the-fly typography/style preview rendering.
type LivePreviewRequest struct {
	StyleID         string  `json:"style_id"`
	Style           string  `json:"style"`
	Title           string  `json:"title"`
	Subtitle        string  `json:"subtitle"`
	TitleColor      string  `json:"title_color"`
	ColorHex        string  `json:"color_hex"`
	Resolution      string  `json:"resolution"`
	BlurSize        *int    `json:"blur_size"`
	ColorRatio      *float64 `json:"color_ratio"`
	BGColorMode     string  `json:"bg_color_mode"`
	CustomBGColor   string  `json:"custom_bg_color"`
	TitleScale      *float64 `json:"title_scale"`
	ZHFont          string  `json:"zh_font"`
	ENFont          string  `json:"en_font"`
	ZHFontPreset    string  `json:"zh_font_preset"`
	ENFontPreset    string  `json:"en_font_preset"`
	ZHFontCustom    string  `json:"zh_font_custom"`
	ENFontCustom    string  `json:"en_font_custom"`
	ZHFontSize      *int    `json:"zh_font_size"`
	ENFontSize      *int    `json:"en_font_size"`
	ZHFontOffset    *int    `json:"zh_font_offset"`
	TitleSpacing    *int    `json:"title_spacing"`
	ENLineSpacing   *int    `json:"en_line_spacing"`
	ZHLetterSpacing *int    `json:"zh_letter_spacing"`
	ENLetterSpacing *int    `json:"en_letter_spacing"`
	LibraryKey      string  `json:"library_key"`
	Library         string  `json:"library"`
}

// TaskSnapshot returns a thread-safe snapshot of current task progress.
func (p *Plugin) TaskSnapshot() TaskState {
	p.taskMu.Lock()
	defer p.taskMu.Unlock()
	return p.task
}

// StopTask requests cancellation of the active cover generation task.
func (p *Plugin) StopTask() TaskState {
	p.taskMu.Lock()
	defer p.taskMu.Unlock()
	if p.task.Running && p.taskCancel != nil {
		p.task.CancelRequested = true
		p.task.Message = "正在停止任务..."
		p.taskCancel()
	}
	return p.task
}

// StartGenerateJob starts an asynchronous generation job unless one is already running.
func (p *Plugin) StartGenerateJob(trigger string, targetKeys []string, force bool) (TaskState, error) {
	ctx, jobState, err := p.claimTaskSlot(p.lifecycleContext(), trigger)
	if err != nil {
		return jobState, err
	}
	go func() {
		defer p.releaseTaskCancel()
		_ = p.executeGenerateJob(ctx, trigger, targetKeys, force)
	}()
	return jobState, nil
}

// RunGenerateSync executes a generation job synchronously and returns the final TaskState.
func (p *Plugin) RunGenerateSync(ctx context.Context, trigger string, targetKeys []string, force bool) (TaskState, error) {
	jobCtx, jobState, err := p.claimTaskSlot(ctx, trigger)
	if err != nil {
		return jobState, err
	}
	defer p.releaseTaskCancel()
	runErr := p.executeGenerateJob(jobCtx, trigger, targetKeys, force)
	return p.TaskSnapshot(), runErr
}

func (p *Plugin) claimTaskSlot(parent context.Context, trigger string) (context.Context, TaskState, error) {
	if parent == nil {
		parent = context.Background()
	}
	p.taskMu.Lock()
	defer p.taskMu.Unlock()
	if p.task.Running {
		return nil, p.task, errors.New("已有封面生成任务正在运行，请等待完成或先停止")
	}
	jobCtx, cancel := context.WithCancel(parent)
	now := time.Now().UTC()
	p.taskCancel = cancel
	p.task = TaskState{
		Running:   true,
		JobID:     fmt.Sprintf("job_%d", now.UnixNano()),
		Trigger:   trigger,
		Message:   "正在发现媒体库...",
		StartedAt: now.Format(time.RFC3339),
	}
	return jobCtx, p.task, nil
}

func (p *Plugin) releaseTaskCancel() {
	p.taskMu.Lock()
	if p.taskCancel != nil {
		p.taskCancel()
		p.taskCancel = nil
	}
	p.taskMu.Unlock()
}

func (p *Plugin) executeGenerateJob(ctx context.Context, trigger string, targetKeys []string, force bool) error {
	cfg := p.getConfig()
	svc := p.getMediaService()
	engine := p.getEngine()

	finish := func(msg, lastErr string) {
		p.taskMu.Lock()
		p.task.Running = false
		p.task.Current = ""
		p.task.CurrentLibrary = ""
		p.task.Library = ""
		p.task.Message = msg
		if lastErr != "" {
			p.task.LastError = lastErr
		}
		p.task.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		p.taskMu.Unlock()
	}

	if svc == nil || engine == nil {
		err := errors.New("插件渲染或媒体服务未初始化")
		finish("生成失败", err.Error())
		return err
	}

	_, libs, err := svc.DiscoverServersAndLibraries(ctx, cfg.SelectedServers, cfg.IncludeLibraries)
	if err != nil {
		finish("发现媒体库失败", err.Error())
		return err
	}

	targets := filterTargetLibraries(libs, targetKeys)
	if len(targets) == 0 {
		finish("没有可处理的媒体库", "")
		return nil
	}

	p.taskMu.Lock()
	p.task.Total = len(targets)
	p.task.Message = fmt.Sprintf("准备生成 %d 个媒体库封面", len(targets))
	p.taskMu.Unlock()

	var firstErr error
	for _, lib := range targets {
		if ctx.Err() != nil {
			finish("任务已取消", ctx.Err().Error())
			return ctx.Err()
		}
		p.taskMu.Lock()
		p.task.Current = lib.Name
		p.task.CurrentLibrary = lib.Name
		p.task.Library = lib.Key
		p.task.Message = fmt.Sprintf("正在生成：%s", lib.Name)
		p.taskMu.Unlock()

		// Re-read config snapshot per library without holding cfgMu during I/O or render.
		curCfg := p.getConfig()
		ov := curCfg.LibraryOverrides[lib.Key]
		if ov.Locked && !force {
			p.recordLibResult(lib.Key, LibraryRunStatus{
				LastStatus:  "skipped",
				LastUpdated: time.Now().UTC().Format(time.RFC3339),
			})
			p.incrementTaskProgress(false, false, true, "")
			continue
		}

		resFile, styleID, genErr := p.generateSingleLibrary(ctx, curCfg, lib, ov)
		nowStr := time.Now().UTC().Format(time.RFC3339)
		if genErr != nil {
			if firstErr == nil {
				firstErr = genErr
			}
			p.recordLibResult(lib.Key, LibraryRunStatus{
				LastStatus:  "error",
				LastError:   genErr.Error(),
				LastUpdated: nowStr,
				LastStyleID: styleID,
			})
			p.incrementTaskProgress(false, true, false, genErr.Error())
			continue
		}
		p.recordLibResult(lib.Key, LibraryRunStatus{
			LastStatus:  "ok",
			LastUpdated: nowStr,
			LastStyleID: styleID,
			LastFile:    resFile,
		})
		p.incrementTaskProgress(true, false, false, "")
	}

	snap := p.TaskSnapshot()
	summary := fmt.Sprintf("完成：%d 成功，%d 失败，%d 跳过", snap.Succeeded, snap.Failed, snap.Skipped)
	lastErr := ""
	if firstErr != nil {
		lastErr = firstErr.Error()
	}
	finish(summary, lastErr)
	p.saveLibraryStatusesAsync()

	if cfg.Notify && (snap.Succeeded > 0 || snap.Failed > 0) {
		p.sendSummaryNotification(ctx, p.TaskSnapshot())
	}
	return firstErr
}

func (p *Plugin) generateSingleLibrary(ctx context.Context, cfg config.Config, lib media.DiscoveredLibrary, ov config.LibraryOverride) (savedFile string, styleID string, err error) {
	svc := p.getMediaService()
	engine := p.getEngine()

	styleID, animated := resolveEffectiveStyle(cfg, ov)
	spec, ok := render.LookupStyle(styleID)
	if !ok {
		spec, _ = render.LookupStyle("static_1")
		styleID = render.NormalizeStyleID("static_1", animated)
	}

	slots := spec.Slots
	if animated && cfg.AnimationImageCount > slots && cfg.AnimationImageCount <= 12 {
		// Keep within style slot expectations while respecting user's cap.
		if slots < 4 {
			slots = 4
		}
	}

	mat, matErr := svc.FetchLibraryMaterials(ctx, media.MaterialRequest{
		Library:       lib,
		DesiredAspect: spec.Aspect,
		Slots:         slots,
		SortBy:        cfg.SortBy,
		UsePrimary:    cfg.UsePrimary,
		Resolution:    cfg.Resolution,
		Animated:      animated,
		CustomDir:     cfg.CustomDir,
		Override:      ov,
	})
	if matErr != nil {
		return "", styleID, matErr
	}

	title, subtitle, colorHex := config.ResolveLibraryTitle(lib.Name, lib.CollectionType, &ov)
	zhFont, enFont, fbFont := svc.Fonts().ResolveFonts(cfg.ZHFontPreset, cfg.ENFontPreset, cfg.ZHFontCustom, cfg.ENFontCustom)

	bgMode := cfg.BGColorMode
	customBG := cfg.CustomBGColor
	if ov.BGColor != "" {
		bgMode = "custom"
		customBG = ov.BGColor
	}

	renderReq := render.RenderRequest{
		StyleID:     styleID,
		Animated:    animated,
		Title:       title,
		Subtitle:    subtitle,
		Resolution:  cfg.Resolution,
		BlurSize:    cfg.BlurSize,
		ColorRatio:  cfg.ColorRatio,
		BGColorMode: bgMode,
		CustomBG:    customBG,
		Images:      mat.Images,
		AltImages:   mat.AltImages,
		Typography: render.TypographyConfig{
			ZHFontPath:       zhFont,
			ENFontPath:       enFont,
			FallbackFontPath: fbFont,
			TitleScale:       cfg.TitleScale,
			ZHFontSize:       cfg.ZHFontSize,
			ENFontSize:       cfg.ENFontSize,
			ZHFontOffset:     cfg.ZHFontOffset,
			TitleSpacing:     cfg.TitleSpacing,
			ENLineSpacing:    cfg.ENLineSpacing,
			ZHLetterSpacing:  cfg.ZHLetterSpacing,
			ENLetterSpacing:  cfg.ENLetterSpacing,
			ColorHex:         colorHex,
		},
		Motion: render.MotionConfig{
			Format:       cfg.AnimationFormat,
			Resolution:   cfg.AnimationResolution,
			DurationSec:  cfg.AnimationDuration,
			FPS:          cfg.AnimationFPS,
			ReduceColors: cfg.AnimationReduceColors,
		},
		FFmpegPath: p.getFFmpegPath(),
	}

	res, err := engine.Render(ctx, renderReq)
	if err != nil {
		return "", styleID, fmt.Errorf("渲染 %s 失败: %w", lib.Name, err)
	}

	// Upload cover to Emby/Jellyfin with verified real MIME.
	if _, err := svc.UploadCover(ctx, lib.ServerID, lib.LibraryID, res.Data, res.ContentType); err != nil {
		return "", styleID, fmt.Errorf("上传 %s 封面失败: %w", lib.Name, err)
	}

	// Save into history if enabled.
	if cfg.SaveRecentCovers && svc.Storage() != nil {
		entry, saveErr := svc.Storage().SaveCover(media.HistoryEntry{
			LibraryKey:  lib.Key,
			LibraryName: lib.Name,
			ServerID:    lib.ServerID,
			LibraryID:   lib.LibraryID,
			StyleID:     styleID,
			Animated:    res.Animated,
			Format:      strings.TrimPrefix(res.Extension, "."),
			ContentType: res.ContentType,
			Width:       res.Width,
			Height:      res.Height,
		}, res.Data, cfg.CoversHistoryLimitPerLibrary, cfg.MaxCacheMB)
		if saveErr == nil {
			savedFile = entry.File
		}
	}
	return savedFile, styleID, nil
}

// AssignStylesSequential distributes styles 01..16 sequentially across discovered libraries.
func (p *Plugin) AssignStylesSequential(ctx context.Context, animated *bool, targetKeys []string, generate bool) (config.Config, TaskState, error) {
	cfg := p.getConfig()
	svc := p.getMediaService()
	_, libs, err := svc.DiscoverServersAndLibraries(ctx, cfg.SelectedServers, cfg.IncludeLibraries)
	if err != nil {
		return cfg, p.TaskSnapshot(), err
	}
	targets := filterTargetLibraries(libs, targetKeys)
	useAnim := cfg.CoverStyleVariant == "animated"
	if animated != nil {
		useAnim = *animated
	}
	for idx, lib := range targets {
		ov := cfg.LibraryOverrides[lib.Key]
		if ov.Locked {
			continue
		}
		styleNum := (idx % config.MaxStyleNumber) + 1
		if useAnim {
			ov.StyleID = fmt.Sprintf("animated_%d", styleNum)
		} else {
			ov.StyleID = fmt.Sprintf("static_%d", styleNum)
		}
		ov.Normalize()
		cfg.LibraryOverrides[lib.Key] = ov
	}
	if err := p.saveConfig(ctx, cfg); err != nil {
		return cfg, p.TaskSnapshot(), err
	}
	if generate {
		st, err := p.StartGenerateJob("assign_styles", targetKeys, false)
		return cfg, st, err
	}
	return cfg, p.TaskSnapshot(), nil
}

// RotateStyles advances each unlocked library to the next style in its rotation pool.
func (p *Plugin) RotateStyles(ctx context.Context, targetKeys []string, poolOverride []int, generate bool) (map[string]string, TaskState, error) {
	cfg := p.getConfig()
	svc := p.getMediaService()
	_, libs, err := svc.DiscoverServersAndLibraries(ctx, cfg.SelectedServers, cfg.IncludeLibraries)
	if err != nil {
		return nil, p.TaskSnapshot(), err
	}
	targets := filterTargetLibraries(libs, targetKeys)
	globalPool := config.NormalizeStylePool(poolOverride)
	if len(globalPool) == 0 {
		globalPool = config.NormalizeStylePool(cfg.RotateStyles)
	}
	if len(globalPool) == 0 {
		globalPool = config.AllStyleNumbers()
	}

	rotated := make(map[string]string, len(targets))
	var regenKeys []string
	for _, lib := range targets {
		ov := cfg.LibraryOverrides[lib.Key]
		if ov.Locked {
			continue
		}
		pool := ov.RotateStyles
		if len(pool) == 0 {
			pool = globalPool
		}
		curStyle, curAnim := resolveEffectiveStyle(cfg, ov)
		curNum := config.StyleNumber(curStyle)
		nextNum := pool[0]
		for i, n := range pool {
			if n == curNum {
				nextNum = pool[(i+1)%len(pool)]
				break
			}
		}
		if curAnim {
			ov.StyleID = fmt.Sprintf("animated_%d", nextNum)
		} else {
			ov.StyleID = fmt.Sprintf("static_%d", nextNum)
		}
		ov.Normalize()
		cfg.LibraryOverrides[lib.Key] = ov
		rotated[lib.Key] = ov.StyleID
		regenKeys = append(regenKeys, lib.Key)
	}

	if err := p.saveConfig(ctx, cfg); err != nil {
		return rotated, p.TaskSnapshot(), err
	}
	if generate && len(regenKeys) > 0 {
		st, err := p.StartGenerateJob("rotate_styles", regenKeys, false)
		return rotated, st, err
	}
	return rotated, p.TaskSnapshot(), nil
}

// ApplySavedCover uploads an existing saved cover file from history to a target library.
func (p *Plugin) ApplySavedCover(ctx context.Context, filename, serverID, libraryID, libraryKey string) error {
	svc := p.getMediaService()
	if svc == nil || svc.Storage() == nil {
		return errors.New("存储服务未初始化")
	}
	data, ct, err := svc.Storage().ReadSavedCover(filename)
	if err != nil {
		return fmt.Errorf("读取历史封面失败: %w", err)
	}
	if libraryKey != "" && (serverID == "" || libraryID == "") {
		if s, l, ok := config.ParseLibraryKey(libraryKey); ok {
			serverID, libraryID = s, l
		}
	}
	if serverID == "" || libraryID == "" {
		if entry, ok := svc.Storage().FindHistoryEntry(filename); ok {
			serverID = entry.ServerID
			libraryID = entry.LibraryID
		}
	}
	if serverID == "" || libraryID == "" {
		return errors.New("无法确定目标媒体库，请提供 library_key 或 server_id/library_id")
	}
	_, err = svc.UploadCover(ctx, serverID, libraryID, data, ct)
	return err
}

// RenderLivePreview renders a fast static JPEG preview for the Workshop WYSIWYG editor.
func (p *Plugin) RenderLivePreview(ctx context.Context, req LivePreviewRequest) (*render.RenderResult, error) {
	cfg := p.getConfig()
	svc := p.getMediaService()
	engine := p.getEngine()

	rawStyle := strings.TrimSpace(req.StyleID)
	if rawStyle == "" {
		rawStyle = strings.TrimSpace(req.Style)
	}
	if rawStyle == "" {
		rawStyle = cfg.CoverStyleBase
	}
	_, baseID, _, ok := config.ParseStyleID(rawStyle, false)
	if !ok {
		baseID = cfg.CoverStyleBase
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "精选电影"
	}
	subtitle := strings.TrimSpace(req.Subtitle)
	if subtitle == "" {
		subtitle = config.LookupBuiltinSubtitle(title, "movies")
	}
	colorHex := config.NormalizeHexColor(req.TitleColor)
	if colorHex == "" {
		colorHex = config.NormalizeHexColor(req.ColorHex)
	}

	zhPreset := firstNonEmpty(req.ZHFontPreset, req.ZHFont, cfg.ZHFontPreset)
	enPreset := firstNonEmpty(req.ENFontPreset, req.ENFont, cfg.ENFontPreset)
	zhCustom := firstNonEmpty(req.ZHFontCustom, cfg.ZHFontCustom)
	enCustom := firstNonEmpty(req.ENFontCustom, cfg.ENFontCustom)
	zhPath, enPath, fbPath := svc.Fonts().ResolveFonts(zhPreset, enPreset, zhCustom, enCustom)

	blur := cfg.BlurSize
	if req.BlurSize != nil {
		blur = *req.BlurSize
	}
	colorRatio := cfg.ColorRatio
	if req.ColorRatio != nil {
		colorRatio = *req.ColorRatio
	}
	titleScale := cfg.TitleScale
	if req.TitleScale != nil && *req.TitleScale > 0 {
		titleScale = *req.TitleScale
	}

	bgMode := firstNonEmpty(req.BGColorMode, cfg.BGColorMode)
	customBG := config.NormalizeHexColor(firstNonEmpty(req.CustomBGColor, cfg.CustomBGColor))

	// Gather lightweight sample images: try target library's uploaded materials or bundled static examples.
	libKey := firstNonEmpty(req.LibraryKey, req.Library)
	sampleImages := p.loadPreviewSampleImages(ctx, libKey)

	renderReq := render.RenderRequest{
		StyleID:     baseID,
		Animated:    false,
		Title:       title,
		Subtitle:    subtitle,
		Resolution:  "480p",
		BlurSize:    blur,
		ColorRatio:  colorRatio,
		BGColorMode: bgMode,
		CustomBG:    customBG,
		Images:      sampleImages,
		Typography: render.TypographyConfig{
			ZHFontPath:       zhPath,
			ENFontPath:       enPath,
			FallbackFontPath: fbPath,
			TitleScale:       titleScale,
			ZHFontSize:       intPtrOr(req.ZHFontSize, cfg.ZHFontSize),
			ENFontSize:       intPtrOr(req.ENFontSize, cfg.ENFontSize),
			ZHFontOffset:     intPtrOr(req.ZHFontOffset, cfg.ZHFontOffset),
			TitleSpacing:     intPtrOr(req.TitleSpacing, cfg.TitleSpacing),
			ENLineSpacing:    intPtrOr(req.ENLineSpacing, cfg.ENLineSpacing),
			ZHLetterSpacing:  intPtrOr(req.ZHLetterSpacing, cfg.ZHLetterSpacing),
			ENLetterSpacing:  intPtrOr(req.ENLetterSpacing, cfg.ENLetterSpacing),
			ColorHex:         colorHex,
		},
		FFmpegPath: p.getFFmpegPath(),
	}
	return engine.RenderLivePreview(ctx, renderReq)
}

func (p *Plugin) loadPreviewSampleImages(ctx context.Context, libraryKey string) []image.Image {
	svc := p.getMediaService()
	var imgs []image.Image

	// 1. If a specific library has uploaded custom materials, use up to 6 of them.
	if libraryKey != "" && svc != nil && svc.Storage() != nil {
		for _, path := range svc.Storage().ListMaterialPaths(libraryKey) {
			if len(imgs) >= 6 {
				break
			}
			if raw, err := os.ReadFile(path); err == nil {
				if img, decErr := media.DecodeImage(raw); decErr == nil {
					imgs = append(imgs, img)
				}
			}
		}
		if len(imgs) > 0 {
			return imgs
		}
	}

	// 2. If a library key is provided and host is ready, grab up to 4 fast thumbnails (max_width=480).
	if libraryKey != "" && svc != nil {
		if serverID, libID, ok := config.ParseLibraryKey(libraryKey); ok {
			pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			if resp, err := svc.ListLibraryItems(pctx, serverID, libID, "", "Random", "", 0, 6); err == nil {
				for _, it := range resp.Items {
					if len(imgs) >= 4 {
						break
					}
					imgResp, err := svc.FetchItemImage(pctx, serverID, it.ID, "Primary", it.PrimaryTag, 480)
					if err == nil && imgResp != nil {
						if img, decErr := media.DecodeImage(imgResp.Data); decErr == nil {
							imgs = append(imgs, img)
						}
					}
				}
				if len(imgs) > 0 {
					return imgs
				}
			}
		}
	}

	// 3. Fallback to clean-room procedural studio artwork plates so preview ALWAYS has vibrant imagery.
	return cleanRoomSampleImages("mixed", 0)
}

// saveConfig validates, updates in-memory config, and persists to Neo Host WITHOUT holding cfgMu during RPC.
func (p *Plugin) saveConfig(ctx context.Context, cfg config.Config) error {
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return err
	}
	host := p.getHost()
	if host != nil {
		if err := host.ConfigSave(ctx, cfg.ToMap()); err != nil {
			return err
		}
	}
	p.setConfigInMemory(cfg)
	return nil
}

func (p *Plugin) recordLibResult(libraryKey string, st LibraryRunStatus) {
	p.taskMu.Lock()
	p.libStatus[libraryKey] = st
	p.taskMu.Unlock()
}

func (p *Plugin) incrementTaskProgress(ok, failed, skipped bool, errMsg string) {
	p.taskMu.Lock()
	p.task.Completed++
	p.task.Done = p.task.Completed
	if ok {
		p.task.Succeeded++
	}
	if failed {
		p.task.Failed++
		if errMsg != "" {
			p.task.LastError = errMsg
		}
	}
	if skipped {
		p.task.Skipped++
	}
	p.taskMu.Unlock()
}

func (p *Plugin) sendSummaryNotification(ctx context.Context, st TaskState) {
	host := p.getHost()
	if host == nil {
		return
	}
	nctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	_, _ = host.SendMessage(nctx, pluginsdk.NotifyMessageRequest{
		MType: "Plugin",
		Title: "动态封面工坊 · 生成完成",
		Text:  fmt.Sprintf("触发方式：%s\n总计：%d 个媒体库\n成功：%d | 失败：%d | 跳过：%d", st.Trigger, st.Total, st.Succeeded, st.Failed, st.Skipped),
	})
}

func resolveEffectiveStyle(cfg config.Config, ov config.LibraryOverride) (styleID string, animated bool) {
	defaultAnim := cfg.CoverStyleVariant == "animated"
	if ov.StyleID != "" {
		if norm, _, anim, ok := config.ParseStyleID(ov.StyleID, defaultAnim); ok {
			return norm, anim
		}
	}
	norm, _, anim, ok := config.ParseStyleID(cfg.CoverStyle, defaultAnim)
	if !ok {
		return "animated_1", true
	}
	return norm, anim
}

func filterTargetLibraries(all []media.DiscoveredLibrary, targetKeys []string) []media.DiscoveredLibrary {
	if len(targetKeys) == 0 {
		return all
	}
	want := make(map[string]bool, len(targetKeys))
	for _, k := range targetKeys {
		if t := strings.TrimSpace(k); t != "" {
			want[t] = true
			want[strings.ToLower(t)] = true
		}
	}
	var out []media.DiscoveredLibrary
	for _, lib := range all {
		if want[lib.Key] || want[lib.LibraryID] || want[lib.Name] || want[strings.ToLower(lib.Name)] {
			out = append(out, lib)
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func intPtrOr(ptr *int, fallback int) int {
	if ptr != nil {
		return *ptr
	}
	return fallback
}
