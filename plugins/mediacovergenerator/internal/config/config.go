package config

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	MinStyleNumber = 1
	MaxStyleNumber = 16

	DefaultMaxCacheMB       = 256
	DefaultMonitorDelaySec  = 60
	MinMonitorDelaySec      = 5
	MaxMonitorDelaySec      = 3600
	DefaultHistoryPerLib    = 10
	DefaultPageHistoryLimit = 50
	MaxPinnedItems          = 12
	MaxExcludedItems        = 50

	MaxTitleRunes    = 120
	MaxSubtitleRunes = 120
	MinFontSize      = 8
	MaxFontSize      = 240
	MinZHFontOffset  = -200
	MaxZHFontOffset  = 200
	MinTitleSpacing  = -60
	MaxTitleSpacing  = 200
	MinENLineSpacing = -60
	MaxENLineSpacing = 200
	MinLetterSpacing = -20
	MaxLetterSpacing = 80
)

var (
	hexColorRe    = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	safeKeyRe     = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	styleNumRe    = regexp.MustCompile(`^(?:(static|animated)_)?(1[0-6]|0?[1-9])$`)
	validSortBy   = map[string]bool{"": true, "Random": true, "DateCreated": true, "PremiereDate": true}
	validRes      = map[string]bool{"480p": true, "720p": true, "1080p": true}
	validAnimRes  = map[string]bool{"320x180": true, "400x225": true, "480x270": true}
	validAnimFmt  = map[string]bool{"gif": true, "webp": true}
	validReduce   = map[string]bool{"off": true, "medium": true, "strong": true}
	validBGMode   = map[string]bool{"auto": true, "image": true, "custom": true}
	validPrimary  = map[string]bool{"auto": true, "true": true, "false": true}
	validVariants = map[string]bool{"animated": true, "static": true}
	knownConfigKeys = map[string]bool{
		"enabled":                          true,
		"transfer_monitor":                 true,
		"notify":                           true,
		"cron":                             true,
		"rotate_style":                     true,
		"rotate_cron":                      true,
		"rotate_styles":                    true,
		"delay":                            true,
		"selected_servers":                 true,
		"include_libraries":                true,
		"sort_by":                          true,
		"use_primary":                      true,
		"cover_style":                      true,
		"cover_style_base":                 true,
		"cover_style_variant":              true,
		"resolution":                       true,
		"blur_size":                        true,
		"color_ratio":                      true,
		"bg_color_mode":                    true,
		"custom_bg_color":                  true,
		"title_scale":                      true,
		"zh_font":                          true,
		"en_font":                          true,
		"zh_font_preset":                   true,
		"en_font_preset":                   true,
		"zh_font_custom":                   true,
		"en_font_custom":                   true,
		"zh_font_size":                     true,
		"en_font_size":                     true,
		"zh_font_offset":                   true,
		"title_spacing":                    true,
		"en_line_spacing":                  true,
		"zh_letter_spacing":                true,
		"en_letter_spacing":                true,
		"animation_duration":               true,
		"animation_fps":                    true,
		"animation_resolution":             true,
		"animation_format":                 true,
		"animation_reduce_colors":          true,
		"animation_image_count":            true,
		"save_recent_covers":               true,
		"covers_history_limit_per_library": true,
		"covers_page_history_limit":        true,
		"max_cache_mb":                     true,
		"custom_dir":                       true,
		"library_overrides":                true,
	}
)

// ItemRef represents a pinned or excluded media server item.
// It unmarshals gracefully from either a plain item ID string or an object {id, name}.
type ItemRef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

func (r *ItemRef) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		r.ID = strings.TrimSpace(s)
		r.Name = ""
		return nil
	}
	var obj struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	r.ID = strings.TrimSpace(obj.ID)
	r.Name = strings.TrimSpace(obj.Name)
	return nil
}

// LibraryOverride stores per-library customization rules.
type LibraryOverride struct {
	Title         string    `json:"title,omitempty"`
	Subtitle      string    `json:"subtitle,omitempty"`
	TitleColor    string    `json:"title_color,omitempty"`
	ColorHex      string    `json:"color_hex,omitempty"`
	StyleID       string    `json:"style_id,omitempty"`
	SortBy        string    `json:"sort_by,omitempty"`
	BGColor       string    `json:"bg_color,omitempty"`
	Locked        bool      `json:"locked,omitempty"`
	CustomDir     string    `json:"custom_dir,omitempty"`
	RotateStyles  []int     `json:"rotate_styles,omitempty"`
	PinnedItems   []ItemRef `json:"pinned_items,omitempty"`
	ExcludedItems []ItemRef `json:"excluded_items,omitempty"`
}

