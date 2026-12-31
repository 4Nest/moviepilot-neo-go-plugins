package plugin

import (
	"context"
	"fmt"
	"strings"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/render"
)

// HandleAction handles /action/* endpoints including dashboard widget, long actions, and MCP tools.
func (p *Plugin) HandleAction(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	if req == nil {
		return pluginsdk.Fail("empty action request")
	}
	action := "/" + strings.TrimPrefix(strings.TrimSpace(req.Action), "/")
	switch action {
	case "/dashboard":
		return p.handleActionDashboard(ctx)
	case "/generate":
		return p.handleActionGenerate(ctx, req)
	case "/rotate":
		return p.handleActionRotate(ctx, req)
	case "/mcp/mcg_get_status":
		return p.handleMCPGetStatus(ctx, req)
	case "/mcp/mcg_set_style":
		return p.handleMCPSetStyle(ctx, req)
	case "/mcp/mcg_generate_cover":
		return p.handleMCPGenerateCover(ctx, req)
	case "/mcp/mcg_manage_history":
		return p.handleMCPManageHistory(ctx, req)
	case "/mcp/mcg_update_config":
		return p.handleMCPUpdateConfig(ctx, req)
	case "/mcp/mcg_maintain":
		return p.handleMCPMaintain(ctx, req)
	default:
		return pluginsdk.Fail("未知动作路径: " + action)
	}
}

func (p *Plugin) handleActionDashboard(ctx context.Context) *pluginsdk.ActionResponse {
	state := p.buildStatePayload(ctx, true)
	cfg := state.Config
	statusText := "已启用"
	if !cfg.Enabled {
		statusText = "已停用"
	} else if state.Task.Running {
		statusText = "正在生成"
	}

	styleSpec, _ := render.LookupStyle(cfg.CoverStyle)
	variantLabel := "动态"
	if cfg.CoverStyleVariant == "static" {
		variantLabel = "静态"
	}
	defaultStyleLabel := fmt.Sprintf("%02d %s · %s", styleSpec.Number, styleSpec.Name, variantLabel)

	taskSummary := "空闲"
	if state.Task.Running {
		taskSummary = fmt.Sprintf("进行中 %d/%d (%s)", state.Task.Completed, state.Task.Total, state.Task.CurrentLibrary)
	} else if state.Task.Message != "" {
		taskSummary = state.Task.Message
	}

	encoderSummary := "仅静态 JPEG"
	if state.Capabilities.HasFFmpeg {
		if state.Capabilities.SupportsWebP {
			encoderSummary = fmt.Sprintf("FFmpeg (GIF / WebP · %s)", strings.ToUpper(cfg.AnimationFormat))
		} else {
			encoderSummary = "FFmpeg (GIF)"
		}
	}

	cacheSummary := fmt.Sprintf("%.1f MB / %d MB", state.Cache.TotalMB, cfg.MaxCacheMB)
	lastUpdated := "尚未生成"
	if len(state.History) > 0 {
		lastUpdated = state.History[0].CreatedAt
	} else if state.Task.FinishedAt != "" {
		lastUpdated = state.Task.FinishedAt
	}

	return pluginsdk.OK(map[string]any{
		"enabled":             cfg.Enabled,
		"status_text":         statusText,
		"default_style_label": defaultStyleLabel,
		"library_count":       len(state.Libraries),
		"cover_count":         state.Cache.CoverCount,
		"task_summary":        taskSummary,
		"encoder_summary":     encoderSummary,
		"cache_summary":       cacheSummary,
		"last_updated":        lastUpdated,
	})
}

func (p *Plugin) handleActionGenerate(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		LibraryKeys []string `json:"library_keys"`
		Force       bool     `json:"force"`
		Async       bool     `json:"async"`
	}
	_ = req.DecodeJSON(&body)
	if body.Async {
		st, err := p.StartGenerateJob("action:generate", body.LibraryKeys, body.Force)
		if err != nil {
			return pluginsdk.Fail(err.Error(), st)
		}
		return pluginsdk.OK(st, "已启动封面生成任务")
	}
	st, err := p.RunGenerateSync(ctx, "action:generate", body.LibraryKeys, body.Force)
	if err != nil {
		return pluginsdk.Fail(err.Error(), st)
	}
	return pluginsdk.OK(st, st.Message)
}

