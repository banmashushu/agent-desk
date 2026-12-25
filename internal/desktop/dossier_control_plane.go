package desktop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
	"agent-desk/internal/mcpserver"
	"agent-desk/internal/workflow"
)

type sessionDossierBinding struct {
	dossierID string
	runID     string
	nodeID    string
}

func (w *workspaceControlPlane) attachDossier(st *dossier.Store, reg *blocks.Registry) {
	if reg == nil {
		reg = blocks.NewRegistry()
	}
	w.mu.Lock()
	w.dossiers = st
	w.blockReg = reg
	w.mu.Unlock()
}

func (w *workspaceControlPlane) attachBlockCatalog(cat *blocks.CatalogStore) {
	w.mu.Lock()
	w.blockCatalog = cat
	w.mu.Unlock()
}

func (w *workspaceControlPlane) liveBlockRegistry() *blocks.Registry {
	w.mu.RLock()
	cat := w.blockCatalog
	reg := w.blockReg
	w.mu.RUnlock()
	if cat != nil {
		return cat.Registry()
	}
	if reg != nil {
		return reg
	}
	return blocks.NewRegistry()
}

func (w *workspaceControlPlane) bindSessionDossier(sessionID, dossierID, runID, nodeID string) {
	sessionID = strings.TrimSpace(sessionID)
	dossierID = strings.TrimSpace(dossierID)
	if sessionID == "" || dossierID == "" {
		return
	}
	w.mu.Lock()
	if w.sessionDossiers == nil {
		w.sessionDossiers = map[string]sessionDossierBinding{}
	}
	w.sessionDossiers[sessionID] = sessionDossierBinding{
		dossierID: dossierID,
		runID:     strings.TrimSpace(runID),
		nodeID:    strings.TrimSpace(nodeID),
	}
	w.mu.Unlock()
}

func (w *workspaceControlPlane) dossierBinding(sessionID string) (sessionDossierBinding, *dossier.Store, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.dossiers == nil {
		return sessionDossierBinding{}, nil, false
	}
	b, ok := w.sessionDossiers[strings.TrimSpace(sessionID)]
	if !ok || b.dossierID == "" {
		return sessionDossierBinding{}, nil, false
	}
	return b, w.dossiers, true
}

// HasDossier reports whether sessionID is bound to a TaskDossier.
func (w *workspaceControlPlane) HasDossier(sessionID string) bool {
	_, _, ok := w.dossierBinding(sessionID)
	return ok
}

