#!/usr/bin/env bash
# Repeat every failure scenario REPEATS times (default 5) under RR and LC.
# Raw output: results/failures/<rr|lc>_r<N>/ (S3c runs under RR only).
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "${SCRIPT_DIR}/.."
REPEATS="${REPEATS:-5}"
for r in $(seq 1 "$REPEATS"); do
  for algo in rr lc; do
    echo "##### failures ALGO=${algo} run=${r}/${REPEATS}"
    ALGO="$algo" OUT="results/failures/${algo}_r${r}" "${SCRIPT_DIR}/run_failures.sh" ALL
  done
done
