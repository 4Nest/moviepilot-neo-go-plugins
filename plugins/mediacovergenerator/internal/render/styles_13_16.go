package render

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand"
	"sync"

	xdraw "golang.org/x/image/draw"
)

// Compile-time checks that all 4 renderers implement coverRenderer.
var (
	_ coverRenderer = (*viewfinderCover)(nil)
	_ coverRenderer = (*stackCover)(nil)
	_ coverRenderer = (*filmstripCover)(nil)
	_ coverRenderer = (*abyssPeekCover)(nil)
)

// ================================================================ Shared Helpers (Styles 13–16)

func s1316Lerp(a, b, t float64) float64 {
	return a + (b-a)*t
}

func s1316EaseBack(v, overshoot float64) float64 {
	t := clampF(v, 0, 1) - 1.0
	return 1.0 + (overshoot+1.0)*t*t*t + overshoot*t*t
}

func s1316WrapPhase(phase float64) float64 {
	p := math.Mod(phase, 1.0)
	if p < 0 {
		p += 1.0
	}
	return p
}

func s1316ModInt(a, n int) int {
	if n <= 0 {
		return 0
	}
	r := a % n
	if r < 0 {
		r += n
	}
	return r
}

func s1316AdjustSaturation(src *image.NRGBA, factor float64) *image.NRGBA {
	if math.Abs(factor-1.0) < 1e-3 {
		return cloneNRGBA(src)
	}
	dst := cloneNRGBA(src)
	pix := dst.Pix
	for i := 0; i < len(pix); i += 4 {
		r := float64(pix[i])
		g := float64(pix[i+1])
		b := float64(pix[i+2])
		gray := 0.299*r + 0.587*g + 0.114*b
		pix[i] = clampU8(gray + (r-gray)*factor)
		pix[i+1] = clampU8(gray + (g-gray)*factor)
		pix[i+2] = clampU8(gray + (b-gray)*factor)
	}
	return dst
}

func s1316BlurAlphaFast(src *image.Alpha, sigma float64) *image.Alpha {
	if sigma <= 0.4 {
		w, h := src.Bounds().Dx(), src.Bounds().Dy()
		out := image.NewAlpha(image.Rect(0, 0, w, h))
		copy(out.Pix, src.Pix)
		return out
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if sigma >= 8.0 && w > 120 && h > 120 {
		scale := 2
		if sigma >= 20.0 && w > 240 && h > 240 {
			scale = 4
		}
		sw, sh := max(1, w/scale), max(1, h/scale)
		small := image.NewAlpha(image.Rect(0, 0, sw, sh))
		xdraw.BiLinear.Scale(small, small.Bounds(), src, src.Bounds(), xdraw.Src, nil)
		blurred := s1316BlurAlphaFast(small, sigma/float64(scale))
		up := image.NewAlpha(image.Rect(0, 0, w, h))
		xdraw.BiLinear.Scale(up, up.Bounds(), blurred, blurred.Bounds(), xdraw.Src, nil)
		return up
	}
	return gaussianBlurAlpha(src, sigma)
}

func s1316DropShadow(canvas, layer *image.NRGBA, x, y, blur, alpha, dx, dy float64) {
	if layer == nil || alpha <= 0.001 {
		return
	}
	lw, lh := layer.Bounds().Dx(), layer.Bounds().Dy()
	if lw < 1 || lh < 1 {
		return
	}
	pad := int(math.Ceil(math.Max(0, blur)*2.5)) + 2
	pw, ph := lw+pad*2, lh+pad*2
	m := image.NewAlpha(image.Rect(0, 0, pw, ph))
	srcA := extractAlpha(layer)
	pasteAlpha(m, srcA, pad, pad)
	if blur > 0.3 {
		m = s1316BlurAlphaFast(m, blur)
	}
	sh := alphaToNRGBA(m, rgb{0, 0, 0}, alpha)
	compositeOver(canvas, sh, int(math.Round(x-float64(pad)+dx)), int(math.Round(y-float64(pad)+dy)))
}

// s1316Streak applies premultiplied directional motion blur along (dx, dy) without dark edges.
func s1316Streak(src *image.NRGBA, dx, dy float64, taps int) *image.NRGBA {
	if math.Hypot(dx, dy) < 1.5 || taps < 2 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	accR := make([]float32, w*h)
	accG := make([]float32, w*h)
	accB := make([]float32, w*h)
	accA := make([]float32, w*h)

	for tap := 0; tap < taps; tap++ {
		ratio := float64(tap)/float64(taps-1) - 0.5
		sx := int(math.Round(dx * ratio))
		sy := int(math.Round(dy * ratio))
		if absInt(sx) >= w || absInt(sy) >= h {
			continue
		}
		yStart := max(0, sy)
		yEnd := min(h, h+sy)
		xStart := max(0, sx)
		xEnd := min(w, w+sx)
		for y := yStart; y < yEnd; y++ {
			sRow := src.Pix[(y-sy)*src.Stride:]
			rowBase := y * w
			for x := xStart; x < xEnd; x++ {
				si := (x - sx) * 4
				sa := float32(sRow[si+3])
				if sa == 0 {
					continue
				}
				fa := sa / 255.0
				di := rowBase + x
				accR[di] += float32(sRow[si]) * fa
				accG[di] += float32(sRow[si+1]) * fa
				accB[di] += float32(sRow[si+2]) * fa
				accA[di] += sa
			}
		}
	}

	invTaps := float32(1.0 / float64(taps))
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		dRow := dst.Pix[y*dst.Stride:]
		rowBase := y * w
		for x := 0; x < w; x++ {
			di := rowBase + x
			a := accA[di] * invTaps
			if a <= 0.5 {
				continue
			}
			cov := a / 255.0
			invCov := float64(invTaps / cov)
			pi := x * 4
			dRow[pi] = clampU8(float64(accR[di]) * invCov)
			dRow[pi+1] = clampU8(float64(accG[di]) * invCov)
			dRow[pi+2] = clampU8(float64(accB[di]) * invCov)
			dRow[pi+3] = clampU8(float64(a))
		}
	}
	return dst
}

// s1316BlendPixel composites a non-premultiplied RGBA pixel onto dst[di..di+3].
func s1316BlendPixel(dstPix []uint8, di int, sr, sg, sb uint8, sa uint32) {
	if sa == 0 {
		return
	}
	if sa >= 255 {
		dstPix[di] = sr
		dstPix[di+1] = sg
		dstPix[di+2] = sb
		dstPix[di+3] = 255
		return
	}
	da := uint32(dstPix[di+3])
	invSA := 255 - sa
	outA := sa + (da*invSA+127)/255
	if outA == 0 {
		dstPix[di], dstPix[di+1], dstPix[di+2], dstPix[di+3] = 0, 0, 0, 0
		return
	}
	daTerm := (da * invSA) / 255
	dstPix[di] = uint8((uint32(sr)*sa + uint32(dstPix[di])*daTerm) / outA)
	dstPix[di+1] = uint8((uint32(sg)*sa + uint32(dstPix[di+1])*daTerm) / outA)
	dstPix[di+2] = uint8((uint32(sb)*sa + uint32(dstPix[di+2])*daTerm) / outA)
	dstPix[di+3] = uint8(outA)
}

// s1316DrawAALine draws an anti-aliased line segment with crisp capsule SDF edges.
func s1316DrawAALine(dst *image.NRGBA, x0, y0, x1, y1, width float64, col color.NRGBA) {
	if col.A == 0 || width <= 0 {
		return
	}
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	halfW := width * 0.5
	pad := halfW + 1.5
	ix0 := max(0, int(math.Floor(math.Min(x0, x1)-pad)))
	iy0 := max(0, int(math.Floor(math.Min(y0, y1)-pad)))
	ix1 := min(w, int(math.Ceil(math.Max(x0, x1)+pad))+1)
	iy1 := min(h, int(math.Ceil(math.Max(y0, y1)+pad))+1)
	if ix0 >= ix1 || iy0 >= iy1 {
		return
	}
	vx, vy := x1-x0, y1-y0
	lenSq := vx*vx + vy*vy
	baseA := float64(col.A)

	for y := iy0; y < iy1; y++ {
		py := float64(y) + 0.5
		row := dst.Pix[y*dst.Stride:]
		for x := ix0; x < ix1; x++ {
			px := float64(x) + 0.5
			var dist float64
			if lenSq < 1e-9 {
				dist = math.Hypot(px-x0, py-y0)
			} else {
				t := clampF(((px-x0)*vx+(py-y0)*vy)/lenSq, 0, 1)
				dist = math.Hypot(px-(x0+t*vx), py-(y0+t*vy))
			}
			cov := clampF(halfW+0.5-dist, 0, 1)
			if cov <= 0 {
				continue
			}
			sa := uint32(clampU8(cov * baseA))
			s1316BlendPixel(row, x*4, col.R, col.G, col.B, sa)
		}
	}
}

// s1316DrawAALineAlpha draws an anti-aliased line segment into an Alpha buffer using max blending.
func s1316DrawAALineAlpha(dst *image.Alpha, x0, y0, x1, y1, width float64, val uint8) {
	if val == 0 || width <= 0 {
		return
	}
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	halfW := width * 0.5
	pad := halfW + 1.5
	ix0 := max(0, int(math.Floor(math.Min(x0, x1)-pad)))
	iy0 := max(0, int(math.Floor(math.Min(y0, y1)-pad)))
	ix1 := min(w, int(math.Ceil(math.Max(x0, x1)+pad))+1)
	iy1 := min(h, int(math.Ceil(math.Max(y0, y1)+pad))+1)
	if ix0 >= ix1 || iy0 >= iy1 {
		return
	}
	vx, vy := x1-x0, y1-y0
	lenSq := vx*vx + vy*vy
	fv := float64(val)
	for y := iy0; y < iy1; y++ {
		py := float64(y) + 0.5
		row := dst.Pix[y*dst.Stride:]
		for x := ix0; x < ix1; x++ {
			px := float64(x) + 0.5
			var dist float64
			if lenSq < 1e-9 {
				dist = math.Hypot(px-x0, py-y0)
			} else {
				t := clampF(((px-x0)*vx+(py-y0)*vy)/lenSq, 0, 1)
				dist = math.Hypot(px-(x0+t*vx), py-(y0+t*vy))
			}
			cov := clampF(halfW+0.5-dist, 0, 1)
			if cov <= 0 {
				continue
			}
			v := clampU8(cov * fv)
			if v > row[x] {
				row[x] = v
			}
		}
	}
}

func s1316DrawCircleFilled(dst *image.NRGBA, cx, cy, r float64, col color.NRGBA) {
	if col.A == 0 || r <= 0 {
		return
	}
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	ix0 := max(0, int(math.Floor(cx-r-1.5)))
	iy0 := max(0, int(math.Floor(cy-r-1.5)))
	ix1 := min(w, int(math.Ceil(cx+r+1.5))+1)
	iy1 := min(h, int(math.Ceil(cy+r+1.5))+1)
	baseA := float64(col.A)
	for y := iy0; y < iy1; y++ {
		py := float64(y) + 0.5
		row := dst.Pix[y*dst.Stride:]
		for x := ix0; x < ix1; x++ {
			dist := math.Hypot(float64(x)+0.5-cx, py-cy)
			cov := clampF(r+0.5-dist, 0, 1)
			if cov <= 0 {
				continue
			}
			s1316BlendPixel(row, x*4, col.R, col.G, col.B, uint32(clampU8(cov*baseA)))
		}
	}
}

func s1316DrawRoundedRectFilled(dst *image.NRGBA, x0, y0, x1, y1, radius float64, col color.NRGBA) {
	if col.A == 0 || x1 <= x0 || y1 <= y0 {
		return
	}
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	hx, hy := (x1-x0)*0.5, (y1-y0)*0.5
	cx, cy := (x0+x1)*0.5, (y0+y1)*0.5
	r := clampF(radius, 0, math.Min(hx, hy))
	ix0 := max(0, int(math.Floor(x0-1.5)))
	iy0 := max(0, int(math.Floor(y0-1.5)))
	ix1 := min(w, int(math.Ceil(x1+1.5))+1)
	iy1 := min(h, int(math.Ceil(y1+1.5))+1)
	baseA := float64(col.A)
	for y := iy0; y < iy1; y++ {
		py := float64(y) + 0.5
		row := dst.Pix[y*dst.Stride:]
		for x := ix0; x < ix1; x++ {
			d := roundedRectSDF(float64(x)+0.5, py, cx, cy, hx, hy, r)
			cov := clampF(0.5-d, 0, 1)
			if cov <= 0 {
				continue
			}
			s1316BlendPixel(row, x*4, col.R, col.G, col.B, uint32(clampU8(cov*baseA)))
		}
	}
}

func s1316DrawRoundedRectOutline(dst *image.NRGBA, x0, y0, x1, y1, radius, strokeW float64, col color.NRGBA) {
	if col.A == 0 || x1 <= x0 || y1 <= y0 || strokeW <= 0 {
		return
	}
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	hx, hy := (x1-x0)*0.5, (y1-y0)*0.5
	cx, cy := (x0+x1)*0.5, (y0+y1)*0.5
	r := clampF(radius, 0, math.Min(hx, hy))
	ix0 := max(0, int(math.Floor(x0-1.5)))
	iy0 := max(0, int(math.Floor(y0-1.5)))
	ix1 := min(w, int(math.Ceil(x1+1.5))+1)
	iy1 := min(h, int(math.Ceil(y1+1.5))+1)
	baseA := float64(col.A)
	for y := iy0; y < iy1; y++ {
		py := float64(y) + 0.5
		row := dst.Pix[y*dst.Stride:]
		for x := ix0; x < ix1; x++ {
			d := roundedRectSDF(float64(x)+0.5, py, cx, cy, hx, hy, r)
			if d > 1.0 || d < -strokeW-1.0 {
				continue
			}
			outerA := clampF(0.5-d, 0, 1)
			innerA := clampF(0.5-(d+strokeW), 0, 1)
			cov := clampF(outerA-innerA, 0, 1)
			if cov <= 0 {
				continue
			}
			s1316BlendPixel(row, x*4, col.R, col.G, col.B, uint32(clampU8(cov*baseA)))
		}
	}
}

func s1316PunchRoundedRectAlpha(dst *image.NRGBA, x0, y0, x1, y1, radius float64) {
	if x1 <= x0 || y1 <= y0 {
		return
	}
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	hx, hy := (x1-x0)*0.5, (y1-y0)*0.5
	cx, cy := (x0+x1)*0.5, (y0+y1)*0.5
	r := clampF(radius, 0, math.Min(hx, hy))
	ix0 := max(0, int(math.Floor(x0-1.5)))
	iy0 := max(0, int(math.Floor(y0-1.5)))
	ix1 := min(w, int(math.Ceil(x1+1.5))+1)
	iy1 := min(h, int(math.Ceil(y1+1.5))+1)
	for y := iy0; y < iy1; y++ {
		py := float64(y) + 0.5
		row := dst.Pix[y*dst.Stride:]
		for x := ix0; x < ix1; x++ {
			d := roundedRectSDF(float64(x)+0.5, py, cx, cy, hx, hy, r)
			hole := clampF(0.5-d, 0, 1)
			if hole <= 0 {
				continue
			}
			keep := 1.0 - hole
			di := x*4 + 3
			row[di] = clampU8(float64(row[di]) * keep)
		}
	}
}

