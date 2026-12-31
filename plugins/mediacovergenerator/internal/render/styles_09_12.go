package render

import (
	"image"
	"image/color"
	"math"
	"math/rand"
	"strings"

	xdraw "golang.org/x/image/draw"
)

// ---------------------------------------------------------------- Shared Poster Helpers (Styles 09-12)

func posterBeat(phase float64, count int, seconds float64) (current, following int, progress float64) {
	if count <= 1 {
		return 0, 0, 0
	}
	hold := clampF(1.0-seconds*float64(count)/12.0, 0.1, 0.9)
	p := math.Mod(phase, 1.0)
	if p < 0 {
		p += 1.0
	}
	pos := p * float64(count)
	idx := int(math.Floor(pos))
	current = idx % count
	following = (current + 1) % count
	local := pos - float64(idx)
	if local > hold && hold < 1.0 {
		progress = (local - hold) / (1.0 - hold)
	}
	return current, following, progress
}

func posterAspect(pic *pictureItem) float64 {
	src := pic.pick(2.0/3.0, false)
	if src.aspect < 0.9 {
		return src.aspect
	}
	return 2.0 / 3.0
}

func posterBoxSize(pic *pictureItem, maxH, maxW float64) (int, int) {
	asp := posterAspect(pic)
	w := math.Min(maxW, maxH*asp)
	return max(1, int(math.Round(w))), max(1, int(math.Round(w/asp)))
}

// fitPosterImage preserves full portrait posters with paper padding; crops landscape images cleanly.
func fitPosterImage(pic *pictureItem, w, h int, paper rgb) *image.NRGBA {
	w = max(1, w)
	h = max(1, h)
	src := pic.pick(2.0/3.0, false)
	if src.aspect >= 0.9 {
		return pic.cover(w, h)
	}
	ratio := math.Min(float64(w)/float64(max(1, src.w)), float64(h)/float64(max(1, src.h)))
	sw := max(1, min(w, int(math.Round(float64(src.w)*ratio))))
	sh := max(1, min(h, int(math.Round(float64(src.h)*ratio))))
	shown := scaleNRGBA(src.img, sw, sh, true)
	canvas := newNRGBA(w, h, paper.rgba(255))
	compositeOver(canvas, shown, (w-sw)/2, (h-sh)/2)
	return canvas
}

func boundedTitleLayout(c *coverBase, maxW, maxH float64, part string) *titleLayout {
	tl := newTitleLayout(c.title, c.subtitle, c.fonts, c.spec, c.s, maxW, part, 1.0)
	factor := 1.0
	for tl.height > maxH && factor > 0.05 {
		tl.close()
		factor *= 0.9
		tl = newTitleLayout(c.title, c.subtitle, c.fonts, c.spec, c.s, maxW, part, factor)
	}
	return tl
}

func scaleAlpha(src *image.Alpha, w, h int) *image.Alpha {
	w = max(1, w)
	h = max(1, h)
	if src.Bounds().Dx() == w && src.Bounds().Dy() == h && src.Bounds().Min == (image.Point{}) {
		out := image.NewAlpha(image.Rect(0, 0, w, h))
		copy(out.Pix, src.Pix)
		return out
	}
	dst := image.NewAlpha(image.Rect(0, 0, w, h))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

func fastBlurAlpha(src *image.Alpha, sigma float64) *image.Alpha {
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
		small := scaleAlpha(src, max(1, w/scale), max(1, h/scale))
		blurred := fastBlurAlpha(small, sigma/float64(scale))
		return scaleAlpha(blurred, w, h)
	}
	return gaussianBlurAlpha(src, sigma)
}

func autocontrastGray(src *image.NRGBA, cutoffPct float64) *image.Alpha {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	var hist [256]int
	for y := 0; y < h; y++ {
		sRow := src.Pix[y*src.Stride:]
		dRow := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			di := x * 4
			v := clampU8(0.299*float64(sRow[di]) + 0.587*float64(sRow[di+1]) + 0.114*float64(sRow[di+2]) + 0.5)
			dRow[x] = v
			hist[v]++
		}
	}
	total := w * h
	if total == 0 {
		return out
	}
	cut := int(float64(total) * cutoffPct / 100.0)
	lo := 0
	acc := 0
	for lo < 255 {
		acc += hist[lo]
		if acc > cut {
			break
		}
		lo++
	}
	hi := 255
	acc = 0
	for hi > 0 {
		acc += hist[hi]
		if acc > cut {
			break
		}
		hi--
	}
	if hi <= lo {
		return out
	}
	var lut [256]uint8
	scale := 255.0 / float64(hi-lo)
	for i := 0; i < 256; i++ {
		lut[i] = clampU8(math.Round(float64(i-lo) * scale))
	}
	for i, v := range out.Pix {
		out.Pix[i] = lut[v]
	}
	return out
}

func calmMaskField(w, h int, boxes []image.Rectangle, pad, blur float64) []float32 {
	out := make([]float32, w*h)
	if len(boxes) == 0 {
		return out
	}
	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	ip := int(math.Round(pad))
	for _, b := range boxes {
		x0 := max(0, b.Min.X-ip)
		y0 := max(0, b.Min.Y-ip)
		x1 := min(w, b.Max.X+ip)
		y1 := min(h, b.Max.Y+ip)
		for y := y0; y < y1; y++ {
			row := mask.Pix[y*mask.Stride:]
			for x := x0; x < x1; x++ {
				row[x] = 255
			}
		}
	}
	blurred := fastBlurAlpha(mask, math.Max(0.5, blur))
	for y := 0; y < h; y++ {
		bRow := blurred.Pix[y*blurred.Stride:]
		oRow := out[y*w:]
		for x := 0; x < w; x++ {
			oRow[x] = float32(bRow[x]) / 255.0
		}
	}
	return out
}

func dropShadowOver(dst, layer *image.NRGBA, ox, oy int, blur, alpha, dx, dy float64) {
	if layer == nil || alpha <= 0 {
		return
	}
	lw, lh := layer.Bounds().Dx(), layer.Bounds().Dy()
	pad := int(math.Ceil(blur*2.5)) + 1
	mask := image.NewAlpha(image.Rect(0, 0, lw+2*pad, lh+2*pad))
	la := extractAlpha(layer)
	pasteAlpha(mask, la, pad, pad)
	if blur > 0.3 {
		mask = fastBlurAlpha(mask, blur)
	}
	sh := alphaToNRGBA(mask, rgb{0, 0, 0}, alpha)
	compositeOver(dst, sh, ox-pad+int(math.Round(dx)), oy-pad+int(math.Round(dy)))
}

func putPosterOver(dst, poster *image.NRGBA, ox, oy int, blur, alpha, offsetY float64) {
	dropShadowOver(dst, poster, ox, oy, blur, alpha, 0, offsetY)
	compositeOver(dst, poster, ox, oy)
}

func gradientFillAlpha(mask *image.Alpha, left, right rgb) *image.NRGBA {
	w, h := mask.Bounds().Dx(), mask.Bounds().Dy()
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	denom := float64(max(1, w-1))
	cols := make([]rgb, w)
	for x := 0; x < w; x++ {
		cols[x] = mixRGB(left, right, float64(x)/denom)
	}
	for y := 0; y < h; y++ {
		mRow := mask.Pix[y*mask.Stride:]
		dRow := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			a := mRow[x]
			if a == 0 {
				continue
			}
			di := x * 4
			c := cols[x]
			dRow[di] = c.r
			dRow[di+1] = c.g
			dRow[di+2] = c.b
			dRow[di+3] = a
		}
	}
	return out
}

func rotateNRGBA90CW(src *image.NRGBA) *image.NRGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, sh, sw))
	for y := 0; y < sh; y++ {
		sRow := src.Pix[y*src.Stride:]
		dx := sh - 1 - y
		for x := 0; x < sw; x++ {
			si := x * 4
			di := x*dst.Stride + dx*4
			dst.Pix[di] = sRow[si]
			dst.Pix[di+1] = sRow[si+1]
			dst.Pix[di+2] = sRow[si+2]
			dst.Pix[di+3] = sRow[si+3]
		}
	}
	return dst
}

func rotateAlpha90CW(src *image.Alpha) *image.Alpha {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewAlpha(image.Rect(0, 0, sh, sw))
	for y := 0; y < sh; y++ {
		sRow := src.Pix[y*src.Stride:]
		dx := sh - 1 - y
		for x := 0; x < sw; x++ {
			dst.Pix[x*dst.Stride+dx] = sRow[x]
		}
	}
	return dst
}

func cropTightNRGBA(layer *image.NRGBA) (*image.NRGBA, int, int, bool) {
	box, ok := alphaTightBBox(extractAlpha(layer))
	if !ok {
		return nil, 0, 0, false
	}
	return cropSubNRGBA(layer, box.Min.X, box.Min.Y, box.Max.X, box.Max.Y), box.Min.X, box.Min.Y, true
}

func fillRectOver(dst *image.NRGBA, x0, y0, x1, y1 int, col color.NRGBA) {
	if col.A == 0 {
		return
	}
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	x0 = max(0, x0)
	y0 = max(0, y0)
	x1 = min(dw, x1)
	y1 = min(dh, y1)
	if x0 >= x1 || y0 >= y1 {
		return
	}
	sa := uint32(col.A)
	inv := 255 - sa
	for y := y0; y < y1; y++ {
		row := dst.Pix[y*dst.Stride:]
		for x := x0; x < x1; x++ {
			di := x * 4
			if sa >= 255 {
				row[di] = col.R
				row[di+1] = col.G
				row[di+2] = col.B
				row[di+3] = 255
				continue
			}
			da := uint32(row[di+3])
			outA := sa + (da*inv+127)/255
			if outA == 0 {
				continue
			}
			daTerm := (da * inv) / 255
			row[di] = uint8((uint32(col.R)*sa + uint32(row[di])*daTerm) / outA)
			row[di+1] = uint8((uint32(col.G)*sa + uint32(row[di+1])*daTerm) / outA)
			row[di+2] = uint8((uint32(col.B)*sa + uint32(row[di+2])*daTerm) / outA)
			row[di+3] = uint8(outA)
		}
	}
}

func strokeRectOver(dst *image.NRGBA, x0, y0, x1, y1, width int, col color.NRGBA) {
	if width < 1 {
		width = 1
	}
	fillRectOver(dst, x0, y0, x1, y0+width, col)
	fillRectOver(dst, x0, y1-width, x1, y1, col)
	fillRectOver(dst, x0, y0+width, x0+width, y1-width, col)
	fillRectOver(dst, x1-width, y0+width, x1, y1-width, col)
}

func drawRoundedRectOver(dst *image.NRGBA, x0, y0, x1, y1, radius float64, col color.NRGBA) {
	w := x1 - x0
	h := y1 - y0
	if w <= 0 || h <= 0 || col.A == 0 {
		return
	}
	r := math.Min(radius, math.Min(w, h)/2.0)
	cx, cy := (x0+x1)/2.0, (y0+y1)/2.0
	hx, hy := w/2.0, h/2.0
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	ix0 := max(0, int(math.Floor(x0))-1)
	iy0 := max(0, int(math.Floor(y0))-1)
	ix1 := min(dw, int(math.Ceil(x1))+1)
	iy1 := min(dh, int(math.Ceil(y1))+1)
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
			sa := uint32(clampU8(cov * baseA))
			if sa == 0 {
				continue
			}
			di := x * 4
			if sa >= 255 {
				row[di], row[di+1], row[di+2], row[di+3] = col.R, col.G, col.B, 255
				continue
			}
			inv := 255 - sa
			row[di] = uint8((uint32(col.R)*sa + uint32(row[di])*inv + 127) / 255)
			row[di+1] = uint8((uint32(col.G)*sa + uint32(row[di+1])*inv + 127) / 255)
			row[di+2] = uint8((uint32(col.B)*sa + uint32(row[di+2])*inv + 127) / 255)
			row[di+3] = 255
		}
	}
}

