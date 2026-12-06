package view

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"

	"github.com/lobehub/lobe-mygo/pkg/feedback"
)

// draftCommitMessage inspects changed files (preferring staged files when any
// are staged) and generates a concise Conventional Commit message instantly.
func draftCommitMessage(files []gitx.FileChange) string {
	if len(files) == 0 {
		return ""
	}
	target := files

	allTests := true
	allDocs := true
	allLocales := true
	addedCount := 0
	scopeCounts := map[string]int{}
	var baseNames []string

	for _, f := range target {
		p := filepath.ToSlash(f.Path)
		low := strings.ToLower(p)
		if !strings.Contains(low, "_test.") && !strings.Contains(low, ".test.") && !strings.Contains(low, ".spec.") {
			allTests = false
		}
		if !strings.HasSuffix(low, ".md") && !strings.HasPrefix(low, "docs/") {
			allDocs = false
		}
		if !strings.HasPrefix(low, "locales/") {
			allLocales = false
		}
		if f.Status == "added" || f.Untracked {
			addedCount++
		}
		if sc := commitScopeOf(p); sc != "" {
			scopeCounts[sc]++
		}
		if len(baseNames) < 3 {
			baseNames = append(baseNames, path.Base(p))
		}
	}

	kind := "chore"
	switch {
	case allDocs:
		kind = "docs"
	case allTests:
		kind = "test"
	case allLocales:
		kind = "chore"
	case addedCount > 0:
		kind = "feat"
	default:
		kind = "fix"
	}

	bestScope := ""
	bestN := 0
	for sc, n := range scopeCounts {
		if n > bestN || (n == bestN && sc < bestScope) {
			bestScope = sc
			bestN = n
		}
	}

	subject := fmt.Sprintf("update %s", strings.Join(baseNames, ", "))
	if len(target) > len(baseNames) {
		subject += fmt.Sprintf(" (+%d more)", len(target)-len(baseNames))
	}
	if allTests {
		subject = fmt.Sprintf("add/update tests for %s", strings.Join(baseNames, ", "))
	} else if allDocs {
		subject = fmt.Sprintf("update documentation (%s)", strings.Join(baseNames, ", "))
	} else if addedCount == len(target) {
		subject = fmt.Sprintf("add %s", strings.Join(baseNames, ", "))
	}

	if bestScope != "" {
		return fmt.Sprintf("%s(%s): %s", kind, bestScope, subject)
	}
	return fmt.Sprintf("%s: %s", kind, subject)
}

func commitScopeOf(slashPath string) string {
	parts := strings.Split(strings.TrimPrefix(slashPath, "./"), "/")
	if len(parts) <= 1 {
		return ""
	}
	if parts[0] == "internal" || parts[0] == "pkg" || parts[0] == "cmd" || parts[0] == "packages" {
		if len(parts) >= 3 {
			return parts[1]
		}
	}
	return parts[0]
}

func (m *Model) generateCommitMessageFor(s agent.Snapshot) {
	res := m.core.Changes(s)
	if res.State != changes.Ready || len(res.Changes.Files) == 0 {
		return
	}
	msg := draftCommitMessage(res.Changes.Files)
	if msg == "" {
		return
	}
	m.commitMsg = msg
	m.toast(feedback.ToastProps{Title: locales.CommitGeneratedToast(), Type: feedback.ToastSuccess})
}
