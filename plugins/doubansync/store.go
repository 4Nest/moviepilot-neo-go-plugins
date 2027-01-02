package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

const stateFileName = "state.json"

type HistoryRecord struct {
	Action      string `json:"action"`
	Title       string `json:"title"`
	Type        string `json:"type,omitempty"`
	Year        string `json:"year,omitempty"`
	Poster      string `json:"poster,omitempty"`
	Overview    string `json:"overview,omitempty"`
	MediaSource string `json:"media_source"`
	MediaID     string `json:"media_id"`
	TMDBID      int    `json:"tmdbid,omitempty"`
	Season      *int   `json:"season,omitempty"`
	SubscribeID int64  `json:"subscribe_id,omitempty"`
	UserID      string `json:"user_id,omitempty"`
	Username    string `json:"username,omitempty"`
	Message     string `json:"message,omitempty"`
	Time        string `json:"time"`
	TimeUnix    int64  `json:"time_unix,omitempty"`
}

type UserRunReport struct {
	UserID       string `json:"user_id"`
	Fetched      int    `json:"fetched"`
	Scanned      int    `json:"scanned"`
	SkippedOld   int    `json:"skipped_old"`
	SkippedKnown int    `json:"skipped_known"`
	Subscribed   int    `json:"subscribed"`
	Exists       int    `json:"exists"`
	SubExists    int    `json:"sub_exists"`
	Unrecognized int    `json:"unrecognized"`
	Errors       int    `json:"errors"`
	Message      string `json:"message,omitempty"`
}

type RunReport struct {
	StartedAt    string          `json:"started_at"`
	FinishedAt   string          `json:"finished_at"`
	DurationMs   int64           `json:"duration_ms"`
	Users        int             `json:"users"`
	Scanned      int             `json:"scanned"`
	SkippedOld   int             `json:"skipped_old"`
	SkippedKnown int             `json:"skipped_known"`
	Subscribed   int             `json:"subscribed"`
	Exists       int             `json:"exists"`
	SubExists    int             `json:"sub_exists"`
	Unrecognized int             `json:"unrecognized"`
	Errors       int             `json:"errors"`
	Message      string          `json:"message,omitempty"`
	AddedTitles  []string        `json:"added_titles,omitempty"`
	UserReports  []UserRunReport `json:"user_reports,omitempty"`
}

type State struct {
	Version          int             `json:"version"`
	HostConfigSynced bool            `json:"host_config_synced,omitempty"`
	Settings         Config          `json:"settings"`
	History          []HistoryRecord `json:"history"`
	LastRun          *RunReport      `json:"last_run,omitempty"`
}

func newState() *State {
	return &State{
		Version:  1,
		Settings: DefaultConfig(),
		History:  []HistoryRecord{},
	}
}

func statePath(dataDir string) string {
	return filepath.Join(dataDir, stateFileName)
}

func loadState(dataDir string) (*State, bool, error) {
	path := statePath(dataDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return newState(), false, nil
		}
		return nil, false, fmt.Errorf("读取插件状态失败: %w", err)
	}
	st := newState()
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, false, fmt.Errorf("解析插件状态失败: %w", err)
	}
	if st.Version == 0 {
		st.Version = 1
	}
	st.Settings = normalizeConfig(st.Settings)
	if st.History == nil {
		st.History = []HistoryRecord{}
	}
	return st, true, nil
}

func saveState(dataDir string, st *State) error {
	if dataDir == "" {
		return fmt.Errorf("插件数据目录为空")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("创建插件数据目录失败: %w", err)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("编码插件状态失败: %w", err)
	}
	tmpFile, err := os.CreateTemp(dataDir, stateFileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("创建插件状态临时文件失败: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = os.Remove(tmpPath)
	}
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return fmt.Errorf("设置插件状态临时文件权限失败: %w", err)
	}
	if _, err := tmpFile.Write(raw); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return fmt.Errorf("写入插件状态失败: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return fmt.Errorf("同步插件状态到磁盘失败: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		cleanup()
		return fmt.Errorf("关闭插件状态临时文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, statePath(dataDir)); err != nil {
		cleanup()
		return fmt.Errorf("替换插件状态失败: %w", err)
	}
	return nil
}

func trimHistory(list []HistoryRecord) []HistoryRecord {
	if len(list) <= maxHistoryRecords {
		return list
	}
	cp := append([]HistoryRecord(nil), list...)
	sort.SliceStable(cp, func(i, j int) bool {
		if cp[i].TimeUnix != cp[j].TimeUnix {
			return cp[i].TimeUnix > cp[j].TimeUnix
		}
		return cp[i].Time > cp[j].Time
	})
	return cp[:maxHistoryRecords]
}
