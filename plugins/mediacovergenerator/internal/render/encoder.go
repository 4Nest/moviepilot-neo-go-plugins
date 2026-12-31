package render

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

// Engine renders static and animated media library covers.
type Engine struct {
	ffmpegPath string

	// ffmpegMu serializes ffmpeg subprocesses so PGID RSS stays well under watchdog limits.
	ffmpegMu sync.Mutex

	capMu    sync.Mutex
	capCache map[string]EngineCapabilities
}

// NewEngine creates a cover rendering engine using optional ffmpegPath.
func NewEngine(ffmpegPath string) *Engine {
	return &Engine{
		ffmpegPath: strings.TrimSpace(ffmpegPath),
		capCache:   make(map[string]EngineCapabilities),
	}
}

func (e *Engine) resolveFFmpeg(override string) string {
	for _, cand := range []string{
		strings.TrimSpace(override),
		e.ffmpegPath,
		strings.TrimSpace(os.Getenv("MP_PLUGIN_BIN_FFMPEG")),
	} {
		if cand == "" {
			continue
		}
		if p, err := exec.LookPath(cand); err == nil {
			return p
		}
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return ""
}

// Capabilities probes ffmpeg availability and supported animation encoders.
func (e *Engine) Capabilities(ctx context.Context) EngineCapabilities {
	return e.probeCapabilities(ctx, "")
}

func (e *Engine) probeCapabilities(ctx context.Context, override string) EngineCapabilities {
	path := e.resolveFFmpeg(override)
	if path == "" {
		return EngineCapabilities{}
	}

	e.capMu.Lock()
	if cached, ok := e.capCache[path]; ok {
		e.capMu.Unlock()
		return cached
	}
	e.capMu.Unlock()

	caps := EngineCapabilities{
		HasFFmpeg:  true,
		FFmpegPath: path,
	}
	cmd := exec.CommandContext(ctx, path, "-hide_banner", "-encoders")
	out, err := cmd.Output()
	if err == nil {
		txt := string(out)
		if strings.Contains(txt, " gif ") || strings.Contains(txt, " gif\n") {
			caps.SupportsGIF = true
		}
		if strings.Contains(txt, "libwebp_anim") {
			caps.SupportsWebP = true
		}
	}
	// If ffmpeg runs but output parsing missed gif, still mark GIF as supported when -version succeeds.
	if !caps.SupportsGIF && err == nil {
		caps.SupportsGIF = true
	}

	e.capMu.Lock()
	e.capCache[path] = caps
	e.capMu.Unlock()
	return caps
}

func parseResolution(res string, animated bool, livePreview bool) (int, int) {
	s := strings.ToLower(strings.TrimSpace(res))
	if animated {
		switch s {
		case "320x180":
			return 320, 180
		case "400x225", "":
			return 400, 225
		case "480x270":
			return 480, 270
		}
	} else {
		switch s {
		case "480p":
			return 854, 480
		case "720p":
			return 1280, 720
		case "1080p":
			return 1920, 1080
		case "":
			if livePreview {
				return 854, 480
			}
			return 1280, 720
		}
	}
	// Support explicit "WxH" format.
	if parts := strings.Split(s, "x"); len(parts) == 2 {
		w, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		h, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 == nil && err2 == nil && w >= 64 && h >= 36 && w <= 3840 && h <= 2160 {
			return w, h
		}
	}
	if animated {
		return 400, 225
	}
	if livePreview {
		return 854, 480
	}
	return 1280, 720
}

func (e *Engine) buildCover(req RenderRequest, w, h int, animated bool) (coverRenderer, styleInternal) {
	entry, ok := lookupInternal(req.StyleID)
	if !ok {
		entry = styleTable[0]
	}

	blur := float64(req.BlurSize)
	if req.BlurSize <= 0 {
		blur = 50
	} else if blur > 200 {
		blur = 200
	}
	ratio := req.ColorRatio
	if ratio <= 0 {
		ratio = 0.8
	} else if ratio > 1 {
		ratio = 1
	}

	pics := buildPictures(req.Images, req.AltImages, entry.spec.Slots, entry.spec.Aspect)
	var first image.Image
	if len(pics) > 0 {
		first = pics[0].main().img
	}
	accent, tint, customAccent := resolveAccentAndTint(first, entry, req)
	typo := applyTypeOverrides(entry.typo, req.Typography)
	fonts := resolveFontSet(req.Typography)

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = entry.spec.Name
	}

	base := coverBase{
		W:            w,
		H:            h,
		s:            float64(h) / 1080.0,
		pics:         pics,
		title:        title,
		subtitle:     strings.TrimSpace(req.Subtitle),
		fonts:        fonts,
		spec:         typo,
		accent:       accent,
		tint:         tint,
		customAccent: customAccent,
		blurSize:     blur,
		ratio:        ratio,
		animated:     animated,
	}
	return newCoverRenderer(entry.spec.Number, base), entry
}

