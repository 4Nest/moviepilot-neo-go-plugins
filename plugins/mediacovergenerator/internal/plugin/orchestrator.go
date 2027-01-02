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

var (
	errJobBusy              = errors.New("已有封面生成任务正在运行，请等待完成或先停止")
	errInvalidTargetLibrary = errors.New("目标媒体库无效")
)

// TaskState describes the current or last background cover generation job.
// Includes both #12 and #13 field names so the Workshop UI can read seamlessly.
type TaskState struct {
	Running         bool     `json:"running"`
	JobID           string   `json:"job_id,omitempty"`
	Trigger         string   `json:"trigger,omitempty"`
	Total           int      `json:"total"`
	Completed       int      `json:"completed"`
	Done            int      `json:"done"`
	Succeeded       int      `json:"succeeded"`
	Failed          int      `json:"failed"`
	Skipped         int      `json:"skipped"`
	Current         string   `json:"current,omitempty"`
	CurrentLibrary  string   `json:"current_library,omitempty"`
	Library         string   `json:"library,omitempty"`
	Message         string   `json:"message,omitempty"`
	StartedAt       string   `json:"started_at,omitempty"`
	FinishedAt      string   `json:"finished_at,omitempty"`
	LastError       string   `json:"last_error,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
	CancelRequested bool     `json:"cancel_requested,omitempty"`
}

// LivePreviewRequest describes parameters for on-the-fly typography/style preview rendering.
type LivePreviewRequest struct {
	StyleID         string   `json:"style_id"`
	Style           string   `json:"style"`
	Title           string   `json:"title"`
	Subtitle        string   `json:"subtitle"`
	TitleColor      string   `json:"title_color"`
	ColorHex        string   `json:"color_hex"`
	Resolution      string   `json:"resolution"`
	BlurSize        *int     `json:"blur_size"`
	ColorRatio      *float64 `json:"color_ratio"`
	BGColorMode     string   `json:"bg_color_mode"`
	CustomBGColor   string   `json:"custom_bg_color"`
	TitleScale      *float64 `json:"title_scale"`
	ZHFont          string   `json:"zh_font"`
	ENFont          string   `json:"en_font"`
	ZHFontPreset    string   `json:"zh_font_preset"`
	ENFontPreset    string   `json:"en_font_preset"`
	ZHFontCustom    string   `json:"zh_font_custom"`
	ENFontCustom    string   `json:"en_font_custom"`
	ZHFontSize      *int     `json:"zh_font_size"`
	ENFontSize      *int     `json:"en_font_size"`
	ZHFontOffset    *int     `json:"zh_font_offset"`
	TitleSpacing    *int     `json:"title_spacing"`
	ENLineSpacing   *int     `json:"en_line_spacing"`
	ZHLetterSpacing *int     `json:"zh_letter_spacing"`
	ENLetterSpacing *int     `json:"en_letter_spacing"`
	LibraryKey      string   `json:"library_key"`
	Library         string   `json:"library"`
}

func cloneTaskState(st TaskState) TaskState {
	if len(st.Warnings) > 0 {
		st.Warnings = append([]string(nil), st.Warnings...)
	}
	return st
}

// TaskSnapshot returns a thread-safe snapshot of current task progress.
func (p *Plugin) TaskSnapshot() TaskState {
	p.taskMu.Lock()
	defer p.taskMu.Unlock()
	return cloneTaskState(p.task)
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
	return cloneTaskState(p.task)
}

// StartGenerateJob starts an asynchronous generation job unless one is already running.
func (p *Plugin) StartGenerateJob(trigger string, targetKeys []string, force bool) (TaskState, error) {
	if err := p.requireArtworkWriteCapability(); err != nil {
		return p.TaskSnapshot(), err
	}
	ctx, jobID, jobState, err := p.claimTaskSlot(p.lifecycleContext(), trigger)
	if err != nil {
		return jobState, err
	}
	keysCopy := append([]string(nil), targetKeys...)
	go func() {
		_, _ = p.executeGenerateJob(ctx, jobID, trigger, keysCopy, force)
	}()
	return jobState, nil
}

// RunGenerateSync executes a generation job synchronously and returns the final TaskState of this job.
func (p *Plugin) RunGenerateSync(ctx context.Context, trigger string, targetKeys []string, force bool) (TaskState, error) {
	if err := p.requireArtworkWriteCapability(); err != nil {
		return p.TaskSnapshot(), err
	}
	jobCtx, jobID, jobState, err := p.claimTaskSlot(ctx, trigger)
	if err != nil {
		return jobState, err
	}
	return p.executeGenerateJob(jobCtx, jobID, trigger, targetKeys, force)
}

func (p *Plugin) requireArtworkWriteCapability() error {
	if !p.getHostCapabilities().MediaServerArtworkWrite {
		return errors.New("当前宿主版本不支持媒体库封面写入（缺少 mediaserver.library_artwork_write.v1），请升级 MoviePilot-Neo 核心")
	}
	return nil
}

func (p *Plugin) claimTaskSlot(parent context.Context, trigger string) (context.Context, string, TaskState, error) {
	if parent == nil {
		parent = context.Background()
	}
	p.taskMu.Lock()
	defer p.taskMu.Unlock()
	if p.task.Running {
		return nil, "", cloneTaskState(p.task), errJobBusy
	}
	jobCtx, cancel := context.WithCancel(parent)
	now := time.Now().UTC()
	p.taskSeq++
	jobID := fmt.Sprintf("job_%d_%d", now.UnixNano(), p.taskSeq)
	p.taskCancel = cancel
	p.taskJobID = jobID
	p.task = TaskState{
		Running:   true,
		JobID:     jobID,
		Trigger:   trigger,
		Message:   "正在发现媒体库...",
		StartedAt: now.Format(time.RFC3339),
	}
	return jobCtx, jobID, cloneTaskState(p.task), nil
}

// finishTaskSlot atomically marks the matching job finished, releases its cancellation handle,
// and returns the finalized snapshot. Only clears p.taskCancel when p.taskJobID == jobID
// so a finishing job can NEVER cancel or disturb a successor job.
func (p *Plugin) finishTaskSlot(jobID, msg, lastErr string) TaskState {
	p.taskMu.Lock()
	defer p.taskMu.Unlock()
	if p.taskJobID != jobID {
		return cloneTaskState(p.task)
	}
	if p.taskCancel != nil {
		p.taskCancel()
		p.taskCancel = nil
	}
	p.taskJobID = ""
	p.task.Running = false
	p.task.Current = ""
	p.task.CurrentLibrary = ""
	p.task.Library = ""
	if msg != "" {
		p.task.Message = msg
	}
	if lastErr != "" {
		p.task.LastError = lastErr
	}
	p.task.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	return cloneTaskState(p.task)
}

func (p *Plugin) snapshotTaskForJob(jobID string) TaskState {
	p.taskMu.Lock()
	defer p.taskMu.Unlock()
	if p.taskJobID == jobID {
		return cloneTaskState(p.task)
	}
	return TaskState{JobID: jobID}
}

func (p *Plugin) executeGenerateJob(ctx context.Context, jobID, trigger string, targetKeys []string, force bool) (finalSnap TaskState, runErr error) {
	finalMsg := "生成已结束"
	finalErrStr := ""
	completed := false
	defer func() {
		if !completed {
			if r := recover(); r != nil {
				finalMsg = "生成异常中止"
				finalErrStr = fmt.Sprintf("panic: %v", r)
				runErr = errors.New(finalErrStr)
			}
			finalSnap = p.finishTaskSlot(jobID, finalMsg, finalErrStr)
		}
	}()

	cfg := p.getConfig()
	svc := p.getMediaService()
	engine := p.getEngine()

	if svc == nil || engine == nil {
		err := errors.New("插件渲染或媒体服务未初始化")
		finalMsg = "生成失败"
		finalErrStr = err.Error()
		completed = true
		return p.finishTaskSlot(jobID, finalMsg, finalErrStr), err
	}

	_, libs, err := svc.DiscoverServersAndLibraries(ctx, cfg.SelectedServers, cfg.IncludeLibraries)
	if err != nil {
		finalMsg = "发现媒体库失败"
		finalErrStr = err.Error()
		completed = true
		return p.finishTaskSlot(jobID, finalMsg, finalErrStr), err
	}

	targets := filterTargetLibraries(libs, targetKeys)
	if len(targets) == 0 {
		finalMsg = "没有可处理的媒体库"
		completed = true
		return p.finishTaskSlot(jobID, finalMsg, ""), nil
	}

	p.taskMu.Lock()
	if p.taskJobID == jobID {
		p.task.Total = len(targets)
		p.task.Message = fmt.Sprintf("准备生成 %d 个媒体库封面", len(targets))
	}
	p.taskMu.Unlock()

	var firstErr error
	for _, lib := range targets {
		if ctx.Err() != nil {
			finalMsg = "任务已取消"
			finalErrStr = ctx.Err().Error()
			completed = true
			return p.finishTaskSlot(jobID, finalMsg, finalErrStr), ctx.Err()
		}
		p.taskMu.Lock()
		if p.taskJobID == jobID {
			p.task.Current = lib.Name
			p.task.CurrentLibrary = lib.Name
			p.task.Library = lib.Key
			p.task.Message = fmt.Sprintf("正在生成：%s", lib.Name)
		}
		p.taskMu.Unlock()

		// Re-read config snapshot per library without holding cfgMu during I/O or render.
		curCfg := p.getConfig()
		ov := curCfg.LibraryOverrides[lib.Key]
		if ov.Locked && !force {
			p.recordLibResult(lib.Key, LibraryRunStatus{
				LastStatus:  "skipped",
				LastUpdated: time.Now().UTC().Format(time.RFC3339),
			})
			p.incrementTaskProgress(jobID, false, false, true, "", nil)
			continue
		}

		resFile, styleID, warnings, genErr := p.generateSingleLibrary(ctx, curCfg, lib, ov)
		nowStr := time.Now().UTC().Format(time.RFC3339)
		if genErr != nil {
			if firstErr == nil {
				firstErr = genErr
			}
			p.recordLibResult(lib.Key, LibraryRunStatus{
				LastStatus:  "error",
				LastError:   genErr.Error(),
				LastWarning: strings.Join(warnings, "; "),
				LastUpdated: nowStr,
				LastStyleID: styleID,
			})
			p.incrementTaskProgress(jobID, false, true, false, genErr.Error(), warnings)
			continue
		}
		p.recordLibResult(lib.Key, LibraryRunStatus{
			LastStatus:  "ok",
			LastWarning: strings.Join(warnings, "; "),
			LastUpdated: nowStr,
			LastStyleID: styleID,
			LastFile:    resFile,
		})
		p.incrementTaskProgress(jobID, true, false, false, "", warnings)
	}

	snap := p.snapshotTaskForJob(jobID)
	summary := fmt.Sprintf("完成：%d 成功，%d 失败，%d 跳过", snap.Succeeded, snap.Failed, snap.Skipped)
	if len(snap.Warnings) > 0 {
		summary += fmt.Sprintf("（%d 条警告）", len(snap.Warnings))
	}
	lastErr := ""
	if firstErr != nil {
		lastErr = firstErr.Error()
	}

	p.saveLibraryStatusesAsync()

	// Send summary notification BEFORE releasing the task slot (Running stays true until cleanup & notification finish)
	// so no successor job can start and collide with this job's cleanup or task snapshot.
	if cfg.Notify && (snap.Succeeded > 0 || snap.Failed > 0) {
		snap.Message = summary
		snap.LastError = lastErr
		p.sendSummaryNotification(ctx, snap)
	}

	completed = true
	finalSnap = p.finishTaskSlot(jobID, summary, lastErr)
	return finalSnap, firstErr
}

func (p *Plugin) generateSingleLibrary(ctx context.Context, cfg config.Config, lib media.DiscoveredLibrary, ov config.LibraryOverride) (savedFile string, styleID string, warnings []string, err error) {
	svc := p.getMediaService()
	engine := p.getEngine()

	styleID, animated := resolveEffectiveStyle(cfg, ov)
	spec, ok := render.LookupStyle(styleID)
	if !ok {
		spec, _ = render.LookupStyle("static_1")
		styleID = render.NormalizeStyleID("static_1", animated)
	}

	// Honor cfg.AnimationImageCount consistently for animated covers (clamped to 2..12).
	slots := spec.Slots
	if animated && cfg.AnimationImageCount >= 2 {
		slots = config.ClampInt(cfg.AnimationImageCount, 2, 12)
	}

	// Enforce host capability when media server items would be needed (no uploaded/custom materials).
	hasLocalOverride := strings.TrimSpace(ov.CustomDir) != "" || strings.TrimSpace(cfg.CustomDir) != ""
	if !hasLocalOverride && svc.Storage() != nil && svc.Storage().MaterialCount(lib.Key) > 0 {
		hasLocalOverride = true
	}
	if !hasLocalOverride && !p.getHostCapabilities().MediaServerLibraryMedia {
		return "", styleID, nil, errors.New("当前宿主版本不支持读取媒体库素材（缺少 mediaserver.library_media.v1），请升级核心或上传自定义素材")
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
		return "", styleID, nil, matErr
	}
	if len(mat.Images) == 0 {
		return "", styleID, nil, fmt.Errorf("媒体库 %s 未获取到任何可用素材图片，已保留现有封面", lib.Name)
	}

	title, subtitle, colorHex := config.ResolveLibraryTitle(lib.Name, lib.CollectionType, &ov)
	title = config.TruncateRunes(title, config.MaxTitleRunes)
	subtitle = config.TruncateRunes(subtitle, config.MaxSubtitleRunes)
	zhFont, enFont, fbFont := svc.Fonts().ResolveFonts(cfg.ZHFontPreset, cfg.ENFontPreset, cfg.ZHFontCustom, cfg.ENFontCustom)

	bgMode := cfg.BGColorMode
	customBG := cfg.CustomBGColor
	if ov.BGColor != "" {
		bgMode = "custom"
		customBG = ov.BGColor
	}

	renderReq := render.RenderRequest{
		StyleID:                   styleID,
		Animated:                  animated,
		Title:                     title,
		Subtitle:                  subtitle,
		Resolution:                cfg.Resolution,
		BlurSize:                  config.ClampBlurSize(cfg.BlurSize),
		BlurSizeSet:               true,
		ColorRatio:                config.ClampColorRatio(cfg.ColorRatio),
		ColorRatioSet:             true,
		AllowSyntheticPlaceholder: false,
		BGColorMode:               bgMode,
		CustomBG:                  customBG,
		Images:                    mat.Images,
		AltImages:                 mat.AltImages,
		Typography: render.TypographyConfig{
			ZHFontPath:       zhFont,
			ENFontPath:       enFont,
			FallbackFontPath: fbFont,
			TitleScale:       config.ClampTitleScale(cfg.TitleScale),
			ZHFontSize:       config.ClampFontSize(cfg.ZHFontSize),
			ENFontSize:       config.ClampFontSize(cfg.ENFontSize),
			ZHFontOffset:     config.ClampInt(cfg.ZHFontOffset, config.MinZHFontOffset, config.MaxZHFontOffset),
			TitleSpacing:     config.ClampInt(cfg.TitleSpacing, config.MinTitleSpacing, config.MaxTitleSpacing),
			ENLineSpacing:    config.ClampInt(cfg.ENLineSpacing, config.MinENLineSpacing, config.MaxENLineSpacing),
			ZHLetterSpacing:  config.ClampInt(cfg.ZHLetterSpacing, config.MinLetterSpacing, config.MaxLetterSpacing),
			ENLetterSpacing:  config.ClampInt(cfg.ENLetterSpacing, config.MinLetterSpacing, config.MaxLetterSpacing),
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
		return "", styleID, nil, fmt.Errorf("渲染 %s 失败: %w", lib.Name, err)
	}
	if len(res.Warnings) > 0 {
		for _, w := range res.Warnings {
			msg := fmt.Sprintf("%s: %s", lib.Name, w)
			warnings = append(warnings, msg)
			pluginsdk.LogWarn("封面渲染降级/警告", map[string]any{
				"library": lib.Key,
				"style":   styleID,
				"warning": w,
			})
		}
	}

	// Upload cover to Emby/Jellyfin with verified real MIME.
	if _, err := svc.UploadCover(ctx, lib.ServerID, lib.LibraryID, res.Data, res.ContentType); err != nil {
		return "", styleID, warnings, fmt.Errorf("上传 %s 封面失败: %w", lib.Name, err)
	}

	// Save into history if enabled; surface & log any save failure rather than dropping it silently.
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
		if saveErr != nil {
			warnMsg := fmt.Sprintf("%s: 保存历史封面失败: %v", lib.Name, saveErr)
			warnings = append(warnings, warnMsg)
			pluginsdk.LogWarn("保存历史封面失败", map[string]any{
				"library": lib.Key,
				"style":   styleID,
				"error":   saveErr.Error(),
			})
		} else {
			savedFile = entry.File
		}
	}
	return savedFile, styleID, warnings, nil
}

// AssignStylesSequential distributes styles 01..16 sequentially across discovered libraries.
// When generate=true, reserves the task slot BEFORE mutating configuration so a busy job never half-mutates state.
func (p *Plugin) AssignStylesSequential(ctx context.Context, animated *bool, targetKeys []string, generate bool) (config.Config, TaskState, error) {
	if generate {
		if err := p.requireArtworkWriteCapability(); err != nil {
			return p.getConfig(), p.TaskSnapshot(), err
		}
	}

	cfgSnap := p.getConfig()
	svc := p.getMediaService()
	_, libs, err := svc.DiscoverServersAndLibraries(ctx, cfgSnap.SelectedServers, cfgSnap.IncludeLibraries)
	if err != nil {
		return cfgSnap, p.TaskSnapshot(), err
	}
	targets := filterTargetLibraries(libs, targetKeys)

	var (
		jobCtx   context.Context
		jobID    string
		jobState TaskState
	)
	if generate {
		jobCtx, jobID, jobState, err = p.claimTaskSlot(p.lifecycleContext(), "assign_styles")
		if err != nil {
			return cfgSnap, jobState, err
		}
	}

	updated, err := p.mutateConfig(ctx, func(c *config.Config) error {
		useAnim := c.CoverStyleVariant == "animated"
		if animated != nil {
			useAnim = *animated
		}
		for idx, lib := range targets {
			ov := c.LibraryOverrides[lib.Key]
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
			c.LibraryOverrides[lib.Key] = ov
		}
		return nil
	})
	if err != nil {
		if generate {
			p.finishTaskSlot(jobID, "风格分配失败", err.Error())
		}
		return updated, p.TaskSnapshot(), err
	}

	if generate {
		keysCopy := append([]string(nil), targetKeys...)
		go func() {
			_, _ = p.executeGenerateJob(jobCtx, jobID, "assign_styles", keysCopy, false)
		}()
		return updated, jobState, nil
	}
	return updated, p.TaskSnapshot(), nil
}

// RotateStyles advances each unlocked library to the next style in its rotation pool.
// When generate=true, reserves the task slot BEFORE mutating configuration so a busy job never half-mutates state.
func (p *Plugin) RotateStyles(ctx context.Context, targetKeys []string, poolOverride []int, generate bool) (map[string]string, TaskState, error) {
	if generate {
		if err := p.requireArtworkWriteCapability(); err != nil {
			return nil, p.TaskSnapshot(), err
		}
	}

	cfgSnap := p.getConfig()
	svc := p.getMediaService()
	_, libs, err := svc.DiscoverServersAndLibraries(ctx, cfgSnap.SelectedServers, cfgSnap.IncludeLibraries)
	if err != nil {
		return nil, p.TaskSnapshot(), err
	}
	targets := filterTargetLibraries(libs, targetKeys)

	var (
		jobCtx   context.Context
		jobID    string
		jobState TaskState
	)
	if generate {
		jobCtx, jobID, jobState, err = p.claimTaskSlot(p.lifecycleContext(), "rotate_styles")
		if err != nil {
			return nil, jobState, err
		}
	}

	var (
		rotated   map[string]string
		regenKeys []string
	)
	_, err = p.mutateConfig(ctx, func(c *config.Config) error {
		globalPool := config.NormalizeStylePool(poolOverride)
		if len(globalPool) == 0 {
			globalPool = config.NormalizeStylePool(c.RotateStyles)
		}
		if len(globalPool) == 0 {
			globalPool = config.AllStyleNumbers()
		}

		rotated = make(map[string]string, len(targets))
		regenKeys = nil
		for _, lib := range targets {
			ov := c.LibraryOverrides[lib.Key]
			if ov.Locked {
				continue
			}
			pool := ov.RotateStyles
			if len(pool) == 0 {
				pool = globalPool
			}
			curStyle, curAnim := resolveEffectiveStyle(*c, ov)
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
			c.LibraryOverrides[lib.Key] = ov
			rotated[lib.Key] = ov.StyleID
			regenKeys = append(regenKeys, lib.Key)
		}
		return nil
	})
	if err != nil {
		if generate {
			p.finishTaskSlot(jobID, "风格轮换失败", err.Error())
		}
		return nil, p.TaskSnapshot(), err
	}

	if generate {
		if len(regenKeys) == 0 {
			snap := p.finishTaskSlot(jobID, "没有可轮换生成的未锁定媒体库", "")
			return rotated, snap, nil
		}
		keysCopy := append([]string(nil), regenKeys...)
		go func() {
			_, _ = p.executeGenerateJob(jobCtx, jobID, "rotate_styles", keysCopy, false)
		}()
		return rotated, jobState, nil
	}
	return rotated, p.TaskSnapshot(), nil
}

// ApplySavedCover uploads an existing saved cover file from history to a target library.
// Distinguishes an omitted destination from an explicit destination: if caller specifies a target
// that cannot be resolved or no longer exists, returns an error rather than falling back silently.
func (p *Plugin) ApplySavedCover(ctx context.Context, filename, serverID, libraryID, libraryKey string) error {
	if err := p.requireArtworkWriteCapability(); err != nil {
		return err
	}
	svc := p.getMediaService()
	if svc == nil || svc.Storage() == nil {
		return errors.New("存储服务未初始化")
	}

	serverID = strings.TrimSpace(serverID)
	libraryID = strings.TrimSpace(libraryID)
	libraryKey = strings.TrimSpace(libraryKey)
	explicitTarget := serverID != "" || libraryID != "" || libraryKey != ""

	if explicitTarget {
		if serverID == "" && libraryID == "" {
			resolvedKey, err := p.resolveLibraryKeyByNameOrKey(ctx, libraryKey)
			if err != nil {
				return err
			}
			s, l, ok := config.ParseLibraryKey(resolvedKey)
			if !ok {
				return fmt.Errorf("%w: 无法解析目标媒体库 %q", errInvalidTargetLibrary, libraryKey)
			}
			serverID, libraryID = s, l
		} else if serverID == "" || libraryID == "" {
			return fmt.Errorf("%w: server_id 与 library_id 必须同时提供", errInvalidTargetLibrary)
		} else {
			// Verify explicit server_id::library_id exists when discovery succeeds.
			targetKey := config.LibraryKey(serverID, libraryID)
			if _, err := p.resolveLibraryKeyByNameOrKey(ctx, targetKey); err != nil {
				return err
			}
		}
	} else {
		entry, ok := svc.Storage().FindHistoryEntry(filename)
		if !ok || strings.TrimSpace(entry.ServerID) == "" || strings.TrimSpace(entry.LibraryID) == "" {
			return fmt.Errorf("%w: 无法确定目标媒体库，请显式选择目标媒体库", errInvalidTargetLibrary)
		}
		serverID = strings.TrimSpace(entry.ServerID)
		libraryID = strings.TrimSpace(entry.LibraryID)
		// Verify original library is still present when discovery succeeds.
		if _, err := p.resolveLibraryKeyByNameOrKey(ctx, config.LibraryKey(serverID, libraryID)); err != nil {
			return fmt.Errorf("%w: 历史封面原媒体库已不可用，请显式选择目标媒体库 (%v)", errInvalidTargetLibrary, err)
		}
	}

	data, ct, err := svc.Storage().ReadSavedCover(filename)
	if err != nil {
		return fmt.Errorf("读取历史封面失败: %w", err)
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

	title := config.TruncateRunes(strings.TrimSpace(req.Title), config.MaxTitleRunes)
	if title == "" {
		title = "精选电影"
	}
	subtitle := config.TruncateRunes(strings.TrimSpace(req.Subtitle), config.MaxSubtitleRunes)
	if subtitle == "" {
		subtitle = config.TruncateRunes(config.LookupBuiltinSubtitle(title, "movies"), config.MaxSubtitleRunes)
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
	blur = config.ClampBlurSize(blur)

	colorRatio := cfg.ColorRatio
	if req.ColorRatio != nil {
		colorRatio = *req.ColorRatio
	}
	colorRatio = config.ClampColorRatio(colorRatio)

	titleScale := cfg.TitleScale
	if req.TitleScale != nil {
		titleScale = *req.TitleScale
	}
	titleScale = config.ClampTitleScale(titleScale)

	bgMode := firstNonEmpty(req.BGColorMode, cfg.BGColorMode)
	customBG := config.NormalizeHexColor(firstNonEmpty(req.CustomBGColor, cfg.CustomBGColor))

	// Gather lightweight sample images: try target library's uploaded materials or bundled static examples.
	libKey := firstNonEmpty(req.LibraryKey, req.Library)
	sampleImages := p.loadPreviewSampleImages(ctx, libKey)

	renderReq := render.RenderRequest{
		StyleID:                   baseID,
		Animated:                  false,
		Title:                     title,
		Subtitle:                  subtitle,
		Resolution:                "480p",
		BlurSize:                  blur,
		BlurSizeSet:               true,
		ColorRatio:                colorRatio,
		ColorRatioSet:             true,
		AllowSyntheticPlaceholder: true,
		BGColorMode:               bgMode,
		CustomBG:                  customBG,
		Images:                    sampleImages,
		Typography: render.TypographyConfig{
			ZHFontPath:       zhPath,
			ENFontPath:       enPath,
			FallbackFontPath: fbPath,
			TitleScale:       titleScale,
			ZHFontSize:       config.ClampFontSize(intPtrOr(req.ZHFontSize, cfg.ZHFontSize)),
			ENFontSize:       config.ClampFontSize(intPtrOr(req.ENFontSize, cfg.ENFontSize)),
			ZHFontOffset:     config.ClampInt(intPtrOr(req.ZHFontOffset, cfg.ZHFontOffset), config.MinZHFontOffset, config.MaxZHFontOffset),
			TitleSpacing:     config.ClampInt(intPtrOr(req.TitleSpacing, cfg.TitleSpacing), config.MinTitleSpacing, config.MaxTitleSpacing),
			ENLineSpacing:    config.ClampInt(intPtrOr(req.ENLineSpacing, cfg.ENLineSpacing), config.MinENLineSpacing, config.MaxENLineSpacing),
			ZHLetterSpacing:  config.ClampInt(intPtrOr(req.ZHLetterSpacing, cfg.ZHLetterSpacing), config.MinLetterSpacing, config.MaxLetterSpacing),
			ENLetterSpacing:  config.ClampInt(intPtrOr(req.ENLetterSpacing, cfg.ENLetterSpacing), config.MinLetterSpacing, config.MaxLetterSpacing),
			ColorHex:         colorHex,
		},
		FFmpegPath: p.getFFmpegPath(),
	}
	return engine.RenderLivePreview(ctx, renderReq)
}

const (
	previewMaxSampleDim         = 640
	previewAggregatePixelBudget = 16_000_000 // ~64 MiB transient decode budget for 480p live preview
)

func (p *Plugin) loadPreviewSampleImages(ctx context.Context, libraryKey string) []image.Image {
	svc := p.getMediaService()
	budget := media.NewPixelBudget(previewAggregatePixelBudget)
	var imgs []image.Image

	// 1. If a specific library has uploaded custom materials, use up to 6 of them under size & pixel budget limits.
	if libraryKey != "" && svc != nil && svc.Storage() != nil {
		for _, path := range svc.Storage().ListMaterialPaths(libraryKey) {
			if len(imgs) >= 6 {
				break
			}
			info, err := os.Lstat(path)
			if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > media.MaxMaterialFileBytes {
				continue
			}
			if raw, err := os.ReadFile(path); err == nil {
				if img, decErr := budget.DecodeBounded(raw, media.DefaultMaxImagePixels, media.DefaultMaxImageDim, previewMaxSampleDim); decErr == nil {
					imgs = append(imgs, img)
				}
			}
		}
		if len(imgs) > 0 {
			return imgs
		}
	}

	// 2. If a library key is provided and host supports library media reading, grab up to 4 fast thumbnails (max_width=480).
	if libraryKey != "" && svc != nil && p.getHostCapabilities().MediaServerLibraryMedia {
		if serverID, libID, ok := config.ParseLibraryKey(libraryKey); ok {
			pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			if resp, err := svc.ListLibraryItems(pctx, serverID, libID, "", "Random", "", 0, 6); err == nil {
				for _, it := range resp.Items {
					if len(imgs) >= 4 {
						break
					}
					imgResp, err := svc.FetchItemImage(pctx, serverID, it.ID, "Primary", it.PrimaryTag, 480)
					if err == nil && imgResp != nil && int64(len(imgResp.Data)) <= media.MaxMaterialFileBytes {
						if img, decErr := budget.DecodeBounded(imgResp.Data, media.DefaultMaxImagePixels, media.DefaultMaxImageDim, previewMaxSampleDim); decErr == nil {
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

// saveConfig validates and persists a full config snapshot through serialized CAS mutation.
func (p *Plugin) saveConfig(ctx context.Context, cfg config.Config) error {
	target := cfg.Clone()
	_, err := p.mutateConfig(ctx, func(c *config.Config) error {
		*c = target.Clone()
		return nil
	})
	return err
}

func (p *Plugin) recordLibResult(libraryKey string, st LibraryRunStatus) {
	p.taskMu.Lock()
	p.libStatus[libraryKey] = st
	p.taskMu.Unlock()
}

func (p *Plugin) incrementTaskProgress(jobID string, ok, failed, skipped bool, errMsg string, warnings []string) {
	p.taskMu.Lock()
	if p.taskJobID == jobID {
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
		if len(warnings) > 0 {
			for _, w := range warnings {
				if len(p.task.Warnings) < 32 {
					p.task.Warnings = append(p.task.Warnings, w)
				}
			}
		}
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
	text := fmt.Sprintf("触发方式：%s\n总计：%d 个媒体库\n成功：%d | 失败：%d | 跳过：%d", st.Trigger, st.Total, st.Succeeded, st.Failed, st.Skipped)
	if len(st.Warnings) > 0 {
		text += fmt.Sprintf("\n警告：%d 条（%s）", len(st.Warnings), st.Warnings[0])
	}
	_, _ = host.SendMessage(nctx, pluginsdk.NotifyMessageRequest{
		MType: "Plugin",
		Title: "动态封面工坊 · 生成完成",
		Text:  text,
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
