package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
)

// Account represents one named credential profile for an AI provider (e.g.
// "Company" vs "Personal") allowing 1-click switching when quota runs low.
type Account struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Provider  agent.Provider `json:"provider"`
	ConfigDir string         `json:"configDir,omitempty"`
	ExtraEnv  []string       `json:"extraEnv,omitempty"`
	Active    bool           `json:"active,omitempty"`
}

// AccountsStore persists multi-account entries per provider in ~/.agent-desk/accounts.json.
type AccountsStore struct {
	mu       sync.Mutex
	path     string
	accounts []Account
}

// NewMemoryAccountsStore creates an in-memory multi-account store.
func NewMemoryAccountsStore() *AccountsStore {
	return &AccountsStore{}
}

// OpenAccounts loads or initializes ~/.agent-desk/accounts.json.
func OpenAccounts(path string) (*AccountsStore, error) {
	st := &AccountsStore{path: path}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return nil, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return st, nil
	}
	if err := json.Unmarshal(raw, &st.accounts); err != nil {
		return nil, err
	}
	return st, nil
}

// List returns all configured accounts.
func (s *AccountsStore) List() []Account {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.accounts)
}

// ForProvider returns all accounts belonging to provider p.
func (s *AccountsStore) ForProvider(p agent.Provider) []Account {
	var out []Account
	for _, a := range s.List() {
		if a.Provider == p {
			out = append(out, a)
		}
	}
	return out
}

// ActiveFor returns the currently active account for provider p, if any.
func (s *AccountsStore) ActiveFor(p agent.Provider) (Account, bool) {
	list := s.ForProvider(p)
	for _, a := range list {
		if a.Active {
			return a, true
		}
	}
	if len(list) > 0 {
		return list[0], true
	}
	return Account{}, false
}

// NextAlternative returns another account for provider p to fail over to when
// the active account exhausts its quota.
func (s *AccountsStore) NextAlternative(p agent.Provider) (Account, bool) {
	list := s.ForProvider(p)
	if len(list) < 2 {
		return Account{}, false
	}
	for _, a := range list {
		if !a.Active {
			return a, true
		}
	}
	return Account{}, false
}

var accountIDSeq atomic.Uint64

