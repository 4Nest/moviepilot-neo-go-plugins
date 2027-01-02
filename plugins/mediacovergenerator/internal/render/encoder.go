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
	"time"
)

const (
	maxAnimationFrames     = 180
	maxEncodedOutputBytes  = 19 * 1024 * 1024 // 19 MiB, safely under SDK 20 MiB upload cap
	ffmpegProbeTimeout     = 10 * time.Second
	defaultEncodeTimeout   = 120 * time.Second
	defaultProbeFailTTL    = 30 * time.Second
	defaultProbeSuccessTTL = 5 * time.Minute
)

var (
	ffmpegEncodeTimeout      = defaultEncodeTimeout
	ffmpegProbeFailTTL       = defaultProbeFailTTL
	ffmpegProbeSuccessTTL    = defaultProbeSuccessTTL
	errEncodedOutputTooLarge = errors.New("encoded animation exceeds 19 MiB safety limit")
)

type capCacheEntry struct {
	caps     EngineCapabilities
	failed   bool
	cachedAt time.Time
}

// Engine renders static and animated media library covers.
type Engine struct {
	ffmpegPath string

	tempDirMu sync.RWMutex
	tempDir   string

	// ffmpegMu serializes ffmpeg subprocesses so PGID RSS stays well under watchdog limits.
	ffmpegMu sync.Mutex

	capMu    sync.Mutex
	capCache map[string]capCacheEntry
}

// NewEngine creates a cover rendering engine using optional ffmpegPath.
func NewEngine(ffmpegPath string) *Engine {
	return &Engine{
		ffmpegPath: strings.TrimSpace(ffmpegPath),
		capCache:   make(map[string]capCacheEntry),
	}
}

// SetTempDir updates the temporary directory used for FFmpeg intermediate files and TMPDIR.
func (e *Engine) SetTempDir(dir string) {
	if e == nil {
		return
	}
	e.tempDirMu.Lock()
	e.tempDir = strings.TrimSpace(dir)
	e.tempDirMu.Unlock()
}

// TempDir returns the configured temporary directory for FFmpeg intermediate files.
func (e *Engine) TempDir() string {
	if e == nil {
		return ""
	}
	e.tempDirMu.RLock()
	defer e.tempDirMu.RUnlock()
	return e.tempDir
}

// cleanFFmpegEnv returns a minimal environment for FFmpeg subprocesses so host bridge
// credentials (MP_HOST_TOKEN, MP_HOST_SOCKET, etc.) are never inherited.
func cleanFFmpegEnv(tempDir string) []string {
	td := strings.TrimSpace(tempDir)
	allowed := []string{"PATH", "HOME", "TMPDIR", "TZ"}
	env := make([]string, 0, len(allowed))
	for _, key := range allowed {
		if key == "TMPDIR" && td != "" {
			env = append(env, "TMPDIR="+td)
			continue
		}
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	return env
}

func (e *Engine) invalidateCapCache(path string) {
	if path == "" {
		return
	}
	e.capMu.Lock()
	delete(e.capCache, path)
	e.capMu.Unlock()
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

func parseFFmpegEncoders(out string) (supportsGIF, supportsWebP bool) {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		// Encoder listing lines have a 6-char capability flag prefix like "V.....".
		if len(fields[0]) == 6 && fields[0][0] == 'V' {
			switch fields[1] {
			case "gif":
				supportsGIF = true
			case "libwebp_anim":
				supportsWebP = true
			}
		}
	}
	return supportsGIF, supportsWebP
}

func (e *Engine) probeCapabilities(ctx context.Context, override string) EngineCapabilities {
	path := e.resolveFFmpeg(override)
	if path == "" {
		return EngineCapabilities{}
	}

	e.capMu.Lock()
	if cached, ok := e.capCache[path]; ok {
		ttl := ffmpegProbeSuccessTTL
		if cached.failed {
			ttl = ffmpegProbeFailTTL
		}
		if time.Since(cached.cachedAt) < ttl {
			e.capMu.Unlock()
			return cached.caps
		}
	}
	e.capMu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, ffmpegProbeTimeout)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, path, "-hide_banner", "-encoders")
	cmd.Env = cleanFFmpegEnv(e.TempDir())
	out, err := cmd.Output()
	if err != nil {
		// Never cache a caller-canceled probe permanently.
		if ctx.Err() != nil {
			return EngineCapabilities{}
		}
		failedCaps := EngineCapabilities{
			HasFFmpeg:  false,
			FFmpegPath: path,
		}
		e.capMu.Lock()
		e.capCache[path] = capCacheEntry{
			caps:     failedCaps,
			failed:   true,
			cachedAt: time.Now(),
		}
		e.capMu.Unlock()
		return failedCaps
	}

	supportsGIF, supportsWebP := parseFFmpegEncoders(string(out))
	caps := EngineCapabilities{
		HasFFmpeg:    true,
		SupportsGIF:  supportsGIF,
		SupportsWebP: supportsWebP,
		FFmpegPath:   path,
	}

	e.capMu.Lock()
	e.capCache[path] = capCacheEntry{
		caps:     caps,
		failed:   false,
		cachedAt: time.Now(),
	}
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

