package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

// DefaultOfficialPublicKeyHex 与主仓 internal/pluginhost/verify.go 中内置官方信任公钥保持完全一致。
const DefaultOfficialPublicKeyHex = "044ff9c184a1e61649f2add735d4d6b530016b5d066e70e13b8f8df7f03ad072"

var validPublisherIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Options 定义纯重签与可选认证发布者安全合并的执行参数。
type Options struct {
	RegistryPath      string
	SigPath           string
	SignKey           string
	ExpectedPublicKey string
	MergeFromPath     string
	PRBasePath        string
	// Now 可选注入时钟，用于单元测试确定性验证 updated_at 单调递增行为。
	Now func() time.Time
}

// Result 记录重签与自检结果摘要（不含任何敏感私钥内容）。
type Result struct {
	RegistryPath           string
	SigPath                string
	RegistryBytes          int
	PluginCount            int
	VerifiedPublisherCount int
	UpdatedAt              string
	PublicKeyHex           string
}

// Execute 执行官方插件源索引的安全合并（可选）、Schema 校验、原子落盘、Ed25519 重签与读盘交叉验签自检。
func Execute(opts Options) (*Result, error) {
	regPath := strings.TrimSpace(opts.RegistryPath)
	if regPath == "" {
		return nil, errors.New("必须指定 --registry 路径")
	}
	sigPath := strings.TrimSpace(opts.SigPath)
	if sigPath == "" {
		sigPath = regPath + ".sig"
	}
	if strings.TrimSpace(opts.SignKey) == "" {
		return nil, errors.New("必须通过 --sign-key 提供 Ed25519 私钥")
	}
	if strings.TrimSpace(opts.ExpectedPublicKey) == "" {
		return nil, errors.New("必须通过 --expected-public-key 指定期望公钥（Fail-Closed）")
	}

	// 1. 提前加载私钥并完成 Fail-Closed 公钥断言，失败时绝不触碰目标文件。
	priv, err := LoadEd25519PrivateKey(opts.SignKey)
	if err != nil {
		return nil, fmt.Errorf("加载 Ed25519 私钥失败: %w", err)
	}
	pubHex, err := VerifyExpectedPublicKey(priv, opts.ExpectedPublicKey)
	if err != nil {
		return nil, err
	}

	// 2. 读取并解析当前 main 的 registry.json。
	mainRaw, err := os.ReadFile(regPath)
	if err != nil {
		return nil, fmt.Errorf("读取主索引 %s 失败: %w", regPath, err)
	}
	var mainIdx pluginsdk.RegistryIndex
	if err := json.Unmarshal(mainRaw, &mainIdx); err != nil {
		return nil, fmt.Errorf("解析主索引 %s 失败: %w", regPath, err)
	}
	if err := mainIdx.Validate(); err != nil {
		return nil, fmt.Errorf("主索引 %s Schema 校验失败: %w", regPath, err)
	}

	// 保存合并前的官方插件列表深拷贝，写入前用于二次不变量断言，确保绝不意外改写官方 plugins。
	origPluginsJSON, err := json.Marshal(mainIdx.Plugins)
	if err != nil {
		return nil, fmt.Errorf("序列化原始官方插件快照失败: %w", err)
	}

	// 3. 可选：安全合并外部 PR 的 verified_publishers。
	if mergePath := strings.TrimSpace(opts.MergeFromPath); mergePath != "" {
		prIdx, err := loadRegistryIndexFile(mergePath, "PR 索引")
		if err != nil {
			return nil, err
		}
		var prBaseIdx *pluginsdk.RegistryIndex
		if basePath := strings.TrimSpace(opts.PRBasePath); basePath != "" {
			prBaseIdx, err = loadRegistryIndexFile(basePath, "PR 分叉基线索引")
			if err != nil {
				return nil, err
			}
		}
		mergedPublishers, err := MergeVerifiedPublishers(&mainIdx, prIdx, prBaseIdx)
		if err != nil {
			return nil, err
		}
		mainIdx.VerifiedPublishers = mergedPublishers
	} else {
		if strings.TrimSpace(opts.PRBasePath) != "" {
			return nil, errors.New("--pr-base-registry 仅可与 --merge-publishers-from 配合使用")
		}
		if len(mainIdx.VerifiedPublishers) > 0 {
			validated, err := ValidateVerifiedPublishers(mainIdx.VerifiedPublishers)
			if err != nil {
				return nil, fmt.Errorf("主索引现有 verified_publishers 校验失败: %w", err)
			}
			mainIdx.VerifiedPublishers = validated
		}
	}

	// 4. 推进 updated_at 至当前 UTC RFC3339 时间，严格保证单调不减（>= 原 updated_at）。
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	nextUpdatedAt, err := AdvanceUpdatedAt(mainIdx.UpdatedAt, nowFn())
	if err != nil {
		return nil, err
	}
	mainIdx.UpdatedAt = nextUpdatedAt

	// 5. 最终完整校验：Schema + 认证发布者 + 官方插件列表零改写不变量。
	if err := mainIdx.Validate(); err != nil {
		return nil, fmt.Errorf("最终索引 Schema 校验失败: %w", err)
	}
	if len(mainIdx.VerifiedPublishers) > 0 {
		if _, err := ValidateVerifiedPublishers(mainIdx.VerifiedPublishers); err != nil {
			return nil, fmt.Errorf("最终 verified_publishers 校验失败: %w", err)
		}
	}
	finalPluginsJSON, err := json.Marshal(mainIdx.Plugins)
	if err != nil {
		return nil, fmt.Errorf("序列化最终官方插件快照失败: %w", err)
	}
	if !bytes.Equal(origPluginsJSON, finalPluginsJSON) {
		return nil, errors.New("安全不变量违规：官方 plugins 列表发生非预期变更，已中止写入")
	}

	// 6. 与 mp-plugin-pack 保持完全一致的输出格式：2 空格缩进 + 末尾 LF。
	regBytes, err := json.MarshalIndent(mainIdx, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("序列化最终索引失败: %w", err)
	}
	regBytes = append(regBytes, '\n')

	// 7. 对最终写入磁盘的原始字节流执行 Ed25519 签名（标准单行 Base64 + \n）。
	sig := ed25519.Sign(priv, regBytes)
	sigBytes := []byte(base64.StdEncoding.EncodeToString(sig) + "\n")

	if err := writeFileAtomic(regPath, regBytes, 0o644); err != nil {
		return nil, fmt.Errorf("原子写入 %s 失败: %w", regPath, err)
	}
	if err := writeFileAtomic(sigPath, sigBytes, 0o644); err != nil {
		return nil, fmt.Errorf("原子写入签名文件 %s 失败: %w", sigPath, err)
	}

	// 8. 立即重新读盘交叉验签自检，并验证磁盘内容与内存产出逐字节一致且可通过 Schema 校验。
	diskRegBytes, err := os.ReadFile(regPath)
	if err != nil {
		return nil, fmt.Errorf("重读已写入索引 %s 失败: %w", regPath, err)
	}
	if !bytes.Equal(diskRegBytes, regBytes) {
		return nil, errors.New("磁盘重读校验失败：registry.json 字节流与预期不一致")
	}
	var diskIdx pluginsdk.RegistryIndex
	if err := json.Unmarshal(diskRegBytes, &diskIdx); err != nil {
		return nil, fmt.Errorf("磁盘重读索引 JSON 解析失败: %w", err)
	}
	if err := diskIdx.Validate(); err != nil {
		return nil, fmt.Errorf("磁盘重读索引 Schema 校验失败: %w", err)
	}
	if err := VerifySignatureFile(pubHex, regPath, sigPath); err != nil {
		return nil, fmt.Errorf("重读磁盘 Ed25519 交叉验签自检失败: %w", err)
	}

	return &Result{
		RegistryPath:           regPath,
		SigPath:                sigPath,
		RegistryBytes:          len(diskRegBytes),
		PluginCount:            len(diskIdx.Plugins),
		VerifiedPublisherCount: len(diskIdx.VerifiedPublishers),
		UpdatedAt:              diskIdx.UpdatedAt,
		PublicKeyHex:           pubHex,
	}, nil
}

