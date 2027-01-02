package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
)

type mockHost struct {
	servers    []pluginsdk.MediaServerSummary
	libraries  map[string][]pluginsdk.MediaServerLibrary
	items      map[string][]pluginsdk.MediaServerLibraryItem
	images     map[string][]byte
	storageMap map[string][]byte
	uploadedCT string
	uploadedSz int
}

func (m *mockHost) ListMediaServers(ctx context.Context) ([]pluginsdk.MediaServerSummary, error) {
	return m.servers, nil
}
func (m *mockHost) ListMediaServerLibraries(ctx context.Context, server string) ([]pluginsdk.MediaServerLibrary, error) {
	return m.libraries[server], nil
}
func (m *mockHost) ListMediaServerLibraryItems(ctx context.Context, server, libraryID string, q pluginsdk.MediaServerLibraryItemsQuery) (*pluginsdk.MediaServerLibraryItemsResponse, error) {
	list := m.items[libraryID]
	return &pluginsdk.MediaServerLibraryItemsResponse{
		LibraryID: libraryID,
		Total:     len(list),
		SortBy:    q.SortBy,
		Items:     list,
	}, nil
}
func (m *mockHost) GetMediaServerItemImage(ctx context.Context, server, itemID string, q pluginsdk.MediaServerItemImageQuery) (*pluginsdk.MediaServerItemImageResponse, error) {
	data := m.images[itemID+":"+q.Type]
	if len(data) == 0 {
		data = m.images[itemID]
	}
	return &pluginsdk.MediaServerItemImageResponse{
		Data:        data,
		ContentType: "image/jpeg",
	}, nil
}
func (m *mockHost) SetMediaServerLibraryPrimaryImage(ctx context.Context, server, libraryID string, data []byte, ct string) (*pluginsdk.SetMediaServerLibraryPrimaryImageResponse, error) {
	m.uploadedCT = ct
	m.uploadedSz = len(data)
	return &pluginsdk.SetMediaServerLibraryPrimaryImageResponse{
		Success:     true,
		Server:      server,
		LibraryID:   libraryID,
		ContentType: ct,
		SizeBytes:   int64(len(data)),
	}, nil
}
func (m *mockHost) CheckMediaExists(ctx context.Context, req pluginsdk.MediaExistsRequest) (*pluginsdk.MediaExistsResponse, error) {
	return &pluginsdk.MediaExistsResponse{}, nil
}
func (m *mockHost) ListStorageFiles(ctx context.Context, storage, dirPath string) ([]pluginsdk.StorageEntry, error) {
	var out []pluginsdk.StorageEntry
	for path := range m.storageMap {
		out = append(out, pluginsdk.StorageEntry{Name: filepath.Base(path), Path: path})
	}
	return out, nil
}
func (m *mockHost) ReadStorageStream(ctx context.Context, storage, filePath, pickCode, rangeHeader string) (*http.Response, error) {
	data := m.storageMap[filePath]
	return &http.Response{
		StatusCode: 200,
		Body:       io.NopCloser(bytes.NewReader(data)),
	}, nil
}
func (m *mockHost) ConfigSave(ctx context.Context, cfg map[string]any) error           { return nil }
func (m *mockHost) KVGet(ctx context.Context, key string, dst any) (bool, error)      { return false, nil }
func (m *mockHost) KVSet(ctx context.Context, key string, value any) error            { return nil }
func (m *mockHost) SendMessage(ctx context.Context, req pluginsdk.NotifyMessageRequest) (*pluginsdk.NotifySendResponse, error) {
	return &pluginsdk.NotifySendResponse{Success: true}, nil
}
func (m *mockHost) EditMessage(ctx context.Context, req pluginsdk.NotifyMessageRequest) error {
	return nil
}