// DossierRead serves section-level or artifact/source full-text reads strictly
// scoped to sessionID's bound TaskDossier.
func (w *workspaceControlPlane) DossierRead(sessionID, section, artifactID, sourceID string) (string, error) {
	b, st, ok := w.dossierBinding(sessionID)
	if !ok {
		return "", errors.New("no TaskDossier bound to this session")
	}
	if aid := strings.TrimSpace(artifactID); aid != "" {
		body, ref, err := st.ReadArtifact(b.dossierID, aid)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("# %s (%s v%d)\n\n%s", ref.Title, ref.Kind, ref.Revision, strings.TrimSpace(body)), nil
	}
	d, found, err := st.Get(b.dossierID)
	if err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf("dossier %q not found", b.dossierID)
	}
	if sid := strings.TrimSpace(sourceID); sid != "" {
		for _, src := range d.Sources {
			if src.ID == sid {
				if src.RawArtifactPath != "" {
					if raw, err := st.ReadSourceRaw(b.dossierID, src.RawArtifactPath); err == nil {
						return fmt.Sprintf("# Source %s [%s]\nURI: %s\n\n%s", src.ID, src.Platform, src.URI, strings.TrimSpace(raw)), nil
					}
				}
				return fmt.Sprintf("# Source %s [%s]\nURI: %s\nSummary: %s", src.ID, src.Platform, src.URI, src.Summary), nil
			}
		}
		return "", fmt.Errorf("source %q not found in dossier", sid)
	}

	sec := strings.ToLower(strings.TrimSpace(section))
	if sec == "" {
		sec = "overview"
	}
	var out strings.Builder
	writeFacts := func() {
		fmt.Fprintf(&out, "## Goal\n%s\n", strings.TrimSpace(d.Facts.Goal))
		if len(d.Facts.Constraints) > 0 {
			out.WriteString("\n## Constraints\n")
			for _, c := range d.Facts.Constraints {
				fmt.Fprintf(&out, "- %s\n", c)
			}
		}
		if len(d.Facts.Decisions) > 0 {
			out.WriteString("\n## Locked Decisions\n")
			for _, dec := range d.Facts.Decisions {
				fmt.Fprintf(&out, "- [%s] %s: %s\n", dec.DecidedBy, dec.Topic, dec.Decision)
			}
		}
		if len(d.Facts.ConfirmedFacts) > 0 {
			out.WriteString("\n## Confirmed Facts\n")
			for _, f := range d.Facts.ConfirmedFacts {
				fmt.Fprintf(&out, "- (%s) %s\n", f.ID, f.Statement)
			}
		}
		if len(d.Facts.Hypotheses) > 0 {
			out.WriteString("\n## Unverified Hypotheses\n")
			for _, h := range d.Facts.Hypotheses {
				fmt.Fprintf(&out, "- (%s) %s\n", h.ID, h.Statement)
			}
		}
	}
	writeSources := func() {
		out.WriteString("## External Sources\n")
		if len(d.Sources) == 0 {
			out.WriteString("(none)\n")
			return
		}
		for _, src := range d.Sources {
			fmt.Fprintf(&out, "- (%s) [%s] %s %s\n", src.ID, src.Platform, src.URI, src.Summary)
		}
	}
	writeArtifacts := func() {
		out.WriteString("## Active Artifacts\n")
		active := d.ActiveArtifacts()
		if len(active) == 0 {
			out.WriteString("(none)\n")
			return
		}
		for _, a := range active {
			fmt.Fprintf(&out, "- (%s) [%s v%d] %s: %s\n", a.ID, a.Kind, a.Revision, a.Title, a.Summary)
		}
	}

	switch sec {
	case "facts":
		writeFacts()
	case "sources":
		writeSources()
	case "artifacts":
		writeArtifacts()
	default:
		writeFacts()
		out.WriteByte('\n')
		writeSources()
		out.WriteByte('\n')
		writeArtifacts()
	}
	return strings.TrimSpace(out.String()), nil
}

// DossierWriteArtifact persists a versioned deliverable on sessionID's bound dossier.
func (w *workspaceControlPlane) DossierWriteArtifact(sessionID, kind, title, summary, content, mimeType string) (mcpserver.DossierArtifactResult, error) {
	b, st, ok := w.dossierBinding(sessionID)
	if !ok {
		return mcpserver.DossierArtifactResult{}, errors.New("no TaskDossier bound to this session")
	}
	k, valid := normalizeArtifactKind(kind)
	if !valid {
		return mcpserver.DossierArtifactResult{}, fmt.Errorf("unknown artifact kind %q", kind)
	}
	ref, err := st.WriteArtifact(b.dossierID, dossier.WriteArtifactRequest{
		Kind:              k,
		Title:             title,
		Summary:           summary,
		Content:           content,
		MimeType:          mimeType,
		ProducedByStep:    b.nodeID,
		SupersedePrevious: true,
	})
	if err != nil {
		return mcpserver.DossierArtifactResult{}, err
	}
	return mcpserver.DossierArtifactResult{
		ID:           ref.ID,
		Kind:         string(ref.Kind),
		Title:        ref.Title,
		Summary:      ref.Summary,
		Path:         ref.Path,
		Revision:     ref.Revision,
		SupersedesID: ref.SupersedesID,
	}, nil
}

// DossierRecordFact records a confirmed fact or unverified hypothesis on sessionID's bound dossier.
func (w *workspaceControlPlane) DossierRecordFact(sessionID, statement string, confirmed bool, evidenceRefs []string) (mcpserver.DossierFactResult, error) {
	b, st, ok := w.dossierBinding(sessionID)
	if !ok {
		return mcpserver.DossierFactResult{}, errors.New("no TaskDossier bound to this session")
	}
	f, err := st.RecordFact(b.dossierID, dossier.RecordFactRequest{
		Statement:      statement,
		Confirmed:      confirmed,
		EvidenceRefs:   evidenceRefs,
		ProducedByStep: b.nodeID,
	})
	if err != nil {
		return mcpserver.DossierFactResult{}, err
	}
	return mcpserver.DossierFactResult{
		ID:        f.ID,
		Statement: f.Statement,
		Confirmed: confirmed,
	}, nil
}

