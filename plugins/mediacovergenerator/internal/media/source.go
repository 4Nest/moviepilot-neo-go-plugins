package media

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
)

const (
	previewFetchMaxWidth = 480
	decodeConcurrency    = 2
	maxCustomDirImages   = 12
	maxUploadedImages    = 12
	searchPageSize       = 200
	maxSearchPages       = 10
)

// DiscoveredLibrary pairs a media server summary with one of its libraries.
type DiscoveredLibrary struct {
	Key            string `json:"key"`
	ServerID       string `json:"server_id"`
	ServerName     string `json:"server_name"`
	ServerType     string `json:"server_type"`
	LibraryID      string `json:"library_id"`
	Name           string `json:"name"`
	CollectionType string `json:"collection_type"`
}

// MaterialRequest specifies how to collect artwork images for one library render.
type MaterialRequest struct {
	Library       DiscoveredLibrary
	DesiredAspect string // "poster" | "wide" | "dual"
	Slots         int
	SortBy        string
	UsePrimary    string // "auto" | "true" | "false"
	Resolution    string // "480p" | "720p" | "1080p"
	Animated      bool
	CustomDir     string
	Override      config.LibraryOverride
}

// MaterialSet holds the selected primary and optional alternate images for rendering.
type MaterialSet struct {
	Images    []image.Image
	AltImages []image.Image
	ItemIDs   []string
	Source    string // "uploaded" | "custom_dir" | "mediaserver"
}

// Service coordinates media server queries, image scoring/selection, storage, and uploads.
type Service struct {
	hostMu  sync.RWMutex
	host    HostBridge
	storage *Storage
	fonts   *FontManager
}

// NewService constructs a media Service.
func NewService(host HostBridge, storage *Storage, fonts *FontManager) *Service {
	if fonts != nil && storage != nil {
		fonts.attachStorage(storage)
	}
	return &Service{
		host:    host,
		storage: storage,
		fonts:   fonts,
	}
}

// SetHost updates the HostBridge client safely (e.g. during hot Init).
func (s *Service) SetHost(host HostBridge) {
	s.hostMu.Lock()
	s.host = host
	s.hostMu.Unlock()
}

func (s *Service) getHost() HostBridge {
	s.hostMu.RLock()
	h := s.host
	s.hostMu.RUnlock()
	return h
}

// SetMaxCacheMB propagates the aggregate cache quota to Storage and FontManager.
func (s *Service) SetMaxCacheMB(maxCacheMB int) {
	if s.storage != nil {
		s.storage.SetMaxCacheMB(maxCacheMB)
	}
	if s.fonts != nil {
		s.fonts.SetMaxCacheMB(maxCacheMB)
	}
}

// Storage returns the underlying Storage manager.
func (s *Service) Storage() *Storage {
	return s.storage
}

// Fonts returns the underlying FontManager.
func (s *Service) Fonts() *FontManager {
	return s.fonts
}

// DiscoverServersAndLibraries queries enabled Emby/Jellyfin servers and their libraries.
func (s *Service) DiscoverServersAndLibraries(ctx context.Context, selectedServers, includeLibraries []string) ([]pluginsdk.MediaServerSummary, []DiscoveredLibrary, error) {
	host := s.getHost()
	if host == nil {
		return nil, nil, errors.New("宿主媒体服务器客户端未就绪")
	}
	servers, err := host.ListMediaServers(ctx)
	if err != nil {
		return nil, nil, err
	}

	serverFilter := toStringSet(selectedServers)
	libFilter := toStringSet(includeLibraries)

	var libs []DiscoveredLibrary
	var firstLibErr error
	for _, srv := range servers {
		if !srv.Enabled {
			continue
		}
		if len(serverFilter) > 0 && !serverFilter[srv.ID] && !serverFilter[srv.Name] {
			continue
		}
		srvLibs, libErr := host.ListMediaServerLibraries(ctx, srv.ID)
		if libErr != nil {
			if firstLibErr == nil {
				firstLibErr = fmt.Errorf("查询媒体服务器 %s 媒体库失败: %w", srv.Name, libErr)
			}
			continue
		}
		for _, lib := range srvLibs {
			key := config.LibraryKey(srv.ID, lib.ID)
			if len(libFilter) > 0 && !libFilter[key] && !libFilter[lib.Name] && !libFilter[lib.ID] {
				continue
			}
			libs = append(libs, DiscoveredLibrary{
				Key:            key,
				ServerID:       srv.ID,
				ServerName:     srv.Name,
				ServerType:     srv.Type,
				LibraryID:      lib.ID,
				Name:           lib.Name,
				CollectionType: lib.CollectionType,
			})
		}
	}
	if len(libs) == 0 && firstLibErr != nil {
		return servers, nil, firstLibErr
	}
	return servers, libs, nil
}

