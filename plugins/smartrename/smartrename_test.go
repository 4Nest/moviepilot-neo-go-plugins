package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func TestSmartRenameEngine_DefaultRulesFieldSeparatorsAndLookaround(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	rules, err := CompileConfig(cfg)
	if err != nil {
		t.Fatalf("编译默认配置失败: %v", err)
	}

	tpl := "{{title}} ({{year}})/{{title}} ({{year}}) - {{videoFormat}} {{edition}} {{effect}} {{videoCodec}} {{audioCodec}}{% if customization %} [{{customization}}]{% endif %}{{fileExt}}"
	renameDict := map[string]any{
		"title":         "沙丘2",
		"year":          "2024",
		"videoFormat":   "2160p",
		"edition":       "BluRay REMUX",
		"effect":        "HDR DV",
		"videoCodec":    "H265",
		"audioCodec":    "TrueHD Atmos 7.1",
		"customization": "简繁内封.特效",
		"fileExt":       ".mkv",
	}
	baseRender, err := RenderRenameTemplate(tpl, renameDict)
	if err != nil {
		t.Fatalf("初始模板渲染失败: %v", err)
	}

	trace := rules.Apply(pluginsdk.TransferRenameRequest{
		TemplateString: tpl,
		RenameDict:     renameDict,
		RenderStr:      baseRender,
		Category:       "欧美电影",
		TMDBID:         693134,
	})
	if !trace.Updated {
		t.Fatalf("期望默认 SmartRename 规则生效，实际未更新: %+v", trace)
	}
	// 字段级分隔符：BluRay REMUX -> BluRay.REMUX -> 正则替换为 REMUX
	if !strings.Contains(trace.FinalStr, "REMUX") || strings.Contains(trace.FinalStr, "BluRay.REMUX") {
		t.Fatalf("BluRay.REMUX 未按预期替换为 REMUX: %s", trace.FinalStr)
	}
	// HDR DV -> HDR.DV -> DoVi.HDR
	if !strings.Contains(trace.FinalStr, "DoVi.HDR") {
		t.Fatalf("HDR.DV 未按预期替换为 DoVi.HDR: %s", trace.FinalStr)
	}
	// H265 -> x265
	if !strings.Contains(trace.FinalStr, "x265") {
		t.Fatalf("H265 未按预期替换为 x265: %s", trace.FinalStr)
	}
	// TrueHD Atmos 7.1 -> TrueHD.Atmos.7.1 -> 移除 .Atmos -> TrueHD.7.1
	if !strings.Contains(trace.FinalStr, "TrueHD.7.1") || strings.Contains(trace.FinalStr, "Atmos") {
		t.Fatalf("Atmos 移除规则未生效: %s", trace.FinalStr)
	}
	// customization 默认分隔符 @
	if !strings.Contains(trace.FinalStr, "[简繁内封@特效]") {
		t.Fatalf("customization 分隔符未切换为 @: %s", trace.FinalStr)
	}
}

