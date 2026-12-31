package render

import (
	"errors"
	"image"
	"image/color"
	"math"

	xdraw "golang.org/x/image/draw"
)

// ---------------------------------------------------------------- Timeline & Easing

func easeCosine(v float64) float64 {
	v = clampF(v, 0, 1)
	return 0.5 - 0.5*math.Cos(math.Pi*v)
}

func easeInOutCubic(v float64) float64 {
	v = clampF(v, 0, 1)
	if v < 0.5 {
		return 4.0 * v * v * v
	}
	t := -2.0*v + 2.0
	return 1.0 - (t*t*t)/2.0
}

func easeOutCubic(v float64) float64 {
	v = clampF(v, 0, 1)
	t := 1.0 - v
	return 1.0 - t*t*t
}

func easeQuint(v float64) float64 {
	t := clampF(v, 0, 1)
	return t * t * t * (t*(6.0*t-15.0) + 10.0)
}

func beats(phase float64, count int, hold float64, curve func(float64) float64) (current, following int, progress float64) {
	if count <= 1 {
		return 0, 0, 0
	}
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
		progress = curve((local - hold) / (1.0 - hold))
	}
	return current, following, progress
}

func breathe(phase float64, cycles, amount float64) float64 {
	return 1.0 + amount*(0.5-0.5*math.Cos(phase*2.0*math.Pi*cycles))
}

func smoothstep(v float64) float64 {
	v = clampF(v, 0, 1)
	return v * v * (3.0 - 2.0*v)
}

// ---------------------------------------------------------------- Basic Image Conversions & Scaling

func newNRGBA(w, h int, fill color.NRGBA) *image.NRGBA {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	if fill.R == 0 && fill.G == 0 && fill.B == 0 && fill.A == 0 {
		return img
	}
	pix := img.Pix
	for i := 0; i < len(pix); i += 4 {
		pix[i] = fill.R
		pix[i+1] = fill.G
		pix[i+2] = fill.B
		pix[i+3] = fill.A
	}
	return img
}

func cloneNRGBA(src *image.NRGBA) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, src.Bounds().Dx(), src.Bounds().Dy()))
	w := src.Bounds().Dx()
	h := src.Bounds().Dy()
	for y := 0; y < h; y++ {
		sOff := y * src.Stride
		dOff := y * dst.Stride
		copy(dst.Pix[dOff:dOff+w*4], src.Pix[sOff:sOff+w*4])
	}
	return dst
}

const (
	maxSourceNRGBADim    = 2048
	maxSourceNRGBAPixels = 16_000_000
)

