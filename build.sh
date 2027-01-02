#!/usr/bin/env bash
#
# build.sh - interactive helper for FerretDB v1 (SQLite).
#
# Usage:
#   ./build.sh              # interactive menu
#   ./build.sh <command>    # run one action non-interactively, e.g.:
#   ./build.sh setup | git-pull | git-push
#   ./build.sh deps | build | run | goenv | unit | lint | docker | clean
#   ./build.sh build-enterprise-sql    # build with Oracle and SQL Server handlers
#   ./build.sh build-turso            # build the optional Turso Database handler
#   ./build.sh build-duckdb           # build the optional DuckDB handler (CGO)
#   ./build.sh build-sqlite            # SQLite-only build -> bin/ferretdb-sqlite
#   ./build.sh no-lfs                  # fail if anything is stored in Git LFS (also part of lint)
#   ./build.sh telemetry-check       # review source and run no-network behavior tests
#   ./build.sh dist                    # build all per-arch binaries (ferretdb-<arch> and
#                                      # ferretdb-sqlite-<arch>), sequential (default)
#   ./build.sh dist-seq                # build all per-arch binaries, one platform at a time
#   ./build.sh dist-par                # build all per-arch binaries, all platforms in parallel
#   ./build.sh release [version]       # trigger release-all.yml (per-arch binaries + GitHub Release)
#   ./build.sh release-ferretdb        # full release: rename Upcoming, tag + push, then run release-all.yml (-> docker.yml)
#   ./build.sh docker-release [version]# trigger docker.yml (multi-arch image to registries)
#   ./build.sh test                    # integration tests, parallel (default)
#   ./build.sh test-seq                # integration tests, sequential (one at a time)
#   ./build.sh test-par [N]            # integration tests, parallel with N workers
#   ./build.sh test-oracle [regex]    # Oracle live tests (FERRETDB_ORACLE_URL)
#   ./build.sh test-sqlserver [regex] # SQL Server live tests (FERRETDB_SQLSERVER_URL)
#   ./build.sh test-firebird [regex]  # Firebird live tests (FERRETDB_FIREBIRD_URL)
#   ./build.sh test-hana-sql [regex]  # HANA SQL live tests (FERRETDB_HANA_SQL_URL)
#   ./build.sh test-sqlstore-local     # Turso and DuckDB storage and wire tests
#   ./build.sh test-ibm-drivers        # opt-in Db2/Informix compatibility probes
#   ./build.sh test-one <Test> [seq|par]   # one integration test (default parallel)
#   ./build.sh test-proxy              # proxy TLS and wire translation tests
#   ./build.sh test-watch-images       # Compare required image filters on MongoDB 8 and 9 (Docker)
#   ./build.sh test-watch-replica      # MongoDB 8 and 9 watch revocation and failover (Docker)
#   ./build.sh test-meteor             # native Meteor change stream reconnect
#
#   ./build.sh test-db [backend [tag]]     # all databases, or one from test-db-list
#   ./build.sh test-db-list         # database menu choices
#   ./build.sh test-db-speed [backend] # short benchmark, ranked fastest first
#
# Test parallelism can also be set with TEST_PARALLEL=<N> (defaults to CPU count).
# It self-installs a local Go toolchain under ./.goroot if `go` is not found.

set -u
export GOTELEMETRY=off
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT"

GO_VERSION="1.27.5"
LOCAL_GOROOT="$ROOT/.goroot"
STATE_DIR="$ROOT/state"
SQLITE_TEST_DIR="$ROOT/tmp/sqlite-tests"
LISTEN_ADDR="${FERRETDB_LISTEN_ADDR:-127.0.0.1:27017}"

# ---- colours -------------------------------------------------------------
if [ -t 1 ]; then
  B="\033[1m"; G="\033[32m"; Y="\033[33m"; R="\033[31m"; N="\033[0m"
else
  B=""; G=""; Y=""; R=""; N=""
fi
info() { printf "${G}==>${N} %s\n" "$*"; }
warn() { printf "${Y}==>${N} %s\n" "$*"; }
err()  { printf "${R}==>${N} %s\n" "$*" >&2; }

# ---- Go toolchain --------------------------------------------------------
detect_go() {
  if [ -x "$LOCAL_GOROOT/bin/go" ]; then
    export GOROOT="$LOCAL_GOROOT"
    export PATH="$LOCAL_GOROOT/bin:$PATH"
  fi
  command -v go >/dev/null 2>&1
}

install_go() {
  local os arch
  case "$(uname -s)" in
    Linux)  os="linux" ;;
    Darwin) os="darwin" ;;
    *) err "Unsupported OS $(uname -s); install Go $GO_VERSION manually."; return 1 ;;
  esac
  case "$(uname -m)" in
    x86_64|amd64)  arch="amd64" ;;
    aarch64|arm64) arch="arm64" ;;
    *) err "Unsupported arch $(uname -m); install Go $GO_VERSION manually."; return 1 ;;
  esac
  local tarball="go${GO_VERSION}.${os}-${arch}.tar.gz"
  local url="https://go.dev/dl/${tarball}"
  info "Downloading $url ..."
  rm -rf "$LOCAL_GOROOT" "$ROOT/.go-dl.tgz"
  if command -v curl >/dev/null 2>&1; then
    curl -fSL --retry 3 -o "$ROOT/.go-dl.tgz" "$url" || { err "download failed"; return 1; }
  elif command -v wget >/dev/null 2>&1; then
    wget -O "$ROOT/.go-dl.tgz" "$url" || { err "download failed"; return 1; }
  else
    err "need curl or wget to download Go"; return 1
  fi
  mkdir -p "$LOCAL_GOROOT"
  tar -C "$ROOT" -xzf "$ROOT/.go-dl.tgz" || { err "extract failed"; return 1; }
  # the tarball extracts to ./go ; move it to ./.goroot
  rm -rf "$LOCAL_GOROOT"; mv "$ROOT/go" "$LOCAL_GOROOT"
  rm -f "$ROOT/.go-dl.tgz"
  export GOROOT="$LOCAL_GOROOT"
  export PATH="$LOCAL_GOROOT/bin:$PATH"
  info "Installed $(go version)"
}

ensure_go() {
  if ! detect_go; then
    warn "Go not found on PATH."
    printf "Install a local Go %s toolchain under ./.goroot ? [Y/n] " "$GO_VERSION"
    read -r ans
    case "${ans:-Y}" in
      [nN]*) err "Go is required. Aborting."; exit 1 ;;
      *) install_go || exit 1 ;;
    esac
  fi
  go_telemetry_off
}

# The Go toolchain's own telemetry defaults to "local": every go command writes
# counters under os.UserConfigDir()/go/telemetry. GOTELEMETRY=off in the
# environment does NOT change that - `go env GOTELEMETRY` still says "local" -
# because the mode is read only from the mode file there, which `go telemetry
# off` writes. So it is run here, before any other go command.
go_telemetry_off() {
  [ "$(go env GOTELEMETRY 2>/dev/null)" = "off" ] && return 0
  go telemetry off || { err "::error::Could not turn off Go toolchain telemetry."; return 1; }
}

go_env() {
  ensure_go || return 1
  # keep module graph writable so first build can resolve deps
  export GOFLAGS="${GOFLAGS:-} -mod=mod"
  export FERRETDB_TELEMETRY=disable
  # Put Go's build scratch dir ($WORK) on the same (large) disk as the repo
  # instead of the default $TMPDIR — /tmp is often a small tmpfs, and building
  # many targets in parallel (option 12) can otherwise fail with
  # "no space left on device". Kept under tmp/ (gitignored).
  export GOTMPDIR="${GOTMPDIR:-$ROOT/tmp/go}"
  mkdir -p "$GOTMPDIR"
}

# ---- actions -------------------------------------------------------------
act_goenv() {
  go_env
  info "GOROOT=$GOROOT"
  info "$(go version)"
  info "GOFLAGS=$GOFLAGS"
}

act_deps() {
  go_env
  info "Downloading root module dependencies ..."
  go mod download all || return 1
  if [ -f integration/go.mod ]; then
    info "Downloading integration module dependencies ..."
    ( cd integration && go mod download all )
  fi
  if [ -f tools/go.mod ]; then
    info "Downloading tools module dependencies ..."
    ( cd tools && go mod download all )
  fi
  info "Dependencies ready."
}

# Source review and behavior checks are mandatory for local and release builds.
# Fresh checkouts need generated version files before any Go test can start.
act_telemetry_check() {
  python3 "$ROOT/build/ferretdb/check-telemetry.py" --source "$ROOT" || return 1
  go_env || return 1
  info "Generating version info (build/version) ..."
  ( cd build/version && go run -mod=readonly generate.go ) || { err "gen-version failed"; return 1; }
  if [ -n "${FERRETDB_RELEASE_VERSION:-}" ]; then
    bash "$ROOT/build/ferretdb/validate-version.sh" "$FERRETDB_RELEASE_VERSION" || return 1
    printf '%s\n' "$FERRETDB_RELEASE_VERSION" > build/version/version.txt
  fi
  go test -mod=readonly -count=1 ./internal/util/telemetry || {
    err "::error::Telemetry behavior tests failed; refusing to build."
    return 1
  }
}

act_build() {
  act_telemetry_check || return 1
  info "Building FerretDB (portable handlers) -> bin/ferretdb ..."
  mkdir -p bin
  # Same build tag as the release build below, so a local binary answers the same
  # --handler values the released ones do.
  go build -mod=readonly -tags ferretdb_hana,ferretdb_enterprise_sql -o bin/ferretdb ./cmd/ferretdb || return 1
  python3 "$ROOT/build/ferretdb/check-telemetry.py" --kind ferretdb bin/ferretdb || { rm -f bin/ferretdb; return 1; }
  info "Built bin/ferretdb"
}

act_build_enterprise_sql() {
  act_telemetry_check || return 1
  info "Building FerretDB with Oracle and SQL Server -> bin/ferretdb-enterprise-sql ..."
  mkdir -p bin
  go build -mod=readonly -tags ferretdb_hana,ferretdb_enterprise_sql -o bin/ferretdb-enterprise-sql ./cmd/ferretdb || return 1
  python3 "$ROOT/build/ferretdb/check-telemetry.py" --kind ferretdb bin/ferretdb-enterprise-sql || {
    rm -f bin/ferretdb-enterprise-sql
    return 1
  }
  info "Built bin/ferretdb-enterprise-sql"
}

# Optional native engines are built separately from portable release binaries.
act_build_native_sql() {
  local name="$1" cgo="$2"
  act_telemetry_check || return 1
  mkdir -p bin
  CGO_ENABLED="$cgo" go build -mod=readonly -tags "ferretdb_hana,ferretdb_enterprise_sql,ferretdb_$name" \
    -o "bin/ferretdb-$name" ./cmd/ferretdb || return 1
  python3 "$ROOT/build/ferretdb/check-telemetry.py" --kind ferretdb "bin/ferretdb-$name"
}