// s1316DrawText draws crisp 2x supersampled single-line text onto dst with anchor ("lm","rm","ls","rs","lb").
func s1316DrawText(dst *image.NRGBA, fonts fontSet, size float64, x, y float64, anchor, text string, col color.NRGBA) float64 {
	if text == "" || col.A == 0 {
		return 0
	}
	const ss = 2
	primary := fonts.en
	fallback := fonts.zh
	if isCJKText(text) {
		primary, fallback = fonts.zh, fonts.en
	}
	if primary == nil {
		primary = fonts.fallback
	}
	if fallback == nil {
		fallback = fonts.fallback
	}
	gf := newGlyphFace(primary, fallback, math.Max(4.0, size)*float64(ss))
	defer gf.close()

	twSS := gf.trackedWidth(text, 0)
	topSS, botSS := gf.inkVertical(text)
	tw := twSS / float64(ss)

	var penX float64
	switch {
	case len(anchor) > 0 && anchor[0] == 'r':
		penX = x - tw
	case len(anchor) > 0 && anchor[0] == 'm':
		penX = x - tw*0.5
	default:
		penX = x
	}

	var baseline float64
	switch {
	case len(anchor) > 1 && anchor[1] == 'm':
		baseline = y - (topSS+botSS)*0.5/float64(ss)
	case len(anchor) > 1 && anchor[1] == 'b':
		baseline = y - botSS/float64(ss)
	default: // 's' baseline
		baseline = y
	}

	pad := int(math.Ceil(size*0.45)) + 4
	left := max(0, int(math.Floor(penX))-pad)
	top := max(0, int(math.Floor(baseline+topSS/float64(ss)))-pad)
	right := min(dst.Bounds().Dx(), int(math.Ceil(penX+tw))+pad+2)
	bottom := min(dst.Bounds().Dy(), int(math.Ceil(baseline+botSS/float64(ss)))+pad+2)
	if right <= left || bottom <= top {
		return tw
	}
	rw, rh := right-left, bottom-top
	hi := image.NewNRGBA(image.Rect(0, 0, rw*ss, rh*ss))
	gf.drawLine(hi, (penX-float64(left))*float64(ss), (baseline-float64(top))*float64(ss), text, 0, col)
	down := image.NewNRGBA(image.Rect(0, 0, rw, rh))
	xdraw.CatmullRom.Scale(down, down.Bounds(), hi, hi.Bounds(), xdraw.Src, nil)
	compositeOver(dst, down, left, top)
	return tw
}

// ================================================================ OKLCH & Poster Helpers (Style 14)

func s1316ToLinear(v float64) float64 {
	v /= 255.0
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func s1316ToSRGB(v float64) uint8 {
	v = clampF(v, 0, 1)
	if v <= 0.0031308 {
		v *= 12.92
	} else {
		v = 1.055*math.Pow(v, 1.0/2.4) - 0.055
	}
	return clampU8(math.Round(v * 255.0))
}

func s1316RGBToOKLab(c rgb) (L, a, b float64) {
	r, g, bl := s1316ToLinear(float64(c.r)), s1316ToLinear(float64(c.g)), s1316ToLinear(float64(c.b))
	l := 0.4122214708*r + 0.5363325363*g + 0.0514459929*bl
	m := 0.2119034982*r + 0.6806995451*g + 0.1073969566*bl
	s := 0.0883024619*r + 0.2817188376*g + 0.6299787005*bl
	l = math.Copysign(math.Pow(math.Abs(l), 1.0/3.0), l)
	m = math.Copysign(math.Pow(math.Abs(m), 1.0/3.0), m)
	s = math.Copysign(math.Pow(math.Abs(s), 1.0/3.0), s)
	return 0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s
}

func s1316OKLCH(lightness, chroma, hueDeg float64) rgb {
	angle := hueDeg * math.Pi / 180.0
	cosA, sinA := math.Cos(angle), math.Sin(angle)
	var r, g, b float64
	for i := 0; i < 30; i++ {
		aa, bb := chroma*cosA, chroma*sinA
		l := lightness + 0.3963377774*aa + 0.2158037573*bb
		m := lightness - 0.1055613458*aa - 0.0638541728*bb
		s := lightness - 0.0894841775*aa - 1.2914855480*bb
		l, m, s = l*l*l, m*m*m, s*s*s
		r = 4.0767416621*l - 3.3077115913*m + 0.2309699292*s
		g = -1.2684380046*l + 2.6097574011*m - 0.3413193965*s
		b = -0.0041960863*l - 0.7034186147*m + 1.7076147010*s
		if r >= -0.001 && r <= 1.001 && g >= -0.001 && g <= 1.001 && b >= -0.001 && b <= 1.001 {
			break
		}
		chroma *= 0.9
	}
	return rgb{s1316ToSRGB(r), s1316ToSRGB(g), s1316ToSRGB(b)}
}

func s1316SettledHue(hue float64) float64 {
	hue = math.Mod(hue, 360.0)
	if hue < 0 {
		hue += 360.0
	}
	if hue >= 72.0 && hue < 100.0 {
		return 46.0
	}
	if hue >= 100.0 && hue < 142.0 {
		return 152.0
	}
	return hue
}

type s1316Palette struct {
	hue   float64
	vivid float64
}

func (p s1316Palette) tone(lightness, chroma, shift float64) rgb {
	h := math.Mod(p.hue+shift, 360.0)
	if h < 0 {
		h += 360.0
	}
	if lightness < 0.6 {
		h = s1316SettledHue(h)
	}
	return s1316OKLCH(lightness, chroma*p.vivid, h)
}

func s1316HueDist(a, b float64) float64 {
	d := math.Mod(a-b+180.0, 360.0)
	if d < 0 {
		d += 360.0
	}
	return math.Abs(d - 180.0)
}

func s1316ImageSignature(img *image.NRGBA) (hue01, sat float64, ok bool) {
	thumb := scaleNRGBA(img, 72, 72, false)
	const bins = 36
	var hist [bins]float64
	type sample struct {
		bin int
		h   float64
		s   float64
		w   float64
	}
	pix := thumb.Pix
	nPix := len(pix) / 4
	samples := make([]sample, 0, nPix)
	var totalW float64
	for i := 0; i < len(pix); i += 4 {
		h, s, v := rgbToHSV(rgb{pix[i], pix[i+1], pix[i+2]})
		w := math.Pow(s, 1.4) * clampF((v-0.12)/0.45, 0, 1)
		if h < 0.11 && s > 0.12 && s < 0.62 && v > 0.3 {
			w *= 0.3
		}
		totalW += w
		bIdx := int(h*bins) % bins
		if bIdx < 0 {
			bIdx += bins
		}
		hist[bIdx] += w
		samples = append(samples, sample{bin: bIdx, h: h, s: s, w: w})
	}
	if totalW < 0.035*float64(nPix) {
		return 0, 0, false
	}
	peak := 0
	bestSpread := -1.0
	for i := 0; i < bins; i++ {
		sp := hist[i] +
			0.6*(hist[(i+1)%bins]+hist[(i+bins-1)%bins]) +
			0.25*(hist[(i+2)%bins]+hist[(i+bins-2)%bins])
		if sp > bestSpread {
			bestSpread = sp
			peak = i
		}
	}
	var sinSum, cosSum, satSum, wSum float64
	for _, sm := range samples {
		diff := (sm.bin - peak + bins/2) % bins
		if diff < 0 {
			diff += bins
		}
		if absInt(diff-bins/2) <= 1 {
			ang := sm.h * 2.0 * math.Pi
			sinSum += sm.w * math.Sin(ang)
			cosSum += sm.w * math.Cos(ang)
			satSum += sm.w * sm.s
			wSum += sm.w
		}
	}
	meanH := math.Mod(math.Atan2(sinSum, cosSum)/(2.0*math.Pi), 1.0)
	if meanH < 0 {
		meanH += 1.0
	}
	return meanH, satSum / math.Max(1e-6, wSum), true
}

func s1316PaletteFromSig(hue01, sat float64, ok bool) s1316Palette {
	if !ok {
		return s1316Palette{hue: 255.0, vivid: 0.7}
	}
	c := hsvToRGB(hue01, math.Max(0.55, sat), 0.9)
	_, a, b := s1316RGBToOKLab(c)
	h := math.Mod(math.Atan2(b, a)*180.0/math.Pi, 360.0)
	if h < 0 {
		h += 360.0
	}
	vivid := clampF((sat-0.12)/0.5, 0.4, 1.0)
	return s1316Palette{hue: h, vivid: vivid}
}

func s1316BuildPosterPalettes(base *coverBase, n int) []s1316Palette {
	if n < 1 {
		n = 1
	}
	if base.customAccent {
		h, s, _ := rgbToHSV(base.accent)
		p := s1316PaletteFromSig(h, s, true)
		out := make([]s1316Palette, n)
		for i := range out {
			out[i] = p
		}
		return out
	}
	sigsOK := make([]bool, n)
	initial := make([]s1316Palette, n)
	hues := make([]float64, n)
	for i := 0; i < n; i++ {
		src := base.pic(i).pick(2.0/3.0, false).img
		h, s, ok := s1316ImageSignature(src)
		sigsOK[i] = ok
		initial[i] = s1316PaletteFromSig(h, s, ok)
		hues[i] = initial[i].hue
	}
	choices := []float64{255.0, 15.0, 165.0, 300.0, 55.0}
	for i := 0; i < n; i++ {
		if sigsOK[i] {
			continue
		}
		bestH := choices[0]
		bestDist := -1.0
		for _, ch := range choices {
			d := 180.0
			if n > 1 {
				d = math.Min(s1316HueDist(ch, hues[(i-1+n)%n]), s1316HueDist(ch, hues[(i+1)%n]))
			}
			if d > bestDist {
				bestDist = d
				bestH = ch
			}
		}
		hues[i] = bestH
	}
	for i := 1; i < n; i++ {
		prev := hues[i-1]
		if s1316HueDist(hues[i], prev) < 55.0 {
			diff := math.Mod(hues[i]-prev+180.0, 360.0)
			if diff < 0 {
				diff += 360.0
			}
			dir := 1.0
			if diff-180.0 < 0 {
				dir = -1.0
			}
			hues[i] = math.Mod(prev+dir*55.0+360.0, 360.0)
		}
	}
	if n >= 3 && s1316HueDist(hues[n-1], hues[0]) < 55.0 {
		cands := []float64{
			math.Mod(hues[n-2]-55.0+360.0, 360.0),
			math.Mod(hues[n-2]+55.0+360.0, 360.0),
			math.Mod(hues[0]-55.0+360.0, 360.0),
			math.Mod(hues[0]+55.0+360.0, 360.0),
		}
		bestH := hues[n-1]
		bestD := 1e9
		for _, c := range cands {
			if s1316HueDist(c, hues[n-2]) >= 54.99 && s1316HueDist(c, hues[0]) >= 54.99 {
				if d := s1316HueDist(c, hues[n-1]); d < bestD {
					bestD = d
					bestH = c
				}
			}
		}
		hues[n-1] = bestH
	}
	out := make([]s1316Palette, n)
	for i := 0; i < n; i++ {
		v := initial[i].vivid
		if !sigsOK[i] {
			v = math.Max(0.6, v)
		}
		out[i] = s1316Palette{hue: hues[i], vivid: v}
	}
	return out
}

func s1316GrayscaleAutocontrast(src *image.NRGBA) *image.Alpha {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	gray := image.NewAlpha(image.Rect(0, 0, w, h))
	var hist [256]int
	for y := 0; y < h; y++ {
		sRow := src.Pix[y*src.Stride:]
		gRow := gray.Pix[y*gray.Stride:]
		for x := 0; x < w; x++ {
			di := x * 4
			v := clampU8(0.299*float64(sRow[di]) + 0.587*float64(sRow[di+1]) + 0.114*float64(sRow[di+2]))
			gRow[x] = v
			hist[v]++
		}
	}
	total := w * h
	cut := total / 100
	lo, hi := 0, 255
	acc := 0
	for i := 0; i < 256; i++ {
		acc += hist[i]
		if acc > cut {
			lo = i
			break
		}
	}
	acc = 0
	for i := 255; i >= 0; i-- {
		acc += hist[i]
		if acc > cut {
			hi = i
			break
		}
	}
	if hi <= lo {
		return gray
	}
	var lut [256]uint8
	scale := 255.0 / float64(hi-lo)
	for i := 0; i < 256; i++ {
		lut[i] = clampU8(float64(i-lo) * scale)
	}
	for i, v := range gray.Pix {
		gray.Pix[i] = lut[v]
	}
	return gray
}

func s1316GradientFill(mask *image.Alpha, left, right rgb) *image.NRGBA {
	w, h := mask.Bounds().Dx(), mask.Bounds().Dy()
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	invW := 1.0 / float64(max(1, w-1))
	cols := make([]rgb, w)
	for x := 0; x < w; x++ {
		cols[x] = mixRGB(left, right, float64(x)*invW)
	}
	for y := 0; y < h; y++ {
		mRow := mask.Pix[y*mask.Stride:]
		oRow := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			a := mRow[x]
			if a == 0 {
				continue
			}
			c := cols[x]
			di := x * 4
			oRow[di] = c.r
			oRow[di+1] = c.g
			oRow[di+2] = c.b
			oRow[di+3] = a
		}
	}
	return out
}

func s1316BoundedLayout(c *coverBase, maxW, maxH float64, part string) *titleLayout {
	tl := newTitleLayout(c.title, c.subtitle, c.fonts, c.spec, c.s, maxW, part, 1.0)
	factor := 1.0
	for tl.height > maxH && factor > 0.05 {
		tl.close()
		factor *= 0.9
		tl = newTitleLayout(c.title, c.subtitle, c.fonts, c.spec, c.s, maxW, part, factor)
	}
	return tl
}

func s1316PosterImage(pic *pictureItem, w, h int, paper rgb) *image.NRGBA {
	src := pic.pick(2.0/3.0, false)
	if src.aspect >= 0.9 {
		im, _, _ := pic.framed(w, h, 0.5, false)
		return im
	}
	ratio := math.Min(float64(w)/float64(max(1, src.w)), float64(h)/float64(max(1, src.h)))
	sw := max(1, min(w, int(math.Round(float64(src.w)*ratio))))
	sh := max(1, min(h, int(math.Round(float64(src.h)*ratio))))
	shown := scaleNRGBA(src.img, sw, sh, true)
	canvas := newNRGBA(w, h, paper.rgba(255))
	compositeOver(canvas, shown, (w-sw)/2, (h-sh)/2)
	return canvas
}

func s1316DirectionalBevelBorder(w, h, radius int, borderW, topAlpha, botAlpha float64) *image.NRGBA {
	ring := borderLayer(w, h, radius, color.NRGBA{255, 255, 255, 255}, borderW)
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	invW := 1.0 / float64(max(1, w-1))
	invH := 1.0 / float64(max(1, h-1))
	for y := 0; y < h; y++ {
		yn := float64(y) * invH
		rRow := ring.Pix[y*ring.Stride:]
		oRow := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			ra := rRow[x*4+3]
			if ra == 0 {
				continue
			}
			diag := clampF(1.0-(float64(x)*invW*0.52+yn*0.48), 0, 1)
			light := (botAlpha + (topAlpha-botAlpha)*math.Pow(diag, 1.35)) / 255.0
			di := x * 4
			oRow[di] = 252
			oRow[di+1] = 250
			oRow[di+2] = 247
			oRow[di+3] = clampU8(float64(ra) * light)
		}
	}
	return out
}

