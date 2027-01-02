package plugin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/render"
)

func actionError(status int, msg string, data ...any) *pluginsdk.ActionResponse {
	resp := pluginsdk.APIResponse{
		Success: false,
		Message: msg,
	}
	if len(data) > 0 {
		resp.Data = data[0]
	}
	return pluginsdk.JSON(status, resp)
}

func requireActionMethod(req *pluginsdk.ActionRequest, allowed ...string) *pluginsdk.ActionResponse {
	m := strings.ToUpper(strings.TrimSpace(req.Method))
	if m == "" {
		return nil
	}
	for _, a := range allowed {
		if m == a {
			return nil
		}
	}
	return actionError(http.StatusMethodNotAllowed, fmt.Sprintf("不支持的 HTTP 方法 %s（仅支持 %s）", m, strings.Join(allowed, "/")))
}

// HandleAction handles /action/* endpoints including dashboard widget, long actions, and MCP tools.
func (p *Plugin) HandleAction(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	if req == nil {
		return actionError(http.StatusBadRequest, "empty action request")
	}
	action := "/" + strings.TrimPrefix(strings.TrimSpace(req.Action), "/")
	switch action {
	case "/dashboard":
		if errResp := requireActionMethod(req, http.MethodGet, http.MethodHead); errResp != nil {
			return errResp
		}
		return p.handleActionDashboard(ctx)
	case "/generate":
		if errResp := requireActionMethod(req, http.MethodPost); errResp != nil {
			return errResp
		}
		return p.handleActionGenerate(ctx, req)
	case "/rotate":
		if errResp := requireActionMethod(req, http.MethodPost); errResp != nil {
			return errResp
		}
		return p.handleActionRotate(ctx, req)
	case "/mcp/mcg_get_status":
		if errResp := requireActionMethod(req, http.MethodGet, http.MethodPost); errResp != nil {
			return errResp
		}
		return p.handleMCPGetStatus(ctx, req)
	case "/mcp/mcg_set_style":
		if errResp := requireActionMethod(req, http.MethodPost); errResp != nil {
			return errResp
		}
		return p.handleMCPSetStyle(ctx, req)
	case "/mcp/mcg_generate_cover":
		if errResp := requireActionMethod(req, http.MethodPost); errResp != nil {
			return errResp
		}
		return p.handleMCPGenerateCover(ctx, req)
	case "/mcp/mcg_manage_history":
		if errResp := requireActionMethod(req, http.MethodPost); errResp != nil {
			return errResp
		}
		return p.handleMCPManageHistory(ctx, req)
	case "/mcp/mcg_update_config":
		if errResp := requireActionMethod(req, http.MethodPost); errResp != nil {
			return errResp
		}
		return p.handleMCPUpdateConfig(ctx, req)
	case "/mcp/mcg_maintain":
		if errResp := requireActionMethod(req, http.MethodPost); errResp != nil {
			return errResp
		}
		return p.handleMCPMaintain(ctx, req)
	default:
		return actionError(http.StatusNotFound, "未知动作路径: "+action)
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

	discoveryErrorSummary := ""
	if strings.TrimSpace(state.DiscoveryError) != "" {
		discoveryErrorSummary = "媒体服务器连接或媒体库同步异常，请在管理面板查看详情"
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
		"discovery_error":     discoveryErrorSummary,
	})
}