func TestSmartRenameEngine_TemplateGroupsPriorityAndChaining(t *testing.T) {
	cfg := Config{
		Enabled:         true,
		Separator:       "",
		CustomSeparator: "@",
		WordReplacements: `(?i)(?<=[\W_])NF(?=[\W_]) => Netflix
(?i)(?<=[\W_])AMZN(?=[\W_]) => Amazon`,
		TemplateGroups: `# 注释行
日番:{{title}} ({{year}})/S{{season}}/{{title}} - {{season_episode}} [{{videoFormat}}]{{fileExt}}
220542:{{title}} [TMDB-{{tmdbid}}]/{{title}} {{season_episode}}{{fileExt}}`,
	}
	rules, err := CompileConfig(cfg)
	if err != nil {
		t.Fatalf("编译模板组失败: %v", err)
	}

	// 1. 仅命中二级分类模板
	trCat := rules.Apply(pluginsdk.TransferRenameRequest{
		TemplateString: "{{title}}/{{title}}{{fileExt}}",
		RenameDict: map[string]any{
			"title":          "葬送的芙莉莲",
			"year":           "2023",
			"season":         1,
			"season_episode": "S01E01",
			"videoFormat":    "1080p",
			"fileExt":        ".mkv",
		},
		RenderStr: "葬送的芙莉莲/葬送的芙莉莲.mkv",
		Category:  "日番",
		TMDBID:    209867,
	})
	if !trCat.Updated || trCat.TemplateMatchedBy != "category:日番" || trCat.FinalStr != "葬送的芙莉莲 (2023)/S1/葬送的芙莉莲 - S01E01 [1080p].mkv" {
		t.Fatalf("二级分类模板命中异常: %+v", trCat)
	}

	// 2. 同时命中二级分类与 TMDB ID 时，TMDB ID 优先级更高
	trTMDB := rules.Apply(pluginsdk.TransferRenameRequest{
		TemplateString: "{{title}}/{{title}}{{fileExt}}",
		RenameDict: map[string]any{
			"title":          "药屋少女的呢喃",
			"tmdbid":         "220542",
			"season_episode": "S02E05",
			"fileExt":        ".mkv",
		},
		RenderStr: "药屋少女的呢喃/药屋少女的呢喃.mkv",
		Category:  "日番",
		TMDBID:    220542,
	})
	if !trTMDB.Updated || trTMDB.TemplateMatchedBy != "tmdbid:220542" || trTMDB.FinalStr != "药屋少女的呢喃 [TMDB-220542]/药屋少女的呢喃 S02E05.mkv" {
		t.Fatalf("TMDB ID 模板覆盖优先级异常: %+v", trTMDB)
	}

	// 3. 链式叠加：不改字段且不换模板时，沿用上游 UpdatedStr 并仅应用词替换
	trChain := rules.Apply(pluginsdk.TransferRenameRequest{
		TemplateString: "{{title}}/{{title}}{{fileExt}}",
		RenameDict:     map[string]any{"title": "三体", "fileExt": ".mkv"},
		RenderStr:      "三体/三体.mkv",
		Updated:        true,
		UpdatedStr:     "三体 (2024)/三体 - S01E01 NF WEB-DL.mkv",
		Source:         "UpstreamPlugin",
		Category:       "国产剧",
	})
	if !trChain.Updated || trChain.FinalStr != "三体 (2024)/三体 - S01E01 Netflix WEB-DL.mkv" {
		t.Fatalf("链式叠加词替换异常: %+v", trChain)
	}
}

func TestSmartRenamePlugin_ValidationSandboxAndActions(t *testing.T) {
	ctx := context.Background()
	p := NewPlugin()
	if _, err := p.Init(ctx, nil, pluginsdk.InitRequest{PluginID: "SmartRename"}); err != nil {
		t.Fatalf("Init 失败: %v", err)
	}

	// 禁用态 OnTransferRename 直接透传不改写
	disabledRes, err := p.OnTransferRename(ctx, pluginsdk.TransferRenameRequest{
		RenderStr: "Test/Test.H265.mkv",
	})
	if err != nil || disabledRes.Updated {
		t.Fatalf("禁用态不应改写: %+v err=%v", disabledRes, err)
	}

	// 校验非法正则与危险模板标签（{% include %}）
	badRegex := p.HandleAction(ctx, &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/config",
		Body:   []byte(`{"enabled":true,"word_replacements":"[unclosed => X"}`),
	})
	var badResp pluginsdk.APIResponse
	_ = json.Unmarshal(badRegex.Body, &badResp)
	if badResp.Success {
		t.Fatalf("非法正则必须被拒绝: %s", string(badRegex.Body))
	}

	badTpl := p.HandleAction(ctx, &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/config",
		Body:   []byte(`{"enabled":true,"template_groups":"电影:{% include \"/etc/passwd\" %}"}`),
	})
	_ = json.Unmarshal(badTpl.Body, &badResp)
	if badResp.Success {
		t.Fatalf("危险 include 模板标签必须被沙盒拦截: %s", string(badTpl.Body))
	}

	// 沙盒试跑接口 /simulate
	simRes := p.HandleAction(ctx, &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/simulate",
		Body: []byte(`{
			"category":"欧美电影",
			"tmdb_id":693134,
			"rename_dict":{"title":"沙丘2","year":"2024","videoFormat":"2160p","edition":"BluRay REMUX","effect":"HDR DV","videoCodec":"H265","audioCodec":"TrueHD Atmos 7.1","fileExt":".mkv"}
		}`),
	})
	var simEnv struct {
		Success bool       `json:"success"`
		Data    ApplyTrace `json:"data"`
	}
	if err := json.Unmarshal(simRes.Body, &simEnv); err != nil || !simEnv.Success || !simEnv.Data.Updated {
		t.Fatalf("沙盒试跑失败: err=%v body=%s", err, string(simRes.Body))
	}
	if !strings.Contains(simEnv.Data.FinalStr, "DoVi.HDR") || !strings.Contains(simEnv.Data.FinalStr, "x265") {
		t.Fatalf("沙盒输出未命中替换规则: %+v", simEnv.Data)
	}

	// 保存启用配置并触发一次真实 Hook，确认 /overview 统计与历史递增
	saveRes := p.HandleAction(ctx, &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/config",
		Body:   []byte(`{"enabled":true,"separator":".","separator_types":["edition","effect","videoCodec"],"custom_separator":"@","word_replacements":"(?i)(?<=[\\W_])H265(?=[\\W_]) => x265"}`),
	})
	_ = json.Unmarshal(saveRes.Body, &badResp)
	if !badResp.Success {
		t.Fatalf("保存合法配置失败: %s", string(saveRes.Body))
	}
	hookRes, err := p.OnTransferRename(ctx, pluginsdk.TransferRenameRequest{
		TemplateString: "{{title}} ({{year}})/{{title}} - {{videoCodec}}{{fileExt}}",
		RenameDict:     map[string]any{"title": "奥本海默", "year": "2023", "videoCodec": "H265", "fileExt": ".mkv"},
		RenderStr:      "奥本海默 (2023)/奥本海默 - H265.mkv",
		Category:       "欧美电影",
		TMDBID:         872585,
	})
	if err != nil || !hookRes.Updated || hookRes.UpdatedStr != "奥本海默 (2023)/奥本海默 - x265.mkv" {
		t.Fatalf("启用态 OnTransferRename 异常: %+v err=%v", hookRes, err)
	}
	ovRes := p.HandleAction(ctx, &pluginsdk.ActionRequest{Method: http.MethodGet, Action: "/overview"})
	if !strings.Contains(string(ovRes.Body), "奥本海默 (2023)/奥本海默 - x265.mkv") {
		t.Fatalf("overview 缺少命中历史记录: %s", string(ovRes.Body))
	}
}

