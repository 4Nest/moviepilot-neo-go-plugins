package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

// AnnualReportPlugin 实现 MoviePilot-Neo-Go Plugin API v1 标准接口、透明代理接口与动态侧栏心跳。
type AnnualReportPlugin struct {
	mu            sync.RWMutex
	cfg           Config
	host          *pluginsdk.HostClient
	hostSupported bool
	superuser     string
}

func NewPlugin() *AnnualReportPlugin {
	return &AnnualReportPlugin{
		cfg: defaultConfig(),
	}
}

func (p *AnnualReportPlugin) Manifest() pluginsdk.Manifest {
	return pluginsdk.Manifest{
		APIVersion:       pluginsdk.CurrentAPIVersion,
		Runtime:          pluginsdk.RuntimeBinary,
		ID:               "AnnualReport",
		StorageNamespace: "AnnualReport",
		Name:             "光影年鉴 · 年度报告",
		Version:          "1.0.0",
		MinCoreVersion:   "1.0.11",
		Binary:           "annualreport",
		Permissions: []string{
			pluginsdk.PermConfigRead,
			pluginsdk.PermConfigWrite,
			pluginsdk.PermKVRead,
			pluginsdk.PermKVWrite,
			pluginsdk.PermTransferRead,
			pluginsdk.PermSubscribeRead,
			pluginsdk.PermSiteRead,
			pluginsdk.PermMediaServerRead,
			pluginsdk.PermUserRead,
			pluginsdk.PermMetadataRead,
			pluginsdk.PermNotifySend,
			pluginsdk.PermUIESM,
		},
		HTTPProxy: pluginsdk.HTTPProxySpec{
			Enabled:        true,
			MaxBodyMB:      8,
			MaxConcurrency: 12,
			Routes: []pluginsdk.HTTPProxyRouteSpec{
				{Prefix: "/report", MinRole: "user"},
				{Prefix: "/admin", MinRole: "admin"},
			},
		},
		UI: pluginsdk.UISpec{
			Mode:          pluginsdk.RenderModeHybrid,
			ESMEntry:      "ui/dist/index.mjs",
			ESMCSS:        "ui/dist/style.css",
			IframeEntry:   "ui/dist/panel.html",
			MountProtocol: pluginsdk.MountProtocolMount,
		},
	}
}

func (p *AnnualReportPlugin) buildSidebarNavLocked() []pluginsdk.SidebarNavItem {
	if !p.cfg.Enabled {
		return nil
	}
	perm := "admin"
	if p.cfg.AllowMemberAccess {
		perm = "user"
	}
	return []pluginsdk.SidebarNavItem{
		{
			NavKey:     "main",
			Title:      "年度报告",
			Icon:       "sparkles",
			Section:    "discover",
			Permission: perm,
			Order:      25,
		},
	}
}

func (p *AnnualReportPlugin) buildCronJobsLocked() []pluginsdk.CronJobSpec {
	if !p.cfg.Enabled || !p.cfg.EnableCronDigest {
		return nil
	}
	return []pluginsdk.CronJobSpec{
		{
			ID:          "year_end_digest",
			Name:        "年末光影年鉴自动快照与战报推送",
			Expr:        p.cfg.CronExpr,
			Description: "定时冻结年度三源报告快照并向通知渠道推送精选图文战报",
		},
	}
}

func (p *AnnualReportPlugin) Init(ctx context.Context, host *pluginsdk.HostClient, req pluginsdk.InitRequest) (*pluginsdk.InitResponse, error) {
	cfg := parseConfigFromMap(req.Config)
	supported := req.HasHostFeature(pluginsdk.HostFeatureAnnualStats)
	if !supported && host != nil {
		supported = host.HasHostFeature(ctx, pluginsdk.HostFeatureAnnualStats)
	}

	p.mu.Lock()
	p.cfg = cfg
	p.host = host
	p.hostSupported = supported
	p.superuser = strings.TrimSpace(req.Superuser)
	nav := p.buildSidebarNavLocked()
	crons := p.buildCronJobsLocked()
	p.mu.Unlock()

	return &pluginsdk.InitResponse{
		OK:         true,
		Enabled:    cfg.Enabled,
		SidebarNav: nav,
		CronJobs:   crons,
	}, nil
}

func (p *AnnualReportPlugin) RuntimeStatus(_ context.Context) (bool, []pluginsdk.SidebarNavItem, []pluginsdk.CronJobSpec) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.cfg.Enabled, p.buildSidebarNavLocked(), p.buildCronJobsLocked()
}

