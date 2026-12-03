#!/usr/bin/env python3
"""Run auto-release-pr.yml's prepare step and release.yml's resolve step (as
written in the YAML) against a throwaway local bare origin and a stand-in
`gh`, to check that an owner-merged PR is tagged once, that the called
release resolves its tag although GitHub reports the caller's
pull_request_target event, and that rerunning the same PR's workflow reuses
that PR's tag and publishes only a release that is not complete yet.

Never contacts GitHub or the network and never runs Go: PATH is the stand-in
`gh` plus /usr/bin:/bin, every remote is a local bare repository, and the
git configuration is isolated. Needs git, bash, python3 and ruby (for YAML).

    python3 scripts/auto_release_probe.py
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

SRC = Path(__file__).resolve().parent.parent
WF = SRC / ".github/workflows"
results = []


def record(name, ok, detail=""):
    results.append(ok)
    print(("ok   " if ok else "FAIL ") + name + (f" ({detail})" if detail and not ok else ""))


def jobs(name):
    out = subprocess.check_output(
        ["/usr/bin/ruby", "-ryaml", "-rjson", "-e", 'print JSON.generate(YAML.load_file(ARGV[0]))', str(WF / name)],
        text=True)
    return json.loads(out)


auto = jobs("auto-release-pr.yml")
rel = jobs("release.yml")
bump = next(s["run"] for s in auto["jobs"]["prepare"]["steps"] if s.get("id") == "bump")
resolve = next(s["run"] for s in rel["jobs"]["resolve"]["steps"] if s.get("id") == "meta")

scratch = Path(tempfile.mkdtemp(prefix="auto-release-probe-"))
fakebin = scratch / "bin"
fakebin.mkdir()
state_file = scratch / "gh-state.json"
gh_log = scratch / "gh.log"
(fakebin / "gh").write_text(f"""#!/usr/bin/python3
import json, os, sys
from pathlib import Path
a = sys.argv[1:]
with open({str(gh_log)!r}, "a") as f:
    f.write(" ".join(a) + "\\n")
st = json.loads(Path({str(state_file)!r}).read_text())
if st.get("error"):
    print(st["error"], file=sys.stderr); sys.exit(1)
if a[:2] == ["release", "view"]:
    r = st["releases"].get(a[2])
    if r is None:
        print("release not found", file=sys.stderr); sys.exit(1)
    print(json.dumps({{"isDraft": r["draft"], "assets": [{{"name": n}} for n in r["assets"]]}})); sys.exit(0)
if a[:2] == ["release", "download"]:
    r = st["releases"].get(a[2])
    if r is None or "SHA256SUMS.txt" not in r["assets"]:
        print("no assets to download", file=sys.stderr); sys.exit(1)
    d = Path(a[a.index("--dir") + 1])
    d.mkdir(parents=True, exist_ok=True)
    (d / "SHA256SUMS.txt").write_text("".join(f"{{'0'*64}}  {{n}}\\n" for n in r["sums"]))
    sys.exit(0)