func TestSmartRenameBugReportSR001ToSR005(t *testing.T) {
	ctx := context.Background()
	p := NewPlugin()
	if _, err := p.Init(ctx, nil, pluginsdk.InitRequest{PluginID: "SmartRename"}); err != nil {
		t.Fatalf("Init 失败: %v", err)
	}

	// SR-001: manifest min_core_version 必须要求 >= 1.0.2（首个内置 transfer.rename 的正式核心）
	if got := p.Manifest().MinCoreVersion; got != "1.0.2" {
		t.Fatalf("SR-001: MinCoreVersion 应为 1.0.2，实际=%q", got)
	}

	// 先保存一份合法且启用的自定义配置
	saveOK := p.HandleAction(ctx, &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/config",
		Body:   []byte(`{"enabled":true,"separator":".","separator_types":["videoCodec"],"custom_separator":"@","word_replacements":"H265 => x265\n搏击俱乐部 => SR Movie","template_groups":"550:../../escape{{fileExt}}"}`),
	})
	var okResp pluginsdk.APIResponse
	if err := json.Unmarshal(saveOK.Body, &okResp); err != nil || !okResp.Success {
		t.Fatalf("保存合法配置失败: %s", string(saveOK.Body))
	}

	// SR-002: 字段类型错误必须返回 success=false，且绝不能静默覆写原配置为默认值
	badType := p.HandleAction(ctx, &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/config",
		Body:   []byte(`{"separator_types":"not-an-array"}`),
	})
	var badTypeResp pluginsdk.APIResponse
	_ = json.Unmarshal(badType.Body, &badTypeResp)
	if badTypeResp.Success {
		t.Fatalf("SR-002: separator_types 类型错误必须拒绝保存，实际=%s", string(badType.Body))
	}
	ovAfterBad := p.HandleAction(ctx, &pluginsdk.ActionRequest{Method: http.MethodGet, Action: "/overview"})
	var ovBadEnv struct {
		Data struct {
			Config Config `json:"config"`
		} `json:"data"`
	}
	if err := json.Unmarshal(ovAfterBad.Body, &ovBadEnv); err != nil {
		t.Fatal(err)
	}
	if !ovBadEnv.Data.Config.Enabled || !strings.Contains(ovBadEnv.Data.Config.WordReplacements, "H265 => x265") {
		t.Fatalf("SR-002: 非法保存失败后原有配置被破坏: %+v", ovBadEnv.Data.Config)
	}

	// SR-003A: preview 与 dry_run 应返回改写结果，但不得写入命中历史或递增 stats
	prevRes, err := p.OnTransferRename(ctx, pluginsdk.TransferRenameRequest{
		RenderStr: "Movie/Demo.H265.mkv",
		DryRun:    true,
		Stage:     "preview",
	})
	if err != nil || !prevRes.Updated || prevRes.UpdatedStr != "Movie/Demo.x265.mkv" {
		t.Fatalf("SR-003A: preview 应正常返回改写结果: %+v err=%v", prevRes, err)
	}
	dryRes, err := p.OnTransferRename(ctx, pluginsdk.TransferRenameRequest{
		RenderStr: "Movie/Demo.H265.mkv",
		DryRun:    true,
		Stage:     "dry_run",
	})
	if err != nil || !dryRes.Updated {
		t.Fatalf("SR-003A: dry_run 应正常返回改写结果: %+v err=%v", dryRes, err)
	}

	// SR-003B: 模板输出含 ".." 路径逃逸时，插件侧主动回退原串且不记录“生效”历史
	escRes, err := p.OnTransferRename(ctx, pluginsdk.TransferRenameRequest{
		TemplateString: "{{title}}{{fileExt}}",
		RenameDict:     map[string]any{"title": "搏击俱乐部", "fileExt": ".mkv"},
		RenderStr:      "搏击俱乐部 (1999)/搏击俱乐部.mkv",
		TMDBID:         550,
		Stage:          "execute",
	})
	if err != nil || escRes.Updated {
		t.Fatalf("SR-003B: 含 .. 路径穿越的输出必须回退原串: %+v err=%v", escRes, err)
	}
	var ovEnv struct {
		Data struct {
			Stats   RenameStats           `json:"stats"`
			History []RenameHistoryRecord `json:"history"`
		} `json:"data"`
	}
	ovCheck := p.HandleAction(ctx, &pluginsdk.ActionRequest{Method: http.MethodGet, Action: "/overview"})
	if err := json.Unmarshal(ovCheck.Body, &ovEnv); err != nil {
		t.Fatal(err)
	}
	if len(ovEnv.Data.History) != 0 || ovEnv.Data.Stats.UpdatedCalls != 0 {
		t.Fatalf("SR-003: preview/dry_run 与被拒绝的越界输出均不得计入真实生效历史: stats=%+v history=%+v", ovEnv.Data.Stats, ovEnv.Data.History)
	}

	// SR-004: 灾难回溯正则 50ms 超时必须触发 fail-closed 回退并返回明确告警
	catRes := p.HandleAction(ctx, &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/simulate",
		Body:   []byte(`{"config":{"word_replacements":"(a+)+$ => X"},"template_string":"{{title}}","rename_dict":{"title":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa!"},"render_str":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa!"}`),
	})
	var catEnv struct {
		Success bool       `json:"success"`
		Data    ApplyTrace `json:"data"`
	}
	if err := json.Unmarshal(catRes.Body, &catEnv); err != nil || !catEnv.Success {
		t.Fatalf("SR-004: simulate 调用异常: err=%v body=%s", err, string(catRes.Body))
	}
	if catEnv.Data.Updated || catEnv.Data.Warning == "" || len(catEnv.Data.FailedRules) == 0 {
		t.Fatalf("SR-004: 正则超时必须回退原串且写入 Warning/FailedRules，实际=%+v", catEnv.Data)
	}

	// SR-005: 空沙盒 {} 返回 success=false；仅提供 render_str 的纯替换试跑继续合法可用
	emptySim := p.HandleAction(ctx, &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/simulate",
		Body:   []byte(`{}`),
	})
	var emptyResp pluginsdk.APIResponse
	_ = json.Unmarshal(emptySim.Body, &emptyResp)
	if emptyResp.Success {
		t.Fatalf("SR-005: 空沙盒请求必须拒绝，实际=%s", string(emptySim.Body))
	}
	renderOnly := p.HandleAction(ctx, &pluginsdk.ActionRequest{
		Method: http.MethodPost,
		Action: "/simulate",
		Body:   []byte(`{"render_str":"Demo.H265.mkv"}`),
	})
	var roEnv struct {
		Success bool       `json:"success"`
		Data    ApplyTrace `json:"data"`
	}
	if err := json.Unmarshal(renderOnly.Body, &roEnv); err != nil || !roEnv.Success || roEnv.Data.FinalStr != "Demo.x265.mkv" {
		t.Fatalf("SR-005: 仅提供 render_str 的纯替换试跑应正常工作，实际=%s", string(renderOnly.Body))
	}
}

