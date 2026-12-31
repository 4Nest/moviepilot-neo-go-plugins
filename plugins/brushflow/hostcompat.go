package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

const (
	hostFeatureDownloaderFiles         = "downloader.files.v1"
	hostFeatureDownloaderAddSkipSystem = "downloader.add.skip_system_tags.v1"
)

// downloaderFileItem 与宿主 downloader.files.v1 协议中的文件条目保持同构。
// 官方插件库当前锁定的 pluginsdk 尚未包含该类型，因此在此保留本地定义。
type downloaderFileItem struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
}

type downloaderFilesRequest struct {
	Downloader string `json:"downloader"`
	Hash       string `json:"hash"`
}

type downloaderFilesResponse struct {
	Downloader string               `json:"downloader"`
	Hash       string               `json:"hash"`
	Files      []downloaderFileItem `json:"files"`
}

type addTorrentCompatRequest struct {
	pluginsdk.AddTorrentRequest
	SkipSystemTags bool `json:"skip_system_tags,omitempty"`
}

// rawHostJSON 直接调用插件宿主桥接端点，仅用于官方 pluginsdk 尚未覆盖的新协议字段。
// 连接凭据来自宿主注入的 MP_HOST_SOCKET / MP_HOST_TOKEN，权限仍由宿主桥接层校验。
func rawHostJSON(ctx context.Context, method, path string, reqBody any, out any, timeout time.Duration) error {
	socket := strings.TrimSpace(os.Getenv(pluginsdk.EnvHostSocket))
	token := strings.TrimSpace(os.Getenv(pluginsdk.EnvHostToken))
	if socket == "" || token == "" {
		return errors.New("宿主桥接凭据不可用")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns:    2,
		IdleConnTimeout: 30 * time.Second,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: timeout}

	var body io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("编码宿主请求失败: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://plugin-host"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set(pluginsdk.HeaderPluginToken, token)
	req.Header.Set(pluginsdk.HeaderMPPluginToken, token)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("调用宿主 %s %s 失败: %w", method, path, err)
	}
	defer resp.Body.Close()
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("读取宿主响应失败: %w", err)
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("宿主返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}
	if out != nil && len(rawResp) > 0 {
		if err := json.Unmarshal(rawResp, out); err != nil {
			return fmt.Errorf("解码宿主响应失败: %w", err)
		}
	}
	return nil
}

// listDownloaderFilesCompat 读取指定种子的文件清单；宿主未宣告 downloader.files.v1 时调用方不应进入此路径。
func listDownloaderFilesCompat(ctx context.Context, host *pluginsdk.HostClient, downloader, hash string) ([]downloaderFileItem, error) {
	if host == nil {
		return nil, errors.New("宿主未连接")
	}
	var out downloaderFilesResponse
	req := downloaderFilesRequest{Downloader: strings.TrimSpace(downloader), Hash: strings.TrimSpace(hash)}
	if err := rawHostJSON(ctx, http.MethodPost, "/host/v1/downloaders/files", req, &out, 30*time.Second); err != nil {
		return nil, err
	}
	return out.Files, nil
}

// addTorrentCompat 在宿主支持 skip_system_tags 时通过兼容调用跳过系统标签；
// 否则退回 SDK 标准加种，由调用方在加种后立即覆盖标签。
func addTorrentCompat(
	ctx context.Context,
	host *pluginsdk.HostClient,
	req pluginsdk.AddTorrentRequest,
	skipSystemTags bool,
	supportsSkip bool,
) (*pluginsdk.AddTorrentResponse, bool, error) {
	if host == nil {
		return nil, false, errors.New("宿主未连接")
	}
	if skipSystemTags && supportsSkip {
		var out pluginsdk.AddTorrentResponse
		body := addTorrentCompatRequest{AddTorrentRequest: req, SkipSystemTags: true}
		if err := rawHostJSON(ctx, http.MethodPost, "/host/v1/downloaders/add", body, &out, 3*time.Minute); err == nil {
			return &out, true, nil
		} else {
			log.Printf("[BrushFlow] 宿主 skip_system_tags 兼容调用失败，回退标准加种: %v", err)
		}
	}
	resp, err := host.AddTorrent(ctx, req)
	return resp, false, err
}
