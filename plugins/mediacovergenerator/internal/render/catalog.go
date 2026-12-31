package render

import (
	"context"
	"fmt"
	"image"
	"strconv"
	"strings"
)

// StyleSpec describes a cover style exposed in the catalog.
type StyleSpec struct {
	ID                string `json:"id"`                 // e.g. "animated_1" or "static_1"
	BaseID            string `json:"base_id"`            // e.g. "static_1"
	Number            int    `json:"number"`             // 1..16
	Name              string `json:"name"`               // e.g. "序幕"
	Subtitle          string `json:"subtitle"`           // short tagline
	Description       string `json:"description"`
	Aspect            string `json:"aspect"`             // "poster" | "wide" | "dual"
	Slots             int    `json:"slots"`              // 3..8
	SupportsAnimation bool   `json:"supports_animation"` // true
	DefaultAnimated   bool   `json:"default_animated"`   // true
}

// TypographyConfig controls fonts, sizing, spacing, and accent/text color overrides.
type TypographyConfig struct {
	ZHFontPath       string  `json:"zh_font_path"`
	ENFontPath       string  `json:"en_font_path"`
	FallbackFontPath string  `json:"fallback_font_path"`
	TitleScale       float64 `json:"title_scale"`       // 0.5..2.0, default 1.0
	ZHFontSize       int     `json:"zh_font_size"`      // 0 = auto
	ENFontSize       int     `json:"en_font_size"`      // 0 = auto
	ZHFontOffset     int     `json:"zh_font_offset"`    // vertical pixel offset
	TitleSpacing     int     `json:"title_spacing"`     // gap between main & sub
	ENLineSpacing    int     `json:"en_line_spacing"`
	ZHLetterSpacing  int     `json:"zh_letter_spacing"`
	ENLetterSpacing  int     `json:"en_letter_spacing"`
	ColorHex         string  `json:"color_hex"`         // optional "#rrggbb"
}

// MotionConfig controls animated GIF / WebP output settings.
type MotionConfig struct {
	Format       string  `json:"format"`        // "gif" | "webp"
	Resolution   string  `json:"resolution"`    // "320x180" | "400x225" | "480x270"
	DurationSec  float64 `json:"duration_sec"`  // 1..60, default 8..12
	FPS          int     `json:"fps"`           // 1..30, default 12..15
	ReduceColors string  `json:"reduce_colors"` // "off" | "medium" | "strong"
}

// RenderRequest is the input to Engine.Render and Engine.RenderLivePreview.
type RenderRequest struct {
	StyleID                   string
	Animated                  bool
	Title                     string
	Subtitle                  string
	Resolution                string  // "480p" | "720p" | "1080p" (16:9: 854x480 / 1280x720 / 1920x1080)
	BlurSize                  int     // 0..200, default 50
	BlurSizeSet               bool    // when true, explicit BlurSize == 0 is honored (skips blur)
	ColorRatio                float64 // 0..1, default 0.8
	ColorRatioSet             bool    // when true, explicit ColorRatio == 0 is honored
	AllowSyntheticPlaceholder bool    // only true for live preview / example generation; false for real cover writes
	BGColorMode               string  // "auto" | "image" | "custom"
	CustomBG                  string  // "#rrggbb"
	Images                    []image.Image
	AltImages                 []image.Image // optional alternate aspect images for dual styles (04, 16)
	Typography                TypographyConfig
	Motion                    MotionConfig
	FFmpegPath                string
}

// RenderResult is the encoded cover output returned by the rendering engine.
type RenderResult struct {
	Data        []byte
	ContentType string // "image/jpeg" | "image/gif" | "image/webp"
	Extension   string // ".jpg" | ".gif" | ".webp"
	Width       int
	Height      int
	Animated    bool
	Warnings    []string
}

// EngineCapabilities reports host animation encoding support.
type EngineCapabilities struct {
	HasFFmpeg    bool   `json:"has_ffmpeg"`
	SupportsGIF  bool   `json:"supports_gif"`
	SupportsWebP bool   `json:"supports_webp"`
	FFmpegPath   string `json:"ffmpeg_path"`
}

