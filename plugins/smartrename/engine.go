package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dlclark/regexp2"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const regexMatchTimeout = 50 * time.Millisecond

var (
	reControlChars  = regexp.MustCompile(`[\x01-\x1f\x7f]+`)
	reMultiSpace    = regexp.MustCompile(`\s{2,}`)
	reAudioDTSColon = regexp.MustCompile(`(?i)\bDTS:X\b`)

	singleSegmentRenameFields = map[string]struct{}{
		"title": {}, "en_title": {}, "original_title": {}, "original_name": {}, "title_year": {},
		"name": {}, "en_name": {}, "episode_title": {}, "part": {},
		"customization": {}, "variant": {}, "releaseGroup": {}, "webSource": {},
		"audioCodec": {}, "edition": {}, "wordRewrittenName": {}, "org_string": {},
	}
	strictPathRenameFields = map[string]struct{}{
		"variant": {}, "customization": {}, "part": {},
	}
)

type compiledReplacementRule struct {
	LineNo      int
	RawLine     string
	Pattern     string
	Replacement string
	Regex       *regexp2.Regexp
}

// CompiledRules 保存已校验和预编译的 SmartRename 运行期规则快照。
type CompiledRules struct {
	Config         Config
	SepFieldSet    map[string]bool
	Replacements   []compiledReplacementRule
	TemplateGroups map[string]string
}

// CompileConfig 解析并预编译用户配置中的正则替换词与模板分组；任何非法正则或模板语法直接返回明确错误。
func CompileConfig(cfg Config) (*CompiledRules, error) {
	norm := cfg.Normalize()
	sepSet := make(map[string]bool, len(norm.SeparatorTypes))
	for _, f := range norm.SeparatorTypes {
		sepSet[f] = true
	}

	repls, err := parseAndCompileReplacements(norm.WordReplacements)
	if err != nil {
		return nil, err
	}
	tplGroups, err := parseAndValidateTemplateGroups(norm.TemplateGroups)
	if err != nil {
		return nil, err
	}
	return &CompiledRules{
		Config:         norm,
		SepFieldSet:    sepSet,
		Replacements:   repls,
		TemplateGroups: tplGroups,
	}, nil
}

func parseAndCompileReplacements(raw string) ([]compiledReplacementRule, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	out := make([]compiledReplacementRule, 0, len(lines))
	for idx, line := range lines {
		leftTrim := strings.TrimLeft(line, " \t")
		if strings.TrimSpace(leftTrim) == "" || strings.HasPrefix(leftTrim, "#") {
			continue
		}
		// 对齐 MoviePilot WordsMatcher 语法：被替换词 => 替换词（允许右侧为空表示删除，也保留右侧尾空格）
		var pat, repl string
		if sepIdx := strings.Index(leftTrim, " => "); sepIdx >= 0 {
			pat = strings.TrimSpace(leftTrim[:sepIdx])
			repl = leftTrim[sepIdx+4:]
		} else if sepIdx := strings.Index(leftTrim, "=>"); sepIdx >= 0 {
			pat = strings.TrimSpace(leftTrim[:sepIdx])
			repl = strings.TrimLeft(leftTrim[sepIdx+2:], " \t")
		} else {
			// 纯屏蔽词（无 =>）：匹配后替换为空字符串
			pat = strings.TrimSpace(leftTrim)
			repl = ""
		}
		if pat == "" {
			continue
		}
		re, err := regexp2.Compile(pat, regexp2.None)
		if err != nil {
			return nil, fmt.Errorf("第 %d 行自定义替换词正则无效 (%s): %v", idx+1, pat, err)
		}
		re.MatchTimeout = regexMatchTimeout
		out = append(out, compiledReplacementRule{
			LineNo:      idx + 1,
			RawLine:     strings.TrimSpace(leftTrim),
			Pattern:     pat,
			Replacement: repl,
			Regex:       re,
		})
	}
	return out, nil
}

