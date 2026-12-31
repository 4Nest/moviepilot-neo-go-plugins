package render

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand"
	"strings"
)

type coverRenderer interface {
	frame(phase float64) *image.NRGBA
}

// coverBase holds shared state and helpers used across all 16 style renderers.
type coverBase struct {
	W, H         int
	s            float64
	pics         []*pictureItem
	title        string
	subtitle     string
	fonts        fontSet
	spec         typeSpec
	accent       rgb
	tint         rgb
	customAccent bool
	blurSize     float64
	ratio        float64
	animated     bool
}

func (c *coverBase) pic(index int) *pictureItem {
	n := len(c.pics)
	i := index % n
	if i < 0 {
		i += n
	}
	return c.pics[i]
}

func (c *coverBase) baseColor() rgb {
	return mixRGB(inkDark, c.tint, 0.05*c.ratio)
}

func (c *coverBase) hasSub() bool {
	return strings.TrimSpace(c.subtitle) != ""
}

func (c *coverBase) scrimStrength() float64 {
	return 0.72 + 0.35*c.ratio
}

func (c *coverBase) textShadow(alpha uint8) *textShadowSpec {
	return &textShadowSpec{
		col:    color.NRGBA{0, 0, 0, alpha},
		radius: float64(c.H) * 0.012,
		offset: float64(c.H) * 0.004,
	}
}

func (c *coverBase) backdrop(index int, brightness float64) *image.NRGBA {
	cov := c.pic(index).cover(c.W, c.H)
	if c.blurSize <= 0 {
		return adjustBrightness(cov, brightness)
	}
	radius := math.Max(1.0, c.blurSize*0.9*c.s)
	blurred := gaussianBlurNRGBA(cov, radius)
	return adjustBrightness(blurred, brightness)
}

func (c *coverBase) labelTag(maxWidth float64, fill *rgb) *image.NRGBA {
	if !c.hasSub() {
		return nil
	}
	sub := newTitleLayout(c.title, c.subtitle, c.fonts, c.spec, c.s, maxWidth, "sub", 1.0)
	defer sub.close()
	fontSize := c.spec.subSize * c.s
	padX := fontSize * 0.52
	padY := fontSize * 0.36
	w, h := clampTextLayerDims(max(12, int(math.Ceil(sub.subWidth+padX*2))), max(10, int(math.Ceil(sub.height+padY*2))), c.W, c.H)
	rad := max(2, int(float64(h)*0.26))
	col := ghostWhite
	if fill != nil {
		col = *fill
	}
	layer := image.NewNRGBA(image.Rect(0, 0, w, h))
	compositeOver(layer, borderLayer(w, h, rad, col.rgba(215), math.Max(1.0, 3.0*c.s)), 0, 0)
	txt := sub.render(w, h, padX, padY-sub.offsetY, "left", col.rgba(255), col.rgba(255), nil)
	compositeOver(layer, txt, 0, 0)
	return layer
}

type titleBlockOpts struct {
	maxWidth   float64
	subStyle   string // "tag" | "text" | ""
	button     bool
	mainFill   rgb
	subFill    *rgb
	buttonFill *rgb
	shadow     *textShadowSpec
	align      string // "left" | "center"
}

func (c *coverBase) buildTitleBlock(opts titleBlockOpts) (layer *image.NRGBA, margin int, inkH float64) {
	s := c.s
	margin = max(8, int(math.Round(60*s)))
	align := opts.align
	if align == "" {
		align = "left"
	}
	mainFill := opts.mainFill
	if mainFill == (rgb{}) {
		mainFill = ghostWhite
	}

	main := newTitleLayout(c.title, c.subtitle, c.fonts, c.spec, s, opts.maxWidth, "main", 1.0)
	defer main.close()

	gap := 0.0
	if len(main.mainLines) > 0 {
		gap = math.Max(0.0, c.spec.spacing*s)
	}
	chipH := math.Max(12.0, c.spec.subSize*s*1.72)

	var items []*image.NRGBA
	var tag *image.NRGBA
	if opts.subStyle == "tag" {
		tag = c.labelTag(opts.maxWidth, opts.subFill)
		if tag != nil {
			chipH = float64(tag.Bounds().Dy())
		}
	}
	if opts.button {
		if opts.buttonFill != nil {
			items = append(items, playChip(chipH, 0, *opts.buttonFill, contrastInk(*opts.buttonFill)))
		} else {
			items = append(items, playChip(chipH, 0, ghostWhite, cardDark))
		}
	}
	if tag != nil {
		items = append(items, tag)
	}

	var subText *titleLayout
	if opts.subStyle == "text" && c.hasSub() {
		subText = newTitleLayout(c.title, c.subtitle, c.fonts, c.spec, s, opts.maxWidth, "sub", 1.0)
		defer subText.close()
	}

	rowH := 0.0
	for _, it := range items {
		if float64(it.Bounds().Dy()) > rowH {
			rowH = float64(it.Bounds().Dy())
		}
	}
	if subText != nil && subText.height > rowH {
		rowH = subText.height
	}

	inkH = main.mainHeight
	if rowH > 0 {
		inkH += gap + rowH
	}
	w, h := clampTextLayerDims(int(math.Ceil(opts.maxWidth))+margin*2, int(math.Ceil(inkH))+margin*2, c.W, c.H)
	layer = image.NewNRGBA(image.Rect(0, 0, w, h))

	if len(main.mainLines) > 0 {
		rendered := main.render(w, h, float64(margin), float64(margin)-main.offsetY, align, mainFill.rgba(255), mainFill.rgba(255), opts.shadow)
		compositeOver(layer, rendered, 0, 0)
	}

	rowY := float64(margin) + main.mainHeight + gap
	cursor := float64(margin)
	if align == "center" && len(items) > 0 {
		total := 0.0
		for _, it := range items {
			total += float64(it.Bounds().Dx())
		}
		total += 18.0 * s * float64(len(items)-1)
		cursor += (opts.maxWidth - total) / 2.0
	}
	for _, it := range items {
		iy := int(math.Round(rowY + (rowH-float64(it.Bounds().Dy()))/2.0))
		compositeOver(layer, it, int(math.Round(cursor)), iy)
		cursor += float64(it.Bounds().Dx()) + 18.0*s
	}
	if subText != nil {
		sc := silverInk
		if opts.subFill != nil {
			sc = *opts.subFill
		}
		rendered := subText.render(w, h, cursor, rowY-subText.offsetY, align, sc.rgba(255), sc.rgba(255), opts.shadow)
		compositeOver(layer, rendered, 0, 0)
	}
	return layer, margin, inkH
}

func newCoverRenderer(styleNum int, base coverBase) coverRenderer {
	switch styleNum {
	case 1:
		return newGalleryCover(base)
	case 2:
		return newTitanCover(base)
	case 3:
		return newNotFoundCover(base)
	case 4:
		return newTrailerCover(base)
	case 5:
		return newSurroundCover(base)
	case 6:
		return newDepthCover(base)
	case 7:
		return newDetailCover(base)
	case 8:
		return newFanCover(base)
	case 9:
		return newLouverCover(base)
	case 10:
		return newSplitCover(base)
	case 11:
		return newMoonGateCover(base)
	case 12:
		return newGalleryWallCover(base)
	case 13:
		return newViewfinderCover(base)
	case 14:
		return newStackCover(base)
	case 15:
		return newFilmstripCover(base)
	case 16:
		return newAbyssPeekCover(base)
	default:
		return newGalleryCover(base)
	}
}

// ================================================================ Style 01: 序幕 (Gallery)

type galleryCover struct {
	coverBase
	strips      int
	start       int
	activeW     int
	restW       float64
	bright      []*image.NRGBA
	dim         []*image.NRGBA
	focusX      []float64
	seamW       int
	edgeShadowW int
	shadowRight *image.NRGBA
	shadowLeft  *image.NRGBA
	overlay     *image.NRGBA
	block       *image.NRGBA
	margin      int
	blockY      int
	pad         int
	blockRight  int
}