type typeSpec struct {
	mainSize          float64
	subSize           float64
	mainTracking      float64
	mainTrackingLatin float64
	subTracking       float64
	spacing           float64
	lineHeight        float64
	subLineGap        float64
	offsetY           float64
	mainUpper         bool
	subUpper          bool
	preferSerif       bool
	preferHeavy       bool
}

type styleInternal struct {
	spec   StyleSpec
	accent rgb
	typo   typeSpec
}

var (
	mintAccent = rgb{88, 221, 163}
	ghostWhite = rgb{248, 248, 255}
	silverInk  = rgb{198, 203, 210}
	inkDark    = rgb{15, 15, 17}
	cardDark   = rgb{27, 27, 29}
)

var styleTable = []styleInternal{
	{
		spec: StyleSpec{
			ID:                "animated_1",
			BaseID:            "static_1",
			Number:            1,
			Name:              "序幕",
			Subtitle:          "画幅舒展换位，标题淡出再升起",
			Description:       "满屏竖幅画廊，一幅展开，标题和标签落在展开的画面里",
			Aspect:            "poster",
			Slots:             6,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 192, subSize: 60,
			mainTracking: 0.01, mainTrackingLatin: -0.02, subTracking: 0.01,
			spacing: 34, lineHeight: 1.08, subLineGap: 12,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_2",
			BaseID:            "static_2",
			Number:            2,
			Name:              "巨幕",
			Subtitle:          "镜头推近叠化，小窗上滑换片",
			Description:       "满幅大图配粗宋体片名，角落的玻璃小窗预告下一张",
			Aspect:            "wide",
			Slots:             4,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 240, subSize: 60,
			mainTracking: 0.03, mainTrackingLatin: -0.005, subTracking: 0.01,
			spacing: 40, lineHeight: 1.08, subLineGap: 12,
			preferSerif: true,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_3",
			BaseID:            "static_3",
			Number:            3,
			Name:              "404",
			Subtitle:          "信号闪烁切出完整大图，再闪回下一张 404",
			Description:       "黑底上巨大的 404 透出一整幅图，主副标题清楚地写在下面",
			Aspect:            "wide",
			Slots:             4,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 150, subSize: 58,
			mainTracking: 0.02, mainTrackingLatin: -0.02, subTracking: 0.04,
			spacing: 22, lineHeight: 1.08, subLineGap: 12,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_4",
			BaseID:            "static_4",
			Number:            4,
			Name:              "预告",
			Subtitle:          "斜切成条错开滑入，刻度点亮下一根",
			Description:       "右侧平行四边形的大图，左下角一排同样斜度的细刻度和编号",
			Aspect:            "dual",
			Slots:             4,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 250, subSize: 60,
			mainTracking: 0.01, mainTrackingLatin: -0.02, subTracking: 0.01,
			spacing: 38, lineHeight: 1.08, subLineGap: 12,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_5",
			BaseID:            "static_5",
			Number:            5,
			Name:              "环幕",
			Subtitle:          "整圈弧幕平稳转动",
			Description:       "站在弧形巨幕中间，两侧画面朝你包过来，标题居中",
			Aspect:            "poster",
			Slots:             6,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 214, subSize: 60,
			mainTracking: 0.02, mainTrackingLatin: -0.025, subTracking: 0.01,
			spacing: 30, lineHeight: 1.08, subLineGap: 12,
			preferHeavy: true,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_6",
			BaseID:            "static_6",
			Number:            6,
			Name:              "景深",
			Subtitle:          "前卡飞向镜头，后卡依次上前",
			Description:       "大卡后面层层后退的卡片，标题落在最前面一张上",
			Aspect:            "wide",
			Slots:             5,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 186, subSize: 60,
			mainTracking: 0.01, mainTrackingLatin: -0.02, subTracking: 0.01,
			spacing: 30, lineHeight: 1.08, subLineGap: 12,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_7",
			BaseID:            "static_7",
			Number:            7,
			Name:              "详情",
			Subtitle:          "缩略图放大成主卡，其余左移补位",
			Description:       "虚化背景上的预告大卡，右侧标题和播放键，下方露出同系列",
			Aspect:            "wide",
			Slots:             6,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 186, subSize: 60,
			mainTracking: 0.01, mainTrackingLatin: -0.02, subTracking: 0.01,
			spacing: 30, lineHeight: 1.08, subLineGap: 12,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_8",
			BaseID:            "static_8",
			Number:            8,
			Name:              "扇面",
			Subtitle:          "扇面转动一格，带一点回弹",
			Description:       "海报沿大圆弧排成扇形，粗宋体标题居中在上方",
			Aspect:            "poster",
			Slots:             8,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 196, subSize: 58,
			mainTracking: 0.03, mainTrackingLatin: -0.005, subTracking: 0.01,
			spacing: 18, lineHeight: 1.08, subLineGap: 12,
			preferSerif: true,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_9",
			BaseID:            "static_9",
			Number:            9,
			Name:              "百叶",
			Subtitle:          "整幅画面像百叶窗一样逐条翻面",
			Description:       "海报三色调印在立体百叶窗上，片名在左，完整海报在右",
			Aspect:            "poster",
			Slots:             3,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 220, subSize: 56,
			mainTracking: 0.02, mainTrackingLatin: -0.025, subTracking: 0.16,
			spacing: 34, lineHeight: 1.08, subLineGap: 12,
			subUpper:    true,
			preferHeavy: true,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_10",
			BaseID:            "static_10",
			Number:            10,
			Name:              "对开",
			Subtitle:          "新海报从上往下切入，色块带着片名从下往上升起",
			Description:       "整幅海报在左，右边是取自海报的色块和片名，前后两张颜色不重样",
			Aspect:            "poster",
			Slots:             3,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 256, subSize: 56,
			mainTracking: 0.02, mainTrackingLatin: -0.025, subTracking: 0.16,
			spacing: 40, lineHeight: 1.08, subLineGap: 12,
			subUpper:    true,
			preferHeavy: true,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_11",
			BaseID:            "static_11",
			Number:            11,
			Name:              "月洞",
			Subtitle:          "旧画顺着龛口滑上去，下一幅从下面推上来，墙的颜色跟着换",
			Description:       "深色墙上开一扇顶天的大拱龛，整幅海报装在卡纸里，片名刻在右侧墙上",
			Aspect:            "poster",
			Slots:             3,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 228, subSize: 56,
			mainTracking: 0.02, mainTrackingLatin: -0.025, subTracking: 0.16,
			spacing: 32, lineHeight: 1.08, subLineGap: 12,
			subUpper:    true,
			preferSerif: true,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_12",
			BaseID:            "static_12",
			Number:            12,
			Name:              "展墙",
			Subtitle:          "整排挂画缓缓向左滑过，一幅接一幅从板后出来",
			Description:       "纸墙上一块说明板写着竖排片名，横杆上挂着一排大小不一的画",
			Aspect:            "poster",
			Slots:             3,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 236, subSize: 54,
			mainTracking: 0.02, mainTrackingLatin: -0.025, subTracking: 0.16,
			spacing: 30, lineHeight: 1.08, subLineGap: 12,
			subUpper:    true,
			preferSerif: true,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_13",
			BaseID:            "static_13",
			Number:            13,
			Name:              "焦距",
			Subtitle:          "半按快门绿框合焦锁定，上下暗钛双帘快门 2.6× 疾速中缝合拢闪拍切出新画",
			Description:       "现代微单取景器构图：纤细四角对焦括号、中心留空十字准星、曝光标尺与镜头参数",
			Aspect:            "wide",
			Slots:             4,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 206, subSize: 58,
			mainTracking: 0.02, mainTrackingLatin: -0.02, subTracking: 0.12,
			spacing: 28, lineHeight: 1.08, subLineGap: 12,
			subUpper: true,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_14",
			BaseID:            "static_14",
			Number:            14,
			Name:              "叠影",
			Subtitle:          "前卡向右上方弧线飞旋钻回牌底，后方海报弹性扶正迎光扫过镜面高光",
			Description:       "美术馆典藏展墙光影与渐层粗宋体，右侧三张精装棱边海报错层悬浮带景深微光",
			Aspect:            "poster",
			Slots:             3,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 228, subSize: 56,
			mainTracking: 0.03, mainTrackingLatin: -0.01, subTracking: 0.14,
			spacing: 32, lineHeight: 1.08, subLineGap: 12,
			subUpper:    true,
			preferSerif: true,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_15",
			BaseID:            "static_15",
			Number:            15,
			Name:              "胶卷",
			Subtitle:          "整条胶片带连同齿孔疾速斜向过片，带运动拖影与抓片回弹",
			Description:       "大斜角 35mm 电影胶片带斜贯画布，镂空透光齿孔映出暗房彩色流光",
			Aspect:            "wide",
			Slots:             4,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 204, subSize: 56,
			mainTracking: 0.02, mainTrackingLatin: -0.02, subTracking: 0.14,
			spacing: 24, lineHeight: 1.08, subLineGap: 12,
			subUpper:    true,
			preferHeavy: true,
		},
	},
	{
		spec: StyleSpec{
			ID:                "animated_16",
			BaseID:            "static_16",
			Number:            16,
			Name:              "窥视",
			Subtitle:          "血脉脉动蔓延，巨眼闭合成猩红血缝切出新画再骤然睁开",
			Description:       "暗红血脉缠绕的漆黑深渊中央，一只巨眼透视片库剧照，底部为枯骨白指甲划刻渗血片名与高对比骨绯副标",
			Aspect:            "dual",
			Slots:             4,
			SupportsAnimation: true,
			DefaultAnimated:   true,
		},
		accent: mintAccent,
		typo: typeSpec{
			mainSize: 184, subSize: 54,
			mainTracking: 0.06, mainTrackingLatin: 0.02, subTracking: 0.22,
			spacing: 18, lineHeight: 1.08, subLineGap: 12,
			subUpper:    true,
			preferSerif: true,
		},
	},
}