func makeTestJPEG(w, h int, colorful bool) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if colorful {
				r := uint8((x*3 + y) % 255)
				g := uint8(((x ^ y) * 5) % 255)
				b := uint8((y*7 + 40) % 255)
				img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
			} else {
				img.SetRGBA(x, y, color.RGBA{R: 12, G: 12, B: 12, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85})
	return buf.Bytes()
}

func TestSelectorPrefersSharpColorfulMatchingAspect(t *testing.T) {
	sharpPoster, _ := DecodeImage(makeTestJPEG(400, 600, true))
	flatDark, _ := DecodeImage(makeTestJPEG(400, 600, false))
	wideImg, _ := DecodeImage(makeTestJPEG(640, 360, true))

	s1 := ScoreCandidate(sharpPoster, "poster", 0, false)
	s2 := ScoreCandidate(flatDark, "poster", 0, false)
	s3 := ScoreCandidate(wideImg, "poster", 0, false)

	if s1.Total <= s2.Total {
		t.Fatalf("expected sharp colorful poster (%.3f) > flat dark (%.3f)", s1.Total, s2.Total)
	}
	if s1.Total <= s3.Total {
		t.Fatalf("expected poster aspect (%.3f) > wide aspect (%.3f) for poster target", s1.Total, s3.Total)
	}
	sPenalized := ScoreCandidate(sharpPoster, "poster", 0.35, false)
	if sPenalized.Total >= s1.Total {
		t.Fatalf("expected anti-repetition penalty to reduce score")
	}
}

func TestStorageHistoryMaterialsAndRecentPicks(t *testing.T) {
	dir := t.TempDir()
	st := NewStorage(dir)
	jpg := makeTestJPEG(320, 180, true)

	// Save 3 covers with perLibLimit=2 -> oldest pruned.
	for i := 0; i < 3; i++ {
		_, err := st.SaveCover(HistoryEntry{
			LibraryKey:  "emby::1",
			LibraryName: "电影",
			ServerID:    "emby",
			LibraryID:   "1",
			StyleID:     "static_1",
			ContentType: "image/jpeg",
			Width:       320,
			Height:      180,
		}, jpg, 2, 128)
		if err != nil {
			t.Fatalf("SaveCover %d failed: %v", i, err)
		}
	}
	hist := st.ListHistory("emby::1", 10)
	if len(hist) != 2 {
		t.Fatalf("expected 2 covers after perLibLimit, got %d", len(hist))
	}

	// Upload custom material.
	name, cnt, err := st.SaveMaterial("emby::1", "poster.jpg", jpg)
	if err != nil || cnt != 1 || name != "poster.jpg" {
		t.Fatalf("SaveMaterial failed: name=%q cnt=%d err=%v", name, cnt, err)
	}

	// Record picks and check penalties.
	st.RecordPicks("emby::1", []string{"itemA", "itemB"})
	st.RecordPicks("emby::1", []string{"itemC"})
	pens := st.RecentPenalties("emby::1")
	if pens["itemC"] <= pens["itemA"] || pens["itemA"] <= 0 {
		t.Fatalf("unexpected penalties: %+v", pens)
	}

	// CleanCache("all") clears history + recent picks ONLY (preserves uploaded original materials!).
	st.RecordPicks("emby::2", []string{"otherItem"})
	removed, err := st.CleanCache("all", "emby::1")
	if err != nil || removed != 2 {
		t.Fatalf("CleanCache(all, emby::1) unexpected: removed=%d err=%v", removed, err)
	}
	if st.MaterialCount("emby::1") != 1 {
		t.Fatalf("CleanCache(all) must NOT delete uploaded materials, got count=%d", st.MaterialCount("emby::1"))
	}
	if len(st.RecentPenalties("emby::1")) != 0 {
		t.Fatalf("expected emby::1 recent picks cleared")
	}
	if len(st.RecentPenalties("emby::2")) == 0 {
		t.Fatalf("expected emby::2 recent picks preserved when cleaning emby::1")
	}

	// CleanCache("materials") explicitly removes uploaded materials.
	removedMat, err := st.CleanCache("materials", "emby::1")
	if err != nil || removedMat != 1 || st.MaterialCount("emby::1") != 0 {
		t.Fatalf("CleanCache(materials) unexpected: removed=%d count=%d err=%v", removedMat, st.MaterialCount("emby::1"), err)
	}

	// Unknown scope must return an error.
	if _, err := st.CleanCache("bogus", ""); err == nil {
		t.Fatalf("expected error for invalid CleanCache scope")
	}
}

