package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DossierArtifactResult summarizes an artifact written via dossier_write_artifact.
type DossierArtifactResult struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	Summary      string `json:"summary"`
	Path         string `json:"path"`
	Revision     int    `json:"revision"`
	SupersedesID string `json:"supersedes_id,omitempty"`
}

// DossierFactResult summarizes a fact or hypothesis recorded via dossier_record_fact.
type DossierFactResult struct {
	ID        string `json:"id"`
	Statement string `json:"statement"`
	Confirmed bool   `json:"confirmed"`
}

// DossierMemoryResult summarizes a memory candidate queued via dossier_propose_memory.
type DossierMemoryResult struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Title    string `json:"title"`
}

// PlanReplanStepInput specifies one new capability block step proposed during a
// mid-flight adaptive replan.
type PlanReplanStepInput struct {
	BlockID     string   `json:"block_id" jsonschema:"valid CapabilityBlock ID (e.g. gather.external-context, analyze.root-cause, impl.code-change, verify.code-review, deliver.reply-draft, deliver.sync-external)"`
	Title       string   `json:"title,omitempty" jsonschema:"short human-readable step title"`
	Goal        string   `json:"goal" jsonschema:"specific objective for this inserted/replacement step"`
	Provider    string   `json:"provider,omitempty" jsonschema:"optional preferred AI provider slug"`
	ExtraSkills []string `json:"extra_skills,omitempty" jsonschema:"optional skill names to mount onto this block"`
}

// PlanReplanInput is the argument payload for plan_propose_replan.
type PlanReplanInput struct {
	Action    string                `json:"action" jsonschema:"insert_steps, replace_remaining, or pause_for_human"`
	Reason    string                `json:"reason" jsonschema:"clear explanation of why the current plan should pivot based on newly discovered facts"`
	NewSteps  []PlanReplanStepInput `json:"new_steps,omitempty" jsonschema:"new steps to splice in or replace remaining pending steps"`
	Questions []string              `json:"questions,omitempty" jsonschema:"clarifying questions for the human when action is pause_for_human"`
}

// PlanReplanResult summarizes a proposed mid-flight replan awaiting confirmation.
type PlanReplanResult struct {
	Accepted bool   `json:"accepted"`
	Action   string `json:"action"`
	Reason   string `json:"reason"`
	Status   string `json:"status"`
}

// ReplanControlPlane allows an agent bound to a TaskDossier run to propose a
// mid-flight adaptive pivot that pauses downstream dispatch for human confirmation.
type ReplanControlPlane interface {
	PlanProposeReplan(sessionID string, in PlanReplanInput) (PlanReplanResult, error)
}

// DossierControlPlane exposes session-scoped TaskDossier read/write tools to
// agents participating in a Smart Plan or dossier-backed workflow run.
// Session isolation is enforced server-side: callers never specify a dossier ID.
type DossierControlPlane interface {
	HasDossier(sessionID string) bool
	DossierRead(sessionID, section, artifactID, sourceID string) (string, error)
	DossierWriteArtifact(sessionID, kind, title, summary, content, mimeType string) (DossierArtifactResult, error)
	DossierRecordFact(sessionID, statement string, confirmed bool, evidenceRefs []string) (DossierFactResult, error)
	DossierProposeMemory(sessionID, category, title, content string) (DossierMemoryResult, error)
}

type dossierReadInput struct {
	Section    string `json:"section,omitempty" jsonschema:"overview, facts, sources, or artifacts (defaults to overview)"`
	ArtifactID string `json:"artifact_id,omitempty" jsonschema:"optional artifact ID to read full content"`
	SourceID   string `json:"source_id,omitempty" jsonschema:"optional source ID to read full raw source text"`
}

type dossierWriteArtifactInput struct {
	Kind     string `json:"kind" jsonschema:"deliverable kind: context_brief, root_cause, design_plan, code_patch, test_report, review_findings, reply_draft, or ticket_update"`
	Title    string `json:"title" jsonschema:"short human-readable title for this artifact"`
	Summary  string `json:"summary,omitempty" jsonschema:"1-3 sentence concise summary for downstream planners and humans"`
	Content  string `json:"content" jsonschema:"full structured Markdown, JSON, or diff deliverable"`
	MimeType string `json:"mime_type,omitempty" jsonschema:"optional mime type: text/markdown (default), application/json, or text/x-diff"`
}

type dossierRecordFactInput struct {
	Statement    string   `json:"statement" jsonschema:"clear, concise factual finding or unverified hypothesis"`
	Confirmed    bool     `json:"confirmed,omitempty" jsonschema:"true for verified facts backed by evidence; false for unverified hypotheses"`
	EvidenceRefs []string `json:"evidence_refs,omitempty" jsonschema:"optional file:line citations, source IDs, or artifact IDs supporting this finding"`
}

