package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	if err := runCLI(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func runCLI(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("resign-registry", flag.ContinueOnError)
	fs.SetOutput(stderr)

	registryPath := fs.String("registry", "registry.json", "当前官方 registry.json 路径")
	sigPath := fs.String("sig", "", "输出的 Ed25519 签名文件路径（默认 <registry>.sig）")
	signKey := fs.String("sign-key", "", "Ed25519 私钥文件路径或 hex/base64 字符串（必填）")
	expectedPubKey := fs.String("expected-public-key", DefaultOfficialPublicKeyHex, "期望匹配的 64 位 hex Ed25519 公钥（支持逗号分隔多把，Fail-Closed）")
	mergeFrom := fs.String("merge-publishers-from", "", "可选：从中安全提取 verified_publishers 合并的外部 PR registry.json 路径")
	prBase := fs.String("pr-base-registry", "", "可选：外部 PR 分叉基线（merge-base）的 registry.json 路径，用于严格审计 PR 未篡改非 verified_publishers 字段")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("收到未识别的位置参数: %s", strings.Join(fs.Args(), " "))
	}

	res, err := Execute(Options{
		RegistryPath:      *registryPath,
		SigPath:           *sigPath,
		SignKey:           *signKey,
		ExpectedPublicKey: *expectedPubKey,
		MergeFromPath:     *mergeFrom,
		PRBasePath:        *prBase,
	})
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(stdout, "重签完成: registry=%s (%d bytes, plugins=%d, verified_publishers=%d, updated_at=%s)\n",
		res.RegistryPath, res.RegistryBytes, res.PluginCount, res.VerifiedPublisherCount, res.UpdatedAt)
	_, _ = fmt.Fprintf(stdout, "签名已校验通过: sig=%s (pub=%s...)\n", res.SigPath, res.PublicKeyHex[:16])
	return nil
}