func motionStreakNRGBA(src *image.NRGBA, dx, dy float64, taps int) *image.NRGBA {
	if math.Hypot(dx, dy) < 1.5 || taps < 2 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	shifts := make([][2]int, taps)
	for t := 0; t < taps; t++ {
		ratio := float64(t)/float64(taps-1) - 0.5
		shifts[t] = [2]int{int(math.Round(dx * ratio)), int(math.Round(dy * ratio))}
	}
	invTaps := 1.0 / float64(taps)
	for y := 0; y < h; y++ {
		dRow := dst.Pix[y*dst.Stride:]
		for x := 0; x < w; x++ {
			var accR, accG, accB, accA float64
			for _, sh := range shifts {
				sx := x - sh[0]
				sy := y - sh[1]
				if sx < 0 || sx >= w || sy < 0 || sy >= h {
					continue
				}
				si := sy*src.Stride + sx*4
				a := float64(src.Pix[si+3]) / 255.0
				accR += float64(src.Pix[si]) * a
				accG += float64(src.Pix[si+1]) * a
				accB += float64(src.Pix[si+2]) * a
				accA += a
			}
			di := x * 4
			outA := accA * invTaps
			if outA > 1e-4 {
				inv := 1.0 / accA
				dRow[di] = clampU8(accR * inv)
				dRow[di+1] = clampU8(accG * inv)
				dRow[di+2] = clampU8(accB * inv)
				dRow[di+3] = clampU8(outA * 255.0)
			}
		}
	}
	return dst
}

func wallToothField(w, h int, seed int64, coarse, fine float64) []float32 {
	sw, sh := max(8, w/4), max(8, h/4)
	rng := rand.New(rand.NewSource(seed))
	fineBuf := make([]float64, sw*sh)
	for i := range fineBuf {
		fineBuf[i] = rng.NormFloat64() * fine
	}
	bw, bh := max(2, sw/10), max(2, sh/10)
	rawBroad := make([]float64, bw*bh)
	mn, mx := math.Inf(1), math.Inf(-1)
	for i := range rawBroad {
		v := rng.NormFloat64()
		rawBroad[i] = v
		if v < mn {
			mn = v
		}
		if v > mx {
			mx = v
		}
	}
	span := math.Max(1e-6, mx-mn)
	broadImg := image.NewAlpha(image.Rect(0, 0, bw, bh))
	for i, v := range rawBroad {
		broadImg.Pix[i] = clampU8((v - mn) / span * 255.0)
	}
	broadUp := scaleAlpha(broadImg, sw, sh)
	combined := image.NewAlpha(image.Rect(0, 0, sw, sh))
	for y := 0; y < sh; y++ {
		for x := 0; x < sw; x++ {
			bVal := float64(broadUp.Pix[y*broadUp.Stride+x])/255.0 - 0.5
			v := clampF(fineBuf[y*sw+x]+bVal*coarse, -1.0, 1.0)
			combined.Pix[y*combined.Stride+x] = clampU8((v + 1.0) * 127.5)
		}
	}
	full := scaleAlpha(combined, w, h)
	out := make([]float32, w*h)
	for y := 0; y < h; y++ {
		fRow := full.Pix[y*full.Stride:]
		oRow := out[y*w:]
		for x := 0; x < w; x++ {
			oRow[x] = float32(fRow[x])/127.5 - 1.0
		}
	}
	return out
}

func applyWallGrain(dst *image.NRGBA, field []float32, lightAmt, darkAmt float64) {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	for y := 0; y < h; y++ {
		row := dst.Pix[y*dst.Stride:]
		fRow := field[y*w:]
		for x := 0; x < w; x++ {
			fv := float64(fRow[x])
			di := x * 4
			if fv > 0 {
				a := clampF(fv*lightAmt, 0, 1)
				row[di] = clampU8(float64(row[di])*(1-a) + 255.0*a)
				row[di+1] = clampU8(float64(row[di+1])*(1-a) + 255.0*a)
				row[di+2] = clampU8(float64(row[di+2])*(1-a) + 255.0*a)
			} else if fv < 0 {
				a := clampF(-fv*darkAmt, 0, 1)
				inv := 1.0 - a
				row[di] = clampU8(float64(row[di]) * inv)
				row[di+1] = clampU8(float64(row[di+1]) * inv)
				row[di+2] = clampU8(float64(row[di+2]) * inv)
			}
		}
	}
}

// drawArchMask generates an anti-aliased arch mask (top rounded, bottom flat) via analytical SDF.
func drawArchMask(w, h int, left, top, boxW, boxH, archRatio float64) *image.Alpha {
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	if boxW <= 0 || boxH <= 0 {
		return out
	}
	r := math.Min(boxW*archRatio, math.Min(boxW/2.0, boxH))
	cx := left + boxW/2.0
	hx := boxW / 2.0
	bottom := top + boxH
	arcY := top + r

	ix0 := max(0, int(math.Floor(left))-1)
	iy0 := max(0, int(math.Floor(top))-1)
	ix1 := min(w, int(math.Ceil(left+boxW))+1)
	iy1 := min(h, int(math.Ceil(bottom))+1)

	for y := iy0; y < iy1; y++ {
		py := float64(y) + 0.5
		row := out.Pix[y*out.Stride:]
		for x := ix0; x < ix1; x++ {
			px := float64(x) + 0.5
			ax := math.Abs(px - cx)
			var d float64
			if py < arcY {
				dx := ax - (hx - r)
				dy := arcY - py
				if dx > 0 && dy > 0 {
					d = math.Hypot(dx, dy) - r
				} else {
					d = math.Max(ax-hx, top-py)
				}
			} else {
				d = math.Max(ax-hx, math.Max(top-py, py-bottom))
			}
			cov := clampF(0.5-d, 0, 1)
			if cov > 0 {
				row[x] = clampU8(cov*255.0 + 0.5)
			}
		}
	}
	return out
}

func subtractAlpha(a, b *image.Alpha) *image.Alpha {
	w, h := a.Bounds().Dx(), a.Bounds().Dy()
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		aRow := a.Pix[y*a.Stride:]
		bRow := b.Pix[y*b.Stride:]
		dRow := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			if aRow[x] > bRow[x] {
				dRow[x] = aRow[x] - bRow[x]
			}
		}
	}
	return out
}

// ================================================================ Style 09: 百叶 (Louver)

const louverSlats = 12

type louverCover struct {
	coverBase
	palettes []oklchPalette
	stills   []*image.NRGBA
}

