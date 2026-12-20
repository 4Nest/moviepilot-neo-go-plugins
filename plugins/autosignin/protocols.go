package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	xhtml "golang.org/x/net/html"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

type htmlFormInput struct {
	Tag      string // input | textarea | select | button
	Type     string
	Name     string
	ID       string
	Value    string
	Checked  bool
	Required bool
	Disabled bool
}

type htmlSelectOption struct {
	Value    string
	Selected bool
	Disabled bool
}

type htmlSelectField struct {
	Name     string
	ID       string
	Required bool
	Disabled bool
	Options  []htmlSelectOption
}

type parsedHTMLForm struct {
	Action          string
	Method          string
	Inputs          []htmlFormInput
	Selects         []htmlSelectField
	SubmitTexts     []string
	ContextText     string
	HasPassword     bool
	HasCaptchaInput bool
	HasCaptchaImg   bool
	CaptchaReasons  []string
}

type parsedHTMLLink struct {
	Href string
	Text string
}

type parsedHTMLDoc struct {
	Forms              []parsedHTMLForm
	Links              []parsedHTMLLink
	CSRFToken          string
	PageCaptchaReasons []string
}

var (
	captchaInputMarkers = []string{
		"imagehash", "imagestring", "captcha", "captcha_code",
		"verify_code", "verifycode", "vcode", "seccode", "seccodeverify",
		"authcode", "checkcode", "security_code", "pin_code",
		"g-recaptcha-response", "cf-turnstile-response", "h-captcha-response",
	}
	captchaImgSrcMarkers = []string{
		"image.php?action=regimage", "action=regimage",
		"captcha.php", "/captcha", "seccode", "verifycode", "getcaptcha", "checkcode",
	}
	captchaWidgetMarkers = []string{
		"g-recaptcha", "recaptcha/api.js",
		"cf-turnstile", "challenges.cloudflare.com/turnstile",
		"h-captcha", "hcaptcha.com",
		"geetest", "gt_slider", "altcha-widget", "captcha-slider", "nc_wrapper",
	}
	captchaTextKeywords = []string{
		"请输入验证码", "图形验证码", "图片验证码", "验证码错误", "验证码不正确",
		"人机验证", "验证图片", "输入图中验证码",
		"enter the captcha", "captcha required", "verification code required", "human verification",
	}
	quizRiskKeywords = []string{
		"答错扣", "答错将扣", "回答错误扣", "答错扣除", "答错封",
		"请回答以下问题", "正确答案", "测验题", "quiz penalty",
	}
	quizFieldMarkers = []string{
		"answer", "ans", "question", "quiz", "verify", "vcode", "captcha", "seccode",
	}
	safeMessageFieldNames = map[string]struct{}{
		"message": {}, "content": {}, "say": {}, "mood": {},
		"note": {}, "remark": {}, "comment": {}, "msg": {}, "text": {}, "body": {},
	}
	excludedFormActionKeywords = []string{
		"search", "torrents", "login", "takelogin", "logout", "register", "signup", "recover",
	}
	signActionKeywords = []string{
		"showup", "attendance", "sign_in", "signin", "signed", "checkin", "check_in", "plugin_sign", "daily_sign", "qiandao",
	}
	signSubmitKeywords = []string{
		"签到", "打卡", "提交", "每日签到", "立即签到", "sign in", "check in", "checkin", "submit", "attendance",
	}
	homeSignPathKeywords = []string{
		"attendance", "showup", "sign_in", "signin", "checkin", "check_in", "plugin_sign", "daily_sign", "qiandao",
	}
	homeSignTextKeywords = []string{
		"每日签到", "签到得魔力", "签到打卡", "立即签到", "签到", "打卡", "daily sign", "check in", "check-in",
	}
	homeExcludedLinkKeywords = []string{
		"login", "takelogin", "logout", "register", "signup", "faq", "rules",
		"forum", "torrents", "details", "download", "recover", "reset", "rss",
	}
	reHiddenStyle = regexp.MustCompile(`(?i)(?:display\s*:\s*none|visibility\s*:\s*hidden)`)
	reCharsetHint = regexp.MustCompile(`(?i)charset\s*=\s*["']?([a-z0-9_-]+)`)
	reLogoutAttr  = regexp.MustCompile(`(?i)\b(?:logout|logoff|signout)\b`)
)

// decodeResponseBody 对非 UTF-8 的老旧站点页面（如 GBK / GB2312 / GB18030 / Big5）执行安全转码。
// 若响应本身已是合法 UTF-8，直接原样返回，避免二次误解码。
func decodeResponseBody(body, contentType string) string {
	if body == "" || utf8.ValidString(body) {
		return body
	}
	charset := detectCharsetHint(contentType, body)
	var decoder transform.Transformer
	switch charset {
	case "big5", "big5-hkscs", "csbig5":
		decoder = traditionalchinese.Big5.NewDecoder()
	default:
		// 默认回退 GB18030（超集兼容 GBK / GB2312）
		decoder = simplifiedchinese.GB18030.NewDecoder()
	}
	out, err := io.ReadAll(transform.NewReader(bytes.NewReader([]byte(body)), decoder))
	if err == nil && len(out) > 0 && utf8.Valid(out) {
		return string(out)
	}
	return body
}