func toNRGBA(img image.Image) *image.NRGBA {
	if img == nil {
		return newNRGBA(1, 1, color.NRGBA{0, 0, 0, 255})
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 1 || h < 1 {
		return newNRGBA(1, 1, color.NRGBA{0, 0, 0, 255})
	}
	// Guard against oversized external images by downsampling directly without full-size copy.
	if w > maxSourceNRGBADim*2 || h > maxSourceNRGBADim*2 || int64(w)*int64(h) > maxSourceNRGBAPixels {
		scale := float64(maxSourceNRGBADim) / float64(w)
		if h > w {
			scale = float64(maxSourceNRGBADim) / float64(h)
		}
		nw := max(1, int(math.Round(float64(w)*scale)))
		nh := max(1, int(math.Round(float64(h)*scale)))
		dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
		xdraw.BiLinear.Scale(dst, dst.Bounds(), img, b, xdraw.Src, nil)
		return dst
	}
	if n, ok := img.(*image.NRGBA); ok && b.Min.X == 0 && b.Min.Y == 0 {
		return n
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	xdraw.Draw(dst, dst.Bounds(), img, b.Min, xdraw.Src)
	return dst
}

func scaleNRGBA(src *image.NRGBA, w, h int, highQuality bool) *image.NRGBA {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	if src.Bounds().Dx() == w && src.Bounds().Dy() == h && src.Bounds().Min == (image.Point{}) {
		return cloneNRGBA(src)
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	scaler := xdraw.BiLinear
	if highQuality {
		scaler = xdraw.CatmullRom
	}
	scaler.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

func cropAndScaleNRGBA(src *image.NRGBA, sr image.Rectangle, w, h int, highQuality bool) *image.NRGBA {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	sr = sr.Intersect(src.Bounds())
	if sr.Empty() {
		sr = src.Bounds()
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	scaler := xdraw.BiLinear
	if highQuality {
		scaler = xdraw.CatmullRom
	}
	scaler.Scale(dst, dst.Bounds(), src, sr, xdraw.Src, nil)
	return dst
}

func cropSubNRGBA(src *image.NRGBA, x0, y0, x1, y1 int) *image.NRGBA {
	b := src.Bounds()
	x0 = max(b.Min.X, min(b.Max.X, x0))
	y0 = max(b.Min.Y, min(b.Max.Y, y0))
	x1 = max(x0+1, min(b.Max.X, x1))
	y1 = max(y0+1, min(b.Max.Y, y1))
	w, h := x1-x0, y1-y0
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sOff := (y0+y-b.Min.Y)*src.Stride + (x0-b.Min.X)*4
		dOff := y * dst.Stride
		copy(dst.Pix[dOff:dOff+w*4], src.Pix[sOff:sOff+w*4])
	}
	return dst
}

func zoomedNRGBA(src *image.NRGBA, factor float64) *image.NRGBA {
	if factor <= 1.0001 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	cw := float64(w) / factor
	ch := float64(h) / factor
	left := (float64(w) - cw) / 2.0
	top := (float64(h) - ch) / 2.0
	sr := image.Rect(int(math.Round(left)), int(math.Round(top)), int(math.Round(left+cw)), int(math.Round(top+ch)))
	return cropAndScaleNRGBA(src, sr, w, h, false)
}

func slidNRGBA(src *image.NRGBA, zoom, panX, panY float64) *image.NRGBA {
	if zoom <= 1.0001 && panX == 0 && panY == 0 {
		return cloneNRGBA(src)
	}
	if zoom < 1.0 {
		zoom = 1.0
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	cw := float64(w) / zoom
	ch := float64(h) / zoom
	left := clampF((float64(w)-cw)/2.0+panX*cw, 0, float64(w)-cw)
	top := clampF((float64(h)-ch)/2.0+panY*ch, 0, float64(h)-ch)
	sr := image.Rect(int(math.Round(left)), int(math.Round(top)), int(math.Round(min(float64(w), left+cw))), int(math.Round(min(float64(h), top+ch))))
	return cropAndScaleNRGBA(src, sr, w, h, false)
}

// ---------------------------------------------------------------- Color / Tone Adjustments

func adjustBrightness(src *image.NRGBA, factor float64) *image.NRGBA {
	if math.Abs(factor-1.0) < 1e-3 {
		return cloneNRGBA(src)
	}
	dst := cloneNRGBA(src)
	pix := dst.Pix
	for i := 0; i < len(pix); i += 4 {
		pix[i] = clampU8(float64(pix[i]) * factor)
		pix[i+1] = clampU8(float64(pix[i+1]) * factor)
		pix[i+2] = clampU8(float64(pix[i+2]) * factor)
	}
	return dst
}

func adjustContrast(src *image.NRGBA, factor float64) *image.NRGBA {
	if math.Abs(factor-1.0) < 1e-3 {
		return cloneNRGBA(src)
	}
	dst := cloneNRGBA(src)
	pix := dst.Pix
	var sum float64
	n := len(pix) / 4
	if n == 0 {
		return dst
	}
	for i := 0; i < len(pix); i += 4 {
		sum += 0.299*float64(pix[i]) + 0.587*float64(pix[i+1]) + 0.114*float64(pix[i+2])
	}
	mean := sum / float64(n)
	for i := 0; i < len(pix); i += 4 {
		pix[i] = clampU8(mean + (float64(pix[i])-mean)*factor)
		pix[i+1] = clampU8(mean + (float64(pix[i+1])-mean)*factor)
		pix[i+2] = clampU8(mean + (float64(pix[i+2])-mean)*factor)
	}
	return dst
}

func luminousNRGBA(src *image.NRGBA, target, floor, sat float64) *image.NRGBA {
	dst := cloneNRGBA(src)
	pix := dst.Pix
	n := len(pix) / 4
	if n == 0 {
		return dst
	}
	// Step 1: saturation boost + compute mean brightness.
	var meanSum float64
	for i := 0; i < len(pix); i += 4 {
		r := float64(pix[i]) / 255.0
		g := float64(pix[i+1]) / 255.0
		b := float64(pix[i+2]) / 255.0
		gray := 0.299*r + 0.587*g + 0.114*b
		r = clampF(gray+(r-gray)*sat, 0, 1)
		g = clampF(gray+(g-gray)*sat, 0, 1)
		b = clampF(gray+(b-gray)*sat, 0, 1)
		pix[i] = clampU8(r * 255.0)
		pix[i+1] = clampU8(g * 255.0)
		pix[i+2] = clampU8(b * 255.0)
		meanSum += (r + g + b) / 3.0
	}
	mean := meanSum / float64(n)
	gamma := 1.0
	targetNorm := target / 255.0
	if mean > 0.01 && mean < targetNorm {
		gamma = math.Log(targetNorm) / math.Log(mean)
	}
	floorNorm := floor / 255.0
	var lut [256]uint8
	for v := 0; v < 256; v++ {
		x := math.Pow(float64(v)/255.0, gamma)
		x = floorNorm + x*(1.0-floorNorm)
		lut[v] = clampU8(x * 255.0)
	}
	for i := 0; i < len(pix); i += 4 {
		pix[i] = lut[pix[i]]
		pix[i+1] = lut[pix[i+1]]
		pix[i+2] = lut[pix[i+2]]
	}
	return dst
}

func blendNRGBA(a, b *image.NRGBA, t float64) *image.NRGBA {
	if t <= 0 {
		return cloneNRGBA(a)
	}
	if t >= 1 {
		return cloneNRGBA(b)
	}
	w, h := a.Bounds().Dx(), a.Bounds().Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	it := 1.0 - t
	for y := 0; y < h; y++ {
		aRow := a.Pix[y*a.Stride:]
		bRow := b.Pix[y*b.Stride:]
		dRow := dst.Pix[y*dst.Stride:]
		for x := 0; x < w*4; x++ {
			dRow[x] = clampU8(float64(aRow[x])*it + float64(bRow[x])*t)
		}
	}
	return dst
}

// ---------------------------------------------------------------- Fast Separable Box/Gaussian Blur

func boxBlurH(src, dst []uint8, w, h, channels, radius int) {
	if radius < 1 {
		copy(dst, src)
		return
	}
	div := float64(2*radius + 1)
	inv := 1.0 / div
	rowStride := w * channels
	for y := 0; y < h; y++ {
		rowS := src[y*rowStride:]
		rowD := dst[y*rowStride:]
		var acc [4]int
		for c := 0; c < channels; c++ {
			acc[c] = int(rowS[c]) * (radius + 1)
		}
		for i := 1; i <= radius; i++ {
			xi := min(i, w-1) * channels
			for c := 0; c < channels; c++ {
				acc[c] += int(rowS[xi+c])
			}
		}
		for x := 0; x < w; x++ {
			outIdx := x * channels
			for c := 0; c < channels; c++ {
				rowD[outIdx+c] = uint8(float64(acc[c])*inv + 0.5)
			}
			addX := min(x+radius+1, w-1) * channels
			remX := max(x-radius, 0) * channels
			for c := 0; c < channels; c++ {
				acc[c] += int(rowS[addX+c]) - int(rowS[remX+c])
			}
		}
	}
}

func boxBlurV(src, dst []uint8, w, h, channels, radius int) {
	if radius < 1 {
		copy(dst, src)
		return
	}
	div := float64(2*radius + 1)
	inv := 1.0 / div
	rowStride := w * channels
	for x := 0; x < w; x++ {
		col := x * channels
		var acc [4]int
		for c := 0; c < channels; c++ {
			acc[c] = int(src[col+c]) * (radius + 1)
		}
		for i := 1; i <= radius; i++ {
			yi := min(i, h-1) * rowStride
			for c := 0; c < channels; c++ {
				acc[c] += int(src[yi+col+c])
			}
		}
		for y := 0; y < h; y++ {
			outIdx := y*rowStride + col
			for c := 0; c < channels; c++ {
				dst[outIdx+c] = uint8(float64(acc[c])*inv + 0.5)
			}
			addY := min(y+radius+1, h-1) * rowStride
			remY := max(y-radius, 0) * rowStride
			for c := 0; c < channels; c++ {
				acc[c] += int(src[addY+col+c]) - int(src[remY+col+c])
			}
		}
	}
}

func boxesForGauss(sigma float64) [3]int {
	if sigma <= 0.3 {
		return [3]int{0, 0, 0}
	}
	wIdeal := math.Sqrt(12.0*sigma*sigma/3.0 + 1.0)
	wl := int(math.Floor(wIdeal))
	if wl%2 == 0 {
		wl--
	}
	if wl < 1 {
		wl = 1
	}
	wu := wl + 2
	mIdeal := (12.0*sigma*sigma - float64(3*wl*wl) - float64(12*wl) - 9.0) / float64(-4*wl-4)
	m := int(math.Round(mIdeal))
	var res [3]int
	for i := 0; i < 3; i++ {
		w := wu
		if i < m {
			w = wl
		}
		res[i] = (w - 1) / 2
	}
	return res
}

func gaussianBlurNRGBA(src *image.NRGBA, sigma float64) *image.NRGBA {
	if sigma <= 0.4 {
		return cloneNRGBA(src)
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	// Downsample for large blur radii for massive speed boost with identical visual smoothness.
	if sigma >= 8.0 && w > 120 && h > 120 {
		scale := 2
		if sigma >= 20.0 && w > 240 && h > 240 {
			scale = 4
		}
		small := scaleNRGBA(src, max(1, w/scale), max(1, h/scale), false)
		blurred := gaussianBlurNRGBA(small, sigma/float64(scale))
		return scaleNRGBA(blurred, w, h, false)
	}
	radii := boxesForGauss(sigma)
	cur := cloneNRGBA(src)
	tmp := make([]uint8, w*h*4)
	for _, r := range radii {
		if r <= 0 {
			continue
		}
		boxBlurH(cur.Pix, tmp, w, h, 4, r)
		boxBlurV(tmp, cur.Pix, w, h, 4, r)
	}
	return cur
}

func gaussianBlurAlpha(src *image.Alpha, sigma float64) *image.Alpha {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	copy(out.Pix, src.Pix)
	if sigma <= 0.4 {
		return out
	}
	radii := boxesForGauss(sigma)
	tmp := make([]uint8, w*h)
	for _, r := range radii {
		if r <= 0 {
			continue
		}
		boxBlurH(out.Pix, tmp, w, h, 1, r)
		boxBlurV(tmp, out.Pix, w, h, 1, r)
	}
	return out
}

// ---------------------------------------------------------------- Compositing & Masking

func compositeOver(dst, src *image.NRGBA, ox, oy int) {
	compositeOverAlpha(dst, src, ox, oy, 1.0)
}

func compositeOverAlpha(dst, src *image.NRGBA, ox, oy int, alphaScale float64) {
	if src == nil || alphaScale <= 0 {
		return
	}
	if alphaScale > 1.0 {
		alphaScale = 1.0
	}
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()

	x0 := max(0, ox)
	y0 := max(0, oy)
	x1 := min(dw, ox+sw)
	y1 := min(dh, oy+sh)
	if x0 >= x1 || y0 >= y1 {
		return
	}

	scale256 := uint32(math.Round(alphaScale * 256.0))
	for y := y0; y < y1; y++ {
		dRow := dst.Pix[y*dst.Stride:]
		sRow := src.Pix[(y-oy)*src.Stride:]
		for x := x0; x < x1; x++ {
			si := (x - ox) * 4
			sa := (uint32(sRow[si+3]) * scale256) >> 8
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
			da := uint32(dRow[di+3])
			invSA := 255 - sa
			outA := sa + (da*invSA+127)/255
			if outA == 0 {
				dRow[di], dRow[di+1], dRow[di+2], dRow[di+3] = 0, 0, 0, 0
				continue
			}
			daTerm := (da * invSA) / 255
			dRow[di] = uint8((uint32(sRow[si])*sa + uint32(dRow[di])*daTerm) / outA)
			dRow[di+1] = uint8((uint32(sRow[si+1])*sa + uint32(dRow[di+1])*daTerm) / outA)
			dRow[di+2] = uint8((uint32(sRow[si+2])*sa + uint32(dRow[di+2])*daTerm) / outA)
			dRow[di+3] = uint8(outA)
		}
	}
}

func pasteMasked(dst, src *image.NRGBA, mask *image.Alpha, ox, oy int) {
	if src == nil || mask == nil {
		return
	}
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	sw, sh := min(src.Bounds().Dx(), mask.Bounds().Dx()), min(src.Bounds().Dy(), mask.Bounds().Dy())
	x0 := max(0, ox)
	y0 := max(0, oy)
	x1 := min(dw, ox+sw)
	y1 := min(dh, oy+sh)
	if x0 >= x1 || y0 >= y1 {
		return
	}
	for y := y0; y < y1; y++ {
		dRow := dst.Pix[y*dst.Stride:]
		sRow := src.Pix[(y-oy)*src.Stride:]
		mRow := mask.Pix[(y-oy)*mask.Stride:]
		for x := x0; x < x1; x++ {
			sx := x - ox
			ma := uint32(mRow[sx])
			if ma == 0 {
				continue
			}
			si := sx * 4
			di := x * 4
			if ma == 255 {
				dRow[di] = sRow[si]
				dRow[di+1] = sRow[si+1]
				dRow[di+2] = sRow[si+2]
				dRow[di+3] = 255
				continue
			}
			inv := 255 - ma
			dRow[di] = uint8((uint32(sRow[si])*ma + uint32(dRow[di])*inv + 127) / 255)
			dRow[di+1] = uint8((uint32(sRow[si+1])*ma + uint32(dRow[di+1])*inv + 127) / 255)
			dRow[di+2] = uint8((uint32(sRow[si+2])*ma + uint32(dRow[di+2])*inv + 127) / 255)
			dRow[di+3] = 255
		}
	}
}

func applyAlphaMask(dst *image.NRGBA, mask *image.Alpha) {
	w := min(dst.Bounds().Dx(), mask.Bounds().Dx())
	h := min(dst.Bounds().Dy(), mask.Bounds().Dy())
	for y := 0; y < h; y++ {
		dRow := dst.Pix[y*dst.Stride:]
		mRow := mask.Pix[y*mask.Stride:]
		for x := 0; x < w; x++ {
			dRow[x*4+3] = uint8((uint32(dRow[x*4+3])*uint32(mRow[x]) + 127) / 255)
		}
	}
}

func setAlphaFromMask(dst *image.NRGBA, mask *image.Alpha) {
	w := min(dst.Bounds().Dx(), mask.Bounds().Dx())
	h := min(dst.Bounds().Dy(), mask.Bounds().Dy())
	for y := 0; y < h; y++ {
		dRow := dst.Pix[y*dst.Stride:]
		mRow := mask.Pix[y*mask.Stride:]
		for x := 0; x < w; x++ {
			dRow[x*4+3] = mRow[x]
		}
	}
}

func extractAlpha(src *image.NRGBA) *image.Alpha {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sRow := src.Pix[y*src.Stride:]
		dRow := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			dRow[x] = sRow[x*4+3]
		}
	}
	return out
}

func alphaToNRGBA(mask *image.Alpha, c rgb, alphaScale float64) *image.NRGBA {
	w, h := mask.Bounds().Dx(), mask.Bounds().Dy()
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		mRow := mask.Pix[y*mask.Stride:]
		dRow := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			a := clampU8(float64(mRow[x]) * alphaScale)
			if a == 0 {
				continue
			}
			di := x * 4
			dRow[di] = c.r
			dRow[di+1] = c.g
			dRow[di+2] = c.b
			dRow[di+3] = a
		}
	}
	return out
}

func pasteAlpha(dst, src *image.Alpha, ox, oy int) {
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	x0 := max(0, ox)
	y0 := max(0, oy)
	x1 := min(dw, ox+sw)
	y1 := min(dh, oy+sh)
	for y := y0; y < y1; y++ {
		copy(dst.Pix[y*dst.Stride+x0:y*dst.Stride+x1], src.Pix[(y-oy)*src.Stride+(x0-ox):])
	}
}

func morphRimAlpha(mask *image.Alpha, radius int, outer bool) *image.Alpha {
	if radius < 1 {
		radius = 1
	}
	w, h := mask.Bounds().Dx(), mask.Bounds().Dy()
	// Separable dilation or erosion.
	tmp := make([]uint8, w*h)
	res := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := mask.Pix[y*mask.Stride:]
		tRow := tmp[y*w:]
		for x := 0; x < w; x++ {
			val := row[x]
			x0 := max(0, x-radius)
			x1 := min(w-1, x+radius)
			for xx := x0; xx <= x1; xx++ {
				if outer {
					if row[xx] > val {
						val = row[xx]
					}
				} else {
					if row[xx] < val {
						val = row[xx]
					}
				}
			}
			tRow[x] = val
		}
	}
	for y := 0; y < h; y++ {
		y0 := max(0, y-radius)
		y1 := min(h-1, y+radius)
		dRow := res.Pix[y*res.Stride:]
		mRow := mask.Pix[y*mask.Stride:]
		for x := 0; x < w; x++ {
			val := tmp[y*w+x]
			for yy := y0; yy <= y1; yy++ {
				v := tmp[yy*w+x]
				if outer {
					if v > val {
						val = v
					}
				} else {
					if v < val {
						val = v
					}
				}
			}
			if outer {
				if val > mRow[x] {
					dRow[x] = val - mRow[x]
				}
			} else {
				if mRow[x] > val {
					dRow[x] = mRow[x] - val
				}
			}
		}
	}
	return res
}

// ---------------------------------------------------------------- SDF Shapes & Vector Primitives

// roundedRectSDF returns signed distance from rounded rectangle centered at (cx,cy) with half-extents (hx,hy) and corner radius r.
func roundedRectSDF(px, py, cx, cy, hx, hy, r float64) float64 {
	dx := math.Abs(px-cx) - (hx - r)
	dy := math.Abs(py-cy) - (hy - r)
	ax := math.Max(dx, 0)
	ay := math.Max(dy, 0)
	return math.Hypot(ax, ay) + math.Min(math.Max(dx, dy), 0) - r
}

func roundedMask(w, h, radius int) *image.Alpha {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	r := float64(max(1, radius))
	maxR := math.Min(float64(w), float64(h)) / 2.0
	if r > maxR {
		r = maxR
	}
	cx, cy := float64(w)/2.0, float64(h)/2.0
	hx, hy := float64(w)/2.0, float64(h)/2.0
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		py := float64(y) + 0.5
		row := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			d := roundedRectSDF(float64(x)+0.5, py, cx, cy, hx, hy, r)
			a := clampF(0.5-d, 0, 1)
			row[x] = uint8(a*255.0 + 0.5)
		}
	}
	return out
}

