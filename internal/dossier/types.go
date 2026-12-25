// Package dossier persists TaskDossiers (living multi-source task context
// packages), versioned block artifacts, and dynamic ExecutionPlans for Agent
// Desk's context-first orchestration.
package dossier

import (
	"slices"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/todos"
)

// ArtifactKind classifies a structured deliverable written by a capability block.
type ArtifactKind string

const (
	ArtifactContextBrief   ArtifactKind = "context_brief"
	ArtifactRootCause      ArtifactKind = "root_cause"
	ArtifactDesignPlan     ArtifactKind = "design_plan"
	ArtifactCodePatch      ArtifactKind = "code_patch"
	ArtifactTestReport     ArtifactKind = "test_report"
	ArtifactReviewFindings ArtifactKind = "review_findings"
	ArtifactReplyDraft     ArtifactKind = "reply_draft"
	ArtifactTicketUpdate   ArtifactKind = "ticket_update"
)

// TaskKind classifies the nature of a task in WorkingFacts.
type TaskKind string

const (
	TaskBugfix        TaskKind = "bugfix"
	TaskFeature       TaskKind = "feature"
	TaskInvestigation TaskKind = "investigation"
	TaskReview        TaskKind = "review"
	TaskOps           TaskKind = "ops"
	TaskComm          TaskKind = "comm"
)

// WorkspaceBinding ties a dossier to a local repository and optional worktree.
type WorkspaceBinding struct {
	ProjectDir   string   `json:"projectDir,omitempty"`
	WorktreeDir  string   `json:"worktreeDir,omitempty"`
	Branch       string   `json:"branch,omitempty"`
	BaseCommit   string   `json:"baseCommit,omitempty"`
	TouchedPaths []string `json:"touchedPaths,omitempty"`
}

// SourceRef indexes one external information source (Jira, Confluence, Slack,
// WeCom, GitHub, Sentry, etc.). Full raw text is stored on disk under sources/
// and fetched on demand rather than stuffed unconditionally into every prompt.
type SourceRef struct {
	ID              string         `json:"id"`
	Platform        todos.Platform `json:"platform"`
	Connector       string         `json:"connector,omitempty"`
	ExternalID      string         `json:"externalId,omitempty"`
	Title           string         `json:"title,omitempty"`
	URI             string         `json:"uri,omitempty"`
	Author          string         `json:"author,omitempty"`
	ChannelID       string         `json:"channelId,omitempty"`
	Channel         string         `json:"channel,omitempty"`
	MessageTS       string         `json:"messageTs,omitempty"`
	ThreadTS        string         `json:"threadTs,omitempty"`
	Summary         string         `json:"summary,omitempty"`
	RawArtifactPath string         `json:"rawArtifactPath,omitempty"`
	ContentHash     string         `json:"contentHash,omitempty"`
	Hydrated        bool           `json:"hydrated,omitempty"`
	FetchedAt       time.Time      `json:"fetchedAt,omitempty"`
	Stale           bool           `json:"stale,omitempty"`
}