func (p *AnnualReportPlugin) OnCron(ctx context.Context, jobID string) error {
	p.mu.RLock()
	enabled := p.cfg.Enabled && p.cfg.EnableCronDigest
	super := p.superuser
	p.mu.RUnlock()
	if !enabled {
		return nil
	}
	if jobID == "year_end_digest" || jobID == "" {
		return p.sendAnnualDigestNotification(ctx, super, pushDigestRequest{
			PeriodKey: fmt.Sprintf("year:%d", time.Now().Year()),
			Source:    "all",
			Scope:     "global",
		})
	}
	return nil
}

func (p *AnnualReportPlugin) Stop(_ context.Context) error {
	return nil
}

// HandleAction 兼容 /api/v1/plugin/AnnualReport/action/* 管理动作调用。
func (p *AnnualReportPlugin) HandleAction(ctx context.Context, req *pluginsdk.ActionRequest) *pluginsdk.ActionResponse {
	act := strings.TrimRight(strings.TrimSpace(req.Action), "/")
	switch {
	case act == "/config" && req.Method == http.MethodGet:
		if !req.IsSuperuser {
			return pluginsdk.JSON(http.StatusForbidden, pluginsdk.APIResponse{Success: false, Message: "仅管理员可读取插件设置"})
		}
		p.mu.RLock()
		cfg := p.cfg
		p.mu.RUnlock()
		return pluginsdk.OK(cfg)

	case act == "/config" && (req.Method == http.MethodPost || req.Method == http.MethodPut):
		if !req.IsSuperuser {
			return pluginsdk.JSON(http.StatusForbidden, pluginsdk.APIResponse{Success: false, Message: "仅管理员可修改插件设置"})
		}
		return p.saveConfigBytes(ctx, req.Body)

	case act == "/report":
		bundle, err := p.buildAnnualReportBundle(ctx, req.Actor, req.IsSuperuser, reportQueryParams{
			PeriodKey:   req.Query["period"],
			Scope:       req.Query["scope"],
			MPUser:      req.Query["mp_user"],
			EmbyServer:  req.Query["emby_server"],
			EmbyUserID:  req.Query["emby_user_id"],
			EmbyUser:    req.Query["emby_user"],
			PlexServer:  req.Query["plex_server"],
			PlexAccount: req.Query["plex_account"],
			PlexUser:    req.Query["plex_user"],
			Force:       req.Query["refresh"] == "1" || req.Query["refresh"] == "true",
		})
		if err != nil {
			return pluginsdk.Fail("生成年度报告失败: " + err.Error())
		}
		return pluginsdk.OK(bundle)

	case act == "/push-digest" && req.Method == http.MethodPost:
		if !req.IsSuperuser {
			return pluginsdk.JSON(http.StatusForbidden, pluginsdk.APIResponse{Success: false, Message: "仅管理员可触发通知渠道战报推送"})
		}
		var pushReq pushDigestRequest
		if len(req.Body) > 0 {
			_ = json.Unmarshal(req.Body, &pushReq)
		}
		if err := p.sendAnnualDigestNotification(ctx, req.Actor, pushReq); err != nil {
			return pluginsdk.Fail("推送年度战报失败: " + err.Error())
		}
		return pluginsdk.OK(nil, "年度战报已推送至通知渠道")
	}
	return pluginsdk.JSON(http.StatusNotFound, pluginsdk.APIResponse{Success: false, Message: "未知动作: " + act})
}

func (p *AnnualReportPlugin) saveConfigBytes(ctx context.Context, body []byte) *pluginsdk.ActionResponse {
	p.mu.RLock()
	merged := p.cfg.toMap()
	host := p.host
	p.mu.RUnlock()

	var incoming map[string]any
	if err := json.Unmarshal(body, &incoming); err != nil {
		return pluginsdk.JSON(http.StatusBadRequest, pluginsdk.APIResponse{Success: false, Message: "配置 JSON 格式无效"})
	}
	for k, v := range incoming {
		merged[k] = v
	}
	nextCfg := parseConfigFromMap(merged)
	if host != nil {
		if err := host.ConfigSave(ctx, nextCfg.toMap()); err != nil {
			return pluginsdk.Fail("保存配置失败: " + err.Error())
		}
	}
	p.mu.Lock()
	p.cfg = nextCfg
	p.mu.Unlock()
	return pluginsdk.OK(nextCfg, "光影年鉴设置已保存并立即生效")
}