print("unexpected gh call: " + " ".join(a), file=sys.stderr); sys.exit(2)
""")
(fakebin / "gh").chmod(0o755)

ENV = {
    "PATH": f"{fakebin}:/usr/bin:/bin", "HOME": str(scratch / "home"), "LC_ALL": "C",
    "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1", "GIT_TERMINAL_PROMPT": "0",
    "GH_TOKEN": "fixture-not-a-token", "GH_REPO": "fixture/agent-desk",
}
(scratch / "home").mkdir()


def set_releases(releases, error=None):
    state_file.write_text(json.dumps({"releases": releases, "error": error}))


def git(cwd, *args):
    p = subprocess.run(["git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                        "-c", "core.hooksPath=/dev/null", *args], cwd=cwd, env=ENV, text=True, capture_output=True)
    if p.returncode:
        raise RuntimeError((args, p.stderr))
    return p.stdout.strip()


def step(cwd, script, extra):
    out = Path(tempfile.mktemp(dir=scratch, suffix=".out"))
    out.write_text("")
    p = subprocess.run(["/bin/bash", "-eo", "pipefail", "-c", script], cwd=cwd,
                       env=dict(ENV, GITHUB_OUTPUT=str(out), **extra), text=True, capture_output=True)
    outputs = dict(l.split("=", 1) for l in out.read_text().splitlines() if "=" in l)
    return p.returncode, outputs, (p.stdout + p.stderr).strip()


origin = scratch / "origin.git"
git(scratch, "init", "-q", "--bare", "-b", "main", str(origin))
dev = scratch / "dev"
git(scratch, "clone", "-q", str(origin), str(dev))
git(dev, "checkout", "-q", "-b", "main")
for f in ["mygo.json", "internal/buildinfo/buildinfo.go", "CHANGELOG.md"]:
    (dev / f).parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(SRC / f, dev / f)
git(dev, "add", ".")
git(dev, "commit", "-qm", "baseline")
version = json.loads((dev / "mygo.json").read_text())["version"]
git(dev, "tag", "-a", "v" + version, "-m", "existing release")
git(dev, "push", "-q", "-u", "origin", "main", "--tags")


def merge_pr(number, title):
    """Merges a PR branch into origin's main with a merge commit; returns its SHA."""
    git(dev, "pull", "-q", "--ff-only", "origin", "main")
    git(dev, "checkout", "-q", "-b", f"pr-{number}")
    (dev / f"pr-{number}.txt").write_text(title + "\n")
    git(dev, "add", f"pr-{number}.txt")
    git(dev, "commit", "-qm", title)
    git(dev, "checkout", "-q", "main")
    git(dev, "merge", "-q", "--no-ff", f"pr-{number}", "-m", f"Merge pull request #{number}")
    git(dev, "push", "-q", "origin", "main")
    return git(dev, "rev-parse", "HEAD")


n = [0]


def prepare(number, title, merge):
    """The prepare job: a fresh checkout of main with every tag."""
    n[0] += 1
    wc = scratch / f"prepare-{n[0]}"
    git(scratch, "clone", "-q", "--no-hardlinks", str(origin), str(wc))
    git(wc, "fetch", "-q", "--tags", "origin")
    return step(wc, bump, {"PR_NUMBER": str(number), "PR_TITLE": title, "PR_AUTHOR": "fixture", "PR_MERGE_SHA": merge})


def resolve_tag(event, tag, caller=None, ref_type="branch", ref_name="main"):
    """The release workflow's resolve job. A called run's checkout is made
    from the caller's event, before the caller pushed the tag; a dispatch or
    tag push checks out every tag."""
    n[0] += 1
    wc = scratch / f"resolve-{n[0]}"
    git(scratch, "clone", "-q", "--no-hardlinks", *(["--no-tags"] if caller is not None else []), str(origin), str(wc))
    extra = {"EVENT_NAME": event, "REF_TYPE": ref_type, "REF_NAME": ref_name, "INPUT_TAG": tag}
    if caller is not None:
        extra["CALLER"] = caller
    return step(wc, resolve, extra)


def origin_tags():
    return set(git(origin, "tag", "--list", "v*").split())


def complete(tag):
    v = tag[1:]
    names = [f"agent-desk-{v}-darwin-arm64.dmg", f"agent-desk-{v}-linux-amd64.tar.gz", f"agent-desk-setup-{v}-windows-amd64.exe"]
    return {"draft": False, "assets": names + ["SHA256SUMS.txt"], "sums": names}


# --- PR #10 merged by the owner: one bump, one tag, the release called. ---
set_releases({})
m10 = merge_pr(10, "Update documentation")
rc, o, log = prepare(10, "Update documentation", m10)
tag10 = o.get("tag", "")
record("first run tags the PR and asks for its release", rc == 0 and o.get("released") == "true" and tag10.startswith("v"), log)
body = git(origin, "cat-file", "tag", tag10) if tag10 else ""
record("the tag records the PR and its merge commit", f"Auto-Release-PR: 10" in body and f"Auto-Release-Merge: {m10}" in body, body)
record("caller passes the tag and caller input to release.yml",
       auto["jobs"]["release"]["with"] == {"tag": "${{ needs.prepare.outputs.tag }}", "caller": "auto-release"}
       and auto["jobs"]["release"]["if"] == "needs.prepare.outputs.released == 'true'")
record("release.yml declares the caller input for workflow_call",
       rel.get("on", rel.get("true", {}))["workflow_call"]["inputs"]["caller"]["required"] is True)