func borderLayer(w, h, radius int, col color.NRGBA, strokeWidth float64) *image.NRGBA {
	if w < 1 || h < 1 {
		return newNRGBA(1, 1, color.NRGBA{})
	}
	r := float64(max(1, radius))
	maxR := math.Min(float64(w), float64(h)) / 2.0
	if r > maxR {
		r = maxR
	}
	if strokeWidth < 0.8 {
		strokeWidth = 0.8
	}
	cx, cy := float64(w)/2.0, float64(h)/2.0
	hx, hy := float64(w)/2.0, float64(h)/2.0
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	baseA := float64(col.A)
	for y := 0; y < h; y++ {
		py := float64(y) + 0.5
		row := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			d := roundedRectSDF(float64(x)+0.5, py, cx, cy, hx, hy, r)
			// Inner stroke: inside d <= 0 and outside d >= -strokeWidth.
			if d > 1.0 || d < -strokeWidth-1.0 {
				continue
			}
			outerA := clampF(0.5-d, 0, 1)
			innerA := clampF(0.5-(d+strokeWidth), 0, 1)
			cov := clampF(outerA-innerA, 0, 1)
			if cov <= 0 {
				continue
			}
			di := x * 4
			row[di] = col.R
			row[di+1] = col.G
			row[di+2] = col.B
			row[di+3] = clampU8(cov * baseA)
		}
	}
	return out
}

