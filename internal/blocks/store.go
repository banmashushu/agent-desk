package blocks

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/dossier"
	"agent-desk/internal/store"
)

// ErrCorruptCatalog is returned when blocks.json or playbooks.json exists on
// disk but cannot be parsed; writes are refused to avoid losing user data.
var ErrCorruptCatalog = errors.New("blocks: persisted catalog JSON is unreadable; refusing to overwrite")

// PlaybookStep is one recommended capability block entry inside a soft Playbook.
type PlaybookStep struct {
	BlockID     string   `json:"blockId"`
	Title       string   `json:"title,omitempty"`
	GoalHint    string   `json:"goalHint,omitempty"`
	ExtraSkills []string `json:"extraSkills,omitempty"`
}

// Playbook is a soft, non-binding recipe of recommended CapabilityBlocks that
// guides the AI Planner as a starting heuristic (which it may adapt freely
// based on live task context).
type Playbook struct {
	ID                string             `json:"id"`
	Name              string             `json:"name"`
	Description       string             `json:"description,omitempty"`
	TaskKinds         []dossier.TaskKind `json:"taskKinds,omitempty"`
	WhenToUse         string             `json:"whenToUse,omitempty"`
	Worktree          bool               `json:"worktree,omitempty"`
	RecommendedBlocks []PlaybookStep     `json:"recommendedBlocks"`
	Builtin           bool               `json:"builtin,omitempty"`
	UpdatedAt         time.Time          `json:"updatedAt,omitempty"`
}

// Clone returns a deep copy of pb.
func (pb Playbook) Clone() Playbook {
	out := pb
	out.TaskKinds = slices.Clone(pb.TaskKinds)
	out.RecommendedBlocks = make([]PlaybookStep, len(pb.RecommendedBlocks))
	for i, s := range pb.RecommendedBlocks {
		s.ExtraSkills = slices.Clone(s.ExtraSkills)
		out.RecommendedBlocks[i] = s
	}
	return out
}

// BuiltinPlaybooks returns Agent Desk's curated soft playbooks.
func BuiltinPlaybooks() []Playbook {
	return []Playbook{
		{
			ID:          "playbook:bugfix-triage",
			Name:        "Bug Triage & Minimal Fix",
			Description: "Gather external ticket/thread context, locate root cause read-only, confirm direction, patch in worktree, and draft reply.",
			TaskKinds:   []dossier.TaskKind{dossier.TaskBugfix},
			WhenToUse:   "Production bugs, 500/504 timeouts, regressions, or flaky failures reported in Jira/Slack/WeCom.",
			Worktree:    true,
			Builtin:     true,
			RecommendedBlocks: []PlaybookStep{
				{BlockID: BlockGatherExternal, Title: "Gather Context", GoalHint: "Pull full details from linked tickets, docs, or chat threads"},
				{BlockID: BlockAnalyzeRoot, Title: "Root-Cause Analysis", GoalHint: "Trace symptoms to exact file:line and separate facts from hypotheses"},
				{BlockID: BlockGateConfirm, Title: "Confirm Fix Direction", GoalHint: "Confirm whether to patch code or pivot to an ops/config reply"},
				{BlockID: BlockImplCode, Title: "Minimal Fix & Test", GoalHint: "Apply smallest safe fix with focused regression tests"},
				{BlockID: BlockDeliverReply, Title: "Draft Reply", GoalHint: "Draft concise update for requester / ticket"},
			},
		},
		{
			ID:          "playbook:feature-delivery",
			Name:        "Feature Design & Delivery",
			Description: "Design read-only first, pause for human plan sign-off, implement cleanly in worktree, and run independent code review.",
			TaskKinds:   []dossier.TaskKind{dossier.TaskFeature},
			WhenToUse:   "New features, multi-file refactors, or architectural additions.",
			Worktree:    true,
			Builtin:     true,
			RecommendedBlocks: []PlaybookStep{
				{BlockID: BlockAnalyzeDesign, Title: "Design Plan", GoalHint: "Outline affected files, interfaces, edge cases, and tests"},
				{BlockID: BlockGateConfirm, Title: "Approve Design", GoalHint: "Confirm architecture before modifying code"},
				{BlockID: BlockImplCode, Title: "Implement & Test", GoalHint: "Implement approved design with unit tests"},
				{BlockID: BlockVerifyReview, Title: "Code Review", GoalHint: "Review diff read-only for bugs, races, and edge cases"},
			},
		},
		{
			ID:          "playbook:readonly-investigation",
			Name:        "Read-Only Investigation & Reply",
			Description: "Pure read-only evidence gathering and root-cause analysis ending in a stakeholder reply draft (no code edits).",
			TaskKinds:   []dossier.TaskKind{dossier.TaskInvestigation, dossier.TaskOps, dossier.TaskComm},
			WhenToUse:   "Questions, incident triage, log analysis, or feasibility checks that should not modify source code.",
			Worktree:    false,
			Builtin:     true,
			RecommendedBlocks: []PlaybookStep{
				{BlockID: BlockGatherExternal, Title: "Gather Context", GoalHint: "Pull linked tickets, docs, and thread context"},
				{BlockID: BlockAnalyzeRoot, Title: "Investigate Read-Only", GoalHint: "Document confirmed facts, evidence, and recommendations"},
				{BlockID: BlockDeliverReply, Title: "Draft Summary Reply", GoalHint: "Draft clear findings and next steps for the requester"},
			},
		},
		{
			ID:          "playbook:code-review",
			Name:        "Independent Code Review",
			Description: "Inspect diffs with a strict read-only reviewer and draft structured review feedback.",
			TaskKinds:   []dossier.TaskKind{dossier.TaskReview},
			WhenToUse:   "PR reviews, pre-merge audits, or security/concurrency checks.",
			Worktree:    false,
			Builtin:     true,
			RecommendedBlocks: []PlaybookStep{
				{BlockID: BlockVerifyReview, Title: "Deep Code Review", GoalHint: "Check correctness, concurrency, security, and test coverage"},
				{BlockID: BlockDeliverReply, Title: "Draft Review Comment", GoalHint: "Summarize prioritized findings with file:line citations"},
			},
		},
	}
}