func loadRegistryIndexFile(path, label string) (*pluginsdk.RegistryIndex, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取%s %s 失败: %w", label, path, err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("%s %s 不能为空", label, path)
	}
	var idx pluginsdk.RegistryIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("解析%s %s 失败: %w", label, path, err)
	}
	return &idx, nil
}

// MergeVerifiedPublishers 将外部 PR 中的 verified_publishers 安全合并到当前 main 索引。
// 始终保留 mainIdx 的 plugins 与元信息，绝不信任或采纳外部 PR 的 plugins 字段。
// 当提供 prBaseIdx 时，额外做严格差分审计：
//   - PR 相对分叉基线不得改动 schema_version、name、description 或 plugins；
//   - PR 相对分叉基线不得删除已有 verified_publishers；
//   - 仅将 PR 相对分叉基线新增或更新的 verified_publishers 合入 mainIdx，避免旧分支回滚 main 上已有更新。
func MergeVerifiedPublishers(mainIdx, prIdx, prBaseIdx *pluginsdk.RegistryIndex) ([]pluginsdk.VerifiedPublisher, error) {
	if mainIdx == nil || prIdx == nil {
		return nil, errors.New("合并参数 mainIdx 与 prIdx 不能为空")
	}

	existingMain, err := ValidateVerifiedPublishers(mainIdx.VerifiedPublishers)
	if err != nil {
		return nil, fmt.Errorf("主索引现有 verified_publishers 非法: %w", err)
	}
	prPublishers, err := ValidateVerifiedPublishers(prIdx.VerifiedPublishers)
	if err != nil {
		return nil, fmt.Errorf("PR verified_publishers 校验失败: %w", err)
	}

	var incoming []pluginsdk.VerifiedPublisher
	if prBaseIdx != nil {
		if err := assertPROnlyChangedVerifiedPublishers(prBaseIdx, prIdx); err != nil {
			return nil, err
		}
		basePublishers, err := ValidateVerifiedPublishers(prBaseIdx.VerifiedPublishers)
		if err != nil {
			return nil, fmt.Errorf("PR 分叉基线 verified_publishers 非法: %w", err)
		}
		baseByID := make(map[string]pluginsdk.VerifiedPublisher, len(basePublishers))
		for _, p := range basePublishers {
			baseByID[p.ID] = p
		}
		prByID := make(map[string]pluginsdk.VerifiedPublisher, len(prPublishers))
		for _, p := range prPublishers {
			prByID[p.ID] = p
		}
		// 禁止外部 PR 删除既有认证发布者（吊销应由维护者直接修改 main 并纯重签）。
		for id := range baseByID {
			if _, stillExists := prByID[id]; !stillExists {
				return nil, fmt.Errorf("安全策略拒绝：外部 PR 试图移除既有认证发布者 %q", id)
			}
		}
		for _, p := range prPublishers {
			prev, existed := baseByID[p.ID]
			if !existed || prev != p {
				incoming = append(incoming, p)
			}
		}
		if len(incoming) == 0 {
			return nil, errors.New("外部 PR 未新增或修改任何 verified_publishers 条目")
		}
	} else {
		if len(prPublishers) == 0 {
			return nil, errors.New("PR 索引中未包含任何 verified_publishers 条目")
		}
		incoming = prPublishers
	}

	// 按 id 合并去重：已有同 id 原地更新，新条目按 PR 顺序追加。
	merged := make([]pluginsdk.VerifiedPublisher, len(existingMain))
	copy(merged, existingMain)
	indexByID := make(map[string]int, len(merged))
	for i, p := range merged {
		indexByID[p.ID] = i
	}
	for _, p := range incoming {
		if idx, exists := indexByID[p.ID]; exists {
			merged[idx] = p
		} else {
			indexByID[p.ID] = len(merged)
			merged = append(merged, p)
		}
	}

	// 对合并后的完整列表做一次全量复核（如检测新条目与既有条目 registry_url 冲突）。
	validated, err := ValidateVerifiedPublishers(merged)
	if err != nil {
		return nil, fmt.Errorf("合并后 verified_publishers 校验失败: %w", err)
	}
	return validated, nil
}