# The SQLite-only binary the ferretdb-sqlite-<arch> release assets are: the
# same tags as FERRETDB_DIST_VARIANTS below.
act_build_sqlite() {
  act_telemetry_check || return 1
  info "Building FerretDB (sqlite handler only) -> bin/ferretdb-sqlite ..."
  mkdir -p bin
  go build -mod=readonly -tags ferretdb_no_postgresql,ferretdb_no_mysql -o bin/ferretdb-sqlite ./cmd/ferretdb || return 1
  python3 "$ROOT/build/ferretdb/check-telemetry.py" --kind ferretdb bin/ferretdb-sqlite || { rm -f bin/ferretdb-sqlite; return 1; }
  info "Built bin/ferretdb-sqlite"
}

act_run() {
  act_build || return 1
  mkdir -p "$STATE_DIR"
  info "Running FerretDB v1 with the SQLite backend."
  info "  listen: $LISTEN_ADDR   data: $STATE_DIR"
  info "  connect: mongodb://$LISTEN_ADDR/   (Ctrl-C to stop)"
  FERRETDB_HANDLER=sqlite \
  FERRETDB_SQLITE_URL="file:$STATE_DIR/" \
  FERRETDB_LISTEN_ADDR="$LISTEN_ADDR" \
  FERRETDB_TELEMETRY=disable \
    exec ./bin/ferretdb
}

# ---- per-arch binaries (cross-compile for every platform) ----------------
# Release arch name + GOOS + GOARCH + GOARM. .exe suffix is added only for
# Windows; every other platform's binary has no extension. Each target compiles
# to a single self-contained binary named ferretdb-<arch>[.exe]; these are the
# individual assets attached to the GitHub Release (no ferretdb.zip). Targets a
# platform can't compile (e.g. an arch modernc.org/sqlite has no port for) are
# skipped.
FERRETDB_DIST_TARGETS=(
  "amd64 linux amd64 "
  "arm64 linux arm64 "
  "armhf linux arm 7"
  # ARMv6, hard-float: Raspberry Pi 1 and Zero. GOARM=6 uses the VFPv2 the
  # hardware has; armel below is GOARM=5 and would RUN on these boards but in
  # software floating point, so it is not a substitute.
  "armv6 linux arm 6"
  "armel linux arm 5"
  "i386 linux 386 "
  "ppc64le linux ppc64le "
  "s390x linux s390x "
  "riscv64 linux riscv64 "
  "loong64 linux loong64 "
  "win64 windows amd64 "
  "win-arm64 windows arm64 "
  "win32 windows 386 "
  "mac-amd64 darwin amd64 "
  "mac-arm64 darwin arm64 "
  "freebsd-amd64 freebsd amd64 "
  "freebsd-i386 freebsd 386 "
  "freebsd-armel freebsd arm 5"
  "freebsd-armv6 freebsd arm 6"
  "freebsd-armv7 freebsd arm 7"
  "freebsd-arm64 freebsd arm64 "
  "netbsd-amd64 netbsd amd64 "
  "openbsd-amd64 openbsd amd64 "
  "openbsd-arm64 openbsd arm64 "
  "android-arm64 android arm64 "
)

# Every target is built twice, as two release assets:
#
#   ferretdb-<arch>[.exe]         every handler: sqlite, postgresql, mysql and
#                                 hana, oracle, sqlserver and firebird (-tags ferretdb_hana,ferretdb_enterprise_sql)
#   ferretdb-sqlite-<arch>[.exe]  ONLY the sqlite handler
#                                 (-tags ferretdb_no_postgresql,ferretdb_no_mysql,
#                                 no ferretdb_hana): no pgx, MySQL or go-hdb
#                                 driver in it, about 5 MB smaller, and its
#                                 --handler default is "sqlite"
#
# A client that only runs SQLite takes the second; one that needs PostgreSQL,
# MySQL, MariaDB or SAP HANA takes the first. Each line is
# "<asset prefix> <build tags>". The asset prefix minus "ferretdb" is what
# built.list records in front of the arch ("amd64", "sqlite-amd64"), so
# attach-finished.sh and release-all-missing.yml, which rebuild the asset name
# as ferretdb-<entry>, need no list of their own.
FERRETDB_DIST_VARIANTS=(
  "ferretdb ferretdb_hana,ferretdb_enterprise_sql"
  "ferretdb-sqlite ferretdb_no_postgresql,ferretdb_no_mysql"
)

# build_ferretdb_target <name> <goos> <goarch> <goarm> <out-dir> <report-dir>
# Builds every FERRETDB_DIST_VARIANTS asset of one target, one after the other.
# Returns non-zero when any of them failed its audit or could not be attached,
# after trying the others.
build_ferretdb_target() {
  local rc=0 v
  for v in "${FERRETDB_DIST_VARIANTS[@]}"; do
    build_ferretdb_variant "${v%% *}" "${v#* }" "$@" || rc=1
  done
  return "$rc"
}

# build_ferretdb_variant <asset-prefix> <tags> <name> <goos> <goarch> <goarm> <out-dir> <report-dir>
# Builds one asset; on success writes the (executable) binary as
# <out-dir>/<asset-prefix>-<name>[.exe] and records it in <report-dir>/built.list
# as <name> (ferretdb) or <variant>-<name> (ferretdb-<variant>), else skips and
# records it in <report-dir>/failed.list. Safe to run concurrently.
build_ferretdb_variant() {
  local prefix="$1" tags="$2" arch="$3" goos="$4" goarch="$5" goarm="$6" out="$7" rep="$8"
  local ext=""; [ "$goos" = windows ] && ext=".exe"
  # "amd64" for ferretdb-amd64, "sqlite-amd64" for ferretdb-sqlite-amd64.
  local name="${prefix#ferretdb}"; name="${name#-}"; name="${name:+$name-}$arch"
  mkdir -p "$out"
  # FERRETDB_DIST_SKIP_LIST names a file of asset names already on the release
  # (one per line). A target listed there is not rebuilt, which is how
  # release-all-missing.yml builds only the gap instead of all targets
  # platforms. Absent or empty => build everything, which is what an ordinary
  # release does.
  #
  # BOTH the binary and its .sha256sum have to be there. A binary whose checksum
  # upload failed is exactly the half-published state that workflow exists to
  # repair, and treating the binary alone as present would leave it that way.
  if [ -n "${FERRETDB_DIST_SKIP_LIST:-}" ] && [ -s "${FERRETDB_DIST_SKIP_LIST}" ] \
     && grep -qxF "ferretdb-$name$ext" "$FERRETDB_DIST_SKIP_LIST" \
     && grep -qxF "ferretdb-$name$ext.sha256sum" "$FERRETDB_DIST_SKIP_LIST"; then
    printf '%s\n' "$name" >> "$rep/have.list"
    info "  have    $name (already on the release)"
    return 0
  fi
  # -tags "$tags" from FERRETDB_DIST_VARIANTS. The full build has
  # The full binary enables HANA and the additional SQL drivers. All are
  # pure Go, so both variants cross-compile with CGO_ENABLED=0.
  # -ldflags "-s -w": no symbol table and no DWARF debug data. The binary was
  # 57.7 MB with them and 40.3 MB without (amd64), in every WeKan bundle, image
  # and snap. A panic still prints a full stack trace with function names: those
  # come from the runtime's own pclntab, which -s -w keeps. The version comes
  # from embedded files (build/version), not from linker flags.
  local -a compiler=(go build)
  if [ "$goos" = windows ] && { [ "$goarch" = 386 ] || [ "$goarch" = amd64 ]; }; then
    compiler=(python3 "$ROOT/build/ferretdb/windows-compat.py")
  fi
  if CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" GOARM="$goarm" \
       "${compiler[@]}" -mod=readonly -trimpath -ldflags "-s -w" -tags "$tags" -o "$out/ferretdb-$name$ext" ./cmd/ferretdb 2>"$rep/$name.log"; then
    if ! python3 "$ROOT/build/ferretdb/check-telemetry.py" --kind ferretdb "$out/ferretdb-$name$ext"; then
      printf '%s\n' "$name" >> "$rep/telemetry-failed.list"
      rm -f "$out/ferretdb-$name$ext"
      return 1
    fi
    chmod +x "$out/ferretdb-$name$ext"
    # Do not let either Linux uploader see a binary awaiting Apple signing.
    if [ "$goos" = darwin ] && [ -n "${MAC_SIGNING_DIR:-}" ]; then
      mkdir -p "$MAC_SIGNING_DIR" && mv "$out/ferretdb-$name$ext" "$MAC_SIGNING_DIR/" || {
        printf '%s\n' "$name" >> "$rep/publish-failed.list"
        return 1
      }
      return 0
    fi
    printf '%s\n' "$name" >> "$rep/built.list"
    info "  built   $name"
    # FERRETDB_DIST_PUBLISH names a command that attaches one finished binary to
    # the GitHub Release (build/ferretdb/publish-release-asset.sh in the release
    # workflows). It runs here, right after this binary compiled and passed its
    # telemetry audit, so each platform appears on the release as soon as it is
    # ready instead of after every other platform has been built. Unset => only
    # build, which is what a local `./build.sh dist` does.
    if [ -n "${FERRETDB_DIST_PUBLISH:-}" ]; then
      if "$FERRETDB_DIST_PUBLISH" "$out/ferretdb-$name$ext"; then
        info "  published $name"
      else
        printf '%s\n' "$name" >> "$rep/publish-failed.list"
        warn "  could not publish $name"
        return 1
      fi
    fi
  else
    printf '%s\n' "$name" >> "$rep/failed.list"
    warn "  skipped $name (does not compile) — see $rep/$name.log"
    tail -3 "$rep/$name.log" | sed 's/^/        /' >&2 || true
    rm -f "$out/ferretdb-$name$ext"
  fi
}

