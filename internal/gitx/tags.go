package gitx

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrBadTagName is returned when a tag name is empty or unsafe.
var ErrBadTagName = errors.New("gitx: invalid tag name")

// ErrNoRemote is returned when a repository has no configured remote to query or push to.
var ErrNoRemote = errors.New("gitx: no git remote configured")

// ErrUnknownRemote is returned when a tag operation names a remote that is
// not one of the repository's configured remotes ("." or a URL included).
var ErrUnknownRemote = errors.New("gitx: not a configured git remote")

// ErrTagChanged is returned when a tag no longer names the object it named
// when it was shown: nothing is pushed or deleted, and listing the tags
// again shows what it names now.
var ErrTagChanged = errors.New("gitx: the tag changed since it was shown; refresh and try again")

// TagRef is one tag as the user saw it: the remote shown with it, its name,
// and the object the tag ref named then (for a remote tag, the object on
// that remote; for a local one, the local ref's object). An empty Remote
// means the repository's tag remote as resolved now, and an empty Object
// means the tag is not pinned; deleting a remote tag needs both.
type TagRef struct {
	Remote string
	Name   string
	Object string
}

// RemoteTag is one tag on a remote: the object its ref names (the tag
// object for an annotated tag) and the commit it peels to, both full IDs.
type RemoteTag struct {
	Object string
	Commit string
}

// RemoteTagList is a remote's tags as `git ls-remote --tags` lists them.
type RemoteTagList struct {
	Remote string
	Tags   map[string]RemoteTag
}

func validTagName(name string) bool {
	if name == "" || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return false
	}
	if strings.Contains(name, "..") || strings.Contains(name, "@{") || strings.HasSuffix(name, ".lock") {
		return false
	}
	if strings.ContainsAny(name, " \t\r\n~^:?*[\\") {
		return false
	}
	return true
}

func (g Git) listTags(ctx context.Context, root string) []TagInfo {
	const format = "%(refname:short)\x1f%(objecttype)\x1f%(*objectname:short)\x1f%(objectname:short)\x1f%(creatordate:relative)\x1f%(objectname)\x1f%(contents:subject)"
	raw, err := g.run(ctx, root, "for-each-ref", "--sort=-creatordate", "--format="+format, "refs/tags")
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []TagInfo
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 7)
		if len(parts) < 7 || parts[0] == "" {
			continue
		}
		hash := parts[2]
		if hash == "" {
			hash = parts[3]
		}
		out = append(out, TagInfo{
			Name:      parts[0],
			Annotated: parts[1] == "tag",
			Hash:      hash,
			Object:    parts[5],
			RelDate:   parts[4],
			Subject:   parts[6],
		})
	}
	return out
}

// remotes lists the repository's configured remote names.
func (g Git) remotes(ctx context.Context, root string) ([]string, error) {
	raw, err := g.run(ctx, root, "remote")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if r := strings.TrimSpace(line); validRemoteName(r) {
			out = append(out, r)
		}
	}
	return out, nil
}

// resolveTagRemote returns the remote to use for tag queries and pushes:
// the current branch's push remote when it is a configured remote, else
// "origin" if configured, else the first configured remote. A branch that
// pushes to "." (a local tracking branch) or to a URL does not make that a
// tag remote: deleting a tag "from the remote" must never reach the local
// repository itself.
func (g Git) resolveTagRemote(ctx context.Context, root string) (string, error) {
	configured, err := g.remotes(ctx, root)
	if err != nil || len(configured) == 0 {
		return "", ErrNoRemote
	}
	if out, err := g.run(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		branch := strings.TrimSpace(out)
		if validBranchName(branch) {
			if r := g.pushRemote(ctx, root, branch); r != "" && slices.Contains(configured, r) {
				return r, nil
			}
		}
	}
	if slices.Contains(configured, "origin") {
		return "origin", nil
	}
	return configured[0], nil
}

// tagRemote is the remote a tag operation goes to: want when it is a
// configured remote, the resolved tag remote when want is empty.
func (g Git) tagRemote(ctx context.Context, root, want string) (string, error) {
	if want == "" {
		return g.resolveTagRemote(ctx, root)
	}
	configured, err := g.remotes(ctx, root)
	if err != nil {
		return "", err
	}
	if !slices.Contains(configured, want) {
		return "", fmt.Errorf("%w: %q", ErrUnknownRemote, want)
	}
	return want, nil
}