// FactItem is a single verified fact or unverified hypothesis recorded during
// investigation and execution.
type FactItem struct {
	ID              string    `json:"id"`
	Statement       string    `json:"statement"`
	EvidenceRefs    []string  `json:"evidenceRefs,omitempty"`
	ProducedByStep  string    `json:"producedByStep,omitempty"`
	VerifiedByHuman bool      `json:"verifiedByHuman,omitempty"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// DecisionRecord captures an explicit decision (human or agent) that downstream
// blocks must respect rather than silently overturn.
type DecisionRecord struct {
	ID        string    `json:"id"`
	Topic     string    `json:"topic"`
	Decision  string    `json:"decision"`
	Rationale string    `json:"rationale,omitempty"`
	DecidedBy string    `json:"decidedBy"` // "human" or "agent:<stepId>"
	At        time.Time `json:"at"`
}

// OpenQuestion tracks an ambiguity that may require user or stakeholder input.
type OpenQuestion struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	Owner    string `json:"owner,omitempty"`
	Answer   string `json:"answer,omitempty"`
	Resolved bool   `json:"resolved,omitempty"`
}

// WorkingFacts holds the concise, always-relevant shared truth for a task.
type WorkingFacts struct {
	Goal           string           `json:"goal"`
	TaskKind       TaskKind         `json:"taskKind,omitempty"`
	ConfirmedFacts []FactItem       `json:"confirmedFacts,omitempty"`
	Hypotheses     []FactItem       `json:"hypotheses,omitempty"`
	Decisions      []DecisionRecord `json:"decisions,omitempty"`
	Constraints    []string         `json:"constraints,omitempty"`
	OpenQuestions  []OpenQuestion   `json:"openQuestions,omitempty"`
}

// ArtifactRef indexes a versioned deliverable file written under artifacts/.
type ArtifactRef struct {
	ID             string       `json:"id"`
	Kind           ArtifactKind `json:"kind"`
	Title          string       `json:"title"`
	Summary        string       `json:"summary"`
	Path           string       `json:"path"`
	MimeType       string       `json:"mimeType,omitempty"`
	ProducedByStep string       `json:"producedByStep,omitempty"`
	Revision       int          `json:"revision"`
	SupersedesID   string       `json:"supersedesId,omitempty"`
	CreatedAt      time.Time    `json:"createdAt"`
}

// MemoryCandidate is a durable project lesson discovered during the task,
// queued for human confirmation before promotion into config.MemoryStore.
type MemoryCandidate struct {
	ID       string                `json:"id"`
	Category config.MemoryCategory `json:"category"`
	Title    string                `json:"title"`
	Content  string                `json:"content"`
	Accepted bool                  `json:"accepted,omitempty"`
}

// TaskDossier is the living single source of truth for one todo/work item.
type TaskDossier struct {
	ID               string            `json:"id"`
	TodoID           string            `json:"todoId,omitempty"`
	Version          int               `json:"version"`
	CreatedAt        time.Time         `json:"createdAt"`
	UpdatedAt        time.Time         `json:"updatedAt"`
	Workspace        WorkspaceBinding  `json:"workspace"`
	Sources          []SourceRef       `json:"sources,omitempty"`
	Facts            WorkingFacts      `json:"facts"`
	Artifacts        []ArtifactRef     `json:"artifacts,omitempty"`
	MemoryCandidates []MemoryCandidate `json:"memoryCandidates,omitempty"`
}

// Clone returns a deep copy of d safe for mutation outside locks.
func (d TaskDossier) Clone() TaskDossier {
	out := d
	out.Workspace.TouchedPaths = slices.Clone(d.Workspace.TouchedPaths)
	out.Sources = slices.Clone(d.Sources)
	out.Facts.ConfirmedFacts = make([]FactItem, len(d.Facts.ConfirmedFacts))
	for i, f := range d.Facts.ConfirmedFacts {
		f.EvidenceRefs = slices.Clone(f.EvidenceRefs)
		out.Facts.ConfirmedFacts[i] = f
	}
	out.Facts.Hypotheses = make([]FactItem, len(d.Facts.Hypotheses))
	for i, f := range d.Facts.Hypotheses {
		f.EvidenceRefs = slices.Clone(f.EvidenceRefs)
		out.Facts.Hypotheses[i] = f
	}
	out.Facts.Decisions = slices.Clone(d.Facts.Decisions)
	out.Facts.Constraints = slices.Clone(d.Facts.Constraints)
	out.Facts.OpenQuestions = slices.Clone(d.Facts.OpenQuestions)
	out.Artifacts = slices.Clone(d.Artifacts)
	out.MemoryCandidates = slices.Clone(d.MemoryCandidates)
	return out
}

// ActiveArtifacts returns non-superseded artifacts in insertion order.
func (d TaskDossier) ActiveArtifacts() []ArtifactRef {
	superseded := make(map[string]bool, len(d.Artifacts))
	for _, a := range d.Artifacts {
		if a.SupersedesID != "" {
			superseded[a.SupersedesID] = true
		}
	}
	out := make([]ArtifactRef, 0, len(d.Artifacts))
	for _, a := range d.Artifacts {
		if !superseded[a.ID] {
			out = append(out, a)
		}
	}
	return out
}

// LatestArtifact returns the newest active artifact of kind, if any.
func (d TaskDossier) LatestArtifact(kind ArtifactKind) (ArtifactRef, bool) {
	active := d.ActiveArtifacts()
	for i := len(active) - 1; i >= 0; i-- {
		if active[i].Kind == kind {
			return active[i], true
		}
	}
	return ArtifactRef{}, false
}

// PlanStatus tracks the lifecycle of a dynamic ExecutionPlan.
type PlanStatus string

const (
	PlanProposed PlanStatus = "proposed"
	PlanRunning  PlanStatus = "running"
	PlanPaused   PlanStatus = "paused"
	PlanDone     PlanStatus = "done"
	PlanStopped  PlanStatus = "stopped"
)

// StepStatus tracks the lifecycle of one PlanStep.
type StepStatus string

const (
	StepPending     StepStatus = "pending"
	StepRunning     StepStatus = "running"
	StepWaitingGate StepStatus = "waiting_gate"
	StepDone        StepStatus = "done"
	StepFailed      StepStatus = "failed"
	StepSkipped     StepStatus = "skipped"
)

// PlanStep is one capability block invocation in a dynamic ExecutionPlan.
type PlanStep struct {
	ID               string         `json:"id"`
	BlockID          string         `json:"blockId"`
	Title            string         `json:"title"`
	Goal             string         `json:"goal"`
	ProviderOverride agent.Provider `json:"providerOverride,omitempty"`
	ModelOverride    string         `json:"modelOverride,omitempty"`
	CommandOverride  string         `json:"commandOverride,omitempty"`
	DependsOn        []string       `json:"dependsOn,omitempty"`
	ExtraSkills      []string       `json:"extraSkills,omitempty"`
	AddedByPolicy    string         `json:"addedByPolicy,omitempty"`
	PolicyNote       string         `json:"policyNote,omitempty"`
	Enabled          bool           `json:"enabled"`
	Status           StepStatus     `json:"status"`
	SkipReason       string         `json:"skipReason,omitempty"`
	RunNodeRef       string         `json:"runNodeRef,omitempty"`
}

// Clone returns a deep copy of s.
func (s PlanStep) Clone() PlanStep {
	out := s
	out.DependsOn = slices.Clone(s.DependsOn)
	out.ExtraSkills = slices.Clone(s.ExtraSkills)
	return out
}

// ReplanDecision records a mid-flight plan adjustment proposed by the planner
// or an analysis step.
type ReplanDecision struct {
	Action      string     `json:"action"` // continue | insert_steps | replace_remaining | pause_for_human
	Reason      string     `json:"reason"`
	InsertAfter string     `json:"insertAfter,omitempty"`
	NewSteps    []PlanStep `json:"newSteps,omitempty"`
	Questions   []string   `json:"questions,omitempty"`
	At          time.Time  `json:"at,omitempty"`
}

// ExecutionPlan is an editable, adaptive multi-block plan attached to a dossier.
type ExecutionPlan struct {
	ID            string           `json:"id"`
	DossierID     string           `json:"dossierId"`
	PlaybookID    string           `json:"playbookId,omitempty"`
	Revision      int              `json:"revision"`
	Status        PlanStatus       `json:"status"`
	Rationale     string           `json:"rationale,omitempty"`
	PlannerSource string           `json:"plannerSource,omitempty"` // "ai:<provider>" or "heuristic"
	Permission    agent.Permission `json:"permission,omitempty"`    // "" (follow Settings default), "auto", "edit", "ask", "plan"
	Worktree      bool             `json:"worktree,omitempty"`
	LinkedRunID   string           `json:"linkedRunId,omitempty"`
	Steps         []PlanStep       `json:"steps"`
	PolicyNotes   []string         `json:"policyNotes,omitempty"`
	ReplanCount   int              `json:"replanCount,omitempty"`
	PendingReplan *ReplanDecision  `json:"pendingReplan,omitempty"`
	ReplanHistory []ReplanDecision `json:"replanHistory,omitempty"`
	CreatedAt     time.Time        `json:"createdAt"`
	UpdatedAt     time.Time        `json:"updatedAt"`
}

// Clone returns a deep copy of p.
func (p ExecutionPlan) Clone() ExecutionPlan {
	out := p
	out.Steps = make([]PlanStep, len(p.Steps))
	for i, st := range p.Steps {
		out.Steps[i] = st.Clone()
	}
	out.PolicyNotes = slices.Clone(p.PolicyNotes)
	if p.PendingReplan != nil {
		pr := *p.PendingReplan
		pr.NewSteps = make([]PlanStep, len(p.PendingReplan.NewSteps))
		for j, st := range p.PendingReplan.NewSteps {
			pr.NewSteps[j] = st.Clone()
		}
		pr.Questions = slices.Clone(p.PendingReplan.Questions)
		out.PendingReplan = &pr
	}
	out.ReplanHistory = make([]ReplanDecision, len(p.ReplanHistory))
	for i, r := range p.ReplanHistory {
		rc := r
		rc.NewSteps = make([]PlanStep, len(r.NewSteps))
		for j, st := range r.NewSteps {
			rc.NewSteps[j] = st.Clone()
		}
		rc.Questions = slices.Clone(r.Questions)
		out.ReplanHistory[i] = rc
	}
	return out
}

// SeedFromTodo builds an initial TaskDossier from a Workbench todo item.
func SeedFromTodo(it todos.Item, now time.Time) TaskDossier {
	if now.IsZero() {
		now = time.Now()
	}
	goal := strings.TrimSpace(it.Title)
	if goal == "" {
		goal = "Untitled task"
	}
	d := TaskDossier{
		TodoID:    it.ID,
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
		Workspace: WorkspaceBinding{
			ProjectDir: strings.TrimSpace(it.ProjectDir),
		},
		Facts: WorkingFacts{
			Goal:     goal,
			TaskKind: inferTaskKind(it),
		},
	}

	if notes := strings.TrimSpace(it.Notes); notes != "" {
		d.Facts.ConfirmedFacts = append(d.Facts.ConfirmedFacts, FactItem{
			ID:              "fact-seed-notes",
			Statement:       notes,
			VerifiedByHuman: true,
			UpdatedAt:       now,
		})
	}
	for i, st := range it.Checklist {
		title := strings.TrimSpace(st.Title)
		if title == "" {
			continue
		}
		prefix := "Pending checklist item: "
		if st.Done {
			prefix = "Completed checklist item: "
		}
		d.Facts.Constraints = append(d.Facts.Constraints, prefix+title)
		_ = i
	}

	hasExternalSource := (it.Source.Platform != "" && it.Source.Platform != todos.PlatformManual) ||
		strings.TrimSpace(it.Source.Permalink) != "" ||
		strings.TrimSpace(it.Source.RawSnippet) != ""
	if hasExternalSource {
		plat := it.Source.Platform
		if plat == "" {
			plat = todos.PlatformLink
		}
		summary := strings.TrimSpace(it.Source.RawSnippet)
		if len(summary) > 360 {
			summary = summary[:360] + "..."
		}
		if summary == "" {
			summary = strings.TrimSpace(it.Source.Permalink)
		}
		d.Sources = append(d.Sources, SourceRef{
			ID:        "src-seed",
			Platform:  plat,
			Connector: strings.TrimSpace(it.Source.Connector),
			Title:     goal,
			URI:       strings.TrimSpace(it.Source.Permalink),
			Author:    strings.TrimSpace(it.Source.SenderName),
			ChannelID: strings.TrimSpace(it.Source.ChannelID),
			Channel:   strings.TrimSpace(it.Source.ChannelName),
			MessageTS: strings.TrimSpace(it.Source.MessageTS),
			ThreadTS:  strings.TrimSpace(it.Source.ThreadTS),
			Summary:   summary,
			Hydrated:  strings.TrimSpace(it.Source.RawSnippet) != "",
			FetchedAt: it.Source.MessageAt,
		})
	}

	return d
}

// ToTodoSource converts a Dossier SourceRef back into a normalized todos.Source
// for deduplication, splitting, and ignore-history tracking.
func (sr SourceRef) ToTodoSource() todos.Source {
	return todos.NormalizeSlackSource(todos.Source{
		Platform:    sr.Platform,
		Connector:   strings.TrimSpace(sr.Connector),
		ChannelID:   strings.TrimSpace(sr.ChannelID),
		ChannelName: strings.TrimSpace(sr.Channel),
		SenderName:  strings.TrimSpace(sr.Author),
		MessageTS:   strings.TrimSpace(sr.MessageTS),
		ThreadTS:    strings.TrimSpace(sr.ThreadTS),
		Permalink:   strings.TrimSpace(sr.URI),
		RawSnippet:  strings.TrimSpace(sr.Summary),
		MessageAt:   sr.FetchedAt,
	})
}

func inferTaskKind(it todos.Item) TaskKind {
	lower := strings.ToLower(it.Title + " " + it.Notes)
	switch {
	case strings.Contains(lower, "bug"), strings.Contains(lower, "fix"),
		strings.Contains(lower, "error"), strings.Contains(lower, "crash"),
		strings.Contains(lower, "timeout"), strings.Contains(lower, "504"),
		strings.Contains(lower, "500"), strings.Contains(lower, "报错"),
		strings.Contains(lower, "超时"), strings.Contains(lower, "修复"),
		strings.Contains(lower, "异常"), strings.Contains(lower, "崩溃"):
		return TaskBugfix
	case it.Category == todos.CategoryReview,
		strings.Contains(lower, "review"), strings.Contains(lower, "评审"):
		return TaskReview
	case strings.Contains(lower, "investigat"), strings.Contains(lower, "排查"),
		strings.Contains(lower, "查一下"), strings.Contains(lower, "分析"),
		strings.Contains(lower, "why "), strings.Contains(lower, "root cause"):
		return TaskInvestigation
	case it.Category == todos.CategoryOps:
		return TaskOps
	case it.Category == todos.CategoryComm, it.Category == todos.CategoryMeeting:
		return TaskComm
	default:
		return TaskFeature
	}
}
