package view

import (
	"path"
	"slices"
	"strings"

	"agent-desk/internal/gitx"
)

// fileNode is a row of the changed files shown as a tree: a folder, or a
// file under it.
type fileNode struct {
	// name is what the row shows: a file's base name, or a folder's name,
	// with the lone folders under it ("internal/view").
	name string
	// path is the file's path, or the folder's, which keys its folding.
	path   string
	depth  int
	file   *gitx.FileChange
	folded bool
}

// folderNode is a folder of the tree as it is built.
type folderNode struct {
	folders map[string]*folderNode
	files   []gitx.FileChange
}

// fileTreeRows lays changed files out as a tree, as IntelliJ's commit view
// does: folders first, then files, each by name; a folder holding only one
// folder shows as one row with it; a folder in folded hides what it holds.
func fileTreeRows(files []gitx.FileChange, folded map[string]bool) []fileNode {
	root := &folderNode{folders: map[string]*folderNode{}}
	for _, f := range files {
		dir := root
		for _, part := range folderChainNames(f.Path) {
			next, ok := dir.folders[part]
			if !ok {
				next = &folderNode{folders: map[string]*folderNode{}}
				dir.folders[part] = next
			}
			dir = next
		}
		dir.files = append(dir.files, f)
	}
	return appendFolder(nil, root, "", 0, folded)
}

func appendFolder(rows []fileNode, dir *folderNode, at string, depth int, folded map[string]bool) []fileNode {
	names := make([]string, 0, len(dir.folders))
	for name := range dir.folders {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		sub, shown, full := dir.folders[name], name, path.Join(at, name)
		for len(sub.files) == 0 && len(sub.folders) == 1 {
			for only, next := range sub.folders {
				shown, full, sub = shown+"/"+only, full+"/"+only, next
			}
		}
		rows = append(rows, fileNode{name: shown, path: full, depth: depth, folded: folded[full]})
		if !folded[full] {
			rows = appendFolder(rows, sub, full, depth+1, folded)
		}
	}
	files := slices.Clone(dir.files)
	slices.SortFunc(files, func(a, b gitx.FileChange) int { return strings.Compare(path.Base(a.Path), path.Base(b.Path)) })
	for i := range files {
		rows = append(rows, fileNode{name: path.Base(files[i].Path), path: files[i].Path, depth: depth, file: &files[i]})
	}
	return rows
}

// folderChainNames are the names of the folders a file is in, outermost
// first.
func folderChainNames(file string) []string {
	dir := path.Dir(file)
	if dir == "." || dir == "/" {
		return nil
	}
	return strings.Split(dir, "/")
}

// folderChain are the paths of the folders a file is in, outermost first.
func folderChain(file string) []string {
	names := folderChainNames(file)
	out := make([]string, len(names))
	for i := range names {
		out[i] = strings.Join(names[:i+1], "/")
	}
	return out
}
