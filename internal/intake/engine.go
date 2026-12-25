// Package intake implements Agent Desk's Option A automatic signal intake
// pipeline: multi-source signal ingestion -> deterministic + AI auto-clustering
// into Cases -> read-only context hydration, pre-analysis, and ExecutionPlan
// draft generation (always stopping cleanly before any code edit or external
// write so the human remains in full command).
package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/blocks"
	"agent-desk/internal/dossier"
	"agent-desk/internal/todos"
)

// Signal represents one incoming work item or context update from Jira,
// Confluence, Slack, WeCom, Feishu, DingTalk, GitHub, Sentry, or manual drop.
type Signal struct {
	Title       string
	Notes       string
	Platform    todos.Platform
	Connector   string
	ChannelID   string
	ChannelName string
	SenderName  string
	MessageTS   string
	ThreadTS    string
	Permalink   string
	RawSnippet  string
	ProjectDir  string
	Provider    agent.Provider
	Worktree    bool
	PinnedToday bool
	Priority    todos.Priority
	Category    todos.Category
	MessageAt   time.Time
}

// IngestResult reports whether a Signal merged into an existing Case or created
// a new Case in the repository.
type IngestResult struct {
	Case        todos.Item
	Dossier     dossier.TaskDossier
	Source      dossier.SourceRef
	Merged      bool
	MatchReason string
}

// Options configures an intake.Engine.
type Options struct {
	Todos         *todos.Store
	Dossiers      *dossier.Store
	Catalog       *blocks.CatalogStore
	Planner       *blocks.Planner
	Providers     func() []agent.Provider
	DefaultCwd    func() string
	ResolveLink   func(ctx context.Context, rawURL, userHint string) (todos.Item, error)
	RunReadOnlyAI func(ctx context.Context, prompt string) (string, error)
	OnChanged     func(caseID string)
	Now           func() time.Time
}

// Engine orchestrates signal clustering and Option A read-only auto-prep.
type Engine struct {
	opts Options

	mu            sync.Mutex
	prepping      map[string]bool
	consolidating bool
}

// New creates a new intake Engine.
func New(opts Options) *Engine {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Engine{
		opts:     opts,
		prepping: map[string]bool{},
	}
}

func (e *Engine) now() time.Time {
	if e != nil && e.opts.Now != nil {
		return e.opts.Now()
	}
	return time.Now()
}

func (e *Engine) notify(caseID string) {
	if e != nil && e.opts.OnChanged != nil {
		e.opts.OnChanged(caseID)
	}
}

// Ingest clusters sig into an existing active Case (or creates a new Case),
// persists its SourceRef into the Case's TaskDossier, and returns immediately.
// Call PrepCase (or IngestAndPrep) to run Option A read-only auto-prep.
func (e *Engine) Ingest(ctx context.Context, sig Signal) (IngestResult, error) {
	if e == nil || e.opts.Todos == nil || e.opts.Dossiers == nil {
		return IngestResult{}, errors.New("intake: todos and dossier stores are required")
	}
	now := e.now()
	cand := e.signalToCandidateItem(sig, now)

	existing := e.opts.Todos.List()
	matched, reason, ok := todos.MatchExistingCase(cand, existing)
	if !ok && e.opts.RunReadOnlyAI != nil {
		if aiMatch, aiReason, found := e.semanticCluster(ctx, cand, existing); found {
			matched, reason, ok = aiMatch, aiReason, true
		}
	}

	if ok {
		// Merge into existing Case's TaskDossier!
		d, err := e.opts.Dossiers.EnsureForTodo(matched)
		if err != nil {
			return IngestResult{}, err
		}
		if matched.DossierID != d.ID {
			if linked, err := e.opts.Todos.LinkDossier(matched.ID, d.ID); err == nil {
				matched = linked
			}
		}
		srcRef := signalToSourceRef(sig, cand, now)
		if raw := strings.TrimSpace(sig.RawSnippet); raw != "" {
			if rel, err := e.opts.Dossiers.WriteSourceRaw(d.ID, "src-"+fmt.Sprintf("%d", now.UnixNano()), raw); err == nil {
				srcRef.RawArtifactPath = rel
			}
		}
		savedSrc, err := e.opts.Dossiers.AddSource(d.ID, srcRef)
		if err != nil {
			return IngestResult{}, err
		}
		if withSrc, mErr := e.opts.Todos.AppendMergedSource(matched.ID, cand.Source); mErr == nil {
			matched = withSrc
		}
		updatedCase, err := e.opts.Todos.RecordIncomingSignal(matched.ID, now)
		if err == nil {
			matched = updatedCase
		}
		// Preserve explicit user overrides from quick-add (e.g. chosen Provider,
		// Worktree isolation, or Today pin) when merging into an existing Case.
		changed := false
		if sig.Provider != "" && matched.Provider != sig.Provider {
			matched.Provider = sig.Provider
			changed = true
		}
		if sig.Worktree && !matched.Worktree {
			matched.Worktree = true
			changed = true
		}
		if sig.PinnedToday && !matched.PinnedToday {
			matched.PinnedToday = true
			changed = true
		}
		if changed {
			if saved, sErr := e.opts.Todos.Save(matched); sErr == nil {
				matched = saved
			}
		}
		d, _, _ = e.opts.Dossiers.Get(d.ID)
		e.notify(matched.ID)
		return IngestResult{
			Case:        matched,
			Dossier:     d,
			Source:      savedSrc,
			Merged:      true,
			MatchReason: reason,
		}, nil
	}

	// Create a new Case in the repository.
	savedCase, err := e.opts.Todos.Save(cand)
	if err != nil {
		return IngestResult{}, err
	}
	d, err := e.opts.Dossiers.EnsureForTodo(savedCase)
	if err != nil {
		return IngestResult{}, err
	}
	if savedCase.DossierID != d.ID {
		if linked, err := e.opts.Todos.LinkDossier(savedCase.ID, d.ID); err == nil {
			savedCase = linked
		}
	}
	var savedSrc dossier.SourceRef
	if len(d.Sources) > 0 {
		savedSrc = d.Sources[0]
	} else {
		srcRef := signalToSourceRef(sig, cand, now)
		if srcRef.URI != "" || srcRef.Summary != "" || srcRef.Title != "" {
			if added, err := e.opts.Dossiers.AddSource(d.ID, srcRef); err == nil {
				savedSrc = added
				d, _, _ = e.opts.Dossiers.Get(d.ID)
			}
		}
	}
	e.notify(savedCase.ID)
	return IngestResult{
		Case:    savedCase,
		Dossier: d,
		Source:  savedSrc,
		Merged:  false,
	}, nil
}

