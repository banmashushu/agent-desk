package config

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// kbJSONState describes how a JSON memory relates to the Markdown KB file it
// is linked to (by KBPath) or matched with (legacy entries, by content/title).
type kbJSONState int

const (
	kbJSONOnly     kbJSONState = iota // no loaded Markdown copy: export creates one
	kbJSONInSync                      // Markdown copy has the same content: nothing to write
	kbJSONWins                        // file bytes are exactly what we last wrote; only JSON changed
	kbMarkdownWins                    // file changed since the last sync; JSON did not
	kbConflict                        // both changed, or a legacy copy differs: keep both
)

type kbLinkState struct {
	state kbJSONState
	rel   string // linked/matched Markdown path relative to the KB root
	// fileHash is the digest of the file bytes seen at load time; an update
	// is committed only while the file still has these bytes.
	fileHash string
	// ownHash is the hash to record as "bytes we wrote" for an in-sync link:
	// the previous baseline, or the file's hash when its bytes are verifiably
	// our own rendering. Empty means the author is unknown.
	ownHash string
}

type kbMergeResult struct {
	listed []MemoryEntry
	links  map[string]kbLinkState // by JSON entry ID
}

func projectKBRoot(project string) string {
	return filepath.Join(project, ".agent-desk", "kb")
}