func TestFontManagerAndUploadValidation(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	pluginDir := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	dataDir := t.TempDir()
	fm := NewFontManager(pluginDir, dataDir)

	inv := fm.ListFonts()
	if len(inv.Builtin) == 0 {
		t.Fatalf("expected bundled fonts from %s", pluginDir)
	}
	zh, en, fb := fm.ResolveFonts("auto", "auto", "", "")
	if zh == "" || en == "" || fb == "" {
		t.Fatalf("expected resolved font paths, got zh=%q en=%q fb=%q", zh, en, fb)
	}

	// Reject corrupt font bytes.
	if _, err := fm.SaveUploadedFont("bad.ttf", []byte("not a font")); err == nil {
		t.Fatal("expected corrupt font to be rejected")
	}

	// Accept real TTF bytes copied from bundled smiley.ttf.
	raw, err := os.ReadFile(filepath.Join(pluginDir, "assets", "fonts", "anton.ttf"))
	if err != nil {
		t.Fatalf("read anton.ttf: %v", err)
	}
	opt, err := fm.SaveUploadedFont("custom_display.ttf", raw)
	if err != nil {
		t.Fatalf("SaveUploadedFont failed: %v", err)
	}
	if opt.File != "custom_display.ttf" || fm.UploadedCount() != 1 {
		t.Fatalf("unexpected uploaded font: %+v", opt)
	}
}

func TestServiceMaterialPriorityAndUpload(t *testing.T) {
	dataDir := t.TempDir()
	st := NewStorage(dataDir)
	jpgGood := makeTestJPEG(400, 600, true)
	jpgDark := makeTestJPEG(400, 600, false)

	mh := &mockHost{
		servers: []pluginsdk.MediaServerSummary{
			{ID: "emby1", Name: "Emby", Type: "emby", Enabled: true},
		},
		libraries: map[string][]pluginsdk.MediaServerLibrary{
			"emby1": {{ID: "lib1", Name: "电影", CollectionType: "movies"}},
		},
		items: map[string][]pluginsdk.MediaServerLibraryItem{
			"lib1": {
				{ID: "dark", Name: "Dark", HasPrimary: true},
				{ID: "good", Name: "Good", HasPrimary: true},
				{ID: "excluded", Name: "Bad", HasPrimary: true},
			},
		},
		images: map[string][]byte{
			"dark:Primary":     jpgDark,
			"good:Primary":     jpgGood,
			"excluded:Primary": jpgGood,
		},
	}

	svc := NewService(mh, st, nil)
	_, libs, err := svc.DiscoverServersAndLibraries(context.Background(), nil, nil)
	if err != nil || len(libs) != 1 {
		t.Fatalf("DiscoverServersAndLibraries failed: libs=%+v err=%v", libs, err)
	}

	// Media server selection honoring excluded + scoring.
	mat, err := svc.FetchLibraryMaterials(context.Background(), MaterialRequest{
		Library:       libs[0],
		DesiredAspect: "poster",
		Slots:         1,
		SortBy:        "Random",
		UsePrimary:    "auto",
		Override: config.LibraryOverride{
			ExcludedItems: []config.ItemRef{{ID: "excluded"}},
		},
	})
	if err != nil || mat.Source != "mediaserver" || len(mat.ItemIDs) != 1 || mat.ItemIDs[0] != "good" {
		t.Fatalf("unexpected material selection: %+v err=%v", mat, err)
	}

	// Uploaded material overrides media server.
	if _, _, err := st.SaveMaterial(libs[0].Key, "manual.jpg", jpgGood); err != nil {
		t.Fatal(err)
	}
	mat2, err := svc.FetchLibraryMaterials(context.Background(), MaterialRequest{
		Library:       libs[0],
		DesiredAspect: "poster",
		Slots:         1,
	})
	if err != nil || mat2.Source != "uploaded" || len(mat2.Images) != 1 {
		t.Fatalf("expected uploaded priority, got %+v err=%v", mat2, err)
	}

	// UploadCover validates real MIME.
	if _, err := svc.UploadCover(context.Background(), "emby1", "lib1", jpgGood, "image/png"); err != nil {
		t.Fatalf("UploadCover failed: %v", err)
	}
	if mh.uploadedCT != "image/jpeg" {
		t.Fatalf("expected real MIME image/jpeg, got %q", mh.uploadedCT)
	}
}