# act_dist <seq|par> — cross-compile FerretDB for all platforms into ./dist/ as
# individual, self-contained binaries named ferretdb-<arch>[.exe] (every
# handler) and ferretdb-sqlite-<arch>[.exe] (SQLite only), plus a README.md. No ferretdb.zip is produced: the GitHub Release attaches
# every binary separately, so each consumer downloads only the one binary for the
# platform it targets.
act_dist() {
  local mode="${1:-seq}"
  act_telemetry_check || return 1
  local fver; fver="$(cat build/version/version.txt 2>/dev/null || echo unknown)"
  info "FerretDB version: $fver"

  local out="$ROOT/dist"
  local rep="$ROOT/tmp/ferretdb-dist"
  rm -rf "$out" "$rep"; mkdir -p "$out" "$rep"
  : > "$rep/built.list"; : > "$rep/failed.list"; : > "$rep/have.list"

  # Prime the module + build cache once (resolve deps, compile shared std/deps)
  # so the parallel builds below don't all race downloading/compiling at once.
  info "Priming build cache (this resolves modules on first run) ..."
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=readonly -o /dev/null ./cmd/ferretdb 2>/dev/null || true

  if [ "$mode" = par ]; then
    info "Cross-compiling FerretDB for all platforms — PARALLEL ..."
    local pids=()
    for t in "${FERRETDB_DIST_TARGETS[@]}"; do
      # shellcheck disable=SC2086
      set -- $t
      build_ferretdb_target "$1" "$2" "$3" "${4:-}" "$out" "$rep" &
      pids+=($!)
    done
    wait "${pids[@]}" 2>/dev/null || true
  else
    info "Cross-compiling FerretDB for all platforms — SEQUENTIAL ..."
    for t in "${FERRETDB_DIST_TARGETS[@]}"; do
      # shellcheck disable=SC2086
      set -- $t
      build_ferretdb_target "$1" "$2" "$3" "${4:-}" "$out" "$rep"
    done
  fi

  # Child processes can fail in either matrix mode. Never swallow audit failures.
  if [ -s "$rep/telemetry-failed.list" ]; then
    err "::error::Telemetry audit failed for: $(tr '\n' ' ' < "$rep/telemetry-failed.list")"
    return 1
  fi
  # A binary that built but could not be attached is a release with a hole in
  # it. Keep building the rest (above), then fail so the run is not green.
  if [ -s "$rep/publish-failed.list" ]; then
    err "::error::Built but could not attach to the release: $(tr '\n' ' ' < "$rep/publish-failed.list")"
    return 1
  fi

  {
    echo "# FerretDB v1"
    echo
    echo "FerretDB v1 binaries compiled from this fork:"
    echo "https://github.com/wekan/FerretDB"
    echo
    echo "FerretDB is an open-source, MongoDB-compatible database. Each binary is a"
    echo "single self-contained MongoDB-compatible server; with the embedded pure-Go"
    echo "SQLite backend it needs no external database."
    echo
    echo "Version: $fver"
    echo
    echo "## Assets"
    echo
    echo "Each platform is a separate release asset (no ferretdb.zip), in two builds:"
    echo
    echo "    ferretdb-<arch>               every handler: sqlite, postgresql, mysql, hana"
    echo "    ferretdb-<arch>.exe           (Windows)"
    echo "    ferretdb-sqlite-<arch>        the sqlite handler only - smaller, and"
    echo "    ferretdb-sqlite-<arch>.exe    --handler defaults to sqlite (Windows)"
    echo
    echo "Every binary has a <name>.sha256sum beside it. Download only the one you"
    echo "need, e.g.:"
    echo
    echo "    curl -fSLO https://github.com/wekan/FerretDB/releases/latest/download/ferretdb-sqlite-amd64"
    echo
    echo "Included in this build: $(tr '\n' ' ' < "$rep/built.list")"
    echo
    echo "## Run"
    echo
    echo "    ferretdb-sqlite-<arch> --sqlite-url=file:./ferretdb-sqlite/ \\"
    echo "      --listen-addr=127.0.0.1:27017 --telemetry=disable"
    echo
    echo "The full ferretdb-<arch> needs --handler=sqlite for that (its default is"
    echo "postgresql), or --handler=postgresql|mysql|hana with that handler's URL."
    echo
    echo "Then point your MongoDB client at it: MONGO_URL=mongodb://127.0.0.1:27017/mydb"
    echo
    echo "Telemetry is disabled by the flag above (FerretDB also honors DO_NOT_TRACK=1)."
  } > "$out/README.md"

  info "Created per-arch binaries under $out/"
  info "Built:   $(tr '\n' ' ' < "$rep/built.list")"
  if [ -s "$rep/have.list" ]; then
    info "Have:    $(tr '\n' ' ' < "$rep/have.list") (already on the release, not rebuilt)"
  fi
  if [ -s "$rep/failed.list" ]; then
    warn "Skipped: $(tr '\n' ' ' < "$rep/failed.list")"
  fi
  echo
  ls -la "$out"
}

# number of parallel test workers; override with TEST_PARALLEL.
cpu_count() { nproc 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 4; }

# Integration tests use SQLite by default. Set TEST_POSTGRESQL_URL or TEST_MYSQL_URL to use a dedicated SQL server.
# Set TEST_EMBEDDED_BACKEND to turso or duckdb to use a temporary local database.
# -target-tls is REQUIRED (otherwise the client hits SCRAM auth with no
# credentials and the run hangs). Certs live in build/certs/.
#
# run_integration <runexpr> <mode>
#   mode: seq -> one test at a time  (-p 1 -parallel 1)
#         par -> concurrent          (-parallel N; N = TEST_PARALLEL or CPU count)
run_integration() {
  go_env
  local runexpr="${1:-}"
  local mode="${2:-par}"
  local backend=SQLite
  local args=(test -count=1 -timeout=600s -target-tls)
  if [ -n "${TEST_POSTGRESQL_URL:-}" ]; then
    backend=PostgreSQL
    args+=(-target-backend=ferretdb-postgresql -postgresql-url="$TEST_POSTGRESQL_URL")
  elif [ -n "${TEST_MYSQL_URL:-}" ]; then
    backend=MySQL
    args+=(-target-backend=ferretdb-mysql -mysql-url="$TEST_MYSQL_URL")
  elif [ -n "${TEST_EMBEDDED_BACKEND:-}" ]; then
    case "$TEST_EMBEDDED_BACKEND" in
      turso) backend=Turso ;;
      duckdb) backend=DuckDB ;;
      *) err "TEST_EMBEDDED_BACKEND must be turso or duckdb"; return 2 ;;
    esac
    args+=("-tags=ferretdb_enterprise_sql,ferretdb_$TEST_EMBEDDED_BACKEND"
      "-target-backend=ferretdb-$TEST_EMBEDDED_BACKEND")
  else
    rm -rf "$SQLITE_TEST_DIR"; mkdir -p "$SQLITE_TEST_DIR"
    args+=(-target-backend=ferretdb-sqlite -sqlite-url="file:../tmp/sqlite-tests/")
  fi
  local desc
  case "$mode" in
    seq)
      args+=(-p 1 -parallel 1)
      desc="sequential"
      ;;
    *)
      local n="${TEST_PARALLEL:-$(cpu_count)}"
      args+=(-parallel "$n")
      desc="parallel (${n} workers)"
      ;;
  esac
  if [ -n "$runexpr" ]; then
    args+=(-run "$runexpr" -v)
  fi
  info "Running integration tests ($backend, in-process, TLS, ${desc})${runexpr:+ matching '$runexpr'} ..."
  ( cd integration && go "${args[@]}" . )
}

act_test_proxy() {
  go_env || return 1
  go test -count=1 ./internal/bson ./internal/handler/proxy
}

# Write real SQLite files with the Unicode 15 tables, then open them with
# the current dependency. Keep the older release out of the production graph.
test_unicode_upgrade() (
  local work
  work="$(mktemp -d "$GOTMPDIR/ferretdb-unicode.XXXXXX")" || return 1
  trap 'rm -rf -- "$work"' EXIT
  export FERRETDB_UNICODE_TEST_DIR="$(cd "$work" && pwd -P)"
  cp go.mod "$work/old.mod" && cp go.sum "$work/old.sum" || return 1
  cat >> "$work/old.sum" <<'SUMS'
golang.org/x/text v0.25.0 h1:qVyWApTSYLk/drJRO5mDlNYskwQznZmkpV2c8q9zls4=
golang.org/x/text v0.25.0/go.mod h1:WEdwpYrmk1qmdHvhkSTNPm3app7v4rsT8F2UD6+VHIA=
SUMS
  go mod edit -modfile="$work/old.mod" -replace=golang.org/x/text=golang.org/x/text@v0.25.0 || return 1
  go test -mod=readonly -modfile="$work/old.mod" -count=1 -run '^TestUnicodeUpgradeWriter$' ./internal/backends/sqlite/metadata || return 1
  go test -count=1 -run '^TestUnicodeUpgradeReader$' ./internal/backends/sqlite/metadata
)

