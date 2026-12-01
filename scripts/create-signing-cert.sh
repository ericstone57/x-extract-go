#!/usr/bin/env bash
# create-signing-cert.sh — create a self-signed code-signing identity for
# local builds, in the login keychain. Usage: ./scripts/create-signing-cert.sh [name]
#
# macOS remembers privacy answers (e.g. access to ~/Downloads) per program.
# An unsigned or ad-hoc signed Go binary is a new program after every
# rebuild, so the question comes back after each `make dev`. Binaries signed
# with one stable identity keep the answer. `make build` signs with this
# identity when it exists (SIGN_IDENTITY in the Makefile).
#
# The certificate is only for this Mac: it is not trusted by anyone else and
# is not suitable for distributing binaries.
set -euo pipefail

NAME="${1:-x-extract local signing}"
KEYCHAIN="$HOME/Library/Keychains/login.keychain-db"

if [[ "$(uname)" != "Darwin" ]]; then
  echo "Error: this script is macOS-only." >&2
  exit 1
fi

if security find-certificate -c "$NAME" "$KEYCHAIN" >/dev/null 2>&1; then
  echo "A certificate named \"$NAME\" is already in the login keychain."
  exit 0
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

cat >"$tmp/openssl.cnf" <<EOF
[req]
distinguished_name = dn
x509_extensions = ext
prompt = no
[dn]
CN = $NAME
[ext]
basicConstraints = critical, CA:false
keyUsage = critical, digitalSignature
extendedKeyUsage = critical, codeSigning
EOF

# /usr/bin/openssl (LibreSSL) writes a PKCS#12 file that `security import`
# reads; newer OpenSSL defaults to ciphers it may reject.
/usr/bin/openssl req -x509 -newkey rsa:2048 -nodes -days 3650 \
  -config "$tmp/openssl.cnf" -keyout "$tmp/key.pem" -out "$tmp/cert.pem" 2>/dev/null

password="$(/usr/bin/openssl rand -hex 16)"
/usr/bin/openssl pkcs12 -export -name "$NAME" \
  -inkey "$tmp/key.pem" -in "$tmp/cert.pem" \
  -out "$tmp/identity.p12" -passout "pass:$password"

# -T lets codesign use the private key without asking each time.
security import "$tmp/identity.p12" -k "$KEYCHAIN" -P "$password" -T /usr/bin/codesign

echo "Created \"$NAME\" in the login keychain."
echo "Next: make dev, then click Allow once if macOS asks about the Downloads folder."