// DossierProposeMemory queues a MemoryCandidate on sessionID's bound dossier for human review.
func (w *workspaceControlPlane) DossierProposeMemory(sessionID, category, title, content string) (mcpserver.DossierMemoryResult, error) {
	b, st, ok := w.dossierBinding(sessionID)
	if !ok {
		return mcpserver.DossierMemoryResult{}, errors.New("no TaskDossier bound to this session")
	}
	cand, err := st.ProposeMemory(b.dossierID, dossier.MemoryCandidate{
		Category: config.MemoryCategory(strings.TrimSpace(category)),
		Title:    title,
		Content:  content,
	})
	if err != nil {
		return mcpserver.DossierMemoryResult{}, err
	}
	return mcpserver.DossierMemoryResult{
		ID:       cand.ID,
		Category: string(cand.Category),
		Title:    cand.Title,
	}, nil
}

// PlanProposeReplan validates a mid-flight adaptive pivot proposed by an agent,
// saves it as PendingReplan on the dossier's ExecutionPlan, records any
// clarifying questions on the dossier, and pauses downstream workflow dispatch
// for human confirmation.
func (w *workspaceControlPlane) PlanProposeReplan(sessionID string, in mcpserver.PlanReplanInput) (mcpserver.PlanReplanResult, error) {
	b, st, ok := w.dossierBinding(sessionID)
	if !ok {
		return mcpserver.PlanReplanResult{}, errors.New("no TaskDossier bound to this session")
	}
	w.mu.RLock()
	wfEng := w.eng.workflows
	w.mu.RUnlock()
	reg := w.liveBlockRegistry()

	plan, found, err := st.LoadPlan(b.dossierID)
	if err != nil {
		return mcpserver.PlanReplanResult{}, err
	}
	if !found {
		plan = dossier.ExecutionPlan{
			ID:        "plan-" + b.dossierID,
			DossierID: b.dossierID,
			Revision:  1,
			Status:    dossier.PlanRunning,
			LinkedRunID: b.runID,
		}
	}

	newSteps := make([]dossier.PlanStep, 0, len(in.NewSteps))
	newTitles := make([]string, 0, len(in.NewSteps))
	for _, s := range in.NewSteps {
		blk, ok := reg.Get(s.BlockID)
		if !ok {
			return mcpserver.PlanReplanResult{}, fmt.Errorf("unknown capability block %q", s.BlockID)
		}
		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = blk.Name
		}
		newTitles = append(newTitles, title)
		newSteps = append(newSteps, dossier.PlanStep{
			BlockID:          blk.ID,
			Title:            title,
			Goal:             strings.TrimSpace(s.Goal),
			ProviderOverride: agent.Provider(strings.TrimSpace(s.Provider)),
			ExtraSkills:      s.ExtraSkills,
			Enabled:          true,
			Status:           dossier.StepPending,
		})
	}

	dec := dossier.ReplanDecision{
		Action:      strings.TrimSpace(in.Action),
		Reason:      strings.TrimSpace(in.Reason),
		InsertAfter: b.nodeID,
		NewSteps:    newSteps,
		Questions:   in.Questions,
		At:          time.Now().UTC(),
	}
	if err := blocks.ValidateReplanDecision(plan, dec, reg); err != nil {
		return mcpserver.PlanReplanResult{}, err
	}

	plan.PendingReplan = &dec
	if _, err := st.SavePlan(plan); err != nil {
		return mcpserver.PlanReplanResult{}, err
	}

	// Surface clarifying questions in the living TaskDossier as well.
	if len(in.Questions) > 0 {
		if d, ok, err := st.Get(b.dossierID); err == nil && ok {
			for i, q := range in.Questions {
				qt := strings.TrimSpace(q)
				if qt == "" {
					continue
				}
				d.Facts.OpenQuestions = append(d.Facts.OpenQuestions, dossier.OpenQuestion{
					ID:       fmt.Sprintf("q-%d-%d", time.Now().UnixNano(), i+1),
					Question: qt,
					Owner:    "user",
				})
			}
			_, _ = st.Save(d)
		}
	}

	if wfEng != nil && b.runID != "" {
		if err := wfEng.RequestReplan(b.runID, workflow.PendingReplanInfo{
			Action:      dec.Action,
			Reason:      dec.Reason,
			FromNodeID:  b.nodeID,
			NewTitles:   newTitles,
			Questions:   dec.Questions,
			RequestedAt: dec.At,
		}); err != nil {
			return mcpserver.PlanReplanResult{}, err
		}
	}

	return mcpserver.PlanReplanResult{
		Accepted: true,
		Action:   dec.Action,
		Reason:   dec.Reason,
		Status:   "pending_approval",
	}, nil
}