func s1316WallTooth(w, h int, seed int64, coarse, fine float64) []float32 {
	qw, qh := max(8, w/4), max(8, h/4)
	rng := rand.New(rand.NewSource(seed))
	bw, bh := max(2, qw/10), max(2, qh/10)
	small := make([]float64, bw*bh)
	mn, mx := 1e9, -1e9
	for i := range small {
		v := rng.NormFloat64()
		small[i] = v
		if v < mn {
			mn = v
		}
		if v > mx {
			mx = v
		}
	}
	span := math.Max(1e-6, mx-mn)
	broadSmall := image.NewAlpha(image.Rect(0, 0, bw, bh))
	for i, v := range small {
		broadSmall.Pix[i] = clampU8((v - mn) / span * 255.0)
	}
	broadMid := image.NewAlpha(image.Rect(0, 0, qw, qh))
	xdraw.CatmullRom.Scale(broadMid, broadMid.Bounds(), broadSmall, broadSmall.Bounds(), xdraw.Src, nil)

	midAlpha := image.NewAlpha(image.Rect(0, 0, qw, qh))
	for i := 0; i < qw*qh; i++ {
		f := rng.NormFloat64()*fine + (float64(broadMid.Pix[i])/255.0-0.5)*coarse
		f = clampF(f, -1.0, 1.0)
		midAlpha.Pix[i] = clampU8((f + 1.0) * 127.5)
	}
	fullAlpha := image.NewAlpha(image.Rect(0, 0, w, h))
	xdraw.BiLinear.Scale(fullAlpha, fullAlpha.Bounds(), midAlpha, midAlpha.Bounds(), xdraw.Src, nil)

	out := make([]float32, w*h)
	for i, v := range fullAlpha.Pix {
		out[i] = float32(float64(v)/127.5 - 1.0)
	}
	return out
}

// ================================================================ Style 13: 焦距 (Viewfinder / Aperture)

type vfMetaSpec struct {
	focal string
	ap    string
	spd   string
}

var vfMetaSpecs = []vfMetaSpec{
	{"24mm", "f/1.4", "1/500"},
	{"35mm", "f/1.4", "1/250"},
	{"50mm", "f/1.2", "1/1000"},
	{"85mm", "f/1.4", "1/500"},
	{"105mm", "f/2.0", "1/250"},
	{"135mm", "f/1.8", "1/640"},
}

type viewfinderCover struct {
	coverBase
	count        int
	frames       []*image.NRGBA
	softBlur     []*image.NRGBA
	scrim        *image.NRGBA
	hud          *image.NRGBA
	counters     []*image.NRGBA
	afLit        *image.NRGBA
	curtainMetal []float32 // W*H*3 RGB metallic texture
	cxF, cyF     float64
	padX, padY   float64
	arm          float64

	mu           sync.Mutex
	restCache    map[int]*image.NRGBA
	curtainCache map[int]*image.NRGBA
}

func newViewfinderCover(base coverBase) *viewfinderCover {
	vf := &viewfinderCover{
		coverBase:    base,
		count:        max(1, len(base.pics)),
		cxF:          0.50,
		cyF:          0.485,
		restCache:    make(map[int]*image.NRGBA),
		curtainCache: make(map[int]*image.NRGBA),
	}
	W, H, s := vf.W, vf.H, vf.s
	vf.padX = float64(W) * 0.044
	vf.padY = float64(H) * 0.070
	vf.arm = float64(H) * 0.056

	limit := vf.count
	if !vf.animated {
		limit = 1
	}
	vf.frames = make([]*image.NRGBA, vf.count)
	vf.softBlur = make([]*image.NRGBA, vf.count)
	for i := 0; i < limit; i++ {
		raw, _, _ := vf.pic(i).framed(W, H, 0.5, true)
		vf.frames[i] = adjustContrast(raw, 1.07)
		if vf.animated {
			vf.softBlur[i] = gaussianBlurNRGBA(vf.frames[i], math.Max(1.2, 5.2*s))
		}
	}

	// Optical EVF vignette + bottom-left title scrim + subtle top/bottom telemetry bands.
	vf.scrim = image.NewNRGBA(image.Rect(0, 0, W, H))
	str := vf.scrimStrength()
	invW := 1.0 / float64(max(1, W-1))
	invH := 1.0 / float64(max(1, H-1))
	for y := 0; y < H; y++ {
		yn := float64(y) * invH
		topBand := smoothstep((0.15-yn)/0.15) * 0.36
		botBand := smoothstep((yn-0.85)/0.15) * 0.34
		blY := smoothstep((yn-0.36)/0.64) * 0.84
		dy := (yn - 0.48) / 0.62
		row := vf.scrim.Pix[y*vf.scrim.Stride:]
		for x := 0; x < W; x++ {
			xn := float64(x) * invW
			dx := (xn - 0.50) / 0.62
			radial := math.Hypot(dx, dy)
			vig := smoothstep((radial-0.54)/0.62) * 0.54
			botLeft := smoothstep((0.55-xn)/0.55) * blY
			a := (1.0 - (1.0-vig)*(1.0-botLeft)*(1.0-topBand)*(1.0-botBand)) * str
			au := clampU8(a * 255.0)
			if au == 0 {
				continue
			}
			di := x * 4
			row[di], row[di+1], row[di+2], row[di+3] = 5, 6, 9, au
		}
	}

	// Anodized brushed dark titanium shutter curtain texture (animated only).
	if vf.animated {
		vf.curtainMetal = make([]float32, W*H*3)
		rng := rand.New(rand.NewSource(1319))
		horSheen := make([]float64, W)
		for x := 0; x < W; x++ {
			xn := float64(x) * invW
			d := (xn - 0.42) / 0.42
			horSheen[x] = 15.0 + 14.0*math.Exp(-d*d)
		}
		for y := 0; y < H; y++ {
			yn := float64(y) * invH
			vertGrad := 1.0 - 0.16*math.Abs(yn-0.5)
			rowNoise := rng.NormFloat64() * 1.25
			base := y * W * 3
			for x := 0; x < W; x++ {
				fine := rng.NormFloat64() * 0.42 * 0.55
				m := horSheen[x]*vertGrad + rowNoise + fine
				idx := base + x*3
				vf.curtainMetal[idx] = float32(m * 0.94)
				vf.curtainMetal[idx+1] = float32(m * 0.99)
				vf.curtainMetal[idx+2] = float32(m * 1.10)
			}
		}
	}

	// Base HUD: outer viewfinder corner brackets + top EV scale + right focal scale + title block.
	vf.hud = vf.renderCornersLayer(color.NRGBA{248, 250, 255, 212}, true, 1.0)

	// Top precision EV exposure scale.
	evY := vf.padY + 22.0*s
	evCX := float64(W) * 0.5
	evSpan := float64(W) * 0.13
	shOff := math.Max(0.8, 1.3*s)
	for k := -6; k <= 6; k++ {
		tx := evCX + (float64(k)/6.0)*(evSpan*0.5)
		major := k%3 == 0
		th := 6.0 * s
		var a uint8 = 118
		if major {
			th = 10.5 * s
			a = 198
		}
		wEV := math.Max(1.0, 1.1*s)
		if k == 0 {
			wEV = math.Max(1.4, 1.6*s)
		}
		s1316DrawAALine(vf.hud, tx+shOff, evY-th*0.6+shOff, tx+shOff, evY+th*0.6+shOff, wEV, color.NRGBA{0, 0, 0, 120})
		if k == 0 {
			s1316DrawAALine(vf.hud, tx, evY-th*0.72, tx, evY+th*0.72, wEV, vf.accent.rgba(248))
		} else {
			s1316DrawAALine(vf.hud, tx, evY-th*0.52, tx, evY+th*0.52, wEV, color.NRGBA{246, 249, 255, a})
		}
	}

	// Right minimal optical focal distance scale.
	scaleX := float64(W) - vf.padX - 20.0*s
	scaleTop := float64(H) * 0.30
	scaleBot := float64(H) * 0.70
	const ticks = 9
	shO := math.Max(0.8, 1.2*s)
	lwScale := math.Max(1.0, 1.9*s)
	for k := 0; k < ticks; k++ {
		ty := s1316Lerp(scaleTop, scaleBot, float64(k)/float64(ticks-1))
		major := k%2 == 0
		tw := 8.5 * s
		var a uint8 = 82
		if major {
			tw = 16.5 * s
			a = 148
		}
		s1316DrawAALine(vf.hud, scaleX-tw+shO, ty+shO, scaleX+shO, ty+shO, lwScale, color.NRGBA{0, 0, 0, 96})
		s1316DrawAALine(vf.hud, scaleX-tw, ty, scaleX, ty, lwScale, color.NRGBA{248, 250, 255, a})
	}

	// Bottom-left title lockup inside viewfinder.
	subCol := silverInk
	block, margin, inkH := vf.buildTitleBlock(titleBlockOpts{
		maxWidth: float64(W) * 0.54,
		subStyle: "text",
		button:   false,
		mainFill: ghostWhite,
		subFill:  &subCol,
		shadow:   vf.textShadow(170),
		align:    "left",
	})
	compositeOver(vf.hud, block,
		int(math.Round(vf.padX+34.0*s))-margin,
		int(math.Round(float64(H)-vf.padY-34.0*s-inkH))-margin+int(math.Round(vf.spec.offsetY*s)))

	// Per-slide telemetry counters & AF-S indicator.
	numSize := math.Max(10.0, 36.0*s)
	totSize := math.Max(9.0, 27.0*s)
	metaSize := math.Max(9.0, 27.0*s)
	tagSize := math.Max(8.0, 24.0*s)

	cx0 := vf.padX + 28.0*s
	cy0 := vf.padY + 22.0*s
	dotR := math.Max(2.5, math.Round(5.5*s))
	rxMeta := float64(W) - vf.padX - 24.0*s
	ryBot := float64(H) - vf.padY - 22.0*s

	vf.counters = make([]*image.NRGBA, vf.count)
	for idx := 0; idx < limit; idx++ {
		cl := image.NewNRGBA(image.Rect(0, 0, W, H))
		s1316DrawCircleFilled(cl, cx0, cy0, dotR*1.9, vf.accent.rgba(56))
		s1316DrawCircleFilled(cl, cx0, cy0, dotR, vf.accent.rgba(250))

		txtX := cx0 + dotR + 14.0*s
		curStr := fmt.Sprintf("%02d", idx+1)
		s1316DrawText(cl, vf.fonts, numSize, txtX+1, cy0+2, "lm", curStr, color.NRGBA{0, 0, 0, 150})
		nw := s1316DrawText(cl, vf.fonts, numSize, txtX, cy0+1, "lm", curStr, ghostWhite.rgba(248))
		totStr := fmt.Sprintf(" / %02d", vf.count)
		s1316DrawText(cl, vf.fonts, totSize, txtX+nw+2.0*s, cy0+2, "lm", totStr, silverInk.rgba(195))

		sp := vfMetaSpecs[idx%len(vfMetaSpecs)]
		metaTxt := fmt.Sprintf("%s  %s  %s", sp.focal, sp.ap, sp.spd)
		s1316DrawText(cl, vf.fonts, metaSize, rxMeta+1, cy0+2, "rm", metaTxt, color.NRGBA{0, 0, 0, 150})
		s1316DrawText(cl, vf.fonts, metaSize, rxMeta, cy0+1, "rm", metaTxt, color.NRGBA{238, 242, 248, 212})

		s1316DrawText(cl, vf.fonts, tagSize, rxMeta+1, ryBot+1, "rm", "AF-S", color.NRGBA{0, 0, 0, 140})
		s1316DrawText(cl, vf.fonts, tagSize, rxMeta, ryBot, "rm", "AF-S", color.NRGBA{215, 222, 232, 138})
		vf.counters[idx] = cl
	}

	if vf.animated {
		vf.afLit = image.NewNRGBA(image.Rect(0, 0, W, H))
		s1316DrawText(vf.afLit, vf.fonts, tagSize, rxMeta, ryBot, "rm", "AF-S", vf.accent.rgba(255))
	}

	return vf
}

func (vf *viewfinderCover) renderCornersLayer(col color.NRGBA, shadow bool, lwMult float64) *image.NRGBA {
	W, H, s := vf.W, vf.H, vf.s
	layer := image.NewNRGBA(image.Rect(0, 0, W, H))
	px, py, arm := vf.padX, vf.padY, vf.arm
	lw := math.Max(1.2, 2.5*s*lwMult)
	type pass struct {
		c   color.NRGBA
		off float64
	}
	passes := []pass{{col, 0}}
	if shadow {
		passes = []pass{{color.NRGBA{0, 0, 0, 118}, math.Max(1.0, 1.5*s)}, {col, 0}}
	}
	corners := [4][4]float64{
		{px, py, 1, 1},
		{float64(W) - px, py, -1, 1},
		{px, float64(H) - py, 1, -1},
		{float64(W) - px, float64(H) - py, -1, -1},
	}
	for _, p := range passes {
		for _, cr := range corners {
			sx, sy, dx, dy := cr[0]+p.off, cr[1]+p.off, cr[2], cr[3]
			s1316DrawAALine(layer, sx, sy, sx+dx*arm, sy, lw, p.c)
			s1316DrawAALine(layer, sx, sy, sx, sy+dy*arm, lw, p.c)
		}
	}
	return layer
}

func (vf *viewfinderCover) drawReticle(canvas *image.NRGBA, boxScale, lockGlow, flashWhite float64) {
	W, H, s := vf.W, vf.H, vf.s
	cx, cy := float64(W)*vf.cxF, float64(H)*vf.cyF
	bw := float64(H) * 0.168 * boxScale
	bh := float64(H) * 0.120 * boxScale
	arm := float64(H) * 0.036 * (0.86 + 0.14*boxScale)
	cross := float64(H) * 0.0155
	gap := math.Max(2.0, 5.2*s)

	var col color.NRGBA
	var glowCol *color.NRGBA
	if flashWhite > 0.05 {
		col = color.NRGBA{255, 255, 255, clampU8(205 + 50*flashWhite)}
		gc := color.NRGBA{255, 255, 255, clampU8(100 * flashWhite)}
		glowCol = &gc
	} else if lockGlow > 0.02 {
		col = color.NRGBA{
			R: clampU8(s1316Lerp(248, float64(vf.accent.r), lockGlow)),
			G: clampU8(s1316Lerp(248, float64(vf.accent.g), lockGlow)),
			B: clampU8(s1316Lerp(255, float64(vf.accent.b), lockGlow)),
			A: clampU8(165 + 90*lockGlow),
		}
		gc := vf.accent.rgba(clampU8(92 * lockGlow))
		glowCol = &gc
	} else {
		col = color.NRGBA{250, 252, 255, 196}
	}

	x0, x1 := cx-bw, cx+bw
	y0, y1 := cy-bh, cy+bh
	lw := math.Max(1.2, (2.05+0.95*math.Max(lockGlow, flashWhite))*s)
	cw := math.Max(1.0, 1.65*s)

	// Tight local bounding box around reticle so blur is super fast even at 1080p.
	pad := int(math.Ceil(math.Max(10.0, 16.0*s)))
	rx0 := max(0, int(math.Floor(x0))-pad)
	ry0 := max(0, int(math.Floor(y0))-pad)
	rx1 := min(W, int(math.Ceil(x1))+pad)
	ry1 := min(H, int(math.Ceil(y1))+pad)
	rw, rh := max(1, rx1-rx0), max(1, ry1-ry0)
	ox, oy := float64(rx0), float64(ry0)

	lx0, lx1 := x0-ox, x1-ox
	ly0, ly1 := y0-oy, y1-oy
	lcx, lcy := cx-ox, cy-oy

	corners := [4][4]float64{
		{lx0, ly0, 1, 1},
		{lx1, ly0, -1, 1},
		{lx0, ly1, 1, -1},
		{lx1, ly1, -1, -1},
	}
	crossSegs := [4][4]float64{
		{lcx - cross - gap, lcy, lcx - gap, lcy},
		{lcx + gap, lcy, lcx + cross + gap, lcy},
		{lcx, lcy - cross - gap, lcx, lcy - gap},
		{lcx, lcy + gap, lcx, lcy + cross + gap},
	}

	halo := image.NewNRGBA(image.Rect(0, 0, rw, rh))
	hCol := color.NRGBA{0, 0, 0, 108}
	hLW := lw + math.Max(1.2, 2.8*s)
	hCW := cw + math.Max(1.0, 2.4*s)
	for _, cr := range corners {
		s1316DrawAALine(halo, cr[0], cr[1], cr[0]+cr[2]*arm, cr[1], hLW, hCol)
		s1316DrawAALine(halo, cr[0], cr[1], cr[0], cr[1]+cr[3]*arm, hLW, hCol)
	}
	for _, sg := range crossSegs {
		s1316DrawAALine(halo, sg[0], sg[1], sg[2], sg[3], hCW, hCol)
	}
	halo = gaussianBlurNRGBA(halo, math.Max(1.2, 2.8*s))

	if glowCol != nil {
		gl := image.NewNRGBA(image.Rect(0, 0, rw, rh))
		glw := math.Max(2.5, 6.0*s)
		for _, cr := range corners {
			s1316DrawAALine(gl, cr[0], cr[1], cr[0]+cr[2]*arm, cr[1], glw, *glowCol)
			s1316DrawAALine(gl, cr[0], cr[1], cr[0], cr[1]+cr[3]*arm, glw, *glowCol)
		}
		gl = gaussianBlurNRGBA(gl, math.Max(1.2, 2.4*s))
		compositeOver(halo, gl, 0, 0)
	}

	for _, cr := range corners {
		s1316DrawAALine(halo, cr[0], cr[1], cr[0]+cr[2]*arm, cr[1], lw, col)
		s1316DrawAALine(halo, cr[0], cr[1], cr[0], cr[1]+cr[3]*arm, lw, col)
	}
	for _, sg := range crossSegs {
		s1316DrawAALine(halo, sg[0], sg[1], sg[2], sg[3], cw, col)
	}
	if lockGlow > 0.35 {
		dr := math.Max(1.5, 2.6*s)
		s1316DrawCircleFilled(halo, lcx, lcy, dr, vf.accent.rgba(clampU8(245*lockGlow)))
	}

	compositeOver(canvas, halo, rx0, ry0)
}