func newLouverCover(base coverBase) *louverCover {
	c := &louverCover{coverBase: base}
	W, H, s := c.W, c.H, c.s
	count := max(1, len(c.pics))
	c.palettes = buildPosterPalettes(c.pics, count, c.customAccent, c.accent)

	// Precompute 1D lighting/slat profiles.
	slatX := make([]float64, W)
	wMixX := make([]float64, W)
	rightMixX := make([]float64, W)
	slatW := float64(W) / float64(louverSlats)
	for x := 0; x < W; x++ {
		u := 1.0 - float64(x)/float64(max(1, W))
		local := math.Mod(float64(x), slatW) / slatW
		slat := 1.0 + 0.11*(1.0-local)*(1.0-local) - 0.24*local*local*local
		scrim := 0.86 - 0.30*smoothstep((u-0.42)/0.50)
		slatX[x] = slat * scrim
		wMixX[x] = smoothstep((u - 0.50) / 0.30)
		rightMixX[x] = 0.18 * smoothstep((u-0.42)/0.50)
	}
	vertY := make([]float64, H)
	for y := 0; y < H; y++ {
		vertY[y] = 1.05 - 0.13*(float64(y)/float64(max(1, H)))
	}

	gap := max(1, int(math.Round(2.0*s)))
	lip := max(1, int(math.Round(1.5*s)))

	limit := count
	if !c.animated {
		limit = 1
	}
	c.stills = make([]*image.NRGBA, limit)

	for idx := 0; idx < limit; idx++ {
		pal := c.palettes[idx]
		rich := paletteAt(pal.hue, math.Max(pal.vivid, 0.72))
		settled := settledHue(rich.hue) != rich.hue
		rust := settled && settledHue(rich.hue) == 46.0

		lowShift, highShift, titleShift := 0.0, 0.0, 0.0
		if !c.customAccent {
			if !settled {
				lowShift = -22.0
				highShift = 26.0
				titleShift = 35.0
			} else if rust {
				highShift = -18.0
				titleShift = -24.0
			}
		}

		pic := c.pic(idx)
		pw, ph := posterBoxSize(pic, 860.0*s, 760.0*s)
		xPos := float64(W) - 170.0*s - float64(pw)
		yPos := (float64(H) - float64(ph)) / 2.0

		ruleW := max(2, int(math.Round(12.0*s)))
		ruleGap := 44.0 * s
		ruleX := 150.0 * s
		textLeft := ruleX + float64(ruleW) + ruleGap
		textRight := xPos - 110.0*s
		maxTextW := math.Max(20.0, textRight-textLeft)

		mainLayout := boundedTitleLayout(&c.coverBase, maxTextW, 510.0*s, "main")
		var subLayout *titleLayout
		if c.hasSub() {
			subLayout = boundedTitleLayout(&c.coverBase, maxTextW, 150.0*s, "sub")
		}
		textGap := 30.0 * s
		totalH := mainLayout.height
		if subLayout != nil {
			totalH += textGap + subLayout.height
		}
		top := (float64(H) - totalH) / 2.0

		titleLeft := rich.tone(0.93, 0.06, 0)
		titleRight := rich.tone(0.82, 0.15, titleShift)

		mainWhite := mainLayout.render(W, H, textLeft, top, "left", ghostWhite.rgba(255), ghostWhite.rgba(255), nil)
		colored := gradientFillAlpha(extractAlpha(mainWhite), titleLeft, titleRight)
		mainLayout.close()

		var boxes []image.Rectangle
		titleBox, hasTitle := alphaTightBBox(extractAlpha(colored))
		if hasTitle {
			boxes = append(boxes, titleBox)
		}

		var captionLayer *image.NRGBA
		var capBox image.Rectangle
		hasCap := false
		if subLayout != nil {
			subY := top + totalH - subLayout.height
			subFill := rich.tone(0.86, 0.12, 0).rgba(255)
			capPlain := subLayout.render(W, H, textLeft, subY, "left", subFill, subFill, nil)
			capBox, hasCap = alphaTightBBox(extractAlpha(capPlain))
			if hasCap {
				boxes = append(boxes, capBox)
			}
			sh := &textShadowSpec{
				col:    color.NRGBA{0, 0, 0, 150},
				radius: 22.0 * s,
				offset: 4.0 * s,
			}
			captionLayer = subLayout.render(W, H, textLeft, subY, "left", subFill, subFill, sh)
			subLayout.close()
		}

		var ruleImg *image.NRGBA
		ruleTop := 0
		if hasTitle {
			ruleTop = titleBox.Min.Y
			ruleBottom := titleBox.Max.Y
			if hasCap && capBox.Max.Y > ruleBottom {
				ruleBottom = capBox.Max.Y
			}
			ruleH := max(1, ruleBottom-ruleTop)
			rMask := image.NewAlpha(image.Rect(0, 0, ruleH, ruleW))
			for i := range rMask.Pix {
				rMask.Pix[i] = 255
			}
			ruleImg = rotateNRGBA90CW(gradientFillAlpha(rMask, titleLeft, titleRight))
			rx := int(math.Round(ruleX))
			boxes = append(boxes, image.Rect(rx, ruleTop, rx+ruleW, ruleTop+ruleH))
		}

		// Clean backdrop converted to tri-tone slatted wallpaper.
		bgSrc, _, _ := pic.framed(W, H, 0.5, true)
		gray := autocontrastGray(bgSrc, 1.0)
		sharp := fastBlurAlpha(gray, math.Max(0.5, 4.0*s))
		soft := fastBlurAlpha(gray, math.Max(1.0, 20.0*s))
		calm := calmMaskField(W, H, boxes, 60.0*s, 110.0*s)

		stop0 := rich.tone(0.15, 0.08, lowShift)
		stop1 := rich.tone(0.40, 0.19, 0)
		stop2 := rich.tone(0.74, 0.16, highShift)
		s0r, s0g, s0b := float64(stop0.r), float64(stop0.g), float64(stop0.b)
		s1r, s1g, s1b := float64(stop1.r), float64(stop1.g), float64(stop1.b)
		s2r, s2g, s2b := float64(stop2.r), float64(stop2.g), float64(stop2.b)

		// Pre-mark slat gap/lip columns.
		colMod := make([]int8, W) // -1 = gap, +1 = lip
		for strip := 1; strip < louverSlats; strip++ {
			sx := int(math.Round(float64(strip) * slatW))
			for x := max(0, sx-gap); x < min(W, sx); x++ {
				colMod[x] = -1
			}
			for x := max(0, sx); x < min(W, sx+lip); x++ {
				colMod[x] = 1
			}
		}

		glowCol := rich.tone(0.66, 0.15, 0)
		glowX := xPos + float64(pw)/2.0
		glowY := float64(H) / 2.0
		invGW := 1.0 / math.Max(1.0, float64(pw)*0.95)
		invGH := 1.0 / math.Max(1.0, float64(ph)*0.70)
		invW := 1.0 / float64(max(1, W))
		invH := 1.0 / float64(max(1, H))

		canvas := image.NewNRGBA(image.Rect(0, 0, W, H))
		for y := 0; y < H; y++ {
			yn := float64(y) * invH
			vy := vertY[y]
			dyG := (float64(y) - glowY) * invGH
			dyG2 := dyG * dyG
			shRow := sharp.Pix[y*sharp.Stride:]
			soRow := soft.Pix[y*soft.Stride:]
			cRow := calm[y*W:]
			dRow := canvas.Pix[y*canvas.Stride:]
			for x := 0; x < W; x++ {
				wm := wMixX[x]
				val := (float64(shRow[x])*(1.0-wm) + float64(soRow[x])*wm) / 255.0
				var r, g, b float64
				if val < 0.55 {
					t := clampF(val/0.55, 0, 1)
					r = s0r + (s1r-s0r)*t
					g = s0g + (s1g-s0g)*t
					b = s0b + (s1b-s0b)*t
				} else {
					t := clampF((val-0.55)/0.45, 0, 1)
					r = s1r + (s2r-s1r)*t
					g = s1g + (s2g-s1g)*t
					b = s1b + (s2b-s1b)*t
				}
				rm := rightMixX[x]
				r = r*(1.0-rm) + s0r*rm
				g = g*(1.0-rm) + s0g*rm
				b = b*(1.0-rm) + s0b*rm

				cm := 0.40 * float64(cRow[x])
				r = r*(1.0-cm) + s0r*cm
				g = g*(1.0-cm) + s0g*cm
				b = b*(1.0-cm) + s0b*cm

				lt := slatX[x] * vy
				r *= lt
				g *= lt
				b *= lt

				switch colMod[x] {
				case -1:
					r *= 0.5
					g *= 0.5
					b *= 0.5
				case 1:
					r = r*1.10 + 12.0
					g = g*1.10 + 12.0
					b = b*1.10 + 12.0
				}

				dBand := ((1.0 - float64(x)*invW) - 0.47) + (yn-0.5)*0.35
				band := 0.045 * math.Exp(-(dBand*dBand)/(0.16*0.16))
				r += (255.0 - r) * band
				g += (255.0 - g) * band
				b += (255.0 - b) * band

				r = clampF(r, 0, 255)
				g = clampF(g, 0, 255)
				b = clampF(b, 0, 255)

				// Behind-poster glow composite.
				dxG := (float64(x) - glowX) * invGW
				ga := 0.5 * math.Exp(-(dxG*dxG + dyG2))
				r = r*(1.0-ga) + float64(glowCol.r)*ga
				g = g*(1.0-ga) + float64(glowCol.g)*ga
				b = b*(1.0-ga) + float64(glowCol.b)*ga

				di := x * 4
				dRow[di] = clampU8(r)
				dRow[di+1] = clampU8(g)
				dRow[di+2] = clampU8(b)
				dRow[di+3] = 255
			}
		}

		poster := fitPosterImage(pic, pw, ph, pal.block)
		strokeRectOver(poster, 0, 0, pw, ph, max(1, int(math.Round(2.0*s))), ghostWhite.rgba(70))
		px, py := int(math.Round(xPos)), int(math.Round(yPos))
		dropShadowOver(canvas, poster, px, py, 9.0*s, 0.50, 0, 6.0*s)
		putPosterOver(canvas, poster, px, py, 46.0*s, 0.55, 26.0*s)

		dropShadowOver(canvas, colored, 0, 0, 22.0*s, 0.60, 4.0*s, 4.0*s)
		compositeOver(canvas, colored, 0, 0)
		if ruleImg != nil {
			rx := int(math.Round(ruleX))
			dropShadowOver(canvas, ruleImg, rx, ruleTop, 14.0*s, 0.50, 3.0*s, 3.0*s)
			compositeOver(canvas, ruleImg, rx, ruleTop)
		}
		if captionLayer != nil {
			compositeOver(canvas, captionLayer, 0, 0)
		}
		c.stills[idx] = canvas
	}
	return c
}

func (c *louverCover) frame(phase float64) *image.NRGBA {
	n := len(c.stills)
	if n <= 1 {
		return c.stills[0]
	}
	current, following, progress := posterBeat(phase, n, 1.25)
	if progress <= 0 {
		return c.stills[current]
	}
	if progress >= 1.0-1e-7 {
		return c.stills[following]
	}

	bg := c.palettes[current].tone(0.12, 0.05, 0)
	canvas := newNRGBA(c.W, c.H, bg.rgba(255))
	slatW := float64(c.W) / float64(louverSlats)

	for i := 0; i < louverSlats; i++ {
		left := int(math.Round(float64(i) * slatW))
		right := int(math.Round(float64(i+1) * slatW))
		if right <= left {
			continue
		}
		local := clampF((progress*1.1-float64(i)*0.65/float64(louverSlats-1))/0.45, 0, 1)
		if local <= 0 || local >= 1 {
			src := c.stills[current]
			if local >= 1 {
				src = c.stills[following]
			}
			strip := cropSubNRGBA(src, left, 0, right, c.H)
			compositeOver(canvas, strip, left, 0)
			continue
		}
		theta := math.Pi * easeInOutCubic(local)
		width := float64(right-left) * math.Abs(math.Cos(theta))
		if width < 0.4 {
			continue
		}
		front := theta < math.Pi/2.0
		src := c.stills[following]
		if front {
			src = c.stills[current]
		}
		strip := cropSubNRGBA(src, left, 0, right, c.H)
		var brightness float64
		if front {
			sinT := math.Sin(theta)
			brightness = 1.0 + 0.36*math.Sin(2.0*theta) - 0.35*sinT*sinT
		} else {
			brightness = 1.0 - 0.42*math.Sin(theta) + 0.10*math.Sin(2.0*(theta-math.Pi/2.0))
		}
		center := float64(left+right) / 2.0
		ext := float64(c.H) * 0.02 * math.Sin(theta)
		var quad [4]pointF
		if front {
			quad = [4]pointF{
				{center - width/2.0, -ext},
				{center + width/2.0, 0},
				{center + width/2.0, float64(c.H)},
				{center - width/2.0, float64(c.H) + ext},
			}
		} else {
			quad = [4]pointF{
				{center - width/2.0, 0},
				{center + width/2.0, -ext},
				{center + width/2.0, float64(c.H) + ext},
				{center - width/2.0, float64(c.H)},
			}
		}
		warpOnto(canvas, strip, quad, brightness)
	}
	return canvas
}

// ================================================================ Style 10: 对开 (Split / Diptych)

const (
	splitHueGap   = 50.0
	splitParallax = 0.28
	splitLightLo  = 65.0
	splitLightHi  = 135.0
)

type placedLayer struct {
	img *image.NRGBA
	x   float64
	y   float64
}

type splitCover struct {
	coverBase
	count   int
	leftW   int
	panelW  int
	textX   float64
	dotsY   float64
	hues    []float64
	vivids  []float64
	light   []bool
	calm    []float32 // panelW x H
	posters []*image.NRGBA
	panels  []*image.NRGBA
	lines   [][]placedLayer
	slabs   []*image.NRGBA
	stills  []*image.NRGBA
}