func parseAndValidateTemplateGroups(raw string) (map[string]string, error) {
	out := make(map[string]string)
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		colonIdx := strings.Index(trimmed, ":")
		if colonIdx <= 0 {
			return nil, fmt.Errorf("第 %d 行自定义重命名模板格式无效，请使用「二级分类或TMDBID:重命名模板」格式", idx+1)
		}
		key := strings.TrimSpace(trimmed[:colonIdx])
		tpl := strings.TrimSpace(trimmed[colonIdx+1:])
		if key == "" || tpl == "" {
			return nil, fmt.Errorf("第 %d 行自定义重命名模板键或模板内容为空", idx+1)
		}
		if _, err := RenderRenameTemplate(tpl, map[string]any{"title": "Test", "year": "2025", "fileExt": ".mkv"}); err != nil {
			return nil, fmt.Errorf("第 %d 行自定义重命名模板「%s」语法无效: %v", idx+1, key, err)
		}
		out[key] = tpl
	}
	return out, nil
}

// ApplyTrace 描述单次 SmartRename 处理的完整中间追踪，供实时预览沙盒与命中历史记录展示。
type ApplyTrace struct {
	BaseStr           string            `json:"base_str"`
	FinalStr          string            `json:"final_str"`
	Updated           bool              `json:"updated"`
	TemplateMatchedBy string            `json:"template_matched_by,omitempty"` // "" | "category:<name>" | "tmdbid:<id>"
	UsedTemplate      string            `json:"used_template,omitempty"`
	ChangedFields     map[string]string `json:"changed_fields,omitempty"`
	AppliedWords      []string          `json:"applied_words,omitempty"`
	FailedRules       []string          `json:"failed_rules,omitempty"`
	Warning           string            `json:"warning,omitempty"`
}

