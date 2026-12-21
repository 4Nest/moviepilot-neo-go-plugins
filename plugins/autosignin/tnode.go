package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	tnodeSchemaName    = "TNode"
	tnodeUserInfoPath  = "/api/user/getInfo"
	tnodeFireMagicPath = "/api/gaming/fireGenshinCharacterMagic"
	tnodeFireMagicBody = `{"all":1,"resetModal":false}`
)

func isTNodeSite(site pluginsdk.SiteSummary) bool {
	return strings.EqualFold(strings.TrimSpace(site.Schema), tnodeSchemaName)
}

type tnodeEnvelope struct {
	Status  *int            `json:"status"`
	Code    any             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (e tnodeEnvelope) statusVal() int {
	if e.Status == nil {
		return -1
	}
	return *e.Status
}

func (e tnodeEnvelope) normalizedCode() string {
	return normalizeAnyCode(e.Code)
}

func normalizeAnyCode(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case float64:
		if tv == float64(int64(tv)) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	default:
		return ""
	}
}

func isTNodeAuthCode(codeUpper string) bool {
	return codeUpper == "UNAUTHORIZED" || codeUpper == "UNAUTHENTICATED" || codeUpper == "NOT_LOGIN" || codeUpper == "401"
}

type tnodeFireMagicData struct {
	Code    any     `json:"code"`
	Message string  `json:"message"`
	Bonus   float64 `json:"bonus"`
}