// RenderLivePreview renders a fast static JPEG preview frame for WYSIWYG editing.
func (e *Engine) RenderLivePreview(ctx context.Context, req RenderRequest) (*RenderResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w, h := parseResolution(req.Resolution, false, true)
	cov, _ := e.buildCover(req, w, h, false)
	frame := cov.frame(0.0)
	data, err := encodeJPEG(frame, 86)
	if err != nil {
		return nil, err
	}
	return &RenderResult{
		Data:        data,
		ContentType: "image/jpeg",
		Extension:   ".jpg",
		Width:       w,
		Height:      h,
		Animated:    false,
	}, nil
}

// Render generates a static JPEG or animated GIF/WebP cover according to req.
func (e *Engine) Render(ctx context.Context, req RenderRequest) (*RenderResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if !req.Animated {
		w, h := parseResolution(req.Resolution, false, false)
		cov, _ := e.buildCover(req, w, h, false)
		frame := cov.frame(0.0)
		data, err := encodeJPEG(frame, 92)
		if err != nil {
			return nil, err
		}
		return &RenderResult{
			Data:        data,
			ContentType: "image/jpeg",
			Extension:   ".jpg",
			Width:       w,
			Height:      h,
			Animated:    false,
		}, nil
	}

	// Animated path.
	w, h := parseResolution(req.Motion.Resolution, true, false)
	fps := req.Motion.FPS
	if fps <= 0 {
		fps = 12
	} else if fps > 30 {
		fps = 30
	}
	dur := req.Motion.DurationSec
	if dur <= 0 {
		dur = 8.0
	} else if dur < 1.0 {
		dur = 1.0
	} else if dur > 60.0 {
		dur = 60.0
	}
	totalFrames := max(2, int(math.Round(float64(fps)*dur)))

	cov, _ := e.buildCover(req, w, h, true)
	caps := e.probeCapabilities(ctx, req.FFmpegPath)

	var warnings []string
	if !caps.HasFFmpeg {
		warnings = append(warnings, "ffmpeg unavailable; falling back to static JPEG")
		return e.fallbackStaticJPEG(req, warnings)
	}

	format := strings.ToLower(strings.TrimSpace(req.Motion.Format))
	if format == "" {
		format = "gif"
	}

	if format == "webp" {
		if caps.SupportsWebP {
			data, err := e.encodeWebP(ctx, caps.FFmpegPath, w, h, fps, totalFrames, cov.frame)
			if err == nil && len(data) > 0 {
				return &RenderResult{
					Data:        data,
					ContentType: "image/webp",
					Extension:   ".webp",
					Width:       w,
					Height:      h,
					Animated:    true,
					Warnings:    warnings,
				}, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			warnings = append(warnings, fmt.Sprintf("libwebp_anim encoding failed (%v); falling back to GIF", err))
		} else {
			warnings = append(warnings, "ffmpeg lacks libwebp_anim encoder; falling back to GIF")
		}
	}

	if caps.SupportsGIF {
		data, err := e.encodeGIF(ctx, caps.FFmpegPath, w, h, fps, totalFrames, req.Motion.ReduceColors, cov.frame)
		if err == nil && len(data) > 0 {
			return &RenderResult{
				Data:        data,
				ContentType: "image/gif",
				Extension:   ".gif",
				Width:       w,
				Height:      h,
				Animated:    true,
				Warnings:    warnings,
			}, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		warnings = append(warnings, fmt.Sprintf("gif encoding failed (%v); falling back to static JPEG", err))
	} else {
		warnings = append(warnings, "ffmpeg lacks gif encoder; falling back to static JPEG")
	}

	return e.fallbackStaticJPEG(req, warnings)
}

func (e *Engine) fallbackStaticJPEG(req RenderRequest, warnings []string) (*RenderResult, error) {
	w, h := parseResolution(req.Resolution, false, false)
	cov, _ := e.buildCover(req, w, h, false)
	data, err := encodeJPEG(cov.frame(0.0), 92)
	if err != nil {
		return nil, err
	}
	return &RenderResult{
		Data:        data,
		ContentType: "image/jpeg",
		Extension:   ".jpg",
		Width:       w,
		Height:      h,
		Animated:    false,
		Warnings:    warnings,
	}, nil
}

func encodeJPEG(img *image.NRGBA, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func maxColorsForReduce(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "off":
		return 256
	case "strong":
		return 128
	default:
		return 192
	}
}

func (e *Engine) encodeGIF(
	ctx context.Context,
	ffmpegPath string,
	w, h, fps, totalFrames int,
	reduceColors string,
	renderFrame func(phase float64) *image.NRGBA,
) ([]byte, error) {
	colors := maxColorsForReduce(reduceColors)
	filter := fmt.Sprintf(
		"split[s0][s1];[s0]palettegen=max_colors=%d:stats_mode=diff[p];[s1][p]paletteuse=dither=bayer:bayer_scale=3",
		colors,
	)
	args := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "rawvideo",
		"-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", w, h),
		"-r", strconv.Itoa(fps),
		"-i", "pipe:0",
		"-threads", "2",
		"-lavfi", filter,
		"-loop", "0",
		"-f", "gif",
	}
	return e.streamRawToFFmpeg(ctx, ffmpegPath, args, ".gif", w, h, totalFrames, renderFrame)
}