func newGalleryCover(base coverBase) *galleryCover {
	g := &galleryCover{
		coverBase: base,
		strips:    6,
		start:     2,
	}
	W, H, s := g.W, g.H, g.s
	g.activeW = max(16, int(float64(W)*0.34))
	g.restW = float64(W-g.activeW) / float64(g.strips-1)

	g.bright = make([]*image.NRGBA, g.strips)
	g.dim = make([]*image.NRGBA, g.strips)
	g.focusX = make([]float64, g.strips)
	for i := 0; i < g.strips; i++ {
		pic := g.pic((i - g.start + g.strips) % g.strips)
		panel, fx, _ := pic.framed(g.activeW, H, 0.5, false)
		b := adjustContrast(panel, 1.05)
		g.bright[i] = b
		g.dim[i] = adjustBrightness(b, 0.82)
		g.focusX[i] = fx * float64(g.activeW)
	}

	g.seamW = max(1, int(math.Round(2.0*s)))
	g.edgeShadowW = max(4, int(math.Round(22.0*s)))
	g.shadowRight = image.NewNRGBA(image.Rect(0, 0, g.edgeShadowW, H))
	g.shadowLeft = image.NewNRGBA(image.Rect(0, 0, g.edgeShadowW, H))
	for x := 0; x < g.edgeShadowW; x++ {
		t := float64(x) / float64(max(1, g.edgeShadowW-1))
		ar := clampU8((1.0 - t) * 0.42 * 255.0)
		al := clampU8(t * 0.42 * 255.0)
		for y := 0; y < H; y++ {
			g.shadowRight.Pix[y*g.shadowRight.Stride+x*4+3] = ar
			g.shadowLeft.Pix[y*g.shadowLeft.Stride+x*4+3] = al
		}
	}

	// Bottom dark gradient overlay.
	g.overlay = image.NewNRGBA(image.Rect(0, 0, W, H))
	str := g.scrimStrength()
	for y := 0; y < H; y++ {
		yn := float64(y) / float64(max(1, H-1))
		a := clampU8(smoothstep((yn-0.4)/0.6) * 0.98 * str * 255.0)
		if a == 0 {
			continue
		}
		row := g.overlay.Pix[y*g.overlay.Stride:]
		for x := 0; x < W; x++ {
			di := x * 4
			row[di], row[di+1], row[di+2], row[di+3] = 4, 4, 6, a
		}
	}

	var acc *rgb
	if g.customAccent {
		v := g.accent
		acc = &v
	}
	block, margin, inkH := g.buildTitleBlock(titleBlockOpts{
		maxWidth:   float64(W) * 0.62,
		subStyle:   "tag",
		button:     true,
		mainFill:   ghostWhite,
		subFill:    acc,
		buttonFill: acc,
		shadow:     g.textShadow(110),
		align:      "left",
	})
	g.block = block
	g.margin = margin
	g.blockY = int(math.Round(float64(H)*0.925 - inkH - float64(margin) + g.spec.offsetY*s))
	g.pad = int(math.Round(float64(W) * 0.024))
	if bbox, ok := alphaTightBBox(extractAlpha(block)); ok {
		g.blockRight = bbox.Max.X
	} else {
		g.blockRight = block.Bounds().Dx()
	}
	return g
}

func (g *galleryCover) blockX(strip int) int {
	panelLeft := float64(strip) * g.restW
	limit := float64(g.W) - float64(g.blockRight) - float64(g.W)*0.024
	x := panelLeft + float64(g.pad) - float64(g.margin)
	if x > limit {
		x = limit
	}
	return int(math.Round(x))
}

func (g *galleryCover) frame(phase float64) *image.NRGBA {
	current, following, progress := beats(phase, g.strips, 0.56, easeInOutCubic)
	active := (g.start + current) % g.strips
	upcoming := (g.start + following) % g.strips

	canvas := newNRGBA(g.W, g.H, color.NRGBA{0, 0, 0, 255})
	type bound struct {
		x0, x1 int
		amount float64
	}
	bounds := make([]bound, 0, g.strips)
	cursor := 0.0
	for i := 0; i < g.strips; i++ {
		amt := 0.0
		if i == active {
			amt += 1.0 - progress
		}
		if i == upcoming {
			amt += progress
		}
		w := g.restW + (float64(g.activeW)-g.restW)*amt
		x0 := int(math.Round(cursor))
		x1 := int(math.Round(cursor + w))
		if i == g.strips-1 {
			x1 = g.W
		}
		cursor += w
		shown := max(1, x1-x0)
		left := int(math.Round(clampF(g.focusX[i]-float64(shown)/2.0, 0, float64(g.activeW-shown))))
		var strip *image.NRGBA
		if amt <= 0.001 {
			strip = cropSubNRGBA(g.dim[i], left, 0, left+shown, g.H)
		} else if amt >= 0.999 {
			strip = cropSubNRGBA(g.bright[i], left, 0, left+shown, g.H)
		} else {
			dCrop := cropSubNRGBA(g.dim[i], left, 0, left+shown, g.H)
			bCrop := cropSubNRGBA(g.bright[i], left, 0, left+shown, g.H)
			strip = blendNRGBA(dCrop, bCrop, amt)
		}
		compositeOver(canvas, strip, x0, 0)
		bounds = append(bounds, bound{x0, x1, amt})
	}

	for i, b := range bounds {
		if i > 0 {
			drawVLine(canvas, b.x0, 0, g.H, g.seamW, color.NRGBA{8, 9, 12, 165})
		}
		if b.amount > 0.12 {
			if b.x0 > 0 {
				compositeOverAlpha(canvas, g.shadowLeft, b.x0-g.edgeShadowW, 0, b.amount)
			}
			if b.x1 < g.W {
				compositeOverAlpha(canvas, g.shadowRight, b.x1, 0, b.amount)
			}
		}
	}

	if sh := sweepSheen(g.W, g.H, phase, 0.2, 0.14, 7.0, 0.35); sh != nil {
		compositeOver(canvas, sh, 0, 0)
	}
	compositeOver(canvas, g.overlay, 0, 0)

	if progress < 0.42 {
		amt := 1.0 - progress/0.42
		compositeOverAlpha(canvas, g.block, g.blockX(active), g.blockY, amt)
	} else if progress > 0.58 {
		amt := (progress - 0.58) / 0.42
		rise := int(math.Round((1.0 - amt) * 34.0 * g.s))
		compositeOverAlpha(canvas, g.block, g.blockX(upcoming), g.blockY+rise, amt)
	}
	return canvas
}

// ================================================================ Style 02: 巨幕 (Titan)

type titanCover struct {
	coverBase
	frames   []*image.NRGBA
	overlay  *image.NRGBA
	cardX    int
	cardY    int
	cardW    int
	cardH    int
	cardMask *image.Alpha
	cards    []*image.NRGBA
}

func newTitanCover(base coverBase) *titanCover {
	t := &titanCover{coverBase: base}
	W, H, s := t.W, t.H, t.s
	n := len(t.pics)

	t.frames = make([]*image.NRGBA, n)
	limitFrames := n
	if !t.animated {
		limitFrames = 1
	}
	for i := 0; i < limitFrames; i++ {
		im, _, _ := t.pic(i).framed(W, H, 0.57, false)
		t.frames[i] = adjustContrast(im, 1.05)
	}

	t.overlay = image.NewNRGBA(image.Rect(0, 0, W, H))
	str := t.scrimStrength()
	invW := 1.0 / float64(max(1, W-1))
	invH := 1.0 / float64(max(1, H-1))
	for y := 0; y < H; y++ {
		yn := float64(y) * invH
		bot := smoothstep((yn-0.38)/0.62) * 0.92
		row := t.overlay.Pix[y*t.overlay.Stride:]
		for x := 0; x < W; x++ {
			xn := float64(x) * invW
			side := smoothstep((0.62-xn)/0.62) * 0.72
			a := (1.0 - (1.0-side)*(1.0-bot)) * str
			au := clampU8(a * 255.0)
			if au == 0 {
				continue
			}
			di := x * 4
			row[di], row[di+1], row[di+2], row[di+3] = 6, 6, 8, au
		}
	}

	t.cardW = max(32, int(float64(W)*0.20))
	t.cardH = max(24, int(float64(H)*0.235))
	t.cardX = W - int(float64(W)*0.036) - t.cardW
	t.cardY = H - int(float64(H)*0.075) - t.cardH
	rad := max(4, int(math.Round(32.0*s)))
	t.cardMask = roundedMask(t.cardW, t.cardH, rad)
	badge := playBadge(float64(t.cardH)*0.30, color.NRGBA{255, 255, 255, 235}, color.NRGBA{255, 255, 255, 42})
	inset := max(3, int(float64(t.cardH)*0.07))
	cardBorder := borderLayer(t.cardW, t.cardH, rad, color.NRGBA{255, 255, 255, 92}, math.Max(1.0, 2.0*s))

	t.cards = make([]*image.NRGBA, n)
	for i := 0; i < n; i++ {
		if !t.animated && i != 1%n {
			continue
		}
		im, _, _ := t.pic(i).framed(t.cardW, t.cardH, 0.5, false)
		card := adjustBrightness(im, 0.88)
		compositeOver(card, badge, t.cardW-badge.Bounds().Dx()-inset, t.cardH-badge.Bounds().Dy()-inset)
		compositeOver(card, cardBorder, 0, 0)
		drawHLine(card, rad, t.cardW-rad, max(1, int(math.Round(s))), max(1, int(math.Round(1.5*s))), color.NRGBA{255, 255, 255, 96})
		t.cards[i] = card
	}

	sh := shadowLayer(W, H, t.cardX, t.cardY, t.cardX+t.cardW, t.cardY+t.cardH, rad, 26.0*s, 0.55, 10.0*s)
	compositeOver(t.overlay, sh, 0, 0)

	var acc *rgb
	if t.customAccent {
		v := t.accent
		acc = &v
	}
	block, margin, inkH := t.buildTitleBlock(titleBlockOpts{
		maxWidth:   float64(W) * 0.68,
		subStyle:   "tag",
		button:     true,
		mainFill:   ghostWhite,
		subFill:    acc,
		buttonFill: acc,
		shadow:     t.textShadow(150),
		align:      "left",
	})
	compositeOver(t.overlay, block,
		int(math.Round(float64(W)*0.046))-margin,
		int(math.Round(float64(H)*0.915-inkH))-margin+int(math.Round(t.spec.offsetY*s)))
	return t
}