func resolveBlurAndRatio(req RenderRequest) (blur float64, ratio float64) {
	if req.BlurSizeSet {
		blur = clampF(float64(req.BlurSize), 0, 200)
	} else if req.BlurSize <= 0 {
		blur = 50
	} else {
		blur = clampF(float64(req.BlurSize), 0, 200)
	}

	if req.ColorRatioSet {
		ratio = clampF(req.ColorRatio, 0, 1)
	} else if req.ColorRatio <= 0 {
		ratio = 0.8
	} else {
		ratio = clampF(req.ColorRatio, 0, 1)
	}
	return blur, ratio
}

func (e *Engine) buildCover(req RenderRequest, w, h int, animated bool) (coverRenderer, styleInternal, error) {
	entry, ok := lookupInternal(req.StyleID)
	if !ok {
		entry = styleTable[0]
	}

	blur, ratio := resolveBlurAndRatio(req)

	pics, err := buildPictures(req.Images, req.AltImages, entry.spec.Slots, entry.spec.Aspect, req.AllowSyntheticPlaceholder)
	if err != nil {
		return nil, styleInternal{}, err
	}
	var first image.Image
	if len(pics) > 0 {
		first = pics[0].main().img
	}
	accent, tint, customAccent := resolveAccentAndTint(first, entry, req)
	typo := applyTypeOverrides(entry.typo, req.Typography)
	fonts := resolveFontSet(req.Typography)

	title := truncateRunes(req.Title, maxTitleRunes)
	if title == "" {
		title = entry.spec.Name
	}
	subtitle := truncateRunes(req.Subtitle, maxTitleRunes)

	base := coverBase{
		W:            w,
		H:            h,
		s:            float64(h) / 1080.0,
		pics:         pics,
		title:        title,
		subtitle:     subtitle,
		fonts:        fonts,
		spec:         typo,
		accent:       accent,
		tint:         tint,
		customAccent: customAccent,
		blurSize:     blur,
		ratio:        ratio,
		animated:     animated,
	}
	return newCoverRenderer(entry.spec.Number, base), entry, nil
}