func assertPROnlyChangedVerifiedPublishers(prBase, prHead *pluginsdk.RegistryIndex) error {
	if prBase.SchemaVersion != prHead.SchemaVersion {
		return fmt.Errorf("安全策略拒绝：外部 PR 修改了 schema_version（%d -> %d）", prBase.SchemaVersion, prHead.SchemaVersion)
	}
	if prBase.Name != prHead.Name {
		return fmt.Errorf("安全策略拒绝：外部 PR 修改了官方源名称 name（%q -> %q）", prBase.Name, prHead.Name)
	}
	if prBase.Description != prHead.Description {
		return errors.New("安全策略拒绝：外部 PR 修改了官方源 description")
	}
	if !reflect.DeepEqual(prBase.Plugins, prHead.Plugins) {
		return errors.New("安全策略拒绝：外部 PR 改写了官方 plugins 列表（认证发布者 PR 仅允许修改 verified_publishers）")
	}
	return nil
}

// ValidateVerifiedPublishers 校验认证发布者数组：逐条校验字段格式、规范化 public_key 为小写 hex，并拒绝重复 id 或重复 registry_url。
func ValidateVerifiedPublishers(list []pluginsdk.VerifiedPublisher) ([]pluginsdk.VerifiedPublisher, error) {
	if len(list) == 0 {
		return nil, nil
	}
	out := make([]pluginsdk.VerifiedPublisher, 0, len(list))
	seenID := make(map[string]struct{}, len(list))
	seenURL := make(map[string]string, len(list))
	for i, raw := range list {
		normalized, err := ValidateVerifiedPublisher(raw)
		if err != nil {
			return nil, fmt.Errorf("verified_publishers[%d]: %w", i, err)
		}
		if _, dup := seenID[normalized.ID]; dup {
			return nil, fmt.Errorf("verified_publishers[%d]: 存在重复的发布者 id %q", i, normalized.ID)
		}
		seenID[normalized.ID] = struct{}{}

		urlKey := strings.TrimRight(normalized.RegistryURL, "/")
		if prevID, dup := seenURL[urlKey]; dup {
			return nil, fmt.Errorf("verified_publishers[%d](%s): registry_url 与发布者 %q 重复", i, normalized.ID, prevID)
		}
		seenURL[urlKey] = normalized.ID
		out = append(out, normalized)
	}
	return out, nil
}

