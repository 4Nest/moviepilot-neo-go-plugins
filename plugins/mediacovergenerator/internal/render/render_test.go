package render

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"math"
	"sync"
	"testing"
)

func makeTestImage(w, h int, seed int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	hue := float64((seed*53)%360) / 360.0
	c0 := hsvToRGB(hue, 0.72, 0.35)
	c1 := hsvToRGB(math.Mod(hue+0.14, 1.0), 0.78, 0.85)
	accent := hsvToRGB(math.Mod(hue+0.5, 1.0), 0.85, 0.92)
	cx := float64(w) * (0.32 + 0.36*float64(seed%3)/2.0)
	cy := float64(h) * 0.38
	rad := float64(min(w, h)) * 0.24
	for y := 0; y < h; y++ {
		yn := float64(y) / float64(max(1, h-1))
		for x := 0; x < w; x++ {
			xn := float64(x) / float64(max(1, w-1))
			col := mixRGB(c0, c1, clampF(0.55*xn+0.45*yn, 0, 1))
			d := math.Hypot(float64(x)-cx, float64(y)-cy)
			if d < rad {
				t := smoothstep(1.0 - d/rad)
				col = mixRGB(col, accent, t*0.85)
			}
			i := y*img.Stride + x*4
			img.Pix[i] = col.r
			img.Pix[i+1] = col.g
			img.Pix[i+2] = col.b
			img.Pix[i+3] = 255
		}
	}
	return img
}

func makeSamplePosters(n int) []image.Image {
	out := make([]image.Image, n)
	for i := 0; i < n; i++ {
		out[i] = makeTestImage(300, 450, i+1)
	}
	return out
}

func makeSampleBackdrops(n int) []image.Image {
	out := make([]image.Image, n)
	for i := 0; i < n; i++ {
		out[i] = makeTestImage(480, 270, i+11)
	}
	return out
}

func imageVariance(img image.Image) float64 {
	b := img.Bounds()
	var sum, sumSq float64
	var count int
	for y := b.Min.Y; y < b.Max.Y; y += 4 {
		for x := b.Min.X; x < b.Max.X; x += 4 {
			r, g, bl, _ := img.At(x, y).RGBA()
			luma := (0.299*float64(r) + 0.587*float64(g) + 0.114*float64(bl)) / 257.0
			sum += luma
			sumSq += luma * luma
			count++
		}
	}
	if count == 0 {
		return 0
	}
	mean := sum / float64(count)
	return sumSq/float64(count) - mean*mean
}

func framesDiffer(a, b *image.NRGBA) bool {
	if a.Bounds() != b.Bounds() {
		return true
	}
	diff := 0
	for i := 0; i < len(a.Pix); i += 16 {
		if absInt(int(a.Pix[i])-int(b.Pix[i])) > 4 ||
			absInt(int(a.Pix[i+1])-int(b.Pix[i+1])) > 4 ||
			absInt(int(a.Pix[i+2])-int(b.Pix[i+2])) > 4 {
			diff++
			if diff > 20 {
				return true
			}
		}
	}
	return false
}

func TestCatalogAndNormalization(t *testing.T) {
	cat := Catalog()
	if len(cat) != 16 {
		t.Fatalf("expected 16 styles, got %d", len(cat))
	}
	// Mutating returned slice must not mutate internal catalog.
	cat[0].Name = "mutated"
	cat2 := Catalog()
	if cat2[0].Name != "序幕" {
		t.Fatalf("catalog was mutated externally: got %q", cat2[0].Name)
	}

	cases := []struct {
		in   string
		num  int
		want bool
	}{
		{"animated_1", 1, true},
		{"static_2", 2, true},
		{"03", 3, true},
		{"4", 4, true},
		{"环幕", 5, true},
		{"style_6", 6, true},
		{"static-7", 7, true},
		{"8", 8, true},
		{"09", 9, true},
		{"百叶", 9, true},
		{"static_10", 10, true},
		{"月洞", 11, true},
		{"animated_12", 12, true},
		{"焦距", 13, true},
		{"style_14", 14, true},
		{"static-15", 15, true},
		{"窥视", 16, true},
		{"16", 16, true},
		{"17", 0, false},
		{"99", 0, false},
		{"unknown", 0, false},
	}
	for _, tc := range cases {
		spec, ok := LookupStyle(tc.in)
		if ok != tc.want {
			t.Errorf("LookupStyle(%q): ok=%v want %v", tc.in, ok, tc.want)
			continue
		}
		if ok && spec.Number != tc.num {
			t.Errorf("LookupStyle(%q): number=%d want %d", tc.in, spec.Number, tc.num)
		}
	}

	if got := NormalizeStyleID("static_4", true); got != "animated_4" {
		t.Errorf("NormalizeStyleID(static_4, true) = %q", got)
	}
	if got := NormalizeStyleID("animated_7", false); got != "static_7" {
		t.Errorf("NormalizeStyleID(animated_7, false) = %q", got)
	}
	if got := NormalizeStyleID("static_16", true); got != "animated_16" {
		t.Errorf("NormalizeStyleID(static_16, true) = %q", got)
	}
	if got := NormalizeStyleID("09", false); got != "static_9" {
		t.Errorf("NormalizeStyleID(09, false) = %q", got)
	}
	if got := NormalizeStyleID("invalid", false); got != "static_1" {
		t.Errorf("NormalizeStyleID(invalid, false) = %q", got)
	}
}

