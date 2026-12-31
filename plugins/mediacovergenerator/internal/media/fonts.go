package media

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/image/font/opentype"
)

const MaxFontFileBytes = 20 << 20 // 20 MiB

// FontOption describes a selectable bundled or uploaded font.
type FontOption struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	File    string `json:"file"`
	Builtin bool   `json:"builtin"`
	CJK     bool   `json:"cjk"`
}

// FontInventory groups available fonts for UI dropdowns (supporting both #12 and #13 schemas).
type FontInventory struct {
	Builtin  []FontOption `json:"builtin"`
	ZH       []FontOption `json:"zh"`
	EN       []FontOption `json:"en"`
	Uploaded []FontOption `json:"uploaded"`
}

// FontManager resolves bundled and user-uploaded TTF/OTF fonts.
type FontManager struct {
	bundledDir string
	uploadDir  string
}

type builtinFontMeta struct {
	id   string
	name string
	file string
	cjk  bool
}

var builtinFonts = []builtinFontMeta{
	{id: "smiley", name: "得意黑 Smiley Sans (中文)", file: "smiley.ttf", cjk: true},
	{id: "poppinsxb", name: "Poppins ExtraBold (英文)", file: "poppinsxb.ttf", cjk: false},
	{id: "anton", name: "Anton Display (海报英文)", file: "anton.ttf", cjk: false},
}

// NewFontManager creates a FontManager rooted at plugin assets/fonts and dataDir/fonts.
func NewFontManager(pluginDir, dataDir string) *FontManager {
	return &FontManager{
		bundledDir: filepath.Join(pluginDir, "assets", "fonts"),
		uploadDir:  filepath.Join(dataDir, "fonts"),
	}
}

// ListFonts inspects bundled and uploaded fonts.
func (fm *FontManager) ListFonts() FontInventory {
	inv := FontInventory{
		Builtin:  []FontOption{},
		ZH:       []FontOption{},
		EN:       []FontOption{},
		Uploaded: []FontOption{},
	}
	for _, bf := range builtinFonts {
		full := filepath.Join(fm.bundledDir, bf.file)
		if info, err := os.Stat(full); err == nil && !info.IsDir() && info.Size() > 0 {
			opt := FontOption{
				ID:      bf.id,
				Name:    bf.name,
				File:    bf.file,
				Builtin: true,
				CJK:     bf.cjk,
			}
			inv.Builtin = append(inv.Builtin, opt)
			if bf.cjk {
				inv.ZH = append(inv.ZH, opt)
			} else {
				inv.EN = append(inv.EN, opt)
			}
		}
	}

	entries, err := os.ReadDir(fm.uploadDir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !isAllowedFontExt(name) {
				continue
			}
			opt := FontOption{
				ID:      name,
				Name:    strings.TrimSuffix(name, filepath.Ext(name)) + " (已上传)",
				File:    name,
				Builtin: false,
				CJK:     true,
			}
			inv.Uploaded = append(inv.Uploaded, opt)
			inv.ZH = append(inv.ZH, opt)
			inv.EN = append(inv.EN, opt)
		}
		sort.Slice(inv.Uploaded, func(i, j int) bool {
			return inv.Uploaded[i].File < inv.Uploaded[j].File
		})
	}
	return inv
}

// SaveUploadedFont validates a TTF/OTF payload and stores it under dataDir/fonts.
func (fm *FontManager) SaveUploadedFont(filename string, data []byte) (FontOption, error) {
	if len(data) == 0 {
		return FontOption{}, errors.New("字体文件为空")
	}
	if len(data) > MaxFontFileBytes {
		return FontOption{}, fmt.Errorf("字体文件超过上限 (%d MiB)", MaxFontFileBytes>>20)
	}
	base := sanitizeFilename(filename)
	if base == "" || !isAllowedFontExt(base) {
		return FontOption{}, errors.New("仅支持 .ttf 或 .otf 字体文件")
	}
	if _, err := opentype.Parse(data); err != nil {
		return FontOption{}, fmt.Errorf("无效的 TTF/OTF 字体文件: %w", err)
	}
	if err := os.MkdirAll(fm.uploadDir, 0o755); err != nil {
		return FontOption{}, fmt.Errorf("创建字体目录失败: %w", err)
	}
	dst := filepath.Join(fm.uploadDir, base)
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return FontOption{}, fmt.Errorf("写入字体文件失败: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return FontOption{}, fmt.Errorf("保存字体文件失败: %w", err)
	}
	return FontOption{
		ID:      base,
		Name:    strings.TrimSuffix(base, filepath.Ext(base)) + " (已上传)",
		File:    base,
		Builtin: false,
		CJK:     true,
	}, nil
}

// ResolveFonts returns absolute paths for ZH font, EN font, and fallback CJK font.
func (fm *FontManager) ResolveFonts(zhPreset, enPreset, zhCustom, enCustom string) (zhPath, enPath, fallbackPath string) {
	fallbackPath = fm.findFirstExisting(
		filepath.Join(fm.bundledDir, "smiley.ttf"),
	)
	defaultEN := fm.findFirstExisting(
		filepath.Join(fm.bundledDir, "poppinsxb.ttf"),
		filepath.Join(fm.bundledDir, "anton.ttf"),
		fallbackPath,
	)

	zhPath = fm.resolveSingle(zhCustom, zhPreset, fallbackPath)
	enPath = fm.resolveSingle(enCustom, enPreset, defaultEN)
	if zhPath == "" {
		zhPath = fallbackPath
	}
	if enPath == "" {
		enPath = fallbackPath
	}
	return zhPath, enPath, fallbackPath
}

// UploadedCount returns the number of user-uploaded font files.
func (fm *FontManager) UploadedCount() int {
	entries, err := os.ReadDir(fm.uploadDir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && isAllowedFontExt(e.Name()) {
			n++
		}
	}
	return n
}

// UploadedBytes returns total bytes used by uploaded fonts.
func (fm *FontManager) UploadedBytes() int64 {
	entries, err := os.ReadDir(fm.uploadDir)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if e.IsDir() || !isAllowedFontExt(e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}

func (fm *FontManager) resolveSingle(custom, preset, fallback string) string {
	for _, candidate := range []string{custom, preset} {
		c := strings.TrimSpace(candidate)
		if c == "" || strings.EqualFold(c, "auto") || strings.EqualFold(c, "default") {
			continue
		}
		// Match builtin ID or filename.
		for _, bf := range builtinFonts {
			if strings.EqualFold(c, bf.id) || strings.EqualFold(c, bf.file) {
				p := filepath.Join(fm.bundledDir, bf.file)
				if fileExists(p) {
					return p
				}
			}
		}
		// Match uploaded font filename safely.
		base := sanitizeFilename(c)
		if base != "" && isAllowedFontExt(base) {
			p := filepath.Join(fm.uploadDir, base)
			if fileExists(p) {
				return p
			}
			pBundled := filepath.Join(fm.bundledDir, base)
			if fileExists(pBundled) {
				return pBundled
			}
		}
	}
	return fallback
}

func (fm *FontManager) findFirstExisting(paths ...string) string {
	for _, p := range paths {
		if p != "" && fileExists(p) {
			return p
		}
	}
	return ""
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir() && info.Size() > 0
}

func isAllowedFontExt(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".ttf" || ext == ".otf"
}

func sanitizeFilename(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, "\\", "/")
	base := filepath.Base(raw)
	if base == "." || base == "/" || strings.Contains(base, "..") || strings.ContainsRune(base, 0) {
		return ""
	}
	return base
}
