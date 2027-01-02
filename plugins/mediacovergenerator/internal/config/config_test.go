package config

import (
	"encoding/json"
	"testing"
)

func TestDefaultConfigAndValidation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config should validate: %v", err)
	}
	if cfg.CoverStyle != "animated_1" || cfg.CoverStyleBase != "static_1" || cfg.CoverStyleVariant != "animated" {
		t.Fatalf("unexpected default style: %+v", cfg)
	}
	if len(cfg.RotateStyles) != 16 {
		t.Fatalf("expected 16 rotate styles, got %v", cfg.RotateStyles)
	}
}

func TestConfigCronValidation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Cron = "0 4 * * *"
	cfg.RotateStyle = true
	cfg.RotateCron = "0 5 * * 1"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid vixie crons rejected: %v", err)
	}

	cfg.Cron = "invalid cron"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid cron error")
	}

	cfg.Cron = ""
	cfg.RotateCron = "*/0 * * * *"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid rotate_cron error")
	}
}

func TestConfigPatchAndItemRefAliases(t *testing.T) {
	cfg := DefaultConfig()
	err := cfg.ApplyPatch(map[string]any{
		"cover_style":   "static_4",
		"delay":         1,
		"rotate_styles": []any{"static_2", 5, "animated_9", "static_16", 99, 0, 17},
		"use_primary":   true,
		"library_overrides": map[string]any{
			"emby1::lib1": map[string]any{
				"title":          "科幻电影",
				"color_hex":      "FF5500",
				"pinned_items":   []any{"id1", map[string]any{"id": "id2", "name": "Dune"}},
				"excluded_items": []any{"bad1"},
			},
		},
	})
	if err != nil {
		t.Fatalf("ApplyPatch failed: %v", err)
	}
	if cfg.CoverStyle != "static_4" || cfg.CoverStyleVariant != "static" {
		t.Fatalf("expected static_4, got %s (%s)", cfg.CoverStyle, cfg.CoverStyleVariant)
	}
	if cfg.Delay != MinMonitorDelaySec {
		t.Fatalf("expected delay clamped to %d, got %d", MinMonitorDelaySec, cfg.Delay)
	}
	if cfg.UsePrimary != "true" {
		t.Fatalf("expected use_primary=true, got %q", cfg.UsePrimary)
	}
	if len(cfg.RotateStyles) != 4 || cfg.RotateStyles[0] != 2 || cfg.RotateStyles[1] != 5 || cfg.RotateStyles[2] != 9 || cfg.RotateStyles[3] != 16 {
		t.Fatalf("unexpected rotate_styles: %v", cfg.RotateStyles)
	}
	ov := cfg.LibraryOverrides["emby1::lib1"]
	if ov.EffectiveColor() != "#ff5500" {
		t.Fatalf("expected normalized #ff5500, got %q", ov.EffectiveColor())
	}
	if len(ov.PinnedItems) != 2 || ov.PinnedItems[0].ID != "id1" || ov.PinnedItems[1].Name != "Dune" {
		t.Fatalf("unexpected pinned_items: %+v", ov.PinnedItems)
	}
}

func TestPresetExportImport(t *testing.T) {
	cfg := DefaultConfig()
	cfg.CoverStyle = "animated_6"
	cfg.BlurSize = 80
	bundle := cfg.ExportPreset()
	rawBytes, _ := json.Marshal(bundle)
	var rawMap map[string]any
	_ = json.Unmarshal(rawBytes, &rawMap)

	restored := DefaultConfig()
	if err := restored.ApplyPreset(rawMap, false); err != nil {
		t.Fatalf("ApplyPreset failed: %v", err)
	}
	if restored.CoverStyle != "animated_6" || restored.BlurSize != 80 {
		t.Fatalf("preset restore mismatch: %+v", restored)
	}
}

func TestSubtitlesAndKeys(t *testing.T) {
	title, sub, _ := ResolveLibraryTitle("4K电影", "movies", nil)
	if title != "4K电影" || sub != "4K MOVIES" {
		t.Fatalf("unexpected title/sub: %q / %q", title, sub)
	}
	key := LibraryKey("emby-main", "lib/01")
	s, l, ok := ParseLibraryKey(key)
	if !ok || s != "emby-main" || l != "lib/01" {
		t.Fatalf("ParseLibraryKey failed: %q -> %q %q %v", key, s, l, ok)
	}
	if SafeFileKey(key) != "emby-main__lib_01" {
		t.Fatalf("unexpected SafeFileKey: %q", SafeFileKey(key))
	}
}