// EffectiveColor returns the configured accent/title color hex.
func (o LibraryOverride) EffectiveColor() string {
	if c := NormalizeHexColor(o.TitleColor); c != "" {
		return c
	}
	return NormalizeHexColor(o.ColorHex)
}

// Normalize sanitizes a LibraryOverride in place.
func (o *LibraryOverride) Normalize() {
	o.Title = TruncateRunes(strings.TrimSpace(o.Title), MaxTitleRunes)
	o.Subtitle = TruncateRunes(strings.TrimSpace(o.Subtitle), MaxSubtitleRunes)
	c := o.EffectiveColor()
	o.TitleColor = c
	o.ColorHex = c
	if strings.TrimSpace(o.StyleID) != "" {
		if norm, _, _, ok := ParseStyleID(o.StyleID, true); ok {
			o.StyleID = norm
		} else {
			o.StyleID = ""
		}
	}
	if !validSortBy[strings.TrimSpace(o.SortBy)] {
		o.SortBy = ""
	} else {
		o.SortBy = strings.TrimSpace(o.SortBy)
	}
	o.BGColor = NormalizeHexColor(o.BGColor)
	o.CustomDir = strings.TrimSpace(o.CustomDir)
	o.RotateStyles = NormalizeStylePool(o.RotateStyles)
	o.PinnedItems = normalizeItemRefs(o.PinnedItems, MaxPinnedItems)
	o.ExcludedItems = normalizeItemRefs(o.ExcludedItems, MaxExcludedItems)
}

// Config is the persisted plugin configuration stored in Neo Host Config.
type Config struct {
	Enabled          bool     `json:"enabled"`
	TransferMonitor  bool     `json:"transfer_monitor"`
	Notify           bool     `json:"notify"`
	Cron             string   `json:"cron"`
	RotateStyle      bool     `json:"rotate_style"`
	RotateCron       string   `json:"rotate_cron"`
	RotateStyles     []int    `json:"rotate_styles"`
	Delay            int      `json:"delay"`
	SelectedServers  []string `json:"selected_servers"`
	IncludeLibraries []string `json:"include_libraries"`
	SortBy           string   `json:"sort_by"`
	UsePrimary       string   `json:"use_primary"`

	CoverStyle        string `json:"cover_style"`
	CoverStyleBase    string `json:"cover_style_base"`
	CoverStyleVariant string `json:"cover_style_variant"`

	Resolution    string  `json:"resolution"`
	BlurSize      int     `json:"blur_size"`
	ColorRatio    float64 `json:"color_ratio"`
	BGColorMode   string  `json:"bg_color_mode"`
	CustomBGColor string  `json:"custom_bg_color"`

	TitleScale      float64 `json:"title_scale"`
	ZHFontPreset    string  `json:"zh_font_preset"`
	ENFontPreset    string  `json:"en_font_preset"`
	ZHFontCustom    string  `json:"zh_font_custom"`
	ENFontCustom    string  `json:"en_font_custom"`
	ZHFontSize      int     `json:"zh_font_size"`
	ENFontSize      int     `json:"en_font_size"`
	ZHFontOffset    int     `json:"zh_font_offset"`
	TitleSpacing    int     `json:"title_spacing"`
	ENLineSpacing   int     `json:"en_line_spacing"`
	ZHLetterSpacing int     `json:"zh_letter_spacing"`
	ENLetterSpacing int     `json:"en_letter_spacing"`

	AnimationDuration     float64 `json:"animation_duration"`
	AnimationFPS          int     `json:"animation_fps"`
	AnimationResolution   string  `json:"animation_resolution"`
	AnimationFormat       string  `json:"animation_format"`
	AnimationReduceColors string  `json:"animation_reduce_colors"`
	AnimationImageCount   int     `json:"animation_image_count"`

	SaveRecentCovers             bool   `json:"save_recent_covers"`
	CoversHistoryLimitPerLibrary int    `json:"covers_history_limit_per_library"`
	CoversPageHistoryLimit       int    `json:"covers_page_history_limit"`
	MaxCacheMB                   int    `json:"max_cache_mb"`
	CustomDir                    string `json:"custom_dir"`

	LibraryOverrides map[string]LibraryOverride `json:"library_overrides"`
}