func TestDualAspectFetchesAlternateImages(t *testing.T) {
	dataDir := t.TempDir()
	st := NewStorage(dataDir)
	jpgPoster := makeTestJPEG(400, 600, true)
	jpgWide := makeTestJPEG(640, 360, true)

	mh := &mockHost{
		servers: []pluginsdk.MediaServerSummary{
			{ID: "emby1", Name: "Emby", Type: "emby", Enabled: true},
		},
		libraries: map[string][]pluginsdk.MediaServerLibrary{
			"emby1": {{ID: "lib1", Name: "电影", CollectionType: "movies"}},
		},
		items: map[string][]pluginsdk.MediaServerLibraryItem{
			"lib1": {
				{ID: "m1", Name: "Alien", HasPrimary: true, PrimaryTag: "p1", BackdropCount: 1, BackdropTag: "b1"},
				{ID: "m2", Name: "Blade", HasPrimary: true, PrimaryTag: "p2", BackdropCount: 1, BackdropTag: "b2"},
			},
		},
		images: map[string][]byte{
			"m1:Primary":  jpgPoster,
			"m1:Backdrop": jpgWide,
			"m2:Primary":  jpgPoster,
			"m2:Backdrop": jpgWide,
		},
	}

	svc := NewService(mh, st, nil)
	_, libs, err := svc.DiscoverServersAndLibraries(context.Background(), nil, nil)
	if err != nil || len(libs) != 1 {
		t.Fatalf("DiscoverServersAndLibraries failed: %v", err)
	}
	mat, err := svc.FetchLibraryMaterials(context.Background(), MaterialRequest{
		Library:       libs[0],
		DesiredAspect: "dual",
		Slots:         2,
		SortBy:        "Random",
		UsePrimary:    "auto",
	})
	if err != nil {
		t.Fatalf("FetchLibraryMaterials(dual) failed: %v", err)
	}
	if len(mat.Images) != 2 || len(mat.AltImages) != 2 {
		t.Fatalf("expected 2 primary and 2 alt images for dual aspect (styles 04 & 16), got %d / %d", len(mat.Images), len(mat.AltImages))
	}
}

// makeMinimalPNGHeader crafts a valid PNG signature + IHDR chunk declaring w x h
// without allocating an actual w x h pixel buffer in memory (simulating an image bomb).
func makeMinimalPNGHeader(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // RGBA
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ihdr)))
	buf.Write(lenBuf[:])
	buf.WriteString("IHDR")
	buf.Write(ihdr[:])
	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte("IHDR"))
	_, _ = crc.Write(ihdr[:])
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc.Sum32())
	buf.Write(crcBuf[:])
	return buf.Bytes()
}

