package media

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"sort"
	"sync"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// DefaultMaxImageDim bounds the maximum width or height accepted for any single decoded image.
	DefaultMaxImageDim = 8192
	// DefaultMaxImagePixels bounds the maximum decoded pixel count (~96 MiB RGBA) for a single image.
	DefaultMaxImagePixels = 24_000_000
	// DefaultAggregatePixelBudget bounds total decoded/retained pixels across one material batch (~192 MiB RGBA).
	DefaultAggregatePixelBudget = 48_000_000
	// MaxRetainedImageDim downsamples overly large decoded images before retaining them in memory.
	MaxRetainedImageDim = 1920
)

// ErrImageTooLarge indicates an image exceeds dimension, single-image pixel, or aggregate pixel limits.
var ErrImageTooLarge = errors.New("image dimensions or pixel count exceed safety limit")

// CandidateScore breaks down the visual quality heuristics for a media candidate image.
type CandidateScore struct {
	Total       float64
	Aspect      float64
	Resolution  float64
	Sharpness   float64
	Contrast    float64
	Saturation  float64
	Penalty     float64
	PinnedBoost float64
}

// ScoredCandidate holds a media candidate and its computed score.
type ScoredCandidate struct {
	ItemID    string
	ImageType string
	Tag       string
	AltTag    string
	Pinned    bool
	Score     CandidateScore
	Preview   image.Image
}

// DecodeImage decodes JPEG, PNG, GIF, or WebP raster bytes into an image.Image
// while enforcing default dimension and pixel limits to protect against image bombs.
func DecodeImage(data []byte) (image.Image, error) {
	return DecodeImageBounded(data, DefaultMaxImagePixels, DefaultMaxImageDim)
}

// DecodeImageBounded inspects image dimensions via image.DecodeConfig before decoding
// to prevent decompression bombs from exhausting process memory.
func DecodeImageBounded(data []byte, maxPixels, maxDim int) (image.Image, error) {
	if maxPixels <= 0 {
		maxPixels = DefaultMaxImagePixels
	}
	if maxDim <= 0 {
		maxDim = DefaultMaxImageDim
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, errors.New("无效图片尺寸")
	}
	if cfg.Width > maxDim || cfg.Height > maxDim {
		return nil, fmt.Errorf("%w: %dx%d 超过最大边长 %d", ErrImageTooLarge, cfg.Width, cfg.Height, maxDim)
	}
	if int64(cfg.Width) > math.MaxInt64/int64(cfg.Height) {
		return nil, fmt.Errorf("%w: 像素计算溢出", ErrImageTooLarge)
	}
	pixels := int64(cfg.Width) * int64(cfg.Height)
	if pixels > int64(maxPixels) {
		return nil, fmt.Errorf("%w: %dx%d (%d 像素) 超过上限 %d", ErrImageTooLarge, cfg.Width, cfg.Height, pixels, maxPixels)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w > maxDim || h > maxDim || int64(w)*int64(h) > int64(maxPixels) {
		return nil, fmt.Errorf("%w: 解码后尺寸 %dx%d 超限", ErrImageTooLarge, w, h)
	}
	return img, nil
}

// DownsampleIfLarge proportionally downscales an image if either dimension exceeds maxDim.
func DownsampleIfLarge(img image.Image, maxDim int) image.Image {
	if img == nil || maxDim <= 0 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxDim && h <= maxDim {
		return img
	}
	scale := float64(maxDim) / float64(w)
	if h > w {
		scale = float64(maxDim) / float64(h)
	}
	nw := int(math.Round(float64(w) * scale))
	nh := int(math.Round(float64(h) * scale))
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), img, b, xdraw.Src, nil)
	return dst
}

// PixelBudget tracks aggregate decoded and retained pixel memory safely across goroutines.
type PixelBudget struct {
	mu          sync.Mutex
	maxPixels   int64
	usedPixels  int64
	peakPixels  int64
}