// IngestAndPrep runs Ingest followed immediately by Option A read-only PrepCase.
func (e *Engine) IngestAndPrep(ctx context.Context, sig Signal) (IngestResult, error) {
	res, err := e.Ingest(ctx, sig)
	if err != nil {
		return IngestResult{}, err
	}
	if err := e.PrepCase(ctx, res.Case.ID); err != nil {
		return res, err
	}
	if updated, ok := e.opts.Todos.ByID(res.Case.ID); ok {
		res.Case = updated
	}
	if d, ok, err := e.opts.Dossiers.Get(res.Dossier.ID); err == nil && ok {
		res.Dossier = d
	}
	return res, nil
}

// PrepCase executes Option A read-only auto-prep for caseID:
//  1. Hydrate any unresolved external links (read-only)
//  2. Synthesize aggregated multi-source context into WorkingFacts + context_brief
//  3. Generate a Policy-enforced ExecutionPlan draft
//  4. Mark Case PrepReady and STOP for human approval (zero code/external writes).
func (e *Engine) PrepCase(ctx context.Context, caseID string) error {
	if e == nil || e.opts.Todos == nil || e.opts.Dossiers == nil {
		return errors.New("intake: stores not configured")
	}
	e.mu.Lock()
	if e.prepping[caseID] {
		e.mu.Unlock()
		return nil
	}
	e.prepping[caseID] = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.prepping, caseID)
		e.mu.Unlock()
	}()

	it, ok := e.opts.Todos.ByID(caseID)
	if !ok {
		return fmt.Errorf("intake: case %q not found", caseID)
	}
	_, _ = e.opts.Todos.SetPrepState(caseID, todos.PrepPrepping, it.PrepSummary, "")
	e.notify(caseID)

	d, err := e.opts.Dossiers.EnsureForTodo(it)
	if err != nil {
		_, _ = e.opts.Todos.SetPrepState(caseID, todos.PrepFailed, "", err.Error())
		e.notify(caseID)
		return err
	}
	if it.DossierID != d.ID {
		if linked, err := e.opts.Todos.LinkDossier(it.ID, d.ID); err == nil {
			it = linked
		}
	}

	// Step 1: Read-only link hydration for sources that have not yet fetched remote content.
	if e.opts.ResolveLink != nil {
		for _, src := range d.Sources {
			if strings.TrimSpace(src.URI) == "" {
				continue
			}
			needsHydrate := !src.Hydrated && (strings.TrimSpace(src.RawArtifactPath) == "" ||
				strings.TrimSpace(src.Summary) == "" ||
				strings.EqualFold(strings.TrimSpace(src.Summary), strings.TrimSpace(src.URI)))
			if !needsHydrate {
				continue
			}
			if resolved, rErr := e.opts.ResolveLink(ctx, src.URI, it.Notes); rErr == nil {
				summary := strings.TrimSpace(resolved.Notes)
				if summary == "" {
					summary = strings.TrimSpace(resolved.Source.RawSnippet)
				}
				if summary == "" {
					summary = strings.TrimSpace(resolved.Title)
				}
				rawBody := firstNonEmpty(strings.TrimSpace(resolved.Source.RawSnippet), strings.TrimSpace(resolved.Notes))
				if rawBody != "" {
					srcID := src.ID
					if srcID == "" {
						srcID = "src-" + fmt.Sprintf("%d", e.now().UnixNano())
					}
					if rel, wErr := e.opts.Dossiers.WriteSourceRaw(d.ID, srcID, rawBody); wErr == nil {
						src.RawArtifactPath = rel
					}
				}
				src.Title = firstNonEmpty(resolved.Title, src.Title)
				src.Summary = firstNonEmpty(summary, src.Summary)
				src.Hydrated = true
				_, _ = e.opts.Dossiers.AddSource(d.ID, src)
				// Upgrade placeholder todo title if resolver got a better title.
				if resolved.Title != "" && (strings.HasPrefix(it.Title, "http://") || strings.HasPrefix(it.Title, "https://") || strings.HasPrefix(it.Title, "Issue ") || strings.HasPrefix(it.Title, "Jira ")) {
					it.Title = resolved.Title
					if saved, sErr := e.opts.Todos.Save(it); sErr == nil {
						it = saved
					}
				}
			}
		}
		if refreshed, ok, err := e.opts.Dossiers.Get(d.ID); err == nil && ok {
			d = refreshed
		}
	}

	// Step 2: Read-only pre-analysis synthesizing all aggregated sources into
	// WorkingFacts + a versioned context_brief artifact.
	prepSummary := e.runReadOnlyPreAnalysis(ctx, d)
	if refreshed, ok, err := e.opts.Dossiers.Get(d.ID); err == nil && ok {
		d = refreshed
	}

	// Step 3: Auto-generate a Policy-enforced ExecutionPlan draft (stops at PlanProposed).
	planner := e.opts.Planner
	if planner == nil {
		planner = &blocks.Planner{Catalog: e.opts.Catalog}
	}
	var providers []agent.Provider
	if e.opts.Providers != nil {
		providers = e.opts.Providers()
	}
	projDir := strings.TrimSpace(it.ProjectDir)
	if projDir == "" && e.opts.DefaultCwd != nil {
		projDir = strings.TrimSpace(e.opts.DefaultCwd())
	}
	_, gitErr := os.Stat(filepath.Join(projDir, ".git"))
	var playbooks []blocks.Playbook
	if e.opts.Catalog != nil {
		playbooks = e.opts.Catalog.Playbooks()
	}
	plan, err := planner.ProposePlan(ctx, blocks.ProposeRequest{
		Dossier:            d,
		AvailableProviders: providers,
		Playbooks:          playbooks,
		Policy: blocks.PolicyContext{
			ProjectDir: projDir,
			IsGitRepo:  projDir != "" && gitErr == nil,
		},
	})
	if err != nil {
		_, _ = e.opts.Todos.SetPrepState(caseID, todos.PrepFailed, prepSummary, err.Error())
		e.notify(caseID)
		return err
	}
	plan.DossierID = d.ID
	plan.Status = dossier.PlanProposed
	// Never overwrite an active/running/paused plan or a pending replan in
	// plan.json: if the Case already has an active run/plan, persist the new
	// draft separately in plan_draft.json.
	if it.LinkedWorkflowRunID != "" {
		// Ensure existing active plan stays untouched even if not yet marked running.
		if curPlan, found, lErr := e.opts.Dossiers.LoadPlan(d.ID); lErr == nil && found && curPlan.LinkedRunID == "" {
			curPlan.LinkedRunID = it.LinkedWorkflowRunID
			_, _ = e.opts.Dossiers.SavePlan(curPlan)
		}
	}
	_, savedToMain, err := e.opts.Dossiers.SaveProposedPlanIfIdle(plan)
	if err != nil {
		_, _ = e.opts.Todos.SetPrepState(caseID, todos.PrepFailed, prepSummary, err.Error())
		e.notify(caseID)
		return err
	}

	// Step 4: Mark Case Ready for human approval (if idle) or preserve active
	// status with refreshed pre-analysis summary.
	nextPrep := todos.PrepReady
	if !savedToMain || it.LinkedWorkflowRunID != "" {
		nextPrep = it.PrepStatus
		if nextPrep == todos.PrepPrepping || nextPrep == todos.PrepNone {
			nextPrep = todos.PrepReady
		}
	}
	_, _ = e.opts.Todos.SetPrepState(caseID, nextPrep, prepSummary, "")
	e.notify(caseID)
	return nil
}

