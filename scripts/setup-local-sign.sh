#!/usr/bin/env bash
set -euo pipefail

# One-time setup: creates a 10-year self-signed macOS Code Signing certificate,
# imports it into your login keychain, trusts it for code signing, and exports
# an encrypted .p12 outside the repo so you can optionally upload the SAME
# certificate to GitHub Actions Secrets (MACOS_SIGN_P12_BASE64 & MACOS_SIGN_P12_PASSWORD).
#
# When both local builds and GitHub Release builds sign with this certificate,
# macOS TCC binds Accessibility & Screen Recording permissions to the certificate
# identity instead of the binary's CDHash, so updates never reset permissions.

CERT_NAME="${CERT_NAME:-Agent Desk Local Sign}"
OUT_DIR="${OUT_DIR:-$HOME/.config/agent-desk/signing}"
LOGIN_KEYCHAIN="$HOME/Library/Keychains/login.keychain-db"
FORCE=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --name)
      CERT_NAME="${2:-}"
      shift 2
      ;;
    --out-dir)
      OUT_DIR="${2:-}"
      shift 2
      ;;
    --force)
      FORCE=1
      shift
      ;;
    -h|--help)
      cat <<'EOF'
Usage: scripts/setup-local-sign.sh [--name "Agent Desk Local Sign"] [--out-dir ~/.config/agent-desk/signing] [--force]
EOF
      exit 0
      ;;
    *)
      echo "setup-local-sign: unknown option: $1" >&2
      exit 2
      ;;
  esac
done

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "setup-local-sign: this script is for macOS only." >&2
  exit 1
fi

if [[ "$FORCE" -eq 0 ]]; then
  if security find-identity -p codesigning "$LOGIN_KEYCHAIN" 2>/dev/null | grep -Fq "\"$CERT_NAME\""; then
    echo "Certificate \"$CERT_NAME\" already exists in $LOGIN_KEYCHAIN."
    echo "Run with --force to generate a new certificate, or build now with:"
    echo "  ./scripts/build-macos.sh"
    exit 0
  fi
fi

mkdir -p "$OUT_DIR"
chmod 700 "$OUT_DIR"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

P12_PASS="$(openssl rand -base64 24 | tr -d '/+=' | head -c 24)"
KEY_FILE="$TMP_DIR/cert.key"
CRT_FILE="$TMP_DIR/cert.crt"
CNF_FILE="$TMP_DIR/openssl.cnf"
P12_FILE="$OUT_DIR/agent-desk-sign.p12"
PASS_FILE="$OUT_DIR/agent-desk-sign.pass"
B64_FILE="$OUT_DIR/agent-desk-sign.p12.base64"

cat >"$CNF_FILE" <<EOF
[req]
distinguished_name = dn
x509_extensions = v3_codesign
prompt = no

[dn]
CN = $CERT_NAME
O = Agent Desk Local

[v3_codesign]
basicConstraints = critical, CA:false
keyUsage = critical, digitalSignature
extendedKeyUsage = critical, codeSigning
subjectKeyIdentifier = hash
EOF

echo "Generating 10-year self-signed Code Signing certificate: \"$CERT_NAME\"..."
openssl req -x509 -newkey rsa:2048 -nodes \
  -keyout "$KEY_FILE" \
  -out "$CRT_FILE" \
  -days 3650 \
  -sha256 \
  -config "$CNF_FILE" 2>/dev/null

# OpenSSL 3.x defaults to PBES2/AES-256 which older macOS security import rejects
# unless -legacy is passed; macOS built-in LibreSSL does not take -legacy.
PKCS12_EXTRA=()
if openssl version 2>/dev/null | grep -q '^OpenSSL 3\.'; then
  PKCS12_EXTRA=(-legacy)
fi

openssl pkcs12 -export ${PKCS12_EXTRA[@]+"${PKCS12_EXTRA[@]}"} \
  -inkey "$KEY_FILE" \
  -in "$CRT_FILE" \
  -name "$CERT_NAME" \
  -passout "pass:$P12_PASS" \
  -out "$P12_FILE"

chmod 600 "$P12_FILE"
printf '%s\n' "$P12_PASS" >"$PASS_FILE"
chmod 600 "$PASS_FILE"
base64 <"$P12_FILE" | tr -d '\n' >"$B64_FILE"
chmod 600 "$B64_FILE"

echo "Importing certificate into login keychain ($LOGIN_KEYCHAIN)..."
security import "$P12_FILE" \
  -k "$LOGIN_KEYCHAIN" \
  -P "$P12_PASS" \
  -T /usr/bin/codesign \
  -T /usr/bin/security

echo "Setting code-signing trust in user trust settings (macOS may prompt for your login password / Touch ID)..."
if ! security add-trusted-cert -r trustRoot -p codeSign -k "$LOGIN_KEYCHAIN" "$CRT_FILE"; then
  echo "Warning: could not automatically mark certificate as trusted." >&2
  echo "Open Keychain Access -> login -> \"$CERT_NAME\" -> Trust -> Code Signing: Always Trust." >&2
fi

echo ""
echo "Done! Local certificate installed:"
security find-identity -v -p codesigning "$LOGIN_KEYCHAIN" | grep -F "$CERT_NAME" || true
echo ""
echo "Backup files saved outside the repo (chmod 600):"
echo "  PKCS#12:  $P12_FILE"
echo "  Password: $PASS_FILE"
echo "  Base64:   $B64_FILE"
echo ""
echo "Next steps:"
echo "  1. Local build with stable signature:"
echo "       ./scripts/build-macos.sh"
echo "  2. (Optional) Use the EXACT SAME certificate in GitHub Actions so Release updates also keep permissions:"
echo "       gh secret set MACOS_SIGN_P12_BASE64 < \"$B64_FILE\""
echo "       gh secret set MACOS_SIGN_P12_PASSWORD < \"$PASS_FILE\""
echo "  3. After restarting into the newly signed app ONCE, re-grant Accessibility & Screen Recording."
echo "     Future rebuilds and releases signed with this certificate will keep those permissions."
