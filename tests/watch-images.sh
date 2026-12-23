#!/usr/bin/env bash
# Compare the same required-image pipelines used by the local backends.
set -euo pipefail
cd "$(dirname "$0")/../integration"
work=$(mktemp -d "${GOTMPDIR:-${TMPDIR:-../tmp}}/watch-images.XXXXXX")
trap 'rm -rf "$work"' EXIT
go telemetry off
go test -c -o "$work/watch.test" .

run_version() (
  local id port
  id=$(docker run --pull=never --rm -d -p 127.0.0.1::27017 --tmpfs /data/db:size=1g \
    "mongo:$1" --replSet rs --oplogSize 50)
  trap 'docker stop -t 1 "$id" >/dev/null' EXIT
  port=$(docker port "$id" 27017/tcp)
  for attempt in {1..30}; do
    if docker exec "$id" mongosh --quiet --eval 'db.hello()' >/dev/null 2>&1; then
      break
    fi
    sleep 1
  done
  docker exec "$id" mongosh --quiet --eval '
    rs.initiate({_id:"rs",members:[{_id:0,host:"localhost:27017"}]})
    const deadline=Date.now()+30000
    while (!db.hello().isWritablePrimary) {
      if (Date.now()>deadline) throw Error("waiting for primary")
      sleep(100)
    }
    print("MongoDB "+db.version())
  '
  "$work/watch.test" -target-url="mongodb://$port/?directConnection=true" \
    -target-backend=mongodb -test.timeout=5m -test.run '^TestAggregateChangeStreamRequiredImagesWithFilter$'
)

run_version 8.0
run_version 9.0