// NewPixelBudget creates a thread-safe pixel budget capped at maxPixels.
func NewPixelBudget(maxPixels int64) *PixelBudget {
	if maxPixels <= 0 {
		maxPixels = DefaultAggregatePixelBudget
	}
	return &PixelBudget{maxPixels: maxPixels}
}

// DecodeBounded decodes an image under both per-image limits and the aggregate pixel budget,
// downsampling to retainMaxDim before accounting for long-term retention.
func (pb *PixelBudget) DecodeBounded(data []byte, maxPixels, maxDim, retainMaxDim int) (image.Image, error) {
	if maxPixels <= 0 {
		maxPixels = DefaultMaxImagePixels
	}
	if maxDim <= 0 {
		maxDim = DefaultMaxImageDim
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, errors.New("无效图片尺寸")
	}
	if cfg.Width > maxDim || cfg.Height > maxDim {
		return nil, fmt.Errorf("%w: %dx%d 超过最大边长 %d", ErrImageTooLarge, cfg.Width, cfg.Height, maxDim)
	}
	if int64(cfg.Width) > math.MaxInt64/int64(cfg.Height) {
		return nil, fmt.Errorf("%w: 像素计算溢出", ErrImageTooLarge)
	}
	decodePx := int64(cfg.Width) * int64(cfg.Height)
	if decodePx > int64(maxPixels) {
		return nil, fmt.Errorf("%w: %dx%d (%d 像素) 超过单图上限 %d", ErrImageTooLarge, cfg.Width, cfg.Height, decodePx, maxPixels)
	}

	if pb != nil {
		pb.mu.Lock()
		if pb.usedPixels+decodePx > pb.maxPixels {
			pb.mu.Unlock()
			return nil, fmt.Errorf("%w: 累计像素预算耗尽 (%d+%d > %d)", ErrImageTooLarge, pb.usedPixels, decodePx, pb.maxPixels)
		}
		pb.usedPixels += decodePx
		if pb.usedPixels > pb.peakPixels {
			pb.peakPixels = pb.usedPixels
		}
		pb.mu.Unlock()
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		if pb != nil {
			pb.mu.Lock()
			pb.usedPixels -= decodePx
			pb.mu.Unlock()
		}
		return nil, err
	}

	if retainMaxDim > 0 {
		img = DownsampleIfLarge(img, retainMaxDim)
	}
	b := img.Bounds()
	retainedPx := int64(b.Dx()) * int64(b.Dy())
	if pb != nil {
		pb.mu.Lock()
		// Release the difference between transient decode raster and retained downsampled raster.
		pb.usedPixels += retainedPx - decodePx
		if pb.usedPixels < 0 {
			pb.usedPixels = 0
		}
		pb.mu.Unlock()
	}
	return img, nil
}