type blocksFile struct {
	Version int               `json:"version"`
	Blocks  []CapabilityBlock `json:"blocks"`
}

type playbooksFile struct {
	Version   int        `json:"version"`
	Playbooks []Playbook `json:"playbooks"`
}

// CatalogStore persists user-defined CapabilityBlocks (blocks.json) and soft
// Playbooks (playbooks.json) layered on top of built-in defaults.
type CatalogStore struct {
	blocksPath    string
	playbooksPath string
	now           func() time.Time

	mu             sync.Mutex
	customBlocks   []CapabilityBlock
	customBooks    []Playbook
	blocksErr      error
	playbooksErr   error
}

// OpenCatalog loads blocks.json and playbooks.json (missing files start empty).
func OpenCatalog(blocksPath, playbooksPath string) (*CatalogStore, error) {
	c := &CatalogStore{
		blocksPath:    strings.TrimSpace(blocksPath),
		playbooksPath: strings.TrimSpace(playbooksPath),
		now:           time.Now,
	}
	var firstErr error
	if err := c.loadBlocksLocked(); err != nil {
		c.blocksErr = err
		firstErr = err
	}
	if err := c.loadPlaybooksLocked(); err != nil {
		c.playbooksErr = err
		if firstErr == nil {
			firstErr = err
		}
	}
	return c, firstErr
}

// NewMemoryCatalog returns an in-memory CatalogStore for tests and fallback use.
func NewMemoryCatalog() *CatalogStore {
	return &CatalogStore{now: time.Now}
}

func (c *CatalogStore) loadBlocksLocked() error {
	if c.blocksPath == "" {
		return nil
	}
	raw, err := os.ReadFile(c.blocksPath)
	if errors.Is(err, os.ErrNotExist) || strings.TrimSpace(string(raw)) == "" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("blocks: read %s: %w", c.blocksPath, err)
	}
	var f blocksFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return fmt.Errorf("%w: %v", ErrCorruptCatalog, err)
	}
	c.customBlocks = f.Blocks
	return nil
}

func (c *CatalogStore) loadPlaybooksLocked() error {
	if c.playbooksPath == "" {
		return nil
	}
	raw, err := os.ReadFile(c.playbooksPath)
	if errors.Is(err, os.ErrNotExist) || strings.TrimSpace(string(raw)) == "" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("blocks: read %s: %w", c.playbooksPath, err)
	}
	var f playbooksFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return fmt.Errorf("%w: %v", ErrCorruptCatalog, err)
	}
	c.customBooks = f.Playbooks
	return nil
}

