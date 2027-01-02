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
    // A compatible import table alone still left both version pairs at
    // 10.0, so XP refused to load the executable before main.
    var majorOS, minorOS, majorSub, minorSub, want uint16
    switch h := f.OptionalHeader.(type) {
    case *pe.OptionalHeader32:
        if os.Args[2] != "386" || f.Machine != pe.IMAGE_FILE_MACHINE_I386 { panic("expected x86") }
        want = 1
        majorOS, minorOS = h.MajorOperatingSystemVersion, h.MinorOperatingSystemVersion
        majorSub, minorSub = h.MajorSubsystemVersion, h.MinorSubsystemVersion
    case *pe.OptionalHeader64:
        if os.Args[2] != "amd64" || f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 { panic("expected x64") }
        want = 2
        majorOS, minorOS = h.MajorOperatingSystemVersion, h.MinorOperatingSystemVersion
        majorSub, minorSub = h.MajorSubsystemVersion, h.MinorSubsystemVersion
    default:
        panic("missing PE optional header")
    }
    if majorOS != 5 || majorSub != 5 || minorOS != want || minorSub != want {
        panic(fmt.Sprintf("expected XP 5.%d, got OS %d.%d subsystem %d.%d", want, majorOS, minorOS, majorSub, minorSub))
    }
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
    fmt.Println(os.Args[1], "passed XP version and import checks")
}
GO
for arch in 386 amd64; do
  exe="$work/db-$arch.exe"
  GOOS=windows GOARCH="$arch" CGO_ENABLED=0 python3 build/ferretdb/windows-compat.py \
    -mod=readonly -trimpath -gcflags="modernc.org/libc=-l" -gcflags="internal/syscall/windows/registry=-l" -gcflags="net=-l" -ldflags "-w" -tags ferretdb_no_postgresql,ferretdb_no_mysql \
    -o "$exe" ./cmd/ferretdb
  go run "$work/imports.go" "$exe" "$arch"
  # SQLite resolves its timer at run time, so it never appears among
  # mandatory imports. Check the linked function with inlining disabled.
  go tool objdump -s '^modernc.org/libc.XGetTickCount64$' "$exe" > "$work/ticks"
  grep -Fq '(*LazyProc).Find(SB)' "$work/ticks"
  grep -Fq 'CALL modernc.org/libc.XGetTickCount(SB)' "$work/ticks"
  grep -Fq '(*LazyProc).Call(SB)' "$work/ticks"
  echo "$arch passed SQLite timer fallback checks"
  go tool objdump -s 'registry.Key.GetMUIStringValue$' "$exe" > "$work/zone"
  grep -Fq '(*LazyProc).Find(SB)' "$work/zone"
  grep -Fq 'registry.regLoadMUIString(SB)' "$work/zone"
  go tool objdump -s '^net.sysSocket$' "$exe" > "$work/socket"
  grep -Fq 'windows.Version(SB)' "$work/socket"
  grep -Fq 'syscall.SetHandleInformation(SB)' "$work/socket"
  echo "$arch passed registry and socket fallback checks"
done
