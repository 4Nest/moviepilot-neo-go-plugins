package media

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
)

const (
	MaxMaterialFileBytes = 16 << 20 // 16 MiB
	RecentRunsToKeep     = 3
)

// HistoryEntry records one generated cover saved under dataDir/output/.
type HistoryEntry struct {
	File        string `json:"file"`
	LibraryKey  string `json:"library_key"`
	LibraryName string `json:"library_name"`
	ServerID    string `json:"server_id"`
	LibraryID   string `json:"library_id"`
	StyleID     string `json:"style_id"`
	Animated    bool   `json:"animated"`
	Format      string `json:"format"`
	ContentType string `json:"content_type"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	SizeBytes   int64  `json:"size_bytes"`
	CreatedAt   string `json:"created_at"`
}

// CacheStats summarizes disk usage under MP_PLUGIN_DATA_DIR.
type CacheStats struct {
	TotalBytes    int64   `json:"total_bytes"`
	CacheBytes    int64   `json:"cache_bytes"`
	TotalMB       float64 `json:"total_mb"`
	MaxCacheMB    int     `json:"max_cache_mb"`
	CoverCount    int     `json:"cover_count"`
	MaterialCount int     `json:"material_count"`
	FontCount     int     `json:"font_count"`
}

// Storage manages cover history, LRU quota cleanup, uploaded materials, and recent pick memory.
type Storage struct {
	mu           sync.Mutex
	dataDir      string
	outputDir    string
	materialsDir string
	fontsDir     string
	historyPath  string
	recentPath   string
	maxCacheMB   int
	history      []HistoryEntry
	recent       map[string][][]string
}

// NewStorage initializes persistent directories under dataDir.
func NewStorage(dataDir string) *Storage {
	s := &Storage{
		dataDir:      dataDir,
		outputDir:    filepath.Join(dataDir, "output"),
		materialsDir: filepath.Join(dataDir, "materials"),
		fontsDir:     filepath.Join(dataDir, "fonts"),
		historyPath:  filepath.Join(dataDir, "output", "history.json"),
		recentPath:   filepath.Join(dataDir, "recent_picks.json"),
		maxCacheMB:   config.DefaultMaxCacheMB,
		history:      []HistoryEntry{},
		recent:       map[string][][]string{},
	}
	_ = os.MkdirAll(s.outputDir, 0o755)
	_ = os.MkdirAll(s.materialsDir, 0o755)
	s.loadHistoryLocked()
	s.loadRecentLocked()
	return s
}

// SetMaxCacheMB updates the aggregate storage quota (in MiB) applied to history, materials, and fonts.
func (s *Storage) SetMaxCacheMB(maxCacheMB int) {
	if maxCacheMB <= 0 {
		return
	}
	s.mu.Lock()
	s.maxCacheMB = maxCacheMB
	s.mu.Unlock()
}

func (s *Storage) effectiveMaxCacheMBLocked(override int) int {
	if override > 0 {
		return override
	}
	if s.maxCacheMB > 0 {
		return s.maxCacheMB
	}
	return config.DefaultMaxCacheMB
}

// SaveCover writes a generated cover image to output/, updates history.json, and enforces limits.
func (s *Storage) SaveCover(entry HistoryEntry, data []byte, perLibLimit, maxCacheMB int) (HistoryEntry, error) {
	if len(data) == 0 {
		return HistoryEntry{}, errors.New("封面数据为空")
	}
	ext := extensionForContentType(entry.ContentType)
	if ext == "" {
		ext = ".jpg"
	}
	if entry.File == "" {
		safeLib := config.SafeFileKey(entry.LibraryKey)
		ts := time.Now().UTC().Format("20060102_150405.000")
		ts = strings.ReplaceAll(ts, ".", "_")
		entry.File = fmt.Sprintf("%s_%s_%s%s", safeLib, config.SafeFileKey(entry.StyleID), ts, ext)
	}
	entry.File = sanitizeFilename(entry.File)
	if entry.File == "" || !isAllowedImageExt(entry.File) {
		return HistoryEntry{}, errors.New("非法封面文件名")
	}
	entry.SizeBytes = int64(len(data))
	if entry.CreatedAt == "" {
		entry.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if entry.Format == "" {
		entry.Format = strings.TrimPrefix(ext, ".")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(s.outputDir, 0o755); err != nil {
		return HistoryEntry{}, err
	}
	if maxCacheMB > 0 {
		s.maxCacheMB = maxCacheMB
	}
	effectiveMB := s.effectiveMaxCacheMBLocked(maxCacheMB)
	maxBytes := int64(effectiveMB) << 20
	nonHistory := s.nonHistoryBytesLocked()
	if maxBytes > 0 && nonHistory+entry.SizeBytes > maxBytes {
		// Evict all older history entries to reclaim space, but refuse to exceed aggregate quota.
		s.evictHistoryUntilLocked(0)
		s.saveHistoryLocked()
		return HistoryEntry{}, fmt.Errorf("缓存配额已满（上限 %d MiB），当前用户素材与字体已占用 %.2f MiB", effectiveMB, float64(nonHistory)/(1024*1024))
	}

	fullPath := filepath.Join(s.outputDir, entry.File)
	if err := writeFileAtomic(s.outputDir, ".cover-*.tmp", fullPath, data); err != nil {
		return HistoryEntry{}, err
	}

	// Prepend newest entry.
	next := make([]HistoryEntry, 0, len(s.history)+1)
	next = append(next, entry)
	for _, old := range s.history {
		if old.File != entry.File {
			next = append(next, old)
		}
	}
	s.history = next

	s.enforcePerLibraryLimitLocked(entry.LibraryKey, perLibLimit)
	s.enforceMaxCacheMBLocked(effectiveMB)
	s.saveHistoryLocked()
	return entry, nil
}

// ListHistory returns saved covers newest-first, optionally filtered by libraryKey.
func (s *Storage) ListHistory(libraryKey string, limit int) []HistoryEntry {
	s.mu.Lock()
	defer s.mu.Unlock()

	filter := strings.TrimSpace(libraryKey)
	out := make([]HistoryEntry, 0, len(s.history))
	for _, item := range s.history {
		if filter != "" && item.LibraryKey != filter && item.LibraryName != filter {
			continue
		}
		if !isRegularFileWithin(s.outputDir, filepath.Join(s.outputDir, item.File)) {
			continue
		}
		out = append(out, item)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// LatestCoverForLibrary returns the most recent saved cover filename for a library key.
func (s *Storage) LatestCoverForLibrary(libraryKey string) (HistoryEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.history {
		if item.LibraryKey == libraryKey && isRegularFileWithin(s.outputDir, filepath.Join(s.outputDir, item.File)) {
			return item, true
		}
	}
	return HistoryEntry{}, false
}

// FindHistoryEntry looks up metadata for a saved cover file.
func (s *Storage) FindHistoryEntry(filename string) (HistoryEntry, bool) {
	base := sanitizeFilename(filename)
	if base == "" {
		return HistoryEntry{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.history {
		if item.File == base {
			return item, true
		}
	}
	return HistoryEntry{}, false
}

// ReadSavedCover reads raw image bytes and verified MIME type for a saved cover file.
func (s *Storage) ReadSavedCover(filename string) ([]byte, string, error) {
	base := sanitizeFilename(filename)
	if base == "" || !isAllowedImageExt(base) {
		return nil, "", errors.New("非法文件名")
	}
	full := filepath.Join(s.outputDir, base)
	if _, err := lstatRegularFile(s.outputDir, full); err != nil {
		return nil, "", err
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return nil, "", err
	}
	ct := DetectRasterMIME(raw)
	if ct == "" {
		ct = contentTypeForExt(filepath.Ext(base))
	}
	return raw, ct, nil
}

// DeleteSavedCover deletes one saved cover file and updates history.json.
func (s *Storage) DeleteSavedCover(filename string) error {
	base := sanitizeFilename(filename)
	if base == "" || !isAllowedImageExt(base) {
		return errors.New("非法文件名")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	full := filepath.Join(s.outputDir, base)
	if err := safeRemoveRegularFile(s.outputDir, full); err != nil && !os.IsNotExist(err) {
		return err
	}
	kept := make([]HistoryEntry, 0, len(s.history))
	for _, item := range s.history {
		if item.File != base {
			kept = append(kept, item)
		}
	}
	s.history = kept
	s.saveHistoryLocked()
	return nil
}

// SaveMaterial validates and saves a custom uploaded material image for a library,
// enforcing image-bomb bounds and aggregate storage quota.
func (s *Storage) SaveMaterial(libraryKey, filename string, data []byte) (string, int, error) {
	return s.SaveMaterialWithLimit(libraryKey, filename, data, 0)
}

// SaveMaterialWithLimit validates and saves a custom uploaded material image while enforcing
// an explicit aggregate quota (in MiB) across history, materials, and uploaded fonts.
func (s *Storage) SaveMaterialWithLimit(libraryKey, filename string, data []byte, maxCacheMB int) (string, int, error) {
	if strings.TrimSpace(libraryKey) == "" {
		return "", 0, errors.New("library_key 不能为空")
	}
	if len(data) == 0 {
		return "", 0, errors.New("素材文件为空")
	}
	if len(data) > MaxMaterialFileBytes {
		return "", 0, fmt.Errorf("素材文件超过上限 (%d MiB)", MaxMaterialFileBytes>>20)
	}
	ct := DetectRasterMIME(data)
	if ct == "" {
		return "", 0, errors.New("仅支持 JPEG / PNG / WebP / GIF 图片")
	}
	if _, err := DecodeImage(data); err != nil {
		return "", 0, fmt.Errorf("图片解码失败: %w", err)
	}

	base := sanitizeFilename(filename)
	ext := extensionForContentType(ct)
	if base == "" {
		base = fmt.Sprintf("material_%d%s", time.Now().UnixNano(), ext)
	} else if !isAllowedImageExt(base) {
		base = strings.TrimSuffix(base, filepath.Ext(base)) + ext
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Join(s.materialsDir, config.SafeFileKey(libraryKey))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, err
	}
	dst := filepath.Join(dir, base)

	effectiveMB := s.effectiveMaxCacheMBLocked(maxCacheMB)
	maxBytes := int64(effectiveMB) << 20
	if maxBytes > 0 {
		var existingDstBytes int64
		if info, err := os.Stat(dst); err == nil && !info.IsDir() {
			existingDstBytes = info.Size()
		}
		projectedUserAssets := s.nonHistoryBytesLocked() - existingDstBytes + int64(len(data))
		if projectedUserAssets > maxBytes {
			return "", 0, fmt.Errorf("超出缓存配额上限 (%d MiB)：上传该素材后素材与字体总计 %.2f MiB", effectiveMB, float64(projectedUserAssets)/(1024*1024))
		}
		allowedHistory := maxBytes - projectedUserAssets
		if s.historyBytesLocked() > allowedHistory {
			s.evictHistoryUntilLocked(allowedHistory)
			s.saveHistoryLocked()
		}
	}

	if err := writeFileAtomic(dir, ".mat-*.tmp", dst, data); err != nil {
		return "", 0, err
	}
	count := s.countDirImagesLocked(dir)
	return base, count, nil
}

// ListMaterialPaths returns absolute file paths of uploaded custom materials for a library.
func (s *Storage) ListMaterialPaths(libraryKey string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Join(s.materialsDir, config.SafeFileKey(libraryKey))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 || !isAllowedImageExt(e.Name()) {
			continue
		}
		full := filepath.Join(dir, e.Name())
		if _, err := lstatRegularFile(s.materialsDir, full); err != nil {
			continue
		}
		out = append(out, full)
	}
	sort.Strings(out)
	return out
}

// MaterialCount returns the count of uploaded materials for one library.
func (s *Storage) MaterialCount(libraryKey string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Join(s.materialsDir, config.SafeFileKey(libraryKey))
	return s.countDirImagesLocked(dir)
}

// CleanCache removes saved covers, selection memory, or uploaded materials according to scope:
//   - "history": removes generated cover history (all or matching libraryKey)
//   - "all": removes generated cover history AND selection memory ONLY (preserves uploaded original materials)
//   - "materials": explicitly removes uploaded original materials (all or matching libraryKey)
func (s *Storage) CleanCache(scope, libraryKey string) (int, error) {
	sc := strings.ToLower(strings.TrimSpace(scope))
	if sc == "" {
		sc = "history"
	}
	switch sc {
	case "history", "all", "materials":
	default:
		return 0, fmt.Errorf("不支持的清理范围: %q", scope)
	}
	libFilter := strings.TrimSpace(libraryKey)
	removed := 0

	s.mu.Lock()
	defer s.mu.Unlock()

	if sc == "history" || sc == "all" {
		if libFilter == "" {
			entries, _ := os.ReadDir(s.outputDir)
			for _, e := range entries {
				if e.IsDir() || e.Name() == "history.json" {
					continue
				}
				if safeRemoveRegularFile(s.outputDir, filepath.Join(s.outputDir, e.Name())) == nil {
					removed++
				}
			}
			s.history = []HistoryEntry{}
		} else {
			kept := make([]HistoryEntry, 0, len(s.history))
			for _, item := range s.history {
				if item.LibraryKey == libFilter || item.LibraryName == libFilter {
					base := sanitizeFilename(item.File)
					if base != "" && base == item.File && isAllowedImageExt(base) {
						if safeRemoveRegularFile(s.outputDir, filepath.Join(s.outputDir, base)) == nil {
							removed++
						}
					}
				} else {
					kept = append(kept, item)
				}
			}
			s.history = kept
		}
		s.saveHistoryLocked()
	}

	if sc == "materials" {
		if libFilter == "" {
			entries, _ := os.ReadDir(s.materialsDir)
			for _, e := range entries {
				full := filepath.Join(s.materialsDir, e.Name())
				info, err := os.Lstat(full)
				if err != nil || info.Mode()&os.ModeSymlink != 0 || !isPathWithinRoot(s.materialsDir, full) {
					continue
				}
				if info.IsDir() {
					removed += s.countDirImagesLocked(full)
					_ = os.RemoveAll(full)
				} else if os.Remove(full) == nil {
					removed++
				}
			}
		} else {
			safeKey := config.SafeFileKey(libFilter)
			if safeKey == "default" && !strings.EqualFold(libFilter, "default") {
				return 0, fmt.Errorf("无效的媒体库标识: %q", libFilter)
			}
			dir := filepath.Join(s.materialsDir, safeKey)
			if !isPathWithinRoot(s.materialsDir, dir) {
				return 0, errors.New("素材清理路径越界")
			}
			info, err := os.Lstat(dir)
			if err != nil {
				if !os.IsNotExist(err) {
					return 0, err
				}
			} else {
				if info.Mode()&os.ModeSymlink != 0 {
					return 0, errors.New("拒绝删除符号链接目录")
				}
				if info.IsDir() {
					removed += s.countDirImagesLocked(dir)
					if rmErr := os.RemoveAll(dir); rmErr != nil {
						return removed, rmErr
					}
				}
			}
		}
	}

	if sc == "all" {
		if libFilter == "" {
			s.recent = map[string][][]string{}
		} else {
			delete(s.recent, libFilter)
		}
		s.saveRecentLocked()
	}

	return removed, nil
}

// Stats returns cache usage statistics.
func (s *Storage) Stats(maxCacheMB int, fm *FontManager) CacheStats {
	s.mu.Lock()

	var totalBytes int64
	coverCount := 0
	if entries, err := os.ReadDir(s.outputDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 || !isAllowedImageExt(e.Name()) {
				continue
			}
			if info, err := e.Info(); err == nil {
				totalBytes += info.Size()
				coverCount++
			}
		}
	}

	materialCount := 0
	_ = filepath.WalkDir(s.materialsDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 || !isAllowedImageExt(d.Name()) {
			return nil
		}
		if info, infoErr := d.Info(); infoErr == nil {
			totalBytes += info.Size()
			materialCount++
		}
		return nil
	})
	s.mu.Unlock()

	fontCount := 0
	if fm != nil {
		fontCount = fm.UploadedCount()
		totalBytes += fm.UploadedBytes()
	}

	return CacheStats{
		TotalBytes:    totalBytes,
		CacheBytes:    totalBytes,
		TotalMB:       float64(totalBytes) / (1024.0 * 1024.0),
		MaxCacheMB:    maxCacheMB,
		CoverCount:    coverCount,
		MaterialCount: materialCount,
		FontCount:     fontCount,
	}
}

// RecentPenalties returns a map of itemID -> anti-repetition penalty (0..0.40) from the last 3 runs.
func (s *Storage) RecentPenalties(libraryKey string) map[string]float64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	runs := s.recent[libraryKey]
	if len(runs) == 0 {
		return nil
	}
	weights := []float64{0.35, 0.22, 0.12}
	penalties := make(map[string]float64)
	for idx, run := range runs {
		if idx >= len(weights) {
			break
		}
		w := weights[idx]
		for _, id := range run {
			if penalties[id] < w {
				penalties[id] = w
			}
		}
	}
	return penalties
}

// RecordPicks records the selected item IDs for a library, keeping up to RecentRunsToKeep runs.
func (s *Storage) RecordPicks(libraryKey string, itemIDs []string) {
	if strings.TrimSpace(libraryKey) == "" || len(itemIDs) == 0 {
		return
	}
	cleaned := make([]string, 0, len(itemIDs))
	seen := make(map[string]struct{}, len(itemIDs))
	for _, id := range itemIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		cleaned = append(cleaned, id)
	}
	if len(cleaned) == 0 {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prev := s.recent[libraryKey]
	next := make([][]string, 0, RecentRunsToKeep)
	next = append(next, cleaned)
	for i := 0; i < len(prev) && len(next) < RecentRunsToKeep; i++ {
		next = append(next, prev[i])
	}
	s.recent[libraryKey] = next
	s.saveRecentLocked()
}

func (s *Storage) enforcePerLibraryLimitLocked(libraryKey string, limit int) {
	if limit <= 0 {
		return
	}
	count := 0
	kept := make([]HistoryEntry, 0, len(s.history))
	for _, item := range s.history {
		if item.LibraryKey == libraryKey {
			count++
			if count > limit {
				base := sanitizeFilename(item.File)
				if base != "" && base == item.File && isAllowedImageExt(base) {
					_ = safeRemoveRegularFile(s.outputDir, filepath.Join(s.outputDir, base))
				}
				continue
			}
		}
		kept = append(kept, item)
	}
	s.history = kept
}

func (s *Storage) enforceMaxCacheMBLocked(maxCacheMB int) {
	if maxCacheMB <= 0 {
		return
	}
	maxBytes := int64(maxCacheMB) << 20
	allowedHistory := maxBytes - s.nonHistoryBytesLocked()
	if allowedHistory < 0 {
		allowedHistory = 0
	}
	s.evictHistoryUntilLocked(allowedHistory)
}

func (s *Storage) evictHistoryUntilLocked(maxHistoryBytes int64) {
	if maxHistoryBytes < 0 {
		maxHistoryBytes = 0
	}
	total := s.historyBytesLocked()
	for total > maxHistoryBytes && len(s.history) > 0 {
		last := s.history[len(s.history)-1]
		s.history = s.history[:len(s.history)-1]
		base := sanitizeFilename(last.File)
		if base != "" && base == last.File && isAllowedImageExt(base) {
			_ = safeRemoveRegularFile(s.outputDir, filepath.Join(s.outputDir, base))
		}
		total -= last.SizeBytes
	}
}

func (s *Storage) historyBytesLocked() int64 {
	var total int64
	for _, item := range s.history {
		total += item.SizeBytes
	}
	return total
}

func (s *Storage) nonHistoryBytesLocked() int64 {
	return dirImageBytes(s.materialsDir) + dirFontBytes(s.fontsDir)
}

// evictHistoryForExternalQuota shrinks cover history so aggregate usage (history + projectedNonHistory)
// fits within maxCacheMB. Returns true if projectedNonHistory itself fits within maxCacheMB.
func (s *Storage) evictHistoryForExternalQuota(projectedNonHistory int64, maxCacheMB int) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	effectiveMB := s.effectiveMaxCacheMBLocked(maxCacheMB)
	maxBytes := int64(effectiveMB) << 20
	if maxBytes <= 0 {
		return effectiveMB, true
	}
	if projectedNonHistory > maxBytes {
		return effectiveMB, false
	}
	allowedHistory := maxBytes - projectedNonHistory
	if s.historyBytesLocked() > allowedHistory {
		s.evictHistoryUntilLocked(allowedHistory)
		s.saveHistoryLocked()
	}
	return effectiveMB, true
}

func dirImageBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !isAllowedImageExt(d.Name()) {
			return nil
		}
		if info, infoErr := d.Info(); infoErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

func dirFontBytes(root string) int64 {
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if e.IsDir() || !isAllowedFontExt(e.Name()) {
			continue
		}
		if info, infoErr := e.Info(); infoErr == nil {
			total += info.Size()
		}
	}
	return total
}

func writeFileAtomic(dir, pattern, dst string, data []byte) error {
	tmpFile, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o644)
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (s *Storage) countDirImagesLocked(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && isAllowedImageExt(e.Name()) {
			n++
		}
	}
	return n
}

func (s *Storage) loadHistoryLocked() {
	raw, err := os.ReadFile(s.historyPath)
	if err != nil {
		return
	}
	var list []HistoryEntry
	if json.Unmarshal(raw, &list) == nil {
		filtered := make([]HistoryEntry, 0, len(list))
		for _, item := range list {
			base := sanitizeFilename(item.File)
			if base == "" || base != item.File || !isAllowedImageExt(base) {
				continue
			}
			filtered = append(filtered, item)
		}
		s.history = filtered
	}
}

// isPathWithinRoot verifies that target resolves strictly inside root via filepath.Rel.
func isPathWithinRoot(root, target string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	absRoot, err1 := filepath.Abs(root)
	absTarget, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// lstatRegularFile verifies target is within root, is not a symlink, and is a regular file.
func lstatRegularFile(root, target string) (os.FileInfo, error) {
	if !isPathWithinRoot(root, target) {
		return nil, errors.New("文件路径越界")
	}
	info, err := os.Lstat(target)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("拒绝访问符号链接")
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("目标不是常规文件")
	}
	return info, nil
}

func isRegularFileWithin(root, target string) bool {
	info, err := lstatRegularFile(root, target)
	return err == nil && info.Size() > 0
}

func safeRemoveRegularFile(root, target string) error {
	if !isPathWithinRoot(root, target) {
		return errors.New("删除路径越界")
	}
	info, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("拒绝删除符号链接")
	}
	if info.IsDir() {
		return errors.New("拒绝删除目录")
	}
	return os.Remove(target)
}

func (s *Storage) saveHistoryLocked() {
	raw, err := json.MarshalIndent(s.history, "", "  ")
	if err != nil {
		return
	}
	_ = writeFileAtomic(s.outputDir, ".history-*.tmp", s.historyPath, raw)
}

func (s *Storage) loadRecentLocked() {
	raw, err := os.ReadFile(s.recentPath)
	if err != nil {
		return
	}
	var m map[string][][]string
	if json.Unmarshal(raw, &m) == nil && m != nil {
		s.recent = m
	}
}

func (s *Storage) saveRecentLocked() {
	raw, err := json.MarshalIndent(s.recent, "", "  ")
	if err != nil {
		return
	}
	_ = writeFileAtomic(s.dataDir, ".recent-*.tmp", s.recentPath, raw)
}

// DetectRasterMIME inspects magic bytes and returns a Neo-accepted raster MIME or "".
func DetectRasterMIME(data []byte) string {
	if len(data) < 12 {
		return ""
	}
	if data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "image/jpeg"
	}
	if data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G' &&
		data[4] == 0x0D && data[5] == 0x0A && data[6] == 0x1A && data[7] == 0x0A {
		return "image/png"
	}
	if string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a" {
		return "image/gif"
	}
	if string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	ct := http.DetectContentType(data)
	switch ct {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return ct
	default:
		return ""
	}
}

func isAllowedImageExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif":
		return true
	default:
		return false
	}
}

func extensionForContentType(ct string) string {
	switch strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0])) {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ""
	}
}

func contentTypeForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return "application/octet-stream"
	}
}
