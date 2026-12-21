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
	mtorrentSchemaName  = "MTorrent"
	mtorrentProfilePath = "/member/profile"
)

func isMTorrentSite(site pluginsdk.SiteSummary) bool {
	return strings.EqualFold(strings.TrimSpace(site.Schema), mtorrentSchemaName)
}

type mtorrentEnvelope struct {
	Code    any             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (e mtorrentEnvelope) normalizedCode() string {
	switch tv := e.Code.(type) {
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

func (e *SignEngine) signMTorrent(
	_ context.Context,
	site pluginsdk.SiteSummary,
	baseRes SiteSignResult,
) (SiteSignResult, bool, time.Duration) {
	res := baseRes
	res.Action = ActionSignIn
	if !site.HasAPIKey {
		res.Status = StatusCookieExpired
		res.Strategy = "api:mtorrent:missing_key"
		res.Message = "未配置 API Key，请在站点管理中填写 API Key"
		return res, false, 0
	}
	res.Status = StatusFailed
	res.Strategy = "signin:unsupported"
	res.Message = "该站点（MTorrent）不支持每日签到，请在站点看板关闭「签到」并改用「模拟登录」执行 API 保活"
	return res, false, 0
}

func (e *SignEngine) loginMTorrent(
	ctx context.Context,
	site pluginsdk.SiteSummary,
	cfg AutoSignInConfig,
	baseRes SiteSignResult,
) (SiteSignResult, bool, time.Duration) {
	if !site.HasAPIKey {
		res := baseRes
		res.Action = ActionLogin
		res.Status = StatusCookieExpired
		res.Strategy = "api:mtorrent:missing_key"
		res.Message = "未配置 API Key，请在站点管理中填写 API Key"
		return res, false, 0
	}

	resp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
		SiteID:         site.ID,
		Method:         http.MethodPost,
		Target:         pluginsdk.SiteFetchTargetAPI,
		URL:            mtorrentProfilePath,
		Headers:        map[string]string{"Accept": "application/json"},
		TimeoutSeconds: cfg.TimeoutSec,
	})
	if err != nil {
		res := baseRes
		res.Action = ActionLogin
		res.Strategy = "api:mtorrent:" + mtorrentProfilePath
		if strings.Contains(err.Error(), "未配置 API Key") {
			res.Status = StatusCookieExpired
			res.Strategy = "api:mtorrent:missing_key"
			res.Message = "未配置 API Key，请在站点管理中填写 API Key"
			return res, false, 0
		}
		res.Status = StatusFailed
		res.Message = fmt.Sprintf("API 连通性校验请求失败: %v", err)
		if errors.Is(err, pluginsdk.ErrForbidden) || errors.Is(err, pluginsdk.ErrPolicyBlocked) {
			return res, false, 0
		}
		return res, true, 0
	}
	return classifyMTorrentProfileResponse(baseRes, resp, e.nowFn())
}

func classifyMTorrentProfileResponse(base SiteSignResult, resp *pluginsdk.SiteFetchResponse, now time.Time) (SiteSignResult, bool, time.Duration) {
	res := base
	res.Action = ActionLogin
	res.Strategy = "api:mtorrent:" + mtorrentProfilePath
	if resp == nil {
		res.Status = StatusFailed
		res.Message = "站点接口未返回有效响应"
		return res, true, 0
	}
	res.HTTPStatus = resp.StatusCode

	body := decodeResponseBody(resp.Body, resp.ContentType)
	rawLower := strings.ToLower(body)
	if (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusServiceUnavailable) &&
		containsAny(rawLower, defaultCFKeywords) {
		res.Status = StatusCloudflare
		res.Message = fmt.Sprintf("API 校验命中 Cloudflare 人机质询（HTTP %d）", resp.StatusCode)
		return res, false, 0
	}

	var env mtorrentEnvelope
	hasEnv := strings.HasPrefix(strings.TrimSpace(body), "{") && json.Unmarshal([]byte(strings.TrimSpace(body)), &env) == nil && env.Code != nil
	codeStr := env.normalizedCode()
	codeUpper := strings.ToUpper(codeStr)
	envMsg := sanitizeUpstreamMessage(env.Message, 160)

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
		(hasEnv && (codeStr == "401" || codeStr == "403" || codeStr == "401001" || codeStr == "403001" ||
			codeStr == "10001" || codeUpper == "UNAUTHORIZED" || codeUpper == "UNAUTHENTICATED")) {
		res.Status = StatusCookieExpired
		res.Message = formatMTorrentStatusMessage("API Key 无效、已撤销或无权访问，请检查站点管理中的 API Key", resp.StatusCode, hasEnv, codeStr, envMsg)
		return res, false, 0
	}

	if resp.StatusCode == http.StatusTooManyRequests || (hasEnv && codeStr == "429") {
		retryAfter, tooLong, displaySecs := parseRetryAfterHeader(resp.Headers, now)
		res.Status = StatusFailed
		if tooLong {
			if displaySecs > 0 {
				res.Message = fmt.Sprintf("触发站点接口频率限制（HTTP %d，Retry-After %ds 超过单次重试等待上限）", resp.StatusCode, displaySecs)
			} else {
				res.Message = fmt.Sprintf("触发站点接口频率限制（HTTP %d，Retry-After 超过单次重试等待上限）", resp.StatusCode)
			}
			return res, false, 0
		}
		if displaySecs > 0 {
			res.Message = fmt.Sprintf("触发站点接口频率限制（HTTP %d，Retry-After %ds）", resp.StatusCode, displaySecs)
		} else {
			res.Message = fmt.Sprintf("触发站点接口频率限制（HTTP %d）", resp.StatusCode)
		}
		return res, true, retryAfter
	}

	if resp.StatusCode >= http.StatusInternalServerError || (hasEnv && (codeStr == "500" || codeStr == "503")) {
		res.Status = StatusFailed
		res.Message = formatMTorrentStatusMessage("站点接口暂时不可用", resp.StatusCode, hasEnv, codeStr, envMsg)
		return res, true, 0
	}

	if resp.StatusCode == http.StatusOK && hasEnv && codeStr == "0" {
		var dataObj map[string]any
		if len(env.Data) == 0 || json.Unmarshal(env.Data, &dataObj) != nil || len(dataObj) == 0 {
			res.Status = StatusFailed
			res.Message = "API 连通性校验响应数据结构异常"
			return res, false, 0
		}
		res.Status = StatusLoggedIn
		res.Message = "API 连通性校验有效"
		return res, false, 0
	}

	res.Status = StatusFailed
	res.Message = formatMTorrentStatusMessage("API 连通性校验失败", resp.StatusCode, hasEnv, codeStr, envMsg)
	return res, false, 0
}

func formatMTorrentStatusMessage(prefix string, httpStatus int, hasEnv bool, codeStr, envMsg string) string {
	detail := fmt.Sprintf("HTTP %d", httpStatus)
	if hasEnv && codeStr != "" && codeStr != "0" {
		detail = fmt.Sprintf("HTTP %d / code %s", httpStatus, codeStr)
	}
	if envMsg != "" {
		detail += "：" + envMsg
	}
	return fmt.Sprintf("%s（%s）", prefix, detail)
}