// IncludeTypesForCollection returns only Neo-whitelisted include_types (never Photo).
func IncludeTypesForCollection(collectionType string) []string {
	switch strings.ToLower(strings.TrimSpace(collectionType)) {
	case "movies":
		return []string{"Movie"}
	case "tvshows":
		return []string{"Series"}
	case "boxsets":
		return []string{"BoxSet"}
	case "music":
		return []string{"MusicAlbum"}
	case "musicvideos":
		return []string{"MusicVideo", "Video"}
	case "homevideos":
		return []string{"Video"}
	case "playlists":
		return []string{"Playlist", "Movie", "Series"}
	default:
		return []string{"Movie", "Series", "BoxSet", "MusicAlbum", "MusicVideo", "Video"}
	}
}

// ListLibraryItems fetches paginated library items with multi-page deterministic search.
func (s *Service) ListLibraryItems(ctx context.Context, serverID, libraryID, collectionType, sortBy, queryText string, start, limit int) (*pluginsdk.MediaServerLibraryItemsResponse, error) {
	host := s.getHost()
	if host == nil {
		return nil, errors.New("宿主媒体服务器客户端未就绪")
	}
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	if start < 0 {
		start = 0
	}
	includeTypes := IncludeTypesForCollection(collectionType)
	q := strings.ToLower(strings.TrimSpace(queryText))
	if q == "" {
		return host.ListMediaServerLibraryItems(ctx, serverID, libraryID, pluginsdk.MediaServerLibraryItemsQuery{
			Start:        start,
			Limit:        limit,
			IncludeTypes: includeTypes,
			SortBy:       normalizeSortBy(sortBy),
		})
	}

	// Use deterministic ordering when traversing multiple pages for search so results are stable.
	effectiveSort := normalizeSortBy(sortBy)
	if effectiveSort == "Random" {
		effectiveSort = "DateCreated"
	}

	var (
		filtered  []pluginsdk.MediaServerLibraryItem
		seenIDs   = make(map[string]struct{}, searchPageSize)
		respLibID = libraryID
		respSort  = effectiveSort
	)
	for page := 0; page < maxSearchPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pageStart := page * searchPageSize
		resp, err := host.ListMediaServerLibraryItems(ctx, serverID, libraryID, pluginsdk.MediaServerLibraryItemsQuery{
			Start:        pageStart,
			Limit:        searchPageSize,
			IncludeTypes: includeTypes,
			SortBy:       effectiveSort,
		})
		if err != nil {
			return nil, err
		}
		if resp == nil {
			break
		}
		if resp.LibraryID != "" {
			respLibID = resp.LibraryID
		}
		if resp.SortBy != "" {
			respSort = resp.SortBy
		}
		if len(resp.Items) == 0 {
			break
		}
		for _, it := range resp.Items {
			if _, dup := seenIDs[it.ID]; dup {
				continue
			}
			seenIDs[it.ID] = struct{}{}
			if strings.Contains(strings.ToLower(it.Name), q) || strings.Contains(strings.ToLower(it.ID), q) {
				filtered = append(filtered, it)
			}
		}
		if resp.Total > 0 && pageStart+len(resp.Items) >= resp.Total {
			break
		}
		if len(resp.Items) < searchPageSize {
			break
		}
	}

	total := len(filtered)
	pageItems := []pluginsdk.MediaServerLibraryItem{}
	if start < total {
		end := start + limit
		if end > total {
			end = total
		}
		pageItems = filtered[start:end]
	}
	return &pluginsdk.MediaServerLibraryItemsResponse{
		LibraryID: respLibID,
		Total:     total,
		SortBy:    respSort,
		Items:     pageItems,
	}, nil
}