func (t *titanCover) frame(phase float64) *image.NRGBA {
	n := len(t.frames)
	current, following, progress := beats(phase, n, 0.54, easeInOutCubic)
	img := t.frames[current]
	if progress > 0 {
		a := zoomedNRGBA(img, 1.0+0.09*progress)
		b := zoomedNRGBA(t.frames[following], 1.09-0.09*progress)
		img = blendNRGBA(a, b, progress)
	}
	canvas := slidNRGBA(img, breathe(phase, 2, 0.035), 0, 0)
	if sh := sweepSheen(t.W, t.H, phase, 0.55, 0.14, 7.0, 0.35); sh != nil {
		compositeOver(canvas, sh, 0, 0)
	}
	compositeOver(canvas, t.overlay, 0, 0)

	cardNow := t.cards[following]
	cardNext := t.cards[(following+1)%n]
	var card *image.NRGBA
	if progress <= 0.001 {
		card = cardNow
	} else {
		shift := int(math.Round(float64(t.cardH) * progress))
		card = newNRGBA(t.cardW, t.cardH, color.NRGBA{10, 12, 16, 255})
		compositeOver(card, adjustBrightness(cardNow, 1.0-0.18*progress), 0, -shift)
		compositeOver(card, cardNext, 0, t.cardH-shift)
		seamY := t.cardH - shift
		if seamY >= 1 && seamY < t.cardH-1 {
			drawHLine(card, 0, t.cardW, seamY, max(1, int(math.Round(2.0*t.s))), color.NRGBA{12, 14, 18, 255})
		}
	}
	pasteMasked(canvas, card, t.cardMask, t.cardX, t.cardY)
	return canvas
}

// ================================================================ Style 03: 404 (NotFound)

type notFoundCover struct {
	coverBase
	beatCount int
	base      *image.NRGBA
	digitBox  image.Rectangle
	alpha     *image.Alpha
	digitRim  *image.Alpha
	fills     []*image.NRGBA
	fulls     []*image.NRGBA
	white     *image.NRGBA
	stills    map[int]*image.NRGBA
}

func newNotFoundCover(base coverBase) *notFoundCover {
	nf := &notFoundCover{
		coverBase: base,
		beatCount: min(3, max(1, len(base.pics))),
		stills:    make(map[int]*image.NRGBA),
	}
	W, H, s := nf.W, nf.H, nf.s

	var acc *rgb
	if nf.customAccent {
		v := nf.accent
		acc = &v
	}
	block, margin, inkH := nf.buildTitleBlock(titleBlockOpts{
		maxWidth: float64(W) * 0.84,
		subStyle: "text",
		button:   false,
		mainFill: ghostWhite,
		subFill:  acc,
		align:    "center",
	})

	digits := renderGiantTextMask(W, H, "404", 0.50, nf.fonts.display, nf.fonts.en)
	dw, dh := digits.Bounds().Dx(), digits.Bounds().Dy()
	gap := float64(H) * 0.05
	top := (float64(H)-float64(dh)-gap-inkH)/2.0 + nf.spec.offsetY*s

	nf.base = newNRGBA(W, H, nf.baseColor().rgba(255))
	compositeOver(nf.base, block, int(math.Round(float64(W)*0.08))-margin, int(math.Round(top+float64(dh)+gap))-margin)

	dx := int(math.Round((float64(W) - float64(dw)) / 2.0))
	dy := int(math.Round(top))
	nf.digitBox = image.Rect(dx, dy, dx+dw, dy+dh)

	nf.alpha = image.NewAlpha(image.Rect(0, 0, W, H))
	pasteAlpha(nf.alpha, digits, dx, dy)
	nf.digitRim = morphRimAlpha(nf.alpha, max(1, int(math.Round(1.5*s))), true)

	nf.white = newNRGBA(W, H, ghostWhite.rgba(255))
	// Elliptical soft wash inside the 404 bounding box.
	wash := make([]float64, dw*dh)
	for y := 0; y < dh; y++ {
		ry := (2.0*float64(y)/float64(max(1, dh-1)) - 1.0) / 1.50
		for x := 0; x < dw; x++ {
			rx := (2.0*float64(x)/float64(max(1, dw-1)) - 1.0) / 0.92
			dist := math.Hypot(rx, ry)
			wash[y*dw+x] = 1.0 - smoothstep((dist-0.56)/0.44)
		}
	}

	nf.fills = make([]*image.NRGBA, nf.beatCount)
	nf.fulls = make([]*image.NRGBA, nf.beatCount)
	nfLimit := nf.beatCount
	if !nf.animated {
		nfLimit = 1
	}
	for i := 0; i < nfLimit; i++ {
		artRaw, _, _ := nf.pic(i).framed(dw, dh, 0.5, true)
		art := luminousNRGBA(artRaw, 150.0, 46.0, 1.3)
		fill := cloneNRGBA(nf.white)
		for y := 0; y < dh; y++ {
			cy := dy + y
			if cy < 0 || cy >= H {
				continue
			}
			fRow := fill.Pix[cy*fill.Stride:]
			aRow := art.Pix[y*art.Stride:]
			for x := 0; x < dw; x++ {
				cx := dx + x
				if cx < 0 || cx >= W {
					continue
				}
				wt := wash[y*dw+x]
				ai := x * 4
				fi := cx * 4
				fRow[fi] = clampU8(float64(ghostWhite.r) + (float64(aRow[ai])-float64(ghostWhite.r))*wt)
				fRow[fi+1] = clampU8(float64(ghostWhite.g) + (float64(aRow[ai+1])-float64(ghostWhite.g))*wt)
				fRow[fi+2] = clampU8(float64(ghostWhite.b) + (float64(aRow[ai+2])-float64(ghostWhite.b))*wt)
				fRow[fi+3] = 255
			}
		}
		nf.fills[i] = fill
		if nf.animated {
			fullRaw, _, _ := nf.pic(i).framed(W, H, 0.5, true)
			nf.fulls[i] = adjustContrast(fullRaw, 1.05)
		}
	}
	return nf
}

func (nf *notFoundCover) paintDigits(fill *image.NRGBA) *image.NRGBA {
	W, H := nf.W, nf.H
	out := cloneNRGBA(nf.base)
	for y := 0; y < H; y++ {
		oRow := out.Pix[y*out.Stride:]
		fRow := fill.Pix[y*fill.Stride:]
		aRow := nf.alpha.Pix[y*nf.alpha.Stride:]
		rRow := nf.digitRim.Pix[y*nf.digitRim.Stride:]
		for x := 0; x < W; x++ {
			di := x * 4
			if a := uint32(aRow[x]); a > 0 {
				inv := 255 - a
				oRow[di] = uint8((uint32(fRow[di])*a + uint32(oRow[di])*inv + 127) / 255)
				oRow[di+1] = uint8((uint32(fRow[di+1])*a + uint32(oRow[di+1])*inv + 127) / 255)
				oRow[di+2] = uint8((uint32(fRow[di+2])*a + uint32(oRow[di+2])*inv + 127) / 255)
			}
			if r := uint32(rRow[x]); r > 0 {
				ra := (r * 56) / 255 // ~0.22 outer white rim
				inv := 255 - ra
				oRow[di] = uint8((uint32(ghostWhite.r)*ra + uint32(oRow[di])*inv + 127) / 255)
				oRow[di+1] = uint8((uint32(ghostWhite.g)*ra + uint32(oRow[di+1])*inv + 127) / 255)
				oRow[di+2] = uint8((uint32(ghostWhite.b)*ra + uint32(oRow[di+2])*inv + 127) / 255)
			}
			oRow[di+3] = 255
		}
	}
	return out
}

func (nf *notFoundCover) snow(rng *rand.Rand) *image.NRGBA {
	W, H := nf.W, nf.H
	grain := max(2, H/90)
	out := image.NewNRGBA(image.Rect(0, 0, W, H))
	for gy := 0; gy < H; gy += grain {
		for gx := 0; gx < W; gx += grain {
			v := uint8(rng.Intn(256))
			yEnd := min(H, gy+grain)
			xEnd := min(W, gx+grain)
			for y := gy; y < yEnd; y++ {
				row := out.Pix[y*out.Stride:]
				for x := gx; x < xEnd; x++ {
					di := x * 4
					row[di], row[di+1], row[di+2], row[di+3] = v, v, v, 255
				}
			}
		}
	}
	return out
}

func (nf *notFoundCover) glitchDigits(fill *image.NRGBA, strength float64, rng *rand.Rand, dim float64) *image.NRGBA {
	W, H := nf.W, nf.H
	jump := int(math.Round(float64(rng.Intn(3)-1) * float64(H) * 0.012 * strength))
	rowShifts := make([]int, H)
	top := max(0, nf.digitBox.Min.Y)
	bot := min(H, max(top+1, nf.digitBox.Max.Y))
	nBands := int(2 + 5*strength)
	for i := 0; i < nBands; i++ {
		st := top + rng.Intn(max(1, bot-top))
		bh := max(1, H/90) + rng.Intn(max(1, H/11))
		sh := int((rng.Float64()*2.0 - 1.0) * float64(W) * 0.07 * strength)
		for y := st; y < min(H, st+bh); y++ {
			rowShifts[y] += sh
		}
	}
	scanline := rng.Float64() < 0.5*strength
	scanStep := max(2, H/60)
	split := int(math.Round(float64(W) * 0.011 * strength))

	out := cloneNRGBA(nf.base)
	for y := 0; y < H; y++ {
		sy := (y - jump + H*4) % H
		shift := rowShifts[y]
		scanFactor := dim
		if scanline && y%scanStep == 0 {
			scanFactor *= 0.35
		}
		oRow := out.Pix[y*out.Stride:]
		bRow := nf.base.Pix[y*nf.base.Stride:]
		fRow := fill.Pix[sy*fill.Stride:]
		aRow := nf.alpha.Pix[sy*nf.alpha.Stride:]
		for x := 0; x < W; x++ {
			di := x * 4
			// Channel-split alpha: R shifted +split, G 0, B -split
			sxG := (x - shift + W*4) % W
			sxR := (sxG - split + W*4) % W
			sxB := (sxG + split + W*4) % W
			aR := float64(aRow[sxR]) / 255.0 * scanFactor
			aG := float64(aRow[sxG]) / 255.0 * scanFactor
			aB := float64(aRow[sxB]) / 255.0 * scanFactor
			if aR == 0 && aG == 0 && aB == 0 {
				continue
			}
			oRow[di] = clampU8(float64(bRow[di]) + (float64(fRow[sxG*4])-float64(bRow[di]))*aR)
			oRow[di+1] = clampU8(float64(bRow[di+1]) + (float64(fRow[sxG*4+1])-float64(bRow[di+1]))*aG)
			oRow[di+2] = clampU8(float64(bRow[di+2]) + (float64(fRow[sxG*4+2])-float64(bRow[di+2]))*aB)
			oRow[di+3] = 255
		}
	}
	return out
}

