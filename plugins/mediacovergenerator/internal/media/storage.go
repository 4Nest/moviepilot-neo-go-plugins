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
	historyPath  string
	recentPath   string
	history      []HistoryEntry
	recent       map[string][][]string
}

// NewStorage initializes persistent directories under dataDir.
func NewStorage(dataDir string) *Storage {
	s := &Storage{
		dataDir:      dataDir,
		outputDir:    filepath.Join(dataDir, "output"),
		materialsDir: filepath.Join(dataDir, "materials"),
		historyPath:  filepath.Join(dataDir, "output", "history.json"),
		recentPath:   filepath.Join(dataDir, "recent_picks.json"),
		history:      []HistoryEntry{},
		recent:       map[string][][]string{},
	}
	_ = os.MkdirAll(s.outputDir, 0o755)
	_ = os.MkdirAll(s.materialsDir, 0o755)
	s.loadHistoryLocked()
	s.loadRecentLocked()
	return s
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
	fullPath := filepath.Join(s.outputDir, entry.File)
	tmpPath := fullPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return HistoryEntry{}, err
	}
	if err := os.Rename(tmpPath, fullPath); err != nil {
		_ = os.Remove(tmpPath)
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
	s.enforceMaxCacheMBLocked(maxCacheMB)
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
		if !fileExists(filepath.Join(s.outputDir, item.File)) {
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
		if item.LibraryKey == libraryKey && fileExists(filepath.Join(s.outputDir, item.File)) {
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
	if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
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

// SaveMaterial validates and saves a custom uploaded material image for a library.
func (s *Storage) SaveMaterial(libraryKey, filename string, data []byte) (string, int, error) {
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
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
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
		if e.IsDir() || !isAllowedImageExt(e.Name()) {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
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

// CleanCache removes saved covers and/or materials according to scope ("history"|"materials"|"all").
func (s *Storage) CleanCache(scope, libraryKey string) (int, error) {
	sc := strings.ToLower(strings.TrimSpace(scope))
	if sc == "" {
		sc = "history"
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
				if os.Remove(filepath.Join(s.outputDir, e.Name())) == nil {
					removed++
				}
			}
			s.history = []HistoryEntry{}
		} else {
			kept := make([]HistoryEntry, 0, len(s.history))
			for _, item := range s.history {
				if item.LibraryKey == libFilter || item.LibraryName == libFilter {
					if os.Remove(filepath.Join(s.outputDir, item.File)) == nil {
						removed++
					}
				} else {
					kept = append(kept, item)
				}
			}
			s.history = kept
		}
		s.saveHistoryLocked()
	}

	if sc == "materials" || sc == "all" {
		if libFilter == "" {
			entries, _ := os.ReadDir(s.materialsDir)
			for _, e := range entries {
				full := filepath.Join(s.materialsDir, e.Name())
				if e.IsDir() {
					removed += s.countDirImagesLocked(full)
					_ = os.RemoveAll(full)
				} else if os.Remove(full) == nil {
					removed++
				}
			}
		} else {
			dir := filepath.Join(s.materialsDir, config.SafeFileKey(libFilter))
			removed += s.countDirImagesLocked(dir)
			_ = os.RemoveAll(dir)
		}
	}

	if sc == "all" {
		s.recent = map[string][][]string{}
		s.saveRecentLocked()
	}

	return removed, nil
}

// Stats returns cache usage statistics.
func (s *Storage) Stats(maxCacheMB int, fm *FontManager) CacheStats {
	s.mu.Lock()
	defer s.mu.Unlock()

	var totalBytes int64
	coverCount := 0
	if entries, err := os.ReadDir(s.outputDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !isAllowedImageExt(e.Name()) {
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
		if err != nil || d.IsDir() || !isAllowedImageExt(d.Name()) {
			return nil
		}
		if info, infoErr := d.Info(); infoErr == nil {
			totalBytes += info.Size()
			materialCount++
		}
		return nil
	})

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
				_ = os.Remove(filepath.Join(s.outputDir, item.File))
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
	var total int64
	for _, item := range s.history {
		total += item.SizeBytes
	}
	for total > maxBytes && len(s.history) > 1 {
		last := s.history[len(s.history)-1]
		s.history = s.history[:len(s.history)-1]
		_ = os.Remove(filepath.Join(s.outputDir, last.File))
		total -= last.SizeBytes
	}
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
		s.history = list
	}
}

func (s *Storage) saveHistoryLocked() {
	raw, err := json.MarshalIndent(s.history, "", "  ")
	if err != nil {
		return
	}
	tmp := s.historyPath + ".tmp"
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, s.historyPath)
	}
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
	tmp := s.recentPath + ".tmp"
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, s.recentPath)
	}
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
