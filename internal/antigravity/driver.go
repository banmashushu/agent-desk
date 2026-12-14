package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"agent-desk/internal/agent"
)

var errNoServer = errors.New("antigravity: the ACP server is not running")

// ClientFunc returns the client of the running ACP server, waiting while one
// is starting.
type ClientFunc func(ctx context.Context) (*Client, error)

// Driver runs Antigravity CLI sessions over one ACP server.
type Driver struct {
	client   ClientFunc
	brainDir string // optional override for tests
	generic  bool   // true for third-party generic ACP servers (not Antigravity)

	mu     sync.Mutex
	models []agent.Model
}

var (
	_ agent.Driver        = (*Driver)(nil)
	_ agent.ModelLister   = (*Driver)(nil)
	_ agent.SkillLister   = (*Driver)(nil)
	_ agent.SessionLister = (*Driver)(nil)
)

// NewDriver returns a driver that reaches the Antigravity ACP server via client.
func NewDriver(client ClientFunc) *Driver {
	return &Driver{client: client}
}

type acpSessionMeta struct {
	SessionID string `json:"sessionId"`
	Models    *struct {
		CurrentModelID  string `json:"currentModelId"`
		AvailableModels []struct {
			ModelID string `json:"modelId"`
			Name    string `json:"name"`
		} `json:"availableModels"`
	} `json:"models"`
	ConfigOptions []acpConfigOption `json:"configOptions"`
	// Modes, when the server tells it, is the mode the session is in.
	Modes *struct {
		CurrentModeID string `json:"currentModeId"`
	} `json:"modes"`
}

// modeIn is the permission a session the server opened works with: the
// mode it says, or else, for a new one, its default; "" when unknown, as
// for a resumed session, which may have been left in any mode.
func (res acpSessionMeta) modeIn(resumed bool) agent.Permission {
	if res.Modes != nil {
		if p, ok := modeToPermission(res.Modes.CurrentModeID); ok {
			return p
		}
	}
	if resumed {
		return ""
	}
	return agent.PermissionAsk
}

type acpConfigOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Category     string `json:"category"`
	CurrentValue string `json:"currentValue"`
	Options      []struct {
		Value string `json:"value"`
		Name  string `json:"name"`
	} `json:"options"`
}

// Start opens a new Antigravity ACP session.
func (d *Driver) Start(ctx context.Context, opts agent.StartOptions) (agent.Session, error) {
	c, err := d.getClient(ctx)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"cwd":        opts.Cwd,
		"mcpServers": mcpServerParams(opts.MCP),
	}
	var res acpSessionMeta
	if err := c.call(ctx, "session/new", params, &res); err != nil {
		return nil, err
	}
	return d.finishOpen(ctx, c, res, opts, res.modeIn(false))
}

// Resume reopens an existing Antigravity conversation by sessionId.
func (d *Driver) Resume(ctx context.Context, providerID string, opts agent.StartOptions) (agent.Session, error) {
	if providerID == "" {
		return nil, errors.New("antigravity: resume needs a session ID")
	}
	c, err := d.getClient(ctx)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"sessionId":  providerID,
		"cwd":        opts.Cwd,
		"mcpServers": mcpServerParams(opts.MCP),
	}
	var res acpSessionMeta
	if err := c.call(ctx, "session/resume", params, &res); err != nil {
		// Fall back to session/load if resume is unavailable for this session.
		if loadErr := c.call(ctx, "session/load", params, &res); loadErr != nil {
			return nil, fmt.Errorf("%w (resume failed: %w)", loadErr, err)
		}
	}
	if res.SessionID == "" {
		res.SessionID = providerID
	}
	return d.finishOpen(ctx, c, res, opts, res.modeIn(true))
}

// finishOpen sets up a session the server opened, in mode current, ""
// when unknown.
func (d *Driver) finishOpen(ctx context.Context, c *Client, res acpSessionMeta, opts agent.StartOptions, current agent.Permission) (agent.Session, error) {
	if res.SessionID == "" {
		return nil, errors.New("antigravity: server returned no session ID")
	}
	if models := parseModels(res); len(models) > 0 {
		d.cacheModels(models)
	}
	s := newACPSession(c, res.SessionID, opts.OnEvent)
	s.perm = current
	s.brainDir = d.brainDir
	s.onModels = d.cacheModels
	if err := c.register(s); err != nil {
		return nil, err
	}
	// Apply initial permission mode and model/effort if requested.
	if opts.Permission != "" {
		if err := s.SetPermission(ctx, opts.Permission); err != nil {
			// Left in its own mode, the agent may run only if that mode is
			// known and no freer than the one chosen: no task may run else.
			if current == "" || agent.Freedom(agent.Antigravity, current) > agent.Freedom(agent.Antigravity, opts.Permission) {
				_ = s.Close()
				return nil, fmt.Errorf("antigravity: the server did not switch to %s mode: %w", opts.Permission, err)
			}
			logger(c.opts.Logger).Warn("antigravity: the server kept its own mode", "mode", current, "want", opts.Permission, "error", err)
		}
	}
	model := opts.Model
	if opts.Model != "" || opts.Effort != "" {
		if err := s.SetModel(ctx, opts.Model, opts.Effort); err != nil {
			logger(c.opts.Logger).Debug("antigravity: initial set_model failed", "error", err)
		}
	}
	if model == "" && res.Models != nil {
		model = res.Models.CurrentModelID
	}
	if model == "" {
		for _, opt := range res.ConfigOptions {
			if (opt.Category == "model" || opt.ID == "model") && strings.TrimSpace(opt.CurrentValue) != "" {
				model = strings.TrimSpace(opt.CurrentValue)
				break
			}
		}
	}
	s.mu.Lock()
	s.model = model
	s.effort = opts.Effort
	s.mu.Unlock()
	s.emit(agent.SessionStarted{ProviderID: res.SessionID, Model: model})
	return s, nil
}