// FetchItemImage retrieves a single item thumbnail/image from the host media server bridge.
func (s *Service) FetchItemImage(ctx context.Context, serverID, itemID, imgType, tag string, maxWidth int) (*pluginsdk.MediaServerItemImageResponse, error) {
	host := s.getHost()
	if host == nil {
		return nil, errors.New("宿主媒体服务器客户端未就绪")
	}
	t := normalizeImageType(imgType)
	if maxWidth < 0 || maxWidth > 4096 {
		maxWidth = 320
	}
	return host.GetMediaServerItemImage(ctx, serverID, itemID, pluginsdk.MediaServerItemImageQuery{
		Type:     t,
		Tag:      strings.TrimSpace(tag),
		MaxWidth: maxWidth,
	})
}

// FetchLibraryMaterials resolves artwork following priority:
// 1. Uploaded per-library materials in MP_PLUGIN_DATA_DIR/materials/<safeKey>/
// 2. Configured custom_dir via host storage:read
// 3. Smart-scored media server items honoring pinned/excluded/use_primary/recent_picks
func (s *Service) FetchLibraryMaterials(ctx context.Context, req MaterialRequest) (MaterialSet, error) {
	slots := req.Slots
	if slots <= 0 {
		slots = 6
	}
	budget := NewPixelBudget(DefaultAggregatePixelBudget)

	// 1. Uploaded local materials take highest priority.
	if s.storage != nil {
		if imgs := s.loadUploadedMaterials(req.Library.Key, slots, budget); len(imgs) > 0 {
			return MaterialSet{Images: imgs, Source: "uploaded"}, nil
		}
	}

	host := s.getHost()

	// 2. Configured custom_dir via host storage:read (override takes precedence over global).
	customDir := strings.TrimSpace(req.Override.CustomDir)
	if customDir == "" {
		customDir = strings.TrimSpace(req.CustomDir)
	}
	if customDir != "" && host != nil {
		if imgs := s.loadCustomDirMaterials(ctx, host, customDir, slots, budget); len(imgs) > 0 {
			return MaterialSet{Images: imgs, Source: "custom_dir"}, nil
		}
	}

	// 3. Media server candidates with smart visual scoring + anti-repetition.
	if host == nil {
		return MaterialSet{}, errors.New("宿主媒体服务器客户端未就绪")
	}

	poolSize := slots * 3
	if poolSize < 16 {
		poolSize = 16
	}
	if poolSize > 32 {
		poolSize = 32
	}

	sortBy := req.SortBy
	if strings.TrimSpace(req.Override.SortBy) != "" {
		sortBy = req.Override.SortBy
	}
	itemsResp, err := host.ListMediaServerLibraryItems(ctx, req.Library.ServerID, req.Library.LibraryID, pluginsdk.MediaServerLibraryItemsQuery{
		Start:        0,
		Limit:        poolSize,
		IncludeTypes: IncludeTypesForCollection(req.Library.CollectionType),
		SortBy:       normalizeSortBy(sortBy),
	})
	if err != nil {
		return MaterialSet{}, fmt.Errorf("拉取媒体库 %s 条目失败: %w", req.Library.Name, err)
	}

	excluded := make(map[string]struct{}, len(req.Override.ExcludedItems))
	for _, ex := range req.Override.ExcludedItems {
		excluded[ex.ID] = struct{}{}
	}
	pinnedSet := make(map[string]struct{}, len(req.Override.PinnedItems))
	orderedItems := make([]pluginsdk.MediaServerLibraryItem, 0, len(req.Override.PinnedItems)+len(itemsResp.Items))
	seen := make(map[string]struct{}, len(itemsResp.Items)+len(req.Override.PinnedItems))

	// Pinned items first (even if not in current random page).
	for _, p := range req.Override.PinnedItems {
		if _, isEx := excluded[p.ID]; isEx {
			continue
		}
		if _, dup := seen[p.ID]; dup {
			continue
		}
		seen[p.ID] = struct{}{}
		pinnedSet[p.ID] = struct{}{}
		orderedItems = append(orderedItems, pluginsdk.MediaServerLibraryItem{
			ID:         p.ID,
			Name:       p.Name,
			HasPrimary: true,
		})
	}
	for _, it := range itemsResp.Items {
		if _, isEx := excluded[it.ID]; isEx {
			continue
		}
		if _, dup := seen[it.ID]; dup {
			// Enrich pinned item with real tags if it appeared in the page.
			if _, isPin := pinnedSet[it.ID]; isPin {
				for idx := range orderedItems {
					if orderedItems[idx].ID == it.ID {
						orderedItems[idx] = it
						break
					}
				}
			}
			continue
		}
		seen[it.ID] = struct{}{}
		orderedItems = append(orderedItems, it)
	}

	if len(orderedItems) == 0 {
		if len(itemsResp.Items) == 0 && len(req.Override.PinnedItems) == 0 {
			return MaterialSet{}, fmt.Errorf("媒体库 %s 为空，未找到可用条目", req.Library.Name)
		}
		return MaterialSet{}, fmt.Errorf("媒体库 %s 所有候选条目均被排除，无可用素材", req.Library.Name)
	}

	penalties := map[string]float64(nil)
	if s.storage != nil {
		penalties = s.storage.RecentPenalties(req.Library.Key)
	}

	// Score preview candidates (max_width=480) with bounded concurrency = 2 and shared pixel budget.
	previewBudget := NewPixelBudget(DefaultAggregatePixelBudget)
	scored := s.scoreCandidates(ctx, host, req, orderedItems, pinnedSet, penalties, previewBudget)
	selected := SelectBest(scored, slots)
	if len(selected) == 0 {
		return MaterialSet{}, fmt.Errorf("媒体库 %s 未能获取或解码任何可用封面素材，已跳过以保留原封面", req.Library.Name)
	}

	// Fetch full-res images for ONLY the selected items (keeping memory safe!).
	fullWidth := fullResMaxWidth(req.Resolution, req.Animated)
	fullBudget := NewPixelBudget(DefaultAggregatePixelBudget)
	images := make([]image.Image, 0, len(selected))
	altImages := make([]image.Image, 0, len(selected))
	pickedIDs := make([]string, 0, len(selected))

	for _, cand := range selected {
		if ctx.Err() != nil {
			return MaterialSet{}, ctx.Err()
		}
		var fullImg image.Image
		resp, fetchErr := host.GetMediaServerItemImage(ctx, req.Library.ServerID, cand.ItemID, pluginsdk.MediaServerItemImageQuery{
			Type:     cand.ImageType,
			Tag:      cand.Tag,
			MaxWidth: fullWidth,
		})
		if fetchErr == nil && resp != nil && len(resp.Data) > 0 {
			if decoded, decErr := fullBudget.DecodeBounded(resp.Data, DefaultMaxImagePixels, DefaultMaxImageDim, fullWidth); decErr == nil {
				fullImg = decoded
			}
		}
		if fullImg == nil {
			fullImg = cand.Preview
		}
		if fullImg == nil {
			continue
		}
		images = append(images, fullImg)
		pickedIDs = append(pickedIDs, cand.ItemID)

		// For dual-source styles (04 预告, 16 窥视), preserve exact index alignment with nil slots when absent.
		if req.DesiredAspect == "dual" {
			var altImg image.Image
			altType := "Backdrop"
			if cand.ImageType == "Backdrop" {
				altType = "Primary"
			}
			altResp, altErr := host.GetMediaServerItemImage(ctx, req.Library.ServerID, cand.ItemID, pluginsdk.MediaServerItemImageQuery{
				Type:     altType,
				Tag:      cand.AltTag,
				MaxWidth: fullWidth,
			})
			if altErr == nil && altResp != nil && len(altResp.Data) > 0 {
				if decoded, decErr := fullBudget.DecodeBounded(altResp.Data, DefaultMaxImagePixels, DefaultMaxImageDim, fullWidth); decErr == nil {
					altImg = decoded
				}
			}
			altImages = append(altImages, altImg)
		}
	}

	if len(images) == 0 {
		return MaterialSet{}, fmt.Errorf("媒体库 %s 未能解码任何可用封面素材，已跳过以保留原封面", req.Library.Name)
	}

	if s.storage != nil && len(pickedIDs) > 0 {
		s.storage.RecordPicks(req.Library.Key, pickedIDs)
	}

	return MaterialSet{
		Images:    images,
		AltImages: altImages,
		ItemIDs:   pickedIDs,
		Source:    "mediaserver",
	}, nil
}