// RemoteTags queries the repository's tag remote via `git ls-remote --tags`
// and returns the remote name plus each tag's object and peeled commit.
func (g Git) RemoteTags(ctx context.Context, dir string) (RemoteTagList, error) {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return RemoteTagList{}, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return RemoteTagList{}, err
	}
	remote, err := s.resolveTagRemote(ctx, root)
	if err != nil {
		return RemoteTagList{}, err
	}
	raw, err := s.run(ctx, root, "ls-remote", "--tags", remote)
	if err != nil {
		return RemoteTagList{Remote: remote}, err
	}
	return RemoteTagList{Remote: remote, Tags: parseRemoteTags(raw)}, nil
}

func parseRemoteTags(raw string) map[string]RemoteTag {
	tags := make(map[string]RemoteTag)
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || !shaRE.MatchString(fields[0]) {
			continue
		}
		sha, ref := fields[0], fields[1]
		name, ok := strings.CutPrefix(ref, "refs/tags/")
		if !ok || name == "" {
			continue
		}
		// Peeled annotated tag entries ("v1.0.0^{}") carry the dereferenced
		// commit; the plain entry is the object the tag ref names.
		if peeled, isPeeled := strings.CutSuffix(name, "^{}"); isPeeled {
			t := tags[peeled]
			t.Commit = sha
			tags[peeled] = t
			continue
		}
		t := tags[name]
		t.Object = sha
		if t.Commit == "" {
			t.Commit = sha
		}
		tags[name] = t
	}
	return tags
}