act_test() {
  act_test_proxy || return 1
  test_unicode_upgrade || return 1
  go test -count=1 -run '^Test(NumericEqualityAlternatives|PreparedAggregationLookup|Regex)' ./internal/types || return 1
  (cd "$ROOT/integration" && go test -count=1 -timeout=90s -target-tls -target-backend=ferretdb-sqlite \
    -sqlite-url="file:../tmp/?mode=memory" -run '^TestAggregateDeploymentChangeStream$' .) || return 1
  go test -count=1 -run '^Test(PrepareWhereClause|MultikeyWhere|MySQLVectorPrefilter|MariaDBVectorEncoding|HANAIndexUsage|HANADottedLookup|HANAVectorPrefilter|HANASearchRevision|BatchRollback|SQLiteSearchIndexPublication|SQLiteProfileAppendOrder|SQLiteProfileDecodeFields|CanceledInsertEncoding|UniqueConversionRestart|HANAHashVisibility|HANAHashVisibilityCatalog|HANATextIndexDefinition|HANATextIndexVisibility)$' ./internal/backends/sqlite ./internal/backends/postgresql ./internal/backends/mysql ./internal/backends/hana || return 1
  go test -count=1 -run '^TestCollectionValidationMetadata$' ./internal/backends/mysql/metadata || return 1
  go test -count=1 -run '^TestDelegatedLog$' ./internal/util/logging || return 1
  go test -count=1 -run '^Test(DecimalExclusions|IntegerExpressionRange|SparseElementMembership|SharedValidationCatalog|ProfileRecordOrder|SingleIDEquality|HashedDocumentCandidates|HashUnion|HashedKeyAccounting|ProfileLookupConjunction)$' ./internal/backends || return 1
  go test -count=1 -run '^Test(TimeSeriesBucketMemoryThreshold|TimeSeriesBucketCachePressure|LegacySecondaryUniqueUpgrade|CollationKeyUpgrade|CollectionValidationSettings|ChangeJournal|DatabaseChangeJournal|TransactionCollectionMutations|TransactionDurability|TransactionEmptyDatabase)' ./internal/backends/sqlite ./internal/backends/sqlite/metadata || return 1
  go test -count=1 -run '^TestByteLimitedBatchPreservesCheckpoint$' ./internal/clientconn/cursor || return 1
  go test -count=1 -run '^Test(TrialKeyCount|TransformedBoundsSpill|ConflictSorter)$' ./internal/backends/indexbounds || return 1
  go test -count=1 -run '^Test(FilterImplies|SortCollatedLeaves|ProfileFindKeys|ProfileFilter|ProfileExpressions|ProfileExpressionScopes|ProfileSystemVariables|ProfileRegex|RegexFilterCancellation|IndexUnionStore|RomanianSearchLanguage|ArabicIrishSearchLanguages|GreekSearchLanguage|ArmenianBasqueSearchLanguages|CatalanLithuanianSearchLanguages|IndicSearch|SlavicSearch|LatvianSearch|IndonesianSearch|GalicianSearch|SoraniSearch)' ./internal/handler/common || return 1
  (cd "$ROOT/integration" && go test -count=1 -timeout=90s ./oplog -target-tls -target-backend=ferretdb-sqlite \
    -sqlite-url="file:../../tmp/?mode=memory") || return 1
  (cd "$ROOT/integration" && go test -count=1 -timeout=90s -parallel=1 ./users -target-tls -target-backend=ferretdb-sqlite \
    -sqlite-url="file:../../tmp/?mode=memory") || return 1
  go test -count=1 -run '^Test(JournalTransaction|JournalTransactionChain|OplogBatchSize)$' ./internal/backends/decorators/oplog || return 1
  go test -count=1 -run '^Test(TransactionLifecycle|WriteSessionLifetime|DurableCommitCancellation)$' ./internal/handler/session || return 1
  go test -count=1 ./internal/handler/common/aggregations ./internal/handler/common/aggregations/operators/... || return 1
  go test -count=1 -run '^TestSelectQueryIndexedAndLegacy$' ./internal/backends/mysql || return 1
  go test -count=1 -run '^TestIndexScan(Baselines|Persistence)$' ./internal/backends/postgresql/metadata || return 1
  go test -count=1 -run '^Test(PrepareWhereClause|VectorCandidateStream|TransactionCommitOutcome)$' ./internal/backends/postgresql || return 1
  go test -count=1 -run '^Test(StagePreparationCancellation|CancelArrayExpressionsInPipeline|CancelMatchExpression)$' ./internal/handler/common/aggregations/stages || return 1
  go test -count=1 -run '^Test((GraphLookup|GraphLocale|Search|SearchDictionary|SearchMatch|SearchSynonym|Fusion|Branch|VectorSearch)Spill|SearchCJK|SearchBrazilianPersian|SearchThai|SearchUkrainian|SearchPhraseDistance|SearchFuzzyPositions|SearchSynonymDistance|SearchWildcardSpill|SearchASCIIFolding|SearchHTMLStrip|WindowCancellationWithinFrame|WindowCancellationNestedInput|WindowOperandResults)$' ./internal/handler/common/aggregations/stages || return 1
  go test -count=1 -run '^Test(DropAllRolesFromDatabase|CanceledWriteBatch|MutationCommandGateCancellationAndReadBypass|MutationGateReleasedAfterFailure|ValidationReplyBudget|MixedWriteReplySize|AuthenticationRestrictions|ReplicaCausalBarrier|SessionCausalCursorBudget|SessionCausalRead|TransactionCausalWait|ProfileSharedPrefixes|ProfileRetentionWriters|TransactionProfileBudget|TransactionCommitOutcome|CommandClusterTime|CursorAuthenticationDatabase|CurrentOperationsIsolation|DiagnosticConnectionLifecycle|ExplainReportCancellation|SearchIndexCatalogPersists)$' ./internal/handler || return 1
  if [ -n "${TEST_POSTGRESQL_URL:-}" ]; then
    (cd "$ROOT/integration" && go test -count=1 -timeout=90s ./oplog -target-tls -target-backend=ferretdb-postgresql \
      -postgresql-url="$TEST_POSTGRESQL_URL") || return 1
    (cd "$ROOT/integration" && go test -count=1 -timeout=5m -run '^Test(BSONEmbeddedNUL|QueryTextEmbeddedNUL|FindIndexBoundsUndefined|SparseUniqueIndexUndefined|CommandsHashedIndexUndefined|AggregateConvertCompositeString|UniqueSecondaryKeys|RenameCollectionDropTarget|AggregateOutReplace|LargeIDConcurrent|CollModIndexEvents|CollModUnique(Conversion|Keys|ConflictOrder|Writes|ReportLimit|OversizedFirstID|LargeOwners|Concurrent|Partial|PartialCompound|PartialConcurrent|MixedCollations|Collation|SparseCollation|PartialCollation|LocaleRange|CollationUnsupported)|QueryTextHiddenIndex|CollModIndexVisibility|Transaction(Replica)?WriteConcern|TransactionCommitRecovery|CustomDiagnosticRoles|OperationPrivileges|DatabaseProfiler|ProfilerTransactions|ProfilerFilters|ProfilerRetention|NonfiniteHashUnion|NumericIDHashUnion|RangeHashUnion|RepeatedSelectionOptions|PercentileOptions|PositionHashUnion|DottedHashUnion|MixedHashUnion|HashedIndexUnion|HashedArrayPaths|HashedLegacyPrefix|HashedDocumentEquality|CompoundHashBranchCandidates|ProfilerCompoundHash|FindLocaleCollation|CountDistinctLocaleCollation|GroupLocaleCollation|WindowLocaleCollation|ExpressionLocaleCollation|SetLocaleCollation|LookupLocaleCollation|GraphLocaleCollation|MixedLocaleCollation|ProjectionLocaleCollation|TailableLocaleCollation|RegexLocaleCollation|StringLocaleCollation|BucketLocaleCollation|SeriesLocaleCollation|AggregateVectorSimilarityOperands|AggregateFill(DottedPaths|PartitionKeys|ValueOnlyValidation)?|WindowOutputPaths|WindowRangeBounds|AggregateSetWindowFieldsRange|WindowBoundVariables|WindowDocumentBounds|WindowMinimumOffset|AggregateExprBSON|AggregateExprBSONSubtypeFolding|AggregateSummaryFolding|AggregateNumericOperandFolding|AggregateConcatFolding|AggregateSetOperandFolding|AggregateSetDifferenceOperands|BSONMissingComparisons|AggregateArrayToObjectPairs|AggregateSliceOperands|QuerySliceProjection|QuerySliceProjectionNested|QueryProjectionArrayDestinations|UpdatePipelineArrayDestinations|UpdatePipelineMissingParents|WindowCalculusFrames|WindowCovarianceFrames|WindowPercentileGrowth|WindowNumericInputs|WindowSelectionInputs|WindowRankTies|WindowExtrema|WindowAccumulatorInputs|AggregateMinMaxScaler|WindowFillInputs|WindowCalculusInputs|WindowStatisticsInputs|WindowCovarianceRounding|WindowShift|WindowPartitionKeys|CompoundLocaleCollation|AggregateCorrelatedCompoundSort|AggregateTopBottomAccumulator(s|EmptySort|Parsing)|AggregateArraySelection(DecimalGroupCount|Parsing|ConstantTiming|AccumulatorTiming|Accumulators)|AggregateExpr(EJSON|Hash)(Folding)?|ExpressionBSONFailures|ExpressionEncodingFailures|ProfileLocaleCollation|KeyLocaleCollation|SchemaLocaleCollation|PredicateLocaleCollation|SourceLocaleCollation|StreamLocaleCollation|JavaScriptLocaleCollation|OutputLocaleCollation|SearchLocaleCollation|FusionLocaleCollation|GeoLocaleCollation|VectorLocaleCollation|MembershipLocaleCollation|AutoLocaleCollation|BoundsLocaleCollation|HintLocaleCollation|ModifierLocaleCollation|UpdateLocaleCollation|DeleteLocaleCollation|ReadCommandsSimpleCollation|ProfilerSecondaryKeys|ProfilerSecondarySources|ProfilerMixedUnionKeys|ProfilerUnionPrefix|ProfilerUnionKeys|ProfilerPlans|ProfilerErrors|ProfilerCursorReads|AggregateVectorSearchHNSW|DatabaseAdminPrivileges|CatalogRolePrivileges|SessionListingPrivileges|TransactionMissingHistory|RetryableWriteSupersedesTransaction|TransactionValidation(Conflict)?|CollModIndexOptions|BSONSymbolConversion|BSONLegacyCompositeStrings|BSONScopeDisplay|BSONGroupKeys|GroupKeyEvaluation|MissingComputedFields|AggregateBucketAutoInputOrder|AggregateBucketSelectionCounts|AggregateBucketSelectionOrder|AggregateDecimalPowerExtremeRounding|AggregateDecimalInverseHyperbolic|AggregateDecimalArctangent|AggregateDecimalInverseCircular|AggregateDecimalCircular|AggregateDecimalMixedPrecision|AggregateSlidingTotals|WindowStdDev(Rolling|NonFinite|SingletonType|UnboundedNonFinite)|Aggregate(Expr|Decimal)StdDev|AggregateDecimalHyperbolicSineCosine|AggregateDecimalHyperbolicTangent|IndexUndefinedMembership|SortUndefinedAndEmptyArray|BSONUndefinedSeries|BSONSentinelRanges|AggregateChangeStream(PipelineDocumentDescription|Validation|RequiredImagesWithFilter)|CollectionValidation|SchemaFailureDetails|SchemaFailureOrder|RegexSymbolPredicates|NestedArrayElementMatch|QueryValidationDetails|QueryValidationSamples|DecimalLogNaN|ExpressionValidationDetails|ExpressionOperatorFailures|ExpressionCalendarFailures|ExpressionClockFailures|ExpressionConversionFailures|ExpressionOptionFailures|AggregateArraySelectionDecimalBounds|AggregateSubstringArguments|WriteExpressionValidation|WriteExpressionBatch|ReadExpressionValidation|QueryEvaluationExprErrors|ExpressionReferencePaths|AggregateProjectInput|ExpressionRangeBounds|ExpressionIndexBounds|ExpressionValueFailures|ExpressionBinaryFailures|ExpressionAutomaticClocks|ExpressionDateDigits|ExpressionCompactTimestamps|ExpressionJoinedTimestamps|FindPostgreSQLSparseIndex|AggregateLookupLeadingIDMatch|AggregateLookupNumberBatch|AggregateLookupExprRangeTypes|AggregateLookupExprRange|AggregateLookupRange|AggregateLookupDottedCandidates|AggregateLookupKeyBatch|FindCompositeBounds|AggregateGeoNearPartialIndexNonNumericBounds|FindSparseNumericElement|FindExistsOperands|ExpressionOrdinalDates|ExpressionISOWeekFailures|ExpressionCompactCalendarTokens|AggregateSearchPhrase|AggregateSearchWildcardPaths|AggregateSynonymSlop|AggregateFuzzyLemmaPositions|AggregateSynonymLemmaPositions|AggregateLocalTextSearchLanguages|ValidationBatchDetails|CollModIndexValidation|JSONSchemaSetEquality|JSONSchemaNumeric|JSONSchemaPredicate|UserCustomData|InterruptSessionRead|InterruptSessionWrite|SessionKillPatterns|SessionKillPrivileges|CursorKillPrivileges|AggregateRoleDestinations)$' . -target-tls -target-backend=ferretdb-postgresql \
      -postgresql-url="$TEST_POSTGRESQL_URL") || return 1
    go test -count=1 -run '^Test(LiveTransactionOutcome|PostgreSQLIndexStatsReset|PostgreSQLProfileAppendOrder)$' ./internal/backends/postgresql || return 1
    go test -count=1 -run '^Test(IndexesCreateDrop|CollectionRenameRejectsChangedTargetIndexes|DatabaseChangeJournalCommitOrder|UniqueCollationVersion|LegacySecondaryUniqueUpgrade|UpgradeCollationKeys|ConflictRecordOrder|LargeIDRollback)$' ./internal/backends/postgresql/metadata || return 1
  fi
  run_integration "" "${1:-par}"
}
act_test_one() {
  if [ -z "${1:-}" ]; then err "usage: $0 test-one <TestNameRegex> [seq|par]"; return 2; fi
  run_integration "$1" "${2:-par}"
}

