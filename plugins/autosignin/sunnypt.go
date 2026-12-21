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
	sunnyPTSchemaName      = "SunnyPT"
	sunnyPTCheckInPath     = "/attendance/check-in"
	sunnyPTProfilePath     = "/profile"
	maxSunnyRetryAfterWait = 60 * time.Second
)

var shanghaiLocation = loadShanghaiLocation()

func loadShanghaiLocation() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil && loc != nil {
		return loc
	}
	return time.FixedZone("Asia/Shanghai", 8*3600)
}

func isSunnyPTSite(site pluginsdk.SiteSummary) bool {
	return strings.EqualFold(strings.TrimSpace(site.Schema), sunnyPTSchemaName)
}

// siteCalendarDate 返回站点的按日去重自然日：SunnyPT 统一按 Asia/Shanghai 判定自然日，
// 避免容器运行在 UTC 等非东八区时区时出现跨日漏签或误跳过。
func siteCalendarDate(site pluginsdk.SiteSummary, now time.Time) string {
	if isSunnyPTSite(site) {
		return now.In(shanghaiLocation).Format("2006-01-02")
	}
	return now.Format("2006-01-02")
}

type sunnyPTEnvelope struct {
	Code *int            `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func (e sunnyPTEnvelope) codeVal() int {
	if e.Code == nil {
		return -1
	}
	return *e.Code
}

type sunnyPTCheckInData struct {
	CheckedIn        bool     `json:"checked_in"`
	AlreadyCheckedIn bool     `json:"already_checked_in"`
	Date             string   `json:"date"`
	Points           float64  `json:"points"`
	BasePoints       *float64 `json:"base_points"`
	StreakBonus      *float64 `json:"streak_bonus"`
	Days             int      `json:"days"`
	TotalDays        int      `json:"total_days"`
}

type sunnyPTProfileData struct {
	ID              int64  `json:"id"`
	Username        string `json:"username"`
	Level           string `json:"level"`
	DownloadAllowed *bool  `json:"download_allowed"`
}

func (e *SignEngine) signSunnyPT(
	ctx context.Context,
	site pluginsdk.SiteSummary,
	cfg AutoSignInConfig,
	baseRes SiteSignResult,
) (SiteSignResult, bool, time.Duration) {
	baseRes.SignedDate = siteCalendarDate(site, e.nowFn())
	if !site.HasAPIKey {
		res := baseRes
		res.Status = StatusCookieExpired
		res.Strategy = "api:sunnypt:missing_key"
		res.Message = "未配置 API Key，请在站点管理中填写 API Key"
		return res, false, 0
	}

	resp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
		SiteID:         site.ID,
		Method:         http.MethodPost,
		Target:         pluginsdk.SiteFetchTargetAPI,
		URL:            sunnyPTCheckInPath,
		Headers:        map[string]string{"Accept": "application/json"},
		TimeoutSeconds: cfg.TimeoutSec,
	})
	if err != nil {
		return classifySunnyPTTransportError(baseRes, "api:sunnypt:"+sunnyPTCheckInPath, "签到", err)
	}
	return classifySunnyPTCheckInResponse(baseRes, resp, e.nowFn())
}

func (e *SignEngine) loginSunnyPT(
	ctx context.Context,
	site pluginsdk.SiteSummary,
	cfg AutoSignInConfig,
	baseRes SiteSignResult,
) (SiteSignResult, bool, time.Duration) {
	baseRes.SignedDate = siteCalendarDate(site, e.nowFn())
	if !site.HasAPIKey {
		res := baseRes
		res.Status = StatusCookieExpired
		res.Strategy = "api:sunnypt:missing_key"
		res.Message = "未配置 API Key，请在站点管理中填写 API Key"
		return res, false, 0
	}

	resp, err := e.fetcher.SiteFetch(ctx, pluginsdk.SiteFetchRequest{
		SiteID:         site.ID,
		Method:         http.MethodGet,
		Target:         pluginsdk.SiteFetchTargetAPI,
		URL:            sunnyPTProfilePath,
		Headers:        map[string]string{"Accept": "application/json"},
		TimeoutSeconds: cfg.TimeoutSec,
	})
	if err != nil {
		return classifySunnyPTTransportError(baseRes, "api:sunnypt:"+sunnyPTProfilePath, "API 连通性校验", err)
	}
	return classifySunnyPTProfileResponse(baseRes, resp, e.nowFn())
}

func classifySunnyPTTransportError(base SiteSignResult, strategy, label string, err error) (SiteSignResult, bool, time.Duration) {
	res := base
	res.Strategy = strategy
	msg := err.Error()
	if strings.Contains(msg, "未配置 API Key") {
		res.Status = StatusCookieExpired
		res.Strategy = "api:sunnypt:missing_key"
		res.Message = "未配置 API Key，请在站点管理中填写 API Key"
		return res, false, 0
	}
	res.Status = StatusFailed
	res.Message = fmt.Sprintf("%s请求失败: %v", label, err)
	if errors.Is(err, pluginsdk.ErrForbidden) || errors.Is(err, pluginsdk.ErrPolicyBlocked) {
		return res, false, 0
	}
	return res, true, 0
}

func classifySunnyPTCheckInResponse(base SiteSignResult, resp *pluginsdk.SiteFetchResponse, now time.Time) (SiteSignResult, bool, time.Duration) {
	res := base
	res.Action = ActionSignIn
	res.Strategy = "api:sunnypt:" + sunnyPTCheckInPath
	if resp == nil {
		res.Status = StatusFailed
		res.Message = "站点签到接口未返回有效响应"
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

	env, hasEnv := parseSunnyPTEnvelope(body)
	envCode := env.codeVal()
	envMsg := strings.TrimSpace(env.Msg)

	// 1. 401 / 401001：API Key 无效/已撤销或账号禁用，停止重试
	if resp.StatusCode == http.StatusUnauthorized || (hasEnv && (envCode == 401 || envCode == 401001)) {
		res.Status = StatusCookieExpired
		res.Message = formatSunnyPTStatusMessage("API Key 无效、已撤销或账号状态异常，请检查站点管理中的 API Key", resp.StatusCode, hasEnv, envCode, envMsg)
		return res, false, 0
	}
	if resp.StatusCode == http.StatusForbidden || (hasEnv && (envCode == 403 || envCode == 403001)) {
		res.Status = StatusCookieExpired
		res.Message = formatSunnyPTStatusMessage("API Key 无权访问签到接口，请检查账号权限或 API Key", resp.StatusCode, hasEnv, envCode, envMsg)
		return res, false, 0
	}

	// 2. 429 / 429001：频率限制，按 Retry-After 安全退避重试（超过 60s 上限时直接停止本次重试以免提前打爆限流）
	if resp.StatusCode == http.StatusTooManyRequests || (hasEnv && (envCode == 429 || envCode == 429001)) {
		retryAfter, tooLong, displaySecs := parseRetryAfterHeader(resp.Headers, now)
		res.Status = StatusFailed
		if tooLong {
			if displaySecs > 0 {
				res.Message = fmt.Sprintf("触发站点签到频率限制（HTTP %d，Retry-After %ds 超过单次重试等待上限）", resp.StatusCode, displaySecs)
			} else {
				res.Message = fmt.Sprintf("触发站点签到频率限制（HTTP %d，Retry-After 超过单次重试等待上限）", resp.StatusCode)
			}
			return res, false, 0
		}
		if displaySecs > 0 {
			res.Message = fmt.Sprintf("触发站点签到频率限制（HTTP %d，Retry-After %ds）", resp.StatusCode, displaySecs)
		} else {
			res.Message = fmt.Sprintf("触发站点签到频率限制（HTTP %d）", resp.StatusCode)
		}
		return res, true, retryAfter
	}

	// 3. 500 / 503：服务端或限流依赖异常，因接口按日幂等可安全退避重试
	if resp.StatusCode >= http.StatusInternalServerError || (hasEnv && (envCode == 500001 || envCode == 503001)) {
		res.Status = StatusFailed
		res.Message = formatSunnyPTStatusMessage("站点签到服务暂时不可用", resp.StatusCode, hasEnv, envCode, envMsg)
		return res, true, 0
	}

	// 4. 正常 200 且 code == 0
	if resp.StatusCode == http.StatusOK && hasEnv && envCode == 0 {
		var data sunnyPTCheckInData
		if len(env.Data) == 0 || string(env.Data) == "null" || json.Unmarshal(env.Data, &data) != nil || !data.CheckedIn {
			res.Status = StatusFailed
			res.Message = "站点签到接口返回数据结构异常"
			return res, false, 0
		}
		if isValidISODate(data.Date) {
			res.SignedDate = strings.TrimSpace(data.Date)
		}
		if data.Days > 0 && data.Days < 100000 {
			res.StreakDays = data.Days
		}

		if data.AlreadyCheckedIn {
			res.Status = StatusAlready
			if data.Points > 0 {
				res.BonusText = fmt.Sprintf("今日已获 %s 魔力", formatPointsValue(data.Points))
			}
			res.Message = formatSunnyPTSignDetail("今日已签到", data.Days, data.TotalDays, res.BonusText)
		} else {
			res.Status = StatusSigned
			res.BonusText = formatSunnyPTFirstPoints(data.Points, data.BasePoints, data.StreakBonus)
			res.Message = formatSunnyPTSignDetail("签到成功", data.Days, data.TotalDays, res.BonusText)
		}
		return res, false, 0
	}

	res.Status = StatusFailed
	res.Message = formatSunnyPTStatusMessage("站点签到接口返回异常", resp.StatusCode, hasEnv, envCode, envMsg)
	return res, false, 0
}

func classifySunnyPTProfileResponse(base SiteSignResult, resp *pluginsdk.SiteFetchResponse, now time.Time) (SiteSignResult, bool, time.Duration) {
	res := base
	res.Action = ActionLogin
	res.Strategy = "api:sunnypt:" + sunnyPTProfilePath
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

	env, hasEnv := parseSunnyPTEnvelope(body)
	envCode := env.codeVal()
	envMsg := strings.TrimSpace(env.Msg)

	if resp.StatusCode == http.StatusUnauthorized || (hasEnv && (envCode == 401 || envCode == 401001)) {
		res.Status = StatusCookieExpired
		res.Message = formatSunnyPTStatusMessage("API Key 无效、已撤销或账号状态异常，请检查站点管理中的 API Key", resp.StatusCode, hasEnv, envCode, envMsg)
		return res, false, 0
	}
	if resp.StatusCode == http.StatusForbidden || (hasEnv && (envCode == 403 || envCode == 403001)) {
		res.Status = StatusCookieExpired
		res.Message = formatSunnyPTStatusMessage("API Key 无权访问站点接口，请检查账号权限或 API Key", resp.StatusCode, hasEnv, envCode, envMsg)
		return res, false, 0
	}
	if resp.StatusCode == http.StatusTooManyRequests || (hasEnv && (envCode == 429 || envCode == 429001)) {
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
	if resp.StatusCode >= http.StatusInternalServerError || (hasEnv && (envCode == 500001 || envCode == 503001)) {
		res.Status = StatusFailed
		res.Message = formatSunnyPTStatusMessage("站点接口暂时不可用", resp.StatusCode, hasEnv, envCode, envMsg)
		return res, true, 0
	}

	if resp.StatusCode == http.StatusOK && hasEnv && envCode == 0 {
		var prof sunnyPTProfileData
		if len(env.Data) == 0 || string(env.Data) == "null" || json.Unmarshal(env.Data, &prof) != nil ||
			(prof.ID <= 0 && strings.TrimSpace(prof.Username) == "") {
			res.Status = StatusFailed
			res.Message = "API 连通性校验响应数据结构异常"
			return res, false, 0
		}
		res.Status = StatusLoggedIn
		// 不向展示消息写入真实站点用户名，避免隐私模式开启时在详情与历史中泄露账号名
		parts := []string{"API 连通性校验有效"}
		if lvl := strings.TrimSpace(prof.Level); lvl != "" {
			parts = append(parts, lvl)
		}
		if prof.DownloadAllowed != nil && !*prof.DownloadAllowed {
			parts = append(parts, "下载权限受限")
		}
		res.Message = strings.Join(parts, " · ")
		return res, false, 0
	}

	res.Status = StatusFailed
	res.Message = formatSunnyPTStatusMessage("API 连通性校验失败", resp.StatusCode, hasEnv, envCode, envMsg)
	return res, false, 0
}

func parseSunnyPTEnvelope(body string) (sunnyPTEnvelope, bool) {
	trimmed := strings.TrimSpace(body)
	if !strings.HasPrefix(trimmed, "{") {
		return sunnyPTEnvelope{}, false
	}
	var env sunnyPTEnvelope
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil || env.Code == nil {
		return sunnyPTEnvelope{}, false
	}
	return env, true
}

func formatSunnyPTStatusMessage(prefix string, httpStatus int, hasEnv bool, envCode int, envMsg string) string {
	detail := fmt.Sprintf("HTTP %d", httpStatus)
	if hasEnv && envCode > 0 {
		detail = fmt.Sprintf("HTTP %d / code %d", httpStatus, envCode)
	}
	if safeMsg := sanitizeUpstreamMessage(envMsg, 160); safeMsg != "" {
		detail += "：" + safeMsg
	}
	return fmt.Sprintf("%s（%s）", prefix, detail)
}

func formatPointsValue(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatSunnyPTFirstPoints(points float64, basePoints, streakBonus *float64) string {
	if points <= 0 {
		return ""
	}
	if basePoints != nil && streakBonus != nil && *streakBonus > 0 {
		return fmt.Sprintf("获得 %s 魔力（基础 %s + 连签 %s）",
			formatPointsValue(points), formatPointsValue(*basePoints), formatPointsValue(*streakBonus))
	}
	return fmt.Sprintf("获得 %s 魔力", formatPointsValue(points))
}

func formatSunnyPTSignDetail(prefix string, streak, totalDays int, bonus string) string {
	parts := []string{prefix}
	if streak > 0 {
		parts = append(parts, fmt.Sprintf("连续 %d 天", streak))
	}
	if totalDays > 0 && totalDays != streak {
		parts = append(parts, fmt.Sprintf("累计 %d 天", totalDays))
	}
	if bonus != "" {
		parts = append(parts, bonus)
	}
	return strings.Join(parts, " · ")
}

func isValidISODate(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) != 10 {
		return false
	}
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

// parseRetryAfterHeader 解析 HTTP Retry-After（整数秒或 HTTP-date）。
// 返回 (建议等待时长, 是否超过单次重试等待上限, 向上取整展示秒数)。
func parseRetryAfterHeader(headers map[string]string, now time.Time) (wait time.Duration, tooLong bool, displaySecs int) {
	if len(headers) == 0 {
		return 0, false, 0
	}
	raw := ""
	for k, v := range headers {
		if strings.EqualFold(strings.TrimSpace(k), "retry-after") {
			raw = strings.TrimSpace(v)
			break
		}
	}
	if raw == "" {
		return 0, false, 0
	}
	maxSecs := int64(maxSunnyRetryAfterWait / time.Second)
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if secs <= 0 {
			return 0, false, 0
		}
		if secs > maxSecs {
			if secs > int64(int(^uint(0)>>1)) {
				return 0, true, 0
			}
			return 0, true, int(secs)
		}
		return time.Duration(secs) * time.Second, false, int(secs)
	} else if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(raw, "-") {
		return 0, true, 0
	}
	if t, err := http.ParseTime(raw); err == nil {
		d := t.Sub(now)
		if d <= 0 {
			return 0, false, 0
		}
		ceilSecs := int((d + time.Second - 1) / time.Second)
		if d > maxSunnyRetryAfterWait {
			return 0, true, ceilSecs
		}
		return d, false, ceilSecs
	}
	return 0, false, 0
}
