package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/render"
)

const callbackPrefix = "mcg:"

// OnEvent handles subscribed asynchronous Neo events:
// - transfer.complete / media.scraped (sliding-window debounced per-library regeneration)
// - plugin.action (/update_covers, /cover_menu)
// - message.action (interactive menu inline button callbacks)
func (p *Plugin) OnEvent(ctx context.Context, ev pluginsdk.PluginEvent) error {
	switch ev.Type {
	case pluginsdk.EventTransferComplete:
		return p.handleTransferComplete(ctx, ev.Payload)
	case pluginsdk.EventMediaScraped:
		return p.handleMediaScraped(ctx, ev.Payload)
	case pluginsdk.EventPluginAction:
		return p.handlePluginAction(ctx, ev.Payload)
	case pluginsdk.EventMessageAction:
		return p.handleMessageAction(ctx, ev.Payload)
	default:
		return nil
	}
}

func (p *Plugin) handleTransferComplete(ctx context.Context, payload map[string]any) error {
	cfg := p.getConfig()
	if !cfg.Enabled || !cfg.TransferMonitor {
		return nil
	}
	var data pluginsdk.TransferCompleteEventData
	if err := decodeMapToStruct(payload, &data); err != nil {
		return nil
	}
	if !data.Success {
		return nil
	}
	return p.enqueueAffectedLibraries(ctx, pluginsdk.MediaExistsRequest{
		MediaType:   data.MediaType,
		Title:       data.Title,
		Year:        data.Year,
		TMDBID:      data.TMDBID,
		MediaSource: data.MediaSource,
		MediaID:     data.MediaID,
		Season:      data.Season,
	})
}

func (p *Plugin) handleMediaScraped(ctx context.Context, payload map[string]any) error {
	cfg := p.getConfig()
	if !cfg.Enabled || !cfg.TransferMonitor {
		return nil
	}
	var data pluginsdk.MediaScrapedEventData
	if err := decodeMapToStruct(payload, &data); err != nil {
		return nil
	}
	if data.Title != "" || data.TMDBID > 0 || data.MediaID != "" {
		return p.enqueueAffectedLibraries(ctx, pluginsdk.MediaExistsRequest{
			MediaType:   data.MediaType,
			Title:       data.Title,
			Year:        data.Year,
			TMDBID:      data.TMDBID,
			MediaSource: data.MediaSource,
			MediaID:     data.MediaID,
			Season:      data.Season,
		})
	}
	for _, it := range data.Items {
		_ = p.enqueueAffectedLibraries(ctx, pluginsdk.MediaExistsRequest{
			MediaType:   it.MediaType,
			Title:       it.Title,
			Year:        it.Year,
			TMDBID:      it.TMDBID,
			MediaSource: it.MediaSource,
			MediaID:     it.MediaID,
		})
	}
	return nil
}

func (p *Plugin) enqueueAffectedLibraries(ctx context.Context, req pluginsdk.MediaExistsRequest) error {
	host := p.getHost()
	if host == nil {
		return nil
	}
	if req.Title == "" && req.TMDBID == 0 && req.MediaID == "" {
		return nil
	}

	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := host.CheckMediaExists(qctx, req)
	if err != nil || resp == nil {
		return nil
	}

	var keys []string
	for _, loc := range resp.Locations {
		for _, libID := range loc.LibraryIDs {
			if loc.ServerID != "" && libID != "" {
				keys = append(keys, config.LibraryKey(loc.ServerID, libID))
			}
		}
	}
	if len(keys) == 0 && resp.ServerID != "" {
		for _, libID := range resp.LibraryIDs {
			if libID != "" {
				keys = append(keys, config.LibraryKey(resp.ServerID, libID))
			}
		}
	}
	if len(keys) == 0 {
		return nil
	}
	p.scheduleDebouncedRegen(keys)
	return nil
}

// scheduleDebouncedRegen applies a sliding-window debounce (cfg.Delay, min 5s) before regenerating affected libraries.
func (p *Plugin) scheduleDebouncedRegen(libraryKeys []string) {
	cfg := p.getConfig()
	delaySec := cfg.Delay
	if delaySec < config.MinMonitorDelaySec {
		delaySec = config.MinMonitorDelaySec
	}
	delay := time.Duration(delaySec) * time.Second

	p.debounceMu.Lock()
	defer p.debounceMu.Unlock()
	if p.pendingLibs == nil {
		p.pendingLibs = map[string]struct{}{}
	}
	for _, k := range libraryKeys {
		if len(p.pendingLibs) >= 64 {
			break
		}
		p.pendingLibs[k] = struct{}{}
	}
	if p.debounceTimer != nil {
		p.debounceTimer.Stop()
	}
	p.debounceTimer = time.AfterFunc(delay, p.flushDebouncedRegen)
}