func (p *Plugin) handleActionGenerate(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		LibraryKeys []string `json:"library_keys"`
		Force       bool     `json:"force"`
		Async       bool     `json:"async"`
	}
	if err := decodeStrictJSONBytes(req.Body, &body, true); err != nil {
		return actionError(http.StatusBadRequest, "参数格式无效: "+err.Error())
	}
	if body.Async {
		st, err := p.StartGenerateJob("action:generate", body.LibraryKeys, body.Force)
		if err != nil {
			if errors.Is(err, errJobBusy) {
				return actionError(http.StatusConflict, err.Error(), st)
			}
			return pluginsdk.Fail(err.Error(), st)
		}
		return pluginsdk.OK(st, "已启动封面生成任务")
	}
	st, err := p.RunGenerateSync(ctx, "action:generate", body.LibraryKeys, body.Force)
	if err != nil {
		if errors.Is(err, errJobBusy) {
			return actionError(http.StatusConflict, err.Error(), st)
		}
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
	if err := decodeStrictJSONBytes(req.Body, &body, true); err != nil {
		return actionError(http.StatusBadRequest, "参数格式无效: "+err.Error())
	}
	gen := true
	if body.Generate != nil {
		gen = *body.Generate
	}
	rotated, st, err := p.RotateStyles(ctx, body.LibraryKeys, body.RotateStyles, gen)
	if err != nil {
		if errors.Is(err, errJobBusy) {
			return actionError(http.StatusConflict, err.Error(), map[string]any{"rotated": rotated, "task": st})
		}
		return pluginsdk.Fail(err.Error(), map[string]any{"rotated": rotated, "task": st})
	}
	return pluginsdk.OK(map[string]any{"rotated": rotated, "task": st}, fmt.Sprintf("已轮换 %d 个媒体库风格", len(rotated)))
}

func (p *Plugin) handleMCPGetStatus(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		IncludeHistory bool `json:"include_history"`
	}
	if err := decodeStrictJSONBytes(req.Body, &body, true); err != nil {
		return actionError(http.StatusBadRequest, "参数格式无效: "+err.Error())
	}
	return pluginsdk.OK(p.buildStatePayload(ctx, body.IncludeHistory))
}

func (p *Plugin) handleMCPSetStyle(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		StyleID    string `json:"style_id"`
		Animated   *bool  `json:"animated"`
		LibraryKey string `json:"library_key"`
		Clear      bool   `json:"clear"`
	}
	if err := decodeStrictJSONBytes(req.Body, &body, false); err != nil {
		return actionError(http.StatusBadRequest, "参数格式无效: "+err.Error())
	}
	libKey, err := p.resolveLibraryKeyByNameOrKey(ctx, body.LibraryKey)
	if err != nil {
		return actionError(http.StatusBadRequest, err.Error())
	}

	if body.Clear && libKey != "" {
		cfg, err := p.mutateConfig(ctx, func(c *config.Config) error {
			if ov, ok := c.LibraryOverrides[libKey]; ok {
				ov.StyleID = ""
				ov.Normalize()
				c.LibraryOverrides[libKey] = ov
			}
			return nil
		})
		if err != nil {
			return pluginsdk.Fail(err.Error())
		}
		return pluginsdk.OK(cfg, "已清除自定义风格并恢复全局默认")
	}

	var appliedStyle string
	_, err = p.mutateConfig(ctx, func(c *config.Config) error {
		defAnim := c.CoverStyleVariant == "animated"
		if body.Animated != nil {
			defAnim = *body.Animated
		}
		normStyle, baseID, anim, ok := config.ParseStyleID(body.StyleID, defAnim)
		if !ok {
			return errors.New("无效的 style_id（支持 animated_1..16 / static_1..16 / 1..16）")
		}
		if body.Animated != nil {
			anim = *body.Animated
			normStyle = render.NormalizeStyleID(baseID, anim)
		}
		appliedStyle = normStyle
		if libKey == "" {
			c.CoverStyle = normStyle
			c.CoverStyleBase = baseID
			if anim {
				c.CoverStyleVariant = "animated"
			} else {
				c.CoverStyleVariant = "static"
			}
		} else {
			ov := c.LibraryOverrides[libKey]
			ov.StyleID = normStyle
			ov.Normalize()
			c.LibraryOverrides[libKey] = ov
		}
		return nil
	})
	if err != nil {
		return actionError(http.StatusBadRequest, err.Error())
	}
	return pluginsdk.OK(map[string]any{"style_id": appliedStyle, "library_key": libKey}, "风格设置成功")
}