rc, o, log = resolve_tag("pull_request_target", tag10, caller="auto-release")
record("called release resolves the tag under the caller's pull_request_target event",
       rc == 0 and o.get("tag") == tag10 and o.get("commit") == git(origin, "rev-parse", f"refs/tags/{tag10}^{{commit}}"), log)
rc, o, log = resolve_tag("pull_request_target", tag10)
record("pull_request_target without the caller input is still refused", rc != 0 and "unexpected event" in log, log)
rc, o, log = resolve_tag("pull_request_target", tag10, caller="someone-else")
record("an unknown caller is refused", rc != 0 and "unknown caller" in log, log)
rc, o, log = resolve_tag("pull_request_target", "v9.9.9", caller="auto-release")
record("a called release of a tag not on origin is refused", rc != 0, log)
rc, o, log = resolve_tag("workflow_dispatch", tag10)
record("manual dispatch still resolves", rc == 0 and o.get("tag") == tag10, log)
rc, o, log = resolve_tag("push", "", ref_type="tag", ref_name=tag10)
record("tag push still resolves", rc == 0 and o.get("tag") == tag10, log)

# --- The release never got published: rerunning PR #10 reuses its tag. ---
before = (git(origin, "rev-parse", "main"), origin_tags())
rc, o, log = prepare(10, "Update documentation", m10)
record("rerun with no release reuses the PR's tag", rc == 0 and o.get("released") == "true" and o.get("tag") == tag10, log)
record("rerun neither bumps nor tags again", (git(origin, "rev-parse", "main"), origin_tags()) == before)

set_releases({tag10: {"draft": False, "assets": ["SHA256SUMS.txt"], "sums": ["agent-desk-x.dmg"]}})
rc, o, log = prepare(10, "Update documentation", m10)
record("rerun with an incomplete release publishes it again", rc == 0 and o.get("released") == "true" and o.get("tag") == tag10, log)
set_releases({tag10: dict(complete(tag10), draft=True)})
rc, o, log = prepare(10, "Update documentation", m10)
record("rerun with a draft release publishes it", rc == 0 and o.get("released") == "true", log)

# --- PR #11 merged later gets the next version; PR #10's rerun keeps its own. ---
set_releases({tag10: complete(tag10)})
rc, o, log = prepare(10, "Update documentation", m10)
record("rerun with a complete release skips publishing", rc == 0 and o.get("released") == "false", log)
m11 = merge_pr(11, "Fix a typo")
rc, o, log = prepare(11, "Fix a typo", m11)
tag11 = o.get("tag", "")
record("a later PR gets a newer version", rc == 0 and o.get("released") == "true" and tag11 not in ("", tag10), log)
set_releases({tag10: complete(tag10)})
before = (git(origin, "rev-parse", "main"), origin_tags())
rc, o, log = prepare(10, "Update documentation", m10)
record("PR #10's rerun does not pick PR #11's newer tag", rc == 0 and o.get("released") == "false" and o.get("tag", "") != tag11, log)
set_releases({})
rc, o, log = prepare(11, "Fix a typo", m11)
record("PR #11's rerun reuses its own tag", rc == 0 and o.get("tag") == tag11, log)
record("reruns leave origin as it was", (git(origin, "rev-parse", "main"), origin_tags()) == before)

# --- gh failing for another reason stops the job instead of guessing. ---
set_releases({}, error="HTTP 502: Bad gateway")
rc, o, log = prepare(10, "Update documentation", m10)
record("an unexpected gh failure stops the rerun", rc != 0 and "released" not in o, log)
set_releases({})

# --- A PR whose merge commit is not on main is refused. ---
rc, o, log = prepare(12, "Not merged", "0" * 40)
record("a merge commit missing from main is refused", rc != 0, log)

calls = gh_log.read_text().splitlines() if gh_log.exists() else []
record("prepare only reads releases (view/download), never creates or edits",
       all(c.split()[:2] in (["release", "view"], ["release", "download"]) for c in calls), "; ".join(calls))

shutil.rmtree(scratch, ignore_errors=True)
print(f"{sum(results)}/{len(results)} checks passed; local bare origin and stand-in gh only, no Go, no network")
sys.exit(0 if all(results) else 1)