// approveRunReplan applies a pending mid-flight replan on runID (re-running
// PolicyEngine and recompiling the remaining graph) and resumes execution.
func (w *workspaceControlPlane) approveRunReplan(runID, note string) (workflow.RunRecord, error) {
	w.mu.RLock()
	st := w.dossiers
	mems := w.memories
	wfEng := w.eng.workflows
	w.mu.RUnlock()
	reg := w.liveBlockRegistry()
	if wfEng == nil {
		return workflow.RunRecord{}, errors.New("workflow engine unavailable")
	}
	run, ok := wfEng.Get(runID)
	if !ok {
		return workflow.RunRecord{}, fmt.Errorf("workflow run %q not found", runID)
	}
	if run.PendingReplan == nil {
		return workflow.RunRecord{}, errors.New("no pending replan on this run")
	}
	if st == nil || strings.TrimSpace(run.DossierID) == "" {
		return wfEng.DismissReplan(runID)
	}
	if reg == nil {
		reg = blocks.NewRegistry()
	}

	// If the user supplied guidance or answered a pause_for_human question, lock it
	// into TaskDossier Decisions so all downstream blocks honor it immediately.
	if ans := strings.TrimSpace(note); ans != "" {
		_, _ = st.AddDecision(run.DossierID, dossier.DecisionRecord{
			Topic:     "Re-plan Guidance",
			Decision:  ans,
			DecidedBy: "human",
		})
	}

	plan, found, err := st.LoadPlan(run.DossierID)
	if err != nil {
		return workflow.RunRecord{}, err
	}
	if !found || plan.PendingReplan == nil {
		return workflow.RunRecord{}, errors.New("pending replan proposal not found on active plan; please refresh")
	}
	if plan.LinkedRunID != "" && plan.LinkedRunID != runID {
		return workflow.RunRecord{}, fmt.Errorf("plan is bound to run %q (expected %q); please refresh", plan.LinkedRunID, runID)
	}

	// Sync completed node states from the live run into plan steps before pivoting.
	for i := range plan.Steps {
		if nst := run.Nodes[plan.Steps[i].ID]; nst != nil {
			switch nst.Status {
			case workflow.NodeDone:
				plan.Steps[i].Status = dossier.StepDone
			case workflow.NodeRunning:
				plan.Steps[i].Status = dossier.StepRunning
			case workflow.NodeFailed:
				plan.Steps[i].Status = dossier.StepFailed
			case workflow.NodeSkipped:
				plan.Steps[i].Status = dossier.StepSkipped
			}
		}
	}

	_, gitErr := os.Stat(filepath.Join(run.Cwd, ".git"))
	pivoted, err := blocks.ApplyReplan(plan, *plan.PendingReplan, reg, blocks.PolicyContext{
		ProjectDir: run.Cwd,
		IsGitRepo:  gitErr == nil,
	}, time.Now().UTC())
	if err != nil {
		return workflow.RunRecord{}, err
	}
	pivoted.Status = dossier.PlanRunning
	if _, err := st.SavePlan(pivoted); err != nil {
		return workflow.RunRecord{}, err
	}

	d, ok, err := st.Get(run.DossierID)
	if err != nil || !ok {
		return workflow.RunRecord{}, fmt.Errorf("dossier %q not found", run.DossierID)
	}
	var pinned []config.MemoryEntry
	if mems != nil {
		for _, m := range mems.ListForProject(run.Cwd) {
			if m.Pinned && m.Status == config.MemoryStatusActive {
				pinned = append(pinned, m)
			}
		}
	}
	var providers []agent.Provider
	if w.eng != nil && w.eng.desk != nil {
		providers = w.eng.desk.Providers()
	}
	newGraph, err := blocks.CompileToWorkflowGraph(blocks.CompileOptions{
		Dossier:            d,
		Plan:               pivoted,
		Registry:           reg,
		AvailableProviders: providers,
		AvailableSkills:    scanDossierSkills(run.Cwd),
		PinnedMemories:     pinned,
		ReadArtifact: func(did, aid string) (string, error) {
			body, _, err := st.ReadArtifact(did, aid)
			return body, err
		},
		ReadSourceRaw: st.ReadSourceRaw,
	})
	if err != nil {
		return workflow.RunRecord{}, err
	}
	return wfEng.ApplyReplan(runID, newGraph)
}