func newSplitCover(base coverBase) *splitCover {
	d := &splitCover{
		coverBase: base,
		count:     max(1, len(base.pics)),
	}
	W, H, s := d.W, d.H, d.s
	d.leftW = max(1, min(W-2, int(math.Round(float64(H)*2.0/3.0))))
	d.panelW = max(1, W-d.leftW)

	d.chooseHues()
	d.light = make([]bool, d.count)
	for i, h := range d.hues {
		nh := normHue(h)
		d.light[i] = nh >= splitLightLo && nh < splitLightHi
	}

	d.textX = float64(d.leftW) + 132.0*s
	textW := math.Max(20.0, float64(W)-d.textX-120.0*s)
	mainLayout := boundedTitleLayout(&d.coverBase, textW, 540.0*s, "main")
	defer mainLayout.close()
	var subLayout *titleLayout
	if d.hasSub() {
		subLayout = boundedTitleLayout(&d.coverBase, textW, 170.0*s, "sub")
		defer subLayout.close()
	}

	barH := max(2, int(math.Round(10.0*s)))
	barW := max(4, int(math.Round(92.0*s)))
	barGap := 52.0 * s
	subGap := 0.0
	subH := 0.0
	if subLayout != nil {
		subGap = d.spec.spacing * s
		subH = subLayout.height
	}
	totalH := float64(barH) + barGap + mainLayout.height + subGap + subH
	top := (float64(H)-totalH)/2.0 - 18.0*s
	d.dotsY = float64(H) - 118.0*s

	barX, barTop := int(math.Round(d.textX)), int(math.Round(top))
	boxes := []image.Rectangle{image.Rect(barX, barTop, barX+barW, barTop+barH)}
	titleProbe := mainLayout.render(W, H, d.textX, top+float64(barH)+barGap, "left", ghostWhite.rgba(255), ghostWhite.rgba(255), nil)
	if tb, ok := alphaTightBBox(extractAlpha(titleProbe)); ok {
		boxes = append(boxes, tb)
	}
	if subLayout != nil {
		subProbe := subLayout.render(W, H, d.textX, top+float64(barH)+barGap+mainLayout.height+subGap, "left", ghostWhite.rgba(255), ghostWhite.rgba(255), nil)
		if sb, ok := alphaTightBBox(extractAlpha(subProbe)); ok {
			boxes = append(boxes, sb)
		}
	}
	fullCalm := calmMaskField(W, H, boxes, 70.0*s, 90.0*s)
	d.calm = make([]float32, d.panelW*H)
	for y := 0; y < H; y++ {
		copy(d.calm[y*d.panelW:(y+1)*d.panelW], fullCalm[y*W+d.leftW:y*W+d.leftW+d.panelW])
	}

	limit := d.count
	if !d.animated {
		limit = 1
	}
	d.posters = make([]*image.NRGBA, limit)
	d.panels = make([]*image.NRGBA, limit)
	d.lines = make([][]placedLayer, limit)
	d.slabs = make([]*image.NRGBA, limit)
	d.stills = make([]*image.NRGBA, limit)

	barMask := image.NewAlpha(image.Rect(0, 0, barW, barH))
	for i := range barMask.Pix {
		barMask.Pix[i] = 255
	}
	edgeW := max(1, int(math.Round(2.0*s)))

	for idx := 0; idx < limit; idx++ {
		poster, _, _ := d.pic(idx).framed(d.leftW, H, 0.5, false)
		for y := 0; y < H; y++ {
			row := poster.Pix[y*poster.Stride:]
			for x := max(0, d.leftW-edgeW); x < d.leftW; x++ {
				di := x * 4
				row[di] = clampU8(float64(row[di])*0.82 + 255.0*0.18)
				row[di+1] = clampU8(float64(row[di+1])*0.82 + 255.0*0.18)
				row[di+2] = clampU8(float64(row[di+2])*0.82 + 255.0*0.18)
			}
		}
		d.posters[idx] = poster
		d.panels[idx] = d.renderPanel(idx)

		isLight := d.light[idx]
		var barL, barR rgb
		if isLight {
			barL = d.tone(idx, 0.42, 0.14, 0)
			barR = d.tone(idx, 0.55, 0.18, 28)
		} else {
			barL = d.tone(idx, 0.93, 0.08, 0)
			barR = d.tone(idx, 0.80, 0.16, 28)
		}
		bar := gradientFillAlpha(barMask, barL, barR)
		lines := []placedLayer{{img: bar, x: d.textX, y: top}}

		mainCol := d.tone(idx, 0.975, 0.022, 0)
		if isLight {
			mainCol = d.tone(idx, 0.25, 0.05, 0)
		}
		tLayer := mainLayout.render(W, H, d.textX, top+float64(barH)+barGap, "left", mainCol.rgba(255), mainCol.rgba(255), nil)
		if tCrop, tx, ty, ok := cropTightNRGBA(tLayer); ok {
			lines = append(lines, placedLayer{img: tCrop, x: float64(tx), y: float64(ty)})
		}
		if subLayout != nil {
			subCol := d.tone(idx, 0.86, 0.10, 20)
			if isLight {
				subCol = d.tone(idx, 0.40, 0.09, 20)
			}
			sLayer := subLayout.render(W, H, d.textX, top+float64(barH)+barGap+mainLayout.height+subGap, "left", subCol.rgba(255), subCol.rgba(255), nil)
			if sCrop, sx, sy, ok := cropTightNRGBA(sLayer); ok {
				lines = append(lines, placedLayer{img: sCrop, x: float64(sx), y: float64(sy)})
			}
		}
		d.lines[idx] = lines
		d.slabs[idx] = d.renderSlab(idx, 0)

		still := image.NewNRGBA(image.Rect(0, 0, W, H))
		compositeOver(still, d.posters[idx], 0, 0)
		compositeOver(still, d.slabs[idx], d.leftW, 0)
		d.stills[idx] = still
	}
	return d
}

func (d *splitCover) chooseHues() {
	d.hues = make([]float64, d.count)
	d.vivids = make([]float64, d.count)
	if d.customAccent {
		hh, ss, _ := rgbToHSV(d.accent)
		pal := paletteFromHueSat(hh, ss, true)
		for i := 0; i < d.count; i++ {
			d.hues[i] = pal.hue
			d.vivids[i] = 0.85
		}
		return
	}

	peaks := make([][]huePeak, d.count)
	for i := 0; i < d.count; i++ {
		peaks[i] = posterHuePeaks(d.pic(i).pick(2.0/3.0, false).img, 3)
		if len(peaks[i]) > 0 {
			d.vivids[i] = clampF((peaks[i][0].sat-0.12)/0.5, 0.72, 1.0)
		} else {
			d.vivids[i] = 0.80
		}
	}

	for i, opts := range peaks {
		var avoid []float64
		if i > 0 {
			avoid = append(avoid, d.hues[i-1])
		}
		if i == d.count-1 && d.count >= 3 {
			avoid = append(avoid, d.hues[0])
		}
		farEnough := func(h float64) bool {
			for _, a := range avoid {
				if hueDistance(h, a) < splitHueGap {
					return false
				}
			}
			return true
		}
		found := false
		for _, pk := range opts {
			if farEnough(pk.hue) {
				d.hues[i] = pk.hue
				found = true
				break
			}
		}
		if found {
			continue
		}
		want := 250.0
		if len(opts) > 0 {
			want = opts[0].hue
		} else if i > 0 {
			want = normHue(d.hues[i-1] + 150.0)
		}
		lightBefore := i > 0 && d.hues[i-1] >= splitLightLo && d.hues[i-1] < splitLightHi
		bestH := want
		bestScore := math.Inf(1)
		for step := 0; step < 360; step += 5 {
			cand := normHue(want + float64(step))
			if !farEnough(cand) {
				continue
			}
			score := hueDistance(cand, want)
			if lightBefore && cand >= splitLightLo && cand < splitLightHi {
				score += 30.0
			}
			if score < bestScore {
				bestScore = score
				bestH = cand
			}
		}
		d.hues[i] = bestH
	}
}

func (d *splitCover) tone(idx int, lightness, chroma, shift float64) rgb {
	i := idx % d.count
	return oklchToRGB(lightness, chroma*d.vivids[i], normHue(d.hues[i]+shift))
}

func (d *splitCover) renderPanel(idx int) *image.NRGBA {
	s, w, h := d.s, d.panelW, d.H
	pic := d.pic(idx)
	raw, _, _ := pic.framed(w, h, 0.5, true)
	isClean := pic.pick(float64(w)/float64(max(1, h)), true).aspect > 1.15
	blurR := 18.0 * s
	if isClean {
		blurR = 3.5 * s
	}
	gray := fastBlurAlpha(autocontrastGray(raw, 1.0), math.Max(0.6, blurR))

	var sum float64
	for y := 0; y < h; y++ {
		gRow := gray.Pix[y*gray.Stride:]
		for x := 0; x < w; x++ {
			sum += float64(gRow[x])
		}
	}
	mean := sum / float64(max(1, w*h)) / 255.0

	hue := normHue(d.hues[idx%d.count])
	vivid := d.vivids[idx%d.count]
	isLight := d.light[idx%d.count]
	isWarm := !isLight && hue >= 25.0 && hue < 65.0
	if isWarm && vivid < 0.9 {
		vivid = 0.9
	}

	seam := 0.50
	baseAmt := 0.50
	if isLight {
		seam = 0.24
		baseAmt = 0.26
	}

	// Precompute 1D x factors (seam shadow and horizontal smoothstep ramp).
	seamMul := make([]float64, w)
	xRamp := make([]float64, w)
	invW := 1.0 / float64(max(1, w))
	invH := 1.0 / float64(max(1, h))
	d1 := math.Max(1.0, 9.0*s)
	d2 := math.Max(1.0, 64.0*s)
	for x := 0; x < w; x++ {
		px := float64(x)
		xn := px * invW
		seamMul[x] = 1.0 - seam*(0.55*math.Exp(-px/d1)+0.45*math.Exp(-px/d2))
		xRamp[x] = 0.55 + 0.45*smoothstep((xn-0.15)/0.60)
	}

	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		yn := float64(y) * invH
		dy := yn - 0.30
		dyTerm := (dy * dy) / 0.14
		gRow := gray.Pix[y*gray.Stride:]
		cRow := d.calm[y*w:]
		dRow := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			xn := float64(x) * invW
			dx := xn - 0.18
			baseVal := clampF(0.76-0.46*yn-0.22*xn+0.10*math.Exp(-((dx*dx)/0.10+dyTerm)), 0, 1)
			amt := baseAmt * (1.0 - 0.8*float64(cRow[x])) * xRamp[x]
			lum := clampF(baseVal+amt*(float64(gRow[x])/255.0-mean), 0, 1)

			var L, C float64
			if isLight {
				L = 0.83 + 0.11*lum
				C = (0.115 + 0.07*lum) * vivid
			} else if isWarm {
				L = 0.34 + 0.27*lum
				C = (0.085 + 0.09*lum) * vivid
			} else {
				L = 0.22 + 0.31*lum
				C = (0.07 + 0.10*lum) * vivid
			}
			rf, gf, bf := oklchToRGBFloat(L, C, hue+(lum-0.5)*24.0)
			sm := seamMul[x]
			di := x * 4
			dRow[di] = clampU8(rf * sm)
			dRow[di+1] = clampU8(gf * sm)
			dRow[di+2] = clampU8(bf * sm)
			dRow[di+3] = 255
		}
	}
	return out
}

func (d *splitCover) renderSlab(idx int, lag float64) *image.NRGBA {
	s := d.s
	slab := cloneNRGBA(d.panels[idx])
	lines := d.lines[idx]
	for n, ln := range lines {
		delay := lag * float64(120+80*(len(lines)-1-n)) * s
		compositeOver(slab, ln.img, int(math.Round(ln.x))-d.leftW, int(math.Round(ln.y+delay)))
	}
	if d.count > 1 {
		shortW, longW, gap := 34.0*s, 104.0*s, 14.0*s
		dotH := math.Max(2.0, math.Round(5.0*s))
		maxDotsW := math.Max(80.0*s, float64(d.W)-d.textX-100.0*s)
		totalDotsW := float64(d.count-1)*shortW + longW + float64(d.count-1)*gap
		if totalDotsW > maxDotsW && totalDotsW > 0 {
			sc := maxDotsW / totalDotsW
			shortW *= sc
			longW *= sc
			gap *= sc
		}
		pen := d.textX - float64(d.leftW)
		grow := 1.0 - lag
		isLight := d.light[idx]
		for n := 0; n < d.count; n++ {
			lit := 0.0
			if n == idx {
				lit = grow
			}
			w := shortW + (longW-shortW)*lit
			var col rgb
			if isLight {
				col = d.tone(idx, 0.68-0.40*lit, 0.04+0.05*lit, 0)
			} else {
				col = d.tone(idx, 0.60+0.36*lit, 0.05+0.07*lit, 0)
			}
			drawRoundedRectOver(slab, pen, d.dotsY, pen+w, d.dotsY+dotH, dotH/2.0, col.rgba(255))
			pen += w + gap
		}
	}
	return slab
}