// Save creates or updates an account and persists to disk.
func (s *AccountsStore) Save(a Account) (Account, error) {
	if strings.TrimSpace(a.Name) == "" {
		return Account{}, fmt.Errorf("account name is required")
	}
	if a.ID == "" {
		a.ID = fmt.Sprintf("acct-%d-%d", time.Now().UnixNano(), accountIDSeq.Add(1))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hasSameProv := false
	replaced := false
	for i := range s.accounts {
		if s.accounts[i].Provider == a.Provider {
			hasSameProv = true
		}
		if s.accounts[i].ID == a.ID {
			s.accounts[i] = a
			replaced = true
		}
	}
	if !replaced {
		if !hasSameProv {
			a.Active = true
		}
		s.accounts = append(s.accounts, a)
	}
	if a.Active {
		for i := range s.accounts {
			if s.accounts[i].Provider == a.Provider {
				s.accounts[i].Active = s.accounts[i].ID == a.ID
			}
		}
	}
	return a, s.saveLocked()
}

// SetActive marks accountID as the active account for provider p.
func (s *AccountsStore) SetActive(p agent.Provider, accountID string) (Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var chosen Account
	found := false
	for i := range s.accounts {
		if s.accounts[i].Provider != p {
			continue
		}
		if s.accounts[i].ID == accountID {
			s.accounts[i].Active = true
			chosen = s.accounts[i]
			found = true
		} else {
			s.accounts[i].Active = false
		}
	}
	if !found {
		return Account{}, fmt.Errorf("unknown account %q", accountID)
	}
	return chosen, s.saveLocked()
}

// Delete removes an account by ID. If the deleted account was active for its
// provider, the first remaining account of that provider is promoted to active.
func (s *AccountsStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var deletedProv agent.Provider
	wasActive := false
	for _, a := range s.accounts {
		if a.ID == id {
			deletedProv = a.Provider
			wasActive = a.Active
			break
		}
	}
	s.accounts = slices.DeleteFunc(s.accounts, func(a Account) bool { return a.ID == id })
	if wasActive && deletedProv != "" {
		hasActive := false
		firstIdx := -1
		for i := range s.accounts {
			if s.accounts[i].Provider == deletedProv {
				if firstIdx < 0 {
					firstIdx = i
				}
				if s.accounts[i].Active {
					hasActive = true
					break
				}
			}
		}
		if !hasActive && firstIdx >= 0 {
			s.accounts[firstIdx].Active = true
		}
	}
	return s.saveLocked()
}

// EnvFor returns the KEY=VALUE environment overrides for the active account of p.
func (s *AccountsStore) EnvFor(p agent.Provider) []string {
	acct, ok := s.ActiveFor(p)
	if !ok {
		return nil
	}
	var env []string
	if dir := strings.TrimSpace(acct.ConfigDir); dir != "" {
		switch p {
		case agent.Claude:
			env = append(env, "CLAUDE_CONFIG_DIR="+dir)
		case agent.Codex:
			env = append(env, "CODEX_HOME="+dir)
		default:
			env = append(env, "AGENT_DESK_ACCOUNT_DIR="+dir)
		}
	}
	env = append(env, acct.ExtraEnv...)
	return env
}

func (s *AccountsStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s.accounts, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// CodingPlanPreset describes a 1-click template for popular Coding Plans and
// Anthropic/OpenAI-compatible API relays.
type CodingPlanPreset struct {
	ID           string
	Name         string
	Provider     agent.Provider
	Description  string
	BaseURL      string
	DefaultModel string
	EnvTemplate  []string
}

// CodingPlanPresets returns curated templates for popular Coding Plans and
// compatible relays so users can configure a backup account by pasting only
// their API key.
func CodingPlanPresets() []CodingPlanPreset {
	return []CodingPlanPreset{
		{
			ID:           "volcengine-ark",
			Name:         "Volcengine Ark",
			Provider:     agent.Claude,
			Description:  "Volcengine Ark (火山方舟 Coding Plan) · Claude-compatible",
			BaseURL:      "https://ark.cn-beijing.volces.com/api/coding",
			DefaultModel: "doubao-seed-code-preview-latest",
			EnvTemplate: []string{
				"ANTHROPIC_BASE_URL=https://ark.cn-beijing.volces.com/api/coding",
				"ANTHROPIC_AUTH_TOKEN=",
				"ANTHROPIC_MODEL=doubao-seed-code-preview-latest",
			},
		},
		{
			ID:           "zhipu-glm",
			Name:         "Zhipu GLM",
			Provider:     agent.Claude,
			Description:  "Zhipu GLM Coding Plan (智谱 GLM) · Claude-compatible",
			BaseURL:      "https://open.bigmodel.cn/api/anthropic",
			DefaultModel: "glm-4.7",
			EnvTemplate: []string{
				"ANTHROPIC_BASE_URL=https://open.bigmodel.cn/api/anthropic",
				"ANTHROPIC_AUTH_TOKEN=",
				"ANTHROPIC_MODEL=glm-4.7",
			},
		},
		{
			ID:           "minimax",
			Name:         "MiniMax",
			Provider:     agent.Claude,
			Description:  "MiniMax Coding Plan · Claude-compatible",
			BaseURL:      "https://api.minimax.chat/anthropic",
			DefaultModel: "MiniMax-M2.5",
			EnvTemplate: []string{
				"ANTHROPIC_BASE_URL=https://api.minimax.chat/anthropic",
				"ANTHROPIC_AUTH_TOKEN=",
				"ANTHROPIC_MODEL=MiniMax-M2.5",
			},
		},
		{
			ID:           "kimi-moonshot",
			Name:         "Kimi / Moonshot",
			Provider:     agent.Claude,
			Description:  "Kimi / Moonshot Coding Plan · Claude-compatible",
			BaseURL:      "https://api.moonshot.cn/anthropic",
			DefaultModel: "kimi-k2-thinking",
			EnvTemplate: []string{
				"ANTHROPIC_BASE_URL=https://api.moonshot.cn/anthropic",
				"ANTHROPIC_AUTH_TOKEN=",
				"ANTHROPIC_MODEL=kimi-k2-thinking",
			},
		},
		{
			ID:          "openrouter",
			Name:        "OpenRouter",
			Provider:    agent.Claude,
			Description: "OpenRouter · Claude/Codex compatible relay",
			BaseURL:     "https://openrouter.ai/api",
			EnvTemplate: []string{
				"ANTHROPIC_BASE_URL=https://openrouter.ai/api",
				"ANTHROPIC_AUTH_TOKEN=",
			},
		},
		{
			ID:          "custom",
			Name:        "Custom",
			Provider:    agent.Claude,
			Description: "Custom Anthropic / OpenAI-compatible relay",
			BaseURL:     "https://",
			EnvTemplate: []string{
				"ANTHROPIC_BASE_URL=https://",
				"ANTHROPIC_AUTH_TOKEN=",
			},
		},
	}
}

// DefaultCCSwitchPaths returns standard locations where CC Switch stores its
// provider configuration JSON.
func DefaultCCSwitchPaths(home string) []string {
	home = strings.TrimSpace(home)
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	if home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".cc-switch", "config.json"),
		filepath.Join(home, ".cc-switch", "providers.json"),
		filepath.Join(home, ".config", "cc-switch", "config.json"),
	}
}