func TestSmartRenameEngine_ComplexMoviePilotJinja2Templates(t *testing.T) {
	// 真实生产环境 MoviePilot 电影 / 剧集复杂 Jinja2 模板：含 {% set %}、三元 if/else、[list]|select|join|replace、~、(season|string).zfill(2)、.isdigit()
	movieTpl := `{{title}}{% if year %} ({{year}}){% endif %}{% if tmdbid %} {tmdb-{{tmdbid}}}{% endif %}/{{title}}{% if year %} ({{year}}){% endif %}{% if tmdbid %} {tmdb-{{tmdbid}}}{% endif %}{% set aud = audioCodec | replace('DDP ', 'DDP') | replace('TrueHD ', 'TrueHD') | replace('DTS-HD MA ', 'DTS-HD.MA') if audioCodec else '' %}{% if videoFormat or webSource or resourceType or videoCodec or videoBit or effect or aud or customization or releaseGroup %} - {% if videoFormat %}[{{videoFormat}}]{% if webSource or resourceType or videoCodec or videoBit or effect or aud or customization %} {% endif %}{% endif %}{{ [webSource, resourceType, videoCodec, videoBit, effect, aud, customization] | select | join('.') | replace(' ', '.') }}{% if releaseGroup %}{% if videoFormat or webSource or resourceType or videoCodec or videoBit or effect or aud or customization %}-{% endif %}{{releaseGroup}}{% endif %}{% endif %}{% if part %}-{{part}}{% endif %}{{fileExt}}`

	tvTpl := `{{title}}{% if year %} ({{year}}){% endif %}{% if tmdbid %} {tmdb-{{tmdbid}}}{% endif %}/Season {{(season|string).zfill(2)}}/{{title}} - {{season_episode}}{% set aud = audioCodec | replace('DDP ', 'DDP') | replace('AAC ', 'AAC') if audioCodec else '' %}{% if variant or videoFormat or webSource or resourceType or videoCodec or videoBit or effect or aud or customization or releaseGroup %} - {% if variant %}{{ ('[' ~ variant ~ ']') if (variant|string).isdigit() else variant }}{% if videoFormat or webSource or resourceType or videoCodec or videoBit or effect or aud or customization %} {% endif %}{% endif %}{% if videoFormat %}[{{videoFormat}}]{% if webSource or resourceType or videoCodec or videoBit or effect or aud or customization %} {% endif %}{% endif %}{{ [webSource, resourceType, videoCodec, videoBit, effect, aud, customization] | select | join('.') | replace(' ', '.') }}{% if releaseGroup %}{% if variant or videoFormat or webSource or resourceType or videoCodec or videoBit or effect or aud or customization %}-{% endif %}{{releaseGroup}}{% endif %}{% endif %}{% if part %}-{{part}}{% endif %}{{fileExt}}`

	cfg := DefaultConfig()
	cfg.Enabled = true
	// 同时验证自定义模板分组也能合法编译并执行复杂 Jinja2 模板
	cfg.TemplateGroups = "欧美剧:" + tvTpl
	rules, err := CompileConfig(cfg)
	if err != nil {
		t.Fatalf("复杂 Jinja2 模板组编译失败: %v", err)
	}

	// 1. 电影模板：字段分隔符 + customization @ + videoCodec/videoBit 去重 + 正则词替换，且零 Warning
	movieDict := map[string]any{
		"title":         "沙丘2",
		"year":          "2024",
		"tmdbid":        "693134",
		"videoFormat":   "2160p",
		"resourceType":  "BluRay REMUX",
		"videoCodec":    "H265 10bit",
		"videoBit":      "10bit",
		"effect":        "HDR DV",
		"audioCodec":    "TrueHD Atmos 7.1",
		"customization": "HQ.中字",
		"releaseGroup":  "WiKi",
		"fileExt":       ".mkv",
	}
	baseMovie, err := RenderRenameTemplate(movieTpl, movieDict)
	if err != nil {
		t.Fatalf("复杂电影初始模板渲染失败: %v", err)
	}
	trMovie := rules.Apply(pluginsdk.TransferRenameRequest{
		TemplateString: movieTpl,
		RenameDict:     movieDict,
		RenderStr:      baseMovie,
		Category:       "欧美电影",
		TMDBID:         693134,
	})
	if trMovie.Warning != "" {
		t.Fatalf("复杂电影模板重渲不应产生任何告警，实际 Warning=%q", trMovie.Warning)
	}
	wantMovie := "沙丘2 (2024) {tmdb-693134}/沙丘2 (2024) {tmdb-693134} - [2160p] REMUX.x265.10bit.DoVi.HDR.TrueHD.7.1.HQ@中字-WiKi.mkv"
	if !trMovie.Updated || trMovie.FinalStr != wantMovie {
		t.Fatalf("复杂电影模板重渲结果不符:\n got: %s\nwant: %s\ntrace=%+v", trMovie.FinalStr, wantMovie, trMovie)
	}

	// 2. 剧集模板分组：验证 JSON float64 season=2 -> Season 02、数字 variant -> [2026]、NF -> Netflix、customization @
	tvDict := map[string]any{
		"title":          "双城之战",
		"year":           "2021",
		"tmdbid":         float64(94605),
		"season":         float64(2),
		"season_episode": "S02E05",
		"variant":        "2026",
		"videoFormat":    "2160p",
		"webSource":      "NF",
		"resourceType":   "WEB-DL",
		"videoCodec":     "H264",
		"effect":         "DV",
		"audioCodec":     "DDP 5.1 Atmos",
		"customization":  "中字.特效字幕",
		"releaseGroup":   "ADWeb",
		"fileExt":        ".mkv",
	}
	trTV := rules.Apply(pluginsdk.TransferRenameRequest{
		TemplateString: "{{title}}/{{title}}{{fileExt}}",
		RenameDict:     tvDict,
		RenderStr:      "双城之战/双城之战.mkv",
		Category:       "欧美剧",
		TMDBID:         94605,
	})
	if trTV.Warning != "" {
		t.Fatalf("复杂剧集模板重渲不应产生任何告警，实际 Warning=%q", trTV.Warning)
	}
	wantTV := "双城之战 (2021) {tmdb-94605}/Season 02/双城之战 - S02E05 - [2026] [2160p] Netflix.WEB-DL.x264.DoVi.DDP.5.1.中字@特效字幕-ADWeb.mkv"
	if !trTV.Updated || trTV.TemplateMatchedBy != "category:欧美剧" || trTV.FinalStr != wantTV {
		t.Fatalf("复杂剧集模板分组结果不符:\n got: %s\nwant: %s\ntrace=%+v", trTV.FinalStr, wantTV, trTV)
	}
}