act_test_meteor() (
  local meteor="${METEOR_BIN:-meteor}" work
  command -v "$meteor" >/dev/null || { err "Meteor CLI not found. Set METEOR_BIN or add meteor to PATH."; return 1; }
  act_telemetry_check || return 1
  work="$(mktemp -d "${TMPDIR:-$ROOT/tmp}/ferretdb-meteor-test.XXXXXX")" || return 1
  trap 'rm -rf -- "$work"' EXIT
  export TMPDIR="$(cd "$work" && pwd -P)"
  go build -mod=readonly -o "$work/ferretdb" ./cmd/ferretdb || return 1
  python3 "$ROOT/integration/meteor/reconnect.py" "$work/ferretdb" "$(command -v "$meteor")"
)

act_unit() {
  go_env
  # Unit packages import build/version during init, so version metadata must
  # match the current checkout just as it does for local and release builds.
  info "Generating version info (build/version) ..."
  ( cd build/version && go run -mod=readonly generate.go ) || { err "gen-version failed"; return 1; }
  # The ferretdb_debug build tag enables the debug-only assertions that some unit
  # tests require (e.g. TestCheckError asserts debugbuild.Enabled); it is the tag
  # FerretDB's own `task test-unit` builds with.
  info "Running unit tests (./internal/... ./cmd/..., -tags ferretdb_debug) ..."
  go test -count=1 -short -tags=ferretdb_debug ./internal/... ./cmd/... || return
  if [ -n "${TEST_MYSQL_URL:-}" ]; then
    (cd "$ROOT/integration" && go test -count=1 -timeout=5m -run '^Test(BSONGroupKeys|GroupKeyEvaluation|MissingComputedFields|AggregateBucketAutoInputOrder|AggregateBucketSelectionCounts|AggregateBucketSelectionOrder|AggregateDecimalPowerExtremeRounding|AggregateDecimalInverseHyperbolic|AggregateDecimalArctangent|AggregateDecimalInverseCircular|AggregateDecimalCircular|AggregateDecimalMixedPrecision|AggregateSlidingTotals|WindowStdDev(Rolling|NonFinite|SingletonType|UnboundedNonFinite)|Aggregate(Expr|Decimal)StdDev|AggregateDecimalHyperbolicSineCosine|AggregateDecimalHyperbolicTangent|IndexUndefinedMembership|SortUndefinedAndEmptyArray|FindIndexBoundsUndefined|SparseUniqueIndexUndefined|CommandsHashedIndexUndefined|RenameCollectionDropTarget|AggregateOutReplace|ProfilerFilters|ProfilerRetention|NonfiniteHashUnion|NumericIDHashUnion|RangeHashUnion|RepeatedSelectionOptions|PercentileOptions|PositionHashUnion|DottedHashUnion|MixedHashUnion|HashedIndexUnion|HashedArrayPaths|HashedLegacyPrefix|HashedDocumentEquality|CompoundHashBranchCandidates|ProfilerCompoundHash|ProfilerIndexMembership|FindLocaleCollation|CountDistinctLocaleCollation|GroupLocaleCollation|WindowLocaleCollation|ExpressionLocaleCollation|SetLocaleCollation|LookupLocaleCollation|GraphLocaleCollation|MixedLocaleCollation|ProjectionLocaleCollation|TailableLocaleCollation|RegexLocaleCollation|StringLocaleCollation|BucketLocaleCollation|SeriesLocaleCollation|AggregateVectorSimilarityOperands|AggregateFill(DottedPaths|PartitionKeys|ValueOnlyValidation)?|WindowOutputPaths|WindowRangeBounds|AggregateSetWindowFieldsRange|WindowBoundVariables|WindowDocumentBounds|WindowMinimumOffset|AggregateExprBSON|AggregateExprBSONSubtypeFolding|AggregateSummaryFolding|AggregateNumericOperandFolding|AggregateConcatFolding|AggregateSetOperandFolding|AggregateSetDifferenceOperands|BSONMissingComparisons|AggregateArrayToObjectPairs|AggregateSliceOperands|QuerySliceProjection|QuerySliceProjectionNested|QueryProjectionArrayDestinations|UpdatePipelineArrayDestinations|UpdatePipelineMissingParents|WindowCalculusFrames|WindowCovarianceFrames|WindowPercentileGrowth|WindowNumericInputs|WindowSelectionInputs|WindowRankTies|WindowExtrema|WindowAccumulatorInputs|AggregateMinMaxScaler|WindowFillInputs|WindowCalculusInputs|WindowStatisticsInputs|WindowCovarianceRounding|WindowShift|WindowPartitionKeys|CompoundLocaleCollation|AggregateCorrelatedCompoundSort|AggregateTopBottomAccumulator(s|EmptySort|Parsing)|AggregateArraySelection(DecimalGroupCount|Parsing|ConstantTiming|AccumulatorTiming|Accumulators)|AggregateExpr(EJSON|Hash)(Folding)?|ExpressionBSONFailures|ExpressionEncodingFailures|ProfileLocaleCollation|KeyLocaleCollation|SchemaLocaleCollation|PredicateLocaleCollation|SourceLocaleCollation|StreamLocaleCollation|JavaScriptLocaleCollation|OutputLocaleCollation|SearchLocaleCollation|FusionLocaleCollation|GeoLocaleCollation|VectorLocaleCollation|MembershipLocaleCollation|AutoLocaleCollation|BoundsLocaleCollation|HintLocaleCollation|ModifierLocaleCollation|UpdateLocaleCollation|DeleteLocaleCollation|ReadCommandsSimpleCollation|ProfilerSecondaryKeys|ProfilerSiblingKeys|ProfilerNestedKeys|ProfilerOuterInnerKeys|AggregateRegexValidationOrder|AggregateRegexRuntimeOrder|ProfilerSecondarySources|ProfilerMixedUnionKeys|ProfilerUnionPrefix|ProfilerUnionKeys|ProfilerPlans|CollModIndexValidation|CollectionValidation|ValidationBatchDetails|QueryValidationDetails|QueryValidationSamples|ExpressionValidationDetails|ExpressionOperatorFailures|ExpressionCalendarFailures|ExpressionClockFailures|ExpressionConversionFailures|ExpressionOptionFailures|AggregateArraySelectionDecimalBounds|AggregateSubstringArguments|WriteExpressionValidation|WriteExpressionBatch|ReadExpressionValidation|QueryEvaluationExprErrors|ExpressionReferencePaths|AggregateProjectInput|ExpressionRangeBounds|ExpressionIndexBounds|ExpressionValueFailures|ExpressionBinaryFailures|ExpressionAutomaticClocks|ExpressionDateDigits|ExpressionCompactTimestamps|ExpressionJoinedTimestamps|FindSparseIndex|AggregateLookupLeadingIDMatch|AggregateLookupNumberBatch|AggregateLookupExprRangeTypes|AggregateLookupExprRange|AggregateLookupRange|AggregateMariaDBVectorIndex|AggregateVectorSearchIndexedPrefilter|AggregateLookupDottedCandidates|AggregateLookupKeyBatch|FindCompositeBounds|AggregateGeoNearPartialIndexNonNumericBounds|FindSparseNumericElement|FindExistsOperands|ExpressionOrdinalDates|ExpressionISOWeekFailures|ExpressionCompactCalendarTokens|AggregateSearchPhrase|AggregateSearchWildcardPaths|AggregateSynonymSlop|AggregateFuzzyLemmaPositions|AggregateSynonymLemmaPositions|AggregateLocalTextSearchLanguages|SchemaFailureDetails|SchemaFailureOrder|LargeSecondaryKeys|LargeIDConcurrent|LargeIDPrefix|StringAsID|QueryIDDoc|InsertIDDifferentTypes|CollModUnique(ReportLimit|LargeOwners|OversizedFirstID|Conversion|Keys|Writes|ConflictOrder|Concurrent|Partial|PartialCompound|PartialConcurrent|Collation|SparseCollation|PartialCollation|MixedCollations|CollationUnsupported|LocaleRange))$' . -target-tls -target-backend=ferretdb-mysql -mysql-url="$TEST_MYSQL_URL") || return 1
    go test -count=1 -tags=ferretdb_debug -run '^Test(MySQL(ProfileAppendOrder|RechecksTTLDocuments|UniqueRestart|SparseMembership|HashedIndexKeys|SearchIndexCatalogDrop)|MariaDBVectorStorage)$' ./internal/backends/mysql || return
    go test -count=1 -tags=ferretdb_debug -run '^Test(CollectionRenameRejectsChangedTargetIndexes|ManagedUniqueDigests|LargeSecondaryUpgrade|LargeIDUpgrade|DetachedCollectionCleanupAfterRestart|GeoHistoryUpgrade|SparseIndexUpgrade|SparseDigestBatches|SparseMultiDigests)$' ./internal/backends/mysql/metadata || return
  fi
  if [ -n "${FERRETDB_HANA_URL:-}" ]; then
    go test -count=1 -tags ferretdb_debug,ferretdb_hana -run '^(TestHANADottedLookupLive|TestHANABatchRollback|TestHANACollectionUUIDLifecycle|TestHANAHashVisibilityLifecycle|TestHANATextIndexLifecycle|TestSessionCatalogPersistence)$' ./internal/backends/hana || return
    (cd "$ROOT/integration" && go test -count=1 -tags ferretdb_hana -run '^Test(AggregateVectorSearchIndexedPrefilter|AggregateIndexStats)$' . -target-backend=ferretdb-hana -target-tls -hana-url="$FERRETDB_HANA_URL") || return 1
  fi
  if [ -n "${TEST_POSTGRESQL_URL:-}" ]; then
    go test -count=1 -tags=ferretdb_debug -run '^Test(ChangeJournalTransactions|DatabaseChangeJournalCommitOrder|ChangeJournalImageTriggerUpgrade|GeoHistoryUpgrade|PostgreSQLHashedKey(Upgrade)?|SparseIndexPredicate)$' ./internal/backends/postgresql/metadata || return
    go test -count=1 -tags=ferretdb_debug -run '^Test(PostgreSQLProfileAppendOrder|NativeVectorIndex|PostgreSQLHashedSearchPlan|PostgreSQLIndexRangeSeek|SearchIndexCatalogDrop)$' ./internal/backends/postgresql
  fi
}

