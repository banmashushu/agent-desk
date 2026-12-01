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
rel = jobs['release-macos']
check_step = next(s for s in rel['steps'] if s['name'] == 'Check release tag')
verify_step = next(s for s in rel['steps'] if s['name'] == 'Check tag on GitHub')
publish_step = next(s for s in rel['steps'] if s['name'] == 'Publish GitHub Release')

results = []
def record(name, ok, detail=''):
    results.append((name, ok))
    print(('PASS ' if ok else 'FAIL ') + name + (': ' + detail if detail else ''))

# Static checks on the workflow text.
text = wf.read_text()
record('no workflow expression inside any run script',
       all('${{' not in s.get('run', '') for j in jobs.values() for s in j['steps']))
record('manual input reaches the script only via env', resolve_step['env'].get('INPUT_TAG') == '${{ inputs.tag }}')
record('top-level token read-only; write only on the release job',
       doc['permissions'] == {'contents': 'read'} and rel['permissions'] == {'contents': 'write'} and 'permissions' not in jobs['resolve'])
record('release job concurrency keyed by resolved tag, not github.ref',
       rel['concurrency']['group'] == 'release-${{ needs.resolve.outputs.tag }}' and rel['concurrency']['cancel-in-progress'] is False and 'concurrency' not in doc)
record('release job checks out the resolved commit', next(s for s in rel['steps'] if s['name'] == 'Checkout')['with']['ref'] == '${{ needs.resolve.outputs.commit }}')
record('gh release create/edit use --verify-tag', 'gh release edit "$RELEASE_TAG" --verify-tag' in publish_step['run'] and re.search(r'gh release create "\$RELEASE_TAG" dist/\* \\\n\s+--verify-tag', publish_step['run']) is not None)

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
    (d / 'scripts').mkdir(); (d / 'internal/buildinfo').mkdir(parents=True)
    shutil.copy(src / 'scripts/release-ci-tag.sh', d / 'scripts/')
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
record('manual v0.3.0 (annotated tag) selected and checked out', r.returncode == 0 and o.get('commit') == c030 and git(a, 'rev-parse', 'HEAD') == c030 and git(a, 'rev-parse', '--abbrev-ref', 'HEAD') == 'HEAD', f"exit={r.returncode} out={o} {r.stdout.strip()}{r.stderr.strip()}")
git(a, 'switch', '-q', 'main')

r, o = resolve(a, EVENT_NAME='workflow_dispatch', INPUT_TAG='v9.9.9')
record('manual v9.9.9 (branch only, app 0.3.0) rejected before build', r.returncode != 0 and not o and git(a, 'rev-parse', '--abbrev-ref', 'HEAD') == 'main', r.stderr.strip())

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
record('default selection = v0.3.0 (skips v0.4.0-rc.1 and version-notes)', r.returncode == 0 and o.get('tag') == 'v0.3.0' and o.get('commit') == c3 and git(b, 'rev-parse', 'HEAD') == c3, r.stdout.strip() + r.stderr.strip())

# Release job re-check with the resolved outputs.
rr, _ = run_step(b, check_step, dict(RELEASE_TAG='v0.3.0', RELEASE_COMMIT=c3))
record('release job re-check passes at resolved commit', rr.returncode == 0, rr.stdout.strip() + rr.stderr.strip())
rr, _ = run_step(b, check_step, dict(RELEASE_TAG='v0.3.0', RELEASE_COMMIT='0' * 40))
record('release job re-check refuses a tag that moved since resolve', rr.returncode != 0, rr.stderr.strip())

c31 = commit(b, '0.3.1', 'local only'); git(b, 'tag', 'v0.3.1')
r, o = resolve(b, EVENT_NAME='workflow_dispatch', INPUT_TAG='v0.3.1')
record('tag missing on origin rejected', r.returncode != 0 and 'not on remote' in r.stderr, r.stderr.strip())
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
(b / 'dist').mkdir(exist_ok=True); (b / 'dist/agent-desk-0.3.0-darwin-arm64.zip').write_text('x'); (b / 'release-notes.md').write_text('notes')
for view_exit, label in [('1', 'new release'), ('0', 'existing release')]:
    log.write_text('')
    p, _ = run_step(b, publish_step, dict(PATH=f"{fake}:{os.environ['PATH']}", GH_LOG=str(log), GH_VIEW_EXIT=view_exit, RELEASE_TAG='v0.3.0', GH_TOKEN='fake'))
    calls = log.read_text().splitlines()
    ok = p.returncode == 0 and all('--verify-tag' in c for c in calls if c.startswith(('release create', 'release edit'))) and any(c.startswith(('release create', 'release edit')) for c in calls)
    record(f'publish ({label}) calls gh with --verify-tag', ok, ' | '.join(calls))

print()
failed = [n for n, ok in results if not ok]
print(f'{len(results) - len(failed)}/{len(results)} passed; temp dir {root}')
sys.exit(1 if failed else 0)
