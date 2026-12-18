package todos

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	rawURLRE        = regexp.MustCompile(`https?://[^\s<>"]+`)
	jiraKeyInPathRE = regexp.MustCompile(`(?i)/(?:browse|issues)/([A-Z][A-Z0-9_]+-\d+)\b`)
	jiraKeyParamRE  = regexp.MustCompile(`(?i)^[A-Z][A-Z0-9_]+-\d+$`)
	githubItemRE    = regexp.MustCompile(`^/([^/]+)/([^/]+)/(issues|pull)/(\d+)`)
	linearIssueRE   = regexp.MustCompile(`(?i)/issue/([A-Z][A-Z0-9_]+-\d+)(?:/([^/?#]+))?`)
	slackArchiveRE  = regexp.MustCompile(`^/archives/([A-Z0-9]+)/p(\d{10})(\d{6})`)
	hexTailSlugRE   = regexp.MustCompile(`-[0-9a-fA-F]{16,32}$`)
)

// ParsedLinkInput describes a detected URL and accompanying user text extracted
// from a quick-add or link-based todo creation input.
type ParsedLinkInput struct {
	URL                string
	RemainingText      string
	Platform           Platform
	RefLabel           string
	FallbackTitle      string
	SuggestedCategory  Category
	HasLink            bool
	IsPlaceholderTitle bool
}

// ParseInputWithLink extracts any primary http(s) URL from explicitURL or
// rawInput, classifies its source platform (Jira, Confluence, GitHub PR/Issue,
// Linear, Slack, Notion, Feishu, or generic link), and separates user-written
// instructions from the raw URL.
func ParseInputWithLink(rawInput, explicitURL string) ParsedLinkInput {
	rawTrim := strings.TrimSpace(rawInput)
	link := cleanTrailingURLPunct(strings.TrimSpace(explicitURL))
	remaining := rawTrim

	if link == "" {
		if loc := rawURLRE.FindStringIndex(rawTrim); loc != nil {
			candidate := cleanTrailingURLPunct(rawTrim[loc[0]:loc[1]])
			endIdx := loc[0] + len(candidate)
			link = candidate
			remaining = strings.TrimSpace(rawTrim[:loc[0]] + " " + rawTrim[endIdx:])
			remaining = strings.Join(strings.Fields(remaining), " ")
		}
	} else if remaining != "" {
		remaining = strings.TrimSpace(strings.ReplaceAll(remaining, link, ""))
	}

	if link == "" {
		return ParsedLinkInput{
			RemainingText:     rawTrim,
			Platform:          PlatformManual,
			FallbackTitle:     rawTrim,
			SuggestedCategory: CategoryGeneral,
		}
	}

	plat, refLbl, fallbackTitle, cat := classifyLinkURL(link)
	out := ParsedLinkInput{
		URL:               link,
		RemainingText:     remaining,
		Platform:          plat,
		RefLabel:          refLbl,
		FallbackTitle:     fallbackTitle,
		SuggestedCategory: cat,
		HasLink:           true,
	}
	if remaining == "" {
		out.IsPlaceholderTitle = true
	}
	return out
}

func cleanTrailingURLPunct(raw string) string {
	return strings.TrimRight(raw, ".,;:!?)>]}'\"")
}

