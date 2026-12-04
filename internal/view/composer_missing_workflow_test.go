package view

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestMissingWorkflowTagKeepsInputUntilExplicitRemoval(t *testing.T) {
	const id, key = "s-claude", "proj:review"
	r := workflowsRig(t)
	repo := t.TempDir()
	files := filepath.Join(repo, ".agent-desk", "workflows")
	if err := os.MkdirAll(files, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(files, "review.json")
	if err := os.WriteFile(path, []byte(`{"name":"Review","nodes":[{"id":"in","kind":"input"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	sessions := r.core.Sessions()
	sessions[0].Cwd = repo
	r.core.replace(sessions)
	r.m.Refresh()
	r.m.Select(id)
	if _, ok := r.m.workflowByKey(id, key); !ok {
		t.Fatal("project workflow is missing before selection")
	}
	r.m.setWorkflowTarget(id, key)
	*r.m.draft(id) = "review this"
	r.m.addPastedBlock(id, "sample output")
	file := filepath.Join(repo, "spec.txt")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	r.m.attach(id, []string{file})

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := r.m.SendDraft(); err == nil || sendFailureMessage(err) != locales.WorkflowMenu()+" · "+locales.SettingsToolNotFound() {
		t.Fatalf("missing workflow feedback = %v", err)
	}
	// A name match cannot replace the original ID, even if a similarly named graph appears.
	if _, err := r.m.settings.hooks.Workflows.Save(config.WorkflowGraph{Name: key, Nodes: []config.WorkflowNode{{ID: "in", Kind: config.NodeInput}}}); err != nil {
		t.Fatal(err)
	}
	if err := r.m.sendComposed(id); err == nil {
		t.Fatal("a different workflow with the same display name took the task")
	}
	if len(r.core.sentMessages()) != 0 || r.m.wfCanvas.open || *r.m.draft(id) != "review this" || r.m.composerTargets[id].workflow != key ||
		len(r.m.pastedBlocks[id]) != 1 || r.m.pastedBlocks[id][0].Text != "sample output" || !slices.Equal(r.m.attached[id], []string{file}) {
		t.Fatalf("rejected send: sent=%v target=%v draft=%q pastes=%v files=%v", r.core.sentMessages(), r.m.composerTargets[id], *r.m.draft(id), r.m.pastedBlocks[id], r.m.attached[id])
	}
	tt := newTester(t, r.m)
	if err := tt.Click(locales.AttachRemove(key)); err != nil {
		t.Fatalf("missing workflow tag cannot be removed: %v", err)
	}
	tt.Frame()
	if err := r.m.SendDraft(); err != nil {
		t.Fatal(err)
	}
	sent := r.core.sentMessages()
	if len(sent) != 1 || sent[0].sessionID != id || sent[0].text != "review this\n\nsample output" || !slices.Equal(sent[0].files, []string{file}) {
		t.Fatalf("send after removing the tag = %+v", sent)
	}
}

func TestMissingWorkflowTagBlocksProviderSlashSend(t *testing.T) {
	r := workflowsRig(t)
	const id = "s-claude"
	r.m.setWorkflowTarget(id, "proj:removed")
	*r.m.draft(id) = "/plan review the tests"
	if err := r.m.sendComposed(id); err == nil || *r.m.draft(id) != "/plan review the tests" || len(r.core.sentMessages()) != 0 {
		t.Fatalf("missing workflow dispatched a slash task: error=%v draft=%q sent=%v", err, *r.m.draft(id), r.core.sentMessages())
	}
}
