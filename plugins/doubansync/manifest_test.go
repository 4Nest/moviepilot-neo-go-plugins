package main

import (
	"testing"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func TestManifestValid(t *testing.T) {
	m, err := pluginsdk.LoadManifestFile("manifest.yaml")
	if err != nil || m == nil {
		t.Fatalf("解析 manifest 失败: %v", err)
	}
	if m.ID != "DoubanSync" || m.Binary != "doubansync" {
		t.Fatalf("manifest 标识异常: %+v", m)
	}
	if m.UI.IframeEntry != "ui/index.html" || m.UI.Mode != pluginsdk.RenderModeHybrid {
		t.Fatalf("UI 配置异常: %+v", m.UI)
	}
	if len(m.Commands) != 1 || m.Commands[0].Cmd != "/douban_sync" || m.Commands[0].Action != "douban_sync" {
		t.Fatalf("远程命令声明异常: %+v", m.Commands)
	}
	foundEvent := false
	for _, ev := range m.Events {
		if ev == pluginsdk.EventPluginAction {
			foundEvent = true
		}
	}
	if !foundEvent {
		t.Fatalf("缺少 plugin.action 事件声明: %+v", m.Events)
	}
}
