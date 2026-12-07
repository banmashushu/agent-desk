package session

import (
	"net/url"
	"regexp"
	"strings"
)

const maxInitialTitleRunes = 36

var (
	urlTokenRE    = regexp.MustCompile(`https?://\S+`)
	issueKeyURLRE = regexp.MustCompile(`\b([A-Z][A-Z0-9]{1,9}-\d{1,8})\b`)
)

// InitialTitle builds a concise, sidebar-friendly initial title from a new
// session's first user message before background AI summarization refines it.
// Unlike titleFrom (which preserves explicit user renames verbatim up to 60
// runes), InitialTitle avoids displaying raw `https://...` URLs by extracting
// ticket keys (e.g. POS-60536) and preferring descriptive non-URL text.
func InitialTitle(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return ""
	}

	var firstURL string
	var ticketKey string
	var descLine string

	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if m := urlTokenRE.FindString(line); m != "" && firstURL == "" {
			firstURL = m
			if km := issueKeyURLRE.FindStringSubmatch(m); len(km) > 1 {
				ticketKey = km[1]
			}
		}
		cleaned := strings.TrimSpace(urlTokenRE.ReplaceAllString(line, " "))
		cleaned = strings.Join(strings.Fields(cleaned), " ")
		cleaned = strings.Trim(cleaned, " -–—:：|,，")
		if cleaned != "" && descLine == "" {
			descLine = cleaned
			break
		}
	}

	var candidate string
	switch {
	case descLine != "" && ticketKey != "" && !strings.Contains(descLine, ticketKey):
		candidate = ticketKey + " " + descLine
	case descLine != "":
		candidate = descLine
	case ticketKey != "":
		candidate = ticketKey
	case firstURL != "":
		candidate = compactURLTitle(firstURL)
	default:
		candidate = titleFrom(text)
	}
	return trimTitleRunes(candidate, maxInitialTitleRunes)
}

func compactURLTitle(rawURL string) string {
	u, err := url.Parse(strings.TrimRight(rawURL, ".,;)"))
	if err != nil || u.Host == "" {
		return rawURL
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	// Prefer leftmost meaningful subdomain (e.g. gendo.chowbus.com -> gendo).
	shortHost := host
	if parts := strings.Split(host, "."); len(parts) >= 3 {
		shortHost = parts[0]
	}
	tail := strings.Trim(u.Path, "/")
	if tail == "" && u.Fragment != "" {
		tail = strings.Trim(u.Fragment, "/ ")
	}
	if tail != "" {
		segs := strings.Split(tail, "/")
		if len(segs) > 2 {
			segs = segs[len(segs)-2:]
		}
		tail = strings.Join(segs, "/")
		return shortHost + " · " + tail
	}
	return shortHost
}

func trimTitleRunes(s string, maxLen int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	cut := maxLen
	minBreak := maxLen * 65 / 100
	for i := maxLen; i >= minBreak; i-- {
		ch := r[i-1]
		if ch == ' ' || ch == '，' || ch == ',' || ch == '。' || ch == '、' || ch == '·' {
			cut = i - 1
			break
		}
	}
	out := strings.TrimRight(string(r[:cut]), " ,，。、·:：-")
	if out == "" {
		out = string(r[:maxLen])
	}
	return out + "…"
}
