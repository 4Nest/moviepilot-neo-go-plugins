package media

import (
	"context"
	"net/http"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

// HostBridge abstracts the subset of pluginsdk.HostClient methods used by MediaCoverGenerator
// so both media services and plugin runtime can be thoroughly tested with mocks.
type HostBridge interface {
	ListMediaServers(ctx context.Context) ([]pluginsdk.MediaServerSummary, error)
	ListMediaServerLibraries(ctx context.Context, server string) ([]pluginsdk.MediaServerLibrary, error)
	ListMediaServerLibraryItems(ctx context.Context, server, libraryID string, query pluginsdk.MediaServerLibraryItemsQuery) (*pluginsdk.MediaServerLibraryItemsResponse, error)
	GetMediaServerItemImage(ctx context.Context, server, itemID string, query pluginsdk.MediaServerItemImageQuery) (*pluginsdk.MediaServerItemImageResponse, error)
	SetMediaServerLibraryPrimaryImage(ctx context.Context, server, libraryID string, data []byte, contentType string) (*pluginsdk.SetMediaServerLibraryPrimaryImageResponse, error)
	CheckMediaExists(ctx context.Context, req pluginsdk.MediaExistsRequest) (*pluginsdk.MediaExistsResponse, error)
	ListStorageFiles(ctx context.Context, storage, dirPath string) ([]pluginsdk.StorageEntry, error)
	ReadStorageStream(ctx context.Context, storage, filePath, pickCode, rangeHeader string) (*http.Response, error)
	ConfigSave(ctx context.Context, cfg map[string]any) error
	KVGet(ctx context.Context, key string, dst any) (bool, error)
	KVSet(ctx context.Context, key string, value any) error
	SendMessage(ctx context.Context, req pluginsdk.NotifyMessageRequest) (*pluginsdk.NotifySendResponse, error)
	EditMessage(ctx context.Context, req pluginsdk.NotifyMessageRequest) error
}

// Compile-time check that *pluginsdk.HostClient satisfies HostBridge.
var _ HostBridge = (*pluginsdk.HostClient)(nil)