func (vf *viewfinderCover) curtainOverlay(closeAmount, speedBlur float64) *image.NRGBA {
	key := int(math.Round(closeAmount*1000))*1000 + int(math.Round(speedBlur*100))
	vf.mu.Lock()
	if cached, ok := vf.curtainCache[key]; ok {
		vf.mu.Unlock()
		return cached
	}
	vf.mu.Unlock()

	W, H, s := vf.W, vf.H, vf.s
	cyPx := float64(H) * vf.cyF
	topEdge := s1316Lerp(-6.0*s, cyPx, closeAmount)
	botEdge := s1316Lerp(float64(H)+6.0*s, cyPx, closeAmount)
	feather := math.Max(1.1, (1.8+6.4*speedBlur)*s)
	panelStep := float64(H) * 0.165
	seamW := math.Max(1.8, 4.2*s)
	glintW := math.Max(0.8, 1.5*s)
	lipW := math.Max(1.1, 2.3*s)
	shW := math.Max(4.0, 14.0*s)
	gapW := math.Max(1.0, 2.0*s)
	hitW := math.Max(1.0, 1.8*s)

	invW := 1.0 / float64(max(1, W-1))
	midFocus := make([]float64, W)
	for x := 0; x < W; x++ {
		d := (float64(x)*invW - 0.50) / 0.44
		midFocus[x] = 0.48 + 0.52*math.Exp(-d*d)
	}

	img := image.NewNRGBA(image.Rect(0, 0, W, H))
	locked := closeAmount >= 0.995
	for y := 0; y < H; y++ {
		yf := float64(y)
		topCov := smoothstep((topEdge - yf) / feather)
		botCov := smoothstep((yf - botEdge) / feather)
		curtainA := 1.0
		if !locked {
			curtainA = clampF(math.Max(topCov, botCov), 0, 1)
		}
		dTop := math.Max(0, topEdge-yf)
		dBot := math.Max(0, yf-botEdge)
		relD := dBot
		if (locked && yf <= cyPx) || (!locked && topCov >= botCov) {
			relD = dTop
		}
		modP := math.Mod(relD, panelStep)
		validRib := smoothstep((relD - 5.0*s) / math.Max(1e-3, 5.0*s))
		seamShadow := math.Exp(-math.Pow(modP/seamW, 1.4)) * 0.42 * validRib
		dGlint := (modP - 1.3*s) / glintW
		seamGlint := math.Exp(-dGlint*dGlint) * 16.0 * validRib

		var lip, totalA, alphaRatio, centerGap, lipHit float64
		if !locked {
			d1 := (yf - (topEdge - 1.3*s)) / lipW
			d2 := (yf - (botEdge + 1.3*s)) / lipW
			lip = math.Max(math.Exp(-d1*d1), math.Exp(-d2*d2)) * 0.85
			var shTop, shBot float64
			if yf > topEdge {
				shTop = math.Exp(-math.Pow((yf-topEdge)/shW, 1.2))
			}
			if yf < botEdge {
				shBot = math.Exp(-math.Pow((botEdge-yf)/shW, 1.2))
			}
			dropA := math.Max(shTop, shBot) * 0.60 * (1.0 - curtainA)
			totalA = clampF(curtainA+dropA, 0, 1)
			if totalA <= 0.002 {
				continue
			}
			alphaRatio = curtainA / math.Max(totalA, 1e-4)
		} else {
			dg := (yf - cyPx) / gapW
			centerGap = math.Exp(-dg*dg) * 0.88
			dh1 := (yf - (cyPx - 3.2*s)) / hitW
			dh2 := (yf - (cyPx + 3.2*s)) / hitW
			lipHit = math.Max(math.Exp(-dh1*dh1), math.Exp(-dh2*dh2)) * 0.62
			totalA = 1.0
		}

		outA := clampU8(totalA * 255.0)
		dRow := img.Pix[y*img.Stride:]
		mBase := y * W * 3
		for x := 0; x < W; x++ {
			mi := mBase + x*3
			r := float64(vf.curtainMetal[mi])*(1.0-seamShadow) + seamGlint
			g := float64(vf.curtainMetal[mi+1])*(1.0-seamShadow) + seamGlint
			b := float64(vf.curtainMetal[mi+2])*(1.0-seamShadow) + seamGlint
			mf := midFocus[x]
			if !locked {
				add := lip * mf
				r = (r + 186.0*add) * alphaRatio
				g = (g + 212.0*add) * alphaRatio
				b = (b + 224.0*add) * alphaRatio
			} else {
				add := lipHit * mf
				r = r*(1.0-centerGap) + 186.0*add
				g = g*(1.0-centerGap) + 212.0*add
				b = b*(1.0-centerGap) + 224.0*add
			}
			di := x * 4
			dRow[di] = clampU8(r)
			dRow[di+1] = clampU8(g)
			dRow[di+2] = clampU8(b)
			dRow[di+3] = outA
		}
	}

	vf.mu.Lock()
	if len(vf.curtainCache) < 64 {
		vf.curtainCache[key] = img
	}
	vf.mu.Unlock()
	return img
}

func (vf *viewfinderCover) applyExposureFlash(img *image.NRGBA, strength float64) *image.NRGBA {
	if strength <= 0.01 {
		return img
	}
	dst := cloneNRGBA(img)
	pix := dst.Pix
	lift := 1.0 + strength*1.28
	addW := strength * 0.50
	for i := 0; i < len(pix); i += 4 {
		lr := float64(pix[i]) * lift
		lg := float64(pix[i+1]) * lift
		lb := float64(pix[i+2]) * lift
		pix[i] = clampU8(lr + (255.0-math.Min(lr, 255.0))*addW)
		pix[i+1] = clampU8(lg + (253.0-math.Min(lg, 255.0))*addW)
		pix[i+2] = clampU8(lb + (248.0-math.Min(lb, 255.0))*addW)
	}
	return dst
}

func (vf *viewfinderCover) shiftImage(img *image.NRGBA, dyPx float64) *image.NRGBA {
	if math.Abs(dyPx) < 0.4 {
		return img
	}
	W, H := img.Bounds().Dx(), img.Bounds().Dy()
	pad := math.Max(1.0, math.Round(math.Abs(dyPx)))
	zoom := 1.0 + (pad*2.2)/float64(max(1, H))
	cropW := float64(W) / zoom
	cropH := float64(H) / zoom
	left := (float64(W) - cropW) / 2.0
	top := clampF((float64(H)-cropH)/2.0-dyPx, 0, float64(H)-cropH)
	sr := image.Rect(int(math.Round(left)), int(math.Round(top)), int(math.Round(left+cropW)), int(math.Round(top+cropH)))
	return cropAndScaleNRGBA(img, sr, W, H, false)
}

func (vf *viewfinderCover) frame(phase float64) *image.NRGBA {
	beatPos := s1316WrapPhase(phase) * float64(vf.count)
	current := int(math.Floor(beatPos)) % vf.count
	following := (current + 1) % vf.count
	u := beatPos - math.Floor(beatPos)

	const (
		beatF   = 45.0
		afF     = 4.0
		cf      = 2.0
		lf      = 1.0
		of      = 2.0
		settleF = 5.0
		holdF   = beatF - (afF + cf + lf + of + settleF)
	)
	f := u * beatF

	if !vf.animated {
		current = 0
	}

	if f < holdF || vf.count <= 1 || !vf.animated {
		vf.mu.Lock()
		cached, ok := vf.restCache[current]
		vf.mu.Unlock()
		if !ok {
			canvas := cloneNRGBA(vf.frames[current])
			compositeOver(canvas, vf.scrim, 0, 0)
			compositeOver(canvas, vf.hud, 0, 0)
			compositeOver(canvas, vf.counters[current], 0, 0)
			vf.drawReticle(canvas, 1.0, 0.0, 0.0)
			vf.mu.Lock()
			vf.restCache[current] = canvas
			vf.mu.Unlock()
			cached = canvas
		}
		return cloneNRGBA(cached)
	}

	s := vf.s
	tF := f - holdF
	var closeAmt, speedBlur, flash, shakeY, lockGlow, flashWhiteHUD float64
	boxScale := 1.0
	counter := vf.counters[current]
	blackout := false
	var img *image.NRGBA

	switch {
	case tF < afF:
		p := tF / afF
		if p < 0.45 {
			q := p / 0.45
			blended := blendNRGBA(vf.frames[current], vf.softBlur[current], 0.50*math.Sin(q*math.Pi))
			img = slidNRGBA(blended, 1.0+0.020*easeOutCubic(q), 0, 0)
			boxScale = s1316Lerp(1.07, 0.82, easeOutCubic(q))
			lockGlow = 0.40 * q
		} else {
			q := (p - 0.45) / 0.55
			img = slidNRGBA(vf.frames[current], 1.020, 0, 0)
			boxScale = 0.82 - 0.022*math.Sin(q*math.Pi)
			lockGlow = 1.0
		}
	case tF < afF+cf:
		p := (tF - afF + 0.5) / cf
		pC := clampF(p, 0.15, 0.94)
		img = slidNRGBA(vf.frames[current], s1316Lerp(1.020, 1.028, pC), 0, 0)
		closeAmt = math.Pow(pC, 1.15)
		speedBlur = 0.72 + 0.28*pC
		flash = 0.54 * math.Max(0.0, 1.0-pC*1.4)
		shakeY = 6.0 * s * math.Sin(pC*math.Pi)
		boxScale = 0.80
		flashWhiteHUD = math.Max(0.0, 1.0-pC*1.3)
	case tF < afF+cf+lf:
		img = vf.frames[following]
		closeAmt = 1.0
		speedBlur = 0.0
		blackout = true
		counter = vf.counters[following]
	case tF < afF+cf+lf+of:
		p := (tF - afF - cf - lf + 0.5) / of
		pO := clampF(p, 0.08, 0.92)
		e := 1.0 - math.Pow(1.0-pO, 1.25)
		blended := blendNRGBA(vf.softBlur[following], vf.frames[following], clampF(0.50+0.50*e, 0, 1))
		img = slidNRGBA(blended, s1316Lerp(1.034, 1.008, e), 0, 0)
		closeAmt = 1.0 - e
		speedBlur = (1.0 - pO) * 0.92
		flash = 0.68 * math.Pow(1.0-pO, 1.2)
		shakeY = -4.8 * s * math.Sin(pO*math.Pi)
		counter = vf.counters[following]
		boxScale = s1316Lerp(0.84, 1.02, e)
		flashWhiteHUD = math.Max(0.0, 0.88*(1.0-pO*1.3))
	default:
		p := clampF((tF-afF-cf-lf-of)/settleF, 0, 1)
		ep := easeOutCubic(p)
		zoom := math.Max(1.0, s1316Lerp(1.008, 1.0, ep)-math.Sin(p*math.Pi)*(1.0-p)*0.006)
		img = slidNRGBA(vf.frames[following], zoom, 0, 0)
		flash = 0.14 * math.Pow(1.0-ep, 2.0)
		counter = vf.counters[following]
		boxScale = s1316Lerp(1.02, 1.0, ep)
		if p >= 0.15 && p <= 0.70 {
			lockGlow = math.Sin(((p-0.15)/0.55)*math.Pi) * 0.50
		}
	}

	if !blackout {
		img = vf.shiftImage(img, shakeY)
		img = vf.applyExposureFlash(img, flash)
	}

	canvas := cloneNRGBA(img)
	if !blackout {
		compositeOver(canvas, vf.scrim, 0, 0)
	}
	if closeAmt > 0.005 {
		compositeOver(canvas, vf.curtainOverlay(closeAmt, speedBlur), 0, 0)
	}

	compositeOver(canvas, vf.hud, 0, 0)
	if blackout {
		compositeOverAlpha(canvas, counter, 0, 0, 0.52)
	} else {
		compositeOver(canvas, counter, 0, 0)
	}

	if !blackout {
		if flashWhiteHUD > 0.05 {
			compositeOver(canvas, vf.renderCornersLayer(color.NRGBA{255, 255, 255, clampU8(238 * flashWhiteHUD)}, false, 1.42), 0, 0)
			bw := max(2, int(math.Round(3.8*s)))
			borderCol := color.NRGBA{255, 255, 255, clampU8(148 * flashWhiteHUD)}
			drawHLine(canvas, 0, vf.W, bw/2, bw, borderCol)
			drawHLine(canvas, 0, vf.W, vf.H-1-bw/2, bw, borderCol)
			drawVLine(canvas, bw/2, 0, vf.H, bw, borderCol)
			drawVLine(canvas, vf.W-1-bw/2, 0, vf.H, bw, borderCol)
		} else if lockGlow > 0.04 {
			compositeOver(canvas, vf.renderCornersLayer(vf.accent.rgba(clampU8(220*lockGlow)), false, 1.20), 0, 0)
			compositeOverAlpha(canvas, vf.afLit, 0, 0, lockGlow)
		}
		vf.drawReticle(canvas, boxScale, lockGlow, flashWhiteHUD)
	}
	return canvas
}

// ================================================================ Style 14: 叠影 (Stack / LayerCard)

type stackPose struct {
	dx, dy, angle, scale, brightness float64
}

type stackCover struct {
	coverBase
	count        int
	pw, ph       float64
	cardCX       float64
	cardCY       float64
	poses        [3]stackPose
	cardMaskHi   *image.Alpha
	postersHi    []*image.NRGBA
	postersSoft  []*image.NRGBA
	grounds      []*image.NRGBA
	labels       []*image.NRGBA
	richPalettes []s1316Palette
	textLeft     float64
	dotsY        float64
}

