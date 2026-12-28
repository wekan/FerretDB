#!/bin/bash
# Called only by macOS release steps. Never publish an ad hoc fallback.
set -euo pipefail
: "${APPLE_CERTIFICATE_BASE64:?Missing signing certificate}" "${APPLE_CERTIFICATE_PASSWORD:?Missing certificate password}"
: "${APPLE_ID:?Missing Apple ID}" "${APPLE_TEAM_ID:?Missing Team ID}" "${APPLE_APP_SPECIFIC_PASSWORD:?Missing app-specific password}"
# Keep credentials out of child environments.
export -n APPLE_CERTIFICATE_BASE64 APPLE_CERTIFICATE_PASSWORD APPLE_ID APPLE_TEAM_ID APPLE_APP_SPECIFIC_PASSWORD
mkdir -p .tools/tmp
export TMPDIR="$PWD/.tools/tmp"
private="$(mktemp -d "$TMPDIR/mac-sign.XXXXXX")"
keychain="$private/sign.keychain-db"
cleanup() {
  if [ -f "$keychain" ]; then security delete-keychain "$keychain" || true; fi
  rm -rf "$private"
}
trap cleanup EXIT
password="$(openssl rand -hex 32)"
printf '%s' "$APPLE_CERTIFICATE_BASE64" | base64 -D > "$private/sign.p12"
security create-keychain -p "$password" "$keychain"
security unlock-keychain -p "$password" "$keychain"
security import "$private/sign.p12" -k "$keychain" -P "$APPLE_CERTIFICATE_PASSWORD" -T /usr/bin/codesign
rm "$private/sign.p12"
security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$password" "$keychain" >/dev/null
identity="$(security find-identity -v -p codesigning "$keychain" |
  awk -v team="($APPLE_TEAM_ID)" '/"Developer ID Application: / && index($0, team) {print $2}')"
[[ "$identity" =~ ^[[:xdigit:]]{40}$ ]] || { echo "::error::Expected one valid Developer ID Application identity for this team"; exit 1; }
sign=(codesign --force --keychain "$keychain" --sign "$identity" --timestamp)

asset="$1"
"${sign[@]}" --options runtime "$asset"
codesign --verify --strict "$asset"
security delete-keychain "$keychain"

# Apple accepts a ZIP for standalone tools. The ticket stays online.
submission="$private/binary.zip"
zip -qj "$submission" "$asset"
auth=(--apple-id "$APPLE_ID" --team-id "$APPLE_TEAM_ID" --password "$APPLE_APP_SPECIFIC_PASSWORD")
result="$private/submission.json"
rc=0
xcrun notarytool submit "$submission" "${auth[@]}" --wait --output-format json > "$result" || rc=$?
id="$(plutil -extract id raw "$result")"
echo "Apple submission $id"
if [ "$rc" != 0 ] || [ "$(plutil -extract status raw "$result")" != Accepted ]; then
  xcrun notarytool log "$id" "${auth[@]}"
  exit 1
fi