func TestSmartRenameEngine_P1_1_SanitizeSingleSegmentFieldsBeforeRerender(t *testing.T) {
	cfg := Config{
		Enabled:        true,
		Separator:      ".",
		SeparatorTypes: []string{"edition"},
		TemplateGroups: "日番:{{title}} ({{year}})/{{title}} - {{org_string}}{{fileExt}}",
	}
	rules, err := CompileConfig(cfg)
	if err != nil {
		t.Fatalf("编译配置失败: %v", err)
	}

	// 1. 含 "/" 的片名与含 "/"、".."、":" 的 org_string 命中模板覆盖，渲染前清洗防止裂变出多级目录
	tr := rules.Apply(pluginsdk.TransferRenameRequest{
		TemplateString: "{{title}}/{{title}}{{fileExt}}",
		RenameDict: map[string]any{
			"title":      "Fate/stay night",
			"year":       "2014",
			"org_string": "Season 01/Fate/stay night..Ep:01",
			"edition":    "BluRay REMUX",
			"fileExt":    ".mkv",
		},
		RenderStr: "Fate stay night/Fate stay night.mkv",
		Category:  "日番",
	})
	if !tr.Updated {
		t.Fatalf("期望模板覆盖生效: %+v", tr)
	}
	want := "Fate stay night (2014)/Fate stay night - Season 01 Fate stay nightEp：01.mkv"
	if tr.FinalStr != want {
		t.Fatalf("单段字段清洗结果不符:\n got: %q\nwant: %q", tr.FinalStr, want)
	}
	if strings.Count(tr.FinalStr, "/") != 1 {
		t.Fatalf("期望仅保留 1 个目录分隔符，实际=%d (%q)", strings.Count(tr.FinalStr, "/"), tr.FinalStr)
	}

	// 2. Face/Off 仅触发字段分隔符转换重渲时，同样不得裂变出额外目录层
	trFaceOff := rules.Apply(pluginsdk.TransferRenameRequest{
		TemplateString: "{{title}} ({{year}})/{{title}} - {{edition}}{{fileExt}}",
		RenameDict: map[string]any{
			"title":   "Face/Off",
			"year":    "1997",
			"edition": "BluRay REMUX",
			"fileExt": ".mkv",
		},
		RenderStr: "Face Off (1997)/Face Off - BluRay REMUX.mkv",
		Category:  "欧美电影",
	})
	if !trFaceOff.Updated {
		t.Fatalf("期望字段分隔符重渲生效: %+v", trFaceOff)
	}
	wantFaceOff := "Face Off (1997)/Face Off - BluRay.REMUX.mkv"
	if trFaceOff.FinalStr != wantFaceOff {
		t.Fatalf("Face/Off 重渲结果不符:\n got: %q\nwant: %q", trFaceOff.FinalStr, wantFaceOff)
	}
}