// ImportAccounts saves imported accounts into the store, skipping entries that
// are invalid or duplicate an existing (Provider, Name) pair (case-insensitive).
func (s *AccountsStore) ImportAccounts(accounts []Account) (added int, skipped int, err error) {
	if s == nil {
		return 0, len(accounts), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	type acctKey struct {
		provider agent.Provider
		name     string
	}
	existing := make(map[acctKey]bool, len(s.accounts))
	hasProv := make(map[agent.Provider]bool)
	for _, a := range s.accounts {
		existing[acctKey{a.Provider, strings.ToLower(strings.TrimSpace(a.Name))}] = true
		hasProv[a.Provider] = true
	}

	for _, raw := range accounts {
		a := raw
		a.Name = strings.TrimSpace(a.Name)
		a.ConfigDir = strings.TrimSpace(a.ConfigDir)
		if a.Provider == "" {
			a.Provider = agent.Claude
		}
		if a.Name == "" || (len(a.ExtraEnv) == 0 && a.ConfigDir == "") {
			skipped++
			continue
		}
		k := acctKey{a.Provider, strings.ToLower(a.Name)}
		if existing[k] {
			skipped++
			continue
		}
		a.ID = fmt.Sprintf("acct-%d-%d", time.Now().UnixNano(), accountIDSeq.Add(1))
		a.Active = !hasProv[a.Provider]
		hasProv[a.Provider] = true
		existing[k] = true
		if len(a.ExtraEnv) > 0 {
			a.ExtraEnv = slices.Clone(a.ExtraEnv)
		}
		s.accounts = append(s.accounts, a)
		added++
	}
	if added > 0 {
		err = s.saveLocked()
	}
	return added, skipped, err
}

// ParseCCSwitchJSON parses common CC Switch and Claude Code settings JSON
// shapes into Account profiles:
//   - Format A: {"providers": [...]} or {"providers": {"<id>": {...}}}
//     (and nested {"claude": {"providers": ...}, "codex": {"providers": ...}})
//   - Format B: flat array [{"name": "...", "env": {...}, "baseUrl": "...", "apiKey": "..."}]
//   - Format C: single Claude settings.json {"env": {"ANTHROPIC_BASE_URL": "...", ...}}
//
// Entries without usable environment variables or a configDir are skipped, and
// duplicate (Provider, Name) entries are deduplicated.
func ParseCCSwitchJSON(raw []byte) ([]Account, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, fmt.Errorf("empty JSON input")
	}

	var root any
	if err := json.Unmarshal([]byte(trimmed), &root); err != nil {
		return nil, fmt.Errorf("parse JSON: %w", err)
	}

	type acctKey struct {
		provider agent.Provider
		name     string
	}
	seen := map[acctKey]bool{}
	var out []Account
	appendAccount := func(a Account, ok bool) {
		if !ok {
			return
		}
		k := acctKey{a.Provider, strings.ToLower(strings.TrimSpace(a.Name))}
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, a)
	}

	parseEntryList := func(v any, defaultProv agent.Provider) {
		switch items := v.(type) {
		case []any:
			for _, item := range items {
				if obj, ok := item.(map[string]any); ok {
					appendAccount(parseCCSwitchEntry(obj, "", defaultProv))
				}
			}
		case map[string]any:
			keys := make([]string, 0, len(items))
			for k := range items {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				if obj, ok := items[k].(map[string]any); ok {
					appendAccount(parseCCSwitchEntry(obj, k, defaultProv))
				}
			}
		}
	}

	switch top := root.(type) {
	case []any:
		// Format B: flat array of provider entries.
		parseEntryList(top, "")
	case map[string]any:
		handled := false
		if provs, ok := top["providers"]; ok {
			// Format A: {"providers": [...] | {...}}
			parseEntryList(provs, "")
			handled = true
		}
		// Nested app sections (e.g. {"claude": {"providers": {...}}, "codex": {"providers": {...}}}).
		nestedKeys := make([]string, 0, len(top))
		for k := range top {
			nestedKeys = append(nestedKeys, k)
		}
		slices.Sort(nestedKeys)
		for _, k := range nestedKeys {
			if k == "providers" {
				continue
			}
			sub, ok := top[k].(map[string]any)
			if !ok {
				continue
			}
			if subProvs, ok := sub["providers"]; ok {
				parseEntryList(subProvs, normalizeCCSwitchProvider(k, nil))
				handled = true
			}
		}
		if !handled {
			// Format C: single Claude settings.json or single provider object.
			appendAccount(parseCCSwitchEntry(top, "", ""))
		}
	default:
		return nil, fmt.Errorf("JSON root must be an object or array")
	}

	return out, nil
}