# act_test_all — every FerretDB test there is, SEQUENTIALLY, in one go.
#
# Unit tests, then vet, then the integration suite one test at a time. Sequential
# because that is what makes a failure readable: a parallel integration run
# interleaves the output of a dozen tests, and the point of "run everything" is to
# find out what is broken, not to find out quickly.
#
# WeKan's own build.sh calls this (FerretDB is a subdirectory of the wekan repo),
# so it must run without a menu and return a meaningful exit code: 0 only when
# every stage passed.
act_test_all() {
  local logdir
  logdir="$(test_log_dir)" || return
  local unit_log="$logdir/ferretdb-unit.log"
  local vet_log="$logdir/ferretdb-vet.log"
  local integration_log="$logdir/ferretdb-integration.log"
  if [ -z "${WEKAN_LOGDIR:-}" ]; then
    mkdir -p "$logdir/unit" "$logdir/vet" "$logdir/integration" || return
    unit_log="$logdir/unit/run.log"
    vet_log="$logdir/vet/run.log"
    integration_log="$logdir/integration/run.log"
  fi

  local failed=""

  info "=== 1/3 unit tests ===   -> $unit_log"
  logged "$unit_log" act_unit
  [ "$?" -eq 0 ] || failed="$failed unit"

  info "=== 2/3 vet ===          -> $vet_log"
  logged "$vet_log" act_test_vet
  [ "$?" -eq 0 ] || failed="$failed vet"

  info "=== 3/3 integration tests (SQLite, sequential) === -> $integration_log"
  logged "$integration_log" act_test seq
  [ "$?" -eq 0 ] || failed="$failed integration"

  if [ -n "$failed" ]; then
    err "FerretDB tests FAILED:$failed  (logs: $logdir/)"
    return 1
  fi

  info "All FerretDB tests passed (unit, vet, integration). Logs: $logdir/"
}

act_no_lfs() {
  # Repository hygiene, not Go: this fork stores nothing in Git LFS, because an
  # LFS budget in a fork network is upstream's and one pointer breaks every
  # clone. The script explains the rest.
  "$ROOT/.github/scripts/no-lfs.sh"
}

act_lint() {
  act_no_lfs || return 1
  go_env
  # -composites=false, or this stage reports nothing usable.
  #
  # The `composites` analyzer flags a composite literal of an IMPORTED struct
  # type that sets its fields positionally. `bson.E{"key", value}` is exactly
  # that, and it is also the documented way to write a BSON element - the driver
  # named the fields Key and Value precisely so the positional form reads as an
  # ordered pair. FerretDB's tests are made of them, so the analyzer produced
  # 8449 identical lines in the last run, out of 8457 lines of output.
  #
  # That is not a lint result, it is a wall. A real finding - the one line about
  # a package outside the main module, say - is invisible in it, and a stage
  # nobody can read is a stage nobody reads. Every other vet analyzer stays on.
  # ./... walks tmp/ as well, which is this script's own scratch: GOTMPDIR is
  # tmp/go, and a Go module cache has ended up under tmp/gopath. vet then
  # reports on the Go toolchain's own sources and on a dependency's copy in the
  # module cache - "use of internal package internal/runtime/sys not allowed",
  # "directory tmp/gopath/... outside main module" - neither of which is about
  # FerretDB. tmp/ is gitignored scratch, so it is filtered out of the package
  # list rather than vetted.
  # go list runs with -e: the integration stage builds at the same time, and a
  # go-build work directory it is writing under tmp/go is a half-written
  # package. Without -e, go list stopped on it ("C source files not allowed")
  # before the filter below could drop it; with -e it is listed, then dropped,
  # and a real error in a FerretDB package still fails the go vet that follows.
  info "go vet -composites=false ./... ..."
  vet_module() {
    local packages
    packages="$(go list -e ./... 2>/dev/null)" || return 1
    packages="$(printf '%s\n' "$packages" | grep -v "/tmp/")"
    [ -n "$packages" ] || { err "No packages found for vet."; return 1; }
    # Package import paths cannot contain shell whitespace or glob characters.
    # shellcheck disable=SC2086
    go vet -composites=false $packages
  }
  local failed=0
  vet_module || failed=1
  ( cd integration && vet_module ) || failed=1
  [ "$failed" -eq 0 ] || { err "go vet failed."; return 1; }
  info "vet done (install golangci-lint separately for full linting)."
}

act_docker() {
  if ! command -v docker >/dev/null 2>&1; then err "docker not found"; return 1; fi
  info "docker compose up --build  (FerretDB v1 SQLite + example app) ..."
  docker compose up --build
}

act_clean() {
  info "Removing bin/, state/, tmp/sqlite-tests/ ..."
  rm -rf bin/ferretdb "$STATE_DIR" "$SQLITE_TEST_DIR"
  if detect_go; then go clean -cache 2>/dev/null || true; fi
  info "Clean done. (Local Go toolchain in ./.goroot kept; delete it manually to remove.)"
}

# ---- run GitHub Actions workflows ----------------------------------------
# Push the current branch (so the remote has the workflow file + latest commit)
# and trigger a workflow via `gh`. Both FerretDB workflows take an optional
# `version` input, so this shared helper handles both.
#   trigger_workflow <workflow-file> [version]
#
# Requirements so this dispatches automatically (instead of you clicking
# "Run workflow" in the Actions tab):
#   1. `gh` installed and authenticated for github.com (`gh auth login`, or a
#      GH_TOKEN / GITHUB_TOKEN env var).
#   2. The token must be able to dispatch workflows. A classic PAT needs the
#      `workflow` scope (plus `repo`); a fine-grained PAT / GitHub App token needs
#      Actions: write. A classic token with only `repo` returns 403 "Resource not
#      accessible" — the usual silent cause; fix that one with
#      `gh auth refresh -h github.com -s workflow`. We do NOT pre-flag the scope,
#      because `gh auth status` does not report the capability for fine-grained /
#      app tokens (which dispatch fine) — so a pre-check gives false 403 warnings.
#      A real permission error surfaces in the final error message below instead.
#   3. The workflow must exist on the default branch with `on: workflow_dispatch`
#      (all FerretDB workflows do). A JUST-pushed new workflow is not dispatchable
#      until GitHub registers it (a few seconds) — handled by the retry loop below.
# This function pins the repo with `-R`, verifies auth, retries the registration
# race, and falls back to the REST dispatch API.
trigger_workflow() {
  command -v gh >/dev/null 2>&1 || {
    err "'gh' (GitHub CLI) is required and must be authenticated: run 'gh auth login'."
    return 1
  }
  local wf="$1" version="${2:-}" branch repo i ok
  if [ -n "$version" ]; then
    bash "$ROOT/build/ferretdb/validate-version.sh" "$version" || return 1
  fi

  # Resolve OWNER/REPO from the git remote so `gh` targets the right repo even when
  # run outside a detected checkout; fall back to the fork's canonical path.
  repo="$(git remote get-url origin 2>/dev/null \
    | sed -E 's#^(git@github.com:|https://github.com/)##; s#\.git$##')"
  [ -n "$repo" ] || repo="wekan/FerretDB"

  # Auth preflight — missing auth is fatal (the scope/permission is NOT pre-checked;
  # see note 2 above — a real 403 is reported by the final error handler).
  if ! gh auth status -h github.com >/dev/null 2>&1; then
    err "gh is not authenticated for github.com. Run: gh auth login  (or set GH_TOKEN)."
    return 1
  fi

  branch="$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo main-v1)"

  info "Pushing '$branch' so the workflow runs the latest committed version ..."
  if ! git push origin "$branch"; then
    if [ "$wf" = release-all.yml ]; then
      err "Could not push $branch. Workflow dispatch stopped to avoid releasing stale sources."
      return 1
    fi
    warn "git push failed; continuing to trigger."
  fi

  info "Triggering $wf on '$repo' ('$branch')${version:+ (version $version)} ..."
  # `gh workflow run`, retried for the new-workflow registration race.
  ok=0
  for i in 1 2 3 4 5; do
    if [ -n "$version" ]; then
      gh workflow run "$wf" -R "$repo" --ref "$branch" -f version="$version" && { ok=1; break; }
    else
      gh workflow run "$wf" -R "$repo" --ref "$branch" && { ok=1; break; }
    fi
    warn "trigger attempt $i/5 failed (GitHub may still be registering '$wf'); retrying in 5s ..."
    sleep 5
  done

  # Fallback: the REST dispatch API (some gh versions resolve the workflow id more
  # reliably this way). Body is built as explicit JSON to avoid input-syntax issues.
  if [ "$ok" -ne 1 ]; then
    warn "Direct 'gh workflow run' did not succeed; trying the REST dispatch API ..."
    if [ -n "$version" ]; then
      printf '{"ref":"%s","inputs":{"version":"%s"}}' "$branch" "$version" \
        | gh api "repos/$repo/actions/workflows/$wf/dispatches" --input - && ok=1
    else
      printf '{"ref":"%s"}' "$branch" \
        | gh api "repos/$repo/actions/workflows/$wf/dispatches" --input - && ok=1
    fi
  fi

  if [ "$ok" -ne 1 ]; then
    err "Could not dispatch $wf on $repo. If this is a 403, the token cannot dispatch"
    err "workflows: a classic PAT needs the 'workflow' scope"
    err "(gh auth refresh -h github.com -s workflow); a fine-grained PAT / app token needs"
    err "Actions: write. Also check $wf exists on the default branch and you can push to $repo."
    err "You can start it manually at: https://github.com/$repo/actions"
    return 1
  fi

  info "Triggered. Track progress at: https://github.com/$repo/actions"
  info "Requires the DOCKERHUB_AUTH / QUAY_AUTH / GHCR_AUTH secrets in this repo."
}

# release-all.yml: build the per-arch binaries for all platforms + publish the
# GitHub Release (with notes from CHANGELOG.md). Nothing is built locally.
# An optional argument asserts the expected version. The runner checks it again.
act_release() {
  local version
  version="$(python3 "$ROOT/releases/remote-release.py" all "${1:-}" --changelog-version)" || return 1
  info "Release from CHANGELOG.md: $version"
  bash "$ROOT/releases/stop-builds.sh" --wait || return
  trigger_workflow release-all.yml "$version"
}

# docker.yml: build the multi-arch FerretDB Docker image from the prebuilt
# per-arch binaries attached to a GitHub Release and push to Docker Hub, Quay.io
# and GHCR. Does NOT recompile — run this after a release exists.
#   act_release_docker [version]   (empty version => the newest release)
act_release_docker() {
  local version="${1:-}"
  if [ -z "$version" ] && [ -t 0 ]; then
    printf "Release tag to build the image from (empty = newest release): "
    read -r version
  fi
  trigger_workflow docker.yml "$version"
}

# Compatibility alias for the audited full-release launcher. It commits and
# pushes the prepared notes; Actions creates the tag, builds and publishes.
act_release_ferretdb() {
  bash "$ROOT/releases/release-all.sh" "$@"
}

act_test_sqlstore() {
  local url_var="$1" test_name="$2" backend="$3" integration_filter="${4:-}"
  if [ -z "${!url_var:-}" ]; then
    err "$url_var must point to a dedicated test database."
    return 2
  fi
  ensure_go
  go test -p 1 -tags ferretdb_enterprise_sql -count=1 -run "^Test${test_name}$" ./internal/backends/sqlstore ./ferretdb || return
  if [ -n "$integration_filter" ]; then
    (cd integration && go test -tags ferretdb_enterprise_sql -p 1 -parallel 1 -count=1 -timeout=20m \
      -run "$integration_filter" ./... -target-backend="ferretdb-$backend" -target-tls -log-level=INFO)
  fi
}

