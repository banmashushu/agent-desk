package dossier

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/todos"
)

const defaultProjectionTokens = 6000

// ProjectionContract declares which slices of a TaskDossier a capability block
// needs in its prompt and what deliverable it is expected to produce.
type ProjectionContract struct {
	IncludeWorkingFacts  bool             `json:"includeWorkingFacts"`
	IncludeSourceSummary bool             `json:"includeSourceSummary"`
	IncludeRawSources    []todos.Platform `json:"includeRawSources,omitempty"`
	RequiredArtifacts    []ArtifactKind   `json:"requiredArtifacts,omitempty"`
	OptionalArtifacts    []ArtifactKind   `json:"optionalArtifacts,omitempty"`
	MaxContextTokens     int              `json:"maxContextTokens,omitempty"`
	ProducesArtifact     ArtifactKind     `json:"producesArtifact,omitempty"`
	CanUpdateFacts       bool             `json:"canUpdateFacts,omitempty"`
	CanProposeMemory     bool             `json:"canProposeMemory,omitempty"`
}

// ProjectOptions provides runtime context assembled alongside the dossier.
type ProjectOptions struct {
	StepGoal       string
	BlockGuidance  string
	MountedSkills  []agent.Skill
	PinnedMemories []config.MemoryEntry
	ReadArtifact   func(dossierID, artifactID string) (string, error)
	ReadSourceRaw  func(dossierID, relPath string) (string, error)
}