func newStackCover(base coverBase) *stackCover {
	st := &stackCover{
		coverBase: base,
		count:     max(1, len(base.pics)),
	}
	W, H, s := st.W, st.H, st.s

	st.ph = float64(H) * 0.875
	st.pw = math.Min(st.ph*2.0/3.0, float64(W)*0.342)
	st.ph = st.pw * 1.5
	st.cardCX = float64(W) * 0.616
	st.cardCY = float64(H) * 0.502

	st.poses = [3]stackPose{
		{0.0, 0.0, -2.6, 1.00, 1.00},
		{0.086, 0.018, 4.4, 0.915, 0.84},
		{0.166, 0.040, 11.0, 0.835, 0.66},
	}

	palettes := s1316BuildPosterPalettes(&st.coverBase, st.count)
	st.richPalettes = make([]s1316Palette, st.count)
	for i := 0; i < st.count; i++ {
		st.richPalettes[i] = s1316Palette{
			hue:   palettes[i].hue,
			vivid: math.Max(palettes[i].vivid, 0.78),
		}
	}

	field := s1316WallTooth(W, H, 14, 0.009, 0.005)
	invW := 1.0 / float64(max(1, W-1))
	invH := 1.0 / float64(max(1, H-1))

	// Precompute museum gallery lighting maps.
	keySpot := make([]float64, W*H)
	pillarGlow := make([]float64, W*H)
	diagBeam := make([]float64, W*H)
	leftCalm := make([]float64, W)
	vertVig := make([]float64, H)
	for x := 0; x < W; x++ {
		xn := float64(x) * invW
		leftCalm[x] = 0.56 + 0.44*smoothstep((xn-0.10)/0.54)
	}
	for y := 0; y < H; y++ {
		yn := float64(y) * invH
		vertVig[y] = 1.0 - 0.18*math.Pow(math.Abs(yn-0.48)/0.52, 1.6)
		dyK := (yn - 0.42) / 0.50
		dyP := (yn - 0.50) / 0.68
		pY := math.Exp(-dyP * dyP)
		bY := smoothstep((0.92 - yn) / 0.55)
		rowOff := y * W
		for x := 0; x < W; x++ {
			xn := float64(x) * invW
			dxK := (xn - 0.67) / 0.36
			keySpot[rowOff+x] = math.Exp(-(dxK*dxK + dyK*dyK))
			dxP := (xn - 0.62) / 0.22
			pillarGlow[rowOff+x] = math.Exp(-dxP*dxP) * pY
			db := ((xn - 0.72) + (yn-0.30)*0.55) / 0.26
			diagBeam[rowOff+x] = math.Exp(-db*db) * bY
		}
	}

	st.textLeft = float64(W) * 0.058
	textW := float64(W) * 0.340

	hiW := max(2, int(math.Round(st.pw*2.0)))
	hiH := max(2, int(math.Round(st.ph*2.0)))
	rad := max(4, int(math.Round(18.0*s*2.0)))
	st.cardMaskHi = roundedMask(hiW, hiH, rad)
	bevelHi := s1316DirectionalBevelBorder(hiW, hiH, rad, math.Max(2.0, 3.6*s), 172.0, 36.0)
	darkRimHi := borderLayer(hiW, hiH, rad, color.NRGBA{8, 9, 12, 125}, math.Max(1.0, 1.6*s))

	idxSize := math.Max(9.0, 30.0*s)
	totSize := math.Max(8.0, 24.0*s)

	st.postersHi = make([]*image.NRGBA, st.count)
	st.postersSoft = make([]*image.NRGBA, st.count)
	st.grounds = make([]*image.NRGBA, st.count)
	st.labels = make([]*image.NRGBA, st.count)

	// Decide which indices need posters / grounds in static vs animated mode.
	needPoster := make([]bool, st.count)
	needScene := make([]bool, st.count)
	if st.animated {
		for i := 0; i < st.count; i++ {
			needPoster[i] = true
			needScene[i] = true
		}
	} else {
		needScene[0] = true
		needPoster[0] = true
		needPoster[1%st.count] = true
		needPoster[2%st.count] = true
	}

	// Precompute bounded title/subtitle layout once (dimensions identical across slides).
	mainTL := s1316BoundedLayout(&st.coverBase, textW, 460.0*s, "main")
	defer mainTL.close()
	var subTL *titleLayout
	if st.hasSub() {
		subTL = s1316BoundedLayout(&st.coverBase, textW, 136.0*s, "sub")
		defer subTL.close()
	}
	gap := 0.0
	totH := mainTL.height
	if subTL != nil {
		gap = 28.0 * s
		totH += gap + subTL.height
	}
	top := (float64(H)-totH)*0.49 + st.spec.offsetY*s
	st.dotsY = top + totH + 48.0*s

	mainMask := extractAlpha(mainTL.render(W, H, st.textLeft, top-mainTL.offsetY, "left",
		color.NRGBA{255, 255, 255, 255}, color.NRGBA{255, 255, 255, 255}, nil))

	barW := max(16, int(math.Round(108.0*s)))
	barH := max(2, int(math.Round(4.5*s)))
	barMask := image.NewAlpha(image.Rect(0, 0, barW, barH))
	for i := range barMask.Pix {
		barMask.Pix[i] = 255
	}
	barY := top - 34.0*s
	idxY := barY - 16.0*s

	for idx := 0; idx < st.count; idx++ {
		rich := st.richPalettes[idx]
		settled := s1316SettledHue(rich.hue) != rich.hue
		rust := settled && s1316SettledHue(rich.hue) == 46.0
		hiShift := 0.0
		if !st.customAccent {
			if rust {
				hiShift = -18.0
			} else if !settled {
				hiShift = 26.0
			}
		}
		lowShift := 0.0
		if !st.customAccent && !settled {
			lowShift = -16.0
		}

		if needScene[idx] {
			// Exhibition wall dual-tone soft mist + gallery spotlight + wall tooth grain.
			fitImg, _, _ := st.pic(idx).framed(W, H, 0.5, true)
			gray := s1316GrayscaleAutocontrast(fitImg)
			blurG := s1316BlurAlphaFast(gray, math.Max(2.0, 28.0*s))

			cLow := rich.tone(0.105, 0.055, lowShift)
			cHi := rich.tone(0.36, 0.145, hiShift)
			cKey := rich.tone(0.58, 0.16, hiShift)
			cPillar := rich.tone(0.72, 0.12, hiShift)
			cDiag := rich.tone(0.86, 0.08, hiShift)

			ground := image.NewNRGBA(image.Rect(0, 0, W, H))
			for y := 0; y < H; y++ {
				gRow := blurG.Pix[y*blurG.Stride:]
				oRow := ground.Pix[y*ground.Stride:]
				vv := vertVig[y]
				rowOff := y * W
				for x := 0; x < W; x++ {
					m := (float64(gRow[x]) / 255.0) * 0.62
					sc := leftCalm[x] * vv
					r := (float64(cLow.r) + (float64(cHi.r)-float64(cLow.r))*m) * sc
					g := (float64(cLow.g) + (float64(cHi.g)-float64(cLow.g))*m) * sc
					b := (float64(cLow.b) + (float64(cHi.b)-float64(cLow.b))*m) * sc

					// Alpha-composite gallery spotlight, architectural pillar glow, diagonal beam, and plaster tooth.
					kA := keySpot[rowOff+x] * 0.38
					r = r*(1-kA) + float64(cKey.r)*kA
					g = g*(1-kA) + float64(cKey.g)*kA
					b = b*(1-kA) + float64(cKey.b)*kA

					pA := pillarGlow[rowOff+x] * 0.16
					r = r*(1-pA) + float64(cPillar.r)*pA
					g = g*(1-pA) + float64(cPillar.g)*pA
					b = b*(1-pA) + float64(cPillar.b)*pA

					dA := diagBeam[rowOff+x] * 0.085
					r = r*(1-dA) + float64(cDiag.r)*dA
					g = g*(1-dA) + float64(cDiag.g)*dA
					b = b*(1-dA) + float64(cDiag.b)*dA

					grA := math.Abs(float64(field[rowOff+x])) * 0.022
					r = r*(1-grA) + 255.0*grA
					g = g*(1-grA) + 255.0*grA
					b = b*(1-grA) + 255.0*grA

					di := x * 4
					oRow[di] = clampU8(r)
					oRow[di+1] = clampU8(g)
					oRow[di+2] = clampU8(b)
					oRow[di+3] = 255
				}
			}
			st.grounds[idx] = ground

			// Left gallery editorial lockup.
			lbl := image.NewNRGBA(image.Rect(0, 0, W, H))
			bar := s1316GradientFill(barMask, rich.tone(0.96, 0.08, 0), rich.tone(0.56, 0.16, hiShift))
			s1316DropShadow(lbl, bar, st.textLeft, barY, 10.0*s, 0.45, 0, 2.0*s)
			compositeOver(lbl, bar, int(math.Round(st.textLeft)), int(math.Round(barY)))

			curNum := fmt.Sprintf("%02d", idx+1)
			s1316DrawText(lbl, st.fonts, idxSize, st.textLeft+1, idxY+1, "ls", curNum, color.NRGBA{0, 0, 0, 140})
			nw := s1316DrawText(lbl, st.fonts, idxSize, st.textLeft, idxY, "ls", curNum, rich.tone(0.96, 0.04, 0).rgba(242))
			totTxt := fmt.Sprintf("  /  %02d", st.count)
			s1316DrawText(lbl, st.fonts, totSize, st.textLeft+nw, idxY, "ls", totTxt, rich.tone(0.76, 0.09, hiShift).rgba(175))

			colored := s1316GradientFill(mainMask, rich.tone(0.985, 0.015, 0), rich.tone(0.84, 0.15, hiShift))
			s1316DropShadow(lbl, colored, 0, 0, 6.0*s, 0.55, 2.0*s, 3.0*s)
			s1316DropShadow(lbl, colored, 0, 0, 26.0*s, 0.52, 4.0*s, 8.0*s)
			compositeOver(lbl, colored, 0, 0)

			if subTL != nil {
				subCol := rich.tone(0.87, 0.11, hiShift).rgba(248)
				subShadow := &textShadowSpec{
					col:    color.NRGBA{0, 0, 0, 155},
					radius: 14.0 * s,
					offset: 3.0 * s,
				}
				renderedSub := subTL.render(W, H, st.textLeft, top+mainTL.height+gap-subTL.offsetY, "left", subCol, subCol, subShadow)
				compositeOver(lbl, renderedSub, 0, 0)
			}
			st.labels[idx] = lbl
		}

		if needPoster[idx] {
			posterRGB := adjustContrast(s1316PosterImage(st.pic(idx), hiW, hiH, rich.tone(0.16, 0.04, 0)), 1.04)
			card := cloneNRGBA(posterRGB)
			compositeOver(card, bevelHi, 0, 0)
			compositeOver(card, darkRimHi, 0, 0)
			setAlphaFromMask(card, st.cardMaskHi)
			st.postersHi[idx] = card

			// Rear depth-of-field tinted soft poster card.
			rearTint := newNRGBA(hiW, hiH, rich.tone(0.15, 0.06, lowShift).rgba(255))
			softCard := gaussianBlurNRGBA(blendNRGBA(posterRGB, rearTint, 0.22), math.Max(0.6, 1.3*s))
			compositeOverAlpha(softCard, bevelHi, 0, 0, 0.55)
			compositeOver(softCard, darkRimHi, 0, 0)
			setAlphaFromMask(softCard, st.cardMaskHi)
			st.postersSoft[idx] = softCard
		}
	}

	return st
}

func (st *stackCover) drawDots(canvas *image.NRGBA, current, following int, t float64) {
	s := st.s
	r := math.Max(2.0, math.Round(4.2*s))
	dx := st.textLeft
	dy := st.dotsY
	pCur := st.richPalettes[current]
	pNxt := st.richPalettes[following]
	activeCol := pCur.tone(0.88, 0.15, 0)
	if t >= 0.5 {
		activeCol = pNxt.tone(0.88, 0.15, 0)
	}
	for k := 0; k < st.count; k++ {
		lit := 0.0
		if k == current {
			lit += 1.0 - t
		}
		if k == following {
			lit += t
		}
		rw := r * (2.0 + 4.4*lit)
		if lit > 0.25 {
			pad := math.Max(1.0, math.Round(2.5*s))
			s1316DrawRoundedRectFilled(canvas, dx-pad, dy-pad, dx+rw+pad, dy+r*2.0+pad, r+pad, activeCol.rgba(clampU8(48*lit)))
		}
		alpha := clampU8(68 + 184*lit)
		s1316DrawRoundedRectFilled(canvas, dx, dy, dx+rw, dy+r*2.0, r, activeCol.rgba(alpha))
		dx += rw + 10.0*s
	}
}

func (st *stackCover) drawCard(canvas *image.NRGBA, index int, cx, cy, angleDeg, scale, brightness, alpha, motionBlur, rearSoft float64, sheenT *float64) {
	if alpha <= 0.01 {
		return
	}
	idx := s1316ModInt(index, st.count)
	var card *image.NRGBA
	if rearSoft > 0.35 && st.postersSoft[idx] != nil {
		card = st.postersSoft[idx]
	} else {
		card = st.postersHi[idx]
	}
	if card == nil {
		return
	}

	needCopy := false
	if sheenT != nil {
		if sh := glassSheen(card.Bounds().Dx(), card.Bounds().Dy(), st.cardMaskHi, *sheenT, 1.0, 0.0, 0.14); sh != nil {
			card = cloneNRGBA(card)
			needCopy = true
			compositeOver(card, sh, 0, 0)
		}
	}
	_ = needCopy

	shade := clampF(brightness, 0.28, 1.2)
	turned := rotateExpanded(card, angleDeg*math.Pi/180.0, shade)
	outW := max(2, int(math.Round(float64(turned.Bounds().Dx())*scale*0.5)))
	outH := max(2, int(math.Round(float64(turned.Bounds().Dy())*scale*0.5)))
	final := scaleNRGBA(turned, outW, outH, true)

	if motionBlur >= 2.0 {
		final = s1316Streak(final, motionBlur, -motionBlur*0.45, 5)
	}

	x := cx - float64(final.Bounds().Dx())/2.0
	y := cy - float64(final.Bounds().Dy())/2.0

	// Dual-layer physical shadows: tight contact shadow + soft wall ambient shadow.
	s1316DropShadow(canvas, final, x, y, 10.0*st.s*scale, 0.58*alpha, -6.0*st.s*scale, 9.0*st.s*scale)
	s1316DropShadow(canvas, final, x, y, 34.0*st.s*scale, 0.46*alpha, 4.0*st.s*scale, 20.0*st.s*scale)
	compositeOverAlpha(canvas, final, int(math.Round(x)), int(math.Round(y)), alpha)
}

