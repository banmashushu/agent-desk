# Usage: python3 -I scripts/release_ci_tag_probe.py .   (needs git, ruby, bash; local temp repos only)
"""Run release.yml's steps (as written in the YAML) against throwaway local
repos with a bare 'origin' and a fake gh. Benign refs only; nothing leaves
the temp dir."""
import json, os, re, shutil, subprocess, sys, tempfile
from pathlib import Path

src = Path(sys.argv[1]).resolve()
wf = src / '.github/workflows/release.yml'
doc = json.loads(subprocess.check_output(['ruby', '-ryaml', '-rjson', '-e',
    'print JSON.generate(YAML.load_file(ARGV[0]))', str(wf)], text=True))
jobs = doc['jobs']
resolve_step = next(s for s in jobs['resolve']['steps'] if s.get('id') == 'meta')
BUILDS = ['build-macos', 'build-linux', 'build-windows']
DOWNSTREAM = BUILDS + ['publish']
pub = jobs['publish']
def step(job, name):
    return next(s for s in jobs[job]['steps'] if s.get('name') == name)
check_step = step('build-macos', 'Check release tag')
verify_step = step('publish', 'Check tag on GitHub')
publish_step = step('publish', 'Publish GitHub Release')

results = []
def record(name, ok, detail=''):
    results.append((name, ok))
    print(('PASS ' if ok else 'FAIL ') + name + (': ' + detail if detail else ''))

# Static checks on the workflow text.
text = wf.read_text()
record('no workflow expression inside any run script',
       all('${{' not in s.get('run', '') for j in jobs.values() for s in j['steps']))
record('manual input reaches the script only via env', resolve_step['env'].get('INPUT_TAG') == '${{ inputs.tag }}')
record('top-level token read-only; write only on the publish job',
       doc['permissions'] == {'contents': 'read'} and pub['permissions'] == {'contents': 'write'}
       and all('permissions' not in jobs[j] for j in ['resolve'] + BUILDS))
record('every build and the publish: needs resolve, concurrency keyed by the resolved tag (not github.ref)',
       'concurrency' not in doc and all(
           'resolve' in ([jobs[j]['needs']] if isinstance(jobs[j]['needs'], str) else jobs[j]['needs'])
           and jobs[j]['concurrency']['group'] == 'release-${{ needs.resolve.outputs.tag }}-' + j.split('-')[-1]
           and jobs[j]['concurrency']['cancel-in-progress'] is False for j in DOWNSTREAM))
record('three builds and the publish check out the one resolved commit',
       all(step(j, 'Checkout')['with']['ref'] == '${{ needs.resolve.outputs.commit }}'
           and jobs[j]['env']['RELEASE_COMMIT'] == '${{ needs.resolve.outputs.commit }}' for j in DOWNSTREAM))
record('each of them runs the same Check release tag right after checkout (bash, also on Windows)',
       all([x.get('name') for x in jobs[j]['steps']][:2] == ['Checkout', 'Check release tag']
           and step(j, 'Check release tag')['run'] == check_step['run']
           and step(j, 'Check release tag').get('shell') == 'bash' for j in DOWNSTREAM))
record('publish waits for all three builds, then checks the remote tag before gh',
       sorted(pub['needs']) == sorted(['resolve'] + BUILDS)
       and [x.get('name') for x in pub['steps']].index('Check tag on GitHub') < [x.get('name') for x in pub['steps']].index('Publish GitHub Release'))
record('three platform builds and artifacts kept, one SHA256SUMS over all',
       [jobs[j]['runs-on'] for j in BUILDS] == ['macos-15', 'ubuntu-latest', 'windows-latest']
       and [next(x for x in jobs[j]['steps'] if x.get('uses', '').startswith('actions/upload-artifact'))['with']['name'] for j in BUILDS] == ['dist-macos', 'dist-linux', 'dist-windows']
       and next(x for x in pub['steps'] if x.get('uses', '').startswith('actions/download-artifact'))['with'].get('merge-multiple') is True
       and 'sha256sum' in step('publish', 'Generate SHA256SUMS.txt')['run'] and 'artifacts/*' in publish_step['run'])
