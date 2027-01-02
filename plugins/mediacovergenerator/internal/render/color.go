package render

import (
	"image"
	"image/color"
	"math"
	"regexp"
	"strconv"
	"strings"
)

type rgb struct {
	r, g, b uint8
}

func (c rgb) rgba(a uint8) color.NRGBA {
	return color.NRGBA{R: c.r, G: c.g, B: c.b, A: a}
}

func mixRGB(a, b rgb, ratio float64) rgb {
	if ratio <= 0 {
		return a
	}
	if ratio >= 1 {
		return b
	}
	return rgb{
		r: clampU8(math.Round(float64(a.r) + (float64(b.r)-float64(a.r))*ratio)),
		g: clampU8(math.Round(float64(a.g) + (float64(b.g)-float64(a.g))*ratio)),
		b: clampU8(math.Round(float64(a.b) + (float64(b.b)-float64(a.b))*ratio)),
	}
}

func contrastInk(c rgb) rgb {
	luma := 0.299*float64(c.r) + 0.587*float64(c.g) + 0.114*float64(c.b)
	if luma >= 145 {
		return cardDark
	}
	return ghostWhite
}

func rgbToHSV(c rgb) (h, s, v float64) {
	r := float64(c.r) / 255.0
	g := float64(c.g) / 255.0
	b := float64(c.b) / 255.0
	mx := math.Max(r, math.Max(g, b))
	mn := math.Min(r, math.Min(g, b))
	v = mx
	d := mx - mn
	if mx == 0 {
		s = 0
	} else {
		s = d / mx
	}
	if d == 0 {
		h = 0
		return
	}
	switch mx {
	case r:
		h = math.Mod((g-b)/d, 6)
		if h < 0 {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	case b:
		h = (r-g)/d + 4
	}
	h /= 6.0
	return
}

func hsvToRGB(h, s, v float64) rgb {
	h = math.Mod(h, 1.0)
	if h < 0 {
		h += 1.0
	}
	s = clampF(s, 0, 1)
	v = clampF(v, 0, 1)
	if s == 0 {
		u := clampU8(v * 255.0)
		return rgb{u, u, u}
	}
	i := math.Floor(h * 6.0)
	f := h*6.0 - i
	p := v * (1.0 - s)
	q := v * (1.0 - s*f)
	t := v * (1.0 - s*(1.0-f))
	var r, g, b float64
	switch int(i) % 6 {
	case 0:
		r, g, b = v, t, p
	case 1:
		r, g, b = q, v, p
	case 2:
		r, g, b = p, v, t
	case 3:
		r, g, b = p, q, v
	case 4:
		r, g, b = t, p, v
	default:
		r, g, b = v, p, q
	}
	return rgb{clampU8(r * 255.0), clampU8(g * 255.0), clampU8(b * 255.0)}
}

var namedColors = map[string]rgb{
	"red":     {255, 0, 0},
	"green":   {0, 255, 0},
	"blue":    {0, 0, 255},
	"yellow":  {255, 255, 0},
	"orange":  {255, 165, 0},
	"purple":  {128, 0, 128},
	"pink":    {255, 192, 203},
	"cyan":    {0, 255, 255},
	"magenta": {255, 0, 255},
	"lime":    {0, 255, 0},
	"navy":    {0, 0, 128},
	"teal":    {0, 128, 128},
	"silver":  {192, 192, 192},
	"gray":    {128, 128, 128},
	"grey":    {128, 128, 128},
	"maroon":  {128, 0, 0},
	"olive":   {128, 128, 0},
	"aqua":    {0, 255, 255},
	"fuchsia": {255, 0, 255},
	"white":   {255, 255, 255},
	"black":   {0, 0, 0},
}

var reRGBColor = regexp.MustCompile(`^rgba?\s*\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)(?:\s*,\s*[0-9.]+)?\s*\)$`)

func parseColorString(s string) (rgb, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return rgb{}, false
	}
	if strings.HasPrefix(s, "#") {
		h := s[1:]
		if len(h) == 3 || len(h) == 4 {
			var b strings.Builder
			for i := 0; i < 3; i++ {
				b.WriteByte(h[i])
				b.WriteByte(h[i])
			}
			h = b.String()
		}
		if len(h) == 6 || len(h) == 8 {
			r, err1 := strconv.ParseUint(h[0:2], 16, 8)
			g, err2 := strconv.ParseUint(h[2:4], 16, 8)
			bl, err3 := strconv.ParseUint(h[4:6], 16, 8)
			if err1 == nil && err2 == nil && err3 == nil {
				return rgb{uint8(r), uint8(g), uint8(bl)}, true
			}
		}
		return rgb{}, false
	}
	if m := reRGBColor.FindStringSubmatch(s); len(m) == 4 {
		r, err1 := strconv.Atoi(m[1])
		g, err2 := strconv.Atoi(m[2])
		b, err3 := strconv.Atoi(m[3])
		if err1 == nil && err2 == nil && err3 == nil &&
			r >= 0 && r <= 255 && g >= 0 && g <= 255 && b >= 0 && b <= 255 {
			return rgb{uint8(r), uint8(g), uint8(b)}, true
		}
		return rgb{}, false
	}
	if c, ok := namedColors[s]; ok {
		return c, true
	}
	return rgb{}, false
}

