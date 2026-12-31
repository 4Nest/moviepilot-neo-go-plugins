package media

import (
	"bytes"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"sort"

	_ "golang.org/x/image/webp"
)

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

// DecodeImage decodes JPEG, PNG, GIF, or WebP raster bytes into an image.Image.
func DecodeImage(data []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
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