func detectCharsetHint(contentType, body string) string {
	if m := reCharsetHint.FindStringSubmatch(contentType); len(m) == 2 {
		return strings.ToLower(strings.TrimSpace(m[1]))
	}
	head := body
	if len(head) > 2048 {
		head = head[:2048]
	}
	if m := reCharsetHint.FindStringSubmatch(head); len(m) == 2 {
		return strings.ToLower(strings.TrimSpace(m[1]))
	}
	return ""
}

func isHiddenElement(n *xhtml.Node) bool {
	if n == nil || n.Type != xhtml.ElementNode {
		return false
	}
	tag := strings.ToLower(n.Data)
	if tag == "head" || tag == "script" || tag == "style" || tag == "template" || tag == "noscript" || tag == "textarea" {
		return true
	}
	if hasAttr(n, "hidden") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(getAttr(n, "aria-hidden")), "true") {
		return true
	}
	if tag == "input" && strings.EqualFold(strings.TrimSpace(getAttr(n, "type")), "hidden") {
		return true
	}
	if style := getAttr(n, "style"); style != "" && reHiddenStyle.MatchString(style) {
		return true
	}
	return false
}

// extractVisibleHTMLText 仅提取可见 DOM 文本（剥离 head/script/style/template/noscript/textarea、注释与 hidden/display:none 子树），
// 防止页面隐藏模板或注释中的成功文案造成假阳性签到误判。
func extractVisibleHTMLText(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	root, err := xhtml.Parse(strings.NewReader(raw))
	if err != nil || root == nil {
		return stripHTMLToText(raw)
	}
	var b strings.Builder
	var visit func(*xhtml.Node)
	visit = func(cur *xhtml.Node) {
		switch cur.Type {
		case xhtml.CommentNode:
			return
		case xhtml.TextNode:
			b.WriteString(cur.Data)
			b.WriteByte(' ')
			return
		case xhtml.ElementNode:
			if isHiddenElement(cur) {
				return
			}
			tag := strings.ToLower(cur.Data)
			if tag == "input" {
				typ := strings.ToLower(strings.TrimSpace(getAttr(cur, "type")))
				if typ == "button" || typ == "submit" {
					if val := strings.TrimSpace(getAttr(cur, "value")); val != "" {
						b.WriteString(val)
						b.WriteByte(' ')
					}
				}
			}
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(root)
	return collapseSpaces(b.String())
}

// hasVisiblePasswordInput 判断可见页面中是否实际渲染了密码输入框（排除隐藏登录弹层模板）。
func hasVisiblePasswordInput(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	root, err := xhtml.Parse(strings.NewReader(raw))
	if err != nil || root == nil {
		return false
	}
	found := false
	var visit func(*xhtml.Node)
	visit = func(cur *xhtml.Node) {
		if found {
			return
		}
		if cur.Type == xhtml.ElementNode {
			if isHiddenElement(cur) {
				return
			}
			if strings.EqualFold(cur.Data, "input") &&
				strings.EqualFold(strings.TrimSpace(getAttr(cur, "type")), "password") {
				found = true
				return
			}
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(root)
	return found
}

// hasVisibleLogoutControl 检查可见页面中是否存在退出登录导航或按钮控件（纯通用特征）。
func hasVisibleLogoutControl(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	root, err := xhtml.Parse(strings.NewReader(raw))
	if err != nil || root == nil {
		return false
	}
	found := false
	var visit func(*xhtml.Node)
	visit = func(cur *xhtml.Node) {
		if found {
			return
		}
		if cur.Type == xhtml.ElementNode {
			if isHiddenElement(cur) {
				return
			}
			tag := strings.ToLower(cur.Data)
			if tag == "a" || tag == "button" || tag == "form" || strings.EqualFold(getAttr(cur, "role"), "button") {
				for _, attr := range []string{"href", "action", "formaction", "data-url", "onclick"} {
					if v := getAttr(cur, attr); v != "" && reLogoutAttr.MatchString(v) {
						found = true
						return
					}
				}
				if tag != "form" {
					label := strings.ToLower(strings.ReplaceAll(extractNodeText(cur), " ", ""))
					switch label {
					case "退出登录", "退出登錄", "登出", "logout", "signout":
						found = true
						return
					}
				}
			}
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(root)
	return found
}

// parseHTMLDocument 使用标准 golang.org/x/net/html 一次性解析表单、链接、CSRF Meta 与验证码元素特征。
func parseHTMLDocument(raw string) *parsedHTMLDoc {
	doc := &parsedHTMLDoc{}
	if strings.TrimSpace(raw) == "" {
		return doc
	}
	root, err := xhtml.Parse(strings.NewReader(raw))
	if err != nil || root == nil {
		return doc
	}

	var walk func(n *xhtml.Node, curForm *parsedHTMLForm)
	walk = func(n *xhtml.Node, curForm *parsedHTMLForm) {
		if n.Type == xhtml.ElementNode {
			tag := strings.ToLower(n.Data)
			switch tag {
			case "meta":
				name := strings.ToLower(strings.TrimSpace(getAttr(n, "name")))
				if doc.CSRFToken == "" && (name == "csrf-token" || name == "x-csrf-token" || name == "xsrf-token") {
					if content := strings.TrimSpace(getAttr(n, "content")); content != "" {
						doc.CSRFToken = content
					}
				}
			case "script":
				src := strings.ToLower(strings.TrimSpace(getAttr(n, "src")))
				if reason := matchAnySubstring(src, captchaWidgetMarkers); reason != "" {
					doc.PageCaptchaReasons = appendUniqueStr(doc.PageCaptchaReasons, "script:"+reason)
				}
				return
			case "style", "noscript":
				return
			case "a":
				href := strings.TrimSpace(getAttr(n, "href"))
				if href != "" {
					doc.Links = append(doc.Links, parsedHTMLLink{
						Href: href,
						Text: collapseSpaces(extractNodeText(n)),
					})
				}
			case "img":
				src := strings.ToLower(strings.TrimSpace(getAttr(n, "src")))
				alt := strings.ToLower(strings.TrimSpace(getAttr(n, "alt") + " " + getAttr(n, "title")))
				if reason := matchAnySubstring(src, captchaImgSrcMarkers); reason != "" {
					doc.PageCaptchaReasons = appendUniqueStr(doc.PageCaptchaReasons, "img:"+reason)
					if curForm != nil {
						curForm.HasCaptchaImg = true
						curForm.CaptchaReasons = appendUniqueStr(curForm.CaptchaReasons, "img:"+reason)
					}
				} else if strings.Contains(alt, "验证码") || strings.Contains(alt, "captcha") || strings.Contains(alt, "verify code") {
					doc.PageCaptchaReasons = appendUniqueStr(doc.PageCaptchaReasons, "img:alt-captcha")
					if curForm != nil {
						curForm.HasCaptchaImg = true
						curForm.CaptchaReasons = appendUniqueStr(curForm.CaptchaReasons, "img:alt-captcha")
					}
				}
			case "form":
				f := parsedHTMLForm{
					Action:      strings.TrimSpace(getAttr(n, "action")),
					Method:      strings.ToUpper(strings.TrimSpace(getAttr(n, "method"))),
					ContextText: collapseSpaces(extractNodeText(n)),
				}
				if f.Method == "" {
					f.Method = http.MethodGet
				}
				// 检查 form 容器自身及子元素
				checkCaptchaContainerAttr(n, doc, &f)
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c, &f)
				}
				doc.Forms = append(doc.Forms, f)
				return
			case "input":
				if curForm != nil {
					typ := strings.ToLower(strings.TrimSpace(getAttr(n, "type")))
					if typ == "" {
						typ = "text"
					}
					inp := htmlFormInput{
						Tag:      "input",
						Type:     typ,
						Name:     strings.TrimSpace(getAttr(n, "name")),
						ID:       strings.TrimSpace(getAttr(n, "id")),
						Value:    getAttr(n, "value"),
						Checked:  hasAttr(n, "checked"),
						Required: hasAttr(n, "required"),
						Disabled: hasAttr(n, "disabled"),
					}
					if typ == "password" {
						curForm.HasPassword = true
					}
					if typ == "submit" && strings.TrimSpace(inp.Value) != "" {
						curForm.SubmitTexts = append(curForm.SubmitTexts, strings.TrimSpace(inp.Value))
					}
					if reason := matchCaptchaInputField(inp.Name, inp.ID, getAttr(n, "placeholder")); reason != "" {
						curForm.HasCaptchaInput = true
						curForm.CaptchaReasons = appendUniqueStr(curForm.CaptchaReasons, "input:"+reason)
					}
					curForm.Inputs = append(curForm.Inputs, inp)
				}
			case "textarea":
				if curForm != nil {
					inp := htmlFormInput{
						Tag:      "textarea",
						Type:     "textarea",
						Name:     strings.TrimSpace(getAttr(n, "name")),
						ID:       strings.TrimSpace(getAttr(n, "id")),
						Value:    strings.TrimSpace(extractNodeText(n)),
						Required: hasAttr(n, "required"),
						Disabled: hasAttr(n, "disabled"),
					}
					if reason := matchCaptchaInputField(inp.Name, inp.ID, getAttr(n, "placeholder")); reason != "" {
						curForm.HasCaptchaInput = true
						curForm.CaptchaReasons = appendUniqueStr(curForm.CaptchaReasons, "textarea:"+reason)
					}
					curForm.Inputs = append(curForm.Inputs, inp)
				}
				return
			case "button":
				if curForm != nil {
					typ := strings.ToLower(strings.TrimSpace(getAttr(n, "type")))
					if typ == "" {
						typ = "submit"
					}
					txt := collapseSpaces(extractNodeText(n))
					val := getAttr(n, "value")
					if val == "" {
						val = txt
					}
					if typ == "submit" && txt != "" {
						curForm.SubmitTexts = append(curForm.SubmitTexts, txt)
					}
					curForm.Inputs = append(curForm.Inputs, htmlFormInput{
						Tag:      "button",
						Type:     typ,
						Name:     strings.TrimSpace(getAttr(n, "name")),
						ID:       strings.TrimSpace(getAttr(n, "id")),
						Value:    val,
						Disabled: hasAttr(n, "disabled"),
					})
				}
			case "select":
				if curForm != nil {
					sf := htmlSelectField{
						Name:     strings.TrimSpace(getAttr(n, "name")),
						ID:       strings.TrimSpace(getAttr(n, "id")),
						Required: hasAttr(n, "required"),
						Disabled: hasAttr(n, "disabled"),
					}
					collectSelectOptions(n, &sf)
					if reason := matchCaptchaInputField(sf.Name, sf.ID, ""); reason != "" {
						curForm.HasCaptchaInput = true
						curForm.CaptchaReasons = appendUniqueStr(curForm.CaptchaReasons, "select:"+reason)
					}
					curForm.Selects = append(curForm.Selects, sf)
				}
				return
			default:
				checkCaptchaContainerAttr(n, doc, curForm)
			}
		}

		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, curForm)
		}
	}

	walk(root, nil)
	return doc
}

func checkCaptchaContainerAttr(n *xhtml.Node, doc *parsedHTMLDoc, curForm *parsedHTMLForm) {
	if n == nil || n.Type != xhtml.ElementNode {
		return
	}
	tag := strings.ToLower(n.Data)
	if tag == "altcha-widget" {
		doc.PageCaptchaReasons = appendUniqueStr(doc.PageCaptchaReasons, "widget:altcha-widget")
		if curForm != nil {
			curForm.HasCaptchaInput = true
			curForm.CaptchaReasons = appendUniqueStr(curForm.CaptchaReasons, "widget:altcha-widget")
		}
		return
	}
	cls := strings.ToLower(getAttr(n, "class"))
	id := strings.ToLower(getAttr(n, "id"))
	combined := cls + " " + id
	if reason := matchAnySubstring(combined, captchaWidgetMarkers); reason != "" {
		doc.PageCaptchaReasons = appendUniqueStr(doc.PageCaptchaReasons, "widget:"+reason)
		if curForm != nil {
			curForm.HasCaptchaInput = true
			curForm.CaptchaReasons = appendUniqueStr(curForm.CaptchaReasons, "widget:"+reason)
		}
	}
}

func collectSelectOptions(n *xhtml.Node, sf *htmlSelectField) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xhtml.ElementNode && strings.EqualFold(c.Data, "option") {
			val := getAttr(c, "value")
			if !hasAttr(c, "value") {
				val = collapseSpaces(extractNodeText(c))
			}
			sf.Options = append(sf.Options, htmlSelectOption{
				Value:    val,
				Selected: hasAttr(c, "selected"),
				Disabled: hasAttr(c, "disabled"),
			})
		} else {
			collectSelectOptions(c, sf)
		}
	}
}

