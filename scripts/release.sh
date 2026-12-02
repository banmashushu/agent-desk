#!/usr/bin/env bash
set -euo pipefail

# Usage:
#   ./scripts/release.sh patch      # 0.3.0 -> 0.3.1
#   ./scripts/release.sh minor      # 0.3.0 -> 0.4.0
#   ./scripts/release.sh major      # 0.3.0 -> 1.0.0
#   ./scripts/release.sh 0.4.0      # explicit version
#   PUSH=1 ./scripts/release.sh patch       # bump, tag, and push to trigger GitHub Release CI
#   SKIP_BUILD=1 ./scripts/release.sh patch

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

if [[ $# -lt 1 ]]; then
  echo "Usage: $0 <patch|minor|major|X.Y.Z>" >&2
  exit 1
fi

CURRENT="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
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
if git rev-parse "$TAG" >/dev/null 2>&1; then
  echo "Tag $TAG already exists." >&2
  exit 1
fi

echo "Releasing Agent Desk ${CURRENT} -> ${NEXT} (${TAG})"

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

go tool mygo vet .
git add mygo.json internal/buildinfo/buildinfo.go CHANGELOG.md
git commit -m "chore(release): ${TAG}"
git tag -a "$TAG" -m "Release ${TAG}"

if [[ "${SKIP_BUILD:-0}" != "1" ]]; then
  go tool mygo build -skip-dmg
fi

if [[ "${PUSH:-0}" == "1" ]]; then
  git push origin main --tags
  echo "Done! Tagged and pushed ${TAG} — GitHub Actions Release CI is now building DMG & publishing Release."
else
  echo "Done! Tagged ${TAG} and updated CHANGELOG.md."
  echo "Next: run 'git push origin main --tags' to trigger automatic macOS DMG & GitHub Release CI."
fi