// SplitSource separates a mis-grouped source out of caseID into its own new
// Case so the user can correct AI clustering in one click.
func (e *Engine) SplitSource(caseID, sourceID string) (todos.Item, error) {
	if e == nil || e.opts.Todos == nil || e.opts.Dossiers == nil {
		return todos.Item{}, errors.New("intake: stores not configured")
	}
	orig, ok := e.opts.Todos.ByID(caseID)
	if !ok {
		return todos.Item{}, fmt.Errorf("intake: case %q not found", caseID)
	}
	d, ok, err := e.opts.Dossiers.Get(orig.DossierID)
	if err != nil || !ok {
		return todos.Item{}, fmt.Errorf("intake: dossier for case %q not found", caseID)
	}
	var target dossier.SourceRef
	found := false
	for _, s := range d.Sources {
		if s.ID == sourceID {
			target = s
			found = true
			break
		}
	}
	if !found {
		return todos.Item{}, fmt.Errorf("intake: source %q not found", sourceID)
	}

	if err := e.opts.Dossiers.RemoveSource(d.ID, sourceID); err != nil {
		return todos.Item{}, err
	}
	_, _ = e.opts.Todos.RemoveMergedSource(caseID, target.ToTodoSource())

	title := strings.TrimSpace(target.Title)
	if title == "" {
		title = strings.TrimSpace(target.Summary)
	}
	if title == "" {
		title = strings.TrimSpace(target.URI)
	}
	if len([]rune(title)) > 80 {
		title = string([]rune(title)[:80]) + "..."
	}
	newItem, err := e.opts.Todos.Save(todos.Item{
		Title:            title,
		Notes:            target.Summary,
		Status:           todos.StatusTodo,
		Category:         orig.Category,
		Priority:         orig.Priority,
		ProjectDir:       orig.ProjectDir,
		SplitFromCaseIDs: []string{caseID},
		Source:           target.ToTodoSource(),
	})
	if err != nil {
		return todos.Item{}, err
	}
	_ = e.opts.Todos.RecordSplitExclusion(caseID, newItem.ID)
	newD, err := e.opts.Dossiers.EnsureForTodo(newItem)
	if err != nil {
		return todos.Item{}, err
	}
	if strings.TrimSpace(target.RawArtifactPath) != "" {
		if newSrcID, newRel, cErr := e.opts.Dossiers.CopySourceRaw(d.ID, target.RawArtifactPath, newD.ID); cErr == nil {
			migrated := target
			migrated.ID = newSrcID
			migrated.RawArtifactPath = newRel
			_, _ = e.opts.Dossiers.AddSource(newD.ID, migrated)
		}
	}
	if linked, err := e.opts.Todos.LinkDossier(newItem.ID, newD.ID); err == nil {
		newItem = linked
	}
	e.notify(caseID)
	e.notify(newItem.ID)
	return newItem, nil
}

