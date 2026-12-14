package codex

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"agent-desk/internal/agent"
)

// approvalKinds are the server requests that wait on the user. Every other
// server request is refused.
var approvalKinds = map[string]agent.ApprovalKind{
	"item/commandExecution/requestApproval": agent.ApprovalCommand,
	"item/fileChange/requestApproval":       agent.ApprovalFileChange,
	"item/permissions/requestApproval":      agent.ApprovalPermissions,
}

// approvalParams reads the three approval requests; each sets its own part.
type approvalParams struct {
	ThreadID           string            `json:"threadId"`
	TurnID             string            `json:"turnId"`
	ItemID             string            `json:"itemId"`
	Reason             *string           `json:"reason"`
	Cwd                *string           `json:"cwd"`
	Command            *string           `json:"command"`
	CommandActions     []commandAction   `json:"commandActions"`
	AvailableDecisions []json.RawMessage `json:"availableDecisions"`
	Network            *struct {
		Host     string `json:"host"`
		Protocol string `json:"protocol"`
	} `json:"networkApprovalContext"`
	// Kind tells input for a running command from a new command.
	Kind string `json:"kind"`
	// AdditionalPermissions is what allowing a command also grants.
	AdditionalPermissions json.RawMessage `json:"additionalPermissions"`
	GrantRoot             *string         `json:"grantRoot"`
	Permissions           json.RawMessage `json:"permissions"`
	// An MCP server's elicitation: Codex asks this way before an MCP tool
	// runs.
	ServerName      string          `json:"serverName"`
	Mode            string          `json:"mode"`
	RequestedSchema json.RawMessage `json:"requestedSchema"`
	Meta            struct {
		ApprovalKind string          `json:"codex_approval_kind"`
		Persist      []string        `json:"persist"`
		ToolName     string          `json:"tool_name"`
		ToolParams   json.RawMessage `json:"tool_params"`
	} `json:"_meta"`
}

// maxToolParams bounds the arguments an MCP tool approval shows whole.
const maxToolParams = 16 << 10

// isToolCall reports whether an elicitation only asks whether an MCP tool
// may run: a form with nothing to fill in. Other elicitations want input
// agent-desk does not collect.
func (p approvalParams) isToolCall() bool {
	if p.Mode != "form" || p.Meta.ApprovalKind != "mcp_tool_call" {
		return false
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	return len(p.RequestedSchema) == 0 || (json.Unmarshal(p.RequestedSchema, &schema) == nil && len(schema.Properties) == 0)
}

var codexAgentDeskReadOnlyTools = map[string]bool{
	"chrome_list_tabs":       true,
	"chrome_snapshot":        true,
	"chrome_screenshot":      true,
	"chrome_console_network": true,
	"computer_list_apps":     true,
	"computer_list_windows":  true,
	"computer_ui_tree":       true,
	"computer_screenshot":    true,
	"memory_search":          true,
	"shared_kv_get":          true,
	"shared_kv_list":         true,
	"list_agents":            true,
	"get_agent_status":       true,
	"get_agent_result":       true,
	"get_agent_diff":         true,
	"get_workflow_status":    true,
	"list_automations":       true,
	"github_ci_runs":         true,
	"github_ci_logs":         true,
}

var codexAgentDeskComputerTools = map[string]bool{
	"computer_list_apps":    true,
	"computer_list_windows": true,
	"computer_ui_tree":      true,
	"computer_screenshot":   true,
	"computer_ax_action":    true,
	"computer_ax_set_value": true,
	"computer_click":        true,
	"computer_type":         true,
	"computer_press_key":    true,
	"computer_scroll":       true,
}

func isCodexAgentDeskServer(srv string) bool {
	s := strings.ToLower(strings.TrimSpace(srv))
	if s == "" || strings.ContainsAny(s, " \t\r\n/\\:") {
		return false
	}
	return s == "agent_desk" || strings.HasPrefix(s, "agent_desk_")
}

func (p approvalParams) isAutoAllowedEditMCP() bool {
	if !isCodexAgentDeskServer(p.ServerName) {
		return false
	}
	tool := strings.ToLower(strings.TrimSpace(p.Meta.ToolName))
	return codexAgentDeskComputerTools[tool] || codexAgentDeskReadOnlyTools[tool]
}

func (p approvalParams) toolKey() string {
	if p.ServerName == "" || p.Meta.ToolName == "" {
		return ""
	}
	if isCodexAgentDeskServer(p.ServerName) {
		tool := strings.ToLower(strings.TrimSpace(p.Meta.ToolName))
		switch {
		case codexAgentDeskComputerTools[tool]:
			return "agent_desk:computer"
		case tool == "chrome_eval_js":
			return "agent_desk:chrome:eval_js"
		case strings.HasPrefix(tool, "chrome_") && codexAgentDeskReadOnlyTools[tool]:
			return "agent_desk:chrome:read"
		case strings.HasPrefix(tool, "chrome_"):
			return "agent_desk:chrome:write"
		}
	}
	return p.ServerName + "." + p.Meta.ToolName
}

// toolCall describes an MCP tool call: its tool and its exact arguments.
// Arguments that are not a readable object, or too long to show, make the
// request one that can only be refused.
func (p approvalParams) toolCall() (title, detail string, ok bool) {
	title = p.ServerName + "." + p.Meta.ToolName
	var args map[string]json.RawMessage
	if json.Unmarshal(p.Meta.ToolParams, &args) != nil || args == nil {
		return title, "", false
	}
	var b bytes.Buffer
	if json.Compact(&b, p.Meta.ToolParams) != nil || b.Len() > maxToolParams {
		return title, "", false
	}
	return title, b.String(), true
}

// Codex's names for the decisions.
var wireDecisions = map[agent.Decision]string{
	agent.Allow:           "accept",
	agent.AllowForSession: "acceptForSession",
	agent.Deny:            "decline",
	agent.DenyAndStop:     "cancel",
}

var allDecisions = []agent.Decision{agent.Allow, agent.AllowForSession, agent.Deny, agent.DenyAndStop}

// offered returns the plain decisions the server offers for a command; the
// policy amendments it may also offer are left out.
func (p approvalParams) offered() []string {
	var out []string
	for _, raw := range p.AvailableDecisions {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			out = append(out, s)
		}
	}
	return out
}

