#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN="${REPO_ROOT}/data/bin/campus-chain"

if [[ ! -x "${BIN}" ]]; then
  mkdir -p "$(dirname "${BIN}")"
  (cd "${REPO_ROOT}" && go build -o "${BIN}" ./cmd/chain)
fi

WORK_DIR="${1:-${REPO_ROOT}/data/multiprocess-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "${WORK_DIR}"

PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    if [[ -n "${pid}" ]] && kill -0 "${pid}" 2>/dev/null; then
      kill "${pid}" 2>/dev/null || true
      wait "${pid}" 2>/dev/null || true
    fi
  done
}
trap cleanup EXIT INT TERM

json_str() {
  local key="$1"
  grep -oE "\"${key}\"[[:space:]]*:[[:space:]]*\"[^\"]*\"" | head -n1 | sed -E 's/.*:[[:space:]]*"([^"]*)"/\1/'
}

json_num() {
  local key="$1"
  grep -oE "\"${key}\"[[:space:]]*:[[:space:]]*[0-9]+" | head -n1 | sed -E 's/.*:[[:space:]]*([0-9]+)/\1/'
}

echo "=== Launching 3 Independent OS Processes (Native TCP P2P + Isolated WAL Directories) ==="
"${BIN}" node --p2p 127.0.0.1:19101 --rpc 127.0.0.1:18101 --data "${WORK_DIR}/node-1" --fixed-diff >/dev/null 2>&1 &
PIDS+=($!)
sleep 0.4

"${BIN}" node --p2p 127.0.0.1:19102 --rpc 127.0.0.1:18102 --data "${WORK_DIR}/node-2" --peer 127.0.0.1:19101 --fixed-diff >/dev/null 2>&1 &
PIDS+=($!)
sleep 0.4

"${BIN}" node --p2p 127.0.0.1:19103 --rpc 127.0.0.1:18103 --data "${WORK_DIR}/node-3" --peer 127.0.0.1:19102 --fixed-diff >/dev/null 2>&1 &
PIDS+=($!)
sleep 0.7

echo "PIDs: Node1=${PIDS[0]} (TCP :19101) | Node2=${PIDS[1]} (TCP :19102) | Node3=${PIDS[2]} (TCP :19103)"

ALICE_WALLET="${WORK_DIR}/alice.json"
BOB_WALLET="${WORK_DIR}/bob.json"

echo ""
echo "[Step 1] Create AES-256-GCM encrypted wallet (Alice) & plaintext wallet (Bob)"
ALICE_JSON="$("${BIN}" wallet --file "${ALICE_WALLET}" --passphrase "campus-ic-arch")"
BOB_JSON="$("${BIN}" wallet --file "${BOB_WALLET}")"
ALICE_ADDR="$(printf '%s' "${ALICE_JSON}" | json_str address)"
BOB_ADDR="$(printf '%s' "${BOB_JSON}" | json_str address)"
echo "Alice (${ALICE_ADDR}, encrypted=true)"
echo "Bob   (${BOB_ADDR}, encrypted=false)"

echo ""
echo "[Step 2] Mine Block #1 on Node 1 (Midstate SPMD PoW)"
"${BIN}" mine --rpc http://127.0.0.1:18101 --address "${ALICE_ADDR}"
sleep 0.4

echo ""
echo "[Step 3] Submit transfer on Node 1 (fee=10), then replace via RBF (fee=50)"
TX1="$("${BIN}" send --rpc http://127.0.0.1:18101 --file "${ALICE_WALLET}" --passphrase "campus-ic-arch" --to "${BOB_ADDR}" --amount 10000 --fee 10 --nonce 0)"
echo "Initial Tx: ${TX1}"
TX2="$("${BIN}" send --rpc http://127.0.0.1:18101 --file "${ALICE_WALLET}" --passphrase "campus-ic-arch" --to "${BOB_ADDR}" --amount 12000 --fee 50 --nonce 0)"
echo "RBF Tx:     ${TX2}"
TX2_HASH="$(printf '%s' "${TX2}" | json_str hash)"
sleep 0.4

echo ""
echo "[Step 4] Mine Block #2 on Node 2 (confirming RBF tx synced from Node 1)"
"${BIN}" mine --rpc http://127.0.0.1:18102 --address "${ALICE_ADDR}"
sleep 0.5

echo ""
echo "[Step 5] Query independent Node 3 status & balances"
S1="$("${BIN}" status --rpc http://127.0.0.1:18101)"
S2="$("${BIN}" status --rpc http://127.0.0.1:18102)"
S3="$("${BIN}" status --rpc http://127.0.0.1:18103)"
TIP1="$(printf '%s' "${S1}" | json_str tip)"
TIP2="$(printf '%s' "${S2}" | json_str tip)"
TIP3="$(printf '%s' "${S3}" | json_str tip)"
H3="$(printf '%s' "${S3}" | json_num height)"

echo "Node 1 Tip: height=$(printf '%s' "${S1}" | json_num height) hash=${TIP1:0:12}"
echo "Node 2 Tip: height=$(printf '%s' "${S2}" | json_num height) hash=${TIP2:0:12}"
echo "Node 3 Tip: height=${H3} hash=${TIP3:0:12}"
echo "Alice on N3: $("${BIN}" balance --rpc http://127.0.0.1:18103 --address "${ALICE_ADDR}")"
echo "Bob   on N3: $("${BIN}" balance --rpc http://127.0.0.1:18103 --address "${BOB_ADDR}")"

if [[ "${TIP1}" != "${TIP2}" || "${TIP2}" != "${TIP3}" || "${H3}" != "2" ]]; then
  echo "ERROR: Nodes failed to converge!" >&2
  exit 1
fi

echo ""
echo "[Step 6] Standalone SPV Light Client verifies Bob's balance & tx inclusion against Node 3 (TCP :19103)"
"${BIN}" light --peer 127.0.0.1:19103 --address "${BOB_ADDR}" --tx "${TX2_HASH}" --fixed-diff

echo ""
echo "[PASS] 3-Independent-Process TCP P2P + RBF + SPV Verification Complete."