func shadowLayer(canvasW, canvasH, x0, y0, x1, y1, radius int, blur, alpha, offsetY float64) *image.NRGBA {
	bw := max(1, x1-x0)
	bh := max(1, y1-y0)
	pad := int(math.Ceil(blur*3.0)) + 4
	pw := bw + pad*2
	ph := bh + pad*2
	m := image.NewAlpha(image.Rect(0, 0, pw, ph))
	rm := roundedMask(bw, bh, radius)
	pasteAlpha(m, rm, pad, pad)
	bm := gaussianBlurAlpha(m, max(0.6, blur))
	small := alphaToNRGBA(bm, rgb{0, 0, 0}, alpha)
	full := image.NewNRGBA(image.Rect(0, 0, canvasW, canvasH))
	compositeOver(full, small, x0-pad, y0+int(math.Round(offsetY))-pad)
	return full
}

type pointF struct{ x, y float64 }

// polygonMask rasterizes a convex/simple polygon with 3x3 supersampled anti-aliasing.
func polygonMask(w, h int, pts []pointF) *image.Alpha {
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	if len(pts) < 3 {
		return out
	}
	minX, maxX := pts[0].x, pts[0].x
	minY, maxY := pts[0].y, pts[0].y
	for _, p := range pts[1:] {
		if p.x < minX {
			minX = p.x
		}
		if p.x > maxX {
			maxX = p.x
		}
		if p.y < minY {
			minY = p.y
		}
		if p.y > maxY {
			maxY = p.y
		}
	}
	ix0 := max(0, int(math.Floor(minX))-1)
	iy0 := max(0, int(math.Floor(minY))-1)
	ix1 := min(w, int(math.Ceil(maxX))+1)
	iy1 := min(h, int(math.Ceil(maxY))+1)
	const ss = 3
	const invSamples = 255.0 / float64(ss*ss)

	pointInPoly := func(px, py float64) bool {
		inside := false
		j := len(pts) - 1
		for i := 0; i < len(pts); i++ {
			yi, yj := pts[i].y, pts[j].y
			if (yi > py) != (yj > py) {
				xi, xj := pts[i].x, pts[j].x
				if px < (xj-xi)*(py-yi)/(yj-yi)+xi {
					inside = !inside
				}
			}
			j = i
		}
		return inside
	}

	for y := iy0; y < iy1; y++ {
		row := out.Pix[y*out.Stride:]
		for x := ix0; x < ix1; x++ {
			hits := 0
			for sy := 0; sy < ss; sy++ {
				py := float64(y) + (float64(sy)+0.5)/float64(ss)
				for sx := 0; sx < ss; sx++ {
					px := float64(x) + (float64(sx)+0.5)/float64(ss)
					if pointInPoly(px, py) {
						hits++
					}
				}
			}
			if hits > 0 {
				row[x] = clampU8(float64(hits)*invSamples + 0.5)
			}
		}
	}
	return out
}

