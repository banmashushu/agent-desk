#!/usr/bin/env bash
set -euo pipefail

# Local macOS build wrapper for Agent Desk.
# Automatically signs the built .app with your local fixed certificate
# (Developer ID Application, Apple Development, or self-signed "Agent Desk Local Sign")
# so macOS TCC preserves Accessibility & Screen Recording permissions across rebuilds.

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

BUILD_DMG=0
EXPLICIT_SIGN="${AGENT_DESK_SIGN_IDENTITY:-${MACOS_SIGN_IDENTITY:-}}"
EXTRA_ARGS=()

while [[ $# -gt 0 ]]; do
  case "$1" in
    --dmg)
      BUILD_DMG=1
      shift
      ;;
    --sign|--identity)
      EXPLICIT_SIGN="${2:-}"
      shift 2
      ;;
    -h|--help)
      cat <<'EOF'
Usage: scripts/build-macos.sh [--dmg] [--sign <identity|->] [extra mygo build flags...]

Builds build/darwin-arm64/agent-desk.app and signs it with a fixed certificate
if one is present in your keychain (run scripts/setup-local-sign.sh once to create one).
EOF
      exit 0
      ;;
    *)
      EXTRA_ARGS+=("$1")
      shift
      ;;
  esac
done

DETECT_ARGS=(--detect)
if [[ -n "$EXPLICIT_SIGN" ]]; then
  DETECT_ARGS+=(--identity "$EXPLICIT_SIGN")
fi
RESOLVED="$("$ROOT_DIR/scripts/macos-sign.sh" "${DETECT_ARGS[@]}")"
IFS=$'\t' read -r SIGN_HASH SIGN_NAME SIGN_KIND <<<"$RESOLVED"

MYGO_ARGS=(tool mygo build -platform darwin/arm64)
if [[ "$BUILD_DMG" -eq 0 ]]; then
  MYGO_ARGS+=(-skip-dmg)
fi

if [[ "$SIGN_KIND" == "developer-id" ]]; then
  # Developer ID Application works natively with mygo build's --options runtime --timestamp.
  echo "build-macos: using Developer ID \"$SIGN_NAME\""
  MYGO_ARGS+=(-sign "$SIGN_HASH")
  go "${MYGO_ARGS[@]}" ${EXTRA_ARGS[@]+"${EXTRA_ARGS[@]}"}
  exit 0
fi

# For ad-hoc, Apple Development, or self-signed certs:
# - When ad-hoc, let mygo build handle .app (and .dmg if requested) directly.
# - When Apple Development / self-signed, build .app first with -skip-dmg -sign -
#   (so mygo does not invoke Apple's timestamp server against a non-Developer-ID cert),
#   sign the .app with our fixed cert, and then package & sign the .dmg from the
#   already-signed .app so the bundle inside the DMG carries the fixed signature.
APP_PATH="$ROOT_DIR/build/darwin-arm64/agent-desk.app"

if [[ "$SIGN_KIND" == "adhoc" ]]; then
  MYGO_ARGS+=(-sign -)
  go "${MYGO_ARGS[@]}" ${EXTRA_ARGS[@]+"${EXTRA_ARGS[@]}"}
  echo ""
  echo "Tip: no fixed signing certificate found (using ad-hoc signature)."
  echo "     Run ./scripts/setup-local-sign.sh once to keep macOS Accessibility & Screen Recording permissions across rebuilds."
  exit 0
fi

go tool mygo build -platform darwin/arm64 -skip-dmg -sign - ${EXTRA_ARGS[@]+"${EXTRA_ARGS[@]}"}

if [[ "$BUILD_DMG" -eq 1 ]]; then
  "$ROOT_DIR/scripts/macos-sign.sh" --identity "$SIGN_HASH" "$APP_PATH"
  VERSION="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
  DMG_PATH="$ROOT_DIR/build/darwin-arm64/agent-desk-${VERSION}-arm64.dmg"
  STAGING="$(mktemp -d)"
  trap 'rm -rf "$STAGING"' EXIT
  cp -R "$APP_PATH" "$STAGING/"
  ln -s /Applications "$STAGING/Applications"
  rm -f "$DMG_PATH"
  hdiutil create -volname "Agent Desk" -srcfolder "$STAGING" -ov -format UDZO "$DMG_PATH"
  codesign --force --sign "$SIGN_HASH" --timestamp=none "$DMG_PATH"
  codesign --verify --verbose=2 "$DMG_PATH"
else
  "$ROOT_DIR/scripts/macos-sign.sh" --identity "$SIGN_HASH" "$APP_PATH"
fi