func isColorful(r, g, b uint8) bool {
	const threshold = 30
	mx := maxU8(r, maxU8(g, b))
	mn := minU8(r, minU8(g, b))
	if mx < threshold {
		return false
	}
	if mn > 255-threshold {
		return false
	}
	if absInt(int(r)-int(g)) < threshold && absInt(int(g)-int(b)) < threshold && absInt(int(r)-int(b)) < threshold {
		return false
	}
	return true
}

func extractDominantTint(img image.Image) rgb {
	if img == nil {
		return rgb{120, 110, 100}
	}
	thumb := scaleNRGBA(toNRGBA(img), 64, 64, false)
	// Quantize into 16x16x16 bins to find the dominant colorful bucket quickly.
	type bucket struct {
		count int
		sumR  int
		sumG  int
		sumB  int
	}
	buckets := make(map[uint16]*bucket, 128)
	pix := thumb.Pix
	for i := 0; i < len(pix); i += 4 {
		r, g, b := pix[i], pix[i+1], pix[i+2]
		if !isColorful(r, g, b) {
			continue
		}
		key := (uint16(r>>4) << 8) | (uint16(g>>4) << 4) | uint16(b>>4)
		bk := buckets[key]
		if bk == nil {
			bk = &bucket{}
			buckets[key] = bk
		}
		bk.count++
		bk.sumR += int(r)
		bk.sumG += int(g)
		bk.sumB += int(b)
	}
	var best *bucket
	for _, bk := range buckets {
		if best == nil || bk.count > best.count {
			best = bk
		}
	}
	if best == nil || best.count == 0 {
		return rgb{110, 118, 128}
	}
	raw := rgb{
		r: uint8(best.sumR / best.count),
		g: uint8(best.sumG / best.count),
		b: uint8(best.sumB / best.count),
	}
	// Macaron adjustment + slight darken matching ColorHelper.get_background_color.
	h, s, v := rgbToHSV(raw)
	s = clampF(s, 0.30, 0.60)
	v = clampF(v, 0.60, 0.90)
	mac := hsvToRGB(h, s, v)
	return rgb{
		r: clampU8(float64(mac.r) * 0.85),
		g: clampU8(float64(mac.g) * 0.85),
		b: clampU8(float64(mac.b) * 0.85),
	}
}

func resolveAccentAndTint(first image.Image, entry styleInternal, req RenderRequest) (accent rgb, tint rgb, customAccent bool) {
	tint = extractDominantTint(first)
	accent = entry.accent
	customAccent = false

	mode := strings.ToLower(strings.TrimSpace(req.BGColorMode))
	switch mode {
	case "image":
		h, s, _ := rgbToHSV(tint)
		accent = hsvToRGB(h, clampF(s, 0.45, 0.72), 0.95)
		customAccent = true
	case "custom":
		if c, ok := parseColorString(req.CustomBG); ok {
			accent = c
			tint = c
			customAccent = true
		}
	}

	// Typography ColorHex overrides accent/title color without discarding custom background tint.
	if c, ok := parseColorString(req.Typography.ColorHex); ok {
		accent = c
		customAccent = true
	}
	return accent, tint, customAccent
}

func clampU8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v)
}

func clampF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxU8(a, b uint8) uint8 {
	if a > b {
		return a
	}
	return b
}

func minU8(a, b uint8) uint8 {
	if a < b {
		return a
	}
	return b
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
