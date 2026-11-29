#!/usr/bin/env bash
set -euo pipefail

bin=${1:?usage: scripts/smoke.sh PATH_TO_BINARY}
unset GITCODE_ACCOUNT GITCODE_TOKEN GC_TOKEN

"$bin" v5 get-search --type repo --q ops-nn --pp 1 --json \
    | jq -e '(.total > 0) and ((.content | length) > 0)' > /dev/null
"$bin" v8 get-repos-actions-runs cann ops-nn --per-page 1 --json \
    | jq -e '(.total_count > 0) and ((.workflow_runs | length) > 0)' > /dev/null
echo "Anonymous GitCode v5 and v8 read-only smoke tests passed."
