package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func generateTestKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return pub, priv, hex.EncodeToString(pub)
}

func makeSampleRegistry(updatedAt string, publishers []pluginsdk.VerifiedPublisher, extraPlugin bool) pluginsdk.RegistryIndex {
	plugins := []pluginsdk.RegistryPlugin{
		{
			ID:         "SmartRename",
			Name:       "智能重命名",
			Version:    "1.0.0",
			APIVersion: 1,
			Runtime:    "binary",
			Artifacts: map[string]pluginsdk.RegistryArtifact{
				"linux/amd64": {
					URL:    "https://github.com/4Nest/moviepilot-neo-go-plugins/releases/download/plugins-dist/SmartRename-1.0.0-linux-amd64.tar.gz",
					SHA256: strings.Repeat("a", 64),
					Size:   1024,
				},
			},
		},
	}
	if extraPlugin {
		plugins = append(plugins, pluginsdk.RegistryPlugin{
			ID:         "SubscribeAssistantEnhanced",
			Name:       "订阅助手增强版",
			Version:    "0.8.3",
			APIVersion: 1,
			Runtime:    "binary",
			Artifacts: map[string]pluginsdk.RegistryArtifact{
				"linux/amd64": {
					URL:    "https://github.com/4Nest/moviepilot-neo-go-plugins/releases/download/plugins-dist/SubscribeAssistantEnhanced-0.8.3-linux-amd64.tar.gz",
					SHA256: strings.Repeat("b", 64),
					Size:   2048,
				},
			},
		})
	}
	return pluginsdk.RegistryIndex{
		SchemaVersion:      pluginsdk.RegistrySchemaVersion,
		Name:               "MoviePilot 官方插件源",
		UpdatedAt:          updatedAt,
		VerifiedPublishers: publishers,
		Plugins:            plugins,
	}
}

func writeJSONFixture(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	b = append(b, '\n')
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatalf("write fixture %s: %v", path, err)
	}
}

func TestLoadEd25519PrivateKeyFormats(t *testing.T) {
	pub, priv, _ := generateTestKeyPair(t)
	seed := priv.Seed()
	tmpDir := t.TempDir()

	cases := []struct {
		name    string
		content []byte
		asFile  bool
	}{
		{"hex-64b-string", []byte(hex.EncodeToString(priv)), false},
		{"hex-32b-seed-string", []byte(hex.EncodeToString(seed)), false},
		{"hex-64b-file-with-newline", []byte(hex.EncodeToString(priv) + "\n"), true},
		{"hex-32b-seed-file", []byte(hex.EncodeToString(seed) + "\n"), true},
		{"b64-std-64b-file", []byte(base64.StdEncoding.EncodeToString(priv) + "\n"), true},
		{"b64-rawstd-64b-string", []byte(base64.RawStdEncoding.EncodeToString(priv)), false},
		{"b64-url-32b-seed-file", []byte(base64.URLEncoding.EncodeToString(seed)), true},
		{"b64-rawurl-32b-seed-string", []byte(base64.RawURLEncoding.EncodeToString(seed)), false},
		{"raw-32b-seed-file", seed, true},
		{"raw-64b-priv-file", priv, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := string(tc.content)
			if tc.asFile {
				p := filepath.Join(tmpDir, tc.name+".key")
				if err := os.WriteFile(p, tc.content, 0o600); err != nil {
					t.Fatalf("write key file: %v", err)
				}
				input = p
			}
			got, err := LoadEd25519PrivateKey(input)
			if err != nil {
				t.Fatalf("LoadEd25519PrivateKey failed: %v", err)
			}
			gotPub := got.Public().(ed25519.PublicKey)
			if !bytes.Equal(gotPub, pub) {
				t.Fatalf("derived public key mismatch")
			}
		})
	}

	t.Run("corrupted-64b-public-suffix-rejected", func(t *testing.T) {
		bad := append([]byte(nil), priv...)
		bad[len(bad)-1] ^= 0xff
		if _, err := LoadEd25519PrivateKey(hex.EncodeToString(bad)); err == nil {
			t.Fatal("expected corrupted 64B private key to fail")
		}
	})

	t.Run("invalid-key-rejected", func(t *testing.T) {
		if _, err := LoadEd25519PrivateKey("not-a-valid-key"); err == nil {
			t.Fatal("expected invalid key string to fail")
		}
	})
}