func (e *SignEngine) loginTNode(
	ctx context.Context,
	site pluginsdk.SiteSummary,
	cfg AutoSignInConfig,
	baseRes SiteSignResult,
) (SiteSignResult, bool, time.Duration) {
	_, failRes, retryable, retryAfter := e.verifyTNodeSession(ctx, site, cfg, baseRes, ActionLogin)
	if failRes != nil {
		return *failRes, retryable, retryAfter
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
	csrf, failRes, retryable, retryAfter := e.verifyTNodeSession(ctx, site, cfg, baseRes, ActionSignIn)
	if failRes != nil {
		return *failRes, retryable, retryAfter
	}
	if csrf == "" {
		res := baseRes
		res.Action = ActionSignIn
		res.Status = StatusFailed
		res.Strategy = "tnode:/"
		res.Message = "未从 TNode 站点首页获取到 CSRF Token（登录态有效，可改用「模拟登录」保活）"
		return res, false, 0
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
	return classifyTNodeFireMagicResponse(baseRes, site, resp, e.nowFn())
}

func (e *SignEngine) verifyTNodeSession(
	ctx context.Context,
	site pluginsdk.SiteSummary,
	cfg AutoSignInConfig,
	baseRes SiteSignResult,
	action string,
) (string, *SiteSignResult, bool, time.Duration) {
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
			return "", &res, false, 0
		}
		return "", &res, true, 0
	}
	if homeResp == nil {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:/"
		res.Message = "访问 TNode 首页未返回有效响应"
		return "", &res, true, 0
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
		return "", &res, false, 0
	}
	if homeResp.StatusCode == http.StatusUnauthorized || isLoginRedirectURL(homeResp.FinalURL) {
		res := baseRes
		res.Action = action
		res.Status = StatusCookieExpired
		res.Strategy = "tnode:/"
		res.HTTPStatus = homeResp.StatusCode
		res.Message = "Cookie 已失效（站点重定向至登录页或返回未授权）"
		refineMissingCookieResult(&res, site)
		return "", &res, false, 0
	}
	if homeResp.StatusCode == http.StatusTooManyRequests {
		res, retryable, wait := buildTNodeRateLimitResult(baseRes, action, "tnode:/", homeResp, e.nowFn())
		return "", &res, retryable, wait
	}
	if homeResp.StatusCode >= http.StatusInternalServerError {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:/"
		res.HTTPStatus = homeResp.StatusCode
		res.Message = fmt.Sprintf("TNode 站点服务暂时不可用（HTTP %d）", homeResp.StatusCode)
		return "", &res, true, 0
	}
	if homeResp.StatusCode >= http.StatusBadRequest {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:/"
		res.HTTPStatus = homeResp.StatusCode
		res.Message = fmt.Sprintf("访问 TNode 首页异常（HTTP %d）", homeResp.StatusCode)
		return "", &res, false, 0
	}

	doc := parseHTMLDocument(body)
	csrf := strings.TrimSpace(doc.CSRFToken)
	if csrf == "" && (hasVisiblePasswordInput(body) || containsAny(rawLower, defaultLoginKeywords)) {
		res := baseRes
		res.Action = action
		res.Strategy = "tnode:/"
		res.HTTPStatus = homeResp.StatusCode
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（站点返回登录页，请更新站点 Cookie）"
		refineMissingCookieResult(&res, site)
		return "", &res, false, 0
	}

	infoExtras := map[string]string{
		"Accept":           "application/json",
		"X-Requested-With": "XMLHttpRequest",
	}
	if csrf != "" {
		infoExtras["X-CSRF-TOKEN"] = csrf
	}
	infoResp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
		SiteID:         site.ID,
		Method:         http.MethodGet,
		URL:            tnodeUserInfoPath,
		Headers:        buildSiteHeadersWithExtras(site, "", "/", infoExtras),
		TimeoutSeconds: cfg.TimeoutSec,
	})
	if err != nil {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.Message = fmt.Sprintf("校验 TNode 会话失败: %v", err)
		if errors.Is(err, pluginsdk.ErrForbidden) || errors.Is(err, pluginsdk.ErrPolicyBlocked) {
			return "", &res, false, 0
		}
		return "", &res, true, 0
	}
	if infoResp == nil {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.Message = "校验 TNode 会话未返回有效响应"
		return "", &res, true, 0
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
		return "", &res, false, 0
	}
	if infoResp.StatusCode == http.StatusUnauthorized || infoResp.StatusCode == http.StatusForbidden || isLoginRedirectURL(infoResp.FinalURL) {
		res := baseRes
		res.Action = action
		res.Status = StatusCookieExpired
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.HTTPStatus = infoResp.StatusCode
		res.Message = "Cookie 已失效（TNode 会话鉴权失败，请更新站点 Cookie）"
		refineMissingCookieResult(&res, site)
		return "", &res, false, 0
	}
	if infoResp.StatusCode == http.StatusTooManyRequests {
		res, retryable, wait := buildTNodeRateLimitResult(baseRes, action, "tnode:"+tnodeUserInfoPath, infoResp, e.nowFn())
		return "", &res, retryable, wait
	}
	if infoResp.StatusCode >= http.StatusInternalServerError {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.HTTPStatus = infoResp.StatusCode
		res.Message = fmt.Sprintf("TNode 用户信息接口暂时不可用（HTTP %d）", infoResp.StatusCode)
		return "", &res, true, 0
	}

	var env tnodeEnvelope
	if err := json.Unmarshal([]byte(strings.TrimSpace(infoBody)), &env); err != nil {
		res := baseRes
		res.Action = action
		res.Status = StatusFailed
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.HTTPStatus = infoResp.StatusCode
		if csrf == "" {
			res.Message = "未从 TNode 站点首页获取到 CSRF Token，且会话接口未返回 JSON"
		} else {
			res.Message = fmt.Sprintf("解析 TNode 会话响应失败（HTTP %d）", infoResp.StatusCode)
		}
		return "", &res, false, 0
	}

	var dataObj map[string]any
	if len(env.Data) > 0 && strings.TrimSpace(string(env.Data)) != "null" {
		_ = json.Unmarshal(env.Data, &dataObj)
	}
	dataCode := normalizeAnyCode(dataObj["code"])
	dataMsg, _ := dataObj["message"].(string)
	effectiveCode := firstNonEmptyString(dataCode, env.normalizedCode())
	codeUpper := strings.ToUpper(strings.TrimSpace(effectiveCode))
	effectiveMsg := firstNonEmptyString(dataMsg, env.Message)

	envStatus := env.statusVal()
	if envStatus == http.StatusUnauthorized || envStatus == http.StatusForbidden || isTNodeAuthCode(codeUpper) {
		res := baseRes
		res.Action = action
		res.Status = StatusCookieExpired
		res.Strategy = "tnode:" + tnodeUserInfoPath
		res.HTTPStatus = infoResp.StatusCode
		res.Message = "Cookie 已失效（TNode 会话已过期，请更新站点 Cookie）"
		refineMissingCookieResult(&res, site)
		return "", &res, false, 0
	}

	if infoResp.StatusCode == http.StatusOK && env.Status != nil && (envStatus == 0 || envStatus == http.StatusOK) &&
		len(dataObj) > 0 && !isTNodeErrorCode(codeUpper) {
		return csrf, nil, false, 0
	}

	res := baseRes
	res.Action = action
	res.Status = StatusFailed
	res.Strategy = "tnode:" + tnodeUserInfoPath
	res.HTTPStatus = infoResp.StatusCode
	res.Message = formatTNodeStatusMessage("TNode 会话校验未通过", infoResp.StatusCode, envStatus, effectiveCode, effectiveMsg)
	return "", &res, false, 0
}