// MoveSource transfers sourceID from fromCaseID into toCaseID's TaskDossier
// so the user can manually merge signals across Cases in one click.
func (e *Engine) MoveSource(fromCaseID, sourceID, toCaseID string) error {
	if e == nil || e.opts.Todos == nil || e.opts.Dossiers == nil {
		return errors.New("intake: stores not configured")
	}
	if fromCaseID == toCaseID {
		return nil
	}
	fromItem, ok := e.opts.Todos.ByID(fromCaseID)
	if !ok {
		return fmt.Errorf("intake: source case %q not found", fromCaseID)
	}
	toItem, ok := e.opts.Todos.ByID(toCaseID)
	if !ok {
		return fmt.Errorf("intake: target case %q not found", toCaseID)
	}
	fromD, ok, err := e.opts.Dossiers.Get(fromItem.DossierID)
	if err != nil || !ok {
		return fmt.Errorf("intake: source dossier not found")
	}
	var target dossier.SourceRef
	found := false
	for _, s := range fromD.Sources {
		if s.ID == sourceID {
			target = s
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("intake: source %q not found", sourceID)
	}
	toD, err := e.opts.Dossiers.EnsureForTodo(toItem)
	if err != nil {
		return err
	}
	if toItem.DossierID != toD.ID {
		_, _ = e.opts.Todos.LinkDossier(toItem.ID, toD.ID)
	}
	migrated := target
	migrated.ID = "" // allocate a fresh ID on the destination dossier
	if strings.TrimSpace(target.RawArtifactPath) != "" {
		newSrcID, newRel, cErr := e.opts.Dossiers.CopySourceRaw(fromD.ID, target.RawArtifactPath, toD.ID)
		if cErr != nil {
			return fmt.Errorf("intake: migrate source raw file: %w", cErr)
		}
		migrated.ID = newSrcID
		migrated.RawArtifactPath = newRel
	}
	if _, err := e.opts.Dossiers.AddSource(toD.ID, migrated); err != nil {
		return err
	}
	if err := e.opts.Dossiers.RemoveSource(fromD.ID, sourceID); err != nil {
		return err
	}
	todoSrc := target.ToTodoSource()
	_, _ = e.opts.Todos.RemoveMergedSource(fromCaseID, todoSrc)
	_, _ = e.opts.Todos.AppendMergedSource(toCaseID, todoSrc)
	_, _ = e.opts.Todos.RecordIncomingSignal(toItem.ID, e.now())
	e.notify(fromCaseID)
	e.notify(toCaseID)
	return nil
}

// MergeCases consolidates two or more existing Cases (preserving every source,
// confirmed fact, decision, and artifact into the primary Case's TaskDossier
// before invoking todos.Store.MergeItems).
func (e *Engine) MergeCases(ids []string) (todos.Item, error) {
	if e == nil || e.opts.Todos == nil || e.opts.Dossiers == nil {
		return todos.Item{}, errors.New("intake: stores not configured")
	}
	if len(ids) < 2 {
		return todos.Item{}, errors.New("intake: at least two cases are required to merge")
	}
	primary, ok := e.opts.Todos.ByID(ids[0])
	if !ok {
		return todos.Item{}, fmt.Errorf("intake: primary case %q not found", ids[0])
	}
	primaryD, err := e.opts.Dossiers.EnsureForTodo(primary)
	if err != nil {
		return todos.Item{}, err
	}
	if primary.DossierID != primaryD.ID {
		if linked, lErr := e.opts.Todos.LinkDossier(primary.ID, primaryD.ID); lErr == nil {
			primary = linked
		}
	}

	var absorbedDossierIDs []string
	for _, otherID := range ids[1:] {
		other, exists := e.opts.Todos.ByID(otherID)
		if !exists {
			continue
		}
		_ = e.opts.Todos.ClearSplitExclusion(primary.ID, otherID)
		if strings.TrimSpace(other.DossierID) != "" && other.DossierID != primaryD.ID {
			if _, ok, gErr := e.opts.Dossiers.Get(other.DossierID); gErr == nil && ok {
				if mErr := e.opts.Dossiers.MigrateContents(other.DossierID, primaryD.ID); mErr != nil {
					return todos.Item{}, fmt.Errorf("intake: migrate dossier %s into %s: %w", other.DossierID, primaryD.ID, mErr)
				}
				absorbedDossierIDs = append(absorbedDossierIDs, other.DossierID)
			} else if gErr != nil {
				return todos.Item{}, fmt.Errorf("intake: read dossier %s: %w", other.DossierID, gErr)
			}
		} else {
			// Other item did not have a dossier yet; migrate its provenance directly.
			src := signalToSourceRef(Signal{
				Title:       other.Title,
				Notes:       other.Notes,
				Platform:    other.Source.Platform,
				Connector:   other.Source.Connector,
				ChannelID:   other.Source.ChannelID,
				ChannelName: other.Source.ChannelName,
				SenderName:  other.Source.SenderName,
				MessageTS:   other.Source.MessageTS,
				ThreadTS:    other.Source.ThreadTS,
				Permalink:   other.Source.Permalink,
				RawSnippet:  other.Source.RawSnippet,
			}, other, e.now())
			if raw := strings.TrimSpace(other.Source.RawSnippet); raw != "" {
				if rel, wErr := e.opts.Dossiers.WriteSourceRaw(primaryD.ID, "src-"+fmt.Sprintf("%d", e.now().UnixNano()), raw); wErr == nil {
					src.RawArtifactPath = rel
				}
			}
			if src.URI != "" || src.Summary != "" || src.Title != "" {
				if _, aErr := e.opts.Dossiers.AddSource(primaryD.ID, src); aErr != nil {
					return todos.Item{}, aErr
				}
			}
		}
	}

	merged, err := e.opts.Todos.MergeItems(ids)
	if err != nil {
		return todos.Item{}, err
	}
	if merged.DossierID != primaryD.ID {
		if linked, lErr := e.opts.Todos.LinkDossier(merged.ID, primaryD.ID); lErr == nil {
			merged = linked
		}
	}
	if refreshedD, ok, gErr := e.opts.Dossiers.Get(primaryD.ID); gErr == nil && ok {
		for _, sr := range refreshedD.Sources {
			if withSrc, mErr := e.opts.Todos.AppendMergedSource(merged.ID, sr.ToTodoSource()); mErr == nil {
				merged = withSrc
			}
		}
	}
	for _, oldDID := range absorbedDossierIDs {
		_ = e.opts.Dossiers.Delete(oldDID)
	}
	if updated, rErr := e.opts.Todos.RecordIncomingSignal(merged.ID, e.now()); rErr == nil {
		merged = updated
	}
	e.notify(merged.ID)
	return merged, nil
}

// ConsolidateExisting automatically scans active (non-done) Cases in the
// repository and merges duplicates belonging to the same ticket, thread, link,
// or topic into a single Case + consolidated TaskDossier.
func (e *Engine) ConsolidateExisting(ctx context.Context) (mergedCount int, touchedIDs []string, err error) {
	if e == nil || e.opts.Todos == nil || e.opts.Dossiers == nil {
		return 0, nil, nil
	}
	e.mu.Lock()
	if e.consolidating {
		e.mu.Unlock()
		return 0, nil, nil
	}
	e.consolidating = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.consolidating = false
		e.mu.Unlock()
	}()

	touchedSet := map[string]bool{}
	// Repeat bounded passes until no more mergeable pairs remain.
	for pass := 0; pass < 16; pass++ {
		all := e.opts.Todos.List()
		var active []todos.Item
		for _, it := range all {
			if !it.IsDone() {
				active = append(active, it)
			}
		}
		if len(active) < 2 {
			break
		}

		mergedThisPass := false
		for i := 0; i < len(active) && !mergedThisPass; i++ {
			for j := i + 1; j < len(active); j++ {
				a, b := active[i], active[j]
				if todos.AreSplitExcluded(a, b) {
					continue
				}
				if _, _, ok := todos.MatchExistingCase(b, []todos.Item{a}); !ok {
					// If deterministic matching did not hit, optionally check semantic
					// similarity via AI only when both share the same non-empty channel.
					if e.opts.RunReadOnlyAI == nil || strings.TrimSpace(a.Source.ChannelName) == "" ||
						!strings.EqualFold(strings.TrimSpace(a.Source.ChannelName), strings.TrimSpace(b.Source.ChannelName)) {
						continue
					}
					if _, _, aiOK := e.semanticCluster(ctx, b, []todos.Item{a}); !aiOK {
						continue
					}
				}
				primaryID, dupID := choosePrimaryCase(a, b)
				merged, mErr := e.MergeCases([]string{primaryID, dupID})
				if mErr != nil {
					continue
				}
				mergedCount++
				if !touchedSet[merged.ID] {
					touchedSet[merged.ID] = true
					touchedIDs = append(touchedIDs, merged.ID)
				}
				mergedThisPass = true
				break
			}
		}
		if !mergedThisPass {
			break
		}
	}
	return mergedCount, touchedIDs, nil
}