func fillPolygonOver(dst *image.NRGBA, pts []pointF, col color.NRGBA) {
	if len(pts) < 3 {
		return
	}
	mask := polygonMask(dst.Bounds().Dx(), dst.Bounds().Dy(), pts)
	layer := alphaToNRGBA(mask, rgb{col.R, col.G, col.B}, float64(col.A)/255.0)
	compositeOver(dst, layer, 0, 0)
}

func drawHLine(dst *image.NRGBA, x0, x1, y, thickness int, col color.NRGBA) {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if thickness < 1 {
		thickness = 1
	}
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	x0 = max(0, x0)
	x1 = min(w, x1)
	yStart := max(0, y-thickness/2)
	yEnd := min(h, yStart+thickness)
	sa := uint32(col.A)
	inv := 255 - sa
	for yy := yStart; yy < yEnd; yy++ {
		row := dst.Pix[yy*dst.Stride:]
		for xx := x0; xx < x1; xx++ {
			di := xx * 4
			row[di] = uint8((uint32(col.R)*sa + uint32(row[di])*inv + 127) / 255)
			row[di+1] = uint8((uint32(col.G)*sa + uint32(row[di+1])*inv + 127) / 255)
			row[di+2] = uint8((uint32(col.B)*sa + uint32(row[di+2])*inv + 127) / 255)
			row[di+3] = 255
		}
	}
}

func drawVLine(dst *image.NRGBA, x, y0, y1, thickness int, col color.NRGBA) {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if thickness < 1 {
		thickness = 1
	}
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	y0 = max(0, y0)
	y1 = min(h, y1)
	xStart := max(0, x-thickness/2)
	xEnd := min(w, xStart+thickness)
	sa := uint32(col.A)
	inv := 255 - sa
	for yy := y0; yy < y1; yy++ {
		row := dst.Pix[yy*dst.Stride:]
		for xx := xStart; xx < xEnd; xx++ {
			di := xx * 4
			row[di] = uint8((uint32(col.R)*sa + uint32(row[di])*inv + 127) / 255)
			row[di+1] = uint8((uint32(col.G)*sa + uint32(row[di+1])*inv + 127) / 255)
			row[di+2] = uint8((uint32(col.B)*sa + uint32(row[di+2])*inv + 127) / 255)
			row[di+3] = 255
		}
	}
}

func playBadge(diameter float64, ring, glass color.NRGBA) *image.NRGBA {
	d := max(8, int(math.Round(diameter)))
	out := image.NewNRGBA(image.Rect(0, 0, d, d))
	cx, cy := float64(d)/2.0, float64(d)/2.0
	rad := float64(d)/2.0 - 0.5
	ringW := math.Max(1.2, float64(d)/34.0)

	// Circle glass fill + crisp ring outline via SDF.
	for y := 0; y < d; y++ {
		py := float64(y) + 0.5
		row := out.Pix[y*out.Stride:]
		for x := 0; x < d; x++ {
			dist := math.Hypot(float64(x)+0.5-cx, py-cy)
			fillCov := clampF(rad+0.5-dist, 0, 1)
			ringCov := clampF(rad+0.5-dist, 0, 1) - clampF(rad-ringW+0.5-dist, 0, 1)
			ringCov = clampF(ringCov, 0, 1)
			if fillCov <= 0 {
				continue
			}
			// Composite ring over glass.
			ga := (float64(glass.A) / 255.0) * fillCov
			ra := (float64(ring.A) / 255.0) * ringCov
			outA := ra + ga*(1.0-ra)
			if outA <= 0 {
				continue
			}
			r := (float64(ring.R)*ra + float64(glass.R)*ga*(1.0-ra)) / outA
			g := (float64(ring.G)*ra + float64(glass.G)*ga*(1.0-ra)) / outA
			b := (float64(ring.B)*ra + float64(glass.B)*ga*(1.0-ra)) / outA
			di := x * 4
			row[di] = clampU8(r)
			row[di+1] = clampU8(g)
			row[di+2] = clampU8(b)
			row[di+3] = clampU8(outA * 255.0)
		}
	}
	// Play triangle.
	tr := float64(d) * 0.17
	tcx, tcy := float64(d)*0.52, float64(d)*0.50
	tri := []pointF{
		{tcx - tr*0.62, tcy - tr},
		{tcx - tr*0.62, tcy + tr},
		{tcx + tr, tcy},
	}
	fillPolygonOver(out, tri, ring)
	return out
}

func playChip(height, width float64, fill, icon rgb) *image.NRGBA {
	h := max(10, int(math.Round(height)))
	w := max(12, int(math.Round(width)))
	if width <= 0 {
		w = max(12, int(math.Round(height*1.5)))
	}
	rad := max(2, int(math.Round(float64(h)*0.28)))
	mask := roundedMask(w, h, rad)
	out := alphaToNRGBA(mask, fill, 1.0)
	tr := float64(h) * 0.20
	tcx, tcy := float64(w)*0.51, float64(h)*0.50
	tri := []pointF{
		{tcx - tr*0.62, tcy - tr},
		{tcx - tr*0.62, tcy + tr},
		{tcx + tr, tcy},
	}
	fillPolygonOver(out, tri, icon.rgba(255))
	return out
}

// ---------------------------------------------------------------- Sweep / Sheen Light Effects

func sweepSheen(w, h int, t, phaseOffset, strength, period, slant float64) *image.NRGBA {
	var center, env float64
	if period > 1.0 {
		u := math.Mod(t, 1.0)
		if u < 0 {
			u += 1.0
		}
		shift := math.Mod(phaseOffset, 1.0) * 0.48
		start := 0.12 + shift
		const span = 0.22
		if u <= start || u >= start+span {
			return nil
		}
		local := (u - start) / span
		env = math.Pow(math.Sin(local*math.Pi), 1.35)
		center = -0.35 + local*1.70
	} else {
		amt := 0.5 + 0.5*math.Sin((t/math.Max(1e-4, period)+phaseOffset)*2.0*math.Pi)
		if amt < 0.16 {
			return nil
		}
		center = -0.35 + amt*1.70
		env = math.Min(1.0, (amt-0.1)*2.2)
	}

	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	invW := 1.0 / float64(max(1, w-1))
	invH := 1.0 / float64(max(1, h-1))
	scale := strength * env * 255.0
	for y := 0; y < h; y++ {
		yn := float64(y) * invH * slant
		row := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			d := (float64(x)*invW + yn - center) / 0.16
			band := math.Exp(-(d * d))
			a := clampU8(band * scale)
			if a == 0 {
				continue
			}
			di := x * 4
			row[di] = 255
			row[di+1] = 255
			row[di+2] = 255
			row[di+3] = a
		}
	}
	return out
}

