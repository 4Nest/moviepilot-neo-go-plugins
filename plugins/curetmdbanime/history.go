package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	ResultChanged   = "changed"
	ResultUnchanged = "unchanged"
	ResultSkipped   = "skipped"
	ResultFailed    = "failed"
)

// CorrectionRecord 记录按媒体+资源聚合后的修正审计条目。
type CorrectionRecord struct {
	Key              string `json:"key"`
	TMDBID           int    `json:"tmdb_id"`
	MediaTitle       string `json:"media_title"`
	ResourceTitle    string `json:"resource_title"`
	ResourceSubtitle string `json:"resource_subtitle,omitempty"`
	Scene            string `json:"scene"`
	Result           string `json:"result"` // changed | unchanged | skipped | failed
	Strategy         string `json:"strategy,omitempty"`
	StrategyName     string `json:"strategy_name,omitempty"`
	OriginalRange    string `json:"original_range,omitempty"`
	FinalRange       string `json:"final_range,omitempty"`
	Reason           string `json:"reason,omitempty"`
	HitCount         int64  `json:"hit_count"`
	FirstSeenAt      string `json:"first_seen_at"`
	UpdatedAt        string `json:"updated_at"`
}

// HistoryStats 汇总全局累计调用与分类统计。
type HistoryStats struct {
	TotalCalls     int64  `json:"total_calls"`
	ChangedCount   int64  `json:"changed_count"`
	UnchangedCount int64  `json:"unchanged_count"`
	SkippedCount   int64  `json:"skipped_count"`
	FailedCount    int64  `json:"failed_count"`
	LastHitAt      string `json:"last_hit_at,omitempty"`
}

// HistoryPage 是 /action/history 分页查询响应。
type HistoryPage struct {
	Items    []CorrectionRecord `json:"items"`
	Total    int                `json:"total"`
	Page     int                `json:"page"`
	PageSize int                `json:"page_size"`
	Stats    HistoryStats       `json:"stats"`
}

// HistoryStore 管理并发安全、有界去重聚合的修正历史，支持版本号校验防 KV 乱序与刷盘失败丢数据。
type HistoryStore struct {
	mu         sync.RWMutex
	maxRecords int
	records    map[string]*CorrectionRecord
	stats      HistoryStats
	dirtySeq   uint64
	flushedSeq uint64
	nowFunc    func() time.Time
}

func NewHistoryStore(maxRecords int) *HistoryStore {
	if maxRecords < 100 {
		maxRecords = 2000
	}
	return &HistoryStore{
		maxRecords: maxRecords,
		records:    make(map[string]*CorrectionRecord),
	}
}

func (h *HistoryStore) now() time.Time {
	if h.nowFunc != nil {
		return h.nowFunc()
	}
	return time.Now()
}

func (h *HistoryStore) SetMaxRecords(max int) {
	if max < 100 {
		max = 100
	}
	h.mu.Lock()
	h.maxRecords = max
	h.pruneLocked(true)
	h.mu.Unlock()
}

type persistedHistoryState struct {
	Records []CorrectionRecord `json:"records"`
	Stats   HistoryStats       `json:"stats"`
}

// Load 从 KV 持久化快照恢复历史与统计。
func (h *HistoryStore) Load(state persistedHistoryState) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = make(map[string]*CorrectionRecord, len(state.Records))
	for i := range state.Records {
		cp := state.Records[i]
		if cp.Key == "" {
			cp.Key = makeHistoryKey(cp.TMDBID, cp.ResourceTitle, cp.ResourceSubtitle, cp.Scene)
		}
		h.records[cp.Key] = &cp
	}
	h.stats = state.Stats
	h.pruneLocked(true)
	h.flushedSeq = h.dirtySeq
}

// SnapshotForFlush 在调用方持有 kvWriteMu 时导出待落盘快照与脏版本号（未提前清脏，确保失败可重试）。
func (h *HistoryStore) SnapshotForFlush() (persistedHistoryState, uint64, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dirtySeq == h.flushedSeq {
		return persistedHistoryState{}, h.flushedSeq, false
	}
	h.pruneLocked(true)
	list := h.sortedLocked()
	return persistedHistoryState{
		Records: list,
		Stats:   h.stats,
	}, h.dirtySeq, true
}

// MarkFlushed 仅在宿主 KVSet 成功后推进已刷盘版本号。
func (h *HistoryStore) MarkFlushed(seq uint64) {
	h.mu.Lock()
	if seq > h.flushedSeq {
		h.flushedSeq = seq
	}
	h.mu.Unlock()
}