// Registry builds a fresh live Registry combining built-in and custom blocks.
func (c *CatalogStore) Registry() *Registry {
	if c == nil {
		return NewRegistry()
	}
	c.mu.Lock()
	custom := make([]CapabilityBlock, len(c.customBlocks))
	for i, b := range c.customBlocks {
		custom[i] = b.Clone()
	}
	c.mu.Unlock()
	return NewRegistry(custom...)
}

// Blocks returns all built-in + custom blocks in deterministic order.
func (c *CatalogStore) Blocks() []CapabilityBlock {
	return c.Registry().List()
}

// SaveBlock inserts or updates a custom CapabilityBlock and persists blocks.json.
func (c *CatalogStore) SaveBlock(b CapabilityBlock) (CapabilityBlock, error) {
	if c == nil {
		return b, errors.New("blocks: catalog store is nil")
	}
	b.Name = strings.TrimSpace(b.Name)
	if b.Name == "" {
		return CapabilityBlock{}, errors.New("blocks: block name is required")
	}
	if b.Category == "" {
		b.Category = CategoryAnalyze
	}
	if b.Executor.Kind == "" {
		b.Executor.Kind = ExecutorAgent
	}
	if b.Executor.Kind == ExecutorShell && strings.TrimSpace(b.Executor.Command) == "" {
		return CapabilityBlock{}, errors.New("blocks: shell block requires a command")
	}
	if b.Boundary.SideEffect == "" {
		switch b.Category {
		case CategoryImplement:
			b.Boundary.SideEffect = SideEffectLocalWrite
		default:
			b.Boundary.SideEffect = SideEffectReadOnly
		}
	}
	if b.Boundary.Isolation == "" {
		if b.Boundary.SideEffect == SideEffectLocalWrite {
			b.Boundary.Isolation = IsolationSharedWorktree
		} else {
			b.Boundary.Isolation = IsolationNone
		}
	}
	b.Builtin = false

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.blocksErr != nil {
		return CapabilityBlock{}, c.blocksErr
	}
	if strings.TrimSpace(b.ID) == "" {
		b.ID = "custom." + slugify(b.Name) + "-" + shortRand()
	}
	replaced := false
	for i := range c.customBlocks {
		if c.customBlocks[i].ID == b.ID {
			c.customBlocks[i] = b.Clone()
			replaced = true
			break
		}
	}
	if !replaced {
		c.customBlocks = append(c.customBlocks, b.Clone())
	}
	if err := c.saveBlocksLocked(); err != nil {
		return CapabilityBlock{}, err
	}
	return b.Clone(), nil
}

// DeleteBlock removes a custom CapabilityBlock by ID. Built-in blocks are protected.
func (c *CatalogStore) DeleteBlock(id string) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.blocksErr != nil {
		return c.blocksErr
	}
	before := len(c.customBlocks)
	c.customBlocks = slices.DeleteFunc(c.customBlocks, func(b CapabilityBlock) bool { return b.ID == id })
	if len(c.customBlocks) == before {
		return nil
	}
	return c.saveBlocksLocked()
}