record('steps run no repository script (logic comes from this workflow)', not any(re.search(r'\bscripts/', s.get('run', '')) for j in jobs.values() for s in j['steps']))

root = Path(tempfile.mkdtemp(prefix='release-probe-'))
base_env = dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM='1', GIT_TERMINAL_PROMPT='0',
                GIT_AUTHOR_NAME='Probe', GIT_AUTHOR_EMAIL='probe@example.invalid',
                GIT_COMMITTER_NAME='Probe', GIT_COMMITTER_EMAIL='probe@example.invalid')

def git(d, *a, check=True):
    r = subprocess.run(['git', '-c', 'core.hooksPath=/dev/null', '-c', 'commit.gpgsign=false', '-c', 'tag.gpgsign=false', *a],
                          cwd=d, env=base_env, check=False, capture_output=True, text=True)
    if check and r.returncode: raise SystemExit(f'git {a}: {r.stderr}')
    return r.stdout.strip()

def set_version(d, v):
    m = json.loads((d / 'mygo.json').read_text()); m['version'] = v
    (d / 'mygo.json').write_text(json.dumps(m, indent=2) + '\n')
    b = d / 'internal/buildinfo/buildinfo.go'
    b.write_text(re.sub(r'(?m)^const DefaultVersion = "[^"]*"$', f'const DefaultVersion = "{v}"', b.read_text()))

def fixture(name):
    d = root / name
    d.mkdir()
    bare = root / (name + '.git')
    git(root, 'init', '-q', '--bare', str(bare))
    git(d, 'init', '-q', '-b', 'main')
    (d / 'internal/buildinfo').mkdir(parents=True)
    shutil.copy(src / 'mygo.json', d / 'mygo.json')
    shutil.copy(src / 'internal/buildinfo/buildinfo.go', d / 'internal/buildinfo/')
    git(d, 'remote', 'add', 'origin', str(bare))
    return d

def commit(d, version, msg):
    set_version(d, version); git(d, 'add', '-A'); git(d, 'commit', '--allow-empty', '-qm', msg)
    return git(d, 'rev-parse', 'HEAD')

def run_step(d, step, env):
    out = d.parent / (d.name + '-gh-output')
    out.write_text('')
    e = dict(base_env, GITHUB_OUTPUT=str(out), **env)
    r = subprocess.run(['/bin/bash', '-e', '-c', step['run']], cwd=d, env=e, capture_output=True, text=True)
    outputs = dict(l.split('=', 1) for l in out.read_text().splitlines() if '=' in l)
    return r, outputs

def resolve(d, **env):
    return run_step(d, resolve_step, env)

def release_clone(d, commit):
    """A fresh runner for the release job: a clone of origin at the commit."""
    bare = d.parent / (d.name + '.git')
    r = d.parent / (d.name + '-release-' + commit[:7])
    if r.exists():
        shutil.rmtree(r)
    git(d.parent, 'clone', '-q', '--no-hardlinks', str(bare), str(r))
    git(r, '-c', 'advice.detachedHead=false', 'checkout', '-q', '--detach', commit)
    return r

# Fixture A: v0.2.0, v0.3.0 (app 0.3.0), prerelease v0.4.0-rc.1, a non-version
# tag, a branch named v9.9.9 still at app 0.3.0, and a tag v0.5.0 whose app
# version was never bumped.
a = fixture('a')
c020 = commit(a, '0.2.0', 'v0.2.0'); git(a, 'tag', 'v0.2.0')
c030 = commit(a, '0.3.0', 'v0.3.0'); git(a, 'tag', '-a', 'v0.3.0', '-m', 'v0.3.0')
crc = commit(a, '0.4.0-rc.1', 'rc'); git(a, 'tag', 'v0.4.0-rc.1')
git(a, 'tag', 'version-notes')
git(a, 'switch', '-qc', 'v9.9.9', c030)
(a / 'work.txt').write_text('a pending version on a branch\n'); git(a, 'add', 'work.txt'); git(a, 'commit', '-qm', 'unreleased')
git(a, 'switch', '-q', 'main')
cbad = commit(a, '0.4.0-rc.1', 'forgot to bump'); git(a, 'tag', 'v0.5.0')
git(a, 'push', '-q', 'origin', 'main', 'v9.9.9', '--tags')

