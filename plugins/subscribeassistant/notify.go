package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func (p *Plugin) notifyStatus(sub *Sub, title, detail, noticeType string) {
	host := p.hostClient()
	if sub == nil || !p.config().Notify || host == nil {
		return
	}
	content := &pluginsdk.NotificationContent{
		Title:    title,
		Subtitle: sub.label(),
		Summary:  detail,
		Footer:   "订阅助手（增强版）",
		Fields: []pluginsdk.NotificationField{
			{Label: "订阅", Value: sub.label(), Short: true},
			{Label: "类型", Value: sub.Type, Short: true},
		},
	}
	if sub.Username != "" {
		content.Fields = append(content.Fields, pluginsdk.NotificationField{Label: "用户", Value: sub.Username, Short: true})
	}
	if sub.Season > 0 {
		content.Fields = append(content.Fields, pluginsdk.NotificationField{Label: "季", Value: fmt.Sprintf("S%d", sub.Season), Short: true})
	}
	if detail != "" {
		content.Blocks = append(content.Blocks, pluginsdk.NotificationBlock{Title: "说明", Text: detail, Collapsed: len(detail) > 120, MaxChars: 3000})
	}
	req := pluginsdk.NotifyMessageRequest{
		MType:        "插件",
		Title:        title,
		Text:         detail,
		Content:      content,
		NoticeType:   noticeType,
		Image:        firstNonEmpty(sub.Backdrop, sub.Poster),
		TemplateVars: map[string]any{"subscribe_id": sub.ID, "subscribe_name": sub.Name, "media_type": sub.Type, "season": sub.Season, "username": sub.Username},
	}
	if req.Text == "" {
		req.Text = content.PlainText()
	}
	if _, err := host.SendMessage(p.baseContext(), req); err != nil {
		logWarn("发送订阅助手通知失败", map[string]any{"sub_id": sub.ID, "title": title, "error": err.Error()})
	}
}

func (p *Plugin) notifyStatusByID(id int64, title, detail, noticeType string) {
	if id <= 0 || p.hostClient() == nil {
		return
	}
	sub, err := p.getSubscribe(p.baseContext(), id)
	if err != nil || sub == nil {
		return
	}
	p.notifyStatus(sub, title, detail, noticeType)
}

func (p *Plugin) notifyMaintenance(title, detail string) {
	host := p.hostClient()
	if !p.config().Notify || host == nil {
		return
	}
	content := &pluginsdk.NotificationContent{Title: title, Summary: detail, Footer: "订阅助手（增强版）"}
	if detail != "" {
		content.Blocks = append(content.Blocks, pluginsdk.NotificationBlock{Title: "说明", Text: detail, MaxChars: 3000})
	}
	req := pluginsdk.NotifyMessageRequest{MType: "插件", Title: title, Text: detail, Content: content, NoticeType: "maintenance", ForcePlain: false}
	if req.Text == "" {
		req.Text = content.PlainText()
	}
	if _, err := host.SendMessage(p.baseContext(), req); err != nil {
		logWarn("发送订阅助手维护通知失败", map[string]any{"title": title, "error": err.Error()})
	}
}

func (p *Plugin) sendCommandReply(ctx context.Context, ev pluginsdk.PluginActionEventData, text string) {
	host := p.hostClient()
	if host == nil {
		return
	}
	req := pluginsdk.NotifyMessageRequest{MType: "插件", Title: "订阅助手", Text: strings.TrimSpace(text), Channel: ev.Channel, ChatID: ev.ChatID, UserID: ev.UserID, ForcePlain: true}
	if _, err := host.SendMessage(ctx, req); err != nil {
		logWarn("发送命令回复失败", map[string]any{"error": err.Error()})
	}
}
