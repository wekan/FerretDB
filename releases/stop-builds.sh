#!/usr/bin/env bash
# Cancel active GitHub Actions builds in the WeKan repository.
set -euo pipefail

repo=wekan/FerretDB
endpoint="repos/$repo/actions/runs"
command -v gh >/dev/null || { echo "Install the GitHub CLI (gh) first." >&2; exit 1; }

# Include concurrency queues and runs waiting for approval, as well as running jobs.
# Fetch the complete list before attempting any cancellation.
runs=$(
    for status in requested pending queued waiting in_progress; do
        gh api --hostname github.com --method GET --paginate "$endpoint" \
            -f status="$status" -F per_page=100 \
            --jq '.workflow_runs[] | [.id, (.path | split("@")[0])] | @tsv' || exit 1
    done
)

ids=()
while IFS=$'\t' read -r id workflow; do
    case "${workflow#.github/workflows/}" in
        release-all.yml|release-all-missing.yml|docker.yml)
            ids+=("$id")
            ;;
    esac
done <<< "$(printf '%s\n' "$runs" | sort -u)"

if [ "${#ids[@]}" -eq 0 ]; then
    echo "No active build runs found in $repo."
    exit 0
fi

failed=0
for id in "${ids[@]}"; do
    if gh api --hostname github.com --method POST "$endpoint/$id/cancel"; then
        echo "Cancellation requested: https://github.com/$repo/actions/runs/$id"
    else
        echo "Could not cancel build run $id." >&2
        failed=1
    fi
done
exit "$failed"