func parseCCSwitchEntry(obj map[string]any, fallbackID string, defaultProv agent.Provider) (Account, bool) {
	if obj == nil {
		return Account{}, false
	}

	settingsObj := extractObject(obj["settingsConfig"])
	if settingsObj == nil {
		settingsObj = extractObject(obj["settings_config"])
	}

	envMap := map[string]string{}
	mergeEnvMap(envMap, extractObject(obj["env"]))
	if settingsObj != nil {
		mergeEnvMap(envMap, extractObject(settingsObj["env"]))
		mergeEnvMap(envMap, extractObject(settingsObj["auth"]))
	}

	rawProv := firstNonEmptyString(
		stringField(obj, "provider", "app", "appType", "app_type"),
		stringField(settingsObj, "provider", "app", "appType", "app_type"),
	)
	if rawProv == "" && defaultProv != "" {
		rawProv = string(defaultProv)
	}
	prov := normalizeCCSwitchProvider(rawProv, envMap)

	baseURL := firstNonEmptyString(
		stringField(obj, "baseUrl", "baseURL", "base_url", "apiBase", "endpoint", "url"),
		stringField(settingsObj, "baseUrl", "baseURL", "base_url", "apiBase", "endpoint", "url"),
	)
	apiKey := firstNonEmptyString(
		stringField(obj, "apiKey", "api_key", "authToken", "auth_token", "token"),
		stringField(settingsObj, "apiKey", "api_key", "authToken", "auth_token", "token"),
	)
	model := firstNonEmptyString(
		stringField(obj, "model", "defaultModel", "default_model"),
		stringField(settingsObj, "model", "defaultModel", "default_model"),
	)

	if baseURL != "" && envMap["ANTHROPIC_BASE_URL"] == "" && envMap["OPENAI_BASE_URL"] == "" {
		if prov == agent.Codex {
			envMap["OPENAI_BASE_URL"] = baseURL
		} else {
			envMap["ANTHROPIC_BASE_URL"] = baseURL
		}
	}
	if apiKey != "" && envMap["ANTHROPIC_AUTH_TOKEN"] == "" && envMap["ANTHROPIC_API_KEY"] == "" && envMap["OPENAI_API_KEY"] == "" {
		if prov == agent.Codex {
			envMap["OPENAI_API_KEY"] = apiKey
		} else {
			envMap["ANTHROPIC_AUTH_TOKEN"] = apiKey
		}
	}
	if model != "" && envMap["ANTHROPIC_MODEL"] == "" && envMap["OPENAI_MODEL"] == "" {
		if prov == agent.Codex {
			envMap["OPENAI_MODEL"] = model
		} else {
			envMap["ANTHROPIC_MODEL"] = model
		}
	}

	// Re-infer provider if rawProv was empty and envMap was populated from baseUrl/apiKey.
	if rawProv == "" {
		prov = normalizeCCSwitchProvider("", envMap)
	}

	configDir := firstNonEmptyString(
		stringField(obj, "configDir", "config_dir", "claudeConfigDir", "codexHome"),
		stringField(settingsObj, "configDir", "config_dir", "claudeConfigDir", "codexHome"),
	)

	var extraEnv []string
	if len(envMap) > 0 {
		keys := make([]string, 0, len(envMap))
		for k, v := range envMap {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			extraEnv = append(extraEnv, k+"="+envMap[k])
		}
	}

	if len(extraEnv) == 0 && configDir == "" {
		return Account{}, false
	}

	name := firstNonEmptyString(
		stringField(obj, "name", "title", "label", "id"),
		strings.TrimSpace(fallbackID),
		hostNameFromURL(firstNonEmptyString(envMap["ANTHROPIC_BASE_URL"], envMap["OPENAI_BASE_URL"], baseURL)),
		"Imported Profile",
	)

	return Account{
		Name:      name,
		Provider:  prov,
		ConfigDir: configDir,
		ExtraEnv:  extraEnv,
	}, true
}