func choosePrimaryCase(a, b todos.Item) (primaryID, dupID string) {
	score := func(it todos.Item) int {
		s := 0
		if it.LinkedWorkflowRunID != "" || it.LinkedSessionID != "" {
			s += 100
		}
		if it.DossierID != "" {
			s += 20
		}
		if !it.IsInbox() {
			s += 10
		}
		return s
	}
	sa, sb := score(a), score(b)
	if sb > sa || (sb == sa && b.CreatedAt.Before(a.CreatedAt)) {
		return b.ID, a.ID
	}
	return a.ID, b.ID
}

func (e *Engine) signalToCandidateItem(sig Signal, now time.Time) todos.Item {
	parsed := todos.ParseInputWithLink(sig.Title, sig.Permalink)
	title := strings.TrimSpace(sig.Title)
	if parsed.HasLink && parsed.RemainingText != "" {
		title = parsed.RemainingText
	} else if title == "" || parsed.IsPlaceholderTitle {
		title = firstNonEmpty(parsed.FallbackTitle, sig.RawSnippet, sig.Permalink, "Untitled Case")
	}
	if len([]rune(title)) > 100 {
		title = string([]rune(title)[:100]) + "..."
	}
	plat := sig.Platform
	if plat == "" || plat == todos.PlatformManual {
		if parsed.HasLink {
			plat = parsed.Platform
		} else {
			plat = todos.PlatformManual
		}
	}
	cat := sig.Category
	if cat == "" {
		cat = parsed.SuggestedCategory
	}
	if cat == "" {
		cat = todos.CategoryGeneral
	}
	prio := sig.Priority
	if prio == "" {
		prio = todos.PriorityMedium
	}
	proj := strings.TrimSpace(sig.ProjectDir)
	if proj == "" && e.opts.DefaultCwd != nil {
		proj = strings.TrimSpace(e.opts.DefaultCwd())
	}
	msgAt := sig.MessageAt
	if msgAt.IsZero() {
		msgAt = now
	}
	src := todos.NormalizeSlackSource(todos.Source{
		Platform:    plat,
		Connector:   strings.TrimSpace(sig.Connector),
		ChannelID:   strings.TrimSpace(sig.ChannelID),
		ChannelName: strings.TrimSpace(sig.ChannelName),
		SenderName:  strings.TrimSpace(sig.SenderName),
		MessageTS:   strings.TrimSpace(sig.MessageTS),
		ThreadTS:    strings.TrimSpace(sig.ThreadTS),
		Permalink:   firstNonEmpty(parsed.URL, sig.Permalink),
		RawSnippet:  strings.TrimSpace(sig.RawSnippet),
		MessageAt:   msgAt,
	})
	return todos.Item{
		Title:        title,
		Notes:        strings.TrimSpace(sig.Notes),
		Status:       todos.StatusTodo,
		Category:     cat,
		Priority:     prio,
		PinnedToday:  sig.PinnedToday,
		ProjectDir:   proj,
		Provider:     sig.Provider,
		Worktree:     sig.Worktree,
		Fingerprint:  todos.ComputeFingerprint(src),
		LastSignalAt: msgAt,
		Source:       src,
	}
}