func (p *Plugin) flushDebouncedRegen() {
	p.debounceMu.Lock()
	if len(p.pendingLibs) == 0 {
		p.debounceMu.Unlock()
		return
	}
	keys := make([]string, 0, len(p.pendingLibs))
	for k := range p.pendingLibs {
		keys = append(keys, k)
	}
	p.pendingLibs = map[string]struct{}{}
	p.debounceTimer = nil
	p.debounceMu.Unlock()

	if !p.getConfig().Enabled {
		return
	}
	_, _ = p.StartGenerateJob("event:monitor", keys, false)
}

func (p *Plugin) handlePluginAction(ctx context.Context, payload map[string]any) error {
	var data pluginsdk.PluginActionEventData
	if err := decodeMapToStruct(payload, &data); err != nil {
		return nil
	}
	if data.PluginID != "" && !strings.EqualFold(data.PluginID, PluginID) {
		return nil
	}
	action := strings.ToLower(strings.TrimPrefix(firstNonEmpty(data.Action, data.Command), "/"))
	switch action {
	case "update_covers":
		var targets []string
		if args := strings.TrimSpace(data.Args); args != "" {
			targets = []string{args}
		}
		st, err := p.StartGenerateJob("cmd:update_covers", targets, false)
		msg := "已开始生成媒体库封面，请稍候查看结果。"
		if err != nil {
			msg = "触发失败：" + err.Error()
		} else if len(targets) > 0 {
			msg = fmt.Sprintf("已开始为 %s 生成封面（任务 %s）。", strings.Join(targets, ", "), st.JobID)
		}
		p.replyChat(ctx, data.Channel, data.ChatID, data.UserID, "", "动态封面工坊", msg, nil)
	case "cover_menu":
		p.sendInteractiveMenu(ctx, data.Channel, data.ChatID, data.UserID, "")
	}
	return nil
}

func (p *Plugin) handleMessageAction(ctx context.Context, payload map[string]any) error {
	cb := strings.TrimSpace(stringField(payload, "callback_data", "text", "data"))
	if !strings.HasPrefix(cb, callbackPrefix) {
		return nil
	}
	channel := stringField(payload, "channel", "source")
	chatID := stringField(payload, "chat_id")
	userID := stringField(payload, "userid", "user_id")
	messageID := stringField(payload, "message_id")

	cmd := strings.TrimPrefix(cb, callbackPrefix)
	switch {
	case cmd == "menu" || cmd == "menu:1":
		p.sendInteractiveMenuPage(ctx, channel, chatID, userID, messageID, 1)
	case cmd == "menu:2":
		p.sendInteractiveMenuPage(ctx, channel, chatID, userID, messageID, 2)
	case cmd == "update_all":
		_, err := p.StartGenerateJob("menu:update_all", nil, false)
		text := "已启动全部媒体库封面生成任务。"
		if err != nil {
			text = "启动失败：" + err.Error()
		}
		p.replyChat(ctx, channel, chatID, userID, messageID, "动态封面工坊", text, menuBackButtons())
	case cmd == "rotate":
		rotated, _, err := p.RotateStyles(ctx, nil, nil, true)
		text := fmt.Sprintf("已轮换 %d 个媒体库风格并开始重新生成封面。", len(rotated))
		if err != nil {
			text = "轮换失败：" + err.Error()
		}
		p.replyChat(ctx, channel, chatID, userID, messageID, "动态封面工坊", text, menuBackButtons())
	case cmd == "status":
		st := p.TaskSnapshot()
		cfg := p.getConfig()
		spec, _ := render.LookupStyle(cfg.CoverStyle)
		text := fmt.Sprintf("默认风格：%02d %s (%s)\n任务状态：%s", spec.Number, spec.Name, cfg.CoverStyleVariant, firstNonEmpty(st.Message, "空闲"))
		p.replyChat(ctx, channel, chatID, userID, messageID, "动态封面工坊 · 状态", text, menuBackButtons())
	case strings.HasPrefix(cmd, "style:"):
		rawNum := strings.TrimPrefix(cmd, "style:")
		cfg := p.getConfig()
		defAnim := cfg.CoverStyleVariant == "animated"
		norm, baseID, anim, ok := config.ParseStyleID(rawNum, defAnim)
		if ok {
			cfg.CoverStyle = norm
			cfg.CoverStyleBase = baseID
			if anim {
				cfg.CoverStyleVariant = "animated"
			} else {
				cfg.CoverStyleVariant = "static"
			}
			_ = p.saveConfig(ctx, cfg)
			spec, _ := render.LookupStyle(norm)
			p.replyChat(ctx, channel, chatID, userID, messageID, "动态封面工坊", fmt.Sprintf("全局默认风格已切换为：%02d %s（%s）", spec.Number, spec.Name, cfg.CoverStyleVariant), menuBackButtons())
		}
	}
	return nil
}