func glassSheen(w, h int, mask *image.Alpha, phase, period, offset, strength float64) *image.NRGBA {
	sh := sweepSheen(w, h, phase, offset, strength, period, 0.35)
	if sh == nil {
		return nil
	}
	applyAlphaMask(sh, mask)
	return sh
}

// ---------------------------------------------------------------- Perspective Warp & Rotation

func solve8x8(a [8][8]float64, b [8]float64) ([8]float64, bool) {
	var x [8]float64
	for col := 0; col < 8; col++ {
		pivot := col
		maxVal := math.Abs(a[col][col])
		for row := col + 1; row < 8; row++ {
			if v := math.Abs(a[row][col]); v > maxVal {
				maxVal = v
				pivot = row
			}
		}
		if maxVal < 1e-12 {
			return x, false
		}
		if pivot != col {
			a[col], a[pivot] = a[pivot], a[col]
			b[col], b[pivot] = b[pivot], b[col]
		}
		diag := a[col][col]
		for row := col + 1; row < 8; row++ {
			f := a[row][col] / diag
			for k := col; k < 8; k++ {
				a[row][k] -= f * a[col][k]
			}
			b[row] -= f * b[col]
		}
	}
	for row := 7; row >= 0; row-- {
		s := b[row]
		for k := row + 1; k < 8; k++ {
			s -= a[row][k] * x[k]
		}
		x[row] = s / a[row][row]
	}
	return x, true
}

func sampleBilinear(src *image.NRGBA, u, v float64) (r, g, b, a float64) {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if u < 0 || v < 0 || u > float64(sw-1) || v > float64(sh-1) {
		// Edge anti-aliasing within 1px border.
		if u < -0.5 || v < -0.5 || u > float64(sw)-0.5 || v > float64(sh)-0.5 {
			return 0, 0, 0, 0
		}
		u = clampF(u, 0, float64(sw-1))
		v = clampF(v, 0, float64(sh-1))
	}
	x0 := int(math.Floor(u))
	y0 := int(math.Floor(v))
	x1 := min(sw-1, x0+1)
	y1 := min(sh-1, y0+1)
	fx := u - float64(x0)
	fy := v - float64(y0)
	w00 := (1 - fx) * (1 - fy)
	w10 := fx * (1 - fy)
	w01 := (1 - fx) * fy
	w11 := fx * fy
	i00 := y0*src.Stride + x0*4
	i10 := y0*src.Stride + x1*4
	i01 := y1*src.Stride + x0*4
	i11 := y1*src.Stride + x1*4
	p := src.Pix
	r = float64(p[i00])*w00 + float64(p[i10])*w10 + float64(p[i01])*w01 + float64(p[i11])*w11
	g = float64(p[i00+1])*w00 + float64(p[i10+1])*w10 + float64(p[i01+1])*w01 + float64(p[i11+1])*w11
	b = float64(p[i00+2])*w00 + float64(p[i10+2])*w10 + float64(p[i01+2])*w01 + float64(p[i11+2])*w11
	a = float64(p[i00+3])*w00 + float64(p[i10+3])*w10 + float64(p[i01+3])*w01 + float64(p[i11+3])*w11
	return
}

// warpOnto maps src onto quad [TL, TR, BR, BL] on dst with 2x2 supersampling and optional brightness shade.
func warpOnto(dst, src *image.NRGBA, quad [4]pointF, shade float64) {
	dw, dh := dst.Bounds().Dx(), dst.Bounds().Dy()
	sw, sh := float64(src.Bounds().Dx()), float64(src.Bounds().Dy())
	minX, maxX := quad[0].x, quad[0].x
	minY, maxY := quad[0].y, quad[0].y
	for i := 1; i < 4; i++ {
		if quad[i].x < minX {
			minX = quad[i].x
		}
		if quad[i].x > maxX {
			maxX = quad[i].x
		}
		if quad[i].y < minY {
			minY = quad[i].y
		}
		if quad[i].y > maxY {
			maxY = quad[i].y
		}
	}
	x0 := max(0, int(math.Floor(minX)))
	y0 := max(0, int(math.Floor(minY)))
	x1 := min(dw, int(math.Ceil(maxX)))
	y1 := min(dh, int(math.Ceil(maxY)))
	if x0 >= x1 || y0 >= y1 {
		return
	}

	srcCorners := [4]pointF{{0, 0}, {sw, 0}, {sw, sh}, {0, sh}}
	var mat [8][8]float64
	var rhs [8]float64
	for i := 0; i < 4; i++ {
		xp, yp := quad[i].x, quad[i].y
		up, vp := srcCorners[i].x, srcCorners[i].y
		mat[2*i] = [8]float64{xp, yp, 1, 0, 0, 0, -up * xp, -up * yp}
		rhs[2*i] = up
		mat[2*i+1] = [8]float64{0, 0, 0, xp, yp, 1, -vp * xp, -vp * yp}
		rhs[2*i+1] = vp
	}
	c, ok := solve8x8(mat, rhs)
	if !ok {
		return
	}

	offsets := [4][2]float64{{0.25, 0.25}, {0.75, 0.25}, {0.25, 0.75}, {0.75, 0.75}}
	for y := y0; y < y1; y++ {
		dRow := dst.Pix[y*dst.Stride:]
		for x := x0; x < x1; x++ {
			var accR, accG, accB, accA float64
			for _, off := range offsets {
				px := float64(x) + off[0]
				py := float64(y) + off[1]
				den := c[6]*px + c[7]*py + 1.0
				if math.Abs(den) < 1e-9 {
					continue
				}
				u := (c[0]*px + c[1]*py + c[2]) / den
				v := (c[3]*px + c[4]*py + c[5]) / den
				if u < 0 || v < 0 || u >= sw || v >= sh {
					continue
				}
				sr, sg, sb, sa := sampleBilinear(src, u-0.5, v-0.5)
				if sa <= 0 {
					continue
				}
				fa := sa / 255.0
				accR += sr * fa
				accG += sg * fa
				accB += sb * fa
				accA += sa
			}
			if accA <= 0.5 {
				continue
			}
			sa := accA * 0.25
			if sa > 255 {
				sa = 255
			}
			norm := 255.0 / accA
			sr := clampU8(accR * norm * shade)
			sg := clampU8(accG * norm * shade)
			sb := clampU8(accB * norm * shade)
			saU := uint32(sa + 0.5)
			di := x * 4
			if saU >= 255 {
				dRow[di] = sr
				dRow[di+1] = sg
				dRow[di+2] = sb
				dRow[di+3] = 255
			} else {
				inv := 255 - saU
				dRow[di] = uint8((uint32(sr)*saU + uint32(dRow[di])*inv + 127) / 255)
				dRow[di+1] = uint8((uint32(sg)*saU + uint32(dRow[di+1])*inv + 127) / 255)
				dRow[di+2] = uint8((uint32(sb)*saU + uint32(dRow[di+2])*inv + 127) / 255)
				dRow[di+3] = 255
			}
		}
	}
}

