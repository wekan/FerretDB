#!/usr/bin/env bash
# Cross-build real binaries. A string search also sees the optional lookup names,
# so use the PE import table to catch accidental load-time dependencies.
set -euo pipefail
cd "$(dirname "$0")/.."
go telemetry off
work="$(mktemp -d "${TMPDIR:-/tmp}/windows-compat.XXXXXX")"
trap 'rm -rf "$work"' EXIT
cat > "$work/imports.go" <<'GO'
package main

import (
    "debug/pe"
    "fmt"
    "os"
    "strings"
)

func main() {
    f, err := pe.Open(os.Args[1])
    if err != nil { panic(err) }
    defer f.Close()
    symbols, err := f.ImportedSymbols()
    if err != nil { panic(err) }
    legacy := false
    for _, symbol := range symbols {
        name, _, _ := strings.Cut(symbol, ":")
        switch name {
        case "GetQueuedCompletionStatus":
            legacy = true
        case "GetQueuedCompletionStatusEx", "CreateWaitableTimerExW",
            "GetErrorMode", "WerGetFlags", "WerSetFlags", "RaiseFailFastException",
            "AddVectoredContinueHandler", "ProcessPrng":
            panic("unexpected mandatory import " + name)
        }
    }
    if !legacy { panic("missing GetQueuedCompletionStatus") }
    fmt.Println(os.Args[1], "passed Windows import checks")
}
GO
for arch in 386 amd64; do
  exe="$work/db-$arch.exe"
  GOOS=windows GOARCH="$arch" CGO_ENABLED=0 python3 build/ferretdb/windows-compat.py \
    -mod=readonly -trimpath -ldflags "-s -w" -tags ferretdb_no_postgresql,ferretdb_no_mysql \
    -o "$exe" ./cmd/ferretdb
  go run "$work/imports.go" "$exe"
done