func TestAllStylesStaticAndMotionPhases(t *testing.T) {
	eng := NewEngine("")
	posters := makeSamplePosters(8)
	backdrops := makeSampleBackdrops(8)

	for _, st := range Catalog() {
		st := st
		t.Run(fmt.Sprintf("style_%02d_%s", st.Number, st.Name), func(t *testing.T) {
			imgs := backdrops
			var alt []image.Image
			if st.Aspect == "poster" {
				imgs = posters
			} else if st.Aspect == "dual" {
				imgs = posters[:4]
				alt = backdrops[:4]
			}
			req := RenderRequest{
				StyleID:     st.BaseID,
				Animated:    false,
				Title:       "精选华语电影",
				Subtitle:    "CINEMA COLLECTION",
				Resolution:  "480p",
				BlurSize:    50,
				ColorRatio:  0.8,
				BGColorMode: "auto",
				Images:      imgs,
				AltImages:   alt,
			}
			res, err := eng.Render(context.Background(), req)
			if err != nil {
				t.Fatalf("Render failed: %v", err)
			}
			if res.ContentType != "image/jpeg" || res.Extension != ".jpg" || res.Animated {
				t.Fatalf("unexpected result metadata: %+v", res)
			}
			if res.Width != 854 || res.Height != 480 {
				t.Fatalf("expected 854x480, got %dx%d", res.Width, res.Height)
			}
			decoded, err := jpeg.Decode(bytes.NewReader(res.Data))
			if err != nil {
				t.Fatalf("invalid JPEG output: %v", err)
			}
			if decoded.Bounds().Dx() != 854 || decoded.Bounds().Dy() != 480 {
				t.Fatalf("decoded JPEG dimensions %dx%d != 854x480", decoded.Bounds().Dx(), decoded.Bounds().Dy())
			}
			if v := imageVariance(decoded); v < 50 {
				t.Fatalf("rendered cover looks blank/flat (variance=%.2f)", v)
			}

			// Verify animated phases actually move smoothly across the cycle.
			cov, _ := eng.buildCover(req, 320, 180, true)
			f0 := cov.frame(0.0)
			moved := false
			for _, ph := range []float64{0.18, 0.35, 0.55, 0.82} {
				if framesDiffer(f0, cov.frame(ph)) {
					moved = true
					break
				}
			}
			if !moved {
				t.Fatalf("style %d produced identical frames across motion phases", st.Number)
			}
		})
	}
}