// ValidateVerifiedPublisher 严格校验单条认证发布者元数据。
func ValidateVerifiedPublisher(p pluginsdk.VerifiedPublisher) (pluginsdk.VerifiedPublisher, error) {
	if p.ID == "" || p.ID != strings.TrimSpace(p.ID) || !validPublisherIDRe.MatchString(p.ID) {
		return pluginsdk.VerifiedPublisher{}, fmt.Errorf("非法的发布者 id %q（必须匹配 ^[a-z0-9][a-z0-9._-]{0,63}$）", p.ID)
	}
	if strings.TrimSpace(p.Name) == "" || p.Name != strings.TrimSpace(p.Name) || containsControlChar(p.Name) {
		return pluginsdk.VerifiedPublisher{}, fmt.Errorf("发布者 %q 的 name 不能为空且不得包含首尾空白或控制字符", p.ID)
	}
	if err := ValidatePublisherRegistryURL(p.RegistryURL); err != nil {
		return pluginsdk.VerifiedPublisher{}, fmt.Errorf("发布者 %q 的 registry_url 非法: %w", p.ID, err)
	}
	pubKeyHex, err := validateEd25519PublicKeyHex(p.PublicKey)
	if err != nil {
		return pluginsdk.VerifiedPublisher{}, fmt.Errorf("发布者 %q 的 public_key 非法: %w", p.ID, err)
	}
	return pluginsdk.VerifiedPublisher{
		ID:          p.ID,
		Name:        p.Name,
		RegistryURL: p.RegistryURL,
		PublicKey:   pubKeyHex,
	}, nil
}