// Record 写入或聚合更新单条修正历史（滞后 10% 批量剪枝，降低热路径排序开销）。
func (h *HistoryStore) Record(rec CorrectionRecord) {
	nowStr := h.now().Format("2006-01-02 15:04:05")
	rec.Reason = redactSensitive(rec.Reason)
	rec.ResourceTitle = redactSensitive(rec.ResourceTitle)
	rec.ResourceSubtitle = redactSensitive(rec.ResourceSubtitle)
	if rec.Key == "" {
		rec.Key = makeHistoryKey(rec.TMDBID, rec.ResourceTitle, rec.ResourceSubtitle, rec.Scene)
	}
	if rec.MediaTitle == "" {
		rec.MediaTitle = fmt.Sprintf("TMDB #%d", rec.TMDBID)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.stats.TotalCalls++
	h.stats.LastHitAt = nowStr
	switch rec.Result {
	case ResultChanged:
		h.stats.ChangedCount++
	case ResultUnchanged:
		h.stats.UnchangedCount++
	case ResultSkipped:
		h.stats.SkippedCount++
	case ResultFailed:
		h.stats.FailedCount++
	}

	if exist, ok := h.records[rec.Key]; ok {
		exist.MediaTitle = rec.MediaTitle
		exist.Result = rec.Result
		exist.Strategy = rec.Strategy
		exist.StrategyName = rec.StrategyName
		exist.OriginalRange = rec.OriginalRange
		exist.FinalRange = rec.FinalRange
		exist.Reason = rec.Reason
		exist.HitCount++
		exist.UpdatedAt = nowStr
	} else {
		cp := rec
		cp.HitCount = 1
		cp.FirstSeenAt = nowStr
		cp.UpdatedAt = nowStr
		h.records[cp.Key] = &cp
	}
	h.pruneLocked(false)
	h.dirtySeq++
}

func (h *HistoryStore) Stats() HistoryStats {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.stats
}

// Query 按关键词、结果分类与触发场景分页查询修正历史。
func (h *HistoryStore) Query(query, resultFilter, sceneFilter string, page, pageSize int) HistoryPage {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	q := strings.ToLower(strings.TrimSpace(query))
	rf := strings.ToLower(strings.TrimSpace(resultFilter))
	sf := strings.ToLower(strings.TrimSpace(sceneFilter))

	h.mu.RLock()
	all := h.sortedLocked()
	stats := h.stats
	h.mu.RUnlock()

	filtered := make([]CorrectionRecord, 0, len(all))
	for _, r := range all {
		if rf != "" && r.Result != rf {
			continue
		}
		if sf != "" && r.Scene != sf {
			continue
		}
		if q != "" {
			hay := strings.ToLower(r.MediaTitle + " " + r.ResourceTitle + " " + r.ResourceSubtitle + " " + r.Reason)
			if !strings.Contains(hay, q) && !strings.Contains(fmt.Sprintf("%d", r.TMDBID), q) {
				continue
			}
		}
		filtered = append(filtered, r)
	}

	total := len(filtered)
	start := (page - 1) * pageSize
	if start >= total {
		return HistoryPage{
			Items:    []CorrectionRecord{},
			Total:    total,
			Page:     page,
			PageSize: pageSize,
			Stats:    stats,
		}
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return HistoryPage{
		Items:    filtered[start:end],
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Stats:    stats,
	}
}

// Cleanup 按 scope (all | filtered) 清理历史记录并返回删除条数。
func (h *HistoryStore) Cleanup(scope, query, resultFilter, sceneFilter string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if scope == "all" {
		removed := len(h.records)
		h.records = make(map[string]*CorrectionRecord)
		h.dirtySeq++
		return removed
	}
	q := strings.ToLower(strings.TrimSpace(query))
	rf := strings.ToLower(strings.TrimSpace(resultFilter))
	sf := strings.ToLower(strings.TrimSpace(sceneFilter))
	removed := 0
	for k, r := range h.records {
		if rf != "" && r.Result != rf {
			continue
		}
		if sf != "" && r.Scene != sf {
			continue
		}
		if q != "" {
			hay := strings.ToLower(r.MediaTitle + " " + r.ResourceTitle + " " + r.ResourceSubtitle + " " + r.Reason)
			if !strings.Contains(hay, q) && !strings.Contains(fmt.Sprintf("%d", r.TMDBID), q) {
				continue
			}
		}
		delete(h.records, k)
		removed++
	}
	if removed > 0 {
		h.dirtySeq++
	}
	return removed
}

func (h *HistoryStore) sortedLocked() []CorrectionRecord {
	out := make([]CorrectionRecord, 0, len(h.records))
	for _, r := range h.records {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func (h *HistoryStore) pruneLocked(force bool) {
	limit := h.maxRecords
	if !force {
		slack := h.maxRecords / 10
		if slack < 50 {
			slack = 50
		}
		limit = h.maxRecords + slack
	}
	if len(h.records) <= limit {
		return
	}
	sorted := h.sortedLocked()
	for i := h.maxRecords; i < len(sorted); i++ {
		delete(h.records, sorted[i].Key)
	}
}

func makeHistoryKey(tmdbID int, title, subtitle, scene string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%s", tmdbID, title, subtitle, scene)))
	return hex.EncodeToString(sum[:12])
}