// PresetBundle is the portable JSON format for export/import preset.
type PresetBundle struct {
	Version string `json:"version"`
	Plugin  string `json:"plugin"`
	Config  Config `json:"config"`
}

// DefaultConfig returns a complete, safe default configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:                      true,
		TransferMonitor:              true,
		Notify:                       false,
		Cron:                         "",
		RotateStyle:                  false,
		RotateCron:                   "",
		RotateStyles:                 AllStyleNumbers(),
		Delay:                        DefaultMonitorDelaySec,
		SelectedServers:              []string{},
		IncludeLibraries:             []string{},
		SortBy:                       "Random",
		UsePrimary:                   "auto",
		CoverStyle:                   "animated_1",
		CoverStyleBase:               "static_1",
		CoverStyleVariant:            "animated",
		Resolution:                   "720p",
		BlurSize:                     50,
		ColorRatio:                   0.8,
		BGColorMode:                  "auto",
		CustomBGColor:                "",
		TitleScale:                   1.0,
		ZHFontPreset:                 "auto",
		ENFontPreset:                 "auto",
		ZHFontCustom:                 "",
		ENFontCustom:                 "",
		AnimationDuration:            10,
		AnimationFPS:                 12,
		AnimationResolution:          "400x225",
		AnimationFormat:              "gif",
		AnimationReduceColors:        "medium",
		AnimationImageCount:          6,
		SaveRecentCovers:             true,
		CoversHistoryLimitPerLibrary: DefaultHistoryPerLib,
		CoversPageHistoryLimit:       DefaultPageHistoryLimit,
		MaxCacheMB:                   DefaultMaxCacheMB,
		CustomDir:                    "",
		LibraryOverrides:             map[string]LibraryOverride{},
	}
}

// Clone deep-copies Config so concurrent readers/writers never share slices or maps.
func (c Config) Clone() Config {
	out := c
	out.RotateStyles = append([]int(nil), c.RotateStyles...)
	out.SelectedServers = append([]string(nil), c.SelectedServers...)
	out.IncludeLibraries = append([]string(nil), c.IncludeLibraries...)
	out.LibraryOverrides = make(map[string]LibraryOverride, len(c.LibraryOverrides))
	for k, v := range c.LibraryOverrides {
		cp := v
		cp.RotateStyles = append([]int(nil), v.RotateStyles...)
		cp.PinnedItems = append([]ItemRef(nil), v.PinnedItems...)
		cp.ExcludedItems = append([]ItemRef(nil), v.ExcludedItems...)
		out.LibraryOverrides[k] = cp
	}
	return out
}