func TestRenderLivePreviewAndTypographyOverrides(t *testing.T) {
	eng := NewEngine("")
	imgs := makeSampleBackdrops(4)

	cases := []struct {
		name string
		req  RenderRequest
	}{
		{
			name: "long_cjk_wrap_and_custom_color",
			req: RenderRequest{
				StyleID:     "static_2",
				Title:       "这是一个非常长的中文媒体库标题用于测试自动缩放与折行功能",
				Subtitle:    "Ultra Long English Subtitle For Wrapping Test 2026 Edition",
				BGColorMode: "custom",
				CustomBG:    "#ff6633",
				Typography: TypographyConfig{
					TitleScale:      1.25,
					ZHFontOffset:    -12,
					TitleSpacing:    28,
					ENLineSpacing:   14,
					ZHLetterSpacing: 6,
					ENLetterSpacing: 4,
					ColorHex:        "#58dda3",
				},
				Images: imgs,
			},
		},
		{
			name: "single_long_latin_word_and_missing_fonts",
			req: RenderRequest{
				StyleID:     "static_7",
				Title:       "SUPERLONGUNBROKENMEDIACOLLECTIONTITLE",
				Subtitle:    "混合 Mixed CJK & Latin 字幕",
				BGColorMode: "image",
				Typography: TypographyConfig{
					ZHFontPath:       "/nonexistent/missing.ttf",
					ENFontPath:       "/nonexistent/missing_en.ttf",
					FallbackFontPath: "/nonexistent/missing_fb.ttf",
					ZHFontSize:       180,
					ENFontSize:       56,
				},
				Images: imgs,
			},
		},
		{
			name: "style_09_louver_live_preview",
			req: RenderRequest{
				StyleID:  "static_9",
				Title:    "百叶影集",
				Subtitle: "LOUVER GALLERY",
				Images:   makeSamplePosters(3),
			},
		},
		{
			name: "style_16_abyss_peek_dual_live_preview",
			req: RenderRequest{
				StyleID:   "static_16",
				Title:     "深渊窥视",
				Subtitle:  "ABYSS PEEK",
				Images:    makeSamplePosters(4),
				AltImages: imgs,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := eng.RenderLivePreview(context.Background(), tc.req)
			if err != nil {
				t.Fatalf("RenderLivePreview failed: %v", err)
			}
			if res.ContentType != "image/jpeg" || res.Width != 854 || res.Height != 480 {
				t.Fatalf("unexpected preview output: %s %dx%d", res.ContentType, res.Width, res.Height)
			}
			img, err := jpeg.Decode(bytes.NewReader(res.Data))
			if err != nil {
				t.Fatalf("invalid JPEG: %v", err)
			}
			if v := imageVariance(img); v < 40 {
				t.Fatalf("preview looks flat: variance=%.2f", v)
			}
		})
	}
}

func TestEmptyImagesResilience(t *testing.T) {
	eng := NewEngine("")
	for _, st := range Catalog() {
		res, err := eng.Render(context.Background(), RenderRequest{
			StyleID:    st.BaseID,
			Title:      st.Name,
			Subtitle:   "Empty Pool Fallback",
			Resolution: "480p",
			Images:     nil,
		})
		if err != nil {
			t.Fatalf("style %d empty images failed: %v", st.Number, err)
		}
		if len(res.Data) < 1000 {
			t.Fatalf("style %d empty images output suspiciously small: %d bytes", st.Number, len(res.Data))
		}
		img, err := jpeg.Decode(bytes.NewReader(res.Data))
		if err != nil {
			t.Fatalf("style %d invalid JPEG: %v", st.Number, err)
		}
		if v := imageVariance(img); v < 20 {
			t.Fatalf("style %d empty images fallback looks blank: variance=%.2f", st.Number, v)
		}
	}
}

func TestAnimatedGIFAndWebPFallback(t *testing.T) {
	eng := NewEngine("")
	ctx := context.Background()
	caps := eng.Capabilities(ctx)
	t.Logf("Engine capabilities: %+v", caps)

	if !caps.HasFFmpeg {
		t.Skip("ffmpeg not installed on host; skipping live animation encode tests")
	}

	posters := makeSamplePosters(6)
	res, err := eng.Render(ctx, RenderRequest{
		StyleID:  "animated_1",
		Animated: true,
		Title:    "动图序幕",
		Subtitle: "ANIMATED GIF",
		Images:   posters,
		Motion: MotionConfig{
			Format:       "gif",
			Resolution:   "320x180",
			DurationSec:  1.5,
			FPS:          6,
			ReduceColors: "medium",
		},
	})
	if err != nil {
		t.Fatalf("animated GIF render failed: %v", err)
	}
	if res.ContentType != "image/gif" || res.Extension != ".gif" || !res.Animated {
		t.Fatalf("expected animated gif, got %+v", res)
	}
	if !bytes.HasPrefix(res.Data, []byte("GIF8")) {
		t.Fatalf("GIF magic header mismatch")
	}
	g, err := gif.DecodeAll(bytes.NewReader(res.Data))
	if err != nil {
		t.Fatalf("gif.DecodeAll failed: %v", err)
	}
	if len(g.Image) < 2 {
		t.Fatalf("expected multi-frame GIF, got %d frames", len(g.Image))
	}
	if g.Config.Width != 320 || g.Config.Height != 180 {
		t.Fatalf("expected 320x180 GIF, got %dx%d", g.Config.Width, g.Config.Height)
	}
	t.Logf("GIF encoded OK: %d frames, %d bytes", len(g.Image), len(res.Data))

	// Test WebP request: produces animated WebP if libwebp_anim exists, otherwise falls back cleanly to GIF with warning.
	webpRes, err := eng.Render(ctx, RenderRequest{
		StyleID:  "animated_3",
		Animated: true,
		Title:    "信号迷踪",
		Subtitle: "404 SIGNAL",
		Images:   makeSampleBackdrops(4),
		Motion: MotionConfig{
			Format:       "webp",
			Resolution:   "320x180",
			DurationSec:  1.2,
			FPS:          5,
			ReduceColors: "strong",
		},
	})
	if err != nil {
		t.Fatalf("animated WebP/fallback render failed: %v", err)
	}
	if caps.SupportsWebP {
		if webpRes.ContentType != "image/webp" || !bytes.HasPrefix(webpRes.Data, []byte("RIFF")) {
			t.Fatalf("expected valid WebP, got %s", webpRes.ContentType)
		}
	} else {
		if webpRes.ContentType != "image/gif" || !webpRes.Animated || len(webpRes.Warnings) == 0 {
			t.Fatalf("expected clean GIF fallback with warning when libwebp_anim unavailable, got ct=%s anim=%v warn=%v",
				webpRes.ContentType, webpRes.Animated, webpRes.Warnings)
		}
	}
}

