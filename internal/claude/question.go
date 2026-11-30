package claude

import (
	"encoding/json"
	"strings"

	"agent-desk/internal/agent"
)

type wireQuestion struct {
	Question    string `json:"question"`
	Header      string `json:"header"`
	MultiSelect bool   `json:"multiSelect"`
	Options     []struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	} `json:"options"`
}

// parseQuestions reads Claude Code's AskUserQuestion input into questions
// agent-desk can show. Empty or unreadable input returns ok=false.
func parseQuestions(input json.RawMessage) ([]agent.Question, bool) {
	var in struct {
		Questions []wireQuestion `json:"questions"`
	}
	if json.Unmarshal(input, &in) != nil || len(in.Questions) == 0 {
		return nil, false
	}
	out := make([]agent.Question, 0, len(in.Questions))
	for _, wq := range in.Questions {
		text := strings.TrimSpace(wq.Question)
		if text == "" {
			continue
		}
		opts := make([]agent.QuestionOption, 0, len(wq.Options))
		for _, o := range wq.Options {
			if strings.TrimSpace(o.Label) != "" {
				opts = append(opts, agent.QuestionOption{Label: o.Label, Description: o.Description})
			}
		}
		out = append(out, agent.Question{
			ID:          wq.Question,
			Header:      wq.Header,
			Text:        text,
			Options:     opts,
			MultiSelect: wq.MultiSelect,
			AllowOther:  true,
		})
	}
	return out, len(out) > 0
}

// questionReply builds Claude Code's can_use_tool response for AskUserQuestion,
// preserving the original input fields and attaching the user's answers map.
func questionReply(origInput json.RawMessage, answers map[string][]string) map[string]any {
	updated := map[string]any{}
	if len(origInput) > 0 {
		_ = json.Unmarshal(origInput, &updated)
	}
	flat := make(map[string]string, len(answers))
	for k, vals := range answers {
		kept := make([]string, 0, len(vals))
		for _, v := range vals {
			if t := strings.TrimSpace(v); t != "" {
				kept = append(kept, t)
			}
		}
		if len(kept) > 0 {
			flat[k] = strings.Join(kept, ", ")
		}
	}
	updated["answers"] = flat
	return map[string]any{"behavior": "allow", "updatedInput": updated}
}
