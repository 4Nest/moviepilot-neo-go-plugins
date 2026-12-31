package render

import (
	"image"
	"math"
)

// ---------------------------------------------------------------- OKLab / OKLCH Color Science

func normHue(h float64) float64 {
	h = math.Mod(h, 360.0)
	if h < 0 {
		h += 360.0
	}
	return h
}

func hueDistance(a, b float64) float64 {
	d := math.Mod(a-b+180.0, 360.0)
	if d < 0 {
		d += 360.0
	}
	return math.Abs(d - 180.0)
}

func hueSignedDelta(a, b float64) float64 {
	d := math.Mod(a-b+180.0, 360.0)
	if d < 0 {
		d += 360.0
	}
	return d - 180.0
}

func srgbToLinear(v float64) float64 {
	v /= 255.0
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func linearToSRGBFloat(v float64) float64 {
	v = clampF(v, 0, 1)
	if v <= 0.0031308 {
		return v * 12.92
	}
	return 1.055*math.Pow(v, 1.0/2.4) - 0.055
}

func linearToSRGB(v float64) uint8 {
	return clampU8(math.Round(linearToSRGBFloat(v) * 255.0))
}

func rgbToOklab(c rgb) (l, a, b float64) {
	red := srgbToLinear(float64(c.r))
	green := srgbToLinear(float64(c.g))
	blue := srgbToLinear(float64(c.b))

	longC := math.Cbrt(0.4122214708*red + 0.5363325363*green + 0.0514459929*blue)
	medC := math.Cbrt(0.2119034982*red + 0.6806995451*green + 0.1073969566*blue)
	shortC := math.Cbrt(0.0883024619*red + 0.2817188376*green + 0.6299787005*blue)

	l = 0.2104542553*longC + 0.7936177850*medC - 0.0040720468*shortC
	a = 1.9779984951*longC - 2.4285922050*medC + 0.4505937099*shortC
	b = 0.0259040371*longC + 0.7827717662*medC - 0.8086757660*shortC
	return
}

// oklchToRGB converts OKLCH (L in 0..1, C >= 0, H in degrees) to sRGB,
// reducing only chroma when out of gamut so perceived lightness and hue stay consistent.
func oklchToRGB(lightness, chroma, hueDeg float64) rgb {
	angle := hueDeg * math.Pi / 180.0
	cosA, sinA := math.Cos(angle), math.Sin(angle)
	var r, g, b float64
	for i := 0; i < 30; i++ {
		aAxis := chroma * cosA
		bAxis := chroma * sinA
		lv := lightness + 0.3963377774*aAxis + 0.2158037573*bAxis
		mv := lightness - 0.1055613458*aAxis - 0.0638541728*bAxis
		sv := lightness - 0.0894841775*aAxis - 1.2914855480*bAxis
		longC := lv * lv * lv
		medC := mv * mv * mv
		shortC := sv * sv * sv
		r = 4.0767416621*longC - 3.3077115913*medC + 0.2309699292*shortC
		g = -1.2684380046*longC + 2.6097574011*medC - 0.3413193965*shortC
		b = -0.0041960863*longC - 0.7034186147*medC + 1.7076147010*shortC
		if r >= -0.001 && r <= 1.001 && g >= -0.001 && g <= 1.001 && b >= -0.001 && b <= 1.001 {
			break
		}
		chroma *= 0.9
	}
	return rgb{linearToSRGB(r), linearToSRGB(g), linearToSRGB(b)}
}

// oklchToRGBFloat is a faster gamut-mapped conversion returning sRGB floats in [0, 255].
func oklchToRGBFloat(lightness, chroma, hueDeg float64) (rf, gf, bf float64) {
	angle := hueDeg * math.Pi / 180.0
	cosA, sinA := math.Cos(angle), math.Sin(angle)
	var r, g, b float64
	for i := 0; i < 12; i++ {
		aAxis := chroma * cosA
		bAxis := chroma * sinA
		lv := lightness + 0.3963377774*aAxis + 0.2158037573*bAxis
		mv := lightness - 0.1055613458*aAxis - 0.0638541728*bAxis
		sv := lightness - 0.0894841775*aAxis - 1.2914855480*bAxis
		longC := lv * lv * lv
		medC := mv * mv * mv
		shortC := sv * sv * sv
		r = 4.0767416621*longC - 3.3077115913*medC + 0.2309699292*shortC
		g = -1.2684380046*longC + 2.6097574011*medC - 0.3413193965*shortC
		b = -0.0041960863*longC - 0.7034186147*medC + 1.7076147010*shortC
		if r >= -0.001 && r <= 1.001 && g >= -0.001 && g <= 1.001 && b >= -0.001 && b <= 1.001 {
			break
		}
		chroma *= 0.85
	}
	return linearToSRGBFloat(r) * 255.0, linearToSRGBFloat(g) * 255.0, linearToSRGBFloat(b) * 255.0
}

// settledHue shifts hues that turn muddy when darkened (yellow -> rust orange, yellow-green -> forest green).
func settledHue(hue float64) float64 {
	hue = normHue(hue)
	if hue >= 72.0 && hue < 100.0 {
		return 46.0
	}
	if hue >= 100.0 && hue < 142.0 {
		return 152.0
	}
	return hue
}

// oklchPalette is a perceptually balanced tonal ramp derived from a single poster hue.
type oklchPalette struct {
	block  rgb
	ground rgb
	field  rgb
	stub   rgb
	dot    rgb
	soft   rgb
	hue    float64
	vivid  float64
}

func (p oklchPalette) tone(lightness, chroma, shift float64) rgb {
	h := normHue(p.hue + shift)
	if lightness < 0.6 {
		h = settledHue(h)
	}
	return oklchToRGB(lightness, chroma*p.vivid, h)
}

func paletteAt(hue, vivid float64) oklchPalette {
	hue = normHue(hue)
	dark := settledHue(hue)
	return oklchPalette{
		block:  oklchToRGB(0.40, 0.12*vivid, dark),
		ground: oklchToRGB(0.17, 0.035*vivid, dark),
		field:  oklchToRGB(0.30, 0.075*vivid, dark),
		stub:   oklchToRGB(0.50, 0.13*vivid, dark),
		dot:    oklchToRGB(0.65, 0.13*vivid, dark),
		soft:   oklchToRGB(0.87, 0.075*vivid, hue),
		hue:    hue,
		vivid:  vivid,
	}
}

func paletteFromHueSat(hsvHue, sat float64, ok bool) oklchPalette {
	if !ok {
		return paletteAt(255.0, 0.7)
	}
	_, aAxis, bAxis := rgbToOklab(hsvToRGB(hsvHue, math.Max(0.55, sat), 0.9))
	hue := normHue(math.Atan2(bAxis, aAxis) * 180.0 / math.Pi)
	vivid := clampF((sat-0.12)/0.5, 0.4, 1.0)
	return paletteAt(hue, vivid)
}

// ---------------------------------------------------------------- Poster Hue Extraction

func thumbnail72(img *image.NRGBA) *image.NRGBA {
	if img == nil {
		return newNRGBA(1, 1, rgb{0, 0, 0}.rgba(255))
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= 72 && h <= 72 {
		return img
	}
	if w >= h {
		nh := max(1, int(math.Round(float64(h)*72.0/float64(max(1, w)))))
		return scaleNRGBA(img, 72, nh, false)
	}
	nw := max(1, int(math.Round(float64(w)*72.0/float64(max(1, h)))))
	return scaleNRGBA(img, nw, 72, false)
}

type hueHistSample struct {
	bins   [36]float64
	spread [36]float64
	pixBin []int
	pixHue []float64
	pixSat []float64
	pixWt  []float64
	valid  bool
}

func analyzePosterHues(img *image.NRGBA) hueHistSample {
	small := thumbnail72(img)
	w, h := small.Bounds().Dx(), small.Bounds().Dy()
	n := w * h
	if n == 0 {
		return hueHistSample{}
	}
	res := hueHistSample{
		pixBin: make([]int, n),
		pixHue: make([]float64, n),
		pixSat: make([]float64, n),
		pixWt:  make([]float64, n),
	}
	const bins = 36
	var totalWt float64
	idx := 0
	for y := 0; y < h; y++ {
		row := small.Pix[y*small.Stride:]
		for x := 0; x < w; x++ {
			di := x * 4
			hh, ss, vv := rgbToHSV(rgb{row[di], row[di+1], row[di+2]})
			wt := math.Pow(ss, 1.4) * clampF((vv-0.12)/0.45, 0, 1)
			if hh < 0.11 && ss > 0.12 && ss < 0.62 && vv > 0.3 {
				wt *= 0.3
			}
			b := int(hh*bins) % bins
			if b < 0 {
				b += bins
			}
			res.pixBin[idx] = b
			res.pixHue[idx] = hh
			res.pixSat[idx] = ss
			res.pixWt[idx] = wt
			res.bins[b] += wt
			totalWt += wt
			idx++
		}
	}
	if totalWt < 0.035*float64(n) {
		return hueHistSample{}
	}
	for b := 0; b < bins; b++ {
		p1 := (b + 1) % bins
		m1 := (b + bins - 1) % bins
		p2 := (b + 2) % bins
		m2 := (b + bins - 2) % bins
		res.spread[b] = res.bins[b] + 0.6*(res.bins[p1]+res.bins[m1]) + 0.25*(res.bins[p2]+res.bins[m2])
	}
	res.valid = true
	return res
}

func circularBinDist(a, b, bins int) int {
	d := (a - b + bins/2) % bins
	if d < 0 {
		d += bins
	}
	return absInt(d - bins/2)
}

// posterHueSignature extracts the dominant HSV (hue, sat) cluster of a poster,
// downweighting skin tones and rejecting near-achromatic images.
func posterHueSignature(img *image.NRGBA) (hue, sat float64, ok bool) {
	h := analyzePosterHues(img)
	if !h.valid {
		return 0, 0, false
	}
	const bins = 36
	peak := 0
	for b := 1; b < bins; b++ {
		if h.spread[b] > h.spread[peak] {
			peak = b
		}
	}
	var sinSum, cosSum, satSum, wtSum float64
	for i, bin := range h.pixBin {
		if circularBinDist(bin, peak, bins) <= 1 {
			wt := h.pixWt[i]
			ang := h.pixHue[i] * 2.0 * math.Pi
			sinSum += wt * math.Sin(ang)
			cosSum += wt * math.Cos(ang)
			satSum += wt * h.pixSat[i]
			wtSum += wt
		}
	}
	if wtSum <= 1e-6 {
		return 0, 0, false
	}
	mean := math.Atan2(sinSum, cosSum) / (2.0 * math.Pi)
	mean = math.Mod(mean, 1.0)
	if mean < 0 {
		mean += 1.0
	}
	return mean, satSum / wtSum, true
}

type huePeak struct {
	hue    float64 // OKLCH hue in degrees [0, 360)
	sat    float64 // HSV saturation [0, 1]
	weight float64
}

// posterHuePeaks returns up to limit distinct OKLCH hue clusters separated by >= 40 deg.
func posterHuePeaks(img *image.NRGBA, limit int) []huePeak {
	h := analyzePosterHues(img)
	if !h.valid {
		return nil
	}
	const bins = 36
	spread := h.spread
	peaks := make([]huePeak, 0, limit)
	for k := 0; k < limit; k++ {
		peak := 0
		for b := 1; b < bins; b++ {
			if spread[b] > spread[peak] {
				peak = b
			}
		}
		if spread[peak] <= 0 || (len(peaks) > 0 && spread[peak] < 0.22*peaks[0].weight) {
			break
		}
		var sinSum, cosSum, satSum, wtSum float64
		for i, bin := range h.pixBin {
			if circularBinDist(bin, peak, bins) <= 1 {
				wt := h.pixWt[i]
				ang := h.pixHue[i] * 2.0 * math.Pi
				sinSum += wt * math.Sin(ang)
				cosSum += wt * math.Cos(ang)
				satSum += wt * h.pixSat[i]
				wtSum += wt
			}
		}
		if wtSum <= 1e-6 {
			break
		}
		mean := math.Atan2(sinSum, cosSum) / (2.0 * math.Pi)
		mean = math.Mod(mean, 1.0)
		if mean < 0 {
			mean += 1.0
		}
		sat := satSum / wtSum
		_, aAxis, bAxis := rgbToOklab(hsvToRGB(mean, math.Max(0.55, sat), 0.9))
		okHue := normHue(math.Atan2(bAxis, aAxis) * 180.0 / math.Pi)
		peaks = append(peaks, huePeak{hue: okHue, sat: sat, weight: spread[peak]})
		for off := -4; off <= 4; off++ {
			b := (peak + off + bins) % bins
			spread[b] = 0
		}
	}
	return peaks
}

// buildPosterPalettes computes anti-repeating, cycle-harmonized OKLCH palettes for n slides.
func buildPosterPalettes(pics []*pictureItem, n int, customAccent bool, accent rgb) []oklchPalette {
	if n < 1 {
		n = 1
	}
	if customAccent {
		h, s, _ := rgbToHSV(accent)
		pal := paletteFromHueSat(h, s, true)
		out := make([]oklchPalette, n)
		for i := range out {
			out[i] = pal
		}
		return out
	}

	type sig struct {
		hue float64
		sat float64
		ok  bool
	}
	sigs := make([]sig, n)
	initial := make([]oklchPalette, n)
	hues := make([]float64, n)
	for i := 0; i < n; i++ {
		var srcImg *image.NRGBA
		if len(pics) > 0 {
			srcImg = pics[i%len(pics)].pick(2.0/3.0, false).img
		}
		hh, ss, ok := posterHueSignature(srcImg)
		sigs[i] = sig{hh, ss, ok}
		initial[i] = paletteFromHueSat(hh, ss, ok)
		hues[i] = initial[i].hue
	}

	choices := [...]float64{255.0, 15.0, 165.0, 300.0, 55.0}
	for i, sg := range sigs {
		if sg.ok {
			continue
		}
		bestH := choices[0]
		bestDist := -1.0
		for _, ch := range choices {
			minD := 180.0
			if n > 1 {
				dPrev := hueDistance(ch, hues[(i-1+n)%n])
				dNext := hueDistance(ch, hues[(i+1)%n])
				minD = math.Min(dPrev, dNext)
			}
			if minD > bestDist {
				bestDist = minD
				bestH = ch
			}
		}
		hues[i] = bestH
	}

	for i := 1; i < n; i++ {
		prev := hues[i-1]
		if hueDistance(hues[i], prev) < 55.0 {
			dir := 1.0
			if hueSignedDelta(hues[i], prev) < 0 {
				dir = -1.0
			}
			hues[i] = normHue(prev + dir*55.0)
		}
	}

	if n >= 3 && hueDistance(hues[n-1], hues[0]) < 55.0 {
		cands := [...]float64{
			normHue(hues[n-2] - 55.0),
			normHue(hues[n-2] + 55.0),
			normHue(hues[0] - 55.0),
			normHue(hues[0] + 55.0),
		}
		bestH := hues[n-1]
		bestD := math.Inf(1)
		for _, ch := range cands {
			if hueDistance(ch, hues[n-2]) >= 55.0-1e-8 && hueDistance(ch, hues[0]) >= 55.0-1e-8 {
				d := hueDistance(ch, hues[n-1])
				if d < bestD {
					bestD = d
					bestH = ch
				}
			}
		}
		hues[n-1] = bestH
	}

	out := make([]oklchPalette, n)
	for i := 0; i < n; i++ {
		vivid := initial[i].vivid
		if !sigs[i].ok && vivid < 0.6 {
			vivid = 0.6
		}
		out[i] = paletteAt(hues[i], vivid)
	}
	return out
}