func TestImageBombRejectionAndPixelBudget(t *testing.T) {
	// 16000x16000 PNG bomb must be rejected by DecodeConfig preflight before allocating pixels.
	bomb := makeMinimalPNGHeader(16000, 16000)
	if _, err := DecodeImage(bomb); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("expected ErrImageTooLarge for 16000x16000 PNG bomb, got %v", err)
	}
	// 6000x6000 = 36M pixels (> 24M limit even though dim <= 8192) must also be rejected.
	bigPixels := makeMinimalPNGHeader(6000, 6000)
	if _, err := DecodeImage(bigPixels); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("expected ErrImageTooLarge for 6000x6000 pixel count, got %v", err)
	}

	// SaveMaterial must reject image bombs too.
	st := NewStorage(t.TempDir())
	if _, _, err := st.SaveMaterial("emby::1", "bomb.png", bomb); err == nil {
		t.Fatal("expected SaveMaterial to reject PNG bomb")
	}

	// Aggregate PixelBudget stops accepting images once exhausted.
	jpg := makeTestJPEG(200, 200, true) // 40,000 pixels
	pb := NewPixelBudget(90_000)
	if _, err := pb.DecodeBounded(jpg, DefaultMaxImagePixels, DefaultMaxImageDim, 200); err != nil {
		t.Fatalf("1st decode should fit budget: %v", err)
	}
	if _, err := pb.DecodeBounded(jpg, DefaultMaxImagePixels, DefaultMaxImageDim, 200); err != nil {
		t.Fatalf("2nd decode should fit budget: %v", err)
	}
	if _, err := pb.DecodeBounded(jpg, DefaultMaxImagePixels, DefaultMaxImageDim, 200); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("3rd decode should exceed aggregate budget, got %v", err)
	}
}

func TestFetchLibraryMaterialsErrorsWhenZeroImages(t *testing.T) {
	lib := DiscoveredLibrary{Key: "emby1::lib1", ServerID: "emby1", LibraryID: "lib1", Name: "空库"}

	// Case 1: empty library
	mhEmpty := &mockHost{items: map[string][]pluginsdk.MediaServerLibraryItem{"lib1": {}}}
	svcEmpty := NewService(mhEmpty, NewStorage(t.TempDir()), nil)
	if _, err := svcEmpty.FetchLibraryMaterials(context.Background(), MaterialRequest{Library: lib, Slots: 4}); err == nil {
		t.Fatal("expected error for empty library")
	}

	// Case 2: items exist but image decoding fails for all candidates
	mhBadImg := &mockHost{
		items: map[string][]pluginsdk.MediaServerLibraryItem{
			"lib1": {{ID: "bad1", Name: "Corrupt", HasPrimary: true}},
		},
		images: map[string][]byte{
			"bad1:Primary": []byte("corrupt-not-an-image"),
		},
	}
	svcBad := NewService(mhBadImg, NewStorage(t.TempDir()), nil)
	if _, err := svcBad.FetchLibraryMaterials(context.Background(), MaterialRequest{Library: lib, Slots: 4}); err == nil {
		t.Fatal("expected error when all candidate image decodes fail")
	}
}