// ProjectContext assembles a prioritized, token-budgeted prompt slice from d
// according to contract. Priority order:
//   - P0 (never silently dropped): Goal, StepGoal, Constraints, Decisions, PinnedMemories
//   - P1: ConfirmedFacts & Hypotheses (explicitly separated)
//   - P2: RequiredArtifacts (latest non-superseded revisions; falls back to summary + ref)
//   - P3: Source summaries (and raw source dumps only for IncludeRawSources)
//   - P4: OptionalArtifacts & OpenQuestions
func ProjectContext(d TaskDossier, contract ProjectionContract, opts ProjectOptions) string {
	budget := contract.MaxContextTokens
	if budget <= 0 {
		budget = defaultProjectionTokens
	}

	var sections []string
	used := 0

	appendMust := func(sec string) {
		sec = strings.TrimSpace(sec)
		if sec == "" {
			return
		}
		sections = append(sections, sec)
		used += EstimateTokens(sec)
	}
	appendBudgeted := func(sec string) bool {
		sec = strings.TrimSpace(sec)
		if sec == "" {
			return true
		}
		cost := EstimateTokens(sec)
		if used+cost <= budget {
			sections = append(sections, sec)
			used += cost
			return true
		}
		rem := budget - used
		if rem < 40 {
			return false
		}
		trimmed := trimToTokens(sec, rem)
		if trimmed != "" {
			sections = append(sections, trimmed)
			used += EstimateTokens(trimmed)
		}
		return false
	}

	// P0: Goal, step directive, constraints, human decisions, and pinned rules.
	var p0 strings.Builder
	p0.WriteString("## Task Objective\n")
	p0.WriteString(strings.TrimSpace(d.Facts.Goal))
	if d.Facts.TaskKind != "" {
		fmt.Fprintf(&p0, "\n- Task kind: %s", d.Facts.TaskKind)
	}
	if d.Workspace.ProjectDir != "" {
		fmt.Fprintf(&p0, "\n- Project: %s", d.Workspace.ProjectDir)
	}
	if d.Workspace.Branch != "" {
		fmt.Fprintf(&p0, "\n- Branch: %s", d.Workspace.Branch)
	}
	if goal := strings.TrimSpace(opts.StepGoal); goal != "" {
		fmt.Fprintf(&p0, "\n\n## Current Block Goal\n%s", goal)
	}
	if guide := strings.TrimSpace(opts.BlockGuidance); guide != "" {
		fmt.Fprintf(&p0, "\n\n## Block Guidance\n%s", guide)
	}
	if len(d.Facts.Constraints) > 0 {
		p0.WriteString("\n\n## Hard Constraints\n")
		for _, c := range d.Facts.Constraints {
			if t := strings.TrimSpace(c); t != "" {
				fmt.Fprintf(&p0, "- %s\n", t)
			}
		}
	}
	if len(d.Facts.Decisions) > 0 {
		p0.WriteString("\n\n## Locked Decisions (do not overturn)\n")
		for _, dec := range d.Facts.Decisions {
			fmt.Fprintf(&p0, "- [%s] %s: %s", dec.DecidedBy, dec.Topic, dec.Decision)
			if dec.Rationale != "" {
				fmt.Fprintf(&p0, " (%s)", dec.Rationale)
			}
			p0.WriteByte('\n')
		}
	}
	if len(opts.PinnedMemories) > 0 {
		p0.WriteString("\n\n## Project Core Rules\n")
		for _, mem := range opts.PinnedMemories {
			fmt.Fprintf(&p0, "- [%s] %s: %s\n", mem.Category, mem.Title, strings.TrimSpace(mem.Content))
		}
	}
	if len(opts.MountedSkills) > 0 {
		p0.WriteString("\n\n## Mounted Skills\n")
		for _, sk := range opts.MountedSkills {
			fmt.Fprintf(&p0, "- %s", sk.Name)
			if sk.Description != "" {
				fmt.Fprintf(&p0, ": %s", sk.Description)
			}
			if sk.Path != "" {
				fmt.Fprintf(&p0, " (read %s)", sk.Path)
			}
			p0.WriteByte('\n')
		}
	}
	appendMust(p0.String())

	// P1: Confirmed Facts vs Hypotheses.
	if contract.IncludeWorkingFacts {
		var p1 strings.Builder
		if len(d.Facts.ConfirmedFacts) > 0 {
			p1.WriteString("## Confirmed Facts\n")
			for _, f := range d.Facts.ConfirmedFacts {
				fmt.Fprintf(&p1, "- %s", strings.TrimSpace(f.Statement))
				if len(f.EvidenceRefs) > 0 {
					fmt.Fprintf(&p1, " [evidence: %s]", strings.Join(f.EvidenceRefs, ", "))
				}
				p1.WriteByte('\n')
			}
		}
		if len(d.Facts.Hypotheses) > 0 {
			if p1.Len() > 0 {
				p1.WriteByte('\n')
			}
			p1.WriteString("## Unverified Hypotheses (verify before relying on these)\n")
			for _, h := range d.Facts.Hypotheses {
				fmt.Fprintf(&p1, "- %s\n", strings.TrimSpace(h.Statement))
			}
		}
		appendBudgeted(p1.String())
	}

	// P2: Required Artifacts (latest active revisions only).
	if len(contract.RequiredArtifacts) > 0 {
		var p2 strings.Builder
		for _, kind := range contract.RequiredArtifacts {
			art, ok := d.LatestArtifact(kind)
			if !ok {
				continue
			}
			if p2.Len() == 0 {
				p2.WriteString("## Required Upstream Artifacts\n")
			}
			fmt.Fprintf(&p2, "### %s (%s, v%d)\n", art.Title, art.Kind, art.Revision)
			if art.Summary != "" {
				fmt.Fprintf(&p2, "Summary: %s\n", art.Summary)
			}
			if opts.ReadArtifact != nil {
				if body, err := opts.ReadArtifact(d.ID, art.ID); err == nil && strings.TrimSpace(body) != "" {
					rem := budget - used - EstimateTokens(p2.String())
					if EstimateTokens(body) <= rem/2 && rem > 120 {
						p2.WriteString(strings.TrimSpace(body))
						p2.WriteString("\n\n")
					} else {
						fmt.Fprintf(&p2, "(Full artifact stored at %s; inspect if deeper detail is needed.)\n\n", art.Path)
					}
				}
			}
		}
		appendBudgeted(p2.String())
	}

	// P3: External Source summaries + optional raw excerpts for matching platforms.
	if (contract.IncludeSourceSummary || len(contract.IncludeRawSources) > 0) && len(d.Sources) > 0 {
		var p3 strings.Builder
		p3.WriteString("## External Sources\n")
		for _, src := range d.Sources {
			fmt.Fprintf(&p3, "- [%s]", src.Platform)
			if src.Channel != "" {
				fmt.Fprintf(&p3, " #%s", src.Channel)
			}
			if src.Author != "" {
				fmt.Fprintf(&p3, " @%s", strings.TrimPrefix(src.Author, "@"))
			}
			if src.URI != "" {
				fmt.Fprintf(&p3, " %s", src.URI)
			}
			p3.WriteByte('\n')
			if contract.IncludeSourceSummary && strings.TrimSpace(src.Summary) != "" {
				fmt.Fprintf(&p3, "  Summary: %s\n", strings.TrimSpace(src.Summary))
			}
			if slices.Contains(contract.IncludeRawSources, src.Platform) && src.RawArtifactPath != "" && opts.ReadSourceRaw != nil {
				if raw, err := opts.ReadSourceRaw(d.ID, src.RawArtifactPath); err == nil && strings.TrimSpace(raw) != "" {
					fmt.Fprintf(&p3, "  Raw excerpt:\n%s\n", trimToTokens(strings.TrimSpace(raw), 400))
				}
			}
		}
		appendBudgeted(p3.String())
	}

	// P4: Optional Artifacts & Open Questions.
	if len(contract.OptionalArtifacts) > 0 {
		var p4 strings.Builder
		for _, kind := range contract.OptionalArtifacts {
			art, ok := d.LatestArtifact(kind)
			if !ok {
				continue
			}
			if p4.Len() == 0 {
				p4.WriteString("## Reference Artifacts\n")
			}
			fmt.Fprintf(&p4, "- [%s v%d] %s: %s (%s)\n", art.Kind, art.Revision, art.Title, art.Summary, art.Path)
		}
		appendBudgeted(p4.String())
	}

	if len(d.Facts.OpenQuestions) > 0 {
		var q strings.Builder
		for _, oq := range d.Facts.OpenQuestions {
			if oq.Resolved {
				continue
			}
			if q.Len() == 0 {
				q.WriteString("## Open Questions\n")
			}
			fmt.Fprintf(&q, "- %s\n", strings.TrimSpace(oq.Question))
		}
		appendBudgeted(q.String())
	}

	// Delivery contract reminder (concise).
	if contract.ProducesArtifact != "" {
		appendMust(fmt.Sprintf("## Expected Deliverable\nProduce a clear, structured `%s` output summarizing confirmed findings, changes, and verification.", contract.ProducesArtifact))
	}

	return strings.TrimSpace(strings.Join(sections, "\n\n"))
}

// EstimateTokens conservatively estimates prompt tokens for mixed English/CJK text.
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	var cjk, other int
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			cjk++
		} else {
			other++
		}
	}
	// ~1.5 CJK chars per token, ~4 ASCII/other chars per token.
	tokens := (cjk*2+2)/3 + (other+3)/4
	if tokens < 1 {
		return 1
	}
	return tokens
}

func trimToTokens(s string, maxTokens int) string {
	if maxTokens <= 0 || s == "" {
		return ""
	}
	if EstimateTokens(s) <= maxTokens {
		return s
	}
	runes := []rune(s)
	lo, hi := 0, len(runes)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if EstimateTokens(string(runes[:mid])) <= maxTokens-4 {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo <= 0 {
		return ""
	}
	return strings.TrimSpace(string(runes[:lo])) + "\n...(truncated to context budget)"
}