// rotateExpanded rotates src by angleRad (positive = clockwise on screen) into an expanded canvas.
func rotateExpanded(src *image.NRGBA, angleRad, shade float64) *image.NRGBA {
	sw, sh := float64(src.Bounds().Dx()), float64(src.Bounds().Dy())
	cosA, sinA := math.Cos(angleRad), math.Sin(angleRad)
	dw := max(1, int(math.Ceil(math.Abs(sw*cosA)+math.Abs(sh*sinA))))
	dh := max(1, int(math.Ceil(math.Abs(sw*sinA)+math.Abs(sh*cosA))))
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	scx, scy := sw/2.0, sh/2.0
	dcx, dcy := float64(dw)/2.0, float64(dh)/2.0
	for y := 0; y < dh; y++ {
		dy := float64(y) + 0.5 - dcy
		dRow := dst.Pix[y*dst.Stride:]
		for x := 0; x < dw; x++ {
			dx := float64(x) + 0.5 - dcx
			u := dx*cosA + dy*sinA + scx - 0.5
			v := -dx*sinA + dy*cosA + scy - 0.5
			if u < -0.5 || v < -0.5 || u > sw-0.5 || v > sh-0.5 {
				continue
			}
			r, g, b, a := sampleBilinear(src, u, v)
			if a <= 0.5 {
				continue
			}
			di := x * 4
			dRow[di] = clampU8(r * shade)
			dRow[di+1] = clampU8(g * shade)
			dRow[di+2] = clampU8(b * shade)
			dRow[di+3] = clampU8(a)
		}
	}
	return dst
}

// ---------------------------------------------------------------- Smart Framing & Picture Selection

type sourceImg struct {
	img     *image.NRGBA
	w, h    int
	aspect  float64
	profX   []float64
	profY   []float64
	hasProf bool
}

func newSourceImg(img image.Image) *sourceImg {
	n := toNRGBA(img)
	w, h := n.Bounds().Dx(), n.Bounds().Dy()
	return &sourceImg{
		img:    n,
		w:      w,
		h:      h,
		aspect: float64(w) / float64(max(1, h)),
	}
}

func (s *sourceImg) ensureProfiles() {
	if s.hasProf {
		return
	}
	const n = 64
	thumb := scaleNRGBA(s.img, n, n, false)
	s.profX = make([]float64, n)
	s.profY = make([]float64, n)
	pix := thumb.Pix
	val := func(x, y int) (v, sat float64) {
		i := (y*n + x) * 4
		r, g, b := float64(pix[i]), float64(pix[i+1]), float64(pix[i+2])
		mx := math.Max(r, math.Max(g, b))
		mn := math.Min(r, math.Min(g, b))
		v = mx
		if mx > 0 {
			sat = (mx - mn) / mx * 255.0
		}
		return
	}
	for y := 0; y < n; y++ {
		weight := 1.0
		if s.aspect < 1.0 {
			// Portrait poster: downweight bottom title area.
			weight = 1.0 - 0.55*(float64(y)/float64(n-1))
		}
		for x := 0; x < n; x++ {
			v, sat := val(x, y)
			vx, _ := val(max(0, x-1), y)
			vy, _ := val(x, max(0, y-1))
			e := (math.Abs(v-vx) + math.Abs(v-vy) + sat*0.12) * weight
			s.profX[x] += e
			s.profY[y] += e
		}
	}
	s.hasProf = true
}

func (s *sourceImg) window(targetAspect float64) (x0, y0, x1, y1, fx, fy float64) {
	axis := 0 // 0 = crop horizontally, 1 = crop vertically
	length := targetAspect / s.aspect
	if s.aspect < targetAspect {
		axis = 1
		length = s.aspect / targetAspect
	}
	if length >= 0.96 {
		m := (1.0 - length) / 2.0
		if axis == 0 {
			return m, 0, 1 - m, 1, 0.5, 0.42
		}
		return 0, m, 1, 1 - m, 0.5, 0.42
	}
	s.ensureProfiles()
	prof := s.profX
	if axis == 1 {
		prof = s.profY
	}
	n := len(prof)
	cum := make([]float64, n+1)
	for i := 0; i < n; i++ {
		cum[i+1] = cum[i] + prof[i]
	}
	total := math.Max(1e-6, cum[n])
	interp := func(pos float64) float64 {
		fp := clampF(pos*float64(n), 0, float64(n))
		i := int(math.Floor(fp))
		if i >= n {
			return cum[n]
		}
		return cum[i] + (cum[i+1]-cum[i])*(fp-float64(i))
	}

	middle := (1.0 - length) * 0.5
	if axis == 1 {
		middle = (1.0 - length) * 0.36
	}
	bestStart := middle
	bestScore := -1e9
	const steps = 65
	for i := 0; i < steps; i++ {
		st := (1.0 - length) * float64(i) / float64(steps-1)
		en := st + length
		content := (interp(en) - interp(st)) / total
		bias := 0.15 * math.Abs(st-middle) / math.Max(1e-6, 1.0-length)
		sc := content - bias
		if sc > bestScore {
			bestScore = sc
			bestStart = st
		}
	}
	end := bestStart + length
	fx, fy = 0.5, 0.42
	if axis == 0 {
		// Find peak content x inside window for Gallery narrow-strip focus.
		i0 := max(0, int(bestStart*float64(n)))
		i1 := min(n, max(i0+1, int(math.Ceil(end*float64(n)))))
		bestIdx := (i0 + i1) / 2
		bestVal := -1.0
		for i := i0; i < i1; i++ {
			sum := 0.0
			for k := max(i0, i-2); k <= min(i1-1, i+2); k++ {
				sum += prof[k]
			}
			if sum > bestVal {
				bestVal = sum
				bestIdx = i
			}
		}
		fx = clampF((float64(bestIdx-i0)+0.5)/float64(max(1, i1-i0)), 0.15, 0.85)
		return bestStart, 0, end, 1, fx, fy
	}
	return 0, bestStart, 1, end, fx, fy
}

