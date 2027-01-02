package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/config"
	"github.com/4Nest/moviepilot-neo-go-plugins/plugins/mediacovergenerator/internal/render"
)

const (
	callbackPrefix        = "mcg:"
	pluginCallbackPrefix  = "[PLUGIN]" + PluginID + "|"
	maxPendingMediaQueue  = 64
	maxPendingLibQueue    = 64
	maxMediaResolveTries  = 3
	chatPermissionDenied  = "权限不足：仅管理员可执行动态封面工坊操作。"
)

type pendingMediaEntry struct {
	req      pluginsdk.MediaExistsRequest
	readyAt  time.Time
	attempts int
}

// OnEvent handles subscribed asynchronous Neo events:
// - transfer.complete / media.scraped (per-item/per-library debounced regeneration with post-delay resolution)
// - plugin.action (/update_covers, /cover_menu — strictly admin-authorized)
// - message.action (structured inline button callbacks — strictly admin-authorized)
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
	p.enqueuePendingMedia([]pluginsdk.MediaExistsRequest{{
		MediaType:   data.MediaType,
		Title:       data.Title,
		Year:        data.Year,
		TMDBID:      data.TMDBID,
		MediaSource: data.MediaSource,
		MediaID:     data.MediaID,
		Season:      data.Season,
	}})
	return nil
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
	var reqs []pluginsdk.MediaExistsRequest
	if data.Title != "" || data.TMDBID > 0 || data.MediaID != "" {
		reqs = append(reqs, pluginsdk.MediaExistsRequest{
			MediaType:   data.MediaType,
			Title:       data.Title,
			Year:        data.Year,
			TMDBID:      data.TMDBID,
			MediaSource: data.MediaSource,
			MediaID:     data.MediaID,
			Season:      data.Season,
		})
	}
	// Always inspect items[] even when top-level metadata is populated so batch scrapes are not dropped.
	for _, it := range data.Items {
		if it.Title == "" && it.TMDBID == 0 && it.MediaID == "" {
			continue
		}
		reqs = append(reqs, pluginsdk.MediaExistsRequest{
			MediaType:   it.MediaType,
			Title:       it.Title,
			Year:        it.Year,
			TMDBID:      it.TMDBID,
			MediaSource: it.MediaSource,
			MediaID:     it.MediaID,
		})
	}
	p.enqueuePendingMedia(reqs)
	return nil
}

func mediaRequestDedupKey(req pluginsdk.MediaExistsRequest) string {
	return fmt.Sprintf("%s|%s|%d|%s|%s|%d",
		strings.ToLower(strings.TrimSpace(req.MediaType)),
		strings.ToLower(strings.TrimSpace(req.Title)),
		req.TMDBID,
		strings.TrimSpace(req.MediaID),
		strings.TrimSpace(req.Year),
		req.Season,
	)
}

func (p *Plugin) debounceDelay() time.Duration {
	cfg := p.getConfig()
	delaySec := cfg.Delay
	if delaySec < config.MinMonitorDelaySec {
		delaySec = config.MinMonitorDelaySec
	}
	return time.Duration(delaySec) * time.Second
}

func (p *Plugin) getDebounceRetryDelay() time.Duration {
	p.debounceMu.Lock()
	d := p.debounceRetryDelay
	p.debounceMu.Unlock()
	if d <= 0 {
		return defaultDebounceRetryDelay
	}
	return d
}

// enqueuePendingMedia records media identities to resolve via CheckMediaExists AFTER cfg.Delay
// (when the media server has finished indexing the newly transferred/scraped item).
func (p *Plugin) enqueuePendingMedia(reqs []pluginsdk.MediaExistsRequest) {
	if len(reqs) == 0 {
		return
	}
	now := time.Now()
	readyAt := now.Add(p.debounceDelay())

	p.debounceMu.Lock()
	defer p.debounceMu.Unlock()
	if p.pendingMedia == nil {
		p.pendingMedia = map[string]pendingMediaEntry{}
	}
	added := false
	for _, req := range reqs {
		if req.Title == "" && req.TMDBID == 0 && req.MediaID == "" {
			continue
		}
		key := mediaRequestDedupKey(req)
		if _, exists := p.pendingMedia[key]; !exists && len(p.pendingMedia) >= maxPendingMediaQueue {
			continue
		}
		p.pendingMedia[key] = pendingMediaEntry{
			req:     req,
			readyAt: readyAt,
		}
		added = true
	}
	if added {
		p.armNextDebounceTimerLocked(now)
	}
}

