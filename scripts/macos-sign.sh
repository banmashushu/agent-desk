#!/usr/bin/env bash
set -euo pipefail

# Signs an Agent Desk macOS .app bundle (and optional .dmg) using a fixed
# signing identity so macOS TCC preserves Accessibility and Screen Recording
# permissions across rebuilds and updates.
#
# Supports:
#   - Apple Developer ID Application (hardened runtime + secure timestamp)
#   - Apple Development / Mac Developer (no timestamp server required)
#   - Self-signed Code Signing certificate (no timestamp server required)
#   - Ad-hoc fallback ("-") when no certificate is available

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEFAULT_ENTITLEMENTS="$ROOT_DIR/macos/entitlements.plist"

DETECT_ONLY=0
IDENTITY="${MACOS_SIGN_IDENTITY:-${AGENT_DESK_SIGN_IDENTITY:-}}"
KEYCHAIN=""
ENTITLEMENTS="$DEFAULT_ENTITLEMENTS"

usage() {
  cat <<'EOF'
Usage:
  scripts/macos-sign.sh --detect [--identity <id>] [--keychain <path>]
  scripts/macos-sign.sh [--identity <id>] [--keychain <path>] [--entitlements <plist>] <app-path> [<dmg-path>]
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --detect)
      DETECT_ONLY=1
      shift
      ;;
    --identity|--sign)
      IDENTITY="${2:-}"
      shift 2
      ;;
    --keychain)
      KEYCHAIN="${2:-}"
      shift 2
      ;;
    --entitlements)
      ENTITLEMENTS="${2:-}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    --)
      shift
      break
      ;;
    -*)
      echo "macos-sign: unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
    *)
      break
      ;;
  esac
done

list_identities() {
  local mode="$1" # "valid" or "all"
  local args=(find-identity -p codesigning)
  if [[ "$mode" == "valid" ]]; then
    args=(find-identity -v -p codesigning)
  fi
  if [[ -n "$KEYCHAIN" ]]; then
    args+=("$KEYCHAIN")
  fi
  security "${args[@]}" 2>/dev/null || true
}

classify_identity() {
  local name="$1"
  if [[ "$name" == "Developer ID Application:"* ]]; then
    echo "developer-id"
  elif [[ "$name" == "Apple Development:"* || "$name" == "Mac Developer:"* ]]; then
    echo "apple-dev"
  else
    echo "self-signed"
  fi
}

# Parse security find-identity lines:
#   1) 0123456789ABCDEF... "Certificate Common Name"
extract_first_match() {
  local lines="$1"
  local pattern="$2"
  local match
  match="$(printf '%s\n' "$lines" | grep -E "$pattern" | head -n 1 || true)"
  if [[ -z "$match" ]]; then
    return 1
  fi
  local hash name
  hash="$(printf '%s\n' "$match" | sed -E 's/^[[:space:]]*[0-9]+\)[[:space:]]+([0-9A-Fa-f]{40})[[:space:]]+"(.*)".*/\1/')"
  name="$(printf '%s\n' "$match" | sed -E 's/^[[:space:]]*[0-9]+\)[[:space:]]+([0-9A-Fa-f]{40})[[:space:]]+"(.*)".*/\2/')"
  if [[ -z "$hash" || -z "$name" ]]; then
    return 1
  fi
  printf '%s\t%s\t%s\n' "$hash" "$name" "$(classify_identity "$name")"
}

resolve_identity() {
  if [[ "$IDENTITY" == "-" ]]; then
    printf '%s\t%s\t%s\n' "-" "ad-hoc" "adhoc"
    return 0
  fi

  local valid_lines all_lines
  valid_lines="$(list_identities valid)"
  all_lines="$(list_identities all)"

  if [[ -n "$IDENTITY" ]]; then
    local escaped
    escaped="$(printf '%s' "$IDENTITY" | sed 's/[][\.^$*+?(){}|]/\\&/g')"
    if extract_first_match "$valid_lines" "(${escaped}|\"${escaped}\")"; then
      return 0
    fi
    if extract_first_match "$all_lines" "(${escaped}|\"${escaped}\")" >/dev/null; then
      echo "macos-sign: certificate \"$IDENTITY\" exists in keychain but is NOT trusted for Code Signing (CSSMERR_TP_NOT_TRUSTED)." >&2
      echo "macos-sign: open Keychain Access -> \"$IDENTITY\" -> Trust -> Code Signing: Always Trust, or run ./scripts/setup-local-sign.sh." >&2
      return 1
    fi
    echo "macos-sign: signing identity not found in keychain: $IDENTITY" >&2
    return 1
  fi

  # Auto-detect priority among VALID code-signing identities:
  #   1. Developer ID Application
  #   2. Apple Development / Mac Developer
  #   3. Agent Desk local self-signed cert
  #   4. If a specific keychain was passed, pick the first valid identity in it
  local line
  for pat in \
    '"Developer ID Application:' \
    '"(Apple Development|Mac Developer):' \
    '"[^"]*[Aa]gent[[:space:]_-]*[Dd]esk[^"]*"'; do
    if line="$(extract_first_match "$valid_lines" "$pat")"; then
      printf '%s\n' "$line"
      return 0
    fi
  done

  if [[ -n "$KEYCHAIN" ]]; then
    if line="$(extract_first_match "$valid_lines" '^[[:space:]]*[0-9]+\)[[:space:]]+[0-9A-Fa-f]{40}[[:space:]]+"')"; then
      printf '%s\n' "$line"
      return 0
    fi
  fi

  printf '%s\t%s\t%s\n' "-" "ad-hoc" "adhoc"
}