func (nf *notFoundCover) glitchScreen(pic *image.NRGBA, strength float64, rng *rand.Rand) *image.NRGBA {
	W, H := nf.W, nf.H
	jump := int(math.Round(float64(rng.Intn(3)-1) * float64(H) * 0.02 * strength))
	rowShifts := make([]int, H)
	nBands := int(2 + 5*strength)
	for i := 0; i < nBands; i++ {
		st := rng.Intn(H)
		bh := max(1, H/90) + rng.Intn(max(1, H/11))
		sh := int((rng.Float64()*2.0 - 1.0) * float64(W) * 0.07 * strength)
		for y := st; y < min(H, st+bh); y++ {
			rowShifts[y] += sh
		}
	}
	split := int(math.Round(float64(W) * 0.012 * strength))
	scanline := rng.Float64() < 0.6*strength
	scanStep := max(2, H/60)

	out := image.NewNRGBA(image.Rect(0, 0, W, H))
	for y := 0; y < H; y++ {
		sy := (y - jump + H*4) % H
		shift := rowShifts[y]
		mult := 1.0
		if scanline && y%scanStep == 0 {
			mult = 0.45
		}
		oRow := out.Pix[y*out.Stride:]
		pRow := pic.Pix[sy*pic.Stride:]
		for x := 0; x < W; x++ {
			sxG := (x - shift + W*4) % W
			sxR := (sxG - split + W*4) % W
			sxB := (sxG + split + W*4) % W
			di := x * 4
			oRow[di] = clampU8(float64(pRow[sxR*4]) * mult)
			oRow[di+1] = clampU8(float64(pRow[sxG*4+1]) * mult)
			oRow[di+2] = clampU8(float64(pRow[sxB*4+2]) * mult)
			oRow[di+3] = 255
		}
	}
	return out
}

func (nf *notFoundCover) frame(phase float64) *image.NRGBA {
	const (
		holdFrac = 0.32
		outFrac  = 0.27
		fullFrac = 0.25
	)
	p := math.Mod(phase, 1.0)
	if p < 0 {
		p += 1.0
	}
	pos := p * float64(nf.beatCount)
	current := int(math.Floor(pos)) % nf.beatCount
	following := (current + 1) % nf.beatCount
	local := pos - math.Floor(pos)

	if local < holdFrac {
		if local >= holdFrac-0.042 && local < holdFrac-0.020 {
			rng := rand.New(rand.NewSource(int64(current*70001 + 17)))
			return nf.glitchDigits(nf.fills[current], 0.38, rng, 1.0)
		}
		still, ok := nf.stills[current]
		if !ok {
			still = nf.paintDigits(nf.fills[current])
			nf.stills[current] = still
		}
		frame := cloneNRGBA(still)
		if phase > 0 {
			travel := math.Mod(phase*3.0, 1.0)
			y := int(math.Round(travel * float64(nf.H)))
			drawHLine(frame, 0, nf.W, y, max(2, int(math.Round(2.0*nf.s))), color.NRGBA{255, 255, 255, 18})
		}
		return frame
	}

	if local < holdFrac+outFrac {
		amt := (local - holdFrac) / outFrac
		seed := int64(current*100000 + int(local*90000))
		if amt >= 0.14 && amt < 0.25 {
			seed = int64(current*100000 + 21000)
		} else if amt >= 0.52 && amt < 0.63 {
			seed = int64(current*100000 + 58000)
		}
		rng := rand.New(rand.NewSource(seed))
		roll := rng.Float64()
		if amt < 0.34 {
			fill := nf.fills[current]
			if roll >= 0.26 && roll < 0.48 {
				fill = nf.white
			} else if roll >= 0.48 {
				fill = nf.snow(rng)
			}
			dim := 1.0
			if roll > 0.92 {
				dim = 0.55
			}
			return nf.glitchDigits(fill, 0.55+amt, rng, dim)
		}
		if amt < 0.52 {
			return nf.glitchScreen(nf.fulls[current], 0.85, rng)
		}
		if amt < 0.71 {
			fill := nf.white
			if roll < 0.82 {
				fill = nf.snow(rng)
			}
			return nf.glitchDigits(fill, 0.86, rng, 1.0)
		}
		settle := (amt - 0.71) / 0.29
		return nf.glitchScreen(nf.fulls[current], 0.04+(1.0-settle)*0.72, rng)
	}

	if local < holdFrac+outFrac+fullFrac {
		if local >= holdFrac+outFrac+fullFrac-0.028 {
			rng := rand.New(rand.NewSource(int64(current*88003 + 31)))
			return nf.glitchScreen(nf.fulls[current], 0.32, rng)
		}
		return cloneNRGBA(nf.fulls[current])
	}

	amt := (local - holdFrac - outFrac - fullFrac) / math.Max(1e-4, 1.0-holdFrac-outFrac-fullFrac)
	seed := int64(current*100000 + int(local*90000))
	if amt >= 0.42 && amt < 0.56 {
		seed = int64(current*200000 + 48000)
	}
	rng := rand.New(rand.NewSource(seed))
	roll := rng.Float64()
	if amt < 0.34 {
		return nf.glitchScreen(nf.fulls[current], 0.48+amt*1.1, rng)
	}
	if amt < 0.72 {
		fill := nf.white
		if roll < 0.76 {
			fill = nf.snow(rng)
		}
		return nf.glitchDigits(fill, 0.86, rng, 1.0)
	}
	settleBack := (amt - 0.72) / 0.28
	return nf.glitchDigits(nf.fills[following], (1.0-settleBack)*0.48+0.02, rng, 1.0)
}

// ================================================================ Style 04: 预告 (Trailer)

type trailerCover struct {
	coverBase
	bands         []*image.Alpha
	windowMask    *image.Alpha
	windowRim     *image.NRGBA
	barMask       *image.Alpha
	barRim        *image.NRGBA
	skewRatio     float64
	winX, winY    int
	barX, barY    int
	windows       []*image.NRGBA
	bars          []*image.NRGBA
	grounds       []*image.NRGBA
	shade         *image.NRGBA
	overlay       *image.NRGBA
	tickH         float64
	tickIdleH     float64
	tickIdleW     float64
	tickActiveW   float64
	tickStep      float64
	tickPad       float64
	tickW, tickH2 int
	tickX, tickY  int
	tickBaseY     float64
	counters      []*image.NRGBA
	counterX      int
	counterY      int
}