func matchCaptchaInputField(name, id, placeholder string) string {
	nLower := strings.ToLower(strings.TrimSpace(name))
	iLower := strings.ToLower(strings.TrimSpace(id))
	pLower := strings.ToLower(strings.TrimSpace(placeholder))
	for _, m := range captchaInputMarkers {
		if nLower == m || iLower == m || strings.Contains(nLower, m) || strings.Contains(iLower, m) {
			return m
		}
	}
	if strings.Contains(pLower, "验证码") || strings.Contains(pLower, "captcha") || strings.Contains(pLower, "verification code") {
		return "placeholder-captcha"
	}
	return ""
}

// detectCaptchaChallenge 通用图形验证码与人机验证检测器（零破解、零下载图片、命中即中止）。
// 先验防误报：若页面已明确提示“今日已签到”且无待提交的验证码表单，则不误判。
func detectCaptchaChallenge(resp *pluginsdk.SiteFetchResponse, doc *parsedHTMLDoc, targetForm *parsedHTMLForm, plainText string) (bool, string) {
	if resp == nil {
		return false, ""
	}
	plainLower := strings.ToLower(plainText)
	alreadySigned := containsAny(plainLower, defaultAlreadyKeywords)

	// 1. 目标表单本身含验证码输入或验证码图片：无论正文如何均立即拦截，禁止自动提交
	if targetForm != nil && (targetForm.HasCaptchaInput || targetForm.HasCaptchaImg) {
		reason := "form-captcha"
		if len(targetForm.CaptchaReasons) > 0 {
			reason = targetForm.CaptchaReasons[0]
		}
		return true, reason
	}

	// 2. 页面中存在任意非登录/非搜索表单带验证码控件或图片
	if doc != nil {
		for i := range doc.Forms {
			f := &doc.Forms[i]
			if isExcludedForm(f) {
				continue
			}
			if f.HasCaptchaInput || f.HasCaptchaImg {
				reason := "form-captcha"
				if len(f.CaptchaReasons) > 0 {
					reason = f.CaptchaReasons[0]
				}
				return true, reason
			}
		}
	}

	// 3. 若已明确命中今日已签且不存在待提交验证码表单，防误报直接放行
	if alreadySigned {
		return false, ""
	}

	// 4. 整页第三方人机组件或验证码图片（排除已登录页仅含登录框无签到表单的场景：但当前在签到端点上出现即拦截）
	if doc != nil && len(doc.PageCaptchaReasons) > 0 {
		// 若页面存在非登录表单，或命中第三方人机组件（reCAPTCHA/Turnstile/hCaptcha/Geetest/Altcha），立即拦截
		for _, r := range doc.PageCaptchaReasons {
			if strings.HasPrefix(r, "widget:") || strings.HasPrefix(r, "script:") {
				return true, r
			}
		}
		if hasNonExcludedForm(doc) || containsAny(plainLower, captchaTextKeywords) {
			return true, doc.PageCaptchaReasons[0]
		}
	}

	// 5. 表单（或提交入口）与验证码提示词共现
	if containsAny(plainLower, captchaTextKeywords) {
		if targetForm != nil || (doc != nil && hasNonExcludedForm(doc)) {
			return true, "text+form-captcha"
		}
	}

	return false, ""
}

