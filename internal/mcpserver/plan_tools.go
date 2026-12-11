package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agent-desk/internal/agent"
)

type updatePlanItem struct {
	Content    string `json:"content,omitempty" jsonschema:"short imperative step title (2-8 words)"`
	Title      string `json:"title,omitempty" jsonschema:"alias for content"`
	Step       string `json:"step,omitempty" jsonschema:"alias for content"`
	ActiveForm string `json:"activeForm,omitempty" jsonschema:"optional active progress wording used if content is omitted"`
	Status     string `json:"status,omitempty" jsonschema:"step status: pending, in_progress, done, completed, skipped, or failed"`
}

type updatePlanInput struct {
	Items   []updatePlanItem `json:"items,omitempty" jsonschema:"full ordered checklist (3-8 concise steps); replaces the previous checklist"`
	Steps   []updatePlanItem `json:"steps,omitempty" jsonschema:"alias for items"`
	Advance bool             `json:"advance,omitempty" jsonschema:"mark current in_progress step(s) done and move the next pending step to in_progress"`
	Done    []int            `json:"done,omitempty" jsonschema:"1-based indices of steps to mark done"`
	Start   []int            `json:"start,omitempty" jsonschema:"1-based indices of steps to mark in_progress"`
	Clear   bool             `json:"clear,omitempty" jsonschema:"clear the current checklist"`
}

type updatePlanStepOut struct {
	Title  string `json:"title"`
	Status string `json:"status"`
}

type updatePlanOutput struct {
	OK    bool                `json:"ok"`
	Done  int                 `json:"done"`
	Total int                 `json:"total"`
	Steps []updatePlanStepOut `json:"steps"`
}

const updatePlanDescription = "Show and update a live task progress checklist in Agent Desk for multi-step work (3+ distinct steps). " +
	"Call once with items (3-8 short imperative steps, one in_progress and the rest pending) to establish the plan, " +
	"then call with advance=true (or done/start 1-based indices, or an updated items list) as you finish each step. " +
	"Skip for simple 1-2 step questions."

func (s *Server) addPlanTools(srv *mcp.Server, sessionID string) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "update_plan",
		Description: updatePlanDescription,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in updatePlanInput) (*mcp.CallToolResult, updatePlanOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, updatePlanOutput{}, err
		}
		summary, out := s.applyPlanUpdate(sessionID, in)
		return textResult(summary), out, nil
	})
}

func (s *Server) applyPlanUpdate(sessionID string, in updatePlanInput) (string, updatePlanOutput) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.plans == nil {
		s.plans = map[string][]agent.Step{}
	}

	if in.Clear {
		delete(s.plans, sessionID)
		return "Plan cleared.", updatePlanOutput{OK: true, Steps: []updatePlanStepOut{}}
	}

	rawItems := in.Items
	if len(rawItems) == 0 {
		rawItems = in.Steps
	}
	if len(rawItems) > 0 {
		steps := make([]agent.Step, 0, len(rawItems))
		for _, it := range rawItems {
			title := firstNonEmptyPlanTitle(it.Content, it.Title, it.Step, it.ActiveForm)
			if title == "" {
				continue
			}
			steps = append(steps, agent.Step{
				Title:  title,
				Status: agent.NormalizeStepStatus(it.Status),
			})
		}
		if len(steps) == 0 {
			return "No valid plan items provided; pass non-empty content for each step.", buildPlanOutput(s.plans[sessionID], false)
		}
		s.plans[sessionID] = steps
		return formatPlanSummary(steps), buildPlanOutput(steps, true)
	}

	cur := slices.Clone(s.plans[sessionID])
	if len(cur) == 0 {
		return "No active plan yet; pass items to initialize the checklist.", updatePlanOutput{OK: false, Steps: []updatePlanStepOut{}}
	}

	changed := false
	for _, idx := range in.Done {
		if idx >= 1 && idx <= len(cur) {
			cur[idx-1].Status = agent.StepDone
			changed = true
		}
	}
	for _, idx := range in.Start {
		if idx >= 1 && idx <= len(cur) {
			cur[idx-1].Status = agent.StepInProgress
			changed = true
		}
	}
	if in.Advance {
		lastActive := -1
		for i := range cur {
			if cur[i].Status == agent.StepInProgress {
				cur[i].Status = agent.StepDone
				lastActive = i
				changed = true
			}
		}
		for i := lastActive + 1; i < len(cur); i++ {
			if cur[i].Status == agent.StepPending {
				cur[i].Status = agent.StepInProgress
				changed = true
				break
			}
		}
	}
	if changed {
		s.plans[sessionID] = cur
	}
	return formatPlanSummary(cur), buildPlanOutput(cur, true)
}

func firstNonEmptyPlanTitle(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func buildPlanOutput(steps []agent.Step, ok bool) updatePlanOutput {
	out := updatePlanOutput{
		OK:    ok,
		Total: len(steps),
		Steps: make([]updatePlanStepOut, 0, len(steps)),
	}
	for _, st := range steps {
		if st.Status == agent.StepDone {
			out.Done++
		}
		out.Steps = append(out.Steps, updatePlanStepOut{
			Title:  st.Title,
			Status: string(st.Status),
		})
	}
	return out
}

func formatPlanSummary(steps []agent.Step) string {
	done := 0
	activeIdx := -1
	for i, st := range steps {
		if st.Status == agent.StepDone {
			done++
		}
		if st.Status == agent.StepInProgress && activeIdx < 0 {
			activeIdx = i
		}
	}
	if len(steps) == 0 {
		return "Plan cleared."
	}
	if done == len(steps) {
		return fmt.Sprintf("Plan updated (%d/%d done). All steps completed.", done, len(steps))
	}
	if activeIdx >= 0 {
		return fmt.Sprintf("Plan updated (%d/%d done). Current step: %d. %s", done, len(steps), activeIdx+1, steps[activeIdx].Title)
	}
	return fmt.Sprintf("Plan updated (%d/%d done).", done, len(steps))
}
