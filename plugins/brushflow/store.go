package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const stateFileName = "state.json"

func statePath(dataDir string) string {
	return filepath.Join(dataDir, stateFileName)
}

func loadState(dataDir string) (*State, error) {
	path := statePath(dataDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return newState(), nil
		}
		return nil, fmt.Errorf("读取插件状态失败: %w", err)
	}
	st := newState()
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, fmt.Errorf("解析插件状态失败: %w", err)
	}
	if st.Version == 0 {
		st.Version = 1
	}
	st.ensureMaps()
	if st.Settings.GlobalDeleteSizeRange == "" && st.Settings.GlobalProxyDelete {
		st.Settings.GlobalProxyDelete = false
	}
	return st, nil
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
	tmp := statePath(dataDir) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("写入插件状态失败: %w", err)
	}
	if err := os.Rename(tmp, statePath(dataDir)); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换插件状态失败: %w", err)
	}
	return nil
}