func (s *sourceImg) cropBox(w, h int, x0, y0, x1, y1 float64) *image.NRGBA {
	sr := image.Rect(
		int(math.Round(x0*float64(s.w))),
		int(math.Round(y0*float64(s.h))),
		int(math.Round(x1*float64(s.w))),
		int(math.Round(y1*float64(s.h))),
	)
	return cropAndScaleNRGBA(s.img, sr, w, h, true)
}

func (s *sourceImg) blurredFill(w, h int, brightness float64) *image.NRGBA {
	sw, sh := max(1, w/4), max(1, h/4)
	x0, y0, x1, y1, _, _ := s.window(float64(w) / float64(max(1, h)))
	small := s.cropBox(sw, sh, x0, y0, x1, y1)
	blurred := gaussianBlurNRGBA(small, math.Max(2.0, float64(sh)*0.07))
	up := scaleNRGBA(blurred, w, h, false)
	return adjustBrightness(up, brightness)
}

func (s *sourceImg) contained(w, h int, anchor float64) (*image.NRGBA, float64) {
	shownW := min(w, max(1, int(math.Round(float64(h)*s.aspect))))
	shown := scaleNRGBA(s.img, shownW, h, true)
	left := int(math.Round(clampF(anchor*float64(w)-float64(shownW)/2.0, 0, float64(w-shownW))))
	canvas := s.blurredFill(w, h, 0.5)
	feather := math.Max(1.0, float64(shownW)*0.07)
	mask := image.NewAlpha(image.Rect(0, 0, shownW, h))
	ramp := make([]uint8, shownW)
	for x := 0; x < shownW; x++ {
		d := math.Min(float64(x), float64(shownW-1-x)) / feather
		ramp[x] = clampU8(smoothstep(d) * 255.0)
	}
	for y := 0; y < h; y++ {
		copy(mask.Pix[y*mask.Stride:y*mask.Stride+shownW], ramp)
	}
	pasteMasked(canvas, shown, mask, left, 0)
	return canvas, (float64(left) + float64(shownW)/2.0) / float64(max(1, w))
}

type pictureItem struct {
	sources []*sourceImg
}

func (p *pictureItem) main() *sourceImg {
	return p.sources[0]
}

func (p *pictureItem) pick(aspect float64, clean bool) *sourceImg {
	if clean {
		for _, s := range p.sources {
			if s.aspect > 1.15 {
				return s
			}
		}
	}
	best := p.sources[0]
	bestDist := math.Abs(math.Log(best.aspect / math.Max(1e-4, aspect)))
	for _, s := range p.sources[1:] {
		d := math.Abs(math.Log(s.aspect / math.Max(1e-4, aspect)))
		if d < bestDist {
			best = s
			bestDist = d
		}
	}
	return best
}

func (p *pictureItem) framed(w, h int, anchor float64, clean bool) (*image.NRGBA, float64, float64) {
	aspect := float64(w) / float64(max(1, h))
	src := p.pick(aspect, clean)
	if src.aspect <= 1.05 && src.aspect/aspect < 0.6 {
		img, fx := src.contained(w, h, anchor)
		return img, fx, 0.42
	}
	x0, y0, x1, y1, fx, fy := src.window(aspect)
	return src.cropBox(w, h, x0, y0, x1, y1), fx, fy
}

func (p *pictureItem) cover(w, h int) *image.NRGBA {
	aspect := float64(w) / float64(max(1, h))
	src := p.pick(aspect, false)
	x0, y0, x1, y1, _, _ := src.window(aspect)
	return src.cropBox(w, h, x0, y0, x1, y1)
}

// ErrNoUsableImages is returned when real cover rendering receives zero usable input images
// and AllowSyntheticPlaceholder is false.
var ErrNoUsableImages = errors.New("没有可用的封面素材图像，已中止渲染以保护现有封面")

// buildPictures wraps input images (+ optional AltImages paired by exact index i).
// Synthetic studio gradient plates are ONLY generated when allowSynthetic is true (live preview / examples).
func buildPictures(images, altImages []image.Image, minCount int, aspectHint string, allowSynthetic bool) ([]*pictureItem, error) {
	var pics []*pictureItem
	for i, img := range images {
		if img == nil {
			continue
		}
		srcs := []*sourceImg{newSourceImg(img)}
		if i < len(altImages) && altImages[i] != nil {
			srcs = append(srcs, newSourceImg(altImages[i]))
		}
		pics = append(pics, &pictureItem{sources: srcs})
	}
	if len(pics) > 0 {
		return pics, nil
	}
	if !allowSynthetic {
		return nil, ErrNoUsableImages
	}
	// Synthetic studio gradient plates (explicitly opted in for previews & examples).
	if minCount < 1 {
		minCount = 4
	}
	pw, ph := 640, 360
	if aspectHint == "poster" {
		pw, ph = 420, 630
	}
	palettes := [][2]rgb{
		{{22, 34, 52}, {58, 122, 138}},
		{{38, 24, 52}, {132, 68, 118}},
		{{20, 44, 42}, {56, 148, 126}},
		{{48, 32, 24}, {154, 96, 54}},
		{{26, 30, 56}, {82, 92, 168}},
		{{42, 24, 34}, {148, 62, 82}},
		{{20, 38, 48}, {64, 136, 152}},
		{{36, 36, 28}, {122, 134, 78}},
	}
	for i := 0; i < minCount; i++ {
		pal := palettes[i%len(palettes)]
		plate := makeStudioPlate(pw, ph, pal[0], pal[1], float64(i)*0.7)
		pics = append(pics, &pictureItem{sources: []*sourceImg{newSourceImg(plate)}})
	}
	return pics, nil
}

func makeStudioPlate(w, h int, c0, c1 rgb, seed float64) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx := 0.35 + 0.3*math.Abs(math.Sin(seed+0.8))
	cy := 0.30 + 0.3*math.Abs(math.Cos(seed+0.4))
	for y := 0; y < h; y++ {
		yn := float64(y) / float64(max(1, h-1))
		row := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			xn := float64(x) / float64(max(1, w-1))
			grad := clampF(0.65*xn+0.35*yn, 0, 1)
			d := math.Hypot((xn-cx)*1.2, (yn-cy)*1.2)
			glow := math.Exp(-d*d*4.5) * 0.45
			base := mixRGB(c0, c1, clampF(grad+glow, 0, 1))
			// Subtle diagonal sheen lines for visual texture.
			stripe := 1.0 + 0.06*math.Sin((xn*4.0+yn*2.5+seed)*math.Pi)
			di := x * 4
			row[di] = clampU8(float64(base.r) * stripe)
			row[di+1] = clampU8(float64(base.g) * stripe)
			row[di+2] = clampU8(float64(base.b) * stripe)
			row[di+3] = 255
		}
	}
	return out
}