func (st *stackCover) frame(phase float64) *image.NRGBA {
	W, H, s := st.W, st.H, st.s

	hold := clampF(1.0-1.55*float64(st.count)/12.0, 0.1, 0.9)
	current, following, progress := beats(phase, st.count, hold, func(v float64) float64 { return v })
	if !st.animated {
		current, following, progress = 0, 0, 0
	}
	t := easeInOutCubic(progress)

	var canvas *image.NRGBA
	if t <= 0 || st.count <= 1 {
		canvas = cloneNRGBA(st.grounds[current])
	} else {
		canvas = blendNRGBA(st.grounds[current], st.grounds[following], t)
	}

	poseAt := func(slot int) (cx, cy, ang, sc, br float64) {
		p := st.poses[slot]
		return st.cardCX + p.dx*float64(W), st.cardCY + p.dy*float64(H), p.angle, p.scale, p.brightness
	}

	if t <= 0 || st.count <= 1 {
		for slot := 2; slot >= 0; slot-- {
			cx, cy, ang, sc, br := poseAt(slot)
			rearSoft := 0.0
			if slot == 2 {
				rearSoft = 1.0
			}
			st.drawCard(canvas, current+slot, cx, cy, ang, sc, br, 1.0, 0.0, rearSoft, nil)
		}
		compositeOver(canvas, st.labels[current], 0, 0)
		st.drawDots(canvas, current, following, 0.0)
		return canvas
	}

	p0x, p0y, p0a, p0s, p0b := poseAt(0)
	p1x, p1y, p1a, p1s, p1b := poseAt(1)
	p2x, p2y, p2a, p2s, p2b := poseAt(2)

	arc := math.Sin(t * math.Pi)
	flyCX := s1316Lerp(p0x, p2x, t) + arc*float64(W)*0.165
	flyCY := s1316Lerp(p0y, p2y, t) - arc*float64(H)*0.140
	flyAng := s1316Lerp(p0a, p2a, t) + arc*15.5
	flySc := s1316Lerp(p0s, p2s, t) + arc*0.032
	flyBr := s1316Lerp(p0b, p2b, t) + 0.08*arc
	blurPx := arc * 11.5 * s

	settle := s1316EaseBack(progress, 0.45)
	c1x := s1316Lerp(p1x, p0x, settle)
	c1y := s1316Lerp(p1y, p0y, settle)
	c1a := s1316Lerp(p1a, p0a, settle)
	c1s := s1316Lerp(p1s, p0s, settle)
	c1b := s1316Lerp(p1b, p0b, settle)

	c2x := s1316Lerp(p2x, p1x, t)
	c2y := s1316Lerp(p2y, p1y, t)
	c2a := s1316Lerp(p2a, p1a, t)
	c2s := s1316Lerp(p2s, p1s, t)
	c2b := s1316Lerp(p2b, p1b, t)

	var heroSheen *float64
	if progress > 0.40 && progress < 0.96 {
		v := 0.08 + 0.40*((progress-0.40)/0.56)
		heroSheen = &v
	}
	backAlpha := easeInOutCubic(clampF((t-0.18)/0.64, 0, 1))

	if t < 0.5 {
		if st.count > 3 && backAlpha > 0.01 {
			st.drawCard(canvas, current+3, p2x, p2y, p2a, p2s, p2b, backAlpha, 0, 1.0, nil)
		}
		st.drawCard(canvas, current+2, c2x, c2y, c2a, c2s, c2b, 1.0, 0, 1.0-t, nil)
		st.drawCard(canvas, current+1, c1x, c1y, c1a, c1s, c1b, 1.0, 0, 0.0, heroSheen)
		st.drawCard(canvas, current, flyCX, flyCY, flyAng, flySc, flyBr, 1.0, blurPx, 0.0, nil)
	} else {
		if st.count == 3 {
			st.drawCard(canvas, current, flyCX, flyCY, flyAng, flySc, flyBr, 1.0, blurPx*0.55, (t-0.5)*2.0, nil)
		} else {
			fadeOut := math.Max(0.0, 1.0-easeOutCubic((t-0.5)*2.0))
			st.drawCard(canvas, current, flyCX, flyCY, flyAng, flySc, flyBr, fadeOut, blurPx*0.55, 1.0, nil)
			if backAlpha > 0.01 {
				st.drawCard(canvas, current+3, p2x, p2y, p2a, p2s, p2b, backAlpha, 0, 1.0, nil)
			}
		}
		st.drawCard(canvas, current+2, c2x, c2y, c2a, c2s, c2b, 1.0, 0, math.Max(0.0, 0.8-t), nil)
		st.drawCard(canvas, current+1, c1x, c1y, c1a, c1s, c1b, 1.0, 0, 0.0, heroSheen)
	}

	compositeOverAlpha(canvas, st.labels[current], 0, 0, 1.0-t)
	compositeOverAlpha(canvas, st.labels[following], 0, 0, t)
	st.drawDots(canvas, current, following, t)
	return canvas
}

// ================================================================ Style 15: 胶卷 (Filmstrip)

type filmstripCover struct {
	coverBase
	count     int
	grounds   []*image.NRGBA
	frames    []*image.NRGBA
	overlay   *image.NRGBA
	numLayers []*image.NRGBA
	stripH    int
	frameH    int
	frameW    int
	gap       int
	pitch     int
	padY      int
	beltW     int
	beltH     int
	angleDeg  float64
}

func newFilmstripCover(base coverBase) *filmstripCover {
	fs := &filmstripCover{
		coverBase: base,
		count:     max(1, len(base.pics)),
		angleDeg:  -7.5,
	}
	W, H, s := fs.W, fs.H, fs.s

	fs.grounds = make([]*image.NRGBA, fs.count)
	groundLimit := fs.count
	if !fs.animated {
		groundLimit = 1
	}
	for i := 0; i < groundLimit; i++ {
		fs.grounds[i] = s1316AdjustSaturation(fs.backdrop(i, 0.48), 1.45)
	}

	fs.stripH = max(16, int(math.Round(float64(H)*0.66)))
	fs.frameH = max(10, int(math.Round(float64(fs.stripH)*0.72)))
	fs.frameW = max(14, int(math.Round(float64(fs.frameH)*1.62)))
	fs.gap = max(6, int(math.Round(26.0*s)))
	fs.pitch = fs.frameW + fs.gap
	fs.padY = (fs.stripH - fs.frameH) / 2
	fs.beltW = max(32, int(math.Round(float64(W)*1.56)))
	fs.beltH = fs.stripH

	fRad := max(2, int(math.Round(12.0*s)))
	fMask := roundedMask(fs.frameW, fs.frameH, fRad)
	fBorder := borderLayer(fs.frameW, fs.frameH, fRad, color.NRGBA{255, 255, 255, 58}, math.Max(1.0, 1.6*s))

	fs.frames = make([]*image.NRGBA, fs.count)
	for i := 0; i < fs.count; i++ {
		raw, _, _ := fs.pic(i).framed(fs.frameW, fs.frameH, 0.5, true)
		im := adjustContrast(raw, 1.07)
		compositeOver(im, fBorder, 0, 0)
		setAlphaFromMask(im, fMask)
		fs.frames[i] = im
	}

	// Theater dark scrim along bottom & bottom-left so title is crisp without covering filmstrip faces.
	fs.overlay = image.NewNRGBA(image.Rect(0, 0, W, H))
	str := fs.scrimStrength()
	invW := 1.0 / float64(max(1, W-1))
	invH := 1.0 / float64(max(1, H-1))
	for y := 0; y < H; y++ {
		yn := float64(y) * invH
		bot := smoothstep((yn-0.54)/0.46) * 0.94
		leftY := 0.48 * smoothstep((yn-0.42)/0.58)
		row := fs.overlay.Pix[y*fs.overlay.Stride:]
		for x := 0; x < W; x++ {
			xn := float64(x) * invW
			left := smoothstep((0.50-xn)/0.50) * leftY
			a := (1.0 - (1.0-bot)*(1.0-left)) * str
			au := clampU8(a * 255.0)
			if au == 0 {
				continue
			}
			di := x * 4
			row[di], row[di+1], row[di+2], row[di+3] = 7, 8, 12, au
		}
	}

	subCol := silverInk
	block, margin, inkH := fs.buildTitleBlock(titleBlockOpts{
		maxWidth: float64(W) * 0.64,
		subStyle: "text",
		button:   false,
		mainFill: ghostWhite,
		subFill:  &subCol,
		shadow:   fs.textShadow(175),
		align:    "left",
	})
	tx := float64(W) * 0.048
	ty := float64(H)*0.93 - inkH + fs.spec.offsetY*s
	barW := math.Max(3.0, math.Round(8.0*s))
	s1316DrawRoundedRectFilled(fs.overlay, tx, ty+6.0*s, tx+barW, ty+inkH-4.0*s, barW*0.5, fs.accent.rgba(250))
	compositeOver(fs.overlay, block, int(math.Round(tx+barW+22.0*s))-margin, int(math.Round(ty))-margin)

	numSize := math.Max(10.0, 36.0*s)
	fs.numLayers = make([]*image.NRGBA, fs.count)
	for idx := 0; idx < groundLimit; idx++ {
		nl := image.NewNRGBA(image.Rect(0, 0, W, H))
		label := fmt.Sprintf("%02d / %02d", idx+1, fs.count)
		s1316DrawText(nl, fs.fonts, numSize, float64(W)-float64(W)*0.048, float64(H)*0.90, "rs", label, silverInk.rgba(195))
		fs.numLayers[idx] = nl
	}

	return fs
}

func (fs *filmstripCover) renderBelt(current int, slidePx float64) *image.NRGBA {
	s := fs.s
	bw, bh := fs.beltW, fs.beltH
	belt := newNRGBA(bw, bh, color.NRGBA{15, 16, 21, 232})

	lw := math.Max(1.0, 1.8*s)
	s1316DrawAALine(belt, 0, 1.5, float64(bw), 1.5, lw, color.NRGBA{242, 236, 224, 72})
	s1316DrawAALine(belt, 0, float64(bh)-2.0, float64(bw), float64(bh)-2.0, lw, color.NRGBA{242, 236, 224, 58})

	centerX := float64(bw)/2.0 - float64(fs.frameW)/2.0 - slidePx
	edgeSize := math.Max(7.0, 16.0*s)
	divW := math.Max(1.0, 1.2*s)

	for slot := -2; slot <= 3; slot++ {
		fx := int(math.Round(centerX + float64(slot*fs.pitch)))
		if fx+fs.frameW < 0 || fx > bw {
			continue
		}
		fIdx := s1316ModInt(current+slot, fs.count)
		compositeOver(belt, fs.frames[fIdx], fx, fs.padY)

		gx := float64(fx - fs.gap/2)
		if gx > 0 && gx < float64(bw) {
			s1316DrawAALine(belt, gx, float64(fs.padY)+10.0*s, gx, float64(bh-fs.padY)-10.0*s, divW, color.NRGBA{255, 255, 255, 26})
		}
		if fs.H >= 220 {
			mark := fmt.Sprintf("%02dA", fIdx+1)
			markY := math.Max(2.0, float64(fs.padY)-6.0*s)
			s1316DrawText(belt, fs.fonts, edgeSize, float64(fx)+10.0*s, markY, "lb", mark, color.NRGBA{238, 198, 132, 92})
		}
	}

	// Double-row 35mm translucent-rim sprocket perforations punched cleanly through the acetate strip.
	holeW := math.Max(4.0, math.Round(34.0*s))
	holeH := math.Max(3.0, math.Round(22.0*s))
	holeStep := max(10, int(math.Round(64.0*s)))
	holeR := math.Max(1.0, math.Round(5.0*s))
	yTop := math.Max(3.0, float64(fs.padY-int(holeH))/2.0)
	yBot := float64(bh-fs.padY) + float64(fs.padY-int(holeH))/2.0
	start := s1316ModInt(-int(math.Round(slidePx)), holeStep) - holeStep

	rimCol := color.NRGBA{255, 255, 255, 58}
	for hx := start; hx < bw+holeStep; hx += holeStep {
		fx := float64(hx)
		s1316DrawRoundedRectOutline(belt, fx-1, yTop-1, fx+holeW+1, yTop+holeH+1, holeR+1, 1.2, rimCol)
		s1316DrawRoundedRectOutline(belt, fx-1, yBot-1, fx+holeW+1, yBot+holeH+1, holeR+1, 1.2, rimCol)
		s1316PunchRoundedRectAlpha(belt, fx, yTop, fx+holeW, yTop+holeH, holeR)
		s1316PunchRoundedRectAlpha(belt, fx, yBot, fx+holeW, yBot+holeH, holeR)
	}
	return belt
}

func (fs *filmstripCover) frame(phase float64) *image.NRGBA {
	W, H, s := fs.W, fs.H, fs.s
	current, following, progress := beats(phase, fs.count, 0.54, func(v float64) float64 { return v })
	if !fs.animated {
		current, following, progress = 0, 0, 0
	}

	var canvas *image.NRGBA
	if progress <= 0 || fs.count <= 1 {
		canvas = cloneNRGBA(fs.grounds[current])
	} else {
		canvas = blendNRGBA(fs.grounds[current], fs.grounds[following], easeInOutCubic(progress))
	}

	var belt *image.NRGBA
	if progress <= 0.0 || fs.count <= 1 {
		belt = fs.renderBelt(current, 0.0)
	} else {
		move := easeInOutCubic(progress) + math.Sin(progress*math.Pi)*0.015*(1.0-progress)
		slidePx := move * float64(fs.pitch)
		vel := math.Abs(easeInOutCubic(math.Min(1.0, progress+0.03))-easeInOutCubic(progress)) * float64(fs.pitch)
		belt = fs.renderBelt(current, slidePx)
		if vel*0.22 >= 2.0 {
			belt = s1316Streak(belt, math.Min(vel*0.22, 14.0*s), 0, 4)
		}
	}

	rotated := rotateExpanded(belt, fs.angleDeg*math.Pi/180.0, 1.0)
	rx := (float64(W) - float64(rotated.Bounds().Dx())) / 2.0
	ry := (float64(H)-float64(rotated.Bounds().Dy()))/2.0 - float64(H)*0.085
	s1316DropShadow(canvas, rotated, rx, ry, 28.0*s, 0.54, 0, 18.0*s)
	compositeOver(canvas, rotated, int(math.Round(rx)), int(math.Round(ry)))

	if progress > 0.0 && fs.count > 1 {
		if leak := sweepSheen(W, H, progress*0.7, 0.2, 0.14, 1.0, 0.22); leak != nil {
			compositeOver(canvas, leak, 0, 0)
		}
	}

	compositeOver(canvas, fs.overlay, 0, 0)
	numIdx := current
	if progress >= 0.5 {
		numIdx = following
	}
	compositeOver(canvas, fs.numLayers[numIdx], 0, 0)
	return canvas
}

// ================================================================ Style 16: 窥视 (AbyssPeek / GazeVeins)

type abyssPeekCover struct {
	coverBase
	beatCount   int
	cx, cy      float64
	eyeRX       float64
	eyeRYMax    float64
	abyssRGB    []float32 // W*H*3
	frames      []*image.NRGBA
	veinCore    []float32 // W*H
	veinHalo    []float32 // W*H
	lidVeinCore []float32 // W*H
	lidVeinHalo []float32 // W*H
	radFromEye  []float32 // W*H
	nxArr       []float32 // W
	archArr     []float32 // W
	insideX     []bool    // W
	titleLayer  *image.NRGBA

	mu        sync.Mutex
	restCache map[int]*image.NRGBA
}

