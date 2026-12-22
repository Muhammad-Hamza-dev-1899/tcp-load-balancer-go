#!/usr/bin/env bash
# Run every experiment in the evaluation plan, then rebuild docs/results/.
# Takes roughly 45 minutes. Needs the Compose image built first:
#   docker compose -f deploy/docker-compose.yml up -d --build
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "${SCRIPT_DIR}/.."
"${SCRIPT_DIR}/run_matrix.sh"           # S1 normal operation: D0/P1/RR/LC on W1/W2/W3
"${SCRIPT_DIR}/run_concurrency.sh"      # S1 at 25/50/100 clients + 100 held connections
"${SCRIPT_DIR}/run_changed_load.sh"     # S2 W2 timeline + slow backend
"${SCRIPT_DIR}/run_sizes.sh"            # O1 payload sizes 1 KiB-10 MiB
"${SCRIPT_DIR}/run_failure_repeats.sh"  # S3/S4 failure scenarios, RR and LC
"${SCRIPT_DIR}/run_leak_check.sh"       # O9 FD leak check
"${SCRIPT_DIR}/run_resources.sh"        # LB CPU / memory
"${SCRIPT_DIR}/run_capture.sh"          # packet capture (needs dumpcap)
python3 "${SCRIPT_DIR}/analyze.py"
python3 "${SCRIPT_DIR}/analyze_concurrency.py"
python3 "${SCRIPT_DIR}/analyze_extra.py"