func isExcludedForm(f *parsedHTMLForm) bool {
	if f == nil {
		return true
	}
	if f.HasPassword {
		return true
	}
	actLower := strings.ToLower(strings.TrimSpace(f.Action))
	for _, kw := range excludedFormActionKeywords {
		if strings.Contains(actLower, kw) {
			return true
		}
	}
	return false
}

func hasNonExcludedForm(doc *parsedHTMLDoc) bool {
	if doc == nil {
		return false
	}
	for i := range doc.Forms {
		if !isExcludedForm(&doc.Forms[i]) {
			return true
		}
	}
	return false
}

// selectSignForm 从页面多表单中消歧选出最可能是签到提交的目标 <form>。
func selectSignForm(forms []parsedHTMLForm, pagePath string) *parsedHTMLForm {
	pagePathLower := strings.ToLower(strings.TrimSpace(pagePath))
	if idx := strings.IndexByte(pagePathLower, '?'); idx >= 0 {
		pagePathLower = pagePathLower[:idx]
	}
	baseName := strings.TrimPrefix(pagePathLower, "/")

	bestIdx := -1
	bestScore := 0
	for i := range forms {
		f := &forms[i]
		if isExcludedForm(f) {
			continue
		}
		score := 0
		actLower := strings.ToLower(strings.TrimSpace(f.Action))
		if matchAnySubstring(actLower, signActionKeywords) != "" {
			score += 4
		}
		if actLower == "" || actLower == pagePathLower || (baseName != "" && strings.Contains(actLower, baseName)) {
			score += 2
		}
		for _, st := range f.SubmitTexts {
			if matchAnySubstring(strings.ToLower(st), signSubmitKeywords) != "" {
				score += 3
				break
			}
		}
		hasHidden := false
		hasInteractive := false
		for _, inp := range f.Inputs {
			if inp.Disabled {
				continue
			}
			if inp.Type == "hidden" && inp.Name != "" {
				hasHidden = true
			}
			if inp.Type == "radio" || inp.Type == "submit" || inp.Tag == "button" {
				hasInteractive = true
			}
		}
		if hasHidden {
			score += 1
		}
		if f.Method == http.MethodPost {
			score += 1
		}
		// 既无 hidden 也无交互提交控件的空表单跳过
		if !hasHidden && !hasInteractive && len(f.Selects) == 0 {
			continue
		}
		// 仅凭 method=POST 且无任何签到特征的孤立表单需至少有签到/同路径线索（分数 >= 3）
		if score >= 3 && score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return nil
	}
	return &forms[bestIdx]
}

