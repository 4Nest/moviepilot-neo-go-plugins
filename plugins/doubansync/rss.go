package main

import (
	"bytes"
	"encoding/xml"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const maxFeedItems = 500

var (
	reDoubanSubjectID = regexp.MustCompile(`/subject/(\d+)`)
	reFeedPoster      = regexp.MustCompile(`(?is)<img[^>]+src=["']([^"']+)["']`)
	reTrailingSeason  = regexp.MustCompile(`^(?P<base>.+?)\s*(?P<season>\d{1,2})$`)
)

type FeedItem struct {
	RawTitle string     `json:"raw_title"`
	Title    string     `json:"title"`
	Link     string     `json:"link"`
	DoubanID string     `json:"douban_id"`
	Nickname string     `json:"nickname,omitempty"`
	Poster   string     `json:"poster,omitempty"`
	PubDate  *time.Time `json:"pub_date,omitempty"`
}

type doubanFeedDoc struct {
	Channel struct {
		Title string           `xml:"title"`
		Items []doubanFeedItem `xml:"item"`
	} `xml:"channel"`
}

type doubanFeedItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Description string `xml:"description"`
	CreatorNS   string `xml:"http://purl.org/dc/elements/1.1/ creator"`
	Creator     string `xml:"creator"`
	Author      string `xml:"author"`
	PubDate     string `xml:"pubDate"`
}

// sanitizeHTTPURL 仅放行显式 http:// 或 https:// 绝对 URL，拦截 javascript:/data:/相对路径等非法地址。
func sanitizeHTTPURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u == nil {
		return ""
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return ""
	}
	if strings.TrimSpace(u.Host) == "" {
		return ""
	}
	return s
}

// isAllowedDoubanMovieURL 仅放行豆瓣影视白名单域名与路径，拒绝读书/音乐及任意外部域名。
func isAllowedDoubanMovieURL(raw string) bool {
	s := strings.TrimSpace(raw)
	u, err := url.Parse(s)
	if err != nil || u == nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "movie.douban.com":
		return strings.Contains(u.Path, "/subject/")
	case "m.douban.com", "www.douban.com", "douban.com":
		return strings.Contains(u.Path, "/movie/subject/")
	default:
		return false
	}
}

// parseDoubanFeed 解析豆瓣「我的收藏」RSS，只保留「想看」影视条目并提取豆瓣条目 ID（上限 maxFeedItems 条）。
func parseDoubanFeed(raw []byte) ([]FeedItem, error) {
	cleaned := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	var doc doubanFeedDoc
	dec := xml.NewDecoder(bytes.NewReader(cleaned))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	capHint := len(doc.Channel.Items)
	if capHint > maxFeedItems {
		capHint = maxFeedItems
	}
	out := make([]FeedItem, 0, capHint)
	for _, it := range doc.Channel.Items {
		if len(out) >= maxFeedItems {
			break
		}
		rawTitle := strings.TrimSpace(html.UnescapeString(it.Title))
		runes := []rune(rawTitle)
		if len(runes) < 3 || string(runes[:2]) != "想看" {
			continue
		}
		title := strings.TrimSpace(string(runes[2:]))
		if title == "" {
			continue
		}
		link := strings.TrimSpace(it.Link)
		if !isAllowedDoubanMovieURL(link) {
			continue
		}
		doubanID := extractDoubanSubjectID(link)
		if doubanID == "" {
			continue
		}
		nickname := strings.TrimSpace(firstNonEmpty(it.CreatorNS, it.Creator, it.Author))
		poster := ""
		if m := reFeedPoster.FindStringSubmatch(it.Description); len(m) >= 2 {
			poster = sanitizeHTTPURL(html.UnescapeString(m[1]))
		}
		item := FeedItem{
			RawTitle: rawTitle,
			Title:    title,
			Link:     link,
			DoubanID: doubanID,
			Nickname: nickname,
			Poster:   poster,
		}
		if ts := parseFeedPubDate(it.PubDate); ts != nil {
			item.PubDate = ts
		}
		out = append(out, item)
	}
	return out, nil
}

func extractDoubanSubjectID(link string) string {
	if m := reDoubanSubjectID.FindStringSubmatch(link); len(m) >= 2 {
		return m[1]
	}
	trimmed := strings.TrimRight(strings.TrimSpace(link), "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) >= 2 {
		cand := strings.TrimSpace(parts[len(parts)-1])
		if isDigits(cand) {
			return cand
		}
	}
	return ""
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func parseFeedPubDate(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	layouts := []string{
		time.RFC1123,
		time.RFC1123Z,
		time.RFC822,
		time.RFC822Z,
		"Mon, 02 Jan 2006 15:04:05 -0700",
		time.RFC3339,
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u
		}
	}
	return nil
}