// dismissRunReplan drops the pending replan proposal and resumes the original run.
func (w *workspaceControlPlane) dismissRunReplan(runID string) (workflow.RunRecord, error) {
	w.mu.RLock()
	st := w.dossiers
	wfEng := w.eng.workflows
	w.mu.RUnlock()
	if wfEng == nil {
		return workflow.RunRecord{}, errors.New("workflow engine unavailable")
	}
	if run, ok := wfEng.Get(runID); ok && st != nil && strings.TrimSpace(run.DossierID) != "" {
		if plan, found, err := st.LoadPlan(run.DossierID); err == nil && found && plan.PendingReplan != nil {
			plan.PendingReplan = nil
			_, _ = st.SavePlan(plan)
		}
	}
	return wfEng.DismissReplan(runID)
}

func (w *workspaceControlPlane) renderWorkflowDossierPrompt(run workflow.RunRecord, node config.WorkflowNode, upstream string, _ int) (string, bool) {
	w.mu.RLock()
	st := w.dossiers
	mems := w.memories
	w.mu.RUnlock()
	if st == nil || strings.TrimSpace(run.DossierID) == "" {
		return "", false
	}
	reg := w.liveBlockRegistry()
	var pinned []config.MemoryEntry
	if mems != nil {
		for _, m := range mems.ListForProject(run.Cwd) {
			if m.Pinned && m.Status == config.MemoryStatusActive {
				pinned = append(pinned, m)
			}
		}
	}
	skills := scanDossierSkills(run.Cwd)
	return blocks.RenderLiveNodePrompt(reg, st, run.DossierID, node, upstream, pinned, skills)
}

func (w *workspaceControlPlane) onWorkflowNodeDone(run workflow.RunRecord, node config.WorkflowNode, st workflow.NodeState) {
	w.mu.RLock()
	dStore := w.dossiers
	w.mu.RUnlock()
	if dStore == nil || strings.TrimSpace(run.DossierID) == "" {
		return
	}
	out := st.Output
	if st.Status == workflow.NodeFailed {
		var parts []string
		if st.HasExit {
			parts = append(parts, fmt.Sprintf("Command failed (exit code %d)", st.ExitCode))
		}
		if e := strings.TrimSpace(st.ErrText); e != "" {
			parts = append(parts, e)
		}
		if o := strings.TrimSpace(st.Output); o != "" {
			parts = append(parts, o)
		}
		out = strings.Join(parts, "\n")
	}
	blocks.ArchiveNodeOutput(w.liveBlockRegistry(), dStore, run.DossierID, node, out, st.GateNote)
}

func scanDossierSkills(projectDir string) []agent.Skill {
	var dirs []agent.SkillDir
	if dir := strings.TrimSpace(projectDir); dir != "" {
		dirs = append(dirs,
			agent.SkillDir{Path: filepath.Join(dir, ".agents", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(dir, ".claude", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(dir, ".claude", "commands"), Source: "project", Flat: true},
		)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs,
			agent.SkillDir{Path: filepath.Join(home, ".agents", "skills"), Source: "user"},
			agent.SkillDir{Path: filepath.Join(home, ".claude", "skills"), Source: "user"},
		)
	}
	return agent.ScanSkillDirs(dirs...)
}

func normalizeArtifactKind(raw string) (dossier.ArtifactKind, bool) {
	k := dossier.ArtifactKind(strings.ToLower(strings.TrimSpace(raw)))
	switch k {
	case dossier.ArtifactContextBrief,
		dossier.ArtifactRootCause,
		dossier.ArtifactDesignPlan,
		dossier.ArtifactCodePatch,
		dossier.ArtifactTestReport,
		dossier.ArtifactReviewFindings,
		dossier.ArtifactReplyDraft,
		dossier.ArtifactTicketUpdate:
		return k, true
	default:
		return "", false
	}
}