// ValidatePublisherRegistryURL 校验认证发布者 registry_url 必须为合法公网 https:// URL，无 userinfo、非内网/本机地址。
func ValidatePublisherRegistryURL(rawURL string) error {
	if rawURL == "" || rawURL != strings.TrimSpace(rawURL) || containsControlChar(rawURL) || strings.ContainsAny(rawURL, " \t\r\n") {
		return errors.New("不能为空且不得包含空白或控制字符")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("URL 解析失败: %w", err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("必须使用 https:// 协议，收到 %q", u.Scheme)
	}
	if u.Opaque != "" {
		return errors.New("不支持非标准不透明 URL")
	}
	if u.User != nil {
		return errors.New("禁止在 URL 中包含 userinfo（用户名/密码）")
	}
	if u.Fragment != "" {
		return errors.New("registry_url 不允许包含 fragment (#...)")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return errors.New("缺少合法主机名")
	}
	if isForbiddenInternalHost(host) {
		return fmt.Errorf("禁止使用本机、内网或保留地址主机名: %q", host)
	}
	return nil
}

func isForbiddenInternalHost(host string) bool {
	if host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".home.arpa") ||
		strings.HasSuffix(host, ".lan") ||
		strings.HasSuffix(host, ".localdomain") {
		return true
	}

	// 检查是否为字面 IP 地址（含 IPv6 zone / IPv4-mapped IPv6）
	ipStr := host
	if zoneIdx := strings.IndexByte(ipStr, '%'); zoneIdx >= 0 {
		// 带 zone 的链路本地 IPv6 一定是内网地址
		return true
	}
	if addr, err := netip.ParseAddr(ipStr); err == nil {
		addr = addr.Unmap()
		if addr.IsLoopback() ||
			addr.IsPrivate() ||
			addr.IsLinkLocalUnicast() ||
			addr.IsLinkLocalMulticast() ||
			addr.IsMulticast() ||
			addr.IsUnspecified() ||
			addr.IsInterfaceLocalMulticast() {
			return true
		}
		// 拒绝 CGNAT (100.64.0.0/10)、保留网段 (0.0.0.0/8, 192.0.0.0/24, 192.0.2.0/24, 198.18.0.0/15, 198.51.100.0/24, 203.0.113.0/24, 240.0.0.0/4) 与 IPv6 文档/保留段
		if addr.Is4() {
			b := addr.As4()
			if b[0] == 0 ||
				(b[0] == 100 && b[1] >= 64 && b[1] <= 127) ||
				(b[0] == 192 && b[1] == 0 && b[2] == 0) ||
				(b[0] == 192 && b[1] == 0 && b[2] == 2) ||
				(b[0] == 198 && (b[1] == 18 || b[1] == 19)) ||
				(b[0] == 198 && b[1] == 51 && b[2] == 100) ||
				(b[0] == 203 && b[1] == 0 && b[2] == 113) ||
				b[0] >= 240 {
				return true
			}
		} else {
			// 2001:db8::/32 文档地址段
			b := addr.As16()
			if b[0] == 0x20 && b[1] == 0x01 && b[2] == 0x0d && b[3] == 0xb8 {
				return true
			}
		}
		return false
	}

	// 拒绝无点号的单标签内网主机名（如 metadata、redis、intranet）
	if !strings.Contains(host, ".") {
		return true
	}
	return false
}

func validateEd25519PublicKeyHex(raw string) (string, error) {
	if raw == "" || raw != strings.TrimSpace(raw) {
		return "", errors.New("公钥不能为空且不得包含首尾空白")
	}
	if len(raw) != ed25519.PublicKeySize*2 {
		return "", fmt.Errorf("必须为 64 位 hex 字符串（32 字节 Ed25519 公钥），实际长度 %d", len(raw))
	}
	decoded, err := hex.DecodeString(raw)
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return "", errors.New("不是合法的 64 位十六进制字符串")
	}
	allZero := true
	for _, b := range decoded {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return "", errors.New("不允许全零 Ed25519 公钥")
	}
	return strings.ToLower(raw), nil
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// AdvanceUpdatedAt 将 updated_at 推进至当前 UTC RFC3339 时间，并保证结果严格不早于 prevRaw。
func AdvanceUpdatedAt(prevRaw string, now time.Time) (string, error) {
	candidate := now.UTC().Truncate(time.Second)
	prevTrimmed := strings.TrimSpace(prevRaw)
	if prevTrimmed != "" {
		prevTime, err := parseRFC3339(prevTrimmed)
		if err != nil {
			return "", fmt.Errorf("原有 updated_at %q 不是合法的 RFC3339 时间: %w", prevRaw, err)
		}
		prevUTC := prevTime.UTC()
		if candidate.Before(prevUTC) {
			// 若系统时钟早于原时间戳（或原时间戳含亚秒部分），钳位至不早于 prevUTC 的整秒，防止宿主缓存因时间回退拒收。
			clamped := prevUTC.Truncate(time.Second)
			if clamped.Before(prevUTC) {
				clamped = clamped.Add(time.Second)
			}
			candidate = clamped
		}
		if candidate.Before(prevUTC) {
			return "", fmt.Errorf("updated_at 单调性断言失败: 新时间 %s 早于原时间 %s", candidate.Format(time.RFC3339), prevUTC.Format(time.RFC3339Nano))
		}
	}
	return candidate.Format(time.RFC3339), nil
}