func (d *splitCover) frame(phase float64) *image.NRGBA {
	n := len(d.stills)
	if n <= 1 {
		return d.stills[0]
	}
	current, following, progress := posterBeat(phase, n, 1.45)
	if progress <= 0 {
		return d.stills[current]
	}
	if progress >= 1.0-1e-7 {
		return d.stills[following]
	}

	s, H, L, P := d.s, d.H, d.leftW, d.panelW
	canvas := newNRGBA(d.W, H, color.NRGBA{0, 0, 0, 255})
	shadowH := max(1, int(math.Round(80.0*s)))

	// Left: next poster wipes down from top, pushing and darkening old poster.
	a := easeInOutCubic(clampF(progress/0.8, 0, 1))
	drop := int(math.Round(float64(H) * splitParallax * a))
	if H-drop > 0 {
		oldSlice := adjustBrightness(cropSubNRGBA(d.posters[current], 0, 0, L, H-drop), 1.0-0.6*a)
		compositeOver(canvas, oldSlice, 0, drop)
	}
	edge := int(math.Round(float64(H) * a))
	if edge > 0 {
		for y := 0; y < shadowH; y++ {
			cy := edge + y
			if cy >= H {
				break
			}
			al := 0.6 * (1.0 - float64(y)/float64(max(1, shadowH-1)))
			fillRectOver(canvas, 0, cy, L, cy+1, color.NRGBA{0, 0, 0, clampU8(al * 255.0)})
		}
		layer := cropSubNRGBA(d.posters[following], 0, H-edge, L, H)
		vel := float64(H) * (easeInOutCubic(clampF((progress+1.0/30.0)/0.8, 0, 1)) - a)
		layer = motionStreakNRGBA(layer, 0, math.Min(vel*0.22, 34.0*s), 5)
		compositeOver(canvas, layer, 0, 0)
		if edge < H-1 {
			drawHLine(canvas, 0, L, edge-1, max(1, int(math.Round(1.5*s))), color.NRGBA{255, 255, 255, 86})
		}
	}

	// Right: next color slab rises from bottom, lifting and darkening old slab.
	b := easeInOutCubic(clampF((progress-0.12)/0.8, 0, 1))
	lift := int(math.Round(float64(H) * splitParallax * b))
	if lift < H {
		oldSlab := adjustBrightness(cropSubNRGBA(d.slabs[current], 0, lift, P, H), 1.0-0.55*b)
		compositeOver(canvas, oldSlab, L, 0)
	}
	top := int(math.Round(float64(H) * (1.0 - b)))
	if top < H {
		for y := 0; y < shadowH; y++ {
			cy := top - shadowH + y
			if cy < 0 || cy >= H {
				continue
			}
			al := 0.6 * (float64(y) / float64(max(1, shadowH-1)))
			fillRectOver(canvas, L, cy, L+P, cy+1, color.NRGBA{0, 0, 0, clampU8(al * 255.0)})
		}
		lag := 1.0 - easeOutCubic(clampF((progress-0.3)/0.7, 0, 1))
		var slab *image.NRGBA
		if lag <= 0 {
			slab = d.slabs[following]
		} else {
			slab = d.renderSlab(following, lag)
		}
		compositeOver(canvas, cropSubNRGBA(slab, 0, 0, P, H-top), L, top)
	}
	return canvas
}

// ================================================================ Style 11: 月洞 (MoonGate)

const (
	moonMatte   = 13.0
	moonPosterH = 0.885
	moonPosterW = 0.43
	moonArch    = 0.44
	moonBeats   = 5
)

type moonGateCover struct {
	coverBase
	beatCount int
	sheetH    float64
	clip      *image.Alpha
	walls     []*image.NRGBA
	sheets    []*image.NRGBA
	lips      []*image.NRGBA
	blocks    []*image.NRGBA
}

type suzhouRelief struct {
	recess  []float32
	relief  []float32
	lit     []float32
	shade   []float32
	cast    []float32
	contact []float32
}

func distPointSeg(px, py, x0, y0, x1, y1 float64) float64 {
	dx, dy := x1-x0, y1-y0
	l2 := dx*dx + dy*dy
	if l2 <= 1e-12 {
		return math.Hypot(px-x0, py-y0)
	}
	t := clampF(((px-x0)*dx+(py-y0)*dy)/l2, 0, 1)
	return math.Hypot(px-(x0+t*dx), py-(y0+t*dy))
}

func buildSuzhouWindowRelief(W, H int, s, titleEndX, titleY0, titleY1 float64) suzhouRelief {
	xOff := max(0, int(float64(W)*0.42))
	bw, bh := W-xOff, H

	cxW := math.Max(float64(W)*0.916, math.Min(float64(W)*0.968, titleEndX+float64(W)*0.205))
	widePush := math.Min(float64(H)*0.105, math.Max(0, (titleEndX-float64(W)*0.775)*0.95))
	cyW := float64(H)*0.756 + widePush
	R := float64(H) * 0.306
	R2 := R * 0.865

	cx := cxW - float64(xOff)
	cy := cyW
	bar := math.Max(1.5, 13.0*s)
	thin := math.Max(1.2, 7.4*s)
	fine := math.Max(1.0, 5.6*s)
	diagW := math.Max(0.9, fine*0.88)
	bossR := R2 * 0.138
	innerBossR := bossR * 0.52
	innerBossW := math.Max(0.8, 2.5*s)
	lr := R2 * 0.54
	lobeR := lr * 0.625
	lobeOff := lr * 0.57

	hAlpha := image.NewAlpha(image.Rect(0, 0, bw, bh))
	circAlpha := image.NewAlpha(image.Rect(0, 0, bw, bh))
	silAlpha := image.NewAlpha(image.Rect(0, 0, bw, bh))

	lobeCenters := [4][2]float64{
		{cx, cy - lobeOff},
		{cx, cy + lobeOff},
		{cx - lobeOff, cy},
		{cx + lobeOff, cy},
	}

	ringCov := func(dist, rad, stroke float64) float64 {
		half := stroke * 0.5
		return clampF(0.5-(math.Abs(dist-rad)-half), 0, 1)
	}
	lineCov := func(d, stroke float64) float64 {
		return clampF(0.5-(d-stroke*0.5), 0, 1)
	}

	for y := 0; y < bh; y++ {
		py := float64(y) + 0.5
		hRow := hAlpha.Pix[y*hAlpha.Stride:]
		cRow := circAlpha.Pix[y*circAlpha.Stride:]
		sRow := silAlpha.Pix[y*silAlpha.Stride:]
		for x := 0; x < bw; x++ {
			px := float64(x) + 0.5
			dist := math.Hypot(px-cx, py-cy)
			if dist > R+bar+4.0 {
				continue
			}

			// Outer & inner main rings.
			hv := 0.0
			if c := ringCov(dist, R-bar*0.5, bar); c > 0 {
				hv = math.Max(hv, 248.0*c)
			}
			if c := ringCov(dist, R2-thin*0.5, thin); c > 0 {
				hv = math.Max(hv, 202.0*c)
			}

			// Inner window opening mask.
			inCirc := clampF(0.5-(dist-R2), 0, 1)
			cRow[x] = clampU8(inCirc * 255.0)
			if inCirc > 0 {
				lv := 0.0
				// Horizontal, vertical & diagonal lattice bars.
				if c := lineCov(math.Abs(py-cy), fine); c > 0 {
					lv = math.Max(lv, 178.0*c)
				}
				if c := lineCov(math.Abs(px-cx), fine); c > 0 {
					lv = math.Max(lv, 178.0*c)
				}
				d1 := distPointSeg(px, py, cx-R2, cy-R2, cx+R2, cy+R2)
				if c := lineCov(d1, diagW); c > 0 {
					lv = math.Max(lv, 162.0*c)
				}
				d2 := distPointSeg(px, py, cx-R2, cy+R2, cx+R2, cy-R2)
				if c := lineCov(d2, diagW); c > 0 {
					lv = math.Max(lv, 162.0*c)
				}
				// 4-lobe begonia arcs.
				for _, lc := range lobeCenters {
					ld := math.Hypot(px-lc[0], py-lc[1])
					if c := ringCov(ld, lobeR-thin*0.5, thin); c > 0 {
						lv = math.Max(lv, 232.0*c)
					}
				}
				// Central circular boss + engraved inner groove.
				if c := clampF(0.5-(dist-bossR), 0, 1); c > 0 {
					lv = math.Max(lv, 236.0*c)
				}
				if c := ringCov(dist, innerBossR, innerBossW); c > 0 {
					lv = lv*(1.0-c) + 150.0*c
				}
				hv = math.Max(hv, lv*inCirc)
			}

			u := clampU8(hv)
			hRow[x] = u
			if hv > 18.0 {
				sRow[x] = 255
			}
		}
	}

	recessBlur := fastBlurAlpha(circAlpha, math.Max(0.8, 2.2*s))
	silSoft := fastBlurAlpha(silAlpha, math.Max(0.7, 1.15*s))
	b1 := fastBlurAlpha(hAlpha, math.Max(0.8, 2.5*s))
	b2 := fastBlurAlpha(hAlpha, math.Max(1.4, 5.6*s))

	relief := make([]float32, W*H)
	sil := make([]float32, W*H)
	recess := make([]float32, W*H)

	padX := math.Max(18.0, 40.0*s)
	padY := math.Max(12.0, 28.0*s)
	fadeX := math.Max(1.0, 46.0*s)
	for y := 0; y < H; y++ {
		fy := float64(y)
		inTY := clampF(math.Min((fy-(titleY0-padY))/padY, ((titleY1+padY)-fy)/padY), 0, 1)
		b1Row := b1.Pix[y*b1.Stride:]
		b2Row := b2.Pix[y*b2.Stride:]
		ssRow := silSoft.Pix[y*silSoft.Stride:]
		rcRow := recessBlur.Pix[y*recessBlur.Stride:]
		off := y * W
		for x := xOff; x < W; x++ {
			bx := x - xOff
			leftT := clampF(((titleEndX+padX)-float64(x))/fadeX, 0, 1)
			atten := 1.0 - 0.95*(inTY*leftT)
			sv := float64(ssRow[bx]) / 255.0
			rv := clampF((0.64*float64(b1Row[bx])+0.36*float64(b2Row[bx]))/255.0*sv, 0, 1)
			recV := (float64(rcRow[bx]) / 255.0) * clampF(1.0-sv*0.85, 0, 1)

			relief[off+x] = float32(rv * atten)
			sil[off+x] = float32(sv * atten)
			recess[off+x] = float32(recV * atten)
		}
	}

	// 2D normal lighting matching top-left gallery light L = (-0.72, -0.69).
	lit := make([]float32, W*H)
	shade := make([]float32, W*H)
	gain := 11.2 * clampF(math.Pow(float64(H)/540.0, 0.55), 0.38, 1.35)
	for y := 1; y < H-1; y++ {
		off := y * W
		for x := max(1, xOff); x < W-1; x++ {
			gx := (float64(relief[off+x+1]) - float64(relief[off+x-1])) * 0.5
			gy := (float64(relief[off+W+x]) - float64(relief[off-W+x])) * 0.5
			slope := math.Tanh(-(gx*0.72 + gy*0.69) * gain)
			if slope > 0 {
				lit[off+x] = float32(slope)
			} else if slope < 0 {
				shade[off+x] = float32(-slope)
			}
		}
	}

	// Shifted soft cast shadow & tight contact shadow on right sub-region.
	silFull := image.NewAlpha(image.Rect(0, 0, bw, bh))
	for y := 0; y < H; y++ {
		row := silFull.Pix[y*silFull.Stride:]
		off := y * W
		for x := 0; x < bw; x++ {
			row[x] = clampU8(float64(sil[off+xOff+x]) * 255.0)
		}
	}
	castBlur := fastBlurAlpha(silFull, math.Max(1.8, 7.0*s))
	contactBlur := fastBlurAlpha(silFull, math.Max(0.8, 2.0*s))
	cDx, cDy := max(1, int(math.Round(4.0*s))), max(1, int(math.Round(5.6*s)))
	tDx, tDy := max(1, int(math.Round(1.6*s))), max(1, int(math.Round(2.2*s)))

	cast := make([]float32, W*H)
	contact := make([]float32, W*H)
	for y := 0; y < H; y++ {
		off := y * W
		for x := 0; x < bw; x++ {
			sv := float64(sil[off+xOff+x])
			if sx, sy := x-cDx, y-cDy; sx >= 0 && sy >= 0 {
				cv := float64(castBlur.Pix[sy*castBlur.Stride+sx]) / 255.0
				cast[off+xOff+x] = float32(cv * clampF(1.0-sv*0.92, 0, 1))
			}
			if sx, sy := x-tDx, y-tDy; sx >= 0 && sy >= 0 {
				tv := float64(contactBlur.Pix[sy*contactBlur.Stride+sx]) / 255.0
				contact[off+xOff+x] = float32(tv * clampF(1.0-sv*0.85, 0, 1))
			}
		}
	}

	return suzhouRelief{
		recess:  recess,
		relief:  relief,
		lit:     lit,
		shade:   shade,
		cast:    cast,
		contact: contact,
	}
}

