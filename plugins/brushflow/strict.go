package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

// ---------- .torrent 元信息（严格准入加种前核对） ----------

type torrentMeta struct {
	InfoHash  string
	TotalSize int64
	FileCount int
}

type bval struct {
	kind       byte // 'i' | 's' | 'l' | 'd'
	i          int64
	s          []byte
	l          []*bval
	d          map[string]*bval
	start, end int
}

type bparser struct {
	data  []byte
	pos   int
	depth int
}

var errBencode = errors.New("bencode 无效")

func (p *bparser) parse() (*bval, error) {
	if p.depth > 64 || p.pos >= len(p.data) {
		return nil, errBencode
	}
	start := p.pos
	switch c := p.data[p.pos]; {
	case c == 'i':
		p.pos++
		rel := bytes.IndexByte(p.data[p.pos:], 'e')
		if rel < 0 {
			return nil, errBencode
		}
		n, err := strconv.ParseInt(string(p.data[p.pos:p.pos+rel]), 10, 64)
		if err != nil {
			return nil, errBencode
		}
		p.pos += rel + 1
		return &bval{kind: 'i', i: n, start: start, end: p.pos}, nil
	case c >= '0' && c <= '9':
		rel := bytes.IndexByte(p.data[p.pos:], ':')
		if rel < 0 {
			return nil, errBencode
		}
		n, err := strconv.Atoi(string(p.data[p.pos : p.pos+rel]))
		if err != nil || n < 0 || p.pos+rel+1+n > len(p.data) {
			return nil, errBencode
		}
		p.pos += rel + 1
		s := p.data[p.pos : p.pos+n]
		p.pos += n
		return &bval{kind: 's', s: s, start: start, end: p.pos}, nil
	case c == 'l':
		p.pos++
		p.depth++
		v := &bval{kind: 'l', start: start}
		for p.pos < len(p.data) && p.data[p.pos] != 'e' {
			item, err := p.parse()
			if err != nil {
				p.depth--
				return nil, err
			}
			v.l = append(v.l, item)
		}
		p.depth--
		if p.pos >= len(p.data) {
			return nil, errBencode
		}
		p.pos++
		v.end = p.pos
		return v, nil
	case c == 'd':
		p.pos++
		p.depth++
		v := &bval{kind: 'd', d: map[string]*bval{}, start: start}
		for p.pos < len(p.data) && p.data[p.pos] != 'e' {
			key, err := p.parse()
			if err != nil || key.kind != 's' {
				p.depth--
				return nil, errBencode
			}
			val, err := p.parse()
			if err != nil {
				p.depth--
				return nil, err
			}
			v.d[string(key.s)] = val
		}
		p.depth--
		if p.pos >= len(p.data) {
			return nil, errBencode
		}
		p.pos++
		v.end = p.pos
		return v, nil
	default:
		return nil, errBencode
	}
}

// inspectTorrentBytes 解析 .torrent，返回 info_hash（SHA-1）、总大小与文件数。
func inspectTorrentBytes(data []byte) (*torrentMeta, error) {
	if len(data) == 0 {
		return nil, errBencode
	}
	p := &bparser{data: data}
	root, err := p.parse()
	if err != nil || root.kind != 'd' {
		return nil, errBencode
	}
	info := root.d["info"]
	if info == nil || info.kind != 'd' || info.end <= info.start {
		return nil, errBencode
	}
	sum := sha1.Sum(data[info.start:info.end])
	meta := &torrentMeta{InfoHash: hex.EncodeToString(sum[:])}
	if lv, ok := info.d["length"]; ok && lv.kind == 'i' {
		if lv.i <= 0 {
			return nil, errBencode
		}
		meta.TotalSize = lv.i
		meta.FileCount = 1
	} else if fs, ok := info.d["files"]; ok && fs.kind == 'l' {
		meta.FileCount = len(fs.l)
		for _, f := range fs.l {
			if f == nil || f.kind != 'd' {
				return nil, errBencode
			}
			fv := f.d["length"]
			if fv == nil || fv.kind != 'i' || fv.i < 0 {
				return nil, errBencode
			}
			if fv.i > math.MaxInt64-meta.TotalSize {
				return nil, errBencode
			}
			meta.TotalSize += fv.i
		}
	} else {
		return nil, errBencode
	}
	if meta.TotalSize <= 0 || meta.FileCount <= 0 {
		return nil, errBencode
	}
	return meta, nil
}

// ---------- 严格准入全量快照清点（对齐 v3 _strict_inventory） ----------

func blocksSiteAssessment(rec *TorrentRecord, siteID int64) bool {
	if rec == nil {
		return true
	}
	// 记录必须明确属于其他站点，才可排除其站方考核。
	return rec.Site <= 0 || rec.Site == siteID
}

func equalStringSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

// strictInventory 以全量下载器快照核对所有任务的标签、托管记录与在途容量；
// 返回空串表示核对通过；snapshot 非 nil 时写入目标下载器的 live 快照（文件归属核对用）。
func (p *BrushFlowPlugin) strictInventory(
	ctx context.Context,
	host *pluginsdk.HostClient,
	task *TaskConfig,
	candidateHash string,
	snapshot map[string]liveTorrent,
) (string, error) {
	if host == nil || task == nil {
		return "下载器快照不可用", nil
	}
	snaps, err := host.ListDownloaders(ctx)
	if err != nil {
		return "下载器快照不可用", nil
	}
	snapByName := make(map[string]*pluginsdk.DownloaderSnapshot, len(snaps))
	for i := range snaps {
		snapByName[snaps[i].Name] = &snaps[i]
	}
	siteNames := map[int64]string{}
	if sites, serr := host.ListSites(ctx); serr == nil {
		for i := range sites {
			if nm := strings.TrimSpace(sites[i].Name); nm != "" {
				siteNames[sites[i].ID] = nm
			}
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		return "插件状态未初始化", nil
	}
	tasks := append([]*TaskConfig(nil), p.state.Tasks...)
	settings := p.state.Settings

	names := map[string]struct{}{}
	for _, t := range tasks {
		if t != nil && strings.TrimSpace(t.Downloader) != "" {
			names[t.Downloader] = struct{}{}
		}
	}
	if strings.TrimSpace(task.Downloader) != "" {
		names[task.Downloader] = struct{}{}
	}

	total, current := 0, 0
	owned := map[string]bool{}
	for name := range names {
		sn, ok := snapByName[name]
		if !ok {
			return "严格准入要求可用的 qB 下载器", nil
		}
		if !strings.EqualFold(strings.TrimSpace(sn.Type), "qbittorrent") {
			return "严格准入要求可用的 qB 下载器", nil
		}
		if strings.TrimSpace(sn.Error) != "" {
			return "下载器快照不可用", nil
		}
		live, _, dup := buildLiveSnapshot(sn.Torrents)
		if dup {
			return "下载器快照包含重复哈希", nil
		}
		if snapshot != nil {
			if task.Downloader != name {
				return "多下载器文件归属无法核对", nil
			}
			for k, v := range live {
				snapshot[k] = v
			}
		}
		if candidateHash != "" {
			if _, exists := live[candidateHash]; exists {
				return "下载器已存在该种子", nil
			}
		}
		for _, owner := range tasks {
			if owner == nil || owner.Downloader != name {
				continue
			}
			records := p.state.Torrents[owner.ID]
			if task.SiteHRActive {
				for _, rows := range []map[string]*TorrentRecord{
					records, p.state.Unmanaged[owner.ID], p.state.Archived[owner.ID],
				} {
					for _, rec := range rows {
						if blocksSiteAssessment(rec, task.SiteID) {
							return "全站考核尚未确认解除", nil
						}
					}
				}
			}
			ownerTag := taskTagOf(owner, siteNames[owner.SiteID])
			active := map[string]bool{}
			for hash, rec := range records {
				if rec != nil && !rec.Deleted {
					active[hash] = true
				}
			}
			tagged := map[string]bool{}
			for hash, lt := range live {
				if containsTag(lt.Tags, ownerTag) {
					tagged[hash] = true
				}
			}
			if !equalStringSet(active, tagged) {
				return "在途、标签或托管记录尚未核对", nil
			}
			for hash := range active {
				if owned[hash] {
					return "在途、标签或托管记录尚未核对", nil
				}
				owned[hash] = true
			}
			for hash := range active {
				lt := live[hash]
				rec := records[hash]
				if lt.TotalSize <= 0 || rec == nil || lt.TotalSize != rec.Size {
					return "下载器体积或进度未确认", nil
				}
				st := strings.ToLower(strings.TrimSpace(lt.RawState))
				if st == "" {
					st = strings.ToLower(strings.TrimSpace(lt.State))
				}
				if st == "" || st == "error" || st == "missingfiles" || st == "unknown" {
					return "下载器体积或进度未确认", nil
				}
				if lt.Progress < 1 {
					total++
					if owner.ID == task.ID {
						current++
					}
				}
			}
		}
		for hash, lt := range live {
			if containsTag(lt.Tags, globalBrushTag) && !owned[hash] {
				return "存在未接管的旧标签", nil
			}
		}
	}
	if settings.GlobalMaxDlCount != nil && total >= *settings.GlobalMaxDlCount {
		return "全局下载并发已满", nil
	}
	if task.MaxDlCount != nil && current >= *task.MaxDlCount {
		return "任务下载并发已满", nil
	}
	return "", nil
}