act_test_sqlstore_local() (
  local tags=ferretdb_enterprise_sql,ferretdb_duckdb,ferretdb_turso work backend
  go_env || return
  export CGO_ENABLED=1
  go test -count=1 -tags "$tags" -run '^Test(SharedIndexUsage|BSONRangeKeyOrder|CompoundHashCandidates|DuckDB|Turso|SessionCatalogPersistence)$' ./internal/backends/sqlstore || return

  work="$(mktemp -d "${TMPDIR:-$ROOT/tmp}/ferretdb-sqlstore-local.XXXXXX")" || return
  trap 'rm -rf -- "$work"' EXIT
  work="$(cd "$work" && pwd -P)" || return
  cd integration || return
  go test -c -tags "$tags" -o "$work/integration.test" . || return
  go test -c -tags "$tags" -o "$work/oplog.test" ./oplog || return
  for backend in ferretdb-turso ferretdb-duckdb; do
    "$work/oplog.test" -test.run '^TestOplog(Basic|DeleteBatches|RetryableWrites|RetryReplay|WriteConcern|WriteConcernStandalone|CatalogWriteConcern)$' -test.timeout=90s -target-backend="$backend" -target-tls || return
    "$work/integration.test" -test.run '^Test(SQLStoreIndexStats|AggregateIndexStats|CollModIndexExpiration|BSONSymbolConversion|BSONLegacyCompositeStrings|BSONScopeDisplay|BSONGroupKeys|GroupKeyEvaluation|MissingComputedFields|AggregateBucketAutoInputOrder|AggregateBucketSelectionCounts|AggregateBucketSelectionOrder|AggregateDecimalPowerExtremeRounding|AggregateDecimalInverseHyperbolic|AggregateDecimalArctangent|AggregateDecimalInverseCircular|AggregateDecimalCircular|AggregateDecimalMixedPrecision|AggregateSlidingTotals|WindowStdDev(Rolling|NonFinite|SingletonType|UnboundedNonFinite)|Aggregate(Expr|Decimal)StdDev|AggregateDecimalHyperbolicSineCosine|AggregateDecimalHyperbolicTangent|IndexUndefinedMembership|SortUndefinedAndEmptyArray|BSONUndefinedSeries|BSONSentinelRanges|RenameCollectionDropTarget|AggregateOutReplace|ProfilerFilters|ProfilerRetention|NonfiniteHashUnion|NumericIDHashUnion|RangeHashUnion|RepeatedSelectionOptions|PercentileOptions|PositionHashUnion|DottedHashUnion|MixedHashUnion|HashedIndexUnion|HashedArrayPaths|HashedLegacyPrefix|HashedDocumentEquality|CompoundHashBranchCandidates|ProfilerCompoundHash|ProfilerIndexMembership|FindLocaleCollation|CountDistinctLocaleCollation|GroupLocaleCollation|WindowLocaleCollation|ExpressionLocaleCollation|SetLocaleCollation|LookupLocaleCollation|GraphLocaleCollation|MixedLocaleCollation|ProjectionLocaleCollation|TailableLocaleCollation|RegexLocaleCollation|StringLocaleCollation|BucketLocaleCollation|SeriesLocaleCollation|AggregateVectorSimilarityOperands|AggregateFill(DottedPaths|PartitionKeys|ValueOnlyValidation)?|WindowOutputPaths|WindowRangeBounds|AggregateSetWindowFieldsRange|WindowBoundVariables|WindowDocumentBounds|WindowMinimumOffset|AggregateExprBSON|AggregateExprBSONSubtypeFolding|AggregateSummaryFolding|AggregateNumericOperandFolding|AggregateConcatFolding|AggregateSetOperandFolding|AggregateSetDifferenceOperands|BSONMissingComparisons|AggregateArrayToObjectPairs|AggregateSliceOperands|QuerySliceProjection|QuerySliceProjectionNested|QueryProjectionArrayDestinations|UpdatePipelineArrayDestinations|UpdatePipelineMissingParents|WindowCalculusFrames|WindowCovarianceFrames|WindowPercentileGrowth|WindowNumericInputs|WindowSelectionInputs|WindowRankTies|WindowExtrema|WindowAccumulatorInputs|AggregateMinMaxScaler|WindowFillInputs|WindowCalculusInputs|WindowStatisticsInputs|WindowCovarianceRounding|WindowShift|WindowPartitionKeys|CompoundLocaleCollation|AggregateCorrelatedCompoundSort|AggregateTopBottomAccumulator(s|EmptySort|Parsing)|AggregateArraySelection(DecimalGroupCount|Parsing|ConstantTiming|AccumulatorTiming|Accumulators)|AggregateExpr(EJSON|Hash)(Folding)?|ExpressionBSONFailures|ExpressionEncodingFailures|ProfileLocaleCollation|KeyLocaleCollation|SchemaLocaleCollation|PredicateLocaleCollation|SourceLocaleCollation|StreamLocaleCollation|JavaScriptLocaleCollation|OutputLocaleCollation|SearchLocaleCollation|FusionLocaleCollation|GeoLocaleCollation|VectorLocaleCollation|MembershipLocaleCollation|AutoLocaleCollation|BoundsLocaleCollation|HintLocaleCollation|ModifierLocaleCollation|UpdateLocaleCollation|DeleteLocaleCollation|ReadCommandsSimpleCollation|ProfilerSecondaryKeys|ProfilerSecondarySources|ProfilerMixedUnionKeys|ProfilerUnionPrefix|ProfilerPlans|QueryTextHiddenIndex|CollModIndexVisibility|CollModUnique(Conversion|Keys|ConflictOrder|Writes|Partial|PartialCompound|MixedCollations|Collation|SparseCollation|PartialCollation|LocaleRange|CollationUnsupported|ReportLimit|OversizedFirstID|LargeOwners)|SessionReplicaClusterTime|CollectionValidation|SchemaFailureDetails|SchemaFailureOrder|RegexSymbolPredicates|NestedArrayElementMatch|QueryValidationDetails|QueryValidationSamples|DecimalLogNaN|ExpressionValidationDetails|ExpressionOperatorFailures|ExpressionCalendarFailures|ExpressionClockFailures|ExpressionConversionFailures|ExpressionOptionFailures|AggregateArraySelectionDecimalBounds|AggregateSubstringArguments|WriteExpressionValidation|WriteExpressionBatch|ReadExpressionValidation|QueryEvaluationExprErrors|ExpressionReferencePaths|AggregateProjectInput|ExpressionRangeBounds|ExpressionIndexBounds|ExpressionValueFailures|ExpressionBinaryFailures|ExpressionAutomaticClocks|ExpressionDateDigits|ExpressionCompactTimestamps|ExpressionJoinedTimestamps|AggregateLookupLeadingIDMatch|AggregateLookupNumberBatch|AggregateLookupExprRangeTypes|AggregateLookupExprRange|AggregateLookupRange|AggregateLookupDottedCandidates|AggregateLookupKeyBatch|FindCompositeBounds|AggregateGeoNearPartialIndexNonNumericBounds|FindSparseNumericElement|FindExistsOperands|ExpressionOrdinalDates|ExpressionISOWeekFailures|ExpressionCompactCalendarTokens|AggregateSearchPhrase|AggregateSearchWildcardPaths|AggregateSynonymSlop|AggregateFuzzyLemmaPositions|AggregateSynonymLemmaPositions|ValidationBatchDetails|CollModIndexValidation|JSONSchemaSetEquality|JSONSchemaNumeric|JSONSchemaPredicate|UserCustomData|InterruptSessionRead|InterruptSessionWrite|SessionKillPatterns|SessionKillPrivileges|CursorKillPrivileges|AggregateRoleDestinations|AggregateWriteConcern|AggregateMergeByteBoundary|SessionReadConcernExplain|SessionReadConcernLevels|SessionReadConcernValidation|RegexPCREMatching|AggregateFunctionValidation|AggregateJavaScript(BSON|Wrappers|Timing)|AggregateDateFromString(Automatic|Abbreviations)?|QueryIndexKey(ConjoinedUnions|UnionTrial|CompetingCompound|CompoundSelectivity|MultikeyTrial)|AggregateList(Local)?Sessions|AggregateGeoNearMultikeyHistory|BSONUndefinedAggregation|BSONSymbolConversion|QueryMissingConditionalResult|SystemClusterTime(Standalone)?|SystemUserRoles|AggregateSwitchValidation|Aggregate(Get|Set)Field|AggregateArrayIterationIndexes|AggregateLocalTextSearch(Indexes|Languages|Synonyms)?|FindIndexBounds(Composite|Mixed|SymbolOrder|CorrelatedArray|Order|NumericPaths|PhysicalRange|Undefined|MinMaxKey)?|FindCompoundIndexBoundsMinMaxKey|FindIndexHintOrder|FindPartialIndexExists|FindPartialIndexHint|FindPartialIndexPlanning|UniqueIndexDirectTuples|UniqueIndexSymbolAndString|FindSparseIndex(Unique|Order|DottedPositions|DottedNull)?|SparseUniqueIndexUndefined|IndexTTLMultikey|CommandsHashedIndex(Decimal|Undefined|Bounds|Hint)|CommandsCompoundHashedDecimalPrefix|AggregateVectorSearchIndexedPrefilter)$' -test.timeout=10m \
      -target-backend="$backend" -target-tls || return
  done
)

# ---- test menu and logs --------------------------------------------------
wekan_checkout() {
  local dir="$ROOT"
  while [ "$dir" != / ]; do
    if [ -f "$dir/releases/db-conformance.sh" ] && [ -d "$dir/.meteor" ]; then
      printf '%s\n' "$dir"
      return 0
    fi
    dir="$(dirname "$dir")"
  done
  return 1
}

test_log_dir() {
  local base stamp
  if [ -n "${WEKAN_LOGDIR:-}" ]; then
    mkdir -p "$WEKAN_LOGDIR" && (cd "$WEKAN_LOGDIR" && pwd)
    return
  fi
  if base="$(wekan_checkout)"; then
    base="$base/.tools/log/FerretDB"
  else
    base="$ROOT/tmp/log"
  fi
  stamp="$(date '+%Y-%m-%d_%H-%M-%S')"
  mkdir -p "$base" && mktemp -d "$base/$stamp.XXXXXX"
}

logged() (
  set -o pipefail
  local wekan
  if wekan="$(wekan_checkout)"; then
    mkdir -p "$wekan/.tools/tmp" || return
    export TMPDIR="$wekan/.tools/tmp"
  fi
  local log="$1"
  shift
  "$@" 2>&1 | tee "$log"
)

test_with_log() {
  local kind="$1" dir
  shift
  dir="$(test_log_dir)" || return
  mkdir -p "$dir/$kind" || return
  info "Logs: $dir/$kind/"
  logged "$dir/$kind/run.log" "$@"
}

act_test_vet() {
  ensure_go
  "$ROOT/.github/scripts/test-vet.sh" && act_lint
}

