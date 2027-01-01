#!/usr/bin/env bash
# Starts a local FaultPlane daemon, runs the crash-and-recovery simulator
# against it, and prints PASS or FAIL. The daemon is always stopped on exit.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

PORT="${FAULTPLANE_PORT:-18080}"
URL="http://127.0.0.1:${PORT}"
WORKDIR="$(mktemp -d)"
LOG="${WORKDIR}/daemon.log"
DAEMON_PID=""

cleanup() {
  if [[ -n "${DAEMON_PID}" ]] && kill -0 "${DAEMON_PID}" 2>/dev/null; then
    kill "${DAEMON_PID}" 2>/dev/null || true
    wait "${DAEMON_PID}" 2>/dev/null || true
  fi
  rm -rf "${WORKDIR}" 2>/dev/null || true
}
trap cleanup EXIT

fail() {
  echo "FAIL: $1" >&2
  if [[ -s "${LOG}" ]]; then
    echo "--- last daemon log lines ---" >&2
    tail -n 10 "${LOG}" >&2
  fi
  exit 1
}

get_counter() {
  curl -fsS --max-time 2 "${URL}/health" | grep -o "\"$1\":[0-9]*" | cut -d: -f2 || true
}

for tool in go curl; do
  command -v "${tool}" >/dev/null 2>&1 || fail "'${tool}' is required but was not found"
done

# Anything answering on this port means we cannot start our own daemon.
if curl -s -o /dev/null --max-time 2 "${URL}/health"; then
  fail "something is already listening on port ${PORT}; set FAULTPLANE_PORT to a free port"
fi

echo "Building daemon..."
BIN="${WORKDIR}/fp-daemon$(go env GOEXE)"
go build -o "${BIN}" ./cmd/daemon || fail "could not build the daemon"

echo "Starting daemon on port ${PORT}..."
FAULTPLANE_PORT="${PORT}" "${BIN}" >"${LOG}" 2>&1 &
DAEMON_PID=$!

healthy=0
for _ in $(seq 1 30); do
  kill -0 "${DAEMON_PID}" 2>/dev/null || fail "daemon exited before becoming healthy"
  if curl -fsS --max-time 2 "${URL}/health" 2>/dev/null | grep -q '"status":"healthy"'; then
    healthy=1
    break
  fi
  sleep 1
done
(( healthy == 1 )) || fail "daemon did not become healthy within 30 seconds"

echo "Running crash and recovery simulator..."
sim_rc=0
go run ./data-plane/agent_sim -daemon-url "${URL}" || sim_rc=$?
(( sim_rc == 0 )) || fail "simulator exited with code ${sim_rc}"

checkpoints="$(get_counter checkpoints_total)"
failovers="$(get_counter failovers_total)"
[[ "${checkpoints}" =~ ^[0-9]+$ ]] || fail "checkpoints_total missing from /health"
[[ "${failovers}" =~ ^[0-9]+$ ]] || fail "failovers_total missing from /health"
(( checkpoints >= 1 )) || fail "daemon recorded no checkpoint"
(( failovers >= 1 )) || fail "daemon recorded no failover"

echo "PASS: checkpoints=${checkpoints} failovers=${failovers}"