func classifyTNodeFireMagicResponse(
	base SiteSignResult,
	site pluginsdk.SiteSummary,
	resp *pluginsdk.SiteFetchResponse,
	now time.Time,
) (SiteSignResult, bool, time.Duration) {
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
	trimmedBody := strings.TrimSpace(body)
	rawLower := strings.ToLower(trimmedBody)

	if (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusServiceUnavailable) &&
		containsAny(rawLower, defaultCFKeywords) {
		res.Status = StatusCloudflare
		res.Message = fmt.Sprintf("命中 Cloudflare 人机质询（HTTP %d）", resp.StatusCode)
		return res, false, 0
	}
	if resp.StatusCode == http.StatusUnauthorized || isLoginRedirectURL(resp.FinalURL) {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（TNode 技能接口返回未授权）"
		refineMissingCookieResult(&res, site)
		return res, false, 0
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		res.Status = StatusFailed
		res.Strategy = "signin:unsupported"
		res.Message = "未检测到站点签到入口（TNode 登录态正常，不支持自动签到的站点可改用「模拟登录」）"
		return res, false, 0
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return buildTNodeRateLimitResult(base, ActionSignIn, "tnode:"+tnodeFireMagicPath, resp, now)
	}
	if resp.StatusCode >= http.StatusInternalServerError {
		res.Status = StatusFailed
		res.Message = fmt.Sprintf("TNode 技能接口暂时不可用（HTTP %d）", resp.StatusCode)
		return res, true, 0
	}

	// 部分未启用原神技能模块的 TNode 站点会对未知 API 路由返回 SPA HTML 壳
	if strings.HasPrefix(rawLower, "<!doctype") || strings.HasPrefix(rawLower, "<html") {
		res.Status = StatusFailed
		res.Strategy = "signin:unsupported"
		res.Message = "未检测到站点签到入口（TNode 登录态正常，不支持自动签到的站点可改用「模拟登录」）"
		return res, false, 0
	}

	var env tnodeEnvelope
	if err := json.Unmarshal([]byte(trimmedBody), &env); err != nil {
		if resp.StatusCode == http.StatusForbidden {
			res.Status = StatusFailed
			res.Message = fmt.Sprintf("TNode 技能接口拒绝访问（HTTP %d，登录态正常，可能是站点未开放该功能或权限不足）", resp.StatusCode)
			return res, false, 0
		}
		res.Status = StatusFailed
		res.Message = fmt.Sprintf("解析 TNode 技能响应失败（HTTP %d）", resp.StatusCode)
		return res, false, 0
	}

	var data tnodeFireMagicData
	var dataObj map[string]any
	if len(env.Data) > 0 && strings.TrimSpace(string(env.Data)) != "null" {
		_ = json.Unmarshal(env.Data, &data)
		_ = json.Unmarshal(env.Data, &dataObj)
	}
	effectiveCode := firstNonEmptyString(normalizeAnyCode(data.Code), env.normalizedCode())
	codeUpper := strings.ToUpper(strings.TrimSpace(effectiveCode))
	effectiveMsg := firstNonEmptyString(data.Message, env.Message)
	envStatus := env.statusVal()

	if envStatus == http.StatusUnauthorized || isTNodeAuthCode(codeUpper) {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（TNode 技能接口要求重新登录）"
		refineMissingCookieResult(&res, site)
		return res, false, 0
	}
	if resp.StatusCode == http.StatusForbidden || envStatus == http.StatusForbidden {
		res.Status = StatusFailed
		res.Message = formatTNodeStatusMessage("TNode 技能接口拒绝访问（登录态正常，可能是权限或模块未开放）", resp.StatusCode, envStatus, effectiveCode, effectiveMsg)
		return res, false, 0
	}
	if envStatus == http.StatusNotFound || codeUpper == "NOT_FOUND" {
		res.Status = StatusFailed
		res.Strategy = "signin:unsupported"
		res.Message = "未检测到站点签到入口（TNode 登录态正常，不支持自动签到的站点可改用「模拟登录」）"
		return res, false, 0
	}

	// 所有角色尚在冷却期（HTTP 400 或业务 status=400 常见业务码）视为今日已释放/冷却中
	if (resp.StatusCode == http.StatusBadRequest || envStatus == http.StatusBadRequest) && isTNodeMagicCooldownCode(codeUpper, effectiveMsg) {
		res.Status = StatusAlready
		res.Message = "角色技能冷却中（登录态有效）"
		return res, false, 0
	}

	if resp.StatusCode == http.StatusOK && env.Status != nil && (envStatus == 0 || envStatus == http.StatusOK) && len(dataObj) > 0 {
		if data.Bonus > 0 && !isTNodeErrorCode(codeUpper) {
			res.Status = StatusSigned
			res.BonusText = fmt.Sprintf("获得 %s 灵石", formatPointsValue(data.Bonus))
			res.Message = fmt.Sprintf("技能释放成功 · %s", res.BonusText)
			return res, false, 0
		}
		if !isTNodeErrorCode(codeUpper) && (codeUpper == "" || strings.Contains(codeUpper, "SUCCESS") || isTNodeMagicCooldownCode(codeUpper, effectiveMsg)) {
			res.Status = StatusAlready
			res.Message = "技能已释放或角色冷却中（登录态有效）"
			return res, false, 0
		}
	}

	res.Status = StatusFailed
	res.Message = formatTNodeStatusMessage("TNode 技能释放失败", resp.StatusCode, envStatus, effectiveCode, effectiveMsg)
	return res, false, 0
}

