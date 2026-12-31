package dataguard

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	manifestName  = "manifest.json"
	payloadLayout = "payload"
)

// restoreSource recognizes the original flat format and the collision-safe
// layout. The manifest never supplies an arbitrary restore directory.
func (snap *Snapshot) restoreSource() (string, error) {
	if snap == nil || strings.TrimSpace(snap.Dir) == "" {
		return "", errors.New("没有可用的快照")
	}
	metadata := filepath.Join(snap.Dir, manifestName)
	data, err := os.ReadFile(metadata)
	if err != nil {
		return "", fmt.Errorf("快照不可用: %w", err)
	}
	// 空目录的旧快照写入 files: null。缺失 files 字段则不是有效快照。
	var m struct {
		Layout string          `json:"layout"`
		Files  json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return "", fmt.Errorf("快照清单损坏: %w", err)
	}
	var files []File
	if err := json.Unmarshal(m.Files, &files); err != nil {
		return "", fmt.Errorf("快照文件列表损坏: %w", err)
	}

	source := snap.Dir
	switch m.Layout {
	case "":
		// 旧快照和没有根目录冲突的快照均为平铺格式。
	case payloadLayout:
		source = filepath.Join(snap.Dir, payloadLayout)
		if info, err := os.Lstat(source); err != nil || !info.IsDir() {
			return "", errors.New("快照数据目录不可用")
		}
	default:
		return "", errors.New("不支持的快照布局")
	}

	for _, f := range files {
		name, err := filepath.Localize(f.Name)
		if err != nil {
			return "", fmt.Errorf("快照文件名无效: %w", err)
		}
		info, err := os.Lstat(filepath.Join(source, name))
		if err != nil {
			return "", fmt.Errorf("快照文件不可用: %w", err)
		}
		if m.Layout == "" && strings.EqualFold(f.Name, manifestName) {
			// 区分大小写的文件系统上，异名原件可能仍在。
			meta, err := os.Stat(metadata)
			if err != nil || os.SameFile(meta, info) {
				return "", errors.New("旧快照的根目录 manifest.json 已被备份清单覆盖，请使用其他完整备份")
			}
		}
		if !info.Mode().IsRegular() || info.Size() != f.Size {
			return "", fmt.Errorf("快照文件不完整: %s", f.Name)
		}
	}
	return source, nil
}

// marshalManifest 用缩进 JSON 输出，方便用户直接阅读快照内容。
func marshalManifest(manifest Manifest) ([]byte, error) {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