func newTrailerCover(base coverBase) *trailerCover {
	tr := &trailerCover{coverBase: base}
	W, H, s := tr.W, tr.H, tr.s
	n := len(tr.pics)

	top := float64(int(float64(H) * 0.075))
	bottom := float64(int(float64(H) * 0.925))
	skew := float64(W) * 0.098
	left := float64(W) * 0.492
	right := float64(W) * 0.872

	mainPts := []pointF{{left, top}, {right, top}, {right - skew, bottom}, {left - skew, bottom}}
	barLeft, barRight := right+float64(W)*0.022, right+float64(W)*0.060
	barPts := []pointF{{barLeft, top}, {barRight, top}, {barRight - skew, bottom}, {barLeft - skew, bottom}}

	tr.windowMask = polygonMask(W, H, mainPts)
	rimR := max(1, int(math.Round(1.5*s)))
	tr.windowRim = alphaToNRGBA(morphRimAlpha(tr.windowMask, rimR, false), rgb{255, 255, 255}, 0.24)
	tr.barMask = polygonMask(W, H, barPts)
	tr.barRim = alphaToNRGBA(morphRimAlpha(tr.barMask, rimR, false), rgb{255, 255, 255}, 0.18)

	tr.skewRatio = skew / math.Max(1.0, bottom-top)
	const numBands = 5
	tr.bands = make([]*image.Alpha, numBands)
	for b := 0; b < numBands; b++ {
		f0 := left + (right-left)*float64(b)/float64(numBands)
		f1 := left + (right-left)*float64(b+1)/float64(numBands)
		tr.bands[b] = polygonMask(W, H, []pointF{
			{f0, top}, {f1, top}, {f1 - skew, bottom}, {f0 - skew, bottom},
		})
	}

	tr.winX, tr.winY = int(left-skew), int(top)
	winW := max(16, int(right-left+skew)+1)
	winH := max(16, int(bottom-top))
	tr.barX, tr.barY = int(barLeft-skew), int(top)
	barW := max(8, int(barRight-barLeft+skew)+1)
	barH := winH

	tr.windows = make([]*image.NRGBA, n)
	tr.bars = make([]*image.NRGBA, n)
	tr.grounds = make([]*image.NRGBA, n)
	for i := 0; i < n; i++ {
		if tr.animated || i == 0 {
			winIm, _, _ := tr.pic(i).framed(winW, winH, 0.5, false)
			tr.windows[i] = adjustContrast(winIm, 1.05)
			tr.grounds[i] = tr.backdrop(i, 0.36)
		}
		if tr.animated || i == 1%n {
			barIm, _, _ := tr.pic(i).framed(barW, barH, 0.5, true)
			tr.bars[i] = barIm
		}
	}

	tr.shade = image.NewNRGBA(image.Rect(0, 0, W, H))
	bc := tr.baseColor()
	str := tr.scrimStrength()
	invW := 1.0 / float64(max(1, W-1))
	for x := 0; x < W; x++ {
		xn := float64(x) * invW
		a := clampF(smoothstep((0.62-xn)/0.50)*0.92+0.10, 0, 1) * str
		au := clampU8(a * 255.0)
		for y := 0; y < H; y++ {
			di := y*tr.shade.Stride + x*4
			tr.shade.Pix[di], tr.shade.Pix[di+1], tr.shade.Pix[di+2], tr.shade.Pix[di+3] = bc.r, bc.g, bc.b, au
		}
	}

	tr.overlay = image.NewNRGBA(image.Rect(0, 0, W, H))
	marginX := float64(W) * 0.05
	block, margin, inkH := tr.buildTitleBlock(titleBlockOpts{
		maxWidth: float64(W) * 0.345,
		subStyle: "",
		mainFill: ghostWhite,
		align:    "left",
	})

	ribbonBottom := float64(int(float64(H) * 0.085))
	if tr.hasSub() {
		ribbonBottom = tr.buildRibbon(marginX, ribbonBottom)
	}
	ticksTop := tr.initTicksAndCounters(marginX, bottom, float64(W)*0.16)
	centerY := (ribbonBottom+ticksTop)/2.0 + tr.spec.offsetY*s
	compositeOver(tr.overlay, block, int(math.Round(marginX))-margin, int(math.Round(centerY-inkH/2.0))-margin)

	badge := playBadge(float64(H)*0.135, color.NRGBA{255, 255, 255, 235}, color.NRGBA{0, 0, 0, 96})
	inset := float64(H) * 0.035
	compositeOver(tr.overlay, badge,
		int(math.Round(right-skew-float64(badge.Bounds().Dx())-inset)),
		int(math.Round(bottom-float64(badge.Bounds().Dy())-inset)))
	return tr
}

func (tr *trailerCover) buildRibbon(textX, yPos float64) float64 {
	s := tr.s
	sub := newTitleLayout(tr.title, tr.subtitle, tr.fonts, tr.spec, s, float64(tr.W)*0.33, "sub", 1.0)
	defer sub.close()
	padY := tr.spec.subSize * s * 0.42
	h := math.Max(14.0, sub.height+padY*2)
	end := textX + sub.subWidth + float64(tr.W)*0.018
	slant := h * 0.62
	pts := []pointF{{0, yPos}, {end + slant, yPos}, {end, yPos + h}, {0, yPos + h}}
	mask := polygonMask(tr.W, tr.H, pts)
	ribbon := alphaToNRGBA(mask, tr.accent, 1.0)
	compositeOver(tr.overlay, ribbon, 0, 0)
	ink := contrastInk(tr.accent)
	txt := sub.render(tr.W, tr.H, textX, yPos+padY-sub.offsetY, "left", ink.rgba(255), ink.rgba(255), nil)
	compositeOver(tr.overlay, txt, 0, 0)
	return yPos + h
}

func (tr *trailerCover) initTicksAndCounters(left, bottom, width float64) float64 {
	W, H := float64(tr.W), float64(tr.H)
	n := len(tr.pics)
	tr.tickH = math.Max(15.0, H*0.085)
	tr.tickIdleH = tr.tickH * 0.68
	tr.tickIdleW = math.Max(2.4, W*0.0034)
	tr.tickActiveW = math.Max(4.6, W*0.0085)
	span := float64(max(1, n-1))
	tr.tickStep = math.Max(tr.tickIdleW*2, math.Min(W*0.032, width/span))
	tr.tickPad = (tr.tickActiveW - tr.tickIdleW) / 2.0
	ticksW := tr.tickStep*span + tr.tickActiveW + tr.tickH*tr.skewRatio
	tr.tickW = max(16, int(math.Ceil(ticksW+3)))
	tr.tickH2 = max(16, int(math.Ceil(tr.tickH+2)))
	tr.tickX = int(math.Round(left - tr.tickPad))
	tr.tickY = int(math.Round(bottom - float64(tr.tickH2)))
	tr.tickBaseY = float64(tr.tickH2) - 1.0

	// Build counter badges ("01 / 04").
	ch := math.Max(9.5, H*0.05)
	cW := max(40, int(math.Ceil(W*0.22)))
	cH := max(14, int(math.Ceil(ch*1.5)))
	tr.counterX = int(math.Round(left + ticksW + W*0.016))
	tr.counterY = int(math.Round(bottom - ch*1.25))
	ss := 2
	largeFace := newGlyphFace(tr.fonts.en, tr.fonts.fallback, ch*1.25*float64(ss))
	smallFace := newGlyphFace(tr.fonts.en, tr.fonts.fallback, ch*0.88*float64(ss))
	defer largeFace.close()
	defer smallFace.close()
	baseY := float64(cH*ss) * 0.80
	tr.counters = make([]*image.NRGBA, n)
	for i := 0; i < n; i++ {
		hi := image.NewNRGBA(image.Rect(0, 0, cW*ss, cH*ss))
		curStr := fmt.Sprintf("%02d", i+1)
		totStr := fmt.Sprintf("/ %02d", n)
		largeFace.drawLine(hi, 0, baseY, curStr, 0, ghostWhite.rgba(255))
		adv := largeFace.trackedWidth(curStr, 0)
		smallFace.drawLine(hi, adv+ch*float64(ss)*0.30, baseY, totStr, 0, silverInk.rgba(215))
		tr.counters[i] = scaleNRGBA(hi, cW, cH, true)
	}
	return bottom - tr.tickH
}

func (tr *trailerCover) renderTicks(current, following int, progress float64) *image.NRGBA {
	n := len(tr.pics)
	strip := image.NewNRGBA(image.Rect(0, 0, tr.tickW, tr.tickH2))
	for i := 0; i < n; i++ {
		amt := 0.0
		if i == current {
			amt += 1.0 - progress
		}
		if i == following {
			amt += progress
		}
		stroke := tr.tickIdleW + (tr.tickActiveW-tr.tickIdleW)*amt
		h := tr.tickIdleH + (tr.tickH-tr.tickIdleH)*amt
		slant := h * tr.skewRatio
		xp := tr.tickPad + float64(i)*tr.tickStep + (tr.tickIdleW-stroke)/2.0
		bot, top := tr.tickBaseY, tr.tickBaseY-h
		mask := polygonMask(tr.tickW, tr.tickH2, []pointF{
			{xp + slant, top}, {xp + slant + stroke, top}, {xp + stroke, bot}, {xp, bot},
		})
		col := mixRGB(rgb{255, 255, 255}, tr.accent, amt)
		alpha := (190.0 + (255.0-190.0)*amt) / 255.0
		compositeOver(strip, alphaToNRGBA(mask, col, alpha), 0, 0)
	}
	return strip
}

func (tr *trailerCover) frame(phase float64) *image.NRGBA {
	n := len(tr.pics)
	p := math.Mod(phase, 1.0)
	if p < 0 {
		p += 1.0
	}
	pos := p * float64(n)
	current := int(math.Floor(pos)) % n
	following := (current + 1) % n
	local := pos - math.Floor(pos)
	const hold = 0.56
	raw := 0.0
	if local > hold {
		raw = (local - hold) / (1.0 - hold)
	}
	progress := easeCosine(raw)

	ground := tr.grounds[current]
	if raw > 0 {
		ground = blendNRGBA(ground, tr.grounds[following], progress)
	}
	canvas := cloneNRGBA(ground)
	compositeOver(canvas, tr.shade, 0, 0)

	window := newNRGBA(tr.W, tr.H, color.NRGBA{0, 0, 0, 255})
	compositeOver(window, tr.windows[current], tr.winX, tr.winY)
	if raw > 0 {
		incoming := tr.windows[following]
		for b, mask := range tr.bands {
			start := float64(b) * 0.1
			amt := easeOutCubic((raw - start) / (1.0 - 0.1*float64(len(tr.bands)-1)))
			if amt <= 0 {
				continue
			}
			dir := -1.0
			if b%2 == 1 {
				dir = 1.0
			}
			offY := int(math.Round((1.0 - amt) * float64(tr.H) * dir))
			offX := int(math.Round(-float64(offY) * tr.skewRatio))
			moved := cloneNRGBA(window)
			compositeOver(moved, incoming, tr.winX+offX, tr.winY+offY)
			pasteMasked(window, moved, mask, 0, 0)
		}
	}
	pasteMasked(canvas, window, tr.windowMask, 0, 0)
	compositeOver(canvas, tr.windowRim, 0, 0)

	barLayer := newNRGBA(tr.W, tr.H, color.NRGBA{0, 0, 0, 255})
	if raw > 0 {
		barNext := tr.bars[(following+1)%n]
		slide := easeOutCubic(raw)
		bOffY := int(math.Round((1.0 - slide) * float64(tr.H)))
		bOffX := int(math.Round(-float64(bOffY) * tr.skewRatio))
		compositeOver(barLayer, adjustBrightness(tr.bars[following], 1.0-0.3*slide), tr.barX, tr.barY)
		compositeOver(barLayer, barNext, tr.barX+bOffX, tr.barY+bOffY)
	} else {
		compositeOver(barLayer, tr.bars[following], tr.barX, tr.barY)
	}
	pasteMasked(canvas, barLayer, tr.barMask, 0, 0)
	compositeOver(canvas, tr.barRim, 0, 0)

	if sh := glassSheen(tr.W, tr.H, tr.windowMask, phase, 9.0, 0.72, 0.15); sh != nil {
		compositeOver(canvas, sh, 0, 0)
	}
	compositeOver(canvas, tr.overlay, 0, 0)
	compositeOver(canvas, tr.renderTicks(current, following, progress), tr.tickX, tr.tickY)
	cntIdx := current
	if progress >= 0.5 {
		cntIdx = following
	}
	compositeOver(canvas, tr.counters[cntIdx], tr.counterX, tr.counterY)
	return canvas
}

