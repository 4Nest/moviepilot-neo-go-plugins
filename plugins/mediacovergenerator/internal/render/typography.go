package render

import (
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

const (
	textSupersample     = 2
	mainMinScale        = 0.56
	maxFontCacheEntries = 32
	maxSubtitleLines    = 6
)

// ---------------------------------------------------------------- Thread-Safe Parsed Font Cache

type fontCacheKey struct {
	path    string
	modTime int64
	size    int64
}

type fontCacheEntry struct {
	font     *opentype.Font
	lastUsed uint64
}

var (
	fontCacheMu   sync.Mutex
	fontCache     = map[fontCacheKey]fontCacheEntry{}
	fontCacheTick uint64
)

func loadParsedFont(path string) *opentype.Font {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil
	}
	key := fontCacheKey{
		path:    path,
		modTime: info.ModTime().UnixNano(),
		size:    info.Size(),
	}

	fontCacheMu.Lock()
	if entry, ok := fontCache[key]; ok {
		fontCacheTick++
		entry.lastUsed = fontCacheTick
		fontCache[key] = entry
		fontCacheMu.Unlock()
		return entry.font
	}
	fontCacheMu.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	f, err := opentype.Parse(data)
	if err != nil {
		return nil
	}

	fontCacheMu.Lock()
	// Evict any obsolete revisions for the same path.
	for k := range fontCache {
		if k.path == path && k != key {
			delete(fontCache, k)
		}
	}
	// Evict least-recently-used entry if cache is at capacity.
	for len(fontCache) >= maxFontCacheEntries {
		var oldestKey fontCacheKey
		var oldestTick uint64
		first := true
		for k, v := range fontCache {
			if first || v.lastUsed < oldestTick {
				oldestKey = k
				oldestTick = v.lastUsed
				first = false
			}
		}
		delete(fontCache, oldestKey)
	}
	fontCacheTick++
	fontCache[key] = fontCacheEntry{
		font:     f,
		lastUsed: fontCacheTick,
	}
	fontCacheMu.Unlock()
	return f
}

// clampTextLayerDims caps intermediate text layer dimensions to <= 4*canvasW x <= 4*canvasH.
func clampTextLayerDims(w, h, canvasW, canvasH int) (int, int) {
	maxW := max(64, canvasW*4)
	maxH := max(64, canvasH*4)
	if w < 1 {
		w = 1
	} else if w > maxW {
		w = maxW
	}
	if h < 1 {
		h = 1
	} else if h > maxH {
		h = maxH
	}
	return w, h
}

func discoverBundledFont(names ...string) string {
	var dirs []string
	if envDir := strings.TrimSpace(os.Getenv("MP_PLUGIN_DIR")); envDir != "" {
		dirs = append(dirs, filepath.Join(envDir, "assets", "fonts"))
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		dirs = append(dirs, filepath.Join(exeDir, "assets", "fonts"))
	}
	if wd, err := os.Getwd(); err == nil {
		dirs = append(dirs,
			filepath.Join(wd, "assets", "fonts"),
			filepath.Join(wd, "..", "assets", "fonts"),
			filepath.Join(wd, "..", "..", "assets", "fonts"),
		)
	}
	for _, dir := range dirs {
		for _, name := range names {
			p := filepath.Join(dir, name)
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p
			}
		}
	}
	return ""
}

type fontSet struct {
	zh       *opentype.Font
	en       *opentype.Font
	display  *opentype.Font
	fallback *opentype.Font
}

