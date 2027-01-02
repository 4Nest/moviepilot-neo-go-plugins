package main

import (
	"testing"
	"time"
)

const sampleDoubanFeed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/">
<channel>
  <title>豆友Test 的收藏</title>
  <item>
    <title>想看人间中毒</title>
    <link>https://movie.douban.com/subject/25700838/</link>
    <description><![CDATA[<table><tr><td><a href="https://movie.douban.com/subject/25700838/" title="인간중독"><img src="https://img3.doubanio.com/view/photo/s_ratio_poster/public/p2208681237.jpg" alt="인간중독"></a></td></tr></table>]]></description>
    <dc:creator>豆友Test</dc:creator>
    <pubDate>Thu, 24 Sep 2026 16:14:05 GMT</pubDate>
  </item>
  <item>
    <title>看过恩娇</title>
    <link>https://movie.douban.com/subject/6710798/</link>
    <pubDate>Wed, 23 Sep 2026 06:37:50 GMT</pubDate>
  </item>
  <item>
    <title>想看某本书</title>
    <link>https://book.douban.com/subject/1234567/</link>
    <pubDate>Wed, 23 Sep 2026 06:37:50 GMT</pubDate>
  </item>
</channel>
</rss>`

func TestParseDoubanFeed_FiltersWishAndExtractsFields(t *testing.T) {
	items, err := parseDoubanFeed([]byte(sampleDoubanFeed))
	if err != nil {
		t.Fatalf("解析 RSS 失败: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("应只保留 1 条「想看」电影条目，实际 %d: %+v", len(items), items)
	}
	it := items[0]
	if it.Title != "人间中毒" || it.DoubanID != "25700838" {
		t.Fatalf("标题/豆瓣 ID 解析异常: %+v", it)
	}
	if it.Nickname != "豆友Test" {
		t.Fatalf("昵称解析异常: %q", it.Nickname)
	}
	if it.Poster == "" {
		t.Fatalf("应提取描述中的海报地址")
	}
	if it.PubDate == nil || it.PubDate.Year() != 2026 {
		t.Fatalf("发布时间解析异常: %v", it.PubDate)
	}
}

func TestParseFeedPubDate_Formats(t *testing.T) {
	got := parseFeedPubDate("Thu, 24 Sep 2026 16:14:05 GMT")
	if got == nil || got.UTC().Format(time.RFC3339) != "2026-09-24T16:14:05Z" {
		t.Fatalf("RFC1123 解析异常: %v", got)
	}
	if parseFeedPubDate("") != nil {
		t.Fatalf("空日期应返回 nil")
	}
}

func TestExtractDoubanSubjectID(t *testing.T) {
	cases := map[string]string{
		"https://movie.douban.com/subject/25700838/": "25700838",
		"https://movie.douban.com/subject/6710798":   "6710798",
		"https://movie.douban.com/":                  "",
	}
	for in, want := range cases {
		if got := extractDoubanSubjectID(in); got != want {
			t.Errorf("extractDoubanSubjectID(%q) = %q, want %q", in, got, want)
		}
	}
}