func newAbyssPeekCover(base coverBase) *abyssPeekCover {
	ap := &abyssPeekCover{
		coverBase: base,
		beatCount: min(5, max(1, len(base.pics))),
		restCache: make(map[int]*image.NRGBA),
	}
	W, H, s := ap.W, ap.H, ap.s

	ap.cx = float64(W) * 0.50
	ap.cy = float64(H) * 0.385
	ap.eyeRX = math.Max(1.0, float64(W)*0.415)
	ap.eyeRYMax = float64(H) * 0.290

	ap.nxArr = make([]float32, W)
	ap.archArr = make([]float32, W)
	ap.insideX = make([]bool, W)
	for x := 0; x < W; x++ {
		nx := (float64(x) - ap.cx) / ap.eyeRX
		ap.nxArr[x] = float32(nx)
		if math.Abs(nx) < 1.0 {
			ap.insideX[x] = true
			ap.archArr[x] = float32(math.Pow(math.Max(0.0, 1.0-nx*nx), 1.18))
		}
	}

	// Velvety dark abyss textured backdrop with radial crimson ember glow.
	ap.abyssRGB = make([]float32, W*H*3)
	ap.radFromEye = make([]float32, W*H)
	rngAbyss := rand.New(rand.NewSource(1337))
	invW55 := 1.0 / math.Max(1.0, float64(W)*0.55)
	invH55 := 1.0 / math.Max(1.0, float64(H)*0.55)
	invH54 := 1.0 / math.Max(1.0, float64(H)*0.54)
	for y := 0; y < H; y++ {
		dy := float64(y) - ap.cy
		dyA := dy * invH54
		dyR := dy * invH55
		rowOff := y * W
		for x := 0; x < W; x++ {
			nx := float64(ap.nxArr[x])
			dxA := nx * 0.82
			rAbyss := math.Hypot(dxA, dyA)
			ember := math.Exp(-math.Pow(rAbyss/0.90, 2.0)) * 18.0
			n := rngAbyss.NormFloat64() * 2.2
			bi := (rowOff + x) * 3
			ap.abyssRGB[bi] = float32(clampF(6.0+ember*1.45+n, 0, 255))
			ap.abyssRGB[bi+1] = float32(clampF(4.5+ember*0.24+n, 0, 255))
			ap.abyssRGB[bi+2] = float32(clampF(5.5+ember*0.26+n, 0, 255))

			dxR := (float64(x) - ap.cx) * invW55
			ap.radFromEye[rowOff+x] = float32(math.Hypot(dxR, dyR))
		}
	}

	// Eye aperture framing box (EYE_BOX_FRAC = 0.070, 0.080, 0.930, 0.690).
	ex0 := max(0, int(math.Round(0.070*float64(W))))
	ey0 := max(0, int(math.Round(0.080*float64(H))))
	ex1 := min(W, int(math.Round(0.930*float64(W))))
	ey1 := min(H, int(math.Round(0.690*float64(H))))
	eyeW := max(2, ex1-ex0)
	eyeH := max(2, ey1-ey0)

	limit := ap.beatCount
	if !ap.animated {
		limit = 1
	}
	ap.frames = make([]*image.NRGBA, ap.beatCount)
	for i := 0; i < limit; i++ {
		pic := ap.pic(i)
		// Dual-aspect friendly: pic.framed automatically selects wide alt source if present,
		// and handles single portrait or landscape gracefully without head cropping.
		eyeCrop, _, _ := pic.framed(eyeW, eyeH, 0.5, false)
		eyeCrop = adjustContrast(eyeCrop, 1.10)
		full := newNRGBA(W, H, color.NRGBA{6, 4, 5, 255})
		compositeOver(full, eyeCrop, ex0, ey0)
		ap.frames[i] = full
	}

	// Procedural organic capillary veins around the eye and across upper eyelid.
	veinAlpha := image.NewAlpha(image.Rect(0, 0, W, H))
	lidVeinAlpha := image.NewAlpha(image.Rect(0, 0, W, H))
	rngV := rand.New(rand.NewSource(702))

	var growBranch func(dst *image.Alpha, x, y, ang, length, width float64, depth int, forkProb, alphaScale float64)
	growBranch = func(dst *image.Alpha, x, y, ang, length, width float64, depth int, forkProb, alphaScale float64) {
		if depth <= 0 || length < 7.0*s || width < 0.65 {
			return
		}
		segs := max(4, int(length/math.Max(1.0, 16.0*s)))
		cxb, cyb := x, y
		curAng := ang
		stepL := length / float64(segs)
		for k := 0; k < segs; k++ {
			u := float64(k) / float64(segs)
			curAng += (rngV.Float64()*2.0 - 1.0) * 0.34
			nxb := cxb + math.Cos(curAng)*stepL
			nyb := cyb + math.Sin(curAng)*stepL
			wNow := math.Max(0.8, width*(1.0-0.54*u))
			aNow := clampU8(clampF(200.0*alphaScale*(1.0-0.32*u)*(0.55+0.45*float64(depth)/3.0), 28, 240))
			s1316DrawAALineAlpha(dst, cxb, cyb, nxb, nyb, wNow, aNow)
			if k > 0 && k < segs-1 && rngV.Float64() < forkProb {
				sign := 1.0
				if rngV.Float64() >= 0.5 {
					sign = -1.0
				}
				dAng := sign * (0.32 + rngV.Float64()*0.42)
				childLen := length * (0.46 + rngV.Float64()*0.28)
				growBranch(dst, nxb, nyb, curAng+dAng, childLen, width*0.64, depth-1, forkProb, alphaScale)
			}
			cxb, cyb = nxb, nyb
		}
	}

	type veinOrigin struct {
		ox, oy, ang, olen, wPx float64
	}
	origins := []veinOrigin{
		// Left eye corner (4 clusters)
		{0.09, 0.385, math.Pi + 0.16, 0.24, 5.2},
		{0.09, 0.385, math.Pi - 0.40, 0.26, 5.2},
		{0.11, 0.345, math.Pi + 0.74, 0.28, 5.0},
		{0.11, 0.435, math.Pi - 0.82, 0.28, 5.0},
		// Right eye corner (4 clusters)
		{0.91, 0.385, -0.16, 0.24, 5.2},
		{0.91, 0.385, 0.40, 0.26, 5.2},
		{0.89, 0.345, -0.74, 0.28, 5.0},
		{0.89, 0.435, 0.78, 0.28, 5.0},
		// Bottom flanks framing the title
		{0.19, 0.59, 2.35, 0.27, 5.0},
		{0.26, 0.64, 2.12, 0.22, 4.6},
		{0.74, 0.64, 1.02, 0.22, 4.6},
		{0.81, 0.59, 0.75, 0.27, 5.0},
		// Top canopy capillary web
		{0.18, 0.21, -2.38, 0.24, 4.8},
		{0.27, 0.14, -2.10, 0.20, 4.4},
		{0.73, 0.14, -1.04, 0.20, 4.4},
		{0.82, 0.21, -0.76, 0.24, 4.8},
		{0.08, 0.00, 0.82, 0.22, 4.6},
		{0.22, 0.00, 1.15, 0.19, 4.2},
		{0.37, 0.00, 1.42, 0.16, 3.8},
		{0.50, 0.00, 1.58, 0.15, 3.8},
		{0.63, 0.00, 1.72, 0.16, 3.8},
		{0.78, 0.00, 1.98, 0.19, 4.2},
		{0.92, 0.00, 2.32, 0.22, 4.6},
	}
	for _, o := range origins {
		growBranch(veinAlpha, o.ox*float64(W), o.oy*float64(H), o.ang, o.olen*float64(W), math.Max(1.2, o.wPx*s), 3, 0.46, 0.96)
	}

	lidOrigins := []veinOrigin{
		{0.24, 0.03, 1.25, 0.23, 3.0},
		{0.39, 0.03, 1.48, 0.22, 2.8},
		{0.61, 0.03, 1.66, 0.22, 2.8},
		{0.76, 0.03, 1.88, 0.23, 3.0},
		{0.15, 0.28, 0.22, 0.18, 2.8},
		{0.85, 0.28, 2.92, 0.18, 2.8},
	}
	for _, o := range lidOrigins {
		growBranch(lidVeinAlpha, o.ox*float64(W), o.oy*float64(H), o.ang, o.olen*float64(W), math.Max(1.0, o.wPx*s), 3, 0.44, 0.68)
	}

	veinGlow := s1316BlurAlphaFast(veinAlpha, math.Max(2.0, 5.2*s))
	lidGlow := s1316BlurAlphaFast(lidVeinAlpha, math.Max(1.8, 4.5*s))

	ap.veinCore = make([]float32, W*H)
	ap.veinHalo = make([]float32, W*H)
	ap.lidVeinCore = make([]float32, W*H)
	ap.lidVeinHalo = make([]float32, W*H)
	slitDen := math.Max(16.0, 56.0*s)
	for y := 0; y < H; y++ {
		slitClear := float32(smoothstep((math.Abs(float64(y)-ap.cy) - 24.0*s) / slitDen))
		rowOff := y * W
		vRow := veinAlpha.Pix[y*veinAlpha.Stride:]
		vhRow := veinGlow.Pix[y*veinGlow.Stride:]
		lRow := lidVeinAlpha.Pix[y*lidVeinAlpha.Stride:]
		lhRow := lidGlow.Pix[y*lidGlow.Stride:]
		for x := 0; x < W; x++ {
			idx := rowOff + x
			ap.veinCore[idx] = float32(vRow[x]) / 255.0
			ap.veinHalo[idx] = float32(vhRow[x]) / 255.0
			ap.lidVeinCore[idx] = (float32(lRow[x]) / 255.0) * slitClear
			ap.lidVeinHalo[idx] = (float32(lhRow[x]) / 255.0) * slitClear
		}
	}

	ap.titleLayer = ap.buildScratchedTitle(666)
	return ap
}