func parseRFC3339(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

// LoadEd25519PrivateKey 100% 兼容主仓 pluginctl.loadEd25519PrivateKey，并额外兼容原始 32B 种子 / 64B 私钥二进制文件。
// 解析优先级：hex (64/128 字符) -> base64 (Std/RawStd/URL/RawURL) -> raw 原始字节 (32B/64B)。
func LoadEd25519PrivateKey(input string) (ed25519.PrivateKey, error) {
	trimmedInput := strings.TrimSpace(input)
	if trimmedInput == "" {
		return nil, errors.New("私钥输入不能为空")
	}

	var fileBytes []byte
	rawText := trimmedInput
	if st, err := os.Stat(trimmedInput); err == nil && !st.IsDir() {
		b, rErr := os.ReadFile(trimmedInput)
		if rErr != nil {
			return nil, rErr
		}
		fileBytes = b
		rawText = strings.TrimSpace(string(b))
	}

	if b, err := hex.DecodeString(rawText); err == nil {
		if len(b) == ed25519.PrivateKeySize || len(b) == ed25519.SeedSize {
			return NormalizeEd25519PrivateKey(b)
		}
	}
	for _, dec := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := dec.DecodeString(rawText); err == nil {
			if len(b) == ed25519.PrivateKeySize || len(b) == ed25519.SeedSize {
				return NormalizeEd25519PrivateKey(b)
			}
		}
	}
	if len(fileBytes) == ed25519.PrivateKeySize || len(fileBytes) == ed25519.SeedSize {
		return NormalizeEd25519PrivateKey(fileBytes)
	}
	return nil, errors.New("无法解析 Ed25519 私钥（支持 64 字节私钥或 32 字节种子的 hex/base64/raw 文件或字符串）")
}

// NormalizeEd25519PrivateKey 与主仓 pluginctl.normalizeEd25519PrivateKey 保持 100% 一致。
func NormalizeEd25519PrivateKey(raw []byte) (ed25519.PrivateKey, error) {
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		derived := ed25519.NewKeyFromSeed(raw[:ed25519.SeedSize])
		if !bytes.Equal(derived[ed25519.SeedSize:], raw[ed25519.SeedSize:]) {
			return nil, errors.New("无效的 64 字节 Ed25519 私钥：公钥段与种子不匹配")
		}
		out := make(ed25519.PrivateKey, ed25519.PrivateKeySize)
		copy(out, raw)
		return out, nil
	default:
		return nil, fmt.Errorf("无效的 Ed25519 私钥长度: %d（期望 32 字节种子或 64 字节私钥）", len(raw))
	}
}

// VerifyExpectedPublicKey 执行 Fail-Closed 公钥断言：校验私钥派生公钥是否命中期望公钥集合。
func VerifyExpectedPublicKey(priv ed25519.PrivateKey, expectedHexList string) (string, error) {
	normalized, err := NormalizeEd25519PrivateKey(priv)
	if err != nil {
		return "", err
	}
	var expected []string
	for _, part := range strings.Split(expectedHexList, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		validKey, err := validateEd25519PublicKeyHex(part)
		if err != nil {
			return "", fmt.Errorf("期望公钥参数无效 (%q): %w", part, err)
		}
		expected = append(expected, validKey)
	}
	if len(expected) == 0 {
		return "", errors.New("期望公钥列表不能为空（Fail-Closed）")
	}

	pubHex := strings.ToLower(hex.EncodeToString(normalized.Public().(ed25519.PublicKey)))
	for _, want := range expected {
		if pubHex == want {
			return pubHex, nil
		}
	}
	return "", fmt.Errorf("签名私钥派生公钥 %s... 与期望公钥不匹配，已 Fail-Closed 中止", pubHex[:16])
}

// VerifySignatureFile 重新读取磁盘上的 registry.json 与 registry.json.sig，用标准单行 Base64 解码并执行 ed25519.Verify。
func VerifySignatureFile(pubKeyHex string, regPath, sigPath string) error {
	validPubHex, err := validateEd25519PublicKeyHex(pubKeyHex)
	if err != nil {
		return fmt.Errorf("验签公钥非法: %w", err)
	}
	pubRaw, err := hex.DecodeString(validPubHex)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(regPath)
	if err != nil {
		return fmt.Errorf("读取索引文件失败: %w", err)
	}
	sigRaw, err := os.ReadFile(sigPath)
	if err != nil {
		return fmt.Errorf("读取签名文件失败: %w", err)
	}
	if !bytes.HasSuffix(sigRaw, []byte("\n")) {
		return errors.New("签名文件格式无效：缺少末尾 LF 换行符")
	}
	trimmed := strings.TrimSuffix(string(sigRaw), "\n")
	if strings.ContainsAny(trimmed, "\r\n") {
		return errors.New("签名文件格式无效：期望标准单行 Base64")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return fmt.Errorf("签名文件 Base64 解码失败（期望 64 字节签名）")
	}
	if !ed25519.Verify(ed25519.PublicKey(pubRaw), data, sigBytes) {
		return errors.New("ed25519.Verify 验签不通过")
	}
	return nil
}

func writeFileAtomic(targetPath string, content []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".resign-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