r, o = resolve(a, EVENT_NAME='workflow_dispatch', INPUT_TAG='v0.3.0')
record('manual v0.3.0 (annotated tag) resolved to its commit', r.returncode == 0 and o.get('commit') == c030 and o.get('version') == '0.3.0', f"exit={r.returncode} out={o} {r.stdout.strip()}{r.stderr.strip()}")
rel = release_clone(a, c030)
rr, _ = run_step(rel, check_step, dict(RELEASE_TAG='v0.3.0', RELEASE_VERSION='0.3.0', RELEASE_COMMIT=c030))
record('release job on a fresh clone at v0.3.0 passes its check', rr.returncode == 0, rr.stdout.strip() + rr.stderr.strip())

r, o = resolve(a, EVENT_NAME='workflow_dispatch', INPUT_TAG='v9.9.9')
record('manual v9.9.9 (branch only, app 0.3.0) rejected before build', r.returncode != 0 and not o, r.stderr.strip())

r, o = resolve(a, EVENT_NAME='workflow_dispatch', INPUT_TAG='v0.5.0')
record('tag v0.5.0 whose app version is 0.4.0-rc.1 rejected', r.returncode != 0 and not o, r.stderr.strip())
git(a, 'switch', '-q', 'main')

for bad in ['0.3.0', 'v0.3', 'main', 'version-notes', 'v0.3.0 ', 'v01.3.0']:
    r, o = resolve(a, EVENT_NAME='workflow_dispatch', INPUT_TAG=bad)
    record(f'malformed manual input {bad!r} rejected', r.returncode != 0 and not o, r.stderr.strip())

r, o = resolve(a, EVENT_NAME='workflow_dispatch', INPUT_TAG='')
# v0.5.0 is the highest stable tag, so the default picks it and must refuse it.
record('default selection picks highest stable tag v0.5.0 and refuses its app version 0.4.0-rc.1', r.returncode != 0 and 'v0.5.0' in r.stderr and not o, r.stderr.strip())
git(a, 'switch', '-q', 'main')

r, o = resolve(a, EVENT_NAME='push', REF_TYPE='tag', REF_NAME='v0.4.0-rc.1')
record('push of prerelease tag v0.4.0-rc.1 accepted at its commit', r.returncode == 0 and o.get('commit') == crc and o.get('version') == '0.4.0-rc.1', r.stdout.strip() + r.stderr.strip())
git(a, 'switch', '-q', 'main')

r, o = resolve(a, EVENT_NAME='push', REF_TYPE='branch', REF_NAME='v9.9.9')
record('push of branch v9.9.9 rejected', r.returncode != 0 and not o, r.stderr.strip())

# Fixture B: default selection with a good latest stable tag; tag missing on
# remote; tag moved on remote.
b = fixture('b')
commit(b, '0.2.0', 'v0.2.0'); git(b, 'tag', 'v0.2.0')
c3 = commit(b, '0.3.0', 'v0.3.0'); git(b, 'tag', 'v0.3.0')
commit(b, '0.4.0-rc.1', 'rc'); git(b, 'tag', 'v0.4.0-rc.1'); git(b, 'tag', 'version-notes')
git(b, 'push', '-q', 'origin', 'main', '--tags')
r, o = resolve(b, EVENT_NAME='workflow_dispatch', INPUT_TAG='')
record('default selection = v0.3.0 (skips v0.4.0-rc.1 and version-notes)', r.returncode == 0 and o.get('tag') == 'v0.3.0' and o.get('commit') == c3, r.stdout.strip() + r.stderr.strip())

