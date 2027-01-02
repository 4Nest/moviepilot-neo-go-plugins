package main

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

var reHistorySeason = regexp.MustCompile(`(?i)^(?:(?:season[\s._:-]*|s\s*)?(\d+)|第\s*(\d+)\s*季)$`)

func cleanupScene(sub *Sub) string {
	if sub == nil {
		return "normal"
	}
	if sub.isFullBestVersion() {
		return "best_version"
	}
	if sub.isEpisodeBestVersion() {
		return "best_version_episode"
	}
	return "normal"
}

func (c Config) cleanupSceneEnabled(scene string) bool {
	for _, s := range c.CleanupScenes {
		if s == scene {
			return true
		}
	}
	return false
}

func (p *Plugin) cleanupBeforeDownload(ctx context.Context, sub *Sub, episodes []int, title string) {
	cfg := p.config()
	if sub == nil || !cfg.cleanupEnabled() {
		return
	}
	scene := cleanupScene(sub)
	if !cfg.cleanupTypeMatch(sub.isMovie()) || !cfg.cleanupSceneEnabled(scene) {
		return
	}
	if sub.isTV() && scene == "best_version" {
		target := sub.targetEpisodes()
		if len(episodes) == 0 || len(target) == 0 || !setContainsAll(episodes, target) {
			p.notifyStatus(sub, "订阅清理已跳过", "本次资源未覆盖全集目标范围，为避免误清未执行", "cleanup")
			return
		}
	}
	if sub.isTV() && scene != "best_version" {
		if len(episodes) == 0 {
			episodes = sub.targetEpisodes()
		}
		if len(episodes) == 0 {
			return
		}
	}
	host := p.hostClient()
	if host == nil {
		return
	}
	page, err := host.ListTransferHistory(ctx, pluginsdk.ListTransferHistoryRequest{MediaSource: sub.MediaSource, MediaID: sub.MediaID, Type: sub.Type, Count: 200})
	if err != nil || page == nil {
		if err != nil {
			logWarn("订阅清理查询整理历史失败", map[string]any{"sub_id": sub.ID, "error": err.Error()})
		}
		return
	}
	targetSet := map[int]bool{}
	for _, ep := range episodes {
		targetSet[ep] = true
	}
	var matched []pluginsdk.TransferHistoryEntry
	for _, h := range page.Items {
		if !historyMatchesMedia(h, sub) {
			continue
		}
		if sub.isTV() {
			if !historySeasonMatches(h, sub.Season) {
				continue
			}
			if scene == "best_version" {
				matched = append(matched, h)
				continue
			}
			eps := parseEpisodesFromString(h.Episode + " " + h.Title)
			hit := false
			for _, ep := range eps {
				if targetSet[ep] {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		matched = append(matched, h)
	}
	if len(matched) == 0 {
		return
	}
	var refs []StoragePathRef
	deleted := 0
	for _, h := range matched {
		if strings.TrimSpace(h.DestPath) != "" {
			storage := strings.TrimSpace(h.DestStorage)
			if storage == "" {
				storage = "local"
			}
			refs = append(refs, StoragePathRef{Storage: storage, Path: h.DestPath})
		}
		res, derr := host.DeleteTransferHistory(ctx, pluginsdk.DeleteTransferHistoryRequest{ID: h.ID, DeleteSrc: true, DeleteDest: false, DeleteSTRM: false})
		if derr != nil {
			logWarn("订阅清理删除旧整理记录失败", map[string]any{"sub_id": sub.ID, "history_id": h.ID, "error": derr.Error()})
			continue
		}
		if res != nil && res.Success {
			deleted++
		}
	}
	if len(refs) > 0 {
		key := fmt.Sprintf("cleanup:%d:%d", sub.ID, time.Now().UnixNano())
		p.updateState(func(st *State) {
			st.CleanupHistories[key] = &CleanupTask{MediaSource: sub.MediaSource, MediaID: sub.MediaID, TMDBID: sub.tmdbID(), Scene: scene, Title: sub.Name, Type: sub.Type, Season: strconv.Itoa(sub.Season), Episodes: append([]int(nil), episodes...), DestFiles: refs, CreatedAt: nowFloat(), ExpiresAt: nowFloat() + 36*3600}
		})
	}
	p.notifyStatus(sub, fmt.Sprintf("订阅清理完成：清理 %d 条旧整理记录", deleted), fmt.Sprintf("共命中 %d 条旧记录，等待新资源整理时清理旧目标文件", len(matched)), "cleanup")
}

func historyMatchesMedia(h pluginsdk.TransferHistoryEntry, sub *Sub) bool {
	if !strings.EqualFold(strings.TrimSpace(h.MediaSource), strings.TrimSpace(sub.MediaSource)) {
		return false
	}
	if strings.TrimSpace(h.MediaID) != strings.TrimSpace(sub.MediaID) {
		if h.TMDBID == 0 || h.TMDBID != sub.tmdbID() {
			return false
		}
	}
	return true
}

func parseHistorySeason(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	m := reHistorySeason.FindStringSubmatch(s)
	if len(m) < 3 {
		return 0, false
	}
	numStr := m[1]
	if numStr == "" {
		numStr = m[2]
	}
	n, err := strconv.Atoi(numStr)
	if err != nil {
		return 0, false
	}
	return n, true
}

func historySeasonMatches(h pluginsdk.TransferHistoryEntry, season int) bool {
	n, ok := parseHistorySeason(h.Season)
	if !ok {
		return false
	}
	return n == season
}

func setContainsAll(haystack, needle []int) bool {
	set := map[int]bool{}
	for _, v := range haystack {
		set[v] = true
	}
	for _, v := range needle {
		if !set[v] {
			return false
		}
	}
	return true
}

// OnTransferIntercept 在新资源实际整理前清理订阅清理任务记录的旧目标文件。
func (p *Plugin) OnTransferIntercept(ctx context.Context, req pluginsdk.TransferInterceptRequest) (pluginsdk.TransferInterceptResponse, error) {
	cfg := p.config()
	if !cfg.Enabled || !cfg.cleanupEnabled() {
		return pluginsdk.TransferInterceptResponse{}, nil
	}
	now := nowFloat()
	type matchedCleanupTask struct {
		key  string
		task *CleanupTask
	}
	var expiredKeys []string
	var tasks []matchedCleanupTask
	p.readState(func(st *State) {
		for k, t := range st.CleanupHistories {
			if t == nil {
				expiredKeys = append(expiredKeys, k)
				continue
			}
			if t.ExpiresAt > 0 && t.ExpiresAt < now {
				expiredKeys = append(expiredKeys, k)
				continue
			}
			// 破坏性删除仅允许基于精确 TMDBID 匹配，禁止退化到按标题匹配。
			if t.TMDBID > 0 && req.TMDBID > 0 && t.TMDBID == req.TMDBID &&
				(req.MediaType == "" || strings.EqualFold(t.Type, req.MediaType)) {
				cp := *t
				cp.DestFiles = append([]StoragePathRef(nil), t.DestFiles...)
				cp.Episodes = append([]int(nil), t.Episodes...)
				tasks = append(tasks, matchedCleanupTask{key: k, task: &cp})
			}
		}
	})
	if len(expiredKeys) > 0 {
		p.updateState(func(st *State) {
			for _, k := range expiredKeys {
				if cur, ok := st.CleanupHistories[k]; ok && (cur == nil || (cur.ExpiresAt > 0 && cur.ExpiresAt < now)) {
					delete(st.CleanupHistories, k)
				}
			}
		})
	}
	if len(tasks) == 0 {
		return pluginsdk.TransferInterceptResponse{}, nil
	}
	host := p.hostClient()
	if host == nil {
		return pluginsdk.TransferInterceptResponse{}, nil
	}
	deletedAny := false
	for _, item := range tasks {
		t := item.task
		seasonStr := strings.TrimSpace(t.Season)
		isMovieTask := strings.EqualFold(strings.TrimSpace(t.Type), "电影") || strings.EqualFold(strings.TrimSpace(t.Type), "movie")
		if !isMovieTask && seasonStr != "" {
			if req.Season == nil {
				if seasonStr != "0" {
					continue
				}
			} else if strconv.Itoa(*req.Season) != seasonStr {
				continue
			}
		} else if seasonStr != "" && req.Season != nil && strconv.Itoa(*req.Season) != seasonStr {
			continue
		}
		if t.Scene != "best_version" && len(t.Episodes) > 0 && len(req.Episodes) > 0 {
			hit := false
			for _, a := range t.Episodes {
				for _, b := range req.Episodes {
					if a == b {
						hit = true
						break
					}
				}
				if hit {
					break
				}
			}
			if !hit {
				continue
			}
		}
		for _, ref := range t.DestFiles {
			if strings.TrimSpace(ref.Path) == "" {
				continue
			}
			storage := strings.TrimSpace(ref.Storage)
			if storage == "" {
				storage = "local"
			}
			if res, err := host.DeleteStorageFile(ctx, pluginsdk.DeleteStorageFileRequest{Storage: storage, Path: ref.Path}); err != nil {
				logWarn("清理旧目标文件失败", map[string]any{"path": ref.Path, "error": err.Error()})
			} else if res != nil && res.Deleted {
				deletedAny = true
			}
		}
		// 清掉已消费任务。
		taskKey := item.key
		p.updateState(func(st *State) {
			delete(st.CleanupHistories, taskKey)
		})
	}
	if deletedAny {
		logInfo("订阅清理已在整理前清理旧目标文件", map[string]any{"tmdb_id": req.TMDBID, "title": req.Title})
	}
	return pluginsdk.TransferInterceptResponse{}, nil
}

func (p *Plugin) cleanupExpiredCleanupTasks(now float64) int {
	removed := 0
	p.updateState(func(st *State) {
		for k, t := range st.CleanupHistories {
			if t != nil && t.ExpiresAt > 0 && t.ExpiresAt < now {
				delete(st.CleanupHistories, k)
				removed++
			}
		}
	})
	return removed
}