func newMoonGateCover(base coverBase) *moonGateCover {
	m := &moonGateCover{
		coverBase: base,
		beatCount: max(1, min(moonBeats, len(base.pics))),
	}
	W, H, s := m.W, m.H, m.s
	palettes := buildPosterPalettes(m.pics, m.beatCount, m.customAccent, m.accent)
	field := wallToothField(W, H, 11, 0.010, 0.006)

	posterH := float64(H) * moonPosterH
	posterW := math.Min(posterH*2.0/3.0, float64(W)*moonPosterW)
	posterH = posterW * 1.5
	matte := math.Max(2.0, moonMatte*s)
	sheetW := posterW + matte*2.0
	sheetH := posterH + matte*2.0
	sheetX := float64(W) * 0.042
	sheetY := (float64(H) - sheetH) / 2.0
	m.sheetH = sheetH

	thick := math.Max(2.0, 9.0*s)
	openX := sheetX - thick
	openY := sheetY - thick
	openW := sheetW + thick*2.0
	openH := sheetH + thick*2.0

	m.clip = drawArchMask(W, H, openX, openY, openW, openH, moonArch)
	inner := drawArchMask(W, H, openX+thick*1.6, openY+thick*1.6, openW-thick*3.2, openH-thick*3.2, moonArch)
	outer := drawArchMask(W, H, openX-thick, openY-thick, openW+thick*2.0, openH+thick*2.0, moonArch)
	lipShape := subtractAlpha(m.clip, inner)
	rimShape := subtractAlpha(outer, m.clip)

	textLeft := openX + openW + float64(W)*0.078
	textRight := float64(W) - float64(W)*0.055
	textMaxW := math.Max(20.0, textRight-textLeft)

	// Measure fixed title area so Suzhou window relief stays cleanly clear of text.
	probeSub := rgb{220, 220, 220}
	probeBlock, probeMargin, probeInkH := m.buildTitleBlock(titleBlockOpts{
		maxWidth: textMaxW,
		subStyle: "text",
		mainFill: ghostWhite,
		subFill:  &probeSub,
		align:    "left",
	})
	probeTop := float64(H)*0.5 - probeInkH/2.0 - 6.0*s
	titleEndX := textLeft + textMaxW*0.45
	if pb, ok := alphaTightBBox(extractAlpha(probeBlock)); ok {
		titleEndX = textLeft - float64(probeMargin) + float64(pb.Max.X)
	}
	suzhou := buildSuzhouWindowRelief(W, H, s, titleEndX, probeTop, probeTop+probeInkH)

	// Precompute 1D lighting/vignette arrays.
	invW := 1.0 / float64(max(1, W))
	invH := 1.0 / float64(max(1, H))
	lightX := make([]float64, W)
	sideX := make([]float64, W)
	for x := 0; x < W; x++ {
		xn := float64(x) * invW
		dx := (xn - 0.24) / 0.46
		lightX[x] = dx * dx
		sideX[x] = clampF((xn-0.18)/0.30, 0, 1)
	}
	lightY := make([]float64, H)
	floorY := make([]float64, H)
	for y := 0; y < H; y++ {
		yn := float64(y) * invH
		dy := (yn - 0.10) / 0.66
		lightY[y] = dy * dy
		floorY[y] = math.Pow(clampF((yn-0.62)/0.38, 0, 1), 1.7) * 0.38
	}

	limit := m.beatCount
	if !m.animated {
		limit = 1
	}
	m.walls = make([]*image.NRGBA, limit)
	m.sheets = make([]*image.NRGBA, limit)
	m.lips = make([]*image.NRGBA, limit)
	m.blocks = make([]*image.NRGBA, limit)

	blendOver := func(r, g, b float64, c rgb, a float64) (float64, float64, float64) {
		if a <= 0 {
			return r, g, b
		}
		if a > 1 {
			a = 1
		}
		inv := 1.0 - a
		return r*inv + float64(c.r)*a, g*inv + float64(c.g)*a, b*inv + float64(c.b)*a
	}

	for idx := 0; idx < limit; idx++ {
		p := palettes[idx]
		baseC := p.tone(0.245, 0.072, 0)
		spotC := p.tone(0.76, 0.045, 0)
		recC := p.tone(0.050, 0.022, 0)
		castC := p.tone(0.035, 0.020, 0)
		contC := p.tone(0.030, 0.015, 0)
		relC := p.tone(0.355, 0.068, 0)
		shdC := p.tone(0.045, 0.020, 0)
		litC := p.tone(0.950, 0.014, 0)

		wall := image.NewNRGBA(image.Rect(0, 0, W, H))
		for y := 0; y < H; y++ {
			ly := lightY[y]
			fl := floorY[y]
			off := y * W
			row := wall.Pix[y*wall.Stride:]
			for x := 0; x < W; x++ {
				r, g, b := float64(baseC.r), float64(baseC.g), float64(baseC.b)
				sp := math.Exp(-(lightX[x] + ly)) * 0.26
				r, g, b = blendOver(r, g, b, spotC, sp)
				r, g, b = blendOver(r, g, b, rgb{0, 0, 0}, fl)
				if v := float64(suzhou.recess[off+x]) * 0.16; v > 0 {
					r, g, b = blendOver(r, g, b, recC, v)
				}
				if v := float64(suzhou.cast[off+x]) * 0.42; v > 0 {
					r, g, b = blendOver(r, g, b, castC, v)
				}
				if v := float64(suzhou.contact[off+x]) * 0.50; v > 0 {
					r, g, b = blendOver(r, g, b, contC, v)
				}
				if v := float64(suzhou.relief[off+x]) * 0.30; v > 0 {
					r, g, b = blendOver(r, g, b, relC, v)
				}
				if v := float64(suzhou.shade[off+x]) * 0.64; v > 0 {
					r, g, b = blendOver(r, g, b, shdC, v)
				}
				if v := float64(suzhou.lit[off+x]) * 0.42; v > 0 {
					r, g, b = blendOver(r, g, b, litC, v)
				}
				di := x * 4
				row[di] = clampU8(r)
				row[di+1] = clampU8(g)
				row[di+2] = clampU8(b)
				row[di+3] = 255
			}
		}
		applyWallGrain(wall, field, 0.030, 0.032)
		seamX := int(math.Round(float64(W) * 0.9845))
		drawVLine(wall, seamX, 0, H, max(1, int(math.Round(2.0*s))), p.tone(0.08, 0.02, 0).rgba(46))
		m.walls[idx] = wall

		// Framed poster sheet inside alcove.
		sheet := image.NewNRGBA(image.Rect(0, 0, W, H))
		matteCol := p.tone(0.40, 0.028, 0)
		sx0, sy0 := int(math.Round(sheetX)), int(math.Round(sheetY))
		sx1, sy1 := int(math.Round(sheetX+sheetW)), int(math.Round(sheetY+sheetH))
		fillRectOver(sheet, sx0, sy0, sx1, sy1, matteCol.rgba(255))
		pw, ph := max(1, int(posterW)), max(1, int(posterH))
		poster := fitPosterImage(m.pic(idx), pw, ph, matteCol)
		px0, py0 := int(sheetX+matte), int(sheetY+matte)
		compositeOver(sheet, poster, px0, py0)
		strokeRectOver(sheet, px0, py0, px0+pw, py0+ph, max(1, int(math.Round(s))), p.tone(0.15, 0.02, 0).rgba(175))
		m.sheets[idx] = sheet

		// Arch alcove lip & rim bevel.
		lip := image.NewNRGBA(image.Rect(0, 0, W, H))
		lipShade := p.tone(0.045, 0.02, 0)
		lipShine := p.tone(0.95, 0.012, 0)
		lipBase := p.tone(0.055, 0.02, 0)
		rimEdge := p.tone(0.94, 0.01, 0)
		for y := 0; y < H; y++ {
			lRow := lipShape.Pix[y*lipShape.Stride:]
			rRow := rimShape.Pix[y*rimShape.Stride:]
			dRow := lip.Pix[y*lip.Stride:]
			for x := 0; x < W; x++ {
				la := float64(lRow[x]) / 255.0
				ra := float64(rRow[x]) / 255.0
				if la <= 0 && ra <= 0 {
					continue
				}
				var r, g, b, outA float64
				comp := func(c rgb, a float64) {
					if a <= 0 {
						return
					}
					na := a + outA*(1.0-a)
					if na <= 0 {
						return
					}
					r = (float64(c.r)*a + r*outA*(1.0-a)) / na
					g = (float64(c.g)*a + g*outA*(1.0-a)) / na
					b = (float64(c.b)*a + b*outA*(1.0-a)) / na
					outA = na
				}
				if la > 0 {
					rShd := clampF(sideX[x]-0.45, 0, 1) * 0.92 * la
					lShn := clampF(0.55-sideX[x], 0, 1) * 0.30 * la
					comp(lipShade, rShd)
					comp(lipShine, lShn)
					comp(lipBase, 0.52*la)
				}
				if ra > 0 {
					comp(rimEdge, 0.12*ra)
				}
				di := x * 4
				dRow[di] = clampU8(r)
				dRow[di+1] = clampU8(g)
				dRow[di+2] = clampU8(b)
				dRow[di+3] = clampU8(outA * 255.0)
			}
		}
		m.lips[idx] = lip

		// Carved wall title block with top accent chip and hairlines.
		m.blocks[idx] = m.renderLabel(p, textLeft, textRight)
	}
	return m
}

func (m *moonGateCover) renderLabel(p oklchPalette, left, right float64) *image.NRGBA {
	W, H, s := m.W, m.H, m.s
	placed := image.NewNRGBA(image.Rect(0, 0, W, H))
	subCol := p.tone(0.815, 0.07, 0)
	block, margin, inkH := m.buildTitleBlock(titleBlockOpts{
		maxWidth: math.Max(20.0, right-left),
		subStyle: "text",
		mainFill: p.tone(0.972, 0.012, 0),
		subFill:  &subCol,
		align:    "left",
	})
	top := float64(H)*0.5 - inkH/2.0 - 6.0*s
	ruleY := top - 46.0*s
	chipH := max(2, int(math.Round(math.Max(3.0, 3.4*s))))
	fillRectOver(placed, int(math.Round(left)), int(math.Round(ruleY)),
		int(math.Round(left+float64(W)*0.0085)), int(math.Round(ruleY))+chipH, p.tone(0.70, 0.17, 0).rgba(255))
	lineY0 := int(math.Round(ruleY + math.Max(1.0, 1.5*s)))
	lineY1 := max(lineY0+1, int(math.Round(ruleY+math.Max(2.0, 2.6*s))))
	fillRectOver(placed, int(math.Round(left+float64(W)*0.0215)), lineY0,
		int(math.Round(right)), lineY1, p.tone(0.90, 0.02, 0).rgba(44))

	compositeOver(placed, block, int(math.Round(left))-margin, int(math.Round(top))-margin)

	low := top + inkH + 40.0*s
	lowH1 := max(1, int(math.Round(math.Max(1.4, 1.8*s))))
	lowH2 := max(1, int(math.Round(math.Max(1.0, 1.1*s))))
	splitX := left + (right-left)*0.20
	fillRectOver(placed, int(math.Round(left)), int(math.Round(low)),
		int(math.Round(splitX)), int(math.Round(low))+lowH1, p.tone(0.88, 0.03, 0).rgba(58))
	fillRectOver(placed, int(math.Round(splitX+float64(W)*0.012)), int(math.Round(low)),
		int(math.Round(right)), int(math.Round(low))+lowH2, p.tone(0.90, 0.02, 0).rgba(22))
	return placed
}