# Release job re-check with the resolved outputs, on its own clone.
rel = release_clone(b, c3)
rr, _ = run_step(rel, check_step, dict(RELEASE_TAG='v0.3.0', RELEASE_VERSION='0.3.0', RELEASE_COMMIT=c3))
record('release job re-check passes at resolved commit', rr.returncode == 0, rr.stdout.strip() + rr.stderr.strip())
rr, _ = run_step(rel, check_step, dict(RELEASE_TAG='v0.3.0', RELEASE_VERSION='0.3.0', RELEASE_COMMIT='0' * 40))
record('release job re-check refuses a commit other than the checkout', rr.returncode != 0, rr.stderr.strip())
rr, _ = run_step(rel, check_step, dict(RELEASE_TAG='v0.3.1', RELEASE_VERSION='0.3.1', RELEASE_COMMIT=c3))
record('release job re-check refuses a tag that does not name the checkout', rr.returncode != 0, rr.stderr.strip())

c31 = commit(b, '0.3.1', 'local only'); git(b, 'tag', 'v0.3.1')
r, o = resolve(b, EVENT_NAME='workflow_dispatch', INPUT_TAG='v0.3.1')
record('tag missing on origin rejected', r.returncode != 0 and 'not on origin' in r.stderr, r.stderr.strip())
git(b, 'switch', '-q', 'main')

# verify-remote before publishing.
git(b, 'checkout', '-q', '--detach', c3)
v, _ = run_step(b, verify_step, dict(RELEASE_TAG='v0.3.0', RELEASE_COMMIT=c3))
record('verify-remote passes when origin tag = built commit', v.returncode == 0, v.stdout.strip() + v.stderr.strip())
git(b, 'checkout', '-q', '--detach', c31)
v, _ = run_step(b, verify_step, dict(RELEASE_TAG='v0.3.1', RELEASE_COMMIT=c31))
record('verify-remote refuses a tag absent on origin (gh would create it)', v.returncode != 0, v.stderr.strip())
# Move v0.3.0 on origin to another commit.
git(b, 'push', '-q', '-f', 'origin', f'{c31}:refs/tags/v0.3.0')
git(b, 'checkout', '-q', '--detach', c3)
v, _ = run_step(b, verify_step, dict(RELEASE_TAG='v0.3.0', RELEASE_COMMIT=c3))
record('verify-remote refuses when origin tag names another commit', v.returncode != 0, v.stderr.strip())
r, o = resolve(b, EVENT_NAME='workflow_dispatch', INPUT_TAG='v0.3.0')
record('resolve refuses local/remote tag mismatch', r.returncode != 0 and 'locally but' in r.stderr, r.stderr.strip())

# Publish step with a fake gh: records arguments, never touches a network.
fake = root / 'bin'; fake.mkdir()
log = root / 'gh.log'
(fake / 'gh').write_text('#!/bin/bash\nprintf "%s\\n" "$*" >> "$GH_LOG"\nif [[ "$1 $2" == "release view" ]]; then exit "${GH_VIEW_EXIT:-1}"; fi\n')
(fake / 'gh').chmod(0o755)
(b / 'artifacts').mkdir(exist_ok=True); (b / 'artifacts/agent-desk-0.3.0-darwin-arm64.zip').write_text('x'); (b / 'release-notes.md').write_text('notes')
for tag, view_exit, label in [('v0.3.0', '1', 'new stable'), ('v0.3.0', '0', 'existing stable'), ('v0.4.0-rc.1', '1', 'new RC'), ('v0.4.0-rc.1', '0', 'existing RC')]:
    log.write_text('')
    p, _ = run_step(b, publish_step, dict(PATH=f"{fake}:{os.environ['PATH']}", GH_LOG=str(log), GH_VIEW_EXIT=view_exit, RELEASE_TAG=tag, GH_TOKEN='fake'))
    calls = log.read_text().splitlines()
    action = next((c for c in calls if c.startswith(('release create', 'release edit'))), '')
    rc = '-' in tag
    marks = ('--prerelease=true' in action and '--latest=false' in action) if rc else ('--prerelease=false' in action and '--latest' not in action)
    record(f'publish ({label} {tag}): --verify-tag and prerelease marks', p.returncode == 0 and '--verify-tag' in action and marks, ' | '.join(calls) + p.stderr)

