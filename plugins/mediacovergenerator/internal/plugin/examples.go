package plugin

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"sync"

	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/render"
)

type studioPlateSpec struct {
	topRGB    [3]float64
	bottomRGB [3]float64
	orbRGB    [3]float64
	accentRGB [3]float64
	orbX      float64
	orbY      float64
	orbRadius float64
	horizonY  float64
	ridgeFreq float64
	ridgeSeed float64
}

var studioPlateSpecs = []studioPlateSpec{
	// 1. Midnight Aurora Emerald
	{topRGB: [3]float64{10, 26, 44}, bottomRGB: [3]float64{16, 68, 72}, orbRGB: [3]float64{62, 226, 178}, accentRGB: [3]float64{255, 224, 152}, orbX: 0.68, orbY: 0.30, orbRadius: 0.28, horizonY: 0.72, ridgeFreq: 3.1, ridgeSeed: 0.4},
	// 2. Golden Hour Cinema Dusk
	{topRGB: [3]float64{38, 22, 48}, bottomRGB: [3]float64{142, 62, 46}, orbRGB: [3]float64{255, 196, 108}, accentRGB: [3]float64{248, 128, 92}, orbX: 0.50, orbY: 0.44, orbRadius: 0.25, horizonY: 0.68, ridgeFreq: 2.6, ridgeSeed: 1.7},
	// 3. Cobalt Sci-Fi Horizon
	{topRGB: [3]float64{12, 18, 46}, bottomRGB: [3]float64{36, 72, 148}, orbRGB: [3]float64{96, 196, 255}, accentRGB: [3]float64{168, 134, 255}, orbX: 0.32, orbY: 0.34, orbRadius: 0.26, horizonY: 0.74, ridgeFreq: 4.2, ridgeSeed: 2.9},
	// 4. Crimson Velvet Noir
	{topRGB: [3]float64{28, 10, 20}, bottomRGB: [3]float64{96, 24, 42}, orbRGB: [3]float64{236, 86, 104}, accentRGB: [3]float64{255, 186, 136}, orbX: 0.62, orbY: 0.38, orbRadius: 0.27, horizonY: 0.70, ridgeFreq: 3.4, ridgeSeed: 4.1},
	// 5. Sage Courtyard Mist
	{topRGB: [3]float64{24, 38, 36}, bottomRGB: [3]float64{72, 102, 86}, orbRGB: [3]float64{188, 228, 178}, accentRGB: [3]float64{242, 212, 152}, orbX: 0.36, orbY: 0.28, orbRadius: 0.24, horizonY: 0.66, ridgeFreq: 2.2, ridgeSeed: 5.3},
	// 6. Violet Nebula Stage
	{topRGB: [3]float64{22, 14, 48}, bottomRGB: [3]float64{84, 38, 118}, orbRGB: [3]float64{212, 134, 255}, accentRGB: [3]float64{104, 218, 244}, orbX: 0.56, orbY: 0.32, orbRadius: 0.29, horizonY: 0.73, ridgeFreq: 3.8, ridgeSeed: 6.5},
}

type exampleMeta struct {
	title    string
	subtitle string
}

var styleExampleLabels = map[int]exampleMeta{
	1:  {title: "精选电影", subtitle: "CINEMA"},
	2:  {title: "动作大片", subtitle: "ACTION"},
	3:  {title: "科幻悬疑", subtitle: "SCI-FI"},
	4:  {title: "院线预告", subtitle: "TRAILER"},
	5:  {title: "热播剧集", subtitle: "TV SERIES"},
	6:  {title: "记录影像", subtitle: "DOCUMENTARY"},
	7:  {title: "华语影院", subtitle: "CHINESE"},
	8:  {title: "精选日漫", subtitle: "ANIME"},
	9:  {title: "百叶画廊", subtitle: "MOVIES"},
	10: {title: "欧美剧集", subtitle: "DRAMA"},
	11: {title: "东方典藏", subtitle: "CLASSICS"},
	12: {title: "美术展墙", subtitle: "GALLERY"},
	13: {title: "摄影精选", subtitle: "FOCUS"},
	14: {title: "高分合集", subtitle: "COLLECTION"},
	15: {title: "胶片记忆", subtitle: "35MM FILM"},
	16: {title: "暗夜惊悚", subtitle: "THRILLER"},
}

var (
	studioPlatesOnce      sync.Once
	studioPortraitPlates  []image.Image
	studioLandscapePlates []image.Image
)

func initStudioPlates() {
	studioPlatesOnce.Do(func() {
		studioPortraitPlates = make([]image.Image, 0, len(studioPlateSpecs))
		studioLandscapePlates = make([]image.Image, 0, len(studioPlateSpecs))
		for _, spec := range studioPlateSpecs {
			studioPortraitPlates = append(studioPortraitPlates, buildStudioPlate(420, 630, spec))
			studioLandscapePlates = append(studioLandscapePlates, buildStudioPlate(640, 360, spec))
		}
	})
}

