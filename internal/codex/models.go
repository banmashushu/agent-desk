package codex

import (
	"context"
	"fmt"

	"agent-desk/internal/agent"
)

// maxModelPages bounds how many pages of models are read.
const maxModelPages = 10

type wireModel struct {
	ID          string `json:"id"`
	Model       string `json:"model"`
	DisplayName string `json:"displayName"`
	Hidden      bool   `json:"hidden"`
	IsDefault   bool   `json:"isDefault"`
	Efforts     []struct {
		Effort string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
	DefaultEffort string `json:"defaultReasoningEffort"`
	ServiceTiers  []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"serviceTiers"`
	AdditionalSpeedTiers []string `json:"additionalSpeedTiers"`
}

// Models lists the models the app server offers the user.
func (d *Driver) Models(ctx context.Context) ([]agent.Model, error) {
	c, err := d.client(ctx)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errNoServer
	}
	models, def, err := c.listModels(ctx)
	if err != nil {
		return nil, err
	}
	efforts := make(map[string]string, len(models))
	for _, m := range models {
		efforts[m.ID] = m.DefaultEffort
	}
	d.mu.Lock()
	d.efforts, d.listedDefault = efforts, def
	d.mu.Unlock()
	return models, nil
}

// defaultEffort is a model's own default effort, listing the models when
// they were not listed yet; "" when unknown.
func (d *Driver) defaultEffort(ctx context.Context, model string) string {
	d.mu.Lock()
	e, ok := d.efforts[model]
	d.mu.Unlock()
	if ok {
		return e
	}
	if _, err := d.Models(ctx); err != nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.efforts[model]
}

// configuredDefault is the model and effort the user's Codex configuration
// sets for cwd, or else the model Codex marks as its default. Only those two
// values are read from the configuration.
func (d *Driver) configuredDefault(ctx context.Context, cwd string) (string, string) {
	if c, err := d.client(ctx); err == nil && c != nil {
		var res struct {
			Config struct {
				Model  string `json:"model"`
				Effort string `json:"model_reasoning_effort"`
			} `json:"config"`
		}
		if c.call(ctx, "config/read", map[string]any{"cwd": cwd}, &res) == nil && res.Config.Model != "" {
			return res.Config.Model, res.Config.Effort
		}
	}
	d.mu.Lock()
	m, listed := d.listedDefault, d.efforts != nil
	d.mu.Unlock()
	if !listed {
		if _, err := d.Models(ctx); err != nil {
			return "", ""
		}
		d.mu.Lock()
		m = d.listedDefault
		d.mu.Unlock()
	}
	return m, ""
}

// Models lists the models the server offers, page by page; hidden ones are
// left out, as the server's own pickers leave them out.
func (c *Client) Models(ctx context.Context) ([]agent.Model, error) {
	models, _, err := c.listModels(ctx)
	return models, err
}

// listModels also says which model the server marks as its default.
func (c *Client) listModels(ctx context.Context) (out []agent.Model, def string, err error) {
	cursor := ""
	for page := 0; page < maxModelPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var res struct {
			Data       []wireModel `json:"data"`
			NextCursor *string     `json:"nextCursor"`
		}
		if err := c.call(ctx, "model/list", params, &res); err != nil {
			return nil, "", err
		}
		for _, m := range res.Data {
			if !m.Hidden && firstNonEmpty(m.Model, m.ID) != "" {
				out = append(out, m.toModel())
				if m.IsDefault {
					def = out[len(out)-1].ID
				}
			}
		}
		if res.NextCursor == nil || *res.NextCursor == "" {
			return out, def, nil
		}
		cursor = *res.NextCursor
	}
	return out, def, fmt.Errorf("codex: model/list: more than %d pages", maxModelPages)
}

func (m wireModel) toModel() agent.Model {
	// Codex is asked for a model by its model name; the ID only keys lists.
	name := firstNonEmpty(m.Model, m.ID)
	out := agent.Model{ID: name, Name: firstNonEmpty(m.DisplayName, name), DefaultEffort: m.DefaultEffort, IsDefault: m.IsDefault}
	for _, e := range m.Efforts {
		if e.Effort != "" {
			out.Efforts = append(out.Efforts, e.Effort)
		}
	}
	for _, st := range m.ServiceTiers {
		if st.ID != "" && st.ID != "default" && st.ID != "standard" && st.ID != "flex" {
			out.FastTier = st.ID
			break
		}
	}
	if out.FastTier == "" {
		for _, id := range m.AdditionalSpeedTiers {
			if id != "" && id != "default" && id != "standard" && id != "flex" {
				out.FastTier = id
				break
			}
		}
	}
	return out
}