// kbSyncFingerprint hashes every field the Markdown file carries, so a
// teammate's edit to the body, title, category, pin, paths, or tags is
// detected against the last-sync baseline.
func kbSyncFingerprint(e MemoryEntry) string {
	norm := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	var b strings.Builder
	b.WriteString(string(safeMemoryCategory(e.Category)))
	b.WriteString("\n" + norm(e.Title))
	b.WriteString("\n" + norm(e.Content))
	b.WriteString("\n" + strconv.FormatBool(e.Pinned))
	b.WriteString("\n" + strings.Join(normalizeStringSlice(e.Paths), "\x00"))
	b.WriteString("\n" + strings.Join(normalizeStringSlice(e.Tags), "\x00"))
	sum := sha1.Sum([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

// kbFileHash digests exact file bytes; any byte-level edit changes it.
func kbFileHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

func kbRelOf(k MemoryEntry) string { return strings.TrimPrefix(k.ID, "kb:") }

// cleanKBRelPath validates a stored, slash-separated KB-relative Markdown path.
func cleanKBRelPath(rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" || strings.Contains(rel, "\\") || strings.ContainsRune(rel, 0) ||
		path.IsAbs(rel) || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", false
	}
	rel = path.Clean(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	if !strings.HasSuffix(strings.ToLower(rel), ".md") {
		return "", false
	}
	return rel, true
}

// kbTargetWithin resolves rel under root and fails unless the result stays
// inside root lexically.
func kbTargetWithin(root, rel string) (string, error) {
	clean, ok := cleanKBRelPath(rel)
	if !ok {
		return "", fmt.Errorf("memory: invalid knowledge base path %q", rel)
	}
	full := filepath.Join(root, filepath.FromSlash(clean))
	if !pathWithin(root, full) {
		return "", fmt.Errorf("memory: knowledge base path %q escapes %s", rel, root)
	}
	return full, nil
}

func pathWithin(root, target string) bool {
	r, err := filepath.Rel(root, target)
	if err != nil || filepath.IsAbs(r) {
		return false
	}
	return r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// ensureKBDirWithin creates dir and verifies that, after resolving symlinks,
// it is still inside root.
func ensureKBDirWithin(root, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if !pathWithin(realRoot, realDir) {
		return fmt.Errorf("memory: knowledge base directory %s resolves outside %s", dir, root)
	}
	return nil
}

// readKBFile parses a single KB file, applying LoadMarkdownKB's size limits.
func readKBFile(root, rel, project string, scope MemoryScope) (MemoryEntry, bool) {
	full, err := kbTargetWithin(root, rel)
	if err != nil {
		return MemoryEntry{}, false
	}
	fi, err := os.Stat(full)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > maxKBFileSize {
		return MemoryEntry{}, false
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return MemoryEntry{}, false
	}
	clean, _ := cleanKBRelPath(rel)
	return parseMarkdownKBEntry(string(raw), clean, full, project, scope, fi.ModTime())
}

func (s *MemoryStore) linkedEntryIndexLocked(entry MemoryEntry, rel string) int {
	for i, m := range s.list {
		if m.KBPath != rel || m.IsDraft() || m.Scope != entry.Scope {
			continue
		}
		if entry.Scope != MemoryScopeGlobal && filepath.Clean(m.Project) != entry.Project {
			continue
		}
		return i
	}
	return -1
}

// ownedHash returns k's file hash when the file bytes are exactly what
// renderMarkdownKBFile produces for j (so Agent Desk verifiably wrote them),
// or fallback otherwise.
func ownedHash(j, k MemoryEntry, fallback string) string {
	if k.KBFileHash != "" && k.KBFileHash == kbFileHash([]byte(renderMarkdownKBFile(j))) {
		return k.KBFileHash
	}
	return fallback
}

// mergeJSONWithKB overlays Markdown KB entries on JSON entries.
//
// A JSON entry linked to a file (KBPath) is compared with it on two axes:
// the file's exact bytes against KBFileHash (what Agent Desk last wrote), and
// the JSON fields against KBSyncFingerprint. Only a byte-identical file may be
// rewritten from JSON; any other file change — even custom frontmatter,
// comments, or whitespace — makes the Markdown copy win, or, when the JSON
// copy also changed, lists both with Conflict set. Legacy JSON entries without
// a link adopt a file with the same content; a same-title file with different
// content is a conflict. No copy is ever hidden only because a title matches.
func mergeJSONWithKB(jsonEntries, kbEntries []MemoryEntry) kbMergeResult {
	res := kbMergeResult{links: make(map[string]kbLinkState, len(jsonEntries))}
	kbByRel := make(map[string]int, len(kbEntries))
	for i, k := range kbEntries {
		kbByRel[strings.ToLower(kbRelOf(k))] = i
	}
	claimed := make([]bool, len(kbEntries))
	showKB := make([]bool, len(kbEntries))
	conflictKB := make([]bool, len(kbEntries))
	for i := range showKB {
		showKB[i] = true
	}
	var listed []MemoryEntry
	addJSON := func(j MemoryEntry, conflict bool) {
		j.Conflict = conflict
		listed = append(listed, j)
	}

	var unlinked []MemoryEntry
	for _, j := range jsonEntries {
		ki := -1
		if rel, ok := cleanKBRelPath(j.KBPath); ok {
			if i, found := kbByRel[strings.ToLower(rel)]; found && !claimed[i] {
				ki = i
			}
		}
		if ki < 0 {
			unlinked = append(unlinked, j)
			continue
		}
		claimed[ki] = true
		k := kbEntries[ki]
		link := kbLinkState{rel: kbRelOf(k), fileHash: k.KBFileHash}
		jFP := kbSyncFingerprint(j)
		fileOurs := j.KBFileHash != "" && k.KBFileHash == j.KBFileHash
		jsonSame := jFP == j.KBSyncFingerprint
		switch {
		case fileOurs && jsonSame:
			showKB[ki] = false
			addJSON(j, false)
			link.state, link.ownHash = kbJSONInSync, j.KBFileHash
		case fileOurs:
			showKB[ki] = false
			addJSON(j, false)
			link.state = kbJSONWins
		case jsonSame:
			link.state = kbMarkdownWins
		case jFP == kbSyncFingerprint(k):
			// Both changed to the same content: nothing to write, but the
			// file is only "ours" again if its bytes are our own rendering.
			showKB[ki] = false
			addJSON(j, false)
			link.state, link.ownHash = kbJSONInSync, ownedHash(j, k, "")
		default:
			conflictKB[ki] = true
			addJSON(j, true)
			link.state = kbConflict
		}
		res.links[j.ID] = link
	}

	for _, j := range unlinked {
		ki := -1
		jMemFP := MemoryFingerprint(safeMemoryCategory(j.Category), j.Title, j.Content)
		for i, k := range kbEntries {
			if !claimed[i] && k.Fingerprint == jMemFP && kbSyncFingerprint(k) == kbSyncFingerprint(j) {
				ki = i
				break
			}
		}
		if ki >= 0 {
			k := kbEntries[ki]
			claimed[ki] = true
			showKB[ki] = false
			addJSON(j, false)
			res.links[j.ID] = kbLinkState{state: kbJSONInSync, rel: kbRelOf(k), fileHash: k.KBFileHash, ownHash: ownedHash(j, k, "")}
			continue
		}
		titleKey := strings.ToLower(strings.TrimSpace(j.Title))
		for i, k := range kbEntries {
			if !claimed[i] && strings.ToLower(strings.TrimSpace(k.Title)) == titleKey {
				ki = i
				break
			}
		}
		if ki >= 0 {
			claimed[ki] = true
			conflictKB[ki] = true
			addJSON(j, true)
			res.links[j.ID] = kbLinkState{state: kbConflict, rel: kbRelOf(kbEntries[ki])}
			continue
		}
		addJSON(j, false)
		res.links[j.ID] = kbLinkState{state: kbJSONOnly}
	}

	for i, k := range kbEntries {
		if showKB[i] {
			k.Conflict = conflictKB[i]
			listed = append(listed, k)
		}
	}
	res.listed = listed
	return res
}
