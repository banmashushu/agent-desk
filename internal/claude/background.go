package claude

import (
	"encoding/json"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

// task is one of the tasks Claude Code runs: an agent or a shell. One in
// the background outlasts the turn that started it.
type task struct {
	info         agent.BackgroundTask
	seq          int    // the order it started in
	run          string // which run of it, as a resumed task runs again under its id
	backgrounded *bool  // as task_started or task_updated says
	awaited      bool   // the turn waits on it
	live         bool   // in Claude Code's latest set of live background tasks
	shown        bool   // was ever in that set
	assumed      bool   // taken for ended as it left the set, before Claude Code said how
}

// taskMessage is what Claude Code says of a task as it starts, works and
// ends.
type taskMessage struct {
	TaskID       string `json:"task_id"`
	RunID        string `json:"run_id"`
	Description  string `json:"description"`
	SubagentType string `json:"subagent_type"`
	TaskType     string `json:"task_type"`
	OutputFile   string `json:"output_file"`
	Prompt       string `json:"prompt"`
	Backgrounded *bool  `json:"is_backgrounded"`
	Awaited      bool   `json:"awaited"`
	Status       string `json:"status"`
	Summary      string `json:"summary"`
	LastTool     string `json:"last_tool_name"`
	Usage        struct {
		ToolUses int `json:"tool_uses"`
	} `json:"usage"`
	Patch struct {
		Backgrounded *bool  `json:"is_backgrounded"`
		Status       string `json:"status"`
		Description  string `json:"description"`
	} `json:"patch"`
}

// onTask follows one of Claude Code's tasks as it starts, works, moves to
// the background and ends.
func (s *session) onTask(subtype string, raw json.RawMessage) {
	var m taskMessage
	if !s.decode(raw, &m) || m.TaskID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, known := s.running[m.TaskID]
	switch {
	case subtype == "task_started":
		// The set may have told of this run already: it keeps what it said.
		if !known || m.RunID == "" || m.RunID != t.run || !t.info.Running() {
			t = s.startTaskLocked(t, known, m.TaskID, m.Description, m.SubagentType, m.TaskType)
		}
		t.run = firstNonEmpty(m.RunID, t.run)
		t.info.OutputFile = firstNonEmpty(strings.TrimSpace(m.OutputFile), t.info.OutputFile)
		t.info.Prompt = firstNonEmpty(strings.TrimSpace(m.Prompt), t.info.Prompt)
		t.backgrounded, t.awaited = m.Backgrounded, m.Awaited
		if s.sawLiveSet {
			// A new run shows once the set has it; one a call waits on
			// only if it ran in the background before.
			t.shown = t.live && (t.shown || !m.Awaited)
		}
	case !known:
		return
	case staleRun(t, m.RunID):
		return // of an earlier run of a task that runs again
	case subtype == "task_progress":
		t.info.LastTool = firstNonEmpty(m.LastTool, t.info.LastTool)
		t.info.ToolUses = max(m.Usage.ToolUses, t.info.ToolUses)
		t.info.Summary = firstNonEmpty(strings.TrimSpace(m.Summary), t.info.Summary)
		t.info.OutputFile = firstNonEmpty(strings.TrimSpace(m.OutputFile), t.info.OutputFile)
	case subtype == "task_updated":
		if m.Patch.Backgrounded != nil {
			t.backgrounded = m.Patch.Backgrounded
		}
		t.info.Description = firstNonEmpty(strings.TrimSpace(m.Patch.Description), t.info.Description)
		if m.Patch.Status != "" {
			t.settle(m.Patch.Status, false)
		}
	case subtype == "task_notification":
		t.info.LastTool = firstNonEmpty(m.LastTool, t.info.LastTool)
		t.info.ToolUses = max(m.Usage.ToolUses, t.info.ToolUses)
		t.info.Summary = firstNonEmpty(strings.TrimSpace(m.Summary), t.info.Summary)
		t.info.OutputFile = firstNonEmpty(strings.TrimSpace(m.OutputFile), t.info.OutputFile)
		t.settle(firstNonEmpty(m.Status, "completed"), false)
	}
	s.running[m.TaskID] = t
	s.reportTasksLocked()
}

// staleRun reports whether a message of run is of an earlier run of t than
// the one that runs now.
func staleRun(t task, run string) bool {
	return run != "" && t.run != "" && run != t.run
}

// startTaskLocked notes a task, or a new run of one, as running.
func (s *session) startTaskLocked(t task, known bool, id, description, subagent, taskType string) task {
	if !known {
		s.taskSeq++
		t.seq = s.taskSeq
	}
	t.info = agent.BackgroundTask{
		ID: id, Description: firstNonEmpty(strings.TrimSpace(description), t.info.Description),
		Kind: firstNonEmpty(taskKind(subagent, taskType), t.info.Kind), Status: "running", Started: time.Now(),
	}
	t.assumed = false
	return t
}

// onLiveTasks takes Claude Code's full set of live background tasks: a task
// in it runs, one that left it ended, however its end was told or not,
// unless it is paused. Ambient tasks are left out, as Claude Code leaves
// them out of what it shows at work, and a run a call waits on shows only
// if it ran in the background before.
func (s *session) onLiveTasks(raw json.RawMessage) {
	var m struct {
		Tasks []struct {
			TaskID       string `json:"task_id"`
			RunID        string `json:"run_id"`
			TaskType     string `json:"task_type"`
			SubagentType string `json:"subagent_type"`
			Description  string `json:"description"`
			Ambient      bool   `json:"ambient"`
			Awaited      bool   `json:"awaited"`
		} `json:"tasks"`
	}
	if !s.decode(raw, &m) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sawLiveSet = true
	live := map[string]bool{}
	for _, lt := range m.Tasks {
		if lt.TaskID == "" || lt.Ambient {
			continue
		}
		live[lt.TaskID] = true
		t, known := s.running[lt.TaskID]
		switch {
		case !known:
			t = s.startTaskLocked(t, known, lt.TaskID, lt.Description, lt.SubagentType, lt.TaskType)
		case staleRun(t, lt.RunID):
			// A new run of the task: what the last one did is not its.
			t = s.startTaskLocked(t, known, lt.TaskID, lt.Description, lt.SubagentType, lt.TaskType)
		case t.assumed:
			t.settle("running", false) // back: it never ended
		}
		t.run = firstNonEmpty(lt.RunID, t.run)
		t.info.Description = firstNonEmpty(strings.TrimSpace(lt.Description), t.info.Description)
		// A run a call waits on still runs; it shows only if it did before.
		t.live, t.shown = true, t.shown || !lt.Awaited
		s.running[lt.TaskID] = t
	}
	for id, t := range s.running {
		if live[id] {
			continue
		}
		t.live = false
		// Claude Code leaves paused tasks out of the set: they did not end.
		if t.shown && t.info.Running() && t.info.Status != "paused" {
			t.settle("completed", true) // its end may yet say how it ended
		}
		s.running[id] = t
	}
	s.reportTasksLocked()
}

// settle notes status; an end stands, unless it was only assumed.
func (t *task) settle(status string, assumed bool) {
	if !t.info.Running() && !t.assumed {
		return
	}
	t.info.Status, t.assumed = status, assumed && agent.TaskEnded(status)
	if agent.TaskEnded(status) {
		t.info.Stopped = time.Now()
	} else {
		t.info.Stopped = time.Time{}
	}
}

func taskKind(subagent, taskType string) string {
	switch {
	case subagent != "":
		return subagent
	case strings.Contains(taskType, "bash") || strings.Contains(taskType, "shell"):
		return "shell"
	}
	return taskType
}