func buildStudioPlate(w, h int, spec studioPlateSpec) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fw, fh := float64(w), float64(h)
	for y := 0; y < h; y++ {
		v := float64(y) / fh
		for x := 0; x < w; x++ {
			u := float64(x) / fw
			// Base atmospheric vertical gradient
			r := spec.topRGB[0] + (spec.bottomRGB[0]-spec.topRGB[0])*v
			g := spec.topRGB[1] + (spec.bottomRGB[1]-spec.topRGB[1])*v
			b := spec.topRGB[2] + (spec.bottomRGB[2]-spec.topRGB[2])*v

			// Luminous focal orb + soft halo
			dx := (u - spec.orbX) * (fw / math.Min(fw, fh))
			dy := (v - spec.orbY) * (fh / math.Min(fw, fh))
			dist := math.Hypot(dx, dy)
			halo := math.Exp(-(dist * dist) / (spec.orbRadius * spec.orbRadius * 1.45))
			core := math.Exp(-(dist * dist) / (spec.orbRadius * spec.orbRadius * 0.20))

			// Diagonal cinematic light beam
			beamCoord := (u*0.72 + v*0.42) - (spec.orbX*0.72 + spec.orbY*0.42)
			beam := math.Exp(-(beamCoord * beamCoord) / 0.022) * 0.28

			r += spec.orbRGB[0]*halo*0.58 + spec.accentRGB[0]*core*0.48 + spec.accentRGB[0]*beam
			g += spec.orbRGB[1]*halo*0.58 + spec.accentRGB[1]*core*0.48 + spec.accentRGB[1]*beam
			b += spec.orbRGB[2]*halo*0.58 + spec.accentRGB[2]*core*0.48 + spec.accentRGB[2]*beam

			// Layered architectural / mountain silhouettes near lower third for natural poster composition
			ridge1 := spec.horizonY + 0.06*math.Sin(u*spec.ridgeFreq*math.Pi+spec.ridgeSeed) + 0.025*math.Cos(u*spec.ridgeFreq*2.3*math.Pi)
			ridge2 := spec.horizonY + 0.09 + 0.04*math.Cos(u*(spec.ridgeFreq+1.1)*math.Pi+spec.ridgeSeed*1.5)
			if v > ridge2 {
				r *= 0.28
				g *= 0.28
				b *= 0.34
			} else if v > ridge1 {
				r *= 0.52
				g *= 0.52
				b *= 0.58
			}

			// Subtle geometric cinema frame highlight lines
			if math.Abs(u-0.12) < 0.004 && v > 0.14 && v < 0.56 {
				r += 34
				g += 34
				b += 38
			}
			if math.Abs(v-0.16) < 0.003 && u > 0.12 && u < 0.42 {
				r += 28
				g += 28
				b += 32
			}

			// Soft vignette
			vx, vy := u-0.5, v-0.5
			vig := 1.0 - 0.35*(vx*vx+vy*vy)
			img.SetRGBA(x, y, color.RGBA{
				R: clampByte(r * vig),
				G: clampByte(g * vig),
				B: clampByte(b * vig),
				A: 255,
			})
		}
	}
	return img
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

// cleanRoomSampleImages returns original procedurally rendered studio artwork plates
// for live preview and on-demand style examples without third-party assets.
func cleanRoomSampleImages(aspect string, offset int) []image.Image {
	initStudioPlates()
	var pool []image.Image
	switch aspect {
	case "poster", "portrait":
		pool = studioPortraitPlates
	case "wide", "landscape":
		pool = studioLandscapePlates
	default:
		pool = make([]image.Image, 0, len(studioPortraitPlates)+len(studioLandscapePlates))
		for i := range studioPortraitPlates {
			pool = append(pool, studioPortraitPlates[i], studioLandscapePlates[i])
		}
	}
	n := len(pool)
	if n == 0 {
		return nil
	}
	out := make([]image.Image, 0, 6)
	start := ((offset % n) + n) % n
	for i := 0; i < 6 && i < n; i++ {
		out = append(out, pool[(start+i)%n])
	}
	return out
}

// renderExampleJPEG renders and caches an original clean-room sample JPEG for style 1..16.
func (p *Plugin) renderExampleJPEG(ctx context.Context, styleNum int) ([]byte, error) {
	if styleNum < 1 || styleNum > 16 {
		styleNum = 1
	}

	p.exampleMu.RLock()
	if cached, ok := p.exampleCache[styleNum]; ok && len(cached) > 0 {
		p.exampleMu.RUnlock()
		return cached, nil
	}
	p.exampleMu.RUnlock()

	spec, ok := render.LookupStyle(fmt.Sprintf("static_%d", styleNum))
	if !ok {
		return nil, fmt.Errorf("未知封面风格: %d", styleNum)
	}
	meta := styleExampleLabels[styleNum]
	if meta.title == "" {
		meta = exampleMeta{title: "精选影视", subtitle: "CINEMA"}
	}

	var zhPath, enPath, fbPath string
	if svc := p.getMediaService(); svc != nil && svc.Fonts() != nil {
		zhPath, enPath, fbPath = svc.Fonts().ResolveFonts("auto", "auto", "", "")
	}

	req := render.RenderRequest{
		StyleID:                   spec.BaseID,
		Animated:                  false,
		Title:                     meta.title,
		Subtitle:                  meta.subtitle,
		Resolution:                "480p",
		BlurSize:                  16,
		BlurSizeSet:               true,
		ColorRatio:                0.80,
		ColorRatioSet:             true,
		AllowSyntheticPlaceholder: true,
		BGColorMode:               "auto",
		Images:                    cleanRoomSampleImages(spec.Aspect, styleNum-1),
		Typography: render.TypographyConfig{
			ZHFontPath:       zhPath,
			ENFontPath:       enPath,
			FallbackFontPath: fbPath,
			TitleScale:       1.0,
		},
		FFmpegPath: p.getFFmpegPath(),
	}

	res, err := p.getEngine().RenderLivePreview(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(res.Data) == 0 {
		return nil, fmt.Errorf("渲染示例图为空")
	}

	p.exampleMu.Lock()
	if p.exampleCache == nil {
		p.exampleCache = make(map[int][]byte, 16)
	}
	p.exampleCache[styleNum] = res.Data
	p.exampleMu.Unlock()
	return res.Data, nil
}