func (ap *abyssPeekCover) buildScratchedTitle(seed int64) *image.NRGBA {
	W, H, s := ap.W, ap.H, ap.s
	rng := rand.New(rand.NewSource(seed))
	hasSub := ap.hasSub()

	white := rgb{255, 255, 255}
	block, _, _ := ap.buildTitleBlock(titleBlockOpts{
		maxWidth: float64(W) * 0.56,
		subStyle: "text",
		button:   false,
		mainFill: white,
		subFill:  &white,
		shadow:   nil,
		align:    "center",
	})
	blockA := extractAlpha(block)
	bb, ok := alphaTightBBox(blockA)
	if !ok {
		return image.NewNRGBA(image.Rect(0, 0, W, H))
	}

	cw, ch := bb.Dx(), bb.Dy()
	cropA := image.NewAlpha(image.Rect(0, 0, cw, ch))
	for y := 0; y < ch; y++ {
		copy(cropA.Pix[y*cropA.Stride:y*cropA.Stride+cw], blockA.Pix[(bb.Min.Y+y)*blockA.Stride+bb.Min.X:])
	}

	// Cap height so multi-line titles never collide with the lower eyelid or clip at the bottom.
	maxCH := max(16, int(math.Round(float64(H)*0.258)))
	if ch > maxCH {
		ratio := float64(maxCH) / float64(ch)
		cw = max(8, int(math.Round(float64(cw)*ratio)))
		ch = max(8, int(math.Round(float64(ch)*ratio)))
		resized := image.NewAlpha(image.Rect(0, 0, cw, ch))
		xdraw.CatmullRom.Scale(resized, resized.Bounds(), cropA, cropA.Bounds(), xdraw.Src, nil)
		cropA = resized
	}

	padX := max(12, int(math.Round(48.0*s)))
	padTop := max(6, int(math.Round(22.0*s)))
	padBot := max(10, int(math.Round(46.0*s)))
	tw, th := clampTextLayerDims(cw+padX*2, ch+padTop+padBot, W, H)
	if cw+padX*2 > tw {
		cw = max(1, tw-padX*2)
	}
	if ch+padTop+padBot > th {
		ch = max(1, th-padTop-padBot)
	}

	baseM := make([]float64, tw*th)
	for y := 0; y < ch; y++ {
		srcRow := cropA.Pix[y*cropA.Stride:]
		dstOff := (y+padTop)*tw + padX
		for x := 0; x < cw; x++ {
			baseM[dstOff+x] = float64(srcRow[x]) / 255.0
		}
	}

	// Locate main/subtitle separation gap automatically.
	subY0, subY1, subX0, subX1 := th, th, padX, padX+cw
	splitY := float64(th + 10)
	if hasSub {
		rowInk := make([]bool, th)
		for y := 0; y < th; y++ {
			off := y * tw
			for x := 0; x < tw; x++ {
				if baseM[off+x] > 0.08 {
					rowInk[y] = true
					break
				}
			}
		}
		searchLo := padTop + int(float64(ch)*0.45)
		searchHi := min(th, padTop+int(float64(ch)*0.92))
		var gapRows []int
		for r := searchLo; r < searchHi; r++ {
			if !rowInk[r] {
				gapRows = append(gapRows, r)
			}
		}
		if len(gapRows) > 0 {
			splitY = float64(gapRows[len(gapRows)/2])
		} else {
			splitY = float64(padTop) + float64(ch)*0.75
		}
		firstSub, lastSub := -1, -1
		for r := int(splitY); r < th; r++ {
			if rowInk[r] {
				if firstSub < 0 {
					firstSub = r
				}
				lastSub = r
			}
		}
		if firstSub >= 0 {
			subY0 = firstSub
			subY1 = lastSub + 1
			minC, maxC := tw, 0
			for y := subY0; y < subY1; y++ {
				off := y * tw
				for x := 0; x < tw; x++ {
					if baseM[off+x] > 0.08 {
						if x < minC {
							minC = x
						}
						if x+1 > maxC {
							maxC = x + 1
						}
					}
				}
			}
			if maxC > minC {
				subX0, subX1 = minC, maxC
			}
		}
	}

	isSubRow := make([]float64, th)
	if hasSub {
		den := math.Max(1.0, 2.5*s)
		for y := 0; y < th; y++ {
			isSubRow[y] = smoothstep((float64(y) - splitY) / den)
		}
	}

	// 1. Hand-carved wavy micro-jitter + 3 diagonal claw slashes across the main title.
	ampX := math.Max(0.8, 2.3*s)
	ampY := math.Max(0.6, 1.8*s)
	sClamp := math.Max(0.25, s)
	slW := math.Max(0.8, 1.75*s)
	slW2 := slW * 2.2
	tanhDen := math.Max(1.2, 3.0*s)
	slashShift := math.Max(0.6, 1.6*s) * 0.45

	type slashDef struct {
		fx, fy, slope, weight float64
	}
	slashes := []slashDef{
		{0.26, 0.34, -0.34, 1.0},
		{0.56, 0.40, -0.29, 0.9},
		{0.78, 0.32, -0.36, 0.85},
	}

	warped := make([]float64, tw*th)
	carveCut := make([]float64, tw*th)
	slashBlood := make([]float64, tw*th)

	sampleMask := func(sx, sy float64) float64 {
		sx = clampF(sx, 0, float64(tw)-1.001)
		sy = clampF(sy, 0, float64(th)-1.001)
		x0 := int(math.Floor(sx))
		y0 := int(math.Floor(sy))
		fx := sx - float64(x0)
		fy := sy - float64(y0)
		i00 := y0*tw + x0
		i10 := i00 + 1
		i01 := i00 + tw
		i11 := i01 + 1
		return baseM[i00]*(1-fx)*(1-fy) + baseM[i10]*fx*(1-fy) + baseM[i01]*(1-fx)*fy + baseM[i11]*fx*fy
	}

	mainCX0 := float64(padX)
	mainCW := math.Max(1.0, float64(cw))
	segDen := mainCW * 0.24

	for y := 0; y < th; y++ {
		yf := float64(y)
		subF := isSubRow[y]
		mainF := 1.0 - subF
		wScale := mainF + 0.24*subF
		sinY := math.Sin(yf*(0.32/sClamp)+0.7) * ampX * 0.55
		rowOff := y * tw
		for x := 0; x < tw; x++ {
			xf := float64(x)
			dx := (sinY + math.Cos(yf*(0.78/sClamp)-xf*(0.12/sClamp))*ampX*0.45) * wScale
			dy := math.Sin(xf*(0.45/sClamp)+1.4) * ampY * 0.55 * wScale

			var cutMax, bloodMax float64
			for _, sl := range slashes {
				sxc := mainCX0 + mainCW*sl.fx
				syc := float64(padTop) + float64(ch)*sl.fy
				lv := (yf - syc) - (xf-sxc)*sl.slope
				dSeg := (xf - sxc) / segDen
				inSeg := math.Exp(-dSeg*dSeg) * mainF
				if inSeg > 1e-4 {
					dl := lv / slW
					ck := math.Exp(-dl*dl) * inSeg * sl.weight
					if ck*0.78 > cutMax {
						cutMax = ck * 0.78
					}
					dl2 := lv / slW2
					bk := math.Exp(-dl2*dl2) * inSeg * sl.weight
					if bk > bloodMax {
						bloodMax = bk
					}
					dx += math.Tanh(lv/tanhDen) * slashShift * inSeg
				}
			}
			idx := rowOff + x
			carveCut[idx] = cutMax
			slashBlood[idx] = bloodMax
			warped[idx] = sampleMask(xf+dx, yf+dy)
		}
	}

	// 2. Dry-brush scratch erosion texture.
	fineA := image.NewAlpha(image.Rect(0, 0, tw, th))
	for i := range fineA.Pix {
		fineA.Pix[i] = clampU8(rng.Float64() * 255.0)
	}
	scratchTex := gaussianBlurAlpha(fineA, math.Max(0.6, 0.9*s))

	colStrip := image.NewAlpha(image.Rect(0, 0, tw, 4))
	for x := 0; x < tw; x++ {
		v := clampU8(rng.Float64() * 255.0)
		for y := 0; y < 4; y++ {
			colStrip.Pix[y*colStrip.Stride+x] = v
		}
	}
	colStrip = gaussianBlurAlpha(colStrip, math.Max(0.5, 0.8*s))
	colStreaks := make([]float64, tw)
	for x := 0; x < tw; x++ {
		colStreaks[x] = float64(colStrip.Pix[1*colStrip.Stride+x]) / 255.0
	}

	carvedA := make([]float64, tw*th)
	for y := 0; y < th; y++ {
		subF := isSubRow[y]
		mainF := 1.0 - subF
		rowOff := y * tw
		sRow := scratchTex.Pix[y*scratchTex.Stride:]
		for x := 0; x < tw; x++ {
			idx := rowOff + x
			stex := float64(sRow[x]) / 255.0
			erode := (0.86 + 0.14*stex) * (0.84 + 0.16*colStreaks[x])
			mc := warped[idx] * (1.0 - carveCut[idx]*0.68) * (0.78 + 0.22*smoothstep((erode-0.82)/0.14))
			sc := warped[idx] * (0.92 + 0.08*smoothstep((erode-0.76)/0.18))
			if s < 0.6 {
				sc = math.Pow(clampF(sc, 0, 1), 0.86)
			}
			carvedA[idx] = clampF(mc*mainF+sc*subF, 0, 1)
		}
	}

	// 3. 9 sharp fingernail downward scratch tails hanging below main title strokes.
	mainBotLimit := padTop + ch
	if hasSub {
		mainBotLimit = min(int(splitY)-max(2, int(math.Round(4.0*s))), padTop+int(float64(ch)*0.70))
	}
	mainBotLimit = max(padTop+2, min(th, mainBotLimit))

	var colsWithInk []int
	for x := 0; x < tw; x++ {
		for y := padTop; y < mainBotLimit; y++ {
			if warped[y*tw+x] > 0.65 {
				colsWithInk = append(colsWithInk, x)
				break
			}
		}
	}

	tailAlpha := image.NewAlpha(image.Rect(0, 0, tw, th))
	if len(colsWithInk) > 12 {
		const numTails = 9
		for k := 0; k < numTails; k++ {
			pickIdx := int(math.Round(s1316Lerp(2.0, float64(len(colsWithInk)-3), float64(k)/float64(numTails-1))))
			pxc := colsWithInk[pickIdx]
			yBot := -1
			for y := mainBotLimit - 1; y >= padTop; y-- {
				if warped[y*tw+pxc] > 0.55 {
					yBot = y
					break
				}
			}
			if yBot < 0 {
				continue
			}
			mult := 0.72
			if k%2 == 0 {
				mult = 1.15
			}
			tailLen := (10.0 + rng.Float64()*14.0) * s * mult
			if hasSub {
				tailLen = math.Min(tailLen, math.Max(4.0*s, float64(subY0-yBot)-3.0*s))
			}
			slant := (-3.5 + rng.Float64()*5.7) * s
			wRoot := math.Max(0.9, (1.4+rng.Float64()*1.4)*s)
			fillVal := clampU8(165.0 + rng.Float64()*65.0)
			tri := polygonMask(tw, th, []pointF{
				{float64(pxc) - wRoot, float64(yBot) - 1.0},
				{float64(pxc) + wRoot, float64(yBot) - 1.0},
				{float64(pxc) + slant, float64(yBot) + tailLen},
			})
			for i, v := range tri.Pix {
				if v > 0 {
					sv := uint8((uint32(v) * uint32(fillVal)) / 255)
					if sv > tailAlpha.Pix[i] {
						tailAlpha.Pix[i] = sv
					}
				}
			}
		}
	}

	// 4. Bone-ivory white main + pale bone-crimson subtitle + dried blood seepage in slashes/tails.
	fg := image.NewNRGBA(image.Rect(0, 0, tw, th))
	finalMask := image.NewAlpha(image.Rect(0, 0, tw, th))
	subTightMask := image.NewAlpha(image.Rect(0, 0, tw, th))

	var ar, ag, ab float64
	if hasSub && ap.customAccent {
		ar, ag, ab = float64(ap.accent.r), float64(ap.accent.g), float64(ap.accent.b)
		luma := 0.299*ar + 0.587*ag + 0.114*ab
		if luma >= 1.0 && luma < 110.0 {
			lift := math.Min(2.2, 110.0/luma)
			ar = math.Min(255.0, ar*lift)
			ag = math.Min(255.0, ag*lift)
			ab = math.Min(255.0, ab*lift)
		}
	}

	for y := 0; y < th; y++ {
		subF := isSubRow[y]
		mainF := 1.0 - subF
		rowOff := y * tw
		sRow := scratchTex.Pix[y*scratchTex.Stride:]
		tRow := tailAlpha.Pix[y*tailAlpha.Stride:]
		fRow := fg.Pix[y*fg.Stride:]
		fmRow := finalMask.Pix[y*finalMask.Stride:]
		stRow := subTightMask.Pix[y*subTightMask.Stride:]
		for x := 0; x < tw; x++ {
			idx := rowOff + x
			ta := float64(tRow[x]) / 255.0
			fa := clampF(math.Max(carvedA[idx], ta*0.85), 0, 1)
			if fa <= 0.002 {
				continue
			}
			stex := float64(sRow[x]) / 255.0
			boneV := 232.0 - 38.0*(1.0-stex) - 24.0*(1.0-colStreaks[x])
			mr, mg, mb := boneV*1.01, boneV*0.98, boneV*0.93

			r, g, b := mr, mg, mb
			if hasSub && subF > 0.001 {
				var sr, sg, sb float64
				if ap.customAccent {
					mod := 0.90 + 0.10*stex
					sr, sg, sb = ar*mod, ag*mod, ab*mod
				} else {
					sr = 242.0 - 18.0*(1.0-stex)
					sg = 146.0 + 24.0*stex
					sb = 134.0 + 22.0*stex
				}
				r = mr*mainF + sr*subF
				g = mg*mainF + sg*subF
				b = mb*mainF + sb*subF
			}

			bloodM := clampF(slashBlood[idx]*0.78+ta*0.55, 0, 0.85) * mainF
			r = r*(1.0-bloodM) + 154.0*bloodM
			g = g*(1.0-bloodM) + 24.0*bloodM
			b = b*(1.0-bloodM) + 20.0*bloodM

			di := x * 4
			fRow[di] = clampU8(r)
			fRow[di+1] = clampU8(g)
			fRow[di+2] = clampU8(b)
			fRow[di+3] = clampU8(fa * 255.0)
			fmRow[x] = clampU8(fa * 225.0)
			if hasSub {
				stRow[x] = clampU8(fa * subF * 235.0)
			}
		}
	}

	// 5. Seamless velvet dark isolation void behind subtitle + soft dark shadow + tight 1px subtitle shadow.
	shIm := image.NewNRGBA(image.Rect(0, 0, tw, th))
	if hasSub && subY1 > subY0 {
		subCY := 0.5 * float64(subY0+subY1)
		subCX := 0.5 * float64(subX0+subX1)
		subW := math.Max(20.0, float64(subX1-subX0))
		subH := math.Max(8.0, float64(subY1-subY0))
		rxVoid := subW*0.72 + 26.0*s
		ryVoid := subH*1.15 + 14.0*s
		for y := 0; y < th; y++ {
			dy := (float64(y) - subCY) / ryVoid
			dy2 := dy * dy
			row := shIm.Pix[y*shIm.Stride:]
			for x := 0; x < tw; x++ {
				dx := (float64(x) - subCX) / rxVoid
				vk := math.Exp(-(dx*dx + dy2) * 1.45)
				a := clampU8(vk * 255.0 * 0.88)
				if a == 0 {
					continue
				}
				di := x * 4
				row[di], row[di+1], row[di+2], row[di+3] = 5, 2, 3, a
			}
		}
	}

	shDark := alphaToNRGBA(s1316BlurAlphaFast(finalMask, math.Max(2.0, 5.2*s)), rgb{8, 2, 2}, 1.0)
	compositeOver(shIm, shDark, 0, max(1, int(math.Round(2.2*s))))

	if hasSub {
		subTight := alphaToNRGBA(s1316BlurAlphaFast(subTightMask, math.Max(0.8, 1.8*s)), rgb{4, 1, 1}, 1.0)
		compositeOver(shIm, subTight, 0, max(1, int(math.Round(1.0*s))))
	}
	compositeOver(shIm, fg, 0, 0)

	targetY := float64(H)*0.835 - (float64(ch)*0.5 + float64(padTop)) + ap.spec.offsetY*s*0.35
	minY := float64(H)*0.692 - float64(padTop)
	maxY := float64(H) - math.Max(4.0, math.Round(float64(H)*0.025)) - float64(padTop+ch)
	pasteY := clampF(targetY, minY, math.Max(minY, maxY))

	outLayer := image.NewNRGBA(image.Rect(0, 0, W, H))
	compositeOver(outLayer, shIm, int(math.Round(float64(W-tw)*0.5)), int(math.Round(pasteY)))
	return outLayer
}

func (ap *abyssPeekCover) compose(pic *image.NRGBA, mainOpen, pulse, progress, zoom float64) *image.NRGBA {
	W, H, s := ap.W, ap.H, ap.s
	waveR := 0.0
	if progress > 0 {
		waveR = s1316Lerp(0.25, 1.05, clampF(progress*1.4, 0, 1))
	}
	lidVis := clampF(1.0-mainOpen*0.78, 0.22, 1.0)
	ry := ap.eyeRYMax * math.Max(0.001, mainOpen)
	edgeFeather := math.Max(1.4, 2.8*s)
	rimDen := math.Max(10.0, 34.0*s)
	lidGlowW := math.Max(1.3, 2.6*s)
	slitYDen := math.Max(4.0, 16.0*s)
	lidGlowScale := 0.50 + 0.65*pulse
	useZoom := math.Abs(zoom-1.0) > 1e-4
	invZoom := 1.0 / math.Max(1e-4, zoom)

	out := image.NewNRGBA(image.Rect(0, 0, W, H))
	for y := 0; y < H; y++ {
		dy := float64(y) - ap.cy
		absDy := math.Abs(dy)
		var slitYTerm float64
		if pulse > 0.05 {
			t := dy / slitYDen
			slitYTerm = t * t
		}
		var syZoom float64
		if useZoom {
			syZoom = clampF(ap.cy+dy*invZoom, 0, float64(H-1))
		}
		rowOff := y * W
		oRow := out.Pix[y*out.Stride:]
		pRow := pic.Pix[y*pic.Stride:]

		for x := 0; x < W; x++ {
			idx := rowOff + x
			bi := idx * 3
			r := float64(ap.abyssRGB[bi])
			g := float64(ap.abyssRGB[bi+1])
			b := float64(ap.abyssRGB[bi+2])

			waveBoost := 0.0
			if pulse > 0.001 {
				dw := (float64(ap.radFromEye[idx]) - waveR) / 0.22
				waveBoost = math.Exp(-dw*dw) * pulse * 0.72
			}

			vh := float64(ap.veinHalo[idx]) * (0.36 + 0.42*pulse + waveBoost*0.4)
			vc := float64(ap.veinCore[idx]) * (0.64 + 0.36*pulse + waveBoost*0.75)
			lvh := float64(ap.lidVeinHalo[idx]) * lidVis * (0.24 + 0.32*pulse)
			lvc := float64(ap.lidVeinCore[idx]) * lidVis * (0.44 + 0.30*pulse + waveBoost*0.4)

			haloSum := vh + lvh
			coreSum := vc + lvc
			r += 118.0*haloSum + 176.0*coreSum
			g += 14.0*haloSum + 24.0*coreSum
			b += 12.0*haloSum + 20.0*coreSum

			if ap.insideX[x] {
				bound := ry * float64(ap.archArr[x])
				signedD := bound - absDy
				eyeMask := smoothstep(signedD / edgeFeather)
				if eyeMask > 0.001 {
					var pr, pg, pb float64
					if useZoom {
						sxZoom := clampF(ap.cx+(float64(x)-ap.cx)*invZoom, 0, float64(W-1))
						pr, pg, pb, _ = sampleBilinear(pic, sxZoom, syZoom)
					} else {
						pi := x * 4
						pr, pg, pb = float64(pRow[pi]), float64(pRow[pi+1]), float64(pRow[pi+2])
					}
					innerRim := math.Exp(-math.Pow(math.Max(0.0, signedD)/rimDen, 1.35))
					er := pr*(1.0-innerRim*0.52) + 115.0*(innerRim*0.34)
					eg := pg*(1.0-innerRim*0.52) + 22.0*(innerRim*0.34)
					eb := pb*(1.0-innerRim*0.52) + 18.0*(innerRim*0.34)
					r = r*(1.0-eyeMask) + er*eyeMask
					g = g*(1.0-eyeMask) + eg*eyeMask
					b = b*(1.0-eyeMask) + eb*eyeMask
				}
				dg := signedD / lidGlowW
				lg := math.Exp(-dg*dg) * lidGlowScale
				if lg > 0.002 {
					r += 204.0 * lg
					g += 52.0 * lg
					b += 40.0 * lg
				}
			}

			if pulse > 0.05 {
				nx := float64(ap.nxArr[x]) / 0.65
				sh := math.Exp(-(slitYTerm + nx*nx)) * pulse * 0.58
				r += 156.0 * sh
				g += 24.0 * sh
				b += 18.0 * sh
			}

			di := x * 4
			oRow[di] = clampU8(r)
			oRow[di+1] = clampU8(g)
			oRow[di+2] = clampU8(b)
			oRow[di+3] = 255
		}
	}

	compositeOver(out, ap.titleLayer, 0, 0)
	return out
}

func (ap *abyssPeekCover) frame(phase float64) *image.NRGBA {
	if ap.beatCount <= 1 || !ap.animated {
		ap.mu.Lock()
		cached, ok := ap.restCache[0]
		ap.mu.Unlock()
		if !ok {
			cached = ap.compose(ap.frames[0], 1.0, 0.0, 0.0, 1.0)
			ap.mu.Lock()
			ap.restCache[0] = cached
			ap.mu.Unlock()
		}
		return cloneNRGBA(cached)
	}

	current, following, progress := beats(phase, ap.beatCount, 0.54, func(v float64) float64 { return v })
	if progress <= 0.0 {
		ap.mu.Lock()
		cached, ok := ap.restCache[current]
		ap.mu.Unlock()
		if !ok {
			cached = ap.compose(ap.frames[current], 1.0, 0.0, 0.0, 1.0)
			ap.mu.Lock()
			ap.restCache[current] = cached
			ap.mu.Unlock()
		}
		return cloneNRGBA(cached)
	}

	if progress < 0.38 {
		p := easeInOutCubic(progress / 0.38)
		return ap.compose(ap.frames[current], s1316Lerp(1.0, 0.008, p), p*0.60, progress, 1.0)
	}
	if progress < 0.56 {
		p := (progress - 0.38) / 0.18
		return ap.compose(ap.frames[following], 0.008, 0.60+0.40*math.Sin(p*math.Pi), progress, 1.0)
	}
	p := easeOutCubic((progress - 0.56) / 0.44)
	op := clampF(s1316Lerp(0.008, 1.0, p)+0.044*math.Sin(p*math.Pi)*(1.0-p*0.5), 0.008, 1.05)
	zoom := 1.0
	if p < 0.96 {
		zoom = s1316Lerp(1.045, 1.0, p)
	}
	return ap.compose(ap.frames[following], op, (1.0-p)*0.60, progress, zoom)
}