// Normalize clamps and canonicalizes all fields.
func (c *Config) Normalize() {
	c.Cron = strings.TrimSpace(c.Cron)
	c.RotateCron = strings.TrimSpace(c.RotateCron)
	c.RotateStyles = NormalizeStylePool(c.RotateStyles)
	if len(c.RotateStyles) == 0 {
		c.RotateStyles = AllStyleNumbers()
	}

	if c.Delay < MinMonitorDelaySec {
		c.Delay = MinMonitorDelaySec
	}
	if c.Delay > MaxMonitorDelaySec {
		c.Delay = MaxMonitorDelaySec
	}

	c.SelectedServers = dedupTrimStrings(c.SelectedServers)
	c.IncludeLibraries = dedupTrimStrings(c.IncludeLibraries)

	c.SortBy = strings.TrimSpace(c.SortBy)
	if c.SortBy == "" || !validSortBy[c.SortBy] {
		c.SortBy = "Random"
	}

	c.UsePrimary = strings.ToLower(strings.TrimSpace(c.UsePrimary))
	if !validPrimary[c.UsePrimary] {
		c.UsePrimary = "auto"
	}

	variant := strings.ToLower(strings.TrimSpace(c.CoverStyleVariant))
	if !validVariants[variant] {
		variant = "animated"
	}
	defaultAnim := variant == "animated"
	if norm, base, anim, ok := ParseStyleID(c.CoverStyle, defaultAnim); ok {
		c.CoverStyle = norm
		c.CoverStyleBase = base
		if anim {
			c.CoverStyleVariant = "animated"
		} else {
			c.CoverStyleVariant = "static"
		}
	} else if _, base, _, ok := ParseStyleID(c.CoverStyleBase, defaultAnim); ok {
		num := StyleNumber(base)
		c.CoverStyleBase = fmt.Sprintf("static_%d", num)
		if defaultAnim {
			c.CoverStyle = fmt.Sprintf("animated_%d", num)
			c.CoverStyleVariant = "animated"
		} else {
			c.CoverStyle = c.CoverStyleBase
			c.CoverStyleVariant = "static"
		}
	} else {
		c.CoverStyle = "animated_1"
		c.CoverStyleBase = "static_1"
		c.CoverStyleVariant = "animated"
	}

	c.Resolution = strings.ToLower(strings.TrimSpace(c.Resolution))
	if !validRes[c.Resolution] {
		c.Resolution = "720p"
	}
	c.BlurSize = ClampBlurSize(c.BlurSize)
	c.ColorRatio = ClampColorRatio(c.ColorRatio)

	c.BGColorMode = strings.ToLower(strings.TrimSpace(c.BGColorMode))
	if !validBGMode[c.BGColorMode] {
		c.BGColorMode = "auto"
	}
	c.CustomBGColor = NormalizeHexColor(c.CustomBGColor)

	c.TitleScale = ClampTitleScale(c.TitleScale)
	c.ZHFontPreset = strings.TrimSpace(c.ZHFontPreset)
	if c.ZHFontPreset == "" {
		c.ZHFontPreset = "auto"
	}
	c.ENFontPreset = strings.TrimSpace(c.ENFontPreset)
	if c.ENFontPreset == "" {
		c.ENFontPreset = "auto"
	}
	c.ZHFontCustom = filepath.Base(strings.TrimSpace(c.ZHFontCustom))
	if c.ZHFontCustom == "." || c.ZHFontCustom == "/" {
		c.ZHFontCustom = ""
	}
	c.ENFontCustom = filepath.Base(strings.TrimSpace(c.ENFontCustom))
	if c.ENFontCustom == "." || c.ENFontCustom == "/" {
		c.ENFontCustom = ""
	}
	c.ZHFontSize = ClampFontSize(c.ZHFontSize)
	c.ENFontSize = ClampFontSize(c.ENFontSize)
	c.ZHFontOffset = ClampInt(c.ZHFontOffset, MinZHFontOffset, MaxZHFontOffset)
	c.TitleSpacing = ClampInt(c.TitleSpacing, MinTitleSpacing, MaxTitleSpacing)
	c.ENLineSpacing = ClampInt(c.ENLineSpacing, MinENLineSpacing, MaxENLineSpacing)
	c.ZHLetterSpacing = ClampInt(c.ZHLetterSpacing, MinLetterSpacing, MaxLetterSpacing)
	c.ENLetterSpacing = ClampInt(c.ENLetterSpacing, MinLetterSpacing, MaxLetterSpacing)

	if c.AnimationDuration <= 0 {
		c.AnimationDuration = 10
	}
	if c.AnimationDuration < 1 {
		c.AnimationDuration = 1
	}
	if c.AnimationDuration > 60 {
		c.AnimationDuration = 60
	}
	if c.AnimationFPS <= 0 {
		c.AnimationFPS = 12
	}
	if c.AnimationFPS < 1 {
		c.AnimationFPS = 1
	}
	if c.AnimationFPS > 30 {
		c.AnimationFPS = 30
	}
	c.AnimationResolution = strings.ToLower(strings.TrimSpace(c.AnimationResolution))
	if !validAnimRes[c.AnimationResolution] {
		c.AnimationResolution = "400x225"
	}
	c.AnimationFormat = strings.ToLower(strings.TrimSpace(c.AnimationFormat))
	if !validAnimFmt[c.AnimationFormat] {
		c.AnimationFormat = "gif"
	}
	c.AnimationReduceColors = strings.ToLower(strings.TrimSpace(c.AnimationReduceColors))
	if !validReduce[c.AnimationReduceColors] {
		c.AnimationReduceColors = "medium"
	}
	if c.AnimationImageCount < 2 {
		c.AnimationImageCount = 6
	}
	if c.AnimationImageCount > 12 {
		c.AnimationImageCount = 12
	}

	if c.CoversHistoryLimitPerLibrary < 1 {
		c.CoversHistoryLimitPerLibrary = DefaultHistoryPerLib
	}
	if c.CoversHistoryLimitPerLibrary > 100 {
		c.CoversHistoryLimitPerLibrary = 100
	}
	if c.CoversPageHistoryLimit < 5 {
		c.CoversPageHistoryLimit = DefaultPageHistoryLimit
	}
	if c.CoversPageHistoryLimit > 500 {
		c.CoversPageHistoryLimit = 500
	}
	if c.MaxCacheMB < 16 {
		c.MaxCacheMB = DefaultMaxCacheMB
	}
	if c.MaxCacheMB > 4096 {
		c.MaxCacheMB = 4096
	}
	c.CustomDir = strings.TrimSpace(c.CustomDir)

	if c.LibraryOverrides == nil {
		c.LibraryOverrides = map[string]LibraryOverride{}
	} else {
		cleaned := make(map[string]LibraryOverride, len(c.LibraryOverrides))
		for k, ov := range c.LibraryOverrides {
			key := strings.TrimSpace(k)
			if key == "" {
				continue
			}
			ov.Normalize()
			cleaned[key] = ov
		}
		c.LibraryOverrides = cleaned
	}
}

