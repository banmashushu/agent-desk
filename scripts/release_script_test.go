// Package scripts_test exercises scripts/release.sh against throwaway
// repositories built from this checkout's release files.
package scripts_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain runs the tests from the repository root, where the release
// script and the files it rewrites live.
func TestMain(m *testing.M) {
	if err := os.Chdir(".."); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func buildFixtureEnv(binDir string) []string {
	raw := os.Environ()
	env := make([]string, 0, len(raw)+4)
	for _, kv := range raw {
		if strings.HasPrefix(kv, "PUSH=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"SKIP_BUILD=0",
	)
}

func nextPatchVersion(t *testing.T, repo string) (ver, tag string) {
	t.Helper()
	cur := readManifestVersion(t, repo)
	parts := strings.Split(cur, ".")
	if len(parts) != 3 {
		t.Fatalf("unexpected manifest version %q", cur)
	}
	pat, err := strconv.Atoi(parts[2])
	if err != nil {
		t.Fatalf("parse patch version in %q: %v", cur, err)
	}
	ver = fmt.Sprintf("%s.%s.%d", parts[0], parts[1], pat+1)
	return ver, "v" + ver
}

func setupReleaseFixtureRepo(t *testing.T) (repo string, env []string) {
	t.Helper()
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeGo := filepath.Join(binDir, "go")
	script := `#!/bin/sh
case "$2/$3" in
  mygo/vet) exit 0;;
  mygo/build)
    if [ "${FIXTURE_EMIT_BUNDLE:-0}" = "1" ]; then
      mkdir -p build/darwin-arm64/agent-desk.app/Contents/Resources
      printf 'new package content' > build/darwin-arm64/agent-desk.app/Contents/Resources/current.txt
    fi
    if [ -n "${FIXTURE_PAUSE_DIR:-}" ]; then
      touch "$FIXTURE_PAUSE_DIR/building"
      while [ ! -f "$FIXTURE_PAUSE_DIR/continue" ]; do
        sleep 0.01
      done
    fi
    exit "${FIXTURE_BUILD_RC:-0}"
    ;;
  *) exit 2;;
esac
`
	if err := os.WriteFile(fakeGo, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	repo = filepath.Join(tmp, "repo")
	for _, rel := range []string{"scripts/release.sh", "mygo.json", "internal/buildinfo/buildinfo.go", "CHANGELOG.md"} {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		dst := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("clean\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env = buildFixtureEnv(binDir)
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q", "-b", "main")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.invalid")
	runGit("config", "core.hooksPath", os.DevNull)
	runGit("add", ".")
	runGit("commit", "-qm", "Baseline")
	return repo, env
}

func readManifestVersion(t *testing.T, repo string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, "mygo.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m.Version
}

func gitOutput(t *testing.T, repo string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestReleaseScriptRejectsDirtyIndexAndWorktree(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	beforeHead := gitOutput(t, repo, env, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(repo, "draft.txt"), []byte("unrelated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, env, "add", "draft.txt")
	if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "scripts/release.sh", "patch")
	cmd.Dir = repo
	cmd.Env = append(env, "FIXTURE_BUILD_RC=0")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected release.sh to reject dirty repo, succeeded:\n%s", out)
	}
	if after := gitOutput(t, repo, env, "rev-parse", "HEAD"); after != beforeHead {
		t.Fatalf("HEAD advanced on rejected release: %s -> %s", beforeHead, after)
	}
	if tags := gitOutput(t, repo, env, "tag", "--list"); tags != "" {
		t.Fatalf("unexpected tags created: %q", tags)
	}
}

func TestReleaseScriptRollsBackOnBuildFailureAndAllowsRetry(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	beforeHead := gitOutput(t, repo, env, "rev-parse", "HEAD")
	beforeVer := readManifestVersion(t, repo)
	nextVer, nextTag := nextPatchVersion(t, repo)

	cmd := exec.Command("bash", "scripts/release.sh", "patch")
	cmd.Dir = repo
	cmd.Env = append(env, "FIXTURE_BUILD_RC=73")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected release.sh to fail when build exits 73:\n%s", out)
	}
	if after := gitOutput(t, repo, env, "rev-parse", "HEAD"); after != beforeHead {
		t.Fatalf("HEAD was not rolled back after build failure: %s -> %s", beforeHead, after)
	}
	if gotVer := readManifestVersion(t, repo); gotVer != beforeVer {
		t.Fatalf("mygo.json version = %q, want %q", gotVer, beforeVer)
	}
	if tags := gitOutput(t, repo, env, "tag", "--list"); tags != "" {
		t.Fatalf("tag left behind after build failure: %q", tags)
	}

	// Retry with succeeding build should now succeed cleanly.
	retry := exec.Command("bash", "scripts/release.sh", nextVer)
	retry.Dir = repo
	retry.Env = append(env, "FIXTURE_BUILD_RC=0")
	out, err = retry.CombinedOutput()
	if err != nil {
		t.Fatalf("retry release.sh %s failed: %v\n%s", nextVer, err, out)
	}
	if gotVer := readManifestVersion(t, repo); gotVer != nextVer {
		t.Fatalf("mygo.json version after retry = %q, want %s", gotVer, nextVer)
	}
	head := gitOutput(t, repo, env, "rev-parse", "HEAD")
	tagCommit := gitOutput(t, repo, env, "rev-parse", nextTag+"^{commit}")
	if head == beforeHead || tagCommit != head {
		t.Fatalf("tag commit %s does not match release HEAD %s", tagCommit, head)
	}
}

func TestReleaseScriptRejectsUntrackedWhenShowUntrackedIsNo(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	gitOutput(t, repo, env, "config", "status.showUntrackedFiles", "no")
	if err := os.WriteFile(filepath.Join(repo, "editor_draft.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "scripts/release.sh", "patch")
	cmd.Dir = repo
	cmd.Env = append(env, "FIXTURE_BUILD_RC=0")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("expected release.sh to reject untracked file when status.showUntrackedFiles=no:\n%s", out)
	}
}

func TestReleaseScriptPreCommitRejectionLeavesCleanIndexAndAllowsRetry(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	hooksDir := filepath.Join(t.TempDir(), "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(hooksDir, "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, env, "config", "core.hooksPath", hooksDir)

	cmd := exec.Command("bash", "scripts/release.sh", "patch")
	cmd.Dir = repo
	cmd.Env = append(env, "FIXTURE_BUILD_RC=0")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("expected pre-commit hook to fail release:\n%s", out)
	}
	if cached := gitOutput(t, repo, env, "diff", "--cached", "--name-only"); cached != "" {
		t.Fatalf("staged files left in index after hook rejection: %q", cached)
	}
	gitOutput(t, repo, env, "config", "core.hooksPath", os.DevNull)
	nextVer, _ := nextPatchVersion(t, repo)
	retry := exec.Command("bash", "scripts/release.sh", nextVer)
	retry.Dir = repo
	retry.Env = append(env, "FIXTURE_BUILD_RC=0")
	if out, err := retry.CombinedOutput(); err != nil {
		t.Fatalf("retry after disabling hook failed: %v\n%s", err, out)
	}
}

func runReleasePaused(t *testing.T, repo string, env []string, version string, onBuild func()) (string, error) {
	t.Helper()
	pauseDir := t.TempDir()
	cmd := exec.Command("bash", "scripts/release.sh", version)
	cmd.Dir = repo
	cmd.Env = append(env, "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1", "FIXTURE_PAUSE_DIR="+pauseDir)
	var outBuf strings.Builder
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(pauseDir, "building")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("timed out waiting for paused build; output:\n%s", outBuf.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if onBuild != nil {
		onBuild()
	}
	if err := os.WriteFile(filepath.Join(pauseDir, "continue"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	return outBuf.String(), err
}

func ignoreBuildDir(t *testing.T, repo string, env []string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("/build\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, env, "add", ".gitignore")
	gitOutput(t, repo, env, "commit", "-qm", "ignore build dir")
}

func TestReleaseScriptRejectsBranchSwitchToSameSHADuringBuild(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	ignoreBuildDir(t, repo, env)
	orig := gitOutput(t, repo, env, "rev-parse", "HEAD")
	gitOutput(t, repo, env, "branch", "other", orig)

	out, err := runReleasePaused(t, repo, env, "patch", func() {
		gitOutput(t, repo, env, "switch", "--quiet", "other")
	})
	if err == nil {
		t.Fatalf("expected release.sh to reject branch switch during build:\n%s", out)
	}
	if got := gitOutput(t, repo, env, "symbolic-ref", "--short", "HEAD"); got != "other" {
		t.Fatalf("current branch = %q, want other", got)
	}
	if got := gitOutput(t, repo, env, "rev-parse", "main"); got != orig {
		t.Fatalf("main moved from %s to %s", orig, got)
	}
	if got := gitOutput(t, repo, env, "rev-parse", "other"); got != orig {
		t.Fatalf("other moved from %s to %s", orig, got)
	}
	if tags := gitOutput(t, repo, env, "tag", "--list"); tags != "" {
		t.Fatalf("unexpected tags created after branch switch: %q", tags)
	}
}

func TestReleaseScriptReplacesStaleBundleContentsCleanly(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	ignoreBuildDir(t, repo, env)
	resDir := filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources")
	if err := os.MkdirAll(resDir, 0o755); err != nil {
		t.Fatal(err)
	}
	obsolete := filepath.Join(resDir, "obsolete.txt")
	if err := os.WriteFile(obsolete, []byte("from previous release"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "scripts/release.sh", "patch")
	cmd.Dir = repo
	cmd.Env = append(env, "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("release.sh failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(resDir, "current.txt")); err != nil {
		t.Fatalf("expected new bundle file current.txt: %v", err)
	}
	if _, err := os.Stat(obsolete); !os.IsNotExist(err) {
		t.Fatalf("obsolete.txt should have been removed from replaced bundle, err=%v", err)
	}
}

func TestReleaseScriptOutputFailurePreservesStateAndAllowsRetryAfterRecovery(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	ignoreBuildDir(t, repo, env)
	orig := gitOutput(t, repo, env, "rev-parse", "HEAD")

	// Regular file at build/ blocks publishing the new bundle directory.
	blocker := filepath.Join(repo, "build")
	if err := os.WriteFile(blocker, []byte("existing output marker"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runReleasePaused(t, repo, env, "patch", func() {
		// Concurrent user staged and unstaged edits during the build.
		if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("user concurrent edit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "staged_user.txt"), []byte("user staged\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitOutput(t, repo, env, "add", "staged_user.txt")
	})
	if err == nil {
		t.Fatalf("expected release.sh to fail when build path is a regular file:\n%s", out)
	}
	if got := gitOutput(t, repo, env, "rev-parse", "HEAD"); got != orig {
		t.Fatalf("HEAD advanced on output publication failure: %s -> %s", orig, got)
	}
	if tags := gitOutput(t, repo, env, "tag", "--list"); tags != "" {
		t.Fatalf("tag left behind after output publication failure: %q", tags)
	}
	if data, err := os.ReadFile(blocker); err != nil || string(data) != "existing output marker" {
		t.Fatalf("existing blocker file altered: data=%q err=%v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(repo, "app.txt")); err != nil || string(data) != "user concurrent edit\n" {
		t.Fatalf("concurrent unstaged edit lost: data=%q err=%v", data, err)
	}
	if staged := gitOutput(t, repo, env, "show", ":staged_user.txt"); staged != "user staged" {
		t.Fatalf("concurrent staged edit lost: %q", staged)
	}

	// Clean up user edits and remove the filesystem obstruction, then retry the same explicit version.
	gitOutput(t, repo, env, "reset", "--quiet", "--hard", orig)
	if err := os.Remove(filepath.Join(repo, "staged_user.txt")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}

	nextVer, nextTag := nextPatchVersion(t, repo)
	retry := exec.Command("bash", "scripts/release.sh", nextVer)
	retry.Dir = repo
	retry.Env = append(env, "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
	if out, err := retry.CombinedOutput(); err != nil {
		t.Fatalf("retry after clearing output obstruction failed: %v\n%s", err, out)
	}
	if got := readManifestVersion(t, repo); got != nextVer {
		t.Fatalf("version after retry = %q, want %s", got, nextVer)
	}
	if got := gitOutput(t, repo, env, "rev-parse", nextTag+"^{commit}"); got != gitOutput(t, repo, env, "rev-parse", "HEAD") {
		t.Fatalf("tag %s does not match HEAD", nextTag)
	}
	if _, err := os.Stat(filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources", "current.txt")); err != nil {
		t.Fatalf("published bundle missing after retry: %v", err)
	}
}

func TestReleaseScriptRestoresPreviousBuildIfFastForwardFails(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	ignoreBuildDir(t, repo, env)
	orig := gitOutput(t, repo, env, "rev-parse", "HEAD")
	oldMarker := filepath.Join(repo, "build", "previous-artifact.txt")
	if err := os.MkdirAll(filepath.Dir(oldMarker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldMarker, []byte("previous artifact"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTarget := filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources", "previous.txt")
	if err := os.MkdirAll(filepath.Dir(oldTarget), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldTarget, []byte("previous bundle"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runReleasePaused(t, repo, env, "patch", func() {
		// Edit a release-managed file concurrently so git read-tree refuses.
		if err := os.WriteFile(filepath.Join(repo, "CHANGELOG.md"), []byte("# Concurrent user changelog edit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	if err == nil {
		t.Fatalf("expected release.sh to fail when CHANGELOG.md was edited concurrently:\n%s", out)
	}
	if got := gitOutput(t, repo, env, "rev-parse", "HEAD"); got != orig {
		t.Fatalf("HEAD moved despite merge failure")
	}
	if tags := gitOutput(t, repo, env, "tag", "--list"); tags != "" {
		t.Fatalf("tag created despite merge failure: %q", tags)
	}
	if data, err := os.ReadFile(oldMarker); err != nil || string(data) != "previous artifact" {
		t.Fatalf("previous standalone artifact was not preserved on failure: data=%q err=%v", data, err)
	}
	if data, err := os.ReadFile(oldTarget); err != nil || string(data) != "previous bundle" {
		t.Fatalf("previous target bundle was not restored on failure: data=%q err=%v", data, err)
	}
	newTarget := filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources", "current.txt")
	if _, err := os.Stat(newTarget); !os.IsNotExist(err) {
		t.Fatalf("new target file leaked after rollback: err=%v", err)
	}
	if data, err := os.ReadFile(filepath.Join(repo, "CHANGELOG.md")); err != nil || string(data) != "# Concurrent user changelog edit\n" {
		t.Fatalf("concurrent CHANGELOG.md edit was clobbered: data=%q err=%v", data, err)
	}
}

func readIndexManifestVersion(t *testing.T, repo string, env []string) string {
	t.Helper()
	raw := gitOutput(t, repo, env, "show", ":mygo.json")
	var m struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("parse :mygo.json: %v\n%s", err, raw)
	}
	return m.Version
}

func TestReleaseScriptTagLockFailurePreservesAllStateAndAllowsPatchRetry(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	ignoreBuildDir(t, repo, env)
	orig := gitOutput(t, repo, env, "rev-parse", "HEAD")
	origVer := readManifestVersion(t, repo)

	oldPack := filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources", "previous.txt")
	if err := os.MkdirAll(filepath.Dir(oldPack), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPack, []byte("previous release"), 0o644); err != nil {
		t.Fatal(err)
	}
	linuxPack := filepath.Join(repo, "build", "linux-amd64", "agent-desk-linux-amd64.tar.gz")
	if err := os.MkdirAll(filepath.Dir(linuxPack), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(linuxPack, []byte("separate Linux build"), 0o644); err != nil {
		t.Fatal(err)
	}

	nextVer, nextTag := nextPatchVersion(t, repo)
	tagLock := filepath.Join(repo, ".git", "refs", "tags", nextTag+".lock")
	if err := os.MkdirAll(filepath.Dir(tagLock), 0o755); err != nil {
		t.Fatal(err)
	}

	out, err := runReleasePaused(t, repo, env, "patch", func() {
		if err := os.WriteFile(tagLock, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("concurrent user edit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "staged_user.txt"), []byte("user staged\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitOutput(t, repo, env, "add", "staged_user.txt")
	})
	if err == nil {
		t.Fatalf("expected release.sh to fail when %s.lock is held:\n%s", nextTag, out)
	}
	if got := gitOutput(t, repo, env, "rev-parse", "main"); got != orig {
		t.Fatalf("main advanced on tag lock failure: %s -> %s", orig, got)
	}
	if got := gitOutput(t, repo, env, "rev-parse", "HEAD"); got != orig {
		t.Fatalf("HEAD advanced on tag lock failure: %s -> %s", orig, got)
	}
	if got := readManifestVersion(t, repo); got != origVer {
		t.Fatalf("worktree mygo.json version = %q, want %q", got, origVer)
	}
	if got := readIndexManifestVersion(t, repo, env); got != origVer {
		t.Fatalf("index mygo.json version = %q, want %q", got, origVer)
	}
	if tags := gitOutput(t, repo, env, "tag", "--list"); tags != "" {
		t.Fatalf("unexpected tags after tag lock failure: %q", tags)
	}
	if data, err := os.ReadFile(oldPack); err != nil || string(data) != "previous release" {
		t.Fatalf("old darwin-arm64 bundle not preserved: data=%q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(oldPack), "current.txt")); !os.IsNotExist(err) {
		t.Fatalf("new bundle file should not exist after tag lock failure")
	}
	if data, err := os.ReadFile(linuxPack); err != nil || string(data) != "separate Linux build" {
		t.Fatalf("sibling linux bundle altered: data=%q err=%v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(repo, "app.txt")); err != nil || string(data) != "concurrent user edit\n" {
		t.Fatalf("concurrent unstaged edit lost: data=%q err=%v", data, err)
	}
	if got := gitOutput(t, repo, env, "show", ":staged_user.txt"); got != "user staged" {
		t.Fatalf("concurrent staged edit lost: %q", got)
	}
	for _, stale := range []string{filepath.Join(repo, ".git", "HEAD.lock"), filepath.Join(repo, ".git", "refs", "heads", "main.lock")} {
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Fatalf("stale lock file left behind: %s", stale)
		}
	}

	// Remove tag lock and clean user edits, then retry patch -> must release nextTag (not skip a version).
	if err := os.Remove(tagLock); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, env, "reset", "--quiet", "--hard", orig)
	if err := os.Remove(filepath.Join(repo, "staged_user.txt")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	retry := exec.Command("bash", "scripts/release.sh", "patch")
	retry.Dir = repo
	retry.Env = append(env, "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
	if out, err := retry.CombinedOutput(); err != nil {
		t.Fatalf("retry release.sh patch failed: %v\n%s", err, out)
	}
	if tags := gitOutput(t, repo, env, "tag", "--list"); tags != nextTag {
		t.Fatalf("tags after retry = %q, want %s", tags, nextTag)
	}
	if got := readManifestVersion(t, repo); got != nextVer {
		t.Fatalf("worktree version after retry = %q, want %s", got, nextVer)
	}
	if got := readIndexManifestVersion(t, repo, env); got != nextVer {
		t.Fatalf("index version after retry = %q, want %s", got, nextVer)
	}
	if got := gitOutput(t, repo, env, "rev-parse", nextTag+"^{commit}"); got != gitOutput(t, repo, env, "rev-parse", "main") {
		t.Fatalf("%s commit does not match main", nextTag)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(oldPack), "current.txt")); err != nil {
		t.Fatalf("new bundle missing after retry: %v", err)
	}
	if _, err := os.Stat(oldPack); !os.IsNotExist(err) {
		t.Fatalf("old bundle file previous.txt should have been replaced")
	}
	if data, err := os.ReadFile(linuxPack); err != nil || string(data) != "separate Linux build" {
		t.Fatalf("sibling linux bundle lost after retry: data=%q err=%v", data, err)
	}
}

func TestReleaseScriptTagSigningFailurePreservesAllStateAndConfigThenAllowsRetry(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	ignoreBuildDir(t, repo, env)
	orig := gitOutput(t, repo, env, "rev-parse", "HEAD")
	origVer := readManifestVersion(t, repo)

	oldPack := filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources", "previous.txt")
	if err := os.MkdirAll(filepath.Dir(oldPack), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPack, []byte("previous release"), 0o644); err != nil {
		t.Fatal(err)
	}

	missingKey := filepath.Join(t.TempDir(), "missing-signing-key")
	gitOutput(t, repo, env, "config", "gpg.format", "ssh")
	gitOutput(t, repo, env, "config", "tag.gpgSign", "true")
	gitOutput(t, repo, env, "config", "user.signingKey", missingKey)

	out, err := runReleasePaused(t, repo, env, "patch", func() {
		if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("user edit during signing fail\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	if err == nil {
		t.Fatalf("expected release.sh to fail when tag signing key is missing:\n%s", out)
	}
	if got := gitOutput(t, repo, env, "rev-parse", "main"); got != orig {
		t.Fatalf("main advanced on signing failure: %s -> %s", orig, got)
	}
	if got := readManifestVersion(t, repo); got != origVer {
		t.Fatalf("worktree version = %q, want %q", got, origVer)
	}
	if got := readIndexManifestVersion(t, repo, env); got != origVer {
		t.Fatalf("index version = %q, want %q", got, origVer)
	}
	if tags := gitOutput(t, repo, env, "tag", "--list"); tags != "" {
		t.Fatalf("unexpected tags after signing failure: %q", tags)
	}
	if data, err := os.ReadFile(oldPack); err != nil || string(data) != "previous release" {
		t.Fatalf("old bundle not preserved on signing failure: data=%q err=%v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(repo, "app.txt")); err != nil || string(data) != "user edit during signing fail\n" {
		t.Fatalf("concurrent edit lost on signing failure: data=%q err=%v", data, err)
	}
	if got := gitOutput(t, repo, env, "config", "--get", "tag.gpgSign"); got != "true" {
		t.Fatalf("tag.gpgSign altered: %q", got)
	}
	if got := gitOutput(t, repo, env, "config", "--get", "user.signingKey"); got != missingKey {
		t.Fatalf("user.signingKey altered: %q", got)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "TAG_EDITMSG")); !os.IsNotExist(err) {
		t.Fatalf("TAG_EDITMSG leaked into repository .git directory")
	}

	// Clean user edit, configure a real ephemeral SSH signing key if ssh-keygen is available, and retry patch.
	gitOutput(t, repo, env, "checkout", "--", "app.txt")
	signed := false
	if keygen, err := exec.LookPath("ssh-keygen"); err == nil {
		keyPath := filepath.Join(t.TempDir(), "release_test_ed25519")
		gen := exec.Command(keygen, "-t", "ed25519", "-N", "", "-q", "-f", keyPath)
		if out, err := gen.CombinedOutput(); err == nil {
			gitOutput(t, repo, env, "config", "user.signingKey", keyPath)
			signed = true
		} else {
			t.Logf("ssh-keygen failed (%v: %s); retrying unsigned", err, out)
		}
	}
	if !signed {
		gitOutput(t, repo, env, "config", "tag.gpgSign", "false")
	}

	_, nextTag := nextPatchVersion(t, repo)
	retry := exec.Command("bash", "scripts/release.sh", "patch")
	retry.Dir = repo
	retry.Env = append(env, "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
	if out, err := retry.CombinedOutput(); err != nil {
		t.Fatalf("retry release.sh patch failed: %v\n%s", err, out)
	}
	if tags := gitOutput(t, repo, env, "tag", "--list"); tags != nextTag {
		t.Fatalf("tags after retry = %q, want %s", tags, nextTag)
	}
	if signed {
		tagObj := gitOutput(t, repo, env, "cat-file", "-p", nextTag)
		if !strings.Contains(tagObj, "-----BEGIN SSH SIGNATURE-----") {
			t.Fatalf("expected SSH-signed tag object, got:\n%s", tagObj)
		}
	}
}

func runReleaseWithGitBoundaryGate(t *testing.T, repo string, env []string, matchExpr string, onBoundary func()) (out string, err error, hit bool) {
	t.Helper()
	realGit, lookErr := exec.LookPath("git")
	if lookErr != nil {
		t.Fatal(lookErr)
	}
	gateDir := t.TempDir()
	shimDir := filepath.Join(gateDir, "bin")
	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(shimDir, "git")
	shimSrc := `#!/usr/bin/env python3
import os, sys, time
from pathlib import Path
args = sys.argv[1:]
gate = Path(os.environ["FIXTURE_GATE_DIR"])
if ` + matchExpr + ` and not (gate / "triggered").exists():
    (gate / "triggered").touch()
    (gate / "ready").touch()
    for _ in range(1500):
        if (gate / "resume").exists():
            break
        time.sleep(0.01)
    else:
        sys.exit(97)
binary = os.environ["FIXTURE_REAL_GIT"]
os.execv(binary, [binary] + args)
`
	if err := os.WriteFile(shim, []byte(shimSrc), 0o755); err != nil {
		t.Fatal(err)
	}

	var pathVal string
	newEnv := make([]string, 0, len(env)+4)
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			pathVal = strings.TrimPrefix(kv, "PATH=")
			continue
		}
		newEnv = append(newEnv, kv)
	}
	newEnv = append(newEnv,
		"PATH="+shimDir+string(os.PathListSeparator)+pathVal,
		"FIXTURE_REAL_GIT="+realGit,
		"FIXTURE_GATE_DIR="+gateDir,
		"FIXTURE_BUILD_RC=0",
		"FIXTURE_EMIT_BUNDLE=1",
	)

	cmd := exec.Command("bash", "scripts/release.sh", "patch")
	cmd.Dir = repo
	cmd.Env = newEnv
	var buf strings.Builder
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(gateDir, "ready")); err == nil {
			hit = true
			break
		}
		select {
		case waitErr := <-done:
			return buf.String(), waitErr, false
		default:
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("timed out waiting for git publication boundary; output:\n%s", buf.String())
		}
		time.Sleep(10 * time.Millisecond)
	}

	if onBoundary != nil {
		onBoundary()
	}
	if err := os.WriteFile(filepath.Join(gateDir, "resume"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitErr := <-done
	return buf.String(), waitErr, hit
}

func TestReleaseScriptAtomicBoundaryRejectsLateBranchSwitchBeforeHeadLock(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	ignoreBuildDir(t, repo, env)
	orig := gitOutput(t, repo, env, "rev-parse", "HEAD")
	origVer := readManifestVersion(t, repo)
	gitOutput(t, repo, env, "branch", "other", orig)

	oldPack := filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources", "previous.txt")
	if err := os.MkdirAll(filepath.Dir(oldPack), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPack, []byte("previous release"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pause right BEFORE the authoritative HEAD symref-verify lock transaction starts.
	out, err, hit := runReleaseWithGitBoundaryGate(
		t, repo, env,
		`"update-ref" in args and "--no-deref" in args and "--stdin" in args`,
		func() {
			gitOutput(t, repo, env, "switch", "--quiet", "other")
		},
	)
	if !hit {
		t.Fatalf("did not hit head_tx update-ref boundary; output:\n%s", out)
	}
	if err == nil {
		t.Fatalf("expected release.sh to reject last-minute switch to other before HEAD lock:\n%s", out)
	}
	if got := gitOutput(t, repo, env, "symbolic-ref", "--short", "HEAD"); got != "other" {
		t.Fatalf("current branch = %q, want other", got)
	}
	if got := gitOutput(t, repo, env, "rev-parse", "main"); got != orig {
		t.Fatalf("main moved: %s -> %s", orig, got)
	}
	if got := gitOutput(t, repo, env, "rev-parse", "other"); got != orig {
		t.Fatalf("other moved: %s -> %s", orig, got)
	}
	if tags := gitOutput(t, repo, env, "tag", "--list"); tags != "" {
		t.Fatalf("unexpected tags after late branch switch: %q", tags)
	}
	if got := readManifestVersion(t, repo); got != origVer {
		t.Fatalf("worktree version = %q, want %q", got, origVer)
	}
	if got := readIndexManifestVersion(t, repo, env); got != origVer {
		t.Fatalf("index version = %q, want %q", got, origVer)
	}
	if data, err := os.ReadFile(oldPack); err != nil || string(data) != "previous release" {
		t.Fatalf("previous bundle altered: data=%q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(oldPack), "current.txt")); !os.IsNotExist(err) {
		t.Fatalf("new bundle file leaked after late branch switch")
	}
}

func TestReleaseScriptAtomicBoundaryBlocksConcurrentBranchSwitchDuringRefTx(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	ignoreBuildDir(t, repo, env)
	orig := gitOutput(t, repo, env, "rev-parse", "HEAD")
	nextVer, nextTag := nextPatchVersion(t, repo)
	gitOutput(t, repo, env, "branch", "other", orig)

	oldPack := filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources", "previous.txt")
	if err := os.MkdirAll(filepath.Dir(oldPack), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPack, []byte("previous release"), 0o644); err != nil {
		t.Fatal(err)
	}

	var switchErr error
	var switchOut []byte
	// Pause AFTER head_tx holds HEAD.lock, right BEFORE ref_tx updates main + tag.
	out, err, hit := runReleaseWithGitBoundaryGate(
		t, repo, env,
		`"update-ref" in args and "--stdin" in args and "--no-deref" not in args`,
		func() {
			cmd := exec.Command("git", "switch", "--quiet", "other")
			cmd.Dir = repo
			cmd.Env = env
			switchOut, switchErr = cmd.CombinedOutput()
		},
	)
	if !hit {
		t.Fatalf("did not hit ref_tx update-ref boundary; output:\n%s", out)
	}
	if switchErr == nil {
		t.Fatalf("expected concurrent git switch other to be blocked while HEAD.lock is held, succeeded:\n%s", switchOut)
	}
	if err != nil {
		t.Fatalf("expected release.sh to complete cleanly on main when switch was blocked: %v\n%s", err, out)
	}
	if got := gitOutput(t, repo, env, "symbolic-ref", "--short", "HEAD"); got != "main" {
		t.Fatalf("current branch = %q, want main", got)
	}
	if got := gitOutput(t, repo, env, "rev-parse", "other"); got != orig {
		t.Fatalf("other branch was modified: %s -> %s", orig, got)
	}
	mainHead := gitOutput(t, repo, env, "rev-parse", "main")
	if mainHead == orig {
		t.Fatalf("main did not advance to release commit")
	}
	if tagCommit := gitOutput(t, repo, env, "rev-parse", nextTag+"^{commit}"); tagCommit != mainHead {
		t.Fatalf("%s commit %s != main %s", nextTag, tagCommit, mainHead)
	}
	if got := readManifestVersion(t, repo); got != nextVer {
		t.Fatalf("worktree version = %q, want %s", got, nextVer)
	}
	if got := readIndexManifestVersion(t, repo, env); got != nextVer {
		t.Fatalf("index version = %q, want %s", got, nextVer)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(oldPack), "current.txt")); err != nil {
		t.Fatalf("new bundle missing: %v", err)
	}
	if _, err := os.Stat(oldPack); !os.IsNotExist(err) {
		t.Fatalf("old bundle file previous.txt was not replaced")
	}
}

func TestReleaseScriptReplacesBuiltTargetWhilePreservingSiblingPlatformsAndUserArtifacts(t *testing.T) {
	repo, env := setupReleaseFixtureRepo(t)
	ignoreBuildDir(t, repo, env)

	macRes := filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources")
	if err := os.MkdirAll(macRes, 0o755); err != nil {
		t.Fatal(err)
	}
	obsolete := filepath.Join(macRes, "obsolete.txt")
	if err := os.WriteFile(obsolete, []byte("old native package content"), 0o644); err != nil {
		t.Fatal(err)
	}

	linux := filepath.Join(repo, "build", "linux-amd64", "agent-desk-linux-amd64.tar.gz")
	if err := os.MkdirAll(filepath.Dir(linux), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(linux, []byte("separate Linux build"), 0o644); err != nil {
		t.Fatal(err)
	}

	intel := filepath.Join(repo, "build", "darwin-amd64", "agent-desk.app", "Contents", "Info.plist")
	if err := os.MkdirAll(filepath.Dir(intel), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(intel, []byte("separate Intel macOS build"), 0o644); err != nil {
		t.Fatal(err)
	}

	userNote := filepath.Join(repo, "build", "user-notes.txt")
	if err := os.WriteFile(userNote, []byte("standalone user artifact"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "scripts/release.sh", "patch")
	cmd.Dir = repo
	cmd.Env = append(env, "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("release.sh failed: %v\n%s", err, out)
	}

	if _, err := os.Stat(filepath.Join(macRes, "current.txt")); err != nil {
		t.Fatalf("expected new darwin-arm64 bundle file current.txt: %v", err)
	}
	if _, err := os.Stat(obsolete); !os.IsNotExist(err) {
		t.Fatalf("obsolete.txt should have been removed from replaced darwin-arm64 target")
	}
	if data, err := os.ReadFile(linux); err != nil || string(data) != "separate Linux build" {
		t.Fatalf("pre-existing Linux target lost or altered: data=%q err=%v", data, err)
	}
	if data, err := os.ReadFile(intel); err != nil || string(data) != "separate Intel macOS build" {
		t.Fatalf("pre-existing Intel macOS target lost or altered: data=%q err=%v", data, err)
	}
	if data, err := os.ReadFile(userNote); err != nil || string(data) != "standalone user artifact" {
		t.Fatalf("standalone user artifact in build/ lost or altered: data=%q err=%v", data, err)
	}

	entries, err := os.ReadDir(filepath.Join(repo, "build"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".release-") {
			t.Fatalf("temporary release staging/backup dir left behind in build/: %s", e.Name())
		}
	}
}

func setupReleaseFixtureRepoWithOpts(t *testing.T, branch, refFmt, objFmt string) (repo string, env []string) {
	t.Helper()
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeGo := filepath.Join(binDir, "go")
	script := `#!/bin/sh
case "$2/$3" in
  mygo/vet) exit 0;;
  mygo/build)
    if [ "${FIXTURE_EMIT_BUNDLE:-0}" = "1" ]; then
      mkdir -p build/darwin-arm64/agent-desk.app/Contents/Resources
      printf 'new package content' > build/darwin-arm64/agent-desk.app/Contents/Resources/current.txt
    fi
    exit "${FIXTURE_BUILD_RC:-0}"
    ;;
  *) exit 2;;
esac
`
	if err := os.WriteFile(fakeGo, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	repo = filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	env = buildFixtureEnv(binDir)
	initCmd := exec.Command("git", "init", "-q", "-b", branch, "--ref-format="+refFmt, "--object-format="+objFmt)
	initCmd.Dir = repo
	initCmd.Env = env
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Skipf("git init --ref-format=%s --object-format=%s unsupported: %v (%s)", refFmt, objFmt, err, strings.TrimSpace(string(out)))
	}
	for _, rel := range []string{"scripts/release.sh", "mygo.json", "internal/buildinfo/buildinfo.go", "CHANGELOG.md"} {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		dst := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("/build/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, env, "config", "user.name", "Test")
	gitOutput(t, repo, env, "config", "user.email", "test@example.invalid")
	gitOutput(t, repo, env, "config", "core.hooksPath", os.DevNull)
	gitOutput(t, repo, env, "add", ".")
	gitOutput(t, repo, env, "commit", "-qm", "Baseline")
	return repo, env
}

func TestReleaseScriptSupportsObjectAndRefFormats(t *testing.T) {
	cases := []struct {
		refFmt     string
		objFmt     string
		wantSHALen int
	}{
		{"files", "sha1", 40},
		{"files", "sha256", 64},
		{"reftable", "sha1", 40},
		{"reftable", "sha256", 64},
	}
	for _, tc := range cases {
		t.Run(tc.refFmt+"_"+tc.objFmt, func(t *testing.T) {
			repo, env := setupReleaseFixtureRepoWithOpts(t, "main", tc.refFmt, tc.objFmt)
			before := gitOutput(t, repo, env, "rev-parse", "HEAD")
			nextVer, nextTag := nextPatchVersion(t, repo)
			if len(before) != tc.wantSHALen {
				t.Fatalf("HEAD len = %d, want %d", len(before), tc.wantSHALen)
			}

			macRes := filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources")
			if err := os.MkdirAll(macRes, 0o755); err != nil {
				t.Fatal(err)
			}
			obsolete := filepath.Join(macRes, "obsolete.txt")
			if err := os.WriteFile(obsolete, []byte("old"), 0o644); err != nil {
				t.Fatal(err)
			}
			linux := filepath.Join(repo, "build", "linux-amd64", "agent-desk-linux-amd64.tar.gz")
			if err := os.MkdirAll(filepath.Dir(linux), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(linux, []byte("separate Linux build"), 0o644); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command("bash", "scripts/release.sh", "patch")
			cmd.Dir = repo
			cmd.Env = append(env, "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("release.sh failed on %s/%s: %v\n%s", tc.refFmt, tc.objFmt, err, out)
			}

			after := gitOutput(t, repo, env, "rev-parse", "HEAD")
			if after == before || len(after) != tc.wantSHALen {
				t.Fatalf("HEAD after release = %q (before %q)", after, before)
			}
			if tagCommit := gitOutput(t, repo, env, "rev-parse", "refs/tags/"+nextTag+"^{commit}"); tagCommit != after {
				t.Fatalf("%s commit %s != HEAD %s", nextTag, tagCommit, after)
			}
			if got := readManifestVersion(t, repo); got != nextVer {
				t.Fatalf("worktree version = %q, want %s", got, nextVer)
			}
			if got := readIndexManifestVersion(t, repo, env); got != nextVer {
				t.Fatalf("index version = %q, want %s", got, nextVer)
			}
			if _, err := os.Stat(filepath.Join(macRes, "current.txt")); err != nil {
				t.Fatalf("new bundle missing: %v", err)
			}
			if _, err := os.Stat(obsolete); !os.IsNotExist(err) {
				t.Fatalf("obsolete.txt was not removed")
			}
			if data, err := os.ReadFile(linux); err != nil || string(data) != "separate Linux build" {
				t.Fatalf("sibling linux bundle altered: data=%q err=%v", data, err)
			}
		})
	}
}

func TestReleaseScriptReftableAtomicBoundaryProtectsLateBranchSwitch(t *testing.T) {
	t.Run("switch_before_reftable_lock_aborts_cleanly", func(t *testing.T) {
		repo, env := setupReleaseFixtureRepoWithOpts(t, "main", "reftable", "sha256")
		orig := gitOutput(t, repo, env, "rev-parse", "HEAD")
		origVer := readManifestVersion(t, repo)
		gitOutput(t, repo, env, "branch", "other", orig)

		oldPack := filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources", "previous.txt")
		if err := os.MkdirAll(filepath.Dir(oldPack), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(oldPack, []byte("previous release"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Pause right BEFORE ref_tx acquires the reftable stack lock.
		out, err, hit := runReleaseWithGitBoundaryGate(
			t, repo, env,
			`"update-ref" in args and "--stdin" in args`,
			func() {
				gitOutput(t, repo, env, "switch", "--quiet", "other")
			},
		)
		if !hit {
			t.Fatalf("did not hit reftable update-ref boundary; output:\n%s", out)
		}
		if err == nil {
			t.Fatalf("expected reftable release to reject late switch to other:\n%s", out)
		}
		if got := gitOutput(t, repo, env, "symbolic-ref", "--short", "HEAD"); got != "other" {
			t.Fatalf("current branch = %q, want other", got)
		}
		if got := gitOutput(t, repo, env, "rev-parse", "main"); got != orig {
			t.Fatalf("main moved: %s -> %s", orig, got)
		}
		if got := gitOutput(t, repo, env, "rev-parse", "other"); got != orig {
			t.Fatalf("other moved: %s -> %s", orig, got)
		}
		if tags := gitOutput(t, repo, env, "tag", "--list"); tags != "" {
			t.Fatalf("unexpected tags after late switch: %q", tags)
		}
		if got := readManifestVersion(t, repo); got != origVer {
			t.Fatalf("worktree version = %q, want %q", got, origVer)
		}
		if got := readIndexManifestVersion(t, repo, env); got != origVer {
			t.Fatalf("index version = %q, want %q", got, origVer)
		}
		if data, err := os.ReadFile(oldPack); err != nil || string(data) != "previous release" {
			t.Fatalf("previous bundle altered: data=%q err=%v", data, err)
		}
	})

	t.Run("switch_during_reftable_lock_is_blocked", func(t *testing.T) {
		repo, env := setupReleaseFixtureRepoWithOpts(t, "main", "reftable", "sha256")
		orig := gitOutput(t, repo, env, "rev-parse", "HEAD")
		_, nextTag := nextPatchVersion(t, repo)
		gitOutput(t, repo, env, "branch", "other", orig)

		var switchErr error
		var switchOut []byte
		// Pause right BEFORE read-tree while ref_tx holds the reftable stack lock.
		out, err, hit := runReleaseWithGitBoundaryGate(
			t, repo, env,
			`"read-tree" in args and "-m" in args`,
			func() {
				cmd := exec.Command("git", "switch", "--quiet", "other")
				cmd.Dir = repo
				cmd.Env = env
				switchOut, switchErr = cmd.CombinedOutput()
			},
		)
		if !hit {
			t.Fatalf("did not hit read-tree boundary; output:\n%s", out)
		}
		if switchErr == nil {
			t.Fatalf("expected git switch other to be blocked while reftable lock is held, succeeded:\n%s", switchOut)
		}
		if err != nil {
			t.Fatalf("expected reftable release to complete cleanly on main: %v\n%s", err, out)
		}
		if got := gitOutput(t, repo, env, "symbolic-ref", "--short", "HEAD"); got != "main" {
			t.Fatalf("current branch = %q, want main", got)
		}
		if got := gitOutput(t, repo, env, "rev-parse", "other"); got != orig {
			t.Fatalf("other moved: %s -> %s", orig, got)
		}
		mainHead := gitOutput(t, repo, env, "rev-parse", "main")
		if mainHead == orig {
			t.Fatalf("main did not advance")
		}
		if got := gitOutput(t, repo, env, "rev-parse", "refs/tags/"+nextTag+"^{commit}"); got != mainHead {
			t.Fatalf("%s commit %s != main %s", nextTag, got, mainHead)
		}
	})
}

func TestReleaseScriptIncludeIfOnBranchTagSigning(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("ssh-keygen not available")
	}

	t.Run("signs_tag_when_onbranch_config_enables_ssh_signing", func(t *testing.T) {
		repo, env := setupReleaseFixtureRepoWithOpts(t, "release/stable", "files", "sha1")
		_, nextTag := nextPatchVersion(t, repo)
		cfgDir := t.TempDir()
		keyPath := filepath.Join(cfgDir, "release_key_ed25519")
		if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", "", "-f", keyPath).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v\n%s", err, out)
		}
		incCfg := filepath.Join(cfgDir, "release-branch-signing.config")
		gitOutput(t, repo, env, "config", "--file", incCfg, "gpg.format", "ssh")
		gitOutput(t, repo, env, "config", "--file", incCfg, "user.signingKey", keyPath)
		gitOutput(t, repo, env, "config", "--file", incCfg, "tag.gpgSign", "true")
		gitOutput(t, repo, env, "config", "--local", "includeIf.onbranch:release/*.path", incCfg)

		if got := gitOutput(t, repo, env, "config", "--get", "tag.gpgSign"); got != "true" {
			t.Fatalf("expected includeIf.onbranch to enable tag.gpgSign, got %q", got)
		}
		gitOutput(t, repo, env, "tag", "-a", "signing-control", "-m", "control signed tag")
		if ctrl := gitOutput(t, repo, env, "cat-file", "-p", "refs/tags/signing-control"); !strings.Contains(ctrl, "-----BEGIN SSH SIGNATURE-----") {
			t.Fatalf("expected signed control tag, got:\n%s", ctrl)
		}

		cmd := exec.Command("bash", "scripts/release.sh", "patch")
		cmd.Dir = repo
		cmd.Env = append(env, "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("release.sh failed on signed release/* branch: %v\n%s", err, out)
		}

		head := gitOutput(t, repo, env, "rev-parse", "HEAD")
		if got := gitOutput(t, repo, env, "rev-parse", "refs/tags/"+nextTag+"^{commit}"); got != head {
			t.Fatalf("%s commit %s != HEAD %s", nextTag, got, head)
		}
		tagObj := gitOutput(t, repo, env, "cat-file", "-p", "refs/tags/"+nextTag)
		if !strings.Contains(tagObj, "-----BEGIN SSH SIGNATURE-----") {
			t.Fatalf("expected SSH-signed %s tag under includeIf.onbranch:release/*, got:\n%s", nextTag, tagObj)
		}
	})

	t.Run("fails_explicitly_when_onbranch_signing_key_missing", func(t *testing.T) {
		repo, env := setupReleaseFixtureRepoWithOpts(t, "release/stable", "files", "sha1")
		orig := gitOutput(t, repo, env, "rev-parse", "HEAD")
		origVer := readManifestVersion(t, repo)

		oldPack := filepath.Join(repo, "build", "darwin-arm64", "agent-desk.app", "Contents", "Resources", "previous.txt")
		if err := os.MkdirAll(filepath.Dir(oldPack), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(oldPack, []byte("previous release"), 0o644); err != nil {
			t.Fatal(err)
		}

		cfgDir := t.TempDir()
		incCfg := filepath.Join(cfgDir, "broken-signing.config")
		gitOutput(t, repo, env, "config", "--file", incCfg, "gpg.format", "ssh")
		gitOutput(t, repo, env, "config", "--file", incCfg, "user.signingKey", filepath.Join(cfgDir, "missing-key"))
		gitOutput(t, repo, env, "config", "--file", incCfg, "tag.gpgSign", "true")
		gitOutput(t, repo, env, "config", "--local", "includeIf.onbranch:release/*.path", incCfg)

		cmd := exec.Command("bash", "scripts/release.sh", "patch")
		cmd.Dir = repo
		cmd.Env = append(env, "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("expected release.sh to fail when includeIf.onbranch signing key is missing:\n%s", out)
		}

		if got := gitOutput(t, repo, env, "rev-parse", "release/stable"); got != orig {
			t.Fatalf("release/stable moved on signing failure: %s -> %s", orig, got)
		}
		if tags := gitOutput(t, repo, env, "tag", "--list"); tags != "" {
			t.Fatalf("unexpected tags created on signing failure: %q", tags)
		}
		if got := readManifestVersion(t, repo); got != origVer {
			t.Fatalf("worktree version = %q, want %q", got, origVer)
		}
		if got := readIndexManifestVersion(t, repo, env); got != origVer {
			t.Fatalf("index version = %q, want %q", got, origVer)
		}
		if data, err := os.ReadFile(oldPack); err != nil || string(data) != "previous release" {
			t.Fatalf("previous bundle altered on signing failure: data=%q err=%v", data, err)
		}
	})
}

func TestReleaseScriptPushOptionUsesBareLocalRemote(t *testing.T) {
	setupWithBareOrigin := func(t *testing.T) (repo, remote string, env []string, before, nextVer, nextTag string) {
		t.Helper()
		repo, env = setupReleaseFixtureRepoWithOpts(t, "main", "files", "sha1")
		remote = filepath.Join(t.TempDir(), "origin.git")
		gitOutput(t, t.TempDir(), env, "init", "--bare", "-q", "-b", "main", remote)
		gitOutput(t, repo, env, "remote", "add", "origin", remote)
		gitOutput(t, repo, env, "push", "-q", "-u", "origin", "main")
		before = gitOutput(t, remote, env, "rev-parse", "refs/heads/main")
		nextVer, nextTag = nextPatchVersion(t, repo)
		return repo, remote, env, before, nextVer, nextTag
	}

	t.Run("default_does_not_push_to_origin", func(t *testing.T) {
		repo, remote, env, before, nextVer, nextTag := setupWithBareOrigin(t)
		cmd := exec.Command("bash", "scripts/release.sh", "patch")
		cmd.Dir = repo
		cmd.Env = append(env, "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("release.sh failed: %v\n%s", err, out)
		}
		if got := readManifestVersion(t, repo); got != nextVer {
			t.Fatalf("local version = %q, want %s", got, nextVer)
		}
		if got := gitOutput(t, repo, env, "tag", "--list", nextTag); got != nextTag {
			t.Fatalf("local tag %s missing", nextTag)
		}
		if got := gitOutput(t, remote, env, "rev-parse", "refs/heads/main"); got != before {
			t.Fatalf("remote main advanced without PUSH=1: %s -> %s", before, got)
		}
		if got := gitOutput(t, remote, env, "tag", "--list"); got != "" {
			t.Fatalf("remote tags created without PUSH=1: %q", got)
		}
	})

	t.Run("push_1_pushes_branch_and_tag_after_local_success", func(t *testing.T) {
		repo, remote, env, before, nextVer, nextTag := setupWithBareOrigin(t)
		cmd := exec.Command("bash", "scripts/release.sh", "patch")
		cmd.Dir = repo
		cmd.Env = append(env, "PUSH=1", "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("PUSH=1 release.sh failed: %v\n%s", err, out)
		}
		localHead := gitOutput(t, repo, env, "rev-parse", "HEAD")
		if localHead == before {
			t.Fatalf("local HEAD did not advance")
		}
		if got := readManifestVersion(t, repo); got != nextVer {
			t.Fatalf("local version = %q, want %s", got, nextVer)
		}
		if got := gitOutput(t, remote, env, "rev-parse", "refs/heads/main"); got != localHead {
			t.Fatalf("remote main = %s, want %s", got, localHead)
		}
		if got := gitOutput(t, remote, env, "tag", "--list", nextTag); got != nextTag {
			t.Fatalf("remote tag = %q, want %s", got, nextTag)
		}
		if got := gitOutput(t, remote, env, "rev-parse", "refs/tags/"+nextTag+"^{commit}"); got != localHead {
			t.Fatalf("remote tag %s commit = %s, want %s", nextTag, got, localHead)
		}
	})

	t.Run("push_1_does_not_push_when_local_release_fails", func(t *testing.T) {
		repo, remote, env, before, _, _ := setupWithBareOrigin(t)
		cmd := exec.Command("bash", "scripts/release.sh", "patch")
		cmd.Dir = repo
		cmd.Env = append(env, "PUSH=1", "FIXTURE_BUILD_RC=73", "FIXTURE_EMIT_BUNDLE=1")
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("expected build failure to fail release:\n%s", out)
		}
		if got := gitOutput(t, remote, env, "rev-parse", "refs/heads/main"); got != before {
			t.Fatalf("remote main advanced despite failed local release: %s -> %s", before, got)
		}
		if got := gitOutput(t, remote, env, "tag", "--list"); got != "" {
			t.Fatalf("remote tag created despite failed local release: %q", got)
		}
	})

	cloneColleague := func(t *testing.T, remote string, env []string) string {
		t.Helper()
		colleague := filepath.Join(t.TempDir(), "colleague")
		gitOutput(t, t.TempDir(), env, "clone", "--quiet", "--local", "--no-hardlinks", remote, colleague)
		gitOutput(t, colleague, env, "config", "user.name", "Colleague")
		gitOutput(t, colleague, env, "config", "user.email", "colleague@example.invalid")
		gitOutput(t, colleague, env, "config", "core.hooksPath", os.DevNull)
		return colleague
	}

	t.Run("push_1_rejects_atomically_when_remote_branch_is_ahead", func(t *testing.T) {
		repo, remote, env, _, _, nextTag := setupWithBareOrigin(t)
		colleague := cloneColleague(t, remote, env)
		if err := os.WriteFile(filepath.Join(colleague, "colleague.txt"), []byte("teammate change\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitOutput(t, colleague, env, "add", "colleague.txt")
		gitOutput(t, colleague, env, "commit", "-qm", "colleague update")
		gitOutput(t, colleague, env, "push", "-q", "origin", "main")
		beforeRefs := gitOutput(t, remote, env, "for-each-ref", "--format=%(refname) %(objectname)")

		cmd := exec.Command("bash", "scripts/release.sh", "patch")
		cmd.Dir = repo
		cmd.Env = append(env, "PUSH=1", "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("expected PUSH=1 to fail when remote main is ahead:\n%s", out)
		}
		afterRefs := gitOutput(t, remote, env, "for-each-ref", "--format=%(refname) %(objectname)")
		if afterRefs != beforeRefs {
			t.Fatalf("remote refs mutated on rejected branch push:\nbefore:\n%s\nafter:\n%s", beforeRefs, afterRefs)
		}
		// Local prepared commit and tag should stay intact for rebase/retry.
		if got := gitOutput(t, repo, env, "tag", "--list", nextTag); got != nextTag {
			t.Fatalf("local tag %s should remain prepared after remote rejection", nextTag)
		}
		if got := gitOutput(t, repo, env, "rev-parse", "refs/tags/"+nextTag+"^{commit}"); got != gitOutput(t, repo, env, "rev-parse", "HEAD") {
			t.Fatalf("local tag %s does not match local HEAD", nextTag)
		}
	})

	t.Run("push_1_rejects_atomically_when_remote_tag_is_taken", func(t *testing.T) {
		repo, remote, env, _, _, nextTag := setupWithBareOrigin(t)
		colleague := cloneColleague(t, remote, env)
		gitOutput(t, colleague, env, "tag", "-a", nextTag, "-m", "colleague tag")
		gitOutput(t, colleague, env, "push", "-q", "origin", "refs/tags/"+nextTag)
		beforeRefs := gitOutput(t, remote, env, "for-each-ref", "--format=%(refname) %(objectname)")

		cmd := exec.Command("bash", "scripts/release.sh", "patch")
		cmd.Dir = repo
		cmd.Env = append(env, "PUSH=1", "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("expected PUSH=1 to fail when remote tag %s already exists:\n%s", nextTag, out)
		}
		afterRefs := gitOutput(t, remote, env, "for-each-ref", "--format=%(refname) %(objectname)")
		if afterRefs != beforeRefs {
			t.Fatalf("remote refs mutated on rejected tag push:\nbefore:\n%s\nafter:\n%s", beforeRefs, afterRefs)
		}
		if got := gitOutput(t, repo, env, "tag", "--list", nextTag); got != nextTag {
			t.Fatalf("local tag %s should remain prepared after remote rejection", nextTag)
		}
	})

	t.Run("push_1_rejects_explicitly_when_remote_lacks_atomic_push", func(t *testing.T) {
		repo, remote, env, _, _, nextTag := setupWithBareOrigin(t)
		gitOutput(t, remote, env, "config", "receive.advertiseAtomic", "false")
		beforeRefs := gitOutput(t, remote, env, "for-each-ref", "--format=%(refname) %(objectname)")

		cmd := exec.Command("bash", "scripts/release.sh", "patch")
		cmd.Dir = repo
		cmd.Env = append(env, "PUSH=1", "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("expected PUSH=1 to fail when remote does not advertise atomic push:\n%s", out)
		}
		afterRefs := gitOutput(t, remote, env, "for-each-ref", "--format=%(refname) %(objectname)")
		if afterRefs != beforeRefs {
			t.Fatalf("remote refs mutated despite missing atomic support:\nbefore:\n%s\nafter:\n%s", beforeRefs, afterRefs)
		}
		if got := gitOutput(t, repo, env, "tag", "--list", nextTag); got != nextTag {
			t.Fatalf("local tag %s should remain prepared after remote rejection", nextTag)
		}
	})

	t.Run("push_1_detached_head_pushes_only_tag", func(t *testing.T) {
		repo, remote, env, before, _, nextTag := setupWithBareOrigin(t)
		gitOutput(t, repo, env, "checkout", "--quiet", "--detach", before)

		cmd := exec.Command("bash", "scripts/release.sh", "patch")
		cmd.Dir = repo
		cmd.Env = append(env, "PUSH=1", "FIXTURE_BUILD_RC=0", "FIXTURE_EMIT_BUNDLE=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("detached PUSH=1 release.sh failed: %v\n%s", err, out)
		}
		localHead := gitOutput(t, repo, env, "rev-parse", "HEAD")
		if got := gitOutput(t, remote, env, "rev-parse", "refs/heads/main"); got != before {
			t.Fatalf("remote main should remain at %s for detached release, got %s", before, got)
		}
		if got := gitOutput(t, remote, env, "rev-parse", "refs/tags/"+nextTag+"^{commit}"); got != localHead {
			t.Fatalf("remote tag %s commit = %s, want %s", nextTag, got, localHead)
		}
	})
}