// buildSafeFormSubmission 提取两步式签到表单的可提交字段，并实施高风险测验问答护栏。
// 返回值: (表单键值, 拦截原因, 是否允许安全提交)
func buildSafeFormSubmission(form *parsedHTMLForm, pagePlainText string) (url.Values, string, bool) {
	if form == nil {
		return nil, "未找到可提交的签到表单", false
	}

	values := url.Values{}
	combinedLower := strings.ToLower(form.ContextText + " " + pagePlainText)
	hasQuizRisk := containsAny(combinedLower, quizRiskKeywords)

	// 1. 分组统计 radio 单选框
	type radioOpt struct {
		Value   string
		Checked bool
	}
	radioOrder := make([]string, 0)
	radioGroups := make(map[string][]radioOpt)

	// 2. 遍历所有控件：提取 hidden、校验文本输入、记录 radio 与首个具名 submit
	var submitName, submitValue string
	hasUncheckedRadioGroup := false
	hasVisibleTextInput := false

	for _, inp := range form.Inputs {
		if inp.Disabled {
			continue
		}
		name := strings.TrimSpace(inp.Name)
		nameLower := strings.ToLower(name)

		switch inp.Type {
		case "hidden":
			if name != "" {
				values.Add(name, inp.Value)
			}
		case "radio":
			if name == "" {
				continue
			}
			if _, exists := radioGroups[name]; !exists {
				radioOrder = append(radioOrder, name)
			}
			radioGroups[name] = append(radioGroups[name], radioOpt{
				Value:   inp.Value,
				Checked: inp.Checked,
			})
		case "checkbox":
			if name != "" && inp.Checked {
				val := inp.Value
				if val == "" {
					val = "on"
				}
				values.Add(name, val)
			}
		case "submit":
			if submitName == "" && name != "" {
				submitName = name
				submitValue = inp.Value
			}
		case "button", "reset", "file", "image":
			// 跳过非提交数据控件
		default:
			// 文本/数字/textarea 等可见输入：实施高风险问答护栏
			if name == "" {
				continue
			}
			hasVisibleTextInput = true
			if matchAnySubstring(nameLower, quizFieldMarkers) != "" {
				return nil, fmt.Sprintf("签到表单包含需人工作答的验证字段（%s），为避免误答触发风控已中止提交，建议改用「模拟登录」", name), false
			}
			_, isSafeMsg := safeMessageFieldNames[nameLower]
			if !isSafeMsg {
				if inp.Required && strings.TrimSpace(inp.Value) == "" {
					return nil, fmt.Sprintf("签到表单包含未知必填输入字段（%s），已拒绝盲填提交，建议人工确认或改用「模拟登录」", name), false
				}
				if strings.TrimSpace(inp.Value) != "" {
					values.Set(name, inp.Value)
				}
			} else {
				val := strings.TrimSpace(inp.Value)
				if val == "" {
					val = "签到"
				}
				values.Set(name, val)
			}
		}
	}

	// 3. 处理 radio 单选组（检测是否属于高风险扣分测验）
	for _, rName := range radioOrder {
		opts := radioGroups[rName]
		selectedVal := ""
		hasChecked := false
		for _, o := range opts {
			if o.Checked {
				selectedVal = o.Value
				hasChecked = true
				break
			}
		}
		if !hasChecked {
			hasUncheckedRadioGroup = true
			for _, o := range opts {
				if strings.TrimSpace(o.Value) != "" {
					selectedVal = o.Value
					break
				}
			}
		}
		if selectedVal != "" {
			values.Set(rName, selectedVal)
		}
	}

	// 高风险扣分测验护栏：页面显式提示答错扣分且存在需猜测的选项或文本输入时，严禁盲猜提交
	if hasQuizRisk && (hasUncheckedRadioGroup || hasVisibleTextInput) {
		return nil, "签到表单疑似包含答错扣分测验题，为保护账号安全已中止自动提交，建议人工确认或改用「模拟登录」", false
	}

	// 4. 处理 select 下拉框
	for _, sf := range form.Selects {
		if sf.Disabled || sf.Name == "" {
			continue
		}
		chosen := ""
		for _, o := range sf.Options {
			if !o.Disabled && o.Selected {
				chosen = o.Value
				break
			}
		}
		if chosen == "" {
			for _, o := range sf.Options {
				if !o.Disabled && strings.TrimSpace(o.Value) != "" {
					chosen = o.Value
					break
				}
			}
		}
		if chosen != "" {
			values.Set(sf.Name, chosen)
		}
	}

	// 5. 附带首个具名 submit 按钮（兼容检查 isset($_POST['submit']) 的 PHP 表单）
	if submitName != "" && values.Get(submitName) == "" {
		values.Set(submitName, submitValue)
	}

	return values, "", true
}