// Catalog returns a copy of all 16 supported cover style specifications.
func Catalog() []StyleSpec {
	out := make([]StyleSpec, len(styleTable))
	for i, s := range styleTable {
		out[i] = s.spec
	}
	return out
}

func lookupInternal(id string) (styleInternal, bool) {
	raw := strings.TrimSpace(id)
	if raw == "" {
		return styleInternal{}, false
	}
	lower := strings.ToLower(raw)

	// Match by exact ID, BaseID, or Name first.
	for _, entry := range styleTable {
		if lower == entry.spec.ID || lower == entry.spec.BaseID || raw == entry.spec.Name {
			return entry, true
		}
	}

	// Match numeric forms: "1", "01", "style_1", "static_1", "animated_1", "static-1", "animated-1".
	trimmed := lower
	for _, prefix := range []string{"animated_", "static_", "style_", "animated-", "static-", "style-"} {
		if strings.HasPrefix(trimmed, prefix) {
			trimmed = strings.TrimPrefix(trimmed, prefix)
			break
		}
	}
	if n, err := strconv.Atoi(trimmed); err == nil && n >= 1 && n <= len(styleTable) {
		return styleTable[n-1], true
	}
	return styleInternal{}, false
}

// LookupStyle finds a style by id (e.g. "animated_1", "static_1", "1", "01", or Chinese name).
func LookupStyle(id string) (StyleSpec, bool) {
	entry, ok := lookupInternal(id)
	if !ok {
		return StyleSpec{}, false
	}
	return entry.spec, true
}