func TestFailClosedPublicKeyMismatch(t *testing.T) {
	_, privA, _ := generateTestKeyPair(t)
	_, _, pubBHex := generateTestKeyPair(t)

	tmpDir := t.TempDir()
	regPath := filepath.Join(tmpDir, "registry.json")
	sigPath := filepath.Join(tmpDir, "registry.json.sig")
	keyPath := filepath.Join(tmpDir, "key.txt")

	orig := makeSampleRegistry("2027-01-02T10:00:00Z", nil, false)
	writeJSONFixture(t, regPath, orig)
	origBytes, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(privA)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = Execute(Options{
		RegistryPath:      regPath,
		SigPath:           sigPath,
		SignKey:           keyPath,
		ExpectedPublicKey: pubBHex,
	})
	if err == nil || !strings.Contains(err.Error(), "Fail-Closed") {
		t.Fatalf("expected Fail-Closed public key mismatch error, got: %v", err)
	}

	// 确认目标文件未被修改、签名文件未被创建
	afterBytes, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(origBytes, afterBytes) {
		t.Fatal("registry.json should not be modified on public key mismatch")
	}
	if _, err := os.Stat(sigPath); !os.IsNotExist(err) {
		t.Fatal("registry.json.sig should not be created on public key mismatch")
	}

	// 空期望公钥同样必须 Fail-Closed
	if _, err := Execute(Options{
		RegistryPath:      regPath,
		SigPath:           sigPath,
		SignKey:           keyPath,
		ExpectedPublicKey: "   ",
	}); err == nil {
		t.Fatal("expected empty expected-public-key to fail closed")
	}
}