func TestDualAspectPreservesNilAltSlots(t *testing.T) {
	jpgPoster := makeTestJPEG(400, 600, true)
	jpgWide := makeTestJPEG(640, 360, true)
	lib := DiscoveredLibrary{Key: "emby1::lib1", ServerID: "emby1", LibraryID: "lib1", Name: "电影"}

	// m1 is pinned (always selected first) and has NO Backdrop; m2 has both Primary and Backdrop.
	mh := &mockHost{
		items: map[string][]pluginsdk.MediaServerLibraryItem{
			"lib1": {
				{ID: "m1", Name: "NoBackdrop", HasPrimary: true},
				{ID: "m2", Name: "HasBoth", HasPrimary: true, BackdropCount: 1, BackdropTag: "b2"},
			},
		},
		images: map[string][]byte{
			"m1:Primary":  jpgPoster,
			"m2:Primary":  jpgPoster,
			"m2:Backdrop": jpgWide,
		},
	}
	svc := NewService(mh, NewStorage(t.TempDir()), nil)
	mat, err := svc.FetchLibraryMaterials(context.Background(), MaterialRequest{
		Library:       lib,
		DesiredAspect: "dual",
		Slots:         2,
		Override: config.LibraryOverride{
			PinnedItems: []config.ItemRef{{ID: "m1", Name: "NoBackdrop"}},
		},
	})
	if err != nil {
		t.Fatalf("FetchLibraryMaterials failed: %v", err)
	}
	if len(mat.Images) != 2 || len(mat.AltImages) != 2 {
		t.Fatalf("expected aligned slices len=2, got images=%d alt=%d", len(mat.Images), len(mat.AltImages))
	}
	if mat.ItemIDs[0] != "m1" || mat.ItemIDs[1] != "m2" {
		t.Fatalf("unexpected item ordering: %v", mat.ItemIDs)
	}
	if mat.AltImages[0] != nil {
		t.Fatalf("expected nil alt slot for item m1 lacking backdrop")
	}
	if mat.AltImages[1] == nil {
		t.Fatalf("expected non-nil alt slot for item m2 with backdrop")
	}
}

type pagedMockHost struct {
	mockHost
	mu          sync.Mutex
	allItems    []pluginsdk.MediaServerLibraryItem
	seenQueries []pluginsdk.MediaServerLibraryItemsQuery
}

func (p *pagedMockHost) ListMediaServerLibraryItems(ctx context.Context, server, libraryID string, q pluginsdk.MediaServerLibraryItemsQuery) (*pluginsdk.MediaServerLibraryItemsResponse, error) {
	p.mu.Lock()
	p.seenQueries = append(p.seenQueries, q)
	p.mu.Unlock()

	total := len(p.allItems)
	start := q.Start
	if start < 0 {
		start = 0
	}
	if start >= total {
		return &pluginsdk.MediaServerLibraryItemsResponse{LibraryID: libraryID, Total: total, SortBy: q.SortBy, Items: []pluginsdk.MediaServerLibraryItem{}}, nil
	}
	end := start + q.Limit
	if end > total {
		end = total
	}
	return &pluginsdk.MediaServerLibraryItemsResponse{
		LibraryID: libraryID,
		Total:     total,
		SortBy:    q.SortBy,
		Items:     p.allItems[start:end],
	}, nil
}

func TestMultiPageSearchLibraryItems(t *testing.T) {
	items := make([]pluginsdk.MediaServerLibraryItem, 450)
	for i := range items {
		name := fmt.Sprintf("Movie %03d", i)
		if i == 10 || i == 250 || i == 440 {
			name = fmt.Sprintf("Interstellar Part %03d", i)
		}
		items[i] = pluginsdk.MediaServerLibraryItem{ID: fmt.Sprintf("id-%03d", i), Name: name}
	}
	pm := &pagedMockHost{allItems: items}
	svc := NewService(pm, NewStorage(t.TempDir()), nil)

	resp, err := svc.ListLibraryItems(context.Background(), "emby1", "lib1", "movies", "Random", "interstellar", 1, 2)
	if err != nil {
		t.Fatalf("ListLibraryItems search failed: %v", err)
	}
	if resp.Total != 3 {
		t.Fatalf("expected 3 matches across all 3 pages, got total=%d", resp.Total)
	}
	if len(resp.Items) != 2 || resp.Items[0].ID != "id-250" || resp.Items[1].ID != "id-440" {
		t.Fatalf("unexpected paged search slice: %+v", resp.Items)
	}
	if len(pm.seenQueries) != 3 {
		t.Fatalf("expected 3 page fetches for 450 items, got %d", len(pm.seenQueries))
	}
	for _, q := range pm.seenQueries {
		if q.SortBy == "Random" {
			t.Fatalf("search pagination must not use Random sort")
		}
	}
}