# A stand-in for go in the macOS pre-release step: `go list` is the real
# one; `go test` lists the same packages with the real `go list` (the
# patterns must exist in the checkout; no test runs); `go tool` (MyGo vet)
# is skipped and logged. Offline: the module cache only.
realgo = shutil.which('go')
gobin = root / 'gobin'; gobin.mkdir()
(gobin / 'go').write_text(f"""#!/bin/bash
echo "go $*" >> "$GO_LOG"
case "$1" in
  tool) exit 0 ;;
  list) exec "{realgo}" "$@" ;;
  test) shift; pk=(); for a in "$@"; do [[ "$a" == -* ]] || pk+=("$a"); done
        exec "{realgo}" list "${{pk[@]}}" ;;
  *) echo "unexpected go $*" >&2; exit 2 ;;
esac
""")
(gobin / 'go').chmod(0o755)
vet_step = step('build-macos', 'Vet & pre-release tests')

def macos_tests(checkout):
    """Run the macOS pre-release step as written, with the stand-in go."""
    log = checkout.parent / (checkout.name + '-go.log')
    log.write_text('')
    r, _ = run_step(checkout, vet_step, dict(PATH=f"{gobin}:{os.environ['PATH']}", GO_LOG=str(log),
                                             GOFLAGS='-mod=readonly', GOPROXY='off',
                                             HOME=os.environ.get('HOME', ''), GOPATH=os.environ.get('GOPATH', ''),
                                             GOMODCACHE=subprocess.check_output([realgo, 'env', 'GOMODCACHE'], text=True).strip()))
    tested = next((l for l in log.read_text().splitlines() if l.startswith('go test')), '')
    return r, tested

# Real history: the workflow at this commit releases this repository's own
# tags. With no input it takes the highest stable tag there is, whichever
# that is when the probe runs; v0.3.0, asked for by name, predates the
# internal/desktop layout. Resolve runs on a clone at the workflow commit;
# the release job on a separate fresh clone at the tag's commit.
real_bare = root / 'real.git'
git(root, 'clone', '-q', '--bare', '--no-hardlinks', str(src), str(real_bare))
head = git(src, 'rev-parse', 'HEAD')
git(real_bare, 'update-ref', 'refs/heads/workflow-under-test', head)
STABLE = re.compile(r'^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')
def semver(t):
    return tuple(int(x) for x in STABLE.match(t).groups())
stable_tags = sorted((t for t in git(src, 'tag', '--list', 'v*').splitlines() if STABLE.match(t)), key=semver)
latest_stable = stable_tags[-1] if stable_tags else ''
record('real history has a stable tag to release by default', bool(latest_stable), ' '.join(stable_tags))

def tag_expect(tag):
    """What the tag's own commit holds: its commit, its app version from
    mygo.json and buildinfo, and where it keeps the app's package."""
    c = git(src, 'rev-parse', f'refs/tags/{tag}^{{commit}}')
    manifest = json.loads(git(src, 'show', f'{c}:mygo.json'))['version']
    bi = git(src, 'show', f'{c}:internal/buildinfo/buildinfo.go')
    m = re.search(r'(?m)^const DefaultVersion = "([^"]*)"$', bi)
    desktop = subprocess.run(['git', 'cat-file', '-e', f'{c}:internal/desktop'], cwd=src, env=base_env,
                             capture_output=True).returncode == 0
    return c, manifest, (m.group(1) if m else ''), desktop