// Apply 严格复刻原版 InfinityPacer SmartRename v2.0.0 的链式重命名处理逻辑：
// 1. 按二级分类 / TMDB ID（后者优先）匹配自定义重命名模板组；
// 2. 处理 customization 自定义占位符分隔符（custom_separator）及 separator_types 字段级分隔符；
// 3. 字段变动或模板覆盖时基于最新 rename_dict 重渲整串，否则沿用链上最新串；
// 4. 在候选串上顺序应用 word_replacements 正则替换词；
// 5. 仅在结果确实变化时返回 Updated=true。
func (r *CompiledRules) Apply(req pluginsdk.TransferRenameRequest) ApplyTrace {
	upstreamUpdated := req.Updated && strings.TrimSpace(req.UpdatedStr) != ""
	baseStr := req.RenderStr
	if upstreamUpdated {
		baseStr = req.UpdatedStr
	}
	trace := ApplyTrace{
		BaseStr:  baseStr,
		FinalStr: baseStr,
	}
	if r == nil || !r.Config.Enabled {
		return trace
	}

	// 1. 模板组选择：二级分类优先匹配，若同时命中 TMDB ID 则以 TMDB ID 为准
	tplStr := strings.TrimSpace(req.TemplateString)
	templateOverride := false

	category := strings.TrimSpace(req.Category)
	if category == "" && req.RenameDict != nil {
		if c, ok := req.RenameDict["category"].(string); ok {
			category = strings.TrimSpace(c)
		}
	}
	if category != "" {
		if catTpl, ok := r.TemplateGroups[category]; ok && catTpl != "" {
			tplStr = catTpl
			templateOverride = true
			trace.TemplateMatchedBy = "category:" + category
		}
	}
	tmdbID := req.TMDBID
	if tmdbID <= 0 && req.RenameDict != nil {
		switch v := req.RenameDict["tmdbid"].(type) {
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				tmdbID = n
			}
		case float64:
			tmdbID = int(v)
		case int:
			tmdbID = v
		}
	}
	if tmdbID > 0 {
		if tmdbTpl, ok := r.TemplateGroups[strconv.Itoa(tmdbID)]; ok && tmdbTpl != "" {
			tplStr = tmdbTpl
			templateOverride = true
			trace.TemplateMatchedBy = "tmdbid:" + strconv.Itoa(tmdbID)
		}
	}
	trace.UsedTemplate = tplStr

	// 2. 拷贝 rename_dict 并执行自定义占位符分隔符与字段级分隔符转换
	dictCopy := make(map[string]any, len(req.RenameDict))
	for k, v := range req.RenameDict {
		dictCopy[k] = v
	}
	changedFields := make(map[string]string)

	// 2a. customization 自定义占位符分隔符（宿主 NeoLex 默认以 "." 连接多词，启用插件后切换为 custom_separator）
	if custSep := r.Config.CustomSeparator; custSep != "" {
		if rawCust, ok := dictCopy["customization"].(string); ok && strings.TrimSpace(rawCust) != "" {
			if nextCust := applyCustomizationSeparator(rawCust, custSep); nextCust != rawCust {
				dictCopy["customization"] = nextCust
				changedFields["customization"] = rawCust + " -> " + nextCust
			}
		}
	}

	// 2b. 字段级分隔符（separator + separator_types）
	if r.Config.Separator != "" && len(r.SepFieldSet) > 0 {
		for field, rawVal := range dictCopy {
			if !r.SepFieldSet[field] {
				continue
			}
			strVal, ok := rawVal.(string)
			if !ok || strings.TrimSpace(strVal) == "" {
				continue
			}
			parts := strings.Fields(strVal)
			if len(parts) <= 1 {
				continue
			}
			updatedVal := strings.Join(parts, r.Config.Separator)
			if updatedVal != strVal {
				dictCopy[field] = updatedVal
				changedFields[field] = strVal + " -> " + updatedVal
			}
		}
	}
	// P1-2：当 title 被字段分隔符改写时，按宿主 BuildRenameContext 同款规则同步重算 title_year
	if _, titleChanged := changedFields["title"]; titleChanged {
		if updatedTitle, ok := dictCopy["title"].(string); ok {
			yearStr := dictStringValue(dictCopy, "year")
			newTitleYear := updatedTitle
			if yearStr != "" {
				newTitleYear = updatedTitle + " (" + yearStr + ")"
			}
			if oldTitleYear, hasTitleYear := dictCopy["title_year"].(string); hasTitleYear {
				if oldTitleYear != newTitleYear {
					dictCopy["title_year"] = newTitleYear
					changedFields["title_year"] = oldTitleYear + " -> " + newTitleYear
				}
			} else {
				dictCopy["title_year"] = newTitleYear
			}
		}
	}
	if len(changedFields) > 0 {
		trace.ChangedFields = changedFields
	}

	// 3. 决策候选串：字段改写 -> 模板覆盖 -> 沿用链上基础串
	candidate := baseStr
	if (len(changedFields) > 0 || templateOverride) && tplStr != "" {
		// P1-1：仅在最终重渲前对渲染字典副本执行宿主同款单段字段清洗，不影响前序规则匹配
		renderDict := sanitizeRenameDict(dictCopy)
		dedupeVideoCodecBit(tplStr, renderDict)
		rendered, err := RenderRenameTemplate(tplStr, renderDict)
		if err != nil || strings.TrimSpace(rendered) == "" {
			if err != nil {
				trace.Warning = "模板重渲失败，已回退原渲染结果: " + err.Error()
			}
			candidate = baseStr
		} else {
			candidate = rendered
		}
	}

	// 4. 正则替换词后处理（始终作用在当前候选串上，支持 Python 风格前后瞻）
	if len(r.Replacements) > 0 && candidate != "" {
		var applied []string
		var failedRules []string
		for _, rule := range r.Replacements {
			next, err := rule.Regex.Replace(candidate, rule.Replacement, -1, -1)
			if err != nil {
				failedRules = append(failedRules, fmt.Sprintf("第 %d 行替换词(%s)执行失败/超时: %v", rule.LineNo, rule.Pattern, err))
				continue
			}
			if next != candidate {
				candidate = next
				applied = append(applied, rule.RawLine)
			}
		}
		if len(applied) > 0 {
			trace.AppliedWords = applied
		}
		// SR-004：任一替换词触发超时或运行期错误时，按 fail-closed 回退至当前插件输入 baseStr 并显式告警
		if len(failedRules) > 0 {
			trace.FailedRules = failedRules
			warnMsg := "替换词执行超时或失败，已安全回退原结果: " + strings.Join(failedRules, "；")
			if trace.Warning != "" {
				trace.Warning += "；" + warnMsg
			} else {
				trace.Warning = warnMsg
			}
			trace.FinalStr = baseStr
			trace.Updated = false
			return trace
		}
	}

	// SR-003B：拦截含 ".." 路径穿越段的插件输出，防止日志与审计误报“生效”后被宿主清洗拒绝
	if hasPathTraversalSegment(candidate) {
		warnMsg := fmt.Sprintf("重命名结果包含非法路径穿越段(%s)，已安全回退原结果", candidate)
		if trace.Warning != "" {
			trace.Warning += "；" + warnMsg
		} else {
			trace.Warning = warnMsg
		}
		trace.FinalStr = baseStr
		trace.Updated = false
		return trace
	}

	trace.FinalStr = candidate
	if candidate != "" && candidate != baseStr {
		trace.Updated = true
	}
	return trace
}