// ================================================================ Style 05: 环幕 (Surround)

type surroundCover struct {
	coverBase
	ground  *image.NRGBA
	cardW   int
	cardH   int
	cards   []*image.NRGBA
	radius  float64
	focal   float64
	step    float64
	overlay *image.NRGBA
}

func newSurroundCover(base coverBase) *surroundCover {
	sc := &surroundCover{coverBase: base}
	W, H, s := sc.W, sc.H, sc.s
	n := len(sc.pics)

	bg := mixRGB(rgb{6, 6, 8}, sc.tint, 0.04*sc.ratio)
	sc.ground = newNRGBA(W, H, bg.rgba(255))
	sc.cardW = max(24, int(float64(W)*0.415))
	sc.cardH = max(24, int(float64(H)*0.87))
	rad := max(4, int(math.Round(26.0*s)))
	mask := roundedMask(sc.cardW, sc.cardH, rad)
	border := borderLayer(sc.cardW, sc.cardH, rad, color.NRGBA{255, 255, 255, 42}, math.Max(1.0, 2.0*s))

	sc.cards = make([]*image.NRGBA, n)
	for i := 0; i < n; i++ {
		im, _, _ := sc.pic(i).framed(sc.cardW, sc.cardH, 0.5, false)
		card := adjustContrast(im, 1.05)
		compositeOver(card, border, 0, 0)
		setAlphaFromMask(card, mask)
		sc.cards[i] = card
	}

	sc.radius = float64(W) * 0.62
	sc.focal = float64(W) * 0.98
	sc.step = (float64(sc.cardW) + float64(W)*0.022) / sc.radius

	sc.overlay = image.NewNRGBA(image.Rect(0, 0, W, H))
	str := sc.scrimStrength()
	for y := 0; y < H; y++ {
		yn := float64(y) / float64(max(1, H-1))
		a := clampU8(smoothstep((yn-0.46)/0.54) * 0.95 * str * 255.0)
		if a == 0 {
			continue
		}
		row := sc.overlay.Pix[y*sc.overlay.Stride:]
		for x := 0; x < W; x++ {
			di := x * 4
			row[di], row[di+1], row[di+2], row[di+3] = 4, 4, 6, a
		}
	}
	var acc *rgb
	if sc.customAccent {
		v := sc.accent
		acc = &v
	}
	block, margin, inkH := sc.buildTitleBlock(titleBlockOpts{
		maxWidth: float64(W) * 0.74,
		subStyle: "tag",
		mainFill: ghostWhite,
		subFill:  acc,
		shadow:   sc.textShadow(150),
		align:    "center",
	})
	compositeOver(sc.overlay, block,
		int(math.Round(float64(W)*0.13))-margin,
		int(math.Round(float64(H)*0.925-inkH))-margin+int(math.Round(sc.spec.offsetY*s)))
	return sc
}

func (sc *surroundCover) quad(angle float64) [4]pointF {
	hw := float64(sc.cardW) / 2.0
	hh := float64(sc.cardH) / 2.0
	cx := sc.radius * math.Sin(angle)
	cz := -sc.radius * (1.0 - math.Cos(angle))
	cosA, sinA := math.Cos(angle), math.Sin(angle)
	locals := [4][2]float64{{-hw, -hh}, {hw, -hh}, {hw, hh}, {-hw, hh}}
	var q [4]pointF
	for i, l := range locals {
		wx := cx + l[0]*cosA
		wz := cz - l[0]*sinA
		scale := sc.focal / math.Max(sc.focal*0.25, sc.focal+wz)
		q[i] = pointF{
			x: float64(sc.W)/2.0 + wx*scale,
			y: float64(sc.H)/2.0 + l[1]*scale,
		}
	}
	return q
}

func (sc *surroundCover) frame(phase float64) *image.NRGBA {
	n := len(sc.cards)
	current, _, progress := beats(phase, n, 0.62, easeInOutCubic)
	swing := 0.032 * math.Sin(phase*2.0*math.Pi*2.0)

	canvas := cloneNRGBA(sc.ground)
	type slotInfo struct {
		dist  float64
		slot  int
		angle float64
	}
	var slots []slotInfo
	maxAngle := 84.0 * math.Pi / 180.0
	for slot := -2; slot <= 3; slot++ {
		pos := float64(slot) - progress + swing
		angle := pos * sc.step
		if math.Abs(angle) < maxAngle {
			slots = append(slots, slotInfo{math.Abs(pos), slot, angle})
		}
	}
	// Insertion sort far-to-near (tiny slice <= 6).
	for i := 1; i < len(slots); i++ {
		for j := i; j > 0 && slots[j].dist > slots[j-1].dist; j-- {
			slots[j], slots[j-1] = slots[j-1], slots[j]
		}
	}
	for _, sl := range slots {
		idx := ((current+sl.slot)%n + n) % n
		shade := 1.0 - math.Min(0.50, sl.dist*0.36)
		warpOnto(canvas, sc.cards[idx], sc.quad(sl.angle), shade)
	}
	if sh := sweepSheen(sc.W, sc.H, phase, 0.35, 0.10, 7.0, 0.35); sh != nil {
		compositeOver(canvas, sh, 0, 0)
	}
	compositeOver(canvas, sc.overlay, 0, 0)
	return canvas
}

// ================================================================ Style 06: 景深 (Depth)

type depthCover struct {
	coverBase
	levels      int
	grounds     []*image.NRGBA
	frontW      int
	frontH      int
	centerX     float64
	centerY     float64
	frontMask   *image.Alpha
	cards       []*image.NRGBA
	backCards   []*image.NRGBA
	frontShadow *image.NRGBA
	overlay     *image.NRGBA
}

func newDepthCover(base coverBase) *depthCover {
	dc := &depthCover{
		coverBase: base,
		levels:    3,
	}
	W, H, s := dc.W, dc.H, dc.s
	n := len(dc.pics)

	dc.grounds = make([]*image.NRGBA, n)
	for i := 0; i < n; i++ {
		if dc.animated || i == 0 {
			dc.grounds[i] = dc.backdrop(i, 0.34)
		}
	}
	dc.frontW = max(32, int(float64(W)*0.70))
	dc.frontH = max(24, int(float64(H)*0.72))
	dc.centerX = float64(W) / 2.0
	dc.centerY = float64(H) * 0.595
	rad := max(4, int(math.Round(38.0*s)))
	mask := roundedMask(dc.frontW, dc.frontH, rad)
	left := int(math.Round(dc.centerX - float64(dc.frontW)/2.0))
	top := int(math.Round(dc.centerY - float64(dc.frontH)/2.0))
	dc.frontMask = image.NewAlpha(image.Rect(0, 0, W, H))
	pasteAlpha(dc.frontMask, mask, left, top)
	border := borderLayer(dc.frontW, dc.frontH, rad, color.NRGBA{255, 255, 255, 52}, math.Max(1.0, 2.0*s))

	dc.cards = make([]*image.NRGBA, n)
	dc.backCards = make([]*image.NRGBA, n)
	dofR := math.Max(0.8, 1.8*s)
	for i := 0; i < n; i++ {
		im, _, _ := dc.pic(i).framed(dc.frontW, dc.frontH, 0.5, false)
		card := adjustContrast(im, 1.05)
		compositeOver(card, border, 0, 0)
		setAlphaFromMask(card, mask)
		dc.cards[i] = card
		if dc.animated || i >= 2 {
			soft := gaussianBlurNRGBA(card, dofR)
			setAlphaFromMask(soft, mask)
			dc.backCards[i] = soft
		}
	}

	dc.overlay = image.NewNRGBA(image.Rect(0, 0, W, H))
	scrim := image.NewNRGBA(image.Rect(0, 0, dc.frontW, dc.frontH))
	str := dc.scrimStrength()
	for y := 0; y < dc.frontH; y++ {
		yn := float64(y) / float64(max(1, dc.frontH-1))
		a := clampF(smoothstep((yn-0.30)/0.70)*0.94*str, 0, 1)
		sRow := scrim.Pix[y*scrim.Stride:]
		mRow := mask.Pix[y*mask.Stride:]
		for x := 0; x < dc.frontW; x++ {
			au := clampU8(a * float64(mRow[x]))
			if au == 0 {
				continue
			}
			di := x * 4
			sRow[di], sRow[di+1], sRow[di+2], sRow[di+3] = 4, 4, 6, au
		}
	}
	compositeOver(dc.overlay, scrim, left, top)

	pad := float64(dc.frontW) * 0.05
	var acc *rgb
	if dc.customAccent {
		v := dc.accent
		acc = &v
	}
	block, margin, inkH := dc.buildTitleBlock(titleBlockOpts{
		maxWidth:   float64(dc.frontW) * 0.86,
		subStyle:   "tag",
		button:     true,
		mainFill:   ghostWhite,
		subFill:    acc,
		buttonFill: acc,
		shadow:     dc.textShadow(130),
		align:      "left",
	})
	compositeOver(dc.overlay, block,
		int(math.Round(float64(left)+pad))-margin,
		int(math.Round(float64(top)+float64(dc.frontH)*0.92-inkH))-margin+int(math.Round(dc.spec.offsetY*s)))

	dc.frontShadow = shadowLayer(W, H, left, top, left+dc.frontW, top+dc.frontH, rad, 30.0*s, 0.60, 12.0*s)
	return dc
}