// Validate checks fields that can return user-facing validation errors (e.g., cron expressions).
func (c Config) Validate() error {
	if c.Cron != "" {
		if err := pluginsdk.ValidateCronExpr(c.Cron); err != nil {
			return fmt.Errorf("定时更新 Cron 无效: %w", err)
		}
	}
	if c.RotateStyle && c.RotateCron != "" {
		if err := pluginsdk.ValidateCronExpr(c.RotateCron); err != nil {
			return fmt.Errorf("定时轮换 Cron 无效: %w", err)
		}
	}
	return nil
}

// FromMap decodes a persisted host config map on top of defaults.
// Any decoding error falls back to normalized defaults; use FromMapStrict to inspect errors.
func FromMap(raw map[string]any) Config {
	cfg, _ := FromMapStrict(raw)
	cfg.Normalize()
	return cfg
}

// FromMapStrict decodes a persisted host config map on top of defaults and returns any decode error.
func FromMapStrict(raw map[string]any) (Config, error) {
	cfg := DefaultConfig()
	if len(raw) == 0 {
		cfg.Normalize()
		return cfg, nil
	}
	if err := cfg.ApplyPatch(raw); err != nil {
		cfg.Normalize()
		return cfg, err
	}
	return cfg, nil
}

// ToMap serializes Config into a map suitable for HostClient.ConfigSave.
func (c Config) ToMap() map[string]any {
	b, err := json.Marshal(c)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return map[string]any{}
	}
	return out
}

// ApplyPatch merges a partial JSON-like map into Config and normalizes it.
func (c *Config) ApplyPatch(patch map[string]any) error {
	if len(patch) == 0 {
		c.Normalize()
		return nil
	}
	// Normalize rotate_styles if supplied as strings like ["static_1", "2"].
	normalized := make(map[string]any, len(patch))
	for k, v := range patch {
		normalized[k] = v
	}
	if rs, ok := normalized["rotate_styles"]; ok {
		normalized["rotate_styles"] = parseStylePoolAny(rs)
	}
	// Map font selector aliases (zh_font/en_font) to zh_font_preset/en_font_preset.
	if zf, ok := normalized["zh_font"].(string); ok && strings.TrimSpace(zf) != "" {
		if existing, hasPreset := normalized["zh_font_preset"].(string); !hasPreset || strings.TrimSpace(existing) == "" {
			normalized["zh_font_preset"] = strings.TrimSpace(zf)
		}
	}
	if ef, ok := normalized["en_font"].(string); ok && strings.TrimSpace(ef) != "" {
		if existing, hasPreset := normalized["en_font_preset"].(string); !hasPreset || strings.TrimSpace(existing) == "" {
			normalized["en_font_preset"] = strings.TrimSpace(ef)
		}
	}
	// Support string/bool variants for use_primary.
	if up, ok := normalized["use_primary"]; ok {
		switch tv := up.(type) {
		case bool:
			if tv {
				normalized["use_primary"] = "true"
			} else {
				normalized["use_primary"] = "false"
			}
		}
	}
	// If cover_style_base or cover_style_variant is passed without cover_style, combine style number and variant explicitly.
	if _, hasStyle := normalized["cover_style"]; !hasStyle {
		baseStr, hasBase := normalized["cover_style_base"].(string)
		varStr, hasVar := normalized["cover_style_variant"].(string)
		if hasBase || hasVar {
			styleNum := StyleNumber(c.CoverStyleBase)
			if strings.TrimSpace(c.CoverStyle) != "" {
				styleNum = StyleNumber(c.CoverStyle)
			}
			if hasBase && strings.TrimSpace(baseStr) != "" {
				if _, _, _, ok := ParseStyleID(baseStr, false); ok {
					styleNum = StyleNumber(baseStr)
				}
			}
			anim := strings.EqualFold(strings.TrimSpace(c.CoverStyleVariant), "animated")
			if hasVar && strings.TrimSpace(varStr) != "" {
				v := strings.ToLower(strings.TrimSpace(varStr))
				if validVariants[v] {
					anim = v == "animated"
				}
			}
			normalized["cover_style_base"] = fmt.Sprintf("static_%d", styleNum)
			if anim {
				normalized["cover_style"] = fmt.Sprintf("animated_%d", styleNum)
				normalized["cover_style_variant"] = "animated"
			} else {
				normalized["cover_style"] = fmt.Sprintf("static_%d", styleNum)
				normalized["cover_style_variant"] = "static"
			}
		}
	}

	raw, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	candidate := c.Clone()
	if err := json.Unmarshal(raw, &candidate); err != nil {
		return err
	}
	candidate.Normalize()
	*c = candidate
	return nil
}