func buildTNodeRateLimitResult(
	base SiteSignResult,
	action string,
	strategy string,
	resp *pluginsdk.SiteFetchResponse,
	now time.Time,
) (SiteSignResult, bool, time.Duration) {
	retryAfter, tooLong, displaySecs := parseRetryAfterHeader(resp.Headers, now)
	res := base
	res.Action = action
	res.Strategy = strategy
	res.HTTPStatus = resp.StatusCode
	res.Status = StatusFailed
	if tooLong {
		if displaySecs > 0 {
			res.Message = fmt.Sprintf("触发 TNode 接口频率限制（HTTP %d，Retry-After %ds 超过单次重试等待上限）", resp.StatusCode, displaySecs)
		} else {
			res.Message = fmt.Sprintf("触发 TNode 接口频率限制（HTTP %d，Retry-After 超过单次重试等待上限）", resp.StatusCode)
		}
		return res, false, 0
	}
	if displaySecs > 0 {
		res.Message = fmt.Sprintf("触发 TNode 接口频率限制（HTTP %d，Retry-After %ds）", resp.StatusCode, displaySecs)
	} else {
		res.Message = fmt.Sprintf("触发 TNode 接口频率限制（HTTP %d）", resp.StatusCode)
	}
	return res, true, retryAfter
}

func isTNodeErrorCode(codeUpper string) bool {
	if codeUpper == "" {
		return false
	}
	for _, kw := range []string{"FAIL", "ERROR", "INVALID", "DENIED", "FORBIDDEN", "EXCEPTION"} {
		if strings.Contains(codeUpper, kw) {
			return true
		}
	}
	return false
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
	if m := sanitizeUpstreamMessage(msg, 160); m != "" {
		detail += "：" + m
	}
	return fmt.Sprintf("%s（%s）", prefix, detail)
}