func TestConfigPatchFontAliases(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.ApplyPatch(map[string]any{
		"zh_font": "smiley.ttf",
		"en_font": "anton.ttf",
	}); err != nil {
		t.Fatalf("ApplyPatch failed: %v", err)
	}
	if cfg.ZHFontPreset != "smiley.ttf" || cfg.ENFontPreset != "anton.ttf" {
		t.Fatalf("expected font aliases persisted, got zh=%q en=%q", cfg.ZHFontPreset, cfg.ENFontPreset)
	}

	// Explicit preset key takes precedence over alias when both provided.
	if err := cfg.ApplyPatch(map[string]any{
		"zh_font":        "ignored.ttf",
		"zh_font_preset": "custom_zh.ttf",
	}); err != nil {
		t.Fatalf("ApplyPatch failed: %v", err)
	}
	if cfg.ZHFontPreset != "custom_zh.ttf" {
		t.Fatalf("expected explicit zh_font_preset to win, got %q", cfg.ZHFontPreset)
	}
}

func TestStyles09To16ParsingAndPool(t *testing.T) {
	for i := 1; i <= 16; i++ {
		rawAnim := "animated_" + string(rune('0'+i/10)) + string(rune('0'+i%10))
		if i < 10 {
			rawAnim = "animated_" + string(rune('0'+i))
		}
		norm, base, anim, ok := ParseStyleID(rawAnim, false)
		if !ok || !anim || StyleNumber(norm) != i || StyleNumber(base) != i {
			t.Fatalf("ParseStyleID(%q) failed: norm=%q base=%q anim=%v ok=%v", rawAnim, norm, base, anim, ok)
		}
	}
	// Leading zero support & boundary rejection.
	if norm, _, anim, ok := ParseStyleID("09", true); !ok || !anim || norm != "animated_9" {
		t.Fatalf("ParseStyleID(09, true) = (%q, %v, %v)", norm, anim, ok)
	}
	if norm, _, anim, ok := ParseStyleID("static_16", true); !ok || anim || norm != "static_16" {
		t.Fatalf("ParseStyleID(static_16, true) = (%q, %v, %v)", norm, anim, ok)
	}
	for _, bad := range []string{"0", "17", "static_0", "animated_17", "static_99"} {
		if _, _, _, ok := ParseStyleID(bad, true); ok {
			t.Fatalf("expected ParseStyleID(%q) to fail", bad)
		}
	}
	pool := NormalizeStylePool([]int{16, 9, 1, 16, 0, 17, 12})
	want := []int{1, 9, 12, 16}
	if len(pool) != len(want) {
		t.Fatalf("unexpected pool: %v", pool)
	}
	for i := range want {
		if pool[i] != want[i] {
			t.Fatalf("pool[%d]=%d want %d", i, pool[i], want[i])
		}
	}
}

func TestCoverStyleVariantAndBasePartialPatch(t *testing.T) {
	// Start from static_4, patch only cover_style_variant=animated -> must become animated_4!
	cfg := DefaultConfig()
	if err := cfg.ApplyPatch(map[string]any{"cover_style": "static_4"}); err != nil {
		t.Fatalf("initial patch failed: %v", err)
	}
	if err := cfg.ApplyPatch(map[string]any{"cover_style_variant": "animated"}); err != nil {
		t.Fatalf("variant-only patch failed: %v", err)
	}
	if cfg.CoverStyle != "animated_4" || cfg.CoverStyleBase != "static_4" || cfg.CoverStyleVariant != "animated" {
		t.Fatalf("expected animated_4/static_4/animated, got %s/%s/%s", cfg.CoverStyle, cfg.CoverStyleBase, cfg.CoverStyleVariant)
	}

	// Patch only cover_style_base=static_11 while animated -> must remain animated_11!
	if err := cfg.ApplyPatch(map[string]any{"cover_style_base": "static_11"}); err != nil {
		t.Fatalf("base-only patch failed: %v", err)
	}
	if cfg.CoverStyle != "animated_11" || cfg.CoverStyleBase != "static_11" || cfg.CoverStyleVariant != "animated" {
		t.Fatalf("expected animated_11/static_11/animated, got %s/%s/%s", cfg.CoverStyle, cfg.CoverStyleBase, cfg.CoverStyleVariant)
	}

	// Patch only cover_style_variant=static -> must become static_11!
	if err := cfg.ApplyPatch(map[string]any{"cover_style_variant": "static"}); err != nil {
		t.Fatalf("variant->static patch failed: %v", err)
	}
	if cfg.CoverStyle != "static_11" || cfg.CoverStyleBase != "static_11" || cfg.CoverStyleVariant != "static" {
		t.Fatalf("expected static_11/static_11/static, got %s/%s/%s", cfg.CoverStyle, cfg.CoverStyleBase, cfg.CoverStyleVariant)
	}
}