func (p *Plugin) handleMCPGenerateCover(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		LibraryKeys []string `json:"library_keys"`
		Force       bool     `json:"force"`
		Wait        bool     `json:"wait"`
	}
	if err := decodeStrictJSONBytes(req.Body, &body, true); err != nil {
		return actionError(http.StatusBadRequest, "参数格式无效: "+err.Error())
	}
	if body.Wait {
		st, err := p.RunGenerateSync(ctx, "mcp:generate", body.LibraryKeys, body.Force)
		if err != nil {
			if errors.Is(err, errJobBusy) {
				return actionError(http.StatusConflict, err.Error(), st)
			}
			return pluginsdk.Fail(err.Error(), st)
		}
		return pluginsdk.OK(st, st.Message)
	}
	st, err := p.StartGenerateJob("mcp:generate", body.LibraryKeys, body.Force)
	if err != nil {
		if errors.Is(err, errJobBusy) {
			return actionError(http.StatusConflict, err.Error(), st)
		}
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
	if err := decodeStrictJSONBytes(req.Body, &body, false); err != nil {
		return actionError(http.StatusBadRequest, "参数格式无效: "+err.Error())
	}
	svc := p.getMediaService()
	libKey, err := p.resolveLibraryKeyByNameOrKey(ctx, body.LibraryKey)
	if err != nil {
		return actionError(http.StatusBadRequest, err.Error())
	}

	switch strings.ToLower(strings.TrimSpace(body.Operation)) {
	case "list":
		return pluginsdk.OK(svc.Storage().ListHistory(libKey, p.getConfig().CoversPageHistoryLimit))
	case "apply":
		if strings.TrimSpace(body.File) == "" {
			return actionError(http.StatusBadRequest, "file 不能为空")
		}
		if err := p.ApplySavedCover(ctx, body.File, "", "", libKey); err != nil {
			if errors.Is(err, errInvalidTargetLibrary) {
				return actionError(http.StatusBadRequest, err.Error())
			}
			return pluginsdk.Fail(err.Error())
		}
		return pluginsdk.OK(map[string]any{"file": body.File}, "已重新应用历史封面")
	case "delete":
		if strings.TrimSpace(body.File) == "" {
			return actionError(http.StatusBadRequest, "file 不能为空")
		}
		if err := svc.Storage().DeleteSavedCover(body.File); err != nil {
			return pluginsdk.Fail(err.Error())
		}
		p.clearDeletedCoverFromStatus(body.File)
		return pluginsdk.OK(map[string]any{"deleted": body.File}, "历史封面已删除")
	case "clean":
		scope, err := validateCleanCacheScope(body.Scope)
		if err != nil {
			return actionError(http.StatusBadRequest, err.Error())
		}
		removed, err := svc.Storage().CleanCache(scope, libKey)
		if err != nil {
			return pluginsdk.Fail(err.Error())
		}
		if scope == "history" || scope == "all" {
			p.clearLibraryStatusFiles(libKey)
		}
		return pluginsdk.OK(map[string]any{
			"removed": removed,
			"scope":   scope,
			"cache":   svc.Storage().Stats(p.getConfig().MaxCacheMB, svc.Fonts()),
		}, fmt.Sprintf("已清理 %d 个文件", removed))
	default:
		return actionError(http.StatusBadRequest, "不支持的 operation（支持 list/apply/delete/clean）")
	}
}