func classifyLinkURL(rawURL string) (plat Platform, refLabel string, fallbackTitle string, cat Category) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return PlatformLink, "", rawURL, CategoryGeneral
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	path := u.Path

	// 1. GitHub Issue or Pull Request.
	if host == "github.com" {
		if m := githubItemRE.FindStringSubmatch(path); len(m) == 5 {
			owner, repo, kind, num := m[1], m[2], m[3], m[4]
			ref := owner + "/" + repo + "#" + num
			if kind == "pull" {
				return PlatformGitHub, ref, "Review PR " + ref, CategoryReview
			}
			return PlatformGitHub, ref, "Issue " + ref, CategoryDev
		}
		slug := humanizeURLPathSlug(path)
		if slug != "" {
			return PlatformGitHub, host, slug, CategoryDev
		}
		return PlatformGitHub, "GitHub", rawURL, CategoryDev
	}

	// 2. Slack message permalink (public/private channel C/G or direct message D).
	if strings.HasSuffix(host, ".slack.com") || host == "app.slack.com" {
		if m := slackArchiveRE.FindStringSubmatch(path); len(m) == 4 {
			ch := m[1]
			if strings.HasPrefix(ch, "D") {
				return PlatformSlack, "DM · " + ch, "Slack DM · " + ch, CategoryComm
			}
			return PlatformSlack, ch, "Slack · " + ch, CategoryComm
		}
		return PlatformSlack, "Slack", "Slack Thread", CategoryComm
	}

	// 3. Atlassian Jira & Confluence.
	if strings.Contains(host, "atlassian.net") || strings.HasPrefix(host, "jira.") || strings.Contains(host, ".jira.") {
		if strings.HasPrefix(path, "/wiki/") || strings.Contains(path, "/wiki/spaces/") {
			slug := humanizeURLPathSlug(path)
			if slug == "" {
				slug = "Confluence Doc"
			}
			return PlatformConfluence, "Confluence", slug, CategoryGeneral
		}
		if m := jiraKeyInPathRE.FindStringSubmatch(path); len(m) == 2 {
			key := strings.ToUpper(m[1])
			return PlatformJira, key, key, CategoryDev
		}
		if sel := strings.TrimSpace(u.Query().Get("selectedIssue")); jiraKeyParamRE.MatchString(sel) {
			key := strings.ToUpper(sel)
			return PlatformJira, key, key, CategoryDev
		}
		return PlatformJira, "Jira", firstNonEmpty(humanizeURLPathSlug(path), "Jira Issue"), CategoryDev
	}

	// 4. Linear issue.
	if host == "linear.app" {
		if m := linearIssueRE.FindStringSubmatch(path); len(m) >= 2 {
			key := strings.ToUpper(m[1])
			title := key
			if len(m) >= 3 && m[2] != "" {
				if slug := humanizeSlugSegment(m[2]); slug != "" {
					title = key + " · " + slug
				}
			}
			return PlatformLinear, key, title, CategoryDev
		}
		return PlatformLinear, "Linear", firstNonEmpty(humanizeURLPathSlug(path), "Linear Issue"), CategoryDev
	}

	// 5. Notion.
	if host == "notion.so" || strings.HasSuffix(host, ".notion.site") || strings.HasSuffix(host, ".notion.so") {
		slug := humanizeURLPathSlug(path)
		if slug == "" {
			slug = "Notion Doc"
		}
		return PlatformNotion, "Notion", slug, CategoryGeneral
	}

	// 6. Feishu / Lark.
	if strings.Contains(host, "feishu.cn") || strings.Contains(host, "larksuite.com") {
		slug := humanizeURLPathSlug(path)
		if slug == "" {
			slug = "Feishu Doc"
		}
		return PlatformFeishu, "Feishu", slug, CategoryGeneral
	}

	// 7. DingTalk.
	if strings.Contains(host, "dingtalk.com") {
		return PlatformDingTalk, "DingTalk", firstNonEmpty(humanizeURLPathSlug(path), "DingTalk Doc"), CategoryGeneral
	}

	// 8. Generic URL.
	slug := humanizeURLPathSlug(path)
	if slug == "" {
		slug = host
	}
	return PlatformLink, host, slug, CategoryGeneral
}

func humanizeURLPathSlug(rawPath string) string {
	segs := strings.Split(strings.Trim(rawPath, "/"), "/")
	for i := len(segs) - 1; i >= 0; i-- {
		seg := strings.TrimSpace(segs[i])
		if seg == "" {
			continue
		}
		if decoded, err := url.PathUnescape(seg); err == nil {
			seg = decoded
		}
		// Skip pure numeric IDs when an earlier or cleaner segment exists.
		allDigits := true
		for _, r := range seg {
			if r < '0' || r > '9' {
				allDigits = false
				break
			}
		}
		if allDigits && i > 0 {
			continue
		}
		if clean := humanizeSlugSegment(seg); clean != "" {
			return clean
		}
	}
	return ""
}

func humanizeSlugSegment(seg string) string {
	seg = hexTailSlugRE.ReplaceAllString(seg, "")
	seg = strings.ReplaceAll(seg, "+", " ")
	seg = strings.ReplaceAll(seg, "_", " ")
	seg = strings.ReplaceAll(seg, "-", " ")
	seg = strings.Join(strings.Fields(seg), " ")
	r := []rune(seg)
	if len(r) > 64 {
		return string(r[:64]) + "…"
	}
	return seg
}

// IsPlaceholderLinkTitle reports whether title is still just an unenriched URL
// or bare ticket key placeholder from initial link creation.
func IsPlaceholderLinkTitle(title string, parsed ParsedLinkInput) bool {
	t := strings.TrimSpace(title)
	if t == "" || strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://") {
		return true
	}
	if parsed.HasLink && (strings.EqualFold(t, parsed.FallbackTitle) || strings.EqualFold(t, parsed.RefLabel)) {
		return true
	}
	return false
}