func (m *moonGateCover) compositeClipped(dst, sheet *image.NRGBA, offsetY float64) {
	W, H := m.W, m.H
	oy := int(math.Round(offsetY))
	for y := 0; y < H; y++ {
		sy := y - oy
		if sy < 0 || sy >= H {
			continue
		}
		cRow := m.clip.Pix[y*m.clip.Stride:]
		sRow := sheet.Pix[sy*sheet.Stride:]
		dRow := dst.Pix[y*dst.Stride:]
		for x := 0; x < W; x++ {
			ca := uint32(cRow[x])
			if ca == 0 {
				continue
			}
			si := x * 4
			sa := (uint32(sRow[si+3]) * ca) / 255
			if sa == 0 {
				continue
			}
			di := x * 4
			if sa >= 255 {
				dRow[di] = sRow[si]
				dRow[di+1] = sRow[si+1]
				dRow[di+2] = sRow[si+2]
				dRow[di+3] = 255
				continue
			}
			inv := 255 - sa
			dRow[di] = uint8((uint32(sRow[si])*sa + uint32(dRow[di])*inv + 127) / 255)
			dRow[di+1] = uint8((uint32(sRow[si+1])*sa + uint32(dRow[di+1])*inv + 127) / 255)
			dRow[di+2] = uint8((uint32(sRow[si+2])*sa + uint32(dRow[di+2])*inv + 127) / 255)
			dRow[di+3] = 255
		}
	}
}

func (m *moonGateCover) frame(phase float64) *image.NRGBA {
	if len(m.walls) <= 1 {
		canvas := cloneNRGBA(m.walls[0])
		m.compositeClipped(canvas, m.sheets[0], 0)
		compositeOver(canvas, m.lips[0], 0, 0)
		compositeOver(canvas, m.blocks[0], 0, 0)
		return canvas
	}
	current, following, progress := posterBeat(phase, len(m.walls), 1.05)
	blend := easeInOutCubic(progress)
	var canvas *image.NRGBA
	if blend > 0 {
		canvas = blendNRGBA(m.walls[current], m.walls[following], blend)
	} else {
		canvas = cloneNRGBA(m.walls[current])
	}
	if progress <= 0 {
		m.compositeClipped(canvas, m.sheets[current], 0)
		compositeOver(canvas, m.lips[current], 0, 0)
		compositeOver(canvas, m.blocks[current], 0, 0)
		return canvas
	}
	if progress >= 1.0-1e-7 {
		m.compositeClipped(canvas, m.sheets[following], 0)
		compositeOver(canvas, m.lips[following], 0, 0)
		compositeOver(canvas, m.blocks[following], 0, 0)
		return canvas
	}
	travel := m.sheetH + 30.0*m.s
	m.compositeClipped(canvas, m.sheets[current], -travel*blend)
	m.compositeClipped(canvas, m.sheets[following], travel*(1.0-blend))
	compositeOver(canvas, blendNRGBA(m.lips[current], m.lips[following], blend), 0, 0)
	if aOut := clampF(1.0-progress*2.8, 0, 1); aOut > 0 {
		compositeOverAlpha(canvas, m.blocks[current], 0, 0, aOut)
	}
	if aIn := clampF(progress*2.8-1.8, 0, 1); aIn > 0 {
		compositeOverAlpha(canvas, m.blocks[following], 0, 0, aIn)
	}
	return canvas
}

// ================================================================ Style 12: 展墙 (GalleryWall)

const (
	gwRailY    = 0.150
	gwPosterH  = 0.545
	gwPitch    = 0.238
	gwBoard    = 0.286
	gwMaxCycle = 4
)

var (
	gwCordDrops = [...]float64{0.030, 0.078, 0.048, 0.090, 0.036, 0.066}
	gwScales    = [...]float64{1.00, 0.88, 0.94, 0.82, 0.97, 0.90}
)

type verticalTitleSpec struct {
	mainRunes []rune
	subText   string
	size      float64
	columns   [][]rune
	step      float64
	gap       float64
	height    float64
	boundW    int
	boundH    int
	fonts     fontSet
}

func newVerticalTitleSpec(title, subtitle string, fonts fontSet, spec typeSpec, scale, maxW, maxH float64) verticalTitleSpec {
	cleanedMain := strings.Join(strings.Fields(truncateRunes(title, maxTitleRunes)), "")
	runes := []rune(cleanedMain)
	sub := strings.ToUpper(strings.Join(strings.Fields(truncateRunes(subtitle, maxTitleRunes)), " "))

	baseSize := math.Max(10.0, spec.mainSize*scale)
	size := baseSize
	var cols [][]rune
	var step, gap float64
	matched := false
	minSize := math.Max(6.0, baseSize*0.18)
	for size >= minSize {
		step = size * 1.04
		rows := 1
		if len(runes) > 0 {
			rows = max(1, int(maxH/step))
		}
		cols = cols[:0]
		for i := 0; i < len(runes); i += rows {
			end := min(len(runes), i+rows)
			cols = append(cols, runes[i:end])
		}
		gap = size * 0.30
		w := float64(len(cols))*step + float64(max(0, len(cols)-1))*gap
		if sub != "" {
			w += size*0.30*1.8 + size*0.5
		}
		if w <= maxW {
			matched = true
			break
		}
		size *= 0.96
	}
	if !matched {
		size = minSize
		step = size * 1.04
		rows := max(1, int(maxH/step))
		gap = size * 0.20
		cols = nil
		for i := 0; i < len(runes); i += rows {
			end := min(len(runes), i+rows)
			cols = append(cols, runes[i:end])
		}
	}
	maxRows := 1
	for _, col := range cols {
		if len(col) > maxRows {
			maxRows = len(col)
		}
	}
	return verticalTitleSpec{
		mainRunes: runes,
		subText:   sub,
		size:      size,
		columns:   cols,
		step:      step,
		gap:       gap,
		height:    float64(maxRows) * step,
		boundW:    max(64, int(math.Ceil(maxW*4))),
		boundH:    max(64, int(math.Ceil(maxH*4))),
		fonts:     fonts,
	}
}

func (vt verticalTitleSpec) render(mainFill, subFill rgb) (*image.NRGBA, float64) {
	const ss = 2
	size := vt.size
	colW := float64(len(vt.columns))*vt.step + float64(max(0, len(vt.columns)-1))*vt.gap

	var subMask *image.Alpha
	if vt.subText != "" {
		subSize := math.Max(6.0, size*0.30)
		primary, fallback := vt.fonts.en, vt.fonts.zh
		if isCJKText(vt.subText) {
			primary, fallback = vt.fonts.zh, vt.fonts.en
		}
		if primary == nil {
			primary = vt.fonts.fallback
		}
		if fallback == nil {
			fallback = vt.fonts.fallback
		}
		gf := newGlyphFace(primary, fallback, subSize*float64(ss))
		tracking := subSize * float64(ss) * 0.16
		tw := gf.trackedWidth(vt.subText, tracking)
		top, bot := gf.inkVertical(vt.subText)
		sw, sh := clampTextLayerDims(max(2, int(math.Ceil(tw+subSize*float64(ss)*1.2))), max(2, int(math.Ceil(subSize*float64(ss)*1.8))), vt.boundW, vt.boundH)
		hi := image.NewNRGBA(image.Rect(0, 0, sw, sh))
		baseline := float64(sh)/2.0 - (top+bot)/2.0
		gf.drawLine(hi, subSize*float64(ss)*0.6, baseline, vt.subText, tracking, ghostWhite.rgba(255))
		gf.close()
		down := image.NewNRGBA(image.Rect(0, 0, max(1, sw/ss), max(1, sh/ss)))
		xdraw.CatmullRom.Scale(down, down.Bounds(), hi, hi.Bounds(), xdraw.Src, nil)
		subMask = rotateAlpha90CW(extractAlpha(down))
	}

	outW := max(1, int(math.Ceil(colW+size*0.8)))
	outH := max(1, int(math.Ceil(vt.height+size*1.2)))
	if subMask != nil {
		needW := int(math.Ceil(colW+size*0.20)) + subMask.Bounds().Dx() + 2
		needH := int(math.Ceil(size*0.02)) + subMask.Bounds().Dy() + 2
		if needW > outW {
			outW = needW
		}
		if needH > outH {
			outH = needH
		}
	}
	outW, outH = clampTextLayerDims(outW, outH, vt.boundW/2, vt.boundH/2)

	mainPrimary, mainFallback := vt.fonts.zh, vt.fonts.en
	if !isCJKText(string(vt.mainRunes)) {
		mainPrimary, mainFallback = vt.fonts.en, vt.fonts.zh
	}
	if mainPrimary == nil {
		mainPrimary = vt.fonts.fallback
	}
	if mainFallback == nil {
		mainFallback = vt.fonts.fallback
	}
	gf := newGlyphFace(mainPrimary, mainFallback, size*float64(ss))
	defer gf.close()

	hiW, hiH := clampTextLayerDims(outW*ss, outH*ss, vt.boundW, vt.boundH)
	hi := image.NewNRGBA(image.Rect(0, 0, hiW, hiH))
	for ci, col := range vt.columns {
		cx := (colW - float64(ci)*(vt.step+vt.gap) - vt.step/2.0) * float64(ss)
		for ri, r := range col {
			ch := string(r)
			cw := gf.trackedWidth(ch, 0)
			top, bot := gf.inkVertical(ch)
			cy := (size*0.1 + float64(ri)*vt.step + vt.step/2.0) * float64(ss)
			gf.drawLine(hi, cx-cw/2.0, cy-(top+bot)/2.0, ch, 0, ghostWhite.rgba(255))
		}
	}
	downMain := image.NewNRGBA(image.Rect(0, 0, outW, outH))
	xdraw.CatmullRom.Scale(downMain, downMain.Bounds(), hi, hi.Bounds(), xdraw.Src, nil)
	mainLayer := alphaToNRGBA(extractAlpha(downMain), mainFill, 1.0)

	if subMask != nil {
		subLayer := alphaToNRGBA(subMask, subFill, 1.0)
		compositeOver(mainLayer, subLayer, int(math.Round(colW+size*0.20)), int(math.Round(size*0.02)))
	}
	return mainLayer, vt.height
}

type galleryWallCover struct {
	coverBase
	cycle    int
	railY    float64
	areaLeft float64
	pitch    float64
	wall     *image.NRGBA
	prints   []*image.NRGBA
	boards   []*image.NRGBA
	titles   []*image.NRGBA
	fadeX    []uint8 // 1D horizontal fade/clip ramp (len W)
}