func (dc *depthCover) drawCard(canvas *image.NRGBA, card, soft *image.NRGBA, level float64) {
	var scale, rise, shade, fade float64
	if level >= 0 {
		scale = 1.0 - 0.105*level
		rise = level * float64(dc.H) * 0.098
		shade = 1.0 - 0.24*level
		if level <= float64(dc.levels-1) {
			fade = 1.0
		} else {
			fade = math.Max(0, float64(dc.levels)-level)
		}
	} else {
		scale = 1.0 - level*0.34
		rise = level * float64(dc.H) * 0.05
		shade = 1.0
		fade = math.Max(0, 1.0-easeOutCubic(math.Min(1.0, -level*1.15)))
	}
	if fade <= 0.005 {
		return
	}
	src := card
	if soft != nil && level >= 1.35 {
		src = soft
	}
	nw := max(2, int(math.Round(float64(dc.frontW)*scale)))
	nh := max(2, int(math.Round(float64(dc.frontH)*scale)))
	layer := scaleNRGBA(src, nw, nh, false)
	if shade < 0.999 {
		layer = adjustBrightness(layer, math.Max(0.2, shade))
	}
	ox := int(math.Round(dc.centerX - float64(nw)/2.0))
	oy := int(math.Round(dc.centerY - rise - float64(nh)/2.0))
	compositeOverAlpha(canvas, layer, ox, oy, fade)
}

func (dc *depthCover) frame(phase float64) *image.NRGBA {
	n := len(dc.cards)
	current, following, progress := beats(phase, n, 0.62, easeInOutCubic)
	ground := dc.grounds[current]
	if progress > 0 {
		ground = blendNRGBA(ground, dc.grounds[following], progress)
	}
	canvas := cloneNRGBA(ground)

	for depth := dc.levels; depth >= 2; depth-- {
		idx := (current + depth) % n
		dc.drawCard(canvas, dc.cards[idx], dc.backCards[idx], float64(depth)-progress)
	}
	if progress <= 0.001 {
		dc.drawCard(canvas, dc.cards[(current+1)%n], nil, 1.0)
		compositeOver(canvas, dc.frontShadow, 0, 0)
		dc.drawCard(canvas, dc.cards[current], nil, 0.0)
		compositeOver(canvas, dc.overlay, 0, 0)
		if sh := glassSheen(dc.W, dc.H, dc.frontMask, phase, 10.0, 0.1, 0.10); sh != nil {
			compositeOver(canvas, sh, 0, 0)
		}
		return canvas
	}
	compositeOver(canvas, dc.frontShadow, 0, 0)
	dc.drawCard(canvas, dc.cards[(current+1)%n], nil, 1.0-progress)
	compositeOver(canvas, dc.overlay, 0, 0)
	dc.drawCard(canvas, dc.cards[current], nil, -progress)
	return canvas
}

// ================================================================ Style 07: 详情 (Detail)

type detailCover struct {
	coverBase
	grounds         []*image.NRGBA
	shade           *image.NRGBA
	heroX, heroY    int
	heroW, heroH    int
	heroMask        *image.Alpha
	heroSheenMask   *image.Alpha
	heroes          []*image.NRGBA
	overlay         *image.NRGBA
	badge           *image.NRGBA
	badgeX, badgeY  int
	thumbGap        int
	thumbW, thumbH  int
	thumbX, thumbY  int
	thumbMask       *image.Alpha
	thumbBorder     *image.NRGBA
	thumbNextBorder *image.NRGBA
	thumbs          []*image.NRGBA
}

func newDetailCover(base coverBase) *detailCover {
	dt := &detailCover{coverBase: base}
	W, H, s := dt.W, dt.H, dt.s
	n := len(dt.pics)

	dt.grounds = make([]*image.NRGBA, n)
	for i := 0; i < n; i++ {
		if dt.animated || i == 0 {
			dt.grounds[i] = dt.backdrop(i, 0.32)
		}
	}
	dt.shade = image.NewNRGBA(image.Rect(0, 0, W, H))
	bc := dt.baseColor()
	str := dt.scrimStrength()
	for y := 0; y < H; y++ {
		yn := float64(y) / float64(max(1, H-1))
		a := clampU8(clampF((0.62+smoothstep((yn-0.45)/0.45)*0.36)*str, 0, 1) * 255.0)
		row := dt.shade.Pix[y*dt.shade.Stride:]
		for x := 0; x < W; x++ {
			di := x * 4
			row[di], row[di+1], row[di+2], row[di+3] = bc.r, bc.g, bc.b, a
		}
	}

	dt.heroX = int(float64(W) * 0.046)
	dt.heroY = int(float64(H) * 0.085)
	dt.heroW = max(32, int(float64(W)*0.50))
	dt.heroH = max(24, int(float64(H)*0.585))
	rad := max(4, int(math.Round(36.0*s)))
	dt.heroMask = roundedMask(dt.heroW, dt.heroH, rad)
	heroBorder := borderLayer(dt.heroW, dt.heroH, rad, color.NRGBA{255, 255, 255, 54}, math.Max(1.0, 2.0*s))
	dt.heroes = make([]*image.NRGBA, n)
	for i := 0; i < n; i++ {
		if dt.animated || i == 0 {
			im, _, _ := dt.pic(i).framed(dt.heroW, dt.heroH, 0.5, false)
			hero := adjustContrast(im, 1.05)
			compositeOver(hero, heroBorder, 0, 0)
			dt.heroes[i] = hero
		}
	}
	dt.heroSheenMask = image.NewAlpha(image.Rect(0, 0, W, H))
	pasteAlpha(dt.heroSheenMask, dt.heroMask, dt.heroX, dt.heroY)

	dt.overlay = shadowLayer(W, H, dt.heroX, dt.heroY, dt.heroX+dt.heroW, dt.heroY+dt.heroH, rad, 30.0*s, 0.55, 12.0*s)
	dt.badge = playBadge(float64(dt.heroH)*0.17, color.NRGBA{255, 255, 255, 235}, color.NRGBA{0, 0, 0, 90})
	inset := max(3, int(float64(dt.heroH)*0.05))
	dt.badgeX = dt.heroX + dt.heroW - dt.badge.Bounds().Dx() - inset
	dt.badgeY = dt.heroY + dt.heroH - dt.badge.Bounds().Dy() - inset

	textX := float64(W) * 0.588
	var acc *rgb
	if dt.customAccent {
		v := dt.accent
		acc = &v
	}
	block, margin, inkH := dt.buildTitleBlock(titleBlockOpts{
		maxWidth: float64(W) * 0.37,
		subStyle: "text",
		mainFill: ghostWhite,
		subFill:  acc,
		shadow:   dt.textShadow(120),
		align:    "left",
	})
	var chip *image.NRGBA
	if acc != nil {
		chip = playChip(dt.spec.subSize*s*1.72, dt.spec.subSize*s*3.0, *acc, contrastInk(*acc))
	} else {
		chip = playChip(dt.spec.subSize*s*1.72, dt.spec.subSize*s*3.0, ghostWhite, cardDark)
	}
	totalH := inkH + 44.0*s + float64(chip.Bounds().Dy())
	top := float64(dt.heroY) + (float64(dt.heroH)-totalH)/2.0 + dt.spec.offsetY*s
	compositeOver(dt.overlay, block, int(math.Round(textX))-margin, int(math.Round(top))-margin)
	compositeOver(dt.overlay, chip, int(math.Round(textX)), int(math.Round(top+inkH+44.0*s)))

	dt.thumbGap = max(4, int(float64(W)*0.0125))
	dt.thumbW = max(20, int(float64(W-dt.heroX*2-dt.thumbGap*3)/4.0))
	dt.thumbH = max(16, int(float64(H)*0.235))
	dt.thumbX = dt.heroX
	dt.thumbY = int(float64(H) * 0.715)
	tRad := max(3, int(math.Round(26.0*s)))
	dt.thumbMask = roundedMask(dt.thumbW, dt.thumbH, tRad)
	dt.thumbBorder = borderLayer(dt.thumbW, dt.thumbH, tRad, color.NRGBA{255, 255, 255, 48}, math.Max(1.0, 1.8*s))
	dt.thumbNextBorder = borderLayer(dt.thumbW, dt.thumbH, tRad, dt.accent.rgba(195), math.Max(1.2, 2.6*s))
	dt.thumbs = make([]*image.NRGBA, n)
	for i := 0; i < n; i++ {
		im, _, _ := dt.pic(i).framed(dt.thumbW, dt.thumbH, 0.5, false)
		dt.thumbs[i] = adjustBrightness(im, 0.88)
	}
	return dt
}