type dossierProposeMemoryInput struct {
	Category string `json:"category,omitempty" jsonschema:"pitfall, architecture, build, or convention"`
	Title    string `json:"title" jsonschema:"short title for the reusable project lesson"`
	Content  string `json:"content" jsonschema:"actionable lesson queued for human approval before entering shared project memory"`
}

func (s *Server) addDossierTools(srv *mcp.Server, sessionID string, _ SessionPolicy, dp DossierControlPlane) {
	if dp == nil || !dp.HasDossier(sessionID) {
		return
	}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "dossier_read",
		Description: "Read structured context from this task's living TaskDossier (overview, facts/decisions, external sources, versioned artifacts, or full text of a specific artifact_id/source_id).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in dossierReadInput) (*mcp.CallToolResult, map[string]any, error) {
		if err := s.live(sessionID); err != nil {
			return nil, nil, err
		}
		out, err := dp.DossierRead(sessionID, in.Section, in.ArtifactID, in.SourceID)
		if err != nil {
			return nil, nil, err
		}
		return textResult(out), map[string]any{"content": out}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "dossier_write_artifact",
		Description: "Save a versioned structured deliverable (e.g. context_brief, root_cause, design_plan, code_patch, test_report, review_findings, reply_draft) to this task's TaskDossier. Automatically supersedes earlier revisions of the same kind so downstream blocks always read the latest truth. Allowed even in Plan/read-only mode.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in dossierWriteArtifactInput) (*mcp.CallToolResult, DossierArtifactResult, error) {
		if err := s.live(sessionID); err != nil {
			return nil, DossierArtifactResult{}, err
		}
		res, err := dp.DossierWriteArtifact(sessionID, in.Kind, in.Title, in.Summary, in.Content, in.MimeType)
		if err != nil {
			return nil, DossierArtifactResult{}, err
		}
		return textResult(fmt.Sprintf("Saved %s v%d (%s): %s", res.Kind, res.Revision, res.ID, strings.TrimSpace(res.Title))), res, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "dossier_record_fact",
		Description: "Record a verified fact (confirmed=true) or an unverified hypothesis (confirmed=false) into this task's shared WorkingFacts. Always separate verified findings from hypotheses; never overwrites human-verified facts or decisions. Allowed even in Plan/read-only mode.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in dossierRecordFactInput) (*mcp.CallToolResult, DossierFactResult, error) {
		if err := s.live(sessionID); err != nil {
			return nil, DossierFactResult{}, err
		}
		res, err := dp.DossierRecordFact(sessionID, in.Statement, in.Confirmed, in.EvidenceRefs)
		if err != nil {
			return nil, DossierFactResult{}, err
		}
		label := "hypothesis"
		if res.Confirmed {
			label = "confirmed fact"
		}
		return textResult(fmt.Sprintf("Recorded %s (%s): %s", label, res.ID, res.Statement)), res, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "dossier_propose_memory",
		Description: "Queue a reusable project lesson or pitfall as a MemoryCandidate on this TaskDossier for one-click human approval into shared project memory. Allowed even in Plan/read-only mode.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in dossierProposeMemoryInput) (*mcp.CallToolResult, DossierMemoryResult, error) {
		if err := s.live(sessionID); err != nil {
			return nil, DossierMemoryResult{}, err
		}
		res, err := dp.DossierProposeMemory(sessionID, in.Category, in.Title, in.Content)
		if err != nil {
			return nil, DossierMemoryResult{}, err
		}
		return textResult(fmt.Sprintf("Queued memory candidate %q (%s) for human review.", res.Title, res.ID)), res, nil
	})

	if rp, ok := s.opts.Workspace.(ReplanControlPlane); ok {
		mcp.AddTool(srv, &mcp.Tool{
			Name:        "plan_propose_replan",
			Description: "Propose a mid-flight adaptive plan pivot when newly discovered facts show remaining steps should change (e.g., not a code bug -> replace_remaining with deliver.reply-draft, or insert_steps to gather missing docs, or pause_for_human to ask clarifying questions). Pauses downstream steps cleanly for one-click human confirmation. Allowed even in Plan/read-only mode.",
		}, func(_ context.Context, _ *mcp.CallToolRequest, in PlanReplanInput) (*mcp.CallToolResult, PlanReplanResult, error) {
			if err := s.live(sessionID); err != nil {
				return nil, PlanReplanResult{}, err
			}
			res, err := rp.PlanProposeReplan(sessionID, in)
			if err != nil {
				return nil, PlanReplanResult{}, err
			}
			return textResult(fmt.Sprintf("Proposed %s replan (%s). Downstream steps are paused for user confirmation.", res.Action, res.Reason)), res, nil
		})
	}
}