func TestAggregateQuotaIncludesMaterialsAndFonts(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	pluginDir := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	dataDir := t.TempDir()
	st := NewStorage(dataDir)
	fm := NewFontManager(pluginDir, dataDir)
	svc := NewService(nil, st, fm)
	svc.SetMaxCacheMB(1) // 1 MiB strict aggregate cap

	// Create a ~450 KiB valid JPEG by encoding noise-like pattern.
	bigJPG := makeTestJPEG(1200, 900, true)
	if len(bigJPG) < 100_000 {
		t.Fatalf("test JPEG unexpectedly small: %d bytes", len(bigJPG))
	}

	// Fill with materials until close to 1 MiB; subsequent upload must fail cleanly.
	var uploaded int
	var quotaErr error
	for i := 0; i < 20; i++ {
		_, _, err := st.SaveMaterial("emby::1", fmt.Sprintf("m%d.jpg", i), bigJPG)
		if err != nil {
			quotaErr = err
			break
		}
		uploaded++
	}
	if quotaErr == nil || uploaded == 0 {
		t.Fatalf("expected material uploads to hit 1 MiB quota after some uploads, uploaded=%d err=%v", uploaded, quotaErr)
	}

	// Uploading a ~2.5 MiB font (smiley.ttf) must also be rejected under 1 MiB quota.
	fontBytes, err := os.ReadFile(filepath.Join(pluginDir, "assets", "fonts", "smiley.ttf"))
	if err != nil {
		t.Fatalf("read smiley.ttf: %v", err)
	}
	if _, err := fm.SaveUploadedFont("smiley_copy.ttf", fontBytes); err == nil {
		t.Fatal("expected SaveUploadedFont to reject upload exceeding 1 MiB aggregate quota")
	}
}

func TestServiceSetHostRaceSafe(t *testing.T) {
	jpg := makeTestJPEG(320, 480, true)
	makeHost := func() *mockHost {
		return &mockHost{
			servers: []pluginsdk.MediaServerSummary{
				{ID: "emby1", Name: "Emby", Type: "emby", Enabled: true},
			},
			libraries: map[string][]pluginsdk.MediaServerLibrary{
				"emby1": {{ID: "lib1", Name: "电影", CollectionType: "movies"}},
			},
			items: map[string][]pluginsdk.MediaServerLibraryItem{
				"lib1": {{ID: "m1", Name: "Film", HasPrimary: true}},
			},
			images: map[string][]byte{
				"m1:Primary": jpg,
			},
		}
	}
	svc := NewService(makeHost(), NewStorage(t.TempDir()), nil)
	lib := DiscoveredLibrary{Key: "emby1::lib1", ServerID: "emby1", LibraryID: "lib1", Name: "电影"}

	var wg sync.WaitGroup
	// Writer goroutine repeatedly hot-reloading host.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 60; i++ {
			svc.SetHost(makeHost())
		}
	}()
	// Concurrent readers exercising discovery, item list, and material fetch.
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				_, _, _ = svc.DiscoverServersAndLibraries(context.Background(), nil, nil)
				_, _ = svc.ListLibraryItems(context.Background(), "emby1", "lib1", "movies", "Random", "", 0, 10)
				_, _ = svc.FetchLibraryMaterials(context.Background(), MaterialRequest{
					Library:       lib,
					DesiredAspect: "poster",
					Slots:         1,
				})
			}
		}()
	}
	wg.Wait()
}