// RenderLivePreview renders a fast static JPEG preview frame for WYSIWYG editing.
func (e *Engine) RenderLivePreview(ctx context.Context, req RenderRequest) (*RenderResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	req.AllowSyntheticPlaceholder = true
	w, h := parseResolution(req.Resolution, false, true)
	cov, _, err := e.buildCover(req, w, h, false)
	if err != nil {
		return nil, err
	}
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
		cov, _, err := e.buildCover(req, w, h, false)
		if err != nil {
			return nil, err
		}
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

	var warnings []string
	totalFrames := max(2, int(math.Round(float64(fps)*dur)))
	if totalFrames > maxAnimationFrames {
		origFrames := totalFrames
		totalFrames = maxAnimationFrames
		fps = max(1, int(math.Round(float64(totalFrames)/dur)))
		warnings = append(warnings, fmt.Sprintf("animation frames clamped from %d to %d (fps=%d) to stay within memory budget", origFrames, totalFrames, fps))
	}

	cov, _, err := e.buildCover(req, w, h, true)
	if err != nil {
		return nil, err
	}
	caps := e.probeCapabilities(ctx, req.FFmpegPath)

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
			data, err := e.encodeWebP(ctx, caps.FFmpegPath, w, h, fps, totalFrames, 78, cov.frame)
			if errors.Is(err, errEncodedOutputTooLarge) {
				rw, rh := min(w, 320), min(h, 180)
				rFrames := max(2, min(totalFrames, 90))
				rFPS := max(1, int(math.Round(float64(rFrames)/dur)))
				warnings = append(warnings, "animated WebP exceeded 19 MiB limit; retrying at reduced resolution/quality")
				rCov := cov
				if rw != w || rh != h {
					if built, _, bErr := e.buildCover(req, rw, rh, true); bErr == nil {
						rCov = built
					}
				}
				data, err = e.encodeWebP(ctx, caps.FFmpegPath, rw, rh, rFPS, rFrames, 60, rCov.frame)
				if err == nil && len(data) > 0 {
					w, h = rw, rh
				}
			}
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
		colors := maxColorsForReduce(req.Motion.ReduceColors)
		data, err := e.encodeGIFWithColors(ctx, caps.FFmpegPath, w, h, fps, totalFrames, colors, cov.frame)
		if errors.Is(err, errEncodedOutputTooLarge) {
			rw, rh := min(w, 320), min(h, 180)
			rFrames := max(2, min(totalFrames, 90))
			rFPS := max(1, int(math.Round(float64(rFrames)/dur)))
			rColors := min(colors, 96)
			warnings = append(warnings, "animated GIF exceeded 19 MiB limit; retrying at 320x180 and reduced palette")
			rCov := cov
			if rw != w || rh != h {
				if built, _, bErr := e.buildCover(req, rw, rh, true); bErr == nil {
					rCov = built
				}
			}
			data, err = e.encodeGIFWithColors(ctx, caps.FFmpegPath, rw, rh, rFPS, rFrames, rColors, rCov.frame)
			if err == nil && len(data) > 0 {
				w, h = rw, rh
			} else if errors.Is(err, errEncodedOutputTooLarge) {
				return nil, fmt.Errorf("动图体积超过 19 MiB 上传上限，请缩短时长或降低分辨率/帧率: %w", err)
			}
		}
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
	cov, _, err := e.buildCover(req, w, h, false)
	if err != nil {
		return nil, err
	}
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

func (e *Engine) encodeGIFWithColors(
	ctx context.Context,
	ffmpegPath string,
	w, h, fps, totalFrames, colors int,
	renderFrame func(phase float64) *image.NRGBA,
) ([]byte, error) {
	if colors < 16 {
		colors = 16
	} else if colors > 256 {
		colors = 256
	}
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
	w, h, fps, totalFrames, quality int,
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
		"-quality", strconv.Itoa(quality),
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

	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	runCtx, cancel := context.WithTimeout(ctx, ffmpegEncodeTimeout)
	defer cancel()

	tempDir := e.TempDir()
	if tempDir != "" {
		_ = os.MkdirAll(tempDir, 0o755)
	}
	tmpFile, err := os.CreateTemp(tempDir, "mcg-render-*"+ext)
	if err != nil {
		return nil, err
	}
	outPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(outPath)

	args := append(append([]string{}, baseArgs...), outPath)
	cmd := exec.CommandContext(runCtx, ffmpegPath, args...)
	cmd.Env = cleanFFmpegEnv(tempDir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	var stderr limitedBuffer
	stderr.limit = 4096
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
			e.invalidateCapCache(ffmpegPath)
		}
		return nil, err
	}

	// Stream one frame at a time into stdin (zero full-sequence frame buffering in Go RAM).
	rowBytes := w * 4
	var writeErr error
	for i := 0; i < totalFrames; i++ {
		if err := runCtx.Err(); err != nil {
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
	if runCtx.Err() != nil {
		return nil, fmt.Errorf("ffmpeg timed out after %s: %w", ffmpegEncodeTimeout, runCtx.Err())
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

	info, err := os.Stat(outPath)
	if err != nil {
		return nil, err
	}
	if info.Size() <= 0 {
		return nil, errors.New("ffmpeg produced empty output")
	}
	if info.Size() > maxEncodedOutputBytes {
		return nil, fmt.Errorf("%w (%d bytes > %d bytes)", errEncodedOutputTooLarge, info.Size(), maxEncodedOutputBytes)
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