// CreateTag creates a local tag named name on target (or HEAD when empty).
// When message is non-empty an annotated tag is created; otherwise lightweight.
func (g Git) CreateTag(ctx context.Context, dir, name, target, message string) error {
	name = strings.TrimSpace(name)
	if !validTagName(name) {
		return ErrBadTagName
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	if _, err := s.run(ctx, root, "check-ref-format", "refs/tags/"+name); err != nil {
		return ErrBadTagName
	}
	if target == "" {
		target = "HEAD"
	} else if !revRE.MatchString(target) {
		return fmt.Errorf("gitx: invalid tag target %q", target)
	}
	msg := strings.TrimSpace(message)
	if msg != "" {
		_, err = s.run(ctx, root, "tag", "-a", "-m", msg, "--", name, target)
		return err
	}
	_, err = s.run(ctx, root, "tag", "--", name, target)
	return err
}

// localTagObject is the object refs/tags/name names now, checked against
// want when want is set.
func (g Git) localTagObject(ctx context.Context, root, name, want string) (string, error) {
	out, err := g.run(ctx, root, "rev-parse", "--verify", "-q", "refs/tags/"+name)
	if err != nil {
		if want != "" {
			return "", fmt.Errorf("%w: %s", ErrTagChanged, name)
		}
		return "", err
	}
	obj := strings.TrimSpace(out)
	if want != "" && obj != want {
		return "", fmt.Errorf("%w: %s", ErrTagChanged, name)
	}
	return obj, nil
}

// PushTag pushes the one local tag t names, as the object it named when
// shown, to t's remote. Nothing else goes: push.followTags does not add
// the other annotated tags the commit's history carries. Refuses to push a
// tag whose history contains a private agent-desk snapshot.
func (g Git) PushTag(ctx context.Context, dir string, t TagRef) error {
	return g.PushTags(ctx, dir, []TagRef{t})
}

// PushTags pushes exactly the local tags listed, each as the object it
// named when shown, to their remote, which they must share; no other tag
// follows them. Every tag is checked before anything is sent.
func (g Git) PushTags(ctx context.Context, dir string, tags []TagRef) error {
	if len(tags) == 0 {
		return nil
	}
	want := tags[0].Remote
	for _, t := range tags {
		if !validTagName(strings.TrimSpace(t.Name)) {
			return ErrBadTagName
		}
		if t.Remote != want {
			return fmt.Errorf("gitx: tags for different remotes (%q, %q) cannot be pushed together", want, t.Remote)
		}
		if t.Object != "" && !shaRE.MatchString(t.Object) {
			return fmt.Errorf("gitx: invalid tag object %q", t.Object)
		}
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	remote, err := s.tagRemote(ctx, root, want)
	if err != nil {
		return err
	}
	args := []string{"push", "--porcelain", "--no-follow-tags", "--", remote}
	for _, t := range tags {
		name := strings.TrimSpace(t.Name)
		obj, err := s.localTagObject(ctx, root, name, t.Object)
		if err != nil {
			return err
		}
		if err := s.checkTagPublishable(ctx, root, obj, remote); err != nil {
			return err
		}
		args = append(args, obj+":refs/tags/"+name)
	}
	_, err = s.run(ctx, root, args...)
	return err
}

func (g Git) checkTagPublishable(ctx context.Context, root, object, remote string) error {
	commit, err := g.run(ctx, root, "rev-parse", "--verify", object+"^{commit}")
	if err != nil {
		return err
	}
	commit = strings.TrimSpace(commit)
	_, rewritten, err := g.publishable(ctx, root, commit, remote)
	if err != nil {
		return err
	}
	if rewritten {
		return ErrSnapshotDependency
	}
	return nil
}

// FetchTag fetches the one tag t names from t's remote into refs/tags,
// without following or pruning any other tag.
func (g Git) FetchTag(ctx context.Context, dir string, t TagRef) error {
	name := strings.TrimSpace(t.Name)
	if !validTagName(name) {
		return ErrBadTagName
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	remote, err := s.tagRemote(ctx, root, t.Remote)
	if err != nil {
		return err
	}
	ref := "refs/tags/" + name
	_, err = s.run(ctx, root, "fetch", "--no-tags", "--no-prune", "--no-prune-tags", "--", remote, ref+":"+ref)
	return err
}

// DeleteTag removes the local tag t names or, when deleteRemote is true,
// deletes it from t.Remote. A remote deletion needs the remote and the
// object shown for it, and goes only while the remote's tag still names
// that object; a local one, when t.Object is set, only while the local
// ref still names it.
func (g Git) DeleteTag(ctx context.Context, dir string, t TagRef, deleteRemote bool) error {
	name := strings.TrimSpace(t.Name)
	if !validTagName(name) {
		return ErrBadTagName
	}
	if t.Object != "" && !shaRE.MatchString(t.Object) {
		return fmt.Errorf("gitx: invalid tag object %q", t.Object)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	ref := "refs/tags/" + name
	if deleteRemote {
		if t.Remote == "" || t.Object == "" {
			return fmt.Errorf("%w: deleting %s from a remote needs the remote and object it was shown with", ErrTagChanged, name)
		}
		remote, err := s.tagRemote(ctx, root, t.Remote)
		if err != nil {
			return err
		}
		// Checked first for a clear refusal, and again by the push itself:
		// the lease deletes the tag only while it still names t.Object.
		raw, err := s.run(ctx, root, "ls-remote", "--tags", remote, ref)
		if err != nil {
			return err
		}
		if parseRemoteTags(raw)[name].Object != t.Object {
			return fmt.Errorf("%w: %s on %s", ErrTagChanged, name, remote)
		}
		_, err = s.run(ctx, root, "push", "--porcelain", "--no-follow-tags",
			"--force-with-lease="+ref+":"+t.Object, "--", remote, ":"+ref)
		return err
	}
	if t.Object != "" {
		if _, err := s.localTagObject(ctx, root, name, t.Object); err != nil {
			return err
		}
		_, err = s.run(ctx, root, "update-ref", "-d", ref, t.Object)
		return err
	}
	_, err = s.run(ctx, root, "tag", "-d", "--", name)
	return err
}

// Worktrees delegates for tag operations.
func (w *Worktrees) RemoteTags(ctx context.Context, dir string) (RemoteTagList, error) {
	return w.Git.RemoteTags(ctx, dir)
}
func (w *Worktrees) CreateTag(ctx context.Context, dir, name, target, message string) error {
	return w.Git.CreateTag(ctx, dir, name, target, message)
}
func (w *Worktrees) PushTag(ctx context.Context, dir string, t TagRef) error {
	return w.Git.PushTag(ctx, dir, t)
}
func (w *Worktrees) PushTags(ctx context.Context, dir string, tags []TagRef) error {
	return w.Git.PushTags(ctx, dir, tags)
}
func (w *Worktrees) FetchTag(ctx context.Context, dir string, t TagRef) error {
	return w.Git.FetchTag(ctx, dir, t)
}
func (w *Worktrees) DeleteTag(ctx context.Context, dir string, t TagRef, deleteRemote bool) error {
	return w.Git.DeleteTag(ctx, dir, t, deleteRemote)
}