act_test_db() {
  local mode="$1" backend="${2:-}" tag="${3:-}" wekan dir
  wekan="$(wekan_checkout)" || {
    err "Database menu tests require an enclosing WeKan checkout."
    return 1
  }
  if [ "$mode" = --list-backends ]; then
    WEKAN_DB_SUITE=quick-check bash "$wekan/releases/db-conformance.sh" --list-backends
    return
  fi
  dir="$(test_log_dir)" || return
  mkdir -p "$dir/$mode" "$wekan/.tools/tmp" || return
  info "Logs: $dir/$mode/"
  TMPDIR="$wekan/.tools/tmp" WEKAN_LOGDIR="$dir/$mode" WEKAN_DB_SUITE="$mode"     WEKAN_DB_BACKENDS="$backend" WEKAN_DB_IMAGE_TAG="$tag" logged "$dir/$mode/run.log" bash "$wekan/releases/db-conformance.sh"
}

act_test_ibm_drivers() {
  ensure_go
  (cd "$ROOT/tools" && CGO_ENABLED=0 go test -mod=readonly -count=1 -v ./ibm-driver-probe)
}

tests_menu() {
  local choice name names test_name mode
  local -a backends=()
  if names="$(act_test_db --list-backends)"; then
    while IFS= read -r name; do backends+=("$name"); done <<< "$names"
  fi
  while true; do
    printf '\nTests\n'
    cat <<EOF
  1) All FerretDB tests (unit, vet and sequential integration)
  2) Unit tests
  3) Lint / vet
  4) Integration tests (parallel)
  5) Integration tests (sequential)
  6) One integration test
  7) Telemetry behavior checks
  8) Oracle live tests (FERRETDB_ORACLE_URL)
  9) SQL Server live tests (FERRETDB_SQLSERVER_URL)
  f) Firebird live tests (FERRETDB_FIREBIRD_URL)
  i) IBM driver compatibility probes (external test URLs)
  m) Meteor native change stream reconnect
  a) Check all databases (SAP HANA requires WEKAN_CONFORMANCE_HANA=1)
  s) Rank database speeds (four queries, three timed passes)
  v) Check a specific Docker image tag
EOF
    local i
    for i in "${!backends[@]}"; do
      printf ' %2d) Check %s\n' "$((i + 10))" "${backends[i]}"
    done
    printf '  0) Back\nSelect: '
    read -r choice || return 0
    case "$choice" in
      0|q|Q) return 0 ;;
      1) act_test_all ;;
      2) test_with_log unit act_unit ;;
      3) test_with_log vet act_test_vet ;;
      4) test_with_log integration act_test par ;;
      5) test_with_log integration act_test seq ;;
      6) printf "Test name / regex: "; read -r test_name || return 0
         printf "Mode - [P]arallel / [s]equential: "; read -r mode || return 0
         case "$mode" in [sS]*) mode=seq ;; *) mode=par ;; esac
         test_with_log integration act_test_one "$test_name" "$mode" ;;
      7) test_with_log telemetry act_telemetry_check ;;
      8) test_with_log oracle-live act_test_sqlstore FERRETDB_ORACLE_URL Oracle oracle ;;
      9) test_with_log sqlserver-live act_test_sqlstore FERRETDB_SQLSERVER_URL SQLServer sqlserver ;;
      f|F) test_with_log firebird-live act_test_sqlstore FERRETDB_FIREBIRD_URL Firebird firebird ;;
      i|I) test_with_log ibm-driver-probe act_test_ibm_drivers ;;
      m|M) test_with_log meteor-reconnect act_test_meteor ;;
      a|A) act_test_db quick-check ;;
      s|S) act_test_db quick-speed ;;
      v|V) printf 'Database name: '; read -r name || return 0
           printf 'Docker image tag: '; read -r test_name || return 0
           act_test_db quick-check "$name" "$test_name" ;;
      *)
        for i in "${!backends[@]}"; do
          if [ "$choice" = "$((i + 10))" ]; then
            act_test_db quick-check "${backends[i]}"
            continue 2
          fi
        done
        warn "Unknown option: $choice" ;;
    esac
  done
}

git_action() (
  cd "$ROOT" || exit 1
  [ -e .git ] || { echo 'Run from a Git checkout.' >&2; exit 1; }
  branch=$(git symbolic-ref --quiet --short HEAD) || {
    echo 'Check out a branch before syncing with origin.' >&2
    exit 1
  }
  for state in MERGE_HEAD REBASE_HEAD CHERRY_PICK_HEAD REVERT_HEAD rebase-merge rebase-apply; do
    if [ -e "$(git rev-parse --git-path "$state")" ]; then
      echo 'Finish the pending Git operation first.' >&2
      exit 1
    fi
  done

  # Preserve local commit IDs and retry once only if origin advanced.
  for attempt in 1 2; do
    git fetch origin "refs/heads/$branch" || exit 1
    remote=$(git rev-parse FETCH_HEAD) || exit 1
    if [ "$attempt" = 2 ] && git merge-base --is-ancestor "$remote" HEAD; then
      exit 1
    fi
    git merge --ff --no-edit --autostash "$remote" || exit 1
    git diff --quiet --diff-filter=U || exit 1
    [ "$1" = git-push ] || exit 0
    git push origin "HEAD:refs/heads/$branch" && exit 0
  done
  exit 1
)

release_menu() {
  local selection
  printf '1) Release All\n2) Release All Missing\n0) Cancel\nSelection: '
  read -r selection || return 1
  case "$selection" in
    1) bash "$ROOT/releases/release-all.sh" ;;
    2) bash "$ROOT/releases/release-all-missing.sh" ;;
    0) return 0 ;;
    *) echo 'Invalid selection' >&2; return 2 ;;
  esac
}

setup_menu() {
  printf '1) git pull (git-pull)\n2) git push (git-push)\n0) Cancel\nSelection: '
  local selection
  read -r selection || return 1
  case "$selection" in
    1) git_action git-pull ;;
    2) git_action git-push ;;
    0) return 0 ;;
    *) echo 'Invalid selection' >&2; return 2 ;;
  esac
}

# ---- menu ----------------------------------------------------------------
menu() {
  while true; do
    printf "\n${B}FerretDB v1 (SQLite) — build.sh${N}\n"
    cat <<EOF
  1) Setup (git pull / git push)
 23) Install dependencies         (go mod download: root + integration + tools)
  2) Build FerretDB               (-> bin/ferretdb, portable handlers)
 18) Build FerretDB SQLite-only   (-> bin/ferretdb-sqlite, sqlite handler only)
  3) Run FerretDB                 (SQLite backend on $LISTEN_ADDR)
  4) Tests
  6) Releases
  9) Build & run with Docker      (docker compose up --build)
 10) Clean build artifacts
 11) Build per-arch binaries      — SEQUENTIAL (all platforms, one at a time)
 12) Build per-arch binaries      — PARALLEL (all platforms at once)
 13) Release via GitHub Actions   (next v1 minor from CHANGELOG.md)
 14) Docker via GitHub Actions    (trigger docker.yml: multi-arch image from the
                                    release binaries -> Docker Hub, Quay.io, GHCR)
 22) Stop all builds in GitHub Actions
 21) Build with Oracle and SQL Server (-> bin/ferretdb-enterprise-sql)
  g) Show / install Go toolchain
  0) Exit
EOF
    printf "Select: "
    read -r choice || return 0
    case "$choice" in
      1) setup_menu ;;
      23) act_deps ;;
      2) act_build ;;
      18) act_build_sqlite ;;
      3) act_run ;;
      4) tests_menu ;;
      6) release_menu ;;
      9) act_docker ;;
      10) act_clean ;;
      11) act_dist seq ;;
      12) act_dist par ;;
      13) act_release ;;
      14) act_release_docker ;;
      22) bash "$ROOT/releases/stop-builds.sh" ;;
      21) act_build_enterprise_sql ;;
      g|G) act_goenv ;;
      0|q|Q) info "Bye."; exit 0 ;;
      *) warn "Unknown option: $choice" ;;
    esac
  done
}

# ---- dispatch ------------------------------------------------------------
case "${1:-}" in
  "")
              if [ -t 0 ]; then
                menu
              else
                err "No command given and stdin is not a terminal."
                err "Run '$0 --help' for usage."
                exit 2
              fi ;;
  setup) setup_menu ;;
  releases) release_menu ;;
  git-pull|git-push) git_action "$1" ;;
  deps)       act_deps ;;
  telemetry-check) act_telemetry_check ;;
  build)      act_build ;;
  build-sqlite) act_build_sqlite ;;
  build-turso) act_build_native_sql turso 0 ;;
  build-duckdb) act_build_native_sql duckdb 1 ;;
  build-enterprise-sql) act_build_enterprise_sql ;;
  run)        act_run ;;
  dist)       act_dist seq ;;
  dist-seq)   act_dist seq ;;
  dist-par)   act_dist par ;;
  release)    shift; act_release "${1:-}" ;;
  docker-release) shift; act_release_docker "${1:-}" ;;
  release-ferretdb|release-all) shift; act_release_ferretdb "$@" ;;
  stop-builds) shift; bash "$ROOT/releases/stop-builds.sh" "$@" ;;
  release-all-missing) shift; bash "$ROOT/releases/release-all-missing.sh" "$@" ;;
  test-db)    act_test_db quick-check "${2:-}" "${3:-}" ;;
  test-db-list) act_test_db --list-backends ;;
  test-db-speed) act_test_db quick-speed "${2:-}" ;;
  test)       act_test par ;;
  test-seq)   act_test seq ;;
  test-all)   act_test_all ;;
  test-par)   shift; [ -n "${1:-}" ] && export TEST_PARALLEL="$1"; act_test par ;;
  test-one)   shift; act_test_one "${1:-}" "${2:-par}" ;;
  test-proxy) act_test_proxy ;;
  test-watch-images) go_env && bash "$ROOT/tests/watch-images.sh" ;;
  test-watch-replica) bash "$ROOT/tests/watch-replica.sh" ;;
  test-meteor) act_test_meteor ;;
  test-oracle) act_test_sqlstore FERRETDB_ORACLE_URL Oracle oracle "${2:-}" ;;
  test-sqlserver) act_test_sqlstore FERRETDB_SQLSERVER_URL SQLServer sqlserver "${2:-}" ;;
  test-firebird) act_test_sqlstore FERRETDB_FIREBIRD_URL Firebird firebird "${2:-}" ;;
  test-hana-sql) act_test_sqlstore FERRETDB_HANA_SQL_URL HANA hana-sql "${2:-}" ;;
  test-sqlstore-local) act_test_sqlstore_local ;;
  test-ibm-drivers) test_with_log ibm-driver-probe act_test_ibm_drivers ;;
  unit)       act_unit ;;
  lint)       act_lint ;;
  no-lfs)     act_no_lfs ;;
  docker)     act_docker ;;
  clean)      act_clean ;;
  goenv)      act_goenv ;;
  -h|--help|help)
    sed -n '2,32p' "$0" | sed 's/^# \{0,1\}//' ;;
  *) err "Unknown command: $1"; err "Run '$0 --help' for usage."; exit 2 ;;
esac