// scheduleDebouncedRegen records per-library independent deadlines so busy library A cannot starve library B.
func (p *Plugin) scheduleDebouncedRegen(libraryKeys []string) {
	if len(libraryKeys) == 0 {
		return
	}
	now := time.Now()
	readyAt := now.Add(p.debounceDelay())

	p.debounceMu.Lock()
	defer p.debounceMu.Unlock()
	if p.pendingLibs == nil {
		p.pendingLibs = map[string]time.Time{}
	}
	added := false
	for _, k := range libraryKeys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if _, exists := p.pendingLibs[k]; !exists && len(p.pendingLibs) >= maxPendingLibQueue {
			continue
		}
		p.pendingLibs[k] = readyAt
		added = true
	}
	if added {
		p.armNextDebounceTimerLocked(now)
	}
}

func (p *Plugin) armNextDebounceTimerLocked(now time.Time) {
	if p.debounceTimer != nil {
		p.debounceTimer.Stop()
		p.debounceTimer = nil
	}
	var earliest time.Time
	for _, entry := range p.pendingMedia {
		if earliest.IsZero() || entry.readyAt.Before(earliest) {
			earliest = entry.readyAt
		}
	}
	for _, readyAt := range p.pendingLibs {
		if earliest.IsZero() || readyAt.Before(earliest) {
			earliest = readyAt
		}
	}
	if earliest.IsZero() {
		return
	}
	wait := earliest.Sub(now)
	if wait < 10*time.Millisecond {
		wait = 10 * time.Millisecond
	}
	p.debounceTimer = time.AfterFunc(wait, p.flushDebouncedRegen)
}

func (p *Plugin) flushDebouncedRegen() {
	now := time.Now()
	var dueMedia []pendingMediaEntry
	var dueLibKeys []string

	p.debounceMu.Lock()
	p.debounceTimer = nil
	for k, entry := range p.pendingMedia {
		if !entry.readyAt.After(now) {
			dueMedia = append(dueMedia, entry)
			delete(p.pendingMedia, k)
		}
	}
	for k, readyAt := range p.pendingLibs {
		if !readyAt.After(now) {
			dueLibKeys = append(dueLibKeys, k)
			delete(p.pendingLibs, k)
		}
	}
	p.debounceMu.Unlock()

	cfg := p.getConfig()
	if !cfg.Enabled || !cfg.TransferMonitor {
		// Re-arm if any future entries remain; otherwise clear cleanly.
		p.debounceMu.Lock()
		p.pendingMedia = map[string]pendingMediaEntry{}
		p.pendingLibs = map[string]time.Time{}
		p.debounceMu.Unlock()
		return
	}

	lifeCtx := p.lifecycleContext()
	if lifeCtx.Err() != nil {
		return
	}

	// Resolve due media items post-delay via host CheckMediaExists.
	host := p.getHost()
	resolvedSet := make(map[string]struct{}, len(dueLibKeys))
	for _, k := range dueLibKeys {
		resolvedSet[k] = struct{}{}
	}
	var retryMedia []pendingMediaEntry
	if host != nil && len(dueMedia) > 0 {
		for _, entry := range dueMedia {
			keys, err := p.resolveMediaLocations(lifeCtx, host, entry.req)
			if err == nil && len(keys) > 0 {
				for _, k := range keys {
					resolvedSet[k] = struct{}{}
				}
				continue
			}
			// Transient error or media server hasn't finished indexing yet: retry up to maxMediaResolveTries.
			if entry.attempts+1 < maxMediaResolveTries && lifeCtx.Err() == nil {
				entry.attempts++
				entry.readyAt = time.Now().Add(p.getDebounceRetryDelay())
				retryMedia = append(retryMedia, entry)
			}
		}
	}

	finalKeys := make([]string, 0, len(resolvedSet))
	for k := range resolvedSet {
		finalKeys = append(finalKeys, k)
	}

	var requeueLibs []string
	if len(finalKeys) > 0 {
		_, err := p.StartGenerateJob("event:monitor", finalKeys, false)
		if errors.Is(err, errJobBusy) {
			// Task slot occupied: retain affected libraries and re-arm timer instead of dropping them!
			requeueLibs = finalKeys
		}
	}

	retryDelay := p.getDebounceRetryDelay()

	p.debounceMu.Lock()
	defer p.debounceMu.Unlock()
	if lifeCtx.Err() != nil {
		return
	}
	retryAt := time.Now().Add(retryDelay)
	for _, entry := range retryMedia {
		k := mediaRequestDedupKey(entry.req)
		if _, exists := p.pendingMedia[k]; !exists && len(p.pendingMedia) < maxPendingMediaQueue {
			p.pendingMedia[k] = entry
		}
	}
	for _, libKey := range requeueLibs {
		if _, exists := p.pendingLibs[libKey]; !exists && len(p.pendingLibs) < maxPendingLibQueue {
			p.pendingLibs[libKey] = retryAt
		}
	}
	p.armNextDebounceTimerLocked(time.Now())
}

