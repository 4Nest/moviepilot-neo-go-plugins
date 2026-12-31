package main

import (
	"encoding/json"
	"testing"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func TestAddTorrentCompatRequestCarriesSkipSystemTags(t *testing.T) {
	req := addTorrentCompatRequest{
		AddTorrentRequest: pluginsdk.AddTorrentRequest{
			Downloader:    "qb",
			TorrentBase64: "dGVzdC10b3JyZW50",
			Tags:          []string{"brush-task"},
		},
		SkipSystemTags: true,
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("编码兼容加种请求失败: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("解析兼容加种请求失败: %v", err)
	}
	if fields["skip_system_tags"] != true {
		t.Fatalf("兼容加种请求未携带 skip_system_tags: %s", string(raw))
	}
	if fields["downloader"] != "qb" || fields["torrent_base64"] != "dGVzdC10b3JyZW50" {
		t.Fatalf("兼容加种请求缺少基础字段: %s", string(raw))
	}
}