for inp in ['v0.3.0', '']:
    want = inp or latest_stable
    if not want:
        continue
    want_commit, want_manifest, want_default, want_desktop = tag_expect(want)
    wfc = root / ('real-resolve-' + (inp or 'default'))
    git(root, 'clone', '-q', '--no-hardlinks', str(real_bare), str(wfc))
    git(wfc, '-c', 'advice.detachedHead=false', 'checkout', '-q', '--detach', head)
    r, o = resolve(wfc, EVENT_NAME='workflow_dispatch', REF_TYPE='branch', REF_NAME='main', INPUT_TAG=inp)
    ok = (r.returncode == 0 and o.get('tag') == want and o.get('commit') == want_commit
          and o.get('version') == want[1:] == want_manifest == want_default)
    rr = None
    macos_line = ''
    if ok:
        relc = root / ('real-release-' + (inp or 'default'))
        git(root, 'clone', '-q', '--no-hardlinks', str(real_bare), str(relc))
        git(relc, '-c', 'advice.detachedHead=false', 'checkout', '-q', '--detach', o['commit'])
        old_has_logic = (relc / 'scripts/release-ci-tag.sh').exists()
        env = dict(RELEASE_TAG=o['tag'], RELEASE_VERSION=o['version'], RELEASE_COMMIT=o['commit'])
        outs = []
        for j in DOWNSTREAM:
            jc = root / ('real-' + j + '-' + (inp or 'default'))
            git(root, 'clone', '-q', '--no-hardlinks', str(real_bare), str(jc))
            git(jc, '-c', 'advice.detachedHead=false', 'checkout', '-q', '--detach', step(j, 'Checkout')['with']['ref'].replace('${{ needs.resolve.outputs.commit }}', o['commit']))
            cr, _ = run_step(jc, step(j, 'Check release tag'), env)
            outs.append((j, cr.returncode, git(jc, 'rev-parse', 'HEAD')))
            if j == 'build-macos':
                mr, tested = macos_tests(jc)
                outs.append(('build-macos/pre-release package list', mr.returncode, ''))
                macos_line = tested
            if j == 'publish':
                vr, _ = run_step(jc, verify_step, env)
                outs.append(('publish/verify-remote', vr.returncode, ''))
        rr = cr
        ok = not old_has_logic and all(code == 0 for _, code, _ in outs) and all(h == o['commit'] for _, _, h in outs if h)
        rr.stdout = ' ; '.join(f'{j}={code}' for j, code, _ in outs) + ' ; macOS step ran: ' + macos_line
        if want_desktop:
            ok = ok and './internal/desktop/...' in macos_line and not macos_line.endswith(' .')
        else:
            ok = ok and './internal/desktop/' not in macos_line and macos_line.endswith(' .')
    layout = 'internal/desktop' if want_desktop else 'root package'
    record(f"real history: {inp or '(default)'} -> {want} resolved (commit {want_commit[:7]}, mygo.json and DefaultVersion {want_manifest}); Check release tag passes in 3 builds + publish on fresh clones; remote tag verified; macOS pre-release packages exist (go list, {layout}); not compiled or packaged", ok,
           (r.stdout + r.stderr).strip() + ' | ' + ((rr.stdout + rr.stderr).strip() if rr else ''))

# The new layout: the workflow's own commit keeps the app in internal/desktop.
headc = root / 'head-layout'
git(root, 'clone', '-q', '--no-hardlinks', str(real_bare), str(headc))
git(headc, '-c', 'advice.detachedHead=false', 'checkout', '-q', '--detach', head)
mr, tested = macos_tests(headc)
record('current layout: macOS pre-release packages exist (go list, internal/desktop); not compiled',
       mr.returncode == 0 and './internal/desktop/...' in tested and not tested.endswith(' .'), tested + mr.stderr.strip())

print()
failed = [n for n, ok in results if not ok]
print(f'{len(results) - len(failed)}/{len(results)} passed; temp dir {root}')
sys.exit(1 if failed else 0)
