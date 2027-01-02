package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type retryRSSHost struct {
	*fakeHost
	mu        sync.Mutex
	responses []*pluginsdk.RSSFetchResponse
	errs      []error
	calls     int
}

func (h *retryRSSHost) FetchRSSFeed(context.Context, pluginsdk.RSSFetchRequest) (*pluginsdk.RSSFetchResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	idx := h.calls
	h.calls++
	if idx < len(h.errs) && h.errs[idx] != nil {
		return nil, h.errs[idx]
	}
	if idx < len(h.responses) {
		return h.responses[idx], nil
	}
	return &pluginsdk.RSSFetchResponse{StatusCode: 200, Body: "<rss/>"}, nil
}

func (h *retryRSSHost) callCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

func TestFetchDoubanFeedWithRetry_Retries503ThenSuccess(t *testing.T) {
	host := &retryRSSHost{
		fakeHost: &fakeHost{},
		responses: []*pluginsdk.RSSFetchResponse{
			{StatusCode: 503, Body: "busy"},
			{StatusCode: 200, Body: "<rss/>"},
		},
	}
	resp, err := fetchDoubanFeedWithRetry(context.Background(), host, "https://example.test/feed", false, time.Millisecond)
	if err != nil || resp == nil || resp.StatusCode != 200 {
		t.Fatalf("503 后重试应成功，resp=%+v err=%v", resp, err)
	}
	if got := host.callCount(); got != 2 {
		t.Fatalf("应请求 2 次，实际 %d 次", got)
	}
}

func TestFetchDoubanFeedWithRetry_RetriesTimeoutThenSuccess(t *testing.T) {
	host := &retryRSSHost{
		fakeHost: &fakeHost{},
		errs:     []error{errors.New("宿主返回错误 (502): RSS 请求超时")},
		responses: []*pluginsdk.RSSFetchResponse{
			nil,
			{StatusCode: 200, Body: "<rss/>"},
		},
	}
	resp, err := fetchDoubanFeedWithRetry(context.Background(), host, "https://example.test/feed", false, time.Millisecond)
	if err != nil || resp == nil || resp.StatusCode != 200 {
		t.Fatalf("超时后重试应成功，resp=%+v err=%v", resp, err)
	}
	if got := host.callCount(); got != 2 {
		t.Fatalf("应请求 2 次，实际 %d 次", got)
	}
}

func TestFetchDoubanFeedWithRetry_DoesNotRetry404(t *testing.T) {
	host := &retryRSSHost{
		fakeHost: &fakeHost{},
		responses: []*pluginsdk.RSSFetchResponse{
			{StatusCode: 404, Body: "not found"},
		},
	}
	resp, err := fetchDoubanFeedWithRetry(context.Background(), host, "https://example.test/feed", false, time.Millisecond)
	if err != nil || resp == nil || resp.StatusCode != 404 {
		t.Fatalf("404 应原样返回，resp=%+v err=%v", resp, err)
	}
	if got := host.callCount(); got != 1 {
		t.Fatalf("404 不应重试，实际请求 %d 次", got)
	}
}

func TestFetchDoubanFeedWithRetry_DoesNotRetryHost4xxErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"host-400", errors.New("宿主返回错误 (400): bad request")},
		{"host-403", errors.New("宿主返回错误 (403): forbidden")},
		{"err-forbidden", pluginsdk.ErrForbidden},
		{"err-policy", pluginsdk.ErrPolicyBlocked},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host := &retryRSSHost{
				fakeHost: &fakeHost{},
				errs:     []error{tc.err},
			}
			_, err := fetchDoubanFeedWithRetry(context.Background(), host, "https://example.test/feed", false, time.Millisecond)
			if err == nil {
				t.Fatalf("预期返回错误")
			}
			if got := host.callCount(); got != 1 {
				t.Fatalf("%s 不应重试，实际请求 %d 次", tc.name, got)
			}
		})
	}
}