func TestTypographyAndTextClamping(t *testing.T) {
	cfg := DefaultConfig()
	longTitle := ""
	for i := 0; i < 200; i++ {
		longTitle += "影"
	}
	err := cfg.ApplyPatch(map[string]any{
		"blur_size":         0,
		"color_ratio":       0.0,
		"title_scale":       9.5,
		"zh_font_size":      5,
		"en_font_size":      999,
		"zh_font_offset":    -9999,
		"title_spacing":     50000,
		"en_line_spacing":   -500,
		"zh_letter_spacing": 300,
		"en_letter_spacing": -100,
		"library_overrides": map[string]any{
			"emby1::lib1": map[string]any{
				"title":    longTitle,
				"subtitle": longTitle,
			},
		},
	})
	if err != nil {
		t.Fatalf("ApplyPatch failed: %v", err)
	}
	if cfg.BlurSize != 0 || cfg.ColorRatio != 0 {
		t.Fatalf("expected explicit zeros preserved, got blur=%d ratio=%v", cfg.BlurSize, cfg.ColorRatio)
	}
	if cfg.TitleScale != 2.0 || cfg.ZHFontSize != MinFontSize || cfg.ENFontSize != MaxFontSize {
		t.Fatalf("unexpected font size/scale clamps: %+v", cfg)
	}
	if cfg.ZHFontOffset != MinZHFontOffset || cfg.TitleSpacing != MaxTitleSpacing ||
		cfg.ENLineSpacing != MinENLineSpacing || cfg.ZHLetterSpacing != MaxLetterSpacing ||
		cfg.ENLetterSpacing != MinLetterSpacing {
		t.Fatalf("unexpected spacing/offset clamps: offset=%d titleSp=%d enLine=%d zhLet=%d enLet=%d",
			cfg.ZHFontOffset, cfg.TitleSpacing, cfg.ENLineSpacing, cfg.ZHLetterSpacing, cfg.ENLetterSpacing)
	}
	ov := cfg.LibraryOverrides["emby1::lib1"]
	if len([]rune(ov.Title)) != MaxTitleRunes || len([]rune(ov.Subtitle)) != MaxSubtitleRunes {
		t.Fatalf("expected override title/subtitle truncated to %d runes, got %d / %d",
			MaxTitleRunes, len([]rune(ov.Title)), len([]rune(ov.Subtitle)))
	}
}

func TestStrictPresetValidationAndFromMapStrict(t *testing.T) {
	orig := DefaultConfig()
	orig.CoverStyle = "static_9"
	orig.CoverStyleBase = "static_9"
	orig.CoverStyleVariant = "static"
	orig.BlurSize = 25
	orig.LibraryOverrides["emby1::lib1"] = LibraryOverride{Title: "KeepMe", Locked: true}

	badPresets := []struct {
		name string
		raw  map[string]any
	}{
		{"empty", map[string]any{}},
		{"unknown_root_fields", map[string]any{"hello": "world"}},
		{"non_object_preset", map[string]any{"preset": []any{1, 2, 3}}},
		{"wrong_plugin", map[string]any{"plugin": "OtherPlugin", "config": map[string]any{"blur_size": 10}}},
		{"empty_config", map[string]any{"plugin": "MediaCoverGenerator", "config": map[string]any{}}},
		{"unknown_config_field", map[string]any{"plugin": "MediaCoverGenerator", "config": map[string]any{"bogus_key": 123}}},
		{"invalid_cron", map[string]any{"plugin": "MediaCoverGenerator", "config": map[string]any{"cron": "bad cron expr"}}},
		{"bad_type", map[string]any{"plugin": "MediaCoverGenerator", "config": map[string]any{"blur_size": "not-an-int"}}},
	}
	for _, tc := range badPresets {
		cfg := orig.Clone()
		if err := cfg.ApplyPreset(tc.raw, false); err == nil {
			t.Fatalf("case %s: expected ApplyPreset to reject invalid preset", tc.name)
		}
		if cfg.CoverStyle != "static_9" || cfg.BlurSize != 25 || !cfg.LibraryOverrides["emby1::lib1"].Locked {
			t.Fatalf("case %s: failed ApplyPreset mutated receiver: %+v", tc.name, cfg)
		}
	}

	if _, err := FromMapStrict(map[string]any{"blur_size": "invalid-string"}); err == nil {
		t.Fatal("expected FromMapStrict to return type decode error")
	}
}