func signalToSourceRef(sig Signal, cand todos.Item, now time.Time) dossier.SourceRef {
	raw := strings.TrimSpace(sig.RawSnippet)
	summary := raw
	if summary == "" && strings.TrimSpace(cand.Source.Permalink) == "" {
		summary = strings.TrimSpace(sig.Notes)
	}
	if summary == "" {
		summary = strings.TrimSpace(cand.Source.Permalink)
	}
	if summary == "" {
		summary = strings.TrimSpace(cand.Title)
	}
	return dossier.SourceRef{
		Platform:  cand.Source.Platform,
		Connector: cand.Source.Connector,
		Title:     cand.Title,
		URI:       cand.Source.Permalink,
		Author:    cand.Source.SenderName,
		ChannelID: cand.Source.ChannelID,
		Channel:   cand.Source.ChannelName,
		MessageTS: cand.Source.MessageTS,
		ThreadTS:  cand.Source.ThreadTS,
		Summary:   summary,
		Hydrated:  raw != "",
		FetchedAt: now,
	}
}

func (e *Engine) semanticCluster(ctx context.Context, cand todos.Item, existing []todos.Item) (todos.Item, string, bool) {
	var active []todos.Item
	candKeys := todos.ExtractIssueKeys(cand)
	for _, ex := range existing {
		if ex.IsDone() || todos.AreSplitExcluded(cand, ex) {
			continue
		}
		if len(candKeys) > 0 {
			exKeys := todos.ExtractIssueKeys(ex)
			if len(exKeys) > 0 && !slices.ContainsFunc(candKeys, func(k string) bool { return slices.Contains(exKeys, k) }) {
				continue // distinct ticket keys must never be semantically merged
			}
		}
		active = append(active, ex)
		if len(active) >= 20 {
			break
		}
	}
	if len(active) == 0 {
		return todos.Item{}, "", false
	}

	var b strings.Builder
	b.WriteString("Decide if the incoming work signal belongs to the SAME bug, incident, or feature request as one of the existing active Cases.\n")
	b.WriteString("Only match when you are confident (>0.75) it is genuinely the same issue/requirement. Otherwise return matchId: \"\".\n\n")
	fmt.Fprintf(&b, "Incoming signal:\n- Platform: %s\n- Title: %s\n- Snippet: %s\n- Link: %s\n\n",
		cand.Source.Platform, cand.Title, cand.Source.RawSnippet, cand.Source.Permalink)
	b.WriteString("Existing active Cases:\n")
	for _, ex := range active {
		fmt.Fprintf(&b, "- id=%q title=%q summary=%q\n", ex.ID, ex.Title, firstNonEmpty(ex.PrepSummary, ex.Notes, ex.Source.RawSnippet))
	}
	b.WriteString("\nReturn ONLY JSON: {\"matchId\": \"\", \"reason\": \"\"}\n")

	raw, err := e.opts.RunReadOnlyAI(ctx, b.String())
	if err != nil {
		return todos.Item{}, "", false
	}
	var resp struct {
		MatchID string `json:"matchId"`
		Reason  string `json:"reason"`
	}
	cleaned := extractJSON(raw)
	if cleaned == "" || json.Unmarshal([]byte(cleaned), &resp) != nil {
		return todos.Item{}, "", false
	}
	mid := strings.TrimSpace(resp.MatchID)
	if mid == "" {
		return todos.Item{}, "", false
	}
	for _, ex := range active {
		if ex.ID == mid {
			return ex, firstNonEmpty(resp.Reason, "semantic_match"), true
		}
	}
	return todos.Item{}, "", false
}