// ExportPreset creates a portable PresetBundle.
func (c Config) ExportPreset() PresetBundle {
	return PresetBundle{
		Version: "1.0.0",
		Plugin:  "MediaCoverGenerator",
		Config:  c.Clone(),
	}
}

// ApplyPreset strictly validates and imports a preset bundle (or explicit config map) into Config.
// On any validation error, the receiver is left unmodified.
func (c *Config) ApplyPreset(raw map[string]any, merge bool) error {
	if len(raw) == 0 {
		return fmt.Errorf("预设内容不能为空")
	}

	cur := raw
	if presetVal, hasPreset := cur["preset"]; hasPreset {
		inner, ok := presetVal.(map[string]any)
		if !ok || len(inner) == 0 {
			return fmt.Errorf("预设格式无效：preset 必须为非空对象")
		}
		cur = inner
	}

	if pluginVal, hasPlugin := cur["plugin"]; hasPlugin {
		pluginStr, ok := pluginVal.(string)
		if !ok || !strings.EqualFold(strings.TrimSpace(pluginStr), "MediaCoverGenerator") {
			return fmt.Errorf("预设插件标识不匹配（仅支持 MediaCoverGenerator）")
		}
	}
	if verVal, hasVer := cur["version"]; hasVer {
		verStr, ok := verVal.(string)
		if !ok || strings.TrimSpace(verStr) == "" {
			return fmt.Errorf("预设 version 字段无效")
		}
	}

	var target map[string]any
	if cfgVal, hasCfg := cur["config"]; hasCfg {
		innerCfg, ok := cfgVal.(map[string]any)
		if !ok || len(innerCfg) == 0 {
			return fmt.Errorf("预设格式无效：config 必须为非空配置对象")
		}
		target = innerCfg
	} else {
		target = make(map[string]any, len(cur))
		for k, v := range cur {
			switch k {
			case "plugin", "version", "merge":
				continue
			}
			target[k] = v
		}
	}

	if len(target) == 0 {
		return fmt.Errorf("预设中未包含任何有效配置字段")
	}
	for k := range target {
		if !knownConfigKeys[k] {
			return fmt.Errorf("预设包含未识别的配置字段: %s", k)
		}
	}

	var candidate Config
	if merge {
		candidate = c.Clone()
	} else {
		candidate = DefaultConfig()
	}
	if err := candidate.ApplyPatch(target); err != nil {
		return err
	}
	if err := candidate.Validate(); err != nil {
		return err
	}
	*c = candidate
	return nil
}