func TestSmartRenameEngine_P1_2_SyncTitleYearWhenTitleSeparatorUpdated(t *testing.T) {
	// 同时勾选 title 与 title_year，验证不会因为 map 遍历顺序导致 "(2022)" 被错误替换成 ".(2022)"
	cfg := Config{
		Enabled:        true,
		Separator:      ".",
		SeparatorTypes: []string{"title", "title_year"},
	}
	rules, err := CompileConfig(cfg)
	if err != nil {
		t.Fatalf("编译配置失败: %v", err)
	}

	tpl := "{{title_year}}/{{title_year}}{{fileExt}}"
	tr := rules.Apply(pluginsdk.TransferRenameRequest{
		TemplateString: tpl,
		RenameDict: map[string]any{
			"title":      "Top Gun",
			"year":       "2022",
			"title_year": "Top Gun (2022)",
			"fileExt":    ".mkv",
		},
		RenderStr: "Top Gun (2022)/Top Gun (2022).mkv",
	})
	if !tr.Updated {
		t.Fatalf("期望 title 与 title_year 同步更新: %+v", tr)
	}
	want := "Top.Gun (2022)/Top.Gun (2022).mkv"
	if tr.FinalStr != want {
		t.Fatalf("title_year 同步重算不符:\n got: %q\nwant: %q", tr.FinalStr, want)
	}

	// 空 year 兜底：title_year 同步为 updatedTitle
	trNoYear := rules.Apply(pluginsdk.TransferRenameRequest{
		TemplateString: tpl,
		RenameDict: map[string]any{
			"title":      "Top Gun",
			"year":       "",
			"title_year": "Top Gun",
			"fileExt":    ".mkv",
		},
		RenderStr: "Top Gun/Top Gun.mkv",
	})
	if !trNoYear.Updated || trNoYear.FinalStr != "Top.Gun/Top.Gun.mkv" {
		t.Fatalf("空 year 兜底异常: %+v", trNoYear)
	}
}