RESOLVED="$(resolve_identity)"
IFS=$'\t' read -r SIGN_HASH SIGN_NAME SIGN_KIND <<<"$RESOLVED"

if [[ "$DETECT_ONLY" -eq 1 ]]; then
  printf '%s\t%s\t%s\n' "$SIGN_HASH" "$SIGN_NAME" "$SIGN_KIND"
  exit 0
fi

APP_PATH="${1:-}"
DMG_PATH="${2:-}"

if [[ -z "$APP_PATH" || ! -d "$APP_PATH" ]]; then
  echo "macos-sign: app bundle not found: ${APP_PATH:-<missing>}" >&2
  usage >&2
  exit 2
fi

if [[ "$SIGN_KIND" == "adhoc" ]]; then
  echo "macos-sign: no fixed certificate found; keeping ad-hoc signature"
  codesign --force --deep --sign - "$APP_PATH"
  exit 0
fi

COMMON_ARGS=(--force --sign "$SIGN_HASH")
if [[ -n "$KEYCHAIN" ]]; then
  COMMON_ARGS+=(--keychain "$KEYCHAIN")
fi

case "$SIGN_KIND" in
  developer-id)
    APP_EXTRA_ARGS=(--options runtime --timestamp)
    NESTED_EXTRA_ARGS=(--options runtime --timestamp)
    DMG_EXTRA_ARGS=(--timestamp)
    ;;
  apple-dev|self-signed)
    # Self-signed and local dev certificates cannot use Apple's timestamp server.
    APP_EXTRA_ARGS=(--timestamp=none)
    NESTED_EXTRA_ARGS=(--timestamp=none)
    DMG_EXTRA_ARGS=(--timestamp=none)
    ;;
  *)
    echo "macos-sign: unexpected signing kind: $SIGN_KIND" >&2
    exit 1
    ;;
esac

echo "macos-sign: signing $APP_PATH with [$SIGN_KIND] \"$SIGN_NAME\" ($SIGN_HASH)"

# Sign nested libraries and frameworks first (inside-out) so strict verification
# and Hardened Runtime library validation succeed for libghostty-vt & Swift modules.
for dir in "$APP_PATH/Contents/Frameworks" "$APP_PATH/Contents/Resources"; do
  [[ -d "$dir" ]] || continue
  while IFS= read -r -d '' bin; do
    codesign "${COMMON_ARGS[@]}" "${NESTED_EXTRA_ARGS[@]}" "$bin"
  done < <(find "$dir" -maxdepth 2 -type f \( -name "*.dylib" -o -name "*.so" \) -print0)
done

APP_SIGN_ARGS=("${COMMON_ARGS[@]}" "${APP_EXTRA_ARGS[@]}")
if [[ -n "$ENTITLEMENTS" && -f "$ENTITLEMENTS" ]]; then
  APP_SIGN_ARGS+=(--entitlements "$ENTITLEMENTS")
fi
APP_SIGN_ARGS+=("$APP_PATH")

codesign "${APP_SIGN_ARGS[@]}"

codesign --verify --deep --strict --verbose=2 "$APP_PATH"

echo "macos-sign: signature summary:"
codesign -dv --verbose=2 "$APP_PATH" 2>&1 | grep -E '^(Identifier|Authority|TeamIdentifier|Signature|Info\.plist|Format)=' || true
codesign -dr - "$APP_PATH" 2>&1 | grep -E '^designated =>' || true

if [[ -n "$DMG_PATH" ]]; then
  if [[ ! -f "$DMG_PATH" ]]; then
    echo "macos-sign: dmg not found: $DMG_PATH" >&2
    exit 2
  fi
  echo "macos-sign: signing $DMG_PATH"
  codesign "${COMMON_ARGS[@]}" "${DMG_EXTRA_ARGS[@]}" "$DMG_PATH"
  codesign --verify --verbose=2 "$DMG_PATH"
fi