// resolveSameOriginFormAction 将 HTML 相对或同源 action 解析为以 `/` 开头的相对路径（含 query）。
// 拒绝跨站 URL、javascript:/data: 伪协议与协议相对 URL。
func resolveSameOriginFormAction(finalURL, pagePath, rawAction string) (string, bool) {
	act := strings.TrimSpace(rawAction)
	actLower := strings.ToLower(act)
	if strings.HasPrefix(actLower, "javascript:") || strings.HasPrefix(actLower, "mailto:") ||
		strings.HasPrefix(actLower, "data:") || strings.HasPrefix(act, "//") {
		return "", false
	}
	if idx := strings.IndexByte(act, '#'); idx >= 0 {
		act = strings.TrimSpace(act[:idx])
	}

	baseURL, err := url.Parse(strings.TrimSpace(finalURL))
	if err != nil || baseURL.Scheme == "" || baseURL.Host == "" {
		fallbackPath := strings.TrimSpace(pagePath)
		if fallbackPath == "" || !strings.HasPrefix(fallbackPath, "/") {
			fallbackPath = "/"
		}
		baseURL, _ = url.Parse("https://placeholder.invalid" + fallbackPath)
	}

	if act == "" {
		return formatRelativePath(baseURL), true
	}

	ref, err := url.Parse(act)
	if err != nil {
		return "", false
	}
	if ref.Scheme != "" {
		if !strings.EqualFold(ref.Scheme, "http") && !strings.EqualFold(ref.Scheme, "https") {
			return "", false
		}
		if !strings.EqualFold(ref.Hostname(), baseURL.Hostname()) {
			return "", false
		}
	}
	resolved := baseURL.ResolveReference(ref)
	if !strings.EqualFold(resolved.Hostname(), baseURL.Hostname()) {
		return "", false
	}
	return formatRelativePath(resolved), true
}

func formatRelativePath(u *url.URL) string {
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if u.RawQuery != "" {
		return p + "?" + u.RawQuery
	}
	return p
}

