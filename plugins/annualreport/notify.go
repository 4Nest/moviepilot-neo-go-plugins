package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

type pushDigestRequest struct {
	PeriodKey   string `json:"period"`
	Source      string `json:"source"` // all | moviepilot | emby | plex
	Scope       string `json:"scope"`
	MPUser      string `json:"mp_user,omitempty"`
	EmbyServer  string `json:"emby_server,omitempty"`
	EmbyUserID  string `json:"emby_user_id,omitempty"`
	EmbyUser    string `json:"emby_user,omitempty"`
	PlexServer  string `json:"plex_server,omitempty"`
	PlexAccount string `json:"plex_account,omitempty"`
	PlexUser    string `json:"plex_user,omitempty"`
	Channel     string `json:"channel,omitempty"`
}

func formatEditionDigestBlock(label string, ed *SourceEditionReport) string {
	if ed == nil || !ed.Available {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("【%s · %s】\n", label, ed.Persona.Title))
	sb.WriteString(fmt.Sprintf("▸ 核心战绩：%s %s\n", ed.HeroNumber, ed.HeroUnit))
	if ed.Companion != nil && ed.Companion.Days > 0 {
		sb.WriteString(fmt.Sprintf("▸ 同行跨度：相伴 %d 天", ed.Companion.Days))
		if ed.Companion.SinceDate != "" {
			sb.WriteString(fmt.Sprintf("（始于 %s）", ed.Companion.SinceDate))
		}
		sb.WriteString("\n")
	}
	if len(ed.StripMetrics) > 0 {
		var parts []string
		for i, m := range ed.StripMetrics {
			if i >= 4 {
				break
			}
			val := strings.TrimSpace(m.Value + " " + m.Unit)
			parts = append(parts, fmt.Sprintf("%s %s", m.Label, val))
		}
		sb.WriteString("▸ 关键维度：" + strings.Join(parts, " ｜ ") + "\n")
	}
	if len(ed.Spotlights) > 0 {
		var topNames []string
		for i, s := range ed.Spotlights {
			if i >= 3 {
				break
			}
			topNames = append(topNames, fmt.Sprintf("《%s》", s.Title))
		}
		sb.WriteString("▸ 年度代表：" + strings.Join(topNames, "、") + "\n")
	}
	if ed.EasterEgg != nil && strings.TrimSpace(ed.EasterEgg.Text) != "" {
		if strings.TrimSpace(ed.EasterEgg.Title) != "" {
			sb.WriteString(fmt.Sprintf("▸ %s：《%s》%s\n", nonEmptyStr(ed.EasterEgg.Tag, "年度彩蛋"), ed.EasterEgg.Title, ed.EasterEgg.Text))
		} else {
			sb.WriteString(fmt.Sprintf("▸ %s：%s\n", nonEmptyStr(ed.EasterEgg.Tag, "年度彩蛋"), ed.EasterEgg.Text))
		}
	}
	return sb.String()
}

func pickBestCoverImageURL(bundle *AnnualReportBundle, preferred SourceID) string {
	order := []SourceID{preferred, SourceEmby, SourceMoviePilot, SourcePlex}
	for _, src := range order {
		ed := bundle.Editions[src]
		if ed == nil || !ed.Available {
			continue
		}
		// 若为宿主内部 /api/v1/plugin/artwork 相对地址，Telegram 外网无法直接拉取内网相对路径，
		// 因此通知图片优先检查原始 TMDB https 海报（可从 MPDetail.Subscribe 或宿主代发兼容），无外链时置空走纯富文本卡片
		if src == SourceMoviePilot && ed.MPDetail != nil && ed.MPDetail.Transfer != nil {
			// 保持零泄露内网 Token：不把内网短时签名路径拼给外部 Bot 服务器
		}
	}
	return ""
}

func (p *AnnualReportPlugin) sendAnnualDigestNotification(ctx context.Context, actor string, req pushDigestRequest) error {
	p.mu.RLock()
	cfg := p.cfg
	host := p.host
	p.mu.RUnlock()

	if host == nil {
		return fmt.Errorf("宿主连接尚未初始化")
	}

	bundle, err := p.buildAnnualReportBundle(ctx, actor, true, reportQueryParams{
		PeriodKey:   req.PeriodKey,
		Scope:       nonEmptyStr(req.Scope, "global"),
		MPUser:      req.MPUser,
		EmbyServer:  req.EmbyServer,
		EmbyUserID:  req.EmbyUserID,
		EmbyUser:    req.EmbyUser,
		PlexServer:  req.PlexServer,
		PlexAccount: req.PlexAccount,
		PlexUser:    req.PlexUser,
	})
	if err != nil {
		return err
	}
	if !bundle.HostSupported {
		return fmt.Errorf("%s", bundle.UpgradeHint)
	}

	srcKey := strings.ToLower(strings.TrimSpace(req.Source))
	if srcKey == "" {
		srcKey = "all"
	}

	title := fmt.Sprintf("%s（%s）", cfg.NotifyTitlePrefix, bundle.Period.Label)
	var blocks []string

	switch srcKey {
	case "moviepilot":
		if b := formatEditionDigestBlock("MoviePilot 自动化年鉴", bundle.Editions[SourceMoviePilot]); b != "" {
			blocks = append(blocks, b)
		}
	case "emby":
		if b := formatEditionDigestBlock("Emby 私人影院年鉴", bundle.Editions[SourceEmby]); b != "" {
			blocks = append(blocks, b)
		}
	case "plex":
		if b := formatEditionDigestBlock("Plex 典藏策展年鉴", bundle.Editions[SourcePlex]); b != "" {
			blocks = append(blocks, b)
		}
	default:
		if b := formatEditionDigestBlock("Emby 私人影院", bundle.Editions[SourceEmby]); b != "" {
			blocks = append(blocks, b)
		}
		if b := formatEditionDigestBlock("MoviePilot 自动化中枢", bundle.Editions[SourceMoviePilot]); b != "" {
			blocks = append(blocks, b)
		}
		if b := formatEditionDigestBlock("Plex 母带资料馆", bundle.Editions[SourcePlex]); b != "" {
			blocks = append(blocks, b)
		}
	}

	if len(blocks) == 0 {
		return fmt.Errorf("所选报告源暂无可用统计数据")
	}

	text := strings.Join(blocks, "\n") + "\n登录 MoviePilot Neo「发现 → 年度报告」即可体验流光巨幕、珠光画廊并导出 1080×1800 / 9:16 典藏海报。"
	ch := strings.TrimSpace(req.Channel)
	if ch == "" {
		ch = cfg.NotifyChannel
	}

	res, err := host.SendMessage(ctx, pluginsdk.NotifyMessageRequest{
		Channel: ch,
		MType:   "插件",
		Title:   title,
		Text:    text,
		Image:   pickBestCoverImageURL(bundle, bundle.Viewer.RecommendedSource),
		Source:  "AnnualReport",
	})
	if err != nil {
		return err
	}
	if res != nil && !res.Success {
		if strings.TrimSpace(res.Message) != "" {
			return fmt.Errorf("%s", res.Message)
		}
		return fmt.Errorf("通知渠道未送达，请检查通知配置及「插件」分类开关")
	}
	return nil
}