func (e *Engine) encodeWebP(
	ctx context.Context,
	ffmpegPath string,
	w, h, fps, totalFrames int,
	renderFrame func(phase float64) *image.NRGBA,
) ([]byte, error) {
	args := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "rawvideo",
		"-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", w, h),
		"-r", strconv.Itoa(fps),
		"-i", "pipe:0",
		"-threads", "2",
		"-c:v", "libwebp_anim",
		"-lossless", "0",
		"-quality", "78",
		"-compression_level", "4",
		"-loop", "0",
		"-f", "webp",
	}
	return e.streamRawToFFmpeg(ctx, ffmpegPath, args, ".webp", w, h, totalFrames, renderFrame)
}

func (e *Engine) streamRawToFFmpeg(
	ctx context.Context,
	ffmpegPath string,
	baseArgs []string,
	ext string,
	w, h, totalFrames int,
	renderFrame func(phase float64) *image.NRGBA,
) ([]byte, error) {
	e.ffmpegMu.Lock()
	defer e.ffmpegMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	tmpFile, err := os.CreateTemp("", "mcg-render-*"+ext)
	if err != nil {
		return nil, err
	}
	outPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(outPath)

	args := append(append([]string{}, baseArgs...), outPath)
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	var stderr limitedBuffer
	stderr.limit = 4096
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	// Stream one frame at a time into stdin (zero full-sequence frame buffering in RAM).
	rowBytes := w * 4
	var writeErr error
	for i := 0; i < totalFrames; i++ {
		if err := ctx.Err(); err != nil {
			writeErr = err
			break
		}
		frame := renderFrame(float64(i) / float64(totalFrames))
		if frame.Bounds().Dx() != w || frame.Bounds().Dy() != h {
			frame = scaleNRGBA(frame, w, h, false)
		}
		if frame.Stride == rowBytes {
			if _, err := stdin.Write(frame.Pix[:rowBytes*h]); err != nil {
				writeErr = err
				break
			}
		} else {
			for y := 0; y < h; y++ {
				if _, err := stdin.Write(frame.Pix[y*frame.Stride : y*frame.Stride+rowBytes]); err != nil {
					writeErr = err
					break
				}
			}
			if writeErr != nil {
				break
			}
		}
	}
	_ = stdin.Close()

	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if waitErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" && writeErr != nil {
			msg = writeErr.Error()
		}
		return nil, fmt.Errorf("ffmpeg failed: %w (%s)", waitErr, msg)
	}
	if writeErr != nil && !errors.Is(writeErr, io.ErrClosedPipe) {
		return nil, writeErr
	}

	data, err := os.ReadFile(outPath)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("ffmpeg produced empty output")
	}
	return data, nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.buf.Len() < b.limit {
		rem := b.limit - b.buf.Len()
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = b.buf.Write(p)
	}
	return n, nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}
