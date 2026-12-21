package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	tnodeSchemaName     = "TNode"
	tnodeUserInfoPath   = "/api/user/getInfo"
	tnodeFireMagicPath  = "/api/gaming/fireGenshinCharacterMagic"
	tnodeFireMagicBody  = `{"all":1,"resetModal":false}`
)

func isTNodeSite(site pluginsdk.SiteSummary) bool {
	return strings.EqualFold(strings.TrimSpace(site.Schema), tnodeSchemaName)
}

type tnodeEnvelope struct {
	Status  int             `json:"status"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type tnodeFireMagicData struct {
	Code  string  `json:"code"`
	Bonus float64 `json:"bonus"`
}

func (e *SignEngine) loginTNode(
	ctx context.Context,
	site pluginsdk.SiteSummary,
	cfg AutoSignInConfig,
	baseRes SiteSignResult,
) (SiteSignResult, bool, time.Duration) {
	_, failRes, retryable := e.verifyTNodeSession(ctx, site, cfg, baseRes, ActionLogin)
	if failRes != nil {
		return *failRes, retryable, 0
	}
	res := baseRes
	res.Action = ActionLogin
	res.Status = StatusLoggedIn
	res.Strategy = "tnode:" + tnodeUserInfoPath
	res.HTTPStatus = http.StatusOK
	res.Message = "模拟登录成功，TNode 登录态有效"
	return res, false, 0
}

func (e *SignEngine) signTNode(
	ctx context.Context,
	site pluginsdk.SiteSummary,
	cfg AutoSignInConfig,
	baseRes SiteSignResult,
) (SiteSignResult, bool, time.Duration) {
	csrf, failRes, retryable := e.verifyTNodeSession(ctx, site, cfg, baseRes, ActionSignIn)
	if failRes != nil {
		return *failRes, retryable, 0
	}

	headers := buildSiteHeadersWithExtras(site, "application/json", "/", map[string]string{
		"Accept":           "application/json",
		"X-CSRF-TOKEN":     csrf,
		"X-Requested-With": "XMLHttpRequest",
	})
	resp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
		SiteID:         site.ID,
		Method:         http.MethodPost,
		URL:            tnodeFireMagicPath,
		Headers:        headers,
		Body:           tnodeFireMagicBody,
		TimeoutSeconds: cfg.TimeoutSec,
	})
	if err != nil {
		res := baseRes
		res.Action = ActionSignIn
		res.Status = StatusFailed
		res.Strategy = "tnode:" + tnodeFireMagicPath
		res.Message = fmt.Sprintf("请求 TNode 技能接口失败: %v", err)
		if errors.Is(err, pluginsdk.ErrForbidden) || errors.Is(err, pluginsdk.ErrPolicyBlocked) {
			return res, false, 0
		}
		return res, true, 0
	}
	return classifyTNodeFireMagicResponse(baseRes, resp)
}

func (e *SignEngine) verifyTNodeSession(
	ctx context.Context,
	site pluginsdk.SiteSummary,
	cfg AutoSignInConfig,
	baseRes SiteSignResult,
	action string,
) (string, *SiteSignResult, bool) {
	homeResp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
		SiteID:         site.ID,
		Method:         http.MethodGet,
		URL:            "/",
		Headers:        buildSiteHeaders(site, ""),
		TimeoutSeconds: cfg.TimeoutSec,
	})
	if err != nil {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:/"
		res.Message = fmt.Sprintf("访问 TNode 首页失败: %v", err)
		if errors.Is(err, pluginsdk.ErrForbidden) || errors.Is(err, pluginsdk.ErrPolicyBlocked) {
			return "", &res, false
		}
		return "", &res, true
	}
	if homeResp == nil {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:/"
		res.Message = "访问 TNode 首页未返回有效响应"
		return "", &res, true
	}

	body := decodeResponseBody(homeResp.Body, homeResp.ContentType)
	rawLower := strings.ToLower(body)

	if (homeResp.StatusCode == http.StatusForbidden || homeResp.StatusCode == http.StatusServiceUnavailable) &&
		containsAny(rawLower, defaultCFKeywords) {
		res := baseRes
		res.Action = action
		res.Status = StatusCloudflare
		res.Strategy = "tnode:/"
		res.HTTPStatus = homeResp.StatusCode
		res.Message = fmt.Sprintf("命中 Cloudflare 人机质询（HTTP %d）", homeResp.StatusCode)
		return "", &res, false
	}
	if homeResp.StatusCode == http.StatusUnauthorized || isLoginRedirectURL(homeResp.FinalURL) {
		res := baseRes
		res.Action = action
		res.Status = StatusCookieExpired
		res.Strategy = "tnode:/"
		res.HTTPStatus = homeResp.StatusCode
		res.Message = "Cookie 已失效（站点重定向至登录页或返回未授权）"
		refineMissingCookieResult(&res, site)
		return "", &res, false
	}
	if homeResp.StatusCode >= http.StatusInternalServerError {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:/"
		res.HTTPStatus = homeResp.StatusCode
		res.Message = fmt.Sprintf("TNode 站点服务暂时不可用（HTTP %d）", homeResp.StatusCode)
		return "", &res, true
	}
	if homeResp.StatusCode >= http.StatusBadRequest {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:/"
		res.HTTPStatus = homeResp.StatusCode
		res.Message = fmt.Sprintf("访问 TNode 首页异常（HTTP %d）", homeResp.StatusCode)
		return "", &res, false
	}

	doc := parseHTMLDocument(body)
	csrf := strings.TrimSpace(doc.CSRFToken)
	if csrf == "" {
		res := baseRes
		res.Action = action
		res.Strategy = "tnode:/"
		res.HTTPStatus = homeResp.StatusCode
		if hasVisiblePasswordInput(body) || containsAny(rawLower, defaultLoginKeywords) {
			res.Status = StatusCookieExpired
			res.Message = "Cookie 已失效（站点返回登录页，请更新站点 Cookie）"
			refineMissingCookieResult(&res, site)
			return "", &res, false
		}
		res.Status = StatusFailed
		res.Message = "未从 TNode 站点首页获取到 CSRF Token"
		return "", &res, false
	}

	infoResp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
		SiteID: site.ID,
		Method: http.MethodGet,
		URL:    tnodeUserInfoPath,
		Headers: buildSiteHeadersWithExtras(site, "", "/", map[string]string{
			"Accept":           "application/json",
			"X-CSRF-TOKEN":     csrf,
			"X-Requested-With": "XMLHttpRequest",
		}),
		TimeoutSeconds: cfg.TimeoutSec,
	})
	if err != nil {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.Message = fmt.Sprintf("校验 TNode 会话失败: %v", err)
		if errors.Is(err, pluginsdk.ErrForbidden) || errors.Is(err, pluginsdk.ErrPolicyBlocked) {
			return "", &res, false
		}
		return "", &res, true
	}
	if infoResp == nil {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.Message = "校验 TNode 会话未返回有效响应"
		return "", &res, true
	}

	infoBody := decodeResponseBody(infoResp.Body, infoResp.ContentType)
	infoLower := strings.ToLower(infoBody)
	if (infoResp.StatusCode == http.StatusForbidden || infoResp.StatusCode == http.StatusServiceUnavailable) &&
		containsAny(infoLower, defaultCFKeywords) {
		res := baseRes
		res.Action = action
		res.Status = StatusCloudflare
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.HTTPStatus = infoResp.StatusCode
		res.Message = fmt.Sprintf("命中 Cloudflare 人机质询（HTTP %d）", infoResp.StatusCode)
		return "", &res, false
	}
	if infoResp.StatusCode == http.StatusUnauthorized || infoResp.StatusCode == http.StatusForbidden || isLoginRedirectURL(infoResp.FinalURL) {
		res := baseRes
		res.Action = action
		res.Status = StatusCookieExpired
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.HTTPStatus = infoResp.StatusCode
		res.Message = "Cookie 已失效（TNode 会话鉴权失败，请更新站点 Cookie）"
		refineMissingCookieResult(&res, site)
		return "", &res, false
	}
	if infoResp.StatusCode >= http.StatusInternalServerError {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.HTTPStatus = infoResp.StatusCode
		res.Message = fmt.Sprintf("TNode 用户信息接口暂时不可用（HTTP %d）", infoResp.StatusCode)
		return "", &res, true
	}

	var env tnodeEnvelope
	if err := json.Unmarshal([]byte(strings.TrimSpace(infoBody)), &env); err != nil {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.HTTPStatus = infoResp.StatusCode
		res.Message = fmt.Sprintf("解析 TNode 会话响应失败（HTTP %d）", infoResp.StatusCode)
		return "", &res, false
	}

	codeUpper := strings.ToUpper(strings.TrimSpace(env.Code))
	if env.Status == http.StatusUnauthorized || env.Status == http.StatusForbidden ||
		codeUpper == "UNAUTHORIZED" || codeUpper == "UNAUTHENTICATED" || codeUpper == "NOT_LOGIN" {
		res := baseRes
		res.Action = action
		res.Status = StatusCookieExpired
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.HTTPStatus = infoResp.StatusCode
		res.Message = "Cookie 已失效（TNode 会话已过期，请更新站点 Cookie）"
		refineMissingCookieResult(&res, site)
		return "", &res, false
	}

	if infoResp.StatusCode == http.StatusOK && (env.Status == 0 || env.Status == http.StatusOK) &&
		len(env.Data) > 0 && strings.TrimSpace(string(env.Data)) != "null" && strings.TrimSpace(string(env.Data)) != "{}" {
		return csrf, nil, false
	}

	res := baseRes
	res.Action = action
	res.Status = StatusFailed
	res.Strategy = "tnode:" + tnodeUserInfoPath
	res.HTTPStatus = infoResp.StatusCode
	res.Message = formatTNodeStatusMessage("TNode 会话校验未通过", infoResp.StatusCode, env.Status, env.Code, env.Message)
	return "", &res, false
}

func classifyTNodeFireMagicResponse(base SiteSignResult, resp *pluginsdk.SiteFetchResponse) (SiteSignResult, bool, time.Duration) {
	res := base
	res.Action = ActionSignIn
	res.Strategy = "tnode:" + tnodeFireMagicPath
	if resp == nil {
		res.Status = StatusFailed
		res.Message = "TNode 技能接口未返回有效响应"
		return res, true, 0
	}
	res.HTTPStatus = resp.StatusCode

	body := decodeResponseBody(resp.Body, resp.ContentType)
	rawLower := strings.ToLower(body)
	if (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusServiceUnavailable) &&
		containsAny(rawLower, defaultCFKeywords) {
		res.Status = StatusCloudflare
		res.Message = fmt.Sprintf("命中 Cloudflare 人机质询（HTTP %d）", resp.StatusCode)
		return res, false, 0
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || isLoginRedirectURL(resp.FinalURL) {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（TNode 技能接口返回未授权）"
		return res, false, 0
	}
	if resp.StatusCode == http.StatusNotFound {
		res.Status = StatusFailed
		res.Strategy = "signin:unsupported"
		res.Message = "未检测到站点签到入口（TNode 登录态正常，不支持自动签到的站点可改用「模拟登录」）"
		return res, false, 0
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError {
		res.Status = StatusFailed
		res.Message = fmt.Sprintf("TNode 技能接口暂时不可用（HTTP %d）", resp.StatusCode)
		return res, true, 0
	}

	var env tnodeEnvelope
	if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &env); err != nil {
		res.Status = StatusFailed
		res.Message = fmt.Sprintf("解析 TNode 技能响应失败（HTTP %d）", resp.StatusCode)
		return res, false, 0
	}

	var data tnodeFireMagicData
	if len(env.Data) > 0 && strings.TrimSpace(string(env.Data)) != "null" {
		_ = json.Unmarshal(env.Data, &data)
	}
	codeUpper := strings.ToUpper(strings.TrimSpace(firstNonEmptyString(data.Code, env.Code)))

	if env.Status == http.StatusUnauthorized || env.Status == http.StatusForbidden ||
		codeUpper == "UNAUTHORIZED" || codeUpper == "UNAUTHENTICATED" {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（TNode 技能接口要求重新登录）"
		return res, false, 0
	}
	if env.Status == http.StatusNotFound || codeUpper == "NOT_FOUND" {
		res.Status = StatusFailed
		res.Strategy = "signin:unsupported"
		res.Message = "未检测到站点签到入口（TNode 登录态正常，不支持自动签到的站点可改用「模拟登录」）"
		return res, false, 0
	}

	if resp.StatusCode == http.StatusOK && (env.Status == 0 || env.Status == http.StatusOK) {
		if data.Bonus > 0 {
			res.Status = StatusSigned
			res.BonusText = fmt.Sprintf("获得 %s 灵石", formatPointsValue(data.Bonus))
			res.Message = fmt.Sprintf("技能释放成功 · %s", res.BonusText)
			return res, false, 0
		}
		res.Status = StatusAlready
		res.Message = "技能已释放或角色冷却中（登录态有效）"
		return res, false, 0
	}

	// 所有角色尚在冷却期（HTTP 400 常见业务码）视为今日已释放/冷却中
	if resp.StatusCode == http.StatusBadRequest && isTNodeMagicCooldownCode(codeUpper, env.Message) {
		res.Status = StatusAlready
		res.Message = "角色技能冷却中（登录态有效）"
		return res, false, 0
	}

	res.Status = StatusFailed
	res.Message = formatTNodeStatusMessage("TNode 技能释放失败", resp.StatusCode, env.Status, firstNonEmptyString(data.Code, env.Code), env.Message)
	return res, false, 0
}

func isTNodeMagicCooldownCode(codeUpper, msg string) bool {
	for _, kw := range []string{"COOLDOWN", "NO_CHARACTER", "NO_GENSHIN", "NOT_READY", "ALREADY", "ZERO", "TIME_LIMIT", "TOO_EARLY"} {
		if strings.Contains(codeUpper, kw) {
			return true
		}
	}
	ml := strings.ToLower(strings.TrimSpace(msg))
	for _, kw := range []string{"冷却", "cooldown", "无可释放", "已经释放", "已释放"} {
		if strings.Contains(ml, kw) {
			return true
		}
	}
	return false
}

func formatTNodeStatusMessage(prefix string, httpStatus, envStatus int, code, msg string) string {
	parts := []string{fmt.Sprintf("HTTP %d", httpStatus)}
	if envStatus > 0 && envStatus != httpStatus {
		parts = append(parts, fmt.Sprintf("status %d", envStatus))
	}
	if c := strings.TrimSpace(code); c != "" {
		parts = append(parts, c)
	}
	detail := strings.Join(parts, " / ")
	if m := strings.TrimSpace(msg); m != "" {
		detail += "：" + m
	}
	return fmt.Sprintf("%s（%s）", prefix, detail)
}
