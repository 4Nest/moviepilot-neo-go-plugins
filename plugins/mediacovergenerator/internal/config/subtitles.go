package config

import "strings"

var builtinSubtitles = map[string]string{
	"电影":      "MOVIES",
	"精选电影":    "FEATURED MOVIES",
	"热门电影":    "POPULAR MOVIES",
	"华语电影":    "CHINESE MOVIES",
	"国产电影":    "CHINESE MOVIES",
	"港台电影":    "HK & TW MOVIES",
	"欧美电影":    "WESTERN MOVIES",
	"日韩电影":    "ASIAN MOVIES",
	"外语电影":    "FOREIGN MOVIES",
	"动画电影":    "ANIMATED MOVIES",
	"剧场版":     "THEATRICAL",
	"4K电影":    "4K MOVIES",
	"4k电影":    "4K MOVIES",
	"原盘电影":    "BLU-RAY MOVIES",
	"蓝光原盘":    "BLU-RAY",
	"电视剧":     "TV SHOWS",
	"剧集":      "TV SHOWS",
	"连续剧":     "TV SERIES",
	"国产剧":     "CHINESE DRAMAS",
	"华语剧":     "CHINESE DRAMAS",
	"美剧":      "US DRAMAS",
	"欧美剧":     "WESTERN DRAMAS",
	"英剧":      "UK DRAMAS",
	"日剧":      "JAPANESE DRAMAS",
	"韩剧":      "KOREAN DRAMAS",
	"港剧":      "HK DRAMAS",
	"台剧":      "TW DRAMAS",
	"日韩剧":     "ASIAN DRAMAS",
	"泰剧":      "THAI DRAMAS",
	"4K剧集":    "4K TV SHOWS",
	"动漫":      "ANIME",
	"动画":      "ANIMATION",
	"番剧":      "ANIME SERIES",
	"新番":      "NEW ANIME",
	"日漫":      "JAPANESE ANIME",
	"国漫":      "CHINESE ANIME",
	"欧美动漫":    "WESTERN ANIMATION",
	"儿童":      "KIDS",
	"少儿":      "KIDS",
	"亲子":      "FAMILY & KIDS",
	"纪录片":     "DOCUMENTARIES",
	"记录片":     "DOCUMENTARIES",
	"自然纪录片":   "NATURE DOCS",
	"综艺":      "VARIETY SHOWS",
	"真人秀":     "REALITY SHOWS",
	"晚会":      "GALA SHOWS",
	"音乐":      "MUSIC",
	"音乐视频":    "MUSIC VIDEOS",
	"MV":      "MUSIC VIDEOS",
	"演唱会":     "CONCERTS",
	"现场演出":    "LIVE CONCERTS",
	"合集":      "COLLECTIONS",
	"精选合集":    "COLLECTIONS",
	"系列合集":    "COLLECTIONS",
	"播放列表":    "PLAYLISTS",
	"家庭视频":    "HOME VIDEOS",
	"照片":      "PHOTOS",
	"短片":      "SHORT FILMS",
	"微电影":     "SHORT FILMS",
	"体育":      "SPORTS",
	"赛事":      "SPORTS",
	"教学":      "EDUCATION",
	"课程":      "COURSES",
	"公开课":     "OPEN COURSES",
	"戏曲":      "OPERA",
	"相声":      "CROSSTALK",
	"有声书":     "AUDIOBOOKS",
	"播客":      "PODCASTS",
	"未分类":     "UNCATEGORIZED",
	"Movies":  "MOVIES",
	"TV":      "TV SHOWS",
	"TVShows": "TV SHOWS",
	"Anime":   "ANIME",
	"Music":   "MUSIC",
}

// BuiltinSubtitles returns a fresh copy of the built-in library subtitle dictionary.
func BuiltinSubtitles() map[string]string {
	out := make(map[string]string, len(builtinSubtitles))
	for k, v := range builtinSubtitles {
		out[k] = v
	}
	return out
}

// LookupBuiltinSubtitle resolves a default English subtitle from library name or collection_type.
func LookupBuiltinSubtitle(libraryName, collectionType string) string {
	name := strings.TrimSpace(libraryName)
	if sub, ok := builtinSubtitles[name]; ok {
		return sub
	}
	low := strings.ToLower(name)
	for k, v := range builtinSubtitles {
		if strings.ToLower(k) == low {
			return v
		}
	}
	// Substring hints for common Chinese/English library names.
	switch {
	case strings.Contains(name, "动漫") || strings.Contains(name, "番剧") || strings.Contains(low, "anime"):
		return "ANIME"
	case strings.Contains(name, "动画") || strings.Contains(low, "animation"):
		return "ANIMATION"
	case strings.Contains(name, "纪录") || strings.Contains(name, "记录") || strings.Contains(low, "doc"):
		return "DOCUMENTARIES"
	case strings.Contains(name, "综艺") || strings.Contains(low, "variety"):
		return "VARIETY SHOWS"
	case strings.Contains(name, "电影") || strings.Contains(low, "movie"):
		return "MOVIES"
	case strings.Contains(name, "剧") || strings.Contains(low, "tv") || strings.Contains(low, "series"):
		return "TV SHOWS"
	case strings.Contains(name, "音乐") || strings.Contains(low, "music"):
		return "MUSIC"
	case strings.Contains(name, "儿童") || strings.Contains(name, "少儿") || strings.Contains(low, "kid"):
		return "KIDS"
	case strings.Contains(name, "合集") || strings.Contains(low, "collection"):
		return "COLLECTIONS"
	}
	switch strings.ToLower(strings.TrimSpace(collectionType)) {
	case "movies":
		return "MOVIES"
	case "tvshows":
		return "TV SHOWS"
	case "boxsets":
		return "COLLECTIONS"
	case "music":
		return "MUSIC"
	case "musicvideos":
		return "MUSIC VIDEOS"
	case "homevideos":
		return "HOME VIDEOS"
	case "playlists":
		return "PLAYLISTS"
	default:
		return "MEDIA LIBRARY"
	}
}

// ResolveLibraryTitle resolves main title, subtitle, and optional color hex for a library.
func ResolveLibraryTitle(libraryName, collectionType string, ov *LibraryOverride) (title, subtitle, colorHex string) {
	title = strings.TrimSpace(libraryName)
	if title == "" {
		title = "媒体库"
	}
	if ov != nil {
		if strings.TrimSpace(ov.Title) != "" {
			title = strings.TrimSpace(ov.Title)
		}
		if strings.TrimSpace(ov.Subtitle) != "" {
			subtitle = strings.TrimSpace(ov.Subtitle)
		}
		colorHex = ov.EffectiveColor()
	}
	if subtitle == "" {
		subtitle = LookupBuiltinSubtitle(libraryName, collectionType)
	}
	return title, subtitle, colorHex
}