func (p *Plugin) handleActionRotate(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		LibraryKeys  []string `json:"library_keys"`
		RotateStyles []int    `json:"rotate_styles"`
		Generate     *bool    `json:"generate"`
	}
	_ = req.DecodeJSON(&body)
	gen := true
	if body.Generate != nil {
		gen = *body.Generate
	}
	rotated, st, err := p.RotateStyles(ctx, body.LibraryKeys, body.RotateStyles, gen)
	if err != nil {
		return pluginsdk.Fail(err.Error(), map[string]any{"rotated": rotated, "task": st})
	}
	return pluginsdk.OK(map[string]any{"rotated": rotated, "task": st}, fmt.Sprintf("已轮换 %d 个媒体库风格", len(rotated)))
}

func (p *Plugin) handleMCPGetStatus(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		IncludeHistory bool `json:"include_history"`
	}
	_ = req.DecodeJSON(&body)
	return pluginsdk.OK(p.buildStatePayload(ctx, body.IncludeHistory))
}

func (p *Plugin) handleMCPSetStyle(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		StyleID    string `json:"style_id"`
		Animated   *bool  `json:"animated"`
		LibraryKey string `json:"library_key"`
		Clear      bool   `json:"clear"`
	}
	if err := req.DecodeJSON(&body); err != nil {
		return pluginsdk.Fail("参数格式无效: " + err.Error())
	}
	cfg := p.getConfig()
	libKey := p.resolveLibraryKeyByNameOrKey(ctx, body.LibraryKey)

	if body.Clear && libKey != "" {
		if ov, ok := cfg.LibraryOverrides[libKey]; ok {
			ov.StyleID = ""
			ov.Normalize()
			cfg.LibraryOverrides[libKey] = ov
		}
		if err := p.saveConfig(ctx, cfg); err != nil {
			return pluginsdk.Fail(err.Error())
		}
		return pluginsdk.OK(cfg, "已清除自定义风格并恢复全局默认")
	}

	defAnim := cfg.CoverStyleVariant == "animated"
	if body.Animated != nil {
		defAnim = *body.Animated
	}
	normStyle, baseID, anim, ok := config.ParseStyleID(body.StyleID, defAnim)
	if !ok {
		return pluginsdk.Fail("无效的 style_id（支持 animated_1..16 / static_1..16 / 1..16）")
	}
	if body.Animated != nil {
		anim = *body.Animated
		normStyle = render.NormalizeStyleID(baseID, anim)
	}
	if libKey == "" {
		cfg.CoverStyle = normStyle
		cfg.CoverStyleBase = baseID
		if anim {
			cfg.CoverStyleVariant = "animated"
		} else {
			cfg.CoverStyleVariant = "static"
		}
	} else {
		ov := cfg.LibraryOverrides[libKey]
		ov.StyleID = normStyle
		ov.Normalize()
		cfg.LibraryOverrides[libKey] = ov
	}
	if err := p.saveConfig(ctx, cfg); err != nil {
		return pluginsdk.Fail(err.Error())
	}
	return pluginsdk.OK(map[string]any{"style_id": normStyle, "library_key": libKey}, "风格设置成功")
}

func (p *Plugin) handleMCPGenerateCover(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		LibraryKeys []string `json:"library_keys"`
		Force       bool     `json:"force"`
		Wait        bool     `json:"wait"`
	}
	_ = req.DecodeJSON(&body)
	if body.Wait {
		st, err := p.RunGenerateSync(ctx, "mcp:generate", body.LibraryKeys, body.Force)
		if err != nil {
			return pluginsdk.Fail(err.Error(), st)
		}
		return pluginsdk.OK(st, st.Message)
	}
	st, err := p.StartGenerateJob("mcp:generate", body.LibraryKeys, body.Force)
	if err != nil {
		return pluginsdk.Fail(err.Error(), st)
	}
	return pluginsdk.OK(st, "已异步启动封面生成任务")
}