func normalizeCCSwitchProvider(raw string, envMap map[string]string) agent.Provider {
	low := strings.ToLower(strings.TrimSpace(raw))
	switch low {
	case "claude", "claude-code", "claude_code", "anthropic":
		return agent.Claude
	case "codex", "openai":
		return agent.Codex
	case "antigravity":
		return agent.Antigravity
	}
	hasAnthropic := false
	hasOpenAI := false
	for k := range envMap {
		up := strings.ToUpper(strings.TrimSpace(k))
		if strings.HasPrefix(up, "ANTHROPIC_") || strings.HasPrefix(up, "CLAUDE_") {
			hasAnthropic = true
		}
		if strings.HasPrefix(up, "OPENAI_") || strings.HasPrefix(up, "CODEX_") {
			hasOpenAI = true
		}
	}
	if hasAnthropic {
		return agent.Claude
	}
	if hasOpenAI {
		return agent.Codex
	}
	if low != "" && agent.Provider(low).Valid() {
		return agent.Provider(low)
	}
	return agent.Claude
}

func extractObject(v any) map[string]any {
	switch x := v.(type) {
	case map[string]any:
		return x
	case string:
		s := strings.TrimSpace(x)
		if strings.HasPrefix(s, "{") {
			var m map[string]any
			if err := json.Unmarshal([]byte(s), &m); err == nil {
				return m
			}
		}
	}
	return nil
}

func mergeEnvMap(dst map[string]string, src map[string]any) {
	if src == nil {
		return
	}
	for k, v := range src {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		var val string
		switch x := v.(type) {
		case string:
			val = strings.TrimSpace(x)
		case float64, bool:
			val = strings.TrimSpace(fmt.Sprint(x))
		default:
			continue
		}
		if val != "" {
			dst[key] = val
		}
	}
}

func stringField(obj map[string]any, keys ...string) string {
	if obj == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := obj[k]; ok {
			if s, ok := v.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func hostNameFromURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(u.Host)
}