func (dt *detailCover) frame(phase float64) *image.NRGBA {
	n := len(dt.pics)
	current, following, progress := beats(phase, n, 0.56, easeInOutCubic)
	ground := dt.grounds[current]
	if progress > 0 {
		ground = blendNRGBA(ground, dt.grounds[following], progress)
	}
	canvas := slidNRGBA(ground, breathe(phase, 2, 0.03), 0, 0)
	compositeOver(canvas, dt.shade, 0, 0)
	compositeOver(canvas, dt.overlay, 0, 0)

	hero := dt.heroes[current]
	if progress > 0 {
		hero = adjustBrightness(hero, 1.0-0.45*progress)
	}
	pasteMasked(canvas, hero, dt.heroMask, dt.heroX, dt.heroY)
	if sh := glassSheen(dt.W, dt.H, dt.heroSheenMask, phase, 11.0, 0.5, 0.09); sh != nil {
		compositeOver(canvas, sh, 0, 0)
	}
	if progress <= 0.001 {
		compositeOver(canvas, dt.badge, dt.badgeX, dt.badgeY)
	}

	step := float64(dt.thumbW + dt.thumbGap)
	startSlot, endSlot := 0, 4
	if progress > 0 {
		startSlot, endSlot = 1, 5
	}
	for slot := startSlot; slot < endSlot; slot++ {
		xp := int(math.Round(float64(dt.thumbX) + (float64(slot)-progress)*step))
		idx := (current + 1 + slot) % n
		pasteMasked(canvas, dt.thumbs[idx], dt.thumbMask, xp, dt.thumbY)
		ring := dt.thumbBorder
		if progress <= 0.001 && slot == 0 {
			ring = dt.thumbNextBorder
		}
		compositeOver(canvas, ring, xp, dt.thumbY)
	}
	if progress <= 0.001 {
		return canvas
	}

	grow := easeOutCubic(progress)
	fw := max(8, int(math.Round(float64(dt.thumbW)+float64(dt.heroW-dt.thumbW)*grow)))
	fh := max(8, int(math.Round(float64(dt.thumbH)+float64(dt.heroH-dt.thumbH)*grow)))
	fx := int(math.Round(float64(dt.thumbX) + float64(dt.heroX-dt.thumbX)*grow))
	fy := int(math.Round(float64(dt.thumbY) + float64(dt.heroY-dt.thumbY)*grow))
	flying := scaleNRGBA(dt.heroes[following], fw, fh, false)
	rad := max(3, int(math.Round(30.0*dt.s+6.0*dt.s*grow)))
	compositeOver(canvas, shadowLayer(dt.W, dt.H, fx, fy, fx+fw, fy+fh, rad, 26.0*dt.s, 0.55, 10.0*dt.s), 0, 0)
	pasteMasked(canvas, flying, roundedMask(fw, fh, rad), fx, fy)
	if progress > 0.8 {
		compositeOverAlpha(canvas, dt.badge, dt.badgeX, dt.badgeY, (progress-0.8)/0.2)
	}
	return canvas
}

// ================================================================ Style 08: 扇面 (Fan)

type fanCover struct {
	coverBase
	step      float64
	beatCount int
	grounds   []*image.NRGBA
	shade     *image.NRGBA
	posterW   int
	posterH   int
	orbit     float64
	pivotX    float64
	pivotY    float64
	posters   []*image.NRGBA
	overlay   *image.NRGBA
}

func newFanCover(base coverBase) *fanCover {
	fc := &fanCover{
		coverBase: base,
		step:      10.8 * math.Pi / 180.0,
		beatCount: min(4, max(1, len(base.pics))),
	}
	W, H, s := fc.W, fc.H, fc.s
	fc.grounds = make([]*image.NRGBA, fc.beatCount)
	for i := 0; i < fc.beatCount; i++ {
		if fc.animated || i == 0 {
			fc.grounds[i] = fc.backdrop(i, 0.32)
		}
	}

	fc.shade = image.NewNRGBA(image.Rect(0, 0, W, H))
	bc := fc.baseColor()
	str := fc.scrimStrength()
	for y := 0; y < H; y++ {
		yn := float64(y) / float64(max(1, H-1))
		a := clampU8(clampF((0.82-yn*0.46)*str, 0, 1) * 255.0)
		row := fc.shade.Pix[y*fc.shade.Stride:]
		for x := 0; x < W; x++ {
			di := x * 4
			row[di], row[di+1], row[di+2], row[di+3] = bc.r, bc.g, bc.b, a
		}
	}

	fc.posterH = max(32, int(float64(H)*0.68))
	fc.posterW = max(24, int(float64(fc.posterH)*0.68))
	fc.orbit = float64(H) * 2.45
	fc.pivotX = float64(W) / 2.0
	fc.pivotY = float64(H)*0.678 + fc.orbit

	rad := max(4, int(math.Round(30.0*s)))
	mask := roundedMask(fc.posterW, fc.posterH, rad)
	border := borderLayer(fc.posterW, fc.posterH, rad, color.NRGBA{255, 255, 255, 64}, math.Max(1.0, 2.5*s))
	n := len(fc.pics)
	fc.posters = make([]*image.NRGBA, n)
	for i := 0; i < n; i++ {
		im, _, _ := fc.pic(i).framed(fc.posterW, fc.posterH, 0.5, false)
		p := adjustContrast(im, 1.05)
		compositeOver(p, border, 0, 0)
		setAlphaFromMask(p, mask)
		fc.posters[i] = p
	}

	// Top soft radial glow + centered title/subtitle.
	fc.overlay = image.NewNRGBA(image.Rect(0, 0, W, H))
	invW := 1.0 / float64(max(1, W-1))
	invH := 1.0 / float64(max(1, H-1))
	for y := 0; y < H; y++ {
		dy := (float64(y)*invH - 0.06) / 0.25
		dy2 := dy * dy
		row := fc.overlay.Pix[y*fc.overlay.Stride:]
		for x := 0; x < W; x++ {
			dx := (float64(x)*invW - 0.50) / 0.40
			g := math.Exp(-(dx*dx + dy2)) * 0.72 * str
			au := clampU8(g * 255.0)
			if au == 0 {
				continue
			}
			di := x * 4
			row[di], row[di+1], row[di+2], row[di+3] = 6, 7, 10, au
		}
	}
	subAcc := fc.accent
	block, margin, _ := fc.buildTitleBlock(titleBlockOpts{
		maxWidth: float64(W) * 0.78,
		subStyle: "text",
		mainFill: ghostWhite,
		subFill:  &subAcc,
		shadow:   fc.textShadow(160),
		align:    "center",
	})
	compositeOver(fc.overlay, block,
		int(math.Round(float64(W)*0.11))-margin,
		int(math.Round(float64(H)*0.044))-margin+int(math.Round(fc.spec.offsetY*s)))
	return fc
}

func (fc *fanCover) drawPoster(canvas, poster *image.NRGBA, position float64) {
	angle := position * fc.step
	cx := fc.pivotX + math.Sin(angle)*fc.orbit
	cy := fc.pivotY - math.Cos(angle)*fc.orbit
	dist := math.Abs(position)
	shade := 1.0 - math.Min(0.48, dist*0.18)
	if dist < 0.20 {
		shade = 1.03
	}
	turned := rotateExpanded(poster, angle, shade)
	xp := int(math.Round(cx - float64(turned.Bounds().Dx())/2.0))
	yp := int(math.Round(cy - float64(turned.Bounds().Dy())/2.0))

	blurR := math.Max(1.0, 12.0*fc.s)
	shA := gaussianBlurAlpha(extractAlpha(turned), blurR)
	sh := alphaToNRGBA(shA, rgb{0, 0, 0}, 0.50)
	compositeOver(canvas, sh, xp, yp+int(math.Round(8.0*fc.s)))
	compositeOver(canvas, turned, xp, yp)
}

func (fc *fanCover) frame(phase float64) *image.NRGBA {
	current, following, progress := beats(phase, fc.beatCount, 0.48, easeQuint)
	breath := breathe(phase, 2, 0.022)

	ground := fc.grounds[current]
	if progress > 0 {
		ground = blendNRGBA(ground, fc.grounds[following], clampF(progress, 0, 1))
	}
	canvas := slidNRGBA(ground, breath, 0, 0)
	compositeOver(canvas, fc.shade, 0, 0)

	type slotItem struct {
		slot int
		pos  float64
		dist float64
	}
	var slots []slotItem
	for s := -3; s <= 4; s++ {
		pos := float64(s) - progress
		if math.Abs(pos) <= 3.8 {
			slots = append(slots, slotItem{s, pos, math.Abs(pos)})
		}
	}
	for i := 1; i < len(slots); i++ {
		for j := i; j > 0 && slots[j].dist > slots[j-1].dist; j-- {
			slots[j], slots[j-1] = slots[j-1], slots[j]
		}
	}
	n := len(fc.posters)
	for _, sl := range slots {
		idx := ((current+sl.slot)%n + n) % n
		fc.drawPoster(canvas, fc.posters[idx], sl.pos)
	}
	compositeOver(canvas, fc.overlay, 0, 0)
	return canvas
}
