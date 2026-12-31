#!/bin/bash
# Exercise the release script without Apple credentials or a macOS keychain.
set -euo pipefail
script="$PWD/releases/sign-mac.sh"
work="$(mktemp -d "$TMPDIR/sign-test.XXXXXX")"
trap 'rm -rf "$work"' EXIT
cd "$work"
export PATH="$work:$PATH"
export APPLE_CERTIFICATE_BASE64=fixture APPLE_CERTIFICATE_PASSWORD=fixture
export APPLE_ID=fixture APPLE_TEAM_ID=TEAM APPLE_APP_SPECIFIC_PASSWORD=fixture
cat > mock <<'MOCK'
#!/bin/bash
set -eu
case "${0##*/}" in
  security)
    case "$1" in
      list-keychains)
        if [[ $# == 3 ]]; then
          printf '    "%s"\n' '/login path' '/other'
        else
          shift 4
          printf '%s\n' "$@" > list
        fi ;;
      create-keychain) touch "$4" ;;
      delete-keychain) rm "$2"; touch deleted ;;
      find-identity) printf '1) %040d "Developer ID Application: Test (TEAM)"\n' 1 ;;
    esac ;;
  codesign)
    if [[ "$1" == --force ]]; then
      printf '%s\n' "$3" '/login path' '/other' | cmp - list
      [[ "$2" == --keychain && "$4" == --sign && "$5" == "$(printf '%040d' 1)" ]]
      touch attempted
      [[ "$scenario" == success ]]
    fi ;;
  base64) cat ;;
  xcrun) touch submitted ;;
  plutil) echo Accepted ;;
esac
MOCK
chmod +x mock
for tool in security codesign base64 xcrun plutil; do ln -s mock "$tool"; done
touch binary
for scenario in failure success; do
  export scenario
  rc=0
  bash "$script" binary || rc=$?
  [[ -f attempted && -f deleted ]]
  printf '%s\n' '/login path' '/other' | cmp - list
  if [[ "$scenario" == failure ]]; then
    [[ "$rc" != 0 && ! -f submitted ]]
  else
    [[ "$rc" == 0 && -f submitted ]]
  fi
  rm attempted deleted list
done