func newGalleryWallCover(base coverBase) *galleryWallCover {
	g := &galleryWallCover{
		coverBase: base,
		cycle:     max(1, min(gwMaxCycle, len(base.pics))),
	}
	W, H, s := g.W, g.H, g.s
	g.railY = float64(H) * gwRailY
	palettes := buildPosterPalettes(g.pics, g.cycle, g.customAccent, g.accent)
	field := wallToothField(W, H, 5, 0.008, 0.005)

	// Always build all cycle prints since multiple framed posters are visible at phase = 0.
	g.prints = make([]*image.NRGBA, g.cycle)
	for idx := 0; idx < g.cycle; idx++ {
		g.prints[idx] = g.renderPrint(idx, palettes[idx])
	}

	// Warm pale gallery wall (fixed tone across loop so scrolling never flickers).
	basePal := palettes[0]
	paper := basePal.tone(0.960, 0.009, 8)
	floorTint := basePal.tone(0.36, 0.03, 0)
	wall := image.NewNRGBA(image.Rect(0, 0, W, H))
	invW := 1.0 / float64(max(1, W))
	invH := 1.0 / float64(max(1, H))
	for y := 0; y < H; y++ {
		yn := float64(y) * invH
		dy := (yn + 0.06) / 0.58
		dy2 := dy * dy
		fl := math.Pow(clampF((yn-0.74)/0.26, 0, 1), 1.6) * 0.10
		row := wall.Pix[y*wall.Stride:]
		for x := 0; x < W; x++ {
			dx := (float64(x)*invW - 0.50) / 0.58
			sp := math.Exp(-(dx*dx + dy2)) * 0.52
			r := float64(paper.r)*(1.0-sp) + 255.0*sp
			gr := float64(paper.g)*(1.0-sp) + 255.0*sp
			b := float64(paper.b)*(1.0-sp) + 255.0*sp
			if fl > 0 {
				r = r*(1.0-fl) + float64(floorTint.r)*fl
				gr = gr*(1.0-fl) + float64(floorTint.g)*fl
				b = b*(1.0-fl) + float64(floorTint.b)*fl
			}
			di := x * 4
			row[di] = clampU8(r)
			row[di+1] = clampU8(gr)
			row[di+2] = clampU8(b)
			row[di+3] = 255
		}
	}
	applyWallGrain(wall, field, 0.020, 0.014)

	// Top horizontal hanging rail.
	inkCol := basePal.tone(0.20, 0.02, 0)
	railBar := max(1, int(math.Round(math.Max(1.2, 2.0*s))))
	ry := int(math.Round(g.railY))
	fillRectOver(wall, 0, ry, W, ry+railBar, inkCol.rgba(255))
	fillRectOver(wall, 0, ry+railBar, W, ry+railBar+max(1, int(math.Round(math.Max(1.0, 2.2*s)))), color.NRGBA{255, 255, 255, 150})
	g.wall = wall

	// Left museum placard + vertical title block.
	bx0, bx1 := float64(W)*0.045, float64(W)*gwBoard
	by0, by1 := float64(H)*0.075, float64(H)*0.925
	vt := newVerticalTitleSpec(g.title, g.subtitle, g.fonts, g.spec, s, (bx1-bx0)-float64(W)*0.070, float64(H)*0.60)

	// Precompute placard drop shadow once (identical geometry across palettes).
	shRaw := image.NewAlpha(image.Rect(0, 0, W, H))
	sx0 := max(0, int(math.Round(bx0+float64(W)*0.004)))
	sy0 := max(0, int(math.Round(by0+float64(H)*0.009)))
	sx1 := min(W, int(math.Round(bx1+float64(W)*0.004)))
	sy1 := min(H, int(math.Round(by1+float64(H)*0.009)))
	for y := sy0; y < sy1; y++ {
		row := shRaw.Pix[y*shRaw.Stride:]
		for x := sx0; x < sx1; x++ {
			row[x] = 34
		}
	}
	boardShadow := alphaToNRGBA(fastBlurAlpha(shRaw, 5.5*s), rgb{0, 0, 0}, 1.0)

	limit := g.cycle
	if !g.animated {
		limit = 1
	}
	g.boards = make([]*image.NRGBA, limit)
	g.titles = make([]*image.NRGBA, limit)

	ibx0, iby0, ibx1, iby1 := int(math.Round(bx0)), int(math.Round(by0)), int(math.Round(bx1)), int(math.Round(by1))
	rightEdgeW := max(1, int(math.Round(1.2*s)))

	for idx := 0; idx < limit; idx++ {
		p := palettes[idx]
		board := cloneNRGBA(boardShadow)
		fillRectOver(board, ibx0, iby0, ibx1, iby1, p.tone(0.985, 0.005, 8).rgba(255))
		fillRectOver(board, ibx1-rightEdgeW, iby0, ibx1, iby1, p.tone(0.34, 0.03, 0).rgba(52))
		g.boards[idx] = board

		txtLayer, textH := vt.render(p.tone(0.125, 0.028, 0), p.tone(0.46, 0.05, 0))
		placed := image.NewNRGBA(image.Rect(0, 0, W, H))
		textX := bx0 + float64(W)*0.048
		textY := by0 + (by1-by0-textH)/2.0 - float64(H)*0.020
		compositeOver(placed, txtLayer, int(math.Round(textX)), int(math.Round(textY)))
		barY := int(math.Round(textY + textH + float64(H)*0.048))
		barH := max(2, int(math.Round(math.Max(2.0, 2.6*s))))
		fillRectOver(placed, int(math.Round(textX)), barY, int(math.Round(textX+float64(W)*0.062)), barY+barH, p.tone(0.64, 0.16, 0).rgba(255))
		g.titles[idx] = placed
	}

	g.areaLeft = float64(W)*gwBoard + float64(W)*0.014
	g.pitch = float64(W) * gwPitch

	g.fadeX = make([]uint8, W)
	clipLeft := max(0, int(float64(W)*gwBoard)-1)
	edge := int(float64(W) * 0.036)
	for x := clipLeft; x < W; x++ {
		if edge > 1 && x >= W-edge {
			t := 1.0 - float64(x-(W-edge))/float64(edge-1)
			g.fadeX[x] = clampU8(math.Pow(clampF(t, 0, 1), 1.4) * 255.0)
		} else {
			g.fadeX[x] = 255
		}
	}
	return g
}

func (g *galleryWallCover) renderPrint(idx int, p oklchPalette) *image.NRGBA {
	H, s := g.H, g.s
	height := float64(H) * gwPosterH * gwScales[idx%len(gwScales)]
	width := height * 2.0 / 3.0
	top := g.railY + float64(H)*gwCordDrops[idx%len(gwCordDrops)]
	xPos := 46.0 * s
	mat := max(1, int(math.Round(3.5*s)))

	layerW := max(2, int(width+104.0*s))
	layer := image.NewNRGBA(image.Rect(0, 0, layerW, H))

	fw, fh := max(2, int(width)), max(2, int(height))
	framed := newNRGBA(fw, fh, p.tone(0.975, 0.006, 6).rgba(255))
	innerW, innerH := max(2, fw-mat*2), max(2, fh-mat*2)
	poster := fitPosterImage(g.pic(idx), innerW, innerH, p.tone(0.94, 0.010, 6))
	compositeOver(framed, poster, mat, mat)

	ix, iy := int(math.Round(xPos)), int(math.Round(top))
	putPosterOver(layer, framed, ix, iy, 18.0*s, 0.28, 9.0*s)
	strokeRectOver(layer, ix, iy, ix+fw, iy+fh, max(1, int(math.Round(1.2*s))), p.tone(0.56, 0.02, 0).rgba(125))

	// Suspension cords, hanging rings on rail, and frame clips.
	cordCol := p.tone(0.22, 0.02, 0)
	ringFill := p.tone(0.96, 0.006, 0)
	clipCol := p.tone(0.15, 0.02, 0)
	clipW := max(2.0, math.Round(6.2*s))
	ringR := math.Max(1.8, 3.2*s)
	ringStroke := math.Max(1.0, 1.4*s)
	cordW := max(1, int(math.Round(1.5*s)))
	railMid := g.railY + math.Max(1.0, s)

	for _, cx := range [2]float64{xPos + width*0.20, xPos + width*0.80} {
		icx := int(math.Round(cx))
		cHalf := cordW / 2
		fillRectOver(layer, icx-cHalf, int(math.Round(railMid+ringR*0.6)), icx-cHalf+cordW, int(math.Round(top-clipW)), cordCol.rgba(235))

		// Anti-aliased hanging ring with proper straight-alpha compositing.
		rx0 := max(0, int(math.Floor(cx-ringR-ringStroke))-1)
		ry0 := max(0, int(math.Floor(railMid-ringR-ringStroke))-1)
		rx1 := min(layerW, int(math.Ceil(cx+ringR+ringStroke))+1)
		ry1 := min(H, int(math.Ceil(railMid+ringR+ringStroke))+1)
		for y := ry0; y < ry1; y++ {
			py := float64(y) + 0.5
			row := layer.Pix[y*layer.Stride:]
			for x := rx0; x < rx1; x++ {
				dist := math.Hypot(float64(x)+0.5-cx, py-railMid)
				fillCov := clampF(ringR+0.5-dist, 0, 1)
				edgeCov := clampF(ringR+0.5-dist, 0, 1) - clampF(ringR-ringStroke+0.5-dist, 0, 1)
				if fillCov <= 0 && edgeCov <= 0 {
					continue
				}
				di := x * 4
				over := func(col rgb, sa float64) {
					if sa <= 0 {
						return
					}
					if sa > 1 {
						sa = 1
					}
					da := float64(row[di+3]) / 255.0
					outA := sa + da*(1.0-sa)
					if outA <= 1e-6 {
						return
					}
					inv := (1.0 - sa) * da
					row[di] = clampU8((float64(col.r)*sa + float64(row[di])*inv) / outA)
					row[di+1] = clampU8((float64(col.g)*sa + float64(row[di+1])*inv) / outA)
					row[di+2] = clampU8((float64(col.b)*sa + float64(row[di+2])*inv) / outA)
					row[di+3] = clampU8(outA * 255.0)
				}
				if fillCov > 0 {
					over(ringFill, fillCov)
				}
				if edgeCov > 0 {
					over(cordCol, edgeCov*(245.0/255.0))
				}
			}
		}

		// Clip gripping the top of the frame.
		fillRectOver(layer,
			int(math.Round(cx-clipW*0.58)), int(math.Round(top-clipW*1.3)),
			int(math.Round(cx+clipW*0.58)), int(math.Round(top+clipW*0.5)),
			clipCol.rgba(255))
	}
	return layer
}

func (g *galleryWallCover) frame(phase float64) *image.NRGBA {
	W, H, s := g.W, g.H, g.s
	p := math.Mod(phase, 1.0)
	if p < 0 {
		p += 1.0
	}
	drift := p * float64(g.cycle) * g.pitch
	stepIdx := int(math.Floor(drift / math.Max(1e-4, g.pitch)))
	base := stepIdx % g.cycle
	nxt := (base + 1) % g.cycle
	offset := drift - float64(stepIdx)*g.pitch
	blend := easeInOutCubic(offset / math.Max(1e-4, g.pitch))

	canvas := cloneNRGBA(g.wall)
	band := image.NewNRGBA(image.Rect(0, 0, W, H))
	steps := int((float64(W)-g.areaLeft)/math.Max(1.0, g.pitch)) + 3
	for step := -1; step < steps; step++ {
		x := g.areaLeft + float64(step)*g.pitch - offset
		if x > float64(W)+10 || x+g.pitch < -10 {
			continue
		}
		idx := ((base+step)%g.cycle + g.cycle) % g.cycle
		compositeOver(band, g.prints[idx], int(math.Round(x-46.0*s)), 0)
	}

	// Apply horizontal fade/clip mask directly onto band before compositing over wall.
	for y := 0; y < H; y++ {
		row := band.Pix[y*band.Stride:]
		for x := 0; x < W; x++ {
			fa := uint32(g.fadeX[x])
			if fa == 255 {
				continue
			}
			ai := x*4 + 3
			if fa == 0 {
				row[ai] = 0
			} else {
				row[ai] = uint8((uint32(row[ai])*fa + 127) / 255)
			}
		}
	}
	compositeOver(canvas, band, 0, 0)

	if len(g.boards) <= 1 || blend <= 0.005 {
		bIdx := base % len(g.boards)
		compositeOver(canvas, g.boards[bIdx], 0, 0)
		compositeOver(canvas, g.titles[bIdx], 0, 0)
	} else if blend >= 0.995 {
		nIdx := nxt % len(g.boards)
		compositeOver(canvas, g.boards[nIdx], 0, 0)
		compositeOver(canvas, g.titles[nIdx], 0, 0)
	} else {
		compositeOver(canvas, blendNRGBA(g.boards[base], g.boards[nxt], blend), 0, 0)
		compositeOver(canvas, blendNRGBA(g.titles[base], g.titles[nxt], blend), 0, 0)
	}
	return canvas
}
