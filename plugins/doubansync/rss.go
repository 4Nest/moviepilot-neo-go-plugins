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

// parseDoubanFeed 解析豆瓣「我的收藏」RSS，只保留「想看」条目并提取豆瓣条目 ID。
func parseDoubanFeed(raw []byte) ([]FeedItem, error) {
	cleaned := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	var doc doubanFeedDoc
	dec := xml.NewDecoder(bytes.NewReader(cleaned))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	out := make([]FeedItem, 0, len(doc.Channel.Items))
	for _, it := range doc.Channel.Items {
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
		doubanID := extractDoubanSubjectID(link)
		if doubanID == "" {
			continue
		}
		if u, err := url.Parse(link); err == nil && u != nil {
			host := strings.ToLower(u.Hostname())
			if strings.HasPrefix(host, "book.") || strings.HasPrefix(host, "music.") {
				continue
			}
		}
		nickname := strings.TrimSpace(firstNonEmpty(it.CreatorNS, it.Creator, it.Author))
		poster := ""
		if m := reFeedPoster.FindStringSubmatch(it.Description); len(m) >= 2 {
			poster = strings.TrimSpace(html.UnescapeString(m[1]))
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
