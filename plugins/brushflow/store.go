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

func marshalState(st *State) ([]byte, error) {
	if st == nil {
		return nil, fmt.Errorf("插件状态为空")
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return nil, fmt.Errorf("编码插件状态失败: %w", err)
	}
	return raw, nil
}

// writeStateAtomic 使用独立临时文件 + 0600 权限 + Sync + Rename 实现并发安全的原子落盘。
func writeStateAtomic(dataDir string, raw []byte) error {
	if dataDir == "" {
		return fmt.Errorf("插件数据目录为空")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("创建插件数据目录失败: %w", err)
	}
	f, err := os.CreateTemp(dataDir, "state-*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时状态文件失败: %w", err)
	}
	tmpPath := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("设置临时状态文件权限失败: %w", err)
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return fmt.Errorf("写入插件状态失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("刷盘插件状态失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭临时状态文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, statePath(dataDir)); err != nil {
		return fmt.Errorf("替换插件状态失败: %w", err)
	}
	cleanup = false
	return nil
}

func saveState(dataDir string, st *State) error {
	raw, err := marshalState(st)
	if err != nil {
		return err
	}
	return writeStateAtomic(dataDir, raw)
}
