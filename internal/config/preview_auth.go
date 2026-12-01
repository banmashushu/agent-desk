package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/store"
)

// BrowserExportSnippet is a one-line JS snippet users can copy into Chrome,
// Arc, or Safari DevTools Console to export the current tab's origin, cookies,
// localStorage, and sessionStorage as JSON for Agent Desk's embedded preview.
const BrowserExportSnippet = `copy(JSON.stringify({origin:location.origin,cookies:document.cookie,localStorage:Object.assign({},localStorage),sessionStorage:Object.assign({},sessionStorage)}))`

// BrowserAuthProfile stores imported external-browser cookies, storage keys,
// and custom auth headers for a specific web origin (e.g. http://localhost:3000).
type BrowserAuthProfile struct {
	Origin         string            `json:"origin"`
	Cookies        map[string]string `json:"cookies,omitempty"`
	LocalStorage   map[string]string `json:"localStorage,omitempty"`
	SessionStorage map[string]string `json:"sessionStorage,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	UpdatedAt      time.Time         `json:"updatedAt,omitempty"`
}

// KeyCount reports total imported cookies, storage entries, and headers.
func (p BrowserAuthProfile) KeyCount() int {
	return len(p.Cookies) + len(p.LocalStorage) + len(p.SessionStorage) + len(p.Headers)
}

// PreviewAuthStore persists per-origin browser auth profiles in 0600 JSON.
type PreviewAuthStore struct {
	path     string
	mu       sync.Mutex
	profiles map[string]BrowserAuthProfile
}

// OpenPreviewAuth loads saved preview auth profiles from path.
func OpenPreviewAuth(path string) (*PreviewAuthStore, error) {
	s := &PreviewAuthStore{path: path, profiles: map[string]BrowserAuthProfile{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(data, &s.profiles); err != nil {
		return nil, err
	}
	if s.profiles == nil {
		s.profiles = map[string]BrowserAuthProfile{}
	}
	return s, nil
}

// NormalizeOrigin extracts scheme://host[:port] from a URL or origin string.
func NormalizeOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

// Get returns the saved auth profile matching rawURL's origin, if any.
func (s *PreviewAuthStore) Get(rawURL string) (BrowserAuthProfile, bool) {
	if s == nil {
		return BrowserAuthProfile{}, false
	}
	origin := NormalizeOrigin(rawURL)
	if origin == "" {
		return BrowserAuthProfile{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.profiles[origin]
	if !ok {
		return BrowserAuthProfile{}, false
	}
	p.Cookies = maps.Clone(p.Cookies)
	p.LocalStorage = maps.Clone(p.LocalStorage)
	p.SessionStorage = maps.Clone(p.SessionStorage)
	p.Headers = maps.Clone(p.Headers)
	return p, true
}

// Merge merges incoming auth keys into the saved profile for incoming.Origin.
func (s *PreviewAuthStore) Merge(incoming BrowserAuthProfile) (BrowserAuthProfile, error) {
	origin := NormalizeOrigin(incoming.Origin)
	if origin == "" {
		return BrowserAuthProfile{}, errors.New("preview auth: valid origin URL is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.profiles[origin]
	cur.Origin = origin
	if cur.Cookies == nil && len(incoming.Cookies) > 0 {
		cur.Cookies = map[string]string{}
	}
	for k, v := range incoming.Cookies {
		cur.Cookies[k] = v
	}
	if cur.LocalStorage == nil && len(incoming.LocalStorage) > 0 {
		cur.LocalStorage = map[string]string{}
	}
	for k, v := range incoming.LocalStorage {
		cur.LocalStorage[k] = v
	}
	if cur.SessionStorage == nil && len(incoming.SessionStorage) > 0 {
		cur.SessionStorage = map[string]string{}
	}
	for k, v := range incoming.SessionStorage {
		cur.SessionStorage[k] = v
	}
	if cur.Headers == nil && len(incoming.Headers) > 0 {
		cur.Headers = map[string]string{}
	}
	for k, v := range incoming.Headers {
		cur.Headers[k] = v
	}
	cur.UpdatedAt = time.Now().UTC()
	s.profiles[origin] = cur
	if err := s.saveLocked(); err != nil {
		return BrowserAuthProfile{}, err
	}
	return cur, nil
}

// Delete removes all saved keys for rawURL's origin.
func (s *PreviewAuthStore) Delete(rawURL string) error {
	if s == nil {
		return nil
	}
	origin := NormalizeOrigin(rawURL)
	if origin == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.profiles[origin]; !ok {
		return nil
	}
	delete(s.profiles, origin)
	return s.saveLocked()
}

func (s *PreviewAuthStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.profiles, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(s.path, append(data, '\n'))
}

// ParseBrowserAuthImport auto-detects and parses external browser auth payloads:
//  1. JSON exported via BrowserExportSnippet ({origin, cookies, localStorage, sessionStorage, headers})
//  2. Plain JSON map (e.g. JSON.stringify(localStorage))
//  3. "Copy as cURL" command from Chrome/Arc/Safari DevTools (extracts origin, Cookie, Authorization/API-Key headers)
//  4. Raw "Cookie: a=1; b=2" string or multi-line KEY=VALUE / Header: Value lines
func ParseBrowserAuthImport(raw, fallbackURL string) (BrowserAuthProfile, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return BrowserAuthProfile{}, errors.New("empty auth input")
	}
	out := BrowserAuthProfile{
		Origin:         NormalizeOrigin(fallbackURL),
		Cookies:        map[string]string{},
		LocalStorage:   map[string]string{},
		SessionStorage: map[string]string{},
		Headers:        map[string]string{},
	}

	// 1 & 2. JSON object (exported bundle or raw localStorage object).
	if strings.HasPrefix(trimmed, "{") {
		if parseJSONAuth(trimmed, &out) && out.KeyCount() > 0 {
			return out, nil
		}
	}

	// 3. Copy as cURL from browser DevTools.
	if strings.HasPrefix(strings.ToLower(trimmed), "curl ") || strings.HasPrefix(strings.ToLower(trimmed), "curl\t") {
		parseCURLAuth(trimmed, &out)
		if out.KeyCount() > 0 {
			return out, nil
		}
		return BrowserAuthProfile{}, errors.New("no cookies or auth headers found in cURL command")
	}

	// 4. Raw Cookie header or KEY=VALUE / Header: Value lines.
	if strings.HasPrefix(strings.ToLower(trimmed), "cookie:") {
		parseCookiePairs(strings.TrimSpace(trimmed[len("cookie:"):]), out.Cookies)
		if out.KeyCount() > 0 {
			return out, nil
		}
	}
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(strings.ToLower(line), "cookie:") {
			parseCookiePairs(strings.TrimSpace(line[len("cookie:"):]), out.Cookies)
			continue
		}
		if k, v, ok := strings.Cut(line, ":"); ok && !strings.Contains(k, "=") && !strings.Contains(k, " ") {
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if k != "" && v != "" {
				out.Headers[k] = v
				continue
			}
		}
		if strings.Contains(line, ";") && strings.Contains(line, "=") && !strings.Contains(line, "\n") && len(strings.Split(trimmed, "\n")) == 1 {
			parseCookiePairs(line, out.Cookies)
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if k != "" {
				out.LocalStorage[k] = v
			}
		}
	}
	if out.KeyCount() == 0 {
		return BrowserAuthProfile{}, errors.New("could not recognize cookies, storage keys, or auth headers")
	}
	return out, nil
}

func parseJSONAuth(trimmed string, out *BrowserAuthProfile) bool {
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return false
	}
	if orig, ok := obj["origin"].(string); ok && strings.TrimSpace(orig) != "" {
		if norm := NormalizeOrigin(orig); norm != "" {
			out.Origin = norm
		}
	}
	structured := false
	if rawCookies, ok := obj["cookies"]; ok {
		structured = true
		switch v := rawCookies.(type) {
		case string:
			parseCookiePairs(v, out.Cookies)
		case map[string]any:
			copyStringMap(v, out.Cookies)
		}
	}
	if ls, ok := obj["localStorage"].(map[string]any); ok {
		structured = true
		copyStringMap(ls, out.LocalStorage)
	}
	if ss, ok := obj["sessionStorage"].(map[string]any); ok {
		structured = true
		copyStringMap(ss, out.SessionStorage)
	}
	if hdr, ok := obj["headers"].(map[string]any); ok {
		structured = true
		copyStringMap(hdr, out.Headers)
	}
	if !structured {
		// Treat a flat JSON object (e.g. JSON.stringify(localStorage)) as localStorage keys.
		copyStringMap(obj, out.LocalStorage)
	}
	return true
}

func copyStringMap(src map[string]any, dst map[string]string) {
	for k, v := range src {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		switch s := v.(type) {
		case string:
			dst[k] = s
		default:
			if b, err := json.Marshal(v); err == nil {
				dst[k] = string(b)
			}
		}
	}
}

func parseCookiePairs(raw string, dst map[string]string) {
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" {
			dst[k] = v
		}
	}
}

var curlURLRE = regexp.MustCompile(`https?://[^\s'"]+`)

func parseCURLAuth(raw string, out *BrowserAuthProfile) {
	// Normalize line continuations (`\` + newline).
	flat := strings.ReplaceAll(raw, "\\\n", " ")
	flat = strings.ReplaceAll(flat, "\\\r\n", " ")
	if u := curlURLRE.FindString(flat); u != "" {
		if norm := NormalizeOrigin(u); norm != "" {
			out.Origin = norm
		}
	}
	tokens := splitShellTokens(flat)
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		switch tok {
		case "-b", "--cookie":
			if i+1 < len(tokens) {
				i++
				parseCookiePairs(tokens[i], out.Cookies)
			}
		case "-H", "--header":
			if i+1 < len(tokens) {
				i++
				k, v, ok := strings.Cut(tokens[i], ":")
				if !ok {
					continue
				}
				k, v = strings.TrimSpace(k), strings.TrimSpace(v)
				low := strings.ToLower(k)
				switch {
				case low == "cookie":
					parseCookiePairs(v, out.Cookies)
				case low == "authorization" || strings.Contains(low, "api-key") || strings.Contains(low, "token") || strings.Contains(low, "auth") || strings.HasPrefix(low, "x-csrf"):
					out.Headers[k] = v
				}
			}
		}
	}
}

func splitShellTokens(s string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