// discoverHomeSignEntries 从首页 DOM 中智能发现同源签到链接或表单入口，按置信度排序去重返回前 maxCount 条。
func discoverHomeSignEntries(finalURL string, doc *parsedHTMLDoc, visited map[string]struct{}, maxCount int) []string {
	if doc == nil || maxCount <= 0 {
		return nil
	}
	type candidate struct {
		path  string
		score int
	}
	bestByPath := make(map[string]int)

	consider := func(rawHref, text string, baseBoost int) {
		rawHref = strings.TrimSpace(rawHref)
		if rawHref == "" || strings.HasPrefix(rawHref, "#") {
			return
		}
		relPath, ok := resolveSameOriginFormAction(finalURL, "/", rawHref)
		if !ok || relPath == "/" {
			return
		}
		pathLower := strings.ToLower(relPath)
		// 排除明显无关路径与静态资源
		for _, ex := range homeExcludedLinkKeywords {
			if strings.Contains(pathLower, ex) {
				return
			}
		}
		if strings.HasSuffix(pathLower, ".css") || strings.HasSuffix(pathLower, ".js") ||
			strings.HasSuffix(pathLower, ".png") || strings.HasSuffix(pathLower, ".jpg") ||
			strings.HasSuffix(pathLower, ".svg") || strings.HasSuffix(pathLower, ".ico") {
			return
		}
		if _, seen := visited[pathLower]; seen {
			return
		}
		// 也检查不带 query 的纯路径是否已经试过
		purePath := pathLower
		if idx := strings.IndexByte(purePath, '?'); idx >= 0 {
			purePath = purePath[:idx]
		}
		if _, seen := visited[purePath]; seen && purePath == pathLower {
			return
		}

		score := baseBoost
		if matchAnySubstring(pathLower, homeSignPathKeywords) != "" {
			score += 5
		}
		textLower := strings.ToLower(strings.TrimSpace(text))
		if textLower != "" && !strings.Contains(textLower, "登录") && !strings.Contains(textLower, "退出") && !strings.Contains(textLower, "注册") {
			if matchAnySubstring(textLower, homeSignTextKeywords) != "" {
				score += 3
			}
		}
		if score < 3 {
			return
		}
		if prev, ok := bestByPath[relPath]; !ok || score > prev {
			bestByPath[relPath] = score
		}
	}

	for _, lk := range doc.Links {
		consider(lk.Href, lk.Text, 0)
	}
	for i := range doc.Forms {
		f := &doc.Forms[i]
		if isExcludedForm(f) || strings.TrimSpace(f.Action) == "" {
			continue
		}
		consider(f.Action, strings.Join(f.SubmitTexts, " "), 1)
	}

	cands := make([]candidate, 0, len(bestByPath))
	for p, sc := range bestByPath {
		cands = append(cands, candidate{path: p, score: sc})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].path < cands[j].path
	})

	if len(cands) > maxCount {
		cands = cands[:maxCount]
	}
	out := make([]string, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.path)
	}
	return out
}