// ClampInt clamps v into [minV, maxV].
func ClampInt(v, minV, maxV int) int {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

// ClampBlurSize clamps backdrop blur radius into [0, 200].
func ClampBlurSize(v int) int {
	return ClampInt(v, 0, 200)
}

// ClampColorRatio clamps color blend ratio into [0, 1].
func ClampColorRatio(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// ClampTitleScale clamps title scale factor into [0.5, 2.0] (<=0 defaults to 1.0).
func ClampTitleScale(v float64) float64 {
	if v <= 0 {
		return 1.0
	}
	if v < 0.5 {
		return 0.5
	}
	if v > 2.0 {
		return 2.0
	}
	return v
}

// ClampFontSize clamps explicit font size to 0 (auto) or [MinFontSize, MaxFontSize].
func ClampFontSize(v int) int {
	if v <= 0 {
		return 0
	}
	if v < MinFontSize {
		return MinFontSize
	}
	if v > MaxFontSize {
		return MaxFontSize
	}
	return v
}

// TruncateRunes limits s to at most maxRunes Unicode runes.
func TruncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

// LibraryKey formats the canonical library identifier "<server_id>::<library_id>".
func LibraryKey(serverID, libraryID string) string {
	return strings.TrimSpace(serverID) + "::" + strings.TrimSpace(libraryID)
}

// ParseLibraryKey splits a canonical library key into serverID and libraryID.
func ParseLibraryKey(key string) (serverID, libraryID string, ok bool) {
	parts := strings.SplitN(strings.TrimSpace(key), "::", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", "", false
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), true
}

// SafeFileKey turns a library key into a filesystem-safe directory/file prefix.
func SafeFileKey(key string) string {
	s := strings.TrimSpace(key)
	s = strings.ReplaceAll(s, "::", "__")
	s = safeKeyRe.ReplaceAllString(s, "_")
	s = strings.Trim(s, "._-")
	if s == "" {
		return "default"
	}
	if len(s) > 96 {
		s = s[:96]
	}
	return s
}

// ParseStyleID parses "animated_3", "static_3", or "3" into canonical ID, base ID ("static_3"), and animated bool.
func ParseStyleID(raw string, defaultAnimated bool) (styleID, baseID string, animated bool, ok bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", "", false, false
	}
	m := styleNumRe.FindStringSubmatch(s)
	if len(m) != 3 {
		return "", "", false, false
	}
	num, err := strconv.Atoi(m[2])
	if err != nil || num < MinStyleNumber || num > MaxStyleNumber {
		return "", "", false, false
	}
	animated = defaultAnimated
	switch m[1] {
	case "animated":
		animated = true
	case "static":
		animated = false
	}
	baseID = fmt.Sprintf("static_%d", num)
	if animated {
		styleID = fmt.Sprintf("animated_%d", num)
	} else {
		styleID = baseID
	}
	return styleID, baseID, animated, true
}

// StyleNumber extracts 1..16 from a style ID, or returns 1 if invalid.
func StyleNumber(raw string) int {
	m := styleNumRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(raw)))
	if len(m) == 3 {
		if n, err := strconv.Atoi(m[2]); err == nil && n >= MinStyleNumber && n <= MaxStyleNumber {
			return n
		}
	}
	return 1
}

// AllStyleNumbers returns a fresh slice containing all valid style numbers (1..16).
func AllStyleNumbers() []int {
	out := make([]int, MaxStyleNumber-MinStyleNumber+1)
	for i := range out {
		out[i] = MinStyleNumber + i
	}
	return out
}

// NormalizeHexColor returns a lowercase "#rrggbb" string or "" if invalid.
func NormalizeHexColor(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "#") && len(s) == 6 {
		s = "#" + s
	}
	if !hexColorRe.MatchString(s) {
		return ""
	}
	return strings.ToLower(s)
}

// NormalizeStylePool deduplicates and sorts style numbers within 1..16.
func NormalizeStylePool(in []int) []int {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(in))
	out := make([]int, 0, len(in))
	for _, n := range in {
		if n < MinStyleNumber || n > MaxStyleNumber {
			continue
		}
		if _, dup := seen[n]; dup {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

func parseStylePoolAny(v any) []int {
	switch arr := v.(type) {
	case []int:
		return NormalizeStylePool(arr)
	case []any:
		out := make([]int, 0, len(arr))
		for _, item := range arr {
			switch tv := item.(type) {
			case float64:
				out = append(out, int(tv))
			case int:
				out = append(out, tv)
			case string:
				if _, _, _, ok := ParseStyleID(tv, true); ok {
					out = append(out, StyleNumber(tv))
				}
			}
		}
		return NormalizeStylePool(out)
	default:
		return nil
	}
}

func dedupTrimStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func normalizeItemRefs(in []ItemRef, max int) []ItemRef {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]ItemRef, 0, len(in))
	for _, item := range in {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, ItemRef{ID: id, Name: strings.TrimSpace(item.Name)})
		if len(out) >= max {
			break
		}
	}
	return out
}