type delayedMockKVHost struct {
	mu           sync.Mutex
	kv           map[string][]byte
	inFlight     atomic.Int32
	maxConcurrent atomic.Int32
	writeCalls   atomic.Int64
}

func newDelayedMockKVHost() *delayedMockKVHost {
	return &delayedMockKVHost{
		kv: make(map[string][]byte),
	}
}

func (m *delayedMockKVHost) KVGet(_ context.Context, key string, dst any) (bool, error) {
	m.mu.Lock()
	raw, ok := m.kv[key]
	m.mu.Unlock()
	if !ok {
		return false, nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return false, err
	}
	return true, nil
}

func (m *delayedMockKVHost) KVSet(ctx context.Context, key string, value any) error {
	cur := m.inFlight.Add(1)
	defer m.inFlight.Add(-1)
	for {
		prev := m.maxConcurrent.Load()
		if cur <= prev || m.maxConcurrent.CompareAndSwap(prev, cur) {
			break
		}
	}

	// 注入随机延迟，放大并发乱序覆盖风险（若存在并发写会立即暴露）
	delay := time.Duration(5+rand.Intn(20)) * time.Millisecond
	select {
	case <-time.After(delay):
	case <-ctx.Done():
		return ctx.Err()
	}

	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.kv[key] = raw
	m.mu.Unlock()
	m.writeCalls.Add(1)
	return nil
}

func (m *delayedMockKVHost) ConfigSave(_ context.Context, _ map[string]any) error {
	return nil
}