func (p *Plugin) resolveMediaLocations(ctx context.Context, host interface {
	CheckMediaExists(ctx context.Context, req pluginsdk.MediaExistsRequest) (*pluginsdk.MediaExistsResponse, error)
}, req pluginsdk.MediaExistsRequest) ([]string, error) {
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := host.CheckMediaExists(qctx, req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, nil
	}
	var keys []string
	seen := map[string]struct{}{}
	add := func(serverID, libID string) {
		serverID = strings.TrimSpace(serverID)
		libID = strings.TrimSpace(libID)
		if serverID == "" || libID == "" {
			return
		}
		k := config.LibraryKey(serverID, libID)
		if _, dup := seen[k]; !dup {
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	for _, loc := range resp.Locations {
		for _, libID := range loc.LibraryIDs {
			add(loc.ServerID, libID)
		}
	}
	if len(keys) == 0 && resp.ServerID != "" {
		for _, libID := range resp.LibraryIDs {
			add(resp.ServerID, libID)
		}
	}
	return keys, nil
}

// isAuthorizedChatAdmin verifies via the host that a chat/event caller holds administrator privileges.
// Fail-closed: missing identity, unknown channel, unsupported host capability, or host error returns false.
func (p *Plugin) isAuthorizedChatAdmin(ctx context.Context, channel, source, userID, username string) bool {
	host := p.getHost()
	if host == nil {
		return false
	}
	uid := strings.TrimSpace(userID)
	uname := strings.TrimSpace(username)
	if uid == "" && uname == "" {
		return false
	}

	ch := strings.ToLower(strings.TrimSpace(channel))
	src := strings.ToLower(strings.TrimSpace(source))

	switch {
	case ch == "telegram" || (ch == "" && src == "telegram"):
		checker, ok := host.(tgApproverBridge)
		if !ok {
			return false
		}
		qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		authorized, err := checker.CheckTGApprover(qctx, pluginsdk.CheckTGApproverRequest{
			UserID:   uid,
			Username: uname,
			Source:   strings.TrimSpace(source),
		})
		return err == nil && authorized

	case ch == "web":
		lister, ok := host.(mpUserListBridge)
		if !ok {
			return false
		}
		qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		users, err := lister.ListMPUsers(qctx)
		if err != nil {
			return false
		}
		for _, u := range users {
			if !u.IsSuperuser || !u.IsActive {
				continue
			}
			name := strings.TrimSpace(u.Name)
			if name == "" {
				continue
			}
			if (uname != "" && strings.EqualFold(name, uname)) || (uid != "" && strings.EqualFold(name, uid)) {
				return true
			}
		}
		return false

	default:
		// Any other channel without a host-verified admin check fails closed.
		return false
	}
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
	if action != "update_covers" && action != "cover_menu" {
		return nil
	}

	source := stringField(payload, "source")
	if !p.isAuthorizedChatAdmin(ctx, data.Channel, source, data.UserID, data.Username) {
		pluginsdk.LogWarn("拦截未授权的动态封面工坊命令", map[string]any{
			"action":   action,
			"channel":  data.Channel,
			"userid":   data.UserID,
			"username": data.Username,
		})
		if p.allowUnauthReply(data.Channel, data.ChatID, data.UserID) {
			p.replyChat(ctx, data.Channel, data.ChatID, data.UserID, "", "动态封面工坊", chatPermissionDenied, nil)
		}
		return nil
	}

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

// extractBoundCallback parses structured callback_data only (never plain text/data)
// and enforces plugin binding when a plugin_id or [PLUGIN]<id>| prefix is present.
func extractBoundCallback(payload map[string]any) (string, bool) {
	if pid := stringField(payload, "plugin_id"); pid != "" && !strings.EqualFold(pid, PluginID) {
		return "", false
	}
	raw := strings.TrimSpace(stringField(payload, "callback_data"))
	if raw == "" {
		return "", false
	}
	if strings.HasPrefix(raw, "[PLUGIN]") {
		rest := strings.TrimPrefix(raw, "[PLUGIN]")
		sep := strings.IndexByte(rest, '|')
		if sep <= 0 {
			return "", false
		}
		targetPlugin := strings.TrimSpace(rest[:sep])
		if !strings.EqualFold(targetPlugin, PluginID) {
			return "", false
		}
		raw = strings.TrimSpace(rest[sep+1:])
	}
	if !strings.HasPrefix(raw, callbackPrefix) {
		return "", false
	}
	return strings.TrimPrefix(raw, callbackPrefix), true
}

func (p *Plugin) handleMessageAction(ctx context.Context, payload map[string]any) error {
	cmd, ok := extractBoundCallback(payload)
	if !ok {
		return nil
	}

	channel := stringField(payload, "channel")
	source := stringField(payload, "source")
	chatID := firstNonEmpty(stringField(payload, "original_chat_id"), stringField(payload, "chat_id"))
	userID := stringField(payload, "userid", "user_id")
	username := stringField(payload, "username", "user")
	messageID := firstNonEmpty(stringField(payload, "original_message_id"), stringField(payload, "message_id"))

	if !p.isAuthorizedChatAdmin(ctx, channel, source, userID, username) {
		pluginsdk.LogWarn("拦截未授权的动态封面工坊回调", map[string]any{
			"cmd":      cmd,
			"channel":  channel,
			"source":   source,
			"userid":   userID,
			"username": username,
		})
		if p.allowUnauthReply(firstNonEmpty(channel, source), chatID, userID) {
			p.replyChat(ctx, firstNonEmpty(channel, source), chatID, userID, "", "动态封面工坊", chatPermissionDenied, nil)
		}
		return nil
	}

	replyChannel := firstNonEmpty(channel, source)
	switch {
	case cmd == "menu" || cmd == "menu:1":
		p.sendInteractiveMenuPage(ctx, replyChannel, chatID, userID, messageID, 1)
	case cmd == "menu:2":
		p.sendInteractiveMenuPage(ctx, replyChannel, chatID, userID, messageID, 2)
	case cmd == "update_all":
		_, err := p.StartGenerateJob("menu:update_all", nil, false)
		text := "已启动全部媒体库封面生成任务。"
		if err != nil {
			text = "启动失败：" + err.Error()
		}
		p.replyChat(ctx, replyChannel, chatID, userID, messageID, "动态封面工坊", text, menuBackButtons())
	case cmd == "rotate":
		rotated, _, err := p.RotateStyles(ctx, nil, nil, true)
		text := fmt.Sprintf("已轮换 %d 个媒体库风格并开始重新生成封面。", len(rotated))
		if err != nil {
			text = "轮换失败：" + err.Error()
		}
		p.replyChat(ctx, replyChannel, chatID, userID, messageID, "动态封面工坊", text, menuBackButtons())
	case cmd == "status":
		st := p.TaskSnapshot()
		cfg := p.getConfig()
		spec, _ := render.LookupStyle(cfg.CoverStyle)
		text := fmt.Sprintf("默认风格：%02d %s (%s)\n任务状态：%s", spec.Number, spec.Name, cfg.CoverStyleVariant, firstNonEmpty(st.Message, "空闲"))
		p.replyChat(ctx, replyChannel, chatID, userID, messageID, "动态封面工坊 · 状态", text, menuBackButtons())
	case strings.HasPrefix(cmd, "style:"):
		rawNum := strings.TrimPrefix(cmd, "style:")
		updated, err := p.mutateConfig(ctx, func(cfg *config.Config) error {
			defAnim := cfg.CoverStyleVariant == "animated"
			norm, baseID, anim, valid := config.ParseStyleID(rawNum, defAnim)
			if !valid {
				return fmt.Errorf("无效风格编号: %s", rawNum)
			}
			cfg.CoverStyle = norm
			cfg.CoverStyleBase = baseID
			if anim {
				cfg.CoverStyleVariant = "animated"
			} else {
				cfg.CoverStyleVariant = "static"
			}
			return nil
		})
		if err != nil {
			p.replyChat(ctx, replyChannel, chatID, userID, messageID, "动态封面工坊", "风格保存失败："+err.Error(), menuBackButtons())
			return err
		}
		spec, _ := render.LookupStyle(updated.CoverStyle)
		p.replyChat(ctx, replyChannel, chatID, userID, messageID, "动态封面工坊", fmt.Sprintf("全局默认风格已切换为：%02d %s（%s）", spec.Number, spec.Name, updated.CoverStyleVariant), menuBackButtons())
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
			{Text: "一键生成全部封面", CallbackData: pluginCallbackPrefix + callbackPrefix + "update_all"},
			{Text: "轮换风格并生成", CallbackData: pluginCallbackPrefix + callbackPrefix + "rotate"},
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
				CallbackData: fmt.Sprintf("%s%sstyle:%d", pluginCallbackPrefix, callbackPrefix, s.Number),
			})
		}
		buttons = append(buttons, row)
	}

	navRow := make([]pluginsdk.NotifyButton, 0, 3)
	if page > 1 {
		navRow = append(navRow, pluginsdk.NotifyButton{
			Text:         "⬅️ 上一页 01–08",
			CallbackData: fmt.Sprintf("%s%smenu:%d", pluginCallbackPrefix, callbackPrefix, page-1),
		})
	}
	if page < totalPages {
		navRow = append(navRow, pluginsdk.NotifyButton{
			Text:         "下一页 09–16 ➡️",
			CallbackData: fmt.Sprintf("%s%smenu:%d", pluginCallbackPrefix, callbackPrefix, page+1),
		})
	}
	navRow = append(navRow, pluginsdk.NotifyButton{
		Text:         "查看运行状态",
		CallbackData: pluginCallbackPrefix + callbackPrefix + "status",
	})
	buttons = append(buttons, navRow)

	p.replyChat(ctx, channel, chatID, userID, messageID, "动态封面工坊", text, buttons)
}

const (
	unauthReplyCooldown   = 60 * time.Second
	maxUnauthReplyEntries = 256
)

func (p *Plugin) allowUnauthReply(channel, chatID, userID string) bool {
	key := strings.ToLower(strings.TrimSpace(channel)) + "|" + firstNonEmpty(chatID, userID)
	now := time.Now()

	p.unauthReplyMu.Lock()
	defer p.unauthReplyMu.Unlock()
	if p.unauthReplyLast == nil {
		p.unauthReplyLast = map[string]time.Time{}
	}
	if last, ok := p.unauthReplyLast[key]; ok && now.Sub(last) < unauthReplyCooldown {
		return false
	}
	if len(p.unauthReplyLast) >= maxUnauthReplyEntries {
		for k, ts := range p.unauthReplyLast {
			if now.Sub(ts) >= unauthReplyCooldown {
				delete(p.unauthReplyLast, k)
			}
		}
		if len(p.unauthReplyLast) >= maxUnauthReplyEntries {
			p.unauthReplyLast = map[string]time.Time{}
		}
	}
	p.unauthReplyLast[key] = now
	return true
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
		{{Text: "返回菜单", CallbackData: pluginCallbackPrefix + callbackPrefix + "menu"}},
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