// UploadCover validates the real raster MIME type and uploads the cover to the media server library.
func (s *Service) UploadCover(ctx context.Context, serverID, libraryID string, data []byte, contentType string) (*pluginsdk.SetMediaServerLibraryPrimaryImageResponse, error) {
	host := s.getHost()
	if host == nil {
		return nil, errors.New("宿主媒体服务器客户端未就绪")
	}
	realMIME := DetectRasterMIME(data)
	if realMIME == "" {
		return nil, errors.New("生成的封面不是有效的 JPEG/PNG/GIF/WebP 图像")
	}
	// Always send the exact real MIME matching magic bytes (Neo bridge enforces magic == Content-Type).
	_ = contentType
	return host.SetMediaServerLibraryPrimaryImage(ctx, serverID, libraryID, data, realMIME)
}

func (s *Service) scoreCandidates(
	ctx context.Context,
	host HostBridge,
	req MaterialRequest,
	items []pluginsdk.MediaServerLibraryItem,
	pinnedSet map[string]struct{},
	penalties map[string]float64,
	budget *PixelBudget,
) []ScoredCandidate {
	type workItem struct {
		idx  int
		item pluginsdk.MediaServerLibraryItem
	}
	workCh := make(chan workItem, len(items))
	for i, it := range items {
		workCh <- workItem{idx: i, item: it}
	}
	close(workCh)

	var (
		mu      sync.Mutex
		results []ScoredCandidate
		wg      sync.WaitGroup
	)
	workers := decodeConcurrency
	if len(items) < workers {
		workers = len(items)
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for wi := range workCh {
				if ctx.Err() != nil {
					return
				}
				imgType, tag := chooseImageTypeAndTag(wi.item, req.DesiredAspect, req.UsePrimary)
				resp, err := host.GetMediaServerItemImage(ctx, req.Library.ServerID, wi.item.ID, pluginsdk.MediaServerItemImageQuery{
					Type:     imgType,
					Tag:      tag,
					MaxWidth: previewFetchMaxWidth,
				})
				if (err != nil || resp == nil || len(resp.Data) == 0) && imgType == "Backdrop" && wi.item.HasPrimary {
					imgType = "Primary"
					tag = wi.item.PrimaryTag
					resp, err = host.GetMediaServerItemImage(ctx, req.Library.ServerID, wi.item.ID, pluginsdk.MediaServerItemImageQuery{
						Type:     imgType,
						Tag:      tag,
						MaxWidth: previewFetchMaxWidth,
					})
				}
				if err != nil || resp == nil || len(resp.Data) == 0 {
					continue
				}
				img, decErr := budget.DecodeBounded(resp.Data, DefaultMaxImagePixels, DefaultMaxImageDim, previewFetchMaxWidth)
				if decErr != nil || img == nil {
					continue
				}
				_, isPinned := pinnedSet[wi.item.ID]
				pen := 0.0
				if penalties != nil && !isPinned {
					pen = penalties[wi.item.ID]
				}
				altTag := wi.item.BackdropTag
				if imgType == "Backdrop" {
					altTag = wi.item.PrimaryTag
				}
				sc := ScoreCandidate(img, req.DesiredAspect, pen, isPinned)
				mu.Lock()
				results = append(results, ScoredCandidate{
					ItemID:    wi.item.ID,
					ImageType: imgType,
					Tag:       tag,
					AltTag:    altTag,
					Pinned:    isPinned,
					Score:     sc,
					Preview:   img,
				})
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return results
}

func (s *Service) loadUploadedMaterials(libraryKey string, slots int, budget *PixelBudget) []image.Image {
	paths := s.storage.ListMaterialPaths(libraryKey)
	if len(paths) == 0 {
		return nil
	}
	maxRead := slots
	if maxRead < 1 {
		maxRead = 1
	}
	if maxRead > maxUploadedImages {
		maxRead = maxUploadedImages
	}
	var out []image.Image
	for _, p := range paths {
		if len(out) >= maxRead {
			break
		}
		info, err := lstatRegularFile(s.storage.materialsDir, p)
		if err != nil || info.Size() > MaxMaterialFileBytes {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		img, err := budget.DecodeBounded(raw, DefaultMaxImagePixels, DefaultMaxImageDim, MaxRetainedImageDim)
		if err != nil {
			continue
		}
		out = append(out, img)
	}
	return out
}

func (s *Service) loadCustomDirMaterials(ctx context.Context, host HostBridge, dirPath string, slots int, budget *PixelBudget) []image.Image {
	entries, err := host.ListStorageFiles(ctx, "local", dirPath)
	if err != nil || len(entries) == 0 {
		return nil
	}
	limit := slots
	if limit < 1 {
		limit = 1
	}
	if limit > maxCustomDirImages {
		limit = maxCustomDirImages
	}
	var out []image.Image
	for _, e := range entries {
		if len(out) >= limit {
			break
		}
		if e.IsDir || !isAllowedImageExt(e.Name) {
			continue
		}
		resp, err := host.ReadStorageStream(ctx, "local", e.Path, e.PickCode, "")
		if err != nil || resp == nil {
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxMaterialFileBytes+1))
		_ = resp.Body.Close()
		if readErr != nil || int64(len(raw)) > MaxMaterialFileBytes {
			continue
		}
		img, decErr := budget.DecodeBounded(raw, DefaultMaxImagePixels, DefaultMaxImageDim, MaxRetainedImageDim)
		if decErr != nil {
			continue
		}
		out = append(out, img)
	}
	return out
}

func chooseImageTypeAndTag(item pluginsdk.MediaServerLibraryItem, desiredAspect, usePrimary string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(usePrimary)) {
	case "true":
		return "Primary", item.PrimaryTag
	case "false":
		if item.BackdropCount > 0 || item.BackdropTag != "" {
			return "Backdrop", item.BackdropTag
		}
		return "Primary", item.PrimaryTag
	default: // "auto"
		if desiredAspect == "wide" {
			if item.BackdropCount > 0 || item.BackdropTag != "" {
				return "Backdrop", item.BackdropTag
			}
			return "Primary", item.PrimaryTag
		}
		if item.HasPrimary || item.PrimaryTag != "" {
			return "Primary", item.PrimaryTag
		}
		if item.BackdropCount > 0 || item.BackdropTag != "" {
			return "Backdrop", item.BackdropTag
		}
		return "Primary", item.PrimaryTag
	}
}

func fullResMaxWidth(resolution string, animated bool) int {
	if animated {
		return 1280
	}
	switch strings.ToLower(strings.TrimSpace(resolution)) {
	case "1080p":
		return 1600
	case "480p":
		return 960
	default:
		return 1280
	}
}

func normalizeSortBy(sortBy string) string {
	switch strings.TrimSpace(sortBy) {
	case "Random", "DateCreated", "PremiereDate":
		return strings.TrimSpace(sortBy)
	default:
		return "Random"
	}
}

func normalizeImageType(t string) string {
	switch strings.TrimSpace(t) {
	case "Primary", "Backdrop", "Thumb":
		return strings.TrimSpace(t)
	default:
		return "Primary"
	}
}

func toStringSet(in []string) map[string]bool {
	if len(in) == 0 {
		return nil
	}
	m := make(map[string]bool, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			m[trimmed] = true
		}
	}
	return m
}