// ScoreCandidate scores a candidate preview image for cover suitability.
// desiredAspect: "poster" (~2:3), "wide" (~16:9), or "dual" (accepts either).
func ScoreCandidate(img image.Image, desiredAspect string, recentPenalty float64, pinned bool) CandidateScore {
	if img == nil {
		return CandidateScore{Total: -1}
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return CandidateScore{Total: -1}
	}

	aspect := float64(w) / float64(h)
	aspectScore := scoreAspect(aspect, desiredAspect)

	minDim := float64(minInt(w, h))
	resScore := clamp01(minDim / 360.0)

	// Sample onto a compact <= 96x96 luminance & saturation grid for fast sharpness/contrast/color metrics.
	gw := minInt(w, 96)
	gh := minInt(h, 96)
	lum := make([]float64, gw*gh)
	var lumSum, satSum float64

	for gy := 0; gy < gh; gy++ {
		sy := b.Min.Y + (gy*h)/gh
		rowOff := gy * gw
		for gx := 0; gx < gw; gx++ {
			sx := b.Min.X + (gx*w)/gw
			r16, g16, b16, _ := img.At(sx, sy).RGBA()
			rf := float64(r16) / 65535.0
			gf := float64(g16) / 65535.0
			bf := float64(b16) / 65535.0
			y := 0.299*rf + 0.587*gf + 0.114*bf
			lum[rowOff+gx] = y
			lumSum += y

			maxC := math.Max(rf, math.Max(gf, bf))
			minC := math.Min(rf, math.Min(gf, bf))
			if maxC > 0.001 {
				satSum += (maxC - minC) / maxC
			}
		}
	}

	n := float64(gw * gh)
	meanLum := lumSum / n
	var varLum float64
	for _, y := range lum {
		d := y - meanLum
		varLum += d * d
	}
	stdLum := math.Sqrt(varLum / n)

	// Discrete 4-neighbor Laplacian variance as sharpness proxy.
	var lapSum, lapSqSum float64
	lapCount := 0
	for gy := 1; gy < gh-1; gy++ {
		row := gy * gw
		for gx := 1; gx < gw-1; gx++ {
			c := lum[row+gx]
			lap := 4*c - lum[row+gx-1] - lum[row+gx+1] - lum[row-gw+gx] - lum[row+gw+gx]
			lapSum += lap
			lapSqSum += lap * lap
			lapCount++
		}
	}
	var lapVar float64
	if lapCount > 0 {
		meanLap := lapSum / float64(lapCount)
		lapVar = (lapSqSum / float64(lapCount)) - meanLap*meanLap
		if lapVar < 0 {
			lapVar = 0
		}
	}

	sharpScore := clamp01(math.Sqrt(lapVar) / 0.14)
	contrastScore := clamp01(stdLum / 0.26)
	// Penalize near-black or completely overexposed images.
	if meanLum < 0.06 || meanLum > 0.94 {
		contrastScore *= 0.25
	}
	meanSat := satSum / n
	// Sweet spot saturation around 0.25..0.75.
	satScore := clamp01(meanSat / 0.45)

	pinnedBoost := 0.0
	if pinned {
		pinnedBoost = 1.5
	}

	total := 0.32*aspectScore +
		0.18*resScore +
		0.24*sharpScore +
		0.14*contrastScore +
		0.12*satScore -
		recentPenalty +
		pinnedBoost

	return CandidateScore{
		Total:       total,
		Aspect:      aspectScore,
		Resolution:  resScore,
		Sharpness:   sharpScore,
		Contrast:    contrastScore,
		Saturation:  satScore,
		Penalty:     recentPenalty,
		PinnedBoost: pinnedBoost,
	}
}

// SelectBest picks up to count highest-scoring candidates deterministically.
func SelectBest(candidates []ScoredCandidate, count int) []ScoredCandidate {
	if len(candidates) == 0 || count <= 0 {
		return nil
	}
	sorted := append([]ScoredCandidate(nil), candidates...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Pinned != sorted[j].Pinned {
			return sorted[i].Pinned
		}
		if math.Abs(sorted[i].Score.Total-sorted[j].Score.Total) > 1e-6 {
			return sorted[i].Score.Total > sorted[j].Score.Total
		}
		return sorted[i].ItemID < sorted[j].ItemID
	})
	if len(sorted) > count {
		sorted = sorted[:count]
	}
	return sorted
}

func scoreAspect(aspect float64, desired string) float64 {
	posterTarget := 2.0 / 3.0 // 0.667
	wideTarget := 16.0 / 9.0  // 1.778
	posterScore := math.Exp(-math.Abs(math.Log(aspect/posterTarget)) * 2.2)
	wideScore := math.Exp(-math.Abs(math.Log(aspect/wideTarget)) * 2.2)
	switch desired {
	case "poster":
		return posterScore
	case "wide":
		return wideScore
	case "dual":
		return math.Max(posterScore, wideScore)
	default:
		return math.Max(posterScore, wideScore)
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