func TestStoragePathHardeningHistorySymlinkAndCleanCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test is unix-only")
	}
	_, file, _, _ := runtime.Caller(0)
	pluginDir := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	outsideFile := filepath.Join(root, "outside.jpg")
	outsideFont := filepath.Join(root, "outside.ttf")
	validJPG := makeTestJPEG(160, 240, true)

	if err := os.WriteFile(outsideFile, validJPG, 0o644); err != nil {
		t.Fatal(err)
	}
	fontRaw, err := os.ReadFile(filepath.Join(pluginDir, "assets", "fonts", "anton.ttf"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFont, fontRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Seed malicious history.json with path traversal and non-image entries before constructing Storage.
	outputDir := filepath.Join(dataDir, "output")
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, "good.jpg"), validJPG, 0o644); err != nil {
		t.Fatal(err)
	}
	maliciousHistory := `[
		{"file": "../../outside.jpg", "library_key": "emby1::lib1"},
		{"file": "sub/escape.jpg", "library_key": "emby1::lib1"},
		{"file": "evil.txt", "library_key": "emby1::lib1"},
		{"file": "good.jpg", "library_key": "emby1::lib1"}
	]`
	if err := os.WriteFile(filepath.Join(outputDir, "history.json"), []byte(maliciousHistory), 0o644); err != nil {
		t.Fatal(err)
	}

	st := NewStorage(dataDir)
	hist := st.ListHistory("", 10)
	if len(hist) != 1 || hist[0].File != "good.jpg" {
		t.Fatalf("expected only sanitized good.jpg in history, got %+v", hist)
	}
	// Cleaning library history must never remove outsideFile.
	if _, err := st.CleanCache("history", "emby1::lib1"); err != nil {
		t.Fatalf("CleanCache history failed: %v", err)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outsideFile should remain untouched after CleanCache: %v", err)
	}

	// 2. Symlink in output/ must be rejected by ReadSavedCover and DeleteSavedCover.
	symCover := filepath.Join(outputDir, "link.jpg")
	if err := os.Symlink(outsideFile, symCover); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ReadSavedCover("link.jpg"); err == nil {
		t.Fatal("expected ReadSavedCover to reject symlink")
	}
	if err := st.DeleteSavedCover("link.jpg"); err == nil {
		t.Fatal("expected DeleteSavedCover to reject symlink")
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outsideFile must not be removed via symlink delete: %v", err)
	}

	// 3. Symlink in materials/ must be skipped by ListMaterialPaths and loadUploadedMaterials.
	matDir := filepath.Join(dataDir, "materials", config.SafeFileKey("emby1::lib1"))
	if err := os.MkdirAll(matDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(matDir, "sym.jpg")); err != nil {
		t.Fatal(err)
	}
	if paths := st.ListMaterialPaths("emby1::lib1"); len(paths) != 0 {
		t.Fatalf("expected symlink material to be excluded, got %v", paths)
	}
	svc := NewService(nil, st, nil)
	if imgs := svc.loadUploadedMaterials("emby1::lib1", 4, NewPixelBudget(0)); len(imgs) != 0 {
		t.Fatalf("expected loadUploadedMaterials to skip symlinks, got %d", len(imgs))
	}

	// 4. Symlink in fonts/ must be rejected by FontManager.resolveSingle.
	fm := NewFontManager(pluginDir, dataDir)
	if err := os.MkdirAll(filepath.Join(dataDir, "fonts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFont, filepath.Join(dataDir, "fonts", "escape.ttf")); err != nil {
		t.Fatal(err)
	}
	resolved := fm.resolveSingle("escape.ttf", "", "fallback.ttf")
	if resolved != "fallback.ttf" {
		t.Fatalf("expected symlink font to be rejected and fall back, got %q", resolved)
	}

	// 5. CleanCache("materials", "...") must reject invalid filter instead of deleting materials/default.
	defaultMatDir := filepath.Join(dataDir, "materials", "default")
	if err := os.MkdirAll(defaultMatDir, 0o755); err != nil {
		t.Fatal(err)
	}
	defaultImg := filepath.Join(defaultMatDir, "keep.jpg")
	if err := os.WriteFile(defaultImg, validJPG, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CleanCache("materials", "..."); err == nil {
		t.Fatal("expected CleanCache(materials, '...') to fail instead of wiping default")
	}
	if _, err := os.Stat(defaultImg); err != nil {
		t.Fatalf("materials/default/keep.jpg was unexpectedly deleted: %v", err)
	}
}