// ServeProxyHTTP 处理 /api/v1/plugin/proxy/AnnualReport/*（支持普通成员 /report 与超管 /admin/*）。
func (p *AnnualReportPlugin) ServeProxyHTTP(w http.ResponseWriter, r *http.Request) {
	actor := strings.TrimSpace(r.Header.Get(pluginsdk.HeaderActor))
	role := strings.ToLower(strings.TrimSpace(r.Header.Get(pluginsdk.HeaderRole)))
	isSuperHeader := strings.ToLower(strings.TrimSpace(r.Header.Get(pluginsdk.HeaderIsSuperuser)))
	isSuper := role == "admin" || isSuperHeader == "true" || isSuperHeader == "1"

	cleanPath := "/" + strings.Trim(strings.TrimSpace(r.URL.Path), "/")

	p.mu.RLock()
	enabled := p.cfg.Enabled
	allowMember := p.cfg.AllowMemberAccess
	p.mu.RUnlock()

	if !isSuper && (!enabled || !allowMember) {
		writeProxyJSON(w, http.StatusForbidden, pluginsdk.APIResponse{
			Success: false,
			Message: "管理员当前未开放家庭成员年度报告访问",
		})
		return
	}

	switch {
	case (cleanPath == "/report" || cleanPath == "/report/bundle") && r.Method == http.MethodGet:
		q := r.URL.Query()
		bundle, err := p.buildAnnualReportBundle(r.Context(), actor, isSuper, reportQueryParams{
			PeriodKey:   q.Get("period"),
			Scope:       q.Get("scope"),
			MPUser:      q.Get("mp_user"),
			EmbyServer:  q.Get("emby_server"),
			EmbyUserID:  q.Get("emby_user_id"),
			EmbyUser:    q.Get("emby_user"),
			PlexServer:  q.Get("plex_server"),
			PlexAccount: q.Get("plex_account"),
			PlexUser:    q.Get("plex_user"),
			Force:       q.Get("refresh") == "1" || strings.EqualFold(q.Get("refresh"), "true"),
		})
		if err != nil {
			writeProxyJSON(w, http.StatusOK, pluginsdk.APIResponse{
				Success: false,
				Message: "生成年度报告失败: " + err.Error(),
			})
			return
		}
		writeProxyJSON(w, http.StatusOK, pluginsdk.APIResponse{
			Success: true,
			Data:    bundle,
		})
		return

	case cleanPath == "/admin/config":
		if !isSuper {
			writeProxyJSON(w, http.StatusForbidden, pluginsdk.APIResponse{Success: false, Message: "需要管理员权限"})
			return
		}
		if r.Method == http.MethodGet {
			p.mu.RLock()
			cfg := p.cfg
			p.mu.RUnlock()
			writeProxyJSON(w, http.StatusOK, pluginsdk.APIResponse{Success: true, Data: cfg})
			return
		}
		if r.Method == http.MethodPut || r.Method == http.MethodPost {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				writeProxyJSON(w, http.StatusBadRequest, pluginsdk.APIResponse{Success: false, Message: "读取请求体失败"})
				return
			}
			actResp := p.saveConfigBytes(r.Context(), raw)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(actResp.StatusCode)
			_, _ = w.Write(actResp.Body)
			return
		}

	case cleanPath == "/admin/push-digest" && r.Method == http.MethodPost:
		if !isSuper {
			writeProxyJSON(w, http.StatusForbidden, pluginsdk.APIResponse{Success: false, Message: "需要管理员权限"})
			return
		}
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 256<<10))
		var pushReq pushDigestRequest
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &pushReq)
		}
		if err := p.sendAnnualDigestNotification(r.Context(), actor, pushReq); err != nil {
			writeProxyJSON(w, http.StatusOK, pluginsdk.APIResponse{
				Success: false,
				Message: "推送年度战报失败: " + err.Error(),
			})
			return
		}
		writeProxyJSON(w, http.StatusOK, pluginsdk.APIResponse{
			Success: true,
			Message: "年度战报已推送至通知渠道",
		})
		return
	}

	writeProxyJSON(w, http.StatusNotFound, pluginsdk.APIResponse{
		Success: false,
		Message: "未知接口路径: " + cleanPath,
	})
}

func writeProxyJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