func (p *Plugin) handleMCPUpdateConfig(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		Patch map[string]any `json:"patch"`
	}
	if err := decodeStrictJSONBytes(req.Body, &body, false); err != nil {
		return actionError(http.StatusBadRequest, "参数格式无效: "+err.Error())
	}
	if len(body.Patch) == 0 {
		m, err := decodeJSONMap(req.Body)
		if err != nil || len(m) == 0 {
			return actionError(http.StatusBadRequest, "patch 不能为空")
		}
		delete(m, "patch")
		if len(m) == 0 {
			return actionError(http.StatusBadRequest, "patch 不能为空")
		}
		body.Patch = m
	}
	cfg, err := p.mutateConfig(ctx, func(c *config.Config) error {
		return c.ApplyPatch(body.Patch)
	})
	if err != nil {
		return actionError(http.StatusBadRequest, "配置无效: "+err.Error())
	}
	return pluginsdk.OK(cfg, "配置已更新")
}

func (p *Plugin) handleMCPMaintain(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	var body struct {
		Operation string `json:"operation"`
		Animated  *bool  `json:"animated"`
		Generate  bool   `json:"generate"`
	}
	if err := decodeStrictJSONBytes(req.Body, &body, false); err != nil {
		return actionError(http.StatusBadRequest, "参数格式无效: "+err.Error())
	}
	switch strings.ToLower(strings.TrimSpace(body.Operation)) {
	case "assign_styles":
		cfg, st, err := p.AssignStylesSequential(ctx, body.Animated, nil, body.Generate)
		if err != nil {
			if errors.Is(err, errJobBusy) {
				return actionError(http.StatusConflict, err.Error(), map[string]any{"config": cfg, "task": st})
			}
			return pluginsdk.Fail(err.Error(), map[string]any{"config": cfg, "task": st})
		}
		return pluginsdk.OK(map[string]any{"config": cfg, "task": st}, "已顺序分配 01-16 风格")
	case "rotate_styles":
		rotated, st, err := p.RotateStyles(ctx, nil, nil, body.Generate)
		if err != nil {
			if errors.Is(err, errJobBusy) {
				return actionError(http.StatusConflict, err.Error(), map[string]any{"rotated": rotated, "task": st})
			}
			return pluginsdk.Fail(err.Error(), map[string]any{"rotated": rotated, "task": st})
		}
		return pluginsdk.OK(map[string]any{"rotated": rotated, "task": st}, "已完成风格轮换")
	case "stop_task":
		return pluginsdk.OK(p.StopTask(), "已请求停止任务")
	case "export_preset":
		return pluginsdk.OK(p.getConfig().ExportPreset())
	default:
		return actionError(http.StatusBadRequest, "不支持的 operation（支持 assign_styles/rotate_styles/stop_task/export_preset）")
	}
}

// resolveLibraryKeyByNameOrKey strictly resolves an explicit library key/name/ID.
// When raw is empty, returns ("", nil). When raw is non-empty and cannot be matched, returns an error
// rather than silently passing through an invalid target.
func (p *Plugin) resolveLibraryKeyByNameOrKey(ctx context.Context, raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	svc := p.getMediaService()
	if svc == nil {
		if _, _, ok := config.ParseLibraryKey(s); ok {
			return s, nil
		}
		return "", fmt.Errorf("%w: 媒体服务未就绪，无法解析目标媒体库 %q", errInvalidTargetLibrary, s)
	}
	_, libs, err := svc.DiscoverServersAndLibraries(ctx, nil, nil)
	if err != nil {
		if _, _, ok := config.ParseLibraryKey(s); ok {
			return s, nil
		}
		return "", fmt.Errorf("%w: 无法验证目标媒体库 %q（媒体库发现失败: %v）", errInvalidTargetLibrary, s, err)
	}
	if _, _, ok := config.ParseLibraryKey(s); ok {
		for _, lib := range libs {
			if lib.Key == s {
				return lib.Key, nil
			}
		}
		return "", fmt.Errorf("%w: 目标媒体库不存在或不可用: %s", errInvalidTargetLibrary, s)
	}
	for _, lib := range libs {
		if strings.EqualFold(lib.Name, s) || lib.LibraryID == s {
			return lib.Key, nil
		}
	}
	return "", fmt.Errorf("%w: 未找到目标媒体库: %s", errInvalidTargetLibrary, s)
}
