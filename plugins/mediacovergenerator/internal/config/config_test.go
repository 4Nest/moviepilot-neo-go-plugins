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