func hasPathTraversalSegment(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	norm := strings.ReplaceAll(p, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if strings.TrimSpace(seg) == ".." {
			return true
		}
	}
	return false
}

// applyCustomizationSeparator 将 NeoLex 默认以 "."（或空格）拼接的多段 customization 替换为目标分隔符。
func applyCustomizationSeparator(raw, sep string) string {
	if sep == "" || strings.TrimSpace(raw) == "" {
		return raw
	}
	if sep == "." {
		return raw
	}
	// 先按 "." 分段；若不存在 "." 则按空白分段
	var parts []string
	if strings.Contains(raw, ".") {
		for _, p := range strings.Split(raw, ".") {
			if t := strings.TrimSpace(p); t != "" {
				parts = append(parts, t)
			}
		}
	} else {
		parts = strings.Fields(raw)
	}
	if len(parts) <= 1 {
		return raw
	}
	return strings.Join(parts, sep)
}

// dedupeVideoCodecBit 与宿主 internal/metainfo 保持一致：模板同时引用 videoCodec 与 videoBit 且前者已含位深时去重。
func dedupeVideoCodecBit(tpl string, ctx map[string]any) {
	if !strings.Contains(tpl, "videoBit") {
		return
	}
	codec, _ := ctx["videoCodec"].(string)
	bit, _ := ctx["videoBit"].(string)
	if codec != "" && bit != "" && strings.Contains(strings.ToLower(codec), strings.ToLower(bit)) {
		ctx["videoBit"] = ""
	}
}

func dictStringValue(dict map[string]any, key string) string {
	v, ok := dict[key]
	if !ok || v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case int:
		if val > 0 {
			return strconv.Itoa(val)
		}
	case int64:
		if val > 0 {
			return strconv.Itoa(int(val))
		}
	case float64:
		if val > 0 {
			return strconv.Itoa(int(val))
		}
	}
	return ""
}

func sanitizeControlChars(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	s = reControlChars.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func sanitizeIllegalColon(s string) string {
	if !strings.ContainsRune(s, ':') {
		return s
	}
	// 先将 DTS:X 规范为 DTS-X，再将片名中残余半角冒号（如 Top Gun: Maverick）统一转为全角冒号
	s = reAudioDTSColon.ReplaceAllString(s, "DTS-X")
	return strings.ReplaceAll(s, ":", "：")
}

// sanitizeRenameDict 复刻宿主 internal/metainfo.sanitizeRenameDict：
// 在最终模板渲染前清洗单段字段中的 `/`、`\`、`..` 与半角冒号，防止裂变出错误多级目录。
func sanitizeRenameDict(dict map[string]any) map[string]any {
	out := make(map[string]any, len(dict))
	for k, v := range dict {
		if strings.HasPrefix(k, "_") {
			continue
		}
		if s, ok := v.(string); ok {
			cleaned := sanitizeControlChars(s)
			if _, isStrict := strictPathRenameFields[k]; isStrict {
				cleaned = strings.NewReplacer("/", " ", `\`, " ", "..", "").Replace(cleaned)
				cleaned = strings.TrimSpace(reMultiSpace.ReplaceAllString(cleaned, " "))
			} else if _, isSingle := singleSegmentRenameFields[k]; isSingle {
				cleaned = strings.NewReplacer("/", " ", `\`, " ", "..", "").Replace(cleaned)
				cleaned = sanitizeIllegalColon(cleaned)
				cleaned = strings.TrimSpace(reMultiSpace.ReplaceAllString(cleaned, " "))
			} else {
				cleaned = sanitizeIllegalColon(cleaned)
			}
			out[k] = cleaned
		} else {
			out[k] = v
		}
	}
	return out
}