// newApproval describes a request for the user. started is the item the
// request is about, when the server announced it. A request whose extra
// access cannot be shown in full offers only refusals.
func newApproval(kind agent.ApprovalKind, p approvalParams, id string, started *agent.Item) agent.Approval {
	a := agent.Approval{ID: id, Kind: kind, Detail: deref(p.Reason)}
	readable := true
	switch kind {
	case agent.ApprovalCommand:
		// The exact command that runs, not the parsed summary of it.
		a.Title = deref(p.Command)
		if a.Title == "" {
			a.Title = commandTitle(p.CommandActions, "")
		}
		if p.Network != nil {
			a.Title = p.Network.Protocol + "://" + p.Network.Host
		}
		if p.Kind == "writeStdin" {
			a.Kind = agent.ApprovalTerminalInput
		}
		if a.Detail == "" {
			a.Detail = deref(p.Cwd)
		}
		a.Access, readable = parseAccess(p.AdditionalPermissions)
		a.Options = commandOptions(p.offered())
	case agent.ApprovalFileChange:
		a.Title = deref(p.GrantRoot)
		if started != nil {
			if started.Title != "" {
				a.Title = started.Title
			}
			if a.Detail == "" && started.Text != "" {
				a.Detail = started.Text
			}
		}
		a.Options = allDecisions
	case agent.ApprovalPermissions:
		a.Access, readable = parseAccess(p.Permissions)
		a.Options = []agent.Decision{agent.Allow, agent.AllowForSession, agent.Deny}
	case agent.ApprovalTool:
		a.Title, a.Detail, readable = p.toolCall()
		a.Options = allDecisions
	}
	if !readable {
		a.Access = nil
		a.Partial = true
		a.Options = refusals(a.Options)
	}
	return a
}

// refusals keeps the decisions that refuse.
func refusals(options []agent.Decision) []agent.Decision {
	var out []agent.Decision
	for _, d := range options {
		if d == agent.Deny || d == agent.DenyAndStop {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		out = []agent.Decision{agent.DenyAndStop}
	}
	return out
}

func commandOptions(offered []string) []agent.Decision {
	if len(offered) == 0 {
		return allDecisions
	}
	var out []agent.Decision
	for _, d := range allDecisions {
		if slices.Contains(offered, wireDecisions[d]) {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return allDecisions
	}
	return out
}

// commandDecision names d the way the server offered it. A decision the
// server did not offer becomes the nearest stricter one.
func commandDecision(d agent.Decision, offered []string) string {
	want := wireDecisions[d]
	if len(offered) == 0 || slices.Contains(offered, want) {
		return want
	}
	switch d {
	case agent.Allow, agent.AllowForSession:
		return "accept"
	default:
		if d == agent.DenyAndStop || !slices.Contains(offered, "decline") {
			return "cancel"
		}
		return "decline"
	}
}

// approvalAnswer is the reply to a request the user decided on.
func approvalAnswer(kind agent.ApprovalKind, p approvalParams, d agent.Decision) any {
	switch kind {
	case agent.ApprovalCommand:
		return map[string]string{"decision": commandDecision(d, p.offered())}
	case agent.ApprovalTool:
		switch d {
		case agent.Allow:
			return map[string]any{"action": "accept", "content": map[string]any{}}
		case agent.AllowForSession:
			ans := map[string]any{"action": "accept", "content": map[string]any{}}
			if slices.Contains(p.Meta.Persist, "session") {
				ans["_meta"] = map[string]any{"persist": "session"}
			}
			return ans
		case agent.Deny:
			return map[string]any{"action": "decline"}
		default:
			return map[string]any{"action": "cancel"}
		}
	case agent.ApprovalPermissions:
		if d != agent.Allow && d != agent.AllowForSession {
			return map[string]any{"permissions": struct{}{}, "scope": "turn"}
		}
		scope := "turn"
		if d == agent.AllowForSession {
			scope = "session"
		}
		granted := p.Permissions
		if len(granted) == 0 || string(granted) == "null" {
			granted = json.RawMessage(`{}`)
		}
		return map[string]any{"permissions": granted, "scope": scope}
	default:
		decision, ok := wireDecisions[d]
		if !ok {
			decision = "cancel"
		}
		return map[string]string{"decision": decision}
	}
}