func resolveFontSet(cfg TypographyConfig) fontSet {
	zh := loadParsedFont(cfg.ZHFontPath)
	en := loadParsedFont(cfg.ENFontPath)
	fb := loadParsedFont(cfg.FallbackFontPath)

	bundledZH := loadParsedFont(discoverBundledFont("smiley.ttf", "glowbold.otf", "notoblack.otf"))
	bundledEN := loadParsedFont(discoverBundledFont("poppinsxb.ttf", "interbold.ttf", "anton.ttf"))
	bundledDisp := loadParsedFont(discoverBundledFont("anton.ttf", "poppinsxb.ttf", "interblack.ttf"))

	if fb == nil {
		fb = bundledZH
	}
	if fb == nil {
		fb = bundledEN
	}
	if zh == nil {
		zh = bundledZH
	}
	if zh == nil {
		zh = fb
	}
	if en == nil {
		en = bundledEN
	}
	if en == nil {
		en = zh
	}
	disp := bundledDisp
	if disp == nil {
		disp = en
	}
	if disp == nil {
		disp = zh
	}
	return fontSet{
		zh:       zh,
		en:       en,
		display:  disp,
		fallback: fb,
	}
}

func isCJKText(s string) bool {
	for _, r := range s {
		if r >= 0x2E80 {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- Multi-Font Face with Per-Rune Fallback

type glyphFace struct {
	size     float64
	primary  *opentype.Font
	fallback *opentype.Font
	pFace    font.Face
	fFace    font.Face
	buf      sfnt.Buffer
}

func newGlyphFace(primary, fallback *opentype.Font, size float64) *glyphFace {
	if size < 4 {
		size = 4
	}
	gf := &glyphFace{
		size:     size,
		primary:  primary,
		fallback: fallback,
	}
	if primary != nil {
		if f, err := opentype.NewFace(primary, &opentype.FaceOptions{
			Size:    size,
			DPI:     72,
			Hinting: font.HintingNone,
		}); err == nil {
			gf.pFace = f
		}
	}
	if fallback != nil && fallback != primary {
		if f, err := opentype.NewFace(fallback, &opentype.FaceOptions{
			Size:    size,
			DPI:     72,
			Hinting: font.HintingNone,
		}); err == nil {
			gf.fFace = f
		}
	}
	return gf
}

func (gf *glyphFace) close() {
	if gf.pFace != nil {
		_ = gf.pFace.Close()
		gf.pFace = nil
	}
	if gf.fFace != nil {
		_ = gf.fFace.Close()
		gf.fFace = nil
	}
}

func (gf *glyphFace) hasGlyph(f *opentype.Font, r rune) bool {
	if f == nil {
		return false
	}
	idx, err := f.GlyphIndex(&gf.buf, r)
	return err == nil && idx != 0
}

func (gf *glyphFace) faceForRune(r rune) (font.Face, float64) {
	if unicode.IsSpace(r) {
		if gf.pFace != nil {
			return gf.pFace, 1.0
		}
		if gf.fFace != nil {
			return gf.fFace, 1.0
		}
		return basicfont.Face7x13, gf.size / 13.0
	}
	if gf.pFace != nil && gf.hasGlyph(gf.primary, r) {
		return gf.pFace, 1.0
	}
	if gf.fFace != nil && gf.hasGlyph(gf.fallback, r) {
		return gf.fFace, 1.0
	}
	if gf.pFace != nil {
		return gf.pFace, 1.0
	}
	if gf.fFace != nil {
		return gf.fFace, 1.0
	}
	return basicfont.Face7x13, gf.size / 13.0
}

func (gf *glyphFace) runeAdvance(r rune) float64 {
	f, scale := gf.faceForRune(r)
	adv, ok := f.GlyphAdvance(r)
	if !ok {
		return gf.size * 0.55
	}
	return fixedToFloat(adv) * scale
}

func (gf *glyphFace) trackedWidth(text string, tracking float64) float64 {
	runes := []rune(text)
	if len(runes) == 0 {
		return 0
	}
	var total float64
	for i, r := range runes {
		total += gf.runeAdvance(r)
		if i+1 < len(runes) {
			total += tracking
		}
	}
	return total
}

func (gf *glyphFace) inkVertical(text string) (top, bottom float64) {
	runes := []rune(text)
	if len(runes) == 0 {
		return -gf.size * 0.78, gf.size * 0.16
	}
	minY := math.Inf(1)
	maxY := math.Inf(-1)
	found := false
	for _, r := range runes {
		if unicode.IsSpace(r) {
			continue
		}
		f, scale := gf.faceForRune(r)
		b, _, ok := f.GlyphBounds(r)
		if !ok {
			continue
		}
		y0 := fixedToFloat(b.Min.Y) * scale
		y1 := fixedToFloat(b.Max.Y) * scale
		if y0 < minY {
			minY = y0
		}
		if y1 > maxY {
			maxY = y1
		}
		found = true
	}
	if !found || maxY <= minY {
		return -gf.size * 0.78, gf.size * 0.16
	}
	return minY, maxY
}

func (gf *glyphFace) drawLine(dst *image.NRGBA, x, baseline float64, text string, tracking float64, col color.NRGBA) {
	runes := []rune(text)
	if len(runes) == 0 {
		return
	}
	// Fast path when real opentype face is available.
	if gf.pFace != nil || gf.fFace != nil {
		src := image.NewUniform(col)
		pen := x
		for i, r := range runes {
			f, _ := gf.faceForRune(r)
			d := &font.Drawer{
				Dst:  dst,
				Src:  src,
				Face: f,
				Dot:  fixed.Point26_6{X: floatToFixed(pen), Y: floatToFixed(baseline)},
			}
			d.DrawString(string(r))
			pen += gf.runeAdvance(r)
			if i+1 < len(runes) {
				pen += tracking
			}
		}
		return
	}

	// Ultimate fallback: render basicfont.Face7x13 into a small RGBA buffer and scale up.
	scale := math.Max(1.0, gf.size/13.0)
	bw := min(max(1, len(runes)*8+4), max(64, dst.Bounds().Dx()*2))
	bh := 18
	tmp := image.NewNRGBA(image.Rect(0, 0, bw, bh))
	d := &font.Drawer{
		Dst:  tmp,
		Src:  image.NewUniform(col),
		Face: basicfont.Face7x13,
		Dot:  fixed.Point26_6{X: fixed.I(1), Y: fixed.I(13)},
	}
	d.DrawString(text)
	sw, sh := clampTextLayerDims(int(math.Round(float64(bw)*scale)), int(math.Round(float64(bh)*scale)), dst.Bounds().Dx(), dst.Bounds().Dy())
	scaled := scaleNRGBA(tmp, sw, sh, false)
	compositeOver(dst, scaled, int(math.Round(x)), int(math.Round(baseline-13.0*scale)))
}

func fixedToFloat(v fixed.Int26_6) float64 {
	return float64(v) / 64.0
}

func floatToFixed(v float64) fixed.Int26_6 {
	return fixed.Int26_6(math.Round(v * 64.0))
}

// ---------------------------------------------------------------- Line Splitting & Wrapping

func splitTitleBalanced(text string) []string {
	words := strings.Fields(text)
	if len(words) > 1 {
		bestA, bestB := words[0], strings.Join(words[1:], " ")
		bestGap := absInt(len([]rune(bestA)) - len([]rune(bestB)))
		for i := 1; i < len(words); i++ {
			a := strings.Join(words[:i], " ")
			b := strings.Join(words[i:], " ")
			g := absInt(len([]rune(a)) - len([]rune(b)))
			if g < bestGap {
				bestGap = g
				bestA, bestB = a, b
			}
		}
		return []string{bestA, bestB}
	}
	runes := []rune(text)
	if len(runes) <= 1 {
		return []string{text}
	}
	mid := (len(runes) + 1) / 2
	return []string{string(runes[:mid]), string(runes[mid:])}
}

func wrapSubtitle(gf *glyphFace, text string, tracking, maxW float64) []string {
	words := strings.Fields(text)
	if len(words) <= 1 {
		if gf.trackedWidth(text, tracking) <= maxW {
			return []string{text}
		}
		// Break long single CJK or unbroken string into two balanced halves.
		if isCJKText(text) {
			return splitTitleBalanced(text)
		}
		return []string{text}
	}
	var lines []string
	cur := ""
	for _, w := range words {
		cand := w
		if cur != "" {
			cand = cur + " " + w
		}
		if cur != "" && gf.trackedWidth(cand, tracking) > maxW {
			lines = append(lines, cur)
			cur = w
		} else {
			cur = cand
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	if len(lines) > maxSubtitleLines {
		lines = lines[:maxSubtitleLines]
	}
	return lines
}

// ---------------------------------------------------------------- TitleLayout

type textShadowSpec struct {
	col    color.NRGBA
	radius float64
	offset float64
}

type titleLayout struct {
	mainText          string
	subText           string
	mainLines         []string
	subLines          []string
	mainFace          *glyphFace
	subFace           *glyphFace
	mainTracking      float64
	subTracking       float64
	mainBaselines     []float64
	subBaselines      []float64
	maxWidthSS        float64
	spacingSS         float64
	lineGapSS         float64
	lineHeight        float64
	offsetY           float64
	mainWidth         float64
	subWidth          float64
	width             float64
	height            float64
	mainHeight        float64
	subTop            float64
}

func newTitleLayout(mainTitle, subTitle string, fonts fontSet, spec typeSpec, scale, maxWidth float64, part string, sizeFactor float64) *titleLayout {
	ss := float64(textSupersample)
	clampedSpacing := clampF(spec.spacing, float64(minTitleSpacing), float64(maxTitleSpacing)*maxTitleScale)
	clampedLineGap := clampF(spec.subLineGap, float64(minTitleSpacing), float64(maxTitleSpacing)*maxTitleScale)
	tl := &titleLayout{
		lineHeight: spec.lineHeight,
		spacingSS:  math.Max(0, clampedSpacing) * scale * ss,
		lineGapSS:  math.Max(0, clampedLineGap) * scale * ss,
		offsetY:    clampF(spec.offsetY, float64(minFontOffset), float64(maxFontOffset)) * scale,
		maxWidthSS: math.Max(20.0, maxWidth) * ss,
	}
	if part != "sub" {
		tl.mainText = truncateRunes(mainTitle, maxTitleRunes)
	}
	if part != "main" {
		tl.subText = truncateRunes(subTitle, maxTitleRunes)
	}
	mainCJK := isCJKText(tl.mainText)
	if spec.mainUpper && !mainCJK {
		tl.mainText = strings.ToUpper(tl.mainText)
	}
	if spec.subUpper {
		tl.subText = strings.ToUpper(tl.subText)
	}

	mainPrimary := fonts.zh
	mainFallback := fonts.en
	if !mainCJK {
		mainPrimary = fonts.en
		mainFallback = fonts.zh
	}
	if mainPrimary == nil {
		mainPrimary = fonts.fallback
	}
	if mainFallback == nil {
		mainFallback = fonts.fallback
	}

	subCJK := isCJKText(tl.subText)
	subPrimary := fonts.en
	subFallback := fonts.zh
	if subCJK {
		subPrimary = fonts.zh
		subFallback = fonts.en
	}
	if subPrimary == nil {
		subPrimary = fonts.fallback
	}
	if subFallback == nil {
		subFallback = fonts.fallback
	}

	mainTrackingRatio := spec.mainTrackingLatin
	if mainCJK {
		mainTrackingRatio = spec.mainTracking
		if mainTrackingRatio > 0 {
			charCount := len([]rune(strings.ReplaceAll(tl.mainText, " ", "")))
			switch charCount {
			case 1:
				mainTrackingRatio = 0
			case 2:
				mainTrackingRatio *= 1.5
			case 3:
				mainTrackingRatio *= 1.15
			}
		}
	}

	mainSize := math.Max(1.0, spec.mainSize*scale*sizeFactor) * ss
	subSize := math.Max(1.0, spec.subSize*scale*sizeFactor) * ss

	tl.fitMain(mainPrimary, mainFallback, mainSize, mainTrackingRatio, mainCJK)
	tl.fitSub(subPrimary, subFallback, subSize, spec.subTracking)

	for _, line := range tl.mainLines {
		w := tl.mainFace.trackedWidth(line, tl.mainTracking) / ss
		if w > tl.mainWidth {
			tl.mainWidth = w
		}
	}
	for _, line := range tl.subLines {
		w := tl.subFace.trackedWidth(line, tl.subTracking) / ss
		if w > tl.subWidth {
			tl.subWidth = w
		}
	}
	tl.width = math.Max(1.0, math.Max(tl.mainWidth, tl.subWidth))
	tl.measure()
	return tl
}

func (tl *titleLayout) close() {
	if tl.mainFace != nil {
		tl.mainFace.close()
	}
	if tl.subFace != nil {
		tl.subFace.close()
	}
}

func (tl *titleLayout) fitMain(primary, fallback *opentype.Font, baseSize, fullRatio float64, mainCJK bool) {
	if tl.mainText == "" {
		tl.mainFace = newGlyphFace(primary, fallback, baseSize)
		return
	}
	cur := baseSize
	for cur > baseSize*mainMinScale {
		progress := (baseSize - cur) / math.Max(1e-6, baseSize*(1.0-mainMinScale))
		ratio := fullRatio
		if fullRatio > 0 {
			ratio = fullRatio * (1.0 - 0.8*progress)
		}
		gf := newGlyphFace(primary, fallback, cur)
		tr := cur * ratio
		if gf.trackedWidth(tl.mainText, tr) <= tl.maxWidthSS {
			tl.mainFace = gf
			tl.mainTracking = tr
			tl.mainLines = []string{tl.mainText}
			return
		}
		gf.close()
		cur *= 0.94
	}

	// Single Latin word: shrink further rather than splitting mid-word.
	if !strings.Contains(tl.mainText, " ") && !mainCJK {
		for {
			gf := newGlyphFace(primary, fallback, cur)
			tr := cur * fullRatio
			if gf.trackedWidth(tl.mainText, tr) <= tl.maxWidthSS || cur < 10 {
				tl.mainFace = gf
				tl.mainTracking = tr
				tl.mainLines = []string{tl.mainText}
				return
			}
			gf.close()
			cur *= 0.94
		}
	}

	// Split into two balanced lines and shrink until both fit.
	lines := splitTitleBalanced(tl.mainText)
	cur = baseSize * 0.80
	for {
		gf := newGlyphFace(primary, fallback, cur)
		tr := cur * fullRatio
		widest := 0.0
		for _, l := range lines {
			if w := gf.trackedWidth(l, tr); w > widest {
				widest = w
			}
		}
		if widest <= tl.maxWidthSS || cur < 10 {
			tl.mainFace = gf
			tl.mainTracking = tr
			tl.mainLines = lines
			return
		}
		gf.close()
		cur *= 0.94
	}
}

func (tl *titleLayout) fitSub(primary, fallback *opentype.Font, baseSize, baseTrackingRatio float64) {
	if tl.subText == "" {
		tl.subFace = newGlyphFace(primary, fallback, baseSize)
		return
	}
	type attempt struct {
		maxLines int
		floor    float64
	}
	attempts := []attempt{{1, 0.72}, {2, 0.40}}
	for _, att := range attempts {
		cur := baseSize
		for cur >= baseSize*att.floor {
			gf := newGlyphFace(primary, fallback, cur)
			tr := cur * baseTrackingRatio
			lines := wrapSubtitle(gf, tl.subText, tr, tl.maxWidthSS)
			widest := 0.0
			for _, l := range lines {
				if w := gf.trackedWidth(l, tr); w > widest {
					widest = w
				}
			}
			if len(lines) <= att.maxLines && widest <= tl.maxWidthSS {
				tl.subFace = gf
				tl.subTracking = tr
				tl.subLines = lines
				return
			}
			gf.close()
			cur *= 0.94
		}
	}
	// Fallback at floor size.
	cur := math.Max(10.0, baseSize*0.40)
	tl.subFace = newGlyphFace(primary, fallback, cur)
	tl.subTracking = cur * baseTrackingRatio
	tl.subLines = wrapSubtitle(tl.subFace, tl.subText, tl.subTracking, tl.maxWidthSS)
}

func (tl *titleLayout) measure() {
	ss := float64(textSupersample)
	cursor := 0.0
	inkBottom := 0.0
	step := tl.mainFace.size * tl.lineHeight
	for i, line := range tl.mainLines {
		top, bottom := tl.mainFace.inkVertical(line)
		if i == 0 {
			cursor = -top
		} else {
			cursor += step
		}
		tl.mainBaselines = append(tl.mainBaselines, cursor)
		inkBottom = cursor + bottom
	}
	mainBottomSS := inkBottom
	blockBottom := mainBottomSS
	subTopSS := blockBottom

	if len(tl.subLines) > 0 {
		subStep := tl.subFace.size*1.06 + tl.lineGapSS
		for i, line := range tl.subLines {
			top, bottom := tl.subFace.inkVertical(line)
			if i == 0 {
				if len(tl.mainLines) > 0 {
					subTopSS = blockBottom + tl.spacingSS
				} else {
					subTopSS = blockBottom
				}
				cursor = subTopSS - top
			} else {
				cursor += subStep
			}
			tl.subBaselines = append(tl.subBaselines, cursor)
			inkBottom = cursor + bottom
		}
		blockBottom = inkBottom
	}

	tl.mainHeight = mainBottomSS / ss
	tl.subTop = subTopSS / ss
	tl.height = math.Max(1.0, blockBottom/ss)
}

func (tl *titleLayout) render(w, h int, x, y float64, align string, mainFill, subFill color.NRGBA, shadow *textShadowSpec) *image.NRGBA {
	ss := textSupersample
	w, h = clampTextLayerDims(w, h, 1920, 1080)
	y += tl.offsetY
	maxFont := tl.mainFace.size
	if tl.subFace.size > maxFont {
		maxFont = tl.subFace.size
	}
	pad := int(maxFont/float64(ss)*0.45) + 4
	left := max(0, int(math.Floor(x))-pad)
	top := max(0, int(math.Floor(y))-pad)
	right := min(w, int(math.Ceil(x+tl.maxWidthSS/float64(ss)))+pad+2)
	bottom := min(h, int(math.Ceil(y+tl.height))+pad+2)

	full := image.NewNRGBA(image.Rect(0, 0, w, h))
	if right <= left || bottom <= top {
		return full
	}
	rw, rh := clampTextLayerDims(right-left, bottom-top, w, h)
	hiW, hiH := clampTextLayerDims(rw*ss, rh*ss, w, h)
	hi := image.NewNRGBA(image.Rect(0, 0, hiW, hiH))
	xOrigin := (x - float64(left)) * float64(ss)
	yOrigin := (y - float64(top)) * float64(ss)

	linePen := func(gf *glyphFace, line string, tracking float64) float64 {
		lw := gf.trackedWidth(line, tracking)
		switch align {
		case "center":
			return xOrigin + (tl.maxWidthSS-lw)/2.0
		case "right":
			return xOrigin + tl.maxWidthSS - lw
		default:
			return xOrigin
		}
	}

	for i, line := range tl.mainLines {
		pen := linePen(tl.mainFace, line, tl.mainTracking)
		tl.mainFace.drawLine(hi, pen, yOrigin+tl.mainBaselines[i], line, tl.mainTracking, mainFill)
	}
	for i, line := range tl.subLines {
		pen := linePen(tl.subFace, line, tl.subTracking)
		tl.subFace.drawLine(hi, pen, yOrigin+tl.subBaselines[i], line, tl.subTracking, subFill)
	}

	down := image.NewNRGBA(image.Rect(0, 0, rw, rh))
	xdraw.CatmullRom.Scale(down, down.Bounds(), hi, hi.Bounds(), xdraw.Src, nil)
	compositeOver(full, down, left, top)

	if shadow == nil {
		return full
	}

	alpha := extractAlpha(full)
	blurred := gaussianBlurAlpha(alpha, math.Max(0.6, shadow.radius))
	ink := alphaToNRGBA(blurred, rgb{shadow.col.R, shadow.col.G, shadow.col.B}, float64(shadow.col.A)/255.0)
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	off := int(math.Round(shadow.offset))
	compositeOver(out, ink, off, off)
	compositeOver(out, full, 0, 0)
	return out
}

// ---------------------------------------------------------------- Giant Display Mask ("404")

func alphaTightBBox(a *image.Alpha) (image.Rectangle, bool) {
	w, h := a.Bounds().Dx(), a.Bounds().Dy()
	x0, y0, x1, y1 := w, h, 0, 0
	for y := 0; y < h; y++ {
		row := a.Pix[y*a.Stride:]
		for x := 0; x < w; x++ {
			if row[x] > 4 {
				if x < x0 {
					x0 = x
				}
				if x+1 > x1 {
					x1 = x + 1
				}
				if y < y0 {
					y0 = y
				}
				if y+1 > y1 {
					y1 = y + 1
				}
			}
		}
	}
	if x1 <= x0 || y1 <= y0 {
		return image.Rectangle{}, false
	}
	return image.Rect(x0, y0, x1, y1), true
}

func renderGiantTextMask(w, h int, text string, targetHeightRatio float64, primary, fallback *opentype.Font) *image.Alpha {
	ss := 2
	targetH := float64(h) * targetHeightRatio * float64(ss)
	probe := newGlyphFace(primary, fallback, 400.0)
	top, bottom := probe.inkVertical(text)
	inkH := math.Max(1.0, bottom-top)
	size := targetH / inkH * 400.0
	const trackingRatio = -0.025
	estW := probe.trackedWidth(text, 400.0*trackingRatio) * (size / 400.0)
	probe.close()

	maxW := float64(w) * 0.86 * float64(ss)
	if estW > maxW && estW > 1 {
		size *= maxW / estW
	}

	gf := newGlyphFace(primary, fallback, size)
	defer gf.close()

	hiW, hiH := w*ss, h*ss*2
	hi := image.NewNRGBA(image.Rect(0, 0, hiW, hiH))
	baseline := float64(hiH) * 0.72
	pen := float64(hiW) * 0.05
	gf.drawLine(hi, pen, baseline, text, size*trackingRatio, color.NRGBA{255, 255, 255, 255})

	down := image.NewNRGBA(image.Rect(0, 0, w, h*2))
	xdraw.CatmullRom.Scale(down, down.Bounds(), hi, hi.Bounds(), xdraw.Src, nil)
	a := extractAlpha(down)
	box, ok := alphaTightBBox(a)
	if !ok {
		return image.NewAlpha(image.Rect(0, 0, max(1, w/2), max(1, int(float64(h)*targetHeightRatio))))
	}
	cropped := image.NewAlpha(image.Rect(0, 0, box.Dx(), box.Dy()))
	for y := 0; y < box.Dy(); y++ {
		copy(cropped.Pix[y*cropped.Stride:y*cropped.Stride+box.Dx()], a.Pix[(box.Min.Y+y)*a.Stride+box.Min.X:])
	}
	return cropped
}