func (p *Plugin) handleMCPManageHistory(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		Operation  string `json:"operation"`
		File       string `json:"file"`
		LibraryKey string `json:"library_key"`
		Scope      string `json:"scope"`
	}
	if err := req.DecodeJSON(&body); err != nil {
		return pluginsdk.Fail("参数格式无效: " + err.Error())
	}
	svc := p.getMediaService()
	libKey := p.resolveLibraryKeyByNameOrKey(ctx, body.LibraryKey)

	switch strings.ToLower(strings.TrimSpace(body.Operation)) {
	case "list":
		return pluginsdk.OK(svc.Storage().ListHistory(libKey, p.getConfig().CoversPageHistoryLimit))
	case "apply":
		if err := p.ApplySavedCover(ctx, body.File, "", "", libKey); err != nil {
			return pluginsdk.Fail(err.Error())
		}
		return pluginsdk.OK(map[string]any{"file": body.File}, "已重新应用历史封面")
	case "delete":
		if err := svc.Storage().DeleteSavedCover(body.File); err != nil {
			return pluginsdk.Fail(err.Error())
		}
		return pluginsdk.OK(map[string]any{"deleted": body.File}, "历史封面已删除")
	case "clean":
		removed, err := svc.Storage().CleanCache(body.Scope, libKey)
		if err != nil {
			return pluginsdk.Fail(err.Error())
		}
		return pluginsdk.OK(map[string]any{
			"removed": removed,
			"cache":   svc.Storage().Stats(p.getConfig().MaxCacheMB, svc.Fonts()),
		}, fmt.Sprintf("已清理 %d 个文件", removed))
	default:
		return pluginsdk.Fail("不支持的 operation（支持 list/apply/delete/clean）")
	}
}

func (p *Plugin) handleMCPUpdateConfig(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		Patch map[string]any `json:"patch"`
	}
	if err := req.DecodeJSON(&body); err != nil {
		return pluginsdk.Fail("参数格式无效: " + err.Error())
	}
	if len(body.Patch) == 0 {
		m, err := decodeJSONMap(req.Body)
		if err != nil {
			return pluginsdk.Fail("patch 不能为空")
		}
		body.Patch = m
	}
	cfg := p.getConfig()
	if err := cfg.ApplyPatch(body.Patch); err != nil {
		return pluginsdk.Fail("配置无效: " + err.Error())
	}
	if err := p.saveConfig(ctx, cfg); err != nil {
		return pluginsdk.Fail(err.Error())
	}
	return pluginsdk.OK(cfg, "配置已更新")
}

func (p *Plugin) handleMCPMaintain(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		Operation string `json:"operation"`
		Animated  *bool  `json:"animated"`
		Generate  bool   `json:"generate"`
	}
	if err := req.DecodeJSON(&body); err != nil {
		return pluginsdk.Fail("参数格式无效: " + err.Error())
	}
	switch strings.ToLower(strings.TrimSpace(body.Operation)) {
	case "assign_styles":
		cfg, st, err := p.AssignStylesSequential(ctx, body.Animated, nil, body.Generate)
		if err != nil {
			return pluginsdk.Fail(err.Error(), map[string]any{"config": cfg, "task": st})
		}
		return pluginsdk.OK(map[string]any{"config": cfg, "task": st}, "已顺序分配 01-16 风格")
	case "rotate_styles":
		rotated, st, err := p.RotateStyles(ctx, nil, nil, body.Generate)
		if err != nil {
			return pluginsdk.Fail(err.Error(), map[string]any{"rotated": rotated, "task": st})
		}
		return pluginsdk.OK(map[string]any{"rotated": rotated, "task": st}, "已完成风格轮换")
	case "stop_task":
		return pluginsdk.OK(p.StopTask(), "已请求停止任务")
	case "export_preset":
		return pluginsdk.OK(p.getConfig().ExportPreset())
	default:
		return pluginsdk.Fail("不支持的 operation（支持 assign_styles/rotate_styles/stop_task/export_preset）")
	}
}

func (p *Plugin) resolveLibraryKeyByNameOrKey(ctx context.Context, raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if _, _, ok := config.ParseLibraryKey(s); ok {
		return s
	}
	svc := p.getMediaService()
	if svc == nil {
		return s
	}
	_, libs, err := svc.DiscoverServersAndLibraries(ctx, nil, nil)
	if err != nil {
		return s
	}
	for _, lib := range libs {
		if strings.EqualFold(lib.Name, s) || lib.LibraryID == s {
			return lib.Key
		}
	}
	return s
}