func (d *Driver) cachedModels() []agent.Model {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.models) == 0 {
		return nil
	}
	return slices.Clone(d.models)
}

func (d *Driver) cacheModels(models []agent.Model) {
	if len(models) == 0 {
		return
	}
	d.mu.Lock()
	d.models = slices.Clone(models)
	d.mu.Unlock()
}

// Models returns the models offered by the Antigravity ACP server.
func (d *Driver) Models(ctx context.Context) ([]agent.Model, error) {
	if out := d.cachedModels(); len(out) > 0 {
		return out, nil
	}

	c, err := d.getClient(ctx)
	if err != nil {
		return nil, err
	}
	dir, err := os.UserHomeDir()
	if err != nil || dir == "" {
		dir = os.TempDir()
	}
	var res acpSessionMeta
	if err := c.call(ctx, "session/new", map[string]any{"cwd": dir, "mcpServers": []any{}}, &res); err != nil {
		return nil, err
	}
	if res.SessionID != "" {
		_ = c.call(ctx, "session/close", map[string]any{"sessionId": res.SessionID}, nil)
	}
	models := parseModels(res)
	d.cacheModels(models)
	return slices.Clone(models), nil
}

// Skills returns Antigravity slash commands and project/user SKILL.md skills.
func (d *Driver) Skills(ctx context.Context, cwd string) ([]agent.Skill, error) {
	var c *Client
	if d.client != nil {
		if cli, err := d.client(ctx); err == nil {
			c = cli
		}
	}
	return d.skillsForClient(c, cwd), nil
}

func (d *Driver) skillsForClient(c *Client, cwd string) []agent.Skill {
	var serverCmds []agent.Skill
	if c != nil {
		serverCmds = c.cachedCommands()
	}
	var dirs []agent.SkillDir
	if cwd != "" {
		dirs = append(dirs,
			agent.SkillDir{Path: filepath.Join(cwd, ".agents", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(cwd, ".agent", "skills"), Source: "project"},
		)
		if !d.generic {
			dirs = append(dirs, agent.SkillDir{Path: filepath.Join(cwd, ".gemini", "skills"), Source: "project"})
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs,
			agent.SkillDir{Path: filepath.Join(home, ".agents", "skills"), Source: "user"},
			agent.SkillDir{Path: filepath.Join(home, ".agent", "skills"), Source: "user"},
		)
		if !d.generic {
			dirs = append(dirs,
				agent.SkillDir{Path: filepath.Join(home, ".gemini", "antigravity-cli", "skills"), Source: "user"},
				agent.SkillDir{Path: filepath.Join(home, ".gemini", "antigravity-cli", "builtin", "skills"), Source: "builtin"},
			)
		}
	}
	return agent.MergeSkills(serverCmds, agent.ScanSkillDirs(dirs...))
}

// ListExternal lists saved Antigravity CLI sessions for import.
func (d *Driver) ListExternal(ctx context.Context) ([]agent.ExternalSession, error) {
	c, err := d.getClient(ctx)
	if err != nil {
		return nil, err
	}
	return c.ListExternal(ctx)
}

func (d *Driver) getClient(ctx context.Context) (*Client, error) {
	if d.client == nil {
		return nil, errNoServer
	}
	c, err := d.client(ctx)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errNoServer
	}
	return c, nil
}

func mcpServerParams(m *agent.MCPServer) []any {
	if m == nil {
		return []any{}
	}
	return []any{
		map[string]any{
			"type": "http",
			"name": m.Name,
			"url":  m.URL,
			"headers": []map[string]string{
				{"name": "Authorization", "value": "Bearer " + m.Token},
			},
		},
	}
}

// parseModels extracts selectable models and thinking efforts from ACP's
// configOptions (preferred) or models.availableModels.
func parseModels(res acpSessionMeta) []agent.Model {
	var modelOpt, effortOpt *acpConfigOption
	for i := range res.ConfigOptions {
		opt := &res.ConfigOptions[i]
		switch {
		case opt.Category == "model" || opt.ID == "model":
			modelOpt = opt
		case opt.Category == "thought_level" || opt.ID == "thought_level":
			effortOpt = opt
		}
	}
	if modelOpt != nil && len(modelOpt.Options) > 0 {
		var efforts []string
		defaultEffort := ""
		if effortOpt != nil {
			defaultEffort = effortOpt.CurrentValue
			for _, eo := range effortOpt.Options {
				if eo.Value != "" {
					efforts = append(efforts, eo.Value)
				}
			}
		}
		out := make([]agent.Model, 0, len(modelOpt.Options))
		for _, mo := range modelOpt.Options {
			if mo.Value == "" {
				continue
			}
			name := strings.TrimSpace(mo.Name)
			if name == "" {
				name = mo.Value
			}
			m := agent.Model{
				ID:            mo.Value,
				Name:          name,
				Efforts:       slices.Clone(efforts),
				DefaultEffort: defaultEffort,
				IsDefault:     mo.Value == modelOpt.CurrentValue,
			}
			out = append(out, m)
		}
		return out
	}
	if res.Models != nil && len(res.Models.AvailableModels) > 0 {
		out := make([]agent.Model, 0, len(res.Models.AvailableModels))
		for _, am := range res.Models.AvailableModels {
			if am.ModelID == "" {
				continue
			}
			name := strings.TrimSpace(am.Name)
			if name == "" {
				name = am.ModelID
			}
			out = append(out, agent.Model{
				ID:        am.ModelID,
				Name:      name,
				IsDefault: am.ModelID == res.Models.CurrentModelID,
			})
		}
		return out
	}
	return nil
}
