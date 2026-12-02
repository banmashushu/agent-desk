#!/usr/bin/env bash
set -euo pipefail

# Usage:
#   ./scripts/release.sh patch      # 0.2.0 -> 0.2.1
#   ./scripts/release.sh minor      # 0.2.0 -> 0.3.0
#   ./scripts/release.sh major      # 0.2.0 -> 1.0.0
#   ./scripts/release.sh 0.3.0      # explicit version
#   PUSH=1 ./scripts/release.sh patch       # bump, tag, and push to trigger GitHub Release CI
#   SKIP_BUILD=1 ./scripts/release.sh patch

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

if [[ $# -lt 1 ]]; then
  echo "Usage: $0 <patch|minor|major|X.Y.Z>" >&2
  exit 1
fi

CURRENT="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
OUT_REL="$(python3 -c 'import json; print(json.load(open("mygo.json")).get("out", "build") or "build")')"
if [[ -z "$OUT_REL" || "$OUT_REL" == "." || "$OUT_REL" == ".." || "$OUT_REL" == /* || "$OUT_REL" == *..* ]]; then
  echo "Invalid output directory in mygo.json: $OUT_REL" >&2
  exit 1
fi
IFS='.' read -r MAJ MIN PAT <<< "$CURRENT"

case "$1" in
  patch) NEXT="${MAJ}.${MIN}.$((PAT + 1))" ;;
  minor) NEXT="${MAJ}.$((MIN + 1)).0" ;;
  major) NEXT="$((MAJ + 1)).0.0" ;;
  *)
    if [[ ! "$1" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
      echo "Invalid version: $1 (expected patch|minor|major|X.Y.Z)" >&2
      exit 1
    fi
    NEXT="$1"
    ;;
esac

TAG="v${NEXT}"
if git show-ref --verify --quiet "refs/tags/${TAG}"; then
  echo "Tag $TAG already exists." >&2
  exit 1
fi

# Always inspect untracked files even if status.showUntrackedFiles=no is set.
if [[ -n "$(git status --porcelain=v1 --untracked-files=all)" ]]; then
  echo "Error: working tree or index is not clean. Commit or stash all changes before releasing." >&2
  git status --short --untracked-files=all >&2
  exit 1
fi

ORIG_HEAD="$(git rev-parse HEAD)"
ORIG_BRANCH="$(git symbolic-ref --quiet --short HEAD || true)"
WORKTREE=""
TMP_CL=""

cleanup() {
  local rc=$?
  if [[ -n "$TMP_CL" && -f "$TMP_CL" ]]; then
    rm -f "$TMP_CL"
  fi
  if [[ -n "$WORKTREE" ]]; then
    git -C "$ROOT" worktree remove --force "$WORKTREE" >/dev/null 2>&1 || true
    rm -rf "$WORKTREE" >/dev/null 2>&1 || true
  fi
  exit "$rc"
}
trap cleanup EXIT

echo "Releasing Agent Desk ${CURRENT} -> ${NEXT} (${TAG})"

# Prepare, commit, vet, and build inside an isolated temporary worktree cut from
# ORIG_HEAD so concurrent edits in the user's working tree neither contaminate
# the build nor get destroyed on rollback.
WORKTREE="$(mktemp -d "${TMPDIR:-/tmp}/agent-desk-release.XXXXXX")"
git worktree add --quiet --detach "$WORKTREE" "$ORIG_HEAD"

(
  cd "$WORKTREE"

  python3 - "$NEXT" <<'PY'
import json, pathlib, re, sys
ver = sys.argv[1]
p = pathlib.Path("mygo.json")
data = json.loads(p.read_text())
data["version"] = ver
p.write_text(json.dumps(data, indent=2) + "\n")

bi = pathlib.Path("internal/buildinfo/buildinfo.go")
txt = bi.read_text()
txt, n = re.subn(r'const DefaultVersion = "[^"]+"', f'const DefaultVersion = "{ver}"', txt, count=1)
assert n == 1, "DefaultVersion not found"
bi.write_text(txt)
PY

  PREV_TAG="$(git describe --tags --abbrev=0 2>/dev/null || true)"
  RANGE="HEAD"
  if [[ -n "$PREV_TAG" ]]; then
    RANGE="${PREV_TAG}..HEAD"
  fi

  DATE="$(date +%Y-%m-%d)"
  NOTES="$(git log "$RANGE" --pretty=format:'- %s (%h)' --no-merges)"
  TMP_CL="$(mktemp)"
  {
    echo "# Changelog"
    echo ""
    echo "## ${TAG} (${DATE})"
    echo ""
    echo "${NOTES}"
    echo ""
    if [[ -f CHANGELOG.md ]]; then
      tail -n +2 CHANGELOG.md | sed '/^$/{N;/^\n$/D;}'
    fi
  } > "$TMP_CL"
  mv "$TMP_CL" CHANGELOG.md
  TMP_CL=""

  go tool mygo vet .
  git add -- mygo.json internal/buildinfo/buildinfo.go CHANGELOG.md
  git commit --only -m "chore(release): ${TAG}" -- mygo.json internal/buildinfo/buildinfo.go CHANGELOG.md

  if [[ "${SKIP_BUILD:-0}" != "1" ]]; then
    go tool mygo build -skip-dmg
  fi
)

REL_COMMIT="$(git -C "$WORKTREE" rev-parse HEAD)"

python3 - "$ROOT" "$WORKTREE" "$ORIG_HEAD" "$ORIG_BRANCH" "$REL_COMMIT" "$TAG" "$OUT_REL" "${SKIP_BUILD:-0}" <<'PY'
import os
import shutil
import subprocess
import sys
import tempfile

root, worktree, orig_head, orig_branch, rel_commit, tag, out_rel, skip_build = sys.argv[1:9]


class PublishError(Exception):
    def __init__(self, msg, rc=1):
        super().__init__(msg)
        self.rc = rc


def git_run(cwd, args, env=None, check=False):
    p = subprocess.run(
        ["git", *args],
        cwd=cwd,
        env=env,
        text=True,
        capture_output=True,
    )
    if check and p.returncode != 0:
        raise PublishError(p.stderr.strip() or f"git {' '.join(args)} failed", p.returncode)
    return p


class RefTx:
    def __init__(self, cwd, extra_args):
        self.cwd = cwd
        self.extra_args = extra_args
        self.proc = None
        self.closed = False

    def prepare(self, commands):
        self.proc = subprocess.Popen(
            ["git", "update-ref", *self.extra_args, "--stdin"],
            cwd=self.cwd,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )
        self._write("start\n")
        self._expect("start: ok")
        for cmd in commands:
            self._write(cmd + "\n")
        self._write("prepare\n")
        self._expect("prepare: ok")

    def commit(self):
        self._write("commit\n")
        self._expect("commit: ok")
        self.proc.stdin.close()
        rc = self.proc.wait()
        err = self.proc.stderr.read().strip()
        self.closed = True
        if rc != 0:
            raise PublishError(err or "git update-ref commit failed", rc)

    def abort(self):
        if self.proc is None or self.closed:
            return
        self.closed = True
        try:
            if self.proc.poll() is None:
                try:
                    self.proc.stdin.write("abort\n")
                    self.proc.stdin.flush()
                except Exception:
                    pass
                try:
                    self.proc.stdin.close()
                except Exception:
                    pass
                try:
                    self.proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    self.proc.kill()
                    self.proc.wait()
            else:
                try:
                    self.proc.stdin.close()
                except Exception:
                    pass
                self.proc.wait()
        except Exception:
            pass

    def _write(self, data):
        try:
            self.proc.stdin.write(data)
            self.proc.stdin.flush()
        except BrokenPipeError:
            pass

    def _expect(self, expected):
        line = self.proc.stdout.readline().strip()
        if line == expected:
            return
        try:
            self.proc.stdin.close()
        except Exception:
            pass
        rc = self.proc.wait()
        err = self.proc.stderr.read().strip()
        self.closed = True
        raise PublishError(err or f"git update-ref expected {expected!r}, got {line!r}", rc or 1)


def precheck_checkout():
    cur_branch = git_run(root, ["symbolic-ref", "--quiet", "--short", "HEAD"]).stdout.strip()
    cur_head = git_run(root, ["rev-parse", "HEAD"], check=True).stdout.strip()
    if cur_branch != orig_branch:
        raise PublishError(
            f"Error: checked-out branch changed while releasing "
            f"({orig_branch or '<detached>'} -> {cur_branch or '<detached>'}); "
            f"aborting without modifying branches, tags, or build output."
        )
    if cur_head != orig_head:
        raise PublishError(
            f"Error: HEAD moved while releasing ({orig_head} -> {cur_head}); "
            f"aborting without modifying branches, tags, or build output."
        )
    if orig_branch:
        branch_head = git_run(root, ["rev-parse", f"refs/heads/{orig_branch}"], check=True).stdout.strip()
        if branch_head != orig_head:
            raise PublishError(f"Error: branch {orig_branch} moved while releasing; aborting.")
    if git_run(root, ["show-ref", "--verify", "--quiet", f"refs/tags/{tag}"]).returncode == 0:
        raise PublishError(f"Error: tag {tag} was created concurrently; aborting.")


def create_tag_object(git_common):
    obj_fmt = git_run(root, ["rev-parse", "--show-object-format"]).stdout.strip() or "sha1"
    ref_fmt_probe = git_run(root, ["rev-parse", "--show-ref-format"])
    obj_dir = os.path.join(git_common, "objects")

    tmp_tag_dir = tempfile.mkdtemp(prefix="agent-desk-tag.")
    try:
        init_args = ["init", "--bare", "-q", "--template=", f"--object-format={obj_fmt}"]
        if ref_fmt_probe.returncode == 0:
            init_args.append("--ref-format=files")
        init_args.append(tmp_tag_dir)
        git_run(root, init_args, check=True)

        head_content = f"ref: refs/heads/{orig_branch}\n" if orig_branch else f"{orig_head}\n"
        with open(os.path.join(tmp_tag_dir, "HEAD"), "w", encoding="utf-8") as f:
            f.write(head_content)

        cfg = os.path.join(tmp_tag_dir, "config")
        # Evaluate tag/signing/identity config directly in `root` so branch-scoped
        # (includeIf.onbranch:*), path-scoped (includeIf.gitdir:*), worktreeConfig,
        # and global/local overrides match `root` exactly.
        cfg_dump = git_run(
            root,
            ["config", "--null", "--get-regexp", r"^(user|tag|gpg|i18n)\."],
        )
        if cfg_dump.returncode not in (0, 1):
            raise PublishError(cfg_dump.stderr.strip() or "git config lookup failed", cfg_dump.returncode)
        if cfg_dump.returncode == 0 and cfg_dump.stdout:
            for entry in cfg_dump.stdout.split("\0"):
                if not entry:
                    continue
                if "\n" in entry:
                    key, val = entry.split("\n", 1)
                else:
                    # Valueless boolean key in git config means true.
                    key, val = entry, "true"
                git_run(root, ["config", "--file", cfg, "--add", key, val], check=True)

        env = dict(os.environ, GIT_OBJECT_DIRECTORY=obj_dir)
        p = git_run(
            root,
            ["-c", "core.bare=true", "--git-dir", tmp_tag_dir, "tag", "-a", tag, rel_commit, "-m", f"Release {tag}"],
            env=env,
        )
        if p.returncode != 0:
            raise PublishError(p.stderr.strip() or f"git tag -a {tag} failed", p.returncode)
        tag_oid = git_run(
            root,
            ["-c", "core.bare=true", "--git-dir", tmp_tag_dir, "rev-parse", f"refs/tags/{tag}"],
            env=env,
            check=True,
        ).stdout.strip()
        return tag_oid
    finally:
        shutil.rmtree(tmp_tag_dir, ignore_errors=True)


def remove_path(path):
    if os.path.islink(path) or not os.path.isdir(path):
        os.unlink(path)
    else:
        shutil.rmtree(path)


def copy_entry(src, dst):
    if os.path.islink(src) or not os.path.isdir(src):
        shutil.copy2(src, dst, follow_symlinks=False)
    else:
        shutil.copytree(src, dst, symlinks=True)


head_tx = None
ref_tx = None
stage_dirs = []
swapped = []  # list of (dst_entry, backup_entry, backup_dir, published)
created_dirs = []
committed = False

try:
    # Fast fail before invoking GPG/SSH tag signing if checkout already diverged.
    precheck_checkout()

    git_dir = os.path.realpath(
        git_run(root, ["rev-parse", "--path-format=absolute", "--git-dir"], check=True).stdout.strip()
    )
    git_common = os.path.realpath(
        git_run(root, ["rev-parse", "--path-format=absolute", "--git-common-dir"], check=True).stdout.strip()
    )
    ref_fmt = git_run(root, ["rev-parse", "--show-ref-format"]).stdout.strip() or "files"

    # Create (and optionally sign) the tag object in the object store without
    # creating any ref or mutating the working tree yet.
    tag_oid = create_tag_object(git_common)

    # Acquire authoritative Git ref locks BEFORE mutating build output or worktree.
    if orig_branch:
        if ref_fmt == "reftable" and git_dir == git_common:
            # In a reftable main worktree, HEAD and shared refs share one stack lock.
            # Preparing the branch+tag transaction in `root` locks HEAD as well, so
            # verifying symbolic-ref HEAD right after prepare is atomic with commit.
            ref_tx = RefTx(root, ["-m", f"release: {tag}"])
            ref_tx.prepare([
                f"update refs/heads/{orig_branch} {rel_commit} {orig_head}",
                f"create refs/tags/{tag} {tag_oid}",
            ])
            cur_branch = git_run(root, ["symbolic-ref", "--quiet", "--short", "HEAD"]).stdout.strip()
            if cur_branch != orig_branch:
                raise PublishError(
                    f"Error: checked-out branch changed while releasing "
                    f"({orig_branch} -> {cur_branch or '<detached>'}); "
                    f"aborting without modifying branches, tags, or build output."
                )
        else:
            # In files backend (or linked reftable worktree), HEAD has its own lock
            # independent of shared refs. Hold HEAD.lock via symref-verify while the
            # detached release worktree locks refs/heads/<orig_branch> and refs/tags/<tag>.
            head_tx = RefTx(root, ["--no-deref"])
            head_tx.prepare([f"symref-verify HEAD refs/heads/{orig_branch}"])

            ref_tx = RefTx(worktree, ["-m", f"release: {tag}"])
            ref_tx.prepare([
                f"update refs/heads/{orig_branch} {rel_commit} {orig_head}",
                f"create refs/tags/{tag} {tag_oid}",
            ])
    else:
        ref_tx = RefTx(root, ["--no-deref", "-m", f"release: {tag}"])
        ref_tx.prepare([
            f"update HEAD {rel_commit} {orig_head}",
            f"create refs/tags/{tag} {tag_oid}",
        ])
        # While HEAD.lock is held, verify HEAD is still detached (not switched to a branch at orig_head).
        if git_run(root, ["symbolic-ref", "--quiet", "HEAD"]).returncode == 0:
            raise PublishError(
                "Error: checked-out branch changed from detached HEAD while releasing; "
                "aborting without modifying branches, tags, or build output."
            )

    # Publish only the platform/target entries produced by this build under out/,
    # cleanly replacing each built target while preserving sibling platforms and
    # unrelated user artifacts in out/.
    src_out = os.path.join(worktree, out_rel)
    dest_out = os.path.join(root, out_rel)
    if skip_build != "1" and os.path.isdir(src_out):
        if os.path.lexists(dest_out) and (os.path.islink(dest_out) or not os.path.isdir(dest_out)):
            raise PublishError(
                f"Error: output destination {dest_out} exists and is not a directory; "
                f"aborting without modifying branch or tags."
            )
        entries = sorted(os.listdir(src_out))
        if entries:
            if not os.path.lexists(dest_out):
                cur = dest_out
                missing = []
                while cur and not os.path.lexists(cur):
                    missing.append(cur)
                    parent = os.path.dirname(cur)
                    if parent == cur:
                        break
                    cur = parent
                os.makedirs(dest_out, exist_ok=True)
                created_dirs.extend(missing)

            staged_items = []
            for name in entries:
                src_entry = os.path.join(src_out, name)
                dst_entry = os.path.join(dest_out, name)
                src_is_dir = os.path.isdir(src_entry) and not os.path.islink(src_entry)
                if os.path.lexists(dst_entry):
                    dst_is_dir = os.path.isdir(dst_entry) and not os.path.islink(dst_entry)
                    if src_is_dir != dst_is_dir:
                        raise PublishError(
                            f"Error: output entry {dst_entry} conflicts with built artifact type; "
                            f"aborting without modifying branch or tags."
                        )
                stage_dir = tempfile.mkdtemp(prefix=".release-stage-", dir=dest_out)
                stage_dirs.append(stage_dir)
                staged_entry = os.path.join(stage_dir, name)
                copy_entry(src_entry, staged_entry)
                staged_items.append((name, dst_entry, staged_entry))

            for name, dst_entry, staged_entry in staged_items:
                backup_dir = None
                backup_entry = None
                if os.path.lexists(dst_entry):
                    backup_dir = tempfile.mkdtemp(prefix=".release-backup-", dir=dest_out)
                    backup_entry = os.path.join(backup_dir, name)
                    os.rename(dst_entry, backup_entry)
                rec = [dst_entry, backup_entry, backup_dir, False]
                swapped.append(rec)
                os.rename(staged_entry, dst_entry)
                rec[3] = True

    # Refresh stat cache and fast-forward only the release-managed files in the
    # index and worktree without disturbing unrelated concurrent user edits.
    refresh = git_run(root, ["update-index", "-q", "--ignore-submodules", "--refresh"])
    if refresh.returncode not in (0, 1):
        raise PublishError(refresh.stderr.strip() or "git update-index --refresh failed", refresh.returncode)
    rt = git_run(root, ["read-tree", "-m", "-u", orig_head, rel_commit])
    if rt.returncode != 0:
        raise PublishError(rt.stderr.strip() or "git read-tree -m -u failed", rt.returncode)

    # Atomically commit the prepared ref updates (branch + tag), then release HEAD.lock.
    try:
        ref_tx.commit()
    except Exception:
        # Defensive rollback if commit failed after read-tree updated the 3 release files.
        git_run(root, ["read-tree", "-m", "-u", rel_commit, orig_head])
        raise
    committed = True
    if head_tx is not None:
        head_tx.commit()

except PublishError as e:
    if str(e):
        print(str(e), file=sys.stderr)
    sys.exit(e.rc)
except Exception as e:
    print(f"Error: release publication failed: {e}", file=sys.stderr)
    sys.exit(1)
finally:
    if not committed:
        if ref_tx is not None:
            ref_tx.abort()
        if head_tx is not None:
            head_tx.abort()
        for dst_entry, backup_entry, backup_dir, published in reversed(swapped):
            try:
                if published and os.path.lexists(dst_entry):
                    remove_path(dst_entry)
                if backup_entry and os.path.lexists(backup_entry):
                    os.rename(backup_entry, dst_entry)
            except Exception:
                pass
            if backup_dir and os.path.isdir(backup_dir):
                shutil.rmtree(backup_dir, ignore_errors=True)
        for stage_dir in stage_dirs:
            shutil.rmtree(stage_dir, ignore_errors=True)
        for d in created_dirs:
            try:
                os.rmdir(d)
            except OSError:
                pass
    else:
        for _, _, backup_dir, _ in swapped:
            if backup_dir and os.path.isdir(backup_dir):
                shutil.rmtree(backup_dir, ignore_errors=True)
        for stage_dir in stage_dirs:
            shutil.rmtree(stage_dir, ignore_errors=True)
PY

if [[ "${PUSH:-0}" == "1" ]]; then
  if [[ -n "$ORIG_BRANCH" ]]; then
    git push --atomic origin "refs/heads/${ORIG_BRANCH}" "refs/tags/${TAG}"
  else
    git push origin "refs/tags/${TAG}"
  fi
  echo "Done! Tagged and pushed ${TAG} — GitHub Actions Release CI is now building DMG & publishing Release."
else
  echo "Done! Tagged ${TAG} and updated CHANGELOG.md."
  echo "Next: run 'git push --atomic origin refs/heads/${ORIG_BRANCH:-main} refs/tags/${TAG}' to trigger automatic macOS DMG & GitHub Release CI."
fi