func TestMergeVerifiedPublishersPreservesMainPluginsAndRoundTripVerifies(t *testing.T) {
	pub, priv, pubHex := generateTestKeyPair(t)
	_, _, thirdPubHex := generateTestKeyPair(t)

	tmpDir := t.TempDir()
	regPath := filepath.Join(tmpDir, "registry.json")
	sigPath := filepath.Join(tmpDir, "registry.json.sig")
	prPath := filepath.Join(tmpDir, "pr-registry.json")
	prBasePath := filepath.Join(tmpDir, "pr-base-registry.json")
	keyPath := filepath.Join(tmpDir, "signing.key")

	// 模拟 PR #20 真实冲突场景：
	// - prBase 基于旧 main（只有 1 个插件）
	// - main 已经演进新增了第 2 个官方插件（SubscribeAssistantEnhanced）
	// - pr 在 prBase 基础上仅新增了 verified_publishers
	prBase := makeSampleRegistry("2026-12-29T01:24:01Z", nil, false)
	mainCur := makeSampleRegistry("2027-01-02T10:04:38Z", nil, true)
	prHead := makeSampleRegistry("2026-12-29T01:24:01Z", []pluginsdk.VerifiedPublisher{
		{
			ID:          "infinitypacer",
			Name:        "InfinityPacer",
			RegistryURL: "https://raw.githubusercontent.com/InfinityPacer/MoviePilot-Neo-Plugins/main/registry.json",
			PublicKey:   strings.ToUpper(thirdPubHex), // 校验大小写输入并自动规范化为小写 hex
		},
	}, false)

	writeJSONFixture(t, regPath, mainCur)
	writeJSONFixture(t, prBasePath, prBase)
	writeJSONFixture(t, prPath, prHead)
	if err := os.WriteFile(keyPath, []byte(base64.StdEncoding.EncodeToString(priv)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fixedNow := time.Date(2027, 1, 2, 12, 34, 56, 789000000, time.UTC)
	res, err := Execute(Options{
		RegistryPath:      regPath,
		SigPath:           sigPath,
		SignKey:           keyPath,
		ExpectedPublicKey: pubHex,
		MergeFromPath:     prPath,
		PRBasePath:        prBasePath,
		Now:               func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.PluginCount != 2 || res.VerifiedPublisherCount != 1 {
		t.Fatalf("unexpected counts: plugins=%d publishers=%d", res.PluginCount, res.VerifiedPublisherCount)
	}
	if res.UpdatedAt != "2027-01-02T12:34:56Z" {
		t.Fatalf("unexpected updated_at: %s", res.UpdatedAt)
	}

	diskReg, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(diskReg, []byte("\n")) || !bytes.Contains(diskReg, []byte("\n  \"schema_version\": 1,")) {
		t.Fatalf("expected 2-space indented JSON with trailing LF")
	}

	var got pluginsdk.RegistryIndex
	if err := json.Unmarshal(diskReg, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Plugins) != 2 || got.Plugins[1].ID != "SubscribeAssistantEnhanced" {
		t.Fatalf("main plugins were not preserved: %+v", got.Plugins)
	}
	if len(got.VerifiedPublishers) != 1 || got.VerifiedPublishers[0].ID != "infinitypacer" || got.VerifiedPublishers[0].PublicKey != thirdPubHex {
		t.Fatalf("unexpected verified_publishers: %+v", got.VerifiedPublishers)
	}

	// 验证磁盘签名格式为标准单行 Base64 + \n，并用标准库 ed25519.Verify 交叉验签通过
	diskSig, err := os.ReadFile(sigPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(diskSig) != 89 || diskSig[len(diskSig)-1] != '\n' {
		t.Fatalf("unexpected sig length/format: len=%d", len(diskSig))
	}
	sigDecoded, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(string(diskSig), "\n"))
	if err != nil {
		t.Fatalf("decode sig base64: %v", err)
	}
	if !ed25519.Verify(pub, diskReg, sigDecoded) {
		t.Fatal("ed25519.Verify returned false on disk registry.json")
	}

	// 篡改 1 字节后验签必须失败
	tampered := append([]byte(nil), diskReg...)
	tampered[0] = ' '
	tamperedPath := filepath.Join(tmpDir, "tampered.json")
	if err := os.WriteFile(tamperedPath, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifySignatureFile(pubHex, tamperedPath, sigPath); err == nil {
		t.Fatal("expected VerifySignatureFile to fail on tampered registry.json")
	}
}

func TestMergeVerifiedPublishersUpdateExistingAndIgnorePRPluginsWithoutBase(t *testing.T) {
	_, _, pub1 := generateTestKeyPair(t)
	_, _, pub2 := generateTestKeyPair(t)
	_, _, pub1New := generateTestKeyPair(t)

	mainIdx := makeSampleRegistry("2027-01-02T10:00:00Z", []pluginsdk.VerifiedPublisher{
		{
			ID:          "alice",
			Name:        "Alice Old",
			RegistryURL: "https://example.com/alice/registry.json",
			PublicKey:   pub1,
		},
	}, true)

	// 无 prBase 时，即便 PR 的 plugins 列表被篡改/清空，合并结果也只提取 verified_publishers
	prIdx := makeSampleRegistry("2027-01-01T00:00:00Z", []pluginsdk.VerifiedPublisher{
		{
			ID:          "alice",
			Name:        "Alice Updated",
			RegistryURL: "https://example.com/alice/registry.json",
			PublicKey:   pub1New,
		},
		{
			ID:          "bob.dev",
			Name:        "Bob",
			RegistryURL: "https://raw.githubusercontent.com/bob/plugins/main/registry.json",
			PublicKey:   pub2,
		},
	}, false)
	prIdx.Plugins[0].Name = "MALICIOUS_OVERRIDE"

	merged, err := MergeVerifiedPublishers(&mainIdx, &prIdx, nil)
	if err != nil {
		t.Fatalf("MergeVerifiedPublishers failed: %v", err)
	}
	if len(merged) != 2 {
		t.Fatalf("expected 2 publishers, got %d", len(merged))
	}
	if merged[0].ID != "alice" || merged[0].Name != "Alice Updated" || merged[0].PublicKey != pub1New {
		t.Fatalf("expected existing publisher alice updated in place, got %+v", merged[0])
	}
	if merged[1].ID != "bob.dev" {
		t.Fatalf("expected new publisher bob.dev appended, got %+v", merged[1])
	}
	if len(mainIdx.Plugins) != 2 || mainIdx.Plugins[0].Name != "智能重命名" {
		t.Fatalf("mainIdx.Plugins must remain untouched")
	}
}

func TestMergeWithPRBaseRejectsPluginTamperingAndStaleRollback(t *testing.T) {
	_, _, pubA := generateTestKeyPair(t)
	_, _, pubANew := generateTestKeyPair(t)
	_, _, pubB := generateTestKeyPair(t)

	base := makeSampleRegistry("2027-01-01T00:00:00Z", []pluginsdk.VerifiedPublisher{
		{
			ID:          "alice",
			Name:        "Alice v1",
			RegistryURL: "https://example.com/alice/registry.json",
			PublicKey:   pubA,
		},
	}, false)

	// 场景 1：PR 相对 base 篡改了 plugins -> 拒绝
	tamperedPR := makeSampleRegistry("2027-01-01T00:00:00Z", append(append([]pluginsdk.VerifiedPublisher(nil), base.VerifiedPublishers...), pluginsdk.VerifiedPublisher{
		ID:          "bob",
		Name:        "Bob",
		RegistryURL: "https://example.com/bob/registry.json",
		PublicKey:   pubB,
	}), false)
	tamperedPR.Plugins[0].Version = "9.9.9"
	if _, err := MergeVerifiedPublishers(&base, &tamperedPR, &base); err == nil {
		t.Fatal("expected PR that modified official plugins to be rejected")
	}

	// 场景 2：PR 相对 base 试图删除既有发布者 alice -> 拒绝
	deletePR := makeSampleRegistry("2027-01-01T00:00:00Z", []pluginsdk.VerifiedPublisher{
		{
			ID:          "bob",
			Name:        "Bob",
			RegistryURL: "https://example.com/bob/registry.json",
			PublicKey:   pubB,
		},
	}, false)
	if _, err := MergeVerifiedPublishers(&base, &deletePR, &base); err == nil {
		t.Fatal("expected PR that deleted existing verified publisher to be rejected")
	}

	// 场景 3：main 已经更新了 alice -> v2，旧 PR 基于 base(alice v1) 仅新增了 bob -> 合并后保留 main 的 alice v2 并追加 bob
	mainUpdated := makeSampleRegistry("2027-01-02T00:00:00Z", []pluginsdk.VerifiedPublisher{
		{
			ID:          "alice",
			Name:        "Alice v2",
			RegistryURL: "https://example.com/alice/registry.json",
			PublicKey:   pubANew,
		},
	}, true)
	cleanAddPR := makeSampleRegistry("2027-01-01T00:00:00Z", []pluginsdk.VerifiedPublisher{
		base.VerifiedPublishers[0],
		{
			ID:          "bob",
			Name:        "Bob",
			RegistryURL: "https://example.com/bob/registry.json",
			PublicKey:   pubB,
		},
	}, false)
	merged, err := MergeVerifiedPublishers(&mainUpdated, &cleanAddPR, &base)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(merged) != 2 || merged[0].Name != "Alice v2" || merged[0].PublicKey != pubANew || merged[1].ID != "bob" {
		t.Fatalf("stale PR must not roll back main publisher updates: %+v", merged)
	}
}

func TestValidateVerifiedPublishersRejectsInvalidEntries(t *testing.T) {
	_, _, validPub := generateTestKeyPair(t)
	_, _, validPub2 := generateTestKeyPair(t)

	invalidSingles := []struct {
		name string
		pub  pluginsdk.VerifiedPublisher
	}{
		{"empty-id", pluginsdk.VerifiedPublisher{ID: "", Name: "A", RegistryURL: "https://example.com/r.json", PublicKey: validPub}},
		{"uppercase-id", pluginsdk.VerifiedPublisher{ID: "InfinityPacer", Name: "A", RegistryURL: "https://example.com/r.json", PublicKey: validPub}},
		{"leading-hyphen-id", pluginsdk.VerifiedPublisher{ID: "-bad", Name: "A", RegistryURL: "https://example.com/r.json", PublicKey: validPub}},
		{"slash-in-id", pluginsdk.VerifiedPublisher{ID: "a/b", Name: "A", RegistryURL: "https://example.com/r.json", PublicKey: validPub}},
		{"too-long-id", pluginsdk.VerifiedPublisher{ID: strings.Repeat("a", 65), Name: "A", RegistryURL: "https://example.com/r.json", PublicKey: validPub}},
		{"empty-name", pluginsdk.VerifiedPublisher{ID: "valid", Name: "   ", RegistryURL: "https://example.com/r.json", PublicKey: validPub}},
		{"http-url", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "http://example.com/r.json", PublicKey: validPub}},
		{"url-with-userinfo", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://user:pass@example.com/r.json", PublicKey: validPub}},
		{"url-localhost", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://localhost/r.json", PublicKey: validPub}},
		{"url-dot-local", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://nas.local/r.json", PublicKey: validPub}},
		{"url-single-label", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://intranet/r.json", PublicKey: validPub}},
		{"url-loopback-v4", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://127.0.0.1/r.json", PublicKey: validPub}},
		{"url-private-10", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://10.0.0.5/r.json", PublicKey: validPub}},
		{"url-private-172", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://172.16.1.2/r.json", PublicKey: validPub}},
		{"url-private-192", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://192.168.1.10/r.json", PublicKey: validPub}},
		{"url-linklocal-metadata", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://169.254.169.254/latest", PublicKey: validPub}},
		{"url-cgnat", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://100.64.0.1/r.json", PublicKey: validPub}},
		{"url-ipv6-loopback", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://[::1]/r.json", PublicKey: validPub}},
		{"url-ipv6-ula", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://[fc00::1]/r.json", PublicKey: validPub}},
		{"url-ipv4-mapped-loopback", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://[::ffff:127.0.0.1]/r.json", PublicKey: validPub}},
		{"url-fragment", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://example.com/r.json#frag", PublicKey: validPub}},
		{"short-pubkey", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://example.com/r.json", PublicKey: "abcd"}},
		{"non-hex-pubkey", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://example.com/r.json", PublicKey: strings.Repeat("z", 64)}},
		{"all-zero-pubkey", pluginsdk.VerifiedPublisher{ID: "valid", Name: "A", RegistryURL: "https://example.com/r.json", PublicKey: strings.Repeat("0", 64)}},
	}

	for _, tc := range invalidSingles {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateVerifiedPublisher(tc.pub); err == nil {
				t.Fatalf("expected invalid publisher %s to fail", tc.name)
			}
		})
	}

	t.Run("duplicate-id-rejected", func(t *testing.T) {
		_, err := ValidateVerifiedPublishers([]pluginsdk.VerifiedPublisher{
			{ID: "dup", Name: "A", RegistryURL: "https://example.com/a/registry.json", PublicKey: validPub},
			{ID: "dup", Name: "B", RegistryURL: "https://example.com/b/registry.json", PublicKey: validPub2},
		})
		if err == nil {
			t.Fatal("expected duplicate id to fail")
		}
	})

	t.Run("duplicate-url-rejected", func(t *testing.T) {
		_, err := ValidateVerifiedPublishers([]pluginsdk.VerifiedPublisher{
			{ID: "one", Name: "A", RegistryURL: "https://example.com/same/registry.json", PublicKey: validPub},
			{ID: "two", Name: "B", RegistryURL: "https://example.com/same/registry.json", PublicKey: validPub2},
		})
		if err == nil {
			t.Fatal("expected duplicate registry_url to fail")
		}
	})
}

func TestAdvanceUpdatedAtMonotonic(t *testing.T) {
	t.Run("advances-forward", func(t *testing.T) {
		got, err := AdvanceUpdatedAt("2027-01-01T00:00:00Z", time.Date(2027, 1, 2, 8, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "2027-01-02T08:00:00Z" {
			t.Fatalf("expected 2027-01-02T08:00:00Z, got %s", got)
		}
	})

	t.Run("never-regresses-when-clock-behind", func(t *testing.T) {
		got, err := AdvanceUpdatedAt("2027-01-02T10:04:38Z", time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "2027-01-02T10:04:38Z" {
			t.Fatalf("expected clamped 2027-01-02T10:04:38Z, got %s", got)
		}
	})

	t.Run("handles-subsecond-prev-without-regression", func(t *testing.T) {
		got, err := AdvanceUpdatedAt("2027-01-02T10:04:38.500Z", time.Date(2027, 1, 2, 10, 4, 38, 100000000, time.UTC))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "2027-01-02T10:04:39Z" {
			t.Fatalf("expected 2027-01-02T10:04:39Z, got %s", got)
		}
	})

	t.Run("empty-prev-uses-now", func(t *testing.T) {
		got, err := AdvanceUpdatedAt("", time.Date(2027, 1, 2, 10, 4, 38, 0, time.UTC))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "2027-01-02T10:04:38Z" {
			t.Fatalf("expected 2027-01-02T10:04:38Z, got %s", got)
		}
	})
}

func TestCLISmokeWithRealOfficialRegistryCopy(t *testing.T) {
	// 使用仓库真实 registry.json 的临时副本进行端到端 CLI 往返验签与零漂移校验（不修改仓库文件）
	repoReg := filepath.Join("..", "..", "..", "registry.json")
	rawOfficial, err := os.ReadFile(repoReg)
	if err != nil {
		t.Fatalf("read repo registry.json: %v", err)
	}
	var origIdx pluginsdk.RegistryIndex
	if err := json.Unmarshal(rawOfficial, &origIdx); err != nil {
		t.Fatalf("unmarshal repo registry.json: %v", err)
	}

	_, priv, pubHex := generateTestKeyPair(t)
	tmpDir := t.TempDir()
	regCopy := filepath.Join(tmpDir, "registry.json")
	sigCopy := filepath.Join(tmpDir, "registry.json.sig")
	keyFile := filepath.Join(tmpDir, "official.key")
	if err := os.WriteFile(regCopy, rawOfficial, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(priv)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	err = runCLI([]string{
		"--registry", regCopy,
		"--sig", sigCopy,
		"--sign-key", keyFile,
		"--expected-public-key", pubHex,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runCLI failed: %v (stderr=%s)", err, stderr.String())
	}
	if err := VerifySignatureFile(pubHex, regCopy, sigCopy); err != nil {
		t.Fatalf("VerifySignatureFile failed: %v", err)
	}

	resignedRaw, err := os.ReadFile(regCopy)
	if err != nil {
		t.Fatal(err)
	}
	var resignedIdx pluginsdk.RegistryIndex
	if err := json.Unmarshal(resignedRaw, &resignedIdx); err != nil {
		t.Fatal(err)
	}
	if len(resignedIdx.Plugins) != len(origIdx.Plugins) {
		t.Fatalf("plugin count mismatch: want %d got %d", len(origIdx.Plugins), len(resignedIdx.Plugins))
	}
}
