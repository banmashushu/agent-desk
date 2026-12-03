package gitx

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrBadTagName is returned when a tag name is empty or unsafe.
var ErrBadTagName = errors.New("gitx: invalid tag name")

// ErrNoRemote is returned when a repository has no configured remote to query or push to.
var ErrNoRemote = errors.New("gitx: no git remote configured")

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
	const format = "%(refname:short)\x1f%(objecttype)\x1f%(*objectname:short)\x1f%(objectname:short)\x1f%(creatordate:relative)\x1f%(contents:subject)"
	raw, err := g.run(ctx, root, "for-each-ref", "--sort=-creatordate", "--format="+format, "refs/tags")
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []TagInfo
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 6)
		if len(parts) < 6 || parts[0] == "" {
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
			RelDate:   parts[4],
			Subject:   parts[5],
		})
	}
	return out
}

// resolveTagRemote returns the remote to use for tag queries and pushes:
// current branch's push remote, else "origin" if configured, else the first
// configured remote.
func (g Git) resolveTagRemote(ctx context.Context, root string) (string, error) {
	if out, err := g.run(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		branch := strings.TrimSpace(out)
		if validBranchName(branch) {
			if r := g.pushRemote(ctx, root, branch); validRemoteName(r) {
				return r, nil
			}
		}
	}
	raw, err := g.run(ctx, root, "remote")
	if err != nil {
		return "", ErrNoRemote
	}
	var first string
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		r := strings.TrimSpace(line)
		if !validRemoteName(r) {
			continue
		}
		if r == "origin" {
			return "origin", nil
		}
		if first == "" {
			first = r
		}
	}
	if first == "" {
		return "", ErrNoRemote
	}
	return first, nil
}

// RemoteTags queries the repository's primary remote via `git ls-remote --tags`
// and returns the remote name plus a map of tag name -> short commit SHA.
func (g Git) RemoteTags(ctx context.Context, dir string) (string, map[string]string, error) {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return "", nil, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return "", nil, err
	}
	remote, err := s.resolveTagRemote(ctx, root)
	if err != nil {
		return "", nil, err
	}
	raw, err := s.run(ctx, root, "ls-remote", "--tags", remote)
	if err != nil {
		return remote, nil, err
	}
	tags := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sha, ref := fields[0], fields[1]
		name, ok := strings.CutPrefix(ref, "refs/tags/")
		if !ok || name == "" {
			continue
		}
		short := sha
		if len(short) > 7 {
			short = short[:7]
		}
		// Peeled annotated tag entries ("v1.0.0^{}") carry the dereferenced
		// commit SHA and take precedence over the tag object SHA.
		if peeled, isPeeled := strings.CutSuffix(name, "^{}"); isPeeled {
			tags[peeled] = short
		} else if _, exists := tags[name]; !exists {
			tags[name] = short
		}
	}
	return remote, tags, nil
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

// PushTag pushes a single local tag to the repository's primary remote.
// Refuses to push tags whose history contains a private agent-desk snapshot.
func (g Git) PushTag(ctx context.Context, dir, name string) error {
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
	remote, err := s.resolveTagRemote(ctx, root)
	if err != nil {
		return err
	}
	if err := s.checkTagPublishable(ctx, root, name, remote); err != nil {
		return err
	}
	ref := "refs/tags/" + name
	_, err = s.run(ctx, root, "push", "--", remote, ref+":"+ref)
	return err
}

// PushAllTags pushes all local tags to the repository's primary remote after
// checking that none of them publish a private agent-desk snapshot.
func (g Git) PushAllTags(ctx context.Context, dir string) error {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	remote, err := s.resolveTagRemote(ctx, root)
	if err != nil {
		return err
	}
	tags := s.listTags(ctx, root)
	if len(tags) == 0 {
		return nil
	}
	for _, t := range tags {
		if err := s.checkTagPublishable(ctx, root, t.Name, remote); err != nil {
			return err
		}
	}
	_, err = s.run(ctx, root, "push", "--tags", "--", remote)
	return err
}

func (g Git) checkTagPublishable(ctx context.Context, root, name, remote string) error {
	commit, err := g.run(ctx, root, "rev-parse", "--verify", "refs/tags/"+name+"^{commit}")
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

// DeleteTag removes a local tag or (when deleteRemote is true) deletes it from
// the repository's primary remote.
func (g Git) DeleteTag(ctx context.Context, dir, name string, deleteRemote bool) error {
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
	if deleteRemote {
		remote, err := s.resolveTagRemote(ctx, root)
		if err != nil {
			return err
		}
		_, err = s.run(ctx, root, "push", "--", remote, ":refs/tags/"+name)
		return err
	}
	_, err = s.run(ctx, root, "tag", "-d", "--", name)
	return err
}

// Worktrees delegates for tag operations.
func (w *Worktrees) RemoteTags(ctx context.Context, dir string) (string, map[string]string, error) {
	return w.Git.RemoteTags(ctx, dir)
}
func (w *Worktrees) CreateTag(ctx context.Context, dir, name, target, message string) error {
	return w.Git.CreateTag(ctx, dir, name, target, message)
}
func (w *Worktrees) PushTag(ctx context.Context, dir, name string) error {
	return w.Git.PushTag(ctx, dir, name)
}
func (w *Worktrees) PushAllTags(ctx context.Context, dir string) error {
	return w.Git.PushAllTags(ctx, dir)
}
func (w *Worktrees) DeleteTag(ctx context.Context, dir, name string, deleteRemote bool) error {
	return w.Git.DeleteTag(ctx, dir, name, deleteRemote)
}