func (c *CatalogStore) saveBlocksLocked() error {
	if c.blocksPath == "" {
		return nil
	}
	raw, err := json.MarshalIndent(blocksFile{Version: 1, Blocks: c.customBlocks}, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(c.blocksPath, append(raw, '\n'))
}

// Playbooks returns all built-in + custom soft Playbooks.
func (c *CatalogStore) Playbooks() []Playbook {
	out := BuiltinPlaybooks()
	if c == nil {
		return out
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, pb := range c.customBooks {
		cp := pb.Clone()
		cp.Builtin = false
		if idx := slices.IndexFunc(out, func(x Playbook) bool { return x.ID == cp.ID }); idx >= 0 {
			out[idx] = cp
		} else {
			out = append(out, cp)
		}
	}
	return out
}

// PlaybookByID resolves a built-in or custom Playbook by ID.
func (c *CatalogStore) PlaybookByID(id string) (Playbook, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Playbook{}, false
	}
	for _, pb := range c.Playbooks() {
		if pb.ID == id {
			return pb.Clone(), true
		}
	}
	return Playbook{}, false
}

// SavePlaybook inserts or updates a custom soft Playbook and persists playbooks.json.
func (c *CatalogStore) SavePlaybook(pb Playbook) (Playbook, error) {
	if c == nil {
		return pb, errors.New("blocks: catalog store is nil")
	}
	pb.Name = strings.TrimSpace(pb.Name)
	if pb.Name == "" {
		return Playbook{}, errors.New("blocks: playbook name is required")
	}
	if len(pb.RecommendedBlocks) == 0 {
		return Playbook{}, errors.New("blocks: playbook requires at least one capability block")
	}
	pb.Builtin = false
	if c.now != nil {
		pb.UpdatedAt = c.now().UTC()
	} else {
		pb.UpdatedAt = time.Now().UTC()
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.playbooksErr != nil {
		return Playbook{}, c.playbooksErr
	}
	if strings.TrimSpace(pb.ID) == "" {
		pb.ID = "playbook:" + slugify(pb.Name) + "-" + shortRand()
	}
	replaced := false
	for i := range c.customBooks {
		if c.customBooks[i].ID == pb.ID {
			c.customBooks[i] = pb.Clone()
			replaced = true
			break
		}
	}
	if !replaced {
		c.customBooks = append(c.customBooks, pb.Clone())
	}
	if err := c.savePlaybooksLocked(); err != nil {
		return Playbook{}, err
	}
	return pb.Clone(), nil
}

// SavePlaybookFromPlan captures an effective dynamic ExecutionPlan as a
// reusable soft Playbook (saving only enabled non-policy-only steps).
func (c *CatalogStore) SavePlaybookFromPlan(name, description string, plan dossier.ExecutionPlan, kind dossier.TaskKind) (Playbook, error) {
	var steps []PlaybookStep
	for _, st := range plan.Steps {
		if !st.Enabled || st.Status == dossier.StepSkipped {
			continue
		}
		steps = append(steps, PlaybookStep{
			BlockID:     st.BlockID,
			Title:       st.Title,
			GoalHint:    st.Goal,
			ExtraSkills: slices.Clone(st.ExtraSkills),
		})
	}
	if len(steps) == 0 {
		return Playbook{}, errors.New("blocks: plan has no enabled steps to save as playbook")
	}
	if strings.TrimSpace(description) == "" {
		description = strings.TrimSpace(plan.Rationale)
	}
	var kinds []dossier.TaskKind
	if kind != "" {
		kinds = []dossier.TaskKind{kind}
	}
	return c.SavePlaybook(Playbook{
		Name:              name,
		Description:       description,
		TaskKinds:         kinds,
		Worktree:          plan.Worktree,
		RecommendedBlocks: steps,
	})
}

// DeletePlaybook removes a custom Playbook by ID. Built-in playbooks are protected.
func (c *CatalogStore) DeletePlaybook(id string) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.playbooksErr != nil {
		return c.playbooksErr
	}
	before := len(c.customBooks)
	c.customBooks = slices.DeleteFunc(c.customBooks, func(pb Playbook) bool { return pb.ID == id })
	if len(c.customBooks) == before {
		return nil
	}
	return c.savePlaybooksLocked()
}

func (c *CatalogStore) savePlaybooksLocked() error {
	if c.playbooksPath == "" {
		return nil
	}
	raw, err := json.MarshalIndent(playbooksFile{Version: 1, Playbooks: c.customBooks}, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(c.playbooksPath, append(raw, '\n'))
}

// FormatPlaybooksForPrompt formats soft Playbooks as non-binding reference hints
// for the AI Planner.
func FormatPlaybooksForPrompt(playbooks []Playbook, preferredID string, kind dossier.TaskKind) string {
	if len(playbooks) == 0 {
		return ""
	}
	var b strings.Builder
	for _, pb := range playbooks {
		matchesKind := len(pb.TaskKinds) == 0 || kind == "" || slices.Contains(pb.TaskKinds, kind)
		if preferredID != "" && pb.ID != preferredID && !matchesKind {
			continue
		}
		var chain []string
		for _, s := range pb.RecommendedBlocks {
			chain = append(chain, s.BlockID)
		}
		prefix := "-"
		if preferredID != "" && pb.ID == preferredID {
			prefix = "- [USER PREFERRED]"
		}
		fmt.Fprintf(&b, "%s %s (%s): %s | Suggested sequence: %s\n",
			prefix, pb.Name, pb.ID, strings.TrimSpace(pb.Description), strings.Join(chain, " -> "))
	}
	return strings.TrimSpace(b.String())
}

func slugify(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 24 {
			break
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "item"
	}
	return res
}

func shortRand() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