// NormalizeStyleID converts any valid style identifier into "animated_<N>" or "static_<N>".
func NormalizeStyleID(id string, animated bool) string {
	entry, ok := lookupInternal(id)
	num := 1
	if ok {
		num = entry.spec.Number
	}
	if animated {
		return fmt.Sprintf("animated_%d", num)
	}
	return fmt.Sprintf("static_%d", num)
}

const (
	maxTitleRunes        = 120
	minTitleScale        = 0.5
	maxTitleScale        = 2.0
	minFontSize          = 8
	maxFontSize          = 240
	minFontOffset        = -200
	maxFontOffset        = 200
	minTitleSpacing      = -60
	maxTitleSpacing      = 200
	minLetterSpacing     = -20
	maxLetterSpacing     = 80
)

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || s == "" {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func clampIntRange(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func sanitizeTypographyConfig(cfg TypographyConfig) TypographyConfig {
	out := cfg
	if out.TitleScale <= 0 {
		out.TitleScale = 1.0
	} else {
		out.TitleScale = clampF(out.TitleScale, minTitleScale, maxTitleScale)
	}
	if out.ZHFontSize != 0 {
		out.ZHFontSize = clampIntRange(out.ZHFontSize, minFontSize, maxFontSize)
	}
	if out.ENFontSize != 0 {
		out.ENFontSize = clampIntRange(out.ENFontSize, minFontSize, maxFontSize)
	}
	out.ZHFontOffset = clampIntRange(out.ZHFontOffset, minFontOffset, maxFontOffset)
	if out.TitleSpacing != 0 {
		out.TitleSpacing = clampIntRange(out.TitleSpacing, minTitleSpacing, maxTitleSpacing)
	}
	if out.ENLineSpacing != 0 {
		out.ENLineSpacing = clampIntRange(out.ENLineSpacing, minTitleSpacing, maxTitleSpacing)
	}
	out.ZHLetterSpacing = clampIntRange(out.ZHLetterSpacing, minLetterSpacing, maxLetterSpacing)
	out.ENLetterSpacing = clampIntRange(out.ENLetterSpacing, minLetterSpacing, maxLetterSpacing)
	return out
}

func applyTypeOverrides(base typeSpec, rawCfg TypographyConfig) typeSpec {
	cfg := sanitizeTypographyConfig(rawCfg)
	out := base
	scale := cfg.TitleScale
	if cfg.ZHFontSize > 0 {
		out.mainSize = float64(cfg.ZHFontSize)
	}
	if cfg.ENFontSize > 0 {
		out.subSize = float64(cfg.ENFontSize)
	}
	out.mainSize = clampF(out.mainSize*scale, float64(minFontSize), float64(maxFontSize)*maxTitleScale)
	out.subSize = clampF(out.subSize*scale, float64(minFontSize), float64(maxFontSize)*maxTitleScale)
	if cfg.TitleSpacing != 0 {
		out.spacing = float64(cfg.TitleSpacing)
	}
	out.spacing = clampF(out.spacing*scale, float64(minTitleSpacing), float64(maxTitleSpacing)*maxTitleScale)
	if cfg.ENLineSpacing != 0 {
		out.subLineGap = float64(cfg.ENLineSpacing)
	}
	out.subLineGap = clampF(out.subLineGap*scale, float64(minTitleSpacing), float64(maxTitleSpacing)*maxTitleScale)
	if cfg.ZHFontOffset != 0 {
		out.offsetY = float64(cfg.ZHFontOffset)
	}
	if cfg.ZHLetterSpacing != 0 {
		// Convert pixel tracking override at 1080p baseline to font-size ratio.
		if out.mainSize > 0 {
			r := clampF(float64(cfg.ZHLetterSpacing)/out.mainSize, -0.5, 1.5)
			out.mainTracking = r
			out.mainTrackingLatin = r
		}
	}
	if cfg.ENLetterSpacing != 0 {
		if out.subSize > 0 {
			out.subTracking = clampF(float64(cfg.ENLetterSpacing)/out.subSize, -0.5, 1.5)
		}
	}
	return out
}

// Compile-time check that Engine satisfies the expected public methods.
var _ interface {
	Capabilities(context.Context) EngineCapabilities
	Render(context.Context, RenderRequest) (*RenderResult, error)
	RenderLivePreview(context.Context, RenderRequest) (*RenderResult, error)
} = (*Engine)(nil)