func (e *Engine) runReadOnlyPreAnalysis(ctx context.Context, d dossier.TaskDossier) string {
	// If AI helper is available, synthesize structured facts, open questions, and
	// a concise context brief from all aggregated sources.
	if e.opts.RunReadOnlyAI != nil {
		var b strings.Builder
		b.WriteString("You are performing READ-ONLY pre-analysis for an engineering Case Repository.\n")
		b.WriteString("Synthesize all aggregated sources below into a concise summary, confirmed facts, and open questions.\n")
		b.WriteString("Write in the same language as the Case goal/sources (Simplified Chinese if Chinese, otherwise English).\n\n")
		fmt.Fprintf(&b, "Case Goal: %s\nSources (%d):\n", d.Facts.Goal, len(d.Sources))
		for _, src := range d.Sources {
			fmt.Fprintf(&b, "- [%s] %s | %s | %s\n", src.Platform, src.Title, src.URI, src.Summary)
		}
		b.WriteString("\nReturn ONLY JSON:\n{\"summary\": \"1-2 sentence takeaway\", \"facts\": [\"fact 1\"], \"questions\": [\"optional question\"]}\n")

		if raw, err := e.opts.RunReadOnlyAI(ctx, b.String()); err == nil {
			var parsed struct {
				Summary   string   `json:"summary"`
				Facts     []string `json:"facts"`
				Questions []string `json:"questions"`
			}
			if cleaned := extractJSON(raw); cleaned != "" && json.Unmarshal([]byte(cleaned), &parsed) == nil && strings.TrimSpace(parsed.Summary) != "" {
				for _, f := range parsed.Facts {
					if t := strings.TrimSpace(f); t != "" {
						_, _ = e.opts.Dossiers.RecordFact(d.ID, dossier.RecordFactRequest{
							Statement:      t,
							Confirmed:      true,
							ProducedByStep: "auto-prep",
						})
					}
				}
				if len(parsed.Questions) > 0 {
					if latest, ok, err := e.opts.Dossiers.Get(d.ID); err == nil && ok {
						for i, q := range parsed.Questions {
							qt := strings.TrimSpace(q)
							if qt == "" {
								continue
							}
							exists := false
							for _, existingQ := range latest.Facts.OpenQuestions {
								if strings.EqualFold(strings.TrimSpace(existingQ.Question), qt) {
									exists = true
									break
								}
							}
							if !exists {
								latest.Facts.OpenQuestions = append(latest.Facts.OpenQuestions, dossier.OpenQuestion{
									ID:       fmt.Sprintf("prep-q-%d", i+1),
									Question: qt,
									Owner:    "user",
								})
							}
						}
						_, _ = e.opts.Dossiers.Save(latest)
					}
				}
				var md strings.Builder
				md.WriteString("## Pre-Analysis Summary\n")
				md.WriteString(strings.TrimSpace(parsed.Summary))
				if len(parsed.Facts) > 0 {
					md.WriteString("\n\n## Key Facts\n")
					for _, f := range parsed.Facts {
						if t := strings.TrimSpace(f); t != "" {
							fmt.Fprintf(&md, "- %s\n", t)
						}
					}
				}
				_, _ = e.opts.Dossiers.WriteArtifact(d.ID, dossier.WriteArtifactRequest{
					Kind:              dossier.ArtifactContextBrief,
					Title:             "Auto Pre-Analysis Brief",
					Summary:           strings.TrimSpace(parsed.Summary),
					Content:           md.String(),
					ProducedByStep:    "auto-prep",
					SupersedePrevious: true,
				})
				return strings.TrimSpace(parsed.Summary)
			}
		}
	}

	// Deterministic zero-AI fallback brief summarizing all aggregated sources.
	var parts []string
	for _, src := range d.Sources {
		line := strings.TrimSpace(src.Summary)
		if line == "" {
			line = strings.TrimSpace(src.Title)
		}
		if line != "" {
			parts = append(parts, fmt.Sprintf("[%s] %s", src.Platform, line))
		}
	}
	summary := strings.TrimSpace(d.Facts.Goal)
	if len(parts) > 0 {
		summary = strings.Join(parts, " · ")
		if len([]rune(summary)) > 220 {
			summary = string([]rune(summary)[:220]) + "..."
		}
		_, _ = e.opts.Dossiers.WriteArtifact(d.ID, dossier.WriteArtifactRequest{
			Kind:              dossier.ArtifactContextBrief,
			Title:             "Aggregated Sources Brief",
			Summary:           summary,
			Content:           strings.Join(parts, "\n\n"),
			ProducedByStep:    "auto-prep",
			SupersedePrevious: true,
		})
	}
	return summary
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func extractJSON(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "```"); idx >= 0 {
		rest := s[idx+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			s = strings.TrimSpace(rest[:end])
		}
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return ""
	}
	return strings.TrimSpace(s[start : end+1])
}