func (p *Plugin) sendInteractiveMenu(ctx context.Context, channel, chatID, userID, messageID string) {
	p.sendInteractiveMenuPage(ctx, channel, chatID, userID, messageID, 1)
}

func (p *Plugin) sendInteractiveMenuPage(ctx context.Context, channel, chatID, userID, messageID string, page int) {
	const pageSize = 8
	catalog := render.Catalog()
	totalPages := (len(catalog) + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if page < 1 {
		page = 1
	} else if page > totalPages {
		page = totalPages
	}

	start := (page - 1) * pageSize
	end := start + pageSize
	if end > len(catalog) {
		end = len(catalog)
	}
	pageStyles := catalog[start:end]

	cfg := p.getConfig()
	spec, _ := render.LookupStyle(cfg.CoverStyle)
	rangeLabel := fmt.Sprintf("%02d–%02d", start+1, end)
	text := fmt.Sprintf("当前默认风格：%02d %s (%s)\n风格列表：第 %d/%d 页（%s）\n请选择操作或快速切换风格：",
		spec.Number, spec.Name, cfg.CoverStyleVariant, page, totalPages, rangeLabel)

	buttons := [][]pluginsdk.NotifyButton{
		{
			{Text: "一键生成全部封面", CallbackData: callbackPrefix + "update_all"},
			{Text: "轮换风格并生成", CallbackData: callbackPrefix + "rotate"},
		},
	}
	for i := 0; i < len(pageStyles); i += 4 {
		rowEnd := i + 4
		if rowEnd > len(pageStyles) {
			rowEnd = len(pageStyles)
		}
		row := make([]pluginsdk.NotifyButton, 0, rowEnd-i)
		for _, s := range pageStyles[i:rowEnd] {
			row = append(row, pluginsdk.NotifyButton{
				Text:         fmt.Sprintf("%02d %s", s.Number, s.Name),
				CallbackData: fmt.Sprintf("%sstyle:%d", callbackPrefix, s.Number),
			})
		}
		buttons = append(buttons, row)
	}

	navRow := make([]pluginsdk.NotifyButton, 0, 3)
	if page > 1 {
		navRow = append(navRow, pluginsdk.NotifyButton{
			Text:         "⬅️ 上一页 01–08",
			CallbackData: fmt.Sprintf("%smenu:%d", callbackPrefix, page-1),
		})
	}
	if page < totalPages {
		navRow = append(navRow, pluginsdk.NotifyButton{
			Text:         "下一页 09–16 ➡️",
			CallbackData: fmt.Sprintf("%smenu:%d", callbackPrefix, page+1),
		})
	}
	navRow = append(navRow, pluginsdk.NotifyButton{
		Text:         "查看运行状态",
		CallbackData: callbackPrefix + "status",
	})
	buttons = append(buttons, navRow)

	p.replyChat(ctx, channel, chatID, userID, messageID, "动态封面工坊", text, buttons)
}

func (p *Plugin) replyChat(ctx context.Context, channel, chatID, userID, messageID, title, text string, buttons [][]pluginsdk.NotifyButton) {
	host := p.getHost()
	if host == nil {
		return
	}
	req := pluginsdk.NotifyMessageRequest{
		Channel:   channel,
		MType:     "Plugin",
		Title:     title,
		Text:      text,
		ChatID:    chatID,
		UserID:    userID,
		MessageID: messageID,
		Buttons:   buttons,
	}
	if messageID != "" {
		if err := host.EditMessage(ctx, req); err == nil {
			return
		}
	}
	_, _ = host.SendMessage(ctx, req)
}

func menuBackButtons() [][]pluginsdk.NotifyButton {
	return [][]pluginsdk.NotifyButton{
		{{Text: "返回菜单", CallbackData: callbackPrefix + "menu"}},
	}
}

func decodeMapToStruct(m map[string]any, dst any) error {
	if len(m) == 0 {
		return nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

func stringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}