// classifyJSONSignResponse 解析现代/API 站点的 JSON 签到响应（零硬编码域名）。
func classifyJSONSignResponse(base SiteSignResult, strategy string, resp *pluginsdk.SiteFetchResponse, custom *CustomSiteRule) (SiteSignResult, bool) {
	if resp == nil {
		return base, false
	}
	trimmed := strings.TrimSpace(resp.Body)
	isJSONCT := strings.Contains(strings.ToLower(resp.ContentType), "application/json")
	if !isJSONCT && !strings.HasPrefix(trimmed, "{") {
		return base, false
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil || len(payload) == 0 {
		return base, false
	}

	res := base
	res.Action = ActionSignIn
	res.Strategy = strategy
	res.HTTPStatus = resp.StatusCode

	dataObj, _ := payload["data"].(map[string]any)
	msg := firstNonEmptyString(
		jsonStringField(payload, "message"),
		jsonStringField(payload, "msg"),
		jsonStringField(payload, "error"),
		jsonStringField(payload, "detail"),
		jsonStringField(dataObj, "message"),
		jsonStringField(dataObj, "msg"),
	)
	msgLower := strings.ToLower(msg)
	rawLower := strings.ToLower(trimmed)

	// 1. 自定义失败关键词优先
	if custom != nil && len(custom.FailKeywords) > 0 && containsAnyCaseInsensitive(msg, trimmed, custom.FailKeywords) {
		res.Status = StatusFailed
		res.Message = "响应命中自定义失败关键字"
		if msg != "" {
			res.Message = msg
		}
		return res, true
	}

	// 2. 图形验证码拦截（绝不求解）
	if containsAny(msgLower, captchaTextKeywords) || strings.Contains(msgLower, "captcha") || strings.Contains(msgLower, "验证码") ||
		jsonBoolField(payload, "captcha_required") || jsonBoolField(dataObj, "captcha_required") {
		res.Status = StatusCaptchaRequired
		res.Message = captchaRequiredMessage()
		return res, true
	}

	// 3. 登录态失效 / 401
	codeVal, hasCode := firstJSONIntField(payload, "code", "ret", "errno", "status_code")
	if resp.StatusCode == http.StatusUnauthorized || (hasCode && (codeVal == 401 || codeVal == 401001)) ||
		strings.Contains(msgLower, "unauthenticated") || strings.Contains(msgLower, "unauthorized") ||
		strings.Contains(msgLower, "未登录") || strings.Contains(msgLower, "请先登录") || strings.Contains(msgLower, "登录已过期") {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（站点接口返回未登录或未授权）"
		return res, true
	}

	// 提取连续天数与奖励
	streak, bonus := extractSignRewards(msg)
	if streak == 0 {
		if v, ok := firstJSONIntField(dataObj, "streak", "streak_days", "days", "continuous", "continuous_days"); ok && v > 0 && v < 100000 {
			streak = v
		} else if v, ok := firstJSONIntField(payload, "streak", "streak_days", "days"); ok && v > 0 && v < 100000 {
			streak = v
		}
	}
	if bonus == "" {
		if b := firstNonEmptyString(
			jsonRewardString(dataObj, "bonus", "魔力"),
			jsonRewardString(dataObj, "points", "积分"),
			jsonRewardString(dataObj, "reward", "奖励"),
			jsonRewardString(payload, "bonus", "魔力"),
			jsonRewardString(payload, "points", "积分"),
		); b != "" {
			bonus = b
		}
	}

	// 4. 今日已签到（优先于成功判断）
	if (custom != nil && len(custom.AlreadyKeywords) > 0 && containsAnyCaseInsensitive(msg, trimmed, custom.AlreadyKeywords)) ||
		containsAny(msgLower, defaultAlreadyKeywords) ||
		jsonBoolField(payload, "already_signed") || jsonBoolField(dataObj, "already_signed") ||
		jsonBoolField(payload, "already_checked_in") || jsonBoolField(dataObj, "already_checked_in") {
		res.Status = StatusAlready
		res.StreakDays = streak
		res.BonusText = bonus
		res.Message = formatSignDetail("今日已签到", streak, bonus)
		return res, true
	}

	// 5. 首次签到成功
	statusStr := strings.ToLower(jsonStringField(payload, "status"))
	explicitSuccess := jsonBoolField(payload, "success") || jsonBoolField(payload, "ok") ||
		statusStr == "ok" || statusStr == "success" ||
		(hasCode && (codeVal == 0 || codeVal == 200))
	explicitFail := jsonHasFalseBool(payload, "success") || jsonHasFalseBool(payload, "ok") ||
		jsonHasFalseBool(payload, "checked_in") || jsonHasFalseBool(dataObj, "checked_in") ||
		statusStr == "error" || statusStr == "fail" || statusStr == "failed"

	if (custom != nil && len(custom.SuccessKeywords) > 0 && containsAnyCaseInsensitive(msg, trimmed, custom.SuccessKeywords)) ||
		(resp.StatusCode >= 200 && resp.StatusCode < 300 && !explicitFail && (containsAny(msgLower, defaultSignedKeywords) || explicitSuccess)) {
		res.Status = StatusSigned
		res.StreakDays = streak
		res.BonusText = bonus
		res.Message = formatSignDetail("签到成功", streak, bonus)
		return res, true
	}

	// 6. 明确 JSON 失败
	res.Status = StatusFailed
	if msg != "" {
		res.Message = msg
	} else if containsAny(rawLower, defaultLoginKeywords) {
		res.Status = StatusCookieExpired
		res.Message = "Cookie 已失效（站点接口要求重新登录）"
	} else {
		res.Message = fmt.Sprintf("站点接口返回未成功状态（HTTP %d）", resp.StatusCode)
	}
	return res, true
}

func captchaRequiredMessage() string {
	return "检测到图形验证码（需人工验证），已中止自动签到；建议在站点看板改用「模拟登录」保活"
}

func getAttr(n *xhtml.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *xhtml.Node, key string) bool {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return true
		}
	}
	return false
}

func extractNodeText(n *xhtml.Node) string {
	var b strings.Builder
	var visit func(*xhtml.Node)
	visit = func(cur *xhtml.Node) {
		if cur.Type == xhtml.TextNode {
			b.WriteString(cur.Data)
			b.WriteByte(' ')
			return
		}
		if cur.Type == xhtml.ElementNode {
			tag := strings.ToLower(cur.Data)
			if tag == "script" || tag == "style" || tag == "noscript" {
				return
			}
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(n)
	return b.String()
}

func collapseSpaces(s string) string {
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

func matchAnySubstring(haystackLower string, needles []string) string {
	if haystackLower == "" {
		return ""
	}
	for _, n := range needles {
		if n != "" && strings.Contains(haystackLower, strings.ToLower(n)) {
			return n
		}
	}
	return ""
}

func appendUniqueStr(slice []string, item string) []string {
	for _, s := range slice {
		if s == item {
			return slice
		}
	}
	return append(slice, item)
}

func jsonStringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func jsonBoolField(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	if v, ok := m[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return false
}

func jsonHasFalseBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	if v, ok := m[key]; ok {
		if b, ok := v.(bool); ok {
			return !b
		}
	}
	return false
}

func firstJSONIntField(m map[string]any, keys ...string) (int, bool) {
	if m == nil {
		return 0, false
	}
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch tv := v.(type) {
		case float64:
			return int(tv), true
		case int:
			return tv, true
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(tv)); err == nil {
				return n, true
			}
		}
	}
	return 0, false
}

func jsonRewardString(m map[string]any, key string, unit string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch tv := v.(type) {
	case float64:
		if tv > 0 {
			if tv == float64(int64(tv)) {
				return fmt.Sprintf("获得 %d %s", int64(tv), unit)
			}
			return fmt.Sprintf("获得 %.1f %s", tv, unit)
		}
	case string:
		s := strings.TrimSpace(tv)
		if s != "" && s != "0" {
			return s
		}
	}
	return ""
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
