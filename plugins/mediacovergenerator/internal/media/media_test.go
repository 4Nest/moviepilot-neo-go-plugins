package media

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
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

	// Clean cache.
	removed, err := st.CleanCache("all", "")
	if err != nil || removed < 3 {
		t.Fatalf("CleanCache unexpected: removed=%d err=%v", removed, err)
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
