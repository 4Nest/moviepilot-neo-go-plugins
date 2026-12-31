package main

import (
	"crypto/sha1"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestInspectTorrentBytes_SingleAndMultiFile(t *testing.T) {
	info := "d6:lengthi1234e4:name4:test12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaae"
	data := []byte("d4:info" + info + "e")
	meta, err := inspectTorrentBytes(data)
	if err != nil {
		t.Fatalf("单文件种子解析失败: %v", err)
	}
	sum := sha1.Sum([]byte(info))
	if meta.InfoHash != hex.EncodeToString(sum[:]) {
		t.Fatalf("info_hash=%s, want %s", meta.InfoHash, hex.EncodeToString(sum[:]))
	}
	if meta.TotalSize != 1234 || meta.FileCount != 1 {
		t.Fatalf("单文件 meta=%+v", meta)
	}

	// 多文件：files 列表两个条目
	entry1 := "d6:lengthi100e4:pathl1:a5:x.mkvee"
	entry2 := "d6:lengthi200e4:pathl1:b5:y.mkvee"
	list := "l" + entry1 + entry2 + "e"
	info3 := "d5:files" + list + "4:name3:dir12:piece lengthi16384e6:pieces20:bbbbbbbbbbbbbbbbbbbb" + "e"
	meta2, err := inspectTorrentBytes([]byte("d4:info" + info3 + "e"))
	if err != nil {
		t.Fatalf("多文件种子解析失败: %v", err)
	}
	if meta2.TotalSize != 300 || meta2.FileCount != 2 {
		t.Fatalf("多文件 meta=%+v", meta2)
	}
}

func TestParseReclaimPreview_Validation(t *testing.T) {
	ok := `{"title":"x","size":10,"subscription_excluded":true}`
	if _, err := parseReclaimPreview([]byte(ok)); err != nil {
		t.Fatalf("合法请求应通过: %v", err)
	}
	if _, err := parseReclaimPreview([]byte(`{"title":"x","size":10,"unknown":1}`)); err == nil {
		t.Fatal("未知字段应被拒绝")
	}
	if _, err := parseReclaimPreview([]byte(`{"size":10}`)); err == nil {
		t.Fatal("缺少 title 应被拒绝")
	}
	if _, err := parseReclaimPreview([]byte(`{"title":"x","size":0}`)); err == nil {
		t.Fatal("size<=0 应被拒绝")
	}
	if _, err := parseReclaimPreview([]byte(`{"title":"x","size":1,"evidence":{"h":{"duty":"bad","exclusive":true,"checked_at":1}}}`)); err == nil {
		t.Fatal("evidence duty 非法应被拒绝")
	}
}

func TestSampleUploadAndBaseline(t *testing.T) {
	rec := &TorrentRecord{Uploaded: 100}
	now := int64(100000)
	sampleUpload(rec, 200, now)
	if rec.SampleAt != now || len(rec.UploadSamples) != 1 || rec.UploadSamples[0][1] != 200 {
		t.Fatalf("首次采样记录当前 uploaded: %+v", rec.UploadSamples)
	}
	rec.Uploaded = 200
	sampleUpload(rec, 250, now+300)
	if len(rec.UploadSamples) != 1 {
		t.Fatalf("900 秒内不应新增样本: %+v", rec.UploadSamples)
	}
	sampleUpload(rec, 300, now+900)
	if len(rec.UploadSamples) != 2 || rec.UploadSamples[1][0] != now+900 {
		t.Fatalf("900 秒后应追加样本: %+v", rec.UploadSamples)
	}
	rec.Uploaded = 300
	at, count := uploadBaseline(rec, now+2000)
	if at != now+900 || count != 300 {
		t.Fatalf("baseline=(%d,%d), want (%d,300)", at, count, now+900)
	}
}

func TestPlanReclaim_SelectsLowestRateAndRespectsEvidence(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	now := int64(1_800_000_000)
	task := &TaskConfig{ID: "t1", SiteID: 1, Downloader: "qb", SavePath: dir, QbCategory: "", StrictAdmission: true, ExceptSubscribe: true, Freeleech: "free", HR: "yes", NonHRLabel: "免考核"}
	tag := "刷流-站点1"
	hit := false
	mkRec := func(hash string, size int64, uploaded int64) *TorrentRecord {
		return &TorrentRecord{
			Hash: hash, TaskID: "t1", Site: 1, SiteName: "站点1", Title: hash, Size: size,
			HitAndRun: &hit, StrictOwned: true, Uploaded: uploaded,
			SampleAt: now - 3600, UploadSamples: [][]int64{{now - 3600, uploaded - 1000}},
		}
	}
	slowPath := write("slow.mkv", 4096)
	fastPath := write("fast.mkv", 4096)
	records := map[string]*TorrentRecord{
		"aaaa": mkRec("aaaa", 4096, 5000), // 较高速率
		"bbbb": func() *TorrentRecord {
			r := mkRec("bbbb", 4096, 2000)
			r.UploadSamples = [][]int64{{now - 3600, 1900}}
			return r
		}(), // 较低速率（应被选中）
	}
	live := map[string]liveTorrent{
		"aaaa": {Hash: "aaaa", Tags: []string{tag}, Progress: 1, RawState: "stalledUP", UpSpeed: 0, CompletionOn: now - 2*86400, LastActivity: now - 2*3600, Uploaded: 5000, ContentPath: fastPath, SavePath: dir, TotalSize: 4096},
		"bbbb": {Hash: "bbbb", Tags: []string{tag}, Progress: 1, RawState: "stalledUP", UpSpeed: 0, CompletionOn: now - 2*86400, LastActivity: now - 2*3600, Uploaded: 2000, ContentPath: slowPath, SavePath: dir, TotalSize: 4096},
	}
	ev := map[string]ReclaimEvidence{
		"aaaa": {Duty: "released", Exclusive: true, CheckedAt: now - 10},
		"bbbb": {Duty: "released", Exclusive: true, CheckedAt: now - 10},
	}
	getFiles := func(hash string) ([]downloaderFileItem, error) {
		name := "slow.mkv"
		if hash == "aaaa" {
			name = "fast.mkv"
		}
		return []downloaderFileItem{{Index: 0, Name: name, Size: 4096}}, nil
	}
	res := planReclaim(task, tag, records, live, ev, 4096, now, map[string]bool{}, getFiles)
	sel, _ := res["selected"].([]reclaimCandidate)
	if len(sel) != 1 || sel[0].Hash != "bbbb" {
		t.Fatalf("应按单位体积上传速率选 bbbb: %+v", res)
	}
	if res["reason"] != "仅预演" {
		t.Fatalf("reason=%v", res["reason"])
	}

	// 缺少证据时不得进入计划
	ev2 := map[string]ReclaimEvidence{}
	res2 := planReclaim(task, tag, records, live, ev2, 4096, now, map[string]bool{}, getFiles)
	if sel2, _ := res2["selected"].([]reclaimCandidate); len(sel2) != 0 {
		t.Fatalf("缺证据候选不应被选中: %+v", res2)
	}
	if res2["reason"] != "合格容量不足" {
		t.Fatalf("reason=%v", res2["reason"])
	}
}

func TestProtectionReason_Rules(t *testing.T) {
	now := int64(1_800_000_000)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.mkv")
	if err := os.WriteFile(path, make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	hit := false
	task := &TaskConfig{ID: "t1", SiteID: 1, SavePath: dir, QbCategory: "", StrictAdmission: true, ExceptSubscribe: true, Freeleech: "free", HR: "yes"}
	rec := &TorrentRecord{TaskID: "t1", Site: 1, StrictOwned: true, HitAndRun: &hit, Size: 100, Uploaded: 1000,
		SampleAt: now - 3600, UploadSamples: [][]int64{{now - 3600, 0}}}
	lt := liveTorrent{Tags: []string{"刷流-x"}, Progress: 1, RawState: "stalledUP", UpSpeed: 0,
		CompletionOn: now - 2*86400, LastActivity: now - 2*3600, Uploaded: 1000, ContentPath: path, TotalSize: 100}
	proof := &ReclaimEvidence{Duty: "released", Exclusive: true, CheckedAt: now - 5}
	if r := protectionReason(task, "刷流-x", rec, lt, proof, now); r != "" {
		t.Fatalf("应通过保护检查: %s", r)
	}
	if r := protectionReason(task, "刷流-x", rec, lt, nil, now); r != "缺少近期独占与考核证据" {
		t.Fatalf("缺证据应被拦截: %s", r)
	}
	badState := lt
	badState.RawState = "uploading"
	if r := protectionReason(task, "刷流-x", rec, badState, proof, now); r != "未完成或活跃" {
		t.Fatalf("活跃状态应被拦截: %s", r)
	}
	badTags := lt
	badTags.Tags = []string{"刷流-x", "其他"}
	if r := protectionReason(task, "刷流-x", rec, badTags, proof, now); r != "共享或排除标签" {
		t.Fatalf("多标签应被拦截: %s", r)
	}
}