func TestSmartRenamePlugin_P2_4_RecordHitSerialDebounceAndStopFlush(t *testing.T) {
	ctx := context.Background()
	p := NewPlugin()
	p.persistDebounce = 25 * time.Millisecond
	mockHost := newDelayedMockKVHost()

	p.mu.Lock()
	p.host = mockHost
	p.cfg.Enabled = true
	p.mu.Unlock()

	const totalWorkers = 80
	var wg sync.WaitGroup
	wg.Add(totalWorkers)
	for i := 0; i < totalWorkers; i++ {
		go func(idx int) {
			defer wg.Done()
			req := pluginsdk.TransferRenameRequest{
				Category: "电影",
				TMDBID:   1000 + idx,
			}
			trace := ApplyTrace{
				BaseStr:  fmt.Sprintf("Before-%03d.mkv", idx),
				FinalStr: fmt.Sprintf("After-%03d.mkv", idx),
				Updated:  true,
			}
			p.recordHit(ctx, mockHost, req, trace)
		}(i)
	}
	wg.Wait()

	// 优雅关闭时必须同步 flush 最后一批脏快照
	if err := p.Stop(ctx); err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}

	if maxC := mockHost.maxConcurrent.Load(); maxC > 1 {
		t.Fatalf("KVSet 必须严格串行写入，实际最大并发=%d", maxC)
	}
	if calls := mockHost.writeCalls.Load(); calls >= int64(totalWorkers*2) {
		t.Fatalf("期望防抖合并高频命中，但写入次数过高=%d", calls)
	}

	p.mu.RLock()
	memStats := p.stats
	memHist := append([]RenameHistoryRecord(nil), p.history...)
	p.mu.RUnlock()

	var persistedStats RenameStats
	foundStats, err := mockHost.KVGet(ctx, kvStatsKey, &persistedStats)
	if err != nil || !foundStats {
		t.Fatalf("未读取到持久化 stats: found=%v err=%v", foundStats, err)
	}
	if persistedStats.TotalCalls != totalWorkers || persistedStats.UpdatedCalls != totalWorkers || persistedStats != memStats {
		t.Fatalf("持久化 stats 与内存最终状态不一致: persisted=%+v mem=%+v", persistedStats, memStats)
	}

	var persistedHist []RenameHistoryRecord
	foundHist, err := mockHost.KVGet(ctx, kvHistoryKey, &persistedHist)
	if err != nil || !foundHist {
		t.Fatalf("未读取到持久化 history: found=%v err=%v", foundHist, err)
	}
	if len(persistedHist) != maxHistoryRecords || len(memHist) != maxHistoryRecords {
		t.Fatalf("历史记录条数不符: persisted=%d mem=%d", len(persistedHist), len(memHist))
	}
	for i := range memHist {
		if persistedHist[i].ID != memHist[i].ID || persistedHist[i].After != memHist[i].After {
			t.Fatalf("第 %d 条历史不一致: persisted=%+v mem=%+v", i, persistedHist[i], memHist[i])
		}
	}
}

func TestSmartRenamePlugin_P2_4_ClearHistoryLinearizableWithFlush(t *testing.T) {
	ctx := context.Background()
	p := NewPlugin()
	p.persistDebounce = 15 * time.Millisecond
	mockHost := newDelayedMockKVHost()

	p.mu.Lock()
	p.host = mockHost
	p.cfg.Enabled = true
	p.mu.Unlock()

	// 并发交错写入与清空历史，验证 Stop 后内存 history 与持久化 KV 严格一致（绝不会出现旧快照回写覆盖空历史）
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			p.recordHit(ctx, mockHost, pluginsdk.TransferRenameRequest{Category: "电影"}, ApplyTrace{
				BaseStr:  fmt.Sprintf("B-%d.mkv", idx),
				FinalStr: fmt.Sprintf("A-%d.mkv", idx),
				Updated:  true,
			})
			if idx%5 == 0 {
				time.Sleep(10 * time.Millisecond)
				_ = p.handleClearHistory(ctx)
			}
		}(i)
	}
	wg.Wait()
	// 末尾再做一次明确清空，模拟用户点击清空时恰好撞上防抖 worker flush
	_ = p.handleClearHistory(ctx)
	if err := p.Stop(ctx); err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}

	p.mu.RLock()
	memHist := append([]RenameHistoryRecord(nil), p.history...)
	p.mu.RUnlock()

	var persistedHist []RenameHistoryRecord
	foundHist, err := mockHost.KVGet(ctx, kvHistoryKey, &persistedHist)
	if err != nil || !foundHist {
		t.Fatalf("未读取到持久化 history: found=%v err=%v", foundHist, err)
	}
	if len(memHist) != 0 || len(persistedHist) != 0 {
		t.Fatalf("清空历史后不应被旧快照回写覆盖: mem=%d persisted=%d", len(memHist), len(persistedHist))
	}
}