func TestMissingFFmpegFallsBackToStaticJPEG(t *testing.T) {
	eng := NewEngine("/nonexistent/ffmpeg-binary-xyz")
	// Clear PATH lookup fallback by testing probe with nonexistent override only if PATH lacks ffmpeg?
	// Instead test fallbackStaticJPEG directly and verify Render with empty PATH returns static JPEG + warning.
	t.Setenv("PATH", "")
	t.Setenv("MP_PLUGIN_BIN_FFMPEG", "")

	res, err := eng.Render(context.Background(), RenderRequest{
		StyleID:    "animated_5",
		Animated:   true,
		Title:      "环幕回退",
		Subtitle:   "FALLBACK",
		Resolution: "480p",
		Images:     makeSamplePosters(6),
		Motion: MotionConfig{
			Format:      "gif",
			Resolution:  "320x180",
			DurationSec: 2,
			FPS:         6,
		},
	})
	if err != nil {
		t.Fatalf("expected graceful static fallback, got err: %v", err)
	}
	if res.Animated || res.ContentType != "image/jpeg" || len(res.Warnings) == 0 {
		t.Fatalf("expected static JPEG fallback with warning, got anim=%v ct=%s warn=%v", res.Animated, res.ContentType, res.Warnings)
	}
}

func TestConcurrentRendersRaceSafe(t *testing.T) {
	eng := NewEngine("")
	posters := makeSamplePosters(6)
	backdrops := makeSampleBackdrops(6)
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 1; i <= 16; i++ {
		wg.Add(1)
		go func(styleNum int) {
			defer wg.Done()
			_, err := eng.RenderLivePreview(context.Background(), RenderRequest{
				StyleID:    fmt.Sprintf("static_%d", styleNum),
				Title:      fmt.Sprintf("并发测试 %d", styleNum),
				Subtitle:   "RACE CHECK",
				Resolution: "320x180",
				Images:     posters,
				AltImages:  backdrops,
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent render error: %v", err)
	}
}

func TestColorParsing(t *testing.T) {
	valid := map[string]rgb{
		"#f00":                 {255, 0, 0},
		"#58dda3":              {88, 221, 163},
		"#58dda3ff":            {88, 221, 163},
		"rgb(12, 34, 56)":      {12, 34, 56},
		"rgba(12, 34, 56, 0.5)": {12, 34, 56},
		"teal":                 {0, 128, 128},
	}
	for in, want := range valid {
		got, ok := parseColorString(in)
		if !ok || got != want {
			t.Errorf("parseColorString(%q) = (%v, %v), want (%v, true)", in, got, ok, want)
		}
	}
	if _, ok := parseColorString("not-a-color"); ok {
		t.Errorf("expected invalid color to fail")
	}
	// Ensure contrastInk picks dark on light and light on dark.
	if contrastInk(rgb{240, 240, 240}) != cardDark {
		t.Errorf("expected dark ink on white")
	}
	if contrastInk(rgb{10, 10, 10}) != ghostWhite {
		t.Errorf("expected light ink on black")
	}
	_ = color.NRGBA{}
}